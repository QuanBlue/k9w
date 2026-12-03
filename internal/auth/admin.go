package auth

import (
	"crypto/rand"
	"errors"
	"github.com/QuanBlue/k9w/internal/kube"
	"math/big"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// AdminGroup and AppAdminGroup are the groups whose members administer k9w
// (/api/admin/: accounts, settings, clusters, backups). k9w:admin is also admin
// on every cluster whose access table does not say otherwise; k9w:app-admin
// gets its cluster rights from the access tables only (kube.IsAppAdmin).
const (
	AdminGroup    = kube.AdminGroup
	AppAdminGroup = kube.AppAdminGroup
)

// AdminStepUpWindow is how recent the two-factor verification must be for an account
// change: shorter than the general StepUpWindow, since these changes hand out
// access.
const AdminStepUpWindow = 5 * time.Minute

// Errors of the admin API.
var (
	ErrAdminRequired   = &Error{Status: http.StatusForbidden, Code: "admin_required", Message: "only members of " + AdminGroup + " or " + AppAdminGroup + " can manage accounts"}
	errUserNotFound    = &Error{Status: http.StatusNotFound, Code: "user_not_found", Message: "no such user"}
	errUserExists      = &Error{Status: http.StatusConflict, Code: "user_exists", Message: "a user with this name already exists"}
	errSelfChange      = &Error{Status: http.StatusConflict, Code: "self_change", Message: "you cannot change your own account here; ask another admin"}
	errNothingToChange = &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "nothing to change"}
)

func invalid(code, msg string) *Error {
	return &Error{Status: http.StatusBadRequest, Code: code, Message: msg}
}

// AdminUser is an account as the admin API shows it: never a hash or a secret.
type AdminUser struct {
	Username string   `json:"username"`
	Groups   []string `json:"groups"`
	TOTP     bool     `json:"totp"`
	// Passkeys is how many passkeys the account has registered.
	Passkeys      int  `json:"passkeys"`
	RecoveryCodes int  `json:"recoveryCodes"`
	Disabled      bool `json:"disabled"`
	// MustChangePassword: the account still has the temporary password.
	MustChangePassword bool `json:"mustChangePassword,omitempty"`
	// Self marks the caller's own account, which the API does not change.
	Self bool `json:"self,omitempty"`
}

func adminUser(u store.User, self string) AdminUser {
	g := slices.Clone(u.Groups)
	if g == nil {
		g = []string{}
	}
	return AdminUser{Username: u.Username, Groups: g, TOTP: u.TOTP.Enabled, Passkeys: len(u.Passkeys), RecoveryCodes: len(u.RecoveryCodeHashes), Disabled: u.Disabled, MustChangePassword: u.MustChangePassword, Self: u.Username == self}
}

// AdminHandler serves the account administration API. Mount it at
// "/api/admin/". Every route needs a full session in AdminGroup; changes also
// need the Origin, the CSRF token and a two-factor step-up within AdminStepUpWindow.
//
//	GET    /api/admin/users                        accounts and the group allowlist
//	POST   /api/admin/users                        {username, groups, password?} -> user and, if generated, a one-time password
//	PATCH  /api/admin/users/{name}                 {groups?, disabled?}
//	DELETE /api/admin/users/{name}
//	POST   /api/admin/users/{name}/reset-password  {password?} -> a one-time password if generated
//	POST   /api/admin/users/{name}/reset-2fa
//	POST   /api/admin/users/{name}/revoke-sessions
//	POST   /api/admin/users/{name}/unlock           clear the sign-in waits of the name
//	GET    /api/admin/signin                       accounts that wait to sign in, the untrusted-proxy warning
//
// An admin cannot change their own account here, which also means the caller,
// an enabled admin, always remains: no change can leave the server without one.
func (s *Service) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /api/admin/users", s.admin(false, s.adminList))
	mux.Handle("GET /api/admin/signin", s.admin(false, s.adminSignIn))
	mux.Handle("POST /api/admin/users", s.admin(true, s.adminCreate))
	mux.Handle("PATCH /api/admin/users/{name}", s.admin(true, s.adminPatch))
	mux.Handle("DELETE /api/admin/users/{name}", s.admin(true, s.adminDelete))
	mux.Handle("POST /api/admin/users/{name}/{op}", s.admin(true, s.adminOp))
	mux.Handle("/api/admin/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { WriteError(w, errNotFound) }))
	return mux
}

type adminFunc func(w http.ResponseWriter, r *http.Request, sess Session) error

// AdminOnly guards an admin API handler outside this package with the same
// checks as the account API: a session in k9w:admin, and for writes the
// Origin, the CSRF token, a JSON body (if any, at most 64 KiB) and a TOTP
// step-up within AdminStepUpWindow. An error h returns is written with
// WriteError.
func (s *Service) AdminOnly(write bool, h func(w http.ResponseWriter, r *http.Request, sess Session) error) http.Handler {
	return s.admin(write, h)
}

