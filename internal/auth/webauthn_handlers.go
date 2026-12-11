package auth

// The HTTP side of passkeys (docs/api.md, appendix B). Every request that
// answers a challenge passes the same address and account limits as a TOTP
// code, and a failed one counts towards the same lockout.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

type authHandler = func(http.ResponseWriter, *http.Request) error

// passkeyRoute is the part of the auth routes that passkeys added: the method,
// the largest body and the handler of a path; h is nil for an unknown one.
func (s *Service) passkeyRoute(path string) (method string, maxBody int64, h authHandler) {
	const get, post = http.MethodGet, http.MethodPost
	switch path {
	case "/api/auth/methods":
		return get, 0, s.handleMethods
	case "/api/auth/webauthn/credentials":
		return get, 0, s.handlePasskeyList
	case "/api/auth/webauthn/credentials/rename":
		return post, maxAuthBody, s.handlePasskeyRename
	case "/api/auth/webauthn/credentials/delete":
		return post, maxAuthBody, s.handlePasskeyDelete
	case "/api/auth/webauthn/register/begin":
		return post, maxAuthBody, s.handlePasskeyRegisterBegin
	case "/api/auth/webauthn/register/finish":
		return post, maxPasskeyBody, s.handlePasskeyRegisterFinish
	case "/api/auth/webauthn/login/begin":
		return post, maxAuthBody, s.handlePasskeyLoginBegin
	case "/api/auth/webauthn/login/finish":
		return post, maxPasskeyBody, s.handlePasskeyLoginFinish
	case "/api/auth/webauthn/stepup/begin":
		return post, maxAuthBody, s.handlePasskeyStepUpBegin
	case "/api/auth/webauthn/stepup/finish":
		return post, maxPasskeyBody, s.handlePasskeyStepUpFinish
	}
	return "", 0, nil
}

// --- shared ---------------------------------------------------------------

func (s *Service) passkeysReady() error {
	if s.rp.wa != nil {
		return nil
	}
	e := *ErrWebAuthnUnavailable
	e.Message = s.rp.reason
	return &e
}

// account reads the record behind a cookie. A cookie whose account has changed
// since it was made is cleared.
func (s *Service) account(ctx context.Context, w http.ResponseWriter, p payload) (store.User, error) {
	u, err := s.users.Get(ctx, p.User)
	switch {
	case errors.Is(err, store.ErrNotFound), err == nil && (u.Disabled || !p.matches(u)):
		s.clearCookie(w)
		return store.User{}, ErrUnauthenticated
	case err != nil:
		s.log.Error("auth: reading user record", "err", err)
		return store.User{}, ErrUnavailable
	}
	return u, nil
}

// passkeyDetail is the audit note of a passkey event. A credential appears as
// the first characters of the hash of its ID, never as the ID or the key.
func passkeyDetail(note, id string) string {
	if id == "" {
		return note
	}
	if note != "" {
		note += " "
	}
	return note + "cred=" + shortID(id)
}

func (s *Service) recordDetail(user string, ip netip.Addr, a audit.Action, o audit.Outcome, detail string) {
	s.audit.Record(audit.Event{Time: s.now(), User: user, SourceIP: ip, Action: a, Outcome: o, Detail: detail})
}

// passkeyFailed is failed for a passkey attempt of an account that exists.
// It returns err, or ErrUnauthenticated when a session check failed too often
// and ended the session.
func (s *Service) passkeyFailed(try loginTry, user string, ip netip.Addr, a audit.Action, o audit.Outcome, detail string, now time.Time, err error) error {
	if e := s.failedDetail(try, user, true, ip, a, o, detail, now); errors.Is(e, ErrUnauthenticated) {
		return e
	}
	return err
}

