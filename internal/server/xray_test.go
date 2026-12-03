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

func xrayEnv(t *testing.T, groups ...string) (*writeEnv, *[]string) {
	t.Helper()
	var paths []string
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		paths = append(paths, r.URL.Path)
		switch r.URL.Path {
		case "/apis/apps/v1/deployments":
			io.WriteString(w, `{"items":[
				{"metadata":{"namespace":"shop","name":"web","uid":"d1"},"spec":{}},
				{"metadata":{"namespace":"k9w","name":"k9w-server","uid":"d2"},"spec":{}}]}`)
		case "/apis/apps/v1/replicasets", "/api/v1/pods":
			io.WriteString(w, `{"items":[]}`)
		default:
			w.WriteHeader(403)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"forbidden"}`)
		}
	}))
	t.Cleanup(api.Close)
	id := kube.Identity{Username: "alice", Groups: groups}
	return newEnvFor(t, api.URL, false, &writeAuth{id: &id}, "--protected-namespaces=k9w"), &paths
}

func TestXRayProtectedNamespaces(t *testing.T) {
	e, paths := xrayEnv(t, "k9w:viewer")
	for _, target := range []string{"/api/xray/apps/v1/deployments/k9w", "/api/xray/apps/v1/deployments/k9w/k9w-server"} {
		w := e.do("GET", target, "", false)
		if w.Code != 403 || errorCode(t, w) != "namespace_protected" {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body)
		}
	}
	if len(*paths) != 0 || !hasAction(e, audit.ProtectedNamespaceDenied) {
		t.Fatalf("reached the API server or not audited: %v", *paths)
	}
	w := e.do("GET", "/api/xray/apps/v1/deployments/_all", "", false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"web"`) || strings.Contains(w.Body.String(), "k9w") {
		t.Fatalf("all namespaces: %d %s", w.Code, w.Body)
	}
}

func TestXRayRefusals(t *testing.T) {
	e, paths := xrayEnv(t, "k9w:viewer")
	for _, target := range []string{
		"/api/xray/_/v1/secrets/shop/db",
		"/api/xray/_/v1/secrets/shop",
		"/api/xray/apps/v1/deployments/_",
		"/api/xray/apps/v1/deployments/_all/web",
		"/api/xray/apps/v1/deployments/shop/Bad%20Name",
	} {
		if w := e.do("GET", target, "", false); w.Code != 400 {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body)
		}
	}
	if len(*paths) != 0 {
		t.Fatalf("reached the API server: %v", *paths)
	}
	// The cluster's own RBAC answers for a namespace the user may not read.
	if w := e.do("GET", "/api/xray/apps/v1/deployments/other-team", "", false); w.Code != 403 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
