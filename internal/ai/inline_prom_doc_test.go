package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// Text and calls of a MiniMax answer: what cannot be read as a whole call of an
// offered tool is dropped, never run and never shown as prose.
func TestInlineCallMarkup(t *testing.T) {
	tools := []ToolDef{
		{Name: "get", Schema: json.RawMessage(`{"properties":{"name":{"type":"string"},"n":{"type":"integer"},"on":{"type":"boolean"},"l":{"type":"array"},"o":{"type":"object"},"s":{"type":"null"}}}`)},
		{Name: "bad", Schema: json.RawMessage(`[`)},
	}
	noise := miniMaxNoise
	for name, tt := range map[string]struct {
		in    string
		text  string
		calls string
	}{
		"prose with one bracket":            {in: "a <", text: "a <"},
		"cut delimiter":                     {in: "a <invo", text: "a "},
		"noise with nothing":                {in: noise + " \n"},
		"noise then prose":                  {in: noise + "hello"},
		"stray closer":                      {in: "</tool_call>after", text: "after"},
		"cut after a call":                  {in: `<invoke name="get"></invoke> tail <tool`, text: " tail ", calls: "get {}"},
		"unfinished call":                   {in: `ok <invoke name="get">`, text: "ok "},
		"not XML":                           {in: `<invoke name="get"><a></b></invoke>`},
		"tool_call without invocation":      {in: `<tool_call> </tool_call>`},
		"not an invocation":                 {in: `<tool_call><other/></tool_call>`},
		"tool not offered":                  {in: `<invoke name="nope"></invoke>`},
		"schema unreadable":                 {in: `<invoke name="bad"></invoke>`},
		"repeated argument":                 {in: `<invoke name="get"><name>a</name><name>b</name></invoke>`},
		"nested value for a string":         {in: `<invoke name="get"><name><item>a</item></name></invoke>`},
		"list with another element":         {in: `<invoke name="get"><l><x>a</x></l></invoke>`},
		"integer that is not JSON":          {in: `<invoke name="get"><n>1 2</n></invoke>`},
		"null":                              {in: `<invoke name="get"><s>null</s></invoke>`},
		"wrong JSON type":                   {in: `<invoke name="get"><on>[1]</on></invoke>`},
		"typed arguments":                   {in: `<invoke name="get"><n>2</n><on>true</on><o>{"a":1}</o><parameter name="l"></parameter></invoke>`, calls: `get {"l":[],"n":2,"o":{"a":1},"on":true}`},
		"list items":                        {in: `<tool_call><invoke name="get"><l><item> a </item></l></invoke></tool_call>`, calls: `get {"l":["a"]}`},
		"a MiniMax call with its delimiter": {in: `<minimax:tool_call><invoke name="get"></invoke></minimax:tool_call>`},
	} {
		b := &inlineCallStream{log: slog.New(slog.DiscardHandler)}
		text := b.add(tt.in)
		rest, calls := b.finish(context.Background(), tools)
		text += rest
		var got []string
		for _, c := range calls {
			got = append(got, c.Name+" "+string(c.Input))
		}
		if name == "a MiniMax call with its delimiter" {
			// The prefix is not a declared XML namespace; the parser keeps it
			// only when the element reads as a tool call.
			if text != "" {
				t.Errorf("%s: text %q", name, text)
			}
			continue
		}
		if text != tt.text || strings.Join(got, ";") != tt.calls {
			t.Errorf("%s: text %q calls %q, want %q %q", name, text, got, tt.text, tt.calls)
		}
	}
}

func TestInlineCallMarkupTooLargeIsDropped(t *testing.T) {
	b := &inlineCallStream{log: slog.New(slog.DiscardHandler)}
	if got := b.add("x" + miniMaxInvoke); got != "x" {
		t.Fatalf("prose %q", got)
	}
	if got := b.add(strings.Repeat("a", maxSSEEvent)); got != "" || b.held.Len() != 0 {
		t.Fatalf("held %d, out %q", b.held.Len(), got)
	}
	if got := b.add("more"); got != "" {
		t.Fatalf("after the limit: %q", got)
	}
	if text, calls := b.finish(context.Background(), nil); text != "" || calls != nil {
		t.Fatalf("%q %v", text, calls)
	}
}

