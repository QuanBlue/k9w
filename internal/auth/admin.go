package auth

import (
	"context"
	"errors"
	"github.com/QuanBlue/k9w/internal/kube"
	"mime"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// AdminGroup (k9w:super-admin) is the group whose members administer k9w
// (/api/admin/: accounts, settings, clusters, backups). It is also admin on
// every cluster whose access table does not say otherwise. The k9w cluster
// admins of the access tables use the Scoped routes (guard_admin.go).
const AdminGroup = kube.AdminGroup

// AdminStepUpWindow is how recent the two-factor verification must be for an account
// change: shorter than the general StepUpWindow, since these changes hand out
// access.
const AdminStepUpWindow = 5 * time.Minute

// Errors of the admin API.
var (
	ErrAdminRequired = &Error{Status: http.StatusForbidden, Code: "admin_required", Message: "only members of " + AdminGroup + " can do this"}
	// errScopedRequired refuses a Scoped route to an account that is neither a
	// super-admin nor the k9w cluster admin of a cluster.
	errScopedRequired  = &Error{Status: http.StatusForbidden, Code: "admin_required", Message: "only members of " + AdminGroup + " and the cluster admins of a cluster can do this"}
	errUserNotFound    = &Error{Status: http.StatusNotFound, Code: "user_not_found", Message: "no such user"}
	errUserExists      = &Error{Status: http.StatusConflict, Code: "user_exists", Message: "a user with this name already exists"}
	errSelfChange      = &Error{Status: http.StatusConflict, Code: "self_change", Message: "you cannot change your own account here; ask another admin"}
	errNothingToChange = &Error{Status: http.StatusBadRequest, Code: "bad_request", Message: "nothing to change"}
	// ErrClusterAdminRequired refuses an account change that only a member of
	// AdminGroup may make (see guardAccount).
	ErrClusterAdminRequired = &Error{Status: http.StatusForbidden, Code: "cluster_admin_required", Message: "only members of " + AdminGroup + " can change this account: it has, or would get, rights outside the clusters you administer, or rights a cluster admin cannot give"}
	// errGroupsSuperOnly refuses a change of an account's groups by a cluster
	// admin: a group's rows reach every cluster.
	errGroupsSuperOnly = &Error{Status: http.StatusForbidden, Code: "cluster_admin_required", Message: "only members of " + AdminGroup + " can give or change groups; a cluster admin gives access with rows of the access table"}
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
	Passkeys int `json:"passkeys"`
	// SuspectPasskeys is how many are refused because they may have been copied.
	SuspectPasskeys int  `json:"suspectPasskeys,omitempty"`
	RecoveryCodes   int  `json:"recoveryCodes"`
	Disabled        bool `json:"disabled"`
	// MustChangePassword: the account still has the temporary password.
	MustChangePassword bool `json:"mustChangePassword,omitempty"`
	// LinkExpiresAt: the account has no password yet, only a one-time
	// enrollment link that works until then (it may have passed).
	LinkExpiresAt *time.Time `json:"linkExpiresAt,omitempty"`
	// Self marks the caller's own account, which the API does not change.
	Self bool `json:"self,omitempty"`
	// Locked: the caller is a cluster admin who may not change the account (it has
	// rights outside their clusters, or rights they cannot give), so every
	// change of it is refused (only in the list).
	Locked bool `json:"locked,omitempty"`
}

func adminUser(u store.User, self string) AdminUser {
	g := slices.Clone(u.Groups)
	if g == nil {
		g = []string{}
	}
	var link *time.Time
	if u.Enroll != nil {
		t := u.Enroll.Expires
		link = &t
	}
	return AdminUser{LinkExpiresAt: link, Username: u.Username, Groups: g, TOTP: u.TOTP.Enabled, Passkeys: len(u.Passkeys), RecoveryCodes: len(u.RecoveryCodeHashes), Disabled: u.Disabled, MustChangePassword: u.MustChangePassword, Self: u.Username == self}
}

// AdminHandler serves the account administration API. Mount it at
// "/api/admin/". Every route needs a full session in AdminGroup; changes also
// need the Origin, the CSRF token and a two-factor step-up within AdminStepUpWindow.
//
//	GET    /api/admin/users                        accounts and the group allowlist
//	POST   /api/admin/users                        {username, groups} -> user and a one-time enrollment link
//	PATCH  /api/admin/users/{name}                 {groups?, disabled?}
//	DELETE /api/admin/users/{name}
//	POST   /api/admin/users/{name}/reset-password  -> a one-time link to choose a new password
//	POST   /api/admin/users/{name}/reset-2fa
//	POST   /api/admin/users/{name}/revoke-sessions
//	POST   /api/admin/users/{name}/unlock           clear the sign-in waits of the name
//	GET    /api/admin/signin                       accounts that wait to sign in, the untrusted-proxy warning
//
// An admin cannot change their own account here, which also means the caller,
// an enabled admin, always remains: no change can leave the server without one.
// The k9w cluster admins of the access tables use the user routes too, for the
// accounts whose every right is one they could give on their clusters
// (guardAccount): they see only the accounts with rights on their clusters,
// create accounts without groups with a row on one of their clusters, and
// never change groups.
func (s *Service) AdminHandler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET /api/admin/users", s.scoped(false, s.adminList))
	mux.Handle("GET /api/admin/signin", s.admin(false, s.adminSignIn))
	mux.Handle("POST /api/admin/users", s.scoped(true, s.adminCreate))
	mux.Handle("PATCH /api/admin/users/{name}", s.scoped(true, s.adminPatch))
	mux.Handle("DELETE /api/admin/users/{name}", s.scoped(true, s.adminDelete))
	mux.Handle("POST /api/admin/users/{name}/{op}", s.scoped(true, s.adminOp))
	mux.Handle("/api/admin/", http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { WriteError(w, errNotFound) }))
	return mux
}

