package app

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

const groupsPath = "/api/admin/groups"

func groupPath(name, suffix string) string {
	return groupsPath + "/" + url.PathEscape(name) + suffix
}

func groupEntry(t *testing.T, r resp, name string) map[string]any {
	t.Helper()
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	gs, _ := r.json()["groups"].([]any)
	for _, g := range gs {
		if m := g.(map[string]any); m["name"] == name {
			return m
		}
	}
	t.Fatalf("group %s not listed: %s", name, r.body)
	return nil
}

func strs(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestGroupsCreateClusterWide(t *testing.T) {
	cs := fake.NewSimpleClientset()
	e, sup := newSettingsEnvRBAC(t, true, nil, cs)
	c := adminClient(t, e)

	r := c.post(groupsPath, `{"name":"team-a:dev","role":"edit"}`)
	if r.status != 201 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if m := r.json(); m["name"] != "team-a:dev" || m["builtin"] != false || len(m["bindings"].([]any)) != 1 {
		t.Fatalf("entry %s", r.body)
	}
	b, err := cs.RbacV1().ClusterRoleBindings().Get(context.Background(), "k9w-group-team-a-dev", metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	// assess-1 authz-10: "edit" is the Secret-free k9w-edit, which k9w creates.
	if cr, err := cs.RbacV1().ClusterRoles().Get(context.Background(), "k9w-edit", metav1.GetOptions{}); err != nil || slices.ContainsFunc(cr.Rules, func(r rbacv1.PolicyRule) bool { return slices.Contains(r.Resources, "secrets") }) {
		t.Fatalf("k9w-edit: %+v %v", cr, err)
	}
	if b.RoleRef.Kind != "ClusterRole" || b.RoleRef.Name != "k9w-edit" || len(b.Subjects) != 1 || b.Subjects[0].Kind != "Group" || b.Subjects[0].Name != "team-a:dev" ||
		b.Labels["app.kubernetes.io/managed-by"] != "k9w" || b.Labels["k9w.io/group"] != "team-a-dev" || b.Annotations["k9w.io/group"] != "team-a:dev" {
		t.Fatalf("binding %+v", b)
	}
	// Persisted as the web value of the groups setting, without a restart.
	f, err := sup.st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Values["groups"]; !strings.Contains(got, "team-a:dev") || !strings.Contains(got, "k9w:super-admin") {
		t.Fatalf("groups setting %q", got)
	}
	if sup.restarts() != 0 {
		t.Fatal("the groups API must not restart the server")
	}
	if !strings.Contains(e.audit.String(), `"group_create"`) {
		t.Fatalf("no audit: %s", e.audit.String())
	}
	// The settings page shows the live value.
	rows := c.do(http.MethodGet, "/api/admin/settings", "").json()["settings"].([]any)
	for _, row := range rows {
		if m := row.(map[string]any); m["key"] == "groups" && !strings.Contains(m["value"].(string), "team-a:dev") {
			t.Fatalf("settings row %v", m)
		}
	}

	expect(t, c.post(groupsPath, `{"name":"team-a:dev","role":"view"}`), 409, "group_exists")
	expect(t, c.post(groupsPath, `{"name":"k9w:editor","role":"view"}`), 409, "group_exists")
	expect(t, c.post(groupsPath, `{"name":"Bad Name","role":"view"}`), 400, "invalid_group")
	expect(t, c.post(groupsPath, `{"name":"system:masters","role":"view"}`), 400, "invalid_group")
	expect(t, c.post(groupsPath, `{"name":"ok","role":"root"}`), 400, "invalid_role")
	expect(t, c.post(groupsPath, `{"name":"ok","role":"view","namespaces":["Bad_NS"]}`), 400, "invalid_namespace")
}

func TestGroupsCreateNamespacedAndRollback(t *testing.T) {
	cs := fake.NewSimpleClientset()
	e, sup := newSettingsEnvRBAC(t, true, nil, cs)
	c := adminClient(t, e)

	r := c.post(groupsPath, `{"name":"team-b","role":"view","namespaces":["ns1","ns2"]}`)
	if r.status != 201 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	for _, ns := range []string{"ns1", "ns2"} {
		b, err := cs.RbacV1().RoleBindings(ns).Get(context.Background(), "k9w-group-team-b", metav1.GetOptions{})
		if err != nil || b.RoleRef.Name != "view" || b.Subjects[0].Name != "team-b" {
			t.Fatalf("%s: %v %+v", ns, err, b)
		}
	}
	if crbs, _ := cs.RbacV1().ClusterRoleBindings().List(context.Background(), metav1.ListOptions{}); len(crbs.Items) != 0 {
		t.Fatal("a cluster binding for a namespaced group")
	}

	// The second namespace does not exist: nothing stays behind.
	cs.PrependReactor("create", "rolebindings", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetNamespace() == "gone" {
			return true, nil, apierrors.NewNotFound(schema.GroupResource{Resource: "namespaces"}, "gone")
		}
		return false, nil, nil
	})
	expect(t, c.post(groupsPath, `{"name":"team-c","role":"edit","namespaces":["alpha","gone"]}`), 400, "namespace_not_found")
	if rbs, _ := cs.RbacV1().RoleBindings("").List(context.Background(), metav1.ListOptions{}); len(rbs.Items) != 2 {
		t.Fatalf("rollback left %d bindings", len(rbs.Items))
	}
	f, _ := sup.st.Load()
	if strings.Contains(f.Values["groups"], "team-c") {
		t.Fatal("allowlist changed after a failure")
	}

	// A failure that is not NotFound is 502 rbac_failed, also rolled back.
	cs.PrependReactor("create", "rolebindings", func(a k8stesting.Action) (bool, runtime.Object, error) {
		if a.GetNamespace() == "beta" {
			return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "rolebindings"}, "x", errors.New("no"))
		}
		return false, nil, nil
	})
	expect(t, c.post(groupsPath, `{"name":"team-d","role":"edit","namespaces":["alpha","beta"]}`), 502, "rbac_failed")
	if rbs, _ := cs.RbacV1().RoleBindings("").List(context.Background(), metav1.ListOptions{}); len(rbs.Items) != 2 {
		t.Fatalf("rollback left %d bindings", len(rbs.Items))
	}
	r = c.do(http.MethodGet, groupsPath, "")
	for _, g := range r.json()["groups"].([]any) {
		if n := g.(map[string]any)["name"]; n == "team-c" || n == "team-d" {
			t.Fatalf("%v is allowlisted", n)
		}
	}
}

