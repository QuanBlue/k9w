package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

func runExternal(tb *Toolbox, kv ...string) (ToolResult, ToolEvent) {
	in := map[string]string{"op": "", "search": "", "namespace": "", "instance": "", "job": "", "metric": "", "range": "1h"}
	for i := 0; i < len(kv); i += 2 {
		in[kv[i]] = kv[i+1]
	}
	b, _ := json.Marshal(in)
	return tb.Run(context.Background(), ToolCall{ID: "x1", Name: ToolQueryExternal, Input: b})
}

// writeVector answers an instant query.
func writeVector(w http.ResponseWriter, series []map[string]string) {
	res := []any{}
	for _, l := range series {
		res = append(res, map[string]any{"metric": l, "value": []any{time.Now().Unix(), "1"}})
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "data": map[string]any{"resultType": "vector", "result": res}})
}

// serve answers "up" with the series (instant and range) and all else with nothing.
func serveUp(prom *fakeProm, up []mser) {
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		isUp := strings.Contains(r.URL.Query().Get("query"), "up{") || strings.Contains(r.URL.Query().Get("query"), "(up[")
		if strings.HasSuffix(r.URL.Path, "/query") {
			var v []map[string]string
			for _, s := range up {
				if isUp {
					v = append(v, s.labels)
				}
			}
			writeVector(w, v)
			return
		}
		if isUp {
			writeMatrix(w, up)
			return
		}
		writeMatrix(w, nil)
	}
}

func canOnly(allowed ...string) *fakeReader {
	return &fakeReader{canList: func(_ context.Context, g kube.GVR, ns string) error {
		if slices.Contains(allowed, g.Resource+"/"+ns) {
			return nil
		}
		return &kube.StatusError{Code: 403, Reason: "Forbidden"}
	}}
}

var extUp = []mser{
	{map[string]string{"__name__": "up", "job": "node", "instance": "10.0.0.9:9100", "node": "other-vm"}, []float64{1, 1, 1}},
	{map[string]string{"__name__": "up", "job": "mongodb", "instance": "10.129.0.41:9216", "node": "mongodb-01"}, []float64{1, 1, 0, 0}},
	{map[string]string{"__name__": "up", "job": "ex", "instance": "10.1.1.1:80", "namespace": "secret-ns", "pod": "mongodb-01-0"}, []float64{1, 1}},
}

func TestExternalTargets(t *testing.T) {
	prom := newFakeProm(t)
	serveUp(prom, extUp)
	tb, _ := metricsBox(t, canOnly("nodes/"), prom, false, false, "", nil)
	res, ev := runExternal(tb, "op", "targets", "search", "MongoDB-01 10.129.0.41")
	if res.IsError || ev.Note != "1 targets" || ev.Target != "external targets MongoDB-01 10.129.0.41 1h" {
		t.Fatalf("%+v\n%s", ev, res.Content)
	}
	for _, want := range []string{`job="mongodb" instance="10.129.0.41:9216" node="mongodb-01"`, "DOWN now, since about", "UP before that", "up in 50.0%"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("no %q in\n%s", want, res.Content)
		}
	}
	// Another host, and a pod of a namespace the person may not read.
	for _, no := range []string{"other-vm", "secret-ns", "mongodb-01-0"} {
		if strings.Contains(res.Content, no) {
			t.Errorf("%q leaked:\n%s", no, res.Content)
		}
	}
	// The words of the model never reach Prometheus; the instance does, escaped.
	for _, r := range prom.requests() {
		if strings.Contains(strings.ToLower(r.query), "mongodb") {
			t.Errorf("query: %s", r.query)
		}
	}
	if q := prom.requests(); !strings.Contains(q[1].query, `instance=~"10\\.129\\.0\\.41:9216"`) {
		t.Errorf("range query: %s", q[1].query)
	}

	// With the right to the namespace only: its target, and a word about the rest.
	tb, _ = metricsBox(t, canOnly("pods/secret-ns"), prom, false, false, "", nil)
	res, _ = runExternal(tb, "op", "targets", "search", "mongodb-01")
	if !strings.Contains(res.Content, "secret-ns") || strings.Contains(res.Content, "10.129.0.41") || !strings.Contains(res.Content, "may not list nodes") {
		t.Errorf("namespace only:\n%s", res.Content)
	}
}