type adminFunc func(w http.ResponseWriter, r *http.Request, sess Session) error

// AdminOnly guards an admin API handler outside this package with the same
// checks as the account API: a session in k9w:super-admin, and for writes the
// Origin, the CSRF token, a JSON body (if any, at most 64 KiB) and a TOTP
// step-up within AdminStepUpWindow. An error h returns is written with
// WriteError.
func (s *Service) AdminOnly(write bool, h func(w http.ResponseWriter, r *http.Request, sess Session) error) http.Handler {
	return s.admin(write, h)
}

// Scoped is AdminOnly for a route the k9w cluster admins of the access tables
// may call too: the handler limits what they do to their clusters (ScopeOf).
func (s *Service) Scoped(write bool, h func(w http.ResponseWriter, r *http.Request, sess Session) error) http.Handler {
	return s.scoped(write, h)
}

// ScopedBody is AdminOnlyBody for a Scoped route.
func (s *Service) ScopedBody(maxBody int64, h func(w http.ResponseWriter, r *http.Request, sess Session) error) http.Handler {
	return s.adminWith(adminMode{write: true, stepUp: true, maxBody: maxBody, scoped: true}, h)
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

// ScopedAction is AdminAction for a Scoped route: super-admins and k9w cluster
// admins (for their clusters), with CSRF/Origin checks and no step-up.
func (s *Service) ScopedAction(h func(w http.ResponseWriter, r *http.Request, sess Session) error) http.Handler {
	return s.adminWith(adminMode{write: true, maxBody: maxAuthBody, scoped: true}, h)
}

// AdminActionBody is AdminAction for a request body of up to maxBody bytes
// (a kubeconfig).
func (s *Service) AdminActionBody(maxBody int64, h func(w http.ResponseWriter, r *http.Request, sess Session) error) http.Handler {
	return s.adminWith(adminMode{write: true, maxBody: maxBody}, h)
}

// AdminUpload is AdminOnly for a write whose body is a multipart/form-data
// upload of up to maxBody bytes (a backup file), with every other check
// unchanged: the session in k9w:super-admin, the Origin, the CSRF token and the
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
	// scoped lets the k9w cluster admins of the access tables in (Scoped).
	scoped bool
}

func (s *Service) admin(write bool, h adminFunc) http.Handler {
	return s.adminWith(adminMode{write: write, stepUp: write, maxBody: maxAuthBody}, h)
}

