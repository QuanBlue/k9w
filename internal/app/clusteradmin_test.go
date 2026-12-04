package app

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"k8s.io/client-go/kubernetes/fake"
)

// A k9w:app-admin cannot become, or take over, an account with cluster-admin
// rights through the group members either; the access tables of the running
// server say who has them.
func TestAppAdminGroupMembers(t *testing.T) {
	e, _ := newSettingsEnvRBAC(t, true, nil, fake.NewSimpleClientset())
	e.addUser("root", "k9w:admin", "k9w:viewer")
	e.addUser("bob", "k9w:viewer")
	e.addUser("pat", "k9w:app-admin")
	if _, err := e.app.Clusters.SetAccess(context.Background(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectGroup, Name: "k9w:editor", Role: clusters.RoleEditor},
	}); err != nil {
		t.Fatal(err)
	}
	c := e.client()
	c.enroll("pat")

	for _, tc := range [][2]string{
		{"k9w:admin", `{"add":["bob"]}`},
		{"k9w:admin", `{"remove":["root"]}`},
		{"k9w:viewer", `{"remove":["root"]}`},
		{"k9w:app-admin", `{"add":["root"]}`},
		{"k9w:editor", `{"add":["bob"]}`},
		// One refused name refuses the whole call.
		{"k9w:app-admin", `{"add":["bob","root"]}`},
	} {
		expect(t, c.post(groupPath(tc[0], "/members"), tc[1]), 403, "cluster_admin_required")
	}
	for name, want := range map[string][]string{"root": {"k9w:admin", "k9w:viewer"}, "bob": {"k9w:viewer"}} {
		if u, err := e.users.Get(context.Background(), name); err != nil || !slices.Equal(u.Groups, want) {
			t.Fatalf("%s: %v %v", name, u.Groups, err)
		}
	}
	if a := e.audit.String(); !strings.Contains(a, "reason=cluster_admin_required") {
		t.Fatalf("no audit line: %s", a)
	}
	expect(t, c.post(groupPath("k9w:app-admin", "/members"), `{"add":["bob"]}`), 200, "")
	r := c.do(http.MethodGet, "/api/admin/users", "")
	if got := strs(r.json()["lockedGroups"]); !slices.Equal(got, []string{"k9w:admin", "k9w:editor"}) {
		t.Fatalf("lockedGroups %v", got)
	}
}

// A backup holds every account and the signing keys: only k9w:admin may take
// one out or put one back.
func TestAppAdminBackupRefused(t *testing.T) {
	e, _ := newBackupEnv(t, 0)
	e.addUser("pat", "k9w:app-admin")
	c := e.client()
	c.enroll("pat")
	expect(t, c.exportBackup(false), 403, "cluster_admin_required")
	expect(t, c.upload("/api/admin/backup/preview", [2]string{"passphrase", backupPass}, [2]string{"file", "x"}), 403, "cluster_admin_required")
	expect(t, c.post("/api/admin/backup/restore", `{"token":"x","confirm":"restore"}`), 403, "cluster_admin_required")
	for _, action := range []string{"backup_export", "backup_preview", "backup_restore"} {
		if !strings.Contains(e.audit.String(), `"`+action+`"`) {
			t.Fatalf("no %s audit line", action)
		}
	}
	if r := c.do(http.MethodGet, "/api/admin/backup", ""); r.status != 200 {
		t.Fatalf("info: %d %s", r.status, r.body)
	}
}

func TestAppAdminBucketRestoreRefused(t *testing.T) {
	e := newBucketEnv(t, true)
	e.addUser("pat", "k9w:app-admin")
	c := e.client()
	c.enroll("pat")
	body := identityBody("k9w/k9w-backup-20261201-000000.k9wb", e.id, "")
	expect(t, c.post("/api/admin/backup/bucket/preview", body), 403, "cluster_admin_required")
	expect(t, c.post("/api/admin/backup/bucket/restore", body), 403, "cluster_admin_required")
}

