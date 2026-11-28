package server

import (
	"net/http"
	"testing"
)

func TestAPIRefusesCrossOriginRequests(t *testing.T) {
	const host, origin = "127.0.0.1:8080", "http://127.0.0.1:8080"
	for _, base := range []string{"", "/a/w9s"} {
		s := newBaseServer(t, origin+base)
		for _, c := range []struct {
			name, method, path string
			hdr                []string
			status             int
		}{
			{"no headers (curl)", "GET", "/api/me", nil, 200},
			{"same-origin GET", "GET", "/api/me", []string{"Sec-Fetch-Site", "same-origin"}, 200},
			{"typed URL", "GET", "/api/me", []string{"Sec-Fetch-Site", "none"}, 200},
			{"own origin", "GET", "/api/me", []string{"Origin", origin, "Sec-Fetch-Site", "same-origin"}, 200},
			{"other localhost origin", "GET", "/api/me", []string{"Origin", "http://localhost:3000"}, 403},
			{"null origin", "GET", "/api/me", []string{"Origin", "null"}, 403},
			{"empty origin", "GET", "/api/me", []string{"Origin", ""}, 403},
			{"same site", "GET", "/api/me", []string{"Sec-Fetch-Site", "same-site"}, 403},
			{"cross site", "GET", "/api/object/_/v1/secrets/default/x?reveal=true", []string{"Sec-Fetch-Site", "cross-site"}, 403},
			{"preflight", "OPTIONS", "/api/me", []string{"Origin", "http://localhost:3000"}, 403},
			{"api root", "GET", "/api", []string{"Origin", "http://localhost:3000"}, 403},
		} {
			w := do(s, c.method, base+c.path, host, c.hdr...)
			if w.Code != c.status {
				t.Errorf("%q %s: %d %s, want %d", base, c.name, w.Code, w.Body, c.status)
				continue
			}
			if c.status == http.StatusForbidden && errorCode(t, w) != "invalid_origin" {
				t.Errorf("%q %s: %s", base, c.name, w.Body)
			}
		}
		// Only the API: probes and the app itself stay reachable.
		for _, p := range []string{"/healthz", base + "/"} {
			if w := do(s, "GET", p, host, "Sec-Fetch-Site", "cross-site"); w.Code != http.StatusOK {
				t.Errorf("%q %s: %d %s", base, p, w.Code, w.Body)
			}
		}
	}
}
