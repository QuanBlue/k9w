package store

// What a restore (internal/backup, docs/decisions/0016-backup-restore.md)
// needs from the store: the write lock and the marker of a finished restore,
// both in the keys blob, and the checks and renumbering of the user records.

import (
	"crypto/rand"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"time"
)

// Data keys of the keys blob that belong to a restore. They are never part of
// a backup.
const (
	// KeyRestoreLock holds a RestoreLock while a restore writes: the replicas
	// answer 503 to every request until it is gone or expired.
	KeyRestoreLock = "restore-lock"
	// KeyRestoreID changes with every restore. A replica that sees it change
	// reloads, so that it uses the restored keys and records.
	KeyRestoreID = "restore-id"
)

// KeyInstallation names the installation in its keys blob: random, created
// at the first start (LoadOrCreateKeys), recorded in the manifest of a backup
// and kept by a restore (the target stays itself, with the keys of the
// backup), so a preview can tell a backup of this installation from one of
// another.
const KeyInstallation = "installation-id"

// InstallationID returns the installation ID of a keys blob ("" for one made
// before k9w recorded it).
func InstallationID(data map[string][]byte) string { return string(data[KeyInstallation]) }

// UnverifiedUsers returns the names of the records of a users blob that a
// signed store with key would refuse: unreadable, or a MAC that does not
// verify (a missing one is accepted while pending). A nil key refuses signed
// records.
func UnverifiedUsers(data map[string][]byte, key []byte, pending bool) map[string]bool {
	out := map[string]bool{}
	s := NewUserStore(NewMemoryBackend())
	if key != nil {
		var err error
		if s, err = NewSignedUserStore(NewMemoryBackend(), IntegrityOptions{Key: key, Migrating: pending}); err != nil {
			for name := range data {
				out[name] = true
			}
			return out
		}
	}
	for name, raw := range data {
		var rec struct {
			MAC string `json:"mac"`
		}
		if ValidateUsername(name) != nil || json.Unmarshal(raw, &rec) != nil || (key == nil && rec.MAC != "") {
			out[name] = true
			continue
		}
		if _, bad, err := s.decode(name, raw); err != nil || bad {
			out[name] = true
		}
	}
	return out
}

// ErrRestoring refuses a write of a server while a restore replaces the state,
// or after it did (the server has not reloaded yet): the write would mix the
// state the server started with into the restored one.
var ErrRestoring = errors.New("store: a restore is replacing the state; the write is refused")

// RestoreLock is the global write lock of a restore.
//
// Hosts' clocks differ, so the lock holds no expiry time: it holds how long it
// lasts (TTLSeconds), and each reader measures that from when it first saw
// this ID (LockClock). At is the restoring host's time, shown to people, and
// used by another restore only with a wide margin (Stale).
type RestoreLock struct {
	ID         string    `json:"id"`
	TTLSeconds int64     `json:"ttlSeconds"`
	At         time.Time `json:"at"`
	By         string    `json:"by,omitempty"`
}

// TTL is how long the lock lasts.
func (l RestoreLock) TTL() time.Duration { return time.Duration(l.TTLSeconds) * time.Second }

// LockSkew is the clock difference between hosts a restore tolerates when it
// decides from another host's time that a lock is abandoned.
const LockSkew = 5 * time.Minute

// Stale reports whether a lock taken by another host is abandoned by now,
// with LockSkew of margin for the clocks: only then may another restore take
// over without 'k9w restore --unlock'.
func (l RestoreLock) Stale(now time.Time) bool {
	return now.After(l.At.Add(l.TTL() + LockSkew))
}

// ReadRestoreLock returns the lock in a keys blob, if there is one. A damaged
// lock locks nothing: it would otherwise stop every replica for good.
func ReadRestoreLock(data map[string][]byte) (RestoreLock, bool) {
	raw := data[KeyRestoreLock]
	if len(raw) == 0 {
		return RestoreLock{}, false
	}
	var l RestoreLock
	if json.Unmarshal(raw, &l) != nil || l.ID == "" || l.TTLSeconds <= 0 {
		return RestoreLock{}, false
	}
	return l, true
}

// LockClock decides for one process whether the lock of a keys blob holds:
// it does for TTL from when this process first saw its ID, by this process's
// clock. The zero value is ready; it is not safe for concurrent use.
type LockClock struct {
	id    string
	first time.Time
}

// Active returns the lock of data and whether it holds at now.
func (c *LockClock) Active(data map[string][]byte, now time.Time) (RestoreLock, bool) {
	l, ok := ReadRestoreLock(data)
	if !ok {
		c.id = ""
		return RestoreLock{}, false
	}
	if l.ID != c.id {
		c.id, c.first = l.ID, now
	}
	return l, now.Sub(c.first) < l.TTL()
}

// IntegrityKeyOf returns the integrity key of a keys blob and whether the
// one-time signing of the records is still pending there. The key is nil when
// the blob has none (a blob from before the key existed).
func IntegrityKeyOf(data map[string][]byte) (key []byte, pending bool) {
	k := data[keyIntegrity]
	if len(k) != KeySize {
		k = nil
	}
	return k, len(data[keyMigrated]) == 0
}

// KeyOf returns one 32-byte key of a keys blob by its data key ("totp-key",
// "ai-key", "conv-key", ...), or nil.
func KeyOf(data map[string][]byte, name string) []byte {
	if k := data[name]; len(k) == KeySize {
		return k
	}
	return nil
}

// Data keys of the keys blob, for callers that read a blob without the store.
const (
	DataKeyTOTP      = keyTOTP
	DataKeyAI        = keyAI
	DataKeyConv      = keyConv
	DataKeyIntegrity = keyIntegrity
)

