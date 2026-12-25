package ws

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

// pingInterval is how often a socket is pinged (a var for tests).
var pingInterval = 30 * time.Second

// Connection limits.
const (
	writeTimeout = 10 * time.Second
	// One message: an assistant turn of ai.MaxTurnBytes plus the envelope
	// around it (op, id of up to maxIDLen). Also bounds one stdin frame.
	readLimit      = ai.MaxTurnBytes + 4<<10
	sendQueueLen   = 512
	sendQueueBytes = 4 << 20
	// Log and exec streams wait while the queue is above these marks, which
	// stops them reading from the API server. Table frames never wait; the
	// hard caps above drop the client instead.
	streamHighBytes = 1 << 20
	streamHighLen   = sendQueueLen / 2

	defaultRecheck = 60 * time.Second
	// A new subscription or log stream re-checks the session unless it passed a
	// check this recently; a shell always does.
	recheckFresh    = 5 * time.Second
	defaultExecIdle = 15 * time.Minute
	defaultMaxExec  = 2

	// Open sockets, per user and for the whole process.
	defaultMaxConnsPerUser = 16
	defaultMaxConns        = 256
	// DefaultLogHeadroom is how many log streams a connection may hold beyond
	// MaxSubs: the aggregated logs of a workload follow up to 20 containers
	// (web/src/logs/aggregate.ts) and also watch its pods (ADR 0011). Table
	// subscriptions do not get these slots.
	DefaultLogHeadroom = 20

	// Sub and logs operations of one identity, shared by all its connections: a
	// burst, then a steady rate. Each new subscription can cost the API server a
	// full list.
	subBurst  = 50
	subPerSec = 10
)

// ClusterDebug holds per-cluster debug container settings resolved for one
// cluster (from Admin > Clusters > Edit > Debug or deployment defaults).
type ClusterDebug struct {
	Enabled       bool
	NodeEnabled   bool
	NodeNamespace string
}

