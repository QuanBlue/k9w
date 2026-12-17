package app

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	authv1 "k8s.io/api/authorization/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"
	k8stesting "k8s.io/client-go/testing"
)

// N2: the bindings are made with k9w's own credential, so the acting admin's
// own Kubernetes RBAC (the "bind" verb) is checked first, as that admin.
func TestGroupsCreateNeedsTheBindPermissionOfTheAdmin(t *testing.T) {
	cs := fake.NewSimpleClientset()
	var asked []authv1.ResourceAttributes
	var who atomic.Value
	review := reviewClient(func(a *authv1.ResourceAttributes) bool {
		asked = append(asked, *a)
		// This admin may bind view and edit, and admin only in "dev".
		switch a.Name {
		case "view", "edit":
			return true
		case "admin":
			return a.Namespace == "dev"
		}
		return false
	})
	e, sup := newSettingsEnvDeps(t, true, nil, cs, func(d *Deps) {
		d.AdminRBAC = func(id kube.Identity) (kubernetes.Interface, error) {
			who.Store(id)
			return review, nil
		}
	})
	c := adminClient(t, e)

	// cluster-admin is beyond this admin: refused, nothing created, not allowlisted.
	r := c.post(groupsPath, `{"name":"sneaky","role":"cluster-admin"}`)
	expect(t, r, 403, "bind_forbidden")
	if !strings.Contains(string(r.body), "cluster-admin") {
		t.Fatalf("message: %s", r.body)
	}
	if crbs, _ := cs.RbacV1().ClusterRoleBindings().List(context.Background(), metav1.ListOptions{}); len(crbs.Items) != 0 {
		t.Fatal("a ClusterRoleBinding was created")
	}
	if f, _ := sup.st.Load(); strings.Contains(f.Values["groups"], "sneaky") {
		t.Fatal("allowlisted")
	}
	if !strings.Contains(e.audit.String(), `"group_create"`) {
		t.Fatalf("a refused attempt must be audited: %s", e.audit.String())
	}
	// The review was made as the acting admin, for the bind verb.
	id, _ := who.Load().(kube.Identity)
	if id.Username != "root" || len(id.Groups) == 0 {
		t.Fatalf("reviewed as %+v", id)
	}
	last := asked[len(asked)-1]
	if last.Verb != "bind" || last.Resource != "clusterroles" || last.Group != "rbac.authorization.k8s.io" || last.Name != "cluster-admin" || last.Namespace != "" {
		t.Fatalf("review %+v", last)
	}

	// A role the admin may bind, cluster-wide or in namespaces.
	expect(t, c.post(groupsPath, `{"name":"ok-view","role":"view"}`), 201, "")
	// admin cluster-wide: refused; in "dev" only: allowed; also in "prod": refused, and nothing is left.
	expect(t, c.post(groupsPath, `{"name":"adm","role":"admin"}`), 403, "bind_forbidden")
	expect(t, c.post(groupsPath, `{"name":"adm-ns","role":"admin","namespaces":["dev"]}`), 201, "")
	r = c.post(groupsPath, `{"name":"adm-two","role":"admin","namespaces":["dev","prod"]}`)
	expect(t, r, 403, "bind_forbidden")
	if !strings.Contains(string(r.body), "prod") {
		t.Fatalf("message lacks the namespace: %s", r.body)
	}
	if rbs, _ := cs.RbacV1().RoleBindings("").List(context.Background(), metav1.ListOptions{}); len(rbs.Items) != 1 {
		t.Fatalf("%d role bindings, want only adm-ns", len(rbs.Items))
	}
}

func TestGroupsCreateFailsClosedWhenTheReviewFails(t *testing.T) {
	cs := fake.NewSimpleClientset()
	bad := fake.NewSimpleClientset()
	bad.PrependReactor("create", "selfsubjectaccessreviews", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("secret-detail 10.1.2.3 refused")
	})
	e, _ := newSettingsEnvDeps(t, true, nil, cs, func(d *Deps) {
		d.AdminRBAC = func(kube.Identity) (kubernetes.Interface, error) { return bad, nil }
	})
	c := adminClient(t, e)
	r := c.post(groupsPath, `{"name":"x1","role":"view"}`)
	expect(t, r, 502, "rbac_failed")
	if strings.Contains(string(r.body), "secret-detail") || strings.Contains(string(r.body), "10.1.2.3") {
		t.Fatalf("raw error echoed: %s", r.body)
	}
	if crbs, _ := cs.RbacV1().ClusterRoleBindings().List(context.Background(), metav1.ListOptions{}); len(crbs.Items) != 0 {
		t.Fatal("a binding was created")
	}

	// An identity the factory refuses gets no client either.
	e2, _ := newSettingsEnvDeps(t, true, nil, fake.NewSimpleClientset(), func(d *Deps) {
		d.AdminRBAC = func(kube.Identity) (kubernetes.Interface, error) { return nil, kube.ErrInvalidIdentity }
	})
	expect(t, adminClient(t, e2).post(groupsPath, `{"name":"x2","role":"view"}`), 502, "rbac_failed")
}

