package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

type countingProvider struct {
	calls atomic.Int32
}

func (p *countingProvider) Complete(_ context.Context, _ ai.Request, onText func(string)) (*ai.Response, error) {
	p.calls.Add(1)
	if onText != nil {
		onText("fake answer")
	}
	return &ai.Response{Message: ai.Message{Role: ai.RoleAssistant, Text: "fake answer"}, Stop: ai.StopEnd}, nil
}

type blockingProvider struct {
	startedOnce sync.Once
	started     chan struct{}
	canceled    chan error
}

func newBlockingProvider() *blockingProvider {
	return &blockingProvider{
		started:  make(chan struct{}),
		canceled: make(chan error, 1),
	}
}

func (p *blockingProvider) Complete(ctx context.Context, _ ai.Request, _ func(string)) (*ai.Response, error) {
	p.startedOnce.Do(func() { close(p.started) })
	<-ctx.Done()
	p.canceled <- ctx.Err()
	return nil, ctx.Err()
}

// 1a: switching feature-ai off via PUT /api/admin/settings blocks HTTP AI
// endpoints, WebSocket op "ai" (never calling the provider), hides ai in
// /api/me, and switching it back on restores all of them.
func TestLiveFeatureAISwitch(t *testing.T) {
	prov := &countingProvider{}
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.AIConfig = testAIConfig(t)
		d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil }
	}, "--feature-ai")
	c := adminClient(t, e)

	// Initially enabled.
	if f := c.me().json()["features"].(map[string]any); f["ai"] != true {
		t.Fatalf("initial /api/me features.ai = %v, want true", f["ai"])
	}
	expect(t, c.do(http.MethodGet, "/api/ai/config", ""), http.StatusOK, "")
	expect(t, c.do(http.MethodGet, "/api/ai/conversations", ""), http.StatusOK, "")

	// Switch feature-ai off live.
	// Helm turned it on (ai.enabled): a console value stored before the
	// deployment-set rule still switches it off live.
	storeLiveOverride(t, e, "feature-ai", "false")

	expect(t, c.do(http.MethodGet, "/api/ai/config", ""), http.StatusForbidden, "feature_disabled")
	expect(t, c.do(http.MethodGet, "/api/ai/conversations", ""), http.StatusForbidden, "feature_disabled")

	me := c.me().json()
	if f := me["features"].(map[string]any); f["ai"] != false {
		t.Fatalf("/api/me features.ai while off = %v, want false", f["ai"])
	}
	if me["ai"] != nil {
		t.Fatalf("/api/me ai while off = %v, want absent", me["ai"])
	}

	ws := c.mustDial()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"op":"ai","id":"t-off","ai":{"kind":"ask","model":"p/m","text":"hello"}}`)); err != nil {
		t.Fatal(err)
	}
	_, raw, err := ws.Read(ctx)
	if err != nil {
		t.Fatalf("ws read while off: %v", err)
	}
	var errFrame struct {
		ID, T, Reason string
		Code          any
	}
	if err := json.Unmarshal(raw, &errFrame); err != nil {
		t.Fatal(err)
	}
	if errFrame.T != "err" || errFrame.ID != "t-off" || errFrame.Code != float64(http.StatusForbidden) || errFrame.Reason != "feature_disabled" {
		t.Fatalf("ws frame while off = %s, want err 403 feature_disabled", raw)
	}

	// Even a direct turn entering ai.Service.admitLocked while off is refused.
	var directDone ai.Event
	e.app.ai.Turn(ctx, kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}, netip.MustParseAddr("127.0.0.1"),
		json.RawMessage(`{"kind":"ask","model":"p/m","text":"direct"}`), func(ev ai.Event) bool {
			if ev.Ev == ai.EvDone {
				directDone = ev
			}
			return true
		})
	if directDone.End != ai.EndError || directDone.Code != "forbidden" {
		t.Fatalf("direct Turn while off = %+v, want error/forbidden", directDone)
	}
	if got := prov.calls.Load(); got != 0 {
		t.Fatalf("provider Complete called %d times while feature-ai was off", got)
	}

	// Switch feature-ai back on: HTTP, /api/me, and WS turns work again.
	expect(t, put(c, `{"values":{"feature-ai":"true"}}`), http.StatusOK, "")

	if f := c.me().json()["features"].(map[string]any); f["ai"] != true {
		t.Fatalf("/api/me features.ai after re-enable = %v, want true", f["ai"])
	}
	expect(t, c.do(http.MethodGet, "/api/ai/config", ""), http.StatusOK, "")
	expect(t, c.do(http.MethodGet, "/api/ai/conversations", ""), http.StatusOK, "")

	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"op":"ai","id":"t-on","ai":{"kind":"ask","model":"p/m","text":"back on"}}`)); err != nil {
		t.Fatal(err)
	}
	var end string
	for end == "" {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("ws read after re-enable: %v", err)
		}
		var f struct {
			ID, T, Ev, End string
		}
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if f.ID != "t-on" || f.T != "ai" {
			t.Fatalf("unexpected frame after re-enable: %s", b)
		}
		if f.Ev == ai.EvDone {
			end = f.End
		}
	}
	if end != ai.EndAnswer {
		t.Fatalf("end = %q, want %q", end, ai.EndAnswer)
	}
	if got := prov.calls.Load(); got != 1 {
		t.Fatalf("provider Complete calls = %d, want 1", got)
	}
}

