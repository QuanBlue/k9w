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
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

const (
	botToken  = "987654:APP-SECRET-bot-token-value"
	botToken2 = "112233:SECOND-SECRET-bot-token-xyz"
)

const (
	alertsOverviewPath = "/api/admin/alerts"
	defaultAlertsPath  = "/api/admin/clusters/default/alerts"
	prodAlertsPath     = "/api/admin/clusters/prod/alerts"
)

// tgStub is a small Bot API supporting one or more tokens: queued updates,
// recorded messages.
type tgStub struct {
	srv     *httptest.Server
	mu      sync.Mutex
	next    int64
	tokens  map[string]bool
	updates map[string][]map[string]any
	sent    []string
}

func newTGStub(t *testing.T) *tgStub {
	s := &tgStub{
		tokens:  map[string]bool{botToken: true, botToken2: true},
		updates: map[string][]map[string]any{},
	}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, "/bot")
		tok, method, cut := strings.Cut(rest, "/")
		if !ok || !cut || !s.tokens[tok] {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var p struct {
			Offset    int64  `json:"offset"`
			MessageID int    `json:"message_id"`
			Text      string `json:"text"`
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
		case "getChatMember":
			result = map[string]any{"status": "administrator", "user": map[string]any{"id": 42, "is_bot": true}}
		case "getUpdates":
			out := []map[string]any{}
			for _, u := range s.updates[tok] {
				if u["update_id"].(int64) >= p.Offset {
					out = append(out, u)
				}
			}
			result = out
		case "sendMessage":
			s.sent = append(s.sent, p.Text)
			result = map[string]any{"message_id": len(s.sent)}
		case "editMessageText":
			if p.MessageID >= 1 && p.MessageID <= len(s.sent) {
				s.sent[p.MessageID-1] = p.Text
			}
			result = map[string]any{"message_id": p.MessageID}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *tgStub) say(text string) {
	s.sayOn(botToken, -100, text)
}

func (s *tgStub) sayOn(tok string, chatID int64, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.updates[tok] = append(s.updates[tok], map[string]any{"update_id": s.next, "message": map[string]any{
		"message_id": 100 + s.next, "text": text,
		"from": map[string]any{"id": 7, "first_name": "Ann"},
		"chat": map[string]any{"id": chatID, "type": "supergroup", "title": "Ops"},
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
	// propose is the input of one propose_action call to make next.
	propose string
}

func (p *groupProvider) Complete(_ context.Context, req ai.Request, on func(string)) (*ai.Response, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	req.Messages = slices.Clone(req.Messages)
	p.reqs = append(p.reqs, req)
	if in := p.propose; in != "" {
		p.propose = ""
		return &ai.Response{Stop: ai.StopToolUse, Message: ai.Message{Role: ai.RoleAssistant, ToolCalls: []ai.ToolCall{{ID: "p", Name: ai.ToolProposeAction, Input: json.RawMessage(in)}}}}, nil
	}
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

func newAlertsEnv(t *testing.T, tg *tgStub, prov ai.Provider, extra ...string) (*env, *config.Config, *syncBuffer) {
	t.Helper()
	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(botToken), 0o600); err != nil {
		t.Fatal(err)
	}
	logs := &syncBuffer{}
	flags := append([]string{"--feature-ai", "--alerts", "--alerts-telegram-token-file=" + token, "--alerts-telegram-poll-timeout=1s"}, extra...)
	e := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
		d.Logger = debugLogger(logs)
		d.AIConfig = &ai.Config{Providers: []ai.ProviderConfig{{ID: "local", Type: "openai", BaseURL: "http://ollama:11434/v1", AllowInsecure: true, Models: []ai.ModelConfig{{ID: "qwen"}}}}}
		d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil }
	}, flags...)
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
		bob.do("GET", alertsOverviewPath, ""),
		bob.do("GET", defaultAlertsPath, ""),
		bob.do("PUT", defaultAlertsPath+"/settings", `{}`),
		bob.post(defaultAlertsPath+"/link-code", `{}`),
		bob.do("DELETE", defaultAlertsPath+"/link", ""),
		bob.post(defaultAlertsPath+"/test", `{}`),
	} {
		expect(t, keep(r), 403, "admin_required")
	}

	// Overview lists primary cluster.
	ov := keep(root.do("GET", alertsOverviewPath, "")).json()
	rows, _ := ov["clusters"].([]any)
	if ov["superAdmin"] != true || len(rows) != 1 || rows[0].(map[string]any)["cluster"] != "default" {
		t.Fatalf("overview %v", ov)
	}

	r := keep(root.do("GET", defaultAlertsPath, ""))
	v := r.json()
	if r.status != 200 || v["cluster"] != "default" || v["enabled"] != true || v["tokenSet"] != true || v["canManageBot"] != true || v["linked"] != false || v["ai"] != true || len(v["models"].([]any)) != 1 {
		t.Fatalf("view %d %s", r.status, r.body)
	}
	expect(t, keep(root.do("GET", "/api/admin/clusters/missing/alerts", "")), 404, "unknown_cluster")
	expect(t, keep(root.post(defaultAlertsPath+"/test", `{}`)), 409, "not_linked")
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/settings", `{"identity":{"role":"super-admin"}}`)), 400, "invalid_settings")
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/settings", `{"token":"x"}`)), 400, "invalid_settings")
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/settings", `{"chat":true,"identity":{"role":"admin"}}`)), 200, "")

	r = keep(root.post(defaultAlertsPath+"/link-code", `{}`))
	code, _ := r.json()["code"].(string)
	if r.status != 200 || code == "" {
		t.Fatalf("code %d %s", r.status, r.body)
	}
	tg.say("/link " + code)
	tg.waitFor(t, "Group linked to k9w")
	expect(t, keep(root.post(defaultAlertsPath+"/test", `{}`)), 204, "")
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
	rd, err := groupAssistant{cfg: cfg, reg: e.app.Clusters, ai: e.app.ai}.reader(clusters.DefaultID, alerts.GroupIdentity{Role: alerts.RoleAdmin}, false, nil)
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

	r = keep(root.do("GET", defaultAlertsPath, ""))
	if v := r.json(); v["linked"] != true || v["chatTitle"] != "Ops" {
		t.Fatalf("view %s", r.body)
	}
	expect(t, keep(root.do("DELETE", defaultAlertsPath+"/link", "")), 204, "")

	logged := e.audit.String()
	for _, want := range []string{"alert_settings", "telegram_link_code", "telegram_link", "alert_test", "telegram_question", "telegram_unlink", "cluster=default", "tg_user=7 group=-100 len="} {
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

// Per-cluster permissions:
//   - super-admin can see and manage every cluster (including tokens, links, assistant settings).
//   - a cluster-admin of prod sees ONLY prod in the overview, can edit prod's switch, rules,
//     limits, and send test messages, but gets 403 on bot token, link/unlink, assistant
//     settings, and any other cluster.
//   - non-admins (viewer/editor) get 403 on everything.
func TestAlertsPerClusterPermissions(t *testing.T) {
	tg := newTGStub(t)
	base := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
	}, "--cluster-allow-cidrs=127.0.0.0/8", "--alerts-telegram-poll-timeout=1s")
	e, root, pat := scopedEnvOf(t, base)

	// A viewer and an editor are refused everywhere.
	e.addUser("vic", "k9w:viewer")
	vic := e.client()
	vic.enroll("vic")
	for _, r := range []resp{
		vic.do("GET", alertsOverviewPath, ""),
		vic.do("GET", prodAlertsPath, ""),
		vic.do("PUT", prodAlertsPath+"/enabled", `{"enabled":true}`),
		vic.do("PUT", prodAlertsPath+"/settings", `{"repeatHours":2}`),
		vic.do("GET", prodAlertsPath+"/mutes", ""),
		vic.do("DELETE", prodAlertsPath+"/mutes", `{"kind":"crashloop","namespace":"web","name":"pod"}`),
		vic.post(prodAlertsPath+"/test", `{}`),
	} {
		expect(t, r, 403, "admin_required")
	}

	// Super-admin sees both default and prod in overview, sets prod's bot token, turns prod on, and links prod's group.
	ovRoot := root.do("GET", alertsOverviewPath, "").json()
	if ovRoot["superAdmin"] != true || len(ovRoot["clusters"].([]any)) != 2 {
		t.Fatalf("root overview: %v", ovRoot)
	}
	expect(t, root.do("PUT", prodAlertsPath+"/token", `{"token":"`+botToken2+`"}`), 200, "")
	expect(t, root.do("PUT", prodAlertsPath+"/enabled", `{"enabled":true}`), 200, "")
	code, _ := root.post(prodAlertsPath+"/link-code", `{}`).json()["code"].(string)
	if code == "" {
		t.Fatal("missing prod link code")
	}
	tg.sayOn(botToken2, -200, "/link "+code)
	tg.waitFor(t, "Cluster: <code>prod</code>")

	// Pat (cluster-admin of prod ONLY):
	// 1) Overview shows ONLY prod, with superAdmin=false.
	ovPat := pat.do("GET", alertsOverviewPath, "").json()
	patRows, _ := ovPat["clusters"].([]any)
	if ovPat["superAdmin"] != false || len(patRows) != 1 || patRows[0].(map[string]any)["cluster"] != "prod" {
		t.Fatalf("pat overview: %v", ovPat)
	}
	// 2) Pat can view prod (canManageBot=false) and cannot view/edit default.
	vp := pat.do("GET", prodAlertsPath, "").json()
	if vp["cluster"] != "prod" || vp["canManageBot"] != false || vp["linked"] != true || vp["tokenSet"] != true {
		t.Fatalf("pat prod view: %v", vp)
	}
	expect(t, pat.do("GET", defaultAlertsPath, ""), 403, "cluster_admin_required")
	expect(t, pat.do("PUT", defaultAlertsPath+"/enabled", `{"enabled":true}`), 403, "cluster_admin_required")
	expect(t, pat.do("PUT", defaultAlertsPath+"/settings", `{"repeatHours":2}`), 403, "cluster_admin_required")
	expect(t, pat.do("GET", defaultAlertsPath+"/mutes", ""), 403, "cluster_admin_required")
	expect(t, pat.do("GET", prodAlertsPath+"/mutes", ""), 200, "")
	expect(t, pat.post(defaultAlertsPath+"/test", `{}`), 403, "cluster_admin_required")

	// 3) Pat CANNOT set/clear prod's bot token or link/unlink prod's group (super-admin only).
	expect(t, pat.do("PUT", prodAlertsPath+"/token", `{"token":"`+botToken+`"}`), 403, "admin_required")
	expect(t, pat.do("DELETE", prodAlertsPath+"/token", ""), 403, "admin_required")
	expect(t, pat.post(prodAlertsPath+"/link-code", `{}`), 403, "admin_required")
	expect(t, pat.do("DELETE", prodAlertsPath+"/link", ""), 403, "admin_required")
	// ... nor list the groups prod's bot sees (they name every group of that bot).
	tgChatsPath := prodAlertsPath + "/channels/telegram/telegram-chats"
	expect(t, pat.do("GET", tgChatsPath, ""), 403, "admin_required")
	tc := root.do("GET", tgChatsPath, "").json()
	tcChats, _ := tc["chats"].([]any)
	tcLinked, _ := tc["linked"].(map[string]any)
	if tc["tokenOk"] != true || len(tcChats) != 1 || tcLinked["chatId"] != "-200" || tcLinked["seen"] != true || tcLinked["member"] != "administrator" {
		t.Fatalf("root telegram-chats: %v", tc)
	}
	if c0 := tcChats[0].(map[string]any); c0["id"] != "-200" || c0["title"] != "Ops" || c0["member"] != "administrator" {
		t.Fatalf("root telegram-chats chat: %v", c0)
	}
	expect(t, root.do("GET", prodAlertsPath+"/channels/nope/telegram-chats", ""), 404, "unknown_channel")

	// 4) Pat CANNOT change prod's group assistant settings (chat, identity role/namespaces, model).
	expect(t, pat.do("PUT", prodAlertsPath+"/settings", `{"chat":false}`), 403, "cluster_admin_required")
	expect(t, pat.do("PUT", prodAlertsPath+"/settings", `{"identity":{"role":"editor","namespaces":[]}}`), 403, "cluster_admin_required")
	expect(t, pat.do("PUT", prodAlertsPath+"/settings", `{"identity":{"role":"viewer","namespaces":["web"]}}`), 403, "cluster_admin_required")
	expect(t, pat.do("PUT", prodAlertsPath+"/settings", `{"model":"other/m"}`), 403, "cluster_admin_required")

	// 5) Pat CAN edit prod's rules, limits, and switch (with step-up), and send a test message (CSRF only).
	// Unchanged assistant fields in the body are tolerated.
	r := pat.do("PUT", prodAlertsPath+"/settings", `{"rules":{"crashloop":{"enabled":false}},"repeatHours":6,"maxPerHour":15,"chat":true,"identity":{"role":"viewer","namespaces":[]},"model":""}`)
	if r.status != 200 {
		t.Fatalf("pat putSettings: %d %s", r.status, r.body)
	}
	gotSt := r.json()
	if gotSt["repeatHours"] != float64(6) || gotSt["maxPerHour"] != float64(15) {
		t.Fatalf("pat saved settings: %v", gotSt)
	}
	expect(t, pat.post(prodAlertsPath+"/test", `{}`), 204, "")
	tg.waitFor(t, "[prod]")
	// Pat can toggle prod's switch off and back on.
	if v := pat.do("PUT", prodAlertsPath+"/enabled", `{"enabled":false}`).json(); v["enabled"] != false {
		t.Fatalf("pat switch off: %v", v)
	}
	if v := pat.do("PUT", prodAlertsPath+"/enabled", `{"enabled":true}`).json(); v["enabled"] != true {
		t.Fatalf("pat switch on: %v", v)
	}

	// Audit log recorded cluster=prod on mutations and denials, and never leaks tokens.
	logged := e.audit.String()
	if !strings.Contains(logged, "cluster=prod") || strings.Contains(logged, "SECOND-SECRET") {
		t.Fatalf("audit: %s", logged)
	}
}

