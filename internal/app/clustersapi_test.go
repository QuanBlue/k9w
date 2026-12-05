package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"
)

// Obviously fake credentials; none may appear in any answer, audit line or
// the listing.
const (
	clusterToken = "eyJ-fake-cluster-token-0123456789"
	clusterKey   = "FAKE-CLIENT-KEY-MATERIAL"
)

const clustersPath = "/api/admin/clusters"

func addBody(id, server, extra string) string {
	return `{"id":"` + id + `","displayName":"Cluster ` + id + `","server":"` + server + `","token":"` + clusterToken + `","insecure":true` + extra + `}`
}

func TestClustersAdminAPI(t *testing.T) {
	e := newEnv(t)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	e.addUser("eve", "k9w:viewer")
	root := e.client()
	rootSecret, _ := root.enroll("root")
	bob := e.client()
	bob.enroll("bob")
	eve := e.client()
	eve.enroll("eve")
	remote := newFakeKube(t)
	var bodies []string
	keep := func(r resp) resp { bodies = append(bodies, string(r.body)); return r }

	// Only admins, for reads, writes and the test.
	expect(t, keep(bob.do("GET", clustersPath, "")), 403, "admin_required")
	expect(t, keep(bob.post(clustersPath, addBody("prod", remote.srv.URL, ""))), 403, "admin_required")
	expect(t, keep(bob.do("PUT", clustersPath+"/prod", `{"displayName":"x"}`)), 403, "admin_required")
	expect(t, keep(bob.do("DELETE", clustersPath+"/prod", "")), 403, "admin_required")
	expect(t, keep(bob.post(clustersPath+"/test", addBody("prod", remote.srv.URL, ""))), 403, "admin_required")
	expect(t, keep(bob.post(clustersPath+"/prod/test", `{}`)), 403, "admin_required")
	anon := e.client()
	expect(t, keep(anon.do("GET", clustersPath, "")), 401, "unauthenticated")

	// Empty list: the primary cluster only.
	r := keep(root.do("GET", clustersPath, ""))
	v := r.json()
	if r.status != 200 || v["writable"] != true || len(v["clusters"].([]any)) != 1 || v["clusters"].([]any)[0].(map[string]any)["primary"] != true {
		t.Fatalf("list %d %s", r.status, r.body)
	}

	// Validation.
	expect(t, keep(root.post(clustersPath, addBody("Bad_ID", remote.srv.URL, ""))), 400, "invalid_cluster")
	expect(t, keep(root.post(clustersPath, addBody("default", remote.srv.URL, ""))), 400, "invalid_cluster")
	expect(t, keep(root.post(clustersPath, `{"id":"p","server":"http://k8s.example.com","token":"`+clusterToken+`"}`)), 400, "invalid_cluster")
	expect(t, keep(root.post(clustersPath, `{"id":"p","kubeconfig":"users:\n- name: u\n  user:\n    exec: {command: aws}\nclusters:\n- name: c\n  cluster: {server: https://x}\ncontexts:\n- name: x\n  context: {cluster: c, user: u}\ncurrent-context: x\n"}`)), 400, "invalid_cluster")
	expect(t, keep(root.post(clustersPath, `{"id":"p","server":"https://x","token":"t","surprise":1}`)), 400, "bad_request")

	// The connection test.
	r = keep(root.post(clustersPath+"/test", addBody("prod", remote.srv.URL, "")))
	if r.status != 200 || r.json()["ok"] != true {
		t.Fatalf("test %d %s", r.status, r.body)
	}
	r = keep(root.post(clustersPath+"/test", addBody("down", "https://unreachable.example.com", "")))
	if r.status != 200 || r.json()["ok"] != false || r.json()["error"] == "" {
		t.Fatalf("test of an unreachable cluster %d %s", r.status, r.body)
	}

	// Add: refused when unreachable, unless forced.
	r = keep(root.post(clustersPath, addBody("down", "https://unreachable.example.com", "")))
	expect(t, r, 502, "cluster_unreachable")
	if r.json()["test"].(map[string]any)["ok"] != false {
		t.Fatalf("no test result in %s", r.body)
	}
	r = keep(root.post(clustersPath, addBody("prod", remote.srv.URL, `,"access":[{"subject":"group","name":"k9w:editor","role":"editor","namespaces":[]}]`)))
	if r.status != 201 {
		t.Fatalf("add %d %s", r.status, r.body)
	}
	c := r.json()["cluster"].(map[string]any)
	if c["id"] != "prod" || c["displayName"] != "Cluster prod" || c["server"] != remote.srv.URL || c["authKind"] != "token" || c["primary"] != false || c["createdAt"] == nil {
		t.Fatalf("added: %s", r.body)
	}
	expect(t, keep(root.post(clustersPath, addBody("prod", remote.srv.URL, ""))), 409, "cluster_exists")
	if r := keep(root.post(clustersPath, addBody("down", "https://unreachable.example.com", `,"force":true`))); r.status != 201 {
		t.Fatalf("forced add %d %s", r.status, r.body)
	}

	// Who sees what: editors see prod, viewers do not.
	list := func(c *client) []string {
		r := keep(c.do("GET", "/api/clusters", ""))
		var out struct{ Clusters []struct{ ID string } }
		if err := json.Unmarshal(r.body, &out); err != nil || r.status != 200 {
			t.Fatalf("clusters %d %s", r.status, r.body)
		}
		var ids []string
		for _, c := range out.Clusters {
			ids = append(ids, c.ID)
		}
		return ids
	}
	// "down" was added without allowedGroups: administrators only.
	if got := strings.Join(list(bob), ","); got != "default,prod" {
		t.Fatalf("bob sees %s", got)
	}
	r = keep(root.do("PUT", clustersPath+"/down", `{"access":[{"subject":"group","name":"k9w:editor","role":"editor","namespaces":[]}]}`))
	if r.status != 200 {
		t.Fatalf("update %d %s", r.status, r.body)
	}
	if got := strings.Join(list(eve), ","); got != "default" {
		t.Fatalf("eve sees %s", got)
	}
	if got := strings.Join(list(bob), ","); got != "default,down,prod" {
		t.Fatalf("bob sees %s", got)
	}

	// Bob works on prod as himself, with the credentials of the cluster.
	r = bob.do("GET", "/api/namespaces?cluster=prod", "")
	if r.status != 200 || !strings.Contains(string(r.body), "default") {
		t.Fatalf("namespaces on prod %d %s", r.status, r.body)
	}
	found := false
	for _, q := range remote.requests() {
		if q == "/api/v1/namespaces as k9w:bob k9w:editor" {
			found = true
		}
	}
	if !found {
		t.Fatalf("remote saw %v", remote.requests())
	}
	// A stored cluster the account may not use answers as a missing one.
	r = eve.do("GET", "/api/namespaces?cluster=prod", "")
	expect(t, r, 404, "unknown_cluster")
	r = eve.do("GET", "/api/namespaces", "", "X-K9w-Cluster", "prod")
	expect(t, r, 404, "unknown_cluster")
	expect(t, bob.do("GET", "/api/namespaces?cluster=nope", ""), 404, "unknown_cluster")
	if r := bob.do("GET", "/api/namespaces", ""); r.status != 200 {
		t.Fatalf("default cluster %d %s", r.status, r.body)
	}

	// Update keeps the credentials that are not sent; the test of a stored cluster.
	// The label and colour of the header (r2ops-8): a request of its own, checked.
	r = keep(root.do("PUT", clustersPath+"/prod", `{"label":"PROD","color":"red"}`))
	if r.status != 200 || r.json()["cluster"].(map[string]any)["label"] != "PROD" || r.json()["cluster"].(map[string]any)["color"] != "red" {
		t.Fatalf("label %d %s", r.status, r.body)
	}
	expect(t, keep(root.do("PUT", clustersPath+"/prod", `{"color":"url(x)"}`)), 400, "invalid_cluster")
	expect(t, keep(root.do("PUT", clustersPath+"/nope", `{"color":"red"}`)), 404, "unknown_cluster")
	expect(t, keep(bob.do("PUT", clustersPath+"/prod", `{"color":"red"}`)), 403, "admin_required")
	r = keep(root.do("PUT", clustersPath+"/prod", `{"displayName":"Production"}`))
	if r.status != 200 || r.json()["cluster"].(map[string]any)["displayName"] != "Production" || r.json()["cluster"].(map[string]any)["authKind"] != "token" {
		t.Fatalf("update %d %s", r.status, r.body)
	}
	expect(t, keep(root.do("PUT", clustersPath+"/prod", `{"id":"other"}`)), 400, "invalid_cluster")
	expect(t, keep(root.do("PUT", clustersPath+"/nope", `{"displayName":"x"}`)), 404, "unknown_cluster")
	if r := keep(root.post(clustersPath+"/prod/test", `{}`)); r.status != 200 || r.json()["ok"] != true {
		t.Fatalf("test stored %d %s", r.status, r.body)
	}
	expect(t, keep(root.post(clustersPath+"/nope/test", `{}`)), 404, "unknown_cluster")
	bob.me()
	if got := bob.do("GET", "/api/me", "", "X-K9w-Cluster", "prod"); got.status != 200 || !strings.Contains(string(got.body), `"cluster":"Production"`) {
		t.Fatalf("me on prod %d %s", got.status, got.body)
	}

	// Credentials never come back, in any answer so far or in the listing.
	r = keep(root.do("GET", clustersPath, ""))
	var l struct{ Clusters []map[string]any }
	_ = json.Unmarshal(r.body, &l)
	if len(l.Clusters) != 3 {
		t.Fatalf("list %s", r.body)
	}
	for _, b := range bodies {
		for _, secret := range []string{clusterToken, clusterKey} {
			if strings.Contains(b, secret) {
				t.Fatalf("a credential came back: %s", b)
			}
		}
	}
	for _, c := range l.Clusters {
		for _, k := range []string{"token", "clientKey", "clientCert", "kubeconfig", "caData", "sealed"} {
			if _, ok := c[k]; ok {
				t.Fatalf("field %s in the listing: %v", k, c)
			}
		}
	}

	// Remove.
	r = keep(root.do("DELETE", clustersPath+"/prod", ""))
	if r.status != 204 {
		t.Fatalf("delete %d %s", r.status, r.body)
	}
	expect(t, bob.do("GET", "/api/namespaces?cluster=prod", ""), 404, "unknown_cluster")
	expect(t, keep(root.do("DELETE", clustersPath+"/prod", "")), 404, "unknown_cluster")

	// Audit: an event per change, with the admin's name, no credential.
	logs := e.audit.String()
	for _, want := range []string{`"action":"cluster_add"`, `"action":"cluster_update"`, `"action":"cluster_remove"`, `"user":"root"`, `"resource":"clusters"`, `"name":"prod"`} {
		if !strings.Contains(logs, want) {
			t.Fatalf("audit lacks %s:\n%s", want, logs)
		}
	}
	if strings.Contains(logs, clusterToken) || strings.Contains(logs, clusterKey) {
		t.Fatalf("a credential is in the audit log:\n%s", logs)
	}
	var failedAdds int
	for _, line := range strings.Split(logs, "\n") {
		if strings.Contains(line, `"action":"cluster_add"`) && strings.Contains(line, `"outcome":"failure"`) {
			failedAdds++
		}
	}
	if failedAdds == 0 {
		t.Fatalf("refused adds are not audited:\n%s", logs)
	}

	// Changes need a recent step-up, and so does a test (authz-8 of assessment
	// 1: it connects to an address the admin chose).
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, root.post(clustersPath, addBody("late", remote.srv.URL, "")), 401, "stepup_required")
	expect(t, root.do("PUT", clustersPath+"/down", `{"displayName":"x"}`), 401, "stepup_required")
	expect(t, root.do("DELETE", clustersPath+"/down", ""), 401, "stepup_required")
	expect(t, root.post(clustersPath+"/test", addBody("late", remote.srv.URL, "")), 401, "stepup_required")
	expect(t, root.post(clustersPath+"/test", addBody("late", remote.srv.URL, ""), "X-CSRF-Token", ""), 403, "csrf_failed")
	if r := root.post("/api/auth/stepup", `{"code":"`+e.code(rootSecret)+`"}`); r.status != http.StatusOK {
		t.Fatalf("stepup %d %s", r.status, r.body)
	}
	root.me()
	if r := root.post(clustersPath+"/test", addBody("late", remote.srv.URL, "")); r.status != 200 {
		t.Fatalf("test after the step-up %d %s", r.status, r.body)
	}
}
