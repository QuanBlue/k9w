package store

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"strings"
	"time"
)

// keyRevoked is the data key of the revoked session IDs. They live next to
// the keys: that blob is already private to k9w and writable by it.
const keyRevoked = "revoked-sessions"

// The persisted list is bounded in three steps. A session lasts at most 12
// hours, so the list holds only the logouts and step-ups of that window.
//
//   - An account holds at most MaxRevocationsPerUser entries, so that one
//     account cannot take the list.
//   - Past MaxRevocations in all, an account may add entries only up to
//     ReservedRevocationsPerUser. Accounts that use their whole share (about
//     MaxRevocations/MaxRevocationsPerUser of them) therefore cannot keep
//     others from their reserve.
//   - MaxRevocationsTotal is the end: an entry is at most about 130 bytes, so
//     that many stay below 800 KiB of the 1 MiB Secret (usually under 600).
//     The part above MaxRevocations holds the reserves of
//     (MaxRevocationsTotal-MaxRevocations)/ReservedRevocationsPerUser, 100,
//     accounts.
//
// An account that cannot add gets ErrRevocationsFull: it ends its own sessions
// by epoch, which affects nobody else. (Replacing its oldest entry would
// un-revoke a session.)
const (
	MaxRevocations             = 4000
	MaxRevocationsPerUser      = 100
	ReservedRevocationsPerUser = 20
	MaxRevocationsTotal        = 6000
)

// ErrRevocationsFull is returned by Revoke when the list has no room for the
// account (see above). The caller ends the account's sessions by its epoch
// instead.
var ErrRevocationsFull = errors.New("store: revocation list is full")

// Revocation is one revoked session ID.
type Revocation struct {
	// Expires is when the session would have ended anyway; the entry is
	// pruned after that.
	Expires time.Time
	// Rotated marks an ID that a step-up replaced with a new one.
	Rotated bool
	// User is the account the session belonged to; it feeds the per-user cap.
	// Entries written before the cap existed have none and count only
	// towards the total.
	User string
}

type revocationRecord struct {
	Exp  int64  `json:"e"`
	Rot  bool   `json:"r,omitempty"`
	User string `json:"u,omitempty"`
}

// Revocations persists revoked session IDs in a Backend, so that a logged-out
// cookie stays refused after a restart. Writes are compare-and-swap like the
// other stores.
type Revocations struct {
	b Backend
	// OnReset, if set, is called when Revoke finds the stored list damaged and
	// starts a new one, which forgets every earlier revocation.
	OnReset func(err error)
}

// NewRevocations returns the revocation list kept in b. Pass the keys backend.
func NewRevocations(b Backend) *Revocations { return &Revocations{b: b} }

// sessionRefPrefix marks a session reference. A session ID is base64url and
// has no ':'.
const sessionRefPrefix = "h:"

// SessionRef is how a session ID is kept in the shared Secrets (the revocation
// list and the session activity): a one-way, domain-separated hash, so that
// they hold no session ID. The cookie carries the ID and is sealed; a reference
// cannot be turned back into one. A reference maps to itself, so callers may
// pass either.
func SessionRef(sid string) string {
	if sid == "" || strings.HasPrefix(sid, sessionRefPrefix) {
		return sid
	}
	h := sha256.Sum256([]byte("k9w/session-store/v1\x00" + sid))
	return sessionRefPrefix + base64.RawURLEncoding.EncodeToString(h[:18])
}

// decodeRevocations reads the live entries, by session reference. Entries of an
// earlier release are keyed by session ID; they are read as references, and the
// next write keeps only those.
func decodeRevocations(raw []byte, now time.Time) (map[string]revocationRecord, error) {
	m := map[string]revocationRecord{}
	if len(raw) == 0 {
		return m, nil
	}
	var stored map[string]revocationRecord
	if err := json.Unmarshal(raw, &stored); err != nil {
		return nil, fmt.Errorf("%w: %s: %v", ErrCorrupt, keyRevoked, err)
	}
	for id, r := range stored {
		if id == "" || !now.Before(time.Unix(r.Exp, 0)) {
			continue
		}
		ref := SessionRef(id)
		if cur, ok := m[ref]; ok {
			r.Rot = r.Rot || cur.Rot
			r.Exp = max(r.Exp, cur.Exp)
			if r.User == "" {
				r.User = cur.User
			}
		}
		m[ref] = r
	}
	return m, nil
}

// Load returns the live revocations, dropping expired ones, by SessionRef.
// Revoke and Claim take a session ID or its reference, and keep the reference.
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
		out[id] = Revocation{Expires: time.Unix(rec.Exp, 0), Rotated: rec.Rot, User: rec.User}
	}
	return out, nil
}

// ErrAlreadyRevoked is returned by Claim for an ID that is already listed.
var ErrAlreadyRevoked = errors.New("store: session is already revoked")

// Revoke records id until expires. Expired entries are pruned on the way.
// Revoking an ID again keeps the later expiry.
func (r *Revocations) Revoke(ctx context.Context, id string, rev Revocation, now time.Time) error {
	return r.revoke(ctx, id, rev, now, false)
}

// Claim records id like Revoke, but fails with ErrAlreadyRevoked when it is
// listed already. Of several replicas replacing or ending the same session at
// the same time, exactly one gets to record it.
func (r *Revocations) Claim(ctx context.Context, id string, rev Revocation, now time.Time) error {
	return r.revoke(ctx, id, rev, now, true)
}

func (r *Revocations) revoke(ctx context.Context, id string, rev Revocation, now time.Time, claim bool) error {
	id = SessionRef(id)
	for attempt := range CASAttempts {
		if err := CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := r.b.Load(ctx)
		if err != nil {
			return err
		}
		m, err := decodeRevocations(snap.Data[keyRevoked], now)
		if err != nil {
			// A damaged list must not stop logouts; start over with this entry,
			// but say so: every earlier revocation is gone.
			if r.OnReset != nil {
				r.OnReset(err)
			}
			m = map[string]revocationRecord{}
		}
		user := rev.User
		if cur, ok := m[id]; ok {
			if claim {
				return ErrAlreadyRevoked
			}
			rev.Rotated = rev.Rotated || cur.Rot
			if cur.Exp > rev.Expires.Unix() {
				rev.Expires = time.Unix(cur.Exp, 0)
			}
			if user == "" {
				user = cur.User
			}
		} else {
			n := 0
			if user != "" {
				for _, rec := range m {
					if rec.User == user {
						n++
					}
				}
			}
			switch {
			case len(m) >= MaxRevocationsTotal, user != "" && n >= MaxRevocationsPerUser:
				return ErrRevocationsFull
			case len(m) >= MaxRevocations && (user == "" || n >= ReservedRevocationsPerUser):
				// Past the shared part only an account's reserve is left. An entry
				// without an account (written before the caps) has none.
				return ErrRevocationsFull
			}
		}
		m[id] = revocationRecord{Exp: rev.Expires.Unix(), Rot: rev.Rotated, User: user}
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
