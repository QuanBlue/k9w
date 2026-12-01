package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
)

func TestPauseForRestore(t *testing.T) {
	var paused atomic.Bool
	h := pauseForRestore(paused.Load, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTeapot) }))
	do := func(method, path string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		return rec
	}
	if rec := do("GET", "/api/me"); rec.Code != http.StatusTeapot {
		t.Fatalf("not paused: %d", rec.Code)
	}
	paused.Store(true)
	for _, c := range []struct {
		method, path string
		want         int
	}{{"GET", "/api/me", 503}, {"POST", "/api/auth/login", 503}, {"GET", "/readyz", 503}, {"GET", "/", 503}, {"GET", "/healthz", http.StatusTeapot}} {
		rec := do(c.method, c.path)
		if rec.Code != c.want {
			t.Errorf("%s %s: %d, want %d", c.method, c.path, rec.Code, c.want)
		}
		if c.want == 503 && (!strings.Contains(rec.Body.String(), "restore_in_progress") || rec.Header().Get("Retry-After") == "") {
			t.Errorf("%s: body %q", c.path, rec.Body)
		}
	}
	passed := false
	pauseForRestore(nil, http.HandlerFunc(func(http.ResponseWriter, *http.Request) { passed = true })).ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/", nil))
	if !passed {
		t.Fatal("nil pauses")
	}
}
