package store

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
)

// signedStore returns a store over b with a fresh key.
func signedStore(t *testing.T, b Backend, migrating bool, bad *[]string) *UserStore {
	t.Helper()
	key := make([]byte, KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	s, err := NewSignedUserStore(b, IntegrityOptions{Key: key, Migrating: migrating, OnViolation: func(n string) {
		if bad != nil {
			*bad = append(*bad, n)
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

// edit rewrites a stored record behind the store's back.
func edit(t *testing.T, b Backend, name string, fn func(m map[string]any)) {
	t.Helper()
	ctx := context.Background()
	snap, _ := b.Load(ctx)
	var m map[string]any
	if err := json.Unmarshal(snap.Data[name], &m); err != nil {
		t.Fatal(err)
	}
	fn(m)
	raw, _ := json.Marshal(m)
	data := map[string][]byte{}
	for k, v := range snap.Data {
		data[k] = v
	}
	data[name] = raw
	if err := b.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
}

func TestSignedRecordsLoad(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	s := signedStore(t, b, false, nil)
	if err := s.Create(ctx, User{Username: "alice", PasswordHash: "h", Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatal(err)
	}
	u, err := s.Get(ctx, "alice")
	if err != nil || u.Disabled || u.MAC != "" || !slices.Equal(u.Groups, []string{"k9w:viewer"}) {
		t.Fatalf("%+v %v", u, err)
	}
	if _, err := s.Update(ctx, "alice", func(u *User) error { u.SessionEpoch++; return nil }); err != nil {
		t.Fatal(err)
	}
	if u, _ = s.Get(ctx, "alice"); u.Disabled || u.SessionEpoch != 1 {
		t.Fatalf("%+v", u)
	}
}

func TestTamperedUserIsDisabled(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	var bad []string
	s := signedStore(t, b, false, &bad)
	if err := s.Create(ctx, User{Username: "eve", PasswordHash: "h", Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatal(err)
	}
	edit(t, b, "eve", func(m map[string]any) { m["groups"] = []any{"k9w:super-admin"} })

	u, err := s.Get(ctx, "eve")
	if err != nil {
		t.Fatal(err)
	}
	if !u.Disabled || len(u.Groups) != 0 {
		t.Fatalf("tampered user not disabled: %+v", u)
	}
	// Reported once, however often it is read.
	s.Get(ctx, "eve")
	s.List(ctx)
	if !slices.Equal(bad, []string{"eve"}) {
		t.Fatalf("violations %v", bad)
	}
	// It is never signed again.
	if _, err := s.Update(ctx, "eve", func(u *User) error { u.Disabled = false; return nil }); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("update: %v", err)
	}
	if u, _ := s.Get(ctx, "eve"); !u.Disabled {
		t.Fatal("update re-enabled a tampered record")
	}
	// Delete is the way out.
	if err := s.Delete(ctx, "eve"); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, User{Username: "eve", PasswordHash: "h"}); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.Get(ctx, "eve"); u.Disabled {
		t.Fatal("recreated user is disabled")
	}
}

func TestUnsignedRecordIsTamperedAfterMigration(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	var bad []string
	s := signedStore(t, b, false, &bad)
	// An attacker writes a record by hand, with no MAC.
	raw, _ := json.Marshal(User{Username: "mallory", PasswordHash: "h", Groups: []string{"k9w:super-admin"}})
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{"mallory": raw}); err != nil {
		t.Fatal(err)
	}
	u, _ := s.Get(ctx, "mallory")
	if !u.Disabled || len(u.Groups) != 0 || len(bad) != 1 {
		t.Fatalf("%+v %v", u, bad)
	}
}

func TestMigrationSignsUnsignedRecords(t *testing.T) {
	ctx := context.Background()
	b, kb := NewMemoryBackend(), NewMemoryBackend()
	// Records written by a version without integrity.
	old := NewUserStore(b)
	for _, n := range []string{"alice", "bob"} {
		if err := old.Create(ctx, User{Username: n, PasswordHash: "h", Groups: []string{"k9w:editor"}}); err != nil {
			t.Fatal(err)
		}
	}
	keys, err := LoadOrCreateKeys(ctx, kb)
	if err != nil || !keys.IntegrityPending || len(keys.Integrity) != KeySize {
		t.Fatalf("%+v %v", keys, err)
	}
	var bad []string
	s, err := NewUserStoreWithKeys(b, keys, func(n string) { bad = append(bad, n) })
	if err != nil {
		t.Fatal(err)
	}
	// Until the migration ran, unsigned records load.
	if u, _ := s.Get(ctx, "alice"); u.Disabled || len(bad) != 0 {
		t.Fatalf("%+v %v", u, bad)
	}
	n, err := s.MigrateIntegrity(ctx)
	if err != nil || n != 2 {
		t.Fatalf("migrated %d: %v", n, err)
	}
	if err := s.FinishIntegrityMigration(ctx, kb); err != nil {
		t.Fatal(err)
	}
	// Now signed: they load, and an unsigned or changed one does not.
	if u, _ := s.Get(ctx, "bob"); u.Disabled || len(bad) != 0 {
		t.Fatalf("%+v %v", u, bad)
	}
	if n, _ := s.MigrateIntegrity(ctx); n != 0 {
		t.Fatalf("second migration signed %d", n)
	}
	edit(t, b, "bob", func(m map[string]any) { delete(m, "mac") })
	if u, _ := s.Get(ctx, "bob"); !u.Disabled {
		t.Fatal("record stripped of its MAC still loads")
	}
	// The next start sees the end of the migration: no more grace.
	keys2, _ := LoadOrCreateKeys(ctx, kb)
	if keys2.IntegrityPending || string(keys2.Integrity) != string(keys.Integrity) {
		t.Fatalf("%+v", keys2)
	}
}

func TestExistingKeysGainAnIntegrityKey(t *testing.T) {
	ctx := context.Background()
	kb := NewMemoryBackend()
	k1, _ := LoadOrCreateKeys(ctx, kb)
	snap, _ := kb.Load(ctx)
	data := map[string][]byte{}
	for k, v := range snap.Data {
		if k != keyIntegrity && k != keyMigrated {
			data[k] = v
		}
	}
	if err := kb.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	k2, err := LoadOrCreateKeys(ctx, kb)
	if err != nil || len(k2.Integrity) != KeySize || !k2.IntegrityPending {
		t.Fatalf("%+v %v", k2, err)
	}
	if string(k2.TOTP) != string(k1.TOTP) || string(k2.Session[0]) != string(k1.Session[0]) {
		t.Fatal("existing keys were replaced")
	}
}
