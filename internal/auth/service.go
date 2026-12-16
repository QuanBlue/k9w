package auth

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"path"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// entropyRead fills b with random bytes. A variable so that a test can make it
// fail: crypto/rand.Read itself never returns an error.
var entropyRead = rand.Read

// Cookie, header and timing constants.
const (
	// CookieName is the session cookie at the root (Path=/).
	CookieName = "__Host-k9w"
	// SubPathCookieName is the session cookie under a base path (a __Host-
	// cookie must have Path=/).
	SubPathCookieName = "__Secure-k9w"
	CSRFHeader        = "X-CSRF-Token"
	// BackgroundHeader marks a request the page sends on its own. It only
	// withholds the idle-timeout extension; it grants nothing.
	BackgroundHeader = "X-K9w-Background"

	DefaultIdleTimeout     = 30 * time.Minute
	DefaultAbsoluteTimeout = 12 * time.Hour
	// MaxAbsoluteTimeout is the longest a login can last.
	MaxAbsoluteTimeout  = 12 * time.Hour
	DefaultUserCacheTTL = 5 * time.Second
	// StepUpWindow is how long a second-factor verification (TOTP or passkey)
	// counts as recent (spec 8.5).
	StepUpWindow = 15 * time.Minute
	// MinIdleTimeout is the shortest idle timeout (config.MinSessionIdle is
	// the same).
	MinIdleTimeout = time.Minute

	// pendingTTL limits the time between password and TOTP/enrollment.
	pendingTTL = 10 * time.Minute
	// refreshAfter: lastSeen slides by re-issuing the cookie at most this
	// often, and at most every half idle timeout.
	refreshAfter = time.Minute
	// clockSkew tolerated for timestamps in a cookie.
	clockSkew = time.Minute

	maxSessions = 10000
)

// Options configure a Service. Users, Keys and ExternalOrigin are required.
type Options struct {
	Users store.Users
	Keys  *store.Keys
	// ExternalOrigin is the browser-visible origin, "https://k9w.example.com"
	// (no path). Pre-session requests must carry exactly this Origin header.
	ExternalOrigin string
	// BasePath is "" or "/a/k9w" (no trailing slash). It picks the cookie
	// name and path (docs/api.md D.1).
	BasePath string

	IdleTimeout     time.Duration // default 30 min
	AbsoluteTimeout time.Duration // default 12 h; at most MaxAbsoluteTimeout
	// Revocations persists logged-out session IDs, so they stay refused after
	// a restart. Nil keeps them in memory only (tests).
	Revocations *store.Revocations
	// AllowedGroups is the impersonation allowlist; nil means DefaultGroups.
	AllowedGroups []string
	// TrustedProxies are the peers whose X-Forwarded-For is believed.
	TrustedProxies []netip.Prefix

	Auditor audit.Auditor // default: discard
	Logger  *slog.Logger  // operational log, default: discard
	Now     func() time.Time

	// PasswordParams for new hashes; zero means DefaultPasswordParams.
	PasswordParams PasswordParams
	// MaxConcurrentHashes bounds parallel argon2 runs. Zero derives it from
	// the Go memory limit (hashSlots: 1 with the chart's 192 MiB, 2 without
	// a limit).
	MaxConcurrentHashes int
	// UserCacheTTL is how long a user record is reused by Authenticate; it is
	// the staleness window for changes made outside this process.
	UserCacheTTL time.Duration
	RateLimits   RateLimits
	// Issuer is the label shown in authenticator apps (default "k9w").
	Issuer string
	// Shared keeps the sign-in state outside the process, shared by the
	// replicas; nil keeps it in memory. Call Close at shutdown.
	Shared *Shared
	// Logins, without Shared, keeps the sign-in limits in a store (local
	// mode: logins.json next to the users file), so that they survive a
	// restart and `k9w user unlock` reaches them. Nil keeps them in memory.
	Logins store.Backend
	// AccountEnded, when set, is called after an account was disabled, had its
	// second factors reset or all its sessions ended (logout-all, an admin's
	// revoke-sessions): the assistant deletes its stored conversations. A
	// deleted account goes through Users.Delete.
	AccountEnded func(ctx context.Context, username string)
	// Activity, when set, is called with the account name for every accepted
	// request that counts as user activity (the one that slides the idle
	// timeout: not a background request, not the WebSocket upgrade). It must
	// return quickly.
	Activity func(username string)
	// BadSession, when set, is called when a request carries a session cookie
	// that no longer signs in: forged, ended or expired. user is "" when the
	// cookie cannot be opened. It must not block.
	BadSession func(user string, ip netip.Addr)
}