func (s *Service) scoped(write bool, h adminFunc) http.Handler {
	return s.adminWith(adminMode{write: write, stepUp: write, maxBody: maxAuthBody, scoped: true}, h)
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
	sc := Scope{Super: IsSuperAdmin(sess)}
	if !sc.Super && m.scoped {
		sc = s.scopeOf(r.Context(), sess)
	}
	if !sc.Any() {
		if m.write {
			s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.ClientIP(r), Action: audit.FeatureDenied, Resource: "users", Name: nameOrEmpty(r.PathValue("name")), Outcome: audit.Denied})
		}
		if m.scoped {
			return errScopedRequired
		}
		return ErrAdminRequired
	}
	r = r.WithContext(context.WithValue(r.Context(), scopeKey{}, sc))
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
	o, detail := outcomeOf(err)
	s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.ClientIP(r), Action: a, Resource: "users", Name: nameOrEmpty(name), Outcome: o, Detail: detail})
}

func (s *Service) adminList(w http.ResponseWriter, r *http.Request, sess Session) error {
	us, err := s.users.List(r.Context())
	if err != nil {
		s.log.Error("admin: listing users", "err", err)
		return ErrUnavailable
	}
	sc := ScopeOf(r)
	out := make([]AdminUser, 0, len(us))
	if sc.Super {
		for _, u := range us {
			a := adminUser(u, sess.Username)
			a.SuspectPasskeys = s.passkeyStats(u).suspect
			out = append(out, a)
		}
		writeJSON(w, http.StatusOK, map[string]any{"users": out, "groups": s.groups.Allowed(), "adminGroup": AdminGroup, "lockedGroups": []string{}, "scope": sc})
		return nil
	}
	// A cluster admin sees the accounts with rights on its clusters, not the
	// super-admins (every table gives them a row), and no group: it gives none.
	holds := s.rightsCheck(r.Context())
	for _, u := range us {
		rights := holds(u.Username, u.Groups)
		if kube.IsSuperAdmin(u.Groups) || !rights.Touches(sc.Clusters) {
			continue
		}
		a := adminUser(u, sess.Username)
		a.SuspectPasskeys = s.passkeyStats(u).suspect
		a.Locked = !manages(sc, u.Groups, rights)
		out = append(out, a)
	}
	writeJSON(w, http.StatusOK, map[string]any{"users": out, "groups": []string{}, "adminGroup": AdminGroup, "lockedGroups": []string{}, "scope": sc})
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
	// Access, when set, gives the new account a row in one access table. A
	// cluster admin must send it, for a cluster it administers, and no groups.
	Access *NewAccess `json:"access,omitempty"`
	// Password was the initial password of older releases: it is refused
	// with an explanation.
	Password string `json:"password,omitempty"`
}

// errNoInitialPassword answers an API client that still sends one.
var errNoInitialPassword = &Error{Status: http.StatusBadRequest, Code: "password_not_accepted", Message: "k9w no longer takes a password for an account: it answers with a one-time enrollment link (enroll.url) for the user to choose their own"}

type enrollLinkOut struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
}

// NewAccess is the access-table row of a new account: a role in some
// namespaces of one cluster (an empty list: all namespaces).
type NewAccess struct {
	Cluster    string   `json:"cluster"`
	Role       string   `json:"role"`
	Namespaces []string `json:"namespaces"`
}

// AssignFunc adds the row of a new account to the access table of a cluster,
// as sess (a cluster admin's change is limited to what it may give). The app
// sets it (SetAssign); nil: Access is refused.
type AssignFunc func(r *http.Request, sess Session, username string, a NewAccess) error

// SetAssign sets how a new account gets its access row. Call it before serving.
func (s *Service) SetAssign(fn AssignFunc) { s.assign = fn }

// validCluster reports whether id can name a cluster in an audit note.
func validCluster(id string) bool {
	return id != "" && len(id) <= 63 && kube.ValidNamespace(id)
}

var errNoAssign = invalid("bad_request", "this server cannot give access to clusters here")

