package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

// ---- memory.go ----

func TestC4AIB_MemoryHelpers(t *testing.T) {
	// An unnamed tool gets a generic name in its stub.
	if got := elisionStub("", []byte(`{"a":1}`), 900); !strings.HasPrefix(got, `(earlier result of tool {"a":1}, 900 bytes`) {
		t.Errorf("stub: %q", got)
	}

	// A message without Raw is sized from its text and tool calls.
	calls := []Message{{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "abcd", Name: "efgh", Input: json.RawMessage(`{"k":"vvvv"}`)}}}}
	// 16 envelope + 4 + 4 + 12 = 36 bytes -> 9 tokens.
	if got := estimateTokens("", nil, calls); got != 9 {
		t.Errorf("tool calls are counted: %d", got)
	}

	// With no usage from the provider the call is estimated, tool calls included.
	req := Request{System: "ssss", Messages: []Message{{Role: RoleUser, Text: "hello"}}}
	resp := &Response{Message: Message{Role: RoleAssistant, Text: "abcd", ToolCalls: []ToolCall{{ID: "i", Name: "nnnn", Input: json.RawMessage(`{}`)}}}}
	u := callUsage(req, resp)
	// 4 (text) + 1 + 4 + 2 (call) = 11 bytes -> 3 tokens.
	if u.OutputTokens != 3 || u.InputTokens != int64(estimateTokens(req.System, req.Tools, req.Messages)) || u.InputTokens == 0 {
		t.Errorf("estimated usage: %+v", u)
	}
	// What the provider reports is used as it is.
	resp.Usage = Usage{InputTokens: 7, OutputTokens: 2}
	if got := callUsage(req, resp); got.InputTokens != 7 || got.OutputTokens != 2 {
		t.Errorf("reported usage: %+v", got)
	}
}

func TestC4AIB_TranscriptAndClips(t *testing.T) {
	msgs := []Message{
		{Role: RoleUser, Text: "why is it down"},
		{Role: RoleAssistant, ToolCalls: []ToolCall{mkCall("a", ToolAskUser, `{"question":"which?"}`), mkCall("b", ToolList, `{}`)}},
		{Role: RoleUser, ToolResults: []ToolResult{{CallID: "a", Content: "the api"}, {CallID: "b", Content: "pods..."}}},
	}
	got := transcript("earlier notes", msgs, 100)
	for _, want := range []string{
		"[Earlier summary]\nearlier notes\n\n",
		"Person: why is it down",
		"Person answered (ask_user): the api",
		"Result of list {}:\npods...",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("transcript lacks %q:\n%s", want, got)
		}
	}
	if strings.Contains(transcript("", msgs, 100), "[Earlier summary]") {
		t.Error("no summary header without a previous summary")
	}

	// Cut on a UTF-8 boundary: "é" is two bytes, so n=3 backs up to 2 bytes, one rune.
	if got := clipHead("ééééé", 3); got != "é\n... (8 bytes left out)" {
		t.Errorf("clipHead: %q", got)
	}
	if got := clipHead("short", 10); got != "short" {
		t.Errorf("clipHead short: %q", got)
	}
	// clipTail skips forward to a rune start.
	if got := clipTail("éééé", 3); got != "(the earlier part is left out)\né" {
		t.Errorf("clipTail: %q", got)
	}
	if got := clipTail("abcdef", 3); got != "(the earlier part is left out)\ndef" {
		t.Errorf("clipTail ascii: %q", got)
	}
}

// ---- metrics.go ----

func TestC4AIB_MetricPureHelpers(t *testing.T) {
	if d, ok := metricRange(""); !ok || d != time.Hour {
		t.Errorf("default range: %v %v", d, ok)
	}
	if _, ok := metricRange("2h"); ok {
		t.Error("2h is not a range")
	}
	if got := promQuote("a\rb\tc\x01d\x7f"); got != `"a\rb\tc\x01d\x7f"` {
		t.Errorf("promQuote: %s", got)
	}
	if orDefault("", "1h") != "1h" || orDefault("5m", "1h") != "5m" {
		t.Error("orDefault")
	}
	if !printableQuery("a\n\tb") || printableQuery("a\x00b") || printableQuery("a\x7fb") {
		t.Error("printableQuery")
	}
	if got := humanBytes(-1536); got != "-1.5 KiB" {
		t.Errorf("humanBytes negative: %q", got)
	}
	for _, c := range []struct {
		v    float64
		unit string
		want string
	}{
		{2048, unitBytesPS, "2 KiB/s"},
		{0.5, unitFraction, "50.0%"},
		{0.25, unitRatio, "25.0%"},
		{1.5, unitCores, "1.5 cores"},
		{0.25, unitSeconds, "250 ms"},
		{2, unitSeconds, "2 s"},
		{3, unitReqPS, "3 req/s"},
		{4.5, unitCount, "4.5"},
		{12.34567, "", "12.35"},
	} {
		if got := fmtMetric(c.v, c.unit); got != c.want {
			t.Errorf("fmtMetric(%v, %q) = %q, want %q", c.v, c.unit, got, c.want)
		}
	}
	// Without a list of labels all but __name__ are shown, sorted, at most six.
	l := map[string]string{"__name__": "x", "g": "7", "b": "2", "a": "1", "c": "3", "d": "4", "e": "5", "f": "6"}
	if got := labelText(l, nil); got != "a=1 b=2 c=3 d=4 e=5 f=6" {
		t.Errorf("labelText: %q", got)
	}
	// A series without points has no data.
	if st := statOf(promSeries{Labels: map[string]string{"pod": "a"}}, []string{"pod"}); st.hasData || st.labels != "pod=a" {
		t.Errorf("empty series: %+v", st)
	}
}