func TestGroupsListBindingsAndRBACError(t *testing.T) {
	cs := fake.NewSimpleClientset(&rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "k9w-e2e-editor"},
		RoleRef:    rbacv1.RoleRef{Kind: "ClusterRole", Name: "edit"},
		Subjects:   []rbacv1.Subject{{Kind: "Group", Name: "k9w:editor"}, {Kind: "User", Name: "k9w:editor"}},
	})
	e, _ := newSettingsEnvRBAC(t, true, nil, cs)
	c := adminClient(t, e)
	e.addUser("bob", "k9w:editor", "k9w:viewer")
	e.addUser("amy", "k9w:editor")

	g := groupEntry(t, c.do(http.MethodGet, groupsPath, ""), "k9w:editor")
	if g["builtin"] != true || g["rbacError"] != "" {
		t.Fatalf("%v", g)
	}
	if m := strs(g["members"]); len(m) != 2 || m[0] != "amy" || m[1] != "bob" {
		t.Fatalf("members %v", m)
	}
	bs := g["bindings"].([]any)
	if len(bs) != 1 {
		t.Fatalf("bindings %v", bs)
	}
	if b := bs[0].(map[string]any); b["kind"] != "ClusterRoleBinding" || b["name"] != "k9w-e2e-editor" || b["role"] != "edit" || b["namespace"] != "" || b["managed"] != false {
		t.Fatalf("binding %v", b)
	}
	if g := groupEntry(t, c.do(http.MethodGet, groupsPath, ""), "k9w:viewer"); len(g["bindings"].([]any)) != 0 {
		t.Fatalf("%v", g)
	}

	cs.PrependReactor("list", "clusterrolebindings", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "clusterrolebindings"}, "", errors.New("denied"))
	})
	g = groupEntry(t, c.do(http.MethodGet, groupsPath, ""), "k9w:editor")
	if re := g["rbacError"].(string); !strings.Contains(re, "may not manage") || strings.Contains(re, "denied") || len(g["bindings"].([]any)) != 0 || len(strs(g["members"])) != 2 {
		t.Fatalf("%v", g)
	}
}

