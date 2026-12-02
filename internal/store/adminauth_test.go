package store

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

// #13: one account cannot fill the list for the others.
func TestRevocationsPerUserCap(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	r := NewRevocations(NewMemoryBackend())
	exp := now.Add(time.Hour)
	for i := range MaxRevocationsPerUser {
		if err := r.Revoke(ctx, fmt.Sprintf("m%d", i), Revocation{Expires: exp, User: "mallory"}, now); err != nil {
			t.Fatalf("entry %d: %v", i, err)
		}
	}
	if err := r.Revoke(ctx, "m-extra", Revocation{Expires: exp, User: "mallory"}, now); !errors.Is(err, ErrRevocationsFull) {
		t.Fatalf("over the per-user cap: %v", err)
	}
	// Revoking an ID she already has is not growth.
	if err := r.Revoke(ctx, "m0", Revocation{Expires: exp.Add(time.Hour), User: "mallory"}, now); err != nil {
		t.Fatal(err)
	}
	// Everybody else still can.
	if err := r.Revoke(ctx, "a1", Revocation{Expires: exp, User: "alice"}, now); err != nil {
		t.Fatal(err)
	}
	// Her entries leave with their expiry, and she can revoke again.
	later := now.Add(2*time.Hour + time.Minute)
	if err := r.Revoke(ctx, "m-new", Revocation{Expires: later.Add(time.Hour), User: "mallory"}, later); err != nil {
		t.Fatal(err)
	}
	m, _ := r.Load(ctx, later)
	if len(m) != 1 || m[SessionRef("m-new")].User != "mallory" {
		t.Fatalf("%v", m)
	}
}

// Entries without a user (written before the cap) count only in the total.
func TestRevocationsWithoutUserAreNotCapped(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	r := NewRevocations(NewMemoryBackend())
	for i := range MaxRevocationsPerUser + 5 {
		if err := r.Revoke(ctx, fmt.Sprintf("x%d", i), Revocation{Expires: now.Add(time.Hour)}, now); err != nil {
			t.Fatal(err)
		}
	}
}

// #14: a damaged list is reset, and the reset is reported.
func TestRevocationsDamagedListIsReportedAndReset(t *testing.T) {
	ctx := t.Context()
	now := time.Now()
	b := NewMemoryBackend()
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{keyRevoked: []byte("{not json"), "totp-key": []byte("keep")}); err != nil {
		t.Fatal(err)
	}
	var reported []error
	r := NewRevocations(b)
	r.OnReset = func(err error) { reported = append(reported, err) }
	if err := r.Revoke(ctx, "s1", Revocation{Expires: now.Add(time.Hour)}, now); err != nil {
		t.Fatalf("logout must still work: %v", err)
	}
	if len(reported) != 1 || !errors.Is(reported[0], ErrCorrupt) {
		t.Fatalf("reported %v", reported)
	}
	if m, err := r.Load(ctx, now); err != nil || len(m) != 1 {
		t.Fatalf("%v %v", m, err)
	}
	// A healthy list reports nothing.
	if err := r.Revoke(ctx, "s2", Revocation{Expires: now.Add(time.Hour)}, now); err != nil || len(reported) != 1 {
		t.Fatalf("%v %v", err, reported)
	}
}