// Service implements local-account authentication. It is safe for
// concurrent use.
type Service struct {
	users      store.Users
	keys       *store.Keys
	codec      *codec
	origin     string
	cookieName string
	cookiePath string
	idle       time.Duration
	absolute   time.Duration
	idleNs     atomic.Int64
	absoluteNs atomic.Int64
	// require2FA is always true; tests of the paths a session without TOTP
	// takes clear it (newOptionalHarness).
	require2FA bool
	groups     *GroupPolicy
	proxies    []netip.Prefix
	audit      audit.Auditor
	log        *slog.Logger
	now        func() time.Time
	params     PasswordParams
	hashes     *hashQueue
	dummyHash  string
	ipLim      *ipLimiter
	// ipLimRelaxed is the limit per address of a peer that forwards for
	// others without being a trusted proxy (proxywatch.go).
	ipLimRelaxed *ipLimiter
	// guard applies the limits per name, (name, address) and known device.
	guard      *loginGuard
	limits     RateLimits
	stepUps    stepUpGuard
	refusals   refusalLog
	proxyWatch proxyWatch
	// refresh is how often the cookie of an active session is re-issued.
	refresh   time.Duration
	refreshNs atomic.Int64
	table     *sessionTable
	// sessions is what the session list shows (sessionlist.go).
	sessions *sessionRegistry
	revoked  *store.Revocations
	// remote is what this replica knows of the others' sign-outs, nil unless
	// there are several; activity is the shared session activity, nil without
	// shared state.
	remote   *revocationView
	activity *activitySync
	cache    *userCache
	issuer   string
	// rp is the WebAuthn relying party (webauthn.go); challenges are the
	// passkey requests waiting for an answer.
	rp         relyingParty
	challenges challengeKeeper
	// groupsMu serialises every change that depends on the group allowlist
	// being the same before and after it: the groups API, the settings API's
	// allowlist change and the account create/patch calls.
	groupsMu sync.Mutex
	// rights is set by SetRights, or nil.
	rights RightsSource
	// assign gives a new account its access row (SetAssign), or nil.
	assign AssignFunc
	// ended is Options.AccountEnded, or nil.
	ended func(context.Context, string)
	// active is Options.Activity, or nil.
	active func(string)
	// badSession is Options.BadSession, or nil; bad dedups what it is told.
	badSession func(string, netip.Addr)
	bad        badSessions
}

// GroupsMu is the lock under which a change to the group allowlist, or to the
// groups of an account, is checked and written. The groups API and the
// settings API hold it too, so that a user cannot be given a group that a
// concurrent change removes (which would lock the account out). Do not call
// the account create/patch handlers or CreateUser-style helpers while holding
// it; SetGroupMembers does not lock it and expects the caller to.
func (s *Service) GroupsMu() *sync.Mutex { return &s.groupsMu }

// Session is an authenticated, fully established session.
type Session struct {
	Username string   // without the "k9w:" impersonation prefix
	Groups   []string // validated against the allowlist
	// CSRFToken must be sent in X-CSRF-Token on state-changing requests.
	CSRFToken string
	// StepUpValidUntil is when the last second-factor verification stops
	// counting as recent; zero when there is none within the window.
	StepUpValidUntil time.Time
	// ExpiresAt is when the login ends whatever the user does (absolute
	// timeout). IdleExpiresAt is when it ends if nothing else happens: the
	// idle timeout after the last activity, never later than ExpiresAt.
	ExpiresAt, IdleExpiresAt time.Time

	p payload
}

// CheckOrigin validates an external origin the way New does and returns its
// canonical form.
func CheckOrigin(origin string) (string, error) {
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" || u.User != nil || (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
		return "", fmt.Errorf("auth: external origin %q must be scheme://host[:port]", origin)
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Host)
	switch scheme {
	case "https":
		host = strings.TrimSuffix(host, ":443")
	case "http":
		// Secure cookies on plain HTTP work only where browsers treat the
		// origin as trustworthy: loopback (ADR 0002, item 6).
		h := strings.ToLower(u.Hostname())
		ip := net.ParseIP(h)
		if h != "localhost" && (ip == nil || !ip.IsLoopback()) {
			return "", fmt.Errorf("auth: external origin %q: http is only allowed for loopback hosts", origin)
		}
		host = strings.TrimSuffix(host, ":80")
	default:
		return "", fmt.Errorf("auth: external origin %q must use https", origin)
	}
	return scheme + "://" + host, nil
}

// CookieFor returns the session cookie name and path for a base path:
// __Host-k9w and / at the root, else __Secure-k9w and the base path.
func CookieFor(base string) (name, path string, err error) {
	if base == "" {
		return CookieName, "/", nil
	}
	if !strings.HasPrefix(base, "/") || strings.HasSuffix(base, "/") || strings.ContainsAny(base, ";,\"\\ \t\r\n%?#") ||
		strings.Contains(base, "//") || strings.Contains(base, "/./") || strings.Contains(base, "/../") ||
		strings.HasSuffix(base, "/.") || strings.HasSuffix(base, "/..") {
		return "", "", fmt.Errorf("auth: invalid base path %q", base)
	}
	return SubPathCookieName, base, nil
}

