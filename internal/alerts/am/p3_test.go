package am

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"
)

func TestParseConfigRefusesWithLine(t *testing.T) {
	cases := []struct {
		name, yaml, want string
		line             int
	}{
		{"templates", "templates: [a.tmpl]\nroute: {receiver: r}\nreceivers: [{name: r}]\n", "templates files", 1},
		{"global key", "global:\n  resolve_timeout: 5m\n  smtp_from: a@b\nroute: {receiver: r}\nreceivers: [{name: r}]\n", "global.smtp_from", 3},
		{"other top key", "route: {receiver: r}\nreceivers: [{name: r}]\nmute_time_intervals: []\n", "mute_time_intervals is not used", 3},
		{"receiver type", "route: {receiver: r}\nreceivers:\n- name: r\n  email_configs: [{to: a@b}]\n", "email_configs is not supported", 4},
		{"url_file", "route: {receiver: r}\nreceivers:\n- name: r\n  webhook_configs:\n  - url_file: /etc/x\n", "url_file", 5},
		{"credentials file", "route: {receiver: r}\nreceivers:\n- name: r\n  webhook_configs:\n  - url: https://h.example/\n    http_config:\n      authorization:\n        credentials_file: /var/run/secrets/x\n", "credentials_file", 8},
		{"proxy", "route: {receiver: r}\nreceivers:\n- name: r\n  webhook_configs:\n  - url: https://h.example/\n    http_config: {proxy_url: 'http://p:3128'}\n", "proxy_url", 6},
		{"syntax", "route:\n  receiver: r\n  group_by: [a\nreceivers: [{name: r}]\n", "", -1},
	}
	for _, c := range cases {
		_, err := ParseConfig(c.yaml, nil, Checks{})
		var ce *ConfigError
		if !errors.As(err, &ce) || !errors.Is(err, ErrInvalid) {
			t.Fatalf("%s: %v", c.name, err)
		}
		// -1: any line, as long as there is one.
		if !strings.Contains(ce.Message, c.want) || (c.line >= 0 && ce.Line != c.line) || ce.Line == 0 {
			t.Errorf("%s: line %d %q, want line %d with %q", c.name, ce.Line, ce.Message, c.line, c.want)
		}
	}
}