func (s *Service) adminCreate(w http.ResponseWriter, r *http.Request, sess Session) error {
	var req createRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	u, link, err := s.create(r, sess, req)
	if err == nil && req.Access != nil {
		if err = s.assign(r, sess, req.Username, *req.Access); err != nil {
			// The account without its row is of no use, and a cluster admin
			// could not see or delete it: it goes.
			if derr := s.users.Delete(r.Context(), req.Username); derr != nil && !errors.Is(derr, store.ErrNotFound) {
				s.log.Error("admin: removing an account whose access could not be given", "err", derr)
			}
			s.invalidate(req.Username)
		}
	}
	detail := ""
	if req.Access != nil && validCluster(req.Access.Cluster) {
		detail = "cluster=" + req.Access.Cluster
	}
	o, d := outcomeOf(err)
	if d != "" {
		detail = strings.TrimSpace(d + " " + detail)
	}
	s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.ClientIP(r), Action: audit.UserAdd, Resource: "users", Name: nameOrEmpty(req.Username), Outcome: o, Detail: detail})
	if err != nil {
		return err
	}
	// The response carries the only copy of the link.
	writeJSON(w, http.StatusCreated, map[string]any{"user": adminUser(u, ""), "enroll": link})
	return nil
}

func (s *Service) create(r *http.Request, sess Session, req createRequest) (store.User, enrollLinkOut, error) {
	var none enrollLinkOut
	if err := store.ValidateUsername(req.Username); err != nil {
		return store.User{}, none, invalid("invalid_username", strings.TrimPrefix(err.Error(), "store: invalid username: "))
	}
	if req.Password != "" {
		return store.User{}, none, errNoInitialPassword
	}
	sc := ScopeOf(r)
	if !sc.Super {
		switch {
		case len(req.Groups) > 0:
			return store.User{}, none, errGroupsSuperOnly
		case req.Access == nil:
			return store.User{}, none, invalid("access_required", "give the new account a role on a cluster you administer (access)")
		case !sc.Has(req.Access.Cluster):
			return store.User{}, none, ErrClusterAdminRequired
		}
	}
	if req.Access != nil && s.assign == nil {
		return store.User{}, none, errNoAssign
	}
	if sc.Super || len(req.Groups) > 0 {
		if err := s.checkGroups(req.Groups); err != nil {
			return store.User{}, none, err
		}
	}
	if req.Groups == nil {
		req.Groups = []string{}
	}
	token, link, err := NewEnrollLink(req.Username, s.now())
	if err != nil {
		return store.User{}, none, err
	}
	u := store.User{Username: req.Username, Groups: req.Groups, Enroll: link, SessionEpoch: 1}
	// The allowlist is checked again where the record is written, under the
	// lock of the groups API: a group deleted meanwhile must not be given.
	s.groupsMu.Lock()
	defer s.groupsMu.Unlock()
	if len(req.Groups) > 0 {
		if err := s.checkGroups(req.Groups); err != nil {
			return store.User{}, none, err
		}
	}
	// The name counts too: an access table may already name it. A cluster
	// admin makes only accounts that no table names yet.
	if !sc.Super {
		if rights := s.rightsCheck(r.Context())(req.Username, nil); rights.Unknown || len(rights.Clusters) > 0 {
			return store.User{}, none, ErrClusterAdminRequired
		}
	}
	switch err := s.users.Create(r.Context(), u); {
	case errors.Is(err, store.ErrExists):
		return store.User{}, none, errUserExists
	case err != nil:
		s.log.Error("admin: creating user", "err", err)
		return store.User{}, none, storeError(err)
	}
	s.invalidate(u.Username)
	return u, s.linkOut(token, link), nil
}