// Handler serves /ws.
type Handler struct {
	Hub *Hub
	// Origin is the only accepted Origin header value (scheme://host[:port]).
	Origin string
	// Identify authenticates the upgrade request.
	Identify func(*http.Request) (kube.Identity, error)
	// MaxSubs is the per-connection limit on subscriptions. Log streams count
	// against it too, and may go LogHeadroom past it.
	MaxSubs int
	// LogHeadroom is the room only log streams have beyond MaxSubs (default 0).
	LogHeadroom int
	Logger      *slog.Logger

	// Streams opens logs and exec. Nil answers both with 501.
	Streams StreamerFunc
	// ExecEnabled is features.exec. When false exec answers 403 feature_disabled.
	// ExecEnabledFn, when set, overrides ExecEnabled dynamically at runtime.
	ExecEnabled   bool
	ExecEnabledFn func() bool
	// DebugEnabled is features.debug (ephemeral and copy-pod debug).
	// DebugEnabledFn, when set, overrides DebugEnabled dynamically at runtime.
	DebugEnabled   bool
	DebugEnabledFn func() bool
	// DebugConfig holds global debug settings (allowlist, profiles, TTL).
	// DebugConfigFn, when set, overrides DebugConfig dynamically at runtime.
	DebugConfig   config.Debug
	DebugConfigFn func() config.Debug
	// ClusterDebugFn returns the per-cluster debug settings for a cluster id.
	// Nil falls back to enabled=true with DebugConfig's NodeEnabled/NodeNamespace
	// (for standalone ws unit tests).
	ClusterDebugFn func(cluster string) ClusterDebug
	// Dev skips the step-up check: dev mode has no accounts.
	Dev bool
	// StepUp is called with the upgrade request at every exec start outside
	// dev mode; an error answers 401 stepup_required. Nil refuses exec.
	StepUp func(*http.Request) error
	// Recheck is called with the upgrade request every RecheckInterval
	// (default 60 s); an error closes the socket. Nil disables it.
	Recheck         func(*http.Request) error
	RecheckInterval time.Duration
	// RecheckOpen, when set, is the check of what is already open: it is used
	// at every periodic re-check instead of Recheck, and may accept a session
	// that Recheck, the gate of anything new, refuses (a session a step-up
	// replaced). Nil uses Recheck for both.
	RecheckOpen func(*http.Request) error
	// AccessInterval is how often the cluster is asked whether what is open is
	// still allowed (default 60 s).
	AccessInterval time.Duration
	// RecheckFresh is how long a passed re-check also covers new
	// subscriptions and log streams (default 5 s).
	RecheckFresh time.Duration
	// MaxExec is the per-connection exec limit (default 2). It is raised to the
	// per-user limit: one browser tab may hold all the terminals of its user.
	MaxExec int
	// ExecIdleTimeout ends an exec session without input (default 15 min).
	// ExecIdleFn, when set, overrides ExecIdleTimeout dynamically at runtime.
	ExecIdleTimeout time.Duration
	ExecIdleFn      func() time.Duration
	// ExecMaxLifetime ends an exec session however busy (default 4 h).
	ExecMaxLifetime time.Duration
	// MaxExecPerUser limits the terminals (shells and debug sessions) of one
	// user over all sockets and clusters of this process (default 8).
	// MaxExecPerUserFn, when set, overrides it at runtime
	// (terminal-max-sessions).
	MaxExecPerUser   int
	MaxExecPerUserFn func() int
	// TerminalFileMax caps one file transfer through a terminal (default
	// 20 MiB); TerminalFileMaxFn, when set, overrides it at runtime
	// (terminal-file-max-bytes).
	TerminalFileMax   int64
	TerminalFileMaxFn func() int64
	// TermResolve returns the identity the caller of a file transfer has now
	// on cluster (the session's). It must equal the session's identity, or
	// the session is not theirs any more. Nil: id with that cluster.
	TermResolve func(r *http.Request, id kube.Identity, cluster string) (kube.Identity, error)
	// Auditor records exec start and end (default: slog to Logger).
	Auditor Auditor
	// ClientIP returns the client address for audit records (default RemoteAddr).
	ClientIP func(*http.Request) string
	// MaxConnsPerUser (default 16) and MaxConns (default 256) limit the open
	// sockets; an upgrade over a limit answers 429.
	MaxConnsPerUser int
	MaxConns        int
	// AI runs assistant turns (op "ai"). Nil answers the op with 403.
	AI Assistant
	// AIEnabledFn, when set, says whether the assistant is switched on now.
	AIEnabledFn func() bool
	// Protect is asked before a subscription, log stream or shell in a
	// namespace (pod is the pod of the last two). It returns a message when id must not reach ns (and audits
	// the refusal); the op then answers 403 namespace_protected. Nil allows all.
	Protect func(id kube.Identity, ip, op, ns, pod string) string
	// Refused, when set, is told of a refusal that has no audit line to count
	// it from: an upgrade refused for its origin or its session (upgrade
	// true), or a shell the cluster refused (false). It must not block.
	Refused func(r *http.Request, upgrade bool, user string, what AuditEvent)

	mu      sync.Mutex
	live    map[uint64]liveConn
	limits  map[string]*bucket // sub/logs rate limit by identity key
	conns   map[*conn]struct{} // the open sockets, for CloseCluster
	lastID  uint64
	closing bool
	done    sync.WaitGroup // one per live connection

	shells map[string]int // open shells by user
	// terms are the live terminal sessions by token (terminal.go), and
	// transfers the file transfers running by user.
	terms     map[string]*termSession
	transfers map[string]int
	logSeen   map[string]time.Time // log reads recorded lately
	// hangupWait is how long a shell gets to end after a hang-up (tests).
	hangupWait time.Duration
}

type liveConn struct {
	identity string
	cancel   context.CancelFunc
}

// bucket is a token bucket: subBurst tokens, refilled at subPerSec.
type bucket struct {
	mu     sync.Mutex
	tokens float64
	at     time.Time
}

// full reports whether the bucket has refilled completely by now.
func (b *bucket) full(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.at.IsZero() || b.tokens+now.Sub(b.at).Seconds()*subPerSec >= subBurst
}

// allow takes one token.
func (b *bucket) allow(now time.Time) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.at.IsZero() {
		b.tokens = subBurst
	} else {
		b.tokens = min(subBurst, b.tokens+now.Sub(b.at).Seconds()*subPerSec)
	}
	b.at = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// bucketFor returns the shared bucket of an identity. Buckets that have
