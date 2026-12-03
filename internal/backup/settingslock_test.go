//go:build unix

package backup

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/filelock"
	"github.com/QuanBlue/k9w/internal/settings"
)

// A restore writes settings.json under the settings lock, the one the
// supervisor's checked writes take, so neither lands between the other's
// check and rename.
func TestSettingsRestoreTakesTheSettingsLock(t *testing.T) {
	dir := t.TempDir()
	env, err := LocalEnv(filepath.Join(dir, "users.json"))
	if err != nil {
		t.Fatal(err)
	}
	b := env.Backends[PartSettings]
	if b == nil {
		t.Fatal("no settings backend")
	}
	ctx := context.Background()
	snap, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	unlock, err := filelock.Lock(settings.LockPath(settings.Path(filepath.Join(dir, "users.json"))))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- b.Save(ctx, snap, map[string][]byte{settingsKey: []byte("{}\n")}) }()
	select {
	case err := <-done:
		t.Fatalf("the restore did not wait for the settings lock: %v", err)
	case <-time.After(200 * time.Millisecond):
	}
	unlock()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}
