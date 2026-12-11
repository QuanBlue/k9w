package ai

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestPromEndpointFilterAndKubeProxy403(t *testing.T) {
	var seenQueries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.Path, "/proxy/"):
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden"}`))
		case strings.HasSuffix(r.URL.Path, "/api/v1/query"):
			seenQueries = append(seenQueries, r.URL.Query().Get("query"))
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
		case strings.HasSuffix(r.URL.Path, "/api/v1/query_range"):
			seenQueries = append(seenQueries, r.URL.Query().Get("query"))
			_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))
		}
	}))
	defer srv.Close()

	ep, err := NewPromEndpoint(nil, PromSpec{
		URL:      srv.URL,
		AuthType: PromAuthNone,
		Filter:   `cluster="prod-a"`,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ep.Query(context.Background(), `max by (pod) (kubelet_volume_stats_used_bytes)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	if _, perr := ep.c.QueryRange(context.Background(), `rate(container_cpu_usage_seconds_total{namespace="default"}[5m])`, now.Add(-time.Hour), now, time.Minute); perr != nil {
		t.Fatal(perr)
	}
	if len(seenQueries) != 2 {
		t.Fatalf("got %d queries, want 2", len(seenQueries))
	}
	if seenQueries[0] != `max by (pod) (kubelet_volume_stats_used_bytes{cluster="prod-a"})` {
		t.Fatalf("instant query got %q", seenQueries[0])
	}
	if seenQueries[1] != `rate(container_cpu_usage_seconds_total{namespace="default",cluster="prod-a"}[5m])` {
		t.Fatalf("range query got %q", seenQueries[1])
	}

	proxyClient := &promClient{
		base:    srv.URL + "/api/v1/namespaces/monitoring/services/http:prom:9090/proxy",
		hc:      srv.Client(),
		timeout: time.Second,
	}
	if _, perr := proxyClient.query(context.Background(), "up"); perr == nil || !strings.Contains(perr.Msg, "services/proxy") {
		t.Fatalf("expected services/proxy 403 hint, got %+v", perr)
	}
}

func TestPromClientScrubsBearerAndBasicSecrets(t *testing.T) {
	const basicPass = "s3cr3t-basic-pw-9988"
	const bearerTok = "s3cr3t-bearer-tok-7766"
	// Server echoes Authorization header and plaintext password in 400 JSON error.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth := r.Header.Get("Authorization")
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{
			"status": "error",
			"error":  "bad auth header " + auth + " pass=" + basicPass + " tok=" + bearerTok,
		})
	}))
	defer srv.Close()

	// Basic auth: neither plaintext password nor base64 token nor full header may appear.
	epBasic, err := NewPromEndpoint(nil, PromSpec{
		URL:      srv.URL,
		AuthType: PromAuthBasic,
		Username: "promuser",
		Secret:   basicPass,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, berr := epBasic.Query(context.Background(), "up")
	if berr == nil {
		t.Fatal("expected error")
	}
	msg := berr.Error()
	// "promuser:s3cr3t-basic-pw-9988" in base64 is "cHJvbXVzZXI6czNjcjN0LWJhc2ljLXB3LTk5ODg=".
	for _, leak := range []string{basicPass, "cHJvbXVzZXI6czNjcjN0LWJhc2ljLXB3LTk5ODg=", "Basic "} {
		if strings.Contains(msg, leak) {
			t.Fatalf("basic auth leaked %q in error: %s", leak, msg)
		}
	}
	if !strings.Contains(msg, "[redacted]") {
		t.Fatalf("expected [redacted] in error: %s", msg)
	}

	// Bearer auth: neither plaintext token nor full header may appear.
	epBearer, err := NewPromEndpoint(nil, PromSpec{
		URL:      srv.URL,
		AuthType: PromAuthBearer,
		Secret:   bearerTok,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, terr := epBearer.Query(context.Background(), "up")
	if terr == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(terr.Error(), bearerTok) {
		t.Fatalf("bearer token leaked in error: %s", terr.Error())
	}
}

func TestRawPromQLIsFilteredAndRefusesWideningOrBadSyntax(t *testing.T) {
	var seen []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen = append(seen, r.URL.Query().Get("query"))
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"matrix","result":[]}}`))
	}))
	defer srv.Close()

	ep, err := NewPromEndpoint(nil, PromSpec{
		URL:      srv.URL,
		AuthType: PromAuthNone,
		Filter:   `cluster="prod"`,
	}, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	tb := NewToolbox(&fakeReader{}, false)
	tb.EnableMetrics(&MetricsSource{
		client: ep.c,
		Raw:    true,
		Admin:  true,
		Now:    func() time.Time { return time.Unix(1700000000, 0) },
	})

	runRaw := func(promql string) (string, string) {
		in, _ := json.Marshal(map[string]string{"template": "raw", "promql": promql, "range": "1h"})
		res, ev := tb.Run(context.Background(), ToolCall{ID: "1", Name: ToolQueryMetrics, Input: in})
		return res.Content, ev.Note
	}

	// Valid raw PromQL is filtered before reaching Prometheus.
	_, sum := runRaw(`sum by (pod) (rate({"http.requests.total", namespace="app"}[5m:1m] offset 5m @ start()))`)
	if sum != "no data" {
		t.Fatalf("raw valid summary = %q", sum)
	}
	if len(seen) != 1 || seen[0] != `sum by (pod) (rate({"http.requests.total", namespace="app",cluster="prod"}[5m:1m] offset 5m @ start()))` {
		t.Fatalf("Prometheus saw raw query = %q", seen)
	}

	// Widening attempt and unparseable raw PromQL are refused without touching Prometheus.
	for _, bad := range []string{
		`up{cluster="other"}`,
		`{"up", "cluster"=~".*"}`,
		`up{job="a"`,
		`up; drop`,
	} {
		res, _ := runRaw(bad)
		if !strings.Contains(res, "cannot scope the PromQL query") {
			t.Errorf("raw %q: expected scope refusal, got %q", bad, res)
		}
	}
	if len(seen) != 1 {
		t.Fatalf("refused raw queries still hit Prometheus: %v", seen)
	}
}

