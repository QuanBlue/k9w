package server

import (
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// A release revision is data a user can write, so what its manifest names is
// not trusted because the release itself is allowed: rollback and uninstall
// apply the protected namespace and RBAC rules to every object they would
// touch, before any write.

const (
	manifestProtectedSecret = `---
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg}
data: {a: "1"}
---
apiVersion: v1
kind: Secret
metadata: {name: k9w-users, namespace: k9w}
stringData: {a: b}
`
	manifestOtherProtected = `---
apiVersion: v1
kind: ConfigMap
metadata: {name: dummy-cm, namespace: other-prot}
data: {a: "1"}
`
	manifestRBACRole = `---
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata: {name: r}
rules: []
`
	manifestRBACCluster = `---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata: {name: crb}
roleRef: {apiGroup: rbac.authorization.k8s.io, kind: ClusterRole, name: cluster-admin}
subjects: []
`
	manifestNamespaceObj = `---
apiVersion: v1
kind: Namespace
metadata: {name: k9w}
`
	manifestAllowed = `---
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg}
data: {a: "1"}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: other, namespace: team-a}
data: {a: "1"}
`
)

func helmProtectEnv(t *testing.T, groups []string, oldM, newM string) (*writeEnv, *helmAPI) {
	t.Helper()
	id := kube.Identity{Username: "alice", Groups: groups}
	e, api := newHelmEnv(t, false, &writeAuth{stepUp: true, id: &id},
		"--read-only=false", "--protected-namespaces=k9w,other-prot")
	api.mu.Lock()
	defer api.mu.Unlock()
	for ver, st := range map[int]string{1: "superseded", 2: "deployed"} {
		m := newM // revision 1 is the rollback target
		if ver == 2 {
			m = oldM // revision 2 is the current one
		}
		o := helmReleaseWith("default", "web", ver, st, m)
		api.secrets["default/"+o["metadata"].(map[string]any)["name"].(string)] = o
	}
	return e, api
}

func TestHelmProtectedManifestObjects(t *testing.T) {
	editor := []string{"k9w:editor"}
	admin := []string{"k9w:super-admin"}
	tests := []struct {
		name         string
		groups       []string
		cur, target  string
		wantRefused  bool
		wantWritesIn string // a write that must be seen when allowed
	}{
		{"protected namespace in target", editor, manifestAllowed, manifestProtectedSecret, true, ""},
		{"protected namespace in current only", editor, manifestProtectedSecret, manifestAllowed, true, ""},
		{"second protected namespace", editor, manifestAllowed, manifestOtherProtected, true, ""},
		{"namespaced RBAC object", editor, manifestAllowed, manifestRBACRole, true, ""},
		{"cluster-scoped RBAC object", editor, manifestAllowed, manifestRBACCluster, true, ""},
		{"Namespace object of a protected namespace", editor, manifestAllowed, manifestNamespaceObj, true, ""},
		{"admin may", admin, manifestProtectedSecret, manifestProtectedSecret, false, "/namespaces/k9w/secrets/k9w-users"},
		{"only allowed objects", editor, manifestAllowed, manifestAllowed, false, "/namespaces/team-a/configmaps/other"},
	}
	for _, tt := range tests {
		for _, op := range []string{"rollback", "uninstall"} {
			t.Run(tt.name+"/"+op, func(t *testing.T) {
				e, api := helmProtectEnv(t, tt.groups, tt.cur, tt.target)
				var method, path, body string
				if op == "rollback" {
					method, path, body = "POST", "/api/helm/default/web/rollback", `{"revision":1}`
				} else {
					method, path = "DELETE", "/api/helm/default/web"
				}
				w := e.do(method, path, body, true)
				refused := tt.wantRefused
				if op == "uninstall" && tt.cur == manifestAllowed {
					refused = false // uninstall deletes only what the current revision names
					tt.wantWritesIn = "/namespaces/team-a/configmaps/other"
				}
				if refused {
					if w.Code != 403 || errorCode(t, w) != "namespace_protected" {
						t.Fatalf("got %d %s, want 403 namespace_protected", w.Code, w.Body)
					}
					if got := api.writes(); len(got) != 0 {
						t.Fatalf("a write reached the API: %q", got)
					}
					if !hasAction(e, audit.ProtectedNamespaceDenied) {
						t.Fatalf("no protected_namespace_denied audit line: %q", auditLines(e))
					}
					return
				}
				if w.Code != 200 {
					t.Fatalf("got %d %s", w.Code, w.Body)
				}
				found := false
				for _, wr := range api.writes() {
					found = found || strings.Contains(wr, tt.wantWritesIn)
				}
				if !found {
					t.Fatalf("no write on %s in %q", tt.wantWritesIn, api.writes())
				}
			})
		}
	}
}

// The release itself in a protected namespace is still refused by the gate.
func TestHelmProtectedReleaseNamespaceStillRefused(t *testing.T) {
	e, api := helmProtectEnv(t, []string{"k9w:editor"}, manifestAllowed, manifestAllowed)
	w := e.do("DELETE", "/api/helm/k9w/web", "", true)
	if w.Code != 403 || errorCode(t, w) != "namespace_protected" || len(api.writes()) != 0 {
		t.Fatalf("got %d %s %q", w.Code, w.Body, api.writes())
	}
}

// Without any protected namespace nothing changes for a release like the ones
// Helm writes.
func TestHelmNoProtectionNoGuard(t *testing.T) {
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	e, api := newHelmEnv(t, false, &writeAuth{stepUp: true, id: &id}, "--read-only=false")
	w := e.do("POST", "/api/helm/default/web/rollback", `{"revision":1}`, true)
	if w.Code != 200 || !slices.Contains(api.writes(), "PATCH /api/v1/namespaces/default/configmaps/cfg") {
		t.Fatalf("got %d %s %q", w.Code, w.Body, api.writes())
	}
}
