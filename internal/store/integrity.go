package store

// Integrity of the user records (internal/integrity has the primitives).
//
// Each record carries a MAC under Keys.Integrity. Reading checks it:
//
//   - valid: the record loads;
//   - missing, while the one-time migration is pending (the key was created
//     by this upgrade): accepted, and MigrateIntegrity signs it;
//   - missing afterwards, or wrong: the record is tampered. It is returned
//     disabled and without groups, so nobody logs in with it, the violation is
//     reported once, and nothing crashes. Update refuses it (ErrIntegrity), so
//     a tampered record is never signed; an admin deletes and recreates the
//     account.
//
// A record whose format version (User.Schema) is newer than this build knows
// is treated the same way, valid MAC or not: reading it in part would drop what
// the newer release stored, and writing it back would sign the loss. An older
// release fails closed on a record with passkeys for the same reason: the
// fields it does not know break the MAC.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/integrity"
	"github.com/QuanBlue/k9w/internal/roles"
)

// ErrIntegrity is returned when a record fails its integrity check and the
// operation would have trusted it.
var ErrIntegrity = errors.New("store: integrity check failed")

// IntegrityOptions turns on integrity checks for a UserStore.
type IntegrityOptions struct {
	// Key is Keys.Integrity.
	Key []byte
	// Migrating accepts records without a MAC (Keys.IntegrityPending).
	Migrating bool
	// OnViolation is called with the username of a record that failed the
	// check, once per distinct stored content. It must not block.
	OnViolation func(name string)
}

type userIntegrity struct {
	key         []byte
	migrating   atomic.Bool
	onViolation func(string)

	mu       sync.Mutex
	reported map[string]string // username -> MAC (or "") last reported
	// seen is the highest User.Ver this process has read or written per user.
	// A validly signed record below it is a rollback. It lives in memory: a
	// rollback done while k9w is stopped is not seen (docs/security.md).
	seen map[string]uint64
}

// advance raises the highest version seen for name.
func (in *userIntegrity) advance(name string, ver uint64) {
	in.mu.Lock()
	if ver > in.seen[name] {
		in.seen[name] = ver
	}
	in.mu.Unlock()
}

// reset sets the version of a record just created.
func (in *userIntegrity) reset(name string, ver uint64) {
	in.mu.Lock()
	in.seen[name] = ver
	in.mu.Unlock()
}

func (in *userIntegrity) forget(name string) {
	in.mu.Lock()
	delete(in.seen, name)
	in.mu.Unlock()
}

// stale reports whether ver is below one already seen for name; otherwise it
// records ver.
func (in *userIntegrity) stale(name string, ver uint64) bool {
	in.mu.Lock()
	defer in.mu.Unlock()
	if ver < in.seen[name] {
		return true
	}
	in.seen[name] = ver
	return false
}

// NewSignedUserStore returns a Users that signs what it writes and verifies
// what it reads.
func NewSignedUserStore(b Backend, o IntegrityOptions) (*UserStore, error) {
	if len(o.Key) != KeySize {
		return nil, fmt.Errorf("store: integrity key must be %d bytes", KeySize)
	}
	in := &userIntegrity{key: o.Key, onViolation: o.OnViolation, reported: map[string]string{}, seen: map[string]uint64{}}
	in.migrating.Store(o.Migrating)
	return &UserStore{b: b, in: in}, nil
}

// NewUserStoreWithKeys is NewSignedUserStore with the integrity key of keys.
func NewUserStoreWithKeys(b Backend, keys *Keys, onViolation func(name string)) (*UserStore, error) {
	return NewSignedUserStore(b, IntegrityOptions{Key: keys.Integrity, Migrating: keys.IntegrityPending, OnViolation: onViolation})
}

// integritySign is a hook for tests: Sign only fails for values that cannot be
// encoded, which a stored record never is.
var integritySign = integrity.Sign

func userDomain(name string) string { return "user/" + name }

// signUser sets u.MAC. A store without integrity leaves it empty.
func (s *UserStore) signUser(u *User) error {
	u.MAC = ""
	if s.in == nil {
		return nil
	}
	mac, err := integritySign(s.in.key, userDomain(u.Username), *u)
	if err != nil {
		return err
	}
	u.MAC = mac
	return nil
}

