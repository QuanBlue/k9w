package ws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// fakeSource serves a fixed list and hands out watch streams the test drives.
type fakeSource struct {
	mu      sync.Mutex
	pages   [][]kube.Row
	cols    []kube.Column // Table columns; default Name, Status
	listErr error
	lists   int
	listed  []listCall
	streams chan *fakeStream
	hold    chan struct{} // when set, lists wait until it is closed
}

type listCall struct {
	ns  string
	sel kube.Selectors
}

func (f *fakeSource) calls() []listCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]listCall(nil), f.listed...)
}

// scopedSource adds discovery scope to fakeSource.
type scopedSource struct {
	*fakeSource
	clusterScoped map[string]bool
}

func (s scopedSource) Scope(ctx context.Context, gvr kube.GVR) (bool, bool, error) {
	if gvr.Resource == "broken" {
		return false, false, errors.New("discovery down")
	}
	cs, ok := s.clusterScoped[gvr.Resource]
	return !cs, ok, nil
}

func newFakeSource(pages ...[]kube.Row) *fakeSource {
	return &fakeSource{pages: pages, streams: make(chan *fakeStream, 16)}
}

func (f *fakeSource) ListTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error) {
	if f.hold != nil {
		select {
		case <-f.hold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listed = append(f.listed, listCall{ns, sel})
	i := 0
	if cont != "" {
		i = int(cont[0] - '0')
	} else {
		f.lists++
	}
	if f.listErr != nil {
		return nil, f.listErr
	}
	t := &kube.Table{Kind: "Table", Columns: []kube.Column{{Name: "Name", Type: "string"}, {Name: "Status"}}}
	if f.cols != nil {
		t.Columns = f.cols
	}
	if len(f.pages) > 0 {
		t.Rows = f.pages[i]
	}
	if i+1 < len(f.pages) {
		t.Metadata.Continue = string(rune('0' + i + 1))
	}
	t.Metadata.ResourceVersion = "100"
	return t, nil
}

func (f *fakeSource) WatchTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, rv string) (Stream, error) {
	s := &fakeStream{ctx: ctx, ev: make(chan any, 16), done: make(chan struct{})}
	f.streams <- s
	return s, nil
}

func (f *fakeSource) listCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.lists
}

type fakeStream struct {
	ctx  context.Context
	ev   chan any // kube.Event or error
	once sync.Once
	done chan struct{}
}

func (s *fakeStream) Next() (kube.Event, error) {
	select {
	case v := <-s.ev:
		if err, ok := v.(error); ok {
			return kube.Event{}, err
		}
		return v.(kube.Event), nil
	case <-s.ctx.Done():
		return kube.Event{}, s.ctx.Err()
	case <-s.done:
		return kube.Event{}, io.EOF
	}
}

func (s *fakeStream) Close() error {
	s.once.Do(func() { close(s.done) })
	return nil
}

func (s *fakeStream) closed() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

type frame struct {
	ID      string            `json:"id"`
	T       string            `json:"t"`
	Cols    []json.RawMessage `json:"cols"`
	Rows    []wireRow         `json:"rows"`
	More    bool              `json:"more"`
	Add     []wireRow         `json:"add"`
	Upd     []wireRow         `json:"upd"`
	Del     []string          `json:"del"`
	AgeMs   int64             `json:"ageMs"`
	Code    int               `json:"code"`
	Reason  string            `json:"reason"`
	Message string            `json:"message"`
	Lines   []string          `json:"lines"`
	CPU     json.RawMessage   `json:"cpu"`
	Mem     json.RawMessage   `json:"mem"`
	History json.RawMessage   `json:"history"`
}

// hangGuard is how long a test waits for what must happen before it gives up:
// long, so that a loaded machine under the race detector does not fail it.
const hangGuard = 20 * time.Second

type recorder struct {
	frames chan frame
	ended  chan struct{}
}

func newSub(t *testing.T, id string) (*Sub, *recorder) {
	rec := &recorder{frames: make(chan frame, 256), ended: make(chan struct{}, 1)}
	s := &Sub{ID: id}
	s.Send = func(b []byte) {
		var f frame
		if err := json.Unmarshal(b, &f); err != nil {
			t.Errorf("bad frame %s: %v", b, err)
		}
		rec.frames <- f
	}
	s.Ended = func() { rec.ended <- struct{}{} }
	return s, rec
}

