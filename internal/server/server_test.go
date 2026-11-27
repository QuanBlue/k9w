package server

import (
	"encoding/json"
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

func fakeAPI(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/readyz":
			io.WriteString(w, "ok")
		case "/api/v1/namespaces":
			io.WriteString(w, `{"metadata":{},"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"kube-system"}}]}`)
		case "/api", "/apis":
			w.Header().Set("Content-Type", "application/json;g=apidiscovery.k8s.io;v=v2;as=APIGroupDiscoveryList")
			if r.URL.Path == "/api" {
				io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[{"resource":"pods","responseKind":{"kind":"Pod"},"scope":"Namespaced","shortNames":["po"],"verbs":["list"]}]}]}]}`)
			} else {
				io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[]}`)
			}
		default:
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"nope"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func newTestServer(t *testing.T, static fstest.MapFS, apiURL string) *Server {
	t.Helper()
	cfg, err := config.Load([]string{"--dev-kubeconfig"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: apiURL})
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	t.Cleanup(hub.Close)
	s, err := New(Options{Config: cfg, Kube: f, Auth: DevAuth{}, Hub: hub, Static: static, Built: static != nil})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func do(s *Server, method, target, host string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.Host = host
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	return w
}

func errorCode(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil || body.Error.Code == "" || body.Error.Message == "" {
		t.Fatalf("not an error body: %q (%v)", w.Body.String(), err)
	}
	return body.Error.Code
}

func TestEndpoints(t *testing.T) {
	api := fakeAPI(t)
	s := newTestServer(t, nil, api.URL)
	host := "127.0.0.1:8080"
	tests := []struct {
		name    string
		method  string
		path    string
		host    string
		status  int
		errCode string
		body    string // substring
	}{
		{"me", "GET", "/api/me", host, 200, "", `"username":"dev","groups":[],"features":{"readOnly":true,"exec":false,"secretReveal":false,"portForward":false}`},
		{"namespaces", "GET", "/api/namespaces", host, 200, "", `{"namespaces":["default","kube-system"]}`},
		{"resources", "GET", "/api/resources", host, 200, "", `{"resources":[{"group":"","version":"v1","resource":"pods","kind":"Pod","shortNames":["po"],"namespaced":true,"verbs":["list"]}]}`},
		{"post me", "POST", "/api/me", host, 405, "method_not_allowed", ""},
		{"delete namespaces", "DELETE", "/api/namespaces", host, 405, "method_not_allowed", ""},
		{"unknown api", "GET", "/api/object/_/v1/pods/default/x", host, 404, "not_found", ""},
		{"api root", "GET", "/api", host, 404, "not_found", ""},
		{"healthz", "GET", "/healthz", host, 200, "", `{"status":"ok"}`},
		{"readyz", "GET", "/readyz", host, 200, "", `{"status":"ok"}`},
		{"healthz any host", "GET", "/healthz", "10.0.0.7:8080", 200, "", `ok`},
		{"post healthz", "POST", "/healthz", host, 405, "method_not_allowed", ""},
		{"wrong host api", "GET", "/api/namespaces", "evil.example.com:8080", 421, "invalid_host", ""},
		{"wrong host static", "GET", "/", "evil.example.com", 421, "invalid_host", ""},
		{"wrong host ws", "GET", "/ws", "evil.example.com", 421, "invalid_host", ""},
		{"not built", "GET", "/ns/default/pods", host, 200, "", "frontend is not built"},
		{"ws without origin", "GET", "/ws", host, 403, "forbidden_origin", ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := do(s, tt.method, tt.path, tt.host)
			if w.Code != tt.status {
				t.Fatalf("status %d, want %d: %s", w.Code, tt.status, w.Body)
			}
			if tt.errCode != "" {
				if got := errorCode(t, w); got != tt.errCode {
					t.Fatalf("code %q, want %q", got, tt.errCode)
				}
			}
			if !strings.Contains(w.Body.String(), tt.body) {
				t.Fatalf("body %q does not contain %q", w.Body, tt.body)
			}
			checkSecurityHeaders(t, w.Result().Header)
		})
	}
}

func checkSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	csp := h.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "frame-ancestors 'none'", "script-src 'self'", "connect-src 'self' ws://127.0.0.1:8080"} {
		if !strings.Contains(csp, want) {
			t.Errorf("CSP %q lacks %q", csp, want)
		}
	}
	if strings.Contains(csp, "unsafe-eval") {
		t.Errorf("CSP allows unsafe-eval: %q", csp)
	}
	if h.Get("X-Content-Type-Options") != "nosniff" || h.Get("Referrer-Policy") != "no-referrer" {
		t.Errorf("headers %v", h)
	}
	if h.Get("Strict-Transport-Security") != "" {
		t.Error("HSTS over plain http")
	}
}

func TestKubeErrorPassThrough(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"namespaces is forbidden"}`)
	}))
	defer api.Close()
	s := newTestServer(t, nil, api.URL)
	w := do(s, "GET", "/api/namespaces", "127.0.0.1:8080")
	if w.Code != 403 || errorCode(t, w) != "forbidden" || !strings.Contains(w.Body.String(), "namespaces is forbidden") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("API responses must not be cached")
	}

	api.Close()
	s = newTestServer(t, nil, api.URL)
	w = do(s, "GET", "/api/namespaces", "127.0.0.1:8080")
	if w.Code != http.StatusBadGateway || errorCode(t, w) != "upstream_error" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := do(s, "GET", "/readyz", "x"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz %d", w.Code)
	}
}

func TestStatic(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":       {Data: []byte("<!doctype html><title>w9s</title>")},
		"assets/app-1.js":  {Data: []byte("console.log(1)")},
		"assets/app-1.css": {Data: []byte("body{}")},
		"favicon.svg":      {Data: []byte("<svg/>")},
	}
	s := newTestServer(t, fsys, fakeAPI(t).URL)
	tests := []struct {
		path, ctype, body, cache string
		status                   int
	}{
		{"/", "text/html", "<title>w9s</title>", "no-cache", 200},
		{"/index.html", "text/html", "<title>w9s</title>", "no-cache", 200},
		{"/ns/default/pods", "text/html", "<title>w9s</title>", "no-cache", 200},
		{"/ns/default/pods/my.pod.name/logs", "text/html", "<title>w9s</title>", "no-cache", 200},
		{"/assets/app-1.js", "text/javascript", "console.log", "immutable", 200},
		{"/assets/app-1.css", "text/css", "body", "immutable", 200},
		{"/favicon.svg", "image/svg+xml", "<svg", "no-cache", 200},
		{"/assets/missing.js", "text/plain", "not found", "", 404},
		{"/etc/passwd", "text/html", "<title>w9s</title>", "no-cache", 200},
		{"/assets/../index.html", "text/html", "", "", 307}, // ServeMux cleans the path first
	}
	for _, tt := range tests {
		t.Run(tt.path, func(t *testing.T) {
			w := do(s, "GET", tt.path, "127.0.0.1:8080")
			if w.Code != tt.status || !strings.HasPrefix(w.Header().Get("Content-Type"), tt.ctype) ||
				!strings.Contains(w.Body.String(), tt.body) || !strings.Contains(w.Header().Get("Cache-Control"), tt.cache) {
				t.Fatalf("%d %q %q %q", w.Code, w.Header().Get("Content-Type"), w.Header().Get("Cache-Control"), w.Body)
			}
			checkSecurityHeaders(t, w.Result().Header)
		})
	}
	if w := do(s, "POST", "/", "127.0.0.1:8080"); w.Code != 405 {
		t.Fatalf("POST / = %d", w.Code)
	}
}

func TestHostsWithViteOrigin(t *testing.T) {
	cfg, err := config.Load([]string{"--dev-kubeconfig", "--external-url", "http://localhost:5173"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	h := allowedHosts(cfg)
	for _, ok := range []string{"localhost:5173", "127.0.0.1:8080"} {
		if !h[ok] {
			t.Errorf("%s not allowed", ok)
		}
	}
	for _, bad := range []string{"localhost", "evil.com", "localhost:8080", ""} {
		if h[bad] {
			t.Errorf("%s allowed", bad)
		}
	}
}

func TestNewRefusesUnsafeConfig(t *testing.T) {
	cfg, err := config.Load([]string{"--dev-kubeconfig"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	defer hub.Close()
	nonDev := *cfg
	nonDev.Dev = false
	if _, err := New(Options{Config: &nonDev, Kube: f, Auth: DevAuth{}, Hub: hub}); err == nil {
		t.Fatal("dev auth accepted outside dev mode")
	}
	if _, err := New(Options{Config: cfg, Kube: f, Hub: hub}); err == nil {
		t.Fatal("missing authenticator accepted")
	}
}
