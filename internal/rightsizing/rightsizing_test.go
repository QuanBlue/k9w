package rightsizing

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestAdvise(t *testing.T) {
	none := Resources{Unset, Unset, Unset, Unset}
	day := func(cpu, memP95, memMax int64) Usage {
		return Usage{CPUP95: cpu, MemP95: memP95, MemMax: memMax, Hours: 24}
	}
	for name, c := range map[string]struct {
		cur                              Resources
		u                                Usage
		status                           string
		cpu, mem, cpuLim, memLim, cs, ms int64
		oom, throttle                    bool
	}{
		"minimums": {cur: Resources{10, Unset, 16 * mi, Unset}, u: day(1, mi, mi),
			status: StatusOK, cpu: 10, mem: 16 * mi, cpuLim: Unset, memLim: Unset},
		"cpu exact multiple": {cur: Resources{120, Unset, 120 * mi, Unset}, u: day(100, 100*mi, 100*mi),
			status: StatusOK, cpu: 120, mem: 120 * mi, cpuLim: Unset, memLim: Unset},
		"cpu rounds up to 5m": {cur: Resources{120, Unset, 120 * mi, Unset}, u: day(101, 100*mi, 100*mi),
			status: StatusOK, cpu: 125, mem: 120 * mi, cpuLim: Unset, memLim: Unset},
		"memory rounds up to Mi": {cur: Resources{20, Unset, 20 * mi, Unset}, u: day(10, 10*mi+1, 10*mi+1),
			status: StatusOK, cpu: 15, mem: 16 * mi, cpuLim: Unset, memLim: Unset},
		"peak wins over p95": {cur: Resources{500, Unset, 600 * mi, Unset}, u: day(400, 100*mi, 500*mi),
			status: StatusOK, cpu: 480, mem: 525 * mi, cpuLim: Unset, memLim: Unset},
		"over": {cur: Resources{1000, Unset, 1024 * mi, Unset}, u: day(100, 100*mi, 100*mi),
			status: StatusOver, cpu: 120, mem: 120 * mi, cpuLim: Unset, memLim: Unset, cs: 880, ms: 904 * mi},
		// Far above the suggestion but only 50m and 64Mi of waste: not worth a flag.
		"small waste is ok": {cur: Resources{60, Unset, 80 * mi, Unset}, u: day(1, mi, mi),
			status: StatusOK, cpu: 10, mem: 16 * mi, cpuLim: Unset, memLim: Unset},
		"one over the waste threshold": {cur: Resources{61, Unset, 81 * mi, Unset}, u: day(1, mi, mi),
			status: StatusOver, cpu: 10, mem: 16 * mi, cpuLim: Unset, memLim: Unset, cs: 51, ms: 65 * mi},
		"big waste below 1.5x is ok": {cur: Resources{1500, Unset, Unset, Unset}, u: day(1000, mi, mi),
			status: StatusUnder, cpu: 1200, mem: 16 * mi, cpuLim: Unset, memLim: Unset},
		"no requests is under": {cur: none, u: day(100, 100*mi, 100*mi),
			status: StatusUnder, cpu: 120, mem: 120 * mi, cpuLim: Unset, memLim: Unset},
		"request below p95": {cur: Resources{50, Unset, 120 * mi, Unset}, u: day(100, 100*mi, 100*mi),
			status: StatusUnder, cpu: 120, mem: 120 * mi, cpuLim: Unset, memLim: Unset},
		"oom risk raises the limit": {cur: Resources{115, Unset, 100 * mi, 100 * mi}, u: day(100, 80*mi, 95*mi),
			status: StatusUnder, cpu: 120, mem: 100 * mi, cpuLim: Unset, memLim: 150 * mi, oom: true},
		"high limit is kept": {cur: Resources{115, Unset, 120 * mi, 1024 * mi}, u: day(100, 100*mi, 100*mi),
			status: StatusOK, cpu: 120, mem: 120 * mi, cpuLim: Unset, memLim: 1024 * mi},
		"throttled": {cur: Resources{50, 80, 120 * mi, Unset}, u: day(100, 100*mi, 100*mi),
			status: StatusUnder, cpu: 120, mem: 120 * mi, cpuLim: 120, memLim: Unset, throttle: true},
		"cpu limit above p95 caps the request": {cur: Resources{105, 110, 120 * mi, Unset}, u: day(100, 100*mi, 100*mi),
			status: StatusOK, cpu: 110, mem: 120 * mi, cpuLim: 110, memLim: Unset},
		"limit without request is the request": {cur: Resources{Unset, 1000, Unset, 1024 * mi}, u: day(100, 100*mi, 100*mi),
			status: StatusOver, cpu: 120, mem: 120 * mi, cpuLim: 1000, memLim: 1024 * mi, cs: 880, ms: 904 * mi},
	} {
		a := Advise(c.cur, c.u)
		want := Advice{Status: c.status, Suggested: Resources{c.cpu, c.cpuLim, c.mem, c.memLim}, CPUSave: c.cs, MemSave: c.ms, OOMRisk: c.oom, Throttle: c.throttle}
		if a != want {
			t.Errorf("%s: %+v, want %+v", name, a, want)
		}
	}
	if a := Advise(none, Usage{CPUP95: 100, Hours: 23.9}); a.Status != StatusCollecting || a.Suggested != none || a.CPUSave != 0 {
		t.Errorf("below %dh: %+v", MinHours, a)
	}
}