func (r *recorder) next(t *testing.T) frame {
	t.Helper()
	select {
	case f := <-r.frames:
		return f
	case <-time.After(hangGuard):
		t.Fatal("timed out waiting for a frame")
		return frame{}
	}
}

func (r *recorder) none(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case f := <-r.frames:
		t.Fatalf("unexpected frame %+v", f)
	case <-time.After(d):
	}
}

// snapshot reads cols plus rows frames until more is false.
func (r *recorder) snapshot(t *testing.T) []string {
	t.Helper()
	if f := r.next(t); f.T != "cols" || len(f.Cols) != 2 {
		t.Fatalf("want cols, got %+v", f)
	}
	var names []string
	for {
		f := r.next(t)
		if f.T != "rows" {
			t.Fatalf("want rows, got %+v", f)
		}
		for _, row := range f.Rows {
			names = append(names, row.Name)
		}
		if !f.More {
			return names
		}
	}
}

func testHub(src *fakeSource) *Hub {
	return NewHub(func(kube.Identity) (Source, error) { return src, nil },
		HubOptions{Linger: 150 * time.Millisecond, Tick: 20 * time.Millisecond, RetryBase: 10 * time.Millisecond, MaxRetries: 2})
}

var pods = kube.GVR{Version: "v1", Resource: "pods"}

func stream(t *testing.T, src *fakeSource) *fakeStream {
	t.Helper()
	select {
	case s := <-src.streams:
		return s
	case <-time.After(hangGuard):
		t.Fatal("watch not started")
		return nil
	}
}

func TestHubPagesAndSnapshot(t *testing.T) {
	src := newFakeSource(
		[]kube.Row{testRow("u1", "a", "Running"), testRow("u2", "b", "Running")},
		[]kube.Row{testRow("u3", "c", "Pending")},
	)
	// Lists wait until the first subscriber is in: later, it would get one snapshot.
	src.hold = make(chan struct{})
	h := testHub(src)
	defer h.Close()
	s1, r1 := newSub(t, "1")
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s1); err != nil {
		t.Fatal(err)
	}
	close(src.hold)
	// Pages stream as they arrive: two rows frames, first with more.
	if f := r1.next(t); f.T != "cols" || f.ID != "1" {
		t.Fatalf("got %+v", f)
	}
	if f := r1.next(t); f.T != "rows" || !f.More || len(f.Rows) != 2 {
		t.Fatalf("page 1 %+v", f)
	}
	if f := r1.next(t); f.T != "rows" || f.More || len(f.Rows) != 1 {
		t.Fatalf("page 2 %+v", f)
	}
	stream(t, src)

	// A second subscriber with the same key shares the watch and gets the
	// current table as a snapshot.
	s2, r2 := newSub(t, "other")
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s2); err != nil {
		t.Fatal(err)
	}
	got := r2.snapshot(t)
	if want := []string{"a", "b", "c"}; !equal(got, want) {
		t.Fatalf("snapshot %v, want %v", got, want)
	}
	if src.listCount() != 1 || h.Watches() != 1 {
		t.Fatalf("lists=%d watches=%d, want 1 and 1", src.listCount(), h.Watches())
	}
}

func TestHubEmptyList(t *testing.T) {
	src := newFakeSource()
	h := testHub(src)
	defer h.Close()
	s, r := newSub(t, "1")
	_ = h.Subscribe(kube.DevIdentity(), pods, "", s)
	if names := r.snapshot(t); len(names) != 0 {
		t.Fatalf("rows %v", names)
	}
}

func TestHubKeyedByIdentity(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h := testHub(src)
	defer h.Close()
	alice := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	bob := kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}}
	for _, id := range []kube.Identity{alice, bob, alice} {
		s, r := newSub(t, "1")
		if err := h.Subscribe(id, pods, "default", s); err != nil {
			t.Fatal(err)
		}
		r.snapshot(t)
	}
	if h.Watches() != 2 || src.listCount() != 2 {
		t.Fatalf("watches=%d lists=%d, want 2 and 2", h.Watches(), src.listCount())
	}
	s, r := newSub(t, "1")
	_ = h.Subscribe(alice, pods, "kube-system", s)
	r.snapshot(t)
	if h.Watches() != 3 {
		t.Fatalf("namespace must be part of the key: watches=%d", h.Watches())
	}
}

