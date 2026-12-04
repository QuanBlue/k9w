package ws

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/kube"
)

func limitHub(src Source, opt HubOptions) *Hub {
	opt.Tick, opt.Linger = 10*time.Millisecond, time.Minute
	return NewHub(func(kube.Identity) (Source, error) { return src, nil }, opt)
}

func TestHubWatchBudgets(t *testing.T) {
	h := limitHub(newFakeSource([]kube.Row{testRow("u1", "a", "x")}), HubOptions{MaxWatchesPerIdentity: 2, MaxWatches: 3})
	defer h.Close()
	alice, bob := kube.Identity{Username: "alice"}, kube.Identity{Username: "bob"}
	open := func(id kube.Identity, i int) (*Sub, error) {
		s, r := newSub(t, fmt.Sprint(i))
		s.Selectors = kube.Selectors{Label: fmt.Sprintf("n=%d", i)}
		err := h.Subscribe(id, pods, "default", s)
		if err == nil {
			r.snapshot(t)
		}
		return s, err
	}
	first, _ := open(alice, 1)
	if _, err := open(alice, 2); err != nil {
		t.Fatal(err)
	}
	if _, err := open(alice, 3); !errors.Is(err, ErrTooManyWatches) {
		t.Fatalf("per identity: %v", err)
	}
	// A lingering watch counts, and makes way for a new one.
	h.Unsubscribe(first)
	if _, err := open(alice, 3); err != nil || h.Watches() != 2 {
		t.Fatalf("eviction: %v, %d watches", err, h.Watches())
	}
	bobs, err := open(bob, 4)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := open(bob, 5); !errors.Is(err, ErrTooManyWatches) {
		t.Fatalf("process: %v", err)
	}
	h.Unsubscribe(bobs)
	if _, err := open(bob, 5); err != nil || h.Watches() != 3 {
		t.Fatalf("eviction: %v, %d watches", err, h.Watches())
	}
}

// blockedSource never finishes a list.
type blockedSource struct{ Source }

func (blockedSource) ListTable(ctx context.Context, _ kube.GVR, _ string, _ kube.Selectors, _ string) (*kube.Table, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestHubReleaseBeforeFirstListStopsAtOnce(t *testing.T) {
	h := limitHub(blockedSource{}, HubOptions{})
	defer h.Close()
	s, _ := newSub(t, "1")
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s); err != nil {
		t.Fatal(err)
	}
	h.Unsubscribe(s)
	if n := h.Watches(); n != 0 {
		t.Fatalf("%d watches", n)
	}
}

// goneSource lists fine and refuses every watch with 410.
type goneSource struct{ *fakeSource }

func (goneSource) WatchTable(context.Context, kube.GVR, string, kube.Selectors, string) (Stream, error) {
	return nil, &kube.StatusError{Code: http.StatusGone}
}

func TestHubRelistBacksOff(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h := limitHub(goneSource{src}, HubOptions{RetryBase: 20 * time.Millisecond})
	defer h.Close()
	s, _ := newSub(t, "1")
	s.Send = func([]byte) {}
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s); err != nil {
		t.Fatal(err)
	}
	time.Sleep(500 * time.Millisecond)
	// One immediate re-list, then waits of at least 10, 20, 40, 80, 160 ms.
	if n := src.listCount(); n < 3 || n > 8 {
		t.Fatalf("%d lists in 500 ms", n)
	}
}

func TestHubBackoffResetsAfterHealthyWatch(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h := limitHub(src, HubOptions{RetryBase: time.Hour, HealthyAfter: 20 * time.Millisecond})
	defer h.Close()
	s, _ := newSub(t, "1")
	s.Send = func([]byte) {}
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		st := stream(t, src)
		time.Sleep(40 * time.Millisecond)
		st.ev <- &kube.StatusError{Code: http.StatusGone}
	}
	stream(t, src) // every 410 after a healthy watch re-lists at once
}

func TestRetryDelay(t *testing.T) {
	for n := 1; n < 20; n++ {
		full := backoff(time.Second, n)
		if d := retryDelay(time.Second, n, nil); d < full/2 || d > full || d > 30*time.Second {
			t.Fatalf("attempt %d: %v", n, d)
		}
	}
	asked := func(d time.Duration) error { return &kube.StatusError{Code: 429, RetryAfter: d} }
	if d := retryDelay(time.Second, 1, asked(40*time.Second)); d != 40*time.Second {
		t.Fatalf("Retry-After: %v", d)
	}
	if d := retryDelay(time.Second, 1, asked(time.Hour)); d != maxRetryAfter {
		t.Fatalf("Retry-After cap: %v", d)
	}
}

