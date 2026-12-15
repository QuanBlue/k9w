package ai

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/netguard"
)

// ---- a fake Prometheus ----

type promReq struct {
	path, query, auth string
	params            map[string]string
}

type fakeProm struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []promReq
	// handler answers a request; nil answers an empty matrix.
	handler func(w http.ResponseWriter, r *http.Request)
}

func newFakeProm(t *testing.T) *fakeProm {
	t.Helper()
	f := &fakeProm{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := map[string]string{}
		for k, v := range r.URL.Query() {
			q[k] = v[0]
		}
		f.mu.Lock()
		f.reqs = append(f.reqs, promReq{path: r.URL.Path, query: q["query"], auth: r.Header.Get("Authorization"), params: q})
		h := f.handler
		f.mu.Unlock()
		if h != nil {
			h(w, r)
			return
		}
		writeMatrix(w, nil)
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeProm) requests() []promReq {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.reqs)
}

type mser struct {
	labels map[string]string
	vals   []float64
}

// writeMatrix answers a query_range with the series; points are one minute apart
// ending now.
func writeMatrix(w http.ResponseWriter, series []mser) {
	type res struct {
		Metric map[string]string `json:"metric"`
		Values [][2]any          `json:"values"`
	}
	out := []res{}
	end := time.Now().Unix()
	for _, s := range series {
		r := res{Metric: s.labels}
		for i, v := range s.vals {
			ts := end - int64(len(s.vals)-1-i)*60
			r.Values = append(r.Values, [2]any{ts, fmt.Sprintf("%g", v)})
		}
		out = append(out, r)
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "matrix", "result": out}})
}

func testPromConfig(url string) *PrometheusConfig {
	p := &PrometheusConfig{URL: url}
	if err := p.check(); err != nil {
		panic(err)
	}
	return p
}

// metricsBox is a Toolbox over r with metrics from prom, for a person who is
// an administrator or not.
func metricsBox(t *testing.T, r Reader, prom *fakeProm, admin, raw bool, secret string, pc *PrometheusConfig) (*Toolbox, *[]string) {
	t.Helper()
	if pc == nil {
		pc = testPromConfig(prom.srv.URL)
		if secret != "" {
			pc.Auth.Type = PromAuthBearer
		}
	}
	cl, err := newPromClient(nil, pc, secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	tb := NewToolbox(r, true)
	var raws []string
	tb.EnableMetrics(&MetricsSource{client: cl, Raw: raw, Admin: admin, Now: time.Now, OnRaw: func(q string, refused bool) {
		raws = append(raws, fmt.Sprintf("%v:%s", refused, q))
	}})
	return tb, &raws
}

func runMetrics(tb *Toolbox, in string) (ToolResult, ToolEvent) {
	return tb.Run(context.Background(), ToolCall{ID: "m1", Name: ToolQueryMetrics, Input: json.RawMessage(in)})
}

func mq(template, ns, pod, container, node, rng string) string {
	b, _ := json.Marshal(map[string]string{"template": template, "namespace": ns, "pod": pod, "container": container, "node": node, "range": rng})
	return string(b)
}

// ---- templates, escaping, injection ----

func TestMetricTemplatesAreScopedAndWellFormed(t *testing.T) {
	for _, tpl := range metricTemplates {
		p := metricParams{ns: "shop", pod: "web", container: "app", win: "120s"}
		if tpl.scope == scopeNodes {
			p = metricParams{node: "node-1", win: "120s"}
		}
		qs := tpl.build(p)
		if len(qs) == 0 || len(qs) > maxMetricQueries {
			t.Errorf("%s: %d queries", tpl.name, len(qs))
		}
		for _, q := range qs {
			if q.label == "" || q.expr == "" {
				t.Errorf("%s: empty query", tpl.name)
			}
			if strings.Count(q.expr, "(") != strings.Count(q.expr, ")") || strings.Count(q.expr, "{") != strings.Count(q.expr, "}") {
				t.Errorf("%s: unbalanced %s", tpl.name, q.expr)
			}
			if tpl.scope != scopeNodes && !strings.Contains(q.expr, `namespace="shop"`) {
				t.Errorf("%s: not scoped to the namespace: %s", tpl.name, q.expr)
			}
			if tpl.scope == scopeNodes && strings.Contains(q.expr, "namespace") {
				t.Errorf("%s: node template mentions a namespace: %s", tpl.name, q.expr)
			}
		}
	}
	if n := len(MetricTemplateNames()); n < 12 {
		t.Errorf("only %d templates", n)
	}
}

func TestMetricQuotingAndEscaping(t *testing.T) {
	for in, want := range map[string]string{
		`web`:        `"web"`,
		"a\"b":       `"a\"b"`,
		`a\b`:        `"a\\b"`,
		"a\nb":       `"a\nb"`,
		"a\x01b":     `"a\x01b"`,
		`x"} or 1 #`: `"x\"} or 1 #"`,
	} {
		if got := promQuote(in); got != want {
			t.Errorf("promQuote(%q) = %s, want %s", in, got, want)
		}
	}
	// A prefix is escaped as a regular expression and then as a string.
	if got := promRegexPrefix("web.v1-"); got != `"web\\.v1-.*"` {
		t.Errorf("prefix: %s", got)
	}
	if got := promRegexPrefix(".*"); got != `"\\.\\*.*"` {
		t.Errorf("prefix: %s", got)
	}
}

func TestMetricInputsAreValidatedBeforeAnythingIsAsked(t *testing.T) {
	prom := newFakeProm(t)
	asked := 0
	fr := &fakeReader{canList: func(context.Context, kube.GVR, string) error { asked++; return nil }}
	tb, _ := metricsBox(t, fr, prom, false, false, "", nil)
	bad := []string{
		mq("pod_cpu", `shop"} or vector(1) #`, "", "", "", "1h"),
		mq("pod_cpu", "shop", `web"} or up{job="x`, "", "", "1h"),
		mq("pod_cpu", "shop", `.*`, "", "", "1h"),
		mq("pod_cpu", "shop", "web", `app",x="`, "", "1h"),
		mq("pod_cpu", "shop", "web\nup", "", "", "1h"),
		mq("pod_cpu", "Shop", "", "", "", "1h"),
		mq("pod_cpu", "shop", "web\\", "", "", "1h"),
		mq("pod_cpu", "shop", strings.Repeat("a", 254), "", "", "1h"),
		mq("pod_cpu", "", "", "", "", "1h"),              // namespace required
		mq("pod_cpu", "shop", "", "", "node-1", "1h"),    // node on a namespaced template
		mq("node_cpu", "shop", "", "", "", "1h"),         // namespace on a node template
		mq("node_cpu", "", "web", "", "", "1h"),          // pod on a node template
		mq("node_cpu", "", "", "", `n"} or 1`, "1h"),     // node injection
		mq("pod_cpu", "shop", "", "", "", "30d"),         // range
		mq("pod_cpu", "shop", "", "", "", "1h; drop"),    // range
		mq("nope", "shop", "", "", "", "1h"),             // template
		mq("pvc_usage", "shop", "data", "app", "", "1h"), // container on pvc
		`{"template":"pod_cpu","namespace":"shop","pod":"","container":"","node":"","range":"1h","promql":"up"}`,
		`{"template":"pod_cpu","namespace":"shop","extra":1}`,
		`not json`,
	}
	for _, in := range bad {
		res, ev := runMetrics(tb, in)
		if !res.IsError || ev.State != "error" {
			t.Errorf("accepted %s: %s", in, res.Content)
		}
	}
	if asked != 0 || len(prom.requests()) != 0 {
		t.Fatalf("bad input reached the cluster (%d) or Prometheus (%d)", asked, len(prom.requests()))
	}
}

func TestMetricsQueryIsBuiltOnTheServer(t *testing.T) {
	prom := newFakeProm(t)
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		writeMatrix(w, []mser{{map[string]string{"pod": "web-1"}, []float64{0.1, 0.2, 0.4}}})
	}
	var listed []string
	fr := &fakeReader{canList: func(_ context.Context, g kube.GVR, ns string) error {
		listed = append(listed, g.Resource+"@"+ns)
		return nil
	}}
	tb, _ := metricsBox(t, fr, prom, false, false, "", nil)
	res, ev := runMetrics(tb, mq("pod_cpu", "shop", "web", "app", "", "6h"))
	if res.IsError {
		t.Fatalf("%s", res.Content)
	}
	if ev.Target != "metrics pod_cpu in shop/web/app 6h" || ev.Note != "1 series" {
		t.Errorf("event: %+v", ev)
	}
	reqs := prom.requests()
	if len(reqs) != 1 || reqs[0].path != "/api/v1/query_range" {
		t.Fatalf("requests: %+v", reqs)
	}
	q := reqs[0].query
	for _, want := range []string{`namespace="shop"`, `pod=~"web.*"`, `container="app"`, "container_cpu_usage_seconds_total", "sum by (pod, container)"} {
		if !strings.Contains(q, want) {
			t.Errorf("query lacks %s: %s", want, q)
		}
	}
	if reqs[0].params["step"] != "360" {
		t.Errorf("step for 6h: %s", reqs[0].params["step"])
	}
	if !slices.Equal(listed, []string{"pods@shop"}) {
		t.Errorf("authorization asked: %v", listed)
	}
	for _, want := range []string{"pod=web-1", "min 0.1 cores", "max 0.4 cores", "last 0.4 cores", "rising", "last 6h"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("result lacks %q:\n%s", want, res.Content)
		}
	}
}

