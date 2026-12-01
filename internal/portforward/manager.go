// Package portforward keeps the live port forwards and serves them: an HTTP
// reverse proxy from <base>/_pf/<token>/... to one port of one pod
// (docs/decisions/0010-port-forward.md). It knows nothing about Kubernetes or
// logins: whoever creates a forward gives it the functions that connect to the
// pod and that say whether it may go on.
//
// The token in the URL is the only credential of a proxied request, and the
// pages it serves are untrusted: they run in a sandbox without an origin
// (headers.go).
package portforward

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Defaults of Options.
const (
	DefaultMaxPerUser = 5
	DefaultMaxTotal   = 50
	// DefaultMaxRequests bounds the requests of one forward in flight,
	// WebSockets included, and so its connections to the pod.
	DefaultMaxRequests = 64
	// DefaultMaxConns bounds the connections of ordinary requests; more of them wait.
	DefaultMaxConns = 16
	// DefaultIdle ends a forward that carried nothing for this long.
	DefaultIdle = 15 * time.Minute
	// DefaultSweep is how often forwards are checked when nobody uses them.
	DefaultSweep = 10 * time.Second
	// DefaultVerifyEvery is how long an answer of Spec.Verify is reused.
	DefaultVerifyEvery = 30 * time.Second
	// MaxLifetime is the longest any forward lives.
	MaxLifetime = 12 * time.Hour
)

const (
	tokenBytes = 32
	tokenLen   = 43 // base64url of tokenBytes, without padding
	// checkTimeout bounds one Check or Verify, dialTimeout one connection.
	checkTimeout = 10 * time.Second
	dialTimeout  = 30 * time.Second
)

// Why a forward ended, as the audit log writes it.
const (
	ReasonStopped  = "stopped"
	ReasonIdle     = "idle"
	ReasonExpired  = "expired"
	ReasonLogout   = "logout"
	ReasonSession  = "session-ended"
	ReasonAccess   = "access-revoked"
	ReasonPodGone  = "pod-gone"
	ReasonCluster  = "cluster-removed"
	ReasonShutdown = "shutdown"
)

// Ended is the error of a Check, Verify or Dial that ends the forward for
// good. Any other error of theirs only refuses the request at hand.
type Ended struct{ Reason string }

func (e *Ended) Error() string { return "port forward ended: " + e.Reason }

// Errors of Create.
var (
	ErrUserLimit   = errors.New("portforward: this user has too many port forwards")
	ErrServerLimit = errors.New("portforward: the server has too many port forwards")
	ErrClosed      = errors.New("portforward: shutting down")
)

// Target is the pod port a forward is bound to. It never changes.
type Target struct {
	Cluster   string // "" is the primary cluster
	Namespace string
	Pod       string
	Port      int
	Service   string // the Service the user named, "" for a pod
}

// Spec describes a new forward.
type Spec struct {
	User string
	// Session is an opaque id of the login session, "" without one.
	Session string
	Target  Target
	// Expires is the latest moment the forward may live.
	Expires time.Time
	// Dial opens one connection to the pod port.
	Dial func(ctx context.Context) (net.Conn, error)
	// Check runs before every request and at every sweep; it must be cheap.
	Check func(ctx context.Context) error
	// Verify asks the cluster whether the forward is still allowed. It runs at
	// most once in Options.VerifyEvery. The caller has just checked all of
	// that when it creates the forward, so the first run comes later.
	Verify func(ctx context.Context) error
	// Aliases are other host names of the pod's server (pod IP, Service
	// names): a redirect to one of them stays inside the forward.
	Aliases []string
}

// Info is a forward as it can be shown. It never holds the token.
type Info struct {
	ID         string
	User       string
	Target     Target
	Created    time.Time
	LastActive time.Time
	Expires    time.Time
	BytesIn    int64 // sent to the pod
	BytesOut   int64 // received from the pod
	Requests   int   // in flight
}

// Options configure a Manager. A zero field means the default.
type Options struct {
	// Base is the base path of the server, "" or "/a/k9w".
	Base                                        string
	MaxPerUser, MaxTotal, MaxRequests, MaxConns int
	Idle, Sweep, VerifyEvery                    time.Duration
	Now                                         func() time.Time
	// OnStop is called once for every forward, when it ends.
	OnStop func(info Info, reason string)
	Logger *slog.Logger
}

// Manager holds the live forwards. It is safe for concurrent use.
type Manager struct {
	o Options

	mu sync.Mutex
	// byToken is keyed by the SHA-256 of the token: the token itself is not kept.
	byToken map[[sha256.Size]byte]*forward
	byID    map[string]*forward
	closed  bool

	// ending counts the OnStop calls under way, so that Close can wait for them.
	ending sync.WaitGroup
	cancel context.CancelFunc
	swept  chan struct{}
}

