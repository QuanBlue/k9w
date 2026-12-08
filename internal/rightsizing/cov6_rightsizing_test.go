package rightsizing

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"testing"
	"time"
)

type cov6Clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *cov6Clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *cov6Clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

func TestCov6EngineSourceAndPause(t *testing.T) {
	var nilEngine *Engine
	nilEngine.Pause() // must not panic

	e := New(Options{})
	if q, sc := e.source(); q != nil || sc != "" {
		t.Fatalf("no source expected: %v %q", q != nil, sc)
	}
	called := 0
	q := func(context.Context, string) ([]Sample, error) { called++; return nil, nil }
	e.SetSource(func() (Query, string) { return q, "scope-1" })
	got, sc := e.source()
	if got == nil || sc != "scope-1" {
		t.Fatalf("%v %q", got != nil, sc)
	}
	if e.query() == nil {
		t.Error("query() lost the source")
	}
	// Pause frees the answers kept in memory.
	if _, err := e.UsageFrom(context.Background(), "s", q, "7d"); err != nil {
		t.Fatal(err)
	}
	e.Pause()
	e.promMu.Lock()
	n := len(e.prom)
	e.promMu.Unlock()
	if n != 0 {
		t.Errorf("%d answers kept after Pause", n)
	}
}

func TestCov6PromCacheIsBounded(t *testing.T) {
	e := New(Options{})
	q := func(context.Context, string) ([]Sample, error) { return nil, nil }
	for i := range 70 {
		if _, err := e.UsageFrom(context.Background(), fmt.Sprintf("scope-%d", i), q, "7d"); err != nil {
			t.Fatal(err)
		}
	}
	e.promMu.Lock()
	n := len(e.prom)
	e.promMu.Unlock()
	if n > 65 {
		t.Errorf("%d answers cached", n)
	}
}