func TestHubRefcountAndLinger(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h := testHub(src)
	defer h.Close()
	id := kube.DevIdentity()
	s1, r1 := newSub(t, "1")
	s2, r2 := newSub(t, "2")
	_ = h.Subscribe(id, pods, "default", s1)
	r1.snapshot(t)
	st := stream(t, src)
	_ = h.Subscribe(id, pods, "default", s2)
	r2.snapshot(t)

	h.Unsubscribe(s1)
	h.Unsubscribe(s1) // idempotent
	time.Sleep(250 * time.Millisecond)
	if h.Watches() != 1 || st.closed() {
		t.Fatal("watch closed while a subscriber remains")
	}

	// Last subscriber leaves; rejoin inside the linger window reuses the watch.
	h.Unsubscribe(s2)
	time.Sleep(50 * time.Millisecond)
	s3, r3 := newSub(t, "3")
	_ = h.Subscribe(id, pods, "default", s3)
	if names := r3.snapshot(t); !equal(names, []string{"a"}) {
		t.Fatalf("snapshot %v", names)
	}
	time.Sleep(250 * time.Millisecond)
	if h.Watches() != 1 || src.listCount() != 1 {
		t.Fatalf("watches=%d lists=%d after rejoin", h.Watches(), src.listCount())
	}

	// After the linger period with no subscribers, the watch stops.
	h.Unsubscribe(s3)
	if h.Watches() != 1 {
		t.Fatal("watch closed before linger elapsed")
	}
	deadline := time.Now().Add(2 * time.Second)
	for h.Watches() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("watch not closed after linger")
		}
		time.Sleep(10 * time.Millisecond)
	}
	select {
	case <-st.ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("watch request not cancelled")
	}
	r1.none(t, 30*time.Millisecond)
}

func TestHubCoalescing(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "Running"), testRow("u2", "b", "Running")})
	h := NewHub(func(kube.Identity) (Source, error) { return src, nil },
		HubOptions{Linger: time.Second, Tick: 150 * time.Millisecond})
	defer h.Close()
	s, r := newSub(t, "1")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	r.snapshot(t)
	st := stream(t, src)

	ev := func(typ kube.EventType, rows ...kube.Row) { st.ev <- kube.Event{Type: typ, Rows: rows} }
	// Within one tick:
	ev(kube.Modified, testRow("u1", "a", "Terminating"))
	ev(kube.Modified, testRow("u1", "a", "Succeeded")) // last update wins
	ev(kube.Added, testRow("u3", "c", "Pending"))
	ev(kube.Modified, testRow("u3", "c", "Running")) // add then update = add with latest
	ev(kube.Added, testRow("u4", "d", "Pending"))
	ev(kube.Deleted, testRow("u4", "d", "Pending")) // add then delete = nothing
	ev(kube.Deleted, testRow("u2", "b", "Running"))

	f := r.next(t)
	if f.T != "diff" {
		t.Fatalf("got %+v", f)
	}
	if len(f.Add) != 1 || f.Add[0].UID != "u3" || string(f.Add[0].Cells[0]) != `"Running"` {
		t.Fatalf("add %+v", f.Add)
	}
	if len(f.Upd) != 1 || f.Upd[0].UID != "u1" || string(f.Upd[0].Cells[0]) != `"Succeeded"` {
		t.Fatalf("upd %+v", f.Upd)
	}
	if !equal(f.Del, []string{"u2"}) {
		t.Fatalf("del %v", f.Del)
	}
	r.none(t, 300*time.Millisecond) // one diff per tick, nothing when idle

	// Deleting a row the client never saw sends nothing.
	ev(kube.Deleted, testRow("u9", "z", "x"))
	r.none(t, 300*time.Millisecond)

	// A late joiner sees the coalesced state.
	s2, r2 := newSub(t, "2")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s2)
	if names := r2.snapshot(t); !equal(names, []string{"a", "c"}) {
		t.Fatalf("snapshot %v", names)
	}
}