// decode parses one record and checks its MAC. bad is true when the record
// failed the check; the returned user is then the disabled stand-in.
func (s *UserStore) decode(name string, raw []byte) (u User, bad bool, err error) {
	u, bad, err = s.decodeRaw(name, raw)
	if err == nil && !bad {
		// The group names of older releases (k9w:admin, k9w:app-admin) are
		// migrated on every read, after the MAC was checked on the record as
		// stored: the next write stores and signs the new names.
		u.Groups, _ = roles.MigrateGroups(u.Groups)
	}
	return u, bad, err
}

func (s *UserStore) decodeRaw(name string, raw []byte) (u User, bad bool, err error) {
	if err := json.Unmarshal(raw, &u); err != nil {
		return User{}, false, fmt.Errorf("%w: user %q: %v", ErrCorrupt, name, err)
	}
	if u.Username != name {
		// A record stored under another key would let one user's data stand
		// in for another's.
		return User{}, false, fmt.Errorf("%w: user %q: record carries a different username", ErrCorrupt, name)
	}
	sig := u.MAC
	u.MAC = ""
	if u.Schema > UserSchemaLatest {
		if s.in != nil {
			s.in.violation(name, "schema:"+sig)
		}
		return refused(name, u), true, nil
	}
	if s.in == nil {
		return u, false, nil
	}
	err = integrity.Verify(s.in.key, userDomain(name), u, sig)
	if err == nil || (errors.Is(err, integrity.ErrMissing) && s.in.migrating.Load()) {
		if err != nil || !s.in.stale(name, u.Ver) {
			return u, false, nil
		}
		// Validly signed but older than what this process has seen: a
		// rollback to an earlier copy of the record.
		sig = "rollback:" + sig
	}
	s.in.violation(name, sig)
	return refused(name, u), true, nil
}

// refused is the stand-in for a record that must not be trusted.
func refused(name string, u User) User {
	return User{Username: name, ID: u.ID, PasswordHash: u.PasswordHash, Groups: []string{}, RecoveryCodeHashes: []string{}, Disabled: true}
}

func (in *userIntegrity) violation(name, mac string) {
	in.mu.Lock()
	seen, ok := in.reported[name]
	in.reported[name] = mac
	in.mu.Unlock()
	if (!ok || seen != mac) && in.onViolation != nil {
		in.onViolation(name)
	}
}

// MigrateIntegrity signs every record that has no MAC, in one compare-and-swap,
// and returns how many it signed. Records with a wrong MAC are left as they
// are. It does nothing on a store without integrity. Call it with the keys
// backend once at start while Keys.IntegrityPending is set: it then records the
// end of the migration there (FinishIntegrityMigration).
func (s *UserStore) MigrateIntegrity(ctx context.Context) (int, error) {
	if s.in == nil {
		return 0, nil
	}
	n := 0
	err := s.mutate(ctx, func(data map[string][]byte) error {
		n = 0
		for name, raw := range data {
			u, bad, err := s.decode(name, raw)
			if err != nil {
				return err
			}
			if bad {
				continue
			}
			var rec struct {
				MAC string `json:"mac"`
			}
			_ = json.Unmarshal(raw, &rec)
			if rec.MAC != "" {
				continue
			}
			enc, err := s.encodeUser(u)
			if err != nil {
				return err
			}
			data[name] = enc
			n++
		}
		return nil
	})
	return n, err
}

// FinishIntegrityMigration records in the keys blob that the one-time signing
// is done, and makes the store refuse unsigned records from now on.
func (s *UserStore) FinishIntegrityMigration(ctx context.Context, keys Backend) error {
	if s.in == nil {
		return nil
	}
	for range maxRetries {
		snap, err := keys.Load(ctx)
		if err != nil {
			return err
		}
		data := make(map[string][]byte, len(snap.Data)+1)
		for k, v := range snap.Data {
			data[k] = v
		}
		if len(data[keyMigrated]) == 0 {
			data[keyMigrated] = []byte(time.Now().UTC().Format(time.RFC3339))
			if err := keys.Save(ctx, snap, data); errors.Is(err, ErrConflict) {
				continue
			} else if err != nil {
				return err
			}
		}
		s.in.migrating.Store(false)
		return nil
	}
	return ErrConflict
}
