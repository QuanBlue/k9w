package ampull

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

	"github.com/prometheus/alertmanager/alert"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/store"
)

var t0 = time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)

// fakeAlert is one alert of the fake server's answer.
type fakeAlert struct {
	Labels      map[string]string `json:"labels"`
	Annotations map[string]string `json:"annotations"`
	State       string            `json:"state"`
	ActiveAt    time.Time         `json:"activeAt"`
	Value       string            `json:"value"`
}

// fakeProm is a metrics source that answers /api/v1/alerts (or only the
// vmalert path), like Prometheus or VictoriaMetrics.
type fakeProm struct {
	srv *httptest.Server

	mu     sync.Mutex
	alerts []fakeAlert
	status int
	vmOnly bool
	paths  []string
	// prefix is stripped from the path first: the sub path of the source URL.
	prefix string
}

func newFakeProm(t *testing.T) *fakeProm {
	t.Helper()
	f := &fakeProm{status: 200}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.paths = append(f.paths, r.URL.Path)
		path := strings.TrimPrefix(r.URL.Path, f.prefix)
		if f.status != 200 {
			w.WriteHeader(f.status)
			return
		}
		switch {
		case path == "/api/v1/alerts" && !f.vmOnly, path == "/vmalert/api/v1/alerts":
		default:
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"alerts": f.alerts}})
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeProm) set(as ...fakeAlert) {
	f.mu.Lock()
	f.alerts = as
	f.mu.Unlock()
}

func (f *fakeProm) setStatus(code int) {
	f.mu.Lock()
	f.status = code
	f.mu.Unlock()
}

func (f *fakeProm) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.paths...)
}

func (f *fakeProm) endpoint(t *testing.T, filter string) *ai.PromEndpoint {
	t.Helper()
	ep, err := ai.NewPromEndpoint(nil, ai.PromSpec{URL: f.srv.URL, Filter: filter}, f.srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return ep
}

func firing(name, pod string) fakeAlert {
	return fakeAlert{
		Labels:      map[string]string{"alertname": name, "pod": pod, "namespace": "shop", "severity": "warning"},
		Annotations: map[string]string{"summary": name + " on " + pod},
		State:       "firing", ActiveAt: t0.Add(-time.Hour), Value: "1e+00",
	}
}

// endpoints is a fixed endpoint per cluster.
type endpoints map[string]*ai.PromEndpoint

func (e endpoints) Effective(cluster string) (*ai.PromEndpoint, string, bool) {
	ep, ok := e[cluster]
	return ep, cluster, ok
}

type rig struct {
	p   *Puller
	now time.Time
	on  map[string]bool
	mu  sync.Mutex
}

func newRig(t *testing.T, eps endpoints, tweak func(*Options)) *rig {
	t.Helper()
	r := &rig{now: t0, on: map[string]bool{}}
	for id := range eps {
		r.on[id] = true
	}
	o := Options{
		Endpoints: eps,
		Clusters: func() []string {
			ids := make([]string, 0, len(eps))
			for id := range eps {
				ids = append(ids, id)
			}
			return ids
		},
		Enabled: func(c string) bool { r.mu.Lock(); defer r.mu.Unlock(); return r.on[c] },
		Now:     func() time.Time { r.mu.Lock(); defer r.mu.Unlock(); return r.now },
	}
	if tweak != nil {
		tweak(&o)
	}
	r.p = New(o)
	return r
}

func (r *rig) advance(d time.Duration) {
	r.mu.Lock()
	r.now = r.now.Add(d)
	r.mu.Unlock()
}

func (r *rig) setOn(c string, on bool) {
	r.mu.Lock()
	r.on[c] = on
	r.mu.Unlock()
}

func snap(t *testing.T, p *Puller, cluster string) map[string]*alert.Alert {
	t.Helper()
	as, err := p.Snapshot(context.Background(), cluster)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]*alert.Alert{}
	for _, a := range as {
		out[string(a.Labels["pod"])] = a
	}
	return out
}