func TestHubPendingFlushedBeforeJoin(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h := NewHub(func(kube.Identity) (Source, error) { return src, nil },
		HubOptions{Linger: time.Second, Tick: time.Hour})
	defer h.Close()
	s1, r1 := newSub(t, "1")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s1)
	r1.snapshot(t)
	st := stream(t, src)
	st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("u2", "b", "x")}}
	time.Sleep(50 * time.Millisecond)
	s2, r2 := newSub(t, "2")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s2)
	if f := r1.next(t); f.T != "diff" || len(f.Add) != 1 {
		t.Fatalf("existing subscriber: %+v", f)
	}
	if names := r2.snapshot(t); !equal(names, []string{"a", "b"}) {
		t.Fatalf("snapshot %v", names)
	}
}

func TestHubRelistOnGone(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h := testHub(src)
	defer h.Close()
	s, r := newSub(t, "1")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	r.snapshot(t)
	st := stream(t, src)

	src.mu.Lock()
	src.pages = [][]kube.Row{{testRow("u1", "a", "x"), testRow("u5", "e", "x")}}
	src.mu.Unlock()
	st.ev <- &kube.StatusError{Code: http.StatusGone, Reason: "Expired", Message: "too old"}

	if names := r.snapshot(t); !equal(names, []string{"a", "e"}) {
		t.Fatalf("fresh snapshot %v", names)
	}
	if src.listCount() != 2 {
		t.Fatalf("lists=%d", src.listCount())
	}
	st2 := stream(t, src)

	// Network failure also re-lists.
	st2.ev <- errors.New("connection reset")
	r.snapshot(t)
	st3 := stream(t, src)

	// A clean end resumes the watch without a new snapshot.
	st3.Close()
	stream(t, src)
	r.none(t, 100*time.Millisecond)
	if src.listCount() != 3 {
		t.Fatalf("lists=%d", src.listCount())
	}
}

func TestHubTerminalError(t *testing.T) {
	src := newFakeSource()
	src.listErr = &kube.StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: "pods is forbidden"}
	h := testHub(src)
	defer h.Close()
	s, r := newSub(t, "7")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	f := r.next(t)
	if f.T != "err" || f.Code != 403 || f.ID != "7" || f.Message != "pods is forbidden" {
		t.Fatalf("got %+v", f)
	}
	select {
	case <-r.ended:
	case <-time.After(time.Second):
		t.Fatal("Ended not called")
	}
	if h.Watches() != 0 {
		t.Fatal("watch not released")
	}
	h.Unsubscribe(s) // safe after termination
}

func TestHubRetriesThenFails(t *testing.T) {
	src := newFakeSource()
	src.listErr = errors.New("dial tcp: connection refused")
	h := testHub(src)
	defer h.Close()
	s, r := newSub(t, "1")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	f := r.next(t)
	if f.T != "stale" || f.Code != http.StatusServiceUnavailable || f.Reason != ReasonAPIServerUnavailable {
		t.Fatalf("got %+v, want stale 503 apiserver_unavailable first", f)
	}
	f = r.next(t)
	if f.T != "err" || f.Code != http.StatusServiceUnavailable || f.Reason != ReasonAPIServerUnavailable {
		t.Fatalf("got %+v", f)
	}
	if src.listCount() != 3 { // first try + MaxRetries
		t.Fatalf("lists=%d", src.listCount())
	}
}

// An outage after the first list: one stale frame, no giving up, a fresh
// snapshot when the API server answers again. A later subscriber is told too.
func TestHubStaleUntilTheAPIReturns(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h := testHub(src)
	defer h.Close()
	s, r := newSub(t, "1")
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s); err != nil {
		t.Fatal(err)
	}
	r.snapshot(t)
	stream := <-src.streams
	src.setListErr(errors.New("dial tcp: connection refused"))
	stream.ev <- errors.New("connection reset")
	if f := r.next(t); f.T != "stale" {
		t.Fatalf("got %+v, want stale", f)
	}
	late, lr := newSub(t, "2")
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", late); err != nil {
		t.Fatal(err)
	}
	if a, b, c := lr.next(t), lr.next(t), lr.next(t); a.T != "cols" || b.T != "rows" || c.T != "stale" {
		t.Fatalf("late subscriber got %s %s %s", a.T, b.T, c.T)
	}
	for deadline := time.Now().Add(3 * time.Second); src.listCount() < 6; time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("only %d lists", src.listCount())
		}
	}
	src.setListErr(nil)
	if f := r.next(t); f.T != "cols" {
		t.Fatalf("got %+v, want a fresh snapshot", f)
	}
}

