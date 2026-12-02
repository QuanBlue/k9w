package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"
)

// helmFront puts a hook in front of the fake Helm API server: hook runs on
// every request and reports whether it answered it itself.
func helmFront(t *testing.T, api *helmAPI, hook func(w http.ResponseWriter, r *http.Request) bool) string {
	t.Helper()
	u, _ := url.Parse(api.srv.URL)
	proxy := httputil.NewSingleHostReverseProxy(u)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hook(w, r) {
			return
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	return front.URL
}

// doCtx is writeEnv.do with a request context.
func (e *writeEnv) doCtx(ctx context.Context, method, target, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequestWithContext(ctx, method, target, strings.NewReader(body))
	r.Host = "127.0.0.1:8080"
	r.RemoteAddr = "192.0.2.7:5555"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("X-CSRF-Token", "tok")
	w := httptest.NewRecorder()
	e.s.Handler().ServeHTTP(w, r)
	return w
}

// A client that disconnects in the middle of a Helm rollback or uninstall
// does not stop it half-way: every write is made, and the audit line says
// success.
func TestHelmWritesOutliveTheClient(t *testing.T) {
	for _, tt := range []struct {
		name, method, path, body, at string
		writes                       []string
		audit                        string
	}{
		{name: "uninstall", method: "DELETE", path: "/api/helm/default/web", at: "DELETE /api/v1/namespaces/default/secrets/db",
			audit: "helm_uninstall success helm.k9w.io/v1/helm default web",
			writes: []string{
				"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2",
				"DELETE /api/v1/namespaces/default/configmaps/cfg",
				"DELETE /api/v1/namespaces/default/secrets/db",
				"DELETE /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v1",
				"DELETE /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2",
			}},
		{name: "rollback", method: "POST", path: "/api/helm/default/web/rollback", body: `{"revision":1}`, at: "PATCH /api/v1/namespaces/default/secrets/db",
			audit: "helm_rollback success helm.k9w.io/v1/helm default web",
			writes: []string{
				"POST /api/v1/namespaces/default/secrets",
				"PATCH /api/v1/namespaces/default/secrets/db",
				"PATCH /api/v1/namespaces/default/configmaps/cfg",
				"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2",
				"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v3",
			}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			api := newHelmAPI(t)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			front := helmFront(t, api, func(_ http.ResponseWriter, r *http.Request) bool {
				if r.Method+" "+r.URL.Path == tt.at {
					cancel() // the browser goes away while this write is on its way
					time.Sleep(50 * time.Millisecond)
				}
				return false
			})
			e := newEnvFor(t, front, false, &writeAuth{stepUp: true}, "--read-only=false")
			e.doCtx(ctx, tt.method, tt.path, tt.body)
			got := api.writes()
			for _, w := range tt.writes {
				if !slices.Contains(got, w) {
					t.Fatalf("write %q not made: %q", w, got)
				}
			}
			if lines := auditLines(e); !slices.Equal(lines, []string{tt.audit}) {
				t.Fatalf("audit %q, want %q", lines, tt.audit)
			}
		})
	}
}

// A deletion of an uninstall that gets no clear answer (a gateway status)
// makes the outcome unknown, not a failure.
func TestHelmUninstallKeepsOutcomeUnknown(t *testing.T) {
	api := newHelmAPI(t)
	front := helmFront(t, api, func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/secrets/db") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusGatewayTimeout)
			_, _ = w.Write([]byte(`{"kind":"Status","code":504,"reason":"Timeout","message":"timeout"}`))
			return true
		}
		return false
	})
	e := newEnvFor(t, front, false, &writeAuth{stepUp: true}, "--read-only=false")
	w := e.do("DELETE", "/api/helm/default/web", "", true)
	if w.Code != http.StatusGatewayTimeout || errorCode(t, w) != "outcome_unknown" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if lines := auditLines(e); !slices.Equal(lines, []string{"helm_uninstall unknown helm.k9w.io/v1/helm default web"}) {
		t.Fatalf("audit %q", lines)
	}
}
