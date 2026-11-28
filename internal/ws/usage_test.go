package ws

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/w9s/internal/kube"
)

const na = kube.Unset

// metricsSource adds metrics to fakeSource.
type metricsSource struct {
	*fakeSource
	mm        sync.Mutex
	pod, node map[string]kube.Usage
	alloc     map[string]kube.Usage
	podCounts map[string]int
	err       error // metrics error
	allocErr  error
	podsErr   error
	calls     map[string]int
	lastNS    string
	lastSel   kube.Selectors
}

func newMetricsSource(src *fakeSource) *metricsSource {
	return &metricsSource{fakeSource: src, calls: map[string]int{}}
}

func (m *metricsSource) PodMetrics(_ context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error) {
	m.mm.Lock()
	defer m.mm.Unlock()
	m.calls["pods"]++
	m.lastNS, m.lastSel = ns, sel
	if m.err != nil {
		return nil, m.err
	}
	return clone(m.pod), nil
}

func (m *metricsSource) NodeMetrics(context.Context, kube.Selectors) (map[string]kube.Usage, error) {
	m.mm.Lock()
	defer m.mm.Unlock()
	m.calls["nodes"]++
	if m.err != nil {
		return nil, m.err
	}
	return clone(m.node), nil
}

func (m *metricsSource) NodeAllocatable(context.Context) (map[string]kube.Usage, error) {
	m.mm.Lock()
	defer m.mm.Unlock()
	m.calls["alloc"]++
	if m.allocErr != nil {
		return nil, m.allocErr
	}
	return clone(m.alloc), nil
}

func (m *metricsSource) NodePods(context.Context) (map[string]int, error) {
	m.mm.Lock()
	defer m.mm.Unlock()
	m.calls["podcounts"]++
	if m.podsErr != nil {
		return nil, m.podsErr
	}
	return clone(m.podCounts), nil
}

func (m *metricsSource) set(f func(m *metricsSource)) {
	m.mm.Lock()
	defer m.mm.Unlock()
	f(m)
}

func (m *metricsSource) count(name string) int {
	m.mm.Lock()
	defer m.mm.Unlock()
	return m.calls[name]
}

func clone[K comparable, V any](in map[K]V) map[K]V {
	if in == nil {
		return nil
	}
	out := make(map[K]V, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func usageHub(src Source) *Hub {
	return NewHub(func(kube.Identity) (Source, error) { return src, nil }, HubOptions{
		Linger: 150 * time.Millisecond, Tick: 20 * time.Millisecond, RetryBase: 10 * time.Millisecond, MaxRetries: 2,
		UsageInterval: 80 * time.Millisecond, UsageBackoff: 400 * time.Millisecond, MetricsTimeout: time.Second,
	})
}

var (
	podTableCols = []kube.Column{
		{Name: "Name", Type: "string"}, {Name: "Ready", Type: "string"}, {Name: "Status", Type: "string"},
		{Name: "Restarts", Type: "string"}, {Name: "Age", Type: "string"},
		{Name: "IP", Type: "string", Priority: 1}, {Name: "Node", Type: "string", Priority: 1},
		{Name: "Nominated Node", Type: "string", Priority: 1}, {Name: "Readiness Gates", Type: "string", Priority: 1},
	}
	nodeTableCols = []kube.Column{
		{Name: "Name", Type: "string"}, {Name: "Status", Type: "string"}, {Name: "Roles", Type: "string"},
		{Name: "Age", Type: "string"}, {Name: "Version", Type: "string"},
		{Name: "Internal-IP", Type: "string", Priority: 1}, {Name: "OS-Image", Type: "string", Priority: 1},
	}
	nodesGVR = kube.GVR{Version: "v1", Resource: "nodes"}
)

func colNames(l *layout) string {
	var n []string
	for _, c := range l.cols {
		n = append(n, c.Name)
	}
	return strings.Join(n, " ")
}

func TestLayout(t *testing.T) {
	tests := []struct {
		name  string
		kind  int
		tcols []kube.Column
		want  string
		prio0 int // leading columns with priority 0
	}{
		{"pods", extPods, podTableCols,
			"Name Ready Status Restarts CPU %CPU/R %CPU/L MEM %MEM/R %MEM/L IP Node Age Nominated Node Readiness Gates", 13},
		{"nodes", extNodes, nodeTableCols,
			"Name Status ROLE TAINTS Version PODS CPU CPU/A %CPU MEM MEM/A %MEM GPU/A GPU/C Age Internal-IP OS-Image", 15},
		{"pods, missing Table columns", extPods, []kube.Column{{Name: "NAME"}, {Name: "Status"}, {Name: "Extra", Priority: 0}},
			"NAME Status CPU %CPU/R %CPU/L MEM %MEM/R %MEM/L Extra", 9},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			l := newLayout(tt.kind, tt.tcols)
			if got := colNames(l); got != tt.want {
				t.Fatalf("cols\n got %s\nwant %s", got, tt.want)
			}
			for i, c := range l.cols {
				if (c.Priority == 0) != (i < tt.prio0) {
					t.Errorf("%s priority %d", c.Name, c.Priority)
				}
				if l.src[i] < 0 && c.Name != "ROLE" && c.Type != "integer" {
					t.Errorf("%s type %q", c.Name, c.Type)
				}
			}
		})
	}
}