// assertionError maps what verifyAssertion refused. note leads the audit detail.
func (s *Service) assertionError(w http.ResponseWriter, try loginTry, err error, user, id string, ip netip.Addr, a audit.Action, note string, now time.Time) error {
	detail := func(reason string) string {
		d := "reason=" + reason
		if note != "" {
			d = note + " " + d
		}
		return passkeyDetail(d, id)
	}
	switch {
	case errors.Is(err, errWrongCode):
		return s.passkeyFailed(try, user, ip, a, audit.Failure, detail("verification_failed"), now, ErrInvalidCredentials)
	case errors.Is(err, errNoSuchPasskey):
		return s.passkeyFailed(try, user, ip, a, audit.Failure, detail("unknown_credential"), now, ErrInvalidCredentials)
	case errors.Is(err, errNotVerified):
		return s.passkeyFailed(try, user, ip, a, audit.Denied, detail("user_not_verified"), now, ErrPasskeyUnverified)
	case errors.Is(err, errClonedPasskey):
		s.log.Warn("auth: refused a passkey whose signature counter went backwards; it may have been copied. The passkey is disabled; the user signs in another way and deletes it (or an admin resets their two-factor)", "user", user, "passkey", shortID(id))
		return s.passkeyFailed(try, user, ip, a, audit.Denied, detail("possible_clone"), now, ErrPasskeyCloned)
	case errors.Is(err, errStale):
		s.clearCookie(w)
		s.recordDetail(user, ip, a, audit.Denied, detail("account_changed"))
		return ErrUnauthenticated
	default:
		s.log.Error("auth: verifying a passkey", "err", err)
		return ErrUnavailable
	}
}

type authMethods struct {
	// TOTP and Passkey are the second factors that can answer for the account
	// on this server; Recovery says a recovery code is left.
	TOTP     bool `json:"totp"`
	Passkey  bool `json:"passkey"`
	Recovery bool `json:"recovery"`
	// Enrolled: the account has a second factor, usable here or not. Without
	// one the login goes on to enrollment.
	Enrolled bool           `json:"enrolled"`
	WebAuthn webauthnStatus `json:"webauthn"`
}

type webauthnStatus struct {
	// Available: passkeys work on this server; Reason says why not.
	Available bool   `json:"available"`
	Reason    string `json:"reason,omitempty"`
}

func (s *Service) methodsOf(u store.User) authMethods {
	return authMethods{
		TOTP: u.TOTP.Enabled, Passkey: len(s.usablePasskeys(u)) > 0, Recovery: len(u.RecoveryCodeHashes) > 0,
		Enrolled: u.HasSecondFactor(), WebAuthn: webauthnStatus{Available: s.rp.wa != nil, Reason: s.rp.reason},
	}
}

// handleMethods tells a page what it can offer: GET /api/auth/methods, for a
// login waiting for its second factor and for a signed-in user.
func (s *Service) handleMethods(w http.ResponseWriter, r *http.Request) error {
	p, err := s.readCookie(r)
	if err != nil {
		return err
	}
	now := s.now()
	if err := s.checkTimes(p, now); err != nil {
		return err
	}
	switch p.Stage {
	case stageTOTP, stageEnroll:
	case stageFull:
		if _, err := s.sessionFor(r.Context(), p, now, false); err != nil && !errors.Is(err, ErrEnrollRequired) {
			return err
		}
	default:
		return ErrUnauthenticated
	}
	u, err := s.account(r.Context(), w, p)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.methodsOf(u))
	return nil
}

type assertionRequest struct {
	// Credential is what navigator.credentials.get returned, as JSON.
	Credential json.RawMessage `json:"credential"`
}

// --- login ----------------------------------------------------------------

func (s *Service) handlePasskeyLoginBegin(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, true); err != nil {
		return err
	}
	if err := decode(r, &struct{}{}, true); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	if err := s.passkeysReady(); err != nil {
		return err
	}
	p, err := s.pending(r, stageTOTP, now)
	if err != nil {
		return err
	}
	try, err := s.attempt(r, p.User, ip, audit.WebAuthnLogin, now)
	if err != nil {
		return err
	}
	defer try.release()
	u, err := s.account(r.Context(), w, p)
	if err != nil {
		return err
	}
	opts, err := s.beginAssertion(r.Context(), u, p, ceremonyLogin, now)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"publicKey": opts})
	return nil
}

