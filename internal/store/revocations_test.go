package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"
)

func TestRevocationsBound(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	b := NewMemoryBackend()
	r := NewRevocations(b)
	// A full list, written in one go (one Revoke per entry would be quadratic).
	full := map[string]revocationRecord{}
	for i := range MaxRevocations {
		full[fmt.Sprintf("s%d", i)] = revocationRecord{Exp: now.Add(time.Hour).Unix()}
	}
	raw, _ := json.Marshal(full)
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{keyRevoked: raw}); err != nil {
		t.Fatal(err)
	}
	if err := r.Revoke(ctx, "one-too-many", Revocation{Expires: now.Add(time.Hour)}, now); !errors.Is(err, ErrRevocationsFull) {
		t.Fatalf("got %v", err)
	}
	// Revoking a known ID again is not growth; expired entries make room.
	if err := r.Revoke(ctx, "s0", Revocation{Expires: now.Add(2 * time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	later := now.Add(90 * time.Minute)
	if err := r.Revoke(ctx, "fresh", Revocation{Expires: later.Add(time.Hour)}, later); err != nil {
		t.Fatal(err)
	}
	m, err := r.Load(ctx, later)
	if err != nil || len(m) != 2 {
		t.Fatalf("%d entries, %v", len(m), err)
	}
}

// seedRevocations writes a list in one go (one Revoke per entry would be
// quadratic): users[i] holds count[i] entries.
func seedRevocations(t *testing.T, b Backend, exp time.Time, users []string, count int) []byte {
	t.Helper()
	full := map[string]revocationRecord{}
	for _, u := range users {
		for range count {
			// The length of a session reference: "h:" and 24 characters.
			full[fmt.Sprintf("h:%024d", len(full))] = revocationRecord{Exp: exp.Unix(), User: u}
		}
	}
	raw, _ := json.Marshal(full)
	snap, _ := b.Load(t.Context())
	if err := b.Save(t.Context(), snap, map[string][]byte{keyRevoked: raw}); err != nil {
		t.Fatal(err)
	}
	return raw
}

// Accounts that use their whole share fill the shared part of the list; every
// other account still gets its reserve, so that its logout does not have to end
// all of its sessions.
func TestRevocationsFullShareKeepsOthersReserve(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	exp := now.Add(time.Hour)
	b := NewMemoryBackend()
	r := NewRevocations(b)
	var heavy []string
	for i := range MaxRevocations / MaxRevocationsPerUser {
		heavy = append(heavy, fmt.Sprintf("heavy%02d", i))
	}
	seedRevocations(t, b, exp, heavy, MaxRevocationsPerUser)

	// The heavy accounts cannot add more, nor can a stranger's entry without an account.
	if err := r.Revoke(ctx, "h-more", Revocation{Expires: exp, User: "heavy00"}, now); !errors.Is(err, ErrRevocationsFull) {
		t.Fatalf("a heavy account added: %v", err)
	}
	if err := r.Revoke(ctx, "anon", Revocation{Expires: exp}, now); !errors.Is(err, ErrRevocationsFull) {
		t.Fatalf("an entry without account added: %v", err)
	}
	// Others get their reserve, and no more.
	for _, u := range []string{"alice", "bob", "carol"} {
		for i := range ReservedRevocationsPerUser {
			if err := r.Revoke(ctx, fmt.Sprintf("%s-%d", u, i), Revocation{Expires: exp, User: u}, now); err != nil {
				t.Fatalf("%s entry %d: %v", u, i, err)
			}
		}
		if err := r.Revoke(ctx, u+"-over", Revocation{Expires: exp, User: u}, now); !errors.Is(err, ErrRevocationsFull) {
			t.Fatalf("%s over the reserve: %v", u, err)
		}
	}
}

// The whole list stays far below the 1 MiB of a Secret, with the longest
// usernames, and ends at MaxRevocationsTotal.
func TestRevocationsTotalFitsTheSecret(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	exp := now.Add(time.Hour)
	b := NewMemoryBackend()
	r := NewRevocations(b)
	long := strings.Repeat("u", MaxUsernameLen-3)
	var users []string
	for i := range MaxRevocationsTotal / ReservedRevocationsPerUser {
		users = append(users, fmt.Sprintf("%s%03d", long, i))
	}
	raw := seedRevocations(t, b, exp, users, ReservedRevocationsPerUser)
	if len(raw) > 800<<10 {
		t.Fatalf("%d bytes for %d entries", len(raw), MaxRevocationsTotal)
	}
	if err := r.Revoke(ctx, "h:one-more", Revocation{Expires: exp, User: "newcomer"}, now); !errors.Is(err, ErrRevocationsFull) {
		t.Fatalf("past the total: %v", err)
	}
}

// The list holds a reference, never the session ID; a list of an earlier
// release, keyed by ID, is still read, and the next write replaces its keys.
func TestRevocationsKeepReferencesNotSessionIDs(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	exp := now.Add(time.Hour)
	b := NewMemoryBackend()
	r := NewRevocations(b)
	const sid, legacy = "sidNewlyRevoked00000000", "sidFromOldRelease0000000"
	if err := r.Revoke(ctx, sid, Revocation{Expires: exp, User: "alice"}, now); err != nil {
		t.Fatal(err)
	}
	snap, _ := b.Load(ctx)
	if strings.Contains(string(snap.Data[keyRevoked]), sid) {
		t.Fatalf("the session ID is in the list: %s", snap.Data[keyRevoked])
	}
	if m, _ := r.Load(ctx, now); m[SessionRef(sid)].User != "alice" || SessionRef(sid) == sid {
		t.Fatalf("%v", m)
	}

	// An earlier release wrote IDs.
	old, _ := json.Marshal(map[string]revocationRecord{legacy: {Exp: exp.Unix(), Rot: true, User: "bob"}})
	snap, _ = b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{keyRevoked: old}); err != nil {
		t.Fatal(err)
	}
	m, err := r.Load(ctx, now)
	if err != nil || len(m) != 1 || !m[SessionRef(legacy)].Rotated || m[SessionRef(legacy)].User != "bob" {
		t.Fatalf("an entry of an earlier release is not read: %v %v", m, err)
	}
	// It counts as listed: only one replica gets to claim it.
	if err := r.Claim(ctx, legacy, Revocation{Expires: exp}, now); !errors.Is(err, ErrAlreadyRevoked) {
		t.Fatalf("claim of a listed legacy entry: %v", err)
	}
	if err := r.Revoke(ctx, sid, Revocation{Expires: exp, User: "alice"}, now); err != nil {
		t.Fatal(err)
	}
	snap, _ = b.Load(ctx)
	if raw := string(snap.Data[keyRevoked]); strings.Contains(raw, legacy) || strings.Contains(raw, sid) {
		t.Fatalf("a session ID was written: %s", raw)
	}
	if m, _ := r.Load(ctx, now); len(m) != 2 || !m[SessionRef(legacy)].Rotated {
		t.Fatalf("%v", m)
	}
}

func TestRevocationsKeepOtherKeysAndTwoWriters(t *testing.T) {
	ctx := t.Context()
	b := NewMemoryBackend()
	snap, _ := b.Load(ctx)
	if err := b.Save(ctx, snap, map[string][]byte{"totp-key": []byte("keep-me")}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	r := NewRevocations(b)
	if err := r.Revoke(ctx, "a", Revocation{Expires: now.Add(time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	snap, _ = b.Load(ctx)
	if string(snap.Data["totp-key"]) != "keep-me" {
		t.Fatal("other keys were lost")
	}
	r2 := NewRevocations(b)
	for _, id := range []string{"b", "c"} {
		if err := r2.Revoke(ctx, id, Revocation{Expires: now.Add(time.Hour)}, now); err != nil {
			t.Fatal(err)
		}
	}
	if m, _ := r.Load(ctx, now); len(m) != 3 {
		t.Fatalf("%v", m)
	}
}