func TestPercentAndMiB(t *testing.T) {
	tests := []struct{ v, total, want int64 }{
		{250, 1000, 25},
		{1, 3, 33},
		{2, 3, 67},
		{5, 1000, 1}, // 0.5 rounds up
		{4, 1000, 0},
		{0, 100, 0},
		{460, 4000, 12}, // 11.5
		{3000, 1000, 300},
		{na, 100, na},
		{10, na, na},
		{10, 0, na},
	}
	for _, tt := range tests {
		if got := percent(tt.v, tt.total); got != tt.want {
			t.Errorf("percent(%d, %d) = %d, want %d", tt.v, tt.total, got, tt.want)
		}
	}
	for v, want := range map[int64]int64{na: na, 0: 0, 1<<20 - 1: 0, 5048 << 20: 5048, 5048<<20 + 1<<19: 5048} {
		if got := mib(v); got != want {
			t.Errorf("mib(%d) = %d, want %d", v, got, want)
		}
	}
}

func cellsOf(t *testing.T, e entry) []any {
	t.Helper()
	var r struct {
		UID   string `json:"uid"`
		Cells []any  `json:"cells"`
	}
	if err := json.Unmarshal(e.row, &r); err != nil {
		t.Fatalf("row %s: %v", e.row, err)
	}
	return r.Cells
}

func podRow(uid, name, status string, info *kube.PodInfo) kube.Row {
	var r kube.Row
	for _, c := range []string{name, "1/1", status, "0", "5m", "10.0.0.1", "n1", "<none>", "<none>"} {
		b, _ := json.Marshal(c)
		r.Cells = append(r.Cells, b)
	}
	r.Object.Metadata = kube.ObjectMeta{UID: uid, Name: name, Namespace: "default", ResourceVersion: "1"}
	r.Pod = info
	return r
}

func nodeRow(uid, name string, info *kube.NodeInfo) kube.Row {
	var r kube.Row
	for _, c := range []string{name, "Ready", "worker", "3d", "v1.34.0", "10.0.0.2", "Debian"} {
		b, _ := json.Marshal(c)
		r.Cells = append(r.Cells, b)
	}
	r.Object.Metadata = kube.ObjectMeta{UID: uid, Name: name, ResourceVersion: "1"}
	r.Node = info
	return r
}

func asJSON(v ...any) string {
	b, _ := json.Marshal(v)
	return string(b)
}

