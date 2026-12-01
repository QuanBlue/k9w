package ws

import (
	"context"
	"fmt"
	"io"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Log streams may go past the subscription limit by the headroom; table
// subscriptions may not.
func TestLogHeadroom(t *testing.T) {
	block := func(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
		pr, pw := io.Pipe()
		go func() { <-ctx.Done(); pw.Close() }()
		return pr, nil
	}
	c, _ := streamServer(t, &fakeStreamer{logs: block}, func(h *Handler) { h.MaxSubs, h.LogHeadroom = 2, 3 })
	logs := func(id string) {
		write(t, c, fmt.Sprintf(`{"op":"logs","id":%q,"ns":"default","pod":"p","follow":true}`, id))
	}
	sub := func(id, ns string) {
		write(t, c, fmt.Sprintf(`{"op":"sub","id":%q,"gvr":"v1/pods","ns":%q}`, id, ns))
	}
	subscribed := func(id string) {
		t.Helper()
		for _, want := range []string{"cols", "rows"} {
			if f := readFrame(t, c); f.T != want || f.ID != id {
				t.Fatalf("sub %s: got %+v", id, f)
			}
		}
	}
	refused := func(id string) {
		t.Helper()
		if f := readFrame(t, c); f.T != "err" || f.ID != id || f.Code != 429 || f.Reason != "" {
			t.Fatalf("%s: got %+v", id, f)
		}
	}
	// Three log streams are more than MaxSubs; a table still fits.
	logs("l1")
	logs("l2")
	logs("l3")
	sub("s1", "default")
	subscribed("s1")
	sub("s2", "a")
	subscribed("s2")
	// Table subscriptions stop at MaxSubs even with total room left (4 < 5 after l3 closes).
	write(t, c, `{"op":"close","id":"l3"}`)
	sub("s3", "b")
	refused("s3")
	// Logs fill the rest: MaxSubs + LogHeadroom = 5 in all.
	logs("l3")
	logs("l4")
	refused("l4")
	// And a table subscription needs total room too.
	write(t, c, `{"op":"unsub","id":"s2"}`)
	logs("l4")
	sub("s2", "a")
	refused("s2")
}

// Many log streams waking together must not overshoot the send queue.
func TestSendStreamOneAtATime(t *testing.T) {
	c := &conn{
		out: make(chan outFrame, sendQueueLen), space: make(chan struct{}, 1), gate: make(chan struct{}, 1),
		streams: map[string]*ioStream{}, ctx: context.Background(),
	}
	frame := make([]byte, 400<<10)
	var wg sync.WaitGroup
	var sts []*ioStream
	for i := range DefaultLogHeadroom + 12 {
		st := c.newStream(fmt.Sprint(i), false)
		c.streams[st.id] = st
		sts = append(sts, st)
	}
	for _, st := range sts {
		wg.Add(1)
		go func() {
			defer wg.Done()
			c.sendStream(st, outFrame{b: frame})
		}()
	}
	time.Sleep(200 * time.Millisecond)
	if q, limit := c.queued.Load(), int64(streamHighBytes+len(frame)); q > limit {
		t.Fatalf("queued %d bytes, want at most %d", q, limit)
	}
	// Streams waiting for their turn end when they are closed.
	for _, st := range sts {
		st.cancel()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("senders did not stop on cancel")
	}
}
