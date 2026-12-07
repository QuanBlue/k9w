package ws

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/kube"
)

// bigRows returns pages of n rows each, cells of cell bytes, unique names.
func bigRows(pages, n, cell int) [][]kube.Row {
	pad := strings.Repeat("x", cell)
	var out [][]kube.Row
	for p := range pages {
		var page []kube.Row
		for i := range n {
			k := p*n + i
			page = append(page, testRow(fmt.Sprintf("u%05d", k), fmt.Sprintf("n%05d", k), pad))
		}
		out = append(out, page)
	}
	return out
}

// N3: a cached table larger than the send queue (4 MiB) is replayed to a new
// viewer at the pace it reads, instead of dropping it as "client too slow".
func TestLargeSnapshotIsPaced(t *testing.T) {
	src := newFakeSource(bigRows(4, 500, 2500)...) // 2000 rows, about 5 MiB
	hub := testHub(src)
	t.Cleanup(hub.Close)
	// A first viewer keeps the watch alive and has listed it completely.
	first, rec := newSub(t, "first")
	rec.frames = make(chan frame, 1024)
	first.Send = func(b []byte) { rec.frames <- frame{} }
	if err := hub.Subscribe(kube.DevIdentity(), pods, "default", first); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(rec.frames) < 5 && time.Now().Before(deadline) { // cols + 4 pages
		time.Sleep(10 * time.Millisecond)
	}

	srv := httptest.NewServer(nil)
	t.Cleanup(srv.Close)
	srv.Config.Handler = &Handler{
		Hub: hub, Origin: srv.URL, MaxSubs: 8,
		Identify: func(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil },
	}
	c, _, err := dial(t, srv.URL, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	c.SetReadLimit(8 << 20)
	write(t, c, `{"op":"sub","id":"p","gvr":"_/v1/pods","ns":"default"}`)
	rows := 0
	for {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		_, b, err := c.Read(ctx)
		cancel()
		if err != nil {
			t.Fatalf("after %d rows: %v", rows, err)
		}
		s := string(b)
		if strings.Contains(s, `"t":"err"`) {
			t.Fatalf("got %s", s)
		}
		if strings.Contains(s, `"t":"rows"`) {
			rows += strings.Count(s, `"uid"`)
			if strings.Contains(s, `"more":false`) || !strings.Contains(s, `"more":true`) {
				break
			}
			time.Sleep(5 * time.Millisecond) // a reader that is not instant
		}
	}
	if rows != 2000 {
		t.Fatalf("%d rows", rows)
	}
}

// While a snapshot is replayed in chunks, what the watch broadcasts waits and
// follows the last chunk.
func TestSnapshotReplayHoldsLiveFramesBack(t *testing.T) {
	src := newFakeSource(bigRows(3, 500, 10)...) // 1500 rows: three chunks
	h := testHub(src)
	t.Cleanup(h.Close)
	first, rec := newSub(t, "first")
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", first); err != nil {
		t.Fatal(err)
	}
	rec.snapshot(t)
	st := stream(t, src)

	gate := make(chan bool)
	s, r := newSub(t, "late")
	s.Wait = func() bool { return <-gate }
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s); err != nil {
		t.Fatal(err)
	}
	if f := r.next(t); f.T != "cols" {
		t.Fatalf("got %+v", f)
	}
	r.none(t, 100*time.Millisecond) // no room yet: no rows

	st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("new", "zzz", "x")}}
	if f := rec.next(t); f.T != "diff" { // the first viewer is live
		t.Fatalf("got %+v", f)
	}
	r.none(t, 100*time.Millisecond) // held back for the late one

	for i := range 3 {
		gate <- true
		f := r.next(t)
		if f.T != "rows" || len(f.Rows) != 500 || f.More != (i < 2) {
			t.Fatalf("chunk %d: %s more=%v rows=%d", i, f.T, f.More, len(f.Rows))
		}
	}
	gate <- true // the held frame waits for room too
	if f := r.next(t); f.T != "diff" || len(f.Add) != 1 {
		t.Fatalf("got %+v", f)
	}
}

