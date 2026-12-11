package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/netip"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// maxAuthBody bounds every auth request body but those that carry what an
// authenticator returned (maxPasskeyBody).
const maxAuthBody = 4 << 10

// Handler serves POST /api/auth/{login,totp,totp/enroll,totp/change/begin,totp/change/finish,totp/remove,recovery-codes,stepup,logout,logout-all,password},
// GET /api/auth/methods and the passkey routes under /api/auth/webauthn/
// (webauthn_handlers.go). Mount it at "/api/auth/". Responses are never cached.
func (s *Service) Handler() http.Handler { return http.HandlerFunc(s.serveAuth) }

func (s *Service) serveAuth(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	method, limit := http.MethodPost, int64(maxAuthBody)
	var h authHandler
	switch r.URL.Path {
	case "/api/auth/login":
		h = s.handleLogin
	case "/api/auth/totp":
		h = s.handleTOTP
	case "/api/auth/totp/enroll":
		h = s.handleEnroll
	case "/api/auth/totp/change/begin":
		h = s.handleTOTPChangeBegin
	case "/api/auth/totp/change/finish":
		h = s.handleTOTPChangeFinish
	case "/api/auth/totp/remove":
		h = s.handleTOTPRemove
	case "/api/auth/recovery-codes":
		h = s.handleRecoveryCodes
	case "/api/auth/stepup":
		h = s.handleStepUp
	case "/api/auth/logout":
		h = s.handleLogout
	case "/api/auth/logout-all":
		h = s.handleLogoutAll
	case "/api/auth/password":
		h = s.handlePassword
	case "/api/auth/enroll-link":
		h = s.handleEnrollLink
	case "/api/auth/sessions":
		method, limit, h = http.MethodGet, 0, s.handleSessions
	case "/api/auth/sessions/revoke":
		h = s.handleSessionRevoke
	default:
		if method, limit, h = s.passkeyRoute(r.URL.Path); h == nil {
			WriteError(w, errNotFound)
			return
		}
	}
	if r.Method != method {
		w.Header().Set("Allow", method)
		WriteError(w, errMethod)
		return
	}
	if method == http.MethodPost {
		if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
			WriteError(w, errContentType)
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, limit)
	}
	if err := h(w, r); err != nil {
		WriteError(w, err)
	}
}

// decode reads a single JSON object, rejecting unknown fields and trailing
// data. An empty body is accepted only when allowEmpty is set.
func decode(r *http.Request, v any, allowEmpty bool) error {
	b, err := io.ReadAll(r.Body)
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return errBodyTooBig
		}
		return errBadRequest
	}
	if len(bytes.TrimSpace(b)) == 0 {
		if allowEmpty {
			return nil
		}
		return errBadRequest
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		return errBadRequest
	}
	if _, err := dec.Token(); err != io.EOF {
		return errBadRequest
	}
	return nil
}

// checkOrigin compares the Origin header with the external origin. When
// required is false a missing header passes (SameSite and the CSRF token
// protect those requests), but a wrong one never does.
func (s *Service) checkOrigin(r *http.Request, required bool) error {
	vals := r.Header.Values("Origin")
	if len(vals) == 0 && !required {
		return nil
	}
	if len(vals) != 1 || vals[0] != s.origin {
		return ErrOrigin
	}
	return nil
}

func (s *Service) record(user string, ip netip.Addr, a audit.Action, o audit.Outcome) {
	s.audit.Record(audit.Event{Time: s.now(), User: user, SourceIP: ip, Action: a, Outcome: o})
}

func (s *Service) recordDetailAgent(user string, ip netip.Addr, a audit.Action, o audit.Outcome, detail, agent string) {
	s.audit.Record(audit.Event{Time: s.now(), User: user, SourceIP: ip, Action: a, Outcome: o, Detail: detail, Agent: agent})
}

