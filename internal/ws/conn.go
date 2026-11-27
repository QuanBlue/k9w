package ws

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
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
	readLimit      = 16 << 10
	sendQueueLen   = 512
	sendQueueBytes = 4 << 20
)

// Handler serves /ws.
type Handler struct {
	Hub *Hub
	// Origin is the only accepted Origin header value (scheme://host[:port]).
	Origin string
	// Identify authenticates the upgrade request.
	Identify func(*http.Request) (kube.Identity, error)
	// MaxSubs is the per-connection subscription limit.
	MaxSubs int
	Logger  *slog.Logger
}

// CheckOrigin reports whether the Origin header exactly matches the
// configured origin. There is no bypass.
func CheckOrigin(got, want string) bool {
	return want != "" && got == want
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if !CheckOrigin(r.Header.Get("Origin"), h.Origin) {
		writeErr(w, http.StatusForbidden, "forbidden_origin", "origin not allowed")
		return
	}
	id, err := h.Identify(r)
	if err != nil {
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
		ws: c, hub: h.Hub, id: id, maxSubs: h.MaxSubs, cancel: cancel,
		out:  make(chan []byte, sendQueueLen),
		subs: map[string]*Sub{},
		log:  log,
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

type conn struct {
	ws      *websocket.Conn
	hub     *Hub
	id      kube.Identity
	maxSubs int
	log     *slog.Logger
	cancel  context.CancelFunc

	out    chan []byte
	queued atomic.Int64
	drop   sync.Once

	mu   sync.Mutex
	subs map[string]*Sub
}

func (c *conn) run(ctx context.Context) {
	defer c.cleanup()
	go c.writer(ctx)
	go c.pinger(ctx)
	for {
		typ, data, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			c.enqueue(errFrame("", http.StatusBadRequest, "binary frames are not supported"))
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
	c.mu.Unlock()
	for _, s := range subs {
		c.hub.Unsubscribe(s)
	}
	_ = c.ws.Close(websocket.StatusNormalClosure, "")
}

func (c *conn) writer(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case f := <-c.out:
			c.queued.Add(-int64(len(f)))
			wctx, cancel := context.WithTimeout(ctx, writeTimeout)
			err := c.ws.Write(wctx, websocket.MessageText, f)
			cancel()
			if err != nil {
				c.cancel()
				return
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

// enqueue queues a frame without blocking. A client that cannot keep up is
// disconnected instead of letting the queue grow.
func (c *conn) enqueue(f []byte) {
	if c.queued.Add(int64(len(f))) > sendQueueBytes {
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

func (c *conn) handle(data []byte) {
	m, err := ParseClientMsg(data)
	if err != nil {
		c.enqueue(errFrame("", http.StatusBadRequest, err.Error()))
		return
	}
	switch m.Op {
	case OpSub:
		c.sub(m)
	case OpUnsub:
		c.unsub(m.ID)
	case OpLogs, OpExec, OpResize, OpClose:
		c.enqueue(errFrame(m.ID, http.StatusNotImplemented, "op "+m.Op+" is not available in this build"))
	default:
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, "unknown op"))
	}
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

	s := &Sub{ID: m.ID}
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
	old := c.subs[m.ID]
	if old == nil && len(c.subs) >= c.maxSubs {
		c.mu.Unlock()
		c.enqueue(errFrame(m.ID, http.StatusTooManyRequests, "too many subscriptions on this connection"))
		return
	}
	c.subs[m.ID] = s
	c.mu.Unlock()
	if old != nil {
		c.hub.Unsubscribe(old)
	}

	if err := c.hub.Subscribe(c.id, gvr, m.NS, s); err != nil {
		c.mu.Lock()
		if c.subs[m.ID] == s {
			delete(c.subs, m.ID)
		}
		c.mu.Unlock()
		code := http.StatusInternalServerError
		if errors.Is(err, kube.ErrNoImpersonation) {
			code = http.StatusForbidden
		}
		c.log.Error("subscribe failed", "err", err)
		c.enqueue(errFrame(m.ID, code, "cannot open the watch"))
	}
}

func (c *conn) unsub(id string) {
	c.mu.Lock()
	s := c.subs[id]
	delete(c.subs, id)
	c.mu.Unlock()
	if s != nil {
		c.hub.Unsubscribe(s)
	}
}