// #16: a validly signed older copy of a record is refused while k9w runs.
func TestRolledBackRecordIsRefused(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	var bad []string
	s := signedStore(t, b, false, &bad)
	if err := s.Create(ctx, User{Username: "carol", PasswordHash: "h", Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatal(err)
	}
	old, _ := b.Load(ctx)
	oldRaw := old.Data["carol"] // signed, first version, with a TOTP-less, enabled account
	created, err := s.Get(ctx, "carol")
	if err != nil {
		t.Fatal(err)
	}

	if _, err := s.Update(ctx, "carol", func(u *User) error { u.Disabled = true; return nil }); err != nil {
		t.Fatal(err)
	}
	if u, _ := s.Get(ctx, "carol"); !u.Disabled || u.Ver != created.Ver+1 {
		t.Fatalf("%+v", u)
	}

	// Someone who can write the users blob puts the old, valid record back.
	snap, _ := b.Load(ctx)
	data := map[string][]byte{"carol": oldRaw}
	if err := b.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	u, err := s.Get(ctx, "carol")
	if err != nil {
		t.Fatal(err)
	}
	if !u.Disabled || len(u.Groups) != 0 {
		t.Fatalf("the old record was accepted: %+v", u)
	}
	if len(bad) != 1 || bad[0] != "carol" {
		t.Fatalf("violations %v", bad)
	}
	if _, err := s.Update(ctx, "carol", func(u *User) error { return nil }); !errors.Is(err, ErrIntegrity) {
		t.Fatalf("an update must not sign the rolled-back record: %v", err)
	}

	// A new process has no memory of versions: it accepts the record (documented).
	s2 := signedStore(t, b, false, nil)
	if u, _ := s2.Get(ctx, "carol"); u.Disabled {
		t.Fatalf("%+v", u)
	}
}

// Records written before versions existed (Ver 0, signed without it) still load,
// and their first write starts the count.
func TestUnversionedSignedRecordsMigrateWithoutLockout(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	s := signedStore(t, b, false, nil)
	// A record signed the old way: no "ver" at all.
	u := User{Username: "dave", PasswordHash: "h", Groups: []string{"k9w:viewer"}}
	enc, err := s.encodeUser(u)
	if err != nil {
		t.Fatal(err)
	}
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{"dave": enc}); err != nil {
		t.Fatal(err)
	}
	got, err := s.Get(ctx, "dave")
	if err != nil || got.Disabled || got.Ver != 0 {
		t.Fatalf("%+v %v", got, err)
	}
	got, err = s.Update(ctx, "dave", func(u *User) error { u.SessionEpoch++; return nil })
	if err != nil || got.Ver != 1 {
		t.Fatalf("%+v %v", got, err)
	}
	if got, _ = s.Get(ctx, "dave"); got.Disabled || got.Ver != 1 {
		t.Fatalf("%+v", got)
	}
}

// A user deleted and created again starts over without a false alarm.
func TestRecreatedUserIsNotARollback(t *testing.T) {
	ctx := context.Background()
	var bad []string
	s := signedStore(t, NewMemoryBackend(), false, &bad)
	for range 2 {
		if err := s.Create(ctx, User{Username: "erin", PasswordHash: "h", Groups: []string{"g"}}); err != nil {
			t.Fatal(err)
		}
		for range 3 {
			if _, err := s.Update(ctx, "erin", func(u *User) error { u.SessionEpoch++; return nil }); err != nil {
				t.Fatal(err)
			}
		}
		if err := s.Delete(ctx, "erin"); err != nil {
			t.Fatal(err)
		}
	}
	if len(bad) != 0 {
		t.Fatalf("violations %v", bad)
	}
}

// Another process (a replica) that saw the old account must not take the new
// one for a rolled-back record.
func TestRecreatedUserSeenByAnotherProcess(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	var bad []string
	writer, reader := signedStore(t, b, false, nil), signedStore(t, b, false, &bad)
	if err := writer.Create(ctx, User{Username: "erin", PasswordHash: "h", Groups: []string{"g"}}); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if _, err := writer.Update(ctx, "erin", func(u *User) error { u.SessionEpoch++; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	if u, err := reader.Get(ctx, "erin"); err != nil || u.Disabled {
		t.Fatalf("%+v %v", u, err)
	}
	if err := writer.Delete(ctx, "erin"); err != nil {
		t.Fatal(err)
	}
	time.Sleep(10 * time.Millisecond) // versions start at the creation time in ms
	if err := writer.Create(ctx, User{Username: "erin", PasswordHash: "h", Groups: []string{"g"}}); err != nil {
		t.Fatal(err)
	}
	if u, err := reader.Get(ctx, "erin"); err != nil || u.Disabled || len(bad) != 0 {
		t.Fatalf("%+v %v %v", u, err, bad)
	}
}
