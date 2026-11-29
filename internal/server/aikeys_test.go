package server

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/ws"
)

// fakeKeys is an AIKeys that remembers what it was given.
type fakeKeys struct {
	mu   sync.Mutex
	set  map[string]string
	fail error
}

func (f *fakeKeys) UserKeys(string) ([]ai.UserKeyInfo, error) {
	return []ai.UserKeyInfo{{ID: "p", Label: "P", Type: "openai", AllowUserKeys: true}}, nil
}

func (f *fakeKeys) SetUserKey(_ context.Context, user, provider, key string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		return f.fail
	}
	if f.set == nil {
		f.set = map[string]string{}
	}
	f.set[user+"/"+provider] = key
	return nil
}

func (f *fakeKeys) DeleteUserKey(_ context.Context, user, provider string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.set, user+"/"+provider)
	return f.fail
}

func newKeysEnv(t *testing.T, keys AIKeys, wa *writeAuth, dev bool) *writeEnv {
	t.Helper()
	api := newWriteAPI(t)
	args := []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080", "--feature-ai"}
	if dev {
		args = []string{"--dev-kubeconfig", "--external-url", "http://127.0.0.1:8080", "--feature-ai", "--ai-config=/x"}
	}
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var f *kube.Factory
	var auth Authenticator = wa
	if dev {
		f = kube.NewDevFactoryForConfig(&rest.Config{Host: api.srv.URL})
		da, _ := NewDevAuth()
		auth = &devCSRF{da}
	} else if f, err = kube.NewImpersonatingFactory(&rest.Config{Host: api.srv.URL}, "kind-test", cfg.Groups, 0); err != nil {
		t.Fatal(err)
	}
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	t.Cleanup(hub.Close)
	rec := &audit.Recorder{}
	o := Options{
		Config: cfg, Kube: f, Auth: auth, Hub: hub, Audit: rec, AI: newTestService(t, testAIConfig(t, ""), nil), AIKeys: keys,
		Logger: slog.New(slog.DiscardHandler),
	}
	if !dev {
		o.AuthMiddleware = func(h http.Handler) http.Handler { return h }
		o.AuthHandler = http.NotFoundHandler()
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return &writeEnv{s: s, api: api, rec: rec}
}

// devCSRF is DevAuth with the test CSRF token.
type devCSRF struct{ *DevAuth }

func (devCSRF) CheckCSRF(r *http.Request) bool { return r.Header.Get("X-CSRF-Token") == "tok" }

func TestAIKeyRoutes(t *testing.T) {
	const secret = "sk-user-secret-42"
	keys := &fakeKeys{}
	wa := &writeAuth{stepUp: true}
	e := newKeysEnv(t, keys, wa, false)

	w := e.do("GET", "/api/ai/keys", "", false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"providers":[{"id":"p","label":"P","type":"openai","allowUserKeys":true,"hasOwnKey":false,"hasSharedKey":false}]`) {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	if w := e.do("PUT", "/api/ai/keys/p", `{"key":"`+secret+`"}`, false); w.Code != 403 || errorCode(t, w) != "csrf_failed" {
		t.Fatalf("no csrf: %d %s", w.Code, w.Body)
	}
	wa.stepUp = false
	if w := e.do("PUT", "/api/ai/keys/p", `{"key":"`+secret+`"}`, true); w.Code != 401 || errorCode(t, w) != "stepup_required" {
		t.Fatalf("no step-up: %d %s", w.Code, w.Body)
	}
	wa.stepUp = true
	if w := e.do("PUT", "/api/ai/keys/p", `{"key":"`+secret+`","x":1}`, true); w.Code != 400 || errorCode(t, w) != "invalid_key" || strings.Contains(w.Body.String(), secret) {
		t.Fatalf("unknown field: %d %s", w.Code, w.Body)
	}
	if w := e.do("PUT", "/api/ai/keys/p", `{"key":"`+secret+`"}`, true); w.Code != 204 {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	if keys.set["alice/p"] != secret {
		t.Fatalf("stored %v", keys.set)
	}
	if w := e.do("DELETE", "/api/ai/keys/p", "", true); w.Code != 204 {
		t.Fatalf("delete: %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/api/ai/keys/p", "", true); w.Code != 405 {
		t.Fatalf("post: %d", w.Code)
	}
	for _, tt := range []struct {
		err    error
		status int
		code   string
	}{
		{ai.ErrUserKeysDisabled, 403, "user_keys_disabled"},
		{ai.ErrUnknownProvider, 404, "unknown_provider"},
		{ai.ErrInvalidKey, 400, "invalid_key"},
		{ai.ErrStoreConflict, 409, "store_conflict"},
		{ai.ErrUnavailable, 501, "ai_unavailable"},
		{io.ErrUnexpectedEOF, 503, "unavailable"},
	} {
		keys.fail = tt.err
		if w := e.do("PUT", "/api/ai/keys/p", `{"key":"`+secret+`"}`, true); w.Code != tt.status || errorCode(t, w) != tt.code {
			t.Errorf("%v: %d %s", tt.err, w.Code, w.Body)
		}
	}
	var lines []string
	for _, ev := range e.rec.Events() {
		lines = append(lines, ev.Action.String()+" "+ev.User+" "+ev.Name+" "+ev.Detail)
	}
	got := strings.Join(lines, "\n")
	if got != "ai_key_set alice p scope=user\nai_key_delete alice p scope=user" || strings.Contains(got, secret) {
		t.Fatalf("audit:\n%s", got)
	}
}

func TestAIKeyRoutesUnavailable(t *testing.T) {
	// No store behind the routes, and dev mode: 501 for every route.
	for name, e := range map[string]*writeEnv{
		"no store": newKeysEnv(t, nil, &writeAuth{stepUp: true}, false),
		"dev":      newKeysEnv(t, &fakeKeys{}, nil, true),
	} {
		for _, m := range []string{"GET", "PUT", "DELETE"} {
			path := "/api/ai/keys/p"
			if m == "GET" {
				path = "/api/ai/keys"
			}
			w := e.do(m, path, `{"key":"k"}`, true)
			if w.Code != 501 || errorCode(t, w) != "ai_unavailable" {
				t.Errorf("%s %s: %d %s", name, m, w.Code, w.Body)
			}
		}
	}
	// The assistant off: 403 like every other assistant route.
	off := newWriteEnv(t, false, &writeAuth{stepUp: true})
	if w := off.do("GET", "/api/ai/keys", "", false); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
		t.Fatalf("off: %d %s", w.Code, w.Body)
	}
}

func TestAIConfigShowsKeyState(t *testing.T) {
	e := newKeysEnv(t, &fakeKeys{}, &writeAuth{stepUp: true}, false)
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/ai/config", nil)
	r.Host = "127.0.0.1:8080"
	e.s.Handler().ServeHTTP(w, r)
	// The test configuration has a file key for openai provider p.
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"key":"shared"`) || strings.Contains(w.Body.String(), "unavailable") {
		t.Fatalf("config %d %s", w.Code, w.Body)
	}
}
