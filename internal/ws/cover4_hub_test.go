package ws

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/volstats"
)

func hubOf(src Source, opt HubOptions) *Hub {
	if opt.Tick == 0 {
		opt.Tick = 20 * time.Millisecond
	}
	if opt.Linger == 0 {
		opt.Linger = time.Minute
	}
	if opt.RetryBase == 0 {
		opt.RetryBase = time.Hour
	}
	return NewHub(func(kube.Identity) (Source, error) { return src, nil }, opt)
}

// the one watch of h.
func onlyWatch(t *testing.T, h *Hub) *watch {
	t.Helper()
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.watches) != 1 {
		t.Fatalf("%d watches", len(h.watches))
	}
	for _, w := range h.watches {
		return w
	}
	return nil
}

// A first page that does not come in SlowList makes the table stale, for the
// subscribers there are and for a new one.
func TestSlowFirstPageIsStale(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
		src.hold = make(chan struct{})
		h := hubOf(src, HubOptions{SlowList: time.Second})
		s1, r1 := newSub(t, "a")
		_ = h.Subscribe(kube.DevIdentity(), pods, "default", s1)
		if f := r1.next(t); f.T != "stale" || f.Code != http.StatusGatewayTimeout {
			t.Fatalf("got %+v", f)
		}
		s2, r2 := newSub(t, "b")
		_ = h.Subscribe(kube.DevIdentity(), pods, "default", s2)
		if f := r2.next(t); f.T != "stale" || f.Code != http.StatusGatewayTimeout {
			t.Fatalf("got %+v", f)
		}
		close(src.hold)
		if names := r1.snapshot(t); !slices.Equal(names, []string{"a"}) {
			t.Fatalf("names %v", names)
		}
		h.Close()
	})
}

func badRow(uid string) kube.Row {
	r := testRow(uid, "bad-"+uid, "x")
	r.Cells = []json.RawMessage{json.RawMessage(`{bad`)}
	return r
}

// Rows without a UID, or that cannot be encoded, are left out of lists and
// events.
func TestRowsThatCannotBeShown(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("", "no-uid", "x"), badRow("u0"), testRow("u1", "a", "x")})
	h := testHub(src)
	t.Cleanup(h.Close)
	s, r := newSub(t, "a")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	if names := r.snapshot(t); !slices.Equal(names, []string{"a"}) {
		t.Fatalf("names %v", names)
	}
	st := stream(t, src)
	st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("", "no-uid-2", "x"), badRow("u9")}}
	st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("u2", "b", "x")}}
	f := r.next(t)
	if f.T != "diff" || len(f.Add) != 1 || f.Add[0].Name != "b" || len(f.Upd)+len(f.Del) != 0 {
		t.Fatalf("got %+v", f)
	}
}

// A watch the API server refuses for good ends its table.
func TestWatchRefusedForGood(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h := testHub(src)
	t.Cleanup(h.Close)
	s, r := newSub(t, "a")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	r.snapshot(t)
	stream(t, src).ev <- &kube.StatusError{Code: http.StatusForbidden, Message: "watch is forbidden"}
	if f := r.next(t); f.T != "err" || f.Code != http.StatusForbidden || f.Message != "watch is forbidden" {
		t.Fatalf("got %+v", f)
	}
	select {
	case <-r.ended:
	case <-time.After(2 * time.Second):
		t.Fatal("not ended")
	}
}

// The first failed list makes the table stale with the API server's answer;
// the watch ends during the wait before the next try.
func TestListFailureStaleThenClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newFakeSource()
		src.listErr = &kube.StatusError{Code: http.StatusServiceUnavailable, Message: "etcd is busy"}
		h := hubOf(src, HubOptions{})
		s, r := newSub(t, "a")
		_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
		if f := r.next(t); f.T != "stale" || f.Code != 503 || f.Message != "etcd is busy" {
			t.Fatalf("got %+v", f)
		}
		synctest.Wait() // waiting to retry
		h.Close()
	})
}