// AdminOnlyBody is AdminOnly for a write whose JSON body may be up to maxBody
// bytes (a configuration document), with every other check unchanged.
func (s *Service) AdminOnlyBody(maxBody int64, h func(w http.ResponseWriter, r *http.Request, sess Session) error) http.Handler {
	return s.adminWith(adminMode{write: true, stepUp: true, maxBody: maxBody}, h)
}

// AdminAction guards a request that changes nothing stored but still must
// not be sent by another site (a connectivity check that spends tokens): the
// write checks of AdminOnly without the two-factor step-up.
func (s *Service) AdminAction(h func(w http.ResponseWriter, r *http.Request, sess Session) error) http.Handler {
	return s.adminWith(adminMode{write: true, maxBody: maxAuthBody}, h)
}

// AdminActionBody is AdminAction for a request body of up to maxBody bytes
// (a kubeconfig).
func (s *Service) AdminActionBody(maxBody int64, h func(w http.ResponseWriter, r *http.Request, sess Session) error) http.Handler {
	return s.adminWith(adminMode{write: true, maxBody: maxBody}, h)
}

// AdminUpload is AdminOnly for a write whose body is a multipart/form-data
// upload of up to maxBody bytes (a backup file), with every other check
// unchanged: the session in k9w:admin, the Origin, the CSRF token and the
// step-up within AdminStepUpWindow. The handler reads the parts itself.
func (s *Service) AdminUpload(maxBody int64, h func(w http.ResponseWriter, r *http.Request, sess Session) error) http.Handler {
	return s.adminWith(adminMode{write: true, stepUp: true, maxBody: maxBody, multipart: true}, h)
}

// adminMode is what adminCheck requires besides the admin group.
type adminMode struct {
	write, stepUp bool
	maxBody       int64
	// multipart takes a multipart/form-data body instead of JSON.
	multipart bool
}

func (s *Service) admin(write bool, h adminFunc) http.Handler {
	return s.adminWith(adminMode{write: write, stepUp: write, maxBody: maxAuthBody}, h)
}

func (s *Service) adminWith(m adminMode, h adminFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if err := s.adminCheck(w, r, m, h); err != nil {
			WriteError(w, err)
		}
	})
}

func (s *Service) adminCheck(w http.ResponseWriter, r *http.Request, m adminMode, h adminFunc) error {
	sess, err := s.Authenticate(r)
	if err != nil {
		return err
	}
	if !kube.IsAppAdmin(sess.Groups) {
		if m.write {
			s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.ClientIP(r), Action: audit.FeatureDenied, Resource: "users", Name: nameOrEmpty(r.PathValue("name")), Outcome: audit.Denied})
		}
		return ErrAdminRequired
	}
	if m.write {
		if err := s.checkOrigin(r, false); err != nil {
			return err
		}
		if err := s.csrfMatches(r, sess.p.SID); err != nil {
			return err
		}
		if m.multipart {
			if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "multipart/form-data" {
				return errMultipartType
			}
		} else if r.ContentLength != 0 || r.Header.Get("Content-Type") != "" {
			if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
				return errContentType
			}
		}
		r.Body = http.MaxBytesReader(w, r.Body, m.maxBody)
	}
	if m.stepUp {
		if err := s.checkAdminStepUp(sess); err != nil {
			return err
		}
	}
	return h(w, r, sess)
}

// CheckAdminStepUp is for a handler that needs the step-up only in some cases
// (a request that uses a stored key or credential, but not one that carries its
// own): ErrStepUpRequired unless sess verified a TOTP code within
// AdminStepUpWindow.
func (s *Service) CheckAdminStepUp(sess Session) error { return s.checkAdminStepUp(sess) }

// checkAdminStepUp is CheckStepUp with the shorter AdminStepUpWindow.
func (s *Service) checkAdminStepUp(sess Session) error {
	if err := s.CheckStepUp(sess); err != nil {
		return err
	}
	if !s.now().Before(unixTime(sess.p.StepUp).Add(AdminStepUpWindow)) {
		return ErrStepUpRequired
	}
	return nil
}

func nameOrEmpty(name string) string {
	if store.ValidateUsername(name) != nil {
		return ""
	}
	return name
}

func (s *Service) adminRecord(r *http.Request, sess Session, a audit.Action, name string, err error) {
	o := audit.Success
	if err != nil {
		o = audit.Failure
	}
	s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.ClientIP(r), Action: a, Resource: "users", Name: nameOrEmpty(name), Outcome: o})
}