// A subscriber whose replay is abandoned (Wait false) is dropped quietly.
func TestSnapshotReplayAbandoned(t *testing.T) {
	src := newFakeSource(bigRows(2, 500, 10)...)
	h := testHub(src)
	t.Cleanup(h.Close)
	first, rec := newSub(t, "first")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", first)
	rec.snapshot(t)
	s, r := newSub(t, "late")
	s.Wait = func() bool { return false }
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	r.next(t)
	r.none(t, 100*time.Millisecond)
}

// A watch that stays under the budget through its list can still outgrow it
// with add events; it ends with the too_many_watches frame.
func TestRowBudgetCheckedOnEvents(t *testing.T) {
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	h := limitHub(src, HubOptions{MaxRowsPerIdentity: 3})
	defer h.Close()
	s, r := newSub(t, "1")
	if err := h.Subscribe(kube.Identity{Username: "alice"}, pods, "default", s); err != nil {
		t.Fatal(err)
	}
	r.snapshot(t)
	st := stream(t, src)
	st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("u2", "b", "x"), testRow("u3", "c", "x")}}
	if f := r.next(t); f.T != "diff" || len(f.Add) != 2 {
		t.Fatalf("got %+v", f)
	}
	r.none(t, 100*time.Millisecond) // 3 rows: at the budget
	st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{testRow("u4", "d", "x")}}
	var f frame
	for f.T != "err" {
		f = r.next(t)
	}
	if f.Code != http.StatusTooManyRequests || f.Reason != "too_many_watches" {
		t.Fatalf("got %+v", f)
	}
	deadline := time.Now().Add(2 * time.Second)
	for (h.Watches() != 0 || h.rowsOf("") != 0) && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if h.Watches() != 0 || h.rowsOf("") != 0 {
		t.Fatalf("%d watches, %d rows left", h.Watches(), h.rowsOf(""))
	}
}

// The sub/logs bucket belongs to the identity: its connections share it.
func TestSubRateLimitSharedAcrossConnections(t *testing.T) {
	srv, origin := wsServer(t, newFakeSource())
	a, _, err := dial(t, srv.URL, origin)
	if err != nil {
		t.Fatal(err)
	}
	defer a.CloseNow()
	b, _, err := dial(t, srv.URL, origin)
	if err != nil {
		t.Fatal(err)
	}
	defer b.CloseNow()
	n := subBurst - 5 // each connection alone stays inside the burst; both together do not
	for range n {
		write(t, a, `{"op":"sub","id":"a","gvr":"v1/pods","ns":"default"}`)
	}
	// The two read loops run concurrently, so wait until a's requests were all taken (they are
	// handled in order): the answer to an unknown op behind them says so.
	write(t, a, `{"op":"nope","id":"mark"}`)
	for taken := false; !taken; {
		f, _, ok := readAny(t, a, 5*time.Second)
		if !ok {
			t.Fatal("no answer on the first connection")
		}
		taken = f.ID == "mark"
	}
	for range n {
		write(t, b, `{"op":"sub","id":"b","gvr":"v1/pods","ns":"default"}`)
	}
	limited := false
	for range 6 * n {
		f, _, ok := readAny(t, b, 2*time.Second)
		if !ok {
			break
		}
		if f.T == "err" && f.Reason == "rate_limited" {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("the second connection of the identity had a bucket of its own")
	}
}

func TestBucketRefillsAndIsForgotten(t *testing.T) {
	h := &Handler{}
	now := time.Now()
	b := h.bucketFor("u", now)
	for range subBurst {
		if !b.allow(now) {
			t.Fatal("burst refused")
		}
	}
	if b.allow(now) {
		t.Fatal("over the burst")
	}
	if !b.allow(now.Add(200 * time.Millisecond)) { // 2 tokens
		t.Fatal("no refill")
	}
	if h.bucketFor("u", now) != b {
		t.Fatal("a new bucket for the same identity")
	}
}

// stdin: the bytes a shell has not read are bounded, whatever the frame sizes.
func TestStdinBoundedInBytes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &ioStream{ctx: ctx, exec: true, stdin: make(chan []byte, stdinQueue), stdinFree: make(chan struct{}, 1)}
	frame := make([]byte, 68<<10)
	accepted := 0
	for st.offerStdin(frame) {
		accepted++
	}
	if got := accepted * len(frame); got > stdinQueueBytes+len(frame) || accepted >= stdinQueue {
		t.Fatalf("%d frames, %d bytes queued", accepted, got)
	}
	// Reading input makes room again.
	r := &stdinReader{st: st}
	buf := make([]byte, len(frame))
	if _, err := io.ReadFull(r, buf); err != nil {
		t.Fatal(err)
	}
	if !st.offerStdin(frame) {
		t.Fatal("no room after the shell read a frame")
	}
	if st.offerStdin(frame) {
		t.Fatal("over the bound again")
	}
}