func TestMetricsNodeTemplatesNeedNodeAccess(t *testing.T) {
	prom := newFakeProm(t)
	var listed []string
	deny := false
	fr := &fakeReader{canList: func(_ context.Context, g kube.GVR, ns string) error {
		listed = append(listed, g.Resource+"@"+ns)
		if deny {
			return &kube.StatusError{Code: 403, Reason: "Forbidden"}
		}
		return nil
	}}
	tb, _ := metricsBox(t, fr, prom, false, false, "", nil)
	if res, _ := runMetrics(tb, mq("node_memory", "", "", "", "node-1", "1h")); res.IsError {
		t.Fatal(res.Content)
	}
	if !slices.Equal(listed, []string{"nodes@"}) {
		t.Errorf("listed: %v", listed)
	}
	if q := prom.requests()[0].query; !strings.Contains(q, `instance=~"node-1.*"`) || strings.Contains(q, "namespace") {
		t.Errorf("query: %s", q)
	}
	deny = true
	n := len(prom.requests())
	res, ev := runMetrics(tb, mq("node_cpu", "", "", "", "", "1h"))
	if !res.IsError || ev.Note != "forbidden" || len(prom.requests()) != n {
		t.Errorf("a person who may not list nodes got node metrics: %+v %s", ev, res.Content)
	}
	pvc := ""
	fr.canList = func(_ context.Context, g kube.GVR, _ string) error { pvc = g.Resource; return nil }
	if res, _ := runMetrics(tb, mq("pvc_usage", "shop", "data", "", "", "1h")); res.IsError || pvc != "persistentvolumeclaims" {
		t.Errorf("pvc: %s %s", pvc, res.Content)
	}
}

func TestMetricsRefusedWhenThePersonMayNotListPods(t *testing.T) {
	prom := newFakeProm(t)
	fr := &fakeReader{canList: func(_ context.Context, g kube.GVR, ns string) error {
		if ns == "secret-ns" {
			return &kube.StatusError{Code: 403, Reason: "Forbidden", Message: "namespace secret-ns is protected: k9w:super-admin only"}
		}
		return nil
	}}
	tb, _ := metricsBox(t, fr, prom, false, false, "", nil)
	res, ev := runMetrics(tb, mq("namespace_memory", "secret-ns", "", "", "", "1h"))
	if !res.IsError || ev.Note != "forbidden" || !strings.Contains(res.Content, "forbidden") {
		t.Fatalf("%+v %s", ev, res.Content)
	}
	if n := len(prom.requests()); n != 0 {
		t.Fatalf("Prometheus was asked %d times for a namespace the person may not read", n)
	}
	if res, _ := runMetrics(tb, mq("namespace_memory", "shop", "", "", "", "1h")); res.IsError {
		t.Fatal(res.Content)
	}
}

func TestMetricsScopedNamespaceFillsAnEmptyOne(t *testing.T) {
	prom := newFakeProm(t)
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", nil)
	tb.scopeNS = "shop"
	res, ev := runMetrics(tb, mq("pod_memory", "", "", "", "", "15m"))
	if res.IsError || !strings.Contains(ev.Target, "in shop") {
		t.Fatalf("%+v %s", ev, res.Content)
	}
	if q := prom.requests()[0].query; !strings.Contains(q, `namespace="shop"`) {
		t.Errorf("query: %s", q)
	}
}

// ---- raw PromQL ----