type forward struct {
	id      string
	token   [sha256.Size]byte
	spec    Spec
	created time.Time

	// ctx ends, with an *Ended cause, when the forward does.
	ctx    context.Context
	cancel context.CancelCauseFunc

	last    atomic.Int64 // UnixNano of the latest request or byte
	in, out atomic.Int64
	slots   chan struct{}
	now     func() time.Time

	vmu      sync.Mutex
	verified time.Time

	cmu   sync.Mutex
	conns map[*podConn]struct{} // nil once the forward ended

	transport *http.Transport
	proxy     *httputil.ReverseProxy
}

// New starts a Manager. Close stops it.
func New(o Options) *Manager {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&o.MaxPerUser, DefaultMaxPerUser)
	def(&o.MaxTotal, DefaultMaxTotal)
	def(&o.MaxRequests, DefaultMaxRequests)
	def(&o.MaxConns, DefaultMaxConns)
	dur := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	dur(&o.Idle, DefaultIdle)
	dur(&o.Sweep, DefaultSweep)
	dur(&o.VerifyEvery, DefaultVerifyEvery)
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m := &Manager{o: o, byToken: map[[sha256.Size]byte]*forward{}, byID: map[string]*forward{}, cancel: cancel, swept: make(chan struct{})}
	go m.sweeper(ctx)
	return m
}

// Limits returns the per-user limit and the idle timeout.
func (m *Manager) Limits() (perUser int, idle time.Duration) { return m.o.MaxPerUser, m.o.Idle }

// Room reports whether user may add a forward now; Create checks it again.
func (m *Manager) Room(user string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.roomLocked(user)
}

func (m *Manager) roomLocked(user string) error {
	if m.closed {
		return ErrClosed
	}
	n := 0
	for _, f := range m.byID {
		if f.spec.User == user {
			n++
		}
	}
	switch {
	case n >= m.o.MaxPerUser:
		return ErrUserLimit
	case len(m.byID) >= m.o.MaxTotal:
		return ErrServerLimit
	}
	return nil
}

// Create registers a forward and returns it with its token, 256 random bits.
// This is the only time the token leaves the Manager.
func (m *Manager) Create(s Spec) (Info, string, error) {
	now := m.o.Now()
	if s.User == "" || s.Dial == nil || s.Target.Pod == "" || s.Target.Port < 1 || s.Target.Port > 65535 {
		return Info{}, "", errors.New("portforward: incomplete forward")
	}
	if max := now.Add(MaxLifetime); s.Expires.IsZero() || s.Expires.After(max) {
		s.Expires = max
	}
	if !s.Expires.After(now) {
		return Info{}, "", errors.New("portforward: the forward has expired already")
	}
	s.Aliases = slices.Clone(s.Aliases)
	raw := make([]byte, tokenBytes+8)
	if _, err := rand.Read(raw); err != nil {
		return Info{}, "", err
	}
	token := base64.RawURLEncoding.EncodeToString(raw[:tokenBytes])
	f := &forward{
		id: hex.EncodeToString(raw[tokenBytes:]), token: sha256.Sum256([]byte(token)),
		spec: s, created: now, verified: now, now: m.o.Now,
		slots: make(chan struct{}, m.o.MaxRequests), conns: map[*podConn]struct{}{},
	}
	f.last.Store(now.UnixNano())
	f.ctx, f.cancel = context.WithCancelCause(context.Background())
	m.build(f)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.roomLocked(s.User); err != nil {
		f.cancel(err)
		return Info{}, "", err
	}
	m.byToken[f.token] = f
	m.byID[f.id] = f
	return f.info(), token, nil
}

// lookup returns the live forward of a token, or nil.
func (m *Manager) lookup(token string) *forward {
	if len(token) != tokenLen {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.byToken[sha256.Sum256([]byte(token))]
}

// List returns the forwards of user, oldest first.
func (m *Manager) List(user string) []Info {
	var out []Info
	for _, f := range m.all(func(f *forward) bool { return f.spec.User == user }) {
		out = append(out, f.info())
	}
	slices.SortFunc(out, func(a, b Info) int {
		if c := a.Created.Compare(b.Created); c != 0 {
			return c
		}
		return strings.Compare(a.ID, b.ID)
	})
	return out
}

func (m *Manager) all(match func(*forward) bool) []*forward {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []*forward
	for _, f := range m.byID {
		if match(f) {
			out = append(out, f)
		}
	}
	return out
}

// Stop ends the forward id of user. It reports false when the user has none of that id.
func (m *Manager) Stop(user, id string) bool {
	m.mu.Lock()
	f := m.byID[id]
	m.mu.Unlock()
	return f != nil && f.spec.User == user && m.end(f, ReasonStopped)
}

// StopUser ends every forward of user.
func (m *Manager) StopUser(user, reason string) {
	m.stopWhere(reason, func(f *forward) bool { return f.spec.User == user })
}

// StopSession ends every forward made in the login session.
func (m *Manager) StopSession(session, reason string) {
	if session != "" {
		m.stopWhere(reason, func(f *forward) bool { return f.spec.Session == session })
	}
}

// StopCluster ends every forward to the cluster ("" is the primary one).
func (m *Manager) StopCluster(cluster, reason string) {
	m.stopWhere(reason, func(f *forward) bool { return f.spec.Target.Cluster == cluster })
}

func (m *Manager) stopWhere(reason string, match func(*forward) bool) {
	for _, f := range m.all(match) {
		m.end(f, reason)
	}
}

// RecheckCluster runs Check now on every forward to the cluster.
func (m *Manager) RecheckCluster(ctx context.Context, cluster string) {
	for _, f := range m.all(func(f *forward) bool { return f.spec.Target.Cluster == cluster }) {
		_ = m.admit(ctx, f)
	}
}

// Sweep ends the forwards that expired, went idle or fail their checks.
func (m *Manager) Sweep(ctx context.Context) {
	for _, f := range m.all(func(*forward) bool { return true }) {
		if ctx.Err() != nil {
			return
		}
		_ = m.admit(ctx, f)
	}
}

func (m *Manager) sweeper(ctx context.Context) {
	defer close(m.swept)
	t := time.NewTicker(m.o.Sweep)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			m.Sweep(ctx)
		}
	}
}

