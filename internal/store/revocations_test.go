package store

import (
	"encoding/json"
	"errors"
	"fmt"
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