func TestAlertsOff(t *testing.T) {
	e := newEnv(t)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	r := root.do("GET", defaultAlertsPath, "")
	if r.status != 200 || r.json()["enabled"] != false {
		t.Fatalf("view %d %s", r.status, r.body)
	}
	expect(t, root.post(defaultAlertsPath+"/link-code", `{}`), 409, "alerts_disabled")
}

func TestSecurityEvent(t *testing.T) {
	e := audit.Event{User: "eve", SourceIP: netip.MustParseAddr("192.0.2.9"), Detail: "signal=credential_guessing count=9 window=5m cluster=prod"}
	if _, _, ok := securityEvent("login", e); ok {
		t.Fatal("a login is no security event")
	}
	cluster, got, ok := securityEvent("suspected_attack", e)
	if !ok || cluster != "prod" || got.Name != "credential guessing user eve from 192.0.2.9" || got.Detail != e.Detail {
		t.Fatalf("%v %q %+v", ok, cluster, got)
	}
	// Without cluster= in Detail, falls back to primary cluster.
	eNoCluster := audit.Event{User: "eve", SourceIP: netip.MustParseAddr("192.0.2.9"), Detail: "signal=credential_guessing count=9 window=5m"}
	cluster2, _, ok2 := securityEvent("suspected_attack", eNoCluster)
	if !ok2 || cluster2 != clusters.DefaultID {
		t.Fatalf("default cluster fallback: %v %q", ok2, cluster2)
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
	code, _ := root.post(defaultAlertsPath+"/link-code", `{}`).json()["code"].(string)
	tg.say("/link " + code)
	tg.waitFor(t, "Group linked to k9w")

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

// The switch and the bot token of Admin > Clusters > Alerts: set by a super-admin
// with a step-up, audited, sealed, never returned, and applied without a restart.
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
		bob.do("PUT", defaultAlertsPath+"/enabled", `{"enabled":true}`),
		bob.do("PUT", defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`),
		bob.do("DELETE", defaultAlertsPath+"/token", ""),
	} {
		expect(t, keep(r), 403, "admin_required")
	}

	v := keep(root.do("GET", defaultAlertsPath, "")).json()
	if v["enabled"] != false || v["enabledSource"] != "deployment" || v["deploymentEnabled"] != false || v["tokenSet"] != false || v["tokenStorable"] != true {
		t.Fatalf("start %v", v)
	}
	expect(t, keep(root.post(defaultAlertsPath+"/link-code", `{}`)), 409, "alerts_disabled")

	// The token: checked, stored, never answered.
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/token", `{"token":"not a token"}`)), 400, "invalid_token")
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/token", `{"token":"`+botToken+`","x":1}`)), 400, "invalid_token")
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/enabled", `{}`)), 400, "invalid_settings")
	r := keep(root.do("PUT", defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`))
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
	r = keep(root.do("PUT", defaultAlertsPath+"/enabled", `{"enabled":true}`))
	if v = r.json(); r.status != 200 || v["enabled"] != true || v["enabledSource"] != "web" {
		t.Fatalf("switch on %d %s", r.status, r.body)
	}
	code, _ := keep(root.post(defaultAlertsPath+"/link-code", `{}`)).json()["code"].(string)
	if code == "" {
		t.Fatal("no code")
	}
	tg.say("/link " + code)
	tg.waitFor(t, "Group linked to k9w")
	expect(t, keep(root.post(defaultAlertsPath+"/test", `{}`)), 204, "")

	// Changes need a recent step-up.
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/enabled", `{"enabled":false}`)), 401, "stepup_required")
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`)), 401, "stepup_required")
	expect(t, keep(root.do("DELETE", defaultAlertsPath+"/token", "")), 401, "stepup_required")
	if r := root.post("/api/auth/stepup", `{"code":"`+e.code(rootSecret)+`"}`); r.status != 200 {
		t.Fatalf("stepup %d %s", r.status, r.body)
	}
	root.me()

	// Off again: the group's messages go unanswered, the API refuses its work.
	if v = keep(root.do("PUT", defaultAlertsPath+"/enabled", `{"enabled":false}`)).json(); v["enabled"] != false {
		t.Fatalf("switch off %v", v)
	}
	expect(t, keep(root.post(defaultAlertsPath+"/test", `{}`)), 409, "alerts_disabled")
	if v = keep(root.do("DELETE", defaultAlertsPath+"/token", "")).json(); v["tokenSet"] != false {
		t.Fatalf("cleared %v", v)
	}

	logged := e.audit.String()
	for _, want := range []string{"alert_switch", "cluster=default", "enabled=on", "enabled=off", "alert_token", "set", "cleared"} {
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

// A token file of the deployment wins on the primary cluster: the console cannot
// set or clear one, and says where the token comes from. The flag is the default
// of the primary cluster's switch.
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

	v := root.do("GET", defaultAlertsPath, "").json()
	if v["enabled"] != true || v["enabledSource"] != "deployment" || v["tokenSet"] != true || v["tokenSource"] != "file" || v["tokenStorable"] != false {
		t.Fatalf("view %v", v)
	}
	expect(t, root.do("PUT", defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`), 409, "token_from_file")
	expect(t, root.do("DELETE", defaultAlertsPath+"/token", ""), 409, "token_from_file")
	// --alerts turns the switch on: the console does not switch it off.
	expect(t, root.do("PUT", defaultAlertsPath+"/enabled", `{"enabled":false}`), 409, "helm_managed")
	if v = root.do("PUT", defaultAlertsPath+"/enabled", `{"enabled":true}`).json(); v["enabled"] != true || v["deploymentEnabled"] != true || v["enabledSource"] != "deployment" {
		t.Fatalf("switch %v", v)
	}
}