// Cookie returns the session cookie name and path this Service uses.
func (s *Service) Cookie() (name, path string) { return s.cookieName, s.cookiePath }

// New builds a Service.
func New(o Options) (*Service, error) {
	if o.Users == nil || o.Keys == nil {
		return nil, errors.New("auth: Users and Keys are required")
	}
	if len(o.Keys.TOTP) != store.KeySize || len(o.Keys.CSRF) != store.KeySize || len(o.Keys.Session) == 0 {
		return nil, errors.New("auth: incomplete keys")
	}
	origin, err := CheckOrigin(o.ExternalOrigin)
	if err != nil {
		return nil, err
	}
	name, cpath, err := CookieFor(o.BasePath)
	if err != nil {
		return nil, err
	}
	c, err := newCodec(o.Keys.Session)
	if err != nil {
		return nil, err
	}
	c.bind(name, cpath)
	if o.IdleTimeout == 0 {
		o.IdleTimeout = DefaultIdleTimeout
	}
	if o.AbsoluteTimeout == 0 {
		o.AbsoluteTimeout = DefaultAbsoluteTimeout
	}
	if o.IdleTimeout < MinIdleTimeout || o.AbsoluteTimeout < o.IdleTimeout {
		return nil, fmt.Errorf("auth: need %s <= idle timeout <= absolute timeout", MinIdleTimeout)
	}
	if o.AbsoluteTimeout > MaxAbsoluteTimeout {
		return nil, fmt.Errorf("auth: absolute timeout %s is above the maximum of %s", o.AbsoluteTimeout, MaxAbsoluteTimeout)
	}
	gp, err := NewGroupPolicy(o.AllowedGroups)
	if err != nil {
		return nil, err
	}
	for _, p := range o.TrustedProxies {
		if !p.IsValid() {
			return nil, errors.New("auth: invalid trusted proxy prefix")
		}
	}
	if o.Auditor == nil {
		o.Auditor = audit.Nop{}
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.MaxConcurrentHashes <= 0 {
		o.MaxConcurrentHashes = hashSlots(o.PasswordParams.orDefault().Memory)
	}
	if o.UserCacheTTL <= 0 {
		o.UserCacheTTL = DefaultUserCacheTTL
	}
	if o.Issuer == "" {
		o.Issuer = "k9w"
	}
	params := o.PasswordParams.orDefault()
	// Unknown users are verified against this hash, made with the current
	// parameters, so they cost the same time as real ones.
	rnd := make([]byte, 24)
	if _, err := entropyRead(rnd); err != nil {
		return nil, err
	}
	dummy, err := HashPassword(base64.RawStdEncoding.EncodeToString(rnd), params)
	if err != nil {
		return nil, err
	}
	rl := o.RateLimits.withDefaults()
	ipRL := rl
	if o.Shared != nil {
		if err := o.Shared.validate(o.Revocations); err != nil {
			return nil, err
		}
		ipRL = rl.perReplica(o.Shared.Replicas)
		if o.Shared.Replicas > 1 {
			o.UserCacheTTL = min(o.UserCacheTTL, sharedUserCacheTTL)
		}
	}
	table := newSessionTable(maxSessions)
	var first map[string]store.Revocation
	loadedAt := o.Now()
	if o.Revocations != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		first, err = o.Revocations.Load(ctx, loadedAt)
		cancel()
		if err != nil {
			return nil, fmt.Errorf("auth: loading revoked sessions: %w", err)
		}
		table.load(first)
	}
	svc := &Service{
		users: o.Users, keys: o.Keys, codec: c, origin: origin, cookieName: name, cookiePath: cpath,
		idle: o.IdleTimeout, absolute: o.AbsoluteTimeout, require2FA: true,
		groups: gp, proxies: slices.Clone(o.TrustedProxies), audit: o.Auditor, log: o.Logger, now: o.Now,
		params: params, hashes: newHashQueue(o.MaxConcurrentHashes, 5*time.Second, o.Logger),
		dummyHash: dummy, ipLim: newIPLimiter(ipRL), ipLimRelaxed: newIPLimiter(ipRL.relaxed()), limits: rl,
		refresh: min(refreshAfter, o.IdleTimeout/2),
		table:   table, sessions: newSessionRegistry(maxSessions), revoked: o.Revocations, cache: &userCache{ttl: o.UserCacheTTL, m: map[string]cacheEntry{}},
		issuer: o.Issuer, rp: newRelyingParty(origin), challenges: newChallengeStore(maxChallenges),
		ended: o.AccountEnded, active: o.Activity, badSession: o.BadSession,
	}
	if o.Shared == nil {
		svc.guard = newLoginGuard(o.Logins, rl, o.Keys.CSRF, 0, o.Now, o.Logger)
		svc.guard.reset = svc.integrityReset("logins", "the sign-in limits file is damaged and was reset: earlier waits are forgotten.")
	}
	if len(o.TrustedProxies) == 0 {
		svc.log.Info("auth: no trusted proxies: X-Forwarded-For and Forwarded are ignored and every client is known by its own address. Behind an ingress set --trusted-proxies; k9w warns when it sees such headers from an address it does not trust")
	}
	if svc.rp.reason != "" {
		svc.log.Info("auth: passkeys are not available", "reason", svc.rp.reason)
	}
	if sh := o.Shared; sh != nil {
		svc.challenges = &sharedChallengeStore{b: sh.Challenges, log: svc.log, seal: svc.SealShared, open: svc.OpenShared}
		svc.guard = newLoginGuard(sh.Logins, rl, o.Keys.CSRF, sh.LoginGap, o.Now, o.Logger)
		svc.guard.reset = svc.integrityReset("logins", "the shared sign-in limits are damaged and were reset: earlier waits are forgotten.")
		// Alone there is nobody whose sign-outs to learn of: the list was
		// read at start and this process writes every change itself.
		if sh.Replicas > 1 {
			svc.remote = newRevocationView(o.Revocations, first, loadedAt, o.Now, o.Logger)
		}
		svc.activity = newActivitySync(sh.Activity, svc.idle, o.Now, o.Logger)
	}
	if o.Revocations != nil {
		// A damaged list is replaced so that logouts keep working, but every
		// earlier revocation is lost: say so where an operator looks.
		o.Revocations.OnReset = svc.integrityReset("revocations", "the revoked-sessions list in the keys blob is damaged and was reset; sessions logged out earlier stay valid until they expire.")
	}
	svc.idleNs.Store(int64(svc.idle))
	svc.absoluteNs.Store(int64(svc.absolute))
	svc.refreshNs.Store(int64(svc.refresh))
	return svc, nil
}

