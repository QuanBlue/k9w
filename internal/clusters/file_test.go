package clusters

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

// TestFileBackend runs the registry on the file store of local mode: mode
// 0600, no credential in the clear, a reload at start, a damaged entry skipped.
func TestFileBackend(t *testing.T) {
	remote := newFakeAPI(t, true)
	path := filepath.Join(t.TempDir(), "clusters.json")
	ctx := context.Background()
	r, _ := newRegistry(t, store.NewFileBackend(path), Options{})
	for _, id := range []string{"one", "two"} {
		if _, err := r.Add(ctx, Spec{ID: id, Server: remote.srv.URL, CAData: remote.ca(), Token: "file-token-" + id}, false); err != nil {
			t.Fatal(err)
		}
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("%v %v", st, err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "file-token") {
		t.Fatalf("a token is in the file in the clear: %s", raw)
	}

	r2, _ := newRegistry(t, store.NewFileBackend(path), Options{})
	if err := r2.Load(ctx); err != nil {
		t.Fatal(err)
	}
	if got := r2.Admin(); len(got) != 3 || got[1].ID != "one" || got[2].ID != "two" {
		t.Fatalf("%+v", got)
	}

	// An entry that no longer opens (the key was replaced) is skipped.
	st2, _ := NewStore(store.NewFileBackend(path), testKey(9), nil)
	r3 := New(newPrimary(t), st2, Options{})
	if err := r3.Load(ctx); err != nil || len(r3.Admin()) != 1 {
		t.Fatalf("undecryptable entries: %v %+v", err, r3.Admin())
	}
}
