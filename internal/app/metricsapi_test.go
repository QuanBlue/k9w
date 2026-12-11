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

	// Basic auth password and its base64 encoding must never appear in API answers or audit logs.
	const basicPass = "basic-pw-9c7e-never-leak"
	basicBody := `{"kind":"prometheus","url":"` + prom.srv.URL + `","authType":"basic","username":"prom","secret":"` + basicPass + `"}`
	vBasic := keep(root.do("PUT", path, basicBody)).json()
	if ov, _ = vBasic["override"].(map[string]any); ov["secret"] != "set" || ov["authType"] != "basic" {
		t.Fatalf("saved basic %v", vBasic)
	}
	expect(t, keep(root.post(path+"/test", `{}`)), 200, "")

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
		for _, leak := range []string{metricsToken, basicPass, "cHJvbTpiYXNpYy1wdy05YzdlLW5ldmVyLWxlYWs="} {
			if strings.Contains(b, leak) {
				t.Fatalf("a secret (%q) in an answer: %s", leak, b)
			}
		}
	}
	logged := e.audit.String()
	for _, want := range []string{"metrics_source", "kind=prometheus auth=bearer secret=set", "secret=kept", "cleared", "metrics_source_test", "sizing_settings", "headroom=30 horizon=60"} {
		if !strings.Contains(logged, want) {
			t.Errorf("audit lacks %q:\n%s", want, logged)
		}
	}
	for _, leak := range []string{metricsToken, basicPass, "cHJvbTpiYXNpYy1wdy05YzdlLW5ldmVyLWxlYWs=", prom.srv.URL} {
		if strings.Contains(logged, leak) {
			t.Errorf("audit carries a secret or the URL (%q):\n%s", leak, logged)
		}
	}
}

// The k9w cluster admin of a cluster sees whether it has a source and of which
// kind, never the address; setting, clearing and testing one are for super-admins.
func TestMetricsSourceClusterAdminScope(t *testing.T) {
	e, root, pat := scopedEnv(t)
	prom := newFakeProm(t)
	body := `{"kind":"victoriametrics-single","url":"` + prom.srv.URL + `"}`
	expect(t, pat.do("PUT", clustersPath+"/prod/metrics", body), 403, "admin_required")
	expect(t, pat.post(clustersPath+"/prod/metrics/test", `{}`), 403, "admin_required")
	expect(t, pat.do("DELETE", clustersPath+"/prod/metrics", ""), 403, "admin_required")
	expect(t, root.do("PUT", clustersPath+"/prod/metrics", body), 200, "")

	r := pat.do("GET", clustersPath+"/prod/metrics", "")
	expect(t, r, 200, "")
	if v := r.json(); v["source"] != "override" {
		t.Fatalf("cluster admin sees %v", v)
	}
	if strings.Contains(string(r.body), prom.srv.URL) || strings.Contains(string(r.body), `"url":"http`) {
		t.Errorf("the address reaches a cluster admin: %s", r.body)
	}
	if !strings.Contains(string(r.body), "victoriametrics-single") {
		t.Errorf("the kind is hidden: %s", r.body)
	}
	// The super-admin still sees the address.
	if !strings.Contains(string(root.do("GET", clustersPath+"/prod/metrics", "").body), prom.srv.URL) {
		t.Errorf("the super-admin does not see the address")
	}
	// Another cluster is not theirs to look at.
	expect(t, pat.do("GET", clustersPath+"/default/metrics", ""), 403, "cluster_admin_required")
	expect(t, pat.do("PUT", "/api/admin/rightsizing/settings", `{"headroomPercent":10}`), 403, "admin_required")
	// A cluster admin must never set/test a *.svc proxy source, read rbac.yaml, or change cluster AI/rightsizing.
	expect(t, pat.do("PUT", clustersPath+"/prod/metrics", `{"url":"http://prometheus.monitoring.svc:9090"}`), 403, "admin_required")
	expect(t, pat.post(clustersPath+"/prod/metrics/test", `{"config":{"url":"http://prometheus.monitoring.svc:9090"}}`), 403, "admin_required")
	expect(t, pat.do("GET", clustersPath+"/prod/rbac.yaml", ""), 403, "admin_required")
	expect(t, pat.do("GET", clustersPath+"/prod/rightsizing", ""), 403, "admin_required")
	expect(t, pat.do("PUT", clustersPath+"/prod/rightsizing", `{"enabled":true}`), 403, "admin_required")
	expect(t, pat.do("GET", clustersPath+"/prod/ai", ""), 403, "admin_required")
	expect(t, pat.do("PUT", clustersPath+"/prod/ai", `{"mode":"all"}`), 403, "admin_required")
	// Super-admin also needs a fresh step-up to test a metrics source (including a *.svc proxy URL).
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, root.post(clustersPath+"/prod/metrics/test", `{"config":{"url":"http://prometheus.monitoring.svc:9090"}}`), 401, "stepup_required")
	root.stepUp()
	// Path traversal in *.svc URL is refused on save and on test.
	for _, bad := range []string{
		`{"url":"http://prometheus.monitoring.svc:9090/../../api/v1/secrets"}`,
		`{"url":"http://prometheus.monitoring.svc:9090/%2e%2e/secrets"}`,
		`{"url":"http://prometheus.monitoring.svc:9090/select\\..\\secrets"}`,
		`{"url":"http://prometheus.monitoring.svc:9090/select?x=1"}`,
		`{"url":"http://prometheus.monitoring.svc:9090/select#frag"}`,
	} {
		expect(t, root.do("PUT", clustersPath+"/prod/metrics", bad), 400, "invalid_metrics_source")
		expect(t, root.post(clustersPath+"/prod/metrics/test", `{"config":`+bad+`}`), 400, "invalid_metrics_source")
	}
	if e.audit.String() == "" {
		t.Errorf("nothing audited")
	}
	expect(t, root.do("DELETE", clustersPath+"/prod/metrics", ""), 204, "")
}

