package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/auth"
)

func securityEnv(t *testing.T) (*writeEnv, *[]string) {
	t.Helper()
	seen := &[]string{}
	api := newWriteAPI(t)
	e := newEnvWith(t, api.srv.URL, false, &writeAuth{stepUp: true}, func(o *Options) {
		o.Security = func(kind, user, ip string) { *seen = append(*seen, kind+" "+user+" "+ip) }
	}, "--read-only=false")
	e.api = api
	return e, seen
}

// The cluster's 403 is counted; a 404, a refused YAML and a success are not.
func TestSecurityEventsOfWrites(t *testing.T) {
	const ip = " alice 192.0.2.7"
	e, seen := securityEnv(t)
	for _, c := range []struct {
		method, path, body string
		csrf               bool
		want               []string
	}{
		{"DELETE", "/api/object/_/v1/pods/default/forbidden", "", true, []string{"forbidden" + ip}},
		{"DELETE", "/api/object/_/v1/pods/default/gone", "", true, nil},
		{"DELETE", "/api/object/_/v1/pods/default/web-0", "", true, nil},
		{"DELETE", "/api/object/_/v1/pods/default/web-0", "", false, []string{"csrf" + ip}},
		{"DELETE", "/api/object/_/v1/pods/default/web-0", `{"force":`, true, []string{"bad_body" + ip}},
		{"DELETE", "/api/object/_/v1/pods/default/web-0", `{"unknown":1}`, true, nil},
	} {
		*seen = nil
		w := e.do(c.method, c.path, c.body, c.csrf)
		if !slices.Equal(*seen, c.want) {
			t.Errorf("%s %s %q: %d %s: %v, want %v", c.method, c.path, c.body, w.Code, w.Body, *seen, c.want)
		}
	}
}

func TestScaleToZeroIsNoted(t *testing.T) {
	e, _ := securityEnv(t)
	for _, body := range []string{`{"replicas":0}`, `{"replicas":2}`} {
		if w := e.do("POST", "/api/scale/apps/v1/deployments/default/web", body, true); w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	}
	ev := ended(e.rec)
	if len(ev) != 2 || ev[0].Detail != "replicas=0 cluster=default" || ev[1].Detail != "cluster=default" {
		t.Fatalf("%+v", ev)
	}
}

// A refused read the page makes on its own is not the user trying something,
// and the code is read from an answer longer than what is kept.
func TestSecurityForbiddenReads(t *testing.T) {
	var n int
	s := &Server{auth: &writeAuth{}, cfg: newTestServer(t, nil, "http://127.0.0.1:1").cfg,
		security: func(string, string, string) { n++ }}
	h := s.watchRefusals(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.ReadAll(r.Body)
		if r.URL.Query().Has("off") {
			writeError(w, http.StatusForbidden, "feature_disabled", "off")
			return
		}
		writeError(w, http.StatusForbidden, "forbidden", strings.Repeat("x", 4*maxErrorBody))
		w.(http.Flusher).Flush()
	}))
	get := func(target string, background bool) {
		r := httptest.NewRequest(http.MethodGet, target, nil)
		if background {
			r.Header.Set(auth.BackgroundHeader, "1")
		}
		h.ServeHTTP(httptest.NewRecorder(), r)
	}
	get("/api/overview", false)
	get("/api/overview", true)   // background
	get("/api/x?off=1", false)   // counted from its audit line
	get("/assets/app.js", false) // not the API
	if n != 1 {
		t.Fatalf("%d events", n)
	}
}

// A viewer browsing past their rights is not overreach: the cluster's 403 on a
// read is not counted, while the same refusal of a write is. A read k9w's own
// gates refuse still is (TestSecurityForbiddenReads).
func TestSecurityClusterRefusedReadsAreNotCounted(t *testing.T) {
	e, seen := securityEnv(t)
	for _, path := range []string{
		"/api/object/_/v1/configmaps/default/forbidden",
		"/api/describe/_/v1/configmaps/default/forbidden",
	} {
		if w := e.do("GET", path, "", false); w.Code != http.StatusForbidden || len(*seen) != 0 {
			t.Errorf("GET %s: %d %s: %v, want a 403 and no event", path, w.Code, w.Body, *seen)
		}
	}
	if w := e.do("DELETE", "/api/object/_/v1/configmaps/default/forbidden", "", true); w.Code != http.StatusForbidden ||
		!slices.Equal(*seen, []string{"forbidden alice 192.0.2.7"}) {
		t.Errorf("DELETE: %d %s: %v", w.Code, w.Body, *seen)
	}
}

func TestSecurityClusterRouting(t *testing.T) {
	var got []string
	api := newWriteAPI(t)
	e := newEnvWith(t, api.srv.URL, false, &writeAuth{stepUp: true}, func(o *Options) {
		o.SecurityCluster = func(kind, user, ip, cluster string) {
			got = append(got, kind+" "+user+" "+ip+" "+cluster)
		}
	}, "--read-only=false")
	// Query param cluster=
	r1 := httptest.NewRequest(http.MethodDelete, "/api/object/_/v1/pods/default/forbidden?cluster=prod", nil)
	if c := requestCluster(r1); c != "prod" {
		t.Fatalf("query cluster: %q", c)
	}
	// Header X-K9w-Cluster
	r2 := httptest.NewRequest(http.MethodGet, "/api/overview", nil)
	r2.Header.Set("X-K9w-Cluster", "lab")
	if c := requestCluster(r2); c != "lab" {
		t.Fatalf("header cluster: %q", c)
	}
	// Path /api/admin/clusters/{id}/...
	r3 := httptest.NewRequest(http.MethodPut, "/api/admin/clusters/eu-1/alerts/enabled", nil)
	if c := requestCluster(r3); c != "eu-1" {
		t.Fatalf("path cluster: %q", c)
	}
	if c := requestCluster(nil); c != "" {
		t.Fatalf("nil req: %q", c)
	}
	// noteSecurity & noteSecurityCluster forward properly.
	e.s.noteSecurity("forbidden", "alice", "192.0.2.7")
	e.s.noteSecurityCluster("forbidden", "alice", "192.0.2.7", "prod", wanted{})
	if !slices.Equal(got, []string{"forbidden alice 192.0.2.7 ", "forbidden alice 192.0.2.7 prod"}) {
		t.Fatalf("got: %v", got)
	}
}