// 1b: a turn currently running in the provider is cancelled when feature-ai
// goes off through PUT /api/admin/settings.
func TestLiveFeatureAIOffCancelsRunningTurn(t *testing.T) {
	prov := newBlockingProvider()
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.AIConfig = testAIConfig(t)
		d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil }
	}, "--feature-ai")
	c := adminClient(t, e)

	ws := c.mustDial()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"op":"ai","id":"t-run","ai":{"kind":"ask","model":"p/m","text":"wait here"}}`)); err != nil {
		t.Fatal(err)
	}

	select {
	case <-prov.started:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for provider Complete to start")
	}

	// Helm turned it on (ai.enabled): a console value stored before the
	// deployment-set rule still switches it off live.
	storeLiveOverride(t, e, "feature-ai", "false")

	select {
	case err := <-prov.canceled:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("provider ctx err = %v, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("running provider turn was not cancelled when feature-ai was switched off")
	}

	// The WebSocket receives the closing done frame for the cancelled turn.
	for {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("ws read after cancel: %v", err)
		}
		var f struct {
			ID, T, Ev string
		}
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if f.ID == "t-run" && f.T == "ai" && f.Ev == ai.EvDone {
			break
		}
	}
}

type tgButton struct {
	Text string `json:"text"`
	Data string `json:"callback_data"`
	URL  string `json:"url"`
}

type tgSentMsg struct {
	Text    string
	Buttons []tgButton
}

type tgButtonStub struct {
	srv     *httptest.Server
	mu      sync.Mutex
	next    int64
	updates []map[string]any
	sent    []tgSentMsg
}

func newTGButtonStub(t *testing.T) *tgButtonStub {
	t.Helper()
	s := &tgButtonStub{}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, "/bot")
		tok, method, cut := strings.Cut(rest, "/")
		if !ok || !cut || tok != botToken {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var p struct {
			Offset    int64  `json:"offset"`
			MessageID int    `json:"message_id"`
			Text      string `json:"text"`
			Markup    struct {
				Rows [][]tgButton `json:"inline_keyboard"`
			} `json:"reply_markup"`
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
			msg := tgSentMsg{Text: p.Text}
			for _, row := range p.Markup.Rows {
				msg.Buttons = append(msg.Buttons, row...)
			}
			s.sent = append(s.sent, msg)
			result = map[string]any{"message_id": len(s.sent)}
		case "editMessageText":
			msg := tgSentMsg{Text: p.Text}
			for _, row := range p.Markup.Rows {
				msg.Buttons = append(msg.Buttons, row...)
			}
			if p.MessageID >= 1 && p.MessageID <= len(s.sent) {
				s.sent[p.MessageID-1] = msg
			}
			result = map[string]any{"message_id": p.MessageID}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *tgButtonStub) say(text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.updates = append(s.updates, map[string]any{
		"update_id": s.next,
		"message": map[string]any{
			"message_id": 100 + s.next,
			"text":       text,
			"from":       map[string]any{"id": 7, "first_name": "Ann"},
			"chat":       map[string]any{"id": -100, "type": "supergroup", "title": "Ops"},
		},
	})
}

func (s *tgButtonStub) waitMsg(t *testing.T, part string) tgSentMsg {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		for _, m := range s.sent {
			if strings.Contains(m.Text, part) {
				s.mu.Unlock()
				return m
			}
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("no Telegram message containing %q: %+v", part, s.sent)
	return tgSentMsg{}
}

// 1c: when feature-ai is switched off live in cluster mode, Telegram group
// questions never call the provider, receive "Assistant disabled", and audit
// denied reason=chat_off, while alert messages still deliver without "Ask AI".
func TestLiveFeatureAIOffTelegramGroupAndAlerts(t *testing.T) {
	tg := newTGButtonStub(t)
	prov := &countingProvider{}

	var showCrash atomic.Bool
	podAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.34.0"}`)
		case "/api/v1/pods":
			if showCrash.Load() {
				_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"PodList","items":[{"metadata":{"name":"loop-pod","namespace":"app"},"status":{"containerStatuses":[{"name":"c","state":{"waiting":{"reason":"CrashLoopBackOff"}},"restartCount":4}]}}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"PodList","items":[]}`)
		default:
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"List","items":[]}`)
		}
	}))
	t.Cleanup(podAPI.Close)

	tokenPath := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenPath, []byte(botToken), 0o600); err != nil {
		t.Fatal(err)
	}

	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		f, err := kube.NewImpersonatingFactory(&rest.Config{Host: podAPI.URL}, "test", config.DefaultGroups, 0)
		if err != nil {
			t.Fatal(err)
		}
		d.Factory = f
		d.TelegramAPI = tg.srv.URL
		d.AlertsTick = 20 * time.Millisecond
		d.AIConfig = testAIConfig(t)
		d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil }
	}, "--feature-ai", "--alerts", "--alerts-telegram-token-file="+tokenPath, "--alerts-telegram-poll-timeout=1s")

	root := adminClient(t, e)
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/settings", `{"chat":true}`), http.StatusOK, "")
	code, _ := root.post(defaultAlertsPath+"/link-code", `{}`).json()["code"].(string)
	if code == "" {
		t.Fatal("missing link code")
	}
	tg.say("/link " + code)
	tg.waitMsg(t, "Group linked to k9w")

	if v := root.do(http.MethodGet, defaultAlertsPath, "").json(); v["ai"] != true {
		t.Fatalf("alerts view ai before off = %v, want true", v["ai"])
	}

	// Switch feature-ai off via live settings.
	storeLiveOverride(t, e, "feature-ai", "false")
	if v := root.do(http.MethodGet, defaultAlertsPath, "").json(); v["ai"] != false {
		t.Fatalf("alerts view ai while off = %v, want false", v["ai"])
	}

	// Group question is refused without reaching the model provider.
	tg.say("/ask why is the cluster unhealthy?")
	reply := tg.waitMsg(t, "Assistant disabled")
	if !strings.Contains(reply.Text, "Assistant disabled") {
		t.Fatalf("reply = %+v", reply)
	}
	if got := prov.calls.Load(); got != 0 {
		t.Fatalf("provider Complete called %d times while feature-ai off", got)
	}

	var foundDenied bool
	for _, line := range strings.Split(e.audit.String(), "\n") {
		if strings.Contains(line, `"action":"telegram_question"`) &&
			strings.Contains(line, `"outcome":"denied"`) &&
			strings.Contains(line, `reason=chat_off`) {
			foundDenied = true
			break
		}
	}
	if !foundDenied {
		t.Fatalf("audit lacks telegram_question denied reason=chat_off:\n%s", e.audit.String())
	}

	// Alerts themselves are still sent, without the "Ask AI" button.
	showCrash.Store(true)
	e.clock.Advance(2 * time.Minute) // past CheckEvery so the watcher re-checks pods
	foundOpen := false
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if open, _ := root.do(http.MethodGet, defaultAlertsPath, "").json()["open"].(float64); open > 0 {
			foundOpen = true
			break
		}
	}
	if !foundOpen {
		t.Fatal("alert watcher did not record the open CrashLoopBackOff finding")
	}
	e.clock.Advance(2 * time.Minute) // past the grouping window so the alert flushes
	alertMsg := tg.waitMsg(t, "loop-pod")
	for _, b := range alertMsg.Buttons {
		if b.Text == "Ask AI" || strings.HasPrefix(b.Data, "ask:") {
			t.Fatalf("alert carried Ask AI button while feature-ai was off: %+v", alertMsg.Buttons)
		}
	}
}

