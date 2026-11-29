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
// (store.Seal) under the key that seals TOTP secrets, with the id, server and
// insecure flag as additional data, so an entry copied to another id, or with
// another server swapped in to collect the token, does not open. The
// non-secret fields stay readable so that an admin can inspect the file.
type Store struct {
	b   store.Backend
	key []byte
	log *slog.Logger
}

const (
	entryPrefix     = "cluster."
	recordVersion   = 1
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

func aad(id, server string, insecure bool) []byte {
	return []byte("k9w/cluster/v1\x00" + id + "\x00" + server + "\x00" + fmt.Sprint(insecure))
}

func (s *Store) encode(c Stored) ([]byte, error) {
	plain, err := json.Marshal(c.Creds)
	if err != nil {
		return nil, err
	}
	sealed, err := store.Seal(s.key, aad(c.ID, c.Creds.Server, c.Creds.Insecure), plain)
	if err != nil {
		return nil, fmt.Errorf("clusters store: sealing credentials: %w", err)
	}
	groups := c.AllowedGroups
	if groups == nil {
		groups = []string{}
	}
	return json.Marshal(record{
		V: recordVersion, ID: c.ID, DisplayName: c.DisplayName, Server: c.Creds.Server, Insecure: c.Creds.Insecure,
		AuthKind: c.Creds.AuthKind(), CAFingerprint: c.Creds.Fingerprint(), AllowedGroups: groups,
		CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC(), Sealed: sealed,
	})
}

func (s *Store) decode(name string, raw []byte) (Stored, error) {
	var r record
	if err := json.Unmarshal(raw, &r); err != nil {
		return Stored{}, errors.New("not valid JSON")
	}
	if r.V != recordVersion || name != entryPrefix+r.ID || ValidID(r.ID) != nil {
		return Stored{}, errors.New("unexpected record")
	}
	plain, err := store.Open(s.key, aad(r.ID, r.Server, r.Insecure), r.Sealed)
	if err != nil {
		return Stored{}, errors.New("credentials do not decrypt")
	}
	var c Credentials
	if err := json.Unmarshal(plain, &c); err != nil {
		return Stored{}, errors.New("credentials are unreadable")
	}
	if c.Server != r.Server || c.Insecure != r.Insecure {
		return Stored{}, errors.New("record and credentials disagree")
	}
	if err := c.validate(); err != nil {
		return Stored{}, err
	}
	return Stored{ID: r.ID, DisplayName: r.DisplayName, AllowedGroups: r.AllowedGroups, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Creds: c}, nil
}

// Load reads every cluster. An entry that does not parse or decrypt is left
// out with one warning naming the entry, never its content.
func (s *Store) Load(ctx context.Context) ([]Stored, error) {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return nil, err
	}
	var out []Stored
	for name, raw := range snap.Data {
		if !strings.HasPrefix(name, entryPrefix) {
			continue
		}
		c, err := s.decode(name, raw)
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