// The 5 s stall rule still applies to a shell that does not read: tested with
// a shortened wait through the real read loop in streams_test; here the byte
// bound alone must not wedge a shell that does read.
func TestStdinWaitsForSpaceWhenFull(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st := &ioStream{ctx: ctx, exec: true, stdin: make(chan []byte, stdinQueue), stdinFree: make(chan struct{}, 1)}
	frame := make([]byte, 68<<10)
	for st.offerStdin(frame) {
	}
	go func() {
		time.Sleep(50 * time.Millisecond)
		r := &stdinReader{st: st}
		_, _ = io.ReadFull(r, make([]byte, len(frame)))
	}()
	select {
	case <-st.stdinFree:
		t.Fatal("signalled before any read")
	case <-time.After(10 * time.Millisecond):
	}
	select {
	case <-st.stdinFree:
	case <-time.After(2 * time.Second):
		t.Fatal("not signalled after a read")
	}
	if !st.offerStdin(frame) {
		t.Fatal("no room after the read")
	}
}

// revokable serves sockets whose session check fails for a cluster once it is
// revoked; RecheckInterval is far away, so only the explicit checks act.
func revokableServer(t *testing.T, fs *fakeStreamer, revoked *atomic.Bool, mut func(*Handler)) (*httptest.Server, *Handler) {
	t.Helper()
	srv, hd, _ := clusterServer(t, newFakeSource([]kube.Row{testRow("u1", "a", "x")}), fs)
	hd.Dev = false
	hd.StepUp = func(*http.Request) error { return nil }
	hd.RecheckInterval = time.Hour
	hd.Recheck = func(r *http.Request) error {
		if revoked.Load() && r.URL.Query().Get("cluster") == "prod" {
			return io.ErrClosedPipe
		}
		return nil
	}
	if mut != nil {
		mut(hd)
	}
	return srv, hd
}

func expectClosed(t *testing.T, c *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for {
		if _, _, err := c.Read(ctx); err != nil {
			if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
				t.Fatalf("err = %v", err)
			}
			return
		}
	}
}

// RecheckFresh bounds how long a passed check covers the next log stream:
// several replicas shorten it.
func TestRecheckFresh(t *testing.T) {
	for name, tc := range map[string]struct {
		fresh  time.Duration
		checks int32
	}{
		"default": {0, 1},
		"short":   {time.Nanosecond, 2},
	} {
		t.Run(name, func(t *testing.T) {
			var checks, started atomic.Int32
			var revoked atomic.Bool
			fs := &fakeStreamer{logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
				started.Add(1)
				return io.NopCloser(strings.NewReader("a")), nil
			}}
			srv, _ := revokableServer(t, fs, &revoked, func(h *Handler) {
				h.RecheckFresh = tc.fresh
				h.Recheck = func(*http.Request) error { checks.Add(1); return nil }
			})
			c := dialCluster(t, srv, "prod")
			for i, id := range []string{"a", "b"} {
				write(t, c, `{"op":"logs","id":"`+id+`","ns":"default","pod":"p","container":"app"}`)
				// The stream is opened after the check.
				for deadline := time.Now().Add(3 * time.Second); started.Load() <= int32(i); time.Sleep(time.Millisecond) {
					if time.Now().After(deadline) {
						t.Fatalf("log stream %s did not start", id)
					}
				}
			}
			if n := checks.Load(); n != tc.checks {
				t.Fatalf("%d checks, want %d", n, tc.checks)
			}
		})
	}
}

