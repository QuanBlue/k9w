package auth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// Self-service TOTP management and recovery-code renewal (ADR 0024).
//
// Every route requires a full session, CSRF, per-address rate limit and a
// step-up within AdminStepUpWindow (5 minutes), in the order of managePasskey.
// A recovery-code sign-in is never a step-up, so it cannot invoke any of these
// routes.

const (
	totpPendingPrefix  = "v1:"
	totpPendingVersion = 1
	totpPendingTTL     = 10 * time.Minute
	maxPendingLen      = 1024
)

var (
	totpPendingAAD = []byte("k9w/totp-pending/v1")
	errBadPending  = errors.New("auth: invalid pending TOTP token")
)

// totpPending is sealed into the pending token returned by totp/change/begin
// and verified by totp/change/finish. It is bound to loginRef (not SID) so a
// fresh step-up between begin and finish keeps the scanned secret usable, and
// carries PrevFP so the token is single-use even when adding TOTP (which does
// not bump SessionEpoch).
type totpPending struct {
	V         int    `json:"v"`
	Secret    string `json:"secret"`
	User      string `json:"user"`
	UID       string `json:"uid"`
	Epoch     uint64 `json:"epoch"`
	LoginRef  string `json:"loginRef"`
	Replacing bool   `json:"replacing,omitempty"`
	PrevFP    string `json:"prevFp,omitempty"`
	Expires   int64  `json:"exp"`
}

func sealPendingTOTP(key []byte, tp totpPending) (string, error) {
	if len(key) != store.KeySize {
		return "", errors.New("auth: TOTP key must be 32 bytes")
	}
	pt, err := json.Marshal(tp)
	if err != nil {
		return "", err
	}
	ct, err := store.Seal(key, totpPendingAAD, pt)
	if err != nil {
		return "", err
	}
	return totpPendingPrefix + base64.RawURLEncoding.EncodeToString(ct), nil
}

func openPendingTOTP(key []byte, token string) (totpPending, error) {
	if len(key) != store.KeySize || len(token) == 0 || len(token) > maxPendingLen {
		return totpPending{}, errBadPending
	}
	enc, ok := strings.CutPrefix(token, totpPendingPrefix)
	if !ok {
		return totpPending{}, errBadPending
	}
	raw, err := base64.RawURLEncoding.DecodeString(enc)
	if err != nil {
		return totpPending{}, errBadPending
	}
	pt, err := store.Open(key, totpPendingAAD, raw)
	if err != nil {
		return totpPending{}, errBadPending
	}
	var tp totpPending
	if json.Unmarshal(pt, &tp) != nil || tp.V != totpPendingVersion || tp.Secret == "" || tp.User == "" || tp.LoginRef == "" {
		return totpPending{}, errBadPending
	}
	return tp, nil
}

// manageFactor checks Origin, decodes the body, verifies the full session and
// CSRF token, applies the per-address limit, and requires a step-up within
// AdminStepUpWindow (5 minutes) — the exact check order of managePasskey.
func (s *Service) manageFactor(r *http.Request, req any, allowEmpty bool) (Session, netip.Addr, time.Time, error) {
	var none Session
	now, ip := s.now(), s.ClientIP(r)
	if err := s.checkOrigin(r, false); err != nil {
		return none, ip, now, err
	}
	if err := decode(r, req, allowEmpty); err != nil {
		return none, ip, now, err
	}
	sess, err := s.stepUpSession(r)
	if err != nil {
		return none, ip, now, err
	}
	if err := s.allowIP(ip, now, s.forwardedUntrusted(r)); err != nil {
		return none, ip, now, err
	}
	return sess, ip, now, s.checkAdminStepUp(sess)
}

func factorDetail(prefix, note string) string {
	switch {
	case prefix == "":
		return note
	case note == "":
		return prefix
	default:
		return prefix + " " + note
	}
}

func (s *Service) factorFailed(try loginTry, user string, ip netip.Addr, a audit.Action, detail string, now time.Time, err error) error {
	if e := s.failedDetail(try, user, true, ip, a, audit.Failure, detail, now); errors.Is(e, ErrUnauthenticated) {
		return e
	}
	return err
}

func (s *Service) factorUpdateError(w http.ResponseWriter, err error, user string, ip netip.Addr, a audit.Action, prefix string) error {
	var api *Error
	switch {
	case errors.Is(err, errStale), errors.Is(err, store.ErrNotFound):
		s.clearCookie(w)
		s.recordDetail(user, ip, a, audit.Denied, factorDetail(prefix, "reason=account_changed"))
		return ErrUnauthenticated
	case errors.Is(err, errReplaced):
		s.recordDetail(user, ip, a, audit.Denied, factorDetail(prefix, "reason=session_replaced"))
		return ErrUnauthenticated
	case errors.As(err, &api):
		s.recordDetail(user, ip, a, audit.Denied, factorDetail(prefix, "reason="+api.Code))
		return api
	default:
		s.log.Error("auth: updating user record", "err", err)
		s.recordDetail(user, ip, a, audit.Failure, prefix)
		return storeError(err)
	}
}