func TestExternalNeedsRights(t *testing.T) {
	prom := newFakeProm(t)
	tb, _ := metricsBox(t, canOnly("pods/shop"), prom, false, false, "", nil)
	for _, kv := range [][]string{
		{"op", "targets"},
		{"op", "metrics", "instance", "db:1"},
		{"op", "history", "instance", "db:1", "metric", "mongodb_up"},
		{"op", "history", "instance", "db:1", "metric", "mongodb_up", "namespace", "other"},
	} {
		if res, ev := runExternal(tb, kv...); !res.IsError || ev.Note != "forbidden" {
			t.Errorf("%v: %+v %s", kv, ev, res.Content)
		}
	}
	if n := len(prom.requests()); n != 0 {
		t.Fatalf("%d queries were sent before the check", n)
	}
	if res, _ := runExternal(tb, "op", "history", "instance", "db:1", "metric", "mongodb_up", "namespace", "shop"); res.IsError {
		t.Fatal(res.Content)
	}
	// The chat of a team whose admin gave it every namespace.
	tb.metrics.NodesWithoutRBAC = true
	if res, _ := runExternal(tb, "op", "history", "instance", "db:1", "metric", "mongodb_up"); res.IsError {
		t.Fatal(res.Content)
	}
}

func TestExternalInput(t *testing.T) {
	prom := newFakeProm(t)
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", nil)
	for _, kv := range [][]string{
		{"op", "raw"},
		{"op", "targets", "range", "2y"},
		{"op", "targets", "instance", "x"},
		{"op", "targets", "search", "a\nb"},
		{"op", "targets", "search", strings.Repeat("a", 300)},
		{"op", "targets", "namespace", `a"}`},
		{"op", "metrics"},
		{"op", "history", "metric", "up"},
		{"op", "history", "instance", "x"},
		{"op", "history", "instance", "x", "metric", "a,b,c,d"},
		{"op", "history", "instance", "x", "metric", `up{} or kube_pod_info`},
		{"op", "history", "instance", "x", "metric", "http_bucket"},
	} {
		if res, ev := runExternal(tb, kv...); !res.IsError || ev.Note != "bad input" {
			t.Errorf("%v: %+v %s", kv, ev, res.Content)
		}
	}
	if n := len(prom.requests()); n != 0 {
		t.Fatalf("%d queries sent for bad input", n)
	}
	// Quotes and braces stay inside the string.
	runExternal(tb, "op", "history", "instance", `x"} or kube_pod_info{a="`, "job", "j", "metric", "up")
	if q := prom.requests()[0].query; q != `up{namespace="",pod="",instance="x\"} or kube_pod_info{a=\"",job="j"}` {
		t.Errorf("query: %s", q)
	}
	if res, _ := runExternal(NewToolbox(&fakeReader{}, true), "op", "targets"); !res.IsError {
		t.Error("answered without a Prometheus")
	}
	// Every query survives the filter of a shared Prometheus.
	ms, err := ParsePromFilter(`cluster="a"`)
	if err != nil {
		t.Fatal(err)
	}
	tb.metrics.client.filter = ms
	n := len(prom.requests())
	serveUp(prom, extUp)
	for _, kv := range [][]string{{"op", "targets"}, {"op", "targets", "search", "mongo", "job", "j"}, {"op", "metrics", "instance", "x"}, {"op", "history", "instance", "x", "metric", "a_total, b"}} {
		if res, _ := runExternal(tb, kv...); res.IsError {
			t.Errorf("%v: %s", kv, res.Content)
		}
	}
	prom.handler = func(w http.ResponseWriter, _ *http.Request) { writeVector(w, nil) }
	if res, ev := runExternal(tb, "op", "targets", "search", "mongo"); res.IsError || ev.Note != "no targets" {
		t.Errorf("none: %s", res.Content)
	}
	for _, r := range prom.requests()[n:] {
		if !strings.Contains(r.query, `cluster="a"`) {
			t.Errorf("not filtered: %s", r.query)
		}
	}
}

func TestExternalPushedHosts(t *testing.T) {
	prom := newFakeProm(t)
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Query().Get("query"), "count by") {
			writeVector(w, []map[string]string{{"job": "telegraf", "host": "db-7"}})
			return
		}
		writeVector(w, nil)
	}
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", nil)
	res, ev := runExternal(tb, "op", "targets", "search", "db-7 a.b")
	if ev.Note != "1 sources" || !strings.Contains(res.Content, `host="db-7"`) {
		t.Fatalf("%+v %s", ev, res.Content)
	}
	if q := prom.requests()[2].query; !strings.Contains(q, `{host=~"(?i).*(db-7|a\\.b).*",namespace="",pod=""}`) {
		t.Errorf("query: %s", q)
	}
	// Nobody without the right to list nodes gets that search.
	n := len(prom.requests())
	tb, _ = metricsBox(t, canOnly(), prom, false, false, "", nil)
	if _, ev = runExternal(tb, "op", "targets", "search", "db-7"); ev.Note != "no targets" || len(prom.requests()) != n+2 {
		t.Errorf("%+v, %d queries", ev, len(prom.requests())-n)
	}
}