func (s *Service) idleTimeout() time.Duration {
	if n := s.idleNs.Load(); n > 0 {
		return time.Duration(n)
	}
	return s.idle
}

func (s *Service) absoluteTimeout() time.Duration {
	if n := s.absoluteNs.Load(); n > 0 {
		return time.Duration(n)
	}
	return s.absolute
}

func (s *Service) refreshInterval() time.Duration {
	if n := s.refreshNs.Load(); n > 0 {
		return time.Duration(n)
	}
	return s.refresh
}

// SetTimeouts updates the idle and absolute session timeouts at runtime across
// active handlers without restarting the process.
func (s *Service) SetTimeouts(idle, absolute time.Duration) error {
	if idle < MinIdleTimeout || idle > absolute {
		return fmt.Errorf("auth: need %s <= idle timeout <= absolute timeout", MinIdleTimeout)
	}
	if absolute > MaxAbsoluteTimeout {
		return fmt.Errorf("auth: absolute timeout %s is above the maximum of %s", absolute, MaxAbsoluteTimeout)
	}
	ref := min(refreshAfter, idle/2)
	s.idleNs.Store(int64(idle))
	s.absoluteNs.Store(int64(absolute))
	s.refreshNs.Store(int64(ref))
	if s.activity != nil {
		s.activity.setIdle(idle)
	}
	return nil
}

// ClientIP returns the client address, honouring X-Forwarded-For only from
// trusted proxies. Use it for audit events emitted outside this package.
func (s *Service) ClientIP(r *http.Request) netip.Addr { return ClientIP(r, s.proxies) }

// --- user cache -----------------------------------------------------------

const userCacheReadTimeout = 5 * time.Second

type userCache struct {
	mu       sync.Mutex
	ttl      time.Duration
	m        map[string]cacheEntry
	inflight map[string]*userFetch
}

type userFetch struct {
	done chan struct{}
	u    store.User
	err  error
}

type cacheEntry struct {
	u     store.User
	found bool
	at    time.Time
}

// cachedUser returns the user record, reusing a read younger than the TTL.
// Concurrent misses for the same user share one bounded store read without
// holding a lock across I/O. Store failures fail closed once TTL expires.
func (s *Service) cachedUser(ctx context.Context, name string, now time.Time) (store.User, error) {
	c := s.cache
	c.mu.Lock()
	e, ok := c.m[name]
	if ok && now.Sub(e.at) < c.ttl && !now.Before(e.at) {
		c.mu.Unlock()
		if !e.found {
			return store.User{}, store.ErrNotFound
		}
		return e.u.Clone(), nil
	}
	if c.inflight == nil {
		c.inflight = map[string]*userFetch{}
	}
	f := c.inflight[name]
	if f == nil {
		f = &userFetch{done: make(chan struct{})}
		c.inflight[name] = f
		go func() {
			rctx, cancel := context.WithTimeout(context.Background(), userCacheReadTimeout)
			defer cancel()
			u, err := s.users.Get(rctx, name)
			f.u, f.err = u, err
			c.mu.Lock()
			if c.inflight[name] == f {
				delete(c.inflight, name)
			}
			if err == nil || errors.Is(err, store.ErrNotFound) {
				if len(c.m) >= 1024 {
					for k, v := range c.m {
						if now.Sub(v.at) >= c.ttl {
							delete(c.m, k)
						}
					}
				}
				c.m[name] = cacheEntry{u: u.Clone(), found: err == nil, at: now}
			}
			c.mu.Unlock()
			close(f.done)
		}()
	}
	c.mu.Unlock()

	select {
	case <-f.done:
		if f.err != nil {
			return store.User{}, f.err
		}
		return f.u.Clone(), nil
	case <-ctx.Done():
		return store.User{}, ctx.Err()
	}
}