func TestCov6ParseNodeAndHost(t *testing.T) {
	n := ParseNode(obj(t, `{"metadata":{"name":"n1","labels":{"kubernetes.io/role":"worker","node-role.kubernetes.io/":"x"}}}`))
	if len(n.Roles) != 1 || n.Roles[0] != "worker" {
		t.Errorf("roles %v", n.Roles)
	}
	// The role of the legacy label is not listed twice.
	n = ParseNode(obj(t, `{"metadata":{"name":"n1","labels":{"kubernetes.io/role":"worker","node-role.kubernetes.io/worker":""}}}`))
	if len(n.Roles) != 1 {
		t.Errorf("roles %v", n.Roles)
	}
	// No role at all: an empty list, not null.
	n = ParseNode(obj(t, `{"metadata":{"name":"n2"}}`))
	if n.Roles == nil || len(n.Roles) != 0 {
		t.Errorf("roles %#v", n.Roles)
	}
	for in, want := range map[string]string{"10.0.0.5:9100": "10.0.0.5", "[::1]:9100": "::1", "[::1]": "::1", "node1": "node1"} {
		if got := hostOf(in); got != want {
			t.Errorf("hostOf(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestCov6BuildNodesBounds(t *testing.T) {
	infos := make([]NodeInfo, MaxNodes+3)
	for i := range infos {
		infos[i] = NodeInfo{Name: fmt.Sprintf("n%05d", i)}
	}
	sec, _ := BuildNodes(context.Background(), &Collector{}, "x", nil, infos, nil, true, 24*time.Hour)
	if !sec.Truncated || len(sec.Rows) != MaxNodes {
		t.Errorf("truncated=%v rows=%d", sec.Truncated, len(sec.Rows))
	}
	// Values that cannot be a use are skipped.
	one := []NodeInfo{{Name: "w1"}}
	f := &fake{fn: func(string) ([]Sample, error) {
		return []Sample{nodeSample("instance", "w1:9100", math.NaN()), nodeSample("instance", "w1:9100", -1)}, nil
	}}
	sec, _ = BuildNodes(context.Background(), &Collector{}, "y", f.query, one, nil, true, 24*time.Hour)
	if sec.UsageAvailable || sec.Rows[0].Usage != nil {
		t.Errorf("%+v", sec)
	}
}

func TestCov6PVCBoundsAndMeasures(t *testing.T) {
	infos := make([]PVCInfo, MaxPVCs+2)
	for i := range infos {
		infos[i] = PVCInfo{Namespace: "ns", Name: fmt.Sprintf("p%05d", i), SpecBytes: GiB}
	}
	sec, _ := BuildPVCs(context.Background(), &Collector{}, "x", nil, infos, 24*time.Hour, DefaultParams())
	if !sec.Truncated || len(sec.Rows) != MaxPVCs {
		t.Errorf("truncated=%v rows=%d", sec.Truncated, len(sec.Rows))
	}
	// Samples without a namespace or a name, or with a value that is no size, are skipped.
	m := keyedSamples([]Sample{
		pvcSample("", "x", 1), pvcSample("a", "", 1), pvcSample("a", "b", math.NaN()), pvcSample("a", "c", 5),
		pvcSample("a", "d", -3),
	}, func(x Sample) bool { return x.Value == -3 })
	if len(m) != 2 || m[pvcKey{"a", "c"}] != 5 || m[pvcKey{"a", "d"}] != -3 {
		t.Errorf("%v", m)
	}
	s := PVCSection{ByNamespace: []PVCTotal{{Key: "shop", BeforeBytes: 10, AfterBytes: 4}, {Key: "ops", BeforeBytes: 1}}}
	got := s.PVCMeasures()
	if len(got) != 2 || got["shop"].PVCBefore != 10 || got["shop"].PVCAfter != 4 || got["ops"].PVCBefore != 1 {
		t.Errorf("%+v", got)
	}
	if len(PVCSection{}.PVCMeasures()) != 0 {
		t.Error("measures out of nothing")
	}
}

func TestCov6CollectorWaiting(t *testing.T) {
	clock := &cov6Clock{t: time.Unix(5000, 0)}
	c := &Collector{Now: clock.now}

	// A caller whose context has ended does not start anything.
	done, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Do(done, "a", func(context.Context, string) ([]Sample, error) { return nil, nil }, "x"); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}

	// A failed answer is reused briefly, then asked again.
	calls := 0
	failing := func(context.Context, string) ([]Sample, error) { calls++; return nil, errors.New("down") }
	for range 2 {
		if _, err := c.Do(context.Background(), "a", failing, "f"); err == nil {
			t.Fatal("no error")
		}
	}
	if calls != 1 {
		t.Errorf("%d calls inside the failure window", calls)
	}
	clock.add(reportFailed + time.Second)
	_, _ = c.Do(context.Background(), "a", failing, "f")
	if calls != 2 {
		t.Errorf("%d calls after the failure window", calls)
	}

	// A query still running: another caller waits for it and can give up; so can the first.
	started, release := make(chan struct{}), make(chan struct{})
	slow := func(context.Context, string) ([]Sample, error) {
		close(started)
		<-release
		return []Sample{{Value: 1}}, nil
	}
	first, cancelFirst := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() {
		_, err := c.Do(first, "a", slow, "slow")
		firstErr <- err
	}()
	<-started
	waiter, cancelWaiter := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancelWaiter()
	if _, err := c.Do(waiter, "a", slow, "slow"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiter: %v", err)
	}
	cancelFirst()
	if err := <-firstErr; !errors.Is(err, context.Canceled) {
		t.Errorf("first: %v", err)
	}

	// A full cache drops the answers that are old and finished, and keeps the one running.
	ok := func(context.Context, string) ([]Sample, error) { return nil, nil }
	for i := range maxCached - 2 {
		if _, err := c.Do(context.Background(), "a", ok, fmt.Sprintf("q%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	clock.add(reportFresh + time.Minute)
	if _, err := c.Do(context.Background(), "a", ok, "new"); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	n := len(c.cache)
	_, running := c.cache["a|slow"]
	c.mu.Unlock()
	if n >= maxCached-2 || !running {
		t.Errorf("%d cached, running kept: %v", n, running)
	}
	close(release)
}

func TestCov6SeriesAndSettings(t *testing.T) {
	// A total that is larger than the samples held ends on the largest bucket.
	in := []Bucket{{N: 1, CPUMax: 5}, {N: 1, CPUMax: 9}}
	if got := weightedP95(in, 100, func(b Bucket) int64 { return b.CPUMax }); got != 9 {
		t.Errorf("%d", got)
	}

	h := 15
	p := Settings{HeadroomPercent: &h, HorizonDays: 30, PVCStepGiB: 2, PVCStepLargeGiB: 20, TargetUtilPercent: 60}.Params()
	if p.Headroom != 0.15 || p.HorizonDays != 30 || p.PVCStep != 2*GiB || p.PVCStepLarge != 20*GiB || p.Target != 0.6 {
		t.Errorf("%+v", p)
	}
	if (Settings{}).Params() != DefaultParams() {
		t.Error("empty settings change the defaults")
	}

	if _, err := ParseInt("days", "abc", 1, 1, 10); err == nil {
		t.Error("abc")
	}
	if _, err := ParseInt("days", "11", 1, 1, 10); err == nil {
		t.Error("11")
	}
	if v, err := ParseInt("days", " 7 ", 1, 1, 10); err != nil || v != 7 {
		t.Errorf("%d %v", v, err)
	}
	if v, err := ParseInt("days", "", 3, 1, 10); err != nil || v != 3 {
		t.Errorf("%d %v", v, err)
	}

	// With no step at all, a size rounds to whole GiB.
	if got := (Params{}).RoundUpPVC(1.5 * float64(GiB)); got != 2*GiB {
		t.Errorf("%d", got)
	}
}

func TestCov6ProjectionValidate(t *testing.T) {
	ok := ProjectionInput{CurrentUsers: 10, Targets: []Target{{Label: "x2", Users: 20}}}
	if err := ok.Validate(); err != nil {
		t.Fatal(err)
	}
	many := func(n int) []NSUsers {
		out := make([]NSUsers, n)
		for i := range out {
			out[i] = NSUsers{Namespace: fmt.Sprintf("ns%d", i), Current: 1}
		}
		return out
	}
	manyTargets := make([]Target, MaxTargets+1)
	for i := range manyTargets {
		manyTargets[i] = Target{Label: fmt.Sprintf("t%d", i), Users: 1}
	}
	for name, mut := range map[string]struct {
		f    func(in *ProjectionInput)
		want string
	}{
		"too many namespaces": {func(in *ProjectionInput) { in.PerNamespace = many(MaxNSProjection + 1) }, "at most"},
		"too many targets": {func(in *ProjectionInput) {
			in.PerNamespace = []NSUsers{{Namespace: "a", Current: 1, Targets: manyTargets}}
		}, "at most"},
		"bad target": {func(in *ProjectionInput) {
			in.PerNamespace = []NSUsers{{Namespace: "a", Current: 1, Targets: []Target{{Label: ""}}}}
		}, "label"},
		"bad current": {func(in *ProjectionInput) { in.PerNamespace = []NSUsers{{Namespace: "a", Current: 0}} }, "current"},
		"duplicate": {func(in *ProjectionInput) {
			in.PerNamespace = []NSUsers{{Namespace: "a", Current: 1}, {Namespace: "a", Current: 1}}
		}, "twice"},
		"bad vm": {func(in *ProjectionInput) { in.VM = VMSpec{VCPU: -1} }, "vcpu"},
	} {
		in := ok
		mut.f(&in)
		err := in.Validate()
		if err == nil || !strings.Contains(err.Error(), mut.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}