func (s *Service) adminList(w http.ResponseWriter, r *http.Request, sess Session) error {
	us, err := s.users.List(r.Context())
	if err != nil {
		s.log.Error("admin: listing users", "err", err)
		return ErrUnavailable
	}
	out := make([]AdminUser, 0, len(us))
	for _, u := range us {
		out = append(out, adminUser(u, sess.Username))
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out, "groups": s.groups.Allowed(), "adminGroup": AdminGroup})
	return nil
}

func (s *Service) checkGroups(groups []string) error {
	if len(groups) == 0 {
		return invalid("invalid_groups", "pick at least one group")
	}
	if err := s.groups.Validate(groups); err != nil {
		return invalid("invalid_groups", err.Error())
	}
	return nil
}

type createRequest struct {
	Username string   `json:"username"`
	Groups   []string `json:"groups"`
	// Password is optional: an admin who types one chooses it; without it the
	// server generates a temporary password. Either way the user must change
	// it at the first login.
	Password string `json:"password,omitempty"`
}

func (s *Service) adminCreate(w http.ResponseWriter, r *http.Request, sess Session) error {
	var req createRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	u, pw, err := s.create(r, req)
	s.adminRecord(r, sess, audit.UserAdd, req.Username, err)
	if err != nil {
		return err
	}
	// The response carries the only copy of a generated password.
	out := map[string]any{"user": adminUser(u, ""), "generated": pw != ""}
	if pw != "" {
		out["password"] = pw
	}
	writeJSON(w, http.StatusCreated, out)
	return nil
}

func (s *Service) create(r *http.Request, req createRequest) (store.User, string, error) {
	if err := store.ValidateUsername(req.Username); err != nil {
		return store.User{}, "", invalid("invalid_username", strings.TrimPrefix(err.Error(), "store: invalid username: "))
	}
	if err := s.checkGroups(req.Groups); err != nil {
		return store.User{}, "", err
	}
	pw, hash, err := s.tempPassword(r, req.Password)
	if err != nil {
		return store.User{}, "", err
	}
	u := store.User{Username: req.Username, PasswordHash: hash, Groups: req.Groups, MustChangePassword: true, SessionEpoch: 1}
	// The allowlist is checked again where the record is written, under the
	// lock of the groups API: a group deleted meanwhile must not be given.
	s.groupsMu.Lock()
	defer s.groupsMu.Unlock()
	if err := s.checkGroups(req.Groups); err != nil {
		return store.User{}, "", err
	}
	switch err := s.users.Create(r.Context(), u); {
	case errors.Is(err, store.ErrExists):
		return store.User{}, "", errUserExists
	case err != nil:
		s.log.Error("admin: creating user", "err", err)
		return store.User{}, "", storeError(err)
	}
	s.invalidate(u.Username)
	return u, pw, nil
}

type patchRequest struct {
	Groups   []string `json:"groups,omitempty"`
	Disabled *bool    `json:"disabled,omitempty"`
}