func TestPercentileAndBuckets(t *testing.T) {
	if percentile(nil, 0.95) != 0 || percentile([]int64{7}, 0.95) != 7 {
		t.Error("empty or single")
	}
	v := make([]int64, 100)
	for i := range v {
		v[i] = int64(100 - i)
	}
	if p := percentile(v, 0.95); p != 95 {
		t.Errorf("p95 of 1..100 = %d", p)
	}
	a := &acc{cpu: []int64{3, 1, 2}, mem: []int64{30, 10, 20}}
	if b := a.bucket(5); b != (Bucket{Hour: 5, N: 3, CPUP95: 3, CPUMax: 3, MemP95: 30, MemMax: 30}) {
		t.Errorf("bucket %+v", b)
	}
	// The view with more samples wins; peaks of both are kept.
	list := addBucket(nil, Bucket{Hour: 2, N: 30, CPUP95: 5, CPUMax: 9, MemP95: 5, MemMax: 9})
	list = addBucket(list, Bucket{Hour: 1, N: 1})
	list = addBucket(list, Bucket{Hour: 2, N: 10, CPUP95: 50, CPUMax: 90, MemP95: 50, MemMax: 90})
	if len(list) != 2 || list[0].Hour != 1 || list[1] != (Bucket{Hour: 2, N: 30, CPUP95: 5, CPUMax: 90, MemP95: 5, MemMax: 90}) {
		t.Errorf("merged %+v", list)
	}

	// 19 quiet hours and one busy one: the p95 is weighted by samples.
	var hours []Bucket
	for h := range 20 {
		b := Bucket{Hour: int64(h), N: 60, CPUP95: 10, MemP95: 10, MemMax: 10}
		if h >= 18 {
			b.CPUP95, b.MemP95, b.MemMax = 100, 100, 200
		}
		hours = append(hours, b)
	}
	u := summarize(hours, 0, time.Minute)
	if u != (Usage{CPUP95: 100, MemP95: 100, MemMax: 200, Hours: 20}) {
		t.Errorf("summary %+v", u)
	}
	// Older hours are left out; a partial hour counts what it has.
	hours[19].N = 30
	if u := summarize(hours, 18, time.Minute); u.Hours != 1.5 {
		t.Errorf("window %+v", u)
	}
	if u := summarize(nil, 0, time.Minute); u != (Usage{}) {
		t.Errorf("nothing %+v", u)
	}
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

var web = Key{"shop", "Deployment", "web", "app"}

func TestSamplerNeedsADayAndSharesOneStore(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	c := &clock{time.Unix(1_000_000*3600, 0)}
	calls := 0
	sample := func(context.Context) ([]PodSample, error) {
		calls++
		// Two pods: the busiest one counts.
		return []PodSample{{web, 100, 100 * mi}, {web, 40, 200 * mi}}, nil
	}
	opt := Options{Backend: b, Limit: MaxStored, Sample: sample, Now: c.now}
	one, two := New(opt), New(opt)
	run := func(d time.Duration) {
		for end := c.t.Add(d); c.t.Before(end); c.t = c.t.Add(time.Minute) {
			for _, e := range []*Engine{one, two} {
				if err := e.Tick(ctx); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	// One sample per interval, however often Tick is called.
	if err := one.Tick(ctx); err != nil || one.Tick(ctx) != nil || calls != 1 {
		t.Fatalf("%d calls, %v", calls, err)
	}
	get := func(e *Engine) Usage {
		u, err := e.Usage(ctx, Week)
		if err != nil || u.Source != SourceSamples {
			t.Fatal(u.Source, err)
		}
		got, _ := u.Get(web)
		return got
	}
	run(23 * time.Hour)
	if u := get(one); u.Hours >= MinHours || u.Hours < 22.9 {
		t.Fatalf("after 23h: %+v (two replicas must not count twice)", u)
	}
	if a := Advise(Resources{Unset, Unset, Unset, Unset}, get(one)); a.Status != StatusCollecting {
		t.Fatalf("%+v", a)
	}
	run(90 * time.Minute)
	one.Close()
	two.Close()
	fresh := New(opt)
	u := get(fresh)
	if u.Hours < 24 || u.Hours > 25 || u.CPUP95 != 100 || u.MemMax != 200*mi || u.MemP95 != 200*mi {
		t.Fatalf("stored: %+v", u)
	}
	// Past the retention everything is gone.
	c.t = c.t.Add(31 * 24 * time.Hour)
	if u := get(New(opt)); u.Hours != 0 {
		t.Fatalf("old data: %+v", u)
	}
}

type failBackend struct{ store.Backend }

func (failBackend) Save(context.Context, store.Snapshot, map[string][]byte) error {
	return errors.New("no")
}

func TestFlushKeepsWhatCannotBeWritten(t *testing.T) {
	c := &clock{time.Unix(1_000_000*3600, 0)}
	e := New(Options{Backend: failBackend{store.NewMemoryBackend()}, Now: c.now,
		Sample: func(context.Context) ([]PodSample, error) { return []PodSample{{web, 1, 1}}, nil }})
	if err := e.Tick(context.Background()); err != nil {
		t.Fatal(err)
	}
	c.t = c.t.Add(2 * time.Hour)
	if err := e.Flush(context.Background()); err == nil {
		t.Fatal("want an error")
	}
	u, err := e.Usage(context.Background(), Week)
	if got, ok := u.Get(web); err != nil || !ok || got.CPUP95 != 1 {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestSizeBound(t *testing.T) {
	d := data{}
	r := rand.New(rand.NewPCG(1, 2))
	for s := range 200 {
		var list []Bucket
		for h := range 168 {
			list = append(list, Bucket{Hour: int64(h), N: 60, CPUP95: r.Int64N(5000), CPUMax: r.Int64N(5000), MemP95: r.Int64N(1 << 32), MemMax: r.Int64N(1 << 32)})
		}
		d[fmt.Sprintf("ns/Deployment/w%d/c", s)] = list
	}
	raw, err := encode(d, 100<<10)
	if err != nil || len(raw) > 100<<10 {
		t.Fatal(len(raw), err)
	}
	got, err := decode(raw)
	if err != nil || len(got) == 0 {
		t.Fatal(err)
	}
	for _, list := range got {
		if last := list[len(list)-1].Hour; last != 167 {
			t.Fatalf("the newest hour was dropped: %d", last)
		}
		if len(list) < MinHours {
			t.Fatalf("%d hours kept: no container could ever have a day", len(list))
		}
		break
	}
	if _, err := decode([]byte(`{"version":9}`)); !errors.Is(err, errNewer) {
		t.Fatal(err)
	}
	// A peak is rounded up to KiB, never down.
	raw, _ = encode(data{"k": {{Hour: 1, N: 1, MemMax: 1025}}}, 0)
	if got, _ := decode(raw); got["k"][0].MemMax != 2048 {
		t.Fatalf("%+v", got)
	}
}

func TestPrometheus(t *testing.T) {
	pq := queries(7 * 24 * time.Hour)
	for _, expr := range []string{pq.cpuP95, pq.memP95, pq.memMax, pq.points} {
		for _, want := range []string{"[168h:", "max by (namespace, workload, container)", `label_replace(`, `container!="POD"`} {
			if !strings.Contains(expr, want) {
				t.Errorf("%q lacks %q", expr, want)
			}
		}
	}
	if !strings.HasPrefix(pq.cpuP95, "quantile_over_time(0.95, (") || !strings.Contains(pq.cpuP95, "rate(container_cpu_usage_seconds_total{") {
		t.Error(pq.cpuP95)
	}
	if !strings.Contains(pq.memP95, "container_memory_working_set_bytes{") || !strings.HasPrefix(pq.memMax, "max_over_time(") {
		t.Error(pq.memP95, pq.memMax)
	}
	// The pod names of the three controllers, in the order the rules apply.
	for pod, want := range map[string]string{
		"web-7d9f8c6b5-x2x4z": "web", "my-agent-x2x4z": "my-agent", "db-0": "db", "db-12": "db",
		"node-exporter-bq7rk": "node-exporter",
	} {
		got := ""
		for _, re := range []string{reDaemonPod, reSetPod, reDeployPod} {
			if m := regexp.MustCompile("^(?:" + re + ")$").FindStringSubmatch(pod); m != nil {
				got = m[1]
			}
		}
		if got != want {
			t.Errorf("%s: workload %q, want %q", pod, got, want)
		}
	}

	asked := 0
	fail := false
	c := &clock{time.Unix(1_000_000*3600, 0)}
	q := func(_ context.Context, expr string) ([]Sample, error) {
		asked++
		if fail {
			return nil, errors.New("boom")
		}
		v := map[string]float64{pq.points: 288 * 2, pq.cpuP95: 0.2501, pq.memP95: 100 * mi, pq.memMax: 150 * mi}[expr]
		l := map[string]string{"namespace": "shop", "workload": "web", "container": "app"}
		return []Sample{{Labels: l, Value: v}, {Labels: map[string]string{"namespace": "shop"}, Value: 1}}, nil
	}
	sampled := false
	e := New(Options{Now: c.now, Prometheus: func() Query { return q },
		Sample: func(context.Context) ([]PodSample, error) { sampled = true; return nil, nil }})
	for range 2 {
		u, err := e.Usage(context.Background(), Week)
		got, ok := u.Get(web)
		if err != nil || !ok || u.Source != SourcePrometheus || got != (Usage{CPUP95: 251, MemP95: 100 * mi, MemMax: 150 * mi, Hours: 48}) {
			t.Fatalf("%+v %v %v", got, ok, err)
		}
	}
	if asked != 4 {
		t.Fatalf("%d queries: the answer is cached", asked)
	}
	if err := e.Tick(context.Background()); err != nil || sampled {
		t.Fatal("sampled with a Prometheus configured")
	}
	fail = true
	c.t = c.t.Add(time.Hour)
	if _, err := e.Usage(context.Background(), Week); err == nil {
		t.Fatal("want the error")
	}
}

func TestRows(t *testing.T) {
	var obj kube.Object
	dec := json.NewDecoder(strings.NewReader(`{"metadata":{"namespace":"shop","name":"web"},"spec":{"replicas":3,"template":{"spec":{
		"containers":[{"name":"app","resources":{"requests":{"cpu":"1","memory":"1Gi"},"limits":{"memory":"2Gi"}}}],
		"initContainers":[{"name":"setup"},{"name":"proxy","restartPolicy":"Always"}]}}},"status":{"desiredNumberScheduled":5}}`))
	dec.UseNumber()
	if err := dec.Decode(&obj); err != nil {
		t.Fatal(err)
	}
	u := Usages{get: func(k Key) (Usage, bool) {
		if k != web {
			return Usage{Hours: 5}, true
		}
		return Usage{CPUP95: 100, MemP95: 100 * mi, MemMax: 100 * mi, Hours: 30}, true
	}}
	rows := Rows("Deployment", obj, u)
	if len(rows) != 2 || rows[0].Replicas != 3 || rows[0].Current != (Resources{1000, Unset, 1024 * mi, 2048 * mi}) || rows[0].Status != StatusOver {
		t.Fatalf("%+v", rows)
	}
	if rows[1].Container != "proxy" || !rows[1].Init || rows[1].Status != StatusCollecting {
		t.Fatalf("%+v", rows[1])
	}
	text := Describe(SourceSamples, rows)
	for _, want := range []string{"cpu p95 100m", "Suggested request cpu 120m mem 120Mi", "Saving over all replicas: cpu 2640m", "Collecting data (5h of 24h)"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q lacks %q", text, want)
		}
	}
	if r := Rows("DaemonSet", obj, u); r[0].Replicas != 5 {
		t.Errorf("daemonset replicas %d", r[0].Replicas)
	}
}

// Pause is what the switch of the admin console does: the sampler stops, the
// hours it holds are written, its memory is freed, and Start resumes it.
func TestPauseStopsAndFreesTheEngine(t *testing.T) {
	var n atomic.Int32
	b := store.NewMemoryBackend()
	e := New(Options{Backend: b, Interval: time.Hour, Sample: func(context.Context) ([]PodSample, error) {
		n.Add(1)
		return []PodSample{{web, 1, 1}}, nil
	}})
	e.Start()
	deadline := time.Now().Add(5 * time.Second)
	for n.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n.Load() == 0 || e.stop == nil {
		t.Fatalf("not sampling: %d", n.Load())
	}
	e.Pause()
	if e.stop != nil || len(e.open) != 0 || len(e.stored) != 0 || e.prom != nil {
		t.Fatalf("not freed: stop=%v open=%d", e.stop != nil, len(e.open))
	}
	// What was pending is stored, so that switching on again goes on from it.
	if snap, err := b.Load(context.Background()); err != nil || len(snap.Data) == 0 {
		t.Fatalf("nothing stored: %v %v", snap, err)
	}
	before := n.Load()
	e.Start()
	deadline = time.Now().Add(5 * time.Second)
	for n.Load() == before && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if n.Load() == before {
		t.Fatal("did not start again")
	}
	e.Pause()
	e.Pause() // twice is fine
}
