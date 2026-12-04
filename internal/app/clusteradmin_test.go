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