func (s *Service) handlePasskeyLoginFinish(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, true); err != nil {
		return err
	}
	var req assertionRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	if err := s.passkeysReady(); err != nil {
		return err
	}
	p, err := s.pending(r, stageTOTP, now)
	if err != nil {
		return err
	}
	try, err := s.attempt(r, p.User, ip, audit.WebAuthnLogin, now)
	if err != nil {
		return err
	}
	defer try.release()
	c, ok, err := s.challenges.take(r.Context(), challengeKey{p.SID, ceremonyLogin}, p, now)
	if err != nil {
		return err
	}
	if !ok {
		return s.passkeyFailed(try, p.User, ip, audit.WebAuthnLogin, audit.Failure, "reason=challenge_expired", now, ErrChallengeExpired)
	}
	u, id, verified, err := s.verifyAssertion(r.Context(), p, c, req.Credential, ceremonyLogin, now)
	if err != nil {
		return s.assertionError(w, try, err, p.User, id, ip, audit.WebAuthnLogin, "", now)
	}
	if err := s.groups.Validate(u.Groups); err != nil {
		s.recordDetail(u.Username, ip, audit.WebAuthnLogin, audit.Denied, passkeyDetail("reason=group_not_allowed", id))
		return ErrGroupNotAllowed
	}
	np, err := newPayload(u, stageFull, now)
	if err != nil {
		return err
	}
	// A passkey at login counts as a step-up, as a TOTP code does, if the
	// authenticator verified the user.
	if verified {
		np.StepUp = now.Unix()
	}
	if err := s.setCookie(w, np, now); err != nil {
		return err
	}
	out := map[string]any{"next": "done"}
	newDevice := s.signedIn(w, r, try, u, now, out)
	detail := passkeyDetail("", id)
	if newDevice {
		if detail != "" {
			detail += " "
		}
		detail += "device=new"
	}
	s.recordDetailAgent(u.Username, ip, audit.WebAuthnLogin, audit.Success, detail, agentName(r.UserAgent()))
	writeJSON(w, http.StatusOK, out)
	return nil
}

// --- step-up --------------------------------------------------------------

// stepUpSession is the full session, CSRF checked, of a step-up request.
func (s *Service) stepUpSession(r *http.Request) (Session, error) {
	sess, err := s.Authenticate(r)
	if err != nil {
		return Session{}, err
	}
	return sess, s.csrfMatches(r, sess.p.SID)
}

func (s *Service) handlePasskeyStepUpBegin(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, false); err != nil {
		return err
	}
	if err := decode(r, &struct{}{}, true); err != nil {
		return err
	}
	sess, err := s.stepUpSession(r)
	if err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	if err := s.allowIP(ip, now, s.forwardedUntrusted(r)); err != nil {
		return err
	}
	if err := s.passkeysReady(); err != nil {
		return err
	}
	u, err := s.account(r.Context(), w, sess.p)
	if err != nil {
		return err
	}
	opts, err := s.beginAssertion(r.Context(), u, sess.p, ceremonyStepUp, now)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"publicKey": opts})
	return nil
}

func (s *Service) handlePasskeyStepUpFinish(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, false); err != nil {
		return err
	}
	var req assertionRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	sess, err := s.stepUpSession(r)
	if err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	if err := s.passkeysReady(); err != nil {
		return err
	}
	// Its own budget per session, as for a TOTP step-up.
	try := s.sessionAttempt(w, sess.p, ip)
	const note = "method=passkey"
	c, ok, err := s.challenges.take(r.Context(), challengeKey{sess.p.SID, ceremonyStepUp}, sess.p, now)
	if err != nil {
		return err
	}
	if !ok {
		return s.passkeyFailed(try, sess.Username, ip, audit.StepUp, audit.Failure, note+" reason=challenge_expired", now, ErrChallengeExpired)
	}
	_, id, _, err := s.verifyAssertion(r.Context(), sess.p, c, req.Credential, ceremonyStepUp, now)
	if err != nil {
		return s.assertionError(w, try, err, sess.Username, id, ip, audit.StepUp, note, now)
	}
	return s.completeStepUp(w, r, try, sess, ip, now, passkeyDetail(note, id))
}