func TestGroupsDelete(t *testing.T) {
	cs := fake.NewSimpleClientset(&rbacv1.ClusterRoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "unrelated"},
		RoleRef:    rbacv1.RoleRef{Kind: "ClusterRole", Name: "view"},
		Subjects:   []rbacv1.Subject{{Kind: "Group", Name: "team-a"}},
	})
	e, sup := newSettingsEnvRBAC(t, true, nil, cs)
	c := adminClient(t, e)
	e.addUser("bob", "k9w:viewer")
	expect(t, c.post(groupsPath, `{"name":"team-a","role":"edit","namespaces":["ns1"]}`), 201, "")
	expect(t, c.post(groupPath("team-a", "/members"), `{"add":["bob"]}`), 200, "")

	expect(t, c.do(http.MethodDelete, groupPath("k9w:super-admin", ""), ""), 409, "group_builtin")
	r := c.do(http.MethodDelete, groupPath("team-a", ""), "")
	expect(t, r, 409, "group_in_use")
	if !strings.Contains(string(r.body), "bob") {
		t.Fatalf("message lacks the members: %s", r.body)
	}
	expect(t, c.do(http.MethodDelete, groupPath("nope", ""), ""), 404, "group_not_found")

	expect(t, c.post(groupPath("team-a", "/members"), `{"remove":["bob"]}`), 200, "")
	if r := c.do(http.MethodDelete, groupPath("team-a", ""), ""); r.status != 204 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if rbs, _ := cs.RbacV1().RoleBindings("").List(context.Background(), metav1.ListOptions{}); len(rbs.Items) != 0 {
		t.Fatalf("managed bindings left: %d", len(rbs.Items))
	}
	if _, err := cs.RbacV1().ClusterRoleBindings().Get(context.Background(), "unrelated", metav1.GetOptions{}); err != nil {
		t.Fatalf("an unmanaged binding was removed: %v", err)
	}
	f, _ := sup.st.Load()
	if strings.Contains(f.Values["groups"], "team-a") {
		t.Fatalf("groups setting %q", f.Values["groups"])
	}
	if !strings.Contains(e.audit.String(), `"group_delete"`) || sup.restarts() != 0 {
		t.Fatal("audit or restart")
	}
}

