package traffic

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/promcache"
)

// metrics is a fake Prometheus: the samples of the OTel request and failed
// counters and of the OBI flow counter, and errors by a part of the query.
type metrics struct {
	req, fail, obi []promcache.Sample
	latency        []promcache.Sample
	// past, when set, answers OBI offset queries instead of obi.
	past     []promcache.Sample
	pastOTel bool // OTel offset queries answer nothing
	errOn    string
}

func (m *metrics) query(_ context.Context, expr string) ([]promcache.Sample, error) {
	if m.errOn != "" && strings.Contains(expr, m.errOn) {
		return nil, errors.New("boom")
	}
	count := func(s []promcache.Sample) []promcache.Sample {
		if len(s) == 0 {
			return nil
		}
		return []promcache.Sample{{Value: float64(len(s))}}
	}
	offset := strings.Contains(expr, " offset ")
	switch {
	case strings.HasPrefix(expr, "count(") && strings.Contains(expr, "traces_"):
		return count(m.req), nil
	case strings.HasPrefix(expr, "count("):
		return count(m.obi), nil
	case strings.Contains(expr, "_seconds_bucket"):
		return m.latency, nil
	case offset && m.pastOTel && strings.Contains(expr, "traces_"):
		return nil, nil
	case strings.Contains(expr, "request_failed_total"):
		return m.fail, nil
	case strings.Contains(expr, "traces_"):
		return m.req, nil
	case offset && m.past != nil:
		return m.past, nil
	}
	return m.obi, nil
}

func otelSample(from, to string, v float64) promcache.Sample {
	return promcache.Sample{Value: v, Labels: map[string]string{
		"client": from, "server": to,
		"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": from,
		"server_k8s_namespace_name": "shop", "server_k8s_deployment_name": to,
	}}
}

func obiSample(dir, from, to string, v float64) promcache.Sample {
	return promcache.Sample{Value: v, Labels: map[string]string{
		"direction":         dir,
		"k8s_src_namespace": "shop", "k8s_src_owner_type": "Deployment", "k8s_src_owner_name": from,
		"k8s_dst_namespace": "shop", "k8s_dst_owner_type": "Deployment", "k8s_dst_owner_name": to,
	}}
}

func shopWorkloads(names ...string) []WorkloadInfo {
	var out []WorkloadInfo
	for _, n := range names {
		out = append(out, WorkloadInfo{Kind: NodeDeployment, Namespace: "shop", Name: n})
	}
	return out
}

func shopInput(m *metrics) BuildInput {
	return BuildInput{
		Query:     m.query,
		Window:    Window15m,
		Workloads: shopWorkloads("web", "api", "db", "jobs"),
		Scope:     Scope{Visible: map[string]bool{"shop": true}},
	}
}

const (
	web = "Deployment/shop/web"
	api = "Deployment/shop/api"
	db  = "Deployment/shop/db"
)

func TestBuildMapSaysWhyThereIsNoMap(t *testing.T) {
	otel := []promcache.Sample{otelSample("web", "api", 1)}
	obi := []promcache.Sample{obiSample("request", "api", "db", 10)}
	noSource := shopInput(&metrics{})
	noSource.Query = nil
	forced := func(m *metrics, mode SourceMode) BuildInput {
		in := shopInput(m)
		in.SourceMode = mode
		return in
	}
	cases := []struct {
		name string
		in   BuildInput
		code Code
	}{
		{"no source", noSource, CodeNoSource},
		{"detection fails", shopInput(&metrics{errOn: "count("}), CodeUnreachable},
		{"no series", shopInput(&metrics{}), CodeNoSeries},
		{"otel only and it fails", forced(&metrics{req: otel, errOn: "request_total["}, ModeOTel), CodeUnreachable},
		{"obi only and it fails", forced(&metrics{obi: obi, errOn: "max by"}, ModeOBI), CodeUnreachable},
	}
	for _, c := range cases {
		m := BuildMap(context.Background(), c.in)
		if m.Supported || m.Code != c.code || m.Message == "" || m.Nodes == nil || m.Edges == nil || m.Quiet == nil || len(m.Windows) != 4 {
			t.Errorf("%s: %+v", c.name, m)
		}
		if f := BuildFocus(context.Background(), c.in, NodeDeployment, "shop", "web", 1); f.Supported || f.Code != c.code {
			t.Errorf("%s focus: %+v", c.name, f)
		}
		if cl := BuildCallers(context.Background(), c.in, NodeDeployment, "shop", "web"); cl.Supported || cl.Code != c.code || cl.Callers == nil || cl.Window != Window24h {
			t.Errorf("%s callers: %+v", c.name, cl)
		}
		if d := BuildEdgeDetail(context.Background(), c.in, web, api); d.Supported {
			t.Errorf("%s detail: %+v", c.name, d)
		}
	}
}