// Per-cluster tokens directory (--alerts-telegram-tokens-dir): locks only the
// clusters with a non-empty file in the directory and drives polling for them,
// even when --alerts (the primary cluster default) is off.
func TestAlertsTokensDirLocksRemoteClusterAndDrivesPolling(t *testing.T) {
	tg := newTGStub(t)
	tokDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(tokDir, "prod"), []byte(botToken2+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	base := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
	}, "--cluster-allow-cidrs=127.0.0.0/8", "--alerts-telegram-tokens-dir="+tokDir, "--alerts-telegram-poll-timeout=1s")
	_, root, _ := scopedEnvOf(t, base)

	// Remote cluster "prod" has a deployment token: read-only, tokenSource="file", PUT/DELETE -> 409.
	vp := root.do("GET", prodAlertsPath, "").json()
	if vp["tokenSet"] != true || vp["tokenSource"] != "file" || vp["tokenStorable"] != false {
		t.Fatalf("prod view: %v", vp)
	}
	expect(t, root.do("PUT", prodAlertsPath+"/token", `{"token":"`+botToken+`"}`), 409, "token_from_file")
	expect(t, root.do("DELETE", prodAlertsPath+"/token", ""), 409, "token_from_file")

	// Primary cluster has no file in tokDir: still storable via the console.
	vd := root.do("GET", defaultAlertsPath, "").json()
	if vd["enabled"] != false || vd["tokenSet"] != false || vd["tokenStorable"] != true {
		t.Fatalf("default view: %v", vd)
	}

	// Turning prod on starts polling with the token from tokDir and links a group.
	expect(t, root.do("PUT", prodAlertsPath+"/enabled", `{"enabled":true}`), 200, "")
	code, _ := root.post(prodAlertsPath+"/link-code", `{}`).json()["code"].(string)
	if code == "" {
		t.Fatal("missing prod link code")
	}
	tg.sayOn(botToken2, -201, "/link "+code)
	tg.waitFor(t, "Cluster: <code>prod</code>")
}