// The steps of a login that fail only when the system's randomness does, as
// variables for the tests.
var (
	handlerSessionID   = newSessionID
	setCookieFn        = (*Service).setCookie
	newTOTPKeyFn       = newTOTPKey
	newRecoveryCodesFn = newRecoveryCodes
	hashPasswordFn     = HashPassword
)

func newPayload(u store.User, st stage, now time.Time) (payload, error) {
	sid, err := handlerSessionID()
	if err != nil {
		return payload{}, err
	}
	lid, err := handlerSessionID()
	if err != nil {
		return payload{}, err
	}
	return payload{V: payloadVersion, SID: sid, LID: lid, User: u.Username, UID: u.ID, Epoch: u.SessionEpoch, Stage: st, Issued: now.Unix(), Seen: now.Unix()}, nil
}

// checkPassword verifies a login. Unknown, disabled and malformed accounts
// still cost one full argon2 verification, and all failures look alike. try
// gives the place in the hash queue; a full queue is audited as action a and
// answered with busy.
func (s *Service) checkPassword(ctx context.Context, name, pw string, try loginTry, ip netip.Addr, a audit.Action) (u store.User, exists, ok bool, err error) {
	release, err := s.hashes.acquire(ctx, try.class())
	if err != nil {
		s.refused("", ip, a, "reason=busy")
		return store.User{}, false, false, busy()
	}
	defer release()
	u, err = s.users.Get(ctx, name)
	switch {
	case err == nil:
		exists = true
	case errors.Is(err, store.ErrNotFound):
	default:
		s.log.Error("auth: reading user record", "err", err)
		return store.User{}, false, false, ErrUnavailable
	}
	if len(pw) > MaxPasswordLen {
		return u, exists, false, nil
	}
	// An account waiting for its enrollment link has no password: it costs
	// and answers like an unknown name.
	hash := s.dummyHash
	usable := exists && u.PasswordHash != ""
	if usable {
		hash = u.PasswordHash
	}
	match, params, verr := verifyPassword(hash, pw)
	if verr != nil {
		s.log.Error("auth: malformed password hash", "user", name)
		_, _, _ = verifyPassword(s.dummyHash, pw)
		match = false
	}
	ok = match && usable && !u.Disabled
	if ok && params != s.params {
		// Parameters were raised (or lowered) since this hash was made.
		if h, err := HashPassword(pw, s.params); err == nil {
			_, err = s.users.Update(ctx, name, func(cur *store.User) error {
				if cur.PasswordHash != u.PasswordHash {
					return errStale
				}
				cur.PasswordHash = h
				return nil
			})
			if err != nil {
				s.log.Warn("auth: rehashing password", "user", name, "err", err)
			}
		}
	}
	return u, exists, ok, nil
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, true); err != nil {
		return err
	}
	var req loginRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	name := strings.ToLower(req.Username)
	try, err := s.attempt(r, name, ip, audit.Login, now)
	if err != nil {
		return err
	}
	defer try.release()
	u, exists, ok, err := s.checkPassword(r.Context(), name, req.Password, try, ip, audit.Login)
	if err != nil {
		return err
	}
	if !ok {
		return s.failed(try, name, exists, ip, audit.Login, now)
	}
	if err := s.groups.Validate(u.Groups); err != nil {
		s.log.Warn("auth: user has groups outside the allowlist", "user", u.Username, "err", err)
		s.record(u.Username, ip, audit.Login, audit.Denied)
		return ErrGroupNotAllowed
	}
	st, next := stageChangePw, "change_password"
	if !u.MustChangePassword {
		st, next = s.afterPassword(u)
	}
	p, err := newPayload(u, st, now)
	if err != nil {
		return err
	}
	if err := setCookieFn(s, w, p, now); err != nil {
		return err
	}
	var recent recentFailures
	if st == stageFull {
		// Only a complete login resets the waits. Resetting on the password
		// alone would let someone who knows it guess TOTP codes without ever
		// waiting.
		// A password alone (2FA optional, no factor) makes no known device:
		// only a sign-in with a second factor does (D2).
		recent = try.succeed(now)
	}
	s.record(u.Username, ip, audit.Login, audit.Success)
	s.writeNext(w, u, st, next, recent)
	return nil
}