func TestBuildMapKeepsTheSourceThatAnswers(t *testing.T) {
	m := &metrics{
		req: []promcache.Sample{otelSample("web", "api", 1)},
		obi: []promcache.Sample{obiSample("request", "api", "db", 10)},
	}
	for errOn, want := range map[string]Source{"request_total[": SourceOBI, "max by": SourceOTel, "": SourceOTelOBI} {
		m.errOn = errOn
		got := BuildMap(context.Background(), shopInput(m))
		if !got.Supported || got.Source != want || got.AsOf == "" {
			t.Errorf("error on %q: %+v", errOn, got)
		}
	}
	// The failed counter alone failing leaves the request rates.
	m.errOn, m.obi = "request_failed_total", nil
	got := BuildMap(context.Background(), shopInput(m))
	if len(got.Edges) != 1 || *got.Edges[0].FailedRatio != 0 || *got.Edges[0].RPS != 1 {
		t.Fatalf("%+v", got.Edges)
	}
}

func TestBuildMapAsOfIsTheOldestAnswer(t *testing.T) {
	m := &metrics{
		req: []promcache.Sample{otelSample("web", "api", 1)},
		obi: []promcache.Sample{obiSample("request", "api", "db", 10)},
	}
	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	clock := old
	in := shopInput(m)
	in.Collector = &promcache.Collector{Now: func() time.Time { return clock }}
	in.Window, in.SourceMode = Window24h, ModeOBI
	BuildMap(context.Background(), in) // caches the OBI answer
	clock, in.SourceMode = old.Add(time.Minute), ModeAuto
	if got := BuildMap(context.Background(), in); got.AsOf != old.Format(time.RFC3339) || got.Source != SourceOTelOBI {
		t.Fatalf("as of %s, source %s", got.AsOf, got.Source)
	}

	// Without a time of its own the answer counts as of now.
	in.Collector = &promcache.Collector{Now: func() time.Time { return time.Time{} }}
	in.Now = func() time.Time { return old.Add(time.Hour) }
	if got := BuildMap(context.Background(), in); got.AsOf != old.Add(time.Hour).Format(time.RFC3339) {
		t.Fatalf("as of %s", got.AsOf)
	}
	if time.Since((BuildInput{}).now()) > time.Minute {
		t.Error("without a clock, now is not the wall clock")
	}
}

func TestBuildMapWithoutTraffic(t *testing.T) {
	// The series exist but carry no rate.
	m := &metrics{req: []promcache.Sample{otelSample("web", "api", 0)}}
	m.req = append(m.req, promcache.Sample{Value: 0})
	got := BuildMap(context.Background(), shopInput(m))
	if !got.Supported || got.Code != CodeNoTraffic || !strings.Contains(got.Message, "15m") || len(got.Quiet) != 4 {
		t.Fatalf("%+v", got)
	}
}

