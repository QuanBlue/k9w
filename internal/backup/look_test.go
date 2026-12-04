package backup

import (
	"context"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

// registryOf opens the clusters of env with its own keys, as a server that starts would.
func registryOf(t *testing.T, env *Env) *clusters.Registry {
	t.Helper()
	keys, err := store.LoadOrCreateKeys(context.Background(), env.Backends[PartKeys])
	if err != nil {
		t.Fatal(err)
	}
	cs, err := clusters.NewStore(env.Backends[PartClusters], keys.TOTP, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := clusters.New(nil, cs, clusters.Options{NoBackgroundChecks: true, Groups: clusters.StaticGroups(nil)})
	if err := r.Load(context.Background()); err != nil {
		t.Fatal(err)
	}
	return r
}

// The label and colour of the clusters (look.<id>, the primary one look.default) travel with a
// backup, and replace those of the installation it is restored to.
func TestClusterLooksAreRestored(t *testing.T) {
	ctx := context.Background()
	str := func(s string) *string { return &s }
	for name, target := range map[string]func(*testing.T) *Env{
		"to local":   localEnv,
		"to cluster": func(*testing.T) *Env { return clusterEnv("b") },
	} {
		t.Run(name, func(t *testing.T) {
			src := localEnv(t)
			seed(t, src, "a")
			looks := map[string]clusters.Look{"remote-a": {Label: "PROD", Color: "red"}, clusters.DefaultID: {Label: "lab", Color: "green"}}
			r := registryOf(t, src)
			for id, l := range looks {
				if _, err := r.StoreLook(ctx, id, clusters.Spec{Label: str(l.Label), Color: str(l.Color)}); err != nil {
					t.Fatal(err)
				}
			}
			file, _ := export(t, src, ExportOptions{})
			b := open(t, file)
			for id := range looks {
				if b.Parts[PartClusters]["look."+id] == nil {
					t.Fatalf("the backup has no look.%s", id)
				}
			}

			dst := target(t)
			seed(t, dst, "b")
			if _, err := registryOf(t, dst).StoreLook(ctx, clusters.DefaultID, clusters.Spec{Label: str("old")}); err != nil {
				t.Fatal(err)
			}
			var s memSafety
			if _, err := Restore(ctx, b, dst, restoreOpts(t, &s, nil)); err != nil {
				t.Fatal(err)
			}
			got := registryOf(t, dst)
			for id, want := range looks {
				if l, err := got.LookOf(id); err != nil || l != want {
					t.Errorf("%s: %+v, %v; want %+v", id, l, err, want)
				}
			}
		})
	}
}
