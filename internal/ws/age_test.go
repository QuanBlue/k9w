package ws

import (
	"bytes"
	"encoding/json"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newFakeClock(t time.Time) *fakeClock { return &fakeClock{t: t} }

func (c *fakeClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func ageRow(uid, name, age string) kube.Row {
	var r kube.Row
	for _, s := range []string{name, age} {
		b, _ := json.Marshal(s)
		r.Cells = append(r.Cells, b)
	}
	r.Object.Metadata = kube.ObjectMeta{UID: uid, Name: name, Namespace: "ingress-nginx", ResourceVersion: "1"}
	return r
}

func podAgeRow(uid, name, age string, info *kube.PodInfo) kube.Row {
	var r kube.Row
	for _, c := range []string{name, "1/1", "Running", "0", age, "10.0.0.1", "n1", "<none>", "<none>"} {
		b, _ := json.Marshal(c)
		r.Cells = append(r.Cells, b)
	}
	r.Object.Metadata = kube.ObjectMeta{UID: uid, Name: name, Namespace: "ingress-nginx", ResourceVersion: "1"}
	r.Pod = info
	return r
}

func rowCellString(t *testing.T, r wireRow, idx int) string {
	t.Helper()
	var s string
	if err := json.Unmarshal(r.Cells[idx], &s); err != nil {
		t.Fatalf("cell %d of %s: %v", idx, r.Name, err)
	}
	return s
}

func snapshotRows(t *testing.T, rec *recorder) []wireRow {
	t.Helper()
	if f := rec.next(t); f.T != "cols" {
		t.Fatalf("want cols, got %+v", f)
	}
	var out []wireRow
	for {
		f := rec.next(t)
		if f.T != "rows" {
			t.Fatalf("want rows, got %+v", f)
		}
		out = append(out, f.Rows...)
		if !f.More {
			return out
		}
	}
}

func TestAgeMsEncodingHelpers(t *testing.T) {
	e := mustEntry(t, "u1", "pod-a", "30s")
	e.at = 10_000

	// Below minAgeMs (1000 ms) or unset: omitted, identical to baseline JSON.
	for _, now := range []int64{0, 5_000, 10_000, 10_999} {
		var b bytes.Buffer
		writeRowWithAge(&b, e.row, e.at, now)
		if b.String() != string(e.row) {
			t.Fatalf("now=%d: got %s, want %s", now, b.String(), e.row)
		}
	}

	// At or above minAgeMs: inserts valid "ageMs".
	var b bytes.Buffer
	writeRowWithAge(&b, e.row, e.at, 10_000+780_000)
	if !json.Valid(b.Bytes()) {
		t.Fatalf("invalid JSON: %s", b.String())
	}
	var wr wireRow
	if err := json.Unmarshal(b.Bytes(), &wr); err != nil {
		t.Fatal(err)
	}
	if wr.AgeMs != 780_000 || wr.UID != "u1" {
		t.Fatalf("got %+v", wr)
	}

	// appendAgeMs copies without mutating the shared frame body.
	orig := diffBodyAt(nil, []entry{e}, nil, 10_000+60_000)
	origCopy := append([]byte(nil), orig...)
	got := appendAgeMs(orig, 5_000)
	if !bytes.Equal(orig, origCopy) {
		t.Fatalf("appendAgeMs mutated input")
	}
	if !json.Valid(got) {
		t.Fatalf("invalid frame JSON: %s", got)
	}
	var f frame
	if err := json.Unmarshal(got, &f); err != nil {
		t.Fatal(err)
	}
	if f.AgeMs != 5_000 || len(f.Upd) != 1 || f.Upd[0].AgeMs != 60_000 {
		t.Fatalf("got frame %+v", f)
	}
	if same := appendAgeMs(orig, 999); !bytes.Equal(same, orig) {
		t.Fatalf("below threshold altered frame: %s", same)
	}
	if !isRowFrame(orig) || !isRowFrame(rowsBody([]entry{e}, false)) {
		t.Fatalf("rows/diff must match isRowFrame")
	}
	if isRowFrame(colsBody(nil)) || isRowFrame(staleBody(503, "down")) || isRowFrame(errBody(500, "x")) {
		t.Fatalf("non-row frames must not match isRowFrame")
	}
}

// A second subscriber (and a reconnect within the linger window) receives how
// long each cached row's Age text has been sitting in the hub, per row.
func TestHubSnapshotCarriesRowAgeMs(t *testing.T) {
	src := newFakeSource([]kube.Row{
		ageRow("u1", "ctrl-a", "30s"),
		ageRow("u2", "ctrl-b", "26s"),
	})
	src.cols = []kube.Column{{Name: "Name", Type: "string"}, {Name: "Age", Type: "string"}}
	clk := newFakeClock(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	h := NewHub(func(kube.Identity) (Source, error) { return src, nil }, HubOptions{
		Linger: time.Hour, Tick: 20 * time.Millisecond, RetryBase: 10 * time.Millisecond, MaxRetries: 2,
	})
	h.now = clk.now
	t.Cleanup(h.Close)

	sel := kube.Selectors{Label: "app.kubernetes.io/name=ingress-nginx"}
	s1, r1 := newSub(t, "s1")
	s1.Selectors = sel
	if err := h.Subscribe(kube.DevIdentity(), pods, "ingress-nginx", s1); err != nil {
		t.Fatal(err)
	}
	rows1 := snapshotRows(t, r1)
	if len(rows1) != 2 || rows1[0].AgeMs != 0 || rows1[1].AgeMs != 0 {
		t.Fatalf("first sub should see fresh rows: %+v", rows1)
	}
	st := stream(t, src)

	// Advance 10 min; ctrl-b gets a fresh watch event with Age "10m".
	clk.advance(10 * time.Minute)
	st.ev <- kube.Event{Type: kube.Modified, Rows: []kube.Row{ageRow("u2", "ctrl-b", "10m")}}
	if f := r1.next(t); f.T != "diff" || len(f.Upd) != 1 || f.Upd[0].AgeMs != 0 {
		t.Fatalf("fresh watch event: %+v", f)
	}

	// Advance another 3 min (13 min after initial list): a second subscriber joins.
	// ctrl-a is 30s + 13m = 13m30s; ctrl-b is 10m + 3m = 13m.
	clk.advance(3 * time.Minute)
	s2, r2 := newSub(t, "s2")
	s2.Selectors = sel
	if err := h.Subscribe(kube.DevIdentity(), pods, "ingress-nginx", s2); err != nil {
		t.Fatal(err)
	}
	rows2 := snapshotRows(t, r2)
	if len(rows2) != 2 {
		t.Fatalf("got %d rows", len(rows2))
	}
	want13m := (13 * time.Minute).Milliseconds()
	want3m := (3 * time.Minute).Milliseconds()
	if rowCellString(t, rows2[0], 1) != "30s" || rows2[0].AgeMs != want13m {
		t.Fatalf("ctrl-a got cell=%q ageMs=%d, want 30s + %d ms (13m30s)", rowCellString(t, rows2[0], 1), rows2[0].AgeMs, want13m)
	}
	if rowCellString(t, rows2[1], 1) != "10m" || rows2[1].AgeMs != want3m {
		t.Fatalf("ctrl-b got cell=%q ageMs=%d, want 10m + %d ms", rowCellString(t, rows2[1], 1), rows2[1].AgeMs, want3m)
	}

	// Both subscribers leave; the watch lingers. A reconnect 2 min later still gets
	// accurate elapsed times without re-listing.
	h.Unsubscribe(s1)
	h.Unsubscribe(s2)
	clk.advance(2 * time.Minute)
	s3, r3 := newSub(t, "s3")
	s3.Selectors = sel
	if err := h.Subscribe(kube.DevIdentity(), pods, "ingress-nginx", s3); err != nil {
		t.Fatal(err)
	}
	rows3 := snapshotRows(t, r3)
	if rows3[0].AgeMs != (15*time.Minute).Milliseconds() || rows3[1].AgeMs != (5*time.Minute).Milliseconds() {
		t.Fatalf("linger reconnect ages: %+v", rows3)
	}
	if src.listCount() != 1 {
		t.Fatalf("lists=%d, want 1 (reused lingering watch)", src.listCount())
	}
}

// Metrics polls splice CPU/MEM into cached pod rows without re-reading the API
// server's Age cell. Those diff updates must carry how old the row's Age text
// is, so the client does not snap Age back to its original value every 15 s.
func TestHubUsagePollPreservesRowAgeMs(t *testing.T) {
	base := newFakeSource([]kube.Row{
		podAgeRow("u1", "ctrl-a", "31s", &kube.PodInfo{CPUReq: 100, CPULim: 500, MemReq: 64 << 20, MemLim: na}),
	})
	base.cols = podTableCols
	ms := newMetricsSource(base)
	clk := newFakeClock(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	h := NewHub(func(kube.Identity) (Source, error) { return ms, nil }, HubOptions{
		Linger: time.Hour, Tick: 20 * time.Millisecond, RetryBase: 10 * time.Millisecond, MaxRetries: 2,
		UsageInterval: 30 * time.Millisecond, UsageBackoff: 100 * time.Millisecond, MetricsTimeout: time.Second,
	})
	h.now = clk.now
	t.Cleanup(h.Close)

	s1, r1 := newSub(t, "s1")
	if err := h.Subscribe(kube.DevIdentity(), pods, "ingress-nginx", s1); err != nil {
		t.Fatal(err)
	}
	rows := snapshotRows(t, r1)
	if len(rows) != 1 || rows[0].AgeMs != 0 {
		t.Fatalf("initial pod row: %+v", rows)
	}
	st := stream(t, base)

	// 13 minutes later, CPU/MEM metrics arrive: the diff must keep the 13m offset.
	clk.advance(13 * time.Minute)
	ms.set(func(m *metricsSource) {
		m.pod = map[string]kube.Usage{"ingress-nginx/ctrl-a": {CPU: 25, Mem: 32 << 20}}
	})
	f := r1.next(t)
	if f.T != "diff" || len(f.Upd) != 1 {
		t.Fatalf("want usage diff, got %+v", f)
	}
	if f.Upd[0].AgeMs != (13 * time.Minute).Milliseconds() {
		t.Fatalf("usage diff ageMs=%d, want %d", f.Upd[0].AgeMs, (13 * time.Minute).Milliseconds())
	}

	// Another metrics poll 15 s later: ageMs advances to 13m15s instead of resetting.
	clk.advance(15 * time.Second)
	ms.set(func(m *metricsSource) {
		m.pod = map[string]kube.Usage{"ingress-nginx/ctrl-a": {CPU: 40, Mem: 32 << 20}}
	})
	f = r1.next(t)
	if f.T != "diff" || len(f.Upd) != 1 || f.Upd[0].AgeMs != (13*time.Minute+15*time.Second).Milliseconds() {
		t.Fatalf("second usage diff: %+v", f)
	}

	// A real Kubernetes MODIFIED event brings a fresh Age cell: ageMs resets to 0
	// while preserving the carried CPU/MEM usage.
	st.ev <- kube.Event{Type: kube.Modified, Rows: []kube.Row{
		podAgeRow("u1", "ctrl-a", "13m", &kube.PodInfo{CPUReq: 100, CPULim: 500, MemReq: 64 << 20, MemLim: na}),
	}}
	f = r1.next(t)
	if f.T != "diff" || len(f.Upd) != 1 || f.Upd[0].AgeMs != 0 {
		t.Fatalf("watch event after usage poll: %+v", f)
	}
	// Column 4 is CPU, column 12 is Age in podCols layout.
	if string(f.Upd[0].Cells[4]) != "40" || rowCellString(t, f.Upd[0], 12) != "13m" {
		t.Fatalf("carried usage/age cells: cpu=%s age=%s", f.Upd[0].Cells[4], f.Upd[0].Cells[12])
	}

	// A new subscriber 2 minutes later sees Age "13m" + 2m elapsed.
	clk.advance(2 * time.Minute)
	s2, r2 := newSub(t, "s2")
	if err := h.Subscribe(kube.DevIdentity(), pods, "ingress-nginx", s2); err != nil {
		t.Fatal(err)
	}
	rows2 := snapshotRows(t, r2)
	if len(rows2) != 1 || rows2[0].AgeMs != (2*time.Minute).Milliseconds() || rowCellString(t, rows2[0], 12) != "13m" {
		t.Fatalf("second subscriber after watch event: %+v", rows2)
	}
}

// Paced snapshot replay computes each chunk's ageMs when that chunk is sent,
// and held diff frames drained afterwards carry their backlog wait at the frame
// level without mutating the broadcast shared with fast subscribers.
func TestHubPacedReplayAndHeldFrameAgeMs(t *testing.T) {
	src := newFakeSource(bigRows(2, kube.PageSize, 10)...) // 1000 rows -> 2 snapshot chunks
	clk := newFakeClock(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	h := NewHub(func(kube.Identity) (Source, error) { return src, nil }, HubOptions{
		Linger: time.Hour, Tick: 20 * time.Millisecond, RetryBase: 10 * time.Millisecond, MaxRetries: 2,
	})
	h.now = clk.now
	t.Cleanup(h.Close)

	s1, r1 := newSub(t, "fast")
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s1); err != nil {
		t.Fatal(err)
	}
	_ = snapshotRows(t, r1)
	st := stream(t, src)

	// 5 min later, a slow subscriber attaches and gets a 2-chunk paced snapshot.
	clk.advance(5 * time.Minute)
	s2, r2 := newSub(t, "slow")
	gate := make(chan bool)
	t.Cleanup(func() { close(gate) })
	s2.Wait = func() bool { return <-gate }
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s2); err != nil {
		t.Fatal(err)
	}
	if f := r2.next(t); f.T != "cols" {
		t.Fatalf("want cols, got %+v", f)
	}
	// Chunk 0 sent at +5m.
	gate <- true
	c0 := r2.next(t)
	if c0.T != "rows" || !c0.More || len(c0.Rows) != kube.PageSize || c0.Rows[0].AgeMs != (5*time.Minute).Milliseconds() {
		t.Fatalf("chunk 0: t=%s more=%v n=%d ageMs=%d", c0.T, c0.More, len(c0.Rows), c0.Rows[0].AgeMs)
	}

	// 10 s later, a watch event broadcasts: fast sub gets it immediately (ageMs 0),
	// slow sub holds it in its replay backlog.
	clk.advance(10 * time.Second)
	st.ev <- kube.Event{Type: kube.Modified, Rows: []kube.Row{testRow("u00000", "n00000", "updated")}}
	fastDiff := r1.next(t)
	if fastDiff.T != "diff" || fastDiff.AgeMs != 0 || len(fastDiff.Upd) != 1 || fastDiff.Upd[0].AgeMs != 0 {
		t.Fatalf("fast sub diff: %+v", fastDiff)
	}
	waitHeld(t, h, s2, 1)

	// 7 s later (total +5m17s from list, +7s held in backlog), drain chunk 1 and held diff.
	clk.advance(7 * time.Second)
	gate <- true
	c1 := r2.next(t)
	if c1.T != "rows" || c1.More || len(c1.Rows) != kube.PageSize || c1.Rows[0].AgeMs != (5*time.Minute+17*time.Second).Milliseconds() {
		t.Fatalf("chunk 1: t=%s more=%v n=%d ageMs=%d", c1.T, c1.More, len(c1.Rows), c1.Rows[0].AgeMs)
	}
	gate <- true
	heldDiff := r2.next(t)
	if heldDiff.T != "diff" || heldDiff.AgeMs != (7*time.Second).Milliseconds() || len(heldDiff.Upd) != 1 || heldDiff.Upd[0].AgeMs != 0 {
		t.Fatalf("held diff: %+v", heldDiff)
	}
}

// A subscriber joining during a stale API-server outage gets cached rows with
// accurate ageMs plus the stale frame; recovery re-list sends fresh rows (ageMs 0).
func TestHubStaleOutageSnapshotAgeMs(t *testing.T) {
	src := newFakeSource([]kube.Row{ageRow("u1", "ctrl-a", "30s")})
	src.cols = []kube.Column{{Name: "Name", Type: "string"}, {Name: "Age", Type: "string"}}
	clk := newFakeClock(time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC))
	h := NewHub(func(kube.Identity) (Source, error) { return src, nil }, HubOptions{
		Linger: time.Hour, Tick: 20 * time.Millisecond, RetryBase: 10 * time.Millisecond, MaxRetries: 0,
	})
	h.now = clk.now
	t.Cleanup(h.Close)

	s1, r1 := newSub(t, "s1")
	if err := h.Subscribe(kube.DevIdentity(), pods, "ingress-nginx", s1); err != nil {
		t.Fatal(err)
	}
	_ = snapshotRows(t, r1)
	st := stream(t, src)

	// Outage: list fails with 503, watch breaks -> watch enters stale state.
	src.mu.Lock()
	src.listErr = &kube.StatusError{Code: http.StatusServiceUnavailable, Message: "apiserver down"}
	src.mu.Unlock()
	st.ev <- &kube.StatusError{Code: http.StatusGone, Message: "expired"}
	if f := r1.next(t); f.T != "stale" {
		t.Fatalf("want stale, got %+v", f)
	}

	// 4 min into the outage, a new subscriber joins and gets aged snapshot + stale.
	clk.advance(4 * time.Minute)
	s2, r2 := newSub(t, "s2")
	if err := h.Subscribe(kube.DevIdentity(), pods, "ingress-nginx", s2); err != nil {
		t.Fatal(err)
	}
	rows2 := snapshotRows(t, r2)
	if len(rows2) != 1 || rows2[0].AgeMs != (4*time.Minute).Milliseconds() {
		t.Fatalf("stale snapshot rows: %+v", rows2)
	}
	if f := r2.next(t); f.T != "stale" {
		t.Fatalf("want trailing stale frame, got %+v", f)
	}

	// API server recovers with fresh Age "4m30s": both subscribers get ageMs 0.
	src.mu.Lock()
	src.listErr = nil
	src.pages = [][]kube.Row{{ageRow("u1", "ctrl-a", "4m30s")}}
	src.mu.Unlock()
	recRows := snapshotRows(t, r2)
	if len(recRows) != 1 || recRows[0].AgeMs != 0 || rowCellString(t, recRows[0], 1) != "4m30s" {
		t.Fatalf("recovered snapshot: %+v", recRows)
	}
}