func TestBuildFocus(t *testing.T) {
	m := &metrics{req: []promcache.Sample{otelSample("web", "api", 1), otelSample("api", "db", 2)}}
	in := shopInput(m)
	in.Services = []ServiceInfo{{Namespace: "shop", Name: "front", Selector: map[string]string{"a": "b"}}}

	got := BuildFocus(context.Background(), in, NodeDeployment, "shop", "web", 1)
	if got.Focus != web || len(got.Edges) != 1 || got.Edges[0].To != api || len(got.Nodes) != 2 || got.Code != "" || got.Truncated {
		t.Fatalf("%+v", got)
	}
	if got := BuildFocus(context.Background(), in, NodeDeployment, "shop", "jobs", 2); got.Code != CodeNoTraffic || got.Focus != "Deployment/shop/jobs" || len(got.Edges) != 0 {
		t.Fatalf("quiet target: %+v", got)
	}
	hidden := BuildFocus(context.Background(), in, NodeDeployment, "secret", "web", 1)
	if !hidden.Supported || hidden.Code != CodeNoTraffic || hidden.Focus != "Deployment/secret/web" || hidden.Source != SourceOTel || hidden.AsOf == "" || len(hidden.Nodes) != 0 {
		t.Fatalf("hidden namespace: %+v", hidden)
	}
}

func TestBuildFocusCapsTheEdges(t *testing.T) {
	m := &metrics{}
	var names []string
	for i := range MaxEdges + 1 {
		n := fmt.Sprintf("c-%04d", i)
		names = append(names, n)
		m.req = append(m.req, otelSample(n, "api", 1))
	}
	in := shopInput(m)
	in.Workloads = shopWorkloads(append(names, "api")...)
	got := BuildFocus(context.Background(), in, NodeDeployment, "shop", "api", 1)
	if !got.Truncated || len(got.Edges) != MaxEdges {
		t.Fatalf("truncated %v, %d edges", got.Truncated, len(got.Edges))
	}
}

func TestBuildCallers(t *testing.T) {
	in := shopInput(&metrics{req: []promcache.Sample{otelSample("web", "api", 3)}})
	got := BuildCallers(context.Background(), in, NodeDeployment, "shop", "api")
	if !got.Supported || len(got.Callers) != 1 || got.Callers[0].Node.ID != web || *got.Callers[0].RPS != 3 || got.OtherNamespaces || got.UntracedCaller {
		t.Fatalf("%+v", got)
	}
	hidden := BuildCallers(context.Background(), in, NodeDeployment, "secret", "api")
	if hidden.Supported || hidden.Callers == nil || !strings.Contains(hidden.Message, "cannot list") {
		t.Fatalf("hidden namespace: %+v", hidden)
	}
}

func TestEdgeDetailRefusesEndsTheCallerCannotSee(t *testing.T) {
	sc := Scope{
		Visible:      map[string]bool{"shop": true},
		HiddenObject: func(_ NodeKind, _, name string) bool { return name == "db" },
	}
	seesAll := sc
	seesAll.SeesAll = true
	cases := []struct {
		id   string
		sc   Scope
		want bool
	}{
		{"not a node", sc, false},
		{web, sc, true},
		{db, sc, false},
		{"Deployment/secret/web", sc, false},
		{"Unresolved/internal-host", sc, false},
		{"Unresolved/internal-host", seesAll, true},
		{"Unresolved", sc, true},
		{"External", sc, true},
	}
	for _, c := range cases {
		if got := edgeEndAllowed(c.id, c.sc); got != c.want {
			t.Errorf("%s (sees all %v) = %v", c.id, c.sc.SeesAll, got)
		}
	}
	// The query is not even asked about them.
	in := shopInput(&metrics{})
	in.Query = func(context.Context, string) ([]promcache.Sample, error) {
		t.Error("queried for a hidden end")
		return nil, nil
	}
	if d := BuildEdgeDetail(context.Background(), in, "Deployment/secret/web", api); d.Supported || d.Points == nil {
		t.Errorf("%+v", d)
	}
}

func TestFindFilteredEdgeReversesOnlyUndirected(t *testing.T) {
	edges := []Edge{{From: "a", To: "b"}, {From: "c", To: "d", Directed: true}}
	if e, ok := findFilteredEdge(edges, "b", "a"); !ok || e.From != "a" {
		t.Errorf("undirected: %+v %v", e, ok)
	}
	if _, ok := findFilteredEdge(edges, "d", "c"); ok {
		t.Error("a directed edge was reversed")
	}
}

