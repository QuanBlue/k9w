package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func TestActiveRestoreLock(t *testing.T) {
	now := time.Now()
	l, _ := json.Marshal(RestoreLock{ID: "x", Until: now.Add(time.Minute)})
	if got, ok := ActiveRestoreLock(map[string][]byte{KeyRestoreLock: l}, now); !ok || got.ID != "x" {
		t.Fatalf("%+v %v", got, ok)
	}
	if _, ok := ActiveRestoreLock(map[string][]byte{KeyRestoreLock: l}, now.Add(2*time.Minute)); ok {
		t.Fatal("expired lock active")
	}
	if _, ok := ActiveRestoreLock(map[string][]byte{KeyRestoreLock: []byte("garbage")}, now); ok {
		t.Fatal("a damaged lock must not lock")
	}
	if _, ok := ActiveRestoreLock(nil, now); ok {
		t.Fatal("no lock")
	}
}

func TestCheckAndRestampUsers(t *testing.T) {
	ctx := context.Background()
	kb, ub := NewMemoryBackend(), NewMemoryBackend()
	keys, err := LoadOrCreateKeys(ctx, kb)
	if err != nil {
		t.Fatal(err)
	}
	s, err := NewUserStoreWithKeys(ub, keys, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.FinishIntegrityMigration(ctx, kb); err != nil {
		t.Fatal(err)
	}
	_ = s.Create(ctx, User{Username: "root", PasswordHash: "h", Groups: []string{"k9w:admin"}})
	_ = s.Create(ctx, User{Username: "off", PasswordHash: "h", Groups: []string{"k9w:admin"}, Disabled: true})
	snap, _ := ub.Load(ctx)
	sum, err := CheckUsers(snap.Data, keys.Integrity, false, "k9w:admin")
	if err != nil || sum.Users != 2 || sum.Admins != 1 || sum.Disabled != 1 {
		t.Fatalf("%+v %v", sum, err)
	}
	if _, err := CheckUsers(snap.Data, make([]byte, KeySize), false, "k9w:admin"); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("other key: %v", err)
	}
	if _, err := CheckUsers(snap.Data, nil, true, "k9w:admin"); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("no key, signed records: %v", err)
	}

	root, _ := s.Get(ctx, "root")
	cur := map[string][]byte{"root": mustMarshal(t, User{Username: "root", Ver: root.Ver + 1000, SessionEpoch: 40})}
	now := time.UnixMilli(5)
	out, err := RestampUsers(snap.Data, cur, keys.Integrity, now)
	if err != nil {
		t.Fatal(err)
	}
	var u User
	_ = json.Unmarshal(out["root"], &u)
	if u.Ver != root.Ver+1001 || u.SessionEpoch != 41 || u.MAC == "" {
		t.Fatalf("restamped %+v", u)
	}
	if _, err := CheckUsers(out, keys.Integrity, false, "k9w:admin"); err != nil {
		t.Fatalf("restamped records do not verify: %v", err)
	}
	// The running store that saw the high version accepts the restamped one.
	_ = ub.Save(ctx, Snapshot{Data: snap.Data, Version: "2"}, out)
	snap2, _ := ub.Load(ctx)
	if err := ub.Save(ctx, snap2, out); err != nil {
		t.Fatal(err)
	}
	s.in.advance("root", root.Ver+1000)
	got, err := s.Get(ctx, "root")
	if err != nil || got.Disabled {
		t.Fatalf("refused after restamp: %+v %v", got, err)
	}
}

func mustMarshal(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