// A k9w:app-admin cannot grant cluster-admin rights through an access table, on
// any cluster; k9w:admin can.
func TestAppAdminAccessRows(t *testing.T) {
	e := newEnv(t)
	e.addUser("root", "k9w:admin")
	e.addUser("pat", "k9w:app-admin")
	if _, err := e.app.Clusters.SetAccess(context.Background(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "amy", Role: clusters.RoleEditor},
	}); err != nil {
		t.Fatal(err)
	}
	root, pat := e.client(), e.client()
	root.enroll("root")
	pat.enroll("pat")
	remote := newFakeKube(t)
	const kept = `{"subject":"user","name":"amy","role":"editor","namespaces":[]}`
	row := func(subject, name, role, ns string) string {
		return `{"subject":"` + subject + `","name":"` + name + `","role":"` + role + `","namespaces":[` + ns + `]}`
	}
	table := func(rows ...string) string { return `{"access":[` + strings.Join(rows, ",") + `]}` }
	def := clustersPath + "/default"

	for what, body := range map[string]string{
		"itself admin":      table(kept, row("user", "pat", "admin", "")),
		"itself editor":     table(kept, row("user", "pat", "editor", "")),
		"kube-system":       table(kept, row("user", "pat", "editor", `"kube-system"`)),
		"its group":         table(kept, row("group", "k9w:app-admin", "admin", "")),
		"remove a row":      table(),
		"change a row":      table(row("user", "amy", "admin", "")),
		"lower k9w:admin":   table(kept, row("group", "k9w:admin", "viewer", "")),
		"the old field":     `{"allowedGroups":["k9w:editor"]}`,
		"beside a safe row": table(kept, row("group", "k9w:viewer", "viewer", ""), row("user", "bob", "admin", "")),
	} {
		if r := pat.do("PUT", def, body); r.status != 403 || r.code() != "cluster_admin_required" {
			t.Errorf("%s: %d %s", what, r.status, r.body)
		}
	}
	if got, _ := e.app.Clusters.Access(clusters.DefaultID); len(got) != 1 || got[0].Name != "amy" || got[0].Role != clusters.RoleEditor {
		t.Fatalf("the table changed: %+v", got)
	}
	// Rows without those rights are the app administrator's to change.
	expect(t, pat.do("PUT", def, table(kept, row("user", "pat", "viewer", ""), row("user", "bob", "admin", `"dev"`))), 200, "")

	// A new cluster, and a stored one.
	expect(t, pat.post(clustersPath, addBody("mine", remote.srv.URL, `,"access":[`+row("user", "pat", "admin", "")+`]`)), 403, "cluster_admin_required")
	expect(t, pat.post(clustersPath, addBody("prod", remote.srv.URL, "")), 201, "")
	expect(t, pat.do("PUT", clustersPath+"/prod", table(row("user", "pat", "admin", ""))), 403, "cluster_admin_required")
	expect(t, pat.do("PUT", clustersPath+"/prod", `{"displayName":"Production"}`), 200, "")
	expect(t, root.do("PUT", clustersPath+"/prod", table(row("user", "amy", "admin", ""))), 200, "")
	expect(t, pat.do("DELETE", clustersPath+"/prod", ""), 403, "cluster_admin_required")
	expect(t, root.do("DELETE", clustersPath+"/prod", ""), 204, "")
	expect(t, pat.post(clustersPath, addBody("temp", remote.srv.URL, "")), 201, "")
	expect(t, pat.do("DELETE", clustersPath+"/temp", ""), 204, "")
	expect(t, root.do("PUT", def, table(row("user", "pat", "admin", ""))), 200, "")

	if a := e.audit.String(); !strings.Contains(a, "cluster_access_update") || !strings.Contains(a, "reason=cluster_admin_required") {
		t.Fatalf("no audit line: %s", a)
	}
}

// Creating a group gives it a custom row, deleting one takes its rows, and the
// allowlist decides which custom rows count: all for k9w:admin.
func TestAppAdminGroupsAndAllowlist(t *testing.T) {
	e, sup := newSettingsEnvRBAC(t, true, nil, fake.NewSimpleClientset())
	e.addUser("pat", "k9w:app-admin")
	root := adminClient(t, e)
	pat := e.client()
	pat.enroll("pat")
	expect(t, root.post(groupsPath, `{"name":"ops","role":"view"}`), 201, "")
	expect(t, pat.post(groupsPath, `{"name":"mine","role":"view"}`), 403, "cluster_admin_required")
	expect(t, pat.do(http.MethodDelete, groupPath("ops", ""), ""), 403, "cluster_admin_required")
	expect(t, put(pat, `{"values":{"groups":"k9w:admin,k9w:viewer,k9w:editor,k9w:app-admin,extra"}}`), 403, "cluster_admin_required")
	if sup.restarts() != 0 {
		t.Fatal("restarted")
	}
	for _, action := range []string{"group_create", "group_delete", "settings_change"} {
		if !slices.ContainsFunc(strings.Split(e.audit.String(), "\n"), func(l string) bool {
			return strings.Contains(l, `"`+action+`"`) && strings.Contains(l, "denied") && strings.Contains(l, "reason=cluster_admin_required")
		}) {
			t.Errorf("no denied %s audit line", action)
		}
	}
	// Other settings stay the app administrator's.
	expect(t, put(pat, `{"values":{"log-level":"debug"}}`), 202, "")
	expect(t, root.do(http.MethodDelete, groupPath("ops", ""), ""), 204, "")
}