func (s *Service) invalidate(name string) {
	s.cache.mu.Lock()
	delete(s.cache.m, name)
	s.cache.mu.Unlock()
}

// --- cookies --------------------------------------------------------------

func unixTime(sec int64) time.Time {
	if sec == 0 {
		return time.Time{}
	}
	return time.Unix(sec, 0)
}

func (s *Service) readCookie(r *http.Request) (payload, error) {
	c, err := r.Cookie(s.cookieName)
	if err != nil {
		return payload{}, ErrUnauthenticated
	}
	p, err := s.codec.open(c.Value)
	if err != nil {
		return payload{}, ErrUnauthenticated
	}
	return p, nil
}

// checkTimes enforces the idle, absolute and pending lifetimes.
func (s *Service) checkTimes(p payload, now time.Time) error {
	iat, seen := time.Unix(p.Issued, 0), time.Unix(p.Seen, 0)
	if iat.After(now.Add(clockSkew)) || seen.After(now.Add(clockSkew)) || seen.Before(iat) {
		return ErrUnauthenticated
	}
	switch p.Stage {
	case stageFull:
		if now.Sub(iat) >= s.absoluteTimeout() || now.Sub(seen) >= s.idleTimeout() {
			return ErrUnauthenticated
		}
	case stageTOTP, stageEnroll, stageChangePw:
		if now.Sub(iat) >= pendingTTL {
			return ErrUnauthenticated
		}
	default:
		return ErrUnauthenticated
	}
	return nil
}

// persistRevoked writes a revoked session ID to the revocation list, if there
// is one. On an error the caller ends the account's sessions by epoch, except
// store.ErrAlreadyRevoked: with several replicas a step-up claims the ID it
// replaces, and another replica ended or replaced it first.
func (s *Service) persistRevoked(ctx context.Context, user, sid string, expires time.Time, rotated bool, now time.Time) error {
	if s.revoked == nil {
		return nil
	}
	rev := store.Revocation{Expires: expires, Rotated: rotated, User: user}
	write := s.revoked.Revoke
	if rotated && s.remote != nil {
		write = s.revoked.Claim
	}
	err := write(ctx, sid, rev, now)
	switch {
	case err == nil:
		if s.remote != nil {
			s.remote.add(sid, rev)
		}
	case !errors.Is(err, store.ErrRevocationsFull) && !errors.Is(err, store.ErrAlreadyRevoked):
		s.log.Error("auth: persisting a revoked session", "err", err)
	}
	return err
}

// sharedRevocation refuses a session ID another replica logged out or
// replaced, reading the shared list if this replica's copy is old.
func (s *Service) sharedRevocation(ctx context.Context, sid string) error {
	if s.remote == nil {
		return nil
	}
	if err := s.remote.ensure(ctx, revocationFresh); err != nil {
		return err
	}
	if _, ok := s.remote.lookup(sid); ok {
		return ErrUnauthenticated
	}
	return nil
}