// --- registration ---------------------------------------------------------

type registrant struct {
	p    payload
	user store.User
	// first: the account has no second factor yet, so this passkey enrolls it.
	first bool
}

// fromSession: a signed-in user without a second factor is enrolling.
func (r registrant) fromSession() bool { return r.first && r.p.Stage == stageFull }

// registrant finds who is adding a passkey and checks what that takes:
//
//   - a login waiting for enrollment: the Origin, and the account must still
//     have no second factor;
//   - a signed-in user without a second factor: the Origin (no CSRF token can
//     be had while a factor is mandatory) and, when finishing, the password;
//   - a signed-in user with one: the CSRF token and a step-up no older than
//     window.
//
// A cookie that only proves the password can therefore never add a factor to an
// account that has one.
func (s *Service) registrant(w http.ResponseWriter, r *http.Request, now time.Time, window time.Duration) (registrant, error) {
	p, err := s.readCookie(r)
	if err != nil {
		return registrant{}, err
	}
	if err := s.checkTimes(p, now); err != nil {
		return registrant{}, err
	}
	var sess Session
	var sessErr error
	switch p.Stage {
	case stageEnroll:
	case stageFull:
		sess, sessErr = s.sessionFor(r.Context(), p, now, true)
		if sessErr != nil && !errors.Is(sessErr, ErrEnrollRequired) {
			return registrant{}, sessErr
		}
	default:
		return registrant{}, ErrUnauthenticated
	}
	u, err := s.account(r.Context(), w, p)
	if err != nil {
		return registrant{}, err
	}
	reg := registrant{p: p, user: u, first: !u.HasSecondFactor()}
	switch {
	case reg.first:
		return reg, s.checkOrigin(r, true)
	case p.Stage != stageFull:
		return registrant{}, ErrAlreadyEnrolled
	case sessErr != nil:
		return registrant{}, sessErr
	}
	if err := s.checkOrigin(r, false); err != nil {
		return registrant{}, err
	}
	if err := s.csrfMatches(r, p.SID); err != nil {
		return registrant{}, err
	}
	if err := s.CheckStepUp(sess); err != nil {
		return registrant{}, err
	}
	if !now.Before(unixTime(p.StepUp).Add(window)) {
		return registrant{}, ErrStepUpRequired
	}
	return reg, nil
}

// handlePasskeyRegisterBegin starts adding a passkey. A signed-in user needs a
// fresh step-up (as for administration) to start, and one still within the
// general window to finish, so that the browser's prompt has time.
func (s *Service) handlePasskeyRegisterBegin(w http.ResponseWriter, r *http.Request) error {
	if err := decode(r, &struct{}{}, true); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	if err := s.passkeysReady(); err != nil {
		return err
	}
	reg, err := s.registrant(w, r, now, AdminStepUpWindow)
	if err != nil {
		return err
	}
	if len(reg.user.Passkeys) >= MaxPasskeys {
		return errTooManyPasskeys
	}
	try, err := s.registerTry(w, r, reg, ip, now)
	if err != nil {
		return err
	}
	defer try.release()
	opts, err := s.beginRegistration(r.Context(), reg.user, reg.p, now)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"publicKey": opts, "passwordRequired": reg.fromSession()})
	return nil
}

type passkeyRegisterRequest struct {
	Label string `json:"label"`
	// Credential is what navigator.credentials.create returned, as JSON.
	Credential json.RawMessage `json:"credential"`
	// Password confirms an enrollment made from a full session.
	Password *string `json:"password"`
}