func status(t *testing.T, p *Puller, cluster string) Status {
	t.Helper()
	st, err := p.Status(t.Context(), cluster, p.enabled(cluster))
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func drain(p *Puller) []string {
	var out []string
	for {
		select {
		case c := <-p.Changed():
			out = append(out, c)
		default:
			return out
		}
	}
}

func TestPrometheusShapeFiringOnlyAndConversion(t *testing.T) {
	f := newFakeProm(t)
	pending := firing("PodDown", "p-pending")
	pending.State = "pending"
	f.set(firing("PodDown", "p1"), pending)
	r := newRig(t, endpoints{"default": f.endpoint(t, "")}, nil)
	r.p.Poll(context.Background())

	got := snap(t, r.p, "default")
	if len(got) != 1 || got["p1"] == nil {
		t.Fatalf("alerts = %v, want only the firing p1", got)
	}
	a := got["p1"]
	if a.Labels["alertname"] != "PodDown" || a.Labels["severity"] != "warning" || a.Annotations["summary"] != "PodDown on p1" {
		t.Fatalf("labels/annotations: %v %v", a.Labels, a.Annotations)
	}
	if !a.StartsAt.Equal(t0.Add(-time.Hour)) {
		t.Fatalf("StartsAt = %v, want activeAt", a.StartsAt)
	}
	if want := t0.Add(3 * DefaultInterval); !a.EndsAt.Equal(want) {
		t.Fatalf("EndsAt = %v, want now + 3 intervals = %v", a.EndsAt, want)
	}
	if a.GeneratorURL != "" {
		t.Fatalf("GeneratorURL = %q, want empty", a.GeneratorURL)
	}
	if a.ResolvedAt(t0) {
		t.Fatal("a firing alert must not be resolved")
	}
	if p := f.seen(); len(p) != 1 || p[0] != "/api/v1/alerts" {
		t.Fatalf("paths = %v", p)
	}
	if c := drain(r.p); len(c) != 1 || c[0] != "default" {
		t.Fatalf("changed = %v", c)
	}
	// Reading the same answer again changes nothing for the engine, and only moves the end.
	r.advance(DefaultInterval)
	r.p.Poll(context.Background())
	if c := drain(r.p); len(c) != 0 {
		t.Fatalf("changed after an identical read = %v", c)
	}
	if got := snap(t, r.p, "default")["p1"]; !got.EndsAt.Equal(t0.Add(DefaultInterval + 3*DefaultInterval)) {
		t.Fatalf("EndsAt not moved: %v", got.EndsAt)
	}
}

func TestVmalertShapeFallsBackOn404(t *testing.T) {
	f := newFakeProm(t)
	f.vmOnly = true
	// vmalert adds fields of its own, and may send state "firing" with a value as a number.
	f.set(firing("HighLatency", "p1"))
	r := newRig(t, endpoints{"default": f.endpoint(t, "")}, nil)
	r.p.Poll(context.Background())
	if got := snap(t, r.p, "default"); len(got) != 1 {
		t.Fatalf("alerts = %v", got)
	}
	if p := f.seen(); len(p) != 2 || p[0] != "/api/v1/alerts" || p[1] != "/vmalert/api/v1/alerts" {
		t.Fatalf("paths = %v, want /api/v1/alerts then /vmalert/api/v1/alerts", p)
	}
	if st := status(t, r.p, "default"); st.LastError != "" || st.Alerts != 1 {
		t.Fatalf("status = %+v", st)
	}
}

func TestOtherErrorsDoNotTryTheVmalertPath(t *testing.T) {
	f := newFakeProm(t)
	f.setStatus(500)
	r := newRig(t, endpoints{"default": f.endpoint(t, "")}, nil)
	r.p.Poll(context.Background())
	if p := f.seen(); len(p) != 1 {
		t.Fatalf("paths = %v, want one request", p)
	}
}

func TestTwoMissesResolveAndTenMinutesDrop(t *testing.T) {
	f := newFakeProm(t)
	f.set(firing("PodDown", "p1"), firing("PodDown", "p2"))
	r := newRig(t, endpoints{"default": f.endpoint(t, "")}, nil)
	ctx := context.Background()
	r.p.Poll(ctx)
	drain(r.p)

	// p2 stops firing: the first miss changes nothing.
	f.set(firing("PodDown", "p1"))
	r.advance(DefaultInterval)
	r.p.Poll(ctx)
	got := snap(t, r.p, "default")
	if len(got) != 2 || got["p2"].ResolvedAt(r.now) {
		t.Fatalf("after one miss: %v", got)
	}
	if c := drain(r.p); len(c) != 0 {
		t.Fatalf("changed after one miss = %v", c)
	}

	// The second miss resolves it, at the time of that read.
	r.advance(DefaultInterval)
	second := r.now
	r.p.Poll(ctx)
	got = snap(t, r.p, "default")
	if !got["p2"].ResolvedAt(r.now) || !got["p2"].EndsAt.Equal(second) {
		t.Fatalf("p2 after two misses: resolved=%v endsAt=%v want %v", got["p2"].ResolvedAt(r.now), got["p2"].EndsAt, second)
	}
	if got["p1"].ResolvedAt(r.now) {
		t.Fatal("p1 is still firing")
	}
	if c := drain(r.p); len(c) != 1 {
		t.Fatalf("changed on resolve = %v", c)
	}
	if st := status(t, r.p, "default"); st.Alerts != 1 || st.Resolved != 1 {
		t.Fatalf("status = %+v", st)
	}

	// Kept for 10 minutes after its end, then gone (by Snapshot and by the next read).
	r.advance(ResolvedKeep - time.Second)
	if got = snap(t, r.p, "default"); got["p2"] == nil {
		t.Fatal("p2 dropped before 10 minutes")
	}
	r.advance(2 * time.Second)
	if got = snap(t, r.p, "default"); got["p2"] != nil {
		t.Fatal("p2 kept after 10 minutes")
	}

	// A resolved alert that fires again is firing again.
	f.set(firing("PodDown", "p1"), firing("PodDown", "p3"))
	r.p.Poll(ctx)
	f.set(firing("PodDown", "p1"))
	r.advance(DefaultInterval)
	r.p.Poll(ctx)
	r.advance(DefaultInterval)
	r.p.Poll(ctx)
	f.set(firing("PodDown", "p1"), firing("PodDown", "p3"))
	r.advance(DefaultInterval)
	r.p.Poll(ctx)
	if got = snap(t, r.p, "default"); got["p3"] == nil || got["p3"].ResolvedAt(r.now) {
		t.Fatalf("p3 should fire again: %v", got["p3"])
	}
}

func TestCapPerCluster(t *testing.T) {
	f := newFakeProm(t)
	var as []fakeAlert
	for i := range MaxAlerts + 50 {
		as = append(as, firing("PodDown", fmt.Sprintf("p%d", i)))
	}
	f.set(as...)
	r := newRig(t, endpoints{"default": f.endpoint(t, "")}, nil)
	r.p.Poll(context.Background())
	st := status(t, r.p, "default")
	if st.Alerts != MaxAlerts || st.Dropped != 50 {
		t.Fatalf("status = %+v, want %d kept and 50 dropped", st, MaxAlerts)
	}
	if got := snap(t, r.p, "default"); len(got) != MaxAlerts {
		t.Fatalf("snapshot = %d", len(got))
	}
}

func TestLabelFilterOnTheReturnedAlerts(t *testing.T) {
	f := newFakeProm(t)
	mine, other, noLabel := firing("PodDown", "mine"), firing("PodDown", "other"), firing("PodDown", "nolabel")
	mine.Labels["cluster"], other.Labels["cluster"] = "prod", "staging"
	mine.Labels["team"], other.Labels["team"], noLabel.Labels["team"] = "web", "web", "web"
	f.set(mine, other, noLabel)

	r := newRig(t, endpoints{"default": f.endpoint(t, `cluster="prod"`)}, nil)
	r.p.Poll(context.Background())
	if got := snap(t, r.p, "default"); len(got) != 1 || got["mine"] == nil {
		t.Fatalf("= matcher: %v", got)
	}

	r = newRig(t, endpoints{"default": f.endpoint(t, `cluster!="staging",team=~"w.b"`)}, nil)
	r.p.Poll(context.Background())
	if got := snap(t, r.p, "default"); len(got) != 2 || got["other"] != nil {
		t.Fatalf("!= and =~ matchers: %v", got)
	}

	r = newRig(t, endpoints{"default": f.endpoint(t, `cluster!~"stag.*"`)}, nil)
	r.p.Poll(context.Background())
	if got := snap(t, r.p, "default"); len(got) != 2 || got["other"] != nil {
		t.Fatalf("!~ matcher: %v", got)
	}
}

func TestClippingAndInvalidAlerts(t *testing.T) {
	f := newFakeProm(t)
	long := firing("PodDown", "long")
	long.Labels["big"] = strings.Repeat("é", 2000)
	long.Annotations["description"] = strings.Repeat("x", 10000)
	long.Labels["empty"] = ""
	noName := firing("", "noname")
	delete(noName.Labels, "alertname")
	badName := firing("PodDown", "badname")
	badName.Labels["bad-name"] = "x"
	f.set(long, noName, badName)
	r := newRig(t, endpoints{"default": f.endpoint(t, "")}, nil)
	r.p.Poll(context.Background())
	got := snap(t, r.p, "default")
	if len(got) != 1 || got["long"] == nil {
		t.Fatalf("alerts = %v", got)
	}
	a := got["long"]
	if n := len(a.Labels["big"]); n > 1024 || n < 1000 {
		t.Fatalf("label value is %d bytes, want clipped to 1024", n)
	}
	if n := len(a.Annotations["description"]); n != 4096 {
		t.Fatalf("annotation is %d bytes, want 4096", n)
	}
	if _, ok := a.Labels["empty"]; ok {
		t.Fatal("an empty label must be dropped")
	}
	if st := status(t, r.p, "default"); st.Dropped != 2 {
		t.Fatalf("dropped = %d, want 2", st.Dropped)
	}
}

func TestErrorStatusAndRecovery(t *testing.T) {
	f := newFakeProm(t)
	f.set(firing("PodDown", "p1"))
	r := newRig(t, endpoints{"default": f.endpoint(t, "")}, nil)
	ctx := context.Background()
	r.p.Poll(ctx)
	if st := status(t, r.p, "default"); !st.Enabled || st.LastSuccess.IsZero() || st.LastError != "" || st.Alerts != 1 || st.IntervalSeconds != 30 {
		t.Fatalf("status after a read = %+v", st)
	}

	f.setStatus(500)
	r.advance(DefaultInterval)
	r.p.Poll(ctx)
	st := status(t, r.p, "default")
	if st.LastError == "" || !st.LastErrorAt.Equal(r.now) || st.Errors != 1 || !st.LastSuccess.Equal(t0) {
		t.Fatalf("status after an error = %+v", st)
	}
	if strings.Contains(st.LastError, f.srv.URL) {
		t.Fatalf("the error holds the URL: %q", st.LastError)
	}
	// The alerts stay while reads fail, and their end lapses after 3 intervals.
	a := snap(t, r.p, "default")["p1"]
	if a == nil || a.EndsAt.Before(t0.Add(DefaultInterval)) {
		t.Fatalf("alert after one failed read: %v", a)
	}
	if !a.ResolvedAt(t0.Add(3*DefaultInterval + time.Second)) {
		t.Fatal("the alert must end when reads keep failing")
	}

	f.setStatus(200)
	r.advance(DefaultInterval)
	r.p.Poll(ctx)
	if st = status(t, r.p, "default"); st.LastSuccess.IsZero() || !st.LastSuccess.Equal(r.now) || st.Errors != 1 {
		t.Fatalf("status after recovery = %+v", st)
	}
}

func TestNoMetricsSourceIsAnError(t *testing.T) {
	r := newRig(t, endpoints{}, func(o *Options) {
		o.Clusters = func() []string { return []string{"prod"} }
		o.Enabled = func(string) bool { return true }
	})
	r.p.Poll(context.Background())
	if st := status(t, r.p, "prod"); !strings.Contains(st.LastError, "no metrics source") || st.Errors != 1 {
		t.Fatalf("status = %+v", st)
	}
}

func TestSwitchOffDropsTheAlerts(t *testing.T) {
	f := newFakeProm(t)
	f.set(firing("PodDown", "p1"))
	r := newRig(t, endpoints{"default": f.endpoint(t, "")}, nil)
	r.p.Poll(context.Background())
	drain(r.p)
	r.setOn("default", false)
	n := len(f.seen())
	r.p.Poll(context.Background())
	if len(f.seen()) != n {
		t.Fatal("a cluster with the switch off was read")
	}
	if got := snap(t, r.p, "default"); len(got) != 0 {
		t.Fatalf("alerts = %v", got)
	}
	if c := drain(r.p); len(c) != 1 {
		t.Fatalf("the engine must be told: %v", c)
	}
	if st := status(t, r.p, "default"); st.Enabled || st.Alerts != 0 {
		t.Fatalf("status = %+v", st)
	}
}

func TestOnlyTheLeaderReads(t *testing.T) {
	f1, f2 := newFakeProm(t), newFakeProm(t)
	f1.set(firing("PodDown", "a"))
	f2.set(firing("PodDown", "b"))
	var lead atomic.Bool
	lead.Store(false)
	r := newRig(t, endpoints{"one": f1.endpoint(t, ""), "two": f2.endpoint(t, "")}, func(o *Options) {
		o.IsLeader = func(c string) bool { return c == "one" && lead.Load() }
	})
	ctx := context.Background()
	r.p.Poll(ctx)
	if len(f1.seen())+len(f2.seen()) != 0 {
		t.Fatalf("a replica that is not the leader read: %v %v", f1.seen(), f2.seen())
	}
	lead.Store(true)
	r.p.Poll(ctx)
	if len(f1.seen()) != 1 || len(f2.seen()) != 0 {
		t.Fatalf("reads: one=%v two=%v, want only cluster one", f1.seen(), f2.seen())
	}
	if len(snap(t, r.p, "one")) != 1 {
		t.Fatal("no alerts for the cluster this replica leads")
	}
	// Leadership lost: the alerts are dropped, not served stale.
	lead.Store(false)
	r.p.Poll(ctx)
	if len(snap(t, r.p, "one")) != 0 {
		t.Fatal("stale alerts after leadership was lost")
	}
	// SetLeader replaces the function.
	r.p.SetLeader(func(string) bool { return true })
	r.p.Poll(ctx)
	if len(f2.seen()) != 1 {
		t.Fatalf("after SetLeader: two=%v", f2.seen())
	}
}

func TestStartPollsAtOnceAndCloseStops(t *testing.T) {
	f := newFakeProm(t)
	f.set(firing("PodDown", "p1"))
	r := newRig(t, endpoints{"default": f.endpoint(t, "")}, func(o *Options) { o.Interval = 10 * time.Millisecond })
	r.p.Start(context.Background())
	deadline := time.Now().Add(5 * time.Second)
	for len(snap(t, r.p, "default")) == 0 {
		if time.Now().After(deadline) {
			t.Fatal("no read after Start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.p.Close()
	n := len(f.seen())
	time.Sleep(60 * time.Millisecond)
	if len(f.seen()) != n {
		t.Fatal("reads go on after Close")
	}
	r.p.Close() // twice is fine
}

// The remote path: a *.svc metrics URL of another cluster is read through the
// API server's service proxy, with the label filter, like the right-sizing query.
func TestRemoteClusterThroughTheServiceProxy(t *testing.T) {
	ctx := context.Background()
	f := newFakeProm(t)
	staging := firing("PodDown", "remote")
	staging.Labels["cluster"] = "staging"
	otherCluster := firing("PodDown", "elsewhere")
	otherCluster.Labels["cluster"] = "prod"
	f.set(staging, otherCluster)

	var proxyCalls atomic.Int32
	src := metricsrc.New(metricsrc.Options{
		Backend: store.NewMemoryBackend(),
		Proxy: func(cluster, ns, seg, sub string) (*http.Client, string, error) {
			proxyCalls.Add(1)
			// The API server would forward to the service; the fake answers at its path.
			return f.srv.Client(), f.srv.URL + sub, nil
		},
	})
	if _, err := src.Put(ctx, "staging", metricsrc.PutInput{Config: metricsrc.Config{
		URL: "http://vmselect.monitoring.svc:8481/select/12/prometheus", Filter: `cluster="staging"`,
	}}, "admin"); err != nil {
		t.Fatal(err)
	}
	if err := src.SetAlertsPull(ctx, "staging", true); err != nil {
		t.Fatal(err)
	}
	// vmselect behind the proxy answers on the vmalert path only.
	f.mu.Lock()
	f.vmOnly, f.prefix = true, "/select/12/prometheus"
	f.mu.Unlock()

	p := New(Options{
		Endpoints: src,
		Clusters:  func() []string { return []string{"default", "staging"} },
		Enabled:   src.AlertsPull,
		Now:       func() time.Time { return t0 },
	})
	p.Poll(ctx)
	got := snap(t, p, "staging")
	if len(got) != 1 || got["remote"] == nil {
		t.Fatalf("alerts = %v, want only the one of cluster staging", got)
	}
	if proxyCalls.Load() == 0 {
		t.Fatal("the read did not go through the service proxy")
	}
	paths := f.seen()
	if len(paths) != 2 || paths[0] != "/select/12/prometheus/api/v1/alerts" || paths[1] != "/select/12/prometheus/vmalert/api/v1/alerts" {
		t.Fatalf("paths at the fake = %v", paths)
	}
	// The primary cluster has the switch off and no source.
	if len(snap(t, p, "default")) != 0 || status(t, p, "default").Enabled {
		t.Fatal("the primary cluster must stay off")
	}
}

func TestSnapshotOfUnknownClusterIsEmpty(t *testing.T) {
	r := newRig(t, endpoints{}, nil)
	as, err := r.p.Snapshot(context.Background(), "nope")
	if err != nil || len(as) != 0 {
		t.Fatalf("= %v, %v", as, err)
	}
}

func TestSharedSnapshotsAndStatusAcrossReplicas(t *testing.T) {
	f := newFakeProm(t)
	f.set(firing("PodDown", "p1"))
	backend := store.NewMemoryBackend()
	var leader atomic.Bool
	leader.Store(true)
	eps := endpoints{"default": f.endpoint(t, ""), "prod": f.endpoint(t, "")}
	a := newRig(t, eps, func(o *Options) {
		o.Backend = backend
		o.IsLeader = func(string) bool { return leader.Load() }
	})
	b := newRig(t, eps, func(o *Options) {
		o.Backend = backend
		o.IsLeader = func(string) bool { return !leader.Load() }
	})

	ctx := t.Context()
	pollBoth := func() {
		t.Helper()
		a.p.Poll(ctx)
		b.p.Poll(ctx)
	}
	advance := func(d time.Duration) {
		a.advance(d)
		b.advance(d)
	}
	pollBoth()
	stored, _ := backend.Load(ctx)
	if stored.Version != "1" || len(stored.Data) != 2 || len(f.seen()) != 2 {
		t.Fatalf("want one batch and one poll per cluster, version=%s paths=%v", stored.Version, f.seen())
	}
	for id := range eps {
		if got := snap(t, b.p, id)["p1"]; got == nil || got.ResolvedAt(b.now) || got.Annotations["summary"] != "PodDown on p1" {
			t.Fatalf("%s: follower alert = %v", id, got)
		}
		if st := status(t, b.p, id); !st.LastSuccess.Equal(t0) || st.Reads != 1 || st.Alerts != 1 {
			t.Fatalf("%s: follower status = %+v", id, st)
		}
	}

	advance(DefaultInterval)
	pollBoth()
	if next, _ := backend.Load(ctx); next.Version != stored.Version {
		t.Fatal("the unchanged poll wrote to the store")
	}
	advance(DefaultInterval)
	pollBoth()
	if got := snap(t, b.p, "default")["p1"]; got == nil || !got.EndsAt.Equal(b.now.Add(3*DefaultInterval)) {
		t.Fatalf("the follower did not get the refreshed end: %v", got)
	}

	f.setStatus(500)
	advance(DefaultInterval)
	pollBoth()
	if st := status(t, b.p, "default"); st.LastError == "" || !st.LastErrorAt.Equal(b.now) || !st.LastSuccess.Equal(t0.Add(2*DefaultInterval)) {
		t.Fatalf("follower status after the leader's failed poll = %+v", st)
	}

	f.setStatus(200)
	f.set()
	advance(DefaultInterval)
	pollBoth() // First miss is stored with the snapshot.
	leader.Store(false)
	advance(DefaultInterval)
	pollBoth() // Second miss resolves the alert on the new leader.
	if got := snap(t, a.p, "default")["p1"]; got == nil || !got.EndsAt.Equal(a.now) {
		t.Fatalf("the former leader did not get the resolution: %v", got)
	}
	if st := status(t, a.p, "default"); st.Alerts != 0 || st.Resolved != 1 || st.Reads != 6 || st.Errors != 1 {
		t.Fatalf("former leader status = %+v", st)
	}
	advance(ResolvedKeep + time.Second)
	if got := snap(t, a.p, "default"); len(got) != 0 {
		t.Fatalf("the follower kept expired resolutions: %v", got)
	}

	a.setOn("default", false)
	b.setOn("default", false)
	pollBoth()
	stored, _ = backend.Load(ctx)
	if _, ok := stored.Data[pullKey("default")]; ok {
		t.Fatal("disabling pull did not remove the stored snapshot")
	}
}
