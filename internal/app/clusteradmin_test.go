package app

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"k8s.io/client-go/kubernetes/fake"
)

// row is one access-table row in JSON.
func row(subject, name, role, ns string) string {
	return `{"subject":"` + subject + `","name":"` + name + `","role":"` + role + `","namespaces":[` + ns + `]}`
}

func table(rows ...string) string { return `{"access":[` + strings.Join(rows, ",") + `]}` }

// scopedEnv has root (k9w:super-admin), the cluster prod (a fake API server)
// whose access table makes pat its k9w cluster admin, and pat, bob, carol
// signed in or enrolled: bob has viewer in dev on prod, carol editor in dev on
// the primary cluster.
func scopedEnv(t *testing.T) (e *env, root, pat *client) {
	t.Helper()
	return scopedEnvOf(t, newEnv(t))
}

// scopedEnvOf is scopedEnv in the app e.
func scopedEnvOf(t *testing.T, e *env) (_ *env, root, pat *client) {
	t.Helper()
	e.addUser("root", "k9w:super-admin")
	e.addUser("pat")
	e.addUser("bob")
	e.addUser("carol", "k9w:viewer")
	root, pat = e.client(), e.client()
	root.enroll("root")
	// Enrolled before it gains rights: a promotion replaces the password of an
	// account without a second factor.
	secret, codes := pat.enroll("pat")
	remote := newFakeKube(t)
	expect(t, root.post(clustersPath, addBody("prod", remote.srv.URL, "")), 201, "")
	expect(t, root.do("PUT", clustersPath+"/prod", table(row("user", "pat", "cluster-admin", ""), row("user", "bob", "viewer", `"dev"`))), 200, "")
	expect(t, root.do("PUT", clustersPath+"/default", table(row("user", "carol", "editor", `"dev"`))), 200, "")
	// Its first right beyond a viewer's ended its sessions: sign in again.
	if r := pat.me(); r.status != 401 {
		t.Fatalf("pat's session survived the promotion: %d", r.status)
	}
	pat = e.client()
	pat.totp = secret
	if r := pat.login("pat", testPassword); r.status != 200 {
		t.Fatalf("login: %d %s", r.status, r.body)
	}
	expect(t, pat.post("/api/auth/totp", `{"recoveryCode":"`+codes[0]+`"}`), 200, "")
	pat.me()
	pat.stepUp()
	return e, root, pat
}

func deniedLine(e *env, action string) bool {
	return slices.ContainsFunc(strings.Split(e.audit.String(), "\n"), func(l string) bool {
		return strings.Contains(l, `"`+action+`"`) && strings.Contains(l, "denied") && strings.Contains(l, "reason=cluster_admin_required")
	})
}

