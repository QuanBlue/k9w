package rightsizing

import (
	"context"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestPeriods(t *testing.T) {
	if p, err := ParsePeriod(""); err != nil || p != Week {
		t.Fatal(p, err)
	}
	for in, hours := range map[string]int{"1d": 24, "7d": 168, "30d": 720, "90d": 2160, "180d": 4320} {
		p, err := ParsePeriod(in)
		if err != nil || p.Hours() != hours {
			t.Errorf("%s: %v %v", in, p, err)
		}
	}
	for _, bad := range []string{"2d", "7", "week", "7D", "-1d", "1d ", "30d;x", "0d"} {
		if _, err := ParsePeriod(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// Only a Prometheus answers 90 and 180 days.
	if got := PeriodsFor(SourceSamples); len(got) != 3 || got[2] != Month {
		t.Errorf("own samples: %v", got)
	}
	if got := PeriodsFor(SourcePrometheus); len(got) != 5 {
		t.Errorf("prometheus: %v", got)
	}
	if CheckPeriod(Quarter, SourceSamples) == nil || CheckPeriod(HalfYear, SourceSamples) == nil {
		t.Error("long period from own samples")
	}
	if CheckPeriod(Quarter, SourcePrometheus) != nil || CheckPeriod(Month, SourceSamples) != nil {
		t.Error("allowed periods refused")
	}
}

func TestPromWindowAndStep(t *testing.T) {
	short, long := queries(7*24*time.Hour), queries(180*24*time.Hour)
	if !strings.Contains(short.cpuP95, "[168h:5m]") || !strings.Contains(short.memMax, "[168h:1m]") {
		t.Error(short.cpuP95, short.memMax)
	}
	if !strings.Contains(long.cpuP95, "[4320h:30m]") || !strings.Contains(long.memMax, "[4320h:10m]") || !strings.Contains(long.points, "[4320h:30m]") {
		t.Error(long.cpuP95, long.memMax)
	}
	if !strings.Contains(queries(30*24*time.Hour).cpuP95, "[720h:15m]") {
		t.Error("30d step")
	}
}

func TestFoldAcrossTiers(t *testing.T) {
	// Six hours: five quiet, one busy. Folded, the p95 is the weighted p95 of
	// the hourly p95s and the peak is kept.
	var hours []Bucket
	for h := int64(12); h < 18; h++ {
		b := Bucket{Hour: h, N: 60, CPUP95: 10, CPUMax: 20, MemP95: 100, MemMax: 150}
		if h == 17 {
			b.CPUP95, b.CPUMax, b.MemP95, b.MemMax = 500, 900, 400, 800
		}
		hours = append(hours, b)
	}
	got := compact(hours, 24)
	if len(got) != 1 || got[0].Span != coarseHours || got[0].Hour != 12 || got[0].N != 360 || got[0].CPUMax != 900 || got[0].MemMax != 800 {
		t.Fatalf("%+v", got)
	}
	// 1/6 of the samples are busy: above the 5% tail, so the p95 is the busy hour.
	if got[0].CPUP95 != 500 || got[0].MemP95 != 400 {
		t.Fatalf("p95 %+v", got[0])
	}
	// A span that ends after hot, or is only partly there, stays hourly.
	if got := compact(hours, 17); len(got) != 6 {
		t.Fatalf("not yet cold: %+v", got)
	}
	// Folding again with more hours of the same span changes nothing twice.
	again := compact(append(append([]Bucket(nil), got...), hours...), 24)
	if len(again) != 1 {
		t.Fatalf("%+v", again)
	}

	// The summary over folded and hourly buckets: weights by samples, covers
	// the folded span's real data, and counts a span that overlaps the window.
	list := append(compact(hours, 24), Bucket{Hour: 30, N: 60, CPUP95: 50, CPUMax: 60, MemP95: 90, MemMax: 95})
	u := summarize(list, 0, time.Minute)
	if u.CPUP95 != 500 || u.MemMax != 800 || u.Hours != 7 {
		t.Fatalf("%+v", u)
	}
	if u := summarize(list, 16, time.Minute); u.Hours != 7 { // the span still reaches into the window
		t.Fatalf("%+v", u)
	}
	if u := summarize(list, 18, time.Minute); u.Hours != 1 || u.CPUP95 != 50 {
		t.Fatalf("%+v", u)
	}
}

func TestStoredTiersAndRetention(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	now := int64(1_000_000)
	var add data
	// 10 days of hours for one container, saved at once.
	var list []Bucket
	for h := now - 240; h <= now; h++ {
		list = addBucket(list, Bucket{Hour: h, N: 60, CPUP95: 10 + h%7, CPUMax: 50, MemP95: 1 << 20, MemMax: 2 << 20})
	}
	add = data{"a": list}
	d, err := save(ctx, b, add, now-720, now-HotHours, MaxStored)
	if err != nil {
		t.Fatal(err)
	}
	var hourly, coarse int
	for _, bk := range d["a"] {
		if bk.span() == 1 {
			hourly++
			if bk.Hour < now-HotHours-coarseHours {
				t.Fatalf("an old hour is not folded: %+v", bk)
			}
		} else {
			coarse++
		}
	}
	if coarse == 0 || hourly < HotHours || hourly > HotHours+coarseHours || hourly+coarse*coarseHours < 240 {
		t.Fatalf("%d hourly, %d coarse", hourly, coarse)
	}
	// What was stored reads back the same, and a stored hourly document of the
	// first format (six numbers) still reads.
	got, err := load(ctx, b)
	if err != nil || len(got["a"]) != len(d["a"]) || got["a"][0] != d["a"][0] {
		t.Fatalf("%v %v", err, got["a"][:1])
	}
	old, err := decode([]byte(`{"version":1,"series":{"x":[[5,60,10,20,1,2]]}}`))
	if err != nil || len(old["x"]) != 1 || old["x"][0].span() != 1 {
		t.Fatalf("%+v %v", old, err)
	}
	// A span that is not the coarse one is read as an hour.
	if bad, _ := decode([]byte(`{"version":1,"series":{"x":[[5,60,10,20,1,2,9999]]}}`)); bad["x"][0].span() != 1 {
		t.Fatal("bad span")
	}
	// Retention: what ends before the oldest hour is dropped, a span reaching into it stays.
	prune(got, now-30)
	for _, bk := range got["a"] {
		if bk.end() <= now-30 {
			t.Fatalf("kept %+v", bk)
		}
	}
	if len(got["a"]) == 0 {
		t.Fatal("pruned everything")
	}
}

func TestThirtyDaysFit(t *testing.T) {
	// Worst case for the compression: random values. 30 days of 150 containers
	// must fit the Secret with their 30 days (about 1.6 KB each when folded).
	r := rand.New(rand.NewPCG(3, 4))
	now := int64(2_000_000)
	d := data{}
	for s := range 150 {
		var list []Bucket
		for h := now - 720; h <= now; h++ {
			list = addBucket(list, Bucket{Hour: h, N: 60, CPUP95: r.Int64N(5000), CPUMax: r.Int64N(5000), MemP95: r.Int64N(1 << 32), MemMax: r.Int64N(1 << 32)})
		}
		d[fmt.Sprintf("ns/Deployment/w%d/c", s)] = compact(list, now-HotHours)
	}
	raw, err := encode(d, MaxStored)
	if err != nil {
		t.Fatal(err)
	}
	got, err := decode(raw)
	if err != nil || len(got) != 150 {
		t.Fatalf("%d containers kept, %v", len(got), err)
	}
	for _, list := range got {
		if list[0].Hour > now-700 {
			t.Fatalf("the 30 days were cut: first hour %d", list[0].Hour-now)
		}
		break
	}
	t.Logf("150 containers x 30 days: %d KiB compressed", len(raw)>>10)
}

func TestUsageByPeriod(t *testing.T) {
	ctx := context.Background()
	c := &clock{time.Unix(1_000_000*3600, 0)}
	e := New(Options{Now: c.now, Sample: func(context.Context) ([]PodSample, error) { return []PodSample{{web, 100, 100 * mi}}, nil }})
	for range 3 * 24 * 60 { // three days
		if err := e.Tick(ctx); err != nil {
			t.Fatal(err)
		}
		c.t = c.t.Add(time.Minute)
	}
	at := func(p Period) Usage {
		u, err := e.Usage(ctx, p)
		if err != nil {
			t.Fatal(p, err)
		}
		got, _ := u.Get(web)
		return got
	}
	if d, w, m := at(Day), at(Week), at(Month); d.Hours < 23 || d.Hours > 25 || w.Hours < 71 || w.Hours > 73 || m.Hours != w.Hours {
		t.Fatalf("1d %v, 7d %v, 30d %v", d.Hours, w.Hours, m.Hours)
	}
	if _, err := e.Usage(ctx, Quarter); err == nil {
		t.Fatal("90d from own samples")
	}
}