func (s *Service) linkOut(token string, link *store.EnrollLink) enrollLinkOut {
	base := s.origin
	if s.cookiePath != "/" {
		base += s.cookiePath
	}
	return enrollLinkOut{URL: EnrollURL(base, token), ExpiresAt: link.Expires}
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
	u, secured, link, err := s.patch(r, sess, name, req)
	s.adminRecord(r, sess, action, name, err)
	if err != nil {
		return err
	}
	if req.Disabled != nil && *req.Disabled {
		s.accountEnded(r.Context(), name)
	}
	out := map[string]any{"user": adminUser(u, sess.Username)}
	if secured {
		if p := s.promotedDone(r, sess, name, link, false); len(p) > 0 {
			out["promoted"] = p
		}
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// patch also reports whether the account gained rights and was secured for it
// (securePromoted), with its new link if it needed one.
func (s *Service) patch(r *http.Request, sess Session, name string, req patchRequest) (_ store.User, secured bool, link *enrollLinkOut, err error) {
	if name == sess.Username {
		return store.User{}, false, nil, errSelfChange
	}
	if req.Groups != nil && !ScopeOf(r).Super {
		return store.User{}, false, nil, errGroupsSuperOnly
	}
	var promotes func(string, []string, []string) bool
	if req.Groups != nil {
		// Checked and written under the lock of the groups API, so that a
		// group deleted meanwhile is not given.
		s.groupsMu.Lock()
		defer s.groupsMu.Unlock()
		if err := s.checkGroups(req.Groups); err != nil {
			return store.User{}, false, nil, err
		}
		promotes = s.promotes(r.Context())
	}
	var linkErr error
	u, err := s.guardedUpdate(r, sess, name, func(u *store.User) {
		// The write may be retried: start over.
		secured, link, linkErr = false, nil, nil
		before := u.Groups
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
		if promotes != nil && promotes(name, before, u.Groups) {
			secured = true
			link, linkErr = s.securePromoted(u)
		}
	})
	if err == nil && linkErr != nil {
		s.log.Error("admin: making an enrollment link", "err", linkErr)
		err = ErrUnavailable
	}
	return u, secured, link, err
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
	// The store has no conditional delete: the check and the delete happen
	// under the lock the other account writes of this process take.
	s.groupsMu.Lock()
	defer s.groupsMu.Unlock()
	if err := s.guardExisting(r.Context(), sess, name); err != nil {
		return err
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
	if body.Password != "" {
		if op != "reset-password" {
			return errBadRequest
		}
		return errNoInitialPassword
	}
	var linked *enrollLinkOut
	u, err := func() (store.User, error) {
		if op == "unlock" {
			// Allowed on the own account too: it changes nothing but waits.
			if name != sess.Username {
				if err := s.guardExisting(r.Context(), sess, name); err != nil && !errors.Is(err, errUserNotFound) {
					return store.User{}, err
				}
			}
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
			token, link, err := NewEnrollLink(name, s.now())
			if err != nil {
				return store.User{}, err
			}
			u, err := s.guardedUpdate(r, sess, name, func(u *store.User) { setEnrollLink(u, link) })
			if err == nil {
				out := s.linkOut(token, link)
				linked = &out
			}
			return u, err
		case "reset-2fa":
			return s.guardedUpdate(r, sess, name, func(u *store.User) {
				removeSecondFactors(u)
				u.SessionEpoch++
			})
		default:
			return s.guardedUpdate(r, sess, name, func(u *store.User) { u.SessionEpoch++ })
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
	if linked != nil {
		out["enroll"] = linked
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

// guardedUpdate applies fn to a stored user and drops the cached copy, so that
// the change (an epoch bump ends the user's sessions) applies at once here.
// The guard runs inside the write, on the record being replaced and on its
// result: a refused change writes nothing.
func (s *Service) guardedUpdate(r *http.Request, sess Session, name string, fn func(*store.User)) (store.User, error) {
	if !ScopeOf(r).Super {
		// First, so that a cluster admin learns nothing of names it may not change.
		if err := s.guardExisting(r.Context(), sess, name); err != nil {
			return store.User{}, err
		}
	}
	u, err := s.users.Update(r.Context(), name, func(u *store.User) error {
		before := slices.Clone(u.Groups)
		fn(u)
		return s.guardAccount(r.Context(), sess, name, before, u.Groups)
	})
	s.invalidate(name)
	var refused *Error
	switch {
	case errors.As(err, &refused):
		return store.User{}, refused
	case errors.Is(err, store.ErrNotFound):
		return store.User{}, errUserNotFound
	case err != nil:
		s.log.Error("admin: updating user", "err", err)
		return store.User{}, ErrUnavailable
	}
	return u, nil
}
