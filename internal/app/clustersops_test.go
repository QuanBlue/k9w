package app

import (
	"context"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

func newFakeFactory(t *testing.T) *kube.Factory {
	t.Helper()
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: "https://10.96.0.1:443"}, "x", []string{"k9w:viewer"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	return f
}

func mustAddr(s string) netip.Addr { return netip.MustParseAddr(s) }

// adminEnv is an app with the admin "root" (enrolled and stepped up) and the
// editor "bob".
func adminEnv(t *testing.T) (e *env, root, bob *client) {
	t.Helper()
	e = newEnv(t)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root, bob = e.client(), e.client()
	root.enroll("root")
	bob.enroll("bob")
	return e, root, bob
}

func TestClusterTestsAndSavesAreRateLimited(t *testing.T) {
	old := envClusterLimit
	envClusterLimit = 0 // the default: 5 a minute
	defer func() { envClusterLimit = old }()
	e, root, bob := adminEnv(t)
	e.addUser("root2", "k9w:super-admin")
	root2 := e.client()
	root2.enroll("root2")
	remote := newFakeKube(t)

	for i := range netLimitPerMinute {
		if r := root.post(clustersPath+"/test", addBody("x", remote.srv.URL, "")); r.status != 200 {
			t.Fatalf("test %d: %d %s", i, r.status, r.body)
		}
	}
	// The 11th call, of any of the four endpoints, is refused in the standard
	// error shape with Retry-After.
	for _, call := range []func() resp{
		func() resp { return root.post(clustersPath+"/test", addBody("x", remote.srv.URL, "")) },
		func() resp { return root.post(clustersPath+"/prod/test", `{}`) },
		func() resp { return root.post(clustersPath, addBody("prod", remote.srv.URL, "")) },
		func() resp { return root.do("PUT", clustersPath+"/prod", `{"displayName":"x"}`) },
	} {
		r := call()
		expect(t, r, http.StatusTooManyRequests, "rate_limited")
		if r.header.Get("Retry-After") == "" || r.json()["error"].(map[string]any)["message"] == "" {
			t.Fatalf("%v %s", r.header, r.body)
		}
	}
	// Reading, the manifest and deleting are not limited; neither is another admin.
	if r := root.do("GET", clustersPath, ""); r.status != 200 {
		t.Fatalf("list: %d", r.status)
	}
	if r := root.do("GET", clustersPath+"/rbac.yaml", ""); r.status != 200 {
		t.Fatalf("rbac: %d", r.status)
	}
	if r := root2.post(clustersPath+"/test", addBody("x", remote.srv.URL, "")); r.status != 200 {
		t.Fatalf("another admin: %d %s", r.status, r.body)
	}
	// A non-admin never gets as far as the limit.
	expect(t, bob.post(clustersPath+"/test", addBody("x", remote.srv.URL, "")), 403, "admin_required")
	// A minute later the window has moved on.
	e.clock.Advance(61 * time.Second)
	e.expire()
	root.me()
	if r := root.post(clustersPath, addBody("prod", remote.srv.URL, "")); r.status != 201 {
		t.Fatalf("after the window: %d %s", r.status, r.body)
	}
}

func TestClusterRBACManifestAPI(t *testing.T) {
	_, root, bob := adminEnv(t)
	remote := newFakeKube(t)
	expect(t, bob.do("GET", clustersPath+"/rbac.yaml", ""), 403, "admin_required")
	expect(t, bob.do("GET", clustersPath+"/prod/rbac.yaml", ""), 403, "admin_required")
	expect(t, root.do("GET", clustersPath+"/nope/rbac.yaml", ""), 404, "unknown_cluster")

	r := root.do("GET", clustersPath+"/rbac.yaml", "")
	if r.status != 200 || !strings.HasPrefix(r.header.Get("Content-Type"), "application/yaml") || r.header.Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", r.status, r.header)
	}
	for _, want := range []string{"kind: ClusterRole\n", "name: k9w-impersonator", "impersonate", `"k9w:viewer"`, `"k9w:super-admin"`, "k9w-remote", "kubectl -n k9w-system create token"} {
		if !strings.Contains(string(r.body), want) {
			t.Errorf("the manifest lacks %q:\n%s", want, r.body)
		}
	}
	if r := root.post(clustersPath, addBody("prod", remote.srv.URL, "")); r.status != 201 {
		t.Fatalf("add: %d %s", r.status, r.body)
	}
	r = root.do("GET", clustersPath+"/prod/rbac.yaml", "")
	if r.status != 200 || !strings.Contains(string(r.body), "k9w cluster: prod") {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

func TestClusterSSRFThroughTheAPI(t *testing.T) {
	e, root, _ := adminEnv(t)
	for _, server := range []string{"https://169.254.169.254", "https://169.254.169.254:6443", "https://[fe80::1]", "https://0.0.0.0:6443"} {
		body := `{"id":"evil","server":"` + server + `","token":"` + clusterToken + `","force":true}`
		r := root.post(clustersPath, body)
		expect(t, r, 400, "invalid_cluster")
		if m := r.json()["error"].(map[string]any)["message"].(string); !strings.Contains(m, "SSRF") || !strings.Contains(m, "server") {
			t.Fatalf("message %q", m)
		}
		r = root.post(clustersPath+"/test", body)
		expect(t, r, 400, "invalid_cluster")
	}
	// Nothing was stored, and the refusals are audited.
	if r := root.do("GET", clustersPath, ""); strings.Contains(string(r.body), "evil") {
		t.Fatalf("stored: %s", r.body)
	}
	if !strings.Contains(e.audit.String(), `"action":"cluster_add"`) || !strings.Contains(e.audit.String(), `"outcome":"failure"`) {
		t.Fatalf("not audited:\n%s", e.audit.String())
	}
	if strings.Contains(e.audit.String(), "169.254") {
		t.Fatalf("the address is in the audit log:\n%s", e.audit.String())
	}
}

func TestClusterNetPolicyOfTheModes(t *testing.T) {
	load := func(args ...string) *config.Config {
		t.Helper()
		cfg, err := config.Load(append([]string{"--kubeconfig=/k", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"}, args...), func(string) string { return "" }, nil)
		if err != nil {
			t.Fatal(err)
		}
		return cfg
	}
	local := clusterNetPolicy(load("--cluster-allow-cidrs=10.0.0.0/8", "--cluster-deny-cidrs=10.9.0.0/16"), newFakeFactory(t), func(string) string { return "" })
	if !local.AllowLoopback || len(local.Own) != 0 || len(local.Allow) != 1 || len(local.Deny) != 1 {
		t.Fatalf("local: %+v", local)
	}
	in := load()
	in.Mode = config.ModeInCluster
	cl := clusterNetPolicy(in, newFakeFactory(t), func(k string) string {
		if k == "KUBERNETES_SERVICE_HOST" {
			return "10.96.0.1"
		}
		return ""
	})
	if cl.AllowLoopback || len(cl.Own) != 2 || cl.Own[0].String() != "10.96.0.1" {
		t.Fatalf("in cluster: %+v", cl)
	}
	for _, ip := range []string{"127.0.0.1", "10.96.0.1", "169.254.169.254"} {
		if err := cl.Check(mustAddr(ip)); err == nil {
			t.Errorf("%s is allowed in a cluster", ip)
		}
	}
}

// The monitor's snapshot is in the admin listing, not in the user's.
func TestClusterMonitorInTheListings(t *testing.T) {
	e, root, bob := adminEnv(t)
	remote := newFakeKube(t) // /readyz answers 403: the cluster counts as down
	if r := root.post(clustersPath, addBody("prod", remote.srv.URL, "")); r.status != 201 {
		t.Fatalf("add: %d %s", r.status, r.body)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e.app.StartMonitor(ctx)

	var prod map[string]any
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		r := root.do("GET", clustersPath, "")
		for _, c := range r.json()["clusters"].([]any) {
			if m := c.(map[string]any); m["id"] == "prod" && m["checkedAt"] != nil {
				prod = m
			}
		}
		if prod != nil {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if prod == nil {
		t.Fatal("the cluster was not monitored")
	}
	if prod["status"] != "unreachable" || prod["lastError"] == nil || prod["lastErrorAt"] == nil || prod["latencyMs"] == nil {
		t.Fatalf("%v", prod)
	}
	for _, k := range []string{"nodesReady", "nodesTotal", "cpuPct", "memPct"} {
		if _, ok := prod[k]; ok {
			t.Errorf("%s of a cluster whose nodes cannot be read: n/a is an absent field", k)
		}
	}
	// Regular users: status and version, nothing else.
	r := bob.do("GET", "/api/clusters", "")
	for _, c := range r.json()["clusters"].([]any) {
		for k := range c.(map[string]any) {
			switch k {
			case "id", "displayName", "server", "primary", "status", "version", "role", "all", "namespaces":
			default:
				t.Errorf("a regular user sees %q: %s", k, r.body)
			}
		}
	}
	// The change of state is logged once, as an audit event with no user and no address.
	// The primary cluster of this server is down too, so the wait is for the
	// line of prod, which is written after its status shows in the listing.
	const down = `"action":"cluster_down","resource":"clusters","namespace":"","name":"prod"`
	deadline = time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) && !strings.Contains(e.audit.String(), down) {
		time.Sleep(10 * time.Millisecond)
	}
	logs := e.audit.String()
	if n := strings.Count(logs, down); n != 1 {
		t.Fatalf("%d cluster_down events for prod:\n%s", n, logs)
	}
	if strings.Contains(logs, remote.srv.URL) {
		t.Fatalf("the server URL is in the audit log")
	}
}

// Removing a cluster ends what its users have open on it, and says why.
func TestRemovingAClusterEndsItsStreams(t *testing.T) {
	_, root, bob := adminEnv(t)
	remote := newFakeKube(t)
	if r := root.post(clustersPath, addBody("prod", remote.srv.URL, `,"access":[{"subject":"group","name":"k9w:editor","role":"editor","namespaces":[]}]`)); r.status != 201 {
		t.Fatalf("add: %d %s", r.status, r.body)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	e := bob.e
	h := http.Header{}
	h.Set("Origin", e.origin)
	h.Set("Cookie", e.cookieName()+"="+bob.cookie)
	ws, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(e.srv.URL, "http")+"/ws?cluster=prod", &websocket.DialOptions{HTTPHeader: h})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	if f := send(t, ws, `{"op":"stats","id":"s"}`); f.T != "stats" {
		t.Fatalf("%+v", f)
	}

	if r := root.do("DELETE", clustersPath+"/prod", ""); r.status != 204 {
		t.Fatalf("delete: %d %s", r.status, r.body)
	}
	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("no unknown_cluster frame before the socket ended: %v", err)
		}
		if typ == websocket.MessageText && strings.Contains(string(b), `"reason":"unknown_cluster"`) {
			if !strings.Contains(string(b), `"id":"s"`) || !strings.Contains(string(b), `"code":404`) {
				t.Fatalf("%s", b)
			}
			return
		}
	}
}

func TestClusterAccessAPI(t *testing.T) {
	e, root, bob := adminEnv(t)
	remote := newFakeKube(t)
	expect(t, bob.do("PUT", clustersPath+"/default", `{"access":[]}`), 403, "admin_required")
	if r := root.post(clustersPath, addBody("prod", remote.srv.URL, "")); r.status != 201 {
		t.Fatalf("add: %d %s", r.status, r.body)
	}

	// The list carries the tables: the primary one starts as the migration of the group allowlist.
	r := root.do("GET", clustersPath, "")
	if r.status != 200 || !strings.Contains(string(r.body), `"access":[`) || !strings.Contains(string(r.body), `"rbacStale":false`) {
		t.Fatalf("%d %s", r.status, r.body)
	}
	primary := r.json()["clusters"].([]any)[0].(map[string]any)
	if acc := primary["access"].([]any); len(acc) < 2 || acc[0].(map[string]any)["subject"] != "group" {
		t.Fatalf("primary access %v", primary["access"])
	}

	// Validation, strictly.
	for _, body := range map[string]string{
		"bad namespace": `{"access":[{"subject":"user","name":"bob","role":"viewer","namespaces":["Bad_NS"]}]}`,
		"bad role":      `{"access":[{"subject":"user","name":"bob","role":"root","namespaces":[]}]}`,
		"bad subject":   `{"access":[{"subject":"team","name":"bob","role":"viewer","namespaces":[]}]}`,
		"system group":  `{"access":[{"subject":"group","name":"system:masters","role":"viewer","namespaces":[]}]}`,
		"ns role group": `{"access":[{"subject":"group","name":"k9w:ns:a:admin","role":"viewer","namespaces":[]}]}`,
		"kubeadm group": `{"access":[{"subject":"group","name":"kubeadm:cluster-admins","role":"viewer","namespaces":[]}]}`,
		"none with ns":  `{"access":[{"subject":"user","name":"bob","role":"viewer","namespaces":["a"],"none":true}]}`,
		"both forms":    `{"access":[],"allowedGroups":[]}`,
		"unknown field": `{"access":[{"subject":"user","name":"bob","role":"viewer","namespaces":[],"x":1}]}`,
	} {
		if r := root.do("PUT", clustersPath+"/prod", body); r.status != 400 {
			t.Errorf("%s: %d %s", body, r.status, r.body)
		}
	}
	expect(t, root.do("PUT", clustersPath+"/default", `{"displayName":"x"}`), 400, "invalid_cluster")
	expect(t, root.do("PUT", clustersPath+"/nope", `{"access":[]}`), 404, "unknown_cluster")

	// A good table, on a stored cluster and on the primary one.
	good := `{"access":[{"subject":"user","name":"bob","role":"editor","namespaces":["team-b","team-a"]},{"subject":"group","name":"k9w:viewer","role":"viewer","namespaces":[]}]}`
	for _, id := range []string{"prod", "default"} {
		r := root.do("PUT", clustersPath+"/"+id, good)
		if r.status != 200 {
			t.Fatalf("%s: %d %s", id, r.status, r.body)
		}
		c := r.json()["cluster"].(map[string]any)
		// The k9w:super-admin row (admin on all namespaces, not stored) is shown first.
		if c["rbacStale"] != true || len(c["access"].([]any)) != 3 || c["access"].([]any)[0].(map[string]any)["name"] != "k9w:super-admin" {
			t.Fatalf("%s: %v", id, c)
		}
		// The manifest follows, and applying it is noted.
		y := root.do("GET", clustersPath+"/"+id+"/rbac.yaml", "")
		for _, want := range []string{"k9w:ns:team-a:editor", "k9w:ns:team-b:editor", "name: k9w-ns-editor-edit", "namespace: team-a"} {
			if !strings.Contains(string(y.body), want) {
				t.Errorf("%s: the manifest lacks %q", id, want)
			}
		}
		r = root.post(clustersPath+"/"+id+"/rbac-applied", "")
		if r.status != 200 || r.json()["cluster"].(map[string]any)["rbacStale"] != false {
			t.Fatalf("%s: %d %s", id, r.status, r.body)
		}
	}
	expect(t, bob.post(clustersPath+"/prod/rbac-applied", ""), 403, "admin_required")

	// Audited, with a summary and no secret.
	log := e.audit.String()
	if !strings.Contains(log, `"action":"cluster_access_update"`) || !strings.Contains(log, `"detail":"entries=3 roles=viewer:1,editor:1,admin:1 ns=2 group:k9w:super-admin=admin/all group:k9w:viewer=viewer/all user:bob=editor/team-a,team-b`) ||
		!strings.Contains(log, `"action":"cluster_rbac_applied"`) {
		t.Fatalf("not audited:\n%s", log)
	}
	if strings.Contains(log, clusterToken) {
		t.Fatalf("a credential in the audit log:\n%s", log)
	}
}

// A call refused by validation reaches nothing and does not use a slot
// (r2ops-9).
func TestRefusedClusterFieldsDoNotUseTheLimit(t *testing.T) {
	old := envClusterLimit
	envClusterLimit = 0
	defer func() { envClusterLimit = old }()
	_, root, _ := adminEnv(t)
	remote := newFakeKube(t)
	for range 2 * netLimitPerMinute {
		expect(t, root.post(clustersPath, addBody("Not An Id", remote.srv.URL, "")), 400, "invalid_cluster")
		expect(t, root.post(clustersPath+"/nope/test", `{}`), 404, "unknown_cluster")
	}
	for i := range netLimitPerMinute {
		if r := root.post(clustersPath+"/test", addBody("x", remote.srv.URL, "")); r.status != 200 {
			t.Fatalf("test %d: %d %s", i, r.status, r.body)
		}
	}
	expect(t, root.post(clustersPath+"/test", addBody("x", remote.srv.URL, "")), 429, "rate_limited")
}