// A watch that ends at once waits before it resumes; it can be closed then.
func TestWatchEndsAtOnceThenClosed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
		h := hubOf(src, HubOptions{})
		s, r := newSub(t, "a")
		_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
		r.snapshot(t)
		(<-src.streams).Close() // io.EOF right away
		synctest.Wait()         // waiting to resume
		if n := len(src.streams); n != 0 {
			t.Fatalf("resumed %d times without waiting", n)
		}
		h.Close()
	})
}

// The messages of a watch whose loop is busy wait; a watch that ends meanwhile
// drops them (the fetch goroutine returns instead of blocking).
func TestFetchStopsWhenTheWatchEnds(t *testing.T) {
	// busyWatch is a watch whose loop is stuck sending a diff to a subscriber
	// that does not take it, so that the messages of fetch queue up.
	busyWatch := func(t *testing.T, retryBase time.Duration) (*Hub, *fakeSource, *fakeStream, *watch, chan struct{}) {
		src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
		h := hubOf(src, HubOptions{RetryBase: retryBase, Tick: time.Second, SlowList: 100 * time.Hour})
		gate := make(chan struct{})
		s, r := newSub(t, "a")
		send := s.Send
		var block atomic.Bool
		s.Send = func(b []byte) {
			send(b)
			if block.Load() {
				<-gate
			}
		}
		_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
		r.snapshot(t)
		st := <-src.streams
		w := onlyWatch(t, h)
		block.Store(true)
		st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("u2", "b", "x")}}
		time.Sleep(2 * time.Second) // the tick sends the diff: the loop blocks
		synctest.Wait()
		return h, src, st, w, gate
	}
	t.Run("events", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h, _, st, w, gate := busyWatch(t, time.Hour)
			for range 5 {
				st.ev <- kube.Event{Type: kube.Modified}
			}
			synctest.Wait() // four queued, one being sent
			w.cancel()
			synctest.Wait() // fetch gave up the send
			close(gate)
			h.Close()
		})
	})
	t.Run("stale", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			h, src, st, w, gate := busyWatch(t, time.Second)
			for range 4 {
				st.ev <- kube.Event{Type: kube.Modified}
			}
			synctest.Wait() // four queued: the queue is full
			src.setListErr(&kube.StatusError{Code: http.StatusServiceUnavailable, Message: "down"})
			st.ev <- io.ErrUnexpectedEOF // re-list after a pause, which fails
			time.Sleep(time.Hour)        // past the pause
			synctest.Wait()              // sending the stale frame
			w.cancel()
			synctest.Wait() // fetch gave up the send
			close(gate)
			h.Close()
		})
	})
}

// A subscriber that leaves while its snapshot is replayed gets nothing more;
// one that leaves while held frames are drained neither.
func TestReplayOfALeavingSubscriber(t *testing.T) {
	src := newFakeSource(bigRows(2, 500, 10)...)
	h := testHub(src)
	t.Cleanup(h.Close)
	first, rec := newSub(t, "first")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", first)
	rec.snapshot(t)
	st := stream(t, src)

	gate := make(chan bool)
	s, r := newSub(t, "late")
	s.Wait = func() bool { return <-gate }
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	if f := r.next(t); f.T != "cols" {
		t.Fatalf("got %+v", f)
	}
	h.Unsubscribe(s)
	gate <- true // room, but s has left
	r.none(t, 50*time.Millisecond)

	// Held frames: s2 gets its snapshot, then leaves while the held diff waits.
	s2, r2 := newSub(t, "late2")
	s2.Wait = func() bool { return <-gate }
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s2)
	r2.next(t) // cols
	st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("new", "zzz", "x")}}
	if f := rec.next(t); f.T != "diff" {
		t.Fatalf("got %+v", f)
	}
	gate <- true
	gate <- true
	for range 2 {
		if f := r2.next(t); f.T != "rows" {
			t.Fatalf("got %+v", f)
		}
	}
	// Draining: waiting for room for the held diff.
	go h.Unsubscribe(s2)
	waitUntil(t, "s2 gone", func() bool {
		w := onlyWatch(t, h)
		w.mu.Lock()
		defer w.mu.Unlock()
		_, ok := w.subs[s2]
		return !ok
	})
	gate <- true
	r2.none(t, 50*time.Millisecond)
}

