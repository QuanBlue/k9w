package app

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeProm is a Prometheus that answers every instant query with one series and
// remembers the Authorization header it saw.
type fakeProm struct {
	srv  *httptest.Server
	mu   sync.Mutex
	auth []string
}

func newFakeProm(t *testing.T) *fakeProm {
	t.Helper()
	p := &fakeProm{}
	p.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p.mu.Lock()
		p.auth = append(p.auth, r.Header.Get("Authorization"))
		p.mu.Unlock()
		if !strings.HasPrefix(r.URL.Path, "/api/v1/query") {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"job":"x"},"value":[1,"1"]}]}}`))
	}))
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakeProm) seen() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]string(nil), p.auth...)
}

const metricsToken = "tok-3f9a-secret-bearer-value"

// The source of a cluster: set by a super-admin with a step-up, sealed, never
// answered, audited without the secret or the URL, tested, cleared.
func TestMetricsSourceSealedAndAudited(t *testing.T) {
	e := newEnv(t)
	prom := newFakeProm(t)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root, bob := e.client(), e.client()
	root.enroll("root")
	bob.enroll("bob")
	var bodies []string
	keep := func(r resp) resp { bodies = append(bodies, string(r.body)); return r }
	path := clustersPath + "/default/metrics"
	body := `{"kind":"prometheus","url":"` + prom.srv.URL + `","authType":"bearer","secret":"` + metricsToken + `"}`

	expect(t, keep(bob.do("GET", path, "")), 403, "admin_required")
	expect(t, keep(bob.do("PUT", path, body)), 403, "admin_required")

	v := keep(root.do("GET", path, "")).json()
	if v["source"] != "none" || v["writable"] != true {
		t.Fatalf("start %v", v)
	}
	// A change needs a recent step-up.
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, keep(root.do("PUT", path, body)), 401, "stepup_required")
	expect(t, keep(root.do("DELETE", path, "")), 401, "stepup_required")
	root.stepUp()

	expect(t, keep(root.do("PUT", clustersPath+"/nope/metrics", body)), 404, "unknown_cluster")
	expect(t, keep(root.do("PUT", path, `{"kind":"influx","url":"`+prom.srv.URL+`"}`)), 400, "invalid_metrics_source")
	expect(t, keep(root.do("PUT", path, `{"kind":"prometheus","url":"`+prom.srv.URL+`","authType":"bearer"}`)), 400, "invalid_metrics_source")
	expect(t, keep(root.do("PUT", path, `{"kind":"prometheus","url":"`+prom.srv.URL+`","unknown":1}`)), 400, "bad_request")

	v = keep(root.do("PUT", path, body)).json()
	ov, _ := v["override"].(map[string]any)
	if v["source"] != "override" || ov["secret"] != "set" || ov["kind"] != "prometheus" || ov["insecureSkipTLSVerify"] != false {
		t.Fatalf("saved %v", v)
	}
	// Edit without a secret keeps the stored one.
	v = keep(root.do("PUT", path, `{"kind":"prometheus","url":"`+prom.srv.URL+`","authType":"bearer","timeout":"5s"}`)).json()
	if ov, _ = v["override"].(map[string]any); ov["secret"] != "set" {
		t.Fatalf("kept %v", v)
	}
	// The test reaches the server with the stored secret.
	res := keep(root.post(path+"/test", `{}`)).json()
	if res["ok"] != true || res["source"] != "override" {
		t.Fatalf("test %v", res)
	}
	if got := prom.seen(); len(got) == 0 || got[len(got)-1] != "Bearer "+metricsToken {
		t.Fatalf("the server saw %q", got)
	}
	expect(t, keep(root.post(path+"/test", `{"config":{"kind":"prometheus","url":"`+prom.srv.URL+`","authType":"bearer"},"secret":"`+metricsToken+`"}`)), 200, "")

	if r := keep(root.do("DELETE", path, "")); r.status != 204 {
		t.Fatalf("clear %d %s", r.status, r.body)
	}
	if v = keep(root.do("GET", path, "")).json(); v["source"] != "none" {
		t.Fatalf("cleared %v", v)
	}
	expect(t, keep(root.post(path+"/test", `{}`)), 409, "no_metrics_source")

	// Defaults of the report.
	sp := "/api/admin/rightsizing/settings"
	expect(t, keep(bob.do("PUT", sp, `{"headroomPercent":30}`)), 403, "admin_required")
	expect(t, keep(root.do("PUT", sp, `{"headroomPercent":900}`)), 400, "invalid_metrics_source")
	v = keep(root.do("PUT", sp, `{"headroomPercent":30,"horizonDays":60}`)).json()
	if eff, _ := v["effective"].(map[string]any); eff["headroomPercent"] != float64(30) || eff["horizonDays"] != float64(60) || eff["pvcStepGiB"] != float64(5) {
		t.Fatalf("settings %v", v)
	}

	for _, b := range bodies {
		if strings.Contains(b, metricsToken) {
			t.Fatalf("a secret in an answer: %s", b)
		}
	}
	logged := e.audit.String()
	for _, want := range []string{"metrics_source", "kind=prometheus auth=bearer secret=set", "secret=kept", "cleared", "metrics_source_test", "sizing_settings", "headroom=30 horizon=60"} {
		if !strings.Contains(logged, want) {
			t.Errorf("audit lacks %q:\n%s", want, logged)
		}
	}
	if strings.Contains(logged, metricsToken) || strings.Contains(logged, prom.srv.URL) {
		t.Errorf("audit carries a secret or the URL:\n%s", logged)
	}
}

// The k9w cluster admin of a cluster sets the source of that cluster only.
func TestMetricsSourceClusterAdminScope(t *testing.T) {
	e, root, pat := scopedEnv(t)
	prom := newFakeProm(t)
	body := `{"kind":"victoriametrics-single","url":"` + prom.srv.URL + `"}`
	expect(t, pat.do("PUT", clustersPath+"/prod/metrics", body), 200, "")
	expect(t, pat.do("GET", clustersPath+"/prod/metrics", ""), 200, "")
	expect(t, pat.post(clustersPath+"/prod/metrics/test", `{}`), 200, "")
	expect(t, pat.do("PUT", clustersPath+"/default/metrics", body), 403, "cluster_admin_required")
	expect(t, pat.do("GET", clustersPath+"/default/metrics", ""), 403, "cluster_admin_required")
	expect(t, pat.post(clustersPath+"/default/metrics/test", `{}`), 403, "cluster_admin_required")
	expect(t, pat.do("DELETE", clustersPath+"/default/metrics", ""), 403, "cluster_admin_required")
	expect(t, pat.do("PUT", "/api/admin/rightsizing/settings", `{"headroomPercent":10}`), 403, "admin_required")
	if !deniedLine(e, "metrics_source") {
		t.Errorf("the refusal is not audited:\n%s", e.audit.String())
	}
	// The super-admin sees it too, and clears it.
	if v := root.do("GET", clustersPath+"/prod/metrics", "").json(); v["source"] != "override" {
		t.Fatalf("root sees %v", v)
	}
	expect(t, root.do("DELETE", clustersPath+"/prod/metrics", ""), 204, "")
}