func TestParsePromFilter(t *testing.T) {
	if ms, err := ParsePromFilter(""); err != nil || len(ms) != 0 {
		t.Fatalf("empty: got (%v, %v)", ms, err)
	}
	if ms, err := ParsePromFilter("  {}  "); err != nil || len(ms) != 0 {
		t.Fatalf("empty braces: got (%v, %v)", ms, err)
	}

	ms, err := ParsePromFilter(`{cluster="prod", env=~"prod|stag", tenant!='dev', "k8s.cluster.name"="eu-1", "1st"="v", note=` + "`raw}`" + `,}`)
	if err != nil {
		t.Fatalf("valid filter failed: %v", err)
	}
	want := `cluster="prod",env=~"prod|stag",tenant!="dev","k8s.cluster.name"="eu-1","1st"="v",note="raw}"`
	if got := FormatPromMatchers(ms); got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := FormatPromMatchers(nil); got != "" {
		t.Fatalf("empty format = %q", got)
	}

	// Valid escapes in filter strings.
	msEsc, err := ParsePromFilter(`a="\a\b\f\n\r\t\v\\\"\x41\u0042\U00000043\101", b='\'x'`)
	if err != nil || len(msEsc) != 2 || !strings.HasSuffix(msEsc[0].Value, "ABCA") || msEsc[1].Value != "'x" {
		t.Fatalf("escapes = (%+v, %v)", msEsc, err)
	}

	badCases := []string{
		`{cluster="prod"`,
		`cluster=prod`,
		`__name__="up"`,
		`"__name__"="up"`,
		`""="up"`,
		`a:b="1"`,
		`cluster=~"[invalid"`,
		`cluster="prod" env="dev"`,
		`123="a"`,
		`cluster="unterminated`,
		"cluster=\"line\nbreak\"",
		"cluster=`unclosed",
		`cluster="\z"`,
		`cluster="\'"`,
		`cluster='\"'`,
		`cluster="\x1"`,
		`cluster="\x1`,
		`cluster="\xZZ"`,
		`cluster="\uD800"`,
		`cluster="\77"`,
		`cluster="\7`,
		`cluster="\777"`,
		`cluster="\`,
		`cluster+1`,
		`cluster ! "x"`,
		strings.Repeat(`a="1",`, maxPromFilterMatchers+1),
		strings.Repeat("a", maxPromMatcherLabel+1) + `="1"`,
		`a="` + strings.Repeat("x", maxPromMatcherValue+1) + `"`,
		strings.Repeat(" ", maxPromFilterBytes+1) + `a="1"`,
		string([]byte{0xff, 0xfe}),
		"a=\"\x00\"",
	}
	for _, raw := range badCases {
		if _, err := ParsePromFilter(raw); err == nil {
			t.Errorf("expected error for %q, got nil", raw)
		}
	}
}

func TestInjectPromFilter(t *testing.T) {
	ms, err := ParsePromFilter(`cluster="prod", region="ap"`)
	if err != nil {
		t.Fatal(err)
	}

	if got, err := InjectPromFilter("up", nil); err != nil || got != "up" {
		t.Fatalf("empty matchers = (%q, %v)", got, err)
	}

	cases := []struct {
		name string
		in   string
		want string
	}{
		{
			name: "scalar vector",
			in:   `vector(1)`,
			want: `vector(1)`,
		},
		{
			name: "nullary function and inf nan hex sci",
			in:   `time() + pi() + 0x1_f + .5 + 1.5e-2 + 1_000 + Inf + -NaN`,
			want: `time() + pi() + 0x1_f + .5 + 1.5e-2 + 1_000 + Inf + -NaN`,
		},
		{
			name: "bare metric",
			in:   `up`,
			want: `up{cluster="prod",region="ap"}`,
		},
		{
			name: "recording rule starting with colon",
			in:   `:node_cpu:sum`,
			want: `:node_cpu:sum{cluster="prod",region="ap"}`,
		},
		{
			name: "metric named after aggregation op",
			in:   `count + sum{job="a"} + group[5m]`,
			want: `count{cluster="prod",region="ap"} + sum{job="a",cluster="prod",region="ap"} + group{cluster="prod",region="ap"}[5m]`,
		},
		{
			name: "empty braces on metric",
			in:   `up{}`,
			want: `up{cluster="prod",region="ap"}`,
		},
		{
			name: "metric with range and offset",
			in:   `kubelet_volume_stats_used_bytes[1y] offset 1w2d3h4m5s6ms * 2`,
			want: `kubelet_volume_stats_used_bytes{cluster="prod",region="ap"}[1y] offset 1w2d3h4m5s6ms * 2`,
		},
		{
			name: "negative offset and at modifiers",
			in:   `up offset -5m @ 1609746113.5 + up[5m] @ start() + up @ end() offset +10m`,
			want: `up{cluster="prod",region="ap"} offset -5m @ 1609746113.5 + up{cluster="prod",region="ap"}[5m] @ start() + up{cluster="prod",region="ap"} @ end() offset +10m`,
		},
		{
			name: "subqueries with and without step",
			in:   `max_over_time(rate(http_requests_total[5m])[1h:1m]) + avg_over_time(up[30m:] @ -10)`,
			want: `max_over_time(rate(http_requests_total{cluster="prod",region="ap"}[5m])[1h:1m]) + avg_over_time(up{cluster="prod",region="ap"}[30m:] @ -10)`,
		},
		{
			name: "metric with braces and trailing comma",
			in:   `container_cpu_usage_seconds_total{container!="",}[5m]`,
			want: `container_cpu_usage_seconds_total{container!="",cluster="prod",region="ap"}[5m]`,
		},
		{
			name: "aggregation by and rate",
			in:   `sum by (namespace, pod) (rate(container_cpu_usage_seconds_total{namespace="app"}[5m]))`,
			want: `sum by (namespace, pod) (rate(container_cpu_usage_seconds_total{namespace="app",cluster="prod",region="ap"}[5m]))`,
		},
		{
			name: "trailing without modifier and UTF-8 label in list",
			in:   `sum(rate(http_requests_total[5m])) without (job, "k8s.node.name",)`,
			want: `sum(rate(http_requests_total{cluster="prod",region="ap"}[5m])) without (job, "k8s.node.name",)`,
		},
		{
			name: "binary ops bool on ignoring group_left group_right",
			in:   `(kube_pod_info / on (pod, node) group_left (role) kube_node_labels{role="worker"}) == bool 1 and ignoring (x) group_right up or a unless b atan2 2 ^ 3 % 2`,
			want: `(kube_pod_info{cluster="prod",region="ap"} / on (pod, node) group_left (role) kube_node_labels{role="worker",cluster="prod",region="ap"}) == bool 1 and ignoring (x) group_right up{cluster="prod",region="ap"} or a{cluster="prod",region="ap"} unless b{cluster="prod",region="ap"} atan2 2 ^ 3 % 2`,
		},
		{
			name: "comparison operators",
			in:   `a != b and c <= d and e >= f and g < h and i > j`,
			want: `a{cluster="prod",region="ap"} != b{cluster="prod",region="ap"} and c{cluster="prod",region="ap"} <= d{cluster="prod",region="ap"} and e{cluster="prod",region="ap"} >= f{cluster="prod",region="ap"} and g{cluster="prod",region="ap"} < h{cluster="prod",region="ap"} and i{cluster="prod",region="ap"} > j{cluster="prod",region="ap"}`,
		},
		{
			name: "standalone __name__ selector with braces in strings",
			in:   `{__name__=~"kube_.*", note="x}y", raw=` + "`a{b}`" + `, s='c}d'}`,
			want: `{__name__=~"kube_.*", note="x}y", raw=` + "`a{b}`" + `, s='c}d',cluster="prod",region="ap"}`,
		},
		{
			name: "PromQL 3.0 quoted UTF-8 metric and label names",
			in:   `sum by ("k8s.pod.name") (rate({"http.server.duration", "service.name"="api"}[5m])) + {"utf8.metric"}`,
			want: `sum by ("k8s.pod.name") (rate({"http.server.duration", "service.name"="api",cluster="prod",region="ap"}[5m])) + {"utf8.metric",cluster="prod",region="ap"}`,
		},
		{
			name: "comments outside and inside braces",
			in:   "# leading comment\nsum( # mid\n  up{job=\"api\" # }\n}\n) # end",
			want: "# leading comment\nsum( # mid\n  up{job=\"api\" # }\n,cluster=\"prod\",region=\"ap\"}\n) # end",
		},
		{
			name: "label_replace string args untouched while inner selector filtered",
			in:   `label_replace(up, "cluster", "other}", "pod", "(.+)")`,
			want: `label_replace(up{cluster="prod",region="ap"}, "cluster", "other}", "pod", "(.+)")`,
		},
		{
			name: "matching exact filter matcher in user selector allowed",
			in:   `http_requests_total{cluster="prod", namespace="app"}`,
			want: `http_requests_total{cluster="prod", namespace="app",cluster="prod",region="ap"}`,
		},
		{
			name: "unary plus and minus",
			in:   `-up + +down`,
			want: `-up{cluster="prod",region="ap"} + +down{cluster="prod",region="ap"}`,
		},
		{
			name: "inf metric with braces",
			in:   `inf{job="x"}`,
			want: `inf{job="x",cluster="prod",region="ap"}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := InjectPromFilter(tc.in, ms)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("\ngot:  %s\nwant: %s", got, tc.want)
			}
			// Re-parsing the output must succeed and contain the filter on every selector.
			if _, err := parsePromExpr(got, nil); err != nil {
				t.Fatalf("output failed re-parse: %v\nout: %s", err, got)
			}
		})
	}
}

