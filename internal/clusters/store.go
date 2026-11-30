package clusters

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Stored is one cluster as the store keeps it.
type Stored struct {
	ID            string
	DisplayName   string
	AllowedGroups []string
	CreatedAt     time.Time
	UpdatedAt     time.Time
	Creds         Credentials
}

// Store keeps the stored clusters in a store.Backend (the file clusters.json
// next to the users file, or the Secret k9w-clusters), one entry per cluster:
//
//	cluster.<id>   a JSON record; the credentials are sealed inside it
//
// The credentials (server, CA, token, client key) are sealed with AES-256-GCM
// (store.Seal) under the key that seals TOTP secrets. The additional data is
// the whole plaintext part of the record (id, display name, server, insecure
// flag, auth kind, CA fingerprint, allowed groups, timestamps), so an entry
// copied to another id, with another server swapped in to collect the token, or
// with its allowedGroups or display name edited by someone who can write the
// store, does not open: it is skipped at load with a warning. The non-secret
// fields stay readable so that an admin can inspect the file.
//
// Records of version 1 (written before the whole record was bound) are accepted
// until Migrate has rewritten them as version 2 and written the marker
// "meta.integrity"; from then on a version 1 record is refused.
//
// Limit: an old valid record of the same cluster can be written back (a
// rollback); the store has no version counter. See docs/security.md.
type Store struct {
	b   store.Backend
	key []byte
	log *slog.Logger
}

const (
	entryPrefix     = "cluster."
	recordVersion   = 2
	legacyVersion   = 1
	migratedKey     = "meta.integrity"
	maxStoreRetries = 10
)

// NewStore returns the store on b, sealing under key (store.KeySize bytes).
func NewStore(b store.Backend, key []byte, log *slog.Logger) (*Store, error) {
	if b == nil {
		return nil, errors.New("clusters store: no backend")
	}
	if len(key) != store.KeySize {
		return nil, errors.New("clusters store: the encryption key must be 32 bytes")
	}
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Store{b: b, key: key, log: log}, nil
}

type record struct {
	V             int       `json:"v"`
	ID            string    `json:"id"`
	DisplayName   string    `json:"displayName"`
	Server        string    `json:"server"`
	Insecure      bool      `json:"insecure,omitempty"`
	AuthKind      string    `json:"authKind"`
	CAFingerprint string    `json:"caFingerprint,omitempty"`
	AllowedGroups []string  `json:"allowedGroups"`
	CreatedAt     time.Time `json:"createdAt"`
	UpdatedAt     time.Time `json:"updatedAt"`
	// Sealed is the Credentials as JSON, sealed.
	Sealed []byte `json:"sealed"`
}

// aadLegacy is the additional data of version 1 records.
func aadLegacy(id, server string, insecure bool) []byte {
	return []byte("k9w/cluster/v1\x00" + id + "\x00" + server + "\x00" + fmt.Sprint(insecure))
}

// aad is the additional data of version 2: every plaintext field of the record,
// in a fixed order, JSON encoded so that no field can run into the next.
func aad(r record) []byte {
	groups := r.AllowedGroups
	if groups == nil {
		groups = []string{}
	}
	b, _ := json.Marshal([]any{
		r.ID, r.DisplayName, r.Server, r.Insecure, r.AuthKind, r.CAFingerprint, groups,
		r.CreatedAt.UTC().Format(time.RFC3339Nano), r.UpdatedAt.UTC().Format(time.RFC3339Nano),
	})
	return append([]byte("k9w/cluster/v2\x00"), b...)
}

func (s *Store) encode(c Stored) ([]byte, error) {
	plain, err := json.Marshal(c.Creds)
	if err != nil {
		return nil, err
	}
	groups := c.AllowedGroups
	if groups == nil {
		groups = []string{}
	}
	r := record{
		V: recordVersion, ID: c.ID, DisplayName: c.DisplayName, Server: c.Creds.Server, Insecure: c.Creds.Insecure,
		AuthKind: c.Creds.AuthKind(), CAFingerprint: c.Creds.Fingerprint(), AllowedGroups: groups,
		CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC(),
	}
	if r.Sealed, err = store.Seal(s.key, aad(r), plain); err != nil {
		return nil, fmt.Errorf("clusters store: sealing credentials: %w", err)
	}
	return json.Marshal(r)
}