func (s *Service) adminPatch(w http.ResponseWriter, r *http.Request, sess Session) error {
	name := r.PathValue("name")
	var req patchRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	if req.Groups == nil && req.Disabled == nil {
		return errNothingToChange
	}
	action := audit.UserGroups
	if req.Groups == nil {
		action = audit.UserEnable
		if *req.Disabled {
			action = audit.UserDisable
		}
	}
	u, err := s.patch(r, sess, name, req)
	s.adminRecord(r, sess, action, name, err)
	if err != nil {
		return err
	}
	if req.Disabled != nil && *req.Disabled {
		s.accountEnded(r.Context(), name)
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": adminUser(u, sess.Username)})
	return nil
}

func (s *Service) patch(r *http.Request, sess Session, name string, req patchRequest) (store.User, error) {
	if name == sess.Username {
		return store.User{}, errSelfChange
	}
	if req.Groups != nil {
		// Checked and written under the lock of the groups API, so that a
		// group deleted meanwhile is not given.
		s.groupsMu.Lock()
		defer s.groupsMu.Unlock()
		if err := s.checkGroups(req.Groups); err != nil {
			return store.User{}, err
		}
	}
	return s.update(r, name, func(u *store.User) {
		end := false
		if req.Groups != nil && !slices.Equal(u.Groups, req.Groups) {
			// Watches are keyed by identity: a new set of groups needs a new session.
			u.Groups = slices.Clone(req.Groups)
			end = true
		}
		if req.Disabled != nil && *req.Disabled != u.Disabled {
			u.Disabled = *req.Disabled
			end = end || u.Disabled
		}
		if end {
			u.SessionEpoch++
		}
	})
}

func (s *Service) adminDelete(w http.ResponseWriter, r *http.Request, sess Session) error {
	name := r.PathValue("name")
	err := s.delete(r, sess, name)
	s.adminRecord(r, sess, audit.UserDelete, name, err)
	if err != nil {
		return err
	}
	w.WriteHeader(http.StatusNoContent)
	return nil
}

func (s *Service) delete(r *http.Request, sess Session, name string) error {
	if name == sess.Username {
		return errSelfChange
	}
	err := s.users.Delete(r.Context(), name)
	s.invalidate(name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return errUserNotFound
	case err != nil:
		s.log.Error("admin: deleting user", "err", err)
		return ErrUnavailable
	}
	return nil
}

var adminOps = map[string]audit.Action{
	"reset-password":  audit.UserPasswd,
	"reset-2fa":       audit.UserReset2FA,
	"revoke-sessions": audit.UserRevoke,
	"unlock":          audit.UserUnlock,
}

func (s *Service) adminOp(w http.ResponseWriter, r *http.Request, sess Session) error {
	name, op := r.PathValue("name"), r.PathValue("op")
	action, ok := adminOps[op]
	if !ok {
		return errNotFound
	}
	var body struct {
		Password string `json:"password,omitempty"`
	}
	if err := decode(r, &body, true); err != nil {
		return err
	}
	if body.Password != "" && op != "reset-password" {
		return errBadRequest
	}
	var pw string
	u, err := func() (store.User, error) {
		if op == "unlock" {
			// Allowed on the own account too: it changes nothing but waits.
			if err := s.Unlock(r.Context(), name); err != nil {
				s.log.Error("admin: clearing sign-in waits", "err", err)
				return store.User{}, ErrUnavailable
			}
			u, err := s.users.Get(r.Context(), name)
			if err != nil {
				return store.User{}, errUserNotFound
			}
			return u, nil
		}
		if name == sess.Username {
			return store.User{}, errSelfChange
		}
		switch op {
		case "reset-password":
			p, hash, err := s.tempPassword(r, body.Password)
			if err != nil {
				return store.User{}, err
			}
			pw = p
			return s.update(r, name, func(u *store.User) {
				u.PasswordHash = hash
				u.MustChangePassword = true
				u.SessionEpoch++
			})
		case "reset-2fa":
			return s.update(r, name, func(u *store.User) {
				removeSecondFactors(u)
				u.SessionEpoch++
			})
		default:
			return s.update(r, name, func(u *store.User) { u.SessionEpoch++ })
		}
	}()
	s.adminRecord(r, sess, action, name, err)
	if err != nil {
		return err
	}
	if op == "reset-2fa" || op == "revoke-sessions" {
		s.accountEnded(r.Context(), name)
	}
	if op == "reset-2fa" || op == "reset-password" {
		// A new password or new factors prove the owner again: the waits go.
		s.clearDelays(r.Context(), name)
	}
	out := map[string]any{"user": adminUser(u, sess.Username)}
	if op == "reset-password" {
		out["generated"] = pw != ""
	}
	if pw != "" {
		out["password"] = pw
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// update applies fn to a stored user and drops the cached copy, so that the
// change (an epoch bump ends the user's sessions) applies at once here.
func (s *Service) update(r *http.Request, name string, fn func(*store.User)) (store.User, error) {
	u, err := s.users.Update(r.Context(), name, func(u *store.User) error { fn(u); return nil })
	s.invalidate(name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return store.User{}, errUserNotFound
	case err != nil:
		s.log.Error("admin: updating user", "err", err)
		return store.User{}, ErrUnavailable
	}
	return u, nil
}

// passwordAlphabet has no look-alikes (0/O, 1/l/I), so a password read aloud
// or copied by hand comes through.
const passwordAlphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"

// TempPassword returns a random password of four groups of five characters
// (about 116 bits) joined by dashes.
func TempPassword() (string, error) {
	var b strings.Builder
	max := big.NewInt(int64(len(passwordAlphabet)))
	for i := range 20 {
		if i > 0 && i%5 == 0 {
			b.WriteByte('-')
		}
		n, err := rand.Int(rand.Reader, max)
		if err != nil {
			return "", err
		}
		b.WriteByte(passwordAlphabet[n.Int64()])
	}
	return b.String(), nil
}

// tempPassword hashes the password an admin typed, or generates one. It
// returns the password only when it was generated (the admin has no other
// way to learn it). The hash goes through the limiter that bounds argon2 memory.
func (s *Service) tempPassword(r *http.Request, typed string) (pw, hash string, err error) {
	secret := typed
	if typed != "" {
		if err := CheckPasswordPolicy(typed); err != nil {
			return "", "", invalid("weak_password", err.Error())
		}
	} else {
		if secret, err = TempPassword(); err != nil {
			return "", "", err
		}
		pw = secret
	}
	release, err := s.hashes.acquire(r.Context(), hashClass{client: hashClient(s.ClientIP(r)), prio: true})
	if err != nil {
		return "", "", busy()
	}
	defer release()
	if hash, err = HashPassword(secret, s.params); err != nil {
		return "", "", err
	}
	return pw, hash, nil
}
