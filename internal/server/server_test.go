package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/ws"
)

func fakeAPI(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/readyz":
			io.WriteString(w, "ok")
		case "/version":
			io.WriteString(w, `{"gitVersion":"v1.34.0"}`)
		case "/api/v1/namespaces/default/pods/web-0":
			io.WriteString(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"web-0","namespace":"default","managedFields":[{"manager":"x"}]},"spec":{"nodeName":"n1"},"status":{"phase":"Running"}}`)
		case "/api/v1/namespaces/default/secrets/db":
			io.WriteString(w, `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"db","namespace":"default","annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{\"data\":{\"pw\":\"aHVudGVyMg==\"}}"}},"data":{"pw":"aHVudGVyMg=="}}`)
		case "/api/v1/nodes/n1":
			io.WriteString(w, `{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1"}}`)
		case "/api/v1/events", "/api/v1/namespaces/default/events":
			io.WriteString(w, `{"items":[]}`)
		case "/api/v1/namespaces":
			io.WriteString(w, `{"metadata":{},"items":[{"metadata":{"name":"default"}},{"metadata":{"name":"kube-system"}}]}`)
		case "/api", "/apis":
			w.Header().Set("Content-Type", "application/json;g=apidiscovery.k8s.io;v=v2;as=APIGroupDiscoveryList")
			if r.URL.Path == "/api" {
				io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[{"resource":"pods","responseKind":{"kind":"Pod"},"scope":"Namespaced","shortNames":["po"],"verbs":["list"]},{"resource":"secrets","responseKind":{"kind":"Secret"},"scope":"Namespaced","verbs":["list"]},{"resource":"configmaps","responseKind":{"kind":"ConfigMap"},"scope":"Namespaced","verbs":["list"]},{"resource":"nodes","responseKind":{"kind":"Node"},"scope":"Cluster","shortNames":["no"],"verbs":["list"]}]}]}]}`)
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
	auth, err := NewDevAuth()
	if err != nil {
		t.Fatal(err)
	}
	s, err := New(Options{Config: cfg, Kube: f, Auth: auth, Hub: hub, Static: static, Built: static != nil, Version: "v0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func do(s *Server, method, target, host string, hdr ...string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, nil)
	r.Host = host
	for i := 0; i+1 < len(hdr); i += 2 {
		r.Header.Set(hdr[i], hdr[i+1])
	}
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
		{"me", "GET", "/api/me", host, 200, "", `"username":"dev","groups":[],"features":{"readOnly":true,"exec":false,"secretReveal":false,"portForward":false,"ai":false,"history":true,"rightsizing":false,"trafficmap":false,"security":false,"debug":{"enabled":false,"node":false,"images":[{"image":"busybox:1.36","description":"basic shell tools"},{"image":"nicolaka/netshoot:v0.13","description":"network troubleshooting"},{"image":"alpine:3.21","description":"apk package manager"}],"profiles":["general","baseline","restricted","netadmin"]}}`},
		{"me extras", "GET", "/api/me", host, 200, "", `"mode":"dev","cluster":"","version":"v0.1.0","k8sVersion":"v1.34.0","basePath":"","clusterId":"default","access":{"role":"admin","all":true,"namespaces":[]},"superAdmin":false,"adminClusters":[],"topRole":"","terminal":{"maxSessions":8,"fileMaxBytes":20971520}}`},
		{"namespaces", "GET", "/api/namespaces", host, 200, "", `{"namespaces":["default","kube-system"]}`},
		{"terminal download of no session", "GET", "/api/terminal/nope/download?path=/etc/hosts", host, 404, "unknown_session", ""},
		{"terminal upload is a POST", "GET", "/api/terminal/nope/upload?dir=/tmp&name=a", host, 405, "method_not_allowed", ""},
		{"terminal unknown op", "GET", "/api/terminal/nope/list", host, 404, "", ""},
		{"resources", "GET", "/api/resources", host, 200, "", `{"group":"","version":"v1","resource":"pods","kind":"Pod","shortNames":["po"],"namespaced":true,"verbs":["list"]}`},
		{"post me without csrf", "POST", "/api/me", host, 403, "csrf_failed", ""},
		{"delete namespaces without csrf", "DELETE", "/api/namespaces", host, 403, "csrf_failed", ""},
		{"unknown api", "GET", "/api/objects/_/v1/pods/default/x", host, 404, "not_found", ""},
		{"object json", "GET", "/api/object/_/v1/pods/default/web-0", host, 200, "", `{"masked":false,"object":{"apiVersion":"v1","kind":"Pod","metadata":{"name":"web-0","namespace":"default"},`},
		{"object yaml", "GET", "/api/object/_/v1/pods/default/web-0?format=yaml", host, 200, "", `{"masked":false,"yaml":"apiVersion: v1\nkind: Pod\nmetadata:\n  name: web-0\n`},
		{"object bad format", "GET", "/api/object/_/v1/pods/default/web-0?format=xml", host, 400, "bad_request", ""},
		{"secret json masked", "GET", "/api/object/_/v1/secrets/default/db", host, 200, "", `{"masked":true,"object":{"apiVersion":"v1","data":{"pw":"********"},"kind":"Secret","metadata":{"annotations":{},`},
		{"secret yaml masked", "GET", "/api/object/_/v1/secrets/default/db?format=yaml", host, 200, "", `pw: '********'`},
		{"secret describe masked", "GET", "/api/describe/_/v1/secrets/default/db", host, 200, "", `pw:  7 bytes`},
		{"cluster-scoped ignores ns", "GET", "/api/object/_/v1/nodes/default/n1", host, 200, "", `"name":"n1"`},
		{"cluster-scoped with _", "GET", "/api/describe/_/v1/nodes/_/n1", host, 200, "", `Name:               n1`},
		{"namespaced needs ns", "GET", "/api/object/_/v1/pods/_/web-0", host, 400, "bad_request", ""},
		{"describe pod", "GET", "/api/describe/_/v1/pods/default/web-0", host, 200, "", `Node:         n1/`},
		{"bad group", "GET", "/api/object/Apps/v1/deployments/default/x", host, 400, "bad_request", ""},
		{"bad ns", "GET", "/api/object/_/v1/pods/A_B/x", host, 400, "bad_request", ""},
		{"bad name", "GET", "/api/object/_/v1/pods/default/a%2Fb", host, 400, "bad_request", ""},
		{"missing segment", "GET", "/api/object/_/v1/pods/default", host, 404, "not_found", ""},
		{"object forbidden", "GET", "/api/object/_/v1/configmaps/default/x", host, 403, "forbidden", ""},
		{"auth without handler", "POST", "/api/auth/login", host, 404, "not_found", ""},
		{"api root", "GET", "/api", host, 404, "not_found", ""},
		{"healthz", "GET", "/healthz", host, 200, "", `{"status":"ok"}`},
		{"readyz", "GET", "/readyz", host, 200, "", `{"status":"ok"}`},
		{"healthz any host", "GET", "/healthz", "10.0.0.7:8080", 200, "", `ok`},
		{"post healthz", "POST", "/healthz", host, 405, "method_not_allowed", ""},
		{"wrong host api", "GET", "/api/namespaces", "evil.example.com:8080", 421, "invalid_host", ""},
		{"wrong host static", "GET", "/", "evil.example.com", 421, "invalid_host", ""},
		{"wrong host ws", "GET", "/ws", "evil.example.com", 421, "invalid_host", ""},
		{"localhost alias redirects", "GET", "/ns/default/pods?x=1", "localhost:8080", 302, "", ""},
		{"ipv6 loopback alias redirects", "GET", "/", "[::1]:8080", 302, "", ""},
		{"localhost other port", "GET", "/", "localhost:8081", 421, "invalid_host", ""},
		{"localhost alias post", "POST", "/api/me", "localhost:8080", 421, "invalid_host", ""},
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
			// The Secret fixture's value must never reach a response, base64 or decoded.
			if b := w.Body.String(); strings.Contains(b, "aHVudGVyMg") || strings.Contains(b, "hunter2") {
				t.Fatalf("body leaks the Secret value: %s", b)
			}
			if w.Code == 302 {
				if got, want := w.Header().Get("Location"), "http://127.0.0.1:8080"+tt.path; got != want {
					t.Fatalf("Location %q, want %q", got, want)
				}
			}
			checkSecurityHeaders(t, w.Result().Header)
		})
	}
}