// The switch of right-sizing: a super-admin sets it over the deployment's default, it is
// audited, and changing the defaults of the report does not undo it.
func TestRightSizingSwitchAPI(t *testing.T) {
	e := newEnv(t)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root, bob := e.client(), e.client()
	root.enroll("root")
	bob.enroll("bob")
	root.stepUp()
	sp := "/api/admin/rightsizing/settings"
	if v := root.do("GET", sp, "").json(); v["enabled"] != false || v["enabledSource"] != "deployment" || v["deploymentEnabled"] != false {
		t.Fatalf("default %v", v)
	}
	expect(t, bob.do("PUT", "/api/admin/rightsizing/enabled", `{"enabled":true}`), 403, "admin_required")
	expect(t, root.do("PUT", "/api/admin/rightsizing/enabled", `{}`), 400, "bad_request")
	v := root.do("PUT", "/api/admin/rightsizing/enabled", `{"enabled":true}`).json()
	if v["enabled"] != true || v["enabledSource"] != "web" {
		t.Fatalf("on %v", v)
	}
	expect(t, root.do("PUT", sp, `{"headroomPercent":30}`), 200, "")
	if v = root.do("GET", sp, "").json(); v["enabled"] != true {
		t.Fatalf("the defaults undid the switch: %v", v)
	}
	expect(t, root.do("PUT", "/api/admin/rightsizing/enabled", `{"enabled":false}`), 200, "")
	logged := e.audit.String()
	for _, want := range []string{"rightsizing_switch", "enabled=on", "enabled=off"} {
		if !strings.Contains(logged, want) {
			t.Errorf("audit lacks %q:\n%s", want, logged)
		}
	}
}

func TestClusterRightSizingAIAndProxyRBAC(t *testing.T) {
	e := newEnv(t)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root, bob := e.client(), e.client()
	root.enroll("root")
	bob.enroll("bob")
	root.stepUp()

	// Create a remote cluster "prod".
	remote := newFakeKube(t)
	if r := root.post(clustersPath, addBody("prod", remote.srv.URL, "")); r.status != 201 {
		t.Fatalf("add cluster: %d %s", r.status, r.body)
	}

	// Per-cluster right-sizing toggle.
	rsPath := clustersPath + "/prod/rightsizing"
	expect(t, bob.do("GET", rsPath, ""), 403, "admin_required")
	if v := root.do("GET", rsPath, "").json(); v["enabled"] != false || v["enabledSource"] != "deployment" {
		t.Fatalf("default cluster rightsizing: %v", v)
	}
	expect(t, root.do("PUT", rsPath, `{}`), 400, "bad_request")
	v := root.do("PUT", rsPath, `{"enabled":true}`).json()
	if v["enabled"] != true || v["enabledSource"] != "web" {
		t.Fatalf("enabled prod rightsizing: %v", v)
	}
	v = root.do("PUT", rsPath, `{"enabled":false}`).json()
	// The deployment's own value is no override: prod follows the deployment again.
	if v["enabled"] != false || v["enabledSource"] != "deployment" {
		t.Fatalf("disabled prod rightsizing: %v", v)
	}

	// Per-cluster AI model governance.
	aiPath := clustersPath + "/prod/ai"
	expect(t, bob.do("GET", aiPath, ""), 403, "admin_required")
	if v := root.do("GET", aiPath, "").json(); v["mode"] != "all" {
		t.Fatalf("default cluster AI: %v", v)
	}
	expect(t, root.do("PUT", aiPath, `{"mode":"invalid"}`), 400, "invalid_metrics_source")
	expect(t, root.do("PUT", aiPath, `{"mode":"selected","models":[]}`), 400, "invalid_metrics_source")
	if v := root.do("PUT", aiPath, `{"mode":"off"}`).json(); v["mode"] != "off" {
		t.Fatalf("off mode: %v", v)
	}
	if v := root.do("PUT", aiPath, `{"mode":"selected","models":["openai/gpt-4o"]}`).json(); v["mode"] != "selected" {
		t.Fatalf("selected mode: %v", v)
	}

	// Remote *.svc metrics URL appends k9w-metrics-proxy Role/RoleBinding in rbac.yaml.
	if r := root.do("PUT", clustersPath+"/prod/metrics", `{"url":"http://prometheus.monitoring.svc:9090"}`); r.status != 200 {
		t.Fatalf("put svc metrics: %d %s", r.status, r.body)
	}
	rbac := root.do("GET", clustersPath+"/prod/rbac.yaml", "")
	if rbac.status != 200 {
		t.Fatalf("rbac: %d %s", rbac.status, rbac.body)
	}
	for _, want := range []string{"k9w-metrics-proxy", "services/proxy", `"prometheus"`, `"prometheus:9090"`, `"monitoring"`} {
		if !strings.Contains(string(rbac.body), want) {
			t.Errorf("rbac missing %q:\n%s", want, rbac.body)
		}
	}

	if logged := e.audit.String(); !strings.Contains(logged, "cluster_ai_settings") || !strings.Contains(logged, "mode=selected count=1") {
		t.Errorf("audit missing cluster_ai_settings:\n%s", logged)
	}
}
