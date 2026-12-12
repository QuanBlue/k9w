package clusters

import (
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"sigs.k8s.io/yaml"

	"github.com/QuanBlue/k9w/internal/store"
)

type doc = map[string]any

// parse splits a manifest into its YAML documents and checks that each is valid.
func parse(t *testing.T, y string) []doc {
	t.Helper()
	var out []doc
	for _, part := range strings.Split(y, "\n---\n") {
		var d doc
		if err := yaml.Unmarshal([]byte(part), &d); err != nil {
			t.Fatalf("invalid YAML: %v\n%s", err, part)
		}
		if len(d) > 0 {
			out = append(out, d)
		}
	}
	return out
}

func find(docs []doc, kind, name string) doc {
	for _, d := range docs {
		if d["kind"] == kind && d["metadata"].(doc)["name"] == name {
			return d
		}
	}
	return nil
}

// wideTable has every role on all namespaces.
var wideTable = []AccessEntry{
	{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}},
	{Subject: SubjectGroup, Name: "k9w:editor", Role: RoleEditor, Namespaces: []string{}},
}

func TestRBACManifest(t *testing.T) {
	y := RBACManifest("k9w:install:t", []string{"k9w:viewer", "k9w:editor", "k9w:admin"}, "", wideTable)
	docs := parse(t, y)

	role := find(docs, "ClusterRole", "k9w-impersonator")
	if role == nil {
		t.Fatalf("no k9w-impersonator:\n%s", y)
	}
	var verbs, groupNames []string
	nodes, metrics := false, false
	for _, r := range role["rules"].([]any) {
		rule := r.(doc)
		res := rule["resources"].([]any)
		for _, v := range rule["verbs"].([]any) {
			if v == "impersonate" {
				verbs = append(verbs, res[0].(string)+":"+v.(string))
			}
		}
		if res[0] == "groups" {
			for _, n := range rule["resourceNames"].([]any) {
				groupNames = append(groupNames, n.(string))
			}
		}
		// assess-1 authz-1: one user, the install's; the extra carries the account.
		if res[0] == "users" {
			if names, _ := rule["resourceNames"].([]any); len(names) != 1 || names[0] != "k9w:install:t" {
				t.Errorf("users are not limited to the install user: %v", rule["resourceNames"])
			}
		}
		if res[0] == "userextras/k9w.io/user" && rule["apiGroups"].([]any)[0] != "authentication.k8s.io" {
			t.Errorf("userextras rule: %v", rule)
		}
		if res[0] == "nodes" {
			if rule["apiGroups"].([]any)[0] == "metrics.k8s.io" {
				metrics = true
			} else {
				nodes = true
			}
			for _, v := range rule["verbs"].([]any) {
				if v != "get" && v != "list" {
					t.Errorf("the monitor may %s nodes", v)
				}
			}
		}
	}
	if strings.Join(verbs, ",") != "users:impersonate,userextras/k9w.io/user:impersonate,groups:impersonate" || !nodes || !metrics {
		t.Errorf("rules: %v nodes=%v metrics=%v", verbs, nodes, metrics)
	}
	if strings.Join(groupNames, ",") != "k9w:admin,k9w:editor,k9w:viewer" {
		t.Errorf("groups: %v", groupNames)
	}

	b := find(docs, "ClusterRoleBinding", "k9w-impersonator")
	sub := b["subjects"].([]any)[0].(doc)
	if sub["kind"] != "ServiceAccount" || sub["name"] != "k9w-remote" || sub["namespace"] != "k9w-system" {
		t.Errorf("placeholder subject: %v", sub)
	}
	if find(docs, "ServiceAccount", "k9w-remote") == nil || find(docs, "Namespace", "k9w-system") == nil {
		t.Error("no ServiceAccount or namespace")
	}

	roleOf := func(binding, group string) string {
		d := find(docs, "ClusterRoleBinding", binding)
		if d == nil {
			t.Fatalf("no %s", binding)
		}
		if g := d["subjects"].([]any)[0].(doc); g["kind"] != "Group" || g["name"] != group {
			t.Errorf("%s: %v", binding, g)
		}
		return d["roleRef"].(doc)["name"].(string)
	}
	if roleOf("k9w-viewer", "k9w:viewer") != "view" || roleOf("k9w-editor-view", "k9w:editor") != "view" || roleOf("k9w-admin", "k9w:admin") != "cluster-admin" {
		t.Error("default bindings")
	}
	edit := find(docs, "ClusterRole", "k9w-edit")
	if edit == nil {
		t.Fatal("no k9w-edit")
	}
	for _, r := range edit["rules"].([]any) {
		for _, res := range r.(doc)["resources"].([]any) {
			if res == "secrets" || res == "serviceaccounts/token" {
				t.Errorf("k9w-edit grants %v", res)
			}
		}
		for _, v := range r.(doc)["verbs"].([]any) {
			if v == "impersonate" || v == "escalate" || v == "bind" {
				t.Errorf("k9w-edit grants %v", v)
			}
		}
	}
	if roleOf("k9w-editor-edit", "k9w:editor") != "k9w-edit" {
		t.Error("editors on all namespaces are not bound to k9w-edit")
	}
	for _, want := range []string{"kubectl -n k9w-system create token k9w-remote", "kubernetes.io/service-account-token", "kubectl apply -f rbac.yaml"} {
		if !strings.Contains(y, want) {
			t.Errorf("the header does not explain %q", want)
		}
	}
}

