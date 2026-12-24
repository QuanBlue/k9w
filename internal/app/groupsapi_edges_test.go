package app

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
)

// edgeRestored is a restore watch that refuses writes: the keys were replaced
// by a restore since this server started.
func edgeRestored(t *testing.T) *restoreWatch {
	t.Helper()
	b := store.NewMemoryBackend()
	w := &restoreWatch{b: b, now: time.Now, id: "before-the-restore"}
	if w.allowWrite(context.Background()) == nil {
		t.Fatal("the watch lets writes through")
	}
	return w
}

func TestGroupsAreNotSavedWhileARestoreRuns(t *testing.T) {
	st := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))
	g := &groupsAPI{restore: edgeRestored(t)}
	err := g.persistGroups(context.Background(), st, []string{"k9w:super-admin", "team:ops"})
	if s, code := cov6Code(err); s != 503 || code != "settings_unwritable" {
		t.Fatalf("%v", err)
	}
	f, err := st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if v, ok := f.Values["groups"]; ok {
		t.Fatalf("groups written: %q", v)
	}
}
