package store

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestFileBackendRoundTripAndPermissions(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	path := filepath.Join(dir, "users.json")
	s := NewUserStore(NewFileBackend(path))

	if _, err := s.Get(ctx, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("missing file: %v", err)
	}
	if err := s.Create(ctx, newUser("alice")); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if st.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v", st.Mode().Perm())
	}
	if _, err := s.Update(ctx, "alice", func(u *User) error { u.SessionEpoch = 7; return nil }); err != nil {
		t.Fatal(err)
	}
	// A second instance (another process) sees the same data.
	u, err := NewUserStore(NewFileBackend(path)).Get(ctx, "alice")
	if err != nil || u.SessionEpoch != 7 {
		t.Fatalf("got %+v, %v", u, err)
	}
	snap, _ := NewFileBackend(path).Load(ctx)
	if snap.Version != "2" {
		t.Fatalf("version = %s", snap.Version)
	}
	// No temporary files left behind.
	ents, _ := os.ReadDir(dir)
	for _, e := range ents {
		if strings.Contains(e.Name(), ".tmp-") {
			t.Fatalf("leftover %s", e.Name())
		}
	}
}

func TestFileBackendRefusesLoosePermissions(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "users.json")
	b := NewFileBackend(path)
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{}); err != nil {
		t.Fatal(err)
	}
	for _, mode := range []os.FileMode{0o644, 0o640, 0o602} {
		if err := os.Chmod(path, mode); err != nil {
			t.Fatal(err)
		}
		if _, err := b.Load(ctx); err == nil || !strings.Contains(err.Error(), "chmod 600") {
			t.Fatalf("mode %v accepted: %v", mode, err)
		}
	}
}

func TestFileBackendConflict(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "users.json")
	b := NewFileBackend(path)
	stale, _ := b.Load(ctx)
	if err := b.Save(ctx, stale, map[string][]byte{"a": []byte("1")}); err != nil {
		t.Fatal(err)
	}
	if err := b.Save(ctx, stale, map[string][]byte{"b": []byte("2")}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale save: %v", err)
	}
	snap, _ := b.Load(ctx)
	if string(snap.Data["a"]) != "1" || snap.Data["b"] != nil {
		t.Fatalf("data = %v", snap.Data)
	}
}

// Several "processes" (separate backends on one path) update concurrently;
// the lock plus version check must not lose any update.
func TestFileBackendConcurrentWriters(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "users.json")
	if err := NewUserStore(NewFileBackend(path)).Create(ctx, newUser("alice")); err != nil {
		t.Fatal(err)
	}
	const n = 5
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := NewUserStore(NewFileBackend(path))
			if _, err := s.Update(ctx, "alice", func(u *User) error { u.SessionEpoch++; return nil }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	u, err := NewUserStore(NewFileBackend(path)).Get(ctx, "alice")
	if err != nil || u.SessionEpoch != n {
		t.Fatalf("epoch = %d, %v", u.SessionEpoch, err)
	}
}

func TestFileBackendBadFiles(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()

	corrupt := filepath.Join(dir, "corrupt.json")
	if err := os.WriteFile(corrupt, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileBackend(corrupt).Load(ctx); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corrupt: %v", err)
	}

	empty := filepath.Join(dir, "empty.json")
	if err := os.WriteFile(empty, []byte(`{"version":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if snap, err := NewFileBackend(empty).Load(ctx); err != nil || snap.Data == nil || snap.Version != "3" {
		t.Fatalf("empty: %+v %v", snap, err)
	}

	if _, err := NewFileBackend(dir).Load(ctx); err == nil {
		t.Fatal("directory accepted")
	}

	big := filepath.Join(dir, "big.json")
	if err := os.WriteFile(big, make([]byte, maxFileBytes+10), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := NewFileBackend(big).Load(ctx); err == nil {
		t.Fatal("oversized file accepted")
	}

	nodir := NewFileBackend(filepath.Join(dir, "missing", "users.json"))
	snap, err := nodir.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := nodir.Save(ctx, snap, nil); err == nil {
		t.Fatal("save into a missing directory succeeded")
	}

	tooBig := NewFileBackend(filepath.Join(dir, "toobig.json"))
	snap, _ = tooBig.Load(ctx)
	if err := tooBig.Save(ctx, snap, map[string][]byte{"x": make([]byte, maxFileBytes)}); err == nil {
		t.Fatal("oversized save accepted")
	}
}

func TestFileKeys(t *testing.T) {
	ctx := context.Background()
	path := DefaultKeysFile(filepath.Join(t.TempDir(), "users.json"))
	if !strings.HasSuffix(path, "users.keys.json") {
		t.Fatalf("keys file = %s", path)
	}
	k1, err := LoadOrCreateKeys(ctx, NewFileBackend(path))
	if err != nil {
		t.Fatal(err)
	}
	k2, err := LoadOrCreateKeys(ctx, NewFileBackend(path))
	if err != nil || string(k1.TOTP) != string(k2.TOTP) {
		t.Fatal("keys not persisted")
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", st.Mode().Perm())
	}
}