func TestRBACManifestFollowsTheGroupAllowlist(t *testing.T) {
	// Only the groups k9w may impersonate are named; custom groups have no binding.
	y := RBACManifest("k9w:install:t", []string{"k9w:viewer", "ops", "ops"}, "prod", []AccessEntry{{Subject: SubjectGroup, Name: "k9w:viewer", Role: RoleViewer, Namespaces: []string{}}})
	docs := parse(t, y)
	role := find(docs, "ClusterRole", "k9w-impersonator")
	for _, r := range role["rules"].([]any) {
		if names, ok := r.(doc)["resourceNames"].([]any); ok && r.(doc)["resources"].([]any)[0] == "groups" && len(names) != 2 {
			t.Errorf("resourceNames %v", names)
		}
	}
	if find(docs, "ClusterRole", "k9w-edit") != nil || find(docs, "ClusterRoleBinding", "k9w-editor-edit") != nil || find(docs, "ClusterRoleBinding", "k9w-admin") == nil {
		t.Error("bindings for roles the table does not use, or no binding of the administrators")
	}
	if find(docs, "ClusterRoleBinding", "k9w-viewer") == nil || !strings.Contains(y, "ops") || !strings.Contains(y, "k9w cluster: prod") {
		t.Errorf("\n%s", y)
	}
	// An allowlist with nothing in it is still valid YAML.
	parse(t, RBACManifest("k9w:install:t", nil, "", nil))
	// A hostile group name cannot break out of its string.
	parse(t, RBACManifest("k9w:install:t", []string{"a\"b: c\n- x"}, "", nil))
}

func TestRegistryRBACManifest(t *testing.T) {
	remote := newFakeAPI(t, true)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Groups: StaticGroups{"k9w:viewer", "k9w:admin"}})
	y, err := r.RBACManifest("")
	if err != nil || !strings.Contains(y, "k9w-impersonator") || strings.Contains(y, "k9w-edit") {
		t.Fatalf("%v\n%s", err, y)
	}
	if _, err := r.RBACManifest("nope"); !errors.Is(err, ErrUnknown) {
		t.Fatal(err)
	}
	if _, err := r.Add(t.Context(), Spec{ID: "prod", Server: remote.srv.URL, CAData: remote.ca(), Token: "t"}, true); err != nil {
		t.Fatal(err)
	}
	if y, err = r.RBACManifest("prod"); err != nil || !strings.Contains(y, "k9w cluster: prod") {
		t.Fatalf("%v", err)
	}
	if y, err = r.RBACManifest(DefaultID); err != nil || !strings.Contains(y, "name: k9w-admin\n") || strings.Contains(y, "name: k9w-viewer\n") || !strings.Contains(y, `resourceNames: ["k9w:install:local"]`) {
		t.Fatalf("the primary cluster has a manifest too: %v: %s", err, y)
	}
}

// An editor opens a shell: since Kubernetes 1.30 the exec is a WebSocket upgrade,
// a GET on pods/exec (with create too), and the built-in edit grants that get in
// the rule it shares with Secrets, which k9w-edit leaves out.
func TestEditRoleAllowsTheShellButNoSecrets(t *testing.T) {
	allows := func(verb, res string) bool {
		for _, r := range EditRole().Rules {
			if slices.Contains(r.APIGroups, "") && slices.Contains(r.Resources, res) && slices.Contains(r.Verbs, verb) {
				return true
			}
		}
		return false
	}
	for _, res := range []string{"pods/exec", "pods/attach", "pods/portforward"} {
		if !allows("get", res) || !allows("create", res) {
			t.Errorf("k9w-edit: get and create on %s", res)
		}
	}
	for _, v := range []string{"get", "list", "watch"} {
		if allows(v, "secrets") {
			t.Errorf("k9w-edit: %s secrets", v)
		}
	}
}

// The k9w-edit the groups API creates is the one of the manifest.
func TestEditRoleMatchesTheManifest(t *testing.T) {
	docs := parse(t, RBACManifest("k9w:install:t", []string{"k9w:editor"}, "", wideTable))
	edit := find(docs, "ClusterRole", EditRoleName)
	if edit == nil {
		t.Fatal("no k9w-edit")
	}
	want, err := json.Marshal(edit["rules"])
	if err != nil {
		t.Fatal(err)
	}
	var rules []any
	b, _ := json.Marshal(EditRole().Rules)
	if err := json.Unmarshal(b, &rules); err != nil {
		t.Fatal(err)
	}
	got, _ := json.Marshal(rules)
	if string(got) != string(want) || EditRole().Name != EditRoleName {
		t.Errorf("EditRole differs from the manifest:\n%s\n%s", got, want)
	}
}

func TestEditRoleAllowsDebugContainers(t *testing.T) {
	allows := func(verb, res string) bool {
		for _, r := range EditRole().Rules {
			if slices.Contains(r.APIGroups, "") && slices.Contains(r.Resources, res) && slices.Contains(r.Verbs, verb) {
				return true
			}
		}
		return false
	}
	for _, verb := range []string{"get", "patch", "update"} {
		if !allows(verb, "pods/ephemeralcontainers") {
			t.Errorf("k9w-edit missing %s on pods/ephemeralcontainers", verb)
		}
	}
	for _, verb := range []string{"create", "delete"} {
		if !allows(verb, "pods") {
			t.Errorf("k9w-edit missing %s on pods", verb)
		}
	}
	if !allows("get", "pods/attach") || !allows("create", "pods/attach") {
		t.Error("k9w-edit missing get/create on pods/attach")
	}

	// Verify the YAML manifest renders pods/ephemeralcontainers as well.
	y := RBACManifest("k9w:install:t", []string{"k9w:editor"}, "", wideTable)
	if !strings.Contains(y, "pods/ephemeralcontainers") {
		t.Fatalf("RBACManifest missing pods/ephemeralcontainers:\n%s", y)
	}
}