// The k9w cluster admin of prod changes, on prod, the user rows it may give
// (viewer or editor in listed namespaces, never kube-system or a protected
// namespace), its name, label and colour, and tests it; nothing else.
func TestClusterAdminAccessRows(t *testing.T) {
	e, root, pat := scopedEnv(t)
	prod := clustersPath + "/prod"
	self := row("user", "pat", "cluster-admin", "")
	bob := row("user", "bob", "viewer", `"dev"`)

	if r := pat.me(); !slices.Equal(strs(r.json()["adminClusters"]), []string{"prod"}) || r.json()["superAdmin"] != false {
		t.Fatalf("me: %s", r.body)
	}
	for what, body := range map[string]string{
		"all namespaces":        table(self, bob, row("user", "carol", "viewer", "")),
		"kube-system":           table(self, bob, row("user", "carol", "viewer", `"kube-system"`)),
		"kube-system beside":    table(self, row("user", "bob", "editor", `"dev","kube-system"`)),
		"namespace admin":       table(self, bob, row("user", "carol", "admin", `"dev"`)),
		"another cluster admin": table(self, bob, row("user", "carol", "cluster-admin", "")),
		"itself wider":          table(self, bob, row("user", "pat", "admin", "")),
		"a group row":           table(self, bob, row("group", "k9w:viewer", "viewer", `"dev"`)),
		"remove itself":         table(bob),
		"lower super-admin":     table(self, bob, row("group", "k9w:super-admin", "viewer", "")),
		"the old field":         `{"allowedGroups":["k9w:viewer"]}`,
	} {
		if r := pat.do("PUT", prod, body); r.status != 403 || r.code() != "cluster_admin_required" {
			t.Errorf("%s: %d %s", what, r.status, r.body)
		}
	}
	// A custom row is checked first: no group here may have one.
	expect(t, pat.do("PUT", prod, table(self, bob, `{"subject":"group","name":"k9w:viewer","role":"custom","namespaces":[]}`)), 400, "invalid_cluster")
	// A row for a name that has no account: somebody could get the name later.
	expect(t, pat.do("PUT", prod, table(self, bob, row("user", "ghost", "viewer", `"dev"`))), 400, "invalid_cluster")
	// Another cluster, whatever the change.
	expect(t, pat.do("PUT", clustersPath+"/default", table(row("user", "carol", "viewer", `"dev"`))), 403, "cluster_admin_required")
	expect(t, pat.do("PUT", clustersPath+"/default", `{"label":"X"}`), 403, "cluster_admin_required")
	if got, _ := e.app.Clusters.Access("prod"); len(got) != 2 {
		t.Fatalf("the table changed: %+v", got)
	}

	// What it may do.
	expect(t, pat.do("PUT", prod, table(self, row("user", "bob", "editor", `"dev","qa"`), row("user", "carol", "viewer", `"dev"`))), 200, "")
	expect(t, pat.do("PUT", prod, table(self, bob)), 200, "")
	expect(t, pat.do("PUT", prod, `{"displayName":"Production"}`), 200, "")
	expect(t, pat.do("PUT", prod, `{"label":"PROD","color":"red"}`), 200, "")
	expect(t, pat.post(prod+"/test", `{}`), 200, "")

	// The connection, adding, removing, the manifest: super-admins only.
	for what, body := range map[string]string{
		"server":     `{"server":"https://10.0.0.1","token":"` + clusterToken + `"}`,
		"token":      `{"token":"other-token"}`,
		"kubeconfig": `{"kubeconfig":"apiVersion: v1"}`,
		"tls":        `{"insecure":false}`,
		"beside":     `{"displayName":"P","token":"other-token","force":true}`,
	} {
		if r := pat.do("PUT", prod, body); r.status != 403 || r.code() != "cluster_admin_required" {
			t.Errorf("%s: %d %s", what, r.status, r.body)
		}
	}
	expect(t, pat.post(prod+"/test", `{"token":"other-token"}`), 403, "cluster_admin_required")
	expect(t, pat.post(clustersPath, addBody("mine", "https://10.0.0.1", "")), 403, "admin_required")
	expect(t, pat.post(clustersPath+"/test", addBody("mine", "https://10.0.0.1", "")), 403, "admin_required")
	expect(t, pat.do("DELETE", prod, ""), 403, "admin_required")
	expect(t, pat.post(prod+"/rbac-applied", `{}`), 403, "admin_required")
	expect(t, pat.do("GET", prod+"/rbac.yaml", ""), 403, "admin_required")
	expect(t, pat.post(clustersPath+"/default/test", `{}`), 403, "cluster_admin_required")

	// The list: its cluster only, without its server.
	r := pat.do("GET", clustersPath, "")
	list, _ := r.json()["clusters"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["id"] != "prod" || list[0].(map[string]any)["server"] != nil && list[0].(map[string]any)["server"] != "" {
		t.Fatalf("list: %s", r.body)
	}
	for _, action := range []string{"cluster_update", "cluster_access_update"} {
		if !deniedLine(e, action) {
			t.Errorf("no denied %s audit line", action)
		}
	}
	// The super-admin still does everything.
	expect(t, root.do("PUT", prod, table(self, bob, row("user", "carol", "admin", ""))), 200, "")
}

// The admin sections of a cluster admin: the accounts with rights on its
// clusters, its clusters' audit events and statistics; none of the others.
func TestClusterAdminSections(t *testing.T) {
	// In a cluster: the audit log is read from memory.
	e, root, pat := scopedEnvOf(t, newClusterEnv(t, "--cluster-allow-cidrs=127.0.0.0/8", "--access-namespaces=dev"))
	for _, path := range []string{"/api/admin/settings", "/api/admin/groups", "/api/admin/backup", backupSettingsPath, "/api/admin/ai", "/api/admin/signin"} {
		if r := pat.do("GET", path, ""); r.status != 403 || r.code() != "admin_required" {
			t.Errorf("%s: %d %s", path, r.status, r.body)
		}
	}
	expect(t, pat.post(groupPath("k9w:viewer", "/members"), `{"add":["bob"]}`), 403, "admin_required")
	expect(t, put(pat, `{"values":{"log-level":"debug"}}`), 403, "admin_required")

	// Users: bob (prod only) is its; carol (primary cluster) and root are not.
	r := pat.do("GET", "/api/admin/users", "")
	var names []string
	for _, u := range r.json()["users"].([]any) {
		m := u.(map[string]any)
		names = append(names, m["username"].(string))
		if m["username"] == "bob" && m["locked"] == true || m["username"] == "pat" && m["locked"] != true {
			t.Fatalf("locked: %s", r.body)
		}
	}
	if !slices.Equal(names, []string{"bob", "pat"}) {
		t.Fatalf("users %v", names)
	}
	expect(t, pat.post("/api/admin/users/bob/reset-password", `{}`), 200, "")
	expect(t, pat.post("/api/admin/users/carol/reset-password", `{}`), 403, "cluster_admin_required")
	expect(t, pat.post("/api/admin/users/root/reset-2fa", `{}`), 403, "cluster_admin_required")
	expect(t, pat.do("DELETE", "/api/admin/users/carol", ""), 403, "cluster_admin_required")
	expect(t, pat.do("PATCH", "/api/admin/users/bob", `{"groups":["k9w:viewer"]}`), 403, "cluster_admin_required")

	// A new account with a row on prod; none on another cluster.
	expect(t, pat.post("/api/admin/users", `{"username":"dan","access":{"cluster":"prod","role":"editor","namespaces":["dev"]}}`), 201, "")
	if got, _ := e.app.Clusters.Access("prod"); !slices.ContainsFunc(got, func(a clusters.AccessEntry) bool {
		return a.Name == "dan" && a.Role == clusters.RoleEditor && slices.Equal(a.Namespaces, []string{"dev"})
	}) {
		t.Fatalf("no row for dan: %+v", got)
	}
	expect(t, pat.post("/api/admin/users", `{"username":"eli","access":{"cluster":"default","role":"viewer","namespaces":["dev"]}}`), 403, "cluster_admin_required")
	expect(t, pat.post("/api/admin/users", `{"username":"eli","access":{"cluster":"prod","role":"viewer","namespaces":["kube-system"]}}`), 403, "cluster_admin_required")
	expect(t, pat.post("/api/admin/users", `{"username":"eli","access":{"cluster":"prod","role":"admin","namespaces":["dev"]}}`), 403, "cluster_admin_required")
	if _, err := e.users.Get(context.Background(), "eli"); err == nil {
		t.Fatal("eli stays without a row")
	}
	// Deleting an account drops its rows: a later account of that name gets nothing.
	expect(t, pat.do("DELETE", "/api/admin/users/dan", ""), 204, "")
	if got, _ := e.app.Clusters.Access("prod"); slices.ContainsFunc(got, func(a clusters.AccessEntry) bool { return a.Name == "dan" }) {
		t.Fatalf("dan's row stays: %+v", got)
	}

	// The audit log: the events of prod only.
	r = pat.do("GET", "/api/admin/audit?limit=1000", "")
	if r.status != 200 {
		t.Fatalf("audit: %d %s", r.status, r.body)
	}
	events, _ := r.json()["events"].([]any)
	if len(events) == 0 {
		t.Fatal("no events of prod")
	}
	for _, ev := range events {
		m := ev.(map[string]any)
		detail, _ := m["detail"].(string)
		if !(m["resource"] == "clusters" && m["name"] == "prod") && !strings.Contains(detail, "cluster=prod") {
			t.Fatalf("an event of something else: %v", m)
		}
	}
	all := root.do("GET", "/api/admin/audit?limit=1000", "")
	if n, _ := all.json()["events"].([]any); len(n) <= len(events) {
		t.Fatalf("the super-admin sees %d events, the cluster admin %d", len(n), len(events))
	}
	// The statistics: counted from those events.
	r = pat.do("GET", "/api/admin/stats?range=24h", "")
	if r.status != 200 || !slices.Equal(strs(r.json()["clusters"]), []string{"prod"}) || r.json()["ai"] != false {
		t.Fatalf("stats: %d %s", r.status, r.body)
	}
}

// Gaining rights the holder of an account's link could not give replaces the
// link; the new link goes to the caller only when it may manage the account.
func TestPromotionReplacesEnrollmentLinks(t *testing.T) {
	e, root, pat := scopedEnv(t)
	usable := func(token string) bool {
		t.Helper()
		return e.client().post("/api/auth/enroll-link", `{"token":"`+token+`"}`).status == 200
	}
	promoted := func(r resp) map[string]map[string]any {
		t.Helper()
		out := map[string]map[string]any{}
		list, _ := r.json()["promoted"].([]any)
		for _, p := range list {
			m := p.(map[string]any)
			out[m["username"].(string)] = m
		}
		return out
	}
	// pat makes eve on prod and holds her link.
	r := pat.post("/api/admin/users", `{"username":"eve","access":{"cluster":"prod","role":"viewer","namespaces":["dev"]}}`)
	expect(t, r, 201, "")
	eve := linkToken(t, r.json()["enroll"])
	// The super-admin gives eve a row on the primary cluster: pat's link dies.
	r = root.do("PUT", clustersPath+"/default", table(row("user", "carol", "editor", `"dev"`), row("user", "eve", "viewer", `"dev"`)))
	expect(t, r, 200, "")
	links := promoted(r)
	if usable(eve) || len(links) != 1 || !usable(linkToken(t, links["eve"])) {
		t.Fatalf("super-admin: %s", r.body)
	}
	// root makes fay on the primary cluster; pat gives her a row on prod: her
	// link is replaced, and pat does not get the new one.
	r = root.post("/api/admin/users", `{"username":"fay","groups":["k9w:viewer"],"access":{"cluster":"default","role":"viewer","namespaces":["dev"]}}`)
	expect(t, r, 201, "")
	fay := linkToken(t, r.json()["enroll"])
	r = pat.do("PUT", clustersPath+"/prod", table(row("user", "pat", "cluster-admin", ""), row("user", "bob", "viewer", `"dev"`), row("user", "fay", "viewer", `"dev"`)))
	expect(t, r, 200, "")
	links = promoted(r)
	if usable(fay) || len(links) != 1 || links["fay"]["hidden"] != true || links["fay"]["url"] != nil {
		t.Fatalf("cluster admin: %s", r.body)
	}
	// bob, not yet enrolled, goes from viewer to editor: a new link, which pat
	// may have (it still manages bob). fay keeps hers.
	r = pat.do("PUT", clustersPath+"/prod", table(row("user", "pat", "cluster-admin", ""), row("user", "bob", "editor", `"dev"`), row("user", "fay", "viewer", `"dev"`)))
	expect(t, r, 200, "")
	if l := promoted(r); len(l) != 1 || l["bob"]["url"] == nil || l["bob"]["hidden"] == true {
		t.Fatalf("viewer to editor: %s", r.body)
	}
	// Saved again: nothing new.
	r = pat.do("PUT", clustersPath+"/prod", table(row("user", "pat", "cluster-admin", ""), row("user", "bob", "editor", `"dev"`), row("user", "fay", "viewer", `"dev"`)))
	expect(t, r, 200, "")
	if l := promoted(r); len(l) != 0 {
		t.Fatalf("no new promotion: %s", r.body)
	}
	if a := e.audit.String(); !strings.Contains(a, "reason=promoted") {
		t.Fatal("no audit line")
	}
}

// A backup holds every account and the signing keys: super-admins only.
func TestClusterAdminBackupRefused(t *testing.T) {
	e, _ := newBackupEnv(t, 0)
	e.addUser("pat")
	if _, err := e.app.Clusters.SetAccess(context.Background(), clusters.DefaultID, []clusters.AccessEntry{{Subject: clusters.SubjectUser, Name: "pat", Role: clusters.RoleClusterAdmin, Namespaces: []string{}}}); err != nil {
		t.Fatal(err)
	}
	c := e.client()
	c.enroll("pat")
	expect(t, c.exportBackup(false), 403, "admin_required")
	expect(t, c.upload("/api/admin/backup/preview", [2]string{"passphrase", backupPass}, [2]string{"file", "x"}), 403, "admin_required")
	expect(t, c.post("/api/admin/backup/restore", `{"token":"x","confirm":"restore"}`), 403, "admin_required")
	expect(t, c.do(http.MethodGet, "/api/admin/backup", ""), 403, "admin_required")
}

func TestClusterAdminBucketRestoreRefused(t *testing.T) {
	e := newBucketEnv(t, true)
	e.addUser("pat")
	if _, err := e.app.Clusters.SetAccess(context.Background(), clusters.DefaultID, []clusters.AccessEntry{{Subject: clusters.SubjectUser, Name: "pat", Role: clusters.RoleClusterAdmin, Namespaces: []string{}}}); err != nil {
		t.Fatal(err)
	}
	c := e.client()
	c.enroll("pat")
	body := identityBody("k9w/k9w-backup-20261201-000000.k9wb", e.id, "")
	expect(t, c.post("/api/admin/backup/bucket/preview", body), 403, "admin_required")
	expect(t, c.post("/api/admin/backup/bucket/restore", body), 403, "admin_required")
}

// Groups, the allowlist and the primary connection settings are super-admin
// only; old group names are migrated where they are read.
func TestClusterAdminGroupsAndSettings(t *testing.T) {
	e, sup := newSettingsEnvRBAC(t, true, nil, fake.NewSimpleClientset())
	e.addUser("pat")
	if _, err := e.app.Clusters.SetAccess(context.Background(), clusters.DefaultID, []clusters.AccessEntry{{Subject: clusters.SubjectUser, Name: "pat", Role: clusters.RoleClusterAdmin, Namespaces: []string{}}}); err != nil {
		t.Fatal(err)
	}
	pat := e.client()
	pat.enroll("pat")
	expect(t, pat.post(groupsPath, `{"name":"mine","role":"view"}`), 403, "admin_required")
	expect(t, put(pat, `{"values":{"groups":"k9w:super-admin,k9w:viewer,extra"}}`), 403, "admin_required")
	expect(t, put(pat, `{"values":{"context":"other"}}`), 403, "admin_required")
	if sup.restarts() != 0 {
		t.Fatal("restarted")
	}
	root := adminClient(t, e)
	// The allowlist must keep k9w:super-admin.
	expect(t, put(root, `{"values":{"groups":"k9w:viewer,k9w:editor"}}`), 409, "groups_admin")
}

// Old installs: k9w:admin members are super-admins, k9w:app-admin members lose
// the role and keep their rows.
func TestUpgradeMigratesAdminGroups(t *testing.T) {
	e, _ := newSettingsEnv(t, true, func(context.Context, *config.Config) error { return nil })
	e.addUser("old", "k9w:admin", "k9w:viewer")
	e.addUser("app", "k9w:app-admin")
	if _, err := e.app.Clusters.SetAccess(context.Background(), clusters.DefaultID, []clusters.AccessEntry{{Subject: clusters.SubjectUser, Name: "app", Role: clusters.RoleViewer, Namespaces: []string{"dev"}}}); err != nil {
		t.Fatal(err)
	}
	u, err := e.users.Get(context.Background(), "old")
	if err != nil || !slices.Equal(u.Groups, []string{"k9w:super-admin", "k9w:viewer"}) {
		t.Fatalf("old: %v %v", u.Groups, err)
	}
	if u, _ := e.users.Get(context.Background(), "app"); len(u.Groups) != 0 {
		t.Fatalf("app keeps %v", u.Groups)
	}
	old, app := e.client(), e.client()
	old.enroll("old")
	app.enroll("app")
	expect(t, old.do("GET", "/api/admin/settings", ""), 200, "")
	expect(t, app.do("GET", "/api/admin/users", ""), 403, "admin_required")
	if r := app.me(); r.status != 200 || r.json()["noAccess"] == true {
		t.Fatalf("app lost its row: %s", r.body)
	}
}

// linkToken is the token of an enrollment link in JSON ({url, expiresAt}).
func linkToken(t *testing.T, v any) string {
	t.Helper()
	m, _ := v.(map[string]any)
	url, _ := m["url"].(string)
	_, token, ok := strings.Cut(url, "/#enroll=")
	if !ok || token == "" {
		t.Fatalf("no link in %v", v)
	}
	return token
}

// D4 of the authorization test: a k9w cluster admin may not add or change a row
// that names an administrator (a super-admin, or a k9w cluster admin of any
// cluster: the accounts its users list hides), 403 access_names_administrator;
// such a row a super-admin saved stays when the cluster admin sends it back
// unchanged, and may be removed.
func TestClusterAdminMayNotNameAdministrators(t *testing.T) {
	e, root, pat := scopedEnv(t)
	prod := clustersPath + "/prod"
	self := row("user", "pat", "cluster-admin", "")
	bob := row("user", "bob", "viewer", `"dev"`)
	e.addUser("dana")
	// dana is the cluster admin of the primary cluster.
	expect(t, root.do("PUT", clustersPath+"/default", table(row("user", "carol", "editor", `"dev"`), row("user", "dana", "cluster-admin", ""))), 200, "")

	for what, body := range map[string]string{
		"a super-admin":                   table(self, bob, row("user", "root", "viewer", `"dev"`)),
		"another cluster's cluster admin": table(self, bob, row("user", "dana", "viewer", `"dev"`)),
		"itself, in a namespace":          table(self, bob, row("user", "pat", "editor", `"dev"`)),
	} {
		if r := pat.do("PUT", prod, body); r.status != 403 || r.code() != "access_names_administrator" {
			t.Errorf("%s: %d %s", what, r.status, r.body)
		}
	}
	if got, _ := e.app.Clusters.Access("prod"); len(got) != 2 {
		t.Fatalf("the table changed: %+v", got)
	}
	// An ordinary account is still fine.
	expect(t, pat.do("PUT", prod, table(self, bob, row("user", "carol", "viewer", `"dev"`))), 200, "")

	// A super-admin saved a row for root: the cluster admin keeps it as it is
	// (namespaces in another order count as unchanged) while it changes others.
	expect(t, root.do("PUT", prod, table(self, bob, row("user", "root", "viewer", `"dev","qa"`))), 200, "")
	expect(t, pat.do("PUT", prod, table(self, row("user", "bob", "editor", `"dev"`), row("user", "root", "viewer", `"qa","dev"`))), 200, "")
	// Changing it is refused; removing it is not.
	expect(t, pat.do("PUT", prod, table(self, bob, row("user", "root", "editor", `"dev","qa"`))), 403, "access_names_administrator")
	expect(t, pat.do("PUT", prod, table(self, bob)), 200, "")
}
