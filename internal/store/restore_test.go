package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

func lockData(t *testing.T, l RestoreLock) map[string][]byte {
	return map[string][]byte{KeyRestoreLock: mustMarshal(t, l)}
}

// The lock lasts its TTL from when this process first saw it, whatever the
// clock of the host that took it says.
func TestLockClockMeasuresFromFirstSight(t *testing.T) {
	now := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	// Taken by a host whose clock is an hour behind (At far in the past): an
	// expiry written by that host would already be over here.
	d := lockData(t, RestoreLock{ID: "x", TTLSeconds: 600, At: now.Add(-time.Hour)})
	var c LockClock
	if l, ok := c.Active(d, now); !ok || l.ID != "x" {
		t.Fatalf("a fresh lock from a host behind does not hold: %+v %v", l, ok)
	}
	if _, ok := c.Active(d, now.Add(9*time.Minute)); !ok {
		t.Fatal("expired before its TTL from first sight")
	}
	if _, ok := c.Active(d, now.Add(10*time.Minute)); ok {
		t.Fatal("holds past its TTL from first sight")
	}
	// Another lock ID starts again; so does one after the lock was gone.
	d2 := lockData(t, RestoreLock{ID: "y", TTLSeconds: 600, At: now.Add(time.Hour)})
	if _, ok := c.Active(d2, now.Add(11*time.Minute)); !ok {
		t.Fatal("a new lock ID did not start a new TTL")
	}
	if _, ok := c.Active(nil, now.Add(12*time.Minute)); ok {
		t.Fatal("no lock")
	}
	if _, ok := c.Active(d2, now.Add(30*time.Minute)); !ok {
		t.Fatal("the same ID seen again after a gap starts again")
	}
	for _, bad := range []map[string][]byte{
		{KeyRestoreLock: []byte("garbage")},
		lockData(t, RestoreLock{ID: "", TTLSeconds: 600}),
		lockData(t, RestoreLock{ID: "z"}),
	} {
		var c LockClock
		if _, ok := c.Active(bad, now); ok {
			t.Fatalf("a damaged lock must not lock: %q", bad[KeyRestoreLock])
		}
	}
}

func TestRestoreLockStaleNeedsTheSkewMargin(t *testing.T) {
	at := time.Date(2026, 12, 2, 10, 0, 0, 0, time.UTC)
	l := RestoreLock{ID: "x", TTLSeconds: 600, At: at}
	if l.Stale(at.Add(10*time.Minute + LockSkew - time.Second)) {
		t.Fatal("stale inside the margin")
	}
	if !l.Stale(at.Add(10*time.Minute + LockSkew + time.Second)) {
		t.Fatal("not stale after TTL and margin")
	}
}

// No clock enters the renumbering: a restoring host ahead of the servers would
// otherwise leave versions in their future.
func TestRestampUsersUsesNoClock(t *testing.T) {
	data := map[string][]byte{"ann": mustMarshal(t, User{Username: "ann", PasswordHash: "h", Ver: 10, SessionEpoch: 2})}
	out, err := RestampUsers(data, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	var u User
	_ = json.Unmarshal(out["ann"], &u)
	// Not stored now: the epoch jumps out of reach of the cookies the account
	// may have had after the backup.
	if u.Ver != 11 || u.SessionEpoch < 2+1<<32 || u.SessionEpoch >= 2+1<<33 {
		t.Fatalf("restamped %+v, want ver 11 and an epoch jump of at least 2^32", u)
	}
	// Stored now with another ID (deleted and made again): the same.
	cur := map[string][]byte{"ann": mustMarshal(t, User{Username: "ann", ID: "other", SessionEpoch: 50})}
	out, err = RestampUsers(data, cur, nil)
	if err != nil {
		t.Fatal(err)
	}
	_ = json.Unmarshal(out["ann"], &u)
	if u.SessionEpoch < 50+1<<32 {
		t.Fatalf("another ID: epoch %d", u.SessionEpoch)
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
	_ = s.Create(ctx, User{Username: "root", PasswordHash: "h", Groups: []string{"k9w:super-admin"}})
	_ = s.Create(ctx, User{Username: "off", PasswordHash: "h", Groups: []string{"k9w:super-admin"}, Disabled: true})
	snap, _ := ub.Load(ctx)
	sum, err := CheckUsers(snap.Data, keys.Integrity, false, "k9w:super-admin")
	if err != nil || sum.Users != 2 || sum.Admins != 1 || sum.Disabled != 1 {
		t.Fatalf("%+v %v", sum, err)
	}
	if _, err := CheckUsers(snap.Data, make([]byte, KeySize), false, "k9w:super-admin"); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("other key: %v", err)
	}
	if _, err := CheckUsers(snap.Data, nil, true, "k9w:super-admin"); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("no key, signed records: %v", err)
	}

	root, _ := s.Get(ctx, "root")
	cur := map[string][]byte{"root": mustMarshal(t, User{Username: "root", ID: root.ID, Ver: root.Ver + 1000, SessionEpoch: 40})}
	out, err := RestampUsers(snap.Data, cur, keys.Integrity)
	if err != nil {
		t.Fatal(err)
	}
	var u User
	_ = json.Unmarshal(out["root"], &u)
	if u.Ver != root.Ver+1001 || u.SessionEpoch != 41 || u.MAC == "" {
		t.Fatalf("restamped %+v", u)
	}
	if _, err := CheckUsers(out, keys.Integrity, false, "k9w:super-admin"); err != nil {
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