func (s *Service) handlePasskeyRegisterFinish(w http.ResponseWriter, r *http.Request) error {
	var req passkeyRegisterRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	if err := s.passkeysReady(); err != nil {
		return err
	}
	reg, err := s.registrant(w, r, now, StepUpWindow)
	if err != nil {
		return err
	}
	label, ok := cleanLabel(req.Label)
	if !ok {
		return errInvalidLabel
	}
	p, name := reg.p, reg.p.User
	if len(req.Credential) == 0 || (reg.fromSession() && req.Password == nil) {
		return errBadRequest
	}
	try, err := s.registerTry(w, r, reg, ip, now)
	if err != nil {
		return err
	}
	defer try.release()
	c, ok, err := s.challenges.take(r.Context(), challengeKey{p.SID, ceremonyRegister}, p, now)
	if err != nil {
		return err
	}
	if !ok {
		return s.passkeyFailed(try, name, ip, audit.WebAuthnRegister, audit.Failure, "reason=challenge_expired", now, ErrChallengeExpired)
	}
	if reg.fromSession() {
		_, _, ok, err := s.checkPassword(r.Context(), name, *req.Password, try, ip, audit.WebAuthnRegister)
		if err != nil {
			return err
		}
		if !ok {
			return s.passkeyFailed(try, name, ip, audit.WebAuthnRegister, audit.Failure, "reason=wrong_password", now, ErrInvalidCredentials)
		}
	}
	d, err := s.verifyRegistration(reg.user, c, req.Credential, label, now)
	if err != nil {
		return s.passkeyFailed(try, name, ip, audit.WebAuthnRegister, audit.Failure, "reason=verification_failed", now, ErrInvalidCredentials)
	}
	sealed, err := sealPasskey(s.keys.TOTP, reg.user, d)
	if err != nil {
		return err
	}
	taken, err := s.passkeyTaken(r.Context(), sealed.ID)
	if err != nil {
		s.log.Error("auth: reading user records", "err", err)
		return ErrUnavailable
	}
	if taken {
		s.recordDetail(name, ip, audit.WebAuthnRegister, audit.Denied, passkeyDetail("reason=already_registered", sealed.ID))
		return errPasskeyExists
	}
	// All accounts share one Secret of 1 MiB: refuse here, with a clear message,
	// what would make later changes of any account fail.
	size, err := store.UsersSize(r.Context(), s.users)
	if err != nil {
		s.log.Error("auth: reading user records", "err", err)
		return ErrUnavailable
	}
	if size+len(sealed.ID)+len(sealed.Data)+passkeyRecordOverhead > store.UsersBudget {
		s.log.Warn("auth: refusing a passkey: the account records are near the size the store allows", "bytes", size, "budget", store.UsersBudget)
		s.recordDetail(name, ip, audit.WebAuthnRegister, audit.Denied, passkeyDetail("reason=storage_full", sealed.ID))
		return errPasskeyRoom
	}
	// The first second factor brings the recovery codes, as TOTP enrollment does.
	var codes, hashes []string
	if reg.first {
		if codes, hashes, err = newRecoveryCodes(name); err != nil {
			return err
		}
	}
	u, err := s.users.Update(r.Context(), name, func(u *store.User) error {
		switch {
		case u.Disabled || !p.matches(*u):
			return errStale
		case reg.first && u.HasSecondFactor():
			return ErrAlreadyEnrolled
		case !reg.first && !u.HasSecondFactor():
			return errStale
		case len(u.Passkeys) >= MaxPasskeys:
			return errTooManyPasskeys
		case slices.ContainsFunc(u.Passkeys, func(k store.Passkey) bool { return k.ID == sealed.ID }):
			return errPasskeyExists
		}
		if reg.fromSession() {
			// Other password-only sessions end; this browser gets a new one.
			u.SessionEpoch++
		}
		u.Passkeys = append(u.Passkeys, sealed)
		if reg.first {
			u.RecoveryCodeHashes = hashes
		}
		return nil
	})
	if err != nil {
		return s.passkeyUpdateError(w, err, name, ip, audit.WebAuthnRegister, sealed.ID)
	}
	s.invalidate(name)
	if err := s.groups.Validate(u.Groups); err != nil {
		s.recordDetail(u.Username, ip, audit.WebAuthnRegister, audit.Denied, passkeyDetail("reason=group_not_allowed", sealed.ID))
		return ErrGroupNotAllowed
	}
	out := map[string]any{"id": sealed.ID}
	if reg.first {
		np, err := newPayload(u, stageFull, now)
		if err != nil {
			return err
		}
		np.StepUp = now.Unix()
		if err := s.setCookie(w, np, now); err != nil {
			return err
		}
		out["recoveryCodes"] = codes
	}
	if reg.p.Stage == stageEnroll {
		// The passkey completed a sign-in (first enrollment: never marks device=new).
		_ = s.signedIn(w, r, try, u, now, out)
	} else {
		try.succeed(now)
	}
	s.recordDetailAgent(u.Username, ip, audit.WebAuthnRegister, audit.Success, passkeyDetail("", sealed.ID), agentName(r.UserAgent()))
	writeJSON(w, http.StatusOK, out)
	return nil
}