// admit says whether f may serve now: not expired, not idle, and its checks
// pass. A forward that fails for good is ended here.
func (m *Manager) admit(ctx context.Context, f *forward) error {
	err := m.check(ctx, f)
	var ended *Ended
	if errors.As(err, &ended) {
		m.end(f, ended.Reason)
	}
	return err
}

func (m *Manager) check(ctx context.Context, f *forward) error {
	if cause := context.Cause(f.ctx); cause != nil {
		return cause
	}
	now := m.o.Now()
	if !now.Before(f.spec.Expires) {
		return &Ended{ReasonExpired}
	}
	if now.Sub(time.Unix(0, f.last.Load())) >= m.o.Idle {
		return &Ended{ReasonIdle}
	}
	// A caller that goes away must not cut a check short: its answer is shared.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), checkTimeout)
	defer cancel()
	if f.spec.Check != nil {
		if err := f.spec.Check(ctx); err != nil {
			return err
		}
	}
	if f.spec.Verify == nil {
		return nil
	}
	f.vmu.Lock()
	defer f.vmu.Unlock()
	if now.Sub(f.verified) < m.o.VerifyEvery {
		return nil
	}
	if err := f.spec.Verify(ctx); err != nil {
		return err
	}
	f.verified = now
	return nil
}

// end removes f, cuts its requests and connections, and reports it once.
func (m *Manager) end(f *forward, reason string) bool {
	m.mu.Lock()
	if m.byID[f.id] != f {
		m.mu.Unlock()
		return false
	}
	delete(m.byID, f.id)
	delete(m.byToken, f.token)
	m.ending.Add(1)
	m.mu.Unlock()
	defer m.ending.Done()

	f.cancel(&Ended{reason})
	f.closeConns()
	f.transport.CloseIdleConnections()
	if m.o.OnStop != nil {
		m.o.OnStop(f.info(), reason)
	}
	return true
}

// Close ends every forward and returns when OnStop has run for each.
func (m *Manager) Close() {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.stopWhere(ReasonShutdown, func(*forward) bool { return true })
	m.cancel()
	<-m.swept
	m.ending.Wait()
}

func (f *forward) touch() { f.last.Store(f.now().UnixNano()) }

func (f *forward) info() Info {
	return Info{
		ID: f.id, User: f.spec.User, Target: f.spec.Target, Created: f.created,
		LastActive: time.Unix(0, f.last.Load()), Expires: f.spec.Expires,
		BytesIn: f.in.Load(), BytesOut: f.out.Load(), Requests: len(f.slots),
	}
}

// dial connects to the pod for the transport of f. The connection ends with
// the forward.
func (f *forward) dial(ctx context.Context, _, _ string) (net.Conn, error) {
	ctx, cancel := context.WithTimeout(ctx, dialTimeout)
	defer cancel()
	stop := context.AfterFunc(f.ctx, cancel)
	defer stop()
	c, err := f.spec.Dial(ctx)
	if err != nil {
		return nil, err
	}
	pc := &podConn{Conn: c, f: f}
	f.cmu.Lock()
	defer f.cmu.Unlock()
	if f.conns == nil {
		_ = c.Close()
		return nil, context.Cause(f.ctx)
	}
	f.conns[pc] = struct{}{}
	return pc, nil
}

func (f *forward) closeConns() {
	f.cmu.Lock()
	conns := f.conns
	f.conns = nil
	f.cmu.Unlock()
	for c := range conns {
		_ = c.Conn.Close()
	}
}

// podConn counts the bytes of a connection to the pod; bytes are activity.
type podConn struct {
	net.Conn
	f *forward
}

func (c *podConn) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if n > 0 {
		c.f.out.Add(int64(n))
		c.f.touch()
	}
	return n, err
}

func (c *podConn) Write(p []byte) (int, error) {
	n, err := c.Conn.Write(p)
	if n > 0 {
		c.f.in.Add(int64(n))
		c.f.touch()
	}
	return n, err
}

func (c *podConn) Close() error {
	c.f.cmu.Lock()
	delete(c.f.conns, c)
	c.f.cmu.Unlock()
	return c.Conn.Close()
}
