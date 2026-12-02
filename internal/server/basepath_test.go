package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/ws"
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
		"index.html":      {Data: []byte("<!doctype html><html><head><title>k9w</title></head></html>")},
		"assets/app-1.js": {Data: []byte("console.log(1)")},
	}
	s, err := New(Options{Config: cfg, Kube: f, Auth: auth, Hub: hub, Static: fsys, Built: true, Version: "v0.1.0"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestBasePathRouting(t *testing.T) {
	s := newBaseServer(t, "http://127.0.0.1:8080/a/k9w")
	host := "127.0.0.1:8080"
	const outsideText = "k9w is served under /a/k9w/"
	tests := []struct {
		name, method, path, host string
		status                   int
		body                     string // substring
		location                 string
	}{
		{"redirect base", "GET", "/a/k9w", host, 308, "", "/a/k9w/"},
		{"redirect keeps query", "GET", "/a/k9w?x=1", host, 308, "", "/a/k9w/?x=1"},
		{"redirect head", "HEAD", "/a/k9w", host, 308, "", "/a/k9w/"},
		{"post base", "POST", "/a/k9w", host, 404, outsideText, ""},
		{"index", "GET", "/a/k9w/", host, 200, `<head><base href="/a/k9w/" /><title>`, ""},
		{"index head", "HEAD", "/a/k9w/", host, 200, "", ""},
		{"index.html", "GET", "/a/k9w/index.html", host, 200, `<base href="/a/k9w/" />`, ""},
		{"deep link", "GET", "/a/k9w/ns/default/pods/web-0/logs", host, 200, `<base href="/a/k9w/" />`, ""},
		{"asset", "GET", "/a/k9w/assets/app-1.js", host, 200, "console.log", ""},
		{"missing asset", "GET", "/a/k9w/assets/x.js", host, 404, "not found", ""},
		{"me", "GET", "/a/k9w/api/me", host, 200, `"basePath":"/a/k9w"`, ""},
		{"me head", "HEAD", "/a/k9w/api/me", host, 200, "", ""},
		{"encoded name inside", "GET", "/a/k9w/api/object/_/v1/pods/default/a%2Fb", host, 400, "bad_request", ""},
		{"unknown api", "GET", "/a/k9w/api/nope", host, 404, "not_found", ""},
		{"csrf still applies", "POST", "/a/k9w/api/me", host, 403, "csrf_failed", ""},
		{"host check inside", "GET", "/a/k9w/api/me", "evil.example.com", 421, "invalid_host", ""},
		{"host check static", "GET", "/a/k9w/", "evil.example.com", 421, "invalid_host", ""},
		{"ws inside", "GET", "/a/k9w/ws", host, 403, "forbidden_origin", ""},
		{"healthz root", "GET", "/healthz", "10.0.0.7:8080", 200, "ok", ""},
		{"readyz root", "GET", "/readyz", "10.0.0.7:8080", 200, "ok", ""},
		{"healthz base", "GET", "/a/k9w/healthz", host, 200, "ok", ""},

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
		{"sibling", "GET", "/m/k9w/api/me", host, 404, outsideText, ""},
		{"no segment boundary", "GET", "/a/k9wX/api/me", host, 404, outsideText, ""},
		{"no segment boundary 2", "GET", "/a/k9w-x/api/me", host, 404, outsideText, ""},
		{"no segment boundary 3", "GET", "/a/k9w.api/me", host, 404, outsideText, ""},
		{"case", "GET", "/A/K9W/api/me", host, 404, outsideText, ""},

		// Path confusion.
		{"dotdot after base", "GET", "/a/k9w/../api/me", host, 404, outsideText, ""},
		{"dotdot back in", "GET", "/x/../a/k9w/api/me", host, 404, outsideText, ""},
		{"dot after base", "GET", "/a/k9w/./api/me", host, 404, outsideText, ""},
		{"dotdot deep", "GET", "/a/k9w/api/../../api/me", host, 404, outsideText, ""},
		{"trailing dotdot", "GET", "/a/k9w/api/me/..", host, 404, outsideText, ""},
		{"double slash after base", "GET", "/a/k9w//api/me", host, 404, outsideText, ""},
		{"double slash inside", "GET", "/a/k9w/api//me", host, 404, outsideText, ""},
		{"double slash lead", "GET", "//a/k9w/api/me", host, 404, outsideText, ""},
		{"double slash in base", "GET", "/a//k9w/api/me", host, 404, outsideText, ""},
		{"encoded slash after base", "GET", "/a/k9w%2Fapi/me", host, 404, outsideText, ""},
		{"encoded slash lower", "GET", "/a/k9w%2fapi/me", host, 404, outsideText, ""},
		{"encoded slash dotdot", "GET", "/a/k9w%2F..%2Fapi/me", host, 404, outsideText, ""},
		{"encoded slash dotdot 2", "GET", "/a/k9w%2F../api/me", host, 404, outsideText, ""},
		{"encoded slash in base", "GET", "/a%2Fk9w/api/me", host, 404, outsideText, ""},
		{"encoded letter in base", "GET", "/a/w9%73/api/me", host, 404, outsideText, ""},
		{"encoded letter base only", "GET", "/a/w9%73", host, 404, outsideText, ""},
		{"encoded dotdot", "GET", "/a/k9w/%2e%2e/api/me", host, 404, outsideText, ""},
		{"encoded dotdot upper", "GET", "/a/k9w/%2E%2E/api/me", host, 404, outsideText, ""},
		{"encoded dot", "GET", "/a/k9w/%2e/api/me", host, 404, outsideText, ""},
		{"backslash", "GET", `/a/k9w\..\api\me`, host, 404, outsideText, ""},
		{"encoded backslash", "GET", "/a/k9w%5C..%5Capi/me", host, 404, outsideText, ""},
		{"dotdot head", "HEAD", "/a/k9w/../api/me", host, 404, "", ""},
		{"dotdot post", "POST", "/a/k9w/../api/me", host, 404, outsideText, ""},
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
			if csp := h.Get("Content-Security-Policy"); !strings.Contains(csp, "base-uri http://127.0.0.1:8080/a/k9w/;") {
				t.Errorf("CSP base-uri: %q", csp)
			}
		})
	}
}

