package store

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"maps"
)

// KeySize is the length of every key: 256 bits.
const KeySize = 32

// Data keys inside the keys blob (Secret k9w-keys).
const (
	keyTOTP            = "totp-key"
	keySession         = "session-key"
	keySessionPrevious = "session-key-previous"
	keyCSRF            = "csrf-key"
	keyAI              = "ai-key"
	keyIntegrity       = "integrity-key"
	// keyConv seals the stored assistant conversations (ADR 0014).
	keyConv = "conv-key"
	// keyMigrated says the one-time signing of the stored records is done.
	keyMigrated = "integrity-migrated"
)

// Keys are the application secrets.
type Keys struct {
	// TOTP encrypts TOTP secrets at rest (AES-256-GCM).
	TOTP []byte
	// Session seals session cookies. Session[0] seals new cookies; the others
	// (an optional "session-key-previous") only open existing ones, which
	// allows rotation without logging everyone out.
	Session [][]byte
	// CSRF derives per-session CSRF tokens.
	CSRF []byte
	// AI encrypts the assistant API keys stored on the web (AES-256-GCM).
	// Deleting it makes every stored key unreadable; they then count as unset.
	AI []byte
	// Integrity is the HMAC-SHA256 key that signs stored records (users,
	// settings). It is created on the first start after an upgrade.
	Integrity []byte
	// Conv seals the stored assistant conversations (AES-256-GCM, Secrets
	// k9w-conv-0..15 or the conversations directory). It is created on the
	// first start after an upgrade. Deleting it makes every stored
	// conversation unreadable; they are then dropped as they are met.
	Conv []byte
	// IntegrityPending is true until the one-time signing of the records that
	// existed before the key (MigrateIntegrity) has finished: until then
	// records without a MAC are accepted and signed, afterwards they are
	// refused as tampered.
	IntegrityPending bool
}

// LoadOrCreateKeys reads the keys, generating any that are missing or empty.
// Existing keys are never replaced. If two processes start at the same time,
// one write wins the compare-and-swap and the other re-reads and uses the
// winner's keys.
//
// Rotation: move "session-key" to "session-key-previous" and delete
// "session-key"; a new one is generated on the next start. Deleting
// "totp-key" makes every enrolled TOTP secret unreadable (users must
// reset-2fa), so do not.
func LoadOrCreateKeys(ctx context.Context, b Backend) (*Keys, error) {
	for range maxRetries {
		snap, err := b.Load(ctx)
		if err != nil {
			return nil, err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		changed := false
		for _, k := range []string{keyTOTP, keySession, keyCSRF, keyAI, keyIntegrity, keyConv} {
			v := data[k]
			if len(v) == 0 {
				nk := make([]byte, KeySize)
				if _, err := rand.Read(nk); err != nil {
					return nil, err
				}
				data[k] = nk
				changed = true
				continue
			}
			if len(v) != KeySize {
				return nil, fmt.Errorf("%w: key %q has %d bytes, want %d; refusing to replace it", ErrCorrupt, k, len(v), KeySize)
			}
		}
		if len(data[KeyInstallation]) == 0 {
			data[KeyInstallation] = []byte(rand.Text())
			changed = true
		}
		if v, ok := data[keySessionPrevious]; ok && len(v) != KeySize && len(v) != 0 {
			return nil, fmt.Errorf("%w: key %q has %d bytes, want %d", ErrCorrupt, keySessionPrevious, len(v), KeySize)
		}
		if changed {
			err := b.Save(ctx, snap, data)
			if errors.Is(err, ErrConflict) {
				continue
			}
			if err != nil {
				return nil, err
			}
		}
		k := &Keys{TOTP: data[keyTOTP], CSRF: data[keyCSRF], AI: data[keyAI], Integrity: data[keyIntegrity], Conv: data[keyConv], IntegrityPending: len(data[keyMigrated]) == 0, Session: [][]byte{data[keySession]}}
		if v := data[keySessionPrevious]; len(v) == KeySize {
			k.Session = append(k.Session, v)
		}
		return k, nil
	}
	return nil, ErrConflict
}
