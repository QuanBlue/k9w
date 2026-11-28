package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/w9s/internal/config"
	"github.com/QuanBlue/w9s/internal/kube"
	"github.com/QuanBlue/w9s/internal/ws"
)

func newBaseServer(t *testing.T, ext string) *Server {
	t.Helper()
	cfg, err := config.Load([]string{"--dev-kubeconfig", "--external-url", ext}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: fakeAPI(t).URL})
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	t.Cleanup(hub.Close)
	auth, err := NewDevAuth()
	if err != nil {
		t.Fatal(err)
	}
	fsys := fstest.MapFS{
		"index.html":      {Data: []byte("<!doctype html><html><head><title>w9s</title></head></html>")},
		"assets/app-1.js": {Data: []byte("console.log(1)")},
	}
	s, err := New(Options{Config: cfg, Kube: f, Auth: auth, Hub: hub, Static: fsys, Built: true, Version: "v0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestBasePathRouting(t *testing.T) {
	s := newBaseServer(t, "http://127.0.0.1:8080/a/w9s")
	host := "127.0.0.1:8080"
	const outsideText = "w9s is served under /a/w9s/"
	tests := []struct {
		name, method, path, host string
		status                   int
		body                     string // substring
		location                 string
	}{
		{"redirect base", "GET", "/a/w9s", host, 308, "", "/a/w9s/"},
		{"redirect keeps query", "GET", "/a/w9s?x=1", host, 308, "", "/a/w9s/?x=1"},
		{"redirect head", "HEAD", "/a/w9s", host, 308, "", "/a/w9s/"},
		{"post base", "POST", "/a/w9s", host, 404, outsideText, ""},
		{"index", "GET", "/a/w9s/", host, 200, `<head><base href="/a/w9s/" /><title>`, ""},
		{"index head", "HEAD", "/a/w9s/", host, 200, "", ""},
		{"index.html", "GET", "/a/w9s/index.html", host, 200, `<base href="/a/w9s/" />`, ""},
		{"deep link", "GET", "/a/w9s/ns/default/pods/web-0/logs", host, 200, `<base href="/a/w9s/" />`, ""},
		{"asset", "GET", "/a/w9s/assets/app-1.js", host, 200, "console.log", ""},
		{"missing asset", "GET", "/a/w9s/assets/x.js", host, 404, "not found", ""},
		{"me", "GET", "/a/w9s/api/me", host, 200, `"basePath":"/a/w9s"`, ""},
		{"me head", "HEAD", "/a/w9s/api/me", host, 200, "", ""},
		{"encoded name inside", "GET", "/a/w9s/api/object/_/v1/pods/default/a%2Fb", host, 400, "bad_request", ""},
		{"unknown api", "GET", "/a/w9s/api/nope", host, 404, "not_found", ""},
		{"csrf still applies", "POST", "/a/w9s/api/me", host, 403, "csrf_failed", ""},
		{"host check inside", "GET", "/a/w9s/api/me", "evil.example.com", 421, "invalid_host", ""},
		{"host check static", "GET", "/a/w9s/", "evil.example.com", 421, "invalid_host", ""},
		{"ws inside", "GET", "/a/w9s/ws", host, 403, "forbidden_origin", ""},
		{"healthz root", "GET", "/healthz", "10.0.0.7:8080", 200, "ok", ""},
		{"readyz root", "GET", "/readyz", "10.0.0.7:8080", 200, "ok", ""},
		{"healthz base", "GET", "/a/w9s/healthz", host, 200, "ok", ""},

		// Outside the base path.
		{"root", "GET", "/", host, 404, outsideText, ""},
		{"root api", "GET", "/api/me", host, 404, outsideText, ""},
		{"root api head", "HEAD", "/api/me", host, 404, "", ""},
		{"root index", "GET", "/index.html", host, 404, outsideText, ""},
		{"root asset", "GET", "/assets/app-1.js", host, 404, outsideText, ""},
		{"root ws", "GET", "/ws", host, 404, outsideText, ""},
		{"root deep link", "GET", "/ns/default/pods", host, 404, outsideText, ""},
		{"healthz slash", "GET", "/healthz/", host, 404, outsideText, ""},
		{"parent", "GET", "/a", host, 404, outsideText, ""},
		{"parent slash", "GET", "/a/", host, 404, outsideText, ""},
		{"sibling", "GET", "/m/w9s/api/me", host, 404, outsideText, ""},
		{"no segment boundary", "GET", "/a/w9sX/api/me", host, 404, outsideText, ""},
		{"no segment boundary 2", "GET", "/a/w9s-x/api/me", host, 404, outsideText, ""},
		{"no segment boundary 3", "GET", "/a/w9s.api/me", host, 404, outsideText, ""},
		{"case", "GET", "/A/W9S/api/me", host, 404, outsideText, ""},

		// Path confusion.
		{"dotdot after base", "GET", "/a/w9s/../api/me", host, 404, outsideText, ""},
		{"dotdot back in", "GET", "/x/../a/w9s/api/me", host, 404, outsideText, ""},
		{"dot after base", "GET", "/a/w9s/./api/me", host, 404, outsideText, ""},
		{"dotdot deep", "GET", "/a/w9s/api/../../api/me", host, 404, outsideText, ""},
		{"trailing dotdot", "GET", "/a/w9s/api/me/..", host, 404, outsideText, ""},
		{"double slash after base", "GET", "/a/w9s//api/me", host, 404, outsideText, ""},
		{"double slash inside", "GET", "/a/w9s/api//me", host, 404, outsideText, ""},
		{"double slash lead", "GET", "//a/w9s/api/me", host, 404, outsideText, ""},
		{"double slash in base", "GET", "/a//w9s/api/me", host, 404, outsideText, ""},
		{"encoded slash after base", "GET", "/a/w9s%2Fapi/me", host, 404, outsideText, ""},
		{"encoded slash lower", "GET", "/a/w9s%2fapi/me", host, 404, outsideText, ""},
		{"encoded slash dotdot", "GET", "/a/w9s%2F..%2Fapi/me", host, 404, outsideText, ""},
		{"encoded slash dotdot 2", "GET", "/a/w9s%2F../api/me", host, 404, outsideText, ""},
		{"encoded slash in base", "GET", "/a%2Fw9s/api/me", host, 404, outsideText, ""},
		{"encoded letter in base", "GET", "/a/w9%73/api/me", host, 404, outsideText, ""},
		{"encoded letter base only", "GET", "/a/w9%73", host, 404, outsideText, ""},
		{"encoded dotdot", "GET", "/a/w9s/%2e%2e/api/me", host, 404, outsideText, ""},
		{"encoded dotdot upper", "GET", "/a/w9s/%2E%2E/api/me", host, 404, outsideText, ""},
		{"encoded dot", "GET", "/a/w9s/%2e/api/me", host, 404, outsideText, ""},
		{"backslash", "GET", `/a/w9s\..\api\me`, host, 404, outsideText, ""},
		{"encoded backslash", "GET", "/a/w9s%5C..%5Capi/me", host, 404, outsideText, ""},
		{"dotdot head", "HEAD", "/a/w9s/../api/me", host, 404, "", ""},
		{"dotdot post", "POST", "/a/w9s/../api/me", host, 404, outsideText, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := do(s, tt.method, tt.path, tt.host)
			if w.Code != tt.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tt.status, w.Body)
			}
			if !strings.Contains(w.Body.String(), tt.body) {
				t.Fatalf("body %q does not contain %q", w.Body, tt.body)
			}
			if got := w.Header().Get("Location"); got != tt.location {
				t.Fatalf("Location %q, want %q", got, tt.location)
			}
			h := w.Result().Header
			checkSecurityHeaders(t, h)
			if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "base-uri http://127.0.0.1:8080/a/w9s/;") {
				t.Errorf("CSP base-uri: %q", csp)
			}
		})
	}
}