// statsSource reads metrics through fn.
type statsSource struct {
	*metricsSource
	nodeMetrics func() (map[string]kube.Usage, error)
}

func (s *statsSource) NodeMetrics(context.Context, kube.Selectors) (map[string]kube.Usage, error) {
	return s.nodeMetrics()
}

// Dropping a cluster ends its stats polls: the subscribers are told, and a
// poll that was reading stops.
func TestDropClusterEndsStats(t *testing.T) {
	src := &statsSource{metricsSource: newMetricsSource(newFakeSource())}
	h := hubOf(src, HubOptions{UsageInterval: time.Hour})
	t.Cleanup(h.Close)
	dropped := make(chan struct{})
	src.nodeMetrics = func() (map[string]kube.Usage, error) {
		h.DropCluster("")
		close(dropped)
		return nil, nil
	}
	s, r := newSub(t, "st")
	if err := h.SubscribeStats(kube.DevIdentity(), s); err != nil {
		t.Fatal(err)
	}
	<-dropped
	if f := r.next(t); f.T != "err" || f.Reason != ReasonUnknownCluster {
		t.Fatalf("got %+v", f)
	}
	select {
	case <-r.ended:
	case <-time.After(2 * time.Second):
		t.Fatal("not ended")
	}
	waitUntil(t, "the poll gone", func() bool { h.mu.Lock(); defer h.mu.Unlock(); return len(h.stats) == 0 })
}

// One identity's full watch budget closes its own idle watches, never another's.
func TestEvictOwnWatchesOnly(t *testing.T) {
	src := newFakeSource()
	h := hubOf(src, HubOptions{MaxWatchesPerIdentity: 1, Linger: time.Hour})
	t.Cleanup(h.Close)
	alice, bob := kube.Identity{Username: "alice"}, kube.Identity{Username: "bob"}
	for _, id := range []kube.Identity{alice, bob} {
		s, r := newSub(t, "a")
		_ = h.Subscribe(id, pods, "default", s)
		r.snapshot(t)
		h.Unsubscribe(s) // lingers
	}
	s, _ := newSub(t, "b")
	if err := h.Subscribe(alice, kube.GVR{Version: "v1", Resource: "configmaps"}, "default", s); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var keys []string
	for k := range h.watches {
		keys = append(keys, k.identity+" "+k.gvr.Resource)
	}
	slices.Sort(keys)
	if len(keys) != 2 || keys[0] != alice.Key()+" configmaps" || keys[1] != bob.Key()+" pods" {
		t.Fatalf("watches %v", keys)
	}
}

// A re-list keeps the usage of the rows it had until the next poll.
func TestRelistCarriesUsage(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "p1", "x")})
	ms := newMetricsSource(src)
	ms.pod = map[string]kube.Usage{"default/p1": {CPU: 250, Mem: 64 << 20}}
	h := hubOf(ms, HubOptions{UsageInterval: 10 * time.Millisecond})
	t.Cleanup(h.Close)
	s, r := newSub(t, "a")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	var withUsage []json.RawMessage
	for withUsage == nil {
		f := r.next(t)
		if f.T == "diff" && len(f.Upd) == 1 {
			withUsage = f.Upd[0].Cells
		}
	}
	// The rows of the re-list carry the usage they had (a fresh list alone has
	// none: n/a until the next poll).
	stream(t, src).ev <- &kube.StatusError{Code: http.StatusGone, Message: "too old"}
	for {
		f := r.next(t)
		if f.T == "rows" {
			if len(f.Rows) != 1 || !slices.EqualFunc(f.Rows[0].Cells, withUsage, func(a, b json.RawMessage) bool { return string(a) == string(b) }) {
				t.Fatalf("re-listed %s, had %s", mustJSON(f.Rows), mustJSON(withUsage))
			}
			return
		}
	}
}