func checkSecurityHeaders(t *testing.T, h http.Header) {
	t.Helper()
	csp := h.Get("Content-Security-Policy")
	for _, want := range []string{"default-src 'self'", "frame-ancestors 'none'", "script-src 'self'", "worker-src 'self'", "manifest-src 'self'", "connect-src 'self' ws://127.0.0.1:8080"} {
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
	if w.Code != http.StatusServiceUnavailable || errorCode(t, w) != "apiserver_unavailable" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := do(s, "GET", "/readyz", "x"); w.Code != http.StatusServiceUnavailable {
		t.Fatalf("readyz %d", w.Code)
	}
}

func TestStatic(t *testing.T) {
	fsys := fstest.MapFS{
		"index.html":       {Data: []byte("<!doctype html><title>k9w</title>")},
		"assets/app-1.js":  {Data: []byte("console.log(1)")},
		"assets/app-1.css": {Data: []byte("body{}")},
		"favicon.svg":      {Data: []byte("<svg/>")},
	}
	s := newTestServer(t, fsys, fakeAPI(t).URL)
	tests := []struct {
		path, ctype, body, cache string
		status                   int
	}{
		{"/", "text/html", `<base href="/" /><title>k9w</title>`, "no-cache", 200},
		{"/index.html", "text/html", "<title>k9w</title>", "no-cache", 200},
		{"/ns/default/pods", "text/html", "<title>k9w</title>", "no-cache", 200},
		{"/ns/default/pods/my.pod.name/logs", "text/html", "<title>k9w</title>", "no-cache", 200},
		{"/assets/app-1.js", "text/javascript", "console.log", "immutable", 200},
		{"/assets/app-1.css", "text/css", "body", "immutable", 200},
		{"/favicon.svg", "image/svg+xml", "<svg", "no-cache", 200},
		{"/assets/missing.js", "text/plain", "not found", "", 404},
		// Not an address of the app: a real 404, with the app as the body.
		{"/etc/passwd", "text/html", "<title>k9w</title>", "no-store", 404},
		{"/.git/config", "text/html", "<title>k9w</title>", "no-store", 404},
		{"/assets/", "text/html", "<title>k9w</title>", "no-store", 404},
		{"/ns/default", "text/html", "<title>k9w</title>", "no-store", 404},
		{"/c/prod/ns/_/nodes", "text/html", "<title>k9w</title>", "no-cache", 200},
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
	auth, _ := NewDevAuth()
	nonDev := *cfg
	nonDev.Dev, nonDev.Mode = false, config.ModeLocal
	imp, err := kube.NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "x", kube.DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(Options{Config: &nonDev, Kube: imp, Auth: auth, Hub: hub}); err == nil {
		t.Fatal("dev auth accepted outside dev mode")
	}
	if _, err := New(Options{Config: cfg, Kube: f, Hub: hub}); err == nil {
		t.Fatal("missing authenticator accepted")
	}
	if _, err := New(Options{Config: &nonDev, Kube: f, Auth: &fakeAuth{}, Hub: hub}); err == nil {
		t.Fatal("dev factory accepted outside dev mode")
	}
	if _, err := New(Options{Config: cfg, Kube: imp, Auth: auth, Hub: hub}); err == nil {
		t.Fatal("impersonating factory accepted in dev mode")
	}
	// Outside dev mode the login handler and session middleware must be wired.
	mw := func(h http.Handler) http.Handler { return h }
	ah := http.NotFoundHandler()
	for name, o := range map[string]Options{
		"no auth handler": {Config: &nonDev, Kube: imp, Auth: &fakeAuth{}, Hub: hub, AuthMiddleware: mw},
		"no middleware":   {Config: &nonDev, Kube: imp, Auth: &fakeAuth{}, Hub: hub, AuthHandler: ah},
	} {
		if _, err := New(o); err == nil {
			t.Fatalf("%s: accepted outside dev mode", name)
		}
	}
	if _, err := New(Options{Config: &nonDev, Kube: imp, Auth: &fakeAuth{}, Hub: hub, AuthHandler: ah, AuthMiddleware: mw}); err != nil {
		t.Fatalf("complete local-mode options refused: %v", err)
	}
}

type fakeAuth struct {
	id     kube.Identity
	err    error
	stepUp time.Time
}

func (a *fakeAuth) Identify(*http.Request) (kube.Identity, error) { return a.id, a.err }
func (a *fakeAuth) CSRFToken(*http.Request) string                { return "tok" }
func (a *fakeAuth) CheckCSRF(r *http.Request) bool                { return r.Header.Get("X-CSRF-Token") == "tok" }
func (a *fakeAuth) StepUp(*http.Request) (time.Time, bool)        { return a.stepUp, !a.stepUp.IsZero() }

// TestLocalModeServer runs the server as the wiring step will: a real
// authenticator and an impersonating factory.
func TestLocalModeServer(t *testing.T) {
	var mu sync.Mutex
	var users []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		users = append(users, r.URL.Path+" as "+sentAs(r)+" "+strings.Join(r.Header.Values("Impersonate-Group"), ","))
		mu.Unlock()
		switch r.URL.Path {
		case "/version":
			io.WriteString(w, `{"gitVersion":"v1.34.0"}`)
		default:
			io.WriteString(w, `{"metadata":{},"items":[{"metadata":{"name":"default"}}]}`)
		}
	}))
	defer api.Close()
	cfg, err := config.Load([]string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: api.URL}, "kind-k9w-dev", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	defer hub.Close()
	until := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	fa := &fakeAuth{id: kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}, stepUp: until}
	authHits := 0
	s, err := New(Options{Config: cfg, Kube: f, Auth: fa, Hub: hub, Version: "v0.1.0",
		AuthMiddleware: func(h http.Handler) http.Handler { return h },
		AuthHandler:    http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { authHits++; w.WriteHeader(204) })})
	if err != nil {
		t.Fatal(err)
	}
	host := "127.0.0.1:8080"
	w := do(s, "GET", "/api/me", host)
	want := `{"username":"alice","groups":["k9w:viewer"],"features":{"readOnly":true,"exec":false,"secretReveal":false,"portForward":false,"ai":false,"history":true,"rightsizing":false,"trafficmap":false,"security":false,"debug":{"enabled":false,"node":false,"images":[{"image":"busybox:1.36","description":"basic shell tools"},{"image":"nicolaka/netshoot:v0.13","description":"network troubleshooting"},{"image":"alpine:3.21","description":"apk package manager"}],"profiles":["general","baseline","restricted","netadmin"]}},"csrfToken":"tok","mode":"local","cluster":"kind-k9w-dev","version":"v0.1.0","k8sVersion":"v1.34.0","stepUpValidUntil":"2026-01-01T00:00:00Z","basePath":"","clusterId":"default","access":{"role":"viewer","all":true,"namespaces":[]},"superAdmin":false,"adminClusters":[],"topRole":"viewer","terminal":{"maxSessions":8,"fileMaxBytes":20971520}}`
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != want {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := do(s, "GET", "/api/namespaces", host); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	mu.Lock()
	if fmt.Sprint(users) != "[/version as   /api/v1/namespaces as k9w:alice k9w:viewer]" {
		t.Errorf("requests %v", users)
	}
	mu.Unlock()

	// /api/auth/ is served by the auth handler without the CSRF middleware.
	if w := do(s, "POST", "/api/auth/login", host); w.Code != 204 || authHits != 1 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("auth handler: %d hits %d", w.Code, authHits)
	}
	// CSRF on other non-GET requests.
	if w := do(s, "POST", "/api/me", host); w.Code != 403 || errorCode(t, w) != "csrf_failed" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := do(s, "POST", "/api/me", host, "X-CSRF-Token", "tok"); w.Code != 405 {
		t.Fatalf("with token %d %s", w.Code, w.Body)
	}

	// Authentication errors keep their code.
	for _, tt := range []struct {
		err  error
		code string
	}{
		{&AuthError{Status: 401, Code: "totp_required", Message: "TOTP verification required"}, "totp_required"},
		{fmt.Errorf("wrapped: %w", &AuthError{Status: 401, Code: "enroll_required"}), "enroll_required"},
		{errors.New("plain"), "unauthenticated"},
	} {
		fa.err = tt.err
		w := do(s, "GET", "/api/me", host)
		if w.Code != 401 || errorCode(t, w) != tt.code {
			t.Errorf("%v: %d %s", tt.err, w.Code, w.Body)
		}
	}
	// A group outside the allowlist gets no client.
	fa.err = nil
	fa.id = kube.Identity{Username: "alice", Groups: []string{"system:masters"}}
	if w := do(s, "GET", "/api/namespaces", host); w.Code != 403 {
		t.Fatalf("forbidden group: %d %s", w.Code, w.Body)
	}
}

