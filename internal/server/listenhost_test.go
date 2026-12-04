package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuanBlue/k9w/internal/config"
)

// r2web-1 of assessment 1: a page opened at the --listen address got a sign-in
// form whose every answer was 403 cross-origin; it is sent to the external URL.
func TestListenAddressPageGoesToTheExternalURL(t *testing.T) {
	cfg, err := config.Load([]string{"--kubeconfig=/kc", "--users-file=/u", "--listen", "127.0.0.1:9311", "--external-url", "http://localhost:9311"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	s := &Server{cfg: cfg, hosts: allowedHosts(cfg), pfHosts: map[string]bool{}}
	h := s.checkHost(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(299) }))
	do := func(method, path, host string) *httptest.ResponseRecorder {
		r := httptest.NewRequest(method, path, nil)
		r.Host = host
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	if w := do("GET", "/login?next=/x", "127.0.0.1:9311"); w.Code != http.StatusFound || w.Header().Get("Location") != "http://localhost:9311/login?next=/x" {
		t.Fatalf("page: %d %q", w.Code, w.Header().Get("Location"))
	}
	for _, c := range []struct{ method, path string }{{"GET", "/api/me"}, {"POST", "/api/auth/login"}, {"GET", "/healthz"}, {"GET", "/ws"}} {
		if w := do(c.method, c.path, "127.0.0.1:9311"); w.Code != 299 {
			t.Errorf("%s %s at the listen address: %d", c.method, c.path, w.Code)
		}
	}
	if w := do("GET", "/", "localhost:9311"); w.Code != 299 {
		t.Fatalf("the external host: %d", w.Code)
	}
}