// rotated reports whether a step-up, here or on another replica as far as this
// one knows, replaced sid.
func (s *Service) rotated(sid string) bool {
	if s.table.rotated(sid) {
		return true
	}
	if s.remote == nil {
		return false
	}
	r, ok := s.remote.lookup(sid)
	return ok && r.Rotated
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

func (s *Service) expiry(p payload) time.Time {
	if p.Stage == stageFull {
		return time.Unix(p.Issued, 0).Add(s.absoluteTimeout())
	}
	return time.Unix(p.Issued, 0).Add(pendingTTL)
}

// dropSetCookie removes an earlier Set-Cookie for our cookie from this
// response, so only the last decision reaches the browser.
func dropSetCookie(w http.ResponseWriter, name string) {
	h := w.Header()
	vals := h.Values("Set-Cookie")
	if len(vals) == 0 {
		return
	}
	h.Del("Set-Cookie")
	for _, v := range vals {
		if !strings.HasPrefix(v, name+"=") {
			h.Add("Set-Cookie", v)
		}
	}
}

func (s *Service) setCookie(w http.ResponseWriter, p payload, now time.Time) error {
	v, err := s.codec.seal(p)
	if err != nil {
		return err
	}
	life := s.expiry(p).Sub(now)
	if p.Stage == stageFull {
		life = min(life, s.idleTimeout())
	}
	dropSetCookie(w, s.cookieName)
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName, Value: v, Path: s.cookiePath, MaxAge: max(int(life/time.Second), 1),
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
	return nil
}

func (s *Service) clearCookie(w http.ResponseWriter) {
	dropSetCookie(w, s.cookieName)
	http.SetCookie(w, &http.Cookie{
		Name: s.cookieName, Value: "", Path: s.cookiePath, MaxAge: -1,
		Secure: true, HttpOnly: true, SameSite: http.SameSiteStrictMode,
	})
}

// --- authentication -------------------------------------------------------

type ctxKey struct{}

type ctxResult struct {
	sess Session
	err  error
}

// Authenticate returns the full session of the request. Errors are *Error
// values: ErrUnauthenticated, ErrTOTPRequired, ErrEnrollRequired (401),
// ErrGroupNotAllowed (403) or ErrUnavailable (503). If Middleware ran for
// this request its result is reused.
func (s *Service) Authenticate(r *http.Request) (Session, error) {
	if res, ok := r.Context().Value(ctxKey{}).(*ctxResult); ok {
		return res.sess, res.err
	}
	sess, err := s.authenticate(r)
	return sess, err
}

func (s *Service) authenticate(r *http.Request) (Session, error) {
	p, err := s.readCookie(r)
	if err != nil {
		return Session{}, err
	}
	now := s.now()
	if err := s.checkTimes(p, now); err != nil {
		return Session{}, err
	}
	switch p.Stage {
	case stageTOTP:
		return Session{}, ErrTOTPRequired
	case stageEnroll:
		return Session{}, ErrEnrollRequired
	case stageChangePw:
		return Session{}, ErrPasswordChangeRequired
	}
	sess, err := s.sessionFor(r.Context(), p, now, userActivity(r))
	if err == nil && userActivity(r) {
		s.noteSession(r, p, now)
		if s.active != nil && sess.Username != "" {
			s.active(sess.Username)
		}
	}
	return sess, err
}

// userActivity reports whether r may slide the idle timeout. Requests marked
// as background do not, nor does the WebSocket upgrade: the page reconnects
// on its own, and a browser cannot add a header to an upgrade.
func userActivity(r *http.Request) bool {
	return r.URL.Path != "/ws" && len(r.Header.Values(BackgroundHeader)) == 0
}

// sessionFor turns a full-stage payload into a Session after checking it
// against the (cached) user record. touch records activity for the WebSocket
// re-check.
func (s *Service) sessionFor(ctx context.Context, p payload, now time.Time, touch bool) (Session, error) {
	if p.Stage != stageFull {
		return Session{}, ErrUnauthenticated
	}
	if err := s.sharedRevocation(ctx, p.SID); err != nil {
		return Session{}, err
	}
	// The owner ended this login from their session list.
	lref := loginRef(p)
	if _, revoked := s.table.get(lref); revoked {
		return Session{}, ErrUnauthenticated
	}
	if err := s.sharedRevocation(ctx, lref); err != nil {
		return Session{}, err
	}
	if touch {
		if !s.table.touch(p.SID, now, s.expiry(p)) {
			return Session{}, ErrUnauthenticated
		}
	}
	seen, revoked := s.table.get(p.SID)
	if revoked {
		return Session{}, ErrUnauthenticated
	}
	last := time.Unix(p.Seen, 0)
	if seen.After(last) {
		last = seen
	}
	u, err := s.cachedUser(ctx, p.User, now)
	if err == nil && p.UID == u.ID && p.Epoch > u.SessionEpoch {
		// Another replica raised the epoch and issued this cookie while our
		// cache still holds the older copy: refresh once.
		s.invalidate(p.User)
		u, err = s.cachedUser(ctx, p.User, now)
	}
	if errors.Is(err, store.ErrNotFound) {
		return Session{}, ErrUnauthenticated
	}
	if err != nil {
		s.log.Error("auth: reading user record", "err", err)
		return Session{}, ErrUnavailable
	}
	// A full cookie of an account that must change its password is stale:
	// a new login goes through the password step.
	if u.Disabled || !p.matches(u) || u.MustChangePassword {
		return Session{}, ErrUnauthenticated
	}
	if err := s.groups.Validate(u.Groups); err != nil {
		s.log.Warn("auth: user has groups outside the allowlist", "user", u.Username, "err", err)
		return Session{}, ErrGroupNotAllowed
	}
	if s.require2FA && !u.HasSecondFactor() {
		return Session{}, ErrEnrollRequired
	}
	end := s.expiry(p)
	if touch {
		if s.activity != nil {
			s.activity.note(p.SID, now, end)
		}
		s.noteLogin(p, now)
	}
	sess := Session{Username: u.Username, Groups: slices.Clone(u.Groups), CSRFToken: csrfToken(s.keys.CSRF, p.SID), p: p,
		ExpiresAt: end, IdleExpiresAt: minTime(last.Add(s.idleTimeout()), end)}
	if sess.Groups == nil {
		sess.Groups = []string{}
	}
	stepUp := unixTime(p.StepUp)
	if !stepUp.IsZero() && now.Before(stepUp.Add(StepUpWindow)) {
		sess.StepUpValidUntil = stepUp.Add(StepUpWindow)
	}
	return sess, nil
}

// Middleware slides the idle timeout: on API requests with a valid session
// that count as user activity it re-issues the cookie when lastSeen is more
// than a minute old. On API and WebSocket requests it clears a cookie that no
// longer authenticates. It never rejects a
// request; handlers call Authenticate, which reuses the result computed here.
func (s *Service) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := r.Cookie(s.cookieName); err != nil {
			next.ServeHTTP(w, r)
			return
		}
		if !mayCarryCookie(r.URL.Path) {
			// Static assets, SPA routes, and health probes never touch the
			// session store or carry Set-Cookie.
			next.ServeHTTP(w, r)
			return
		}
		sess, err := s.authenticate(r)
		r = r.WithContext(context.WithValue(r.Context(), ctxKey{}, &ctxResult{sess: sess, err: err}))
		// Handlers set this too; it also covers redirects and error pages.
		w.Header().Set("Cache-Control", "no-store")
		now := s.now()
		switch {
		case err == nil && userActivity(r) && !strings.HasPrefix(r.URL.Path, "/api/auth/") && now.Sub(time.Unix(sess.p.Seen, 0)) >= s.refreshInterval():
			p := sess.p
			p.Seen = now.Unix()
			if err := s.setCookie(w, p, now); err != nil {
				s.log.Error("auth: refreshing session cookie", "err", err)
			}
			rw := &refreshWriter{ResponseWriter: w, s: s, sid: p.SID, started: now}
			defer rw.guard()
			w = rw
		case errors.Is(err, ErrUnauthenticated):
			// A request still carrying the ID that a step-up replaced must not
			// clear the new cookie the browser may already have.
			if p, perr := s.readCookie(r); perr != nil || !s.rotated(p.SID) {
				s.clearCookie(w)
				s.noteBadSession(r, p.User)
			}
		}
		next.ServeHTTP(w, r)
	})
}