func mustJSON(v any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestApplyUsage(t *testing.T) {
	(&watch{}).applyUsageLocked(pollResult{}) // no layout yet: nothing to do
	lay := newLayout(extPods, []kube.Column{{Name: "Name", Type: "string"}})
	row := testRow("u1", "p1", "x")
	row.Object.Metadata.Namespace = "default"
	e, err := lay.encode(&row)
	if err != nil || e.u == nil {
		t.Fatalf("%+v %v", e, err)
	}
	w := &watch{lay: lay,
		table:   map[string]entry{"plain": {uid: "plain"}},
		pending: map[string]pend{"u1": {e: e}, "gone": {deleted: true}},
	}
	w.applyUsageLocked(pollResult{usage: map[string]kube.Usage{"default/p1": {CPU: 5, Mem: 6}}})
	if p := w.pending["u1"]; p.e.u == nil || p.e.u.cpu != 5 || p.e.u.mem != 6 {
		t.Fatalf("pending %+v", p.e.u)
	}
	if _, ok := w.pending["plain"]; ok || !w.pending["gone"].deleted || len(w.pending) != 2 {
		t.Fatalf("pending %+v", w.pending)
	}
}

// pollMetrics is a MetricsSource for poll: pods answers each call in turn.
type pollMetrics struct {
	*metricsSource
	pods func(n int) (map[string]kube.Usage, error)
	n    int
}

func (p *pollMetrics) PodMetrics(context.Context, string, kube.Selectors) (map[string]kube.Usage, error) {
	p.n++
	return p.pods(p.n)
}

func pollWatch() *watch {
	h := &Hub{opt: HubOptions{Logger: slog.New(slog.DiscardHandler)}}
	h.opt.defaults()
	listed := make(chan struct{})
	close(listed)
	return &watch{hub: h, ext: extPods, listed: listed, subs: map[*Sub]struct{}{{}: {}}}
}

func TestPollEnds(t *testing.T) {
	// Ended before the first list.
	w := &watch{listed: make(chan struct{})}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	w.poll(ctx, nil, nil)

	// Metrics recover, then the watch ends during a poll.
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		out := make(chan pollResult)
		pm := &pollMetrics{pods: func(n int) (map[string]kube.Usage, error) {
			switch n {
			case 1:
				return nil, &kube.StatusError{Code: http.StatusServiceUnavailable}
			case 2:
				return map[string]kube.Usage{"a/b": {CPU: 1}}, nil
			}
			cancel()
			return nil, nil
		}}
		done := make(chan struct{})
		go func() { pollWatch().poll(ctx, pm, out); close(done) }()
		if r := <-out; r.usage != nil {
			t.Fatalf("failed poll %+v", r)
		}
		if r := <-out; r.usage["a/b"].CPU != 1 {
			t.Fatalf("poll %+v", r)
		}
		<-done
	})

	// The watch ends while a result waits to be taken.
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		pm := &pollMetrics{pods: func(int) (map[string]kube.Usage, error) { return nil, nil }}
		done := make(chan struct{})
		go func() { pollWatch().poll(ctx, pm, make(chan pollResult)); close(done) }()
		synctest.Wait()
		cancel()
		<-done
	})
}

func volWatch(subs bool) *watch {
	listed := make(chan struct{})
	close(listed)
	w := &watch{listed: listed, subs: map[*Sub]struct{}{}}
	if subs {
		w.subs[&Sub{}] = struct{}{}
	}
	return w
}

