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
	// ops has a custom row, more than a viewer's: sessions ended, and both get a
	// new enrollment link (bob had only viewer, amy rights a cluster admin could
	// have given).
	added := epoch("bob")
	if added <= before {
		t.Fatal("epoch not bumped")
	}
	if p, _ := r.json()["promoted"].([]any); len(p) != 2 {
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

// groupViewEnv is a snapshot of the bindings in cs, with the primary cluster's
// access table mapping a group to the groups k9w impersonates for it.
func groupViewEnv(t *testing.T, table []clusters.AccessEntry, allowed []string, objs ...runtime.Object) *snapshot {
	t.Helper()
	sn := &snapshot{bindings: map[string][]bindingView{}, members: map[string][]string{},
		primary: func(g string) []string { return clusters.Compute(table, "", []string{g}, allowed).Groups }}
	if err := (&groupsAPI{}).collect(context.Background(), fake.NewSimpleClientset(objs...), sn); err != nil {
		t.Fatal(err)
	}
	return sn
}

func crb(name, role string, groups ...string) *rbacv1.ClusterRoleBinding {
	b := &rbacv1.ClusterRoleBinding{ObjectMeta: metav1.ObjectMeta{Name: name}, RoleRef: rbacv1.RoleRef{Kind: "ClusterRole", Name: role}}
	for _, g := range groups {
		b.Subjects = append(b.Subjects, rbacv1.Subject{Kind: rbacv1.GroupKind, Name: g})
	}
	return b
}

// The group view describes what k9w impersonates on the primary cluster, never
// the bindings of the group's own name alone: k9w:super-admin without a row of
// its own is admin on all namespaces, impersonated as k9w:admin.
func TestGroupViewSuperAdminThroughAdminBinding(t *testing.T) {
	allowed := []string{"k9w:viewer", "k9w:editor", "k9w:super-admin"}
	table := []clusters.AccessEntry{{Subject: clusters.SubjectGroup, Name: "k9w:viewer", Role: clusters.RoleViewer, Namespaces: []string{}}}
	sn := groupViewEnv(t, table, allowed, crb("k9w-admin", "cluster-admin", "k9w:admin"))
	v := sn.view("k9w:super-admin")
	if !slices.Equal(v.Impersonates, []string{"k9w:admin"}) {
		t.Fatalf("impersonates %v", v.Impersonates)
	}
	if len(v.Bindings) != 1 || v.Bindings[0].Name != "k9w-admin" || v.Bindings[0].Role != "cluster-admin" || v.Bindings[0].Subject != "k9w:admin" {
		t.Fatalf("bindings %+v", v.Bindings)
	}
	// k9w:viewer is in the table, but nothing binds k9w:viewer: no binding.
	if v := sn.view("k9w:viewer"); !slices.Equal(v.Impersonates, []string{"k9w:viewer"}) || len(v.Bindings) != 0 {
		t.Fatalf("%+v", v)
	}
}

// A custom group with a namespace row gets the bindings of k9w:ns:<ns>:<role>,
// plus any binding that names the group itself.
func TestGroupViewCustomGroupNamespaceRow(t *testing.T) {
	allowed := []string{"k9w:viewer", "k9w:editor", "k9w:super-admin", "team"}
	table := []clusters.AccessEntry{{Subject: clusters.SubjectGroup, Name: "team", Role: clusters.RoleEditor, Namespaces: []string{"team-a"}}}
	rb := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "k9w-access-team-a-editor", Namespace: "team-a"},
		RoleRef:    rbacv1.RoleRef{Kind: "ClusterRole", Name: clusters.EditRoleName},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.GroupKind, Name: "k9w:ns:team-a:editor"}},
	}
	// The group's own name, bound directly (a group made before the access tables).
	own := &rbacv1.RoleBinding{
		ObjectMeta: metav1.ObjectMeta{Name: "k9w-group-team", Namespace: "team-b", Labels: map[string]string{labelManagedBy: managedByValue}},
		RoleRef:    rbacv1.RoleRef{Kind: "ClusterRole", Name: "view"},
		Subjects:   []rbacv1.Subject{{Kind: rbacv1.GroupKind, Name: "team"}},
	}
	// Another namespace's role group is not the team's.
	other := crb("unrelated", "view", "k9w:ns:team-c:viewer")
	sn := groupViewEnv(t, table, allowed, rb, own, other)
	v := sn.view("team")
	if !slices.Equal(v.Impersonates, []string{"k9w:ns:team-a:editor"}) {
		t.Fatalf("impersonates %v", v.Impersonates)
	}
	if len(v.Bindings) != 2 {
		t.Fatalf("bindings %+v", v.Bindings)
	}
	if b := v.Bindings[0]; b.Namespace != "team-a" || b.Role != clusters.EditRoleName || b.Subject != "k9w:ns:team-a:editor" || b.Managed {
		t.Fatalf("%+v", b)
	}
	if b := v.Bindings[1]; b.Namespace != "team-b" || b.Subject != "team" || !b.Managed {
		t.Fatalf("%+v", b)
	}
}

// A group the table gives nothing, with no binding of its own: no binding.
// One the table gives a role whose group nothing binds: no binding either.
func TestGroupViewUnboundGroup(t *testing.T) {
	allowed := []string{"k9w:viewer", "k9w:editor", "k9w:super-admin", "ops", "qa"}
	table := []clusters.AccessEntry{{Subject: clusters.SubjectGroup, Name: "qa", Role: clusters.RoleViewer, Namespaces: []string{"qa"}}}
	sn := groupViewEnv(t, table, allowed, crb("k9w-admin", "cluster-admin", "k9w:admin"))
	if v := sn.view("ops"); len(v.Impersonates) != 0 || len(v.Bindings) != 0 || v.Impersonates == nil || v.Bindings == nil {
		t.Fatalf("%+v", v)
	}
	if v := sn.view("qa"); !slices.Equal(v.Impersonates, []string{"k9w:ns:qa:viewer"}) || len(v.Bindings) != 0 {
		t.Fatalf("%+v", v)
	}
	// Without a primary table (nil), the group stands for itself.
	sn.primary = nil
	if v := sn.view("k9w:admin"); !slices.Equal(v.Impersonates, []string{"k9w:admin"}) || len(v.Bindings) != 1 {
		t.Fatalf("%+v", v)
	}
}

// Through the API: the server's primary table has no k9w:super-admin row, so
// the group shows the binding of k9w:admin.
func TestGroupsListSuperAdminSeesAdminBinding(t *testing.T) {
	cs := fake.NewSimpleClientset(crb("k9w-admin", "cluster-admin", "k9w:admin"))
	e, _ := newSettingsEnvRBAC(t, true, nil, cs)
	c := adminClient(t, e)
	g := groupEntry(t, c.do(http.MethodGet, groupsPath, ""), "k9w:super-admin")
	if !slices.Equal(strs(g["impersonates"]), []string{"k9w:admin"}) {
		t.Fatalf("%v", g)
	}
	bs := g["bindings"].([]any)
	if len(bs) != 1 || bs[0].(map[string]any)["subject"] != "k9w:admin" {
		t.Fatalf("%v", g)
	}
}