func tryClusterApp(t *testing.T, mod func(*Deps), extra ...string) (*App, error) {
	t.Helper()
	args := append([]string{"--kubeconfig=/unused", "--users-file=" + filepath.Join(t.TempDir(), "users.json"), "--external-url", "http://127.0.0.1:1", "--listen", "127.0.0.1:1"}, extra...)
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode, cfg.UsersFile = config.ModeInCluster, ""
	fk := newFakeKube(t)
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	deps := Deps{
		Factory: f, UsersBackend: store.NewMemoryBackend(), KeysBackend: store.NewMemoryBackend(),
		Audit: &syncBuffer{}, PasswordParams: cheap, ClusterTest: fakeClusterTest, ClusterRateLimit: envClusterLimit,
	}
	if mod != nil {
		mod(&deps)
	}
	return New(context.Background(), cfg, deps)
}

// 1d: startup handling of k9w-settings errors, NotFound/Forbidden managed
// fallback, corrupt JSON failure, and saved read-only=true over --read-only=false.
func TestInClusterSettingsStartupAndSavedReadOnly(t *testing.T) {
	t.Run("read error fails startup and names k9w-settings", func(t *testing.T) {
		a, err := tryClusterApp(t, func(d *Deps) {
			d.SettingsBackend = failingBackend{loadErr: errors.New("apiserver timeout")}
		})
		if err == nil {
			a.Close()
			t.Fatal("New succeeded despite k9w-settings read error")
		}
		if !strings.Contains(err.Error(), store.SettingsSecretName) {
			t.Fatalf("error = %q, want it to name %s", err, store.SettingsSecretName)
		}
	})

	for _, tc := range []struct {
		name string
		err  error
	}{
		{"ErrNotFound", store.ErrNotFound},
		{"ErrForbidden", store.ErrForbidden},
	} {
		t.Run(tc.name+" starts with managed read-only settings", func(t *testing.T) {
			e := newClusterEnvWithDeps(t, "", func(d *Deps) {
				d.SettingsBackend = failingBackend{loadErr: tc.err}
			}, "--feature-exec")
			c := adminClient(t, e)
			r := c.do(http.MethodGet, "/api/admin/settings", "")
			if r.status != http.StatusOK {
				t.Fatalf("GET /api/admin/settings = %d %s", r.status, r.body)
			}
			m := r.json()
			if m["readOnly"] != true || m["live"] != nil {
				t.Fatalf("settings response = %s, want readOnly=true and non-live", r.body)
			}
			expect(t, put(c, `{"values":{"read-only":"false"}}`), http.StatusConflict, "settings_managed")
		})
	}

	t.Run("corrupt JSON in k9w-settings fails startup", func(t *testing.T) {
		sb := store.NewMemoryBackend()
		snap, err := sb.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if err := sb.Save(context.Background(), snap, map[string][]byte{settingsSecretDataKey: []byte(`{"version":1,`)}); err != nil {
			t.Fatal(err)
		}
		a, err := tryClusterApp(t, func(d *Deps) {
			d.SettingsBackend = sb
		})
		if err == nil {
			a.Close()
			t.Fatal("New succeeded despite corrupt k9w-settings JSON")
		}
		if !strings.Contains(err.Error(), store.SettingsSecretName) {
			t.Fatalf("error = %q, want it to name %s", err, store.SettingsSecretName)
		}
	})

	t.Run("saved read-only=true over deployment --read-only=false applies at start", func(t *testing.T) {
		sb := store.NewMemoryBackend()
		snap, err := sb.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		if err := sb.Save(context.Background(), snap, map[string][]byte{
			settingsSecretDataKey: []byte(`{"version":1,"values":{"read-only":"true"}}`),
		}); err != nil {
			t.Fatal(err)
		}
		e := newClusterEnvWithDeps(t, "", func(d *Deps) {
			d.SettingsBackend = sb
		}, "--read-only=false")
		c := adminClient(t, e)

		if f := c.me().json()["features"].(map[string]any); f["readOnly"] != true {
			t.Fatalf("/api/me features.readOnly = %v, want true", f["readOnly"])
		}
		before := len(e.kube.requests())
		expect(t, c.post("/api/scale/apps/v1/deployments/default/web", `{"replicas":2}`), http.StatusForbidden, "feature_disabled")
		if after := len(e.kube.requests()); after != before {
			t.Fatalf("write reached cluster despite saved read-only=true: %v", e.kube.requests()[before:])
		}
	})
}