func TestRawPromQLIsForAdministratorsAndAudited(t *testing.T) {
	prom := newFakeProm(t)
	rawIn := func(q string) string {
		b, _ := json.Marshal(map[string]string{"template": "raw", "namespace": "", "pod": "", "container": "", "node": "", "range": "1h", "promql": q})
		return string(b)
	}
	// Not enabled in the configuration.
	tb, raws := metricsBox(t, &fakeReader{}, prom, true, false, "", nil)
	if res, ev := runMetrics(tb, rawIn("up")); !res.IsError || ev.Note != "disabled" || len(*raws) != 0 {
		t.Errorf("raw without the setting: %+v", ev)
	}
	// Enabled, but the person is not an administrator.
	tb, raws = metricsBox(t, &fakeReader{}, prom, false, true, "", nil)
	res, ev := runMetrics(tb, rawIn(`sum(container_memory_working_set_bytes)`))
	if !res.IsError || ev.Note != "forbidden" || len(prom.requests()) != 0 {
		t.Fatalf("a non-admin ran raw PromQL: %+v", ev)
	}
	if !slices.Equal(*raws, []string{"true:sum(container_memory_working_set_bytes)"}) {
		t.Errorf("audit of the refusal: %v", *raws)
	}
	// An administrator.
	tb, raws = metricsBox(t, &fakeReader{}, prom, true, true, "", nil)
	if res, _ := runMetrics(tb, rawIn(`up{job="x"}`)); res.IsError {
		t.Fatal(res.Content)
	}
	if reqs := prom.requests(); len(reqs) != 1 || reqs[0].query != `up{job="x"}` {
		t.Errorf("requests: %+v", reqs)
	}
	if !slices.Equal(*raws, []string{`false:up{job="x"}`}) {
		t.Errorf("audit: %v", *raws)
	}
	// Bad raw input.
	for _, q := range []string{"", strings.Repeat("a", maxPromQLLen+1), "up\x00"} {
		if res, _ := runMetrics(tb, rawIn(q)); !res.IsError {
			t.Errorf("accepted %q", q)
		}
	}
	// A template call must not smuggle a query.
	if res, _ := runMetrics(tb, `{"template":"pod_cpu","namespace":"shop","pod":"","container":"","node":"","range":"1h","promql":"up"}`); !res.IsError {
		t.Error("promql with a template")
	}
}

func TestToolDefsOfferMetricsOnlyWhenConfigured(t *testing.T) {
	names := func(d []ToolDef) []string {
		var out []string
		for _, x := range d {
			out = append(out, x.Name)
		}
		return out
	}
	if slices.Contains(names(ToolDefs()), ToolQueryMetrics) {
		t.Fatal("offered without Prometheus")
	}
	with := ToolDefsFor(false, true, false)
	n := names(with)
	if i := slices.Index(n, ToolQueryMetrics); i < 0 || n[i+1] != ToolAskUser {
		t.Fatalf("tools: %v", n)
	}
	for _, d := range with {
		if d.Name == ToolQueryMetrics {
			if strings.Contains(string(d.Schema), "promql") || strings.Contains(d.Description, "raw:") {
				t.Error("raw PromQL offered when not enabled")
			}
			var s struct {
				Required []string `json:"required"`
			}
			if json.Unmarshal(d.Schema, &s) != nil || len(s.Required) != 6 {
				t.Errorf("schema: %s", d.Schema)
			}
		}
	}
	for _, d := range ToolDefsFor(false, true, true) {
		if d.Name == ToolQueryMetrics && (!strings.Contains(string(d.Schema), `"promql"`) || !strings.Contains(string(d.Schema), `"raw"`)) {
			t.Errorf("raw schema: %s", d.Schema)
		}
	}
	// The bytes do not change between calls.
	if a, b := ToolDefsFor(false, true, true), ToolDefsFor(false, true, true); string(a[7].Schema) != string(b[7].Schema) || a[7].Description != b[7].Description {
		t.Error("tool definition is not stable")
	}
}

// ---- results ----

func TestMetricsSummary(t *testing.T) {
	prom := newFakeProm(t)
	var series []mser
	for i := 0; i < 15; i++ {
		series = append(series, mser{map[string]string{"pod": fmt.Sprintf("p%02d", i), "namespace": "shop", "secret": "x"}, []float64{1, float64(i + 1), 2}})
	}
	prom.handler = func(w http.ResponseWriter, r *http.Request) { writeMatrix(w, series) }
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", nil)
	res, ev := runMetrics(tb, mq("pod_memory", "shop", "", "", "", "1h"))
	if res.IsError || ev.Note != "15 series" {
		t.Fatalf("%+v %s", ev, res.Content)
	}
	if strings.Count(res.Content, "\np") != 10 || !strings.Contains(res.Content, "15 series; showing the 10 with the highest maximum") {
		t.Errorf("series cap:\n%s", res.Content)
	}
	if !strings.Contains(res.Content, "pod=p14:") || strings.Contains(res.Content, "pod=p00:") {
		t.Errorf("not the top ones:\n%s", res.Content)
	}
	if strings.Contains(res.Content, "namespace=shop") || strings.Contains(res.Content, "secret=") {
		t.Errorf("irrelevant labels shown:\n%s", res.Content)
	}
}

func TestMetricsSummaryStats(t *testing.T) {
	s := statOf(promSeries{Labels: map[string]string{"pod": "a"}, Points: []promPoint{{0, 1}, {60, 2}, {120, 3}, {180, 4}, {240, 5}, {300, 6}}}, []string{"pod"})
	if s.min != 1 || s.max != 6 || s.avg != 3.5 || s.last != 6 || s.trend != "rising" {
		t.Errorf("%+v", s)
	}
	for _, c := range []struct {
		v    []float64
		want string
	}{
		{[]float64{5, 5, 5, 5, 5, 5}, "flat"},
		{[]float64{0, 0, 0, 0, 0, 0}, "flat"},
		{[]float64{6, 5, 4, 3, 2, 1}, "falling"},
		{[]float64{100, 101, 100, 99, 100, 101}, "flat"},
		{[]float64{1, 2}, "flat"},
	} {
		if got := trendOf(c.v); got != c.want {
			t.Errorf("trend %v = %s, want %s", c.v, got, c.want)
		}
	}
	for v, want := range map[string]string{"1536": "1.5 KiB", "0": "0 B", "1073741824": "1 GiB"} {
		var f float64
		fmt.Sscan(v, &f)
		if got := humanBytes(f); got != want {
			t.Errorf("humanBytes(%s) = %s, want %s", v, got, want)
		}
	}
}

func TestMetricsResultSizeIsCapped(t *testing.T) {
	prom := newFakeProm(t)
	long := strings.Repeat("x", 70)
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		var series []mser
		for i := 0; i < 200; i++ {
			series = append(series, mser{map[string]string{"pod": long + fmt.Sprint(i), "container": long}, []float64{1, 2, 3}})
		}
		writeMatrix(w, series)
	}
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", nil)
	res, _ := runMetrics(tb, mq("container_cpu_throttling", "shop", "", "", "", "1h"))
	if res.IsError || len(res.Content) > MaxToolResultBytes {
		t.Fatalf("size %d, error %v", len(res.Content), res.IsError)
	}
}

func TestMetricsNoDataSaysSo(t *testing.T) {
	prom := newFakeProm(t)
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", nil)
	res, ev := runMetrics(tb, mq("pod_oom_kills", "shop", "", "", "", "24h"))
	if res.IsError || ev.Note != "no data" || !strings.Contains(res.Content, "No series matched") || !strings.Contains(res.Content, "not that the value is zero") {
		t.Fatalf("%+v %s", ev, res.Content)
	}
	if len(prom.requests()) != 2 {
		t.Errorf("pod_oom_kills asks two questions, got %d", len(prom.requests()))
	}
}