// TestBasePathRedirectsInside: redirects made by the inner mux keep the prefix.
func TestBasePathRedirectsInside(t *testing.T) {
	cfg, err := config.Load([]string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080/a/k9w"}, func(string) string { return "" }, io.Discard)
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
	if w := do(s, "GET", "/a/k9w/api/auth", host); w.Code/100 != 3 || w.Header().Get("Location") != "/a/k9w/api/auth/" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
	if w := do(s, "POST", "/a/k9w/api/auth/login", host); w.Code != 204 {
		t.Fatalf("login %d %s", w.Code, w.Body)
	}
	if w := do(s, "POST", "/api/auth/login", host); w.Code != 404 {
		t.Fatalf("login outside base %d", w.Code)
	}
	if strings.Join(seen, ",") != "/api/auth,/api/auth/login" {
		t.Fatalf("inner paths %v", seen)
	}
	// The body limit applies under the base path.
	req := httptest.NewRequest("POST", "/a/k9w/api/auth/login", strings.NewReader(strings.Repeat("x", maxBodyBytes+1)))
	req.Host = host
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("body limit: %d", w.Code)
	}
}

func TestCanonical(t *testing.T) {
	for p, want := range map[string]bool{
		"/a/k9w/": true, "/a/k9w/api/me": true, "/a/k9w/ns/x/": true,
		"/a/k9w//": false, "/a//k9w": false, "/a/k9w/./x": false, "/a/k9w/../x": false, "/a/k9w/x/..": false, "/a/k9w/x/.": false,
		"/a/k9w/..x": true, "/a/k9w/x..": true,
	} {
		if canonical(p) != want {
			t.Errorf("canonical(%q) = %v", p, !want)
		}
	}
}

// TestBasePathLoopbackAlias: a loopback alias is redirected to the external URL with its base path.
func TestBasePathLoopbackAlias(t *testing.T) {
	s := newBaseServer(t, "http://127.0.0.1:8080/a/k9w")
	w := do(s, "GET", "/a/k9w/ns/default/pods?x=1", "localhost:8080")
	if w.Code != 302 || w.Header().Get("Location") != "http://127.0.0.1:8080/a/k9w/ns/default/pods?x=1" {
		t.Fatalf("%d %q", w.Code, w.Header().Get("Location"))
	}
}

// The upload of a backup bounds its body itself (64 MiB): the generic 1 MiB
// limit is not in its way. Every other route keeps it, the same path with
// another method too.
func TestBackupUploadBypassesTheBodyLimit(t *testing.T) {
	s := &Server{}
	var got int
	h := s.limitBody(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n, err := io.Copy(io.Discard, r.Body)
		if err != nil {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
			return
		}
		got = int(n)
	}))
	big := strings.Repeat("x", 2*maxBodyBytes)
	for _, c := range []struct {
		method, path string
		want         int
	}{
		{"POST", "/api/admin/backup/preview", 200},
		{"PUT", "/api/admin/backup/preview", 413},
		{"POST", "/api/admin/backup/preview/x", 413},
		{"POST", "/api/auth/login", 413},
	} {
		got = 0
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(c.method, c.path, strings.NewReader(big)))
		if rec.Code != c.want || (c.want == 200 && got != len(big)) {
			t.Errorf("%s %s: %d (read %d)", c.method, c.path, rec.Code, got)
		}
	}
}