// A shell or log stream is not started on a session that no longer passes the
// re-check, although the periodic one has not run yet; the socket closes.
func TestStreamStartRechecksSession(t *testing.T) {
	for _, op := range []string{
		`{"op":"exec","id":"x","ns":"default","pod":"p","container":"app","command":["sh"]}`,
		`{"op":"logs","id":"l","ns":"default","pod":"p","container":"app"}`,
	} {
		t.Run(op[:12], func(t *testing.T) {
			var revoked atomic.Bool
			var logCalls atomic.Int32
			fs := &fakeStreamer{logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
				logCalls.Add(1)
				return io.NopCloser(strings.NewReader("a")), nil
			}}
			aud := &recAuditor{}
			srv, _ := revokableServer(t, fs, &revoked, func(h *Handler) { h.Auditor = aud })
			c := dialCluster(t, srv, "prod")
			revoked.Store(true)
			write(t, c, op)
			expectClosed(t, c)
			if len(fs.execs()) != 0 || logCalls.Load() != 0 {
				t.Fatal("a stream reached the API server")
			}
			if strings.Contains(op, "exec") {
				var evs []AuditEvent
				for deadline := time.Now().Add(2 * time.Second); len(evs) == 0 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
					evs = aud.events()
				}
				if len(evs) != 1 || evs[0].Outcome != "denied: session_invalid" || evs[0].Name != "p" || evs[0].Container != "app" {
					t.Fatalf("audit %+v", evs)
				}
			}
		})
	}
}

// RecheckCluster closes the sockets that no longer pass, with their watches,
// logs and shells, at once, and leaves the others (other clusters) alone.
func TestRecheckClusterClosesRevokedSockets(t *testing.T) {
	var revoked atomic.Bool
	logCtx := make(chan context.Context, 1)
	fs := &fakeStreamer{logs: func(ctx context.Context, _, _ string, _ kube.LogOptions) (io.ReadCloser, error) {
		logCtx <- ctx
		pr, pw := io.Pipe()
		go func() { <-ctx.Done(); pw.Close() }()
		return pr, nil
	}}
	srv, hd := revokableServer(t, fs, &revoked, func(h *Handler) { h.ExecEnabled = true })
	prod, other := dialCluster(t, srv, "prod"), dialCluster(t, srv, "other")
	write(t, prod, `{"op":"sub","id":"w","gvr":"_/v1/pods","ns":"default"}`)
	write(t, prod, `{"op":"logs","id":"l","ns":"default","pod":"p","container":"app","follow":true}`)
	write(t, prod, `{"op":"exec","id":"x","ns":"default","pod":"p","container":"app","command":["sh"]}`)
	write(t, other, `{"op":"sub","id":"w","gvr":"_/v1/pods","ns":"default"}`)
	var lctx context.Context
	select {
	case lctx = <-logCtx:
	case <-time.After(3 * time.Second):
		t.Fatal("logs did not start")
	}
	deadline := time.Now().Add(3 * time.Second)
	for len(fs.execs()) == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(fs.execs()) == 0 {
		t.Fatal("exec did not start")
	}

	hd.RecheckCluster("prod") // nothing revoked yet: nothing happens
	time.Sleep(100 * time.Millisecond)
	if lctx.Err() != nil {
		t.Fatal("closed without a reason")
	}
	revoked.Store(true)
	hd.RecheckCluster("prod")
	expectClosed(t, prod)
	select {
	case <-lctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the log stream is still open")
	}
	select {
	case <-fs.execs()[0].Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the shell is still open")
	}
	write(t, other, `{"op":"unsub","id":"nope"}`)
	if f := waitFrame(t, other, func(f frame) bool { return f.T == "cols" }); f.ID != "w" {
		t.Fatalf("got %+v", f)
	}
}

func TestAuditCommand(t *testing.T) {
	for _, tt := range []struct {
		in   []string
		want string
	}{
		{nil, ""},
		{[]string{"/bin/sh", "-c", "echo secret-token"}, "/bin/sh"},
		{[]string{"sh;rm"}, "other"},
		{[]string{strings.Repeat("a", 65)}, "other"},
	} {
		if got := auditCommand(tt.in); got != tt.want {
			t.Errorf("%v: %q, want %q", tt.in, got, tt.want)
		}
	}
}