// passkeyUpdateError maps the error of a change to an account's passkeys.
func (s *Service) passkeyUpdateError(w http.ResponseWriter, err error, user string, ip netip.Addr, a audit.Action, id string) error {
	var api *Error
	switch {
	case errors.Is(err, errStale), errors.Is(err, store.ErrNotFound):
		s.clearCookie(w)
		s.recordDetail(user, ip, a, audit.Denied, passkeyDetail("reason=account_changed", id))
		return ErrUnauthenticated
	case errors.Is(err, errReplaced):
		s.recordDetail(user, ip, a, audit.Denied, passkeyDetail("reason=session_replaced", id))
		return ErrUnauthenticated
	case errors.As(err, &api):
		s.recordDetail(user, ip, a, audit.Denied, passkeyDetail("reason="+api.Code, id))
		return api
	default:
		s.log.Error("auth: updating user record", "err", err)
		s.recordDetail(user, ip, a, audit.Failure, passkeyDetail("", id))
		return ErrUnavailable
	}
}

// --- management -----------------------------------------------------------

type passkeyInfo struct {
	ID         string    `json:"id"`
	Label      string    `json:"label"`
	CreatedAt  time.Time `json:"createdAt,omitzero"`
	LastUsedAt time.Time `json:"lastUsedAt,omitzero"`
	Transports []string  `json:"transports,omitempty"`
	AAGUID     string    `json:"aaguid,omitempty"`
	// Usable: it opens with this server's keys, was made for its host name
	// and is not suspected to be copied.
	Usable bool `json:"usable"`
	// Suspect: its signature counter went backwards, so it is refused.
	Suspect bool `json:"suspect,omitempty"`
	// Unverified: it never verified its user (no PIN or biometrics): it signs
	// in, but a step-up asks the authenticator to verify.
	Unverified bool `json:"unverified,omitempty"`
}

func formatAAGUID(b []byte) string {
	if len(b) != 16 || !slices.ContainsFunc(b, func(c byte) bool { return c != 0 }) {
		return ""
	}
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16])
}

