package am

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-openapi/strfmt"
	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/alertmanager/api/v2/models"
	"github.com/prometheus/common/model"
)

func webhookYAML(url, extra string) string {
	return "route:\n  receiver: r\nreceivers:\n- name: r\n  webhook_configs:\n  - url: " + url + "\n" + extra
}

// No way of writing it makes a receiver read a file of the k9w pod.
func TestParseConfigNeverReadsFiles(t *testing.T) {
	secret := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(secret, []byte("canary"), 0o600); err != nil {
		t.Fatal(err)
	}
	http := func(s string) string { return webhookYAML("https://h.example/", "    http_config: "+s+"\n") }
	withLabels := func(anchor, httpConfig string) string {
		return "route:\n  receiver: r\n  routes:\n  - matchers: [a=b]\n    receiver: r\n    labels: &a " + anchor + "\nreceivers:\n- name: r\n  webhook_configs:\n  - url: https://h.example/\n    http_config: " + httpConfig + "\n"
	}
	for name, y := range map[string]string{
		"header files":        http("{http_headers: {X-Leak: {files: [" + secret + "]}}}"),
		"credentials file":    http("{authorization: {credentials_file: " + secret + "}}"),
		"bearer token file":   http("{bearer_token_file: " + secret + "}"),
		"password file":       http("{basic_auth: {username: u, password_file: " + secret + "}}"),
		"ca file":             http("{tls_config: {ca_file: " + secret + "}}"),
		"secret reference":    http("{authorization: {credentials_ref: x}}"),
		"binary key":          http("{authorization: {!!binary Y3JlZGVudGlhbHNfZmlsZQ==: " + secret + "}}"),
		"binary http_config":  webhookYAML("https://h.example/", "    !!binary aHR0cF9jb25maWc=: {bearer_token_file: "+secret+"}\n"),
		"alias":               withLabels("{credentials_file: "+secret+"}", "{authorization: *a}"),
		"merge":               withLabels("{credentials_file: "+secret+"}", "{authorization: {<<: *a}}"),
		"aliased proxy":       withLabels("{proxy_url: 'http://p.example:3128'}", "*a"),
		"aliased environment": withLabels("{bearer_token_file: "+secret+"}", "{<<: *a}"),
	} {
		if cfg, err := ParseConfig(y, nil, Checks{}); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: accepted (%v, %v)", name, cfg != nil, err)
		}
	}
	// What needs no file still works, anchors included.
	for name, y := range map[string]string{
		"headers":     http("{http_headers: {X-Team: {values: [ops], secrets: [s3]}}}"),
		"credentials": http("{authorization: {type: Bearer, credentials: abc}, follow_redirects: false, enable_http2: false}"),
		"bearer":      http("{bearer_token: abc}"),
		"basic auth":  http("{basic_auth: {username: u, password: p}, tls_config: {server_name: h, insecure_skip_verify: true, min_version: TLS12}}"),
		"none":        webhookYAML("https://h.example/", ""),
		"anchor":      strings.Replace(http("&h {bearer_token: abc}"), "webhook_configs:\n", "webhook_configs:\n  - {url: 'https://i.example/', http_config: {bearer_token: x}}\n", 1),
	} {
		if _, err := ParseConfig(y, nil, Checks{Save: true}); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// Values that a template builds and never writes are bounded, whichever way
// they grow.
func TestTemplateValuesAreBounded(t *testing.T) {
	grow := map[string]string{
		"assign":   `{{$a := "xxxxxxxx"}}` + strings.Repeat(`{{$a = printf "%s%s" $a $a}}`, 40) + `{{len $a}}`,
		"with":     strings.Repeat(`{{with print "xxxx" . .}}`, 60) + strings.Repeat(`{{end}}`, 60),
		"index":    `{{len (printf "%[1]s%[1]s%[1]s" "x")}}`,
		"width":    `{{len (printf "%100000d" 1)}}`,
		"star":     `{{len (printf "%*d" 100000 1)}}`,
		"replace":  `{{$a := printf "%900d" 1}}{{$a = reReplaceAll " " $a $a}}{{$a = reReplaceAll "" $a $a}}{{len $a}}`,
		"join":     `{{$a := printf "%999d" 1}}{{$a = print $a $a $a $a $a $a $a $a $a $a $a $a $a $a $a $a $a $a $a $a}}{{len (join $a (stringSlice ` + strings.Repeat(`"" `, 60) + `))}}`,
		"lists":    `{{$l := list 1 1 1 1}}` + strings.Repeat(`{{$l = list $l $l $l $l}}`, 30) + `{{len (toJson $l)}}`,
		"maps":     `{{$l := dict "a" 1}}` + strings.Repeat(`{{$l = dict "a" $l "b" $l "c" $l}}`, 30) + `{{len (toJson $l)}}`,
		"many":     `{{len (print ` + strings.Repeat(`1 `, 100) + `)}}`,
		"all work": `{{$a := "x"}}` + strings.Repeat(`{{$a = print $a $a}}`, 15) + strings.Repeat(`{{$b := toUpper $a}}`, 600),
	}
	for name, text := range grow {
		start := time.Now()
		if err := CheckTemplate(&TemplateOverride{Text: text}); err == nil {
			t.Errorf("%s: accepted", name)
		}
		if d := time.Since(start); d > time.Second {
			t.Errorf("%s took %s", name, d)
		}
	}
	for _, text := range []string{
		`{{ range .Alerts }}{{ .Labels.alertname | toUpper }} {{ printf "%-20s|%05.1f|%d%%" .Labels.severity 1.5 3 }}{{ end }}`,
		`{{ $n := len .Alerts }}{{ if gt $n 0 }}{{ $n }} firing{{ end }} {{ .CommonLabels.SortedPairs.Values | join ", " }}`,
		`{{ reReplaceAll "ex(.*)" "$1" .CommonAnnotations.summary }} {{ urlquery .CommonLabels.alertname }} {{ html "<b>" }} {{ js "'" }} {{ println 1 }}`,
		`{{ toJson (dict "text" .CommonAnnotations.summary "n" (list 1 2)) }}{{ join "," (stringSlice "a" "b") }}{{ date "2006" now }}`,
	} {
		if err := CheckTemplate(&TemplateOverride{Text: text}); err != nil {
			t.Errorf("%s: %v", text, err)
		}
	}
	if err := CheckTemplate(&TemplateOverride{Text: `{{ join "," 3 }}`}); err == nil || !strings.Contains(err.Error(), "slice") {
		t.Errorf("join of a number: %v", err)
	}
}

func TestWebhookPayloadAndAnswer(t *testing.T) {
	var got string
	status := 200
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var m map[string]any
		_ = json.NewDecoder(r.Body).Decode(&m)
		got, _ = m["text"].(string)
		w.WriteHeader(status)
		_, _ = w.Write([]byte("INTERNAL-BODY\nsecond line"))
	}))
	defer srv.Close()
	bomb := `{{$a := "xxxxxxxx"}}` + strings.Repeat(`{{$a = printf "%s%s" $a $a}}`, 22) + `{{len $a}}`
	send := func(payload string, ck Checks) error {
		cfg, err := ParseConfig(webhookYAML(srv.URL, "    payload: {text: '"+payload+"', n: 1}\n"), nil, ck)
		if err != nil {
			return err
		}
		w, err := NewWebhook(cfg.Receivers[0].WebhookConfigs[0], (&net.Dialer{}).DialContext, "", nil)
		if err != nil {
			t.Fatal(err)
		}
		a := alert.New(model.Alert{Labels: model.LabelSet{"alertname": "Up"}, StartsAt: t0, EndsAt: t0.Add(time.Hour)}, t0, false)
		return w.Send(context.Background(), "r", "g", model.LabelSet{"alertname": "Up"}, []*alert.Alert{a}, t0, 5*time.Second)
	}
	if err := send("{{ .CommonLabels.alertname }}!", Checks{Save: true}); err != nil || got != "Up!" {
		t.Fatalf("payload %q, %v", got, err)
	}
	if err := send(bomb, Checks{Save: true}); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "payload") {
		t.Fatalf("saving a payload that grows: %v", err)
	}
	// One that an earlier version stored is refused when it is sent.
	got = ""
	if err := send(bomb, Checks{}); err == nil || got != "" {
		t.Fatalf("sending it: %q, %v", got, err)
	}
	status = 400
	if err := send("x", Checks{}); err == nil || !strings.Contains(err.Error(), "400") || strings.Contains(err.Error(), "INTERNAL") || strings.Contains(err.Error(), "second") {
		t.Fatalf("the answer of the webhook: %v", err)
	}
	srv.Close()
	if err := send("x", Checks{}); err == nil {
		t.Fatal("a webhook that is gone")
	}
}