// 1e: two apps sharing one SettingsBackend with a short ReplicaPoll: switching
// a feature off on one ends what is open on the other.
func TestLiveFeatureOffEndsOpenOnOtherReplica(t *testing.T) {
	t.Run("feature-ai cancels running turn on other replica", func(t *testing.T) {
		sharedSB := store.NewMemoryBackend()
		prov2 := newBlockingProvider()

		e1 := newClusterEnvWithDeps(t, "", func(d *Deps) {
			d.SettingsBackend = sharedSB
			d.ReplicaPoll = 20 * time.Millisecond
			d.AIConfig = testAIConfig(t)
			d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return answerProvider{}, nil }
		}, "--feature-ai")
		e2 := newClusterEnvWithDeps(t, "", func(d *Deps) {
			d.SettingsBackend = sharedSB
			d.ReplicaPoll = 20 * time.Millisecond
			d.AIConfig = testAIConfig(t)
			d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return prov2, nil }
		}, "--feature-ai")

		c1 := adminClient(t, e1)
		_ = c1
		c2 := adminClient(t, e2)

		ws2 := c2.mustDial()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := ws2.Write(ctx, websocket.MessageText, []byte(`{"op":"ai","id":"r2","ai":{"kind":"ask","model":"p/m","text":"hold on replica 2"}}`)); err != nil {
			t.Fatal(err)
		}
		select {
		case <-prov2.started:
		case <-time.After(5 * time.Second):
			t.Fatal("timed out waiting for replica 2 turn to start")
		}

		// Switch feature-ai off on replica 1.
		storeLiveOverride(t, e1, "feature-ai", "false")

		// Replica 2 picks up the change via ReplicaPoll and cancels its open turn.
		select {
		case err := <-prov2.canceled:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("replica 2 provider err = %v, want context.Canceled", err)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("replica 2 running turn was not cancelled after replica 1 disabled feature-ai")
		}
		expect(t, c2.do(http.MethodGet, "/api/ai/config", ""), http.StatusForbidden, "feature_disabled")
	})

	t.Run("feature-port-forward ends open forward on other replica", func(t *testing.T) {
		pfKube := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/version":
				_, _ = io.WriteString(w, `{"gitVersion":"v1.34.0"}`)
			case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
				_, _ = io.WriteString(w, `{"status":{"allowed":true}}`)
			case "/api/v1/namespaces/default/pods/web-0":
				_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"web-0","namespace":"default","uid":"uid-1"},"status":{"phase":"Running","podIP":"10.1.2.3"}}`)
			default:
				_, _ = io.WriteString(w, `{"metadata":{},"items":[]}`)
			}
		}))
		t.Cleanup(pfKube.Close)

		sharedSB := store.NewMemoryBackend()
		newPFApp := func() *env {
			return newClusterEnvWithDeps(t, "", func(d *Deps) {
				f, err := kube.NewImpersonatingFactory(&rest.Config{Host: pfKube.URL}, "test", config.DefaultGroups, 0)
				if err != nil {
					t.Fatal(err)
				}
				d.Factory = f
				d.SettingsBackend = sharedSB
				d.ReplicaPoll = 20 * time.Millisecond
			}, "--feature-port-forward")
		}
		e1 := newPFApp()
		e2 := newPFApp()
		c1 := adminClient(t, e1)
		_ = c1
		c2 := adminClient(t, e2)

		// Open a forward on replica 2.
		r := c2.post("/api/portforward", `{"namespace":"default","pod":"web-0","port":8080}`)
		if r.status != http.StatusCreated {
			t.Fatalf("create portforward on replica 2 = %d %s", r.status, r.body)
		}
		fid, _ := r.json()["id"].(string)
		if fid == "" {
			t.Fatalf("missing forward id in %s", r.body)
		}

		// Switch feature-port-forward off on replica 1.
		storeLiveOverride(t, e1, "feature-port-forward", "false")

		// Replica 2 learns via ReplicaPoll and ends its open forward through FeaturesChanged.
		wantAudit := "op=stop id=" + fid + " end=feature-disabled"
		found := false
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
			if strings.Contains(e2.audit.String(), wantAudit) {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("replica 2 did not stop forward with %q; audit:\n%s", wantAudit, e2.audit.String())
		}
		expect(t, c2.post("/api/portforward", `{"namespace":"default","pod":"web-0","port":8080}`), http.StatusForbidden, "feature_disabled")
	})
}

// blockingLoadBackend blocks the next Load call after reading the snapshot from
// the underlying store, so a concurrent Update can attempt to overtake Reload.
type blockingLoadBackend struct {
	store.Backend
	mu      sync.Mutex
	arm     bool
	loaded  chan struct{}
	release chan struct{}
}

func (b *blockingLoadBackend) armNextLoad() (loaded, release chan struct{}) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.arm = true
	b.loaded = make(chan struct{})
	b.release = make(chan struct{})
	return b.loaded, b.release
}

func (b *blockingLoadBackend) Load(ctx context.Context) (store.Snapshot, error) {
	snap, err := b.Backend.Load(ctx)
	b.mu.Lock()
	armed := b.arm
	var loaded, release chan struct{}
	if armed {
		b.arm = false
		loaded, release = b.loaded, b.release
	}
	b.mu.Unlock()
	if armed {
		close(loaded)
		select {
		case <-release:
		case <-ctx.Done():
			return store.Snapshot{}, ctx.Err()
		}
	}
	return snap, err
}

// 1f: Reload and Update do not interleave, so a Reload that read an older
// snapshot never overwrites a later Update.
func TestRuntimeSettingsReloadAndUpdateDoNotInterleave(t *testing.T) {
	ctx := context.Background()
	bb := &blockingLoadBackend{Backend: store.NewMemoryBackend()}
	base := config.Config{
		SessionIdle:     30 * time.Minute,
		SessionMax:      8 * time.Hour,
		ExecIdleTimeout: 10 * time.Minute,
	}
	rs := mustRuntimeSettings(t, bb, &base, nil, true, true, slog.New(slog.DiscardHandler))

	loaded, release := bb.armNextLoad()
	reloadErr := make(chan error, 1)
	go func() {
		reloadErr <- rs.Reload(ctx)
	}()

	select {
	case <-loaded:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for Reload to enter Load")
	}

	updateErr := make(chan error, 1)
	go func() {
		_, err := rs.Update(ctx, map[string]*string{"feature-exec": new("true")})
		updateErr <- err
	}()

	// If Reload and Update are not serialized, Update completes while Reload is
	// still blocked in Load, and Reload then overwrites the effective state.
	var interleaved bool
	var uErr error
	select {
	case uErr = <-updateErr:
		interleaved = true
		close(release)
		if err := <-reloadErr; err != nil {
			t.Fatalf("Reload: %v", err)
		}
	case <-time.After(80 * time.Millisecond):
		close(release)
		if err := <-reloadErr; err != nil {
			t.Fatalf("Reload: %v", err)
		}
		uErr = <-updateErr
	}
	if uErr != nil {
		t.Fatalf("Update: %v", uErr)
	}
	if interleaved {
		t.Fatal("Update ran while Reload was still in Load")
	}
	if !rs.Features().Exec {
		t.Fatal("stale Reload overwrote Update: Exec is false, want true")
	}
}

// 4 (app): staticReload picks up a rewritten tokenFile on disk through the
// replica poll, and an unreadable or invalid file keeps serving what was loaded.
func TestStaticClustersConfigPollReloadsTokenAndKeepsOnBadFile(t *testing.T) {
	var authMu sync.Mutex
	var nsAuths []string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.34.0"}`)
		case "/readyz":
			_, _ = io.WriteString(w, "ok")
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			_, _ = io.WriteString(w, `{"apiVersion":"authorization.k8s.io/v1","kind":"SelfSubjectAccessReview","status":{"allowed":true}}`)
		case "/api/v1/namespaces":
			authMu.Lock()
			nsAuths = append(nsAuths, r.Header.Get("Authorization"))
			authMu.Unlock()
			_, _ = io.WriteString(w, `{"metadata":{},"items":[{"metadata":{"name":"remote-ns"}}]}`)
		default:
			_, _ = io.WriteString(w, `{"metadata":{},"items":[]}`)
		}
	}))
	t.Cleanup(remote.Close)

	dir := t.TempDir()
	tokPath := filepath.Join(dir, "prod.token")
	cfgPath := filepath.Join(dir, "clusters.yaml")
	writeAtomic := func(path, content string) {
		t.Helper()
		tmp := path + ".tmp"
		if err := os.WriteFile(tmp, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, path); err != nil {
			t.Fatal(err)
		}
	}
	cfgYAML := "clusters:\n" +
		"  - id: prod\n" +
		"    displayName: Prod\n" +
		"    server: " + remote.URL + "\n" +
		"    insecure: true\n" +
		"    tokenFile: " + tokPath + "\n" +
		"    access:\n" +
		"      - subject: group\n" +
		"        name: k9w:super-admin\n" +
		"        role: admin\n"
	writeAtomic(tokPath, "tok-1\n")
	writeAtomic(cfgPath, cfgYAML)

	logs := &syncBuffer{}
	// Both ClustersBackend and SettingsBackend return ErrNotFound so only
	// --clusters-config starts the syncReplica poller.
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.ClustersBackend = failingBackend{loadErr: store.ErrNotFound}
		d.SettingsBackend = failingBackend{loadErr: store.ErrNotFound}
		d.ReplicaPoll = 20 * time.Millisecond
		d.Logger = slog.New(slog.NewTextHandler(logs, nil))
	}, "--clusters-config="+cfgPath, "--cluster-allow-cidrs=127.0.0.0/8")

	monCtx, monCancel := context.WithCancel(context.Background())
	t.Cleanup(monCancel)
	e.app.StartMonitor(monCtx)

	root := adminClient(t, e)
	checkNS := func() (int, string) {
		authMu.Lock()
		before := len(nsAuths)
		authMu.Unlock()
		r := root.do(http.MethodGet, "/api/namespaces?cluster=prod", "")
		authMu.Lock()
		defer authMu.Unlock()
		if len(nsAuths) <= before {
			return r.status, ""
		}
		return r.status, nsAuths[len(nsAuths)-1]
	}

	if status, auth := checkNS(); status != http.StatusOK || auth != "Bearer tok-1" {
		t.Fatalf("initial /api/namespaces?cluster=prod = %d, auth=%q, want 200 Bearer tok-1", status, auth)
	}

	// Rewriting the tokenFile is picked up by the replica poll.
	writeAtomic(tokPath, "tok-2\n")
	waitAuth := func(want string) {
		t.Helper()
		var lastStatus int
		var lastAuth string
		for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(25 * time.Millisecond) {
			lastStatus, lastAuth = checkNS()
			if lastStatus == http.StatusOK && lastAuth == want {
				return
			}
		}
		t.Fatalf("timed out waiting for %q (last status=%d auth=%q)", want, lastStatus, lastAuth)
	}
	waitAuth("Bearer tok-2")

	// An invalid (empty) tokenFile causes the poll to warn while keeping tok-2 served.
	writeAtomic(tokPath, "   \n")
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		if strings.Contains(logs.String(), "--clusters-config") {
			break
		}
	}
	if !strings.Contains(logs.String(), "--clusters-config") {
		t.Fatalf("expected poll warning for bad tokenFile, logs:\n%s", logs.String())
	}
	if status, auth := checkNS(); status != http.StatusOK || auth != "Bearer tok-2" {
		t.Fatalf("after invalid tokenFile: status=%d auth=%q, want 200 Bearer tok-2", status, auth)
	}

	// An invalid clusters.yaml also keeps serving tok-2.
	writeAtomic(cfgPath, ":::not valid yaml")
	if err := staticReload(&config.Config{ClustersConfig: cfgPath}, e.app.Clusters)(context.Background()); err == nil {
		t.Fatal("staticReload succeeded on invalid YAML")
	}
	if status, auth := checkNS(); status != http.StatusOK || auth != "Bearer tok-2" {
		t.Fatalf("after invalid config YAML: status=%d auth=%q, want 200 Bearer tok-2", status, auth)
	}

	// Restoring valid files applies the next rotated token through the poll.
	writeAtomic(tokPath, "tok-3\n")
	writeAtomic(cfgPath, cfgYAML)
	waitAuth("Bearer tok-3")
}