func TestEncodePodRow(t *testing.T) {
	l := newLayout(extPods, podTableCols)
	r := podRow("u1", "a", "Running", &kube.PodInfo{CPUReq: 100, CPULim: 500, MemReq: 64 << 20, MemLim: na})
	e, err := l.encode(&r)
	if err != nil {
		t.Fatal(err)
	}
	want := asJSON("a", "1/1", "Running", "0", "n/a", "n/a", "n/a", "n/a", "n/a", "n/a", "10.0.0.1", "n1", "5m", "<none>", "<none>")
	if got := asJSON(cellsOf(t, e)...); got != want {
		t.Fatalf("cells\n got %s\nwant %s", got, want)
	}
	e2 := l.withUsage(e, 50, 32<<20, na)
	want = asJSON("a", "1/1", "Running", "0", 50, 50, 10, 32, 50, "n/a", "10.0.0.1", "n1", "5m", "<none>", "<none>")
	if got := asJSON(cellsOf(t, e2)...); got != want {
		t.Fatalf("cells\n got %s\nwant %s", got, want)
	}
	// Re-rendering again and back to unknown keeps the row well formed.
	e3 := l.withUsage(l.withUsage(e2, 1234, 3<<30, na), na, na, na)
	if string(e3.row) != string(e.row) {
		t.Fatalf("round trip\n got %s\nwant %s", e3.row, e.row)
	}
	// A row without pod info (decode failure) gets n/a for everything.
	r.Pod = nil
	e4, _ := l.encode(&r)
	e4 = l.withUsage(e4, 50, 32<<20, na)
	if c := cellsOf(t, e4); c[4] != 50.0 || c[5] != "n/a" || c[9] != "n/a" {
		t.Fatalf("cells %v", c)
	}
}

func TestEncodeNodeRow(t *testing.T) {
	l := newLayout(extNodes, nodeTableCols)
	r := nodeRow("n", "node-1", &kube.NodeInfo{CPUAlloc: 4000, MemAlloc: 7328 << 20, GPUAlloc: na, GPUCap: na, Roles: "control-plane", Taints: 2})
	e, _ := l.encode(&r)
	e = l.withUsage(e, 460, 5048<<20, 17)
	want := asJSON("node-1", "Ready", "control-plane", 2, "v1.34.0", 17, 460, 4000, 12, 5048, 7328, 69, "n/a", "n/a", "3d", "10.0.0.2", "Debian")
	if got := asJSON(cellsOf(t, e)...); got != want {
		t.Fatalf("cells\n got %s\nwant %s", got, want)
	}
	r = nodeRow("g", "gpu-1", &kube.NodeInfo{CPUAlloc: 8000, MemAlloc: 1 << 30, GPUAlloc: 1, GPUCap: 2, Roles: "<none>"})
	e, _ = l.encode(&r)
	want = asJSON("gpu-1", "Ready", "<none>", 0, "v1.34.0", "n/a", "n/a", 8000, "n/a", "n/a", 1024, "n/a", 1, 2, "3d", "10.0.0.2", "Debian")
	if got := asJSON(cellsOf(t, e)...); got != want {
		t.Fatalf("cells\n got %s\nwant %s", got, want)
	}
}

func cellAt(t *testing.T, row wireRow, i int) string {
	t.Helper()
	if i >= len(row.Cells) {
		t.Fatalf("row %s has %d cells", row.Name, len(row.Cells))
	}
	return string(row.Cells[i])
}

