package clusters

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// monitorAPI is a remote API server with nodes and metrics. Every field can be
// changed while it runs.
type monitorAPI struct {
	srv *httptest.Server

	down        atomic.Bool // /readyz answers 503
	nodesDenied atomic.Bool // nodes answer 403
	noMetrics   atomic.Bool // metrics.k8s.io answers 404
	nodeStatus  atomic.Value
	mu          sync.Mutex
	paths       []string
	as          []string
}

func newMonitorAPI(t *testing.T) *monitorAPI {
	m := &monitorAPI{}
	m.nodeStatus.Store("Ready")
	m.srv = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		m.paths = append(m.paths, r.Method+" "+r.URL.Path)
		m.as = append(m.as, r.Header.Get("Impersonate-User"))
		m.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		forbid := func() {
			w.WriteHeader(http.StatusForbidden)
			fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"forbidden","reason":"Forbidden","code":403}`)
		}
		switch r.URL.Path {
		case "/readyz":
			if m.down.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				fmt.Fprint(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"not ready","reason":"ServiceUnavailable","code":503}`)
				return
			}
			fmt.Fprint(w, "ok")
		case "/version":
			fmt.Fprint(w, `{"gitVersion":"v1.34.1"}`)
		case "/api/v1/nodes":
			if m.nodesDenied.Load() {
				forbid()
				return
			}
			// Two nodes, 4 CPU and 8 GiB each; the second one in the status of the test.
			fmt.Fprintf(w, `{"kind":"Table","apiVersion":"meta.k8s.io/v1","metadata":{},"columnDefinitions":[{"name":"Name","type":"string"},{"name":"Status","type":"string"}],"rows":[
{"cells":["n1","Ready"],"object":{"metadata":{"name":"n1","uid":"u1"},"status":{"allocatable":{"cpu":"4","memory":"8Gi"}}}},
{"cells":["n2",%q],"object":{"metadata":{"name":"n2","uid":"u2"},"status":{"allocatable":{"cpu":"4","memory":"8Gi"}}}}]}`, m.nodeStatus.Load().(string))
		case "/apis/metrics.k8s.io/v1beta1/nodes":
			if m.noMetrics.Load() {
				w.WriteHeader(http.StatusNotFound)
				fmt.Fprint(w, `{"kind":"Status","status":"Failure","reason":"NotFound","code":404}`)
				return
			}
			// 2 of 8 CPUs, 4 of 16 GiB.
			fmt.Fprint(w, `{"items":[{"metadata":{"name":"n1"},"usage":{"cpu":"1","memory":"2Gi"}},{"metadata":{"name":"n2"},"usage":{"cpu":"1","memory":"2Gi"}}]}`)
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			fmt.Fprint(w, `{"status":{"allowed":true}}`)
		default:
			fmt.Fprint(w, `{"metadata":{},"items":[]}`)
		}
	}))
	t.Cleanup(m.srv.Close)
	return m
}

func (m *monitorAPI) spec(id string) Spec {
	return Spec{ID: id, Server: m.srv.URL, CAData: string(pemOf(m.srv)), Token: "monitor-token"}
}

func pemOf(s *httptest.Server) []byte {
	f := &fakeAPI{srv: s}
	return []byte(f.ca())
}

func (m *monitorAPI) impersonators() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.as...)
}

func TestProbeCollectsTheSnapshot(t *testing.T) {
	api := newMonitorAPI(t)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	if _, err := r.Add(context.Background(), api.spec("prod"), false); err != nil {
		t.Fatal(err)
	}
	e := r.lookup("prod")
	r.probe(context.Background(), e)
	a := r.adminInfo(e)
	if a.Status != StatusOK || a.Version != "v1.34.1" {
		t.Fatalf("%+v", a.Info)
	}
	h := a.Health
	if h.NodesTotal == nil || *h.NodesTotal != 2 || h.NodesReady == nil || *h.NodesReady != 2 {
		t.Fatalf("nodes: %+v", h)
	}
	if h.CPUPct == nil || *h.CPUPct != 25 || h.MemPct == nil || *h.MemPct != 25 {
		t.Fatalf("usage: cpu %v mem %v", h.CPUPct, h.MemPct)
	}
	if h.CheckedAt == nil || h.LastError != "" || h.LastErrorAt != nil {
		t.Fatalf("%+v", h)
	}
	// The monitor never impersonates: it uses the credential of the cluster as it is.
	for _, as := range api.impersonators() {
		if as != "" {
			t.Fatalf("the monitor impersonated %q", as)
		}
	}
	// One NotReady node.
	api.nodeStatus.Store("NotReady")
	r.probe(context.Background(), e)
	if h := r.adminInfo(e).Health; *h.NodesReady != 1 || *h.NodesTotal != 2 {
		t.Fatalf("%+v", h)
	}
	api.nodeStatus.Store("Ready,SchedulingDisabled")
	r.probe(context.Background(), e)
	if h := r.adminInfo(e).Health; *h.NodesReady != 2 {
		t.Fatalf("a cordoned node is still Ready: %+v", h)
	}
}