// signedIn ends a sign-in that reached the full stage: checks whether this
// browser was already a known device before renewing the device cookie, ends
// the waits of its pair or device, and adds recentFailures to out. Returns
// newDevice=true when the browser had no matching known-device cookie.
func (s *Service) signedIn(w http.ResponseWriter, r *http.Request, try loginTry, u store.User, now time.Time, out map[string]any) bool {
	newDevice := !s.hasKnownDevice(r, u, now)
	recent := try.succeed(now)
	s.rememberDevice(w, r, u, now)
	addRecent(out, recent)
	return newDevice
}

// addRecent adds the failures since the previous success to an answer.
func addRecent(out map[string]any, recent recentFailures) {
	if recent.Count > 0 {
		out["recentFailures"] = map[string]any{"count": recent.Count, "last": recent.Last.UTC().Format(time.RFC3339)}
	}
}

// afterPassword is the stage that follows an accepted password: the second
// factor of an account that has one (TOTP or a passkey), else enrollment when
// a factor is required. An account with a factor is never offered enrollment,
// even if its factor cannot be used on this server (a recovery code or an
// admin reset is the way back).
func (s *Service) afterPassword(u store.User) (stage, string) {
	switch {
	case u.HasSecondFactor():
		return stageTOTP, "totp"
	case s.require2FA:
		return stageEnroll, "enroll_totp"
	}
	return stageFull, "done"
}

// writeNext answers a password step with what comes next and, for a second
// factor or an enrollment, which methods the page can offer.
func (s *Service) writeNext(w http.ResponseWriter, u store.User, st stage, next string, recent recentFailures) {
	out := map[string]any{"next": next}
	if st == stageTOTP || st == stageEnroll {
		out["methods"] = s.methodsOf(u)
	}
	addRecent(out, recent)
	writeJSON(w, http.StatusOK, out)
}

var (
	errWrongCode = errors.New("auth: wrong code")
	errStale     = errors.New("auth: account changed during login")
	errReplaced  = errors.New("auth: session already ended or replaced")
)

// pending returns the cookie of a login waiting in stage st.
func (s *Service) pending(r *http.Request, st stage, now time.Time) (payload, error) {
	p, err := s.readCookie(r)
	if err != nil {
		return payload{}, err
	}
	if err := s.checkTimes(p, now); err != nil || p.Stage != st {
		return payload{}, ErrUnauthenticated
	}
	return p, s.pendingAlive(r.Context(), p)
}

// pendingAlive refuses a pending-stage cookie whose login was ended by a
// logout, here or on another replica.
func (s *Service) pendingAlive(ctx context.Context, p payload) error {
	if _, revoked := s.table.get(p.SID); revoked {
		return ErrUnauthenticated
	}
	return s.sharedRevocation(ctx, p.SID)
}