func TestHubPodUsage(t *testing.T) {
	info := &kube.PodInfo{CPUReq: 100, CPULim: 200, MemReq: 64 << 20, MemLim: na}
	src := newFakeSource([]kube.Row{podRow("u1", "a", "Running", info), podRow("u2", "b", "Running", info)})
	src.cols = podTableCols
	ms := newMetricsSource(src)
	ms.pod = map[string]kube.Usage{"default/a": {CPU: 50, Mem: 32 << 20}, "other/b": {CPU: 1, Mem: 1}}
	h := usageHub(ms)
	defer h.Close()
	s, r := newSub(t, "1")
	s.Selectors = kube.Selectors{Label: "app=web"}
	if err := h.Subscribe(kube.DevIdentity(), pods, "default", s); err != nil {
		t.Fatal(err)
	}
	if f := r.next(t); f.T != "cols" || len(f.Cols) != 15 || !strings.Contains(string(f.Cols[4]), `"name":"CPU","priority":0,"type":"integer"`) {
		t.Fatalf("cols %+v", f)
	}
	f := r.next(t)
	if f.T != "rows" || len(f.Rows) != 2 || cellAt(t, f.Rows[0], 4) != `"n/a"` {
		t.Fatalf("rows %+v", f)
	}
	st := stream(t, src)

	// The first poll follows the list: only the row with metrics changes.
	f = r.next(t)
	if f.T != "diff" || len(f.Upd) != 1 || f.Upd[0].UID != "u1" || len(f.Add)+len(f.Del) != 0 {
		t.Fatalf("diff %+v", f)
	}
	if got := strings.Join([]string{cellAt(t, f.Upd[0], 4), cellAt(t, f.Upd[0], 5), cellAt(t, f.Upd[0], 6),
		cellAt(t, f.Upd[0], 7), cellAt(t, f.Upd[0], 8), cellAt(t, f.Upd[0], 9)}, " "); got != `50 50 25 32 50 "n/a"` {
		t.Fatalf("usage cells %s", got)
	}
	ms.mm.Lock()
	if ms.lastNS != "default" || ms.lastSel.Label != "app=web" {
		t.Errorf("metrics asked for ns %q sel %+v", ms.lastNS, ms.lastSel)
	}
	ms.mm.Unlock()

	// Unchanged usage sends nothing.
	r.none(t, 300*time.Millisecond)

	// Only rows whose usage changed go out.
	ms.set(func(m *metricsSource) { m.pod["default/b"] = kube.Usage{CPU: 300, Mem: 1 << 30} })
	f = r.next(t)
	if f.T != "diff" || len(f.Upd) != 1 || f.Upd[0].UID != "u2" || cellAt(t, f.Upd[0], 5) != "300" {
		t.Fatalf("diff %+v", f)
	}

	// A watch update keeps the last usage.
	st.ev <- kube.Event{Type: kube.Modified, Rows: []kube.Row{podRow("u1", "a", "Terminating", info)}}
	f = r.next(t)
	if f.T != "diff" || len(f.Upd) != 1 || cellAt(t, f.Upd[0], 2) != `"Terminating"` || cellAt(t, f.Upd[0], 4) != "50" {
		t.Fatalf("diff %+v", f)
	}
	// A new pod starts at n/a and gets usage on the next poll.
	st.ev <- kube.Event{Type: kube.Added, Rows: []kube.Row{podRow("u3", "c", "Pending", info)}}
	f = r.next(t)
	if len(f.Add) != 1 || cellAt(t, f.Add[0], 4) != `"n/a"` {
		t.Fatalf("diff %+v", f)
	}
	ms.set(func(m *metricsSource) { m.pod["default/c"] = kube.Usage{CPU: 7, Mem: 0} })
	f = r.next(t)
	if len(f.Upd) != 1 || f.Upd[0].UID != "u3" || cellAt(t, f.Upd[0], 4) != "7" {
		t.Fatalf("diff %+v", f)
	}

	// metrics-server gone: usage cells become n/a, the table keeps working,
	// and polling backs off.
	ms.set(func(m *metricsSource) {
		m.err = &kube.StatusError{Code: http.StatusServiceUnavailable, Reason: "ServiceUnavailable", Message: "the server is currently unable to handle the request"}
	})
	f = r.next(t)
	if f.T != "diff" || len(f.Upd) != 3 {
		t.Fatalf("diff %+v", f)
	}
	for _, row := range f.Upd {
		for i := 4; i <= 9; i++ {
			if cellAt(t, row, i) != `"n/a"` {
				t.Fatalf("row %s cell %d = %s", row.Name, i, row.Cells[i])
			}
		}
	}
	before := ms.count("pods")
	time.Sleep(350 * time.Millisecond)
	if n := ms.count("pods") - before; n > 1 {
		t.Fatalf("%d polls in 350 ms while failing; want back-off", n)
	}
	st.ev <- kube.Event{Type: kube.Deleted, Rows: []kube.Row{podRow("u3", "c", "Pending", info)}}
	if f = r.next(t); len(f.Del) != 1 {
		t.Fatalf("diff %+v", f)
	}
}