// Every exec is audited with its real target and program, at start and end.
func TestExecAuditsTarget(t *testing.T) {
	fs := &fakeStreamer{}
	aud := &recAuditor{}
	c, _ := streamServer(t, fs, func(h *Handler) { h.ExecEnabled = true; h.Auditor = aud })
	write(t, c, `{"op":"exec","id":"x","ns":"team-a","pod":"web-1","container":"app","command":["/bin/sh","-c","echo hi"]}`)
	stdinFrame(t, c, "x", "exit 0\n")
	if f := readFrame(t, c); f.T != "exit" {
		t.Fatalf("got %+v", f)
	}
	var evs []AuditEvent
	deadline := time.Now().Add(2 * time.Second)
	for len(evs) < 2 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
		evs = aud.events()
	}
	if len(evs) != 2 {
		t.Fatalf("audit %+v", evs)
	}
	for i, action := range []string{"exec.start", "exec.end"} {
		e := evs[i]
		if e.Action != action || e.Namespace != "team-a" || e.Name != "web-1" || e.Container != "app" || e.Command != "/bin/sh" {
			t.Errorf("%s: %+v", action, e)
		}
	}
}

// Node pod counts leave out the pods of namespaces the identity must not see;
// a source that cannot filter gives no count at all.
func TestNodePodCountsFilteredForHiddenNamespaces(t *testing.T) {
	mk := func(filtered bool) (*Hub, *recorder, *Sub, *filteringSource) {
		src := newFakeSource([]kube.Row{nodeRow("n1", "node-1", &kube.NodeInfo{CPUAlloc: 4000, MemAlloc: 8 << 30, Roles: "worker"})})
		src.cols = nodeTableCols
		ms := newMetricsSource(src)
		ms.node = map[string]kube.Usage{"node-1": {CPU: 1000, Mem: 2 << 30}}
		ms.podCounts = map[string]int{"node-1": 12}
		fsrc := &filteringSource{metricsSource: ms, hidden: 5}
		var source Source = ms
		if filtered {
			source = fsrc
		}
		h := NewHub(func(kube.Identity) (Source, error) { return source, nil },
			HubOptions{Linger: time.Second, Tick: 10 * time.Millisecond, UsageInterval: 20 * time.Millisecond})
		h.SetHidden(func(kube.Identity, kube.GVR) func(ns, name string) bool {
			return func(ns, _ string) bool { return ns == "k9w" }
		})
		s, r := newSub(t, "n")
		if err := h.Subscribe(kube.Identity{Username: "eve"}, nodesGVR, "", s); err != nil {
			t.Fatal(err)
		}
		return h, r, s, fsrc
	}
	podsCell := func(f frame) string { return cellAt(t, f.Upd[0], 5) }

	h, r, _, fsrc := mk(true)
	defer h.Close()
	r.next(t) // cols
	r.next(t) // rows
	f := r.next(t)
	if f.T != "diff" || podsCell(f) != "7" { // 12 minus the 5 hidden
		t.Fatalf("%+v", f)
	}
	if !fsrc.sawHide("k9w") || fsrc.sawHide("default") {
		t.Fatal("the hide function does not match the identity's rule")
	}

	h2, r2, _, _ := mk(false) // a source that cannot filter
	defer h2.Close()
	r2.next(t)
	r2.next(t)
	f = r2.next(t)
	if f.T != "diff" || podsCell(f) != `"n/a"` {
		t.Fatalf("%+v", f)
	}
}

// filteringSource counts 12 pods on node-1, of which `hidden` are in hidden namespaces.
type filteringSource struct {
	*metricsSource
	hidden int
	last   func(ns, name string) bool
}

func (f *filteringSource) NodePodsExcept(_ context.Context, hide func(ns, name string) bool) (map[string]int, error) {
	f.mm.Lock()
	f.last = hide
	f.mm.Unlock()
	n := 12
	if hide("k9w", "") {
		n -= f.hidden
	}
	return map[string]int{"node-1": n}, nil
}

func (f *filteringSource) sawHide(ns string) bool {
	f.mm.Lock()
	defer f.mm.Unlock()
	return f.last != nil && f.last(ns, "")
}
