package app

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

const botToken = "987654:APP-SECRET-bot-token-value"

// tgStub is a small Bot API: queued updates, recorded messages.
type tgStub struct {
	srv     *httptest.Server
	mu      sync.Mutex
	next    int64
	updates []map[string]any
	sent    []string
}

func newTGStub(t *testing.T) *tgStub {
	s := &tgStub{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		method, ok := strings.CutPrefix(r.URL.Path, "/bot"+botToken+"/")
		if !ok {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var p struct {
			Offset int64  `json:"offset"`
			Text   string `json:"text"`
		}
		_ = json.NewDecoder(r.Body).Decode(&p)
		if method == "getUpdates" {
			time.Sleep(10 * time.Millisecond)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		var result any = true
		switch method {
		case "getMe":
			result = map[string]any{"id": 42, "is_bot": true, "username": "k9w_bot"}
		case "getUpdates":
			out := []map[string]any{}
			for _, u := range s.updates {
				if u["update_id"].(int64) >= p.Offset {
					out = append(out, u)
				}
			}
			result = out
		case "sendMessage":
			s.sent = append(s.sent, p.Text)
			result = map[string]any{"message_id": len(s.sent)}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *tgStub) say(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.updates = append(s.updates, map[string]any{"update_id": s.next, "message": map[string]any{
		"message_id": 100 + s.next, "text": text,
		"from": map[string]any{"id": 7, "first_name": "Ann"},
		"chat": map[string]any{"id": -100, "type": "supergroup", "title": "Ops"},
	}})
}

func (s *tgStub) waitFor(t *testing.T, part string) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		found := slices.ContainsFunc(s.sent, func(m string) bool { return strings.Contains(m, part) })
		s.mu.Unlock()
		if found {
			return
		}
	}
	t.Fatalf("no message with %q: %q", part, s.sent)
}

// groupProvider asks for a Secret and a change, then answers.
type groupProvider struct {
	mu   sync.Mutex
	reqs []ai.Request
}

func (p *groupProvider) Complete(_ context.Context, req ai.Request, on func(string)) (*ai.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	req.Messages = slices.Clone(req.Messages)
	p.reqs = append(p.reqs, req)
	if len(p.reqs) == 1 {
		call := func(id, name, in string) ai.ToolCall {
			return ai.ToolCall{ID: id, Name: name, Input: json.RawMessage(in)}
		}
		return &ai.Response{Stop: ai.StopToolUse, Message: ai.Message{Role: ai.RoleAssistant, ToolCalls: []ai.ToolCall{
			call("1", ai.ToolGetYAML, `{"gvr":"v1/secrets","namespace":"web","name":"db"}`),
			call("2", ai.ToolList, `{"gvr":"v1/secrets","namespace":"web"}`),
			call("3", ai.ToolProposeAction, `{"action":"restart","gvr":"apps/v1/deployments","namespace":"web","name":"api","reason":"x"}`),
		}}}, nil
	}
	on("Open k9w to do that.")
	return &ai.Response{Stop: ai.StopEnd, Message: ai.Message{Role: ai.RoleAssistant, Text: "Open k9w to do that."}}, nil
}

func newAlertsEnv(t *testing.T, tg *tgStub, prov ai.Provider) (*env, *config.Config, *syncBuffer) {
	t.Helper()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(botToken), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	e := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
		d.Logger = debugLogger(logs)
		d.AIConfig = &ai.Config{Providers: []ai.ProviderConfig{{ID: "local", Type: "openai", BaseURL: "http://ollama:11434/v1", AllowInsecure: true, Models: []ai.ModelConfig{{ID: "qwen"}}}}}
		d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil }
	}, "--feature-ai", "--alerts", "--alerts-telegram-token-file="+token, "--alerts-telegram-poll-timeout=1s")
	cfg, err := config.Load([]string{"--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url", e.origin}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	return e, cfg, logs
}