func TestHubNodeUsage(t *testing.T) {
	src := newFakeSource([]kube.Row{
		nodeRow("n1", "node-1", &kube.NodeInfo{CPUAlloc: 4000, MemAlloc: 8 << 30, GPUAlloc: 1, GPUCap: 1, Roles: "worker"}),
		nodeRow("n2", "node-2", &kube.NodeInfo{CPUAlloc: 2000, MemAlloc: 4 << 30, GPUAlloc: na, GPUCap: na, Roles: "infra", Taints: 1}),
	})
	src.cols = nodeTableCols
	ms := newMetricsSource(src)
	ms.node = map[string]kube.Usage{"node-1": {CPU: 1000, Mem: 2 << 30}, "node-2": {CPU: 500, Mem: 1 << 30}}
	ms.podCounts = map[string]int{"node-1": 12}
	h := usageHub(ms)
	defer h.Close()
	s, r := newSub(t, "n")
	_ = h.Subscribe(kube.DevIdentity(), nodesGVR, "", s)
	if f := r.next(t); f.T != "cols" || len(f.Cols) != 17 {
		t.Fatalf("cols %+v", f)
	}
	r.next(t) // rows
	f := r.next(t)
	if f.T != "diff" || len(f.Upd) != 2 {
		t.Fatalf("diff %+v", f)
	}
	got := map[string]string{}
	for _, row := range f.Upd {
		var c []string
		for _, x := range row.Cells[2:14] {
			c = append(c, string(x))
		}
		got[row.Name] = strings.Join(c, " ")
	}
	if want := `"worker" 0 "v1.34.0" 12 1000 4000 25 2048 8192 25 1 1`; got["node-1"] != want {
		t.Errorf("node-1\n got %s\nwant %s", got["node-1"], want)
	}
	// Node with no pods listed counts 0.
	if want := `"infra" 1 "v1.34.0" 0 500 2000 25 1024 4096 25 "n/a" "n/a"`; got["node-2"] != want {
		t.Errorf("node-2\n got %s\nwant %s", got["node-2"], want)
	}

	// No cluster-wide pod list: PODS becomes n/a, the other cells stay.
	ms.set(func(m *metricsSource) {
		m.podsErr = &kube.StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: "pods is forbidden"}
	})
	f = r.next(t)
	if len(f.Upd) != 2 {
		t.Fatalf("diff %+v", f)
	}
	for _, row := range f.Upd {
		if cellAt(t, row, 5) != `"n/a"` || cellAt(t, row, 6) == `"n/a"` {
			t.Fatalf("row %s: %s", row.Name, row.Cells)
		}
	}
	// The pod count is retried after the back-off, not on every poll.
	before := ms.count("podcounts")
	time.Sleep(300 * time.Millisecond)
	if n := ms.count("podcounts") - before; n > 1 {
		t.Fatalf("pod counts listed %d times in 300 ms after a 403", n)
	}
}

func TestHubUsagePollStopsWithWatch(t *testing.T) {
	src := newFakeSource([]kube.Row{podRow("u1", "a", "Running", &kube.PodInfo{CPUReq: na, CPULim: na, MemReq: na, MemLim: na})})
	src.cols = podTableCols
	ms := newMetricsSource(src)
	h := usageHub(ms)
	defer h.Close()
	s, r := newSub(t, "1")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	r.next(t)
	r.next(t)
	deadline := time.Now().Add(2 * time.Second)
	for ms.count("pods") < 2 {
		if time.Now().After(deadline) {
			t.Fatal("no polls")
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.Unsubscribe(s)
	for h.Watches() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("watch not closed")
		}
		time.Sleep(10 * time.Millisecond)
	}
	n := ms.count("pods")
	time.Sleep(300 * time.Millisecond)
	if ms.count("pods") != n {
		t.Fatalf("polls went on after the watch closed: %d -> %d", n, ms.count("pods"))
	}
}

