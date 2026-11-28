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

	"github.com/QuanBlue/w9s/internal/kube"
)

// Connection limits.
const (
	pingInterval   = 30 * time.Second
	writeTimeout   = 10 * time.Second
	readLimit      = 64 << 10 // also bounds one stdin frame
	sendQueueLen   = 512
	sendQueueBytes = 4 << 20
	// Log and exec streams wait while the queue is above these marks, which
	// stops them reading from the API server. Table frames never wait; the
	// hard caps above drop the client instead.
	streamHighBytes = 1 << 20
	streamHighLen   = sendQueueLen / 2

	defaultRecheck  = 60 * time.Second
	defaultExecIdle = 15 * time.Minute
	defaultMaxExec  = 2
)

// Handler serves /ws.
type Handler struct {
	Hub *Hub
	// Origin is the only accepted Origin header value (scheme://host[:port]).
	Origin string
	// Identify authenticates the upgrade request.
	Identify func(*http.Request) (kube.Identity, error)
	// MaxSubs is the per-connection limit on subscriptions plus log streams.
	MaxSubs int
	Logger  *slog.Logger

	// Streams opens logs and exec. Nil answers both with 501.
	Streams StreamerFunc
	// ExecEnabled is features.exec. When false exec answers 403 feature_disabled.
	ExecEnabled bool
	// Dev skips the step-up check: dev mode has no accounts.
	Dev bool
	// StepUp is called with the upgrade request at every exec start outside
	// dev mode; an error answers 401 stepup_required. Nil refuses exec.
	StepUp func(*http.Request) error
	// Recheck is called with the upgrade request every RecheckInterval
	// (default 60 s); an error closes the socket. Nil disables it.
	Recheck         func(*http.Request) error
	RecheckInterval time.Duration
	// MaxExec is the per-connection exec limit (default 2).
	MaxExec int
	// ExecIdleTimeout ends an exec session without input (default 15 min).
	ExecIdleTimeout time.Duration
	// Auditor records exec start and end (default: slog to Logger).
	Auditor Auditor
	// ClientIP returns the client address for audit records (default RemoteAddr).
	ClientIP func(*http.Request) string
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
	if !CheckOrigin(r.Header.Get("Origin"), h.Origin) {
		writeErr(w, http.StatusForbidden, "forbidden_origin", "origin not allowed")
		return
	}
	id, err := h.Identify(r)
	if err != nil {
		var ce codedError
		if errors.As(err, &ce) && ce.HTTPStatus() >= 400 {
			writeErr(w, ce.HTTPStatus(), ce.ErrorCode(), "authentication required")
			return
		}
		writeErr(w, http.StatusUnauthorized, "unauthenticated", "authentication required")
		return
	}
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
	ctx, cancel := context.WithCancel(r.Context())
	cn := &conn{
		h: h, ws: c, hub: h.Hub, id: id, maxSubs: h.MaxSubs, cancel: cancel, ctx: ctx, req: r,
		out:     make(chan outFrame, sendQueueLen),
		space:   make(chan struct{}, 1),
		subs:    map[string]*Sub{},
		streams: map[string]*ioStream{},
		log:     log,
	}
	cn.run(ctx)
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
	b   []byte
}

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
	drop   sync.Once

	mu      sync.Mutex
	subs    map[string]*Sub
	streams map[string]*ioStream // logs and exec

	wg sync.WaitGroup // stream goroutines
}

func (c *conn) run(ctx context.Context) {
	defer c.cleanup()
	go c.writer(ctx)
	go c.pinger(ctx)
	if c.h != nil && c.h.Recheck != nil {
		go c.rechecker(ctx)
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
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
}

func (c *conn) writer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-c.out:
			c.queued.Add(-int64(len(f.b)))
			typ := websocket.MessageText
			if f.bin {
				typ = websocket.MessageBinary
			}
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.ws.Write(wctx, typ, f.b)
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
			if err := c.h.Recheck(c.req); err != nil {
				c.log.Info("closing websocket: session no longer valid", "user", c.id.Username)
				// Close first so the client sees why; it waits for the client's reply.
				_ = c.ws.Close(websocket.StatusPolicyViolation, "session ended")
				c.cancel()
				return
			}
		}
	}
}

// enqueue queues a text frame without blocking.
func (c *conn) enqueue(f []byte) { c.enqueueFrame(outFrame{b: f}) }

// enqueueFrame queues a frame without blocking. A client that cannot keep
// up is disconnected instead of letting the queue grow.
func (c *conn) enqueueFrame(f outFrame) {
	if c.queued.Add(int64(len(f.b))) > sendQueueBytes {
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
	case OpResize:
		c.resize(m)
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

// countsLocked returns subscriptions plus log streams, and exec sessions.
func (c *conn) countsLocked() (subsAndLogs, execs int) {
	subsAndLogs = len(c.subs)
	for _, st := range c.streams {
		if st.exec {
			execs++
		} else {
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

	s := &Sub{ID: m.ID, Selectors: kube.Selectors{Label: m.LabelSelector, Field: m.FieldSelector}}
	if !c.register(s) {
		return
	}
	if err := c.hub.Subscribe(c.id, gvr, m.NS, s); err != nil {
		c.subscribeFailed(s, err)
	}
}

// stats starts a header figures stream. It counts as a subscription.
func (c *conn) stats(m ClientMsg) {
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
	s.Ended = func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.subs[s.ID] == s {
			delete(c.subs, s.ID)
		}
	}

	c.mu.Lock()
	if st := c.streams[s.ID]; st != nil {
		delete(c.streams, s.ID)
		st.cancel()
	}
	old := c.subs[s.ID]
	if n, _ := c.countsLocked(); old == nil && n >= c.maxSubs {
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