// handleTOTPChangeBegin serves POST /api/auth/totp/change/begin. It generates
// a fresh TOTP secret and seals it into a 10-minute pending token bound to the
// caller's account, epoch and login.
func (s *Service) handleTOTPChangeBegin(w http.ResponseWriter, r *http.Request) error {
	sess, _, now, err := s.manageFactor(r, &struct{}{}, true)
	if err != nil {
		return err
	}
	u, err := s.account(r.Context(), w, sess.p)
	if err != nil {
		return err
	}
	if !u.HasSecondFactor() {
		return ErrEnrollRequired
	}
	secret, otpURL, err := newTOTPKeyFn(s.issuer, u.Username)
	if err != nil {
		return err
	}
	pending, err := sealPendingTOTP(s.keys.TOTP, totpPending{
		V:         totpPendingVersion,
		Secret:    secret,
		User:      u.Username,
		UID:       u.ID,
		Epoch:     u.SessionEpoch,
		LoginRef:  loginRef(sess.p),
		Replacing: u.TOTP.Enabled,
		PrevFP:    totpFingerprint(u),
		Expires:   now.Add(totpPendingTTL).Unix(),
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]string{
		"secret":     secret,
		"otpauthUrl": otpURL,
		"pending":    pending,
	})
	return nil
}

type totpChangeFinishRequest struct {
	Pending string `json:"pending"`
	Code    string `json:"code"`
}

// handleTOTPChangeFinish serves POST /api/auth/totp/change/finish. Adding TOTP
// keeps other sessions; replacing an existing TOTP bumps SessionEpoch, ends
// other sessions and issues a new cookie to this one. Recovery codes are kept.
func (s *Service) handleTOTPChangeFinish(w http.ResponseWriter, r *http.Request) error {
	var req totpChangeFinishRequest
	sess, ip, now, err := s.manageFactor(r, &req, false)
	if err != nil {
		return err
	}
	if req.Pending == "" {
		return errBadRequest
	}
	try := s.sessionAttempt(w, sess.p, ip)
	tp, err := openPendingTOTP(s.keys.TOTP, req.Pending)
	if err != nil || tp.User != sess.p.User || tp.UID != sess.p.UID ||
		tp.Epoch != sess.p.Epoch || tp.LoginRef != loginRef(sess.p) ||
		!now.Before(unixTime(tp.Expires)) {
		return s.factorFailed(try, sess.Username, ip, audit.TOTPEnroll, "reason=pending_expired", now, ErrPendingExpired)
	}
	replacing := tp.Replacing
	stepName := "added"
	if replacing {
		stepName = "replaced"
	}
	stepPrefix := "step=" + stepName

	old := sess.p
	var next payload
	var until time.Time
	if replacing {
		next = old
		if next.SID, err = handlerSessionID(); err != nil {
			return err
		}
		until = minTime(now.Add(s.idleTimeout()+clockSkew), s.expiry(old))
	}

	replaced := false
	var enc string
	u, err := s.users.Update(r.Context(), sess.Username, func(u *store.User) error {
		if u.Disabled || !old.matches(*u) {
			return errStale
		}
		if !u.HasSecondFactor() {
			return ErrEnrollRequired
		}
		if u.TOTP.Enabled != tp.Replacing || totpFingerprint(*u) != tp.PrevFP {
			return ErrPendingExpired
		}
		step, ok := matchTOTP(tp.Secret, req.Code, now, -1)
		if !ok {
			return errWrongCode
		}
		if enc == "" {
			var serr error
			if enc, serr = sealTOTPSecret(s.keys.TOTP, u.Username, tp.Secret); serr != nil {
				return serr
			}
		}
		u.TOTP = store.TOTP{Enabled: true, SecretEnc: enc, LastStep: step}
		if replacing {
			u.SessionEpoch++
			// Marked before the new epoch is stored: a request still carrying
			// the old cookie must not clear the new one (Middleware).
			if !replaced {
				if live, _ := s.table.rotate(old.SID, now, until); !live {
					return errReplaced
				}
				replaced = true
			}
		}
		return nil
	})
	if err != nil {
		if replaced && !errors.Is(err, errStale) && !errors.Is(err, store.ErrNotFound) {
			// Nothing was stored, but the old session ID is spent.
			next.Seen = now.Unix()
			if cerr := setCookieFn(s, w, next, now); cerr != nil {
				return cerr
			}
		}
		switch {
		case errors.Is(err, errWrongCode):
			return s.factorFailed(try, sess.Username, ip, audit.TOTPEnroll, factorDetail(stepPrefix, "reason=wrong_code"), now, ErrInvalidCredentials)
		case errors.Is(err, ErrPendingExpired):
			return s.factorFailed(try, sess.Username, ip, audit.TOTPEnroll, factorDetail(stepPrefix, "reason=pending_expired"), now, ErrPendingExpired)
		default:
			return s.factorUpdateError(w, err, sess.Username, ip, audit.TOTPEnroll, stepPrefix)
		}
	}
	s.invalidate(sess.Username)
	if replacing {
		next.Epoch, next.Seen = u.SessionEpoch, now.Unix()
		if err := setCookieFn(s, w, next, now); err != nil {
			return err
		}
	}
	try.succeed(now)
	s.recordDetailAgent(u.Username, ip, audit.TOTPEnroll, audit.Success, stepPrefix, agentName(r.UserAgent()))
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}