func TestEdgeDetailOTelWithoutCollector(t *testing.T) {
	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	lat := otelSample("web", "api", 0.5)
	m := &metrics{
		req:      []promcache.Sample{otelSample("web", "api", 4)},
		fail:     []promcache.Sample{otelSample("web", "api", 1)},
		latency:  []promcache.Sample{lat, otelSample("web", "api", -1), {Value: 1}, otelSample("web", "api", 0.2), otelSample("api", "db", 9)},
		pastOTel: true,
	}
	in := shopInput(m)
	in.Now = func() time.Time { return now }
	d := BuildEdgeDetail(context.Background(), in, web, api)
	if !d.Supported || d.P50 == nil || *d.P50 != 0.5 || *d.P95 != 0.5 || len(d.Points) != 12 {
		t.Fatalf("%+v", d)
	}
	// Only the current slice has traffic; the earlier ones read as zero.
	last := d.Points[11]
	if last.T != now.Unix() || *last.RPS != 4 || *last.FailedRatio != 0.25 || *d.Points[0].RPS != 0 || *d.Points[0].FailedRatio != 0 {
		t.Fatalf("first %+v last %+v", d.Points[0], last)
	}

	// Histograms and slices that fail leave no figure rather than an error.
	for _, errOn := range []string{"_seconds_bucket", " offset "} {
		m.errOn = errOn
		d := BuildEdgeDetail(context.Background(), in, web, api)
		if !d.Supported || (errOn == "_seconds_bucket" && (d.P50 != nil || d.P95 != nil)) || (errOn == " offset " && *d.Points[0].RPS != 0) {
			t.Errorf("error on %q: %+v", errOn, d)
		}
	}
}

func TestEdgeDetailWithCollectorDropsFailedAnswers(t *testing.T) {
	m := &metrics{req: []promcache.Sample{otelSample("web", "api", 4)}, errOn: "_seconds_bucket"}
	in := shopInput(m)
	in.Collector = &promcache.Collector{}
	d := BuildEdgeDetail(context.Background(), in, web, api)
	if !d.Supported || d.P50 != nil || d.P95 != nil || *d.Points[11].RPS != 4 {
		t.Fatalf("%+v", d)
	}
	m.errOn, in.ScopeKey = " offset ", "other"
	if d := BuildEdgeDetail(context.Background(), in, web, api); *d.Points[0].RPS != 0 || *d.Points[11].RPS != 4 {
		t.Fatalf("failed slices: %+v", d.Points)
	}
	// The same without a collector, for the byte series too.
	bare := shopInput(&metrics{obi: []promcache.Sample{obiSample("request", "api", "db", 10)}, errOn: " offset "})
	if d := BuildEdgeDetail(context.Background(), bare, api, db); !d.Supported || *d.Points[0].BytesPerSec != 0 || *d.Points[11].BytesPerSec != 10 {
		t.Fatalf("obi without a collector: %+v", d)
	}
	// The same for the byte series.
	m = &metrics{obi: []promcache.Sample{obiSample("request", "api", "db", 10)}, errOn: " offset "}
	in = shopInput(m)
	in.Collector = &promcache.Collector{}
	if d := BuildEdgeDetail(context.Background(), in, api, db); !d.Supported || *d.Points[0].BytesPerSec != 0 || *d.Points[11].BytesPerSec != 10 {
		t.Fatalf("obi: %+v", d)
	}
}

func TestEdgeDetailOBIBytesPerSlice(t *testing.T) {
	cases := []struct {
		name     string
		now      string
		past     []promcache.Sample
		from, to string
		want     float64 // bytes of an earlier slice
	}{
		{"same direction", "request", []promcache.Sample{obiSample("request", "api", "db", 7)}, api, db, 7},
		{"directed, gone before", "request", []promcache.Sample{}, api, db, 0},
		// An undirected edge is found under its canonical order; earlier it was seen the other way round.
		{"undirected, reversed before", "unknown", []promcache.Sample{obiSample("request", "db", "api", 3)}, api, db, 3},
		{"undirected, gone before", "unknown", []promcache.Sample{}, api, db, 0},
	}
	for _, c := range cases {
		m := &metrics{obi: []promcache.Sample{obiSample(c.now, "api", "db", 10)}, past: c.past}
		d := BuildEdgeDetail(context.Background(), shopInput(m), c.from, c.to)
		if !d.Supported || d.P50 != nil || len(d.Points) != 12 {
			t.Fatalf("%s: %+v", c.name, d)
		}
		if got := *d.Points[0].BytesPerSec; got != c.want {
			t.Errorf("%s: earlier slice %v, want %v", c.name, got, c.want)
		}
		if got := *d.Points[11].BytesPerSec; got != 10 {
			t.Errorf("%s: current slice %v", c.name, got)
		}
	}
}