// verifyTOTP accepts a code for the account of p inside the
// compare-and-swap that records its time step, so the same code cannot be
// accepted twice even by concurrent requests.
func (s *Service) verifyTOTP(ctx context.Context, p payload, code string, now time.Time) (store.User, error) {
	u, err := s.users.Update(ctx, p.User, func(u *store.User) error {
		if u.Disabled || !p.matches(*u) {
			return errStale
		}
		if !u.TOTP.Enabled {
			if u.HasSecondFactor() {
				return ErrTOTPNotEnrolled // passkeys only
			}
			return errStale
		}
		secret, err := openTOTPSecret(s.keys.TOTP, u.Username, u.TOTP.SecretEnc)
		if err != nil {
			s.log.Error("auth: cannot decrypt TOTP secret; was totp-key replaced?", "user", u.Username)
			return errWrongCode
		}
		step, ok := matchTOTP(secret, code, now, u.TOTP.LastStep)
		if !ok {
			return errWrongCode
		}
		u.TOTP.LastStep = step
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		err = errStale
	}
	if err == nil {
		s.invalidate(p.User)
	}
	return u, err
}

// useRecoveryCode removes the code inside a compare-and-swap: of two
// concurrent requests with the same code, one wins and the other re-reads a
// list that no longer has it.
func (s *Service) useRecoveryCode(ctx context.Context, p payload, code string) (store.User, error) {
	u, err := s.users.Update(ctx, p.User, func(u *store.User) error {
		if u.Disabled || !p.matches(*u) || !u.HasSecondFactor() {
			return errStale
		}
		rest, ok := consumeRecoveryCode(u.RecoveryCodeHashes, u.Username, code)
		if !ok {
			return errWrongCode
		}
		u.RecoveryCodeHashes = rest
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		err = errStale
	}
	if err == nil {
		s.invalidate(p.User)
	}
	return u, err
}

// codeError maps verification errors. A stale account ends the login.
func (s *Service) codeError(w http.ResponseWriter, try loginTry, err error, user string, ip netip.Addr, a audit.Action, now time.Time) error {
	switch {
	case errors.Is(err, errWrongCode):
		return s.failed(try, user, true, ip, a, now)
	case errors.Is(err, errStale):
		s.clearCookie(w)
		s.record(user, ip, a, audit.Denied)
		return ErrUnauthenticated
	case errors.Is(err, ErrAlreadyEnrolled):
		return err
	case errors.Is(err, ErrTOTPNotEnrolled):
		s.record(user, ip, a, audit.Denied)
		return err
	default:
		s.log.Error("auth: updating user record", "err", err)
		return storeError(err)
	}
}

type totpRequest struct {
	Code         *string `json:"code"`
	RecoveryCode *string `json:"recoveryCode"`
}

func (s *Service) handleTOTP(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, true); err != nil {
		return err
	}
	var req totpRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	if (req.Code == nil) == (req.RecoveryCode == nil) {
		return errBadRequest
	}
	now, ip := s.now(), s.ClientIP(r)
	p, err := s.pending(r, stageTOTP, now)
	if err != nil {
		return err
	}
	action := audit.TOTPVerify
	if req.RecoveryCode != nil {
		action = audit.RecoveryCode
	}
	try, err := s.attempt(r, p.User, ip, action, now)
	if err != nil {
		return err
	}
	defer try.release()
	var u store.User
	if req.Code != nil {
		u, err = s.verifyTOTP(r.Context(), p, *req.Code, now)
	} else {
		u, err = s.useRecoveryCode(r.Context(), p, *req.RecoveryCode)
	}
	if err != nil {
		return s.codeError(w, try, err, p.User, ip, action, now)
	}
	if err := s.groups.Validate(u.Groups); err != nil {
		s.record(u.Username, ip, action, audit.Denied)
		return ErrGroupNotAllowed
	}
	np, err := newPayload(u, stageFull, now)
	if err != nil {
		return err
	}
	if req.Code != nil {
		// A TOTP code at login counts as a step-up (spec 8.5); a recovery
		// code is not a TOTP verification, so it does not.
		np.StepUp = now.Unix()
	}
	if err := setCookieFn(s, w, np, now); err != nil {
		return err
	}
	out := map[string]any{"next": "done"}
	newDevice := s.signedIn(w, r, try, u, now, out)
	detail := ""
	if newDevice {
		detail = "device=new"
	}
	s.recordDetailAgent(u.Username, ip, action, audit.Success, detail, agentName(r.UserAgent()))
	writeJSON(w, http.StatusOK, out)
	return nil
}

type enrollRequest struct {
	Code *string `json:"code"`
	// Password confirms an enrollment made from a full session.
	Password *string `json:"password"`
}

// handleEnroll runs the two-step TOTP enrollment (B.2). It accepts a login
// waiting for enrollment, or a full session of a user without a second factor
// (when 2FA is optional, or was made mandatory after the session began). An
// account that has TOTP or a passkey is refused. In both cases
// the exact Origin check protects it: such a full session cannot obtain a
// CSRF token, because /api/me answers enroll_required. A full session alone
// does not bind a second factor: confirming also needs the password, and
// ends the account's other sessions.
func (s *Service) handleEnroll(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, true); err != nil {
		return err
	}
	var req enrollRequest
	if err := decode(r, &req, true); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	p, err := s.readCookie(r)
	if err != nil {
		return err
	}
	if err := s.checkTimes(p, now); err != nil {
		return err
	}
	switch p.Stage {
	case stageEnroll:
		if err := s.pendingAlive(r.Context(), p); err != nil {
			return err
		}
		u, err := s.account(r.Context(), w, p)
		if err != nil {
			return err
		}
		if u.HasSecondFactor() {
			return ErrAlreadyEnrolled
		}
	case stageFull:
		if _, err := s.sessionFor(r.Context(), p, now, true); err != nil && !errors.Is(err, ErrEnrollRequired) {
			return err
		}
		u, err := s.cachedUser(r.Context(), p.User, now)
		if err != nil {
			return ErrUnavailable
		}
		if u.HasSecondFactor() {
			return ErrAlreadyEnrolled
		}
	default:
		return ErrUnauthenticated
	}
	fromSession := p.Stage == stageFull
	// A login waiting for enrollment is a sign-in from this browser; a full
	// session has its own budget and never makes the name wait.
	enrollTry := func() (loginTry, error) {
		if fromSession {
			// The address limit bounds the cheap steps (a start) as for passkeys.
			if err := s.allowIP(ip, now, s.forwardedUntrusted(r)); err != nil {
				return nil, err
			}
			return s.sessionAttempt(w, p, ip), nil
		}
		return s.attempt(r, p.User, ip, audit.TOTPEnroll, now)
	}

	if req.Code == nil {
		// Starting costs a key and a signed cookie: the limits of a sign-in
		// bound it too.
		try, err := enrollTry()
		if err != nil {
			return err
		}
		try.release()
		// A start while one is pending shows the same secret again. Another tab
		// of this browser, or the screen mounting twice, shares the cookie: a new
		// secret there would replace the one already scanned, and every code
		// from the app would then be refused.
		secret, url := p.Pending, ""
		if secret != "" {
			url = otpauthURL(s.issuer, p.User, secret)
		} else if secret, url, err = newTOTPKeyFn(s.issuer, p.User); err != nil {
			return err
		}
		p.Pending = secret
		if err := setCookieFn(s, w, p, now); err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"secret": secret, "otpauthUrl": url, "passwordRequired": fromSession})
		return nil
	}

	if p.Pending == "" || (fromSession && req.Password == nil) {
		return errBadRequest
	}
	try, err := enrollTry()
	if err != nil {
		return err
	}
	defer try.release()
	if fromSession {
		_, _, ok, err := s.checkPassword(r.Context(), p.User, *req.Password, try, ip, audit.TOTPEnroll)
		if err != nil {
			return err
		}
		if !ok {
			return s.failed(try, p.User, true, ip, audit.TOTPEnroll, now)
		}
	}
	step, ok := matchTOTP(p.Pending, *req.Code, now, -1)
	if !ok {
		return s.failed(try, p.User, true, ip, audit.TOTPEnroll, now)
	}
	enc, err := sealTOTPSecret(s.keys.TOTP, p.User, p.Pending)
	if err != nil {
		return err
	}
	codes, hashes, err := newRecoveryCodesFn(p.User)
	if err != nil {
		return err
	}
	u, err := s.users.Update(r.Context(), p.User, func(u *store.User) error {
		if u.Disabled || !p.matches(*u) {
			return errStale
		}
		if u.HasSecondFactor() {
			return ErrAlreadyEnrolled
		}
		if fromSession {
			// Other password-only sessions end; this browser gets a new one.
			u.SessionEpoch++
		}
		u.TOTP = store.TOTP{Enabled: true, SecretEnc: enc, LastStep: step}
		u.RecoveryCodeHashes = hashes
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		err = errStale
	}
	if err != nil {
		return s.codeError(w, try, err, p.User, ip, audit.TOTPEnroll, now)
	}
	s.invalidate(p.User)
	if err := s.groups.Validate(u.Groups); err != nil {
		s.record(u.Username, ip, audit.TOTPEnroll, audit.Denied)
		return ErrGroupNotAllowed
	}
	np, err := newPayload(u, stageFull, now)
	if err != nil {
		return err
	}
	np.StepUp = now.Unix()
	if err := setCookieFn(s, w, np, now); err != nil {
		return err
	}
	out := map[string]any{"recoveryCodes": codes}
	// Very first enrollment never marks device=new.
	_ = s.signedIn(w, r, try, u, now, out)
	s.recordDetailAgent(u.Username, ip, audit.TOTPEnroll, audit.Success, "", agentName(r.UserAgent()))
	writeJSON(w, http.StatusOK, out)
	return nil
}