// CheckKeys reports what is wrong with a keys blob: a key of the wrong length.
// Missing keys are not an error (an older release did not have all of them;
// the next start creates them).
func CheckKeys(data map[string][]byte) error {
	for _, k := range []string{keyTOTP, keySession, keyCSRF, keyAI, keyIntegrity, keyConv, keySessionPrevious} {
		if v, ok := data[k]; ok && len(v) != KeySize && len(v) != 0 {
			return fmt.Errorf("%w: key %q has %d bytes, want %d", ErrCorrupt, k, len(v), KeySize)
		}
	}
	if len(data[keySession]) == 0 || len(data[keyTOTP]) == 0 {
		return fmt.Errorf("%w: the keys have no session or TOTP key", ErrCorrupt)
	}
	return nil
}

// UsersSummary counts the accounts of a users blob.
type UsersSummary struct {
	Users, Admins, Disabled int
	// MaxSchema is the newest record format found (1 for records without one).
	MaxSchema int
}

// CheckUsers verifies every record of a users blob as a signed store with key
// would: the record parses, carries its own name and a format this build
// reads, and its MAC is valid (a record without one is accepted while pending
// is set). A nil key accepts unsigned records only, as a blob from before the
// integrity key. adminGroups name the groups counted as admins.
func CheckUsers(data map[string][]byte, key []byte, pending bool, adminGroups ...string) (UsersSummary, error) {
	var sum UsersSummary
	var s *UserStore
	if key != nil {
		var err error
		if s, err = NewSignedUserStore(NewMemoryBackend(), IntegrityOptions{Key: key, Migrating: pending}); err != nil {
			return sum, err
		}
	} else {
		s = NewUserStore(NewMemoryBackend())
	}
	for _, name := range slices.Sorted(maps.Keys(data)) {
		raw := data[name]
		if err := ValidateUsername(name); err != nil {
			return sum, fmt.Errorf("%w: %q is not a user name", ErrCorrupt, name)
		}
		var rec struct {
			Schema int    `json:"schema"`
			MAC    string `json:"mac"`
		}
		if err := json.Unmarshal(raw, &rec); err != nil {
			return sum, fmt.Errorf("%w: user %q: %v", ErrCorrupt, name, err)
		}
		if key == nil && rec.MAC != "" {
			return sum, fmt.Errorf("%w: user %q is signed but the keys have no integrity key", ErrIntegrity, name)
		}
		if rec.Schema > UserSchemaPasskeys {
			return sum, fmt.Errorf("%w: user %q has record format %d; this k9w reads up to %d", ErrNewerSchema, name, rec.Schema, UserSchemaPasskeys)
		}
		u, bad, err := s.decode(name, raw)
		if err != nil {
			return sum, err
		}
		if bad {
			return sum, fmt.Errorf("%w: user %q does not verify with the integrity key of the same backup", ErrIntegrity, name)
		}
		sum.Users++
		if slices.ContainsFunc(u.Groups, func(g string) bool { return slices.Contains(adminGroups, g) }) && !u.Disabled {
			sum.Admins++
		}
		if u.Disabled {
			sum.Disabled++
		}
		sum.MaxSchema = max(sum.MaxSchema, max(rec.Schema, 1))
	}
	return sum, nil
}

// ErrNewerSchema is returned for a record of a format newer than this build.
var ErrNewerSchema = errors.New("store: record written by a newer k9w")

// RestampUsers prepares the records of a users blob to replace current, the
// blob now stored. Each record gets a version (User.Ver) above both its own
// and the current record's of the same name, so the rollback check of a
// process that has not reloaded yet does not take it for an older copy; and a
// session epoch above both, which ends every session of the account. An
// account that is not stored now, or is stored with another ID (deleted, maybe
// made again, after the backup), may have issued cookies with epochs above
// both that nothing records any more: its epoch jumps by at least 2^32 (plus a
// random amount), out of reach of any of them. No clock
// is used: the restoring host's may be ahead of the servers', and a version in
// their future would make a later Create there (which starts at the server's
// time) look like a rollback. A process's rollback memory starts empty with
// every reload, which follows the restore. The records are then written in
// this build's format and signed with key (nil: left unsigned, for a blob
// without an integrity key; the next start signs them). data must have passed
// CheckUsers.
func RestampUsers(data, current map[string][]byte, key []byte) (map[string][]byte, error) {
	s := NewUserStore(NewMemoryBackend())
	if key != nil {
		var err error
		if s, err = NewSignedUserStore(NewMemoryBackend(), IntegrityOptions{Key: key, Migrating: true}); err != nil {
			return nil, err
		}
	}
	out := make(map[string][]byte, len(data))
	for name, raw := range data {
		var u User
		if err := json.Unmarshal(raw, &u); err != nil {
			return nil, fmt.Errorf("%w: user %q: %v", ErrCorrupt, name, err)
		}
		var cur struct {
			ID           string `json:"id"`
			Ver          uint64 `json:"ver"`
			SessionEpoch uint64 `json:"sessionEpoch"`
		}
		c, ok := current[name]
		if ok {
			_ = json.Unmarshal(c, &cur) // a damaged current record has nothing to stay above
		}
		step := uint64(1)
		if !ok || cur.ID != u.ID {
			// The epochs this account reached after the backup are unknown.
			var b [4]byte
			if _, err := rand.Read(b[:]); err != nil {
				return nil, err
			}
			step = 1<<32 + uint64(binary.BigEndian.Uint32(b[:]))
		}
		u.MAC = ""
		u.Ver = max(u.Ver, cur.Ver) + 1
		u.SessionEpoch = max(u.SessionEpoch, cur.SessionEpoch) + step
		enc, err := s.encodeUser(u)
		if err != nil {
			return nil, err
		}
		out[name] = enc
	}
	return out, nil
}
