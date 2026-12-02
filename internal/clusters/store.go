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
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Stored is one cluster as the store keeps it.
type Stored struct {
	ID          string
	DisplayName string
	// AllowedGroups is the old allowlist: read from records written before the access
	// table, and written as the group names of the table (for older versions).
	AllowedGroups []string
	// Access is the access table (see access.go). A record written before it has
	// the migration of AllowedGroups here, with RBACApplied set to AppliedBaseline.
	Access []AccessEntry
	// RBACApplied is the hash of the manifest the admin last said was applied
	// (ManifestHash), or AppliedBaseline: the manifest of the table as it is now is
	// what the cluster has been running with (a table made by the migration).
	RBACApplied string
	CreatedAt   time.Time
	UpdatedAt   time.Time
	Creds       Credentials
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
	// migrated: this Store has seen the marker, or written it. From then on a
	// version 1 record is refused even if the marker disappears from the data
	// (see legacyAllowed).
	migrated atomic.Bool
}

const (
	entryPrefix     = "cluster."
	recordVersion   = 3
	v2Version       = 2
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
	V             int      `json:"v"`
	ID            string   `json:"id"`
	DisplayName   string   `json:"displayName"`
	Server        string   `json:"server"`
	Insecure      bool     `json:"insecure,omitempty"`
	AuthKind      string   `json:"authKind"`
	CAFingerprint string   `json:"caFingerprint,omitempty"`
	AllowedGroups []string `json:"allowedGroups"`
	// Access and RBACApplied are new in version 3; both are bound to the credentials.
	Access      []AccessEntry `json:"access,omitempty"`
	RBACApplied string        `json:"rbacApplied,omitempty"`
	CreatedAt   time.Time     `json:"createdAt"`
	UpdatedAt   time.Time     `json:"updatedAt"`
	// Sealed is the Credentials as JSON, sealed.
	Sealed []byte `json:"sealed"`
}

// aadLegacy is the additional data of version 1 records.
func aadLegacy(id, server string, insecure bool) []byte {
	return []byte("k9w/cluster/v1\x00" + id + "\x00" + server + "\x00" + fmt.Sprint(insecure))
}

