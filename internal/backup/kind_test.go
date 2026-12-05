package backup

// Helpers of the cluster-to-cluster test on a kind cluster (two releases in
// namespaces a and b), run by hand with a kubeconfig; skipped otherwise:
//
//	K9W_KIND_KUBECONFIG=/tmp/k.kubeconfig K9W_KIND_NS=a go test -run TestKindSeed ./internal/backup/
//	K9W_KIND_KUBECONFIG=/tmp/k.kubeconfig K9W_KIND_NS=b go test -run TestKindVerify ./internal/backup/

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"testing"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/tools/clientcmd"
)

func kindEnv(t *testing.T) *Env {
	kc, ns := os.Getenv("K9W_KIND_KUBECONFIG"), os.Getenv("K9W_KIND_NS")
	if kc == "" || ns == "" {
		t.Skip("K9W_KIND_KUBECONFIG and K9W_KIND_NS not set")
	}
	cfg, err := clientcmd.BuildConfigFromFlags("", kc)
	if err != nil {
		t.Fatal(err)
	}
	env, err := ClusterEnv(cfg, ns)
	if err != nil {
		t.Fatal(err)
	}
	return env
}

// TestKindSeed adds to a running installation what the CLI cannot: an
// assistant configuration and API key, a remote cluster and a conversation,
// sealed with the installation's own keys.
func TestKindSeed(t *testing.T) {
	env := kindEnv(t)
	ctx := context.Background()
	keys := load(t, env.Backends[PartKeys])
	doc := ai.ConfigDoc{Providers: []ai.ProviderDoc{{ID: "openai", Label: "OpenAI", Type: "openai", BaseURL: "https://api.openai.com/v1",
		Models: []ai.ModelConfig{{ID: "gpt-test", Label: "GPT test"}}}}, AllowedGroups: []string{"k9w:super-admin"}}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ai.DecodeDoc(raw); err != nil {
		t.Fatalf("config: %v", err)
	}
	sealed, err := store.Seal(store.KeyOf(keys, store.DataKeyAI), []byte("provider\x00openai"), []byte("sk-kind-0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	put(t, env.Backends[PartAI], map[string][]byte{"config": raw, "key.openai": sealed})
	cs, err := clusters.NewStore(env.Backends[PartClusters], store.KeyOf(keys, store.DataKeyTOTP), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.Create(ctx, clusters.Stored{ID: "edge", DisplayName: "Edge", CreatedAt: t0, UpdatedAt: t0,
		Creds: clusters.Credentials{Server: "https://10.9.8.7:6443", Token: "edge-token"}}); err != nil {
		t.Fatal(err)
	}
	id := "fedcba9876543210fedcba9876543210"
	put(t, env.Backends[convPrefix+strconv.Itoa(shardOf(id))], map[string][]byte{id: convEntry(t, store.KeyOf(keys, store.DataKeyConv), id, "alice")})
}

// TestKindVerify checks a restored installation with its (restored) keys.
func TestKindVerify(t *testing.T) {
	env := kindEnv(t)
	ctx := context.Background()
	b, err := Collect(ctx, env, ExportOptions{Version: "kind"})
	if err != nil {
		t.Fatalf("the restored state does not pass the checks: %v", err)
	}
	c := b.Manifest.Counts
	if c.Users < 1 || c.Admins < 1 || c.Clusters != 1 || c.Conversations != 1 || c.AIKeys != 1 {
		t.Fatalf("counts %+v", c)
	}
	keys := load(t, env.Backends[PartKeys])
	if _, ok := keys[store.KeyRestoreLock]; ok {
		t.Fatal("the restore lock is still there")
	}
	if len(keys[store.KeyRestoreID]) == 0 {
		t.Fatal("no restore ID")
	}
	t.Logf("restored: %+v", c)
}