// mayCarryCookie reports whether the response for a path may set or clear the
// session cookie. Only the API and the WebSocket upgrade may: static files are
// publicly cacheable, and a shared cache must never store a session. A path
// that is not clean is answered with a redirect, which is cacheable too.
func mayCarryCookie(p string) bool {
	return p == "/ws" || (strings.HasPrefix(p, "/api/") && path.Clean(p) == p)
}

// refreshWriter withdraws a refreshed cookie if a step-up replaced the session
// while the handler ran, so that a slow answer does not overwrite the new one.
type refreshWriter struct {
	http.ResponseWriter
	s       *Service
	sid     string
	started time.Time
	checked bool
}

// slowRequest is how long a request runs before the answer is checked against
// a new read of the shared revocation list.
const slowRequest = time.Second

func (w *refreshWriter) guard() {
	if w.checked {
		return
	}
	w.checked = true
	// A step-up on another replica during a slow request: look again. When
	// the list cannot be read, withholding the refresh is the safe side.
	stale := false
	if w.s.remote != nil && w.s.now().Sub(w.started) >= slowRequest {
		ctx, cancel := context.WithTimeout(context.Background(), revocationReadTimeout)
		defer cancel()
		stale = w.s.remote.ensure(ctx, slowRequest/2) != nil
	}
	if stale || w.s.rotated(w.sid) {
		dropSetCookie(w.ResponseWriter, w.s.cookieName)
	}
}

func (w *refreshWriter) WriteHeader(code int) {
	w.guard()
	w.ResponseWriter.WriteHeader(code)
}

func (w *refreshWriter) Write(b []byte) (int, error) {
	w.guard()
	return w.ResponseWriter.Write(b)
}

// Unwrap lets http.ResponseController reach the underlying writer.
func (w *refreshWriter) Unwrap() http.ResponseWriter { return w.ResponseWriter }

func (s *Service) csrfMatches(r *http.Request, sid string) error {
	got := r.Header.Get(CSRFHeader)
	if got == "" || !hmac.Equal([]byte(got), []byte(csrfToken(s.keys.CSRF, sid))) {
		return ErrCSRF
	}
	return nil
}