type stepUpRequest struct {
	Code string `json:"code"`
}

func (s *Service) handleStepUp(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, false); err != nil {
		return err
	}
	var req stepUpRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	sess, err := s.Authenticate(r)
	if err != nil {
		return err
	}
	if err := s.csrfMatches(r, sess.p.SID); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	// A step-up has its own budget per session: failing it ends the session,
	// never makes the account wait.
	try := s.sessionAttempt(w, sess.p, ip)
	u, err := s.cachedUser(r.Context(), sess.Username, now)
	if err != nil {
		return ErrUnavailable
	}
	if !u.TOTP.Enabled {
		return ErrTOTPNotEnrolled
	}
	if _, err := s.verifyTOTP(r.Context(), sess.p, req.Code, now); err != nil {
		return s.codeError(w, try, err, sess.Username, ip, audit.StepUp, now)
	}
	return s.completeStepUp(w, r, try, sess, ip, now, "")
}

// completeStepUp follows a verified second factor of a full session: a new
// session ID carrying the step-up. try is the admitted attempt of the account;
// detail goes into the audit record.
func (s *Service) completeStepUp(w http.ResponseWriter, r *http.Request, try loginTry, sess Session, ip netip.Addr, now time.Time, detail string) error {
	p, err := s.rotate(r.Context(), sess.p, now)
	if errors.Is(err, errReplaced) {
		// No cookie is cleared: a concurrent step-up may just have set one.
		s.record(sess.Username, ip, audit.StepUp, audit.Denied)
		return ErrUnauthenticated
	}
	if err != nil {
		return s.codeError(w, try, err, sess.Username, ip, audit.StepUp, now)
	}
	p.StepUp, p.Seen = now.Unix(), now.Unix()
	if err := setCookieFn(s, w, p, now); err != nil {
		return err
	}
	try.succeed(now)
	s.recordDetail(sess.Username, ip, audit.StepUp, audit.Success, detail)
	until := now.Add(StepUpWindow).UTC().Format(time.RFC3339)
	writeJSON(w, http.StatusOK, map[string]string{"stepUpValidUntil": until})
	return nil
}