// handleTOTPRemove serves POST /api/auth/totp/remove. It removes TOTP when at
// least one passkey that works on this host and verifies its user remains, ends every other session of
// the account and issues a new cookie to this one.
func (s *Service) handleTOTPRemove(w http.ResponseWriter, r *http.Request) error {
	sess, ip, now, err := s.manageFactor(r, &struct{}{}, true)
	if err != nil {
		return err
	}
	old := sess.p
	next := old
	if next.SID, err = handlerSessionID(); err != nil {
		return err
	}
	until := minTime(now.Add(s.idleTimeout()+clockSkew), s.expiry(old))
	replaced := false
	u, err := s.users.Update(r.Context(), sess.Username, func(u *store.User) error {
		if u.Disabled || !old.matches(*u) {
			return errStale
		}
		if !u.TOTP.Enabled {
			return ErrTOTPNotEnrolled
		}
		// One that never verified its user signs in but is no step-up: with it
		// alone the account could not manage its factors any more.
		if !slices.ContainsFunc(s.usablePasskeys(*u), func(k passkey) bool { return k.verifiedUser() }) {
			return ErrLastFactor
		}
		u.TOTP = store.TOTP{}
		u.SessionEpoch++
		// Marked before the new epoch is stored: a request still carrying the
		// old cookie must not clear the new one (Middleware).
		if !replaced {
			if live, _ := s.table.rotate(old.SID, now, until); !live {
				return errReplaced
			}
			replaced = true
		}
		return nil
	})
	if err != nil {
		if replaced && !errors.Is(err, errStale) && !errors.Is(err, store.ErrNotFound) {
			// Nothing was stored, but the old session ID is spent.
			next.Seen = now.Unix()
			if cerr := setCookieFn(s, w, next, now); cerr != nil {
				return cerr
			}
		}
		return s.factorUpdateError(w, err, sess.Username, ip, audit.TOTPEnroll, "step=removed")
	}
	s.invalidate(sess.Username)
	next.Epoch, next.Seen = u.SessionEpoch, now.Unix()
	if err := setCookieFn(s, w, next, now); err != nil {
		return err
	}
	s.recordDetailAgent(sess.Username, ip, audit.TOTPEnroll, audit.Success, "step=removed", agentName(r.UserAgent()))
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}

// handleRecoveryCodes serves POST /api/auth/recovery-codes. It replaces all
// recovery codes with 10 fresh ones and returns them once; sessions are kept.
func (s *Service) handleRecoveryCodes(w http.ResponseWriter, r *http.Request) error {
	sess, ip, _, err := s.manageFactor(r, &struct{}{}, true)
	if err != nil {
		return err
	}
	codes, hashes, err := newRecoveryCodesFn(sess.Username)
	if err != nil {
		return err
	}
	_, err = s.users.Update(r.Context(), sess.Username, func(u *store.User) error {
		if u.Disabled || !sess.p.matches(*u) {
			return errStale
		}
		if !u.HasSecondFactor() {
			return ErrEnrollRequired
		}
		u.RecoveryCodeHashes = hashes
		return nil
	})
	if err != nil {
		return s.factorUpdateError(w, err, sess.Username, ip, audit.RecoveryCodesRenew, "")
	}
	s.invalidate(sess.Username)
	s.recordDetailAgent(sess.Username, ip, audit.RecoveryCodesRenew, audit.Success, "", agentName(r.UserAgent()))
	writeJSON(w, http.StatusOK, map[string]any{"recoveryCodes": codes})
	return nil
}