func TestPollVolumesEnds(t *testing.T) {
	// Ended before the first list.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	(&watch{listed: make(chan struct{})}).pollVolumes(ctx, newFakeVolumes(), nil)

	// run polls in a bubble; steps drives it. Everything is made in the bubble.
	run := func(t *testing.T, steps func(w *watch, vs *fakeVolumes, out chan pollResult, cancel context.CancelFunc)) {
		synctest.Test(t, func(t *testing.T) {
			w, vs, out := volWatch(true), newFakeVolumes(), make(chan pollResult)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { w.pollVolumes(ctx, vs, out); close(done) }()
			steps(w, vs, out, cancel)
			<-done
			if a, r := vs.counts(); a != 1 || r != 1 {
				t.Fatalf("acquired %d, released %d", a, r)
			}
		})
	}
	leave := func(w *watch) {
		w.mu.Lock()
		clear(w.subs)
		w.mu.Unlock()
	}
	t.Run("first push", func(t *testing.T) {
		run(t, func(_ *watch, _ *fakeVolumes, _ chan pollResult, cancel context.CancelFunc) {
			synctest.Wait() // the first figures wait to be taken
			cancel()
		})
	})
	t.Run("last subscriber left", func(t *testing.T) {
		run(t, func(w *watch, _ *fakeVolumes, out chan pollResult, cancel context.CancelFunc) {
			<-out
			leave(w)
			if r := <-out; r.vols != nil { // n/a after the next check
				t.Errorf("figures %+v", r.vols)
			}
			cancel()
		})
	})
	t.Run("n/a not taken", func(t *testing.T) {
		run(t, func(w *watch, _ *fakeVolumes, out chan pollResult, cancel context.CancelFunc) {
			<-out
			leave(w)
			time.Sleep(volumeCheck + time.Millisecond)
			synctest.Wait() // the n/a figures wait to be taken
			cancel()
		})
	})
	t.Run("changed not taken", func(t *testing.T) {
		run(t, func(_ *watch, vs *fakeVolumes, out chan pollResult, cancel context.CancelFunc) {
			<-out
			vs.set(map[string]volstats.Usage{"a/b": {Used: 1}})
			synctest.Wait() // the new figures wait to be taken
			cancel()
		})
	})
}

// A Helm watch whose Secrets cannot be watched fails at once.
func TestClientSourceHelmWatchError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":403,"reason":"Forbidden","message":"no"}`)
	}))
	defer srv.Close()
	src, err := ClientSource(kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL}))(kube.DevIdentity())
	if err != nil {
		t.Fatal(err)
	}
	if st, err := src.WatchTable(context.Background(), kube.HelmGVR, "default", kube.Selectors{}, ""); err == nil || st != nil {
		t.Fatalf("watch %v, err %v", st, err)
	}
}


// A removed cluster also ends the watches and stats polls that linger without
// a subscriber, and stops their linger timers.
func TestDropClusterEndsLingering(t *testing.T) {
	src := &statsSource{metricsSource: newMetricsSource(newFakeSource())}
	h := hubOf(src, HubOptions{UsageInterval: time.Hour, Linger: time.Hour})
	t.Cleanup(h.Close)
	s, r := newSub(t, "a")
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s); err != nil {
		t.Fatal(err)
	}
	if f := r.next(t); f.T != "cols" {
		t.Fatalf("got %+v", f)
	}
	h.Unsubscribe(s)
	st, _ := newSub(t, "st")
	if err := h.SubscribeStats(kube.DevIdentity(), st); err != nil {
		t.Fatal(err)
	}
	h.Unsubscribe(st)
	h.mu.Lock()
	lingering := len(h.watches) == 1 && len(h.stats) == 1
	h.mu.Unlock()
	if !lingering {
		t.Fatal("nothing lingers")
	}
	h.DropCluster("")
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.watches) != 0 || len(h.stats) != 0 {
		t.Fatalf("%d watches, %d polls left", len(h.watches), len(h.stats))
	}
}
