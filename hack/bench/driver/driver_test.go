package main

import (
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSummarize(t *testing.T) {
	var v []float64
	for i := 100; i >= 1; i-- {
		v = append(v, float64(i))
	}
	if got, want := summarize(v), (dist{N: 100, P50: 50, P95: 95, Max: 100}); got != want {
		t.Errorf("got %+v, want %+v", got, want)
	}
	if got := summarize(nil); got != (dist{}) {
		t.Errorf("empty: %+v", got)
	}
	if got := summarize([]float64{7}); got.P50 != 7 || got.P95 != 7 {
		t.Errorf("one value: %+v", got)
	}
}

func TestProcParsing(t *testing.T) {
	status := []byte("Name:\tk9w\nVmHWM:\t  2048 kB\nVmRSS:\t  1024 kB\n")
	if got := statusKiB(status, "VmRSS"); got != 1024 {
		t.Errorf("VmRSS %d", got)
	}
	// utime 250 ticks, stime 50 ticks; the command name has a space and a ")".
	stat := "12 (k9w ) x) S 1 1 1 0 -1 0 0 0 0 0 250 50 0 0 20 0 9 0 100"
	if got := statCPU(stat); got != 3*time.Second {
		t.Errorf("cpu %v", got)
	}
}

func TestFrameParsing(t *testing.T) {
	rows := []byte(`{"id":"1","t":"rows","rows":[{"uid":"u","ns":"a","name":"bench-probe-x-0","cells":["bench-probe-x-0"]}],"more":true}`)
	if frameType(rows) != "rows" || lastPage(rows) {
		t.Errorf("first page: %q %v", frameType(rows), lastPage(rows))
	}
	diff := []byte(`{"id":"1","t":"diff","add":[{"uid":"u","ns":"a","name":"bench-probe-x-1","cells":[]},{"uid":"v","ns":"a","name":"web","cells":[]},{"uid":"w","ns":"a","name":"bench-probe-x-2","cells":[]}]}`)
	if got, want := probeNames(diff), []string{"bench-probe-x-1", "bench-probe-x-2"}; !slices.Equal(got, want) {
		t.Errorf("probes %v", got)
	}
	v := newViewer("", nil)
	v.subAt = time.Unix(10, 0)
	v.setCounting(true)
	v.frame(rows, time.Unix(11, 0))
	v.frame([]byte(`{"id":"1","t":"rows","rows":[{"uid":"z"}]}`), time.Unix(13, 0))
	select {
	case <-v.loaded:
	default:
		t.Fatal("not loaded")
	}
	if v.firstRows != time.Second || v.fullTable != 3*time.Second || v.rows != 2 || len(v.seen) != 0 {
		t.Errorf("load: %v %v %d %v", v.firstRows, v.fullTable, v.rows, v.seen)
	}
	v.frame(diff, time.Unix(14, 0))
	if len(v.seen) != 2 || v.frames != 3 || v.byType["diff"] != int64(len(diff)) {
		t.Errorf("diff: %v %d %v", v.seen, v.frames, v.byType)
	}
	if got := v.frame([]byte(`{"id":"1","t":"err","code":429,"reason":"too_many_watches","message":"m"}`), time.Unix(15, 0)); got != "err 429 too_many_watches m" {
		t.Errorf("err frame: %q", got)
	}
}

func TestCountAudit(t *testing.T) {
	line := func(id, agent, verb, resource, group, at string) string {
		return `{"auditID":"` + id + `","verb":"` + verb + `","userAgent":"` + agent + `","requestReceivedTimestamp":"` + at +
			`","objectRef":{"resource":"` + resource + `","apiGroup":"` + group + `"}}` + "\n"
	}
	log := line("1", "k9w/dev", "list", "pods", "", "2026-01-01T10:00:01.000000Z") +
		line("2", "k9w/dev", "watch", "pods", "", "2026-01-01T10:00:02.000000Z") +
		line("2", "k9w/dev", "watch", "pods", "", "2026-01-01T10:00:02.000000Z") + // second stage
		line("3", "kwok/v0", "list", "pods", "", "2026-01-01T10:00:02.000000Z") +
		line("4", "k9w/dev", "list", "pods", "metrics.k8s.io", "2026-01-01T10:00:03.000000Z") +
		line("5", "k9w/dev", "list", "pods", "", "2026-01-01T10:00:30.000000Z") + // after the window
		`{"auditID":"6","verb":"get","userAgent":"k9w/dev","requestURI":"/version?timeout=1s","requestReceivedTimestamp":"2026-01-01T10:00:04.000000Z"}` + "\n" +
		`{"auditID":"7","verb` // being written
	from := time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)
	got, err := countAudit(strings.NewReader(log), from, from.Add(10*time.Second))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]int{"list pods": 1, "watch pods": 1, "list pods.metrics.k8s.io": 1, "get /version": 1}
	if got.Total != 4 || got.PerSec != 0.4 || len(got.ByKind) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for k, n := range want {
		if got.ByKind[k] != n {
			t.Errorf("%s: %d, want %d", k, got.ByKind[k], n)
		}
	}
}

func TestLoad1(t *testing.T) {
	if got := load1("3.50 2.00 1.00"); got != 3.5 {
		t.Errorf("got %v", got)
	}
}

func TestPresets(t *testing.T) {
	if _, err := choosePresets("medium,small"); err == nil {
		t.Error("a smaller preset after a bigger one must be refused")
	}
	if _, err := choosePresets("huge"); err == nil {
		t.Error("unknown preset accepted")
	}
	if p, err := choosePresets("small,large"); err != nil || len(p) != 2 {
		t.Errorf("%v %v", p, err)
	}
}

func TestRandomPasswordHoldsNoUserName(t *testing.T) {
	for range 200 {
		if p := strings.ToLower(randomPassword()); strings.Contains(p, "bench") {
			t.Fatalf("password %q holds the bench user prefix", p)
		}
	}
}