func TestInjectPromFilterRefusesWideningAndUnparseable(t *testing.T) {
	// Widening checks across all filter operators (=, !=, =~, !~).
	eqFilter, _ := ParsePromFilter(`cluster="prod"`)
	reFilter, _ := ParsePromFilter(`cluster=~"prod-.*"`)
	neqFilter, _ := ParsePromFilter(`cluster!="dev"`)
	nreFilter, _ := ParsePromFilter(`cluster!~"dev-.*"`)
	multiFilter, _ := ParsePromFilter(`env=~"prod.*", env!="prod-canary"`)

	// Valid narrowing against regex / negative filters is allowed.
	for _, tc := range []struct {
		filter []PromMatcher
		expr   string
	}{
		{eqFilter, `up{cluster="prod"}`},
		{reFilter, `up{cluster="prod-1"}`},
		{reFilter, `up{cluster=~"prod-.*"}`},
		{neqFilter, `up{cluster="prod"}`},
		{nreFilter, `up{cluster="prod-1"}`},
		{multiFilter, `up{env="prod-us"}`},
		{multiFilter, `up{env=~"prod.*"}`},
	} {
		if _, err := InjectPromFilter(tc.expr, tc.filter); err != nil {
			t.Errorf("expected allowed for %q with %v, got %v", tc.expr, tc.filter, err)
		}
	}

	// Any widening or contradicting matcher on a filtered label must be refused (including UTF-8 quoted label).
	for _, tc := range []struct {
		filter []PromMatcher
		expr   string
	}{
		{eqFilter, `up{cluster="other"}`},
		{eqFilter, `up{"cluster"="other"}`},
		{eqFilter, `up{cluster=~".*"}`},
		{eqFilter, `up{cluster!="dev"}`},
		{eqFilter, `up{cluster!~"dev"}`},
		{reFilter, `up{cluster="dev-1"}`},
		{reFilter, `up{cluster=~".*"}`},
		{neqFilter, `up{cluster="dev"}`},
		{neqFilter, `up{cluster!="other"}`},
		{nreFilter, `up{cluster="dev-1"}`},
		{nreFilter, `up{cluster!~"other"}`},
		{multiFilter, `up{env="prod-canary"}`},
		{multiFilter, `up{env="dev"}`},
		{multiFilter, `up{env=~".*"}`},
	} {
		if _, err := InjectPromFilter(tc.expr, tc.filter); err == nil {
			t.Errorf("expected widening refusal for %q with %v", tc.expr, tc.filter)
		}
	}

	// Bad compiled filter regex fails closed.
	if _, err := InjectPromFilter("up", []PromMatcher{{Label: "c", Op: "=~", Value: "["}}); err == nil {
		t.Fatal("expected error for invalid filter regex")
	}

	// Unparseable PromQL expressions must all be refused.
	badExprs := []string{
		"",
		"   # just a comment",
		strings.Repeat("(", maxPromDepth+2) + "1" + strings.Repeat(")", maxPromDepth+2),
		strings.Repeat("-", maxPromDepth+2) + "1",
		strings.Repeat(" ", maxPromExprBytes+1) + "up",
		string([]byte{0xff, 0xfe}),
		"up\x00",
		`up{foo="1"`,
		`up{foo="1",`,
		`up{foo="1" bar="2"}`,
		`up{a:b="1"}`,
		`up{foo=1}`,
		`up{foo=~"["}`,
		`up{""="1"}`,
		`{""}`,
		`{}`,
		`{"a", "b"}`,
		`up{"a"}`,
		`up{123="a"}`,
		`up{a="1"} down`,
		`up; down`,
		`(up`,
		`up)`,
		`sum()`,
		`sum by ()`,
		`sum by (a:b) (up)`,
		`sum by ("") (up)`,
		`sum by (123) (up)`,
		`sum by (a b) (up)`,
		`sum by a (up)`,
		`sum (up) by a`,
		`sum by (a) (up`,
		`a:b(up)`,
		`up[`,
		`up[]`,
		`up[5x]`,
		`up[5m:bad]`,
		`up[5m`,
		`up[1s2h]`,
		`up[5min]`,
		`up offset`,
		`up offset 5`,
		`up @`,
		`up @ start`,
		`up @ start(1)`,
		`up @ foo`,
		`a +`,
		`+`,
		`and`,
		`a + bool b`,
		`a / on x b`,
		`a / on (x) group_left (123) b`,
		`0x`,
		`0xZZ`,
		`1e`,
		`1.2.3`,
		`999e999999`,
		`!up`,
		`up $ down`,
		`sum(up,`,
	}
	for _, expr := range badExprs {
		if _, err := InjectPromFilter(expr, eqFilter); err == nil {
			t.Errorf("expected parse error for %q, got nil", expr)
		}
	}
}