// limitServer serves a Handler for the user named in the query.
func limitServer(t *testing.T, hub *Hub, opt func(*Handler)) (string, *Handler) {
	t.Helper()
	t.Cleanup(hub.Close)
	srv := httptest.NewServer(nil)
	hd := &Handler{
		Hub: hub, Origin: srv.URL, MaxSubs: 8,
		Identify: func(r *http.Request) (kube.Identity, error) {
			return kube.Identity{Username: r.URL.Query().Get("u")}, nil
		},
	}
	if opt != nil {
		opt(hd)
	}
	srv.Config.Handler = hd
	t.Cleanup(srv.Close)
	return srv.URL, hd
}

func TestConnectionLimits(t *testing.T) {
	url, _ := limitServer(t, limitHub(newFakeSource(), HubOptions{}), func(h *Handler) { h.MaxConnsPerUser, h.MaxConns = 1, 2 })
	// try returns the connection, or the status that refused it.
	try := func(user string) (*websocket.Conn, int) {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		c, resp, err := websocket.Dial(ctx, "ws"+url[len("http"):]+"?u="+user,
			&websocket.DialOptions{HTTPHeader: http.Header{"Origin": {url}}})
		if err != nil {
			if resp == nil {
				t.Fatal(err)
			}
			return nil, resp.StatusCode
		}
		t.Cleanup(func() { c.CloseNow() })
		return c, 0
	}
	a, _ := try("alice")
	if _, code := try("alice"); code != http.StatusTooManyRequests {
		t.Fatalf("per user: %d", code)
	}
	if _, code := try("bob"); code != 0 {
		t.Fatalf("bob: %d", code)
	}
	if _, code := try("carol"); code != http.StatusTooManyRequests {
		t.Fatalf("process: %d", code)
	}
	a.CloseNow()
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		_, code := try("alice")
		if code == 0 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("slot not freed: %d", code)
		}
	}
}