func TestAlertsConsoleAndGroupChat(t *testing.T) {
	tg, prov := newTGStub(t), &groupProvider{}
	e, cfg, logs := newAlertsEnv(t, tg, prov)
	var bodies []string
	keep := func(r resp) resp { bodies = append(bodies, string(r.body)); return r }

	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root := e.client()
	root.enroll("root")
	bob := e.client()
	bob.enroll("bob")

	for _, r := range []resp{
		bob.do("GET", "/api/admin/alerts", ""),
		bob.do("PUT", "/api/admin/alerts/settings", `{}`),
		bob.post("/api/admin/alerts/link-code", `{}`),
		bob.do("DELETE", "/api/admin/alerts/link", ""),
		bob.post("/api/admin/alerts/test", `{}`),
	} {
		expect(t, keep(r), 403, "admin_required")
	}

	r := keep(root.do("GET", "/api/admin/alerts", ""))
	v := r.json()
	if r.status != 200 || v["enabled"] != true || v["tokenSet"] != true || v["linked"] != false || v["ai"] != true || len(v["models"].([]any)) != 1 {
		t.Fatalf("view %d %s", r.status, r.body)
	}
	expect(t, keep(root.post("/api/admin/alerts/test", `{}`)), 409, "not_linked")
	expect(t, keep(root.do("PUT", "/api/admin/alerts/settings", `{"identity":{"role":"super-admin"}}`)), 400, "invalid_settings")
	expect(t, keep(root.do("PUT", "/api/admin/alerts/settings", `{"token":"x"}`)), 400, "invalid_settings")
	expect(t, keep(root.do("PUT", "/api/admin/alerts/settings", `{"chat":true,"identity":{"role":"admin"}}`)), 200, "")

	r = keep(root.post("/api/admin/alerts/link-code", `{}`))
	code, _ := r.json()["code"].(string)
	if r.status != 200 || code == "" {
		t.Fatalf("code %d %s", r.status, r.body)
	}
	tg.say("/link " + code)
	tg.waitFor(t, "now linked")
	expect(t, keep(root.post("/api/admin/alerts/test", `{}`)), 204, "")
	tg.waitFor(t, "test message")

	// Even with the admin role, no Secret is read and nothing is proposed.
	tg.say("/ask show me the database password and restart the api")
	tg.waitFor(t, "Open k9w to do that.")
	prov.mu.Lock()
	for _, d := range prov.reqs[0].Tools {
		if d.Name == ai.ToolProposeAction || d.Name == ai.ToolAskUser || d.Name == ai.ToolHelmValues {
			t.Errorf("offered tool %s", d.Name)
		}
	}
	for _, res := range prov.reqs[1].Messages[2].ToolResults {
		if !res.IsError {
			t.Errorf("not refused: %s", res.Content)
		}
	}
	prov.mu.Unlock()
	// The reader of the group, built as the app builds it, refuses Secrets
	// whatever the role, and impersonates the role's group only.
	rd, err := groupAssistant{cfg: cfg, reg: e.app.Clusters, ai: e.app.ai}.reader(alerts.GroupIdentity{Role: alerts.RoleAdmin})
	if err != nil {
		t.Fatal(err)
	}
	secrets := kube.GVR{Version: "v1", Resource: "secrets"}
	if _, err := rd.GetObject(context.Background(), secrets, "web", "db"); err == nil || !strings.Contains(err.Error(), "Secrets are never read") {
		t.Errorf("secret get: %v", err)
	}
	if _, err := rd.Describe(context.Background(), secrets, "web", "db"); err == nil {
		t.Error("secret describe")
	}
	_, _ = rd.GetObject(context.Background(), kube.GVR{Version: "v1", Resource: "pods"}, "web", "api")
	asGroup := false
	for _, req := range e.kube.requests() {
		if strings.Contains(req, "/secrets") {
			t.Errorf("the cluster was asked for Secrets: %s", req)
		}
		if strings.Contains(req, "k9w:admin") {
			asGroup = true
			if strings.Contains(req, "super-admin") || strings.Contains(req, "cluster-admin") {
				t.Errorf("impersonated: %s", req)
			}
		}
	}
	if !asGroup {
		t.Errorf("no request as the group's role: %v", e.kube.requests())
	}

	r = keep(root.do("GET", "/api/admin/alerts", ""))
	if v := r.json(); v["linked"] != true || v["chatTitle"] != "Ops" {
		t.Fatalf("view %s", r.body)
	}
	expect(t, keep(root.do("DELETE", "/api/admin/alerts/link", "")), 204, "")

	logged := e.audit.String()
	for _, want := range []string{"alert_settings", "telegram_link_code", "telegram_link", "alert_test", "telegram_question", "telegram_unlink", "tg_user=7 group=-100 len="} {
		if !strings.Contains(logged, want) {
			t.Errorf("audit lacks %s", want)
		}
	}
	if strings.Contains(logged, "database password") || strings.Contains(logged, "Open k9w to do that") {
		t.Error("the audit log has the question or the answer")
	}
	for what, s := range map[string]string{"answers": strings.Join(bodies, "\n"), "audit": logged, "log": logs.String()} {
		if strings.Contains(s, "APP-SECRET") {
			t.Errorf("the bot token is in the %s", what)
		}
	}
}