func TestEdgeDetailOTelRange(t *testing.T) {
	m := &metrics{req: []promcache.Sample{otelSample("web", "api", 4)}}
	in := shopInput(m)
	var failReq bool
	in.RangeQuery = func(_ context.Context, expr string, _, _ time.Time, _ time.Duration) ([]RangeSeries, error) {
		if failReq && !strings.Contains(expr, "failed") {
			return nil, errors.New("boom")
		}
		labels := otelSample("web", "api", 0).Labels
		points := []RangePoint{{T: 20, V: 1}, {T: 10, V: 2}, {T: 10, V: -1}}
		if strings.Contains(expr, "failed") {
			points = []RangePoint{{T: 20, V: 5}, {T: 30, V: 1}}
		}
		return []RangeSeries{
			{Labels: labels, Points: points},
			{Labels: nil, Points: []RangePoint{{T: 40, V: 1}}},
			{Labels: otelSample("api", "db", 0).Labels, Points: []RangePoint{{T: 50, V: 1}}},
		}, nil
	}
	d := BuildEdgeDetail(context.Background(), in, web, api)
	var got []string
	for _, p := range d.Points {
		got = append(got, fmt.Sprintf("%d:%v/%v", p.T, *p.RPS, *p.FailedRatio))
	}
	// Ratios stay within 0..1, also where only failures were recorded.
	if want := "10:2/0 20:1/1 30:0/0"; strings.Join(got, " ") != want {
		t.Fatalf("points %v, want %s", got, want)
	}
	failReq = true
	if d := BuildEdgeDetail(context.Background(), in, web, api); !d.Supported || len(d.Points) != 0 {
		t.Fatalf("failed range query: %+v", d)
	}
}

func TestEdgeDetailOBIRange(t *testing.T) {
	in := shopInput(&metrics{obi: []promcache.Sample{obiSample("request", "api", "db", 10)}})
	var fail error
	in.RangeQuery = func(context.Context, string, time.Time, time.Time, time.Duration) ([]RangeSeries, error) {
		return []RangeSeries{
			{Labels: obiSample("request", "api", "db", 0).Labels, Points: []RangePoint{{T: 20, V: 8}, {T: 30, V: -1}}},
			{Labels: obiSample("request", "web", "api", 0).Labels, Points: []RangePoint{{T: 10, V: 1}}},
		}, fail
	}
	d := BuildEdgeDetail(context.Background(), in, api, db)
	if len(d.Points) != 2 || d.Points[0].T != 10 || *d.Points[0].BytesPerSec != 0 || *d.Points[1].BytesPerSec != 8 {
		t.Fatalf("%+v", d.Points)
	}
	fail = errors.New("boom")
	if d := BuildEdgeDetail(context.Background(), in, api, db); !d.Supported || d.Points == nil || len(d.Points) != 0 {
		t.Fatalf("failed range query: %+v", d)
	}
}

func TestSeriesSlicesAndOffsets(t *testing.T) {
	for win, want := range map[Window]time.Duration{Window15m: 15 * time.Minute, Window1h: time.Hour, Window24h: 24 * time.Hour, Window7d: 7 * 24 * time.Hour} {
		sp := seriesSlices(win)
		if time.Duration(sp.count)*sp.step != want || win.Duration() != want {
			t.Errorf("%s: %d x %s, duration %s", win, sp.count, sp.step, win.Duration())
		}
	}
	for d, want := range map[time.Duration]string{0: "", 75 * time.Second: "75s", 5 * time.Minute: "5m", 2 * time.Hour: "2h"} {
		if got := formatOffset(d); got != want {
			t.Errorf("formatOffset(%s) = %q, want %q", d, got, want)
		}
	}
}
