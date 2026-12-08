package clusters

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestClustersCover5(t *testing.T) {
	ctx := context.Background()

	t.Run("loadPrimaryAccess, persistAccess, setLookLocked without store and PrimaryGroups nil primary", func(t *testing.T) {
		r := New(nil, nil, Options{Groups: StaticGroups{"k9w:viewer"}})
		r.wmu.Lock()
		if err := r.loadPrimaryAccess(ctx); err != nil {
			t.Fatalf("loadPrimaryAccess: %v", err)
		}
		if err := r.persistAccess(ctx, &entry{id: "remote"}, &accessState{}); !errors.Is(err, ErrNoStore) {
			t.Fatalf("persistAccess remote without store = %v, want ErrNoStore", err)
		}
		if err := r.setLookLocked(ctx, r.primary, Look{Label: "prod"}); !errors.Is(err, ErrNoStore) {
			t.Fatalf("setLookLocked without store = %v, want ErrNoStore", err)
		}
		r.wmu.Unlock()

		rNil := &Registry{}
		if got := rNil.PrimaryGroups("k9w:viewer"); got != nil {
			t.Fatalf("PrimaryGroups nil primary = %v", got)
		}
	})

	t.Run("storeAccessLocked with explicit applied hash", func(t *testing.T) {
		st, err := NewStore(store.NewMemoryBackend(), make([]byte, store.KeySize), nil)
		if err != nil {
			t.Fatal(err)
		}
		r := New(nil, st, Options{Groups: StaticGroups{"k9w:viewer"}})
		r.wmu.Lock()
		applied := "custom-applied-hash"
		e, err := r.storeAccessLocked(ctx, DefaultID, nil, &applied)
		r.wmu.Unlock()
		if err != nil || e.acc.Load().applied != applied {
			t.Fatalf("storeAccessLocked: err=%v applied=%q", err, e.acc.Load().applied)
		}
	})

	t.Run("openRegistry in-cluster paths", func(t *testing.T) {
		// Default inClusterClustersBackend fails outside a pod.
		if _, err := inClusterClustersBackend(""); err == nil {
			t.Fatal("expected inClusterClustersBackend error outside cluster")
		}
		origB, origC := inClusterBackends, inClusterClustersBackend
		t.Cleanup(func() {
			inClusterBackends = origB
			inClusterClustersBackend = origC
		})
		keysB := store.NewMemoryBackend()
		clustersB := store.NewMemoryBackend()
		inClusterBackends = func(string) (store.Backend, store.Backend, error) {
			return store.NewMemoryBackend(), keysB, nil
		}
		inClusterClustersBackend = func(string) (store.Backend, error) {
			return nil, errors.New("clusters secret unavailable")
		}
		if _, err := openRegistry(ctx, "", CLIDeps{}); err == nil || !strings.Contains(err.Error(), "clusters secret unavailable") {
			t.Fatalf("expected clusters backend error, got %v", err)
		}

		inClusterClustersBackend = func(string) (store.Backend, error) {
			return clustersB, nil
		}
		reg, err := openRegistry(ctx, "", CLIDeps{})
		if err != nil || reg == nil {
			t.Fatalf("openRegistry in-cluster: %v", err)
		}
	})

	t.Run("readNodes when Own fails", func(t *testing.T) {
		badFac := kube.NewDevFactoryForConfig(&rest.Config{
			Host:            "https://127.0.0.1:1",
			TLSClientConfig: rest.TLSClientConfig{CAFile: filepath.Join(t.TempDir(), "missing.pem")},
		})
		r := New(badFac, nil, Options{Groups: StaticGroups{"k9w:viewer"}})
		var h Health
		r.readNodes(ctx, r.primary, &h)
		if h.NodesTotal != nil {
			t.Fatalf("expected nil NodesTotal, got %v", *h.NodesTotal)
		}
	})

	t.Run("primary forbidden note callback", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"nope"}`)
		}))
		t.Cleanup(srv.Close)
		fac, err := kube.NewImpersonatingFactory(&rest.Config{Host: srv.URL}, "primary", []string{"k9w:viewer"}, 0)
		if err != nil {
			t.Fatal(err)
		}
		r := New(fac, nil, Options{Groups: StaticGroups{"k9w:viewer"}})
		_ = r
		c, err := fac.For(kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := c.GetObject(ctx, kube.GVR{Version: "v1", Resource: "pods"}, "default", "p"); err == nil {
			t.Fatal("expected 403 error")
		}
	})

	t.Run("testPrimary warns when OwnClientset fails after probe", func(t *testing.T) {
		// Create a valid TLS server and a temp CA file; remove the CA file when
		// /version is served so probe() caches its client and succeeds, then
		// OwnClientset() fails to read the missing CA file.
		var caFile string
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/readyz":
				io.WriteString(w, "ok")
			case "/version":
				_ = os.Remove(caFile)
				io.WriteString(w, `{"gitVersion":"v1.31.0"}`)
			default:
				io.WriteString(w, `{}`)
			}
		}))
		t.Cleanup(srv.Close)

		// Write the test server's CA cert to a temp file.
		caFile = filepath.Join(t.TempDir(), "ca.pem")
		pemBytes := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
		if err := os.WriteFile(caFile, pemBytes, 0o600); err != nil {
			t.Fatal(err)
		}
		fac := kube.NewDevFactoryForConfig(&rest.Config{
			Host:            srv.URL,
			TLSClientConfig: rest.TLSClientConfig{CAFile: caFile},
		})
		r := New(fac, nil, Options{Groups: StaticGroups{"k9w:viewer"}})
		res, err := r.testPrimary(ctx)
		if err != nil {
			t.Fatalf("testPrimary: %v", err)
		}
		if !res.OK || len(res.Warnings) == 0 || !strings.Contains(res.Warnings[0], "impersonate") {
			t.Fatalf("res = %+v, want OK with impersonation check warning", res)
		}
	})

	t.Run("store Seal error paths with invalid key length", func(t *testing.T) {
		badStore := &Store{b: store.NewMemoryBackend(), key: []byte("short")}
		if _, err := badStore.encode(Stored{ID: "c1", Creds: Credentials{Server: "https://a.example", Token: "t"}}); err == nil {
			t.Fatal("encode accepted short key")
		}
		if _, err := badStore.encodePrimary(nil, AppliedBaseline, time.Now()); err == nil {
			t.Fatal("encodePrimary accepted short key")
		}
		if err := badStore.saveLook(ctx, "c1", Look{Label: "prod"}); err == nil {
			t.Fatal("saveLook accepted short key")
		}
	})
}
