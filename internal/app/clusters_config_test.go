package app

import (
	"context"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestClustersConfigErrorStopsStart(t *testing.T) {
	cfg, err := config.Load([]string{
		"--kubeconfig=/unused", "--users-file=/unused/users.json",
		"--external-url", "http://127.0.0.1:1", "--listen", "127.0.0.1:1",
		"--clusters-config=/nonexistent/k9w-clusters.yaml",
	}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	_, err = New(context.Background(), cfg, Deps{
		Factory: f, UsersBackend: store.NewMemoryBackend(), KeysBackend: store.NewMemoryBackend(), Audit: &syncBuffer{}, PasswordParams: cheap,
	})
	if err == nil || !strings.Contains(err.Error(), "--clusters-config") {
		t.Fatalf("error = %v, want --clusters-config failure", err)
	}
}

func TestClustersConfigAPI(t *testing.T) {
	dir := t.TempDir()
	remote := newFakeKube(t)
	tokPath := filepath.Join(dir, "prod.token")
	if err := os.WriteFile(tokPath, []byte(clusterToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "clusters.yaml")
	cfgYAML := `clusters:
  - id: prod
    displayName: Production Declarative
    label: PROD
    color: orange
    server: ` + remote.srv.URL + `
    insecure: true
    tokenFile: ` + tokPath + `
    access:
      - subject: group
        name: k9w:editor
        role: viewer
        namespaces: [app]
`
	if err := os.WriteFile(cfgPath, []byte(cfgYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	e := newEnv(t, "--clusters-config="+cfgPath)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")

	// Listing shows managed=true on the declared cluster.
	r := root.do("GET", clustersPath, "")
	if r.status != http.StatusOK {
		t.Fatalf("GET clusters %d %s", r.status, r.body)
	}
	list := r.json()["clusters"].([]any)
	var prod map[string]any
	for _, raw := range list {
		c := raw.(map[string]any)
		if c["id"] == "prod" {
			prod = c
		}
	}
	if prod == nil || prod["managed"] != true || prod["label"] != "PROD" || prod["color"] != "orange" {
		t.Fatalf("prod = %#v", prod)
	}

	// Step up so mutations reach the managed guards rather than failing auth.
	root.stepUp()

	// Coexistence: adding a console cluster with another id works, while colliding with prod fails 409 cluster_exists.
	expect(t, root.post(clustersPath, addBody("prod", remote.srv.URL, "")), http.StatusConflict, "cluster_exists")
	r = root.post(clustersPath, addBody("web", remote.srv.URL, ""))
	if r.status != http.StatusCreated {
		t.Fatalf("POST web cluster %d %s", r.status, r.body)
	}

	// PUT, DELETE, POST /rbac-applied on managed cluster return 409 cluster_managed.
	expect(t, root.do("PUT", clustersPath+"/prod", `{"displayName":"Changed"}`), http.StatusConflict, "cluster_managed")
	expect(t, root.do("DELETE", clustersPath+"/prod", ""), http.StatusConflict, "cluster_managed")
	expect(t, root.post(clustersPath+"/prod/rbac-applied", `{}`), http.StatusConflict, "cluster_managed")

	// Test connection and RBAC YAML still work on managed cluster.
	r = root.post(clustersPath+"/prod/test", `{}`)
	if r.status != http.StatusOK || r.json()["ok"] != true {
		t.Fatalf("POST test %d %s", r.status, r.body)
	}
	r = root.do("GET", clustersPath+"/prod/rbac.yaml", "")
	if r.status != http.StatusOK || !strings.Contains(string(r.body), "k9w cluster: prod") {
		t.Fatalf("GET rbac.yaml %d %s", r.status, r.body)
	}

	// setupClusters with st == nil and --clusters-config still loads static clusters cleanly.
	cfgNoStore, err := config.Load([]string{
		"--kubeconfig=/unused", "--users-file=/unused/users.json",
		"--external-url", "http://127.0.0.1:1", "--listen", "127.0.0.1:1",
		"--clusters-config=" + cfgPath,
	}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfgNoStore.Mode, cfgNoStore.UsersFile = config.ModeInCluster, ""
	fNoStore, err := kube.NewImpersonatingFactory(&rest.Config{Host: remote.srv.URL}, "test", cfgNoStore.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	aNoStore, err := New(context.Background(), cfgNoStore, Deps{
		Factory:         fNoStore,
		UsersBackend:    store.NewMemoryBackend(),
		KeysBackend:     store.NewMemoryBackend(),
		ClustersBackend: failingBackend{loadErr: store.ErrNotFound},
		Audit:           &syncBuffer{},
		PasswordParams:  cheap,
		ClusterTest:     fakeClusterTest,
	})
	if err != nil {
		t.Fatalf("New with st==nil and --clusters-config failed: %v", err)
	}
	defer aNoStore.Close()
	if _, err := aNoStore.Clusters.AdminGet("prod"); err != nil {
		t.Fatalf("static cluster not loaded when st==nil: %v", err)
	}
}