// Regression test: when protection is off (local mode, where protect.HiddenIn
// returns nil), the per-cluster alert watcher must NOT panic when filtering
// pod findings, and must deliver the CrashLoopBackOff alert to the linked group.
func TestAlertsWatchWithProtectionOffDeliversPodFinding(t *testing.T) {
	tg := newTGStub(t)
	podAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			io.WriteString(w, `{"gitVersion":"v1.34.0"}`)
		case "/api/v1/pods":
			io.WriteString(w, `{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"loop-pod","namespace":"app"},"status":{"containerStatuses":[{"name":"c","state":{"waiting":{"reason":"CrashLoopBackOff"}},"restartCount":4}]}}]}`)
		default:
			io.WriteString(w, `{"apiVersion":"v1","kind":"List","items":[]}`)
		}
	}))
	t.Cleanup(podAPI.Close)

	token := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(token, []byte(botToken), 0o600); err != nil {
		t.Fatal(err)
	}
	e := newEnvDeps(t, "", func(d *Deps) {
		f, err := kube.NewImpersonatingFactory(&rest.Config{Host: podAPI.URL}, "test", config.DefaultGroups, 0)
		if err != nil {
			t.Fatal(err)
		}
		d.Factory = f
		d.TelegramAPI, d.AlertsTick = tg.srv.URL, 20*time.Millisecond
	}, "--alerts", "--alerts-telegram-token-file="+token, "--alerts-telegram-poll-timeout=1s")

	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	code, _ := root.post(defaultAlertsPath+"/link-code", `{}`).json()["code"].(string)
	if code == "" {
		t.Fatal("no link code")
	}
	tg.say("/link " + code)
	tg.waitFor(t, "Group linked to k9w")
	// Wait until the first check records the open CrashLoopBackOff finding (running
	// the Hidden callback when protection is off), then advance the fake clock past
	// the grouping window so the alert is delivered.
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if open, _ := root.do("GET", defaultAlertsPath, "").json()["open"].([]any); len(open) > 0 {
			break
		}
	}
	e.clock.Advance(2 * time.Minute)
	tg.waitFor(t, "loop-pod")

	mutesPath := defaultAlertsPath + "/mutes"
	expect(t, root.post(mutesPath, `{"kind":"crashloop","namespace":"app","name":"loop-pod","duration":"resolved"}`), 204, "")
	list := root.do("GET", mutesPath, "")
	var mutes []alerts.Mute
	if err := json.Unmarshal(list.body, &mutes); list.status != 200 || err != nil || len(mutes) != 1 ||
		mutes[0].Name != "loop-pod" || mutes[0].By != "root" || !mutes[0].Until.IsZero() {
		t.Fatalf("list mute: %d %s, %v", list.status, list.body, err)
	}
	const object = `{"kind":"crashloop","namespace":"app","name":"loop-pod"}`
	expect(t, root.do("DELETE", mutesPath, object, auth.CSRFHeader, ""), 403, "csrf_failed")
	expect(t, root.do("DELETE", mutesPath, object), 204, "")
	list = root.do("GET", mutesPath, "")
	if list.status != 200 || strings.TrimSpace(string(list.body)) != "[]" {
		t.Fatalf("list after unmute: %d %s", list.status, list.body)
	}
}