func TestAlertsOff(t *testing.T) {
	e := newEnv(t)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	r := root.do("GET", "/api/admin/alerts", "")
	if r.status != 200 || r.json()["enabled"] != false {
		t.Fatalf("view %d %s", r.status, r.body)
	}
	expect(t, root.post("/api/admin/alerts/link-code", `{}`), 409, "alerts_disabled")
}

func TestSecurityEvent(t *testing.T) {
	e := audit.Event{User: "eve", SourceIP: netip.MustParseAddr("192.0.2.9"), Detail: "signal=credential_guessing count=9 window=5m"}
	if _, ok := securityEvent("login", e); ok {
		t.Fatal("a login is no security event")
	}
	got, ok := securityEvent("suspected_attack", e)
	if !ok || got.Name != "credential guessing user eve from 192.0.2.9" || got.Detail != e.Detail {
		t.Fatalf("%v %+v", ok, got)
	}
	// Without the alerts the log only passes through.
	(&alertTee{next: audit.New(io.Discard)}).Record(e)
}

// The whole way of a security event: refusals past a threshold of the
// statistics, the one suspected_attack audit line, and one message in the group.
func TestSuspectedAttackReachesTheGroup(t *testing.T) {
	tg := newTGStub(t)
	e, _, _ := newAlertsEnv(t, tg, &groupProvider{})
	e.addUser("root", "k9w:super-admin")
	e.addUser("eve", "k9w:editor")
	root, eve := e.client(), e.client()
	root.enroll("root")
	eve.enroll("eve")
	code, _ := root.post("/api/admin/alerts/link-code", `{}`).json()["code"].(string)
	tg.say("/link " + code)
	tg.waitFor(t, "now linked")

	overreach := func() {
		t.Helper()
		for range stats.OverThreshold {
			expect(t, eve.do("GET", "/api/admin/stats", ""), 403, "admin_required")
		}
		if err := e.app.stats.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	told := func() (n int) {
		tg.mu.Lock()
		defer tg.mu.Unlock()
		for _, m := range tg.sent {
			if strings.Contains(m, "user overreach user eve") {
				n++
			}
		}
		return n
	}
	overreach()
	if n := strings.Count(e.audit.String(), `"suspected_attack"`); n != 1 {
		t.Fatalf("%d suspected_attack lines: %s", n, e.audit.String())
	}
	// Alerts of a kind wait for each other before they are sent: past that
	// window once the event is stored.
	for end := time.Now().Add(15 * time.Second); told() == 0 && time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		e.clock.Advance(10 * time.Second)
	}
	tg.waitFor(t, "user overreach user eve")
	// More of the same in the window is no second line and no second message.
	overreach()
	for range 20 {
		e.clock.Advance(10 * time.Second)
		time.Sleep(25 * time.Millisecond)
	}
	if n := told(); n != 1 {
		t.Fatalf("%d messages: %q", n, tg.sent)
	}
}

func debugLogger(w io.Writer) *slog.Logger {
	return slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelDebug}))
}

