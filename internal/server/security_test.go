package server

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

// The API server's path verbs and resources discovery lacks never become an
// upstream request: "watch" would turn an object read into a Secret stream
// that nothing masks.
func TestPathVerbsAndUnknownResourcesRefused(t *testing.T) {
	e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
	for _, tt := range []struct {
		method, target, body string
		status               int
	}{
		{"GET", "/api/object/_/v1/watch/_/secrets", "", 400},
		{"GET", "/api/object/_/v1/watch/_/secrets?format=yaml", "", 400},
		{"GET", "/api/describe/_/v1/watch/_/secrets", "", 400},
		{"GET", "/api/object/_/v1/proxy/default/db", "", 400},
		{"DELETE", "/api/object/_/v1/watch/_/secrets", "", 400},
		{"POST", "/api/scale/_/v1/watch/_/secrets", `{"replicas":1}`, 400},
		{"POST", "/api/restart/_/v1/watch/_/secrets", "", 400},
		{"GET", "/api/object/_/v1/endpoints/default/x", "", 404},
		{"GET", "/api/describe/_/v1/endpoints/default/x", "", 404},
		{"DELETE", "/api/object/_/v1/endpoints/default/x", "", 404},
	} {
		if w := e.do(tt.method, tt.target, tt.body, true); w.Code != tt.status {
			t.Errorf("%s %s: %d %s", tt.method, tt.target, w.Code, w.Body)
		}
	}
	if calls := e.api.calls(); len(calls) != 0 {
		t.Fatalf("reached the API server: %v", calls)
	}
}

func TestReadyzIgnoresAbandonedRequest(t *testing.T) {
	s := newTestServer(t, nil, fakeAPI(t).URL)
	s.readyFunc = func(ctx context.Context) error { return ctx.Err() }
	gone, cancel := context.WithCancel(context.Background())
	cancel()
	r := httptest.NewRequest("GET", "/readyz", nil).WithContext(gone)
	s.Handler().ServeHTTP(httptest.NewRecorder(), r)
	if w := do(s, "GET", "/readyz", "anything"); w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

var writeRequests = []struct{ method, target, body string }{
	{"DELETE", "/api/object/_/v1/pods/default/web-0", ""},
	{"PUT", "/api/object/_/v1/configmaps/default/cm", applyBody(cmYAML)},
	{"POST", "/api/scale/apps/v1/deployments/default/web", `{"replicas":3}`},
	{"POST", "/api/restart/apps/v1/deployments/default/web", ""},
}

// onWrite puts f in front of the fake API server's mutating requests.
func onWrite(e *writeEnv, f func(w http.ResponseWriter, r *http.Request, next http.Handler)) {
	next := e.api.srv.Config.Handler
	e.api.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			next.ServeHTTP(w, r)
			return
		}
		f(w, r, next)
	})
}

func (e *writeEnv) request(ctx context.Context, method, target, body string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body)).WithContext(ctx)
	r.Host = "127.0.0.1:8080"
	r.Header.Set("X-CSRF-Token", "tok")
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	w := httptest.NewRecorder()
	e.s.Handler().ServeHTTP(w, r)
	return w
}

func TestWriteOutlivesClientDisconnect(t *testing.T) {
	for _, tt := range writeRequests {
		e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
		ctx, cancel := context.WithCancel(context.Background())
		onWrite(e, func(w http.ResponseWriter, r *http.Request, next http.Handler) {
			cancel() // the client leaves while the answer is pending
			select {
			case <-r.Context().Done():
			case <-time.After(100 * time.Millisecond):
				next.ServeHTTP(w, r)
			}
		})
		e.request(ctx, tt.method, tt.target, tt.body)
		if ev := e.rec.Events(); len(ev) != 1 || ev[0].Outcome != audit.Success {
			t.Errorf("%s %s: audit %+v", tt.method, tt.target, ev)
		}
	}
}

func TestWriteUnknownOutcome(t *testing.T) {
	for name, fail := range map[string]http.HandlerFunc{
		"connection lost": func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) },
		"gateway timeout": func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusGatewayTimeout) },
	} {
		for _, tt := range writeRequests {
			e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
			onWrite(e, func(w http.ResponseWriter, r *http.Request, _ http.Handler) { fail(w, r) })
			w := e.request(context.Background(), tt.method, tt.target, tt.body)
			ev := e.rec.Events()
			if w.Code != http.StatusGatewayTimeout || errorCode(t, w) != "outcome_unknown" || len(ev) != 1 || ev[0].Outcome != audit.Unknown {
				t.Errorf("%s: %s %s: %d %s audit %+v", name, tt.method, tt.target, w.Code, w.Body, ev)
			}
		}
	}
}

func TestShutdownClosesWebSocketHandler(t *testing.T) {
	s := newTestServer(t, nil, fakeAPI(t).URL)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.Shutdown(ctx, s.HTTPServer(ctx)); err != nil {
		t.Fatal(err)
	}
	w := do(s, "GET", "/ws", "127.0.0.1:8080", "Origin", "http://127.0.0.1:8080")
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