func TestAlertsTestTokenRoute(t *testing.T) {
	tg := newTGStub(t)
	logs := &syncBuffer{}
	backend := store.NewMemoryBackend()
	base := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick, d.AlertsBackend = tg.srv.URL, 20*time.Millisecond, backend
		d.Logger = debugLogger(logs)
	}, "--cluster-allow-cidrs=127.0.0.0/8", "--alerts-telegram-poll-timeout=1s")
	e, root, pat := scopedEnvOf(t, base)

	// Store an initial token on prod to confirm testToken leaves it untouched.
	expect(t, root.do("PUT", prodAlertsPath+"/token", `{"token":"`+botToken+`"}`), 200, "")

	// Cluster admin of prod (not super-admin) cannot test bot tokens, nor can unknown cluster succeed.
	expect(t, pat.post(prodAlertsPath+"/token/test", `{"token":"`+botToken2+`"}`), 403, "admin_required")
	expect(t, root.post("/api/admin/clusters/missing/alerts/token/test", `{"token":"`+botToken2+`"}`), 404, "unknown_cluster")

	// Malformed body or invalid token syntax returns 400 invalid_token without echoing input.
	badInput := "not-a-valid-token"
	r := root.post(defaultAlertsPath+"/token/test", `{"token":"`+badInput+`"}`)
	expect(t, r, 400, "invalid_token")
	if strings.Contains(string(r.body), badInput) {
		t.Fatalf("invalid input echoed: %s", r.body)
	}
	expect(t, root.post(defaultAlertsPath+"/token/test", `{"token":"`+botToken2+`","extra":1}`), 400, "invalid_token")

	// Rejected token returns 200 ok=false with scrubbed error and keeps prod's stored token intact.
	rejToken := "999999:BAD-TEST-SECRET-value-12345"
	failResp := root.post(prodAlertsPath+"/token/test", `{"token":"`+rejToken+`"}`)
	if failResp.status != 200 {
		t.Fatalf("rejected testToken status %d: %s", failResp.status, failResp.body)
	}
	failJSON := failResp.json()
	if failJSON["ok"] != false || failJSON["error"] == "" {
		t.Fatalf("rejected testToken body: %v", failJSON)
	}
	for what, s := range map[string]string{
		"response": string(failResp.body),
		"audit":    e.audit.String(),
		"log":      logs.String(),
	} {
		if strings.Contains(s, "SECOND-SECRET") || strings.Contains(s, "BAD-TEST-SECRET") {
			t.Fatalf("candidate token leaked in %s: %s", what, s)
		}
	}

	// Stored token on prod was not replaced (link-code + /link still answers via botToken).
	expect(t, root.do("PUT", prodAlertsPath+"/enabled", `{"enabled":true}`), 200, "")
	code, _ := root.post(prodAlertsPath+"/link-code", `{}`).json()["code"].(string)
	if code == "" {
		t.Fatal("missing prod link code")
	}
	tg.sayOn(botToken, -202, "/link "+code)
	tg.waitFor(t, "Cluster: <code>prod</code>")

	// Valid candidate token succeeds on a cluster whose alerts are off, and does not need fresh step-up.
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	okResp := root.post(defaultAlertsPath+"/token/test", `{"token":"`+botToken2+`"}`)
	if okResp.status != 200 {
		t.Fatalf("valid testToken status %d: %s", okResp.status, okResp.body)
	}
	okJSON := okResp.json()
	if okJSON["ok"] != true || okJSON["botName"] != "k9w_bot" {
		t.Fatalf("valid testToken body: %v", okJSON)
	}

	// Empty token tests the cluster's configured stored token without exposing it.
	storedResp := root.post(prodAlertsPath+"/token/test", `{"token":""}`)
	if storedResp.status != 200 || storedResp.json()["ok"] != true {
		t.Fatalf("stored testToken body: %d %s", storedResp.status, storedResp.body)
	}
	emptyResp := root.post(defaultAlertsPath+"/token/test", `{"token":""}`)
	if emptyResp.status != 200 || emptyResp.json()["ok"] != false {
		t.Fatalf("unconfigured testToken body: %d %s", emptyResp.status, emptyResp.body)
	}

	// Rate limiting: alertTestsPerMinute (6/min) caps further tests within the same minute.
	e.clock.Advance(time.Minute)
	for i := range alertTestsPerMinute {
		res := root.post(defaultAlertsPath+"/token/test", `{"token":"`+botToken2+`"}`)
		if res.status != 200 {
			t.Fatalf("call %d before rate limit: %d %s", i, res.status, res.body)
		}
	}
	expect(t, root.post(defaultAlertsPath+"/token/test", `{"token":"`+botToken2+`"}`), 429, "rate_limited")
}
