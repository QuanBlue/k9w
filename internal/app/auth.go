package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/server"
)

// Auth adapts *auth.Service to server.Authenticator and supplies the
// WebSocket hooks.
//
// Every method reads the session that Middleware resolved for the request.
// For a WebSocket that is the session of the upgrade request: its cookie
// never changes, so StepUp and Recheck go back to the auth service, which
// holds the authoritative per-session state (logout, replacement by a
// step-up, latest activity) and the user record (epoch, disabled, deleted,
// groups).
// Nothing the client sends over the socket is consulted.
type Auth struct {
	svc     *auth.Service
	factory *kube.Factory
	log     *slog.Logger
}

var (
	_ server.Authenticator = (*Auth)(nil)
	_ server.SessionSharer = (*Auth)(nil)
)

// NewAuth returns the adapter. factory applies the impersonation rules a
// second time when a session becomes an identity.
func NewAuth(svc *auth.Service, factory *kube.Factory, log *slog.Logger) *Auth {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Auth{svc: svc, factory: factory, log: log}
}

type sessionKey struct{}

type sessionResult struct {
	sess auth.Session
	err  error
}

var errNoSession = &server.AuthError{Status: http.StatusUnauthorized, Code: "unauthenticated", Message: "authentication required"}

// Middleware runs the auth service middleware (sliding idle refresh) and
// records its result in the request context for the methods below.
func (a *Auth) Middleware(next http.Handler) http.Handler {
	return a.svc.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Reuses the result svc.Middleware computed; without a cookie it is
		// unauthenticated without touching any state.
		sess, err := a.svc.Authenticate(r)
		r = r.WithContext(context.WithValue(r.Context(), sessionKey{}, &sessionResult{sess: sess, err: err}))
		next.ServeHTTP(w, r)
	}))
}

// session returns the session resolved by Middleware. A request that did not
// pass through Middleware is unauthenticated: this fails closed if the
// wiring is wrong.
func (a *Auth) session(r *http.Request) (auth.Session, error) {
	res, ok := r.Context().Value(sessionKey{}).(*sessionResult)
	if !ok {
		return auth.Session{}, errNoSession
	}
	return res.sess, res.err
}

// coded maps an auth error to the server's error type, keeping status, code
// and message. Anything else is 401 unauthenticated.
func coded(err error) error {
	var e *auth.Error
	if errors.As(err, &e) {
		return &server.AuthError{Status: e.Status, Code: e.Code, Message: e.Message}
	}
	var se *server.AuthError
	if errors.As(err, &se) {
		return se
	}
	return errNoSession
}

var errForbiddenIdentity = &server.AuthError{Status: http.StatusForbidden, Code: "forbidden", Message: "account has groups that are not allowed"}

// identity turns a session into a Kubernetes identity. The auth service has
// checked the groups against its allowlist; the kube factory checks the
// username and groups again with its own rules.
func (a *Auth) identity(s auth.Session) (kube.Identity, error) {
	id := kube.Identity{Username: s.Username, Groups: slices.Clone(s.Groups)}
	if err := a.factory.CheckIdentity(id); err != nil {
		a.log.Warn("session refused by the impersonation rules", "user", s.Username, "err", err)
		return kube.Identity{}, errForbiddenIdentity
	}
	return id, nil
}

// Identify implements server.Authenticator.
func (a *Auth) Identify(r *http.Request) (kube.Identity, error) {
	s, err := a.session(r)
	if err != nil {
		return kube.Identity{}, coded(err)
	}
	return a.identity(s)
}

// CSRFToken implements server.Authenticator.
func (a *Auth) CSRFToken(r *http.Request) string {
	s, err := a.session(r)
	if err != nil {
		return ""
	}
	return s.CSRFToken
}

// CheckCSRF implements server.Authenticator.
func (a *Auth) CheckCSRF(r *http.Request) bool {
	if _, err := a.session(r); err != nil {
		return false
	}
	return a.svc.CheckCSRF(r) == nil
}

