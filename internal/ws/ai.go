package ws

// The assistant over the socket (docs/api.md, appendix F): op "ai" runs one
// turn as a stream, like a log stream, and every event of the turn is one text
// frame {"id":..,"t":"ai",...}. The assistant itself lives in internal/ai.

import (
	"context"
	"encoding/json"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
)

// Assistant runs the turns of the assistant. *ai.Service implements it.
type Assistant interface {
	// Turn runs one turn for id and reports it through emit; it returns when
	// the turn is over or ctx ends. emit returning false means the browser is
	// gone or the stream was closed.
	Turn(ctx context.Context, id kube.Identity, ip netip.Addr, msg json.RawMessage, emit func(ai.Event) bool)
}

// Text from the model arrives in many small pieces; they are sent at most this
// often, or at once when a different event follows, so the order is kept.
const (
	aiTextTick  = 50 * time.Millisecond
	aiTextBytes = 16 << 10 // flush early beyond this much buffered text
)

// ai starts a turn. At most one runs per connection, and it counts against
// neither the subscription nor the exec limit.
func (c *conn) ai(m ClientMsg) {
	if c.h == nil || c.h.AI == nil {
		c.enqueue(errReasonFrame(m.ID, http.StatusForbidden, "feature_disabled", "the assistant is not enabled on this server"))
		return
	}
	if !c.sessionFresh() {
		return
	}
	st := c.newStream(m.ID, false)
	st.ai = true
	c.mu.Lock()
	for _, other := range c.streams {
		if other.ai && !other.aiDone {
			c.mu.Unlock()
			st.cancel()
			c.enqueue(errReasonFrame(m.ID, http.StatusTooManyRequests, "busy", "an assistant turn is already running on this connection"))
			return
		}
	}
	c.mu.Unlock()
	c.release(m.ID) // a sub or log stream with this id is replaced, as for logs
	c.mu.Lock()
	c.streams[m.ID] = st
	c.mu.Unlock()

	var ip netip.Addr
	if a, err := netip.ParseAddr(c.clientIP()); err == nil {
		ip = a.Unmap()
	}
	asst, msg := c.h.AI, m.AI
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer c.endStream(st)
		out := &aiOut{c: c, st: st}
		asst.Turn(st.ctx, c.id, ip, msg, out.emit)
		out.finish()
	}()
}

// aiOut turns the events of a turn into frames, coalescing text.
type aiOut struct {
	c  *conn
	st *ioStream

	mu    sync.Mutex
	text  strings.Builder
	timer *time.Timer
}

// emit is the callback given to the assistant.
func (o *aiOut) emit(ev ai.Event) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.st.ctx.Err() != nil {
		return false
	}
	if ev.Ev == ai.EvText {
		o.text.WriteString(ev.Text)
		switch {
		case o.text.Len() >= aiTextBytes:
			return o.flushLocked()
		case o.timer == nil:
			o.timer = time.AfterFunc(aiTextTick, o.tick)
		}
		return true
	}
	if !o.flushLocked() {
		return false
	}
	if ev.Ev == ai.EvDone {
		// The turn is over (it is saved and counted before this event). The browser may ask the
		// next question as soon as it reads the frame, before Turn has returned here.
		o.c.mu.Lock()
		o.st.aiDone = true
		o.c.mu.Unlock()
	}
	return o.c.sendStream(o.st, outFrame{b: aiFrame(o.st.id, ev)})
}

// tick flushes text that has waited a full interval.
func (o *aiOut) tick() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.timer = nil
	o.flushLocked()
}

// finish sends what is still buffered, after the turn has returned.
func (o *aiOut) finish() {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.flushLocked()
	if o.timer != nil {
		o.timer.Stop()
		o.timer = nil
	}
}

// flushLocked sends the buffered text as one frame.
func (o *aiOut) flushLocked() bool {
	if o.timer != nil {
		o.timer.Stop()
		o.timer = nil
	}
	if o.text.Len() == 0 {
		return true
	}
	t := o.text.String()
	o.text.Reset()
	return o.c.sendStream(o.st, outFrame{b: aiFrame(o.st.id, ai.Event{Ev: ai.EvText, Text: t})})
}

// aiFrame is {"id":..,"t":"ai", <the fields of ev>}. Event always has "ev", so
// its encoding is never the empty object.
func aiFrame(id string, ev ai.Event) []byte {
	b, _ := json.Marshal(ev)
	body := make([]byte, 0, len(b)+12)
	body = append(body, `{"t":"ai",`...)
	body = append(body, b[1:]...)
	return withID(id, body)
}