// With the real factory the check reaches the API server as the impersonated admin.
func TestGroupsCreateRealFactoryAsksTheAPIServerAsTheAdmin(t *testing.T) {
	cs := fake.NewSimpleClientset()
	e, _ := newSettingsEnvDeps(t, true, nil, cs, func(d *Deps) { d.AdminRBAC = nil })
	c := adminClient(t, e)
	// The fake API server of the harness has no access-review endpoint: the
	// request fails, and the group is not created (it fails closed).
	r := c.post(groupsPath, `{"name":"x3","role":"view"}`)
	if r.status == 201 {
		t.Fatalf("created without a successful review: %s", r.body)
	}
	if crbs, _ := cs.RbacV1().ClusterRoleBindings().List(context.Background(), metav1.ListOptions{}); len(crbs.Items) != 0 {
		t.Fatal("a binding was created")
	}
	want := "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews as k9w:root k9w:admin"
	if !slices.Contains(e.kube.requests(), want) {
		t.Fatalf("no review as the admin; requests: %v %s", e.kube.requests(), r.body)
	}
}

// #1: the Kubernetes error text stays in the log.
func TestGroupsAnswerTheClassOfAKubernetesError(t *testing.T) {
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("create", "clusterrolebindings", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, apierrors.NewForbidden(schema.GroupResource{Resource: "clusterrolebindings"}, "k9w-group-leaky", errors.New("user system:serviceaccount:k9w:k9w cannot create at 10.0.0.1"))
	})
	e, _ := newSettingsEnvRBAC(t, true, nil, cs)
	c := adminClient(t, e)
	r := c.post(groupsPath, `{"name":"leaky","role":"view"}`)
	expect(t, r, 502, "rbac_failed")
	for _, leak := range []string{"serviceaccount", "10.0.0.1", "k9w-group-leaky"} {
		if strings.Contains(string(r.body), leak) {
			t.Fatalf("%q echoed: %s", leak, r.body)
		}
	}
	if !strings.Contains(string(r.body), "may not manage") {
		t.Fatalf("no class: %s", r.body)
	}
}

// #0: a kubeconfig set on the web is read as data first; an exec plugin is
// never run and the error is not echoed.
func TestSettingsRefuseExecKubeconfig(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "ran")
	write := func(name, user string) string {
		p := filepath.Join(dir, name)
		body := "apiVersion: v1\nkind: Config\ncurrent-context: c\n" +
			"clusters:\n- name: cl\n  cluster: {server: \"https://127.0.0.1:1\"}\n" +
			"users:\n- name: u\n  user: " + user + "\n" +
			"- name: plain\n  user: {token: abc}\n" +
			"contexts:\n- name: c\n  context: {cluster: cl, user: u}\n" +
			"- name: p\n  context: {cluster: cl, user: plain}\n"
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	exec := write("exec.yaml", `{exec: {apiVersion: client.authentication.k8s.io/v1, command: /bin/sh, args: [-c, "touch `+marker+`"], interactiveMode: Never}}`)
	prov := write("prov.yaml", `{auth-provider: {name: oidc}}`)
	tok := write("tok.yaml", `{token: abc}`)

	var checks atomic.Int32
	check := func(context.Context, *config.Config) error { checks.Add(1); return nil }
	e, sup := newSettingsEnvDeps(t, true, check, nil, func(d *Deps) { d.KubeconfigPolicy = nil })
	sup.dropArgs("kubeconfig")
	c := adminClient(t, e)

	expect(t, put(c, `{"values":{"kubeconfig":"`+exec+`"}}`), 400, "kubeconfig_refused")
	expect(t, put(c, `{"values":{"kubeconfig":"`+prov+`"}}`), 400, "kubeconfig_refused")
	expect(t, put(c, `{"values":{"kubeconfig":"/nonexistent/kc","context":"c"}}`), 400, "kubeconfig_unusable")
	expect(t, put(c, `{"values":{"kubeconfig":"`+tok+`","context":"nope"}}`), 400, "kubeconfig_unusable")
	// A context of the file that uses an exec plugin is refused too.
	expect(t, put(c, `{"values":{"kubeconfig":"`+exec+`","context":"c"}}`), 400, "kubeconfig_refused")
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the exec plugin ran")
	}
	if checks.Load() != 0 || sup.restarts() != 0 {
		t.Fatalf("checks %d restarts %d", checks.Load(), sup.restarts())
	}
	if f, _ := sup.st.Load(); len(f.Values) != 0 {
		t.Fatalf("saved: %+v", f.Values)
	}

	// A file whose selected context has a plain credential goes on to the reachability check.
	if r := put(c, `{"values":{"kubeconfig":"`+exec+`","context":"p"}}`); r.status != 202 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if checks.Load() != 1 {
		t.Fatalf("checks %d", checks.Load())
	}
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("the exec plugin ran")
	}
}