// StepUp implements server.Authenticator. Only the step-up recorded in the
// request's own cookie counts, and only within the window. A step-up made
// through /api/auth/stepup replaces the session, so a WebSocket opened before
// it never gains it; the client reconnects. The session must also still be
// valid now.
func (a *Auth) StepUp(r *http.Request) (time.Time, bool) {
	s, err := a.session(r)
	if err != nil {
		return time.Time{}, false
	}
	cur, err := a.svc.Revalidate(r.Context(), s)
	if err != nil || cur.StepUpValidUntil.IsZero() || a.svc.CheckStepUp(cur) != nil {
		return time.Time{}, false
	}
	if _, err := a.identity(cur); err != nil {
		return time.Time{}, false
	}
	return cur.StepUpValidUntil, true
}

// SessionTimes implements the optional server.sessionTimer: when the login
// ends (absolute) and when it ends if the user does nothing more (idle).
func (a *Auth) SessionTimes(r *http.Request) (expires, idleExpires time.Time, ok bool) {
	s, err := a.session(r)
	if err != nil || s.ExpiresAt.IsZero() {
		return time.Time{}, time.Time{}, false
	}
	return s.ExpiresAt, s.IdleExpiresAt, true
}

// BindSession implements server.SessionBinder for port forwards, which
// outlive the request that made them. The check is Recheck's: logout, a
// step-up that replaced the session, a raised epoch, a disabled or deleted
// user, a group change and both timeouts end it.
func (a *Auth) BindSession(r *http.Request) (string, time.Time, func(context.Context) error, error) {
	s, err := a.session(r)
	if err != nil {
		return "", time.Time{}, nil, coded(err)
	}
	return s.ID(), s.ExpiresAt, a.binding(s), nil
}

// ShareSession implements server.SessionSharer.
func (a *Auth) ShareSession(r *http.Request) ([]byte, error) {
	s, err := a.session(r)
	if err != nil {
		return nil, coded(err)
	}
	return a.svc.ExportSession(s)
}

// ResumeSession implements server.SessionSharer.
func (a *Auth) ResumeSession(data []byte) (string, func(context.Context) error, error) {
	s, err := a.svc.ImportSession(data)
	if err != nil {
		return "", nil, coded(err)
	}
	return s.ID(), a.binding(s), nil
}

// Seal implements server.SessionSharer.
func (a *Auth) Seal(aad, data []byte) ([]byte, error) { return a.svc.SealShared(aad, data) }

// Open implements server.SessionSharer.
func (a *Auth) Open(aad, sealed []byte) ([]byte, error) { return a.svc.OpenShared(aad, sealed) }

// binding is the check of a session that outlives its request. What one check
// learned, activity on another replica, is kept for the next: not every
// request has to ask for it again.
func (a *Auth) binding(s auth.Session) func(context.Context) error {
	var mu sync.Mutex
	return func(ctx context.Context) error {
		mu.Lock()
		last := s
		mu.Unlock()
		cur, err := a.svc.RevalidateShared(ctx, last)
		if err != nil {
			return coded(err)
		}
		mu.Lock()
		s = cur
		mu.Unlock()
		_, err = a.identity(cur)
		return err
	}
}

// recheck asks whether s, resolved for an earlier request, is still good.
func (a *Auth) recheck(ctx context.Context, s auth.Session) error {
	cur, err := a.svc.Revalidate(ctx, s)
	if err != nil {
		return coded(err)
	}
	_, err = a.identity(cur)
	return err
}

// RecheckOpen is the check of what is already open on a socket: Recheck, except
// that a step-up replacing the session does not end it
// (auth.Service.CheckOpen). New subscriptions and streams use Recheck.
func (a *Auth) RecheckOpen(r *http.Request) error {
	s, err := a.session(r)
	if err != nil {
		return coded(err)
	}
	if err := a.svc.CheckOpen(r.Context(), s); err != nil {
		return coded(err)
	}
	_, err = a.identity(s)
	return err
}

// Recheck is the WebSocket re-check. It applies logout, logout-all (epoch),
// disabled and deleted users, group changes, the absolute timeout and the
// idle timeout. Activity is what HTTP requests of the same session record;
// the socket itself (frames, pings) does not count, so an abandoned tab is
// closed once it has been idle for the idle timeout, at the next re-check.
func (a *Auth) Recheck(r *http.Request) error {
	s, err := a.session(r)
	if err != nil {
		return coded(err)
	}
	return a.recheck(r.Context(), s)
}