// refilled are forgotten, so a user cannot reset one by reconnecting while it
// is still empty, and the map does not grow with every user ever seen.
func (h *Handler) bucketFor(key string, now time.Time) *bucket {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.limits == nil {
		h.limits = map[string]*bucket{}
	}
	if len(h.limits) > 256 {
		for k, b := range h.limits {
			if k != key && b.full(now) {
				delete(h.limits, k)
			}
		}
	}
	b := h.limits[key]
	if b == nil {
		b = &bucket{}
		h.limits[key] = b
	}
	return b
}

// admit registers a connection of identity. It returns the function that ends
// the registration, or the HTTP status to refuse with.
func (h *Handler) admit(identity string, cancel context.CancelFunc) (func(), int) {
	perUser, total := h.MaxConnsPerUser, h.MaxConns
	if perUser <= 0 {
		perUser = defaultMaxConnsPerUser
	}
	if total <= 0 {
		total = defaultMaxConns
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.closing {
		return nil, http.StatusServiceUnavailable
	}
	own := 0
	for _, c := range h.live {
		if c.identity == identity {
			own++
		}
	}
	if own >= perUser || len(h.live) >= total {
		return nil, http.StatusTooManyRequests
	}
	if h.live == nil {
		h.live = map[uint64]liveConn{}
	}
	h.lastID++
	n := h.lastID
	h.live[n] = liveConn{identity, cancel}
	h.done.Add(1)
	return func() {
		h.mu.Lock()
		delete(h.live, n)
		h.mu.Unlock()
		h.done.Done()
	}, 0
}

// Shutdown refuses new connections, cancels the live ones and waits until they
// have ended, so that every exec_end audit line is written. http.Server's
// Shutdown does not cover hijacked connections.
func (h *Handler) Shutdown(ctx context.Context) error {
	h.mu.Lock()
	h.closing = true
	for _, c := range h.live {
		c.cancel()
	}
	h.mu.Unlock()
	ended := make(chan struct{})
	go func() {
		h.done.Wait()
		close(ended)
	}()
	select {
	case <-ended:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// CloseAll cancels every live connection (watches, log streams, shells) and
// keeps accepting new ones: a restore took the lock (ADR 0016), and what was
// open belongs to sessions it ends.
func (h *Handler) CloseAll() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, c := range h.live {
		c.cancel()
	}
}

// CheckOrigin reports whether the Origin header exactly matches the
// configured origin. There is no bypass.
func CheckOrigin(got, want string) bool {
	return want != "" && got == want
}

// codedError matches errors that carry an API error code (server.CodedError).
type codedError interface {
	error
	HTTPStatus() int
	ErrorCode() string
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	refused := func() {
		if h.Refused != nil {
			h.Refused(r, true, "", AuditEvent{})
		}
	}
	if !CheckOrigin(r.Header.Get("Origin"), h.Origin) {
		refused()
		writeErr(w, http.StatusForbidden, "forbidden_origin", "origin not allowed")
		return
	}
	id, err := h.Identify(r)
	if err != nil {
		var ce codedError
		coded := errors.As(err, &ce) && ce.HTTPStatus() >= 400
		if !coded || ce.HTTPStatus() == http.StatusUnauthorized || ce.HTTPStatus() == http.StatusForbidden {
			refused()
		}
		if coded {
			writeErr(w, ce.HTTPStatus(), ce.ErrorCode(), "authentication required")
			return
		}
		writeErr(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	release, status := h.admit(id.Key(), cancel)
	switch status {
	case http.StatusTooManyRequests:
		writeErr(w, status, "too_many_connections", "too many open connections; close another tab and try again")
		return
	case http.StatusServiceUnavailable:
		writeErr(w, status, "shutting_down", "the server is shutting down")
		return
	}
	defer release()
	// The server-wide read/write timeouts must not cut a long-lived socket.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Time{})
	_ = rc.SetWriteDeadline(time.Time{})

	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{
		// Second, independent origin check in the library, same single origin.
		OriginPatterns:  []string{escapePattern(h.Origin)},
		CompressionMode: websocket.CompressionDisabled,
	})
	if err != nil {
		return // Accept already wrote the response
	}
	c.SetReadLimit(readLimit)

	log := h.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	cn := &conn{
		h: h, ws: c, hub: h.Hub, id: id, maxSubs: h.MaxSubs, cancel: cancel, ctx: ctx, req: r,
		out:     make(chan outFrame, sendQueueLen),
		space:   make(chan struct{}, 1),
		gate:    make(chan struct{}, 1),
		subs:    map[string]*Sub{},
		streams: map[string]*ioStream{},
		log:     log,
	}
	h.mu.Lock()
	if h.conns == nil {
		h.conns = map[*conn]struct{}{}
	}
	h.conns[cn] = struct{}{}
	h.mu.Unlock()
	defer func() {
		h.mu.Lock()
		delete(h.conns, cn)
		h.mu.Unlock()
	}()
	cn.run(ctx)
}

// CloseCluster ends everything open on cluster ("" is the primary one):
// watches and stats (through the hub), log streams and shells. Each stream is
// told with an err frame, reason "unknown_cluster", so that the page shows
// its "Unknown cluster" notice at once, and is then cancelled; the socket stays
// open and is closed by the next session check, which finds the cluster gone.
func (h *Handler) CloseCluster(cluster string) {
	if h.Hub != nil {
		h.Hub.DropCluster(cluster)
	}
	h.mu.Lock()
	var cs []*conn
	for c := range h.conns {
		if c.id.Cluster == cluster {
			cs = append(cs, c)
		}
	}
	h.mu.Unlock()
	for _, c := range cs {
		c.clusterGone()
	}
}

// clusterGone ends the streams and subscriptions still open on the
// connection's cluster, after telling the client about each.
func (c *conn) clusterGone() {
	c.mu.Lock()
	subs, streams := c.subs, c.streams
	c.subs = map[string]*Sub{}
	c.streams = map[string]*ioStream{}
	body := unknownClusterBody()
	for id := range subs {
		c.enqueue(withID(id, body))
	}
	for id := range streams {
		c.enqueue(withID(id, body))
	}
	c.mu.Unlock()
	for _, s := range subs {
		c.hub.Unsubscribe(s)
	}
	for _, st := range streams {
		st.stop(endCluster)
	}
}

// escapePattern makes origin a literal path.Match pattern.
func escapePattern(origin string) string {
	var b strings.Builder
	for _, r := range origin {
		if strings.ContainsRune(`*?[]\`, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

func writeErr(w http.ResponseWriter, status int, code, message string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]string{"code": code, "message": message}})
}

type outFrame struct {
	bin bool
	// head, when set, is written before b in the same message: the id of a
	// subscription, so that b can be a frame body shared by its subscribers.
	head []byte
	b    []byte
}

func (f outFrame) size() int64 { return int64(len(f.head) + len(f.b)) }

type conn struct {
	h       *Handler
	ws      *websocket.Conn
	hub     *Hub
	id      kube.Identity
	maxSubs int
	log     *slog.Logger
	ctx     context.Context
	cancel  context.CancelFunc
	req     *http.Request

	out    chan outFrame
	queued atomic.Int64
	space  chan struct{} // signalled after each write
	gate   chan struct{} // held by the one stream that is queueing a frame
	drop   sync.Once

	mu      sync.Mutex
	subs    map[string]*Sub
	streams map[string]*ioStream // logs and exec

	wg sync.WaitGroup // stream goroutines

	// local is the sub rate limit of a connection that has no handler.
	local bucket
	okAt  atomic.Int64 // unix nanoseconds of the last passed session check
}

// allowSub takes one token from the identity's sub bucket, which all the
// connections of the identity share.
func (c *conn) allowSub(now time.Time) bool {
	if c.h == nil {
		return c.local.allow(now)
	}
	return c.h.bucketFor(c.id.Key(), now).allow(now)
}

func (c *conn) run(ctx context.Context) {
	defer c.cleanup()
	go c.writer(ctx)
	go c.pinger(ctx)
	if c.h != nil && c.h.Recheck != nil {
		go c.rechecker(ctx)
	}
	if c.h != nil && c.h.Streams != nil {
		go c.accessRechecker(ctx)
	}
	for {
		typ, data, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		if typ == websocket.MessageBinary {
			c.stdin(data)
			continue
		}
		c.handle(data)
	}
}

func (c *conn) cleanup() {
	c.cancel()
	c.mu.Lock()
	subs := c.subs
	c.subs = map[string]*Sub{}
	streams := c.streams
	c.streams = map[string]*ioStream{}
	c.mu.Unlock()
	for _, s := range subs {
		c.hub.Unsubscribe(s)
	}
	for _, st := range streams {
		st.cancel()
	}
	c.wg.Wait()
	// Close waits up to 5 s for the client's close frame; a client that is not
	// reading (a stuck tab, a test) would hold a shutdown's drain that long.
	closed := make(chan struct{})
	go func() {
		_ = c.ws.Close(websocket.StatusNormalClosure, "")
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(closeWait):
		// Stop waiting. CloseNow would not help: once Close has started, the
		// library makes it wait for the same handshake (up to 5 s). Close ends
		// the connection by itself when that wait is over.
	}
}

// write sends f as one message.
func (c *conn) write(ctx context.Context, typ websocket.MessageType, f outFrame) error {
	if f.head == nil {
		return c.ws.Write(ctx, typ, f.b)
	}
	w, err := c.ws.Writer(ctx, typ)
	if err != nil {
		return err
	}
	if _, err := w.Write(f.head); err != nil {
		return err
	}
	if _, err := w.Write(f.b); err != nil {
		return err
	}
	return w.Close()
}

// closeWait bounds how long a closing connection waits for the client's answer
// (a var for tests).
var closeWait = time.Second

func (c *conn) writer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-c.out:
			c.queued.Add(-f.size())
			typ := websocket.MessageText
			if f.bin {
				typ = websocket.MessageBinary
			}
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.write(wctx, typ, f)
			cancel()
			if err != nil {
				c.cancel()
				return
			}
			select {
			case c.space <- struct{}{}:
			default:
			}
		}
	}
}

func (c *conn) pinger(ctx context.Context) {
	t := time.NewTicker(pingInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			pctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.ws.Ping(pctx)
			cancel()
			if err != nil {
				c.cancel()
				return
			}
		}
	}
}

// rechecker closes the socket when the session behind it is no longer valid.
func (c *conn) rechecker(ctx context.Context) {
	d := c.h.RecheckInterval
	if d <= 0 {
		d = defaultRecheck
	}
	t := time.NewTicker(d)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if !c.stillValid() {
				return
			}
		}
	}
}

// sessionValid runs the session re-check now. When it fails the socket is
// closed (which ends every stream on it) and false is returned. It is also
// the gate of every new log stream and shell, so a session that was revoked,
// or whose groups changed, cannot start one in the window between two periodic
// re-checks. Without a Recheck hook the session is taken as valid.
func (c *conn) sessionValid() bool {
	if c.h == nil || c.h.Recheck == nil {
		return true
	}
	if err := c.h.Recheck(c.req); err == nil {
		c.okAt.Store(time.Now().UnixNano())
		return true
	}
	return c.sessionEnded()
}

// stillValid is the check of what is already open (RecheckOpen). It does not
// let anything new start.
func (c *conn) stillValid() bool {
	if c.h == nil || c.h.RecheckOpen == nil {
		return c.sessionValid()
	}
	if err := c.h.RecheckOpen(c.req); err == nil {
		return true
	}
	return c.sessionEnded()
}

// sessionEnded ends what is open and closes the socket. It returns false.
func (c *conn) sessionEnded() bool {
	c.log.Info("closing websocket: session no longer valid", "user", c.id.Username)
	// The streams first: closing waits for the client's reply, and no input
	// may reach a shell meanwhile.
	c.endAll(endSession)
	// Close first so the client sees why; it waits for the client's reply.
	_ = c.ws.Close(websocket.StatusPolicyViolation, "session ended")
	c.cancel()
	return false
}

// sessionFresh is sessionValid, unless the session passed a check less than
// RecheckFresh ago: a view that opens many subscriptions does not cost a
// session lookup each.
func (c *conn) sessionFresh() bool {
	fresh := recheckFresh
	if c.h != nil && c.h.RecheckFresh > 0 {
		fresh = c.h.RecheckFresh
	}
	if time.Since(time.Unix(0, c.okAt.Load())) < fresh {
		return true
	}
	return c.sessionValid()
}

// RecheckCluster re-checks the sessions of every open socket on cluster ("" is
// the primary one) now instead of at their next periodic check, and closes the
// ones that are no longer valid: it is for a change of the groups that may use
// a cluster (allowedGroups), where the users that lost access must not keep
// their open watches, log streams and shells.
func (h *Handler) RecheckCluster(cluster string) {
	h.mu.Lock()
	var cs []*conn
	for c := range h.conns {
		if c.id.Cluster == cluster {
			cs = append(cs, c)
		}
	}
	h.mu.Unlock()
	for _, c := range cs {
		go c.stillValid() // closing waits for the client's reply
	}
}

// protected answers an op that targets a protected namespace with 403 and
// reports true. op is "sub", "logs" or "exec".
func (c *conn) protected(m ClientMsg, op string) bool {
	if c.h == nil || c.h.Protect == nil || m.NS == "" {
		return false
	}
	msg := c.h.Protect(c.id, c.clientIP(), op, m.NS, m.Pod)
	if msg == "" {
		return false
	}
	c.enqueue(errReasonFrame(m.ID, http.StatusForbidden, "namespace_protected", msg))
	return true
}

// enqueue queues a text frame without blocking.
func (c *conn) enqueue(f []byte) { c.enqueueFrame(outFrame{b: f}) }

// enqueueFrame queues a frame without blocking. A client that cannot keep
// up is disconnected instead of letting the queue grow.
func (c *conn) enqueueFrame(f outFrame) {
	if c.queued.Add(f.size()) > sendQueueBytes {
		c.slow()
		return
	}
	select {
	case c.out <- f:
	default:
		c.slow()
	}
}

func (c *conn) slow() {
	c.drop.Do(func() {
		c.log.Warn("dropping slow websocket client")
		go func() { _ = c.ws.Close(websocket.StatusPolicyViolation, "client too slow") }()
		c.cancel()
	})
}

// waitSpace blocks while the send queue is above the stream marks. This is
// the backpressure for logs and exec: a waiting stream stops reading from
// the API server. It returns false when ctx ends.
func (c *conn) waitSpace(ctx context.Context) bool {
	for c.queued.Load() > streamHighBytes || len(c.out) > streamHighLen {
		t := time.NewTimer(50 * time.Millisecond)
		select {
		case <-c.space:
		case <-t.C:
		case <-ctx.Done():
			t.Stop()
			return false
		}
		t.Stop()
	}
	return ctx.Err() == nil
}

func (c *conn) handle(data []byte) {
	m, err := ParseClientMsg(data)
	if err != nil {
		c.enqueue(errFrame("", http.StatusBadRequest, err.Error()))
		return
	}
	switch m.Op {
	case OpSub:
		c.sub(m)
	case OpStats:
		c.stats(m)
	case OpUnsub, OpClose:
		c.release(m.ID)
	case OpLogs:
		c.logs(m)
	case OpExec:
		c.exec(m)
	case OpDebug:
		c.debug(m)
	case OpResize:
		c.resize(m)
	case OpAI:
		c.ai(m)
	default:
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, "unknown op"))
	}
}

// release ends whatever stream uses id. Nothing more is sent for it.
func (c *conn) release(id string) {
	c.mu.Lock()
	s := c.subs[id]
	delete(c.subs, id)
	st := c.streams[id]
	delete(c.streams, id)
	c.mu.Unlock()
	if s != nil {
		c.hub.Unsubscribe(s)
	}
	if st != nil {
		st.cancel()
	}
}

// logHeadroom is the room log streams have beyond maxSubs.
func (c *conn) logHeadroom() int {
	if c.h == nil {
		return 0
	}
	return max(c.h.LogHeadroom, 0)
}

// countsLocked returns subscriptions plus log streams, and exec sessions.
func (c *conn) countsLocked() (subsAndLogs, execs int) {
	subsAndLogs = len(c.subs)
	for _, st := range c.streams {
		if st.exec {
			execs++
		} else if !st.ai {
			subsAndLogs++
		}
	}
	return subsAndLogs, execs
}

// sub starts a subscription. A sub for an id that is already active
// replaces it; the new cols frame tells the client to rebuild the table.
func (c *conn) sub(m ClientMsg) {
	gvr, err := kube.ParseGVR(m.GVR)
	if err != nil {
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, err.Error()))
		return
	}
	if !kube.ValidNamespace(m.NS) {
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, "invalid namespace"))
		return
	}
	if !validSelector(m.LabelSelector) || !validSelector(m.FieldSelector) {
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, "invalid or too long selector"))
		return
	}
	if c.protected(m, "sub") {
		return
	}
	if !c.sessionFresh() {
		return
	}

	if !c.allowSub(time.Now()) {
		c.release(m.ID)
		c.enqueue(errReasonFrame(m.ID, http.StatusTooManyRequests, "rate_limited", "too many subscription requests; wait a few seconds"))
		return
	}

	s := &Sub{ID: m.ID, Selectors: kube.Selectors{Label: m.LabelSelector, Field: m.FieldSelector}}
	s.Listed = func(ns string, err error) { c.auditList(gvr, ns, err) }
	if !c.register(s) {
		return
	}
	if err := c.hub.Subscribe(c.id, gvr, m.NS, s); err != nil {
		c.subscribeFailed(s, err)
	}
}

// stats starts a header figures stream. It counts as a subscription.
func (c *conn) stats(m ClientMsg) {
	if !c.sessionFresh() {
		return
	}
	if !c.allowSub(time.Now()) {
		c.release(m.ID)
		c.enqueue(errReasonFrame(m.ID, http.StatusTooManyRequests, "rate_limited", "too many subscription requests; wait a few seconds"))
		return
	}
	s := &Sub{ID: m.ID}
	if !c.register(s) {
		return
	}
	if err := c.hub.SubscribeStats(c.id, s); err != nil {
		c.subscribeFailed(s, err)
	}
}

// register makes s the live subscription for its id, replacing any stream
// with that id. It answers 429 and returns false over the limit.
func (c *conn) register(s *Sub) bool {
	// Frames reach the queue only while s is the live sub for its id, so a
	// replaced or released sub can never write into its successor's stream.
	s.Send = func(f []byte) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.subs[s.ID] == s {
			c.enqueue(f)
		}
	}
	head := idHead(s.ID)
	s.SendBody = func(body []byte) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.subs[s.ID] == s {
			c.enqueueFrame(outFrame{head: head, b: body[1:]})
		}
	}
	s.Ended = func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.subs[s.ID] == s {
			delete(c.subs, s.ID)
		}
	}
	s.Wait = func() bool { return c.waitSpace(c.ctx) }

	c.mu.Lock()
	if st := c.streams[s.ID]; st != nil {
		delete(c.streams, s.ID)
		st.cancel()
	}
	old := c.subs[s.ID]
	if n, _ := c.countsLocked(); old == nil && (len(c.subs) >= c.maxSubs || n >= c.maxSubs+c.logHeadroom()) {
		c.mu.Unlock()
		c.enqueue(errFrame(s.ID, http.StatusTooManyRequests, "too many subscriptions on this connection"))
		return false
	}
	c.subs[s.ID] = s
	c.mu.Unlock()
	if old != nil {
		c.hub.Unsubscribe(old)
	}
	return true
}

func (c *conn) subscribeFailed(s *Sub, err error) {
	c.mu.Lock()
	if c.subs[s.ID] == s {
		delete(c.subs, s.ID)
	}
	c.mu.Unlock()
	if errors.Is(err, ErrTooManyWatches) {
		c.log.Warn("watch budget full", "user", c.id.Username)
		c.enqueue(errReasonFrame(s.ID, http.StatusTooManyRequests, "too_many_watches", tooManyWatchesMsg))
		return
	}
	code := http.StatusInternalServerError
	if kube.IsIdentityError(err) {
		code = http.StatusForbidden
	}
	c.log.Error("subscribe failed", "err", err)
	c.enqueue(errFrame(s.ID, code, "cannot open the watch"))
}

func (c *conn) clientIP() string {
	if c.h != nil && c.h.ClientIP != nil {
		return c.h.ClientIP(c.req)
	}
	if c.req == nil {
		return ""
	}
	host, _, err := net.SplitHostPort(c.req.RemoteAddr)
	if err != nil {
		return c.req.RemoteAddr
	}
	return host
}