func TestHubPlainSourceHasNoUsage(t *testing.T) {
	src := newFakeSource([]kube.Row{podRow("u1", "a", "Running", nil)})
	src.cols = podTableCols
	h := testHub(src) // fakeSource is not a MetricsSource
	defer h.Close()
	s, r := newSub(t, "1")
	_ = h.Subscribe(kube.DevIdentity(), pods, "default", s)
	if f := r.next(t); len(f.Cols) != len(podTableCols) {
		t.Fatalf("cols %+v", f)
	}
}

func statsFrame(t *testing.T, r *recorder) (cpu, mem, reason string) {
	t.Helper()
	f := r.next(t)
	if f.T != "stats" {
		t.Fatalf("got %+v", f)
	}
	return string(f.CPU), string(f.Mem), f.Reason
}

func TestStatsFrames(t *testing.T) {
	forbidden := &kube.StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: "no"}
	tests := []struct {
		name             string
		metricsErr       error
		allocErr         error
		node, alloc      map[string]kube.Usage
		plain            bool
		cpu, mem, reason string
	}{
		{name: "ok",
			node:  map[string]kube.Usage{"a": {CPU: 460, Mem: 5048 << 20}, "b": {CPU: 1000, Mem: 1 << 30}, "gone": {CPU: 9999, Mem: 1}},
			alloc: map[string]kube.Usage{"a": {CPU: 4000, Mem: 7328 << 20}, "b": {CPU: 4000, Mem: 8 << 30}, "nometrics": {CPU: 64000, Mem: 1 << 40}},
			cpu:   "18", mem: "39"},
		{name: "metrics-server missing", metricsErr: &kube.StatusError{Code: http.StatusNotFound}, cpu: "null", mem: "null", reason: "metrics_unavailable"},
		{name: "metrics-server down", metricsErr: &kube.StatusError{Code: http.StatusServiceUnavailable}, cpu: "null", mem: "null", reason: "metrics_unavailable"},
		{name: "timeout", metricsErr: context.DeadlineExceeded, cpu: "null", mem: "null", reason: "metrics_unavailable"},
		{name: "metrics forbidden", metricsErr: forbidden, cpu: "null", mem: "null", reason: "forbidden"},
		{name: "nodes forbidden", allocErr: forbidden, node: map[string]kube.Usage{"a": {}}, cpu: "null", mem: "null", reason: "forbidden"},
		{name: "no overlap", node: map[string]kube.Usage{"a": {CPU: 1}}, alloc: map[string]kube.Usage{"b": {CPU: 1, Mem: 1}}, cpu: "null", mem: "null", reason: "metrics_unavailable"},
		{name: "source without metrics", plain: true, cpu: "null", mem: "null", reason: "metrics_unavailable"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var src Source = newFakeSource()
			if !tt.plain {
				ms := newMetricsSource(newFakeSource())
				ms.err, ms.allocErr, ms.node, ms.alloc = tt.metricsErr, tt.allocErr, tt.node, tt.alloc
				src = ms
			}
			h := usageHub(src)
			defer h.Close()
			s, r := newSub(t, "s")
			if err := h.SubscribeStats(kube.DevIdentity(), s); err != nil {
				t.Fatal(err)
			}
			cpu, mem, reason := statsFrame(t, r)
			if cpu != tt.cpu || mem != tt.mem || reason != tt.reason {
				t.Fatalf("got cpu=%s mem=%s reason=%q, want %s %s %q", cpu, mem, reason, tt.cpu, tt.mem, tt.reason)
			}
		})
	}
}