// decode opens one entry. legacyOK accepts a version 1 record (before Migrate
// has run); the bool result says the record was one.
func (s *Store) decode(name string, raw []byte, legacyOK bool) (Stored, bool, error) {
	var r record
	if err := json.Unmarshal(raw, &r); err != nil {
		return Stored{}, false, errors.New("not valid JSON")
	}
	if (r.V != recordVersion && r.V != legacyVersion) || name != entryPrefix+r.ID || ValidID(r.ID) != nil {
		return Stored{}, false, errors.New("unexpected record")
	}
	legacy := r.V == legacyVersion
	if legacy && !legacyOK {
		return Stored{}, false, errors.New("an unsigned (version 1) record after the migration; it may have been put back by hand")
	}
	ad := aad(r)
	if legacy {
		ad = aadLegacy(r.ID, r.Server, r.Insecure)
	}
	plain, err := store.Open(s.key, ad, r.Sealed)
	if err != nil {
		if legacy {
			return Stored{}, false, errors.New("credentials do not decrypt")
		}
		return Stored{}, false, errors.New("credentials do not decrypt, or the record was edited")
	}
	var c Credentials
	if err := json.Unmarshal(plain, &c); err != nil {
		return Stored{}, false, errors.New("credentials are unreadable")
	}
	if c.Server != r.Server || c.Insecure != r.Insecure || (!legacy && (c.AuthKind() != r.AuthKind || c.Fingerprint() != r.CAFingerprint)) {
		return Stored{}, false, errors.New("record and credentials disagree")
	}
	if err := c.validate(); err != nil {
		return Stored{}, false, err
	}
	return Stored{ID: r.ID, DisplayName: r.DisplayName, AllowedGroups: r.AllowedGroups, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Creds: c}, legacy, nil
}

// Load reads every cluster. An entry that does not parse or decrypt is left
// out with one warning naming the entry, never its content.
func (s *Store) Load(ctx context.Context) ([]Stored, error) {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return nil, err
	}
	var out []Stored
	legacyOK := len(snap.Data[migratedKey]) == 0
	for name, raw := range snap.Data {
		if !strings.HasPrefix(name, entryPrefix) {
			continue
		}
		c, _, err := s.decode(name, raw, legacyOK)
		if err != nil {
			s.log.Warn("clusters store: skipping an unusable entry", "entry", name, "reason", err.Error())
			continue
		}
		out = append(out, c)
	}
	return out, nil
}

func (s *Store) mutate(ctx context.Context, fn func(data map[string][]byte) error) error {
	for range maxStoreRetries {
		snap, err := s.b.Load(ctx)
		if err != nil {
			return err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		if err := fn(data); err != nil {
			return err
		}
		err = s.b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// Migrate rewrites every version 1 record as version 2 (the whole record bound
// to its credentials) and writes the marker that makes the store refuse version
// 1 records from then on. It returns how many records it rewrote. Records that
// do not open are left alone. Call it once at start, before Load.
func (s *Store) Migrate(ctx context.Context) (int, error) {
	n := 0
	err := s.mutate(ctx, func(data map[string][]byte) error {
		n = 0
		legacyOK := len(data[migratedKey]) == 0
		for name, raw := range data {
			if !strings.HasPrefix(name, entryPrefix) {
				continue
			}
			c, legacy, err := s.decode(name, raw, legacyOK)
			if err != nil || !legacy {
				continue
			}
			enc, err := s.encode(c)
			if err != nil {
				return err
			}
			data[name] = enc
			n++
		}
		if legacyOK {
			data[migratedKey] = []byte(time.Now().UTC().Format(time.RFC3339))
		}
		return nil
	})
	if n > 0 {
		s.log.Info("clusters store: records bound to their credentials", "records", n)
	}
	return n, err
}

// Create stores a new cluster; ErrExists if the id is taken.
func (s *Store) Create(ctx context.Context, c Stored) error {
	raw, err := s.encode(c)
	if err != nil {
		return err
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		if _, ok := data[entryPrefix+c.ID]; ok {
			return ErrExists
		}
		data[entryPrefix+c.ID] = raw
		return nil
	})
}

// Replace overwrites a stored cluster; ErrUnknown if there is none.
func (s *Store) Replace(ctx context.Context, c Stored) error {
	raw, err := s.encode(c)
	if err != nil {
		return err
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		if _, ok := data[entryPrefix+c.ID]; !ok {
			return ErrUnknown
		}
		data[entryPrefix+c.ID] = raw
		return nil
	})
}

// Delete removes a stored cluster; ErrUnknown if there is none.
func (s *Store) Delete(ctx context.Context, id string) error {
	return s.mutate(ctx, func(data map[string][]byte) error {
		if _, ok := data[entryPrefix+id]; !ok {
			return ErrUnknown
		}
		delete(data, entryPrefix+id)
		return nil
	})
}