// aadV2 is the additional data of version 2 records.
func aadV2(r record) []byte {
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

// aad is the additional data of version 3 (the fields of version 2, the access table and the applied manifest): every plaintext field of the record,
// in a fixed order, JSON encoded so that no field can run into the next.
func aad(r record) []byte {
	groups := r.AllowedGroups
	if groups == nil {
		groups = []string{}
	}
	b, _ := json.Marshal([]any{
		r.ID, r.DisplayName, r.Server, r.Insecure, r.AuthKind, r.CAFingerprint, groups,
		r.CreatedAt.UTC().Format(time.RFC3339Nano), r.UpdatedAt.UTC().Format(time.RFC3339Nano),
		normalAccess(r.Access), r.RBACApplied,
	})
	return append([]byte("k9w/cluster/v3\x00"), b...)
}

func (s *Store) encode(c Stored) ([]byte, error) {
	plain, err := json.Marshal(c.Creds)
	if err != nil {
		return nil, err
	}
	groups := groupNames(c.Access)
	r := record{
		V: recordVersion, ID: c.ID, DisplayName: c.DisplayName, Server: c.Creds.Server, Insecure: c.Creds.Insecure,
		AuthKind: c.Creds.AuthKind(), CAFingerprint: c.Creds.Fingerprint(), AllowedGroups: groups,
		Access: normalAccess(c.Access), RBACApplied: c.RBACApplied,
		CreatedAt: c.CreatedAt.UTC(), UpdatedAt: c.UpdatedAt.UTC(),
	}
	if r.Sealed, err = store.Seal(s.key, aad(r), plain); err != nil {
		return nil, fmt.Errorf("clusters store: sealing credentials: %w", err)
	}
	return json.Marshal(r)
}

// legacyAllowed says whether version 1 records (sealed without the group list)
// may be accepted: only in a store the migration has not run on. The marker is
// kept in the data, so anyone who can write the data could delete it to
// replay a version 1 record with edited groups. Three things keep a missing
// marker from reopening them:
//   - this Store has seen the marker, or written it (migrated), so a deletion
//     while the process runs changes nothing;
//   - a store with a version 3 record has been migrated, since that migration
//     writes the marker together with the records, and a new store gets the
//     marker at its first start, before it can hold a record;
//   - Migrate writes the marker again when it is missing.
//
// What remains: someone who removes the marker and every version 3 record while
// k9w is stopped.
func (s *Store) legacyAllowed(data map[string][]byte) bool {
	if len(data[migratedKey]) != 0 {
		s.migrated.Store(true)
		return false
	}
	if s.migrated.Load() {
		return false
	}
	for name, raw := range data {
		if !strings.HasPrefix(name, entryPrefix) {
			continue
		}
		var v struct {
			V int `json:"v"`
		}
		if json.Unmarshal(raw, &v) == nil && v.V >= recordVersion {
			return false
		}
	}
	return true
}

// decode opens one entry. legacyOK accepts a version 1 record (before Migrate
// has run); the bool result says the record was one.
func (s *Store) decode(name string, raw []byte, legacyOK bool) (Stored, bool, error) {
	var r record
	if err := json.Unmarshal(raw, &r); err != nil {
		return Stored{}, false, errors.New("not valid JSON")
	}
	if (r.V != recordVersion && r.V != v2Version && r.V != legacyVersion) || name != entryPrefix+r.ID || ValidID(r.ID) != nil {
		return Stored{}, false, errors.New("unexpected record")
	}
	legacy := r.V == legacyVersion
	if legacy && !legacyOK {
		return Stored{}, false, errors.New("an unsigned (version 1) record after the migration; it may have been put back by hand")
	}
	ad := aad(r)
	switch r.V {
	case legacyVersion:
		ad = aadLegacy(r.ID, r.Server, r.Insecure)
	case v2Version:
		ad = aadV2(r)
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
	st := Stored{ID: r.ID, DisplayName: r.DisplayName, AllowedGroups: r.AllowedGroups, Access: r.Access, RBACApplied: r.RBACApplied, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt, Creds: c}
	if r.V < recordVersion {
		// Before the access table: the allowed groups, as the table that gives them the role they had.
		st.Access, st.RBACApplied = MigrateAccess(r.AllowedGroups), AppliedBaseline
	}
	st.Access = normalAccess(st.Access)
	return st, r.V < recordVersion, nil
}

// Load reads every cluster. An entry that does not parse or decrypt is left
// out with one warning naming the entry, never its content.
func (s *Store) Load(ctx context.Context) ([]Stored, error) {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return nil, err
	}
	return s.parse(snap), nil
}

// parse reads the clusters of one snapshot, as Load does.
func (s *Store) parse(snap store.Snapshot) []Stored {
	var out []Stored
	legacyOK := s.legacyAllowed(snap.Data)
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
	return out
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

// Migrate rewrites every record older than version 3 as version 3 (the whole record
// bound to its credentials, with the access table made from its allowed groups)
// and writes the marker that makes the store refuse version
// 1 records from then on. It returns how many records it rewrote. Records that
// do not open are left alone. Call it once at start, before Load.
func (s *Store) Migrate(ctx context.Context) (int, error) {
	n := 0
	err := s.mutate(ctx, func(data map[string][]byte) error {
		n = 0
		legacyOK := s.legacyAllowed(data)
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
		if len(data[migratedKey]) == 0 {
			data[migratedKey] = []byte(time.Now().UTC().Format(time.RFC3339))
		}
		return nil
	})
	if err == nil {
		s.migrated.Store(true)
	}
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

// replaceIf is Replace for a store several processes write: it overwrites the
// cluster only while unchanged accepts what is stored, else
// store.ErrConflict.
func (s *Store) replaceIf(ctx context.Context, c Stored, unchanged func(Stored) bool) error {
	raw, err := s.encode(c)
	if err != nil {
		return err
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		cur, ok := data[entryPrefix+c.ID]
		if !ok {
			return ErrUnknown
		}
		now, _, err := s.decode(entryPrefix+c.ID, cur, s.legacyAllowed(data))
		if err != nil || !unchanged(now) {
			return store.ErrConflict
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

// normalAccess is the table with namespaces that are never nil, so that it
// encodes the same way every time.
func normalAccess(in []AccessEntry) []AccessEntry {
	if in == nil {
		return []AccessEntry{}
	}
	return cloneAccess(in)
}

// primaryAccessKey is the entry that holds the access table of the primary
// cluster (the one k9w runs in): it has no cluster.<id> record of its own.
const primaryAccessKey = "access.default"

// accessRecord is the primary cluster's access table. The table is not secret,
// but it decides who may do what, so it is bound with AES-GCM like the clusters
// are: a table edited in the store does not open and is refused at load.
type accessRecord struct {
	V           int           `json:"v"`
	Access      []AccessEntry `json:"access"`
	RBACApplied string        `json:"rbacApplied,omitempty"`
	UpdatedAt   time.Time     `json:"updatedAt"`
	Sealed      []byte        `json:"sealed"`
}

func aadAccess(r accessRecord) []byte {
	b, _ := json.Marshal([]any{normalAccess(r.Access), r.RBACApplied, r.UpdatedAt.UTC().Format(time.RFC3339Nano)})
	return append([]byte("k9w/cluster-access/v1\x00default\x00"), b...)
}

// ErrAccessTampered is returned by LoadPrimaryAccess for a record that does not
// open.
var ErrAccessTampered = errors.New("the access table of the primary cluster does not open; it may have been edited by hand")

// LoadPrimaryAccess reads the access table of the primary cluster. found is
// false when none was saved yet.
func (s *Store) LoadPrimaryAccess(ctx context.Context) (entries []AccessEntry, applied string, found bool, err error) {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return nil, "", false, err
	}
	return s.parsePrimary(snap)
}

func (s *Store) parsePrimary(snap store.Snapshot) (entries []AccessEntry, applied string, found bool, err error) {
	raw, ok := snap.Data[primaryAccessKey]
	if !ok {
		return nil, "", false, nil
	}
	var r accessRecord
	if json.Unmarshal(raw, &r) != nil || r.V != 1 {
		return nil, "", true, ErrAccessTampered
	}
	if _, err := store.Open(s.key, aadAccess(r), r.Sealed); err != nil {
		return nil, "", true, ErrAccessTampered
	}
	return normalAccess(r.Access), r.RBACApplied, true, nil
}

// SavePrimaryAccess stores the access table of the primary cluster.
func (s *Store) SavePrimaryAccess(ctx context.Context, entries []AccessEntry, applied string, now time.Time) error {
	raw, err := s.encodePrimary(entries, applied, now)
	if err != nil {
		return err
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		data[primaryAccessKey] = raw
		return nil
	})
}

func (s *Store) encodePrimary(entries []AccessEntry, applied string, now time.Time) ([]byte, error) {
	r := accessRecord{V: 1, Access: normalAccess(entries), RBACApplied: applied, UpdatedAt: now.UTC()}
	var err error
	if r.Sealed, err = store.Seal(s.key, aadAccess(r), []byte("k9w-access")); err != nil {
		return nil, err
	}
	return json.Marshal(r)
}

var errSeeded = errors.New("clusters store: the table exists")

// seedPrimaryAccess saves a first table, unless one exists: of several
// processes starting together, none may overwrite what another (or an
// administrator, meanwhile) saved. written is false when one exists.
func (s *Store) seedPrimaryAccess(ctx context.Context, entries []AccessEntry, applied string, now time.Time) (written bool, err error) {
	raw, err := s.encodePrimary(entries, applied, now)
	if err != nil {
		return false, err
	}
	err = s.mutate(ctx, func(data map[string][]byte) error {
		if _, ok := data[primaryAccessKey]; ok {
			return errSeeded
		}
		data[primaryAccessKey] = raw
		return nil
	})
	if errors.Is(err, errSeeded) {
		return false, nil
	}
	return err == nil, err
}

// savePrimaryAccessIf is SavePrimaryAccess for a store several processes
// write: while a readable table is stored it must be one unchanged accepts,
// else store.ErrConflict. A missing or refused table is replaced.
func (s *Store) savePrimaryAccessIf(ctx context.Context, entries []AccessEntry, applied string, now time.Time, unchanged func([]AccessEntry, string) bool) error {
	raw, err := s.encodePrimary(entries, applied, now)
	if err != nil {
		return err
	}
	return s.mutate(ctx, func(data map[string][]byte) error {
		cur, curApplied, found, err := s.parsePrimary(store.Snapshot{Data: data})
		if err == nil && found && !unchanged(cur, curApplied) {
			return store.ErrConflict
		}
		data[primaryAccessKey] = raw
		return nil
	})
}