func TestAlertsOfAPrometheusServer(t *testing.T) {
	const list = `{"status":"success","data":{"alerts":[
		{"labels":{"alertname":"Down","cluster":"prod"},"annotations":{"summary":"s"},"state":"firing","activeAt":"2026-03-04T05:06:07Z"},
		{"labels":{"alertname":"Other","cluster":"dev"},"state":"pending"}]}}`
	for name, tt := range map[string]struct {
		paths map[string]string
		want  string
		err   string
	}{
		"prometheus":                   {paths: map[string]string{"/api/v1/alerts": list}, want: "Down"},
		"vmalert behind the query API": {paths: map[string]string{"/vmalert/api/v1/alerts": list}, want: "Down"},
		"neither":                      {err: promNoEndpointMsg},
		"an error document":            {paths: map[string]string{"/api/v1/alerts": `{"status":"error","error":"boom"}`}, err: "boom"},
		"not a list of alerts":         {paths: map[string]string{"/api/v1/alerts": `{"status":"success","data":[1]}`}, err: "not a list of alerts"},
	} {
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, ok := tt.paths[r.URL.Path]
				if !ok {
					http.NotFound(w, r)
					return
				}
				_, _ = io.WriteString(w, body)
			}))
			defer srv.Close()
			ep, err := NewPromEndpoint(nil, PromSpec{URL: srv.URL, Filter: `cluster="prod"`}, srv.Client())
			if err != nil {
				t.Fatal(err)
			}
			got, err := ep.Alerts(context.Background())
			if tt.err != "" {
				if err == nil || !strings.Contains(err.Error(), tt.err) || got != nil {
					t.Fatalf("%v %v", got, err)
				}
				return
			}
			at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
			if err != nil || len(got) != 1 || got[0].Labels["alertname"] != tt.want || got[0].State != "firing" || got[0].Annotations["summary"] != "s" || !got[0].ActiveAt.Equal(at) {
				t.Fatalf("%+v %v", got, err)
			}
		})
	}
}

func TestDecodeOverrideRefusals(t *testing.T) {
	for name, in := range map[string]string{
		"too large":             `"` + strings.Repeat("a", MaxDocBytes) + `"`,
		"not JSON":              `{`,
		"unknown field":         `{"_partial":true,"nope":1}`,
		"legacy not a document": `{"nope":1}`,
	} {
		if _, err := DecodeOverride([]byte(in)); !errors.Is(err, ErrInvalidConfig) {
			t.Errorf("%s: %v", name, err)
		}
	}
	ov, err := DecodeOverride([]byte(`{"_partial":true,"groupLimits":{"k9w:viewer":{"requestsPerMinute":3}}}`))
	if err != nil || ov.AllowedGroups != nil || ov.GroupLimits == nil || len(*ov.GroupLimits) != 1 {
		t.Fatalf("%+v %v", ov, err)
	}
}

func TestDiffConfigKeepsChangedLimitsOnly(t *testing.T) {
	base := ConfigDoc{}
	next := ConfigDoc{}
	next.Limits.CompactAt, next.Limits.KeepToolResults = 7, 3
	next.OwnKeyLimits.TokensPerDay = 11
	next.UserLimits = map[string]RateLimits{"ann": {RequestsPerMinute: 2}}
	ov := DiffConfig(next, base)
	if ov.Limits == nil || *ov.Limits.CompactAt != 7 || *ov.Limits.KeepToolResults != 3 || ov.Limits.TokensPerDay != nil {
		t.Fatalf("limits %+v", ov.Limits)
	}
	if ov.OwnKeyLimits == nil || *ov.OwnKeyLimits.TokensPerDay != 11 || ov.OwnKeyLimits.RequestsPerMinute != nil {
		t.Fatalf("own key limits %+v", ov.OwnKeyLimits)
	}
	if ov.UserLimits == nil || (*ov.UserLimits)["ann"].RequestsPerMinute != 2 || ov.GroupLimits != nil {
		t.Fatalf("user limits %+v", ov.UserLimits)
	}
}

func TestConfigEquality(t *testing.T) {
	if cloneProviderDocs(nil) != nil {
		t.Error("nil providers became a list")
	}
	if !boolPtrVal(nil, true) || boolPtrVal(new(bool), true) {
		t.Error("boolPtrVal")
	}
	p := func(label string, models ...ModelConfig) []ProviderDoc {
		return []ProviderDoc{{ID: "a", Label: label, Models: models}}
	}
	// An empty label is the ID, on both sides.
	if !equalProviderDocs(p(""), p("a")) || !equalProviderDocs(p("a"), p("")) || equalProviderDocs(p("b"), p("")) {
		t.Error("provider labels")
	}
	m := ModelConfig{ID: "m"}
	if !equalModelConfigs([]ModelConfig{m}, []ModelConfig{{ID: "m", Label: "m"}}) {
		t.Error("an empty model label is the ID")
	}
	if equalModelConfigs([]ModelConfig{m}, nil) || equalModelConfigs([]ModelConfig{m}, []ModelConfig{{ID: "n"}}) {
		t.Error("different models compare equal")
	}
	a, b := MetricsDoc{Prometheus: &PrometheusDoc{URL: "a"}}, MetricsDoc{Prometheus: &PrometheusDoc{URL: "a"}}
	if !equalMetricsDoc(a, b) || equalMetricsDoc(a, MetricsDoc{}) || !equalMetricsDoc(MetricsDoc{}, MetricsDoc{}) {
		t.Error("metrics documents")
	}
}

func TestMetricsCallTimeoutQueryBounds(t *testing.T) {
	if got, one := metricsCallTimeout(time.Second, 10*time.Second, 0), metricsCallTimeout(time.Second, 10*time.Second, 1); got != one {
		t.Errorf("no query counts as one: %v != %v", got, one)
	}
	if got, most := metricsCallTimeout(time.Second, 10*time.Second, maxMetricQueries+5), metricsCallTimeout(time.Second, 10*time.Second, maxMetricQueries); got != most {
		t.Errorf("queries are capped: %v != %v", got, most)
	}
}