func FuzzParsePromFilter(f *testing.F) {
	for _, seed := range []string{
		"",
		`cluster="prod"`,
		`{cluster="prod", env=~"prod|stg"}`,
		`"k8s.cluster.name"="eu-1", tenant!="test"`,
		`note=` + "`a}b`",
		`__name__="up"`,
		`cluster=~"[bad"`,
	} {
		f.Add(seed)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		ms, err := ParsePromFilter(raw)
		if err != nil {
			return
		}
		formatted := FormatPromMatchers(ms)
		if len(formatted) == 0 {
			return
		}
		roundTrip, err := ParsePromFilter(formatted)
		if err != nil {
			t.Fatalf("FormatPromMatchers(%q) = %q failed to re-parse: %v", raw, formatted, err)
		}
		if !slices.Equal(ms, roundTrip) {
			t.Fatalf("round-trip mismatch: %+v vs %+v", ms, roundTrip)
		}
	})
}

func FuzzInjectPromFilter(f *testing.F) {
	for _, seed := range []string{
		`up`,
		`up{}`,
		`rate(http_requests_total{namespace="default"}[5m:1m] offset 5m @ start())`,
		`sum by (pod, "k8s.node") ({"http.requests", method="GET"}) / on (pod) group_left (role) kube_pod_info`,
		`label_replace(up, "cluster", "x}y", "pod", "(.*)")`,
		`{__name__=~"kube_.*", note="a}b"}`,
		`up{cluster="other"}`,
		`{"up", "cluster"=~".*"}`,
		`# comment\nsum(up) # end`,
		`up[5m] @ 1609746113`,
		`count + sum{a="1"}`,
		`vector(1)`,
		`up{foo="1"`,
	} {
		f.Add(seed)
	}
	ms, err := ParsePromFilter(`cluster="prod", env=~"prod.*"`)
	if err != nil {
		f.Fatal(err)
	}
	cf, err := compileFilter(ms)
	if err != nil {
		f.Fatal(err)
	}
	f.Fuzz(func(t *testing.T, expr string) {
		out, err := InjectPromFilter(expr, ms)
		if err != nil {
			return
		}
		// Invariant 1: every accepted output must parse cleanly.
		parsed, perr := parsePromExpr(out, nil)
		if perr != nil {
			t.Fatalf("InjectPromFilter(%q) produced unparseable PromQL %q: %v", expr, out, perr)
		}
		// Invariant 2: every selector in the output must contain every filter matcher
		// and no user matcher that widens or conflicts with the filter.
		for _, sel := range parsed.selectors {
			for _, fm := range ms {
				if !slices.Contains(sel.matchers, fm) {
					t.Fatalf("selector in %q missing filter %v (from %q)", out, fm, expr)
				}
			}
			for _, um := range sel.matchers {
				if cerr := cf.checkUserMatcher(um); cerr != nil {
					t.Fatalf("selector in %q has widening matcher %v (from %q): %v", out, um, expr, cerr)
				}
			}
		}
		// Invariant 3: re-injecting on the output must also succeed.
		if _, err2 := InjectPromFilter(out, ms); err2 != nil {
			t.Fatalf("second InjectPromFilter(%q) failed: %v", out, err2)
		}
	})
}

func TestInjectPromFilterRefusesInfo(t *testing.T) {
	ms, err := ParsePromFilter(`cluster="prod"`)
	if err != nil {
		t.Fatal(err)
	}
	// info() adds labels of target_info series that no selector limits.
	for _, expr := range []string{`info(up)`, `sum(INFO(up, {cluster="prod"}))`} {
		if out, err := InjectPromFilter(expr, ms); err == nil {
			t.Errorf("InjectPromFilter(%q) = %q, want a refusal", expr, out)
		}
	}
	// A metric of that name is a plain selector.
	if out, err := InjectPromFilter(`info`, ms); err != nil || out != `info{cluster="prod"}` {
		t.Errorf("metric info = %q, %v", out, err)
	}
}