// Forbidden nodes or missing metrics are n/a, not errors.
func TestProbeNotAvailable(t *testing.T) {
	api := newMonitorAPI(t)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	if _, err := r.Add(context.Background(), api.spec("prod"), false); err != nil {
		t.Fatal(err)
	}
	e := r.lookup("prod")

	api.noMetrics.Store(true)
	r.probe(context.Background(), e)
	h := r.adminInfo(e).Health
	if h.NodesTotal == nil || h.CPUPct != nil || h.MemPct != nil || h.LastError != "" {
		t.Fatalf("no metrics-server: %+v", h)
	}

	api.noMetrics.Store(false)
	api.nodesDenied.Store(true)
	r.probe(context.Background(), e)
	a := r.adminInfo(e)
	if a.Status != StatusOK || a.NodesTotal != nil || a.NodesReady != nil || a.CPUPct != nil || a.LastError != "" || a.LastErrorAt != nil {
		t.Fatalf("nodes forbidden: %+v", a)
	}
	// The JSON leaves the fields out: n/a.
	b, _ := json.Marshal(a)
	for _, k := range []string{"nodesReady", "nodesTotal", "cpuPct", "memPct", "lastError"} {
		if strings.Contains(string(b), `"`+k+`"`) {
			t.Errorf("%s is in %s", k, b)
		}
	}
	if !strings.Contains(string(b), `"latencyMs"`) || !strings.Contains(string(b), `"checkedAt"`) {
		t.Errorf("%s", b)
	}
}

func TestProbeStateChangesAreReportedOnce(t *testing.T) {
	api := newMonitorAPI(t)
	var mu sync.Mutex
	var events []string
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{OnState: func(id string, up bool) {
		mu.Lock()
		defer mu.Unlock()
		events = append(events, fmt.Sprintf("%s:%v", id, up))
	}})
	if _, err := r.Add(context.Background(), api.spec("prod"), false); err != nil {
		t.Fatal(err)
	}
	e := r.lookup("prod")
	got := func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(events, ",")
	}
	r.probe(context.Background(), e) // up from the start: no event
	r.probe(context.Background(), e)
	if got() != "" {
		t.Fatalf("%s", got())
	}
	api.down.Store(true)
	for range 3 { // down, and down again: one event
		r.probe(context.Background(), e)
	}
	if got() != "prod:false" {
		t.Fatalf("%s", got())
	}
	a := r.adminInfo(e)
	if a.Status != StatusUnreachable || a.LastError == "" || a.LastErrorAt == nil || a.NodesTotal != nil || a.LatencyMs != 0 {
		t.Fatalf("down: %+v", a)
	}
	firstErr := *a.LastErrorAt
	api.down.Store(false)
	r.probe(context.Background(), e)
	r.probe(context.Background(), e)
	if got() != "prod:false,prod:true" {
		t.Fatalf("%s", got())
	}
	// The last error stays after the recovery, with its time.
	a = r.adminInfo(e)
	if a.Status != StatusOK || a.LastError == "" || !a.LastErrorAt.Equal(firstErr) || a.NodesTotal == nil {
		t.Fatalf("recovered: %+v", a)
	}
}

