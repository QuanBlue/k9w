package store

import (
	"bytes"
	"crypto/rand"
	"errors"
	"testing"
)

func TestSealOpen(t *testing.T) {
	key := make([]byte, KeySize)
	other := make([]byte, KeySize)
	_, _ = rand.Read(key)
	_, _ = rand.Read(other)
	aad := []byte("user\x00alice\x00claude")
	pt := []byte("sk-ant-secret")
	ct, err := Seal(key, aad, pt)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(ct, pt) {
		t.Fatal("plaintext in the ciphertext")
	}
	if got, err := Open(key, aad, ct); err != nil || !bytes.Equal(got, pt) {
		t.Fatalf("round trip: %q %v", got, err)
	}
	ct2, _ := Seal(key, aad, pt)
	if bytes.Equal(ct, ct2) {
		t.Fatal("nonce reused")
	}
	tampered := bytes.Clone(ct)
	tampered[len(tampered)-1] ^= 1
	for name, tt := range map[string]struct {
		key, aad, ct []byte
	}{
		"other aad":  {key, []byte("user\x00bob\x00claude"), ct},
		"shared aad": {key, []byte("provider\x00claude"), ct},
		"other key":  {other, aad, ct},
		"tampered":   {key, aad, tampered},
		"truncated":  {key, aad, ct[:10]},
		"empty":      {key, aad, nil},
	} {
		if _, err := Open(tt.key, tt.aad, tt.ct); !errors.Is(err, ErrDecrypt) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := Seal(key[:16], aad, pt); err == nil {
		t.Error("short key accepted")
	}
}

func TestAIKeyIsAddedToExistingKeys(t *testing.T) {
	ctx := t.Context()
	b := NewMemoryBackend()
	// A keys blob from before the assistant key existed.
	old := map[string][]byte{keyTOTP: bytes.Repeat([]byte{1}, KeySize), keySession: bytes.Repeat([]byte{2}, KeySize), keyCSRF: bytes.Repeat([]byte{3}, KeySize)}
	if err := b.Save(ctx, Snapshot{Version: "0"}, old); err != nil {
		t.Fatal(err)
	}
	k, err := LoadOrCreateKeys(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(k.AI) != KeySize || !bytes.Equal(k.TOTP, old[keyTOTP]) {
		t.Fatalf("keys %d %v", len(k.AI), k.TOTP)
	}
	again, err := LoadOrCreateKeys(ctx, b)
	if err != nil || !bytes.Equal(again.AI, k.AI) {
		t.Fatal("the assistant key changed on reload")
	}
	if p := DefaultAIFile("/var/lib/k9w/users.json"); p != "/var/lib/k9w/ai.json" {
		t.Fatalf("ai file %s", p)
	}
}