// CheckCSRF authenticates r and verifies its X-CSRF-Token. GET, HEAD and
// OPTIONS pass without a token.
func (s *Service) CheckCSRF(r *http.Request) error {
	switch r.Method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return nil
	}
	sess, err := s.Authenticate(r)
	if err != nil {
		return err
	}
	return s.csrfMatches(r, sess.p.SID)
}

// CheckStepUp returns nil if the cookie sess came from records a TOTP or
// passkey verification within the last StepUpWindow, else ErrStepUpRequired. A
// step-up issues a new session and revokes the old one, so a session obtained
// before it (an open WebSocket) gets ErrUnauthenticated.
func (s *Service) CheckStepUp(sess Session) error {
	if sess.p.SID == "" {
		return ErrUnauthenticated
	}
	if _, revoked := s.table.get(sess.p.SID); revoked {
		return ErrUnauthenticated
	}
	if err := s.sharedRevocation(context.Background(), sess.p.SID); err != nil {
		return err
	}
	t := unixTime(sess.p.StepUp)
	if t.IsZero() || !s.now().Before(t.Add(StepUpWindow)) {
		return ErrStepUpRequired
	}
	return nil
}

// RequireStepUp authenticates r and requires a recent step-up.
func (s *Service) RequireStepUp(r *http.Request) error {
	sess, err := s.Authenticate(r)
	if err != nil {
		return err
	}
	return s.CheckStepUp(sess)
}

// Revalidate re-checks a session obtained earlier, for long-lived
// connections (the WebSocket calls it every 60 s). It applies the idle and
// absolute timeouts, using activity seen on later HTTP requests of the same
// session, logout, a step-up that replaced the session, the stored epoch,
// disabled and deleted users, and the group allowlist. A change of groups also ends the session, because watches
// are keyed by identity. It does not count as activity. The returned Session
// carries the current step-up expiry.
func (s *Service) Revalidate(ctx context.Context, sess Session) (Session, error) {
	p := sess.p
	if p.SID == "" {
		return Session{}, ErrUnauthenticated
	}
	now := s.now()
	seen, revoked := s.table.get(p.SID)
	if revoked {
		return Session{}, ErrUnauthenticated
	}
	if !seen.IsZero() && seen.Unix() > p.Seen {
		p.Seen = seen.Unix()
	}
	// Before ending a session as idle, look for activity on other replicas.
	if s.activity != nil && now.Sub(time.Unix(p.Seen, 0)) >= s.idleTimeout() {
		if t, ok := s.activity.lookup(ctx, p.SID); ok && t.Unix() > p.Seen {
			p.Seen = min(t.Unix(), now.Unix())
		}
	}
	if err := s.checkTimes(p, now); err != nil {
		return Session{}, err
	}
	ns, err := s.sessionFor(ctx, p, now, false)
	if err != nil {
		return Session{}, err
	}
	if ns.Username != sess.Username || !slices.Equal(ns.Groups, sess.Groups) {
		return Session{}, ErrUnauthenticated
	}
	return ns, nil
}

// noteLogin records activity of a login whose session a step-up replaced, so
// that what is open on the replaced session stays while the user is active.
func (s *Service) noteLogin(p payload, now time.Time) {
	if !p.Rot {
		return
	}
	ref, end := loginRef(p), s.expiry(p)
	if s.table.touch(ref, now, end) && s.activity != nil {
		s.activity.note(ref, now, end)
	}
}

// CheckOpen is Revalidate for what is already open on a session (a socket with
// its shells, log follows and watches): a step-up that replaced the session
// does not end that. Everything else Revalidate refuses still does: logout (of
// this session or of the one that replaced it), a raised epoch, a disabled or
// deleted user, a group change and both timeouts. Nothing new may be started
// on the strength of this check.
func (s *Service) CheckOpen(ctx context.Context, sess Session) error {
	_, err := s.Revalidate(ctx, sess)
	if err == nil || errors.Is(err, ErrUnavailable) || sess.p.LID == "" || s.loggedOut(sess.p.SID) {
		return err
	}
	// The same checks for the login instead of this one session ID.
	login := sess
	login.p.SID = loginRef(sess.p)
	switch _, lerr := s.Revalidate(ctx, login); {
	case lerr == nil:
		return nil
	case errors.Is(lerr, ErrUnavailable):
		return lerr
	}
	return err
}

// loggedOut reports whether sid was revoked for another reason than a step-up
// replacing it.
func (s *Service) loggedOut(sid string) bool {
	if _, revoked := s.table.get(sid); revoked && !s.table.rotated(sid) {
		return true
	}
	if s.remote == nil {
		return false
	}
	r, ok := s.remote.lookup(sid)
	return ok && !r.Rotated
}

// accountEnded runs Options.AccountEnded for username, if set. It does not
// wait on the request: a client that goes away does not stop it.
func (s *Service) accountEnded(ctx context.Context, username string) {
	if s.ended == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 60*time.Second)
	defer cancel()
	s.ended(ctx, username)
}