func TestDevAuthCSRF(t *testing.T) {
	a, _ := NewDevAuth()
	b, _ := NewDevAuth()
	if a.CSRFToken(nil) == "" || a.CSRFToken(nil) == b.CSRFToken(nil) {
		t.Fatal("token not random per process")
	}
	for _, tt := range []struct {
		tok string
		ok  bool
	}{{a.CSRFToken(nil), true}, {"", false}, {b.CSRFToken(nil), false}, {a.CSRFToken(nil) + "x", false}} {
		r := httptest.NewRequest("POST", "/api/x", nil)
		r.Header.Set("X-CSRF-Token", tt.tok)
		if a.CheckCSRF(r) != tt.ok {
			t.Errorf("CheckCSRF(%q) = %v", tt.tok, !tt.ok)
		}
	}
	if _, ok := a.StepUp(nil); ok {
		t.Fatal("dev auth reports a step-up")
	}
}

func TestClientIP(t *testing.T) {
	trusted, _ := config.ParseCIDRs("10.0.0.0/8")
	tests := []struct {
		remote, xff, want string
	}{
		{"203.0.113.5:1234", "", "203.0.113.5"},
		{"203.0.113.5:1234", "1.2.3.4", "203.0.113.5"}, // untrusted peer: header ignored
		{"10.0.0.2:1234", "1.2.3.4", "1.2.3.4"},
		{"10.0.0.2:1234", "6.6.6.6, 1.2.3.4, 10.0.0.9", "1.2.3.4"}, // right-most untrusted
		{"10.0.0.2:1234", "", "10.0.0.2"},
		{"10.0.0.2:1234", "garbage, 10.0.0.9", "10.0.0.9"},
		{"[::ffff:10.0.0.2]:1", "1.2.3.4", "1.2.3.4"},
		{"not-an-address", "1.2.3.4", ""}, // one parser (auth.ClientIP): no address, no answer
		{"203.0.113.5", "", "203.0.113.5"},
	}
	for _, tt := range tests {
		r := httptest.NewRequest("GET", "/", nil)
		r.RemoteAddr = tt.remote
		if tt.xff != "" {
			r.Header.Set("X-Forwarded-For", tt.xff)
		}
		if got := ClientIP(r, trusted); got != tt.want {
			t.Errorf("%s / %q: got %s, want %s", tt.remote, tt.xff, got, tt.want)
		}
		// Never drifts from the auth implementation.
		if a := auth.ClientIP(r, trusted); a.IsValid() && a.String() != tt.want {
			t.Errorf("%s / %q: auth says %s, want %s", tt.remote, tt.xff, a, tt.want)
		}
	}
}
