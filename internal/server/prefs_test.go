package server

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/ws"
)

func newPrefsEnv(t *testing.T, p Prefs, wa *writeAuth, dev bool) *writeEnv {
	t.Helper()
	api := newWriteAPI(t)
	args := []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"}
	if dev {
		args = []string{"--dev-kubeconfig", "--external-url", "http://127.0.0.1:8080"}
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
	o := Options{Config: cfg, Kube: f, Auth: auth, Hub: hub, Audit: rec, Prefs: p, Logger: slog.New(slog.DiscardHandler)}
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

func prefsOf(t *testing.T, body string) (prefs.Prefs, bool) {
	t.Helper()
	var out struct {
		Prefs prefs.Prefs `json:"prefs"`
		Saved bool        `json:"saved"`
	}
	if err := json.Unmarshal([]byte(body), &out); err != nil {
		t.Fatalf("%v: %s", err, body)
	}
	return out.Prefs, out.Saved
}

func TestPrefsRoutes(t *testing.T) {
	st := prefs.New(store.NewMemoryBackend(), nil)
	alice := &kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	wa := &writeAuth{id: alice}
	e := newPrefsEnv(t, st, wa, false)

	w := e.do("GET", "/api/me/prefs", "", false)
	if p, saved := prefsOf(t, w.Body.String()); w.Code != 200 || saved || len(p) != 0 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("first get: %d %s", w.Code, w.Body)
	}
	body := `{"prefs":{"k9w.theme":"dracula","k9w.text.wrap":"1"}}`
	if w := e.do("PUT", "/api/me/prefs", body, false); w.Code != 403 || errorCode(t, w) != "csrf_failed" {
		t.Fatalf("no csrf: %d %s", w.Code, w.Body)
	}
	if w := e.doWith("PUT", "/api/me/prefs", body, map[string]string{"Origin": "https://evil.example"}); w.Code != 403 || errorCode(t, w) != "invalid_origin" {
		t.Fatalf("cross origin: %d %s", w.Code, w.Body)
	}
	if w := e.doWith("PUT", "/api/me/prefs", body, map[string]string{"Sec-Fetch-Site": "cross-site"}); w.Code != 403 || errorCode(t, w) != "invalid_origin" {
		t.Fatalf("cross site: %d %s", w.Code, w.Body)
	}
	if _, saved, _ := st.Get(t.Context(), "alice"); saved {
		t.Fatal("a refused PUT was stored")
	}
	if w := e.do("PUT", "/api/me/prefs", body, true); w.Code != 204 {
		t.Fatalf("put: %d %s", w.Code, w.Body)
	}
	w = e.do("GET", "/api/me/prefs", "", false)
	if p, saved := prefsOf(t, w.Body.String()); !saved || p["k9w.theme"] != "dracula" || p["k9w.text.wrap"] != "1" || len(p) != 2 {
		t.Fatalf("get: %d %s", w.Code, w.Body)
	}

	// Whitelist and values.
	for _, bad := range []string{
		`{"prefs":{"k9w.bookmarks:/":"[]"}}`,
		`{"prefs":{"k9w.theme":"<b>"}}`,
		`{"prefs":{"k9w.aiDockWidth":"5"}}`,
		`{"prefs":{"k9w.theme":"nord"},"user":"bob"}`,
		`{"prefs":{"k9w.theme":1}}`,
		`not json`,
	} {
		if w := e.do("PUT", "/api/me/prefs", bad, true); w.Code != 400 || errorCode(t, w) != "invalid_prefs" {
			t.Fatalf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
	// Size.
	huge := `{"prefs":{"k9w.ai.model":"` + strings.Repeat("m", 2*prefs.MaxBytes) + `"}}`
	if w := e.do("PUT", "/api/me/prefs", huge, true); w.Code != 413 {
		t.Fatalf("huge: %d %s", w.Code, w.Body)
	}
	if w := e.do("PUT", "/api/me/prefs", `{"prefs":{"k9w.ai.model":"`+strings.Repeat("m", 300)+`"}}`, true); w.Code != 400 {
		t.Fatalf("long model: %d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/api/me/prefs", body, true); w.Code != 405 {
		t.Fatalf("post: %d", w.Code)
	}

	// Another account sees its own, not alice's.
	wa.id = &kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}}
	w = e.do("GET", "/api/me/prefs", "", false)
	if p, saved := prefsOf(t, w.Body.String()); w.Code != 200 || saved || len(p) != 0 {
		t.Fatalf("bob: %d %s", w.Code, w.Body)
	}
	if w := e.do("PUT", "/api/me/prefs", `{"prefs":{"k9w.theme":"nord"}}`, true); w.Code != 204 {
		t.Fatalf("bob put: %d %s", w.Code, w.Body)
	}
	if p, _, _ := st.Get(t.Context(), "alice"); p["k9w.theme"] != "dracula" {
		t.Fatalf("bob changed alice's: %v", p)
	}

	// Not signed in.
	wa.noID = true
	if w := e.do("GET", "/api/me/prefs", "", false); w.Code != 401 {
		t.Fatalf("anonymous get: %d", w.Code)
	}
}

func TestPrefsUnavailable(t *testing.T) {
	// Dev mode: no accounts, the browser keeps them.
	e := newPrefsEnv(t, prefs.New(store.NewMemoryBackend(), nil), nil, true)
	if w := e.do("GET", "/api/me/prefs", "", false); w.Code != 501 || errorCode(t, w) != "prefs_unavailable" {
		t.Fatalf("dev: %d %s", w.Code, w.Body)
	}
	// No store.
	e = newPrefsEnv(t, nil, &writeAuth{}, false)
	if w := e.do("PUT", "/api/me/prefs", `{"prefs":{}}`, true); w.Code != 501 {
		t.Fatalf("no store: %d %s", w.Code, w.Body)
	}
}
