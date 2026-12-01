package auth

import (
	"errors"
	"net/http"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

type passwordRequest struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

var errSamePassword = &Error{Status: http.StatusBadRequest, Code: "same_password", Message: "the new password must differ from the current one"}

// changeTemporaryPassword is the "change password" step of a login with a
// temporary password. The cookie of that stage authenticates nothing else.
// The new password must pass the policy and differ from the temporary one.
// The login then goes on to the second factor or to enrollment.
func (s *Service) changeTemporaryPassword(w http.ResponseWriter, r *http.Request, p payload, req passwordRequest) error {
	if err := s.checkOrigin(r, true); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	if err := s.allowIP(ip, now); err != nil {
		return err
	}
	if _, err := s.pending(r, stageChangePw, now); err != nil {
		return err
	}
	release, err := s.allowUser(p.User, now)
	if err != nil {
		return err
	}
	defer release(true)
	if err := CheckPasswordPolicy(req.New); err != nil {
		return invalid("weak_password", err.Error())
	}
	u, _, ok, err := s.checkPassword(r.Context(), p.User, req.Current)
	if err != nil {
		return err
	}
	if !ok || !p.matches(u) {
		s.failed(p.User, true, ip, audit.PasswordChange, now)
		return ErrInvalidCredentials
	}
	if req.New == req.Current {
		return errSamePassword
	}
	hrelease, err := s.hashes.acquire(r.Context())
	if err != nil {
		return ErrUnavailable
	}
	hash, err := HashPassword(req.New, s.params)
	hrelease()
	if err != nil {
		return err
	}
	u, err = s.users.Update(r.Context(), p.User, func(cur *store.User) error {
		if cur.Disabled || !p.matches(*cur) || !cur.MustChangePassword {
			return errStale
		}
		cur.PasswordHash = hash
		cur.MustChangePassword = false
		// Other cookies of the account, this stage's included, end.
		cur.SessionEpoch++
		return nil
	})
	if errors.Is(err, store.ErrNotFound) {
		err = errStale
	}
	if err != nil {
		return s.codeError(w, err, p.User, ip, audit.PasswordChange, now)
	}
	s.invalidate(p.User)
	if err := s.groups.Validate(u.Groups); err != nil {
		s.record(u.Username, ip, audit.PasswordChange, audit.Denied)
		return ErrGroupNotAllowed
	}
	st, next := s.afterPassword(u)
	if st == stageFull {
		// Without a required factor this step still goes on to enrollment, as
		// it did before passkeys.
		st, next = stageEnroll, "enroll_totp"
	}
	np, err := newPayload(u, st, now)
	if err != nil {
		return err
	}
	if err := s.setCookie(w, np, now); err != nil {
		return err
	}
	s.record(u.Username, ip, audit.PasswordChange, audit.Success)
	s.writeNext(w, u, st, next)
	return nil
}

// handlePassword serves POST /api/auth/password: a signed-in user changes
// their own password, proving the current one. Every session of the account
// ends, this one too, so a stolen session or password stops working at once.
func (s *Service) handlePassword(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, false); err != nil {
		return err
	}
	var req passwordRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	if p, err := s.readCookie(r); err == nil && p.Stage == stageChangePw {
		return s.changeTemporaryPassword(w, r, p, req)
	}
	sess, err := s.Authenticate(r)
	if err != nil {
		return err
	}
	if err := s.csrfMatches(r, sess.p.SID); err != nil {
		return err
	}
	if err := CheckPasswordPolicy(req.New); err != nil {
		return invalid("weak_password", err.Error())
	}
	now, ip := s.now(), s.ClientIP(r)
	if err := s.allowIP(ip, now); err != nil {
		return err
	}
	release, err := s.allowUser(sess.Username, now)
	if err != nil {
		return err
	}
	defer release(true)
	u, _, ok, err := s.checkPassword(r.Context(), sess.Username, req.Current)
	if err != nil {
		return err
	}
	if !ok || !sess.p.matches(u) {
		s.failed(sess.Username, true, ip, audit.PasswordChange, now)
		return ErrInvalidCredentials
	}
	if req.New == req.Current {
		return errSamePassword
	}
	hrelease, err := s.hashes.acquire(r.Context())
	if err != nil {
		return ErrUnavailable
	}
	hash, err := HashPassword(req.New, s.params)
	hrelease()
	if err != nil {
		return err
	}
	_, err = s.users.Update(r.Context(), sess.Username, func(cur *store.User) error {
		if !sess.p.matches(*cur) {
			return errStale // the account changed, or its sessions ended, meanwhile
		}
		cur.PasswordHash = hash
		cur.SessionEpoch++
		return nil
	})
	s.invalidate(sess.Username)
	switch {
	case errors.Is(err, errStale), errors.Is(err, store.ErrNotFound):
		s.record(sess.Username, ip, audit.PasswordChange, audit.Denied)
		return ErrUnauthenticated
	case err != nil:
		s.log.Error("auth: changing password", "err", err)
		s.record(sess.Username, ip, audit.PasswordChange, audit.Failure)
		return ErrUnavailable
	}
	s.userLim.success(sess.Username)
	s.record(sess.Username, ip, audit.PasswordChange, audit.Success)
	s.clearCookie(w)
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}