func TestMetricsResultGoesThroughTheSecretFilter(t *testing.T) {
	prom := newFakeProm(t)
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		writeMatrix(w, []mser{{map[string]string{"pod": fakeKey("AKIA", "IOSFODNN7EXAMPLE")}, []float64{1, 2, 3}}})
	}
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", nil)
	res, _ := runMetrics(tb, mq("pod_memory", "shop", "", "", "", "1h"))
	if strings.Contains(res.Content, fakeKey("AKIA", "IOSFODNN7EXAMPLE")) {
		t.Errorf("secret passed the filter:\n%s", res.Content)
	}
}

func TestMetricsWithoutPrometheusIsRefused(t *testing.T) {
	tb := NewToolbox(&fakeReader{}, true)
	res, ev := runMetrics(tb, mq("pod_cpu", "shop", "", "", "", "1h"))
	if !res.IsError || ev.Note != "disabled" {
		t.Fatalf("%+v", ev)
	}
}

// ---- errors, credentials, redirects, address policy ----

func TestMetricsErrorsAreExplainedWithoutSecrets(t *testing.T) {
	const secret = "s3cr3t-token-value"
	prom := newFakeProm(t)
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, secret, nil)
	for name, h := range map[string]struct {
		fn   func(w http.ResponseWriter, r *http.Request)
		want string
	}{
		"auth":     {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(401) }, "refused the credentials"},
		"overload": {func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(503) }, "HTTP 503"},
		"bad_query": {func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(422)
			fmt.Fprint(w, `{"status":"error","error":"query processing would load too many samples `+secret+`"}`)
		}, "too many samples"},
		"html": {func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "<html>login</html>") }, "not from a Prometheus"},
		"status": {func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"status":"error","errorType":"timeout","error":"boom"}`)
		}, "boom"},
		"vector": {func(w http.ResponseWriter, r *http.Request) {
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
		}, "did not return a matrix"},
	} {
		prom.handler = h.fn
		res, ev := runMetrics(tb, mq("pod_cpu", "shop", "", "", "", "1h"))
		if !res.IsError || ev.State != "error" || !strings.Contains(res.Content, h.want) {
			t.Errorf("%s: %+v %s", name, ev, res.Content)
		}
		if strings.Contains(res.Content, secret) || strings.Contains(res.Content, prom.srv.URL) {
			t.Errorf("%s: the result holds the secret or the URL: %s", name, res.Content)
		}
	}
	if got := prom.requests()[0].auth; got != "Bearer "+secret {
		t.Errorf("authorization: %q", got)
	}
}

func TestMetricsTimeout(t *testing.T) {
	prom := newFakeProm(t)
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(3 * time.Second):
		}
	}
	pc := testPromConfig(prom.srv.URL)
	pc.timeout = 150 * time.Millisecond
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", pc)
	start := time.Now()
	res, ev := runMetrics(tb, mq("pod_cpu", "shop", "", "", "", "1h"))
	if !res.IsError || ev.Note != "metrics timeout" || !strings.Contains(res.Content, "did not answer within") || time.Since(start) > 2*time.Second {
		t.Fatalf("%+v %s (%s)", ev, res.Content, time.Since(start))
	}
}

func TestBasicAuthHeader(t *testing.T) {
	pc := &PrometheusConfig{URL: "http://x", Auth: PrometheusAuth{Type: PromAuthBasic, Username: "ops"}}
	if err := pc.check(); err != nil {
		t.Fatal(err)
	}
	if got := pc.authHeader("pw"); got != "Basic b3BzOnB3" {
		t.Errorf("basic: %s", got)
	}
	if got := (&PrometheusConfig{Auth: PrometheusAuth{Type: PromAuthNone}}).authHeader("x"); got != "" {
		t.Errorf("none: %s", got)
	}
}

func TestPrometheusDoesNotFollowRedirects(t *testing.T) {
	other := newFakeProm(t)
	prom := newFakeProm(t)
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.srv.URL+"/api/v1/query_range", http.StatusFound)
	}
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "tok", nil)
	res, _ := runMetrics(tb, mq("pod_cpu", "shop", "", "", "", "1h"))
	if !res.IsError || !strings.Contains(res.Content, "redirect") || len(other.requests()) != 0 {
		t.Fatalf("followed a redirect: %s (%d hits)", res.Content, len(other.requests()))
	}
}

func TestPrometheusAddressPolicy(t *testing.T) {
	prom := newFakeProm(t) // on 127.0.0.1
	pc := testPromConfig(prom.srv.URL)
	// A strict policy (no loopback) refuses it at the dial, so nothing is sent.
	cl, err := newPromClient(&netguard.Policy{}, pc, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, perr := cl.QueryRange(context.Background(), "up", time.Now().Add(-time.Hour), time.Now(), time.Minute)
	if perr == nil || perr.Kind != "policy" || len(prom.requests()) != 0 {
		t.Fatalf("%+v (%d requests)", perr, len(prom.requests()))
	}
	// The metadata service is refused whatever the policy says.
	meta := testPromConfig("http://169.254.169.254")
	cl, _ = newPromClient(&netguard.Policy{AllowLoopback: true, Allow: nil}, meta, "", nil)
	if _, perr := cl.QueryRange(context.Background(), "up", time.Now().Add(-time.Hour), time.Now(), time.Minute); perr == nil || perr.Kind != "policy" {
		t.Fatalf("metadata: %+v", perr)
	}
}

// ---- configuration ----

func TestPrometheusConfigValidation(t *testing.T) {
	for _, c := range []struct {
		name string
		p    PrometheusConfig
		ok   bool
	}{
		{"http", PrometheusConfig{URL: "http://prometheus.monitoring:9090"}, true},
		{"https path", PrometheusConfig{URL: "https://prom.example.com/prometheus/"}, true},
		{"empty", PrometheusConfig{}, false},
		{"ftp", PrometheusConfig{URL: "ftp://x"}, false},
		{"file", PrometheusConfig{URL: "file:///etc/passwd"}, false},
		{"no scheme", PrometheusConfig{URL: "prometheus:9090"}, false},
		{"creds", PrometheusConfig{URL: "http://u:p@x"}, false},
		{"query", PrometheusConfig{URL: "http://x/?a=b"}, false},
		{"fragment", PrometheusConfig{URL: "http://x/#a"}, false},
		{"no host", PrometheusConfig{URL: "http:///x"}, false},
		{"auth type", PrometheusConfig{URL: "http://x", Auth: PrometheusAuth{Type: "digest"}}, false},
		{"basic needs user", PrometheusConfig{URL: "http://x", Auth: PrometheusAuth{Type: PromAuthBasic}}, false},
		{"basic colon", PrometheusConfig{URL: "http://x", Auth: PrometheusAuth{Type: PromAuthBasic, Username: "a:b"}}, false},
		{"user without basic", PrometheusConfig{URL: "http://x", Auth: PrometheusAuth{Type: PromAuthBearer, Username: "a"}}, false},
		{"timeout", PrometheusConfig{URL: "http://x", Timeout: "30s"}, true},
		{"timeout long", PrometheusConfig{URL: "http://x", Timeout: "5m"}, false},
		{"timeout short", PrometheusConfig{URL: "http://x", Timeout: "10ms"}, false},
		{"timeout junk", PrometheusConfig{URL: "http://x", Timeout: "soon"}, false},
		{"bad CA", PrometheusConfig{URL: "https://x", CAPEM: "not a certificate"}, false},
		{"both CA", PrometheusConfig{URL: "https://x", CAPEM: "x", CAFile: "/ca"}, false},
	} {
		p := c.p
		if err := p.check(); (err == nil) != c.ok {
			t.Errorf("%s: %v", c.name, err)
		}
	}
	p := PrometheusConfig{URL: "http://x:9090///"}
	if err := p.check(); err != nil || p.URL != "http://x:9090" || p.Timeout != "10s" || p.Auth.Type != PromAuthNone {
		t.Errorf("defaults: %+v %v", p, err)
	}
}

func TestPrometheusInTheFileConfiguration(t *testing.T) {
	read := func(name string) ([]byte, error) {
		if name == "/run/prom/token" {
			return []byte("file-token\n"), nil
		}
		return nil, fmt.Errorf("open %s: no such file", name)
	}
	parse := func(metrics string) (*Config, error) {
		return ParseConfig([]byte("providers:\n  - {id: p, type: openai, models: [{id: m}]}\nmetrics:\n"+metrics), func(k string) string {
			if k == "PROM_TOKEN" {
				return "env-token"
			}
			return ""
		}, read)
	}
	c, err := parse("  prometheus:\n    url: http://prom:9090\n    auth: {type: bearer, secretFile: /run/prom/token}\n    allowRawPromQL: true\n")
	if err != nil {
		t.Fatal(err)
	}
	if p := c.Prom(); p.secret != "file-token" || !p.AllowRawPromQL || p.Auth.SecretFile != "" {
		t.Errorf("%+v", p)
	}
	// The secret never appears in what the console is shown.
	b, _ := json.Marshal(c.Doc())
	if strings.Contains(string(b), "file-token") || strings.Contains(string(b), "/run/prom") {
		t.Errorf("document: %s", b)
	}
	if c, err = parse("  prometheus:\n    url: http://prom:9090\n    auth: {type: basic, username: ops, secretEnv: PROM_TOKEN}\n"); err != nil || c.Prom().secret != "env-token" {
		t.Errorf("env: %v", err)
	}
	for name, m := range map[string]string{
		"missing secret":  "  prometheus:\n    url: http://prom:9090\n    auth: {type: bearer}\n",
		"missing file":    "  prometheus:\n    url: http://prom:9090\n    auth: {type: bearer, secretFile: /nope}\n",
		"unset env":       "  prometheus:\n    url: http://prom:9090\n    auth: {type: bearer, secretEnv: NOPE}\n",
		"both":            "  prometheus:\n    url: http://prom:9090\n    auth: {type: bearer, secretEnv: PROM_TOKEN, secretFile: /run/prom/token}\n",
		"secret w/o auth": "  prometheus:\n    url: http://prom:9090\n    auth: {secretEnv: PROM_TOKEN}\n",
		"unknown field":   "  prometheus:\n    url: http://prom:9090\n    password: x\n",
		"bad url":         "  prometheus:\n    url: gopher://prom\n",
	} {
		if _, err := parse(m); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

// ---- the admin side: secret storage and masking ----

const promDocJSON = `{"providers":[{"id":"p","type":"openai","baseURL":"http://llm:1/v1","allowInsecure":true,"models":[{"id":"m"}]}],
"metrics":{"prometheus":{"url":"http://prom:9090","authType":"bearer","username":"","caPEM":"","insecureSkipTLSVerify":false,"timeout":"10s","allowRawPromQL":false}}}`

func TestMetricsSecretIsStoredSealedAndNeverShown(t *testing.T) {
	const secret = "tok-1234567890-very-secret"
	e := newAdminEnv(t, nil)
	e.put(promDocJSON)
	ctx := context.Background()
	if v := e.adm.View(ctx); v.MetricsSecret != SourceNone || v.Config.Metrics.Prometheus == nil || v.Config.Metrics.Prometheus.URL != "http://prom:9090" {
		t.Fatalf("view: %+v", v)
	}
	if err := e.adm.SetMetricsSecret(ctx, secret); err != nil {
		t.Fatal(err)
	}
	v := e.adm.View(ctx)
	if v.MetricsSecret != SourceWeb {
		t.Errorf("source: %q", v.MetricsSecret)
	}
	b, _ := json.Marshal(v)
	if strings.Contains(string(b), secret) {
		t.Fatalf("the view holds the secret: %s", b)
	}
	snap, _ := e.b.Load(ctx)
	if raw := snap.Data[entryPromSecret]; len(raw) == 0 || strings.Contains(string(raw), secret) {
		t.Errorf("stored in the clear: %q", raw)
	}
	for name, raw := range snap.Data {
		if strings.Contains(string(raw), secret) {
			t.Errorf("entry %s holds the secret", name)
		}
	}
	if got := e.svc.state().promSecret.key; got != secret {
		t.Errorf("the service does not use it")
	}
	if strings.Contains(e.log(), secret) {
		t.Errorf("log: %s", e.log())
	}
	// A secret needs a Prometheus that wants one.
	e.put(`{"providers":[{"id":"p","type":"openai","baseURL":"http://llm:1/v1","allowInsecure":true,"models":[{"id":"m"}]}],"metrics":{"prometheus":{"url":"http://prom:9090","authType":"none"}}}`)
	snap, _ = e.b.Load(ctx)
	if _, has := snap.Data[entryPromSecret]; has {
		t.Error("the secret stays when authentication is switched off")
	}
	if err := e.adm.SetMetricsSecret(ctx, secret); err == nil {
		t.Error("a secret was stored for a Prometheus without authentication")
	}
}

func TestMetricsSecretFollowsItsServer(t *testing.T) {
	ctx := context.Background()
	e := newAdminEnv(t, nil)
	e.put(promDocJSON)
	if err := e.adm.SetMetricsSecret(ctx, "tok-1234567890"); err != nil {
		t.Fatal(err)
	}
	// Saving the same server again keeps it (also with another timeout).
	e.put(strings.Replace(promDocJSON, `"timeout":"10s"`, `"timeout":"20s"`, 1))
	if !slices.Contains(e.entries(), entryPromSecret) {
		t.Fatal("the secret was dropped by an unrelated change")
	}
	// Another URL: the secret is deleted, so it is never sent there.
	d, _ := DecodeDoc([]byte(strings.Replace(promDocJSON, "http://prom:9090", "http://evil.example:9090", 1)))
	_, clears, err := e.adm.PutConfig(ctx, d)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(e.entries(), entryPromSecret) || len(clears) != 1 || !clears[0].Metrics {
		t.Fatalf("entries %v, clears %+v", e.entries(), clears)
	}
	if v := e.adm.View(ctx); v.MetricsSecret != SourceNone {
		t.Errorf("source %q", v.MetricsSecret)
	}
	// Same for another authentication type.
	e.put(promDocJSON)
	if err := e.adm.SetMetricsSecret(ctx, "tok-1234567890"); err != nil {
		t.Fatal(err)
	}
	e.put(strings.Replace(promDocJSON, `"authType":"bearer","username":""`, `"authType":"basic","username":"ops"`, 1))
	if slices.Contains(e.entries(), entryPromSecret) {
		t.Error("a bearer token became a basic password")
	}
	// A deleted secret.
	if err := e.adm.SetMetricsSecret(ctx, "tok-1234567890"); err != nil {
		t.Fatal(err)
	}
	if err := e.adm.DeleteMetricsSecret(ctx); err != nil || slices.Contains(e.allEntries(), entryPromSecret) || slices.Contains(e.allEntries(), bindEntry(entryPromSecret)) {
		t.Fatalf("%v %v", err, e.allEntries())
	}
	for _, bad := range []string{"", "has\nnewline", strings.Repeat("a", MaxKeyLen+1)} {
		if err := e.adm.SetMetricsSecret(ctx, bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

// A stored secret is also bound to how the connection is trusted and to the
// user name: a change of the extra CA, of the certificate check or of the user
// deletes it, like a change of the URL.
func TestMetricsSecretFollowsTrustAndUser(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test ca"}, NotBefore: time.Now().Add(-time.Hour),
		NotAfter: time.Now().Add(time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caPEM := strings.ReplaceAll(string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})), "\n", `\n`)
	basic := func(user, ca string, insecure bool) string {
		return fmt.Sprintf(`{"providers":[{"id":"p","type":"openai","baseURL":"http://llm:1/v1","allowInsecure":true,"models":[{"id":"m"}]}],
"metrics":{"prometheus":{"url":"https://prom:9090","authType":"basic","username":%q,"caPEM":"%s","insecureSkipTLSVerify":%v,"timeout":"10s"}}}`, user, ca, insecure)
	}
	ctx := context.Background()
	for name, changed := range map[string]string{
		"another user":                 basic("ops2", "", false),
		"an extra CA":                  basic("ops", caPEM, false),
		"the certificate check is off": basic("ops", "", true),
	} {
		e := newAdminEnv(t, nil)
		e.put(basic("ops", "", false))
		if err := e.adm.SetMetricsSecret(ctx, "pw-1234567890"); err != nil {
			t.Fatal(err)
		}
		// The same server again, with another timeout, keeps it.
		e.put(strings.Replace(basic("ops", "", false), `"10s"`, `"20s"`, 1))
		if !slices.Contains(e.entries(), entryPromSecret) {
			t.Fatalf("%s: the secret was dropped by an unrelated change", name)
		}
		d, err := DecodeDoc([]byte(changed))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		_, clears, err := e.adm.PutConfig(ctx, d)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if slices.Contains(e.entries(), entryPromSecret) || len(clears) != 1 || !clears[0].Metrics {
			t.Errorf("%s: entries %v, clears %+v", name, e.entries(), clears)
		}
		if v := e.adm.View(ctx); v.MetricsSecret != SourceNone {
			t.Errorf("%s: source %q", name, v.MetricsSecret)
		}
	}
	// A secret bound to the old fingerprint (URL and type only) is not used.
	e := newAdminEnv(t, nil)
	e.put(basic("ops", "", false))
	pc := e.svc.state().cfg.Prom()
	if err := e.adm.store.setPromSecret(ctx, "pw-1234567890", bindFP("prometheus", strings.ToLower(pc.URL), false)+"/"+pc.Auth.Type); err != nil {
		t.Fatal(err)
	}
	if err := e.adm.Reload(ctx); err != nil {
		t.Fatal(err)
	}
	if got := e.svc.state().promSecret.key; got != "" {
		t.Errorf("a secret bound to a weaker fingerprint is used")
	}
	// The check of a Prometheus does not send the stored secret to one that
	// trusts another CA.
	if err := e.adm.SetMetricsSecret(ctx, "pw-1234567890"); err != nil {
		t.Fatal(err)
	}
	same := MetricsCheck{URL: "https://prom:9090", AuthType: PromAuthBasic, Username: "ops"}
	other := same
	other.CAPEM = strings.ReplaceAll(caPEM, `\n`, "\n")
	if !e.adm.MetricsUsesStored(same) || e.adm.MetricsUsesStored(other) {
		t.Errorf("stored secret used for: same %v, other CA %v", e.adm.MetricsUsesStored(same), e.adm.MetricsUsesStored(other))
	}
}

func TestMetricsCheck(t *testing.T) {
	const secret = "check-secret-1234"
	prom := newFakeProm(t)
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+secret {
			w.WriteHeader(401)
			return
		}
		if r.URL.Path == "/api/v1/status/buildinfo" {
			fmt.Fprint(w, `{"status":"success","data":{"version":"2.54.1"}}`)
			return
		}
		w.WriteHeader(404)
	}
	e := newAdminEnv(t, nil)
	ctx := context.Background()
	q := MetricsCheck{URL: prom.srv.URL, AuthType: PromAuthBearer, Secret: secret}
	res, err := e.adm.CheckMetrics(ctx, q)
	if err != nil || !res.OK || res.Version != "2.54.1" {
		t.Fatalf("%+v %v", res, err)
	}
	// A wrong secret says so and does not echo it.
	q.Secret = "wrong-secret-1234"
	res, err = e.adm.CheckMetrics(ctx, q)
	if err != nil || res.OK || !strings.Contains(res.Error, "refused the credentials") || strings.Contains(res.Error, q.Secret) {
		t.Fatalf("%+v %v", res, err)
	}
	// No secret anywhere.
	q.Secret = ""
	if res, _ = e.adm.CheckMetrics(ctx, q); res.OK || !strings.Contains(res.Error, "no secret") {
		t.Errorf("%+v", res)
	}
	// An invalid request is invalid, not a failed check.
	for _, bad := range []MetricsCheck{{URL: "ftp://x"}, {URL: ""}, {URL: "http://x", AuthType: "x"}, {URL: "http://x", Timeout: "1h"}} {
		_, err := e.adm.CheckMetrics(ctx, bad)
		me, ok := err.(*ModelsError)
		if !ok || !me.Invalid {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	// A server without build info answers the trivial query instead.
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v1/query" && r.URL.Query().Get("query") == "vector(1)" {
			fmt.Fprint(w, `{"status":"success","data":{"resultType":"vector","result":[]}}`)
			return
		}
		w.WriteHeader(404)
	}
	if res, err = e.adm.CheckMetrics(ctx, MetricsCheck{URL: prom.srv.URL}); err != nil || !res.OK || res.Version != "" {
		t.Fatalf("%+v %v", res, err)
	}
}

func TestMetricsCheckUsesTheStoredSecretOnlyForItsServer(t *testing.T) {
	const secret = "stored-secret-1234"
	prom := newFakeProm(t)
	e := newAdminEnv(t, nil)
	ctx := context.Background()
	e.put(strings.Replace(promDocJSON, "http://prom:9090", prom.srv.URL, 1))
	if err := e.adm.SetMetricsSecret(ctx, secret); err != nil {
		t.Fatal(err)
	}
	same := MetricsCheck{URL: prom.srv.URL, AuthType: PromAuthBearer}
	if !e.adm.MetricsUsesStored(same) {
		t.Error("not recognised as using the stored secret")
	}
	if res, _ := e.adm.CheckMetrics(ctx, same); !res.OK {
		t.Fatalf("%+v", res)
	}
	if got := prom.requests()[0].auth; got != "Bearer "+secret {
		t.Errorf("stored secret not sent: %q", got)
	}
	other := newFakeProm(t)
	elsewhere := MetricsCheck{URL: other.srv.URL, AuthType: PromAuthBearer}
	if e.adm.MetricsUsesStored(elsewhere) {
		t.Error("another server counts as the stored one")
	}
	if res, _ := e.adm.CheckMetrics(ctx, elsewhere); res.OK || len(other.requests()) != 0 {
		t.Errorf("the stored secret went to another server: %+v", other.requests())
	}
	if e.adm.MetricsUsesStored(MetricsCheck{URL: prom.srv.URL, AuthType: PromAuthBearer, Secret: "typed-secret-1"}) {
		t.Error("a typed secret counts as the stored one")
	}
}

// ---- the whole turn ----

func promEnv(t *testing.T, prom *fakeProm, raw bool) *env {
	return newEnv(t, func(c *Config, o *Options) {
		pc := testPromConfig(prom.srv.URL)
		pc.AllowRawPromQL = raw
		c.Metrics.Prometheus = pc
	})
}

func TestTurnOffersAndRunsTheMetricsTool(t *testing.T) {
	prom := newFakeProm(t)
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		writeMatrix(w, []mser{{map[string]string{"pod": "web-1"}, []float64{10, 20, 30}}})
	}
	e := promEnv(t, prom, false)
	e.script(
		stepCalls("", mkCall("c1", ToolQueryMetrics, mq("pod_memory", "shop", "web", "", "", "1h"))),
		stepText("It grew."),
	)
	evs := e.ask(idAlice, "", "is web leaking memory?")
	wantShape(t, evs, "conv tool:query_metrics:start tool:query_metrics:ok text done:answer")
	if tool := evs[2].Tool; tool.Target != "metrics pod_memory in shop/web 1h" || tool.Note != "1 series" {
		t.Errorf("%+v", tool)
	}
	if !slices.ContainsFunc(e.prov.req(0).Tools, func(d ToolDef) bool { return d.Name == ToolQueryMetrics }) {
		t.Error("the tool was not offered")
	}
	h := e.prov.req(1).Messages
	res := h[len(h)-1].ToolResults[0].Content
	if !strings.HasPrefix(res, toolDataOpen) || !strings.Contains(res, "pod=web-1") || !strings.Contains(res, "rising") {
		t.Errorf("result: %s", res)
	}
}

func TestMetricsCallsCountTowardTheToolLimit(t *testing.T) {
	prom := newFakeProm(t)
	e := promEnv(t, prom, false)
	e.cfg.Limits.ToolCallsPerTurn = 2
	call := mkCall("c1", ToolQueryMetrics, mq("pod_cpu", "shop", "", "", "", "1h"))
	e.script(
		stepCalls("", call, mkCall("c2", ToolQueryMetrics, mq("pod_memory", "shop", "", "", "", "1h")), mkCall("c3", ToolQueryMetrics, mq("namespace_cpu", "shop", "", "", "", "1h"))),
		stepText("done"),
	)
	e.ask(idAlice, "", "all of it")
	if n := len(prom.requests()); n != 2 {
		t.Fatalf("%d queries ran with a limit of 2 tool calls", n)
	}
}

func TestTurnWithoutPrometheusDoesNotOfferTheTool(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("hi"))
	e.ask(idAlice, "", "hello")
	if slices.ContainsFunc(e.prov.req(0).Tools, func(d ToolDef) bool { return d.Name == ToolQueryMetrics }) {
		t.Error("offered without a Prometheus")
	}
}

func TestTurnOnARemoteClusterDoesNotOfferTheTool(t *testing.T) {
	prom := newFakeProm(t)
	e := promEnv(t, prom, false)
	e.script(stepText("hi"))
	id := idAlice
	id.Cluster = "prod-eu"
	e.ask(id, "", "hello")
	if slices.ContainsFunc(e.prov.req(0).Tools, func(d ToolDef) bool { return d.Name == ToolQueryMetrics }) {
		t.Error("offered for a cluster Prometheus does not describe")
	}
}

func TestTurnRawPromQLIsAuditedAndAdminOnly(t *testing.T) {
	prom := newFakeProm(t)
	e := promEnv(t, prom, true)
	rawCall := func(q string) ToolCall {
		b, _ := json.Marshal(map[string]string{"template": "raw", "namespace": "", "pod": "", "container": "", "node": "", "range": "1h", "promql": q})
		return mkCall("c1", ToolQueryMetrics, string(b))
	}
	editor := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	e.script(stepCalls("", rawCall("up")), stepText("no"))
	e.ask(editor, "", "raw please")
	if n := len(prom.requests()); n != 0 {
		t.Fatalf("an editor ran raw PromQL (%d requests)", n)
	}
	ev := e.auditOf(audit.AIMetricsRaw)
	if len(ev) != 1 || ev[0].Outcome != audit.Denied || !strings.Contains(ev[0].Detail, "promql=up") {
		t.Fatalf("audit: %+v", ev)
	}
	admin := kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}
	e.script(stepCalls("", rawCall("up")), stepText("ok"))
	e.ask(admin, "", "raw please")
	if n := len(prom.requests()); n != 1 {
		t.Fatalf("requests: %d", n)
	}
	if ev := e.auditOf(audit.AIMetricsRaw); len(ev) != 2 || ev[1].Outcome != audit.Success || ev[1].User != "root" {
		t.Fatalf("audit: %+v", ev)
	}
}

func TestMetricsCallTimeoutRespectsPromTimeout(t *testing.T) {
	prom := newFakeProm(t)
	var seenRem time.Duration
	fr := &fakeReader{canList: func(ctx context.Context, _ kube.GVR, _ string) error {
		dl, ok := ctx.Deadline()
		if !ok {
			t.Fatal("missing deadline on query_metrics context")
		}
		seenRem = time.Until(dl)
		return nil
	}}
	pc := testPromConfig(prom.srv.URL)
	pc.Timeout = "45s"
	if err := pc.check(); err != nil {
		t.Fatal(err)
	}
	tb, _ := metricsBox(t, fr, prom, false, false, "", pc)
	res, _ := runMetrics(tb, mq("pod_oom_kills", "shop", "", "", "", "1h"))
	if res.IsError {
		t.Fatalf("unexpected error: %s", res.Content)
	}
	// pod_oom_kills runs 2 queries with a 45s per-query timeout -> needs > 90s,
	// must NOT be cut off at callTimeout (20s).
	if seenRem < 85*time.Second || seenRem > 3*time.Minute+time.Second {
		t.Fatalf("query_metrics context deadline = %s, want ~95s (bounded at <= 3m)", seenRem)
	}

	// Table check for computed deadline across query counts and bounds.
	for _, tc := range []struct {
		name        string
		base, promT time.Duration
		queries     int
		want        time.Duration
	}{
		{"default 10s x1 keeps callTimeout", callTimeout, 10 * time.Second, 1, callTimeout},
		{"default 10s x2 exceeds callTimeout", callTimeout, 10 * time.Second, 2, 25 * time.Second},
		{"45s x1", callTimeout, 45 * time.Second, 1, 50 * time.Second},
		{"45s x2", callTimeout, 45 * time.Second, 2, 95 * time.Second},
		{"60s x2", callTimeout, 60 * time.Second, 2, 125 * time.Second},
		{"60s x3 capped at 3m", callTimeout, 60 * time.Second, 3, maxMetricsCallTimeout},
		{"zero promTimeout defaults to 10s", callTimeout, 0, 2, 25 * time.Second},
	} {
		if got := metricsCallTimeout(tc.base, tc.promT, tc.queries); got != tc.want {
			t.Errorf("%s: metricsCallTimeout = %s, want %s", tc.name, got, tc.want)
		}
	}
	// Non-metrics tool keeps base timeout; raw PromQL uses 1 query.
	if got := tb.callTimeoutFor(ToolList, args{}); got != callTimeout {
		t.Errorf("non-metrics callTimeoutFor = %s, want %s", got, callTimeout)
	}
	if got := tb.callTimeoutFor(ToolQueryMetrics, args{Template: metricsRaw}); got != 50*time.Second {
		t.Errorf("raw query_metrics callTimeoutFor = %s, want 50s", got)
	}
}

func TestBrokenMetricsSourceNotifiesModel(t *testing.T) {
	cfg := &Config{
		Providers: []ProviderConfig{{
			ID: "p", Type: "openai", BaseURL: "http://127.0.0.1",
			Models: []ModelConfig{{ID: "m"}},
		}},
		Metrics: MetricsConfig{Prometheus: &PrometheusConfig{
			URL:   "http://127.0.0.1:9090",
			Auth:  PrometheusAuth{Type: PromAuthNone},
			CAPEM: "not-a-pem",
		}},
	}
	prov := &fakeProv{t: t, steps: []provStep{stepText("metrics are unavailable"), stepText("web ok")}}
	svc, err := NewService(Options{
		Config:      cfg,
		Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
		NewProvider: func(*ProviderConfig) (Provider, error) { return prov, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	// 1. Service chat turn: query_metrics omitted, system note includes scrubbed reason.
	ans := svc.AskService(context.Background(), ServiceQuestion{
		Identity: idAlice, Reader: &fakeReader{}, Model: "p/m", Text: "show memory trend",
	})
	if ans.Text != "metrics are unavailable" {
		t.Fatalf("answer: %+v", ans)
	}
	req := prov.req(0)
	if slices.ContainsFunc(req.Tools, func(d ToolDef) bool { return d.Name == ToolQueryMetrics }) {
		t.Error("query_metrics must not be offered when the client cannot be built")
	}
	combined := strings.ToLower(req.System + "\n" + req.Messages[0].Text)
	if !strings.Contains(combined, "unavailable") || !strings.Contains(combined, "not valid pem") {
		t.Fatalf("model was not told that the metrics source is configured but unavailable:\nsystem=%q\nmsg=%q", req.System, req.Messages[0].Text)
	}

	// 2. Web UI turn: same unavailable note, query_metrics still omitted.
	raw, _ := json.Marshal(ClientTurn{Model: "p/m", Kind: TurnAsk, Text: "check cpu trend"})
	svc.Turn(context.Background(), idAlice, netip.Addr{}, raw, func(Event) bool { return true })
	reqWeb := prov.req(1)
	if slices.ContainsFunc(reqWeb.Tools, func(d ToolDef) bool { return d.Name == ToolQueryMetrics }) {
		t.Error("web turn offered query_metrics for broken source")
	}
	if !strings.Contains(strings.ToLower(reqWeb.System), "unavailable") || !strings.Contains(strings.ToLower(reqWeb.System), "not valid pem") {
		t.Fatalf("web turn missing unavailable note: %q", reqWeb.System)
	}

	// 3. Per-cluster broken source via SetPromSourceStatus scrubs URLs with credentials;
	//    unconfigured remote cluster adds no note at all.
	prov2 := &fakeProv{t: t, steps: []provStep{stepText("remote broken"), stepText("remote none")}}
	svc2, err := NewService(Options{
		Config: &Config{Providers: cfg.Providers},
		Reader: func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
		NewProvider: func(*ProviderConfig) (Provider, error) {
			return prov2, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc2.Close()
	svc2.SetPromSourceStatus(func(cluster string) (*PromEndpoint, string) {
		if cluster == "prod" {
			return nil, "cannot connect to https://ops:s3cr3tpass@prom.internal:9090/api?token=tok1234567890123456: no secret is stored"
		}
		return nil, ""
	})
	prodID := idAlice
	prodID.Cluster = "prod"
	svc2.AskService(context.Background(), ServiceQuestion{
		Identity: prodID, Reader: &fakeReader{}, Model: "p/m", Text: "why slow?",
	})
	reqProd := prov2.req(0)
	if slices.ContainsFunc(reqProd.Tools, func(d ToolDef) bool { return d.Name == ToolQueryMetrics }) {
		t.Error("query_metrics offered for broken per-cluster source")
	}
	for _, leak := range []string{"s3cr3tpass", "ops:", "tok1234567890123456", "prom.internal"} {
		if strings.Contains(reqProd.System, leak) {
			t.Errorf("credential/URL leaked in unavailable note (%q): %q", leak, reqProd.System)
		}
	}
	if !strings.Contains(reqProd.System, "no secret is stored") || !strings.Contains(strings.ToLower(reqProd.System), "unavailable") {
		t.Errorf("missing scrubbed reason in system prompt: %q", reqProd.System)
	}

	otherID := idAlice
	otherID.Cluster = "unconfigured"
	svc2.AskService(context.Background(), ServiceQuestion{
		Identity: otherID, Reader: &fakeReader{}, Model: "p/m", Text: "hello",
	})
	if got := prov2.req(1).System; got != systemPromptFor(LangAuto, false) {
		t.Errorf("unconfigured cluster modified system prompt: %q", got)
	}
}
