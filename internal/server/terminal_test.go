package server

import (
	"net/http/httptest"
	"strings"
	"testing"
)

// A terminal upload bounds its body itself (up to 100 MiB), not with the
// generic 1 MiB limit; nothing else does.
func TestTerminalUploadOwnsBodyLimit(t *testing.T) {
	for _, tt := range []struct {
		method, path string
		want         bool
	}{
		{"POST", "/api/terminal/abc/upload", true},
		{"GET", "/api/terminal/abc/upload", false},
		{"POST", "/api/terminal/abc/download", false},
		{"POST", "/api/terminal//upload", false},
		{"POST", "/api/terminal/abc/upload/x", false},
		{"POST", "/api/scale/abc/upload", false},
	} {
		if got := isTerminalUpload(httptest.NewRequest(tt.method, tt.path, nil)); got != tt.want {
			t.Errorf("%s %s: %v", tt.method, tt.path, got)
		}
	}
}

func TestTerminalUploadPassesBodyLimit(t *testing.T) {
	s := newTestServer(t, nil, "http://127.0.0.1:1")
	r := httptest.NewRequest("POST", "/api/terminal/nope/upload?dir=/tmp&name=a", strings.NewReader(strings.Repeat("x", 2<<20)))
	r.Host = "127.0.0.1:8080"
	r.Header.Set("X-CSRF-Token", s.auth.CSRFToken(r))
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, r)
	// Past the generic limit (no body_too_large): the session is unknown.
	if w.Code != 404 || !strings.Contains(w.Body.String(), "unknown_session") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
