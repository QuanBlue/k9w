package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// objectsEnv is a server whose own namespace "monitoring" is shared with other
// software (--protect-release-namespace=objects); "vault" is protected whole.
func objectsEnv(t *testing.T, groups ...string) (*writeEnv, *[]string) {
	t.Helper()
	var paths []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		paths = append(paths, r.Method+" "+r.URL.Path)
		switch r.URL.Path {
		case "/apis/apps/v1/deployments":
			io.WriteString(w, `{"items":[
				{"metadata":{"namespace":"monitoring","name":"grafana","uid":"d1"},"spec":{}},
				{"metadata":{"namespace":"monitoring","name":"k9w","uid":"d2"},"spec":{}},
				{"metadata":{"namespace":"vault","name":"vault","uid":"d3"},"spec":{}}]}`)
		case "/apis/apps/v1/namespaces/monitoring/deployments/grafana":
			io.WriteString(w, `{"metadata":{"namespace":"monitoring","name":"grafana"},"spec":{}}`)
		case "/apis/apps/v1/replicasets", "/api/v1/pods":
			io.WriteString(w, `{"items":[]}`)
		default:
			w.WriteHeader(403)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"forbidden"}`)
		}
	}))
	t.Cleanup(api.Close)
	id := kube.Identity{Username: "alice", Groups: groups, Cluster: ""}
	e := newEnvWith(t, api.URL, false, &writeAuth{id: &id, stepUp: true}, func(o *Options) {
		o.Config.ReleaseObjects = true
		o.Config.ReleaseNamespace = "monitoring"
		o.Config.ReleaseName, o.Config.ReleaseFullname = "k9w", "k9w"
		o.Config.ProtectedNamespaces = []string{"vault"}
	}, "--read-only=false")
	return e, &paths
}

func TestObjectsModeReadsAndWrites(t *testing.T) {
	e, paths := objectsEnv(t, "k9w:editor")

	// k9w's own object answers not found, without naming the policy, and never reaches the cluster.
	w := e.do("GET", "/api/object/apps/v1/deployments/monitoring/k9w", "", false)
	if w.Code != 404 || errorCode(t, w) != "not_found" || strings.Contains(w.Body.String(), "protected") || strings.Contains(w.Body.String(), "read-only") {
		t.Fatalf("k9w object: %d %s", w.Code, w.Body)
	}
	w = e.do("GET", "/api/describe/apps/v1/deployments/monitoring/k9w", "", false)
	if w.Code != 404 {
		t.Fatalf("describe k9w object: %d %s", w.Code, w.Body)
	}
	w = e.do("GET", "/api/xray/apps/v1/deployments/monitoring/k9w", "", false)
	if w.Code != 404 {
		t.Fatalf("xray k9w object: %d %s", w.Code, w.Body)
	}
	if len(*paths) != 0 || !hasAction(e, audit.ProtectedNamespaceDenied) {
		t.Fatalf("reached the API server or not audited: %v", *paths)
	}

	// The protected namespace is still hidden whole.
	w = e.do("GET", "/api/object/apps/v1/deployments/vault/vault", "", false)
	if w.Code != 403 || errorCode(t, w) != "namespace_protected" {
		t.Fatalf("vault: %d %s", w.Code, w.Body)
	}

	// The namespace is listed and the all-namespaces tree leaves out k9w only.
	w = e.do("GET", "/api/xray/apps/v1/deployments/_all", "", false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"grafana"`) || strings.Contains(w.Body.String(), `"k9w"`) || strings.Contains(w.Body.String(), "vault") {
		t.Fatalf("all namespaces: %d %s", w.Code, w.Body)
	}

	// Every write in the namespace is refused, whatever the object.
	*paths = nil
	for _, c := range []struct{ method, path, body string }{
		{"POST", "/api/restart/apps/v1/deployments/monitoring/grafana", ""},
		{"POST", "/api/scale/apps/v1/deployments/monitoring/grafana", `{"replicas":2}`},
		{"DELETE", "/api/object/apps/v1/deployments/monitoring/grafana", ""},
		{"POST", "/api/restart/apps/v1/deployments/monitoring/k9w", ""},
	} {
		w := e.do(c.method, c.path, c.body, true)
		if w.Code != 403 || errorCode(t, w) != "namespace_protected" || !strings.Contains(w.Body.String(), "read-only because k9w runs there") {
			t.Fatalf("%s %s: %d %s", c.method, c.path, w.Code, w.Body)
		}
	}
	if len(*paths) != 0 {
		t.Fatalf("a refused write reached the API server: %v", *paths)
	}
}

func TestObjectsModeSuperAdminSeesAll(t *testing.T) {
	e, _ := objectsEnv(t, "k9w:super-admin")
	// The policy does not answer: the request goes to the API server (which says 403 here).
	if w := e.do("GET", "/api/object/apps/v1/deployments/monitoring/k9w", "", false); w.Code != 403 || errorCode(t, w) != "forbidden" {
		t.Fatalf("super-admin: %d %s", w.Code, w.Body)
	}
	w := e.do("GET", "/api/xray/apps/v1/deployments/_all", "", false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"k9w"`) || !strings.Contains(w.Body.String(), "vault") {
		t.Fatalf("all namespaces: %d %s", w.Code, w.Body)
	}
}
