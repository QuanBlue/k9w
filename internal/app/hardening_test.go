package app

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// The connection test of a stored cluster is a use of its credential: it needs a
// recent step-up, is audited, and cannot carry the credential to another server.
func TestStoredClusterTestNeedsStepUpAndIsAudited(t *testing.T) {
	e := newEnv(t)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	secret, _ := root.enroll("root")
	remote := newFakeKube(t)
	if r := root.post(clustersPath, addBody("prod", remote.srv.URL, "")); r.status != 201 {
		t.Fatalf("add %d %s", r.status, r.body)
	}

	// A test of a stored cluster with a lapsed step-up is refused.
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, root.post(clustersPath+"/prod/test", `{}`), 401, "stepup_required")
	if r := root.post("/api/auth/stepup", `{"code":"`+e.code(secret)+`"}`); r.status != 200 {
		t.Fatalf("stepup %d %s", r.status, r.body)
	}
	root.me()
	if r := root.post(clustersPath+"/prod/test", `{}`); r.status != 200 || r.json()["ok"] != true {
		t.Fatalf("test %d %s", r.status, r.body)
	}
	if !strings.Contains(e.audit.String(), `"action":"cluster_test"`) {
		t.Fatalf("the test is not audited:\n%s", e.audit.String())
	}

	// The exfiltration path: another server, the stored token not given again.
	attacker := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("the attacker's server was contacted: %s %v", r.URL.Path, r.Header)
	}))
	defer attacker.Close()
	expect(t, root.post(clustersPath+"/prod/test", `{"server":"`+attacker.URL+`"}`), 400, "invalid_cluster")
	expect(t, root.do("PUT", clustersPath+"/prod", `{"server":"`+attacker.URL+`"}`), 400, "invalid_cluster")
	expect(t, root.post(clustersPath+"/prod/test", `{"insecure":false}`), 400, "invalid_cluster")
}

// The probes that make k9w connect to a provider: guarded address, rate limit,
// audit with the host only, and step-up when the stored key would be used.
func TestAIProbesAreGuardedLimitedAndAudited(t *testing.T) {
	prov := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[{"id":"alpha"}]}`)
	}))
	defer prov.Close()
	e, _, logs := newAILocalEnv(t)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	secret, _ := root.enroll("root")
	body := func(base, extra string) string {
		return `{"type":"openai-compatible","baseURL":"` + base + `","allowInsecure":true` + extra + `}`
	}

	// A metadata address is never dialed.
	r := root.post("/api/admin/ai/models", body("http://169.254.169.254/v1", ""))
	if r.status == 200 || !strings.Contains(string(r.body), "SSRF") {
		t.Fatalf("metadata address: %d %s", r.status, r.body)
	}
	r = root.post("/api/admin/ai/check-draft", body("http://169.254.169.254/v1", `,"model":"m"`))
	if r.status == 200 && strings.Contains(string(r.body), `"ok":true`) {
		t.Fatalf("check-draft reached the metadata address: %s", r.body)
	}

	// The stored key needs a recent step-up, a typed one does not.
	if r := root.do("PUT", "/api/admin/ai/config", `{"providers":[{"id":"lm","type":"openai-compatible","baseURL":"`+prov.URL+`","allowInsecure":true,"models":[{"id":"alpha"}]}]}`); r.status != 200 {
		t.Fatalf("put %d %s", r.status, r.body)
	}
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, root.post("/api/admin/ai/models", body(prov.URL, `,"providerId":"lm"`)), 401, "stepup_required")
	if r := root.post("/api/admin/ai/models", body(prov.URL, `,"apiKey":"sk-typed-key-0123456789"`)); r.status != 200 {
		t.Fatalf("typed key %d %s", r.status, r.body)
	}
	if r := root.post("/api/auth/stepup", `{"code":"`+e.code(secret)+`"}`); r.status != 200 {
		t.Fatalf("stepup %d %s", r.status, r.body)
	}
	root.me()

	// 20 a minute per admin.
	var limited bool
	for i := 0; i < 25 && !limited; i++ {
		rr := root.post("/api/admin/ai/models", body(prov.URL, ""))
		if rr.status == 429 {
			limited = true
			if !strings.Contains(string(rr.body), "rate_limited") {
				t.Fatalf("429 body %s", rr.body)
			}
		}
	}
	if !limited {
		t.Fatal("the probes are not rate limited")
	}

	a := e.audit.String()
	if !strings.Contains(a, `"action":"ai_probe"`) {
		t.Fatalf("probes are not audited:\n%s", a)
	}
	if strings.Contains(a+logs.String(), "sk-typed-key") {
		t.Fatal("a key leaked into the audit or the log")
	}
}
