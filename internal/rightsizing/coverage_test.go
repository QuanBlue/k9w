package rightsizing

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// scriptedBackend answers Load and Save as the test says; it counts the calls.
type scriptedBackend struct {
	mu          sync.Mutex
	data        map[string][]byte // nil: Load gives a snapshot without data
	loadErr     error
	saveErr     error
	loads, save int
	onSave      func() // runs before Save answers
}

func (b *scriptedBackend) Load(context.Context) (store.Snapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.loads++
	if b.loadErr != nil {
		return store.Snapshot{}, b.loadErr
	}
	var d map[string][]byte
	if b.data != nil {
		d = map[string][]byte{}
		for k, v := range b.data {
			d[k] = v
		}
	}
	return store.Snapshot{Data: d}, nil
}

func (b *scriptedBackend) Save(_ context.Context, _ store.Snapshot, data map[string][]byte) error {
	b.mu.Lock()
	b.save++
	f := b.onSave
	b.mu.Unlock()
	if f != nil {
		f()
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.saveErr != nil {
		return b.saveErr
	}
	b.data = data
	return nil
}

func gz(t *testing.T, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	if _, err := zw.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestDecodeRefusesDamagedData(t *testing.T) {
	good := gz(t, []byte(`{"version":1,"series":{"k":[[1,2,3,4,5,6]]}}`))
	if d, err := decode(good); err != nil || len(d["k"]) != 1 || d["k"][0].MemMax != 6<<10 {
		t.Fatalf("gzip: %+v %v", d, err)
	}
	// A stream of zeros longer than maxDecoded, compressed to little.
	bomb := gz(t, make([]byte, maxDecoded+1))
	for name, raw := range map[string][]byte{
		"gzip header cut":  {0x1f, 0x8b, 0x08},
		"gzip body broken": append(append([]byte{}, good[:12]...), bytes.Repeat([]byte{0xff}, 20)...),
		"expands too far":  bomb,
		"not JSON":         []byte(`{"version":`),
		"no version":       []byte(`{"series":{}}`),
	} {
		if _, err := decode(raw); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	if _, err := decode(bomb); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("bomb: %v", err)
	}
	if _, err := decode([]byte(`{"version":0}`)); err == nil || !strings.Contains(err.Error(), "unknown version") {
		t.Errorf("version 0: %v", err)
	}
}

func TestEncodeDropsContainersWhenHoursAreFew(t *testing.T) {
	// Fewer hours than MinHours: whole containers go, the ones with the
	// least data first, then the names in order.
	d := data{}
	for i := range 8 {
		var list []Bucket
		for h := range 1 + i%3 {
			list = append(list, Bucket{Hour: int64(h), N: 60, CPUP95: int64(i)})
		}
		d[fmt.Sprintf("ns/Deployment/w%d/c", i)] = list
	}
	if !shrink(d) || len(d) != 6 {
		t.Fatalf("one shrink: %d containers left", len(d))
	}
	for _, gone := range []string{"ns/Deployment/w0/c", "ns/Deployment/w3/c"} {
		if _, ok := d[gone]; ok {
			t.Errorf("%s kept: it has the least data", gone)
		}
	}
	dropSeries(d, 100)
	if len(d) != 0 || shrink(d) {
		t.Fatalf("empty: %d left", len(d))
	}
	// Nothing fits in 10 bytes, not even an empty document.
	if _, err := encode(data{"k": {{Hour: 1, N: 1}}}, 10); err == nil || !strings.Contains(err.Error(), "does not fit") {
		t.Fatalf("tiny limit: %v", err)
	}
}

func TestPruneDropsEmptyContainers(t *testing.T) {
	d := data{"old": {{Hour: 1}, {Hour: 2}}, "new": {{Hour: 2}, {Hour: 5}}}
	prune(d, 3)
	if _, ok := d["old"]; ok || len(d["new"]) != 1 || d["new"][0].Hour != 5 {
		t.Fatalf("%+v", d)
	}
}

func TestSaveErrors(t *testing.T) {
	ctx := t.Context()
	add := data{"k": {{Hour: 10, N: 1, CPUP95: 5}}}

	if _, err := load(ctx, &scriptedBackend{loadErr: errors.New("down")}); err == nil {
		t.Error("load: no error")
	}
	if _, err := save(ctx, &scriptedBackend{loadErr: errors.New("down")}, add, 0, 0, 0); err == nil {
		t.Error("save: load error lost")
	}
	newer := &scriptedBackend{data: map[string][]byte{dataKey: []byte(`{"version":2}`)}}
	if _, err := save(ctx, newer, add, 0, 0, 0); !errors.Is(err, errNewer) || newer.save != 0 {
		t.Errorf("newer: %v, %d saves", err, newer.save)
	}
	// Unreadable data is replaced by the new samples.
	broken := &scriptedBackend{data: map[string][]byte{dataKey: []byte("{"), "other": []byte("kept")}}
	if d, err := save(ctx, broken, add, 0, 0, 0); err != nil || len(d) != 1 || string(broken.data["other"]) != "kept" {
		t.Errorf("broken: %+v %v", d, err)
	}
	if got, err := decode(broken.data[dataKey]); err != nil || got["k"][0].CPUP95 != 5 {
		t.Errorf("stored: %+v %v", got, err)
	}
	// A store without data yet.
	empty := &scriptedBackend{}
	if _, err := save(ctx, empty, add, 0, 0, 0); err != nil || empty.data[dataKey] == nil {
		t.Errorf("nil data: %v %v", err, empty.data)
	}
	if _, err := save(ctx, &scriptedBackend{}, add, 0, 0, 10); err == nil {
		t.Error("encode error lost")
	}
	if _, err := save(ctx, &scriptedBackend{saveErr: errors.New("full")}, add, 0, 0, 0); err == nil || err.Error() != "full" {
		t.Errorf("save error: %v", err)
	}
	// Conflicts are tried again, a bounded number of times.
	busy := &scriptedBackend{saveErr: store.ErrConflict}
	if _, err := save(ctx, busy, add, 0, 0, 0); !errors.Is(err, store.ErrConflict) || busy.save != store.CASAttempts {
		t.Errorf("conflicts: %v after %d saves", err, busy.save)
	}
	// A caller that goes away during the back-off.
	cctx, cancel := context.WithCancel(ctx)
	gone := &scriptedBackend{saveErr: store.ErrConflict, onSave: cancel}
	if _, err := save(cctx, gone, add, 0, 0, 0); !errors.Is(err, context.Canceled) || gone.save != 1 {
		t.Errorf("cancelled: %v after %d saves", err, gone.save)
	}
}

func TestSaveKeepsAtMostMaxSeries(t *testing.T) {
	add := data{}
	for i := range maxSeries + 3 {
		add[fmt.Sprintf("ns/Deployment/w%05d/c", i)] = []Bucket{{Hour: 1, N: 1}}
	}
	d, err := save(t.Context(), store.NewMemoryBackend(), add, 0, 0, 0)
	if err != nil || len(d) != maxSeries {
		t.Fatalf("%d series, %v", len(d), err)
	}
	if _, ok := d["ns/Deployment/w00000/c"]; ok {
		t.Fatal("the first names go first when all have as much data")
	}
}

func TestEngineDefaultsAndUsageWithoutData(t *testing.T) {
	e := New(Options{})
	if e.o.Now == nil || e.o.Interval != time.Minute || e.o.Retention != MaxOwnDays*24*time.Hour || e.o.Logger == nil {
		t.Fatalf("defaults: %+v", e.o)
	}
	if time.Since(e.o.Now()) > time.Minute {
		t.Fatal("the default clock is not the time")
	}
	if u, ok := (Usages{}).Get(web); ok || u != (Usage{}) {
		t.Fatalf("zero Usages: %+v %v", u, ok)
	}
	// Nothing pending: nothing is written.
	b := &scriptedBackend{}
	e = New(Options{Backend: b})
	if err := e.Flush(t.Context()); err != nil || b.loads != 0 {
		t.Fatalf("empty flush: %v, %d loads", err, b.loads)
	}
	var nilEngine *Engine
	nilEngine.Start()
	nilEngine.Close()
}

func TestSetPrometheus(t *testing.T) {
	asked := 0
	q := func(context.Context, string) ([]Sample, error) { asked++; return nil, nil }
	e := New(Options{Sample: func(context.Context) ([]PodSample, error) { t.Fatal("sampled"); return nil, nil }})
	e.SetPrometheus(func() Query { return q })
	u, err := e.Usage(t.Context(), Week)
	if err != nil || u.Source != SourcePrometheus || asked == 0 {
		t.Fatalf("%+v %v %d", u, err, asked)
	}
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func TestPrometheusErrorIsCachedBriefly(t *testing.T) {
	c := &clock{time.Unix(1_000_000*3600, 0)}
	asked := 0
	e := New(Options{Now: c.now, Prometheus: func() Query {
		return func(context.Context, string) ([]Sample, error) { asked++; return nil, errors.New("boom") }
	}})
	if _, err := e.Usage(t.Context(), Week); err == nil {
		t.Fatal("no error")
	}
	first := asked
	c.t = c.t.Add(promFailed - time.Second)
	if _, err := e.Usage(t.Context(), Week); err == nil || asked != first {
		t.Fatalf("within %v: %v, %d queries", promFailed, err, asked)
	}
	c.t = c.t.Add(2 * time.Second)
	if _, err := e.Usage(t.Context(), Week); err == nil || asked == first {
		t.Fatalf("after %v: %v, %d queries", promFailed, err, asked)
	}
}

func TestTickErrorsAndSeriesLimit(t *testing.T) {
	c := &clock{time.Unix(1_000_000*3600, 0)}
	e := New(Options{Now: c.now, Sample: func(context.Context) ([]PodSample, error) { return nil, errors.New("no metrics") }})
	if err := e.Tick(t.Context()); err == nil || err.Error() != "no metrics" {
		t.Fatalf("sample error: %v", err)
	}

	var many []PodSample
	for i := range maxSeries + 2 {
		many = append(many, PodSample{Key: Key{"ns", "Deployment", fmt.Sprintf("w%d", i), "c"}, CPU: 1, Mem: 1})
	}
	e = New(Options{Now: c.now, Sample: func(context.Context) ([]PodSample, error) { return many, nil }})
	if err := e.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	e.mu.Lock()
	n := 0
	for _, h := range e.open {
		n += len(h)
	}
	e.mu.Unlock()
	if n != maxSeries {
		t.Fatalf("%d series in memory", n)
	}
}

func TestUsageWhenTheStoreIsDown(t *testing.T) {
	var logs bytes.Buffer
	e := New(Options{Backend: &scriptedBackend{loadErr: errors.New("secret gone")}, Logger: slog.New(slog.NewTextHandler(&logs, nil))})
	u, err := e.Usage(t.Context(), Week)
	if err == nil || u.Source != SourceSamples || strings.Contains(err.Error(), "secret gone") || !strings.Contains(logs.String(), "secret gone") {
		t.Fatalf("%+v %v %q", u, err, logs.String())
	}
}

// syncLog is a logger output the sampling goroutine and the test share.
type syncLog struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *syncLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *syncLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func TestStartSamplesUntilClose(t *testing.T) {
	logs := &syncLog{}
	calls := make(chan struct{}, 16)
	var n atomic.Int32
	var mu sync.Mutex
	now := time.Unix(1_000_000*3600, 0)
	e := New(Options{
		Backend:  failBackend{store.NewMemoryBackend()},
		Interval: time.Millisecond,
		Logger:   slog.New(slog.NewTextHandler(logs, nil)),
		// Each Tick sees the next interval, so each samples.
		Now: func() time.Time {
			mu.Lock()
			defer mu.Unlock()
			now = now.Add(time.Millisecond)
			return now
		},
		Sample: func(context.Context) ([]PodSample, error) {
			defer func() { calls <- struct{}{} }()
			if n.Add(1) == 1 {
				return nil, errors.New("metrics-server is away")
			}
			return []PodSample{{web, 1, 1}}, nil
		},
	})
	e.Start()
	e.Start() // a second Start does nothing
	<-calls
	<-calls // the ticker fired: the loop went round
	e.Close()
	e.Close() // and a second Close only flushes
	if out := logs.String(); !strings.Contains(out, "cannot sample the usage") || !strings.Contains(out, "metrics-server is away") || !strings.Contains(out, "cannot write the samples") {
		t.Fatalf("logs: %s", out)
	}
	if e.stop != nil {
		t.Fatal("still running")
	}
	// Without a sampler there is nothing to start.
	idle := New(Options{})
	idle.Start()
	if idle.stop != nil {
		t.Fatal("started without a sampler")
	}
}

func TestKindOf(t *testing.T) {
	for _, k := range Kinds {
		if got, ok := KindOf(k.GVR); !ok || got != k {
			t.Errorf("%s: %+v %v", k.Name, got, ok)
		}
	}
	if _, ok := KindOf(kube.GVR{Group: "batch", Version: "v1", Resource: "jobs"}); ok {
		t.Error("a Job gets suggestions")
	}
}

func TestNumbersAndQuantities(t *testing.T) {
	for _, tc := range []struct {
		v    any
		n    int64
		isOK bool
	}{
		{json.Number("3"), 3, true},
		{json.Number("3.5"), 0, false},
		{float64(4), 4, true},
		{int64(5), 5, true},
		{"6", 0, false},
		{nil, 0, false},
	} {
		if n, ok := number(tc.v); n != tc.n || ok != tc.isOK {
			t.Errorf("number(%#v) = %d %v", tc.v, n, ok)
		}
	}
	m := map[string]any{"cpu": "250m", "memory": "1Ki", "bad": "lots"}
	if quantity(m, "cpu") != 250 || quantity(m, "memory") != 1024 || quantity(m, "bad") != Unset || quantity(m, "absent") != Unset {
		t.Errorf("quantities: %d %d %d %d", quantity(m, "cpu"), quantity(m, "memory"), quantity(m, "bad"), quantity(m, "absent"))
	}
}

func TestDescribeRisks(t *testing.T) {
	cur := Resources{CPUReq: 50, CPULim: 80, MemReq: 100 * mi, MemLim: 100 * mi}
	u := Usage{CPUP95: 100, MemP95: 80 * mi, MemMax: 95 * mi, Hours: 30}
	r := Row{Container: "app", Replicas: 2, Current: cur, Usage: u, Advice: Advise(cur, u)}
	if !r.OOMRisk || !r.Throttle {
		t.Fatalf("advice: %+v", r.Advice)
	}
	text := Describe(SourcePrometheus, []Row{r})
	for _, want := range []string{"Right-sizing from prometheus", "Out-of-memory risk", "Throttling risk", "limit cpu 80m mem 100Mi"} {
		if !strings.Contains(text, want) {
			t.Errorf("%q lacks %q", text, want)
		}
	}
	if strings.Contains(text, "Saving") {
		t.Errorf("an under-sized container saves: %q", text)
	}
}