func TestExternalNamesAndHistory(t *testing.T) {
	prom := newFakeProm(t)
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", nil)
	prom.handler = func(w http.ResponseWriter, _ *http.Request) {
		writeMatrix(w, []mser{
			{map[string]string{"__name__": "mongodb_up"}, []float64{1}},
			{map[string]string{"__name__": "mongodb_connections"}, []float64{2}},
			{map[string]string{"__name__": "go_goroutines"}, []float64{1}},
		})
	}
	res, ev := runExternal(tb, "op", "metrics", "instance", "db:9216", "search", "up conn")
	if ev.Note != "2 metrics" || !strings.Contains(res.Content, "mongodb_connections\nmongodb_up\n") {
		t.Fatalf("%+v %s", ev, res.Content)
	}
	prom.handler = func(w http.ResponseWriter, _ *http.Request) {
		writeMatrix(w, []mser{
			{map[string]string{"instance": "db:9216", "state": "current"}, []float64{10, 20, 1250000}},
			{map[string]string{"instance": "db:9216", "state": "available"}, []float64{5, 5, 5}},
			{map[string]string{"instance": "db:9216", "state": "x", "exported_namespace": "hidden"}, []float64{7}},
			{map[string]string{"instance": "db:9216", "state": "y", "exported_pod": "hidden"}, []float64{7}},
		})
	}
	res, ev = runExternal(tb, "op", "history", "instance", "db:9216", "metric", "mongodb_connections, net_bytes_total")
	if ev.Note != "4 series" || strings.Contains(res.Content, "hidden") {
		t.Fatalf("%+v %s", ev, res.Content)
	}
	for _, want := range []string{"[mongodb_connections, unit value]", "state=current: min 10", "last 1250000", "change 1249990", "[net_bytes_total, unit bytes/s]"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("no %q in\n%s", want, res.Content)
		}
	}
	prom.handler = nil
	if _, ev = runExternal(tb, "op", "history", "job", "j", "metric", "up"); ev.Note != "no data" {
		t.Errorf("%+v", ev)
	}
	if _, ev = runExternal(tb, "op", "metrics", "instance", "x"); ev.Note != "no metrics" {
		t.Errorf("%+v", ev)
	}
	prom.handler = func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }
	for _, kv := range [][]string{{"op", "targets"}, {"op", "metrics", "instance", "x"}, {"op", "history", "instance", "x", "metric", "up"}} {
		if res, ev := runExternal(tb, kv...); !res.IsError || ev.Note != "metrics http" {
			t.Errorf("%v: %+v", kv, ev)
		}
	}
}

func TestExtQueryUnits(t *testing.T) {
	for name, want := range map[string]string{
		"a_bytes": unitBytes, "a_bytes_total": unitBytesPS, "a_total": unitPerSecond, "a_seconds": unitSeconds,
		"a_seconds_sum": unitPerSecond, "a_bytes_count": unitPerSecond, "a_timestamp_seconds": unitValue, "a_ratio": unitRatio, "a": unitValue,
	} {
		q := extQuery(name, "{}", "2m")
		if q.unit != want || strings.HasPrefix(q.expr, "rate(") != (want == unitBytesPS || want == unitPerSecond) {
			t.Errorf("%s: %+v", name, q)
		}
	}
	if fmtValue(0.001234) != "0.00123" || fmtValue(1.23456) != "1.235" || fmtValue(0) != "0" {
		t.Error("fmtValue")
	}
}

func TestUpState(t *testing.T) {
	end := time.Unix(1_700_000_000, 0)
	at := func(min int, v float64) promPoint { return promPoint{end.Unix() - int64(min)*60, v} }
	for _, tc := range []struct {
		p    []promPoint
		want string
		down bool
	}{
		{[]promPoint{at(2, 1), at(0, 1)}, "UP now, for the whole window", false},
		{[]promPoint{at(2, 0), at(0, 0)}, "DOWN now, for the whole window", true},
		{[]promPoint{at(2, 0), at(0, 1)}, "UP now, since about", false},
		{[]promPoint{at(50, 1), at(40, 1)}, "no samples since", true},
	} {
		if got, down := upState(tc.p, end, time.Minute); !strings.HasPrefix(got, tc.want) || down != tc.down {
			t.Errorf("%q, %v; want %q", got, down, tc.want)
		}
	}
}

func TestExternalToolOffered(t *testing.T) {
	has := func(d []ToolDef) bool {
		return slices.ContainsFunc(d, func(d ToolDef) bool { return d.Name == ToolQueryExternal })
	}
	if has(ToolDefs()) || !has(ToolDefsFor(false, true, false)) {
		t.Error("offered with a Prometheus only")
	}
	if v := (&serviceTurn{}); !has(v.toolDefs(true)) || has(v.toolDefs(false)) {
		t.Error("chat tools")
	}
	if !strings.Contains(systemPromptBase, ToolQueryExternal) || !strings.Contains(chatRules, ToolQueryExternal) {
		t.Error("the prompts do not mention it")
	}
}
