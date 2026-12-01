// Package auth implements k9w login: local accounts with argon2id passwords,
// TOTP, recovery codes, encrypted session cookies, CSRF tokens, step-up,
// rate limiting and lockout (spec sections 8 and 9).
//
// # Wiring
//
//	keys, _ := store.LoadOrCreateKeys(ctx, keysBackend)
//	svc, _ := auth.New(auth.Options{
//		Users: store.NewUserStore(usersBackend), Keys: keys,
//		ExternalOrigin: cfg.Origin(), Auditor: audit.New(os.Stdout), ...})
//
//	mux.Handle("/api/auth/", svc.Handler())  // login, totp, totp/enroll, stepup, logout, logout-all
//	root := svc.Middleware(mux)              // slides the idle timeout; never rejects
//
//	sess, err := svc.Authenticate(r)  // every API request; map err with auth.WriteError
//	err = svc.CheckCSRF(r)            // every non-GET request
//	err = svc.RequireStepUp(r)        // exec, Secret reveal, delete, apply
//	sess, err = svc.Revalidate(ctx, sess) // WebSocket, every 60 s
//	err = svc.CheckStepUp(sess)       // WebSocket exec
//
// Session.Username is the bare account name; the impersonation layer adds
// "k9w:". Session.Groups has passed the allowlist on this request.
//
// # Errors
//
// Every error a Service method returns is an *Error carrying its HTTP status
// and code; WriteError writes it in the API error shape. Authenticate yields
// unauthenticated, totp_required or enroll_required (401, appendix B.1),
// forbidden (403, group outside the allowlist) or auth_unavailable (503: the
// user store cannot be read, so the request fails closed).
//
// # Sessions
//
// The cookie __Host-k9w (HttpOnly, Secure, SameSite=Strict, Path=/), or
// __Secure-k9w with Path=<base> under a base path, holds a payload sealed
// with XChaCha20-Poly1305. It names the stage: a cookie from
// the password step authenticates nothing but the TOTP or enrollment step.
// Each request compares the cookie's epoch with the user record, which is
// cached for UserCacheTTL (5 s): disabling, deleting, passwd, reset-2fa and
// logout-all through the CLI take effect within that window, and at once
// when done through this process. The cookie also carries the account's
// random ID, so it never matches a re-created account of the same name. A
// step-up replaces the session: new cookie and CSRF token, old ID revoked.
//
// # Replicas
//
// What a cookie cannot carry (revoked session IDs, limiters, activity, passkey
// challenges) is in memory. With Options.Shared it is in Secrets, so that
// several replicas share it and it survives a restart (shared.go,
// docs/decisions/0012-replicas-and-audit-sink.md, 0015-central-state.md).
package auth

import (
	"context"
	"net/http"
	"net/netip"
)

// Authenticator is what the HTTP server depends on. *Service (local
// accounts) implements it; an OIDC implementation would provide the same
// methods, so handlers do not change.
type Authenticator interface {
	Handler() http.Handler
	Middleware(next http.Handler) http.Handler
	Authenticate(r *http.Request) (Session, error)
	CheckCSRF(r *http.Request) error
	RequireStepUp(r *http.Request) error
	CheckStepUp(s Session) error
	Revalidate(ctx context.Context, s Session) (Session, error)
	ClientIP(r *http.Request) netip.Addr
}

var _ Authenticator = (*Service)(nil)
