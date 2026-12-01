package store

// What a restore (internal/backup, docs/decisions/0016-backup-restore.md)
// needs from the store: the write lock and the marker of a finished restore,
// both in the keys blob, and the checks and renumbering of the user records.

import (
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

// RestoreLock is the global write lock of a restore.
type RestoreLock struct {
	ID    string    `json:"id"`
	Until time.Time `json:"until"`
	By    string    `json:"by,omitempty"`
}

// ActiveRestoreLock returns the lock in a keys blob, if there is one that has
// not expired at now.
func ActiveRestoreLock(data map[string][]byte, now time.Time) (RestoreLock, bool) {
	raw := data[KeyRestoreLock]
	if len(raw) == 0 {
		return RestoreLock{}, false
	}
	var l RestoreLock
	if json.Unmarshal(raw, &l) != nil || l.ID == "" {
		// A damaged lock locks nothing: it would otherwise stop every
		// replica for good.
		return RestoreLock{}, false
	}
	if !now.Before(l.Until) {
		return l, false
	}
	return l, true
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
// integrity key. adminGroup names the group counted as admins.
func CheckUsers(data map[string][]byte, key []byte, pending bool, adminGroup string) (UsersSummary, error) {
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
		if slices.Contains(u.Groups, adminGroup) && !u.Disabled {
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
// and the current record's of the same name, and above the time in
// milliseconds (what Create starts at), so the rollback check of a running
// process never takes the restored record for an older copy; and a session
// epoch above both, which ends every session of the account. The records are
// then written in this build's format and signed with key (nil: left
// unsigned, for a blob without an integrity key; the next start signs them).
// data must have passed CheckUsers.
func RestampUsers(data, current map[string][]byte, key []byte, now time.Time) (map[string][]byte, error) {
	s := NewUserStore(NewMemoryBackend())
	if key != nil {
		var err error
		if s, err = NewSignedUserStore(NewMemoryBackend(), IntegrityOptions{Key: key, Migrating: true}); err != nil {
			return nil, err
		}
	}
	floor := uint64(max(now.UnixMilli(), 0))
	out := make(map[string][]byte, len(data))
	for name, raw := range data {
		var u User
		if err := json.Unmarshal(raw, &u); err != nil {
			return nil, fmt.Errorf("%w: user %q: %v", ErrCorrupt, name, err)
		}
		var cur struct {
			Ver          uint64 `json:"ver"`
			SessionEpoch uint64 `json:"sessionEpoch"`
		}
		if c, ok := current[name]; ok {
			_ = json.Unmarshal(c, &cur) // a damaged current record has nothing to stay above
		}
		u.MAC = ""
		u.Ver = max(u.Ver, cur.Ver, floor) + 1
		u.SessionEpoch = max(u.SessionEpoch, cur.SessionEpoch) + 1
		enc, err := s.encodeUser(u)
		if err != nil {
			return nil, err
		}
		out[name] = enc
	}
	return out, nil
}