// handlePasskeyList serves GET /api/auth/webauthn/credentials: the caller's own
// passkeys, without keys or credential IDs.
func (s *Service) handlePasskeyList(w http.ResponseWriter, r *http.Request) error {
	sess, err := s.Authenticate(r)
	if err != nil {
		return err
	}
	u, err := s.account(r.Context(), w, sess.p)
	if err != nil {
		return err
	}
	list := make([]passkeyInfo, 0, len(u.Passkeys))
	for _, p := range u.Passkeys {
		k, err := openPasskey(s.keys.TOTP, u, p)
		if err != nil {
			list = append(list, passkeyInfo{ID: p.ID, Label: "unreadable passkey"})
			continue
		}
		list = append(list, passkeyInfo{
			ID: p.ID, Label: k.Label, CreatedAt: k.Created, LastUsedAt: k.LastUsed, Transports: k.Transports,
			AAGUID: formatAAGUID(k.AAGUID), Usable: s.rp.wa != nil && k.RPID == s.rp.id && k.Suspect.IsZero(),
			Suspect: !k.Suspect.IsZero(), Unverified: !k.verifiedUser(),
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"available": s.rp.wa != nil, "reason": s.rp.reason, "rpId": s.rp.id, "max": MaxPasskeys,
		"totp": u.TOTP.Enabled, "recoveryCodes": len(u.RecoveryCodeHashes), "credentials": list,
	})
	return nil
}

// managePasskey is what renaming and deleting need: the full session, the
// Origin, the CSRF token and a fresh step-up.
func (s *Service) managePasskey(r *http.Request, req any) (Session, netip.Addr, time.Time, error) {
	var none Session
	now, ip := s.now(), s.ClientIP(r)
	if err := s.checkOrigin(r, false); err != nil {
		return none, ip, now, err
	}
	if err := decode(r, req, false); err != nil {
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

func (s *Service) handlePasskeyRename(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		ID    string `json:"id"`
		Label string `json:"label"`
	}
	sess, ip, _, err := s.managePasskey(r, &req)
	if err != nil {
		return err
	}
	label, ok := cleanLabel(req.Label)
	if !ok {
		return errInvalidLabel
	}
	found := ""
	_, err = s.users.Update(r.Context(), sess.Username, func(u *store.User) error {
		if u.Disabled || !sess.p.matches(*u) {
			return errStale
		}
		i := slices.IndexFunc(u.Passkeys, func(k store.Passkey) bool { return k.ID == req.ID })
		if i < 0 {
			return errPasskeyNotFound
		}
		k, err := openPasskey(s.keys.TOTP, *u, u.Passkeys[i])
		if err != nil {
			return errPasskeyNotFound
		}
		k.Label = label
		sealed, _ := sealPasskey(s.keys.TOTP, *u, k.passkeyData)
		u.Passkeys[i], found = sealed, sealed.ID
		return nil
	})
	if err != nil {
		// The ID in the request is not logged unless it named a passkey.
		return s.passkeyUpdateError(w, err, sess.Username, ip, audit.WebAuthnRename, found)
	}
	s.invalidate(sess.Username)
	s.recordDetailAgent(sess.Username, ip, audit.WebAuthnRename, audit.Success, passkeyDetail("", found), agentName(r.UserAgent()))
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}

// handlePasskeyDelete removes one of the caller's passkeys. It ends every
// other session of the account (the passkey may be gone because it was lost),
// and gives this one a new cookie. The last second factor stays when one is
// required.
func (s *Service) handlePasskeyDelete(w http.ResponseWriter, r *http.Request) error {
	var req struct {
		ID string `json:"id"`
	}
	sess, ip, now, err := s.managePasskey(r, &req)
	if err != nil {
		return err
	}
	old := sess.p
	next := old
	if next.SID, err = newSessionID(); err != nil {
		return err
	}
	// Until then every copy of the old cookie has idled out.
	until := minTime(now.Add(s.idleTimeout()+clockSkew), s.expiry(old))
	replaced, found := false, ""
	u, err := s.users.Update(r.Context(), sess.Username, func(u *store.User) error {
		if u.Disabled || !old.matches(*u) {
			return errStale
		}
		i := slices.IndexFunc(u.Passkeys, func(k store.Passkey) bool { return k.ID == req.ID })
		if i < 0 {
			return errPasskeyNotFound
		}
		found = req.ID
		u.Passkeys = slices.Delete(u.Passkeys, i, i+1)
		if s.require2FA && !u.TOTP.Enabled && len(s.usablePasskeys(*u)) == 0 {
			return ErrLastFactor
		}
		if !u.HasSecondFactor() {
			u.RecoveryCodeHashes = nil // they only stand in for a factor
		}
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
		if replaced {
			// Nothing was stored, but the old session ID is spent.
			next.Seen = now.Unix()
			if cerr := s.setCookie(w, next, now); cerr != nil {
				return cerr
			}
		}
		return s.passkeyUpdateError(w, err, sess.Username, ip, audit.WebAuthnDelete, found)
	}
	s.invalidate(sess.Username)
	next.Epoch, next.Seen = u.SessionEpoch, now.Unix()
	if err := s.setCookie(w, next, now); err != nil {
		return err
	}
	s.recordDetailAgent(sess.Username, ip, audit.WebAuthnDelete, audit.Success, passkeyDetail("", found), agentName(r.UserAgent()))
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}