// rotate gives the session a new ID and revokes the old one, so that other
// copies of the old cookie gain nothing from a step-up. The issue time, and
// with it the absolute timeout, does not move.
func (s *Service) rotate(ctx context.Context, old payload, now time.Time) (payload, error) {
	sid, err := handlerSessionID()
	if err != nil {
		return payload{}, err
	}
	p := old
	p.SID = sid
	p.Rot = old.LID != ""
	// Before the old ID is marked: a socket on it that is checked in between
	// must already find the login in use.
	s.noteLogin(p, now)
	// Every copy of the old cookie was last refreshed by now, so the idle
	// timeout ends them all before this entry is dropped.
	until := now.Add(s.idleTimeout() + clockSkew)
	if end := s.expiry(old); end.Before(until) {
		until = end
	}
	live, ok := s.table.rotate(old.SID, now, until)
	if !live {
		return payload{}, errReplaced
	}
	if ok {
		switch err := s.persistRevoked(ctx, old.User, old.SID, until, true, now); {
		case errors.Is(err, store.ErrAlreadyRevoked):
			// Another replica logged this session out or replaced it first.
			return payload{}, errReplaced
		case err != nil:
			ok = false
		}
	}
	if !ok {
		// Revocation table full: end all of the user's other sessions instead.
		u, err := s.users.Update(ctx, old.User, func(u *store.User) error {
			if u.Disabled || !old.matches(*u) {
				return errStale
			}
			u.SessionEpoch++
			return nil
		})
		if errors.Is(err, store.ErrNotFound) {
			err = errStale
		}
		if err != nil {
			return payload{}, err
		}
		s.invalidate(old.User)
		p.Epoch = u.SessionEpoch
	}
	return p, nil
}