// #4 and #5: a group created while a settings change is being checked is not
// lost, and the allowlist change and the account calls take the groups lock.
func TestSettingsPutKeepsAGroupCreatedMeanwhile(t *testing.T) {
	var c *client
	var created atomic.Bool
	check := func(context.Context, *config.Config) error {
		// The groups API changes the allowlist between the settings API's read
		// of the file and its write.
		if r := c.post(groupsPath, `{"name":"mid","role":"view"}`); r.status != 201 {
			t.Errorf("create: %d %s", r.status, r.body)
		}
		created.Store(true)
		return nil
	}
	e, sup := newSettingsEnvDeps(t, true, check, fake.NewSimpleClientset(), nil)
	c = adminClient(t, e)
	if r := put(c, `{"values":{"context":"other","log-level":"debug"}}`); r.status != 202 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if !created.Load() {
		t.Fatal("the check did not run")
	}
	f, _ := sup.st.Load()
	if !strings.Contains(f.Values["groups"], "mid") || f.Values["log-level"] != "debug" || f.Values["context"] != "other" {
		t.Fatalf("lost update: %+v", f.Values)
	}
	if p := f.Pending; p == nil || !strings.Contains(p.Previous["groups"], "mid") {
		t.Fatalf("the way back lost the group too: %+v", f.Pending)
	}
}

func TestGroupChangesAndAccountCallsShareALock(t *testing.T) {
	e, _ := newSettingsEnvRBAC(t, true, nil, fake.NewSimpleClientset())
	c := adminClient(t, e)
	e.addUser("bob", "k9w:viewer")
	mu := e.app.Auth.GroupsMu()

	run := func(name string, f func() resp) {
		mu.Lock()
		done := make(chan resp, 1)
		go func() { done <- f() }()
		select {
		case r := <-done:
			mu.Unlock()
			t.Fatalf("%s ran while the groups lock was held: %d %s", name, r.status, r.body)
		case <-time.After(200 * time.Millisecond):
		}
		mu.Unlock()
		select {
		case r := <-done:
			if r.status >= 500 {
				t.Fatalf("%s: %d %s", name, r.status, r.body)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("%s did not finish after the lock was released", name)
		}
	}
	run("create account", func() resp { return c.post("/api/admin/users", `{"username":"zed","groups":["k9w:viewer"]}`) })
	run("patch groups", func() resp { return c.do(http.MethodPatch, "/api/admin/users/bob", `{"groups":["k9w:editor"]}`) })
	run("settings groups", func() resp {
		return put(c, `{"values":{"groups":"k9w:super-admin,k9w:editor,k9w:viewer,extra"}}`)
	})
	run("create group", func() resp { return c.post(groupsPath, `{"name":"lockg","role":"view"}`) })
}

// A user cannot get a group that is no longer allowed, even when the check and
// the write race with a group delete.
func TestAccountCreateRechecksGroupsUnderTheLock(t *testing.T) {
	e, _ := newSettingsEnvRBAC(t, true, nil, fake.NewSimpleClientset())
	c := adminClient(t, e)
	expect(t, c.post(groupsPath, `{"name":"gone","role":"view"}`), 201, "")
	expect(t, c.do(http.MethodDelete, groupPath("gone", ""), ""), 204, "")
	expect(t, c.post("/api/admin/users", `{"username":"late","groups":["gone"]}`), 400, "invalid_groups")
}