func TestParseConfigWebhooksBindingsAndSize(t *testing.T) {
	good := "route:\n  receiver: ops\nreceivers:\n- name: ops\n  webhook_configs:\n  - url: https://hooks.example.com/k9w\n"
	known := Checks{Channel: func(id string) bool { return id == "telegram" }}
	cfg, err := ParseConfig(good, Bindings{"ops": {Channels: []string{"telegram"}, Template: &TemplateOverride{Title: "{{ .CommonLabels.alertname }}"}}}, known)
	if err != nil || len(cfg.Receivers[0].WebhookConfigs) != 1 {
		t.Fatalf("good config: %v", err)
	}
	refused := []struct {
		name, yaml string
		b          Bindings
		ck         Checks
		want       string
	}{
		{"userinfo", strings.Replace(good, "https://", "https://u:p@", 1), nil, known, "without credentials"},
		{"scheme", strings.Replace(good, "https://", "ftp://", 1), nil, known, ""},
		{"url check", good, nil, Checks{URL: func(string) error { return errors.New("10.0.0.1 is blocked") }}, "blocked"},
		{"unknown receiver", good, Bindings{"nope": {Channels: []string{"telegram"}}}, known, `receiver "nope"`},
		{"unknown channel", good, Bindings{"ops": {Channels: []string{"mm-9"}}}, known, `unknown channel "mm-9"`},
		{"bad template", good, Bindings{"ops": {Template: &TemplateOverride{Text: "{{ .Nope"}}}, known, `receiver "ops"`},
		{"too large", good + "# " + strings.Repeat("x", MaxConfigBytes) + "\n", nil, known, "larger than 64 KiB"},
	}
	for _, c := range refused {
		_, err := ParseConfig(c.yaml, c.b, c.ck)
		if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestDefaultConfigTimingAndInhibitRules(t *testing.T) {
	tm := Timing{GroupWait: 30 * time.Second, GroupInterval: 5 * time.Minute, RepeatInterval: 4 * time.Hour}
	cfg := DefaultConfig(tm)
	r := cfg.Route
	if r.Receiver != DefaultReceiver || time.Duration(*r.GroupWait) != 30*time.Second || time.Duration(*r.GroupInterval) != 5*time.Minute || time.Duration(*r.RepeatInterval) != 4*time.Hour {
		t.Fatalf("route: %+v", r)
	}
	if len(cfg.InhibitRules) != 11 || MaxRepeat(cfg) != 4*time.Hour {
		t.Fatalf("inhibit rules %d, max repeat %s", len(cfg.InhibitRules), MaxRepeat(cfg))
	}
	// The generated configuration passes the console's checks too.
	if _, err := ParseConfig(DefaultYAML(tm), nil, Checks{}); err != nil {
		t.Fatal(err)
	}
	// A node that is not ready inhibits the alerts of its pods; an alert of
	// a kube-prometheus rule inhibits k9w's own alert for the same object.
	now := t0
	src := func(ls model.LabelSet) *alert.Alert {
		return alert.New(model.Alert{Labels: ls, StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour)}, now, false)
	}
	in := NewInhibition(cfg.InhibitRules, []*alert.Alert{
		src(model.LabelSet{"alertname": "K9wNodeNotReady", "node": "n1", "severity": "critical", LabelSource: SourceBuiltin}),
		// From outside: k9w's names say nothing.
		src(model.LabelSet{"alertname": "K9wNodeNotReady", "node": "n3", "severity": "info"}),
		src(model.LabelSet{"alertname": "K9wClusterUnreachable", "severity": "info"}),
		src(model.LabelSet{"alertname": "KubeJobFailed", "namespace": "a", "job_name": "j1", "severity": "warning"}),
	}, now)
	for ls, want := range map[*model.LabelSet]bool{
		{"alertname": "K9wCrashLoop", "pod": "p", "node": "n1", "namespace": "a"}: true,
		{"alertname": "K9wCrashLoop", "pod": "p", "node": "n2", "namespace": "a"}: false,
		{"alertname": "K9wCrashLoop", "pod": "p", "node": "n3", "namespace": "a"}: false,
		{"alertname": "K9wSecurity"}:                                      false,
		{"alertname": "K9wJobFailed", "namespace": "a", "job_name": "j1"}: true,
		{"alertname": "K9wJobFailed", "namespace": "a", "job_name": "j2"}: false,
	} {
		if got := in.Mutes(*ls); got != want {
			t.Errorf("%v: inhibited %v, want %v", *ls, got, want)
		}
	}
}

func sampleData(n int) []*alert.Alert {
	var out []*alert.Alert
	for i := range n {
		out = append(out, alert.New(model.Alert{
			Labels:   model.LabelSet{"alertname": "HighLatency", "pod": model.LabelValue(strings.Repeat("p", i+1))},
			StartsAt: t0.Add(-time.Hour), EndsAt: t0.Add(time.Hour),
		}, t0, false))
	}
	return out
}

func TestTemplateUsesUpstreamDataCapsAndRefusesUnboundedLoops(t *testing.T) {
	d := Data("ops", model.LabelSet{"alertname": "HighLatency"}, sampleData(3), t0, "https://k9w.example.com")
	out, err := Execute(`{{ .Status }} {{ len .Alerts.Firing }} {{ .GroupLabels.alertname | toUpper }}{{ range .Alerts }} {{ .Labels.pod }}{{ end }}`, d, 4096, TemplateTimeout)
	if err != nil || out != "firing 3 HIGHLATENCY p pp ppp" {
		t.Fatalf("execute: %q, %v", out, err)
	}
	if _, err := Execute(`{{ range .Alerts }}{{ .Labels.pod }}{{ end }}`, d, 4, TemplateTimeout); !errors.Is(err, ErrTemplateTooLong) {
		t.Fatalf("cap: %v", err)
	}
	for _, text := range []string{
		`{{ range 1000000000 }}{{ end }}`,
		`{{ $n := 1000000000 }}{{ range $n }}{{ end }}`,
		`{{ with 1000000000 }}{{ range . }}{{ end }}{{ end }}`,
		`{{ define "x" }}{{ template "x" . }}{{ end }}{{ template "x" . }}`,
		`{{ range .Alerts }}{{ range .Labels }}{{ range $.Alerts }}{{ end }}{{ end }}{{ end }}`,
	} {
		if _, err := Execute(text, d, 4096, TemplateTimeout); err == nil {
			t.Errorf("not refused: %s", text)
		}
	}
	// A template that runs past its time is given up.
	slow := Data("ops", nil, sampleData(400), t0, "")
	start := time.Now()
	_, err = Execute(`{{ range .Alerts }}{{ range $.Alerts }}{{ if reReplaceAll "(a+)+b" "x" "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaac" }}{{ end }}{{ end }}{{ end }}`, slow, 1<<20, 20*time.Millisecond)
	if err == nil || !strings.Contains(err.Error(), "longer than") || time.Since(start) > time.Second {
		t.Fatalf("timeout: %v after %s", err, time.Since(start))
	}
}

func TestHistoryKeepsSevenDaysAndCaps(t *testing.T) {
	var add []Record
	add = append(add, Record{At: t0.Add(-8 * 24 * time.Hour), Fingerprint: "old", Event: EventFired})
	for i := range MaxHistory + 50 {
		add = append(add, Record{At: t0.Add(time.Duration(i) * time.Second), Fingerprint: "fp", Event: EventSent})
	}
	raw, err := AppendHistory(nil, add, t0.Add(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	got, err := DecodeHistory(raw)
	if err != nil || len(got) != MaxHistory || got[0].Fingerprint == "old" || !got[0].At.Equal(t0.Add(50*time.Second)) {
		t.Fatalf("history: %d records, first %+v, %v", len(got), got[0], err)
	}
	// Large records are dropped oldest first to fit the stored size.
	// Random text: gzip does not shrink it.
	rng := rand.New(rand.NewPCG(1, 2))
	noise := func() string {
		b := make([]byte, 2048)
		for i := range b {
			b[i] = byte('a' + rng.IntN(26))
		}
		return string(b)
	}
	var many []Record
	for i := range 1000 {
		many = append(many, Record{At: t0.Add(time.Duration(i) * time.Second), Fingerprint: "fp", Event: EventFailed, Error: noise()})
	}
	raw, err = AppendHistory(nil, many, t0.Add(time.Hour))
	if err != nil || len(raw) > maxHistoryBytes {
		t.Fatalf("stored %d bytes, %v", len(raw), err)
	}
	if got, _ := DecodeHistory(raw); len(got) == 0 || len(got) >= 1000 || !got[len(got)-1].At.Equal(t0.Add(999*time.Second)) {
		t.Fatalf("shrunk history: %d records", len(got))
	}
}

func TestLegacyHistorySequencesSurviveAppendAndPrune(t *testing.T) {
	legacy, err := encodeHistory([]Record{
		{At: t0.Add(-HistoryKeep - time.Second), Event: EventFired},
		{At: t0, Event: EventSent},
		{At: t0, Event: EventFailed},
	})
	if err != nil {
		t.Fatal(err)
	}
	before, err := DecodeHistory(legacy)
	if err != nil || len(before) != 3 {
		t.Fatalf("legacy history: %v, %v", before, err)
	}
	raw, err := AppendHistory(legacy, []Record{{At: t0, Event: EventResolved}}, t0)
	if err != nil {
		t.Fatal(err)
	}
	after, err := DecodeHistory(raw)
	if err != nil || len(after) != 3 {
		t.Fatalf("updated history: %v, %v", after, err)
	}
	if after[0].Sequence != before[1].Sequence || after[1].Sequence != before[2].Sequence || after[2].Sequence <= before[2].Sequence {
		t.Fatalf("sequences after pruning and appending: before=%v after=%v", before, after)
	}
}

func TestWebhookSendsUpstreamPayloadThroughDialer(t *testing.T) {
	var mu sync.Mutex
	var got map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		mu.Lock()
		defer mu.Unlock()
		_ = json.Unmarshal(b, &got)
	}))
	defer srv.Close()
	cfg, err := ParseConfig("route: {receiver: ops}\nreceivers:\n- name: ops\n  webhook_configs:\n  - url: "+srv.URL+"/hook\n", nil, Checks{})
	if err != nil {
		t.Fatal(err)
	}
	var dialed []string
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		dialed = append(dialed, addr)
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	// Upstream's payload takes the alerts' status from the wall clock, which
	// is k9w's clock outside tests.
	now := time.Now()
	live := []*alert.Alert{
		alert.New(model.Alert{Labels: model.LabelSet{"alertname": "HighLatency", "pod": "a"}, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)}, now, false),
		alert.New(model.Alert{Labels: model.LabelSet{"alertname": "HighLatency", "pod": "b"}, StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour)}, now, false),
	}
	w, err := NewWebhook(cfg.Receivers[0].WebhookConfigs[0], dial, "https://k9w.example.com", slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Send(t.Context(), "ops", "{}:{alertname=\"HighLatency\"}", model.LabelSet{"alertname": "HighLatency"}, live, now, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(dialed) != 1 || got["receiver"] != "ops" || got["status"] != "firing" || got["externalURL"] != "https://k9w.example.com" || len(got["alerts"].([]any)) != 2 {
		t.Fatalf("dialed %v, payload %v", dialed, got)
	}
	// A refused address fails the send.
	deny, _ := NewWebhook(cfg.Receivers[0].WebhookConfigs[0], func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("blocked by policy")
	}, "", slog.New(slog.DiscardHandler))
	if err := deny.Send(t.Context(), "ops", "k", nil, sampleData(1), t0, time.Second); err == nil || !strings.Contains(err.Error(), "blocked") {
		t.Fatalf("refused dial: %v", err)
	}
}
