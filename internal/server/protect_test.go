package server

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

func protectedEnv(t *testing.T, groups ...string) *writeEnv {
	t.Helper()
	id := kube.Identity{Username: "alice", Groups: groups}
	return newWriteEnv(t, false, &writeAuth{stepUp: true, id: &id},
		"--read-only=false", "--feature-secret-reveal", "--protected-namespaces=k9w,other-prot")
}

func hasAction(e *writeEnv, a audit.Action) bool {
	for _, ev := range e.rec.Events() {
		if ev.Action.String() == a.String() {
			return true
		}
	}
	return false
}

func TestProtectedNamespaceRefusesNonAdmin(t *testing.T) {
	for _, tt := range []struct{ name, method, target, body string }{
		{"read", "GET", "/api/object/_/v1/secrets/k9w/k9w-keys", ""},
		{"describe", "GET", "/api/describe/_/v1/secrets/k9w/k9w-keys", ""},
		{"reveal", "GET", "/api/object/_/v1/secrets/k9w/k9w-keys?reveal=true&format=yaml", ""},
		{"apply", "PUT", "/api/object/_/v1/configmaps/k9w/cm", applyBody(strings.ReplaceAll(cmYAML, "default", "k9w"))},
		{"delete", "DELETE", "/api/object/_/v1/pods/other-prot/web-0", ""},
		{"scale", "POST", "/api/scale/apps/v1/deployments/k9w/web", `{"replicas":3}`},
		{"restart", "POST", "/api/restart/apps/v1/deployments/k9w/web", ""},
		{"namespace object", "GET", "/api/object/_/v1/namespaces/_/k9w", ""},
		{"helm history", "GET", "/api/helm/k9w/rel/history", ""},
		{"object history", "GET", "/api/history/_/v1/secrets/k9w/k9w-keys", ""},
		{"helm manifest", "GET", "/api/helm/k9w/rel/manifest", ""},
		{"helm values", "GET", "/api/helm/k9w/rel/values", ""},
		{"helm rollback", "POST", "/api/helm/k9w/rel/rollback", `{"revision":1}`},
		{"helm uninstall", "DELETE", "/api/helm/k9w/rel", ""},
		{"rbac write", "DELETE", "/api/object/rbac.authorization.k8s.io/v1/clusterrolebindings/_/x", ""},
		{"rbac apply", "PUT", "/api/object/rbac.authorization.k8s.io/v1/rolebindings/default/x", applyBody("kind: RoleBinding")},
		{"webhook delete", "DELETE", "/api/object/admissionregistration.k8s.io/v1/validatingwebhookconfigurations/_/x", ""},
		{"webhook apply", "PUT", "/api/object/admissionregistration.k8s.io/v1/mutatingwebhookconfigurations/_/x", applyBody("kind: MutatingWebhookConfiguration")},
		{"policy binding delete", "DELETE", "/api/object/admissionregistration.k8s.io/v1/validatingadmissionpolicybindings/_/x", ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			e := protectedEnv(t, "k9w:editor")
			w := e.do(tt.method, tt.target, tt.body, true)
			if w.Code != 403 || errorCode(t, w) != "namespace_protected" {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if !strings.HasPrefix(tt.name, "rbac") && !strings.HasPrefix(tt.name, "webhook") && !strings.HasPrefix(tt.name, "policy") && !strings.Contains(w.Body.String(), "is protected: members of k9w:super-admin only") {
				t.Fatalf("message: %s", w.Body)
			}
			if calls := e.api.calls(); len(calls) != 0 {
				t.Fatalf("reached the API server: %v", calls)
			}
			if !hasAction(e, audit.ProtectedNamespaceDenied) {
				t.Fatalf("no protected_namespace_denied event: %v", e.rec.Events())
			}
		})
	}
}

func TestProtectedNamespaceAdminAndOthers(t *testing.T) {
	admin := protectedEnv(t, "k9w:super-admin")
	if w := admin.do("GET", "/api/object/_/v1/secrets/k9w/db", "", true); w.Code == 403 {
		t.Fatalf("admin refused: %s", w.Body)
	}
	if w := admin.do("DELETE", "/api/object/rbac.authorization.k8s.io/v1/clusterrolebindings/_/x", "", true); errorCodeOf(w) == "namespace_protected" {
		t.Fatalf("admin refused RBAC write: %s", w.Body)
	}
	if w := admin.do("DELETE", "/api/object/admissionregistration.k8s.io/v1/validatingwebhookconfigurations/_/x", "", true); errorCodeOf(w) == "namespace_protected" {
		t.Fatalf("admin refused webhook write: %s", w.Body)
	}
	ed := protectedEnv(t, "k9w:editor")
	// Other namespaces are untouched.
	if w := ed.do("GET", "/api/object/_/v1/configmaps/default/cm", "", true); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := ed.do("DELETE", "/api/object/_/v1/pods/default/web-0", "", true); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if hasAction(ed, audit.ProtectedNamespaceDenied) {
		t.Fatal("audited an allowed request")
	}
}

func errorCodeOf(w *httptest.ResponseRecorder) string {
	if i := strings.Index(w.Body.String(), `"code":"`); i >= 0 {
		rest := w.Body.String()[i+8:]
		return rest[:strings.Index(rest, `"`)]
	}
	return ""
}

func TestProtectedNamespaceOffByDefaultInLocalMode(t *testing.T) {
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	e := newWriteEnv(t, false, &writeAuth{stepUp: true, id: &id}, "--read-only=false")
	if w := e.do("GET", "/api/object/_/v1/configmaps/k9w/cm", "", true); errorCodeOf(w) == "namespace_protected" {
		t.Fatalf("protection on without configuration: %s", w.Body)
	}
}