func TestSilenceSizes(t *testing.T) {
	now := t0
	post := func(edit func(*models.PostableSilence)) *models.PostableSilence {
		start, end, by, comment := strfmt.DateTime(now), strfmt.DateTime(now.Add(time.Hour)), "ann", "why"
		name, value, re := "namespace", "shop", false
		s := &models.PostableSilence{Silence: models.Silence{StartsAt: &start, EndsAt: &end, CreatedBy: &by, Comment: &comment,
			Matchers: models.Matchers{{Name: &name, Value: &value, IsRegex: &re}}, Annotations: models.LabelSet{}}}
		if edit != nil {
			edit(s)
		}
		return s
	}
	long := strings.Repeat("x", 1025)
	for name, edit := range map[string]func(*models.PostableSilence){
		"comment": func(s *models.PostableSilence) { s.Comment = &long },
		"matcher": func(s *models.PostableSilence) { s.Matchers[0].Value = &long },
		"matchers": func(s *models.PostableSilence) {
			for range 40 {
				s.Matchers = append(s.Matchers, s.Matchers[0])
			}
		},
		"annotation": func(s *models.PostableSilence) { s.Annotations["a"] = long },
		"annotations": func(s *models.PostableSilence) {
			for i := range 17 {
				s.Annotations[strings.Repeat("a", i+1)] = ""
			}
		},
		"all": func(s *models.PostableSilence) {
			for i := range 9 {
				s.Annotations[strings.Repeat("a", i+1)] = long[:1000]
			}
		},
	} {
		if _, err := PostableSilence(post(edit), now); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Only k9w says what a mute is about.
	sil, err := PostableSilence(post(func(s *models.PostableSilence) {
		s.Annotations["k9w.io/mute-key"], s.Annotations["team"] = "crashloop/other/api", "ops"
	}), now)
	if err != nil || len(sil.Annotations) != 1 || sil.Annotations["team"] != "ops" {
		t.Fatalf("%v %v", sil, err)
	}

	// One creator cannot take the room of the others, nor all of them that of the other clusters.
	x, err := LoadSilences(nil)
	if err != nil {
		t.Fatal(err)
	}
	fill := func(by string) (n int, err error) {
		for ; n < MaxSilences; n++ {
			sil, perr := PostableSilence(post(func(s *models.PostableSilence) { c := long[:1000]; s.Comment = &c }), now)
			if perr != nil {
				t.Fatal(perr)
			}
			sil.CreatedBy = by
			if _, err = x.Put(sil, now); err != nil {
				return n, err
			}
		}
		return n, nil
	}
	if n, err := fill("ann"); !errors.Is(err, ErrSilenceSpace) || n < 50 {
		t.Fatalf("ann stored %d: %v", n, err)
	}
	if n, err := fill("bob"); !errors.Is(err, ErrSilenceSpace) || n < 50 {
		t.Fatalf("bob stored %d: %v", n, err)
	}
	// Changing one that is stored needs no more room.
	all, _ := x.All()
	next, _ := PostableSilence(post(func(s *models.PostableSilence) {
		s.ID = all[0].Id
		end := strfmt.DateTime(now.Add(2 * time.Hour))
		s.EndsAt = &end
	}), now)
	next.CreatedBy = all[0].CreatedBy
	if _, err := x.Put(next, now); err != nil {
		t.Fatalf("change: %v", err)
	}
	for _, by := range []string{"c", "d", "e"} {
		_, _ = fill(by)
	}
	if b, err := x.Snapshot(); err != nil || len(b) > 300<<10 {
		t.Fatalf("snapshot of %d bytes, %v", len(b), err)
	}
}
