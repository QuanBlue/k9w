package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// editorSecretsEnv is a server on a cluster whose RBAC lets the editor read every
// Secret (the chart's rbac.editorSecrets=all): the fake API server answers each
// Secret request, so whatever k9w does not stop reaches the data. "monitoring" is
// k9w's namespace: shared with other software in objects mode, or made for k9w
// and hidden whole in namespace mode. "vault" is protected whole in both.
func editorSecretsEnv(t *testing.T, objects bool) (*writeEnv, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var paths []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/api" {
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[
				{"resource":"secrets","responseKind":{"kind":"Secret"},"scope":"Namespaced","verbs":["get","list"]},
				{"resource":"events","responseKind":{"kind":"Event"},"scope":"Namespaced","verbs":["get","list"]}]}]}]}`)
			return
		}
		if r.URL.Path == "/apis" {
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[]}`)
			return
		}
		mu.Lock()
		paths = append(paths, r.Method+" "+r.URL.Path)
		mu.Unlock()
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		name := parts[len(parts)-1]
		ns := ""
		if len(parts) >= 5 && parts[2] == "namespaces" {
			ns = parts[3]
		}
		io.WriteString(w, `{"apiVersion":"v1","kind":"Secret","metadata":{"namespace":"`+ns+`","name":"`+name+`","resourceVersion":"7"},"type":"Opaque","data":{"password":"aHVudGVyMg=="}}`)
	}))
	t.Cleanup(api.Close)
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	e := newEnvWith(t, api.URL, false, &writeAuth{id: &id, stepUp: true}, func(o *Options) {
		o.Config.ReleaseNamespace = "monitoring"
		o.Config.ReleaseName, o.Config.ReleaseFullname = "k9w", "k9w"
		if objects {
			o.Config.ReleaseObjects = true
			o.Config.ProtectedNamespaces = []string{"vault"}
		} else {
			o.Config.ProtectedNamespaces = []string{"monitoring", "vault"}
		}
	}, "--read-only=false", "--feature-secret-reveal")
	return e, func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), paths...) }
}

// An editor who has the grant to read Secrets sees them masked, as an admin does, and
// never reaches k9w's own, whichever way the request comes.
func TestEditorWithSecretGrantNeverReachesK9wSecrets(t *testing.T) {
	for _, mode := range []string{"objects", "namespace"} {
		t.Run(mode, func(t *testing.T) {
			e, paths := editorSecretsEnv(t, mode == "objects")
			hidden := []string{"k9w-users", "k9w-keys", "k9w-ai", "k9w-conv-3", "sh.helm.release.v1.k9w.v1"}
			if mode == "namespace" {
				hidden = append(hidden, "grafana-admin")
			}
			for _, name := range hidden {
				for _, target := range []string{
					"/api/object/_/v1/secrets/monitoring/" + name,
					"/api/object/_/v1/secrets/monitoring/" + name + "?format=yaml",
					"/api/object/_/v1/secrets/monitoring/" + name + "?reveal=true",
					"/api/object/_/v1/secrets/monitoring/" + name + "?reveal=true&format=yaml",
					"/api/describe/_/v1/secrets/monitoring/" + name,
					"/api/xray/_/v1/secrets/monitoring/" + name,
				} {
					w := e.do("GET", target, "", true)
					want := 403
					if mode == "objects" {
						want = 404
					}
					if w.Code != want || strings.Contains(w.Body.String(), "aHVudGVyMg") || strings.Contains(w.Body.String(), "hunter2") {
						t.Errorf("GET %s: %d %s", target, w.Code, w.Body)
					}
					if mode == "objects" && (strings.Contains(w.Body.String(), "protected") || strings.Contains(w.Body.String(), "read-only")) {
						t.Errorf("GET %s: the answer says why: %s", target, w.Body)
					}
				}
				// The events about it are named "<object>.<hex>".
				w := e.do("GET", "/api/object/_/v1/events/monitoring/"+name+".17a8f3c2b1d4e5f6", "", true)
				if w.Code != map[string]int{"objects": 404, "namespace": 403}[mode] {
					t.Errorf("event of %s: %d %s", name, w.Code, w.Body)
				}
			}
			if p := paths(); len(p) != 0 {
				t.Fatalf("a request for k9w's own Secrets reached the API server: %v", p)
			}
			if !hasAction(e, audit.ProtectedNamespaceDenied) {
				t.Fatal("not audited")
			}

			// Another namespace: read as the grant says, masked.
			w := e.do("GET", "/api/object/_/v1/secrets/default/db", "", true)
			if w.Code != 200 || strings.Contains(w.Body.String(), "aHVudGVyMg") || !strings.Contains(w.Body.String(), `"masked":true`) || !strings.Contains(w.Body.String(), "********") {
				t.Fatalf("masked read: %d %s", w.Code, w.Body)
			}
			// The protected namespace stays closed whatever the grant.
			if w := e.do("GET", "/api/object/_/v1/secrets/vault/token", "", true); w.Code != 403 || errorCodeOf(w) != "namespace_protected" {
				t.Fatalf("vault: %d %s", w.Code, w.Body)
			}
			// Another software's Secret in the shared namespace is readable in objects mode only.
			w = e.do("GET", "/api/object/_/v1/secrets/monitoring/grafana-admin", "", true)
			if (mode == "objects") != (w.Code == 200) {
				t.Fatalf("grafana-admin: %d %s", w.Code, w.Body)
			}
			// Revealing follows the existing rule (the feature, a step-up, the cluster's RBAC): the
			// editor's grant is enough, nothing about the role is added.
			w = e.do("GET", "/api/object/_/v1/secrets/default/db?reveal=true", "", true)
			if w.Code != 200 || !strings.Contains(w.Body.String(), "aHVudGVyMg==") {
				t.Fatalf("reveal: %d %s", w.Code, w.Body)
			}
		})
	}
}
