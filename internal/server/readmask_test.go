package server

import (
	"strings"
	"testing"
)

// Every read route that can name a Secret answers without its values, without
// the last-applied annotation (which holds them in clear) and without
// managedFields.
func TestSecretReadRoutesLeakNothing(t *testing.T) {
	api := fakeAPI(t)
	s := newTestServer(t, nil, api.URL)
	for _, path := range []string{
		"/api/object/_/v1/secrets/default/db",
		"/api/object/_/v1/secrets/default/db?format=yaml",
		"/api/object/_/v1/secrets/default/db?format=json",
		"/api/describe/_/v1/secrets/default/db",
	} {
		w := do(s, "GET", path, "127.0.0.1:8080")
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
		body := w.Body.String()
		for _, bad := range []string{"aHVudGVyMg", "hunter2", "last-applied", "managedFields"} {
			if strings.Contains(body, bad) {
				t.Errorf("%s leaks %q: %s", path, bad, body)
			}
		}
	}
}
