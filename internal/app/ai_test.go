package app

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// answerProvider answers every call with a short text.
type answerProvider struct{}

func (answerProvider) Complete(_ context.Context, _ ai.Request, onText func(string)) (*ai.Response, error) {
	if onText != nil {
		onText("hello from the fake model")
	}
	return &ai.Response{Message: ai.Message{Role: ai.RoleAssistant, Text: "hello from the fake model"}, Stop: ai.StopEnd}, nil
}

func testAIConfig(t *testing.T) *ai.Config {
	t.Helper()
	y := "providers:\n  - id: p\n    type: openai\n    apiKeyEnv: K\n    models:\n      - {id: m}\n"
	c, err := ai.ParseConfig([]byte(y), func(string) string { return "fake-key" }, func(string) ([]byte, error) { return nil, errors.New("no files") })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// newAIApp is newEnv with the assistant on and a fake model provider.
func newAIApp(t *testing.T, extra ...string) *env {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	args := append([]string{"--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url", origin, "--listen", addr,
		"--feature-ai", "--ai-config=/unused/ai.yaml"}, extra...)
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	fk := newFakeKube(t)
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	ub := store.NewMemoryBackend()
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	ab := &syncBuffer{}
	a, err := New(context.Background(), cfg, Deps{
		Factory: f, UsersBackend: ub, KeysBackend: store.NewMemoryBackend(),
		Audit: ab, Now: clk.Now, PasswordParams: cheap, RecheckInterval: 20 * time.Millisecond, Version: "v0.0.0-test",
		AIConfig:   testAIConfig(t),
		AIProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return answerProvider{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	openPrimary(t, a, cfg.Groups)
	srv.Config.Handler = a.Server.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, origin: origin, app: a, clock: clk, audit: ab, users: signedUsers(t, a, ub), kube: fk}
}

// TestAIEndToEnd runs a turn through the real login, WebSocket and server:
// the identity of the session reaches the assistant, the conversation is
// readable over HTTP, an ai_turn line is audited, and logout drops it.
func TestAIEndToEnd(t *testing.T) {
	e := newAIApp(t)
	e.addUser("bob", "k9w:super-admin")
	c := e.client()
	c.enroll("bob")

	r := c.do("GET", "/api/me", "")
	if f, _ := r.json()["features"].(map[string]any); f["ai"] != true {
		t.Fatalf("features %v", r.json()["features"])
	}
	r = c.do("GET", "/api/ai/config", "")
	if r.status != 200 || !strings.Contains(string(r.body), `"ref":"p/m"`) {
		t.Fatalf("config %d %s", r.status, r.body)
	}

	ws := c.mustDial()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"op":"ai","id":"t1","ai":{"kind":"ask","model":"p/m","text":"why is it failing"}}`)); err != nil {
		t.Fatal(err)
	}
	var conv, text, end string
	for end == "" {
		_, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		var f struct {
			ID, T, Ev, Conv, Text, End string
		}
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if f.ID != "t1" || f.T != "ai" {
			t.Fatalf("frame %s", b)
		}
		switch f.Ev {
		case ai.EvConv:
			conv = f.Conv
		case ai.EvText:
			text += f.Text
		case ai.EvDone:
			end = f.End
		}
	}
	if conv == "" || text != "hello from the fake model" || end != ai.EndAnswer {
		t.Fatalf("conv %q text %q end %q", conv, text, end)
	}

	r = c.do("GET", "/api/ai/conversations/"+conv, "")
	if r.status != 200 || !strings.Contains(string(r.body), "hello from the fake model") {
		t.Fatalf("snapshot %d %s", r.status, r.body)
	}
	if lines := e.audit.String(); !strings.Contains(lines, `"action":"ai_turn"`) || strings.Contains(lines, "why is it failing") || strings.Contains(lines, "hello from the fake model") {
		t.Fatalf("audit %s", lines)
	}

	// The identity the assistant saw: the role group of the access table.
	bob := kube.Identity{Username: "bob", Groups: []string{"k9w:admin"}}
	if len(e.app.ai.Conversations(bob)) != 1 {
		t.Fatal("no conversation before logout")
	}
	// Signing out everywhere deletes the stored conversations (ADR 0014); a
	// plain logout keeps them (TestConversationSurvivesLogout).
	if r := c.post("/api/auth/logout-all", `{}`); r.status != 200 {
		t.Fatalf("logout-all %d %s", r.status, r.body)
	}
	if n := len(e.app.ai.Conversations(bob)); n != 0 {
		t.Fatalf("%d conversations after logout-all", n)
	}
}

func TestAIOffByDefault(t *testing.T) {
	e := newEnv(t)
	e.addUser("bob", "k9w:super-admin")
	c := e.client()
	c.enroll("bob")
	expect(t, c.do("GET", "/api/ai/config", ""), 403, "feature_disabled")
	if e.app.ai != nil {
		t.Fatal("an assistant was built without --feature-ai")
	}
}

func TestAIConfigErrorStopsStart(t *testing.T) {
	cfg, err := config.Load([]string{"--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url", "http://127.0.0.1:1", "--listen", "127.0.0.1:1",
		"--feature-ai", "--ai-config=/nonexistent/k9w-ai.yaml"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(context.Background(), cfg, Deps{
		Factory: f, UsersBackend: store.NewMemoryBackend(), KeysBackend: store.NewMemoryBackend(), Audit: &syncBuffer{}, PasswordParams: cheap,
	})
	if err == nil || !strings.Contains(err.Error(), "/nonexistent/k9w-ai.yaml") {
		t.Fatalf("error %v", err)
	}
}