// handleLogout ends this session. A full session needs its CSRF token; a
// pending or invalid cookie needs the exact Origin. The session ID is
// remembered as revoked until it would have expired.
func (s *Service) handleLogout(w http.ResponseWriter, r *http.Request) error {
	var req struct{}
	if err := decode(r, &req, true); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	p, err := s.readCookie(r)
	if err == nil && p.Stage == stageFull && s.checkTimes(p, now) == nil {
		if err := s.checkOrigin(r, false); err != nil {
			return err
		}
		if err := s.csrfMatches(r, p.SID); err != nil {
			return err
		}
		exp := s.expiry(p)
		revoke := func(ref string) bool {
			return s.table.revoke(ref, now, exp) && s.persistRevoked(r.Context(), p.User, ref, exp, false, now) == nil
		}
		// After a step-up, sockets of the replaced sessions may still be open
		// (CheckOpen): the logout ends the whole login.
		if !revoke(p.SID) || p.Rot && !revoke(loginRef(p)) {
			// Revocation table full: end all of the user's sessions instead.
			_, err := s.users.Update(r.Context(), p.User, func(u *store.User) error {
				if !p.matches(*u) {
					return errStale // this cookie's sessions have ended already
				}
				u.SessionEpoch++
				return nil
			})
			if err != nil && !errors.Is(err, store.ErrNotFound) && !errors.Is(err, errStale) {
				return ErrUnavailable
			}
			s.invalidate(p.User)
		}
		s.record(p.User, ip, audit.Logout, audit.Success)
	} else {
		if err := s.checkOrigin(r, true); err != nil {
			return err
		}
		if err == nil && p.Stage != stageFull && s.checkTimes(p, now) == nil {
			// A login waiting for its second factor, enrollment or a new
			// password ends too: its cookie must not be usable after logout.
			// The epoch is not bumped for it: it would end the account's
			// other sessions.
			exp := s.expiry(p)
			if s.table.revoke(p.SID, now, exp) {
				_ = s.persistRevoked(r.Context(), p.User, p.SID, exp, false, now)
			}
			s.record(p.User, ip, audit.Logout, audit.Success)
		}
	}
	s.clearCookie(w)
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}

func (s *Service) handleLogoutAll(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, false); err != nil {
		return err
	}
	var req struct{}
	if err := decode(r, &req, true); err != nil {
		return err
	}
	sess, err := s.Authenticate(r)
	if err != nil {
		return err
	}
	if err := s.csrfMatches(r, sess.p.SID); err != nil {
		return err
	}
	_, err = s.users.Update(r.Context(), sess.Username, func(u *store.User) error {
		u.SessionEpoch++
		return nil
	})
	if err != nil {
		s.log.Error("auth: logout-all", "err", err)
		return ErrUnavailable
	}
	s.invalidate(sess.Username)
	s.clearCookie(w)
	s.record(sess.Username, s.ClientIP(r), audit.LogoutAll, audit.Success)
	s.accountEnded(r.Context(), sess.Username)
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}
