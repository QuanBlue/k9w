package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"time"
)

// keyRevoked is the data key of the revoked session IDs. They live next to
// the keys: that blob is already private to k9w and writable by it.
const keyRevoked = "revoked-sessions"

// MaxRevocations bounds the persisted list. A session lasts at most 12 hours,
// so the list holds only the logouts and step-ups of that window; an entry
// is about 70 bytes, which keeps the blob far below the Secret limit.
const MaxRevocations = 4000

// ErrRevocationsFull is returned by Revoke when the list holds MaxRevocations
// live entries. The caller ends the account's sessions by its epoch instead.
var ErrRevocationsFull = errors.New("store: revocation list is full")

// Revocation is one revoked session ID.
type Revocation struct {
	// Expires is when the session would have ended anyway; the entry is
	// pruned after that.
	Expires time.Time
	// Rotated marks an ID that a step-up replaced with a new one.
	Rotated bool
}

type revocationRecord struct {
	Exp int64 `json:"e"`
	Rot bool  `json:"r,omitempty"`
}

// Revocations persists revoked session IDs in a Backend, so that a logged-out
// cookie stays refused after a restart. Writes are compare-and-swap like the
// other stores.
type Revocations struct{ b Backend }

// NewRevocations returns the revocation list kept in b. Pass the keys backend.
func NewRevocations(b Backend) *Revocations { return &Revocations{b: b} }

func decodeRevocations(raw []byte, now time.Time) (map[string]revocationRecord, error) {
	m := map[string]revocationRecord{}
	if len(raw) == 0 {
		return m, nil
	}
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, keyRevoked, err)
	}
	for id, r := range m {
		if id == "" || !now.Before(time.Unix(r.Exp, 0)) {
			delete(m, id)
		}
	}
	return m, nil
}

// Load returns the live revocations, dropping expired ones.
func (r *Revocations) Load(ctx context.Context, now time.Time) (map[string]Revocation, error) {
	snap, err := r.b.Load(ctx)
	if err != nil {
		return nil, err
	}
	m, err := decodeRevocations(snap.Data[keyRevoked], now)
	if err != nil {
		return nil, err
	}
	out := make(map[string]Revocation, len(m))
	for id, rec := range m {
		out[id] = Revocation{Expires: time.Unix(rec.Exp, 0), Rotated: rec.Rot}
	}
	return out, nil
}

// Revoke records id until expires. Expired entries are pruned on the way.
// Revoking an ID again keeps the later expiry.
func (r *Revocations) Revoke(ctx context.Context, id string, rev Revocation, now time.Time) error {
	for range maxRetries {
		snap, err := r.b.Load(ctx)
		if err != nil {
			return err
		}
		m, err := decodeRevocations(snap.Data[keyRevoked], now)
		if err != nil {
			// A damaged list must not stop logouts; start over with this entry.
			m = map[string]revocationRecord{}
		}
		if cur, ok := m[id]; ok {
			rev.Rotated = rev.Rotated || cur.Rot
			if cur.Exp > rev.Expires.Unix() {
				rev.Expires = time.Unix(cur.Exp, 0)
			}
		} else if len(m) >= MaxRevocations {
			return ErrRevocationsFull
		}
		m[id] = revocationRecord{Exp: rev.Expires.Unix(), Rot: rev.Rotated}
		raw, err := json.Marshal(m)
		if err != nil {
			return err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[keyRevoked] = raw
		err = r.b.Save(ctx, snap, data)
		if errors.Is(err, ErrConflict) {
			continue
		}
		return err
	}
	return ErrConflict
}
