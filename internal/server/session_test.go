package server

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

type probeAuth struct {
	Authenticator
	err error
}

func (a probeAuth) Identify(*http.Request) (kube.Identity, error) {
	return kube.DevIdentity(), a.err
}

// The probe of the page load answers 200 for "not signed in", so the browser logs nothing.
func TestSessionProbe(t *testing.T) {
	for _, tt := range []struct {
		err    error
		status int
		body   string
	}{
		{nil, 200, `{"authenticated":true}`},
		{errors.New("no cookie"), 200, `{"authenticated":false,"code":"unauthenticated"}`},
		{&AuthError{Status: 401, Code: "totp_required"}, 200, `{"authenticated":false,"code":"totp_required"}`},
		{&AuthError{Status: 403, Code: "forbidden"}, 403, `"forbidden"`},
	} {
		s := &Server{auth: probeAuth{err: tt.err}}
		w := httptest.NewRecorder()
		s.sessionAPI().ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/session", nil))
		if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.body) || w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%v: %d %s", tt.err, w.Code, w.Body)
		}
	}
}