func TestGroupsMembers(t *testing.T) {
	e, _ := newSettingsEnvRBAC(t, true, nil, fake.NewSimpleClientset())
	c := adminClient(t, e)
	e.addUser("bob", "k9w:viewer")
	// amy has nothing but an editor row in dev: a k9w cluster admin could hold
	// her link.
	e.addUser("amy")
	if _, err := e.app.Clusters.SetAccess(context.Background(), clusters.DefaultID, append(defaultRows(t, e), clusters.AccessEntry{Subject: clusters.SubjectUser, Name: "amy", Role: clusters.RoleEditor, Namespaces: []string{"dev"}})); err != nil {
		t.Fatal(err)
	}
	expect(t, c.post(groupsPath, `{"name":"ops","role":"view"}`), 201, "")

	epoch := func(n string) int64 {
		u, err := e.users.Get(context.Background(), n)
		if err != nil {
			t.Fatal(err)
		}
		return int64(u.SessionEpoch)
	}
	before := epoch("bob")
	r := c.post(groupPath("ops", "/members"), `{"add":["bob","amy"]}`)
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	g := r.json()["group"].(map[string]any)
	if m := strs(g["members"]); len(m) != 2 {
		t.Fatalf("%v", m)
	}
	// ops has a custom row: sessions ended, and amy, whose rights a cluster admin
	// could have given before, gets a new enrollment link (bob's viewer group
	// already was a right only a super-admin gives).
	added := epoch("bob")
	if added <= before {
		t.Fatal("epoch not bumped")
	}
	if p, _ := r.json()["promoted"].([]any); len(p) != 1 || p[0].(map[string]any)["username"] != "amy" {
		t.Fatalf("promoted: %s", r.body)
	}
	u, _ := e.users.Get(context.Background(), "bob")
	if len(u.Groups) != 2 {
		t.Fatalf("%v", u.Groups)
	}
	if !strings.Contains(e.audit.String(), `"user_groups"`) {
		t.Fatal("no audit")
	}
	// Adding again changes nothing.
	r = c.post(groupPath("ops", "/members"), `{"add":["bob"]}`)
	if r.status != 200 || epoch("bob") != added {
		t.Fatalf("%d, epoch %d", r.status, epoch("bob"))
	}

	expect(t, c.post(groupPath("ops", "/members"), `{"add":["ghost"]}`), 404, "user_not_found")
	expect(t, c.post(groupPath("ops", "/members"), `{"add":["root"]}`), 409, "self_change")
	expect(t, c.post(groupPath("nope", "/members"), `{"add":["bob"]}`), 404, "group_not_found")
	// The viewer group is bob's other group: removing ops is fine, then viewer is his last.
	expect(t, c.post(groupPath("ops", "/members"), `{"remove":["bob"]}`), 200, "")
	expect(t, c.post(groupPath("k9w:viewer", "/members"), `{"remove":["bob"]}`), 409, "last_group")
	// A bad name in the list changes nothing.
	expect(t, c.post(groupPath("ops", "/members"), `{"add":["bob","ghost"]}`), 404, "user_not_found")
	u, _ = e.users.Get(context.Background(), "bob")
	if len(u.Groups) != 1 {
		t.Fatalf("partial change: %v", u.Groups)
	}
}

func TestGroupsLiveAllowlist(t *testing.T) {
	e, sup := newSettingsEnvRBAC(t, true, nil, fake.NewSimpleClientset())
	c := adminClient(t, e)
	e.addUser("bob", "k9w:viewer")
	// Before: no such group.
	e.update("bob", func(u *store.User) { u.Groups = []string{"live-g"} })
	e.expire()
	expect(t, e.client().login("bob", testPassword), 403, "forbidden")

	expect(t, c.post(groupsPath, `{"name":"live-g","role":"view"}`), 201, "")
	e.expire()
	// The user can sign in and reach the cluster at once.
	b2 := e.client()
	b2.enroll("bob") // login, then 2FA enrolment, both through the group check
	if r := b2.do(http.MethodGet, "/api/namespaces", ""); r.status != 200 {
		t.Fatalf("kube request: %d %s", r.status, r.body)
	}
	if sup.restarts() != 0 {
		t.Fatal("restart")
	}
	// Removing it: the sessions of that group stop working.
	e.update("bob", func(u *store.User) { u.Groups = []string{"k9w:viewer"} })
	expect(t, c.do(http.MethodDelete, groupPath("live-g", ""), ""), 204, "")
	e.update("bob", func(u *store.User) { u.Groups = []string{"live-g"} })
	e.expire()
	expect(t, e.client().login("bob", testPassword), 403, "forbidden")
}

func TestGroupsNeedAdminStepUpAndSettings(t *testing.T) {
	e, _ := newSettingsEnvRBAC(t, true, nil, fake.NewSimpleClientset())
	e.addUser("eve", "k9w:editor")
	c := e.client()
	c.enroll("eve")
	expect(t, c.do(http.MethodGet, groupsPath, ""), 403, "admin_required")
	expect(t, c.post(groupsPath, `{"name":"x","role":"view"}`), 403, "admin_required")

	// Without a settings file the allowlist cannot be saved.
	e2, _ := newSettingsEnvRBAC(t, false, nil, fake.NewSimpleClientset())
	a := adminClient(t, e2)
	expect(t, a.post(groupsPath, `{"name":"x","role":"view"}`), 501, "settings_unavailable")
	if r := a.do(http.MethodGet, groupsPath, ""); r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

// defaultRows is the access table of the primary cluster now.
func defaultRows(t *testing.T, e *env) []clusters.AccessEntry {
	t.Helper()
	rows, err := e.app.Clusters.Access(clusters.DefaultID)
	if err != nil {
		t.Fatal(err)
	}
	return rows
}