func TestNextDelayBacksOff(t *testing.T) {
	r := New(newPrimary(t), nil, Options{MonitorInterval: time.Minute, MonitorMaxBackoff: 5 * time.Minute})
	within := func(d, want time.Duration) bool {
		return d >= want-want/10-time.Millisecond && d <= want+want/10+time.Millisecond
	}
	for failures, want := range map[int]time.Duration{0: time.Minute, 1: 2 * time.Minute, 2: 4 * time.Minute, 3: 5 * time.Minute, 9: 5 * time.Minute} {
		for range 20 {
			if d := r.nextDelay(failures); !within(d, want) {
				t.Fatalf("%d failures: %v, want about %v", failures, d, want)
			}
		}
	}
}

func TestMonitorPollsAndSuppressesOnDemandChecks(t *testing.T) {
	api := newMonitorAPI(t)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{MonitorInterval: 30 * time.Millisecond, HealthTTL: time.Millisecond})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := r.Add(ctx, api.spec("early"), false); err != nil {
		t.Fatal(err)
	}
	r.StartMonitor(ctx)
	// A cluster added after the start is polled as well.
	if _, err := r.Add(ctx, api.spec("late"), false); err != nil {
		t.Fatal(err)
	}
	wait := func(id string) AdminInfo {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			e := r.lookup(id)
			e.mu.Lock()
			ok := e.health.CheckedAt != nil && e.status == StatusOK
			e.mu.Unlock()
			if ok {
				return r.adminInfo(e)
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%s was not polled", id)
		return AdminInfo{}
	}
	wait("early")
	a := wait("late")
	if a.NodesTotal == nil {
		t.Fatalf("%+v", a)
	}
	// It keeps polling: the check time moves.
	t0 := *a.CheckedAt
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && !r.adminInfo(r.lookup("late")).CheckedAt.After(t0) {
		time.Sleep(5 * time.Millisecond)
	}
	if !r.adminInfo(r.lookup("late")).CheckedAt.After(t0) {
		t.Fatal("the monitor did not poll again")
	}
	// The primary cluster is polled too: it is unreachable here.
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) && r.Admin()[0].Status != StatusUnreachable {
		time.Sleep(5 * time.Millisecond)
	}
	if got := r.Admin()[0]; got.Status != StatusUnreachable || got.LastError == "" {
		t.Fatalf("primary: %+v", got)
	}
	// Removing a cluster ends its polling.
	if err := r.Remove(ctx, "late"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	api.mu.Lock()
	n := len(api.paths)
	api.mu.Unlock()
	cancel()
	time.Sleep(100 * time.Millisecond)
	api.mu.Lock()
	after := len(api.paths)
	api.mu.Unlock()
	if after > n+8 { // "early" may still finish a round
		t.Fatalf("polling continues after the context ended: %d -> %d", n, after)
	}
}

func TestUsersSeeOnlyStatusAndVersion(t *testing.T) {
	api := newMonitorAPI(t)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	spec := api.spec("prod")
	spec.Access = &[]AccessEntry{{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}}}
	if _, err := r.Add(context.Background(), spec, false); err != nil {
		t.Fatal(err)
	}
	r.probe(context.Background(), r.lookup("prod"))
	var prod Info
	for _, i := range r.Visible(kube.Identity{Username: "u", Groups: []string{"k9w:viewer"}}) {
		if i.ID == "prod" {
			prod = i
		}
	}
	b, _ := json.Marshal(prod)
	for _, k := range []string{"nodes", "cpu", "mem", "latency", "lastError", "checkedAt"} {
		if strings.Contains(strings.ToLower(string(b)), k) {
			t.Errorf("a regular user sees %q in %s", k, b)
		}
	}
	if prod.Status != StatusOK || prod.Version != "v1.34.1" {
		t.Fatalf("%+v", prod)
	}
	if prod.Server != "" {
		t.Fatalf("a regular user sees the server URL: %+v", prod)
	}
	for _, i := range r.Visible(kube.Identity{Username: "u", Groups: []string{AdminGroup}}) {
		if i.ID == "prod" && i.Server == "" {
			t.Fatalf("an administrator does not see the server URL: %+v", i)
		}
	}
}