func TestStatsShared(t *testing.T) {
	ms := newMetricsSource(newFakeSource())
	ms.node = map[string]kube.Usage{"a": {CPU: 1000, Mem: 1 << 30}}
	ms.alloc = map[string]kube.Usage{"a": {CPU: 4000, Mem: 4 << 30}}
	h := usageHub(ms)
	defer h.Close()
	alice := kube.Identity{Username: "alice", Groups: []string{"w9s:viewer"}}
	bob := kube.Identity{Username: "bob", Groups: []string{"w9s:viewer"}}

	var subs []*Sub
	var recs []*recorder
	for i := range 10 { // ten tabs
		s, r := newSub(t, "s")
		if err := h.SubscribeStats(alice, s); err != nil {
			t.Fatal(err)
		}
		subs, recs = append(subs, s), append(recs, r)
		if i == 0 {
			if cpu, mem, _ := statsFrame(t, r); cpu != "25" || mem != "25" {
				t.Fatalf("cpu=%s mem=%s", cpu, mem)
			}
		} else {
			statsFrame(t, r) // the last figures, at once
		}
	}
	if h.StatsPolls() != 1 {
		t.Fatalf("polls=%d, want 1 for one identity", h.StatsPolls())
	}
	// Every 15 s (here 80 ms) all subscribers get a frame from one poll.
	start := ms.count("nodes")
	for _, r := range recs {
		statsFrame(t, r)
	}
	if n := ms.count("nodes") - start; n > 2 {
		t.Fatalf("%d metrics requests for one round of ten subscribers", n)
	}

	sb, rb := newSub(t, "s")
	_ = h.SubscribeStats(bob, sb)
	statsFrame(t, rb)
	if h.StatsPolls() != 2 {
		t.Fatalf("polls=%d, want one per identity", h.StatsPolls())
	}
	h.Unsubscribe(sb)

	// Unsubscribed: no more frames; the poll stops after the linger.
	for _, s := range subs {
		h.Unsubscribe(s)
	}
	h.Unsubscribe(subs[0]) // idempotent
	deadline := time.Now().Add(2 * time.Second)
	for h.StatsPolls() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("stats polls not stopped")
		}
		time.Sleep(10 * time.Millisecond)
	}
	n := ms.count("nodes")
	time.Sleep(250 * time.Millisecond)
	if ms.count("nodes") != n {
		t.Fatal("stats polled after stop")
	}
	for _, r := range recs {
		for {
			select {
			case f := <-r.frames:
				if f.T != "stats" {
					t.Fatalf("frame %+v", f)
				}
				continue
			default:
			}
			break
		}
		r.none(t, 10*time.Millisecond)
	}
}

func TestConnStatsOp(t *testing.T) {
	ms := newMetricsSource(newFakeSource())
	ms.node = map[string]kube.Usage{"a": {CPU: 1, Mem: 1}}
	ms.alloc = map[string]kube.Usage{"a": {CPU: 4, Mem: 4}}
	h := usageHub(ms)
	t.Cleanup(h.Close)
	srv := httptest.NewUnstartedServer(nil)
	srv.Start()
	t.Cleanup(srv.Close)
	origin := srv.URL
	srv.Config.Handler = &Handler{
		Hub: h, Origin: origin, MaxSubs: 2,
		Identify: func(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil },
	}
	c, _, err := dial(t, srv.URL, origin)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	write(t, c, `{"op":"stats","id":"s"}`)
	if f := readFrame(t, c); f.ID != "s" || f.T != "stats" || string(f.CPU) != "25" {
		t.Fatalf("got %+v", f)
	}
	// Counts against the subscription limit.
	write(t, c, `{"op":"stats","id":"s2"}`)
	readFrame(t, c)
	write(t, c, `{"op":"stats","id":"s3"}`)
	for {
		f := readFrame(t, c)
		if f.ID == "s3" {
			if f.T != "err" || f.Code != http.StatusTooManyRequests {
				t.Fatalf("got %+v", f)
			}
			break
		}
	}
	write(t, c, `{"op":"unsub","id":"s"}`)
	write(t, c, `{"op":"unsub","id":"s2"}`)
	deadline := time.Now().Add(2 * time.Second)
	for h.StatsPolls() != 0 {
		if time.Now().After(deadline) {
			t.Fatal("stats poll not released after unsub")
		}
		time.Sleep(10 * time.Millisecond)
	}
}