func TestCapDelay(t *testing.T) {
	if d := capDelay(30*time.Second, nil); d != outageRetry {
		t.Fatalf("%v", d)
	}
	if d := capDelay(30*time.Second, &kube.StatusError{Code: 429, RetryAfter: 40 * time.Second}); d != 40*time.Second {
		t.Fatalf("%v", d)
	}
}

func (f *fakeSource) setListErr(err error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listErr = err
}

func TestHubSelectorsInKey(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h := testHub(src)
	defer h.Close()
	id := kube.DevIdentity()
	sels := []kube.Selectors{{}, {Label: "app=web"}, {Label: "app=api"}, {Field: "spec.nodeName=n1"}, {Label: "app=web"}}
	for i, sel := range sels {
		s, r := newSub(t, fmt.Sprint(i))
		s.Selectors = sel
		if err := h.Subscribe(id, pods, "default", s); err != nil {
			t.Fatal(err)
		}
		r.snapshot(t)
	}
	if h.Watches() != 4 {
		t.Fatalf("watches=%d, want 4 (selectors are part of the key)", h.Watches())
	}
	got := map[kube.Selectors]bool{}
	for _, c := range src.calls() {
		got[c.sel] = true
	}
	for _, sel := range sels {
		if !got[sel] {
			t.Errorf("selector %+v not passed to the list", sel)
		}
	}
}

func TestHubClusterScopedIgnoresNamespace(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "n1", "Ready")})
	h := NewHub(func(kube.Identity) (Source, error) {
		return scopedSource{src, map[string]bool{"nodes": true, "pods": false}}, nil
	}, HubOptions{Linger: time.Second, Tick: 20 * time.Millisecond})
	defer h.Close()
	tests := []struct {
		gvr    kube.GVR
		ns     string
		wantNS string
	}{
		{kube.GVR{Version: "v1", Resource: "nodes"}, "default", ""},
		{kube.GVR{Version: "v1", Resource: "pods"}, "default", "default"},
		{kube.GVR{Group: "x.io", Version: "v1", Resource: "unknown"}, "default", "default"},
		{kube.GVR{Group: "x.io", Version: "v1", Resource: "broken"}, "default", "default"},
	}
	for _, tt := range tests {
		s, r := newSub(t, "1")
		if err := h.Subscribe(kube.DevIdentity(), tt.gvr, tt.ns, s); err != nil {
			t.Fatal(err)
		}
		r.snapshot(t)
		calls := src.calls()
		if got := calls[len(calls)-1].ns; got != tt.wantNS {
			t.Errorf("%v in %q listed in %q, want %q", tt.gvr, tt.ns, got, tt.wantNS)
		}
		h.Unsubscribe(s)
	}
}

func TestHubClusterScopedSharesOneWatch(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "n1", "Ready")})
	h := NewHub(func(kube.Identity) (Source, error) {
		return scopedSource{src, map[string]bool{"nodes": true}}, nil
	}, HubOptions{Linger: time.Second, Tick: 20 * time.Millisecond})
	defer h.Close()
	nodes := kube.GVR{Version: "v1", Resource: "nodes"}
	for i, ns := range []string{"a", "b", ""} {
		s, r := newSub(t, fmt.Sprint(i))
		if err := h.Subscribe(kube.DevIdentity(), nodes, ns, s); err != nil {
			t.Fatal(err)
		}
		r.snapshot(t)
	}
	if h.Watches() != 1 || src.listCount() != 1 {
		t.Fatalf("watches=%d lists=%d, want 1 and 1", h.Watches(), src.listCount())
	}
}

func equal(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	a, b = append([]string(nil), a...), append([]string(nil), b...)
	sort.Strings(a)
	sort.Strings(b)
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