func TestSubRefusalsAre429Frames(t *testing.T) {
	url, _ := limitServer(t, limitHub(newFakeSource(), HubOptions{MaxWatchesPerIdentity: 1}), nil)
	c, _, err := dial(t, url, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	send := func(msg string) {
		if err := c.Write(context.Background(), websocket.MessageText, []byte(msg)); err != nil {
			t.Fatal(err)
		}
	}
	// nextErr reads to the first err frame.
	nextErr := func() frame {
		for {
			if f := readFrame(t, c); f.T == "err" {
				return f
			}
		}
	}
	send(`{"op":"sub","id":"a","gvr":"v1/pods","ns":"default"}`)
	send(`{"op":"sub","id":"b","gvr":"v1/pods","ns":"other"}`)
	if f := nextErr(); f.ID != "b" || f.Code != 429 || f.Reason != "too_many_watches" {
		t.Fatalf("%+v", f)
	}
	for range subBurst + 5 {
		send(`{"op":"sub","id":"a","gvr":"v1/pods","ns":"default"}`)
	}
	if f := nextErr(); f.Code != 429 || f.Reason != "rate_limited" {
		t.Fatalf("%+v", f)
	}
}

// slowExit takes a while to return after its shell is cancelled.
type slowExit struct{ started chan struct{} }

func (s slowExit) Logs(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
	return nil, errors.New("unused")
}

func (s slowExit) Exec(ctx context.Context, _, _ string, o kube.ExecOptions) (int, error) {
	o.Resize() // as client-go does once the API server accepted the exec
	close(s.started)
	<-ctx.Done()
	time.Sleep(200 * time.Millisecond)
	return -1, ctx.Err()
}

func TestShutdownWaitsForExecEnd(t *testing.T) {
	src := slowExit{make(chan struct{})}
	aud := &recAuditor{}
	url, hd := limitServer(t, limitHub(newFakeSource(), HubOptions{}), func(h *Handler) {
		h.Streams = func(kube.Identity) (Streamer, error) { return src, nil }
		h.ExecEnabled, h.Dev, h.Auditor = true, true, aud
	})
	c, _, err := dial(t, url, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	if err := c.Write(context.Background(), websocket.MessageText, []byte(execMsg("s0"))); err != nil {
		t.Fatal(err)
	}
	select {
	case <-src.started:
	case <-time.After(2 * time.Second):
		t.Fatal("no shell")
	}
	go func() { // answer the close handshake
		for {
			if _, _, err := c.Read(context.Background()); err != nil {
				return
			}
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := hd.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if ev := aud.events(); len(ev) != 2 || ev[1].Action != "exec.end" {
		t.Fatalf("audit at shutdown: %+v", ev)
	}
}

func rowsOf(n int) []kube.Row {
	rows := make([]kube.Row, n)
	for i := range rows {
		rows[i] = testRow(fmt.Sprint("u", i), fmt.Sprint("p", i), "x")
	}
	return rows
}

func TestHubDefaultRowBudgets(t *testing.T) {
	var o HubOptions
	o.defaults()
	if o.MaxRowsPerIdentity != DefaultMaxRowsPerIdentity || o.MaxRows != DefaultMaxRows || o.MaxRows < o.MaxRowsPerIdentity {
		t.Fatalf("%+v", o)
	}
	// Normal use: a dozen views of a few thousand rows fit.
	if 12*5000 > o.MaxRowsPerIdentity {
		t.Fatal("the per-identity row budget is too small for normal use")
	}
}

func TestHubRowBudgets(t *testing.T) {
	h := limitHub(newFakeSource(rowsOf(10)), HubOptions{MaxRowsPerIdentity: 20, MaxRows: 30})
	defer h.Close()
	alice, bob, carol := kube.Identity{Username: "alice"}, kube.Identity{Username: "bob"}, kube.Identity{Username: "carol"}
	open := func(id kube.Identity, i int) (*Sub, error) {
		s, r := newSub(t, fmt.Sprint(i))
		s.Selectors = kube.Selectors{Label: fmt.Sprintf("n=%d", i)}
		err := h.Subscribe(id, pods, "default", s)
		if err == nil {
			r.snapshot(t)
		}
		return s, err
	}
	// 10 rows each: two fit the budget of 20, a third is refused.
	for i := 1; i <= 2; i++ {
		if _, err := open(alice, i); err != nil {
			t.Fatalf("alice %d: %v", i, err)
		}
	}
	if _, err := open(alice, 4); !errors.Is(err, ErrTooManyWatches) {
		t.Fatalf("per identity: %v", err)
	}
	// Another identity has its own budget until the process one is full.
	if _, err := open(bob, 5); err != nil {
		t.Fatal(err)
	}
	if _, err := open(bob, 6); !errors.Is(err, ErrTooManyWatches) { // bob: 10 < 20, but the process holds 30 >= 30
		t.Fatalf("process (bob): %v", err)
	}
	if _, err := open(carol, 7); !errors.Is(err, ErrTooManyWatches) {
		t.Fatalf("process: %v", err)
	}
}

func TestHubRowBudgetEvictsLingeringWatches(t *testing.T) {
	h := limitHub(newFakeSource(rowsOf(10)), HubOptions{MaxRowsPerIdentity: 20})
	defer h.Close()
	alice := kube.Identity{Username: "alice"}
	open := func(i int) (*Sub, error) {
		s, r := newSub(t, fmt.Sprint(i))
		s.Selectors = kube.Selectors{Label: fmt.Sprintf("n=%d", i)}
		err := h.Subscribe(alice, pods, "default", s)
		if err == nil {
			r.snapshot(t)
		}
		return s, err
	}
	a, _ := open(1)
	b, _ := open(2) // 10 < 20 admitted: 20 rows now
	if _, err := open(3); !errors.Is(err, ErrTooManyWatches) {
		t.Fatalf("%v", err)
	}
	h.Unsubscribe(a)
	h.Unsubscribe(b)
	// Both linger; making room drops the one idle longest, and the rows fit.
	if _, err := open(3); err != nil || h.Watches() != 2 {
		t.Fatalf("%v, %d watches", err, h.Watches())
	}
}

// A watch admitted while empty that then lists more than the budget is ended
// with the same error a refusal gets.
func TestHubRowBudgetEndsAWatchThatGrowsPast(t *testing.T) {
	h := limitHub(newFakeSource(rowsOf(30)), HubOptions{MaxRowsPerIdentity: 20})
	defer h.Close()
	s, r := newSub(t, "1")
	if err := h.Subscribe(kube.Identity{Username: "alice"}, pods, "default", s); err != nil {
		t.Fatal(err)
	}
	for {
		f := r.next(t)
		if f.T == "err" {
			if f.Code != 429 || f.Reason != "too_many_watches" {
				t.Fatalf("%+v", f)
			}
			break
		}
	}
	for deadline := time.Now().Add(2 * time.Second); h.Watches() != 0; time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("watch not removed")
		}
	}
}
