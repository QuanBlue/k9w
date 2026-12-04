package auth

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// A restore replaces the accounts and keys; the CLI must not write under it
// (r2life-6). Listing stays possible.
func TestCLIRefusesWhileARestoreHoldsTheLock(t *testing.T) {
	file := filepath.Join(t.TempDir(), "users.json")
	deps := CLIDeps{PasswordParams: testParams}
	args := func(cmd ...string) []string { return append(cmd, "--users-file", file) }
	if r := runCLI(t, deps, "a-long-passphrase-1\n", args("add", "bob", "--group", "k9w:viewer", "--password")...); r.code != 0 {
		t.Fatalf("add: %d %s", r.code, r.stderr)
	}
	keys := store.NewFileBackend(store.DefaultKeysFile(file))
	lock := func(at time.Time) {
		t.Helper()
		snap, err := keys.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		raw, err := json.Marshal(store.RestoreLock{ID: "x", TTLSeconds: 600, At: at, By: "alice"})
		if err != nil {
			t.Fatal(err)
		}
		snap.Data[store.KeyRestoreLock] = raw
		if err := keys.Save(context.Background(), snap, snap.Data); err != nil {
			t.Fatal(err)
		}
	}
	lock(time.Now())
	// A new enrollment link is a write like the others.
	if r := runCLI(t, deps, "", args("link", "bob")...); r.code != 1 || !strings.Contains(r.stderr, "restore --unlock") {
		t.Fatalf("link under the lock: %d %s", r.code, r.stderr)
	}
	r := runCLI(t, deps, "", args("disable", "bob")...)
	if r.code != 1 || !strings.Contains(r.stderr, "restore --unlock") {
		t.Fatalf("disable under a lock: %d %q", r.code, r.stderr)
	}
	if r := runCLI(t, deps, "", args("list")...); r.code != 0 {
		t.Fatalf("list under a lock: %d %s", r.code, r.stderr)
	}
	// A lock left behind long ago does not stop the operator.
	lock(time.Now().Add(-time.Hour))
	if r := runCLI(t, deps, "", args("disable", "bob")...); r.code != 0 {
		t.Fatalf("disable under a stale lock: %d %s", r.code, r.stderr)
	}
}