// TestBasePathRedirectsInside: redirects made by the inner mux keep the prefix.
func TestBasePathRedirectsInside(t *testing.T) {
	cfg, err := config.Load([]string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080/a/w9s"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fakeAPI(t).URL}, "kind", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	defer hub.Close()
	var seen []string
	s, err := New(Options{Config: cfg, Kube: f, Auth: &fakeAuth{}, Hub: hub,
		AuthMiddleware: func(h http.Handler) http.Handler {
			return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { seen = append(seen, r.URL.Path); h.ServeHTTP(w, r) })
		},
		AuthHandler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })})
	if err != nil {
		t.Fatal(err)
	}
	host := "127.0.0.1:8080"
	if w := do(s, "GET", "/a/w9s/api/auth", host); w.Code/100 != 3 || w.Header().Get("Location") != "/a/w9s/api/auth/" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
	if w := do(s, "POST", "/a/w9s/api/auth/login", host); w.Code != 204 {
		t.Fatalf("login %d %s", w.Code, w.Body)
	}
	if w := do(s, "POST", "/api/auth/login", host); w.Code != 404 {
		t.Fatalf("login outside base %d", w.Code)
	}
	if strings.Join(seen, ",") != "/api/auth,/api/auth/login" {
		t.Fatalf("inner paths %v", seen)
	}
	// The body limit applies under the base path.
	req := httptest.NewRequest("POST", "/a/w9s/api/auth/login", strings.NewReader(strings.Repeat("x", maxBodyBytes+1)))
	req.Host = host
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("body limit: %d", w.Code)
	}
}

func TestCanonical(t *testing.T) {
	for p, want := range map[string]bool{
		"/a/w9s/": true, "/a/w9s/api/me": true, "/a/w9s/ns/x/": true,
		"/a/w9s//": false, "/a//w9s": false, "/a/w9s/./x": false, "/a/w9s/../x": false, "/a/w9s/x/..": false, "/a/w9s/x/.": false,
		"/a/w9s/..x": true, "/a/w9s/x..": true,
	} {
		if canonical(p) != want {
			t.Errorf("canonical(%q) = %v", p, !want)
		}
	}
}