func TestOnGoneOnRemoveAndOnCredentialChange(t *testing.T) {
	api := newMonitorAPI(t)
	gone := make(chan string, 8)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Test: func(context.Context, Credentials) TestResult { return TestResult{OK: true} }})
	r.OnGone(func(id string) { gone <- id })
	ctx := context.Background()
	if _, err := r.Add(ctx, api.spec("prod"), false); err != nil {
		t.Fatal(err)
	}
	expectNone := func(why string) {
		t.Helper()
		select {
		case id := <-gone:
			t.Fatalf("%s: told that %s is gone", why, id)
		case <-time.After(50 * time.Millisecond):
		}
	}
	expectOne := func(why string) {
		t.Helper()
		select {
		case id := <-gone:
			if id != "prod" {
				t.Fatalf("%s: %s", why, id)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s: nobody was told", why)
		}
	}
	expectNone("an add")
	// Name and groups only: what is open stays open.
	if _, err := r.Update(ctx, "prod", Spec{DisplayName: "Prod"}, false); err != nil {
		t.Fatal(err)
	}
	expectNone("a rename")
	// Another token: the old credential is gone.
	if _, err := r.Update(ctx, "prod", Spec{Token: "another-token"}, false); err != nil {
		t.Fatal(err)
	}
	expectOne("new credentials")
	if err := r.Remove(ctx, "prod"); err != nil {
		t.Fatal(err)
	}
	expectOne("a removal")
	if err := r.Remove(ctx, "prod"); err == nil {
		t.Fatal("removed twice")
	}
	expectNone("a refused removal")
}

// The first check of a cluster does not wait for the polling interval, neither
// at the start of the monitor nor for a cluster added later.
func TestMonitorChecksAtOnce(t *testing.T) {
	api := newMonitorAPI(t)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{MonitorInterval: time.Hour, HealthTTL: time.Hour})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if _, err := r.Add(ctx, api.spec("first"), false); err != nil {
		t.Fatal(err)
	}
	r.StartMonitor(ctx)
	if _, err := r.Add(ctx, api.spec("second"), false); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"first", "second"} {
		e := r.lookup(id)
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			e.mu.Lock()
			st := e.status
			e.mu.Unlock()
			if st == StatusOK {
				break
			}
			time.Sleep(5 * time.Millisecond)
		}
		e.mu.Lock()
		st := e.status
		e.mu.Unlock()
		if st != StatusOK {
			t.Fatalf("%s: status %q after start, want %q within seconds of an hour-long interval", id, st, StatusOK)
		}
	}
}

func TestHealthSnapshotsTracksDownSinceAndRecovery(t *testing.T) {
	api := newMonitorAPI(t)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{NoBackgroundChecks: true})
	ctx := context.Background()
	if _, err := r.Add(ctx, api.spec("prod"), false); err != nil {
		t.Fatal(err)
	}
	e := r.lookup("prod")
	find := func(id string) HealthSnapshot {
		t.Helper()
		for _, s := range r.HealthSnapshots() {
			if s.ID == id {
				return s
			}
		}
		t.Fatalf("missing snapshot for %s", id)
		return HealthSnapshot{}
	}

	r.probe(ctx, e)
	if s := find("prod"); s.Status != StatusOK || !s.DownSince.IsZero() {
		t.Fatalf("healthy snapshot: %+v", s)
	}

	api.down.Store(true)
	r.probe(ctx, e)
	first := find("prod")
	if first.Status != StatusUnreachable || first.DownSince.IsZero() || first.LastError == "" {
		t.Fatalf("first failure snapshot: %+v", first)
	}

	time.Sleep(5 * time.Millisecond)
	r.probe(ctx, e)
	second := find("prod")
	if second.Status != StatusUnreachable || !second.DownSince.Equal(first.DownSince) {
		t.Fatalf("DownSince changed across consecutive failures: %v -> %v", first.DownSince, second.DownSince)
	}
	if !second.LastErrorAt.After(first.LastErrorAt) {
		t.Fatalf("LastErrorAt did not advance: %v -> %v", first.LastErrorAt, second.LastErrorAt)
	}

	api.down.Store(false)
	r.probe(ctx, e)
	recovered := find("prod")
	if recovered.Status != StatusOK || !recovered.DownSince.IsZero() || recovered.LastError == "" {
		t.Fatalf("recovered snapshot: %+v", recovered)
	}
}