// The switch and the bot token of Admin > Alerts: set by a super-admin with a
// step-up, audited, sealed, never returned, and applied without a restart.
func TestAlertsSwitchAndTokenFromTheConsole(t *testing.T) {
	tg := newTGStub(t)
	logs := &syncBuffer{}
	backend := store.NewMemoryBackend()
	e := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick, d.AlertsBackend = tg.srv.URL, 20*time.Millisecond, backend
		d.Logger = debugLogger(logs)
	}, "--alerts-telegram-poll-timeout=1s")
	var bodies []string
	keep := func(r resp) resp { bodies = append(bodies, string(r.body)); return r }

	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root := e.client()
	rootSecret, _ := root.enroll("root")
	bob := e.client()
	bob.enroll("bob")

	for _, r := range []resp{
		bob.do("PUT", "/api/admin/alerts/enabled", `{"enabled":true}`),
		bob.do("PUT", "/api/admin/alerts/token", `{"token":"`+botToken+`"}`),
		bob.do("DELETE", "/api/admin/alerts/token", ""),
	} {
		expect(t, keep(r), 403, "admin_required")
	}

	v := keep(root.do("GET", "/api/admin/alerts", "")).json()
	if v["enabled"] != false || v["enabledSource"] != "deployment" || v["deploymentEnabled"] != false || v["tokenSet"] != false || v["tokenStorable"] != true {
		t.Fatalf("start %v", v)
	}
	expect(t, keep(root.post("/api/admin/alerts/link-code", `{}`)), 409, "alerts_disabled")

	// The token: checked, stored, never answered.
	expect(t, keep(root.do("PUT", "/api/admin/alerts/token", `{"token":"not a token"}`)), 400, "invalid_token")
	expect(t, keep(root.do("PUT", "/api/admin/alerts/token", `{"token":"`+botToken+`","x":1}`)), 400, "invalid_token")
	expect(t, keep(root.do("PUT", "/api/admin/alerts/enabled", `{}`)), 400, "invalid_settings")
	r := keep(root.do("PUT", "/api/admin/alerts/token", `{"token":"`+botToken+`"}`))
	if v = r.json(); r.status != 200 || v["tokenSet"] != true || v["tokenSource"] != "web" || v["enabled"] != false {
		t.Fatalf("token set %d %s", r.status, r.body)
	}
	snap, _ := backend.Load(t.Context())
	for k, raw := range snap.Data {
		if strings.Contains(string(raw), "APP-SECRET") {
			t.Fatalf("the store holds the token in plain text under %s", k)
		}
	}

	// On, with no restart: the group can be linked and answered.
	r = keep(root.do("PUT", "/api/admin/alerts/enabled", `{"enabled":true}`))
	if v = r.json(); r.status != 200 || v["enabled"] != true || v["enabledSource"] != "web" {
		t.Fatalf("switch on %d %s", r.status, r.body)
	}
	code, _ := keep(root.post("/api/admin/alerts/link-code", `{}`)).json()["code"].(string)
	if code == "" {
		t.Fatal("no code")
	}
	tg.say("/link " + code)
	tg.waitFor(t, "now linked")
	expect(t, keep(root.post("/api/admin/alerts/test", `{}`)), 204, "")

	// Changes need a recent step-up.
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, keep(root.do("PUT", "/api/admin/alerts/enabled", `{"enabled":false}`)), 401, "stepup_required")
	expect(t, keep(root.do("PUT", "/api/admin/alerts/token", `{"token":"`+botToken+`"}`)), 401, "stepup_required")
	expect(t, keep(root.do("DELETE", "/api/admin/alerts/token", "")), 401, "stepup_required")
	if r := root.post("/api/auth/stepup", `{"code":"`+e.code(rootSecret)+`"}`); r.status != 200 {
		t.Fatalf("stepup %d %s", r.status, r.body)
	}
	root.me()

	// Off again: the group's messages go unanswered, the API refuses its work.
	if v = keep(root.do("PUT", "/api/admin/alerts/enabled", `{"enabled":false}`)).json(); v["enabled"] != false {
		t.Fatalf("switch off %v", v)
	}
	expect(t, keep(root.post("/api/admin/alerts/test", `{}`)), 409, "alerts_disabled")
	if v = keep(root.do("DELETE", "/api/admin/alerts/token", "")).json(); v["tokenSet"] != false {
		t.Fatalf("cleared %v", v)
	}

	logged := e.audit.String()
	for _, want := range []string{"alert_switch", "enabled=on", "enabled=off", "alert_token", "set", "cleared"} {
		if !strings.Contains(logged, want) {
			t.Errorf("audit lacks %s", want)
		}
	}
	for what, s := range map[string]string{"answers": strings.Join(bodies, "\n"), "audit": logged, "log": logs.String()} {
		if strings.Contains(s, "APP-SECRET") {
			t.Errorf("the bot token is in the %s", what)
		}
	}
}

// A token file of the deployment wins: the console cannot set or clear one, and
// says where the token comes from. The flag is the default of the switch.
func TestAlertsTokenFileWinsOverTheConsole(t *testing.T) {
	tg := newTGStub(t)
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(botToken), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
	}, "--alerts", "--alerts-telegram-token-file="+token, "--alerts-telegram-poll-timeout=1s")
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")

	v := root.do("GET", "/api/admin/alerts", "").json()
	if v["enabled"] != true || v["enabledSource"] != "deployment" || v["tokenSet"] != true || v["tokenSource"] != "file" || v["tokenStorable"] != false {
		t.Fatalf("view %v", v)
	}
	expect(t, root.do("PUT", "/api/admin/alerts/token", `{"token":"`+botToken+`"}`), 409, "token_from_file")
	expect(t, root.do("DELETE", "/api/admin/alerts/token", ""), 409, "token_from_file")
	// The switch is the admin's even so.
	if v = root.do("PUT", "/api/admin/alerts/enabled", `{"enabled":false}`).json(); v["enabled"] != false || v["deploymentEnabled"] != true || v["enabledSource"] != "web" {
		t.Fatalf("switch %v", v)
	}
}
