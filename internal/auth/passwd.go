package auth

import (
	"errors"
	"net/http"

	"github.com/QuanBlue/w9s/internal/audit"
	"github.com/QuanBlue/w9s/internal/store"
)

type passwordRequest struct {
	Current string `json:"current"`
	New     string `json:"new"`
}

var errSamePassword = &Error{Status: http.StatusBadRequest, Code: "same_password", Message: "the new password must differ from the current one"}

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