func TestC4AIB_SummarizeMetricPeakAndChange(t *testing.T) {
	pts := func(vs ...float64) []promPoint {
		var out []promPoint
		for i, v := range vs {
			out = append(out, promPoint{T: int64(1700000000 + i*60), V: v})
		}
		return out
	}
	// A spike well above the average and the last value, and a counter that moved.
	got := summarizeMetric(metricQuery{label: "restarts", unit: unitCount, by: []string{"pod"}}, []promSeries{
		{Labels: map[string]string{"pod": "web"}, Points: pts(0, 0, 10, 0, 1)},
		{Labels: map[string]string{"pod": "empty"}},
	})
	if !strings.Contains(got, "[restarts, unit count]") || !strings.Contains(got, "web: min 0 avg 2.2 max 10 last 1") ||
		!strings.Contains(got, ", peak at 22:15") || !strings.Contains(got, ", change +1 over the window") || !strings.Contains(got, "(5 points)") {
		t.Errorf("summary:\n%s", got)
	}
	if strings.Contains(got, "empty") {
		t.Errorf("a series without points is left out:\n%s", got)
	}
	// A query without a unit and without labels is the total.
	got = summarizeMetric(metricQuery{label: "result"}, []promSeries{{Points: pts(1, 1)}})
	if !strings.HasPrefix(got, "\n[result]\n") || !strings.Contains(got, "(total): ") {
		t.Errorf("total summary:\n%s", got)
	}
}

func TestC4AIB_QueryMetricsRawLabelsAndPrintable(t *testing.T) {
	prom := newFakeProm(t)
	prom.handler = func(w http.ResponseWriter, r *http.Request) {
		writeMatrix(w, []mser{
			{labels: map[string]string{"__name__": "up", "job": "api", "zone": "a"}, vals: []float64{1, 1}},
			{labels: map[string]string{}, vals: []float64{2, 2}},
		})
	}
	tb, _ := metricsBox(t, &fakeReader{}, prom, true, true, "", nil)
	q := "sum(up)\n\t+ 1"
	in, _ := json.Marshal(map[string]string{"template": "raw", "promql": q})
	res, ev := runMetrics(tb, string(in))
	if res.IsError || ev.Note != "2 series" {
		t.Fatalf("%+v %s", ev, res.Content)
	}
	// An empty range means the default one, and the result says so.
	for _, want := range []string{"(last 1h,", "Raw PromQL.", "job=api zone=a: ", "(total): "} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("result lacks %q:\n%s", want, res.Content)
		}
	}
	if strings.Contains(res.Content, "__name__") {
		t.Errorf("__name__ is not shown:\n%s", res.Content)
	}
	if reqs := prom.requests(); len(reqs) != 1 || reqs[0].query != q {
		t.Errorf("the query is sent as written: %+v", reqs)
	}
}

func TestC4AIB_QueryMetricsAtMostThreeQueries(t *testing.T) {
	many := metricTemplate{name: "c4aib_many", desc: "four queries", scope: scopePods, build: func(p metricParams) []metricQuery {
		var out []metricQuery
		for i := range 4 {
			out = append(out, metricQuery{label: fmt.Sprintf("q%d", i), expr: fmt.Sprintf("vector(%d)", i), unit: unitCount})
		}
		return out
	}}
	metricTemplates = append(metricTemplates, many)
	t.Cleanup(func() { metricTemplates = metricTemplates[:len(metricTemplates)-1] })

	prom := newFakeProm(t)
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", nil)
	res, ev := runMetrics(tb, mq("c4aib_many", "shop", "", "", "", "1h"))
	if res.IsError {
		t.Fatalf("%+v %s", ev, res.Content)
	}
	var sent []string
	for _, r := range prom.requests() {
		sent = append(sent, r.query)
	}
	if strings.Join(sent, ",") != "vector(0),vector(1),vector(2)" {
		t.Errorf("only the first %d queries run: %v", maxMetricQueries, sent)
	}
}

func TestC4AIB_QueryMetricsCancelled(t *testing.T) {
	prom := newFakeProm(t)
	tb, _ := metricsBox(t, &fakeReader{}, prom, false, false, "", nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	res, ev := tb.Run(ctx, ToolCall{ID: "m1", Name: ToolQueryMetrics, Input: json.RawMessage(mq("pod_cpu", "shop", "", "", "", "1h"))})
	if !res.IsError || ev.Note != "cancelled" || res.Content != "cancelled" {
		t.Errorf("%+v %q", ev, res.Content)
	}
	if n := len(prom.requests()); n != 0 {
		t.Errorf("a cancelled call reached Prometheus %d times", n)
	}
}
