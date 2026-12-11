// Package store persists k9w user accounts and keys.
//
// Both live in versioned key/value blobs (a Backend): a Kubernetes Secret in
// production, a JSON file for local development. Every write is a
// compare-and-swap on the blob version, so concurrent writers (the server and
// the `k9w user` CLI) never overwrite each other's changes.
//
//	users := store.NewUserStore(backend)           // Users interface
//	keys, err := store.LoadOrCreateKeys(ctx, kb)   // TOTP, session and CSRF keys
//
// The store does not cache. Callers that read on every request cache on their
// side and accept the staleness that implies.
package store

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"
)

// Errors returned by the store. Compare with errors.Is.
var (
	ErrNotFound        = errors.New("store: not found")
	ErrForbidden       = errors.New("store: forbidden")
	ErrExists          = errors.New("store: already exists")
	ErrConflict        = errors.New("store: concurrent modification")
	ErrInvalidUsername = errors.New("store: invalid username")
	ErrCorrupt         = errors.New("store: corrupt record")
)

// MaxUsernameLen bounds usernames. Kubernetes allows 253 bytes for a Secret
// key; 64 keeps audit lines and impersonated names short.
const MaxUsernameLen = 64

// User is one account, stored as JSON under its username.
type User struct {
	Username string `json:"username"`
	// ID is random and set by Create, so that sessions of a deleted account
	// never match a later account with the same name. Accounts made before it
	// existed have none.
	ID                 string   `json:"id,omitempty"`
	PasswordHash       string   `json:"passwordHash"`
	Groups             []string `json:"groups"`
	TOTP               TOTP     `json:"totp"`
	RecoveryCodeHashes []string `json:"recoveryCodeHashes"`
	SessionEpoch       uint64   `json:"sessionEpoch"`
	Disabled           bool     `json:"disabled"`
	// MustChangePassword is set when an admin (or `k9w user ... --temporary`)
	// chose the password: the first login can only change it.
	MustChangePassword bool `json:"mustChangePassword,omitempty"`
	// Ver counts the writes of the record. It is under the MAC, and a signed
	// store refuses a record whose Ver is lower than one it has already seen
	// (rollback to an older signed copy while k9w runs; integrity.go). Records
	// made before it existed have 0.
	Ver uint64 `json:"ver,omitempty"`
	// Passkeys are the WebAuthn credentials of the account: second factors
	// equal to TOTP.
	Passkeys []Passkey `json:"passkeys,omitempty"`
	// Enroll, when set, is a one-time enrollment link: the account has no
	// password until its owner opens the link and chooses one.
	Enroll *EnrollLink `json:"enroll,omitempty"`
	// Schema is the version of the record's format, set by the store when it
	// writes: absent (version 1), UserSchemaPasskeys when the record holds
	// passkeys, or UserSchemaLinks when it holds an enrollment link. An account
	// without either therefore keeps the format older releases read. A record of a newer version than this build knows is
	// refused like a tampered one (integrity.go).
	Schema int `json:"schema,omitempty"`
	// MAC is the HMAC-SHA256 of the record under the integrity key. It is set
	// when the record is written and cleared when it is read; code outside
	// the store never sees it.
	MAC string `json:"mac,omitempty"`
}

// TOTP is the second-factor state of a user.
type TOTP struct {
	Enabled   bool   `json:"enabled"`
	SecretEnc string `json:"secretEnc,omitempty"`
	// LastStep is the 30 s time step of the last accepted code. A code for
	// this step or an earlier one is rejected, which blocks replay. Kept in the
	// record (not in memory) so it survives restarts and is updated by the same
	// compare-and-swap that accepts the code.
	LastStep int64 `json:"lastStep,omitempty"`
}

// Passkey is one registered WebAuthn credential. The store treats it as
// opaque: ID names it, and Data is the credential (key, counter, label, dates)
// sealed by internal/auth, bound to the account and the ID.
type Passkey struct {
	ID   string `json:"id"`
	Data string `json:"data"`
}

// Record formats. UserSchemaLatest is the newest this build reads and writes.
const (
	UserSchemaPasskeys = 2
	UserSchemaLinks    = 3
	UserSchemaLatest   = UserSchemaLinks
)

// EnrollLink is a pending one-time enrollment link. The link itself is never
// stored: only the SHA-256 of its secret.
type EnrollLink struct {
	Hash    string    `json:"hash"`
	Expires time.Time `json:"expires"`
}

// HasSecondFactor reports whether the account has TOTP or a passkey. It does
// not say whether that factor can be used on this server.
func (u User) HasSecondFactor() bool { return u.TOTP.Enabled || len(u.Passkeys) > 0 }

// Clone returns a deep copy.
func (u User) Clone() User {
	u.Groups = slices.Clone(u.Groups)
	u.RecoveryCodeHashes = slices.Clone(u.RecoveryCodeHashes)
	u.Passkeys = slices.Clone(u.Passkeys)
	if u.Enroll != nil {
		e := *u.Enroll
		u.Enroll = &e
	}
	return u
}

// ValidateUsername accepts 1–64 bytes of lowercase letters, digits, '-', '_'
// and '.', starting and ending with a letter or digit. Such a name is a valid
// Secret data key and contains no ':', so "k9w:"+name cannot collide with a
// Kubernetes system or ServiceAccount user.
func ValidateUsername(name string) error {
	if len(name) == 0 || len(name) > MaxUsernameLen {
		return fmt.Errorf("%w: must be 1-%d characters", ErrInvalidUsername, MaxUsernameLen)
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9':
		case c == '-' || c == '_' || c == '.':
			if i == 0 || i == len(name)-1 {
				return fmt.Errorf("%w: must start and end with a letter or digit", ErrInvalidUsername)
			}
		default:
			return fmt.Errorf("%w: only a-z, 0-9, '-', '_' and '.' are allowed", ErrInvalidUsername)
		}
	}
	return nil
}

// Users is the account store.
type Users interface {
	// Get returns the user or ErrNotFound.
	Get(ctx context.Context, name string) (User, error)
	// List returns all users sorted by name.
	List(ctx context.Context) ([]User, error)
	// Create adds a user under a new random ID or returns ErrExists.
	Create(ctx context.Context, u User) error
	// Update applies fn to the current record and writes it with a
	// compare-and-swap, re-reading and re-running fn on conflict. fn may run
	// more than once and must only modify the record it is given. If fn returns
	// an error nothing is written and that error is returned.
	Update(ctx context.Context, name string, fn func(*User) error) (User, error)
	// Delete removes a user or returns ErrNotFound.
	Delete(ctx context.Context, name string) error
}

// UsersBudget is how much the records of all accounts may take together in the
// Secret k9w-users (1 MiB at most). A change that would pass it is refused
// beforehand, so that other account changes do not fail once the Secret is full.
// Records are small except for passkeys (up to about 6 KiB each).
const UsersBudget = 800 << 10

// UsersSize is the size of the records of all accounts, as JSON. It leaves out
// the integrity MAC of each record (about 100 bytes), which UsersBudget has room
// for.
func UsersSize(ctx context.Context, users Users) (int, error) {
	list, err := users.List(ctx)
	if err != nil {
		return 0, err
	}
	n := 0
	for _, u := range list {
		raw, err := json.Marshal(u)
		if err != nil {
			return 0, err
		}
		n += len(raw) + len(u.Username) + 100
	}
	return n, nil
}

// maxRetries bounds compare-and-swap retries. Writers are humans and logins,
// so more than a handful of conflicts in a row means something is wrong.
const maxRetries = 10

// userVerTime is the lowest Ver that can be a time (2001-09-09 in
// milliseconds): the accounts of a store without integrity checks, and those
// made before Ver began at the creation time, count from 0.
const userVerTime = 1e12

// CreatedAbout is when the account was made, as Create noted it in Ver, or the
// zero time when that is not known. Each write since then adds a millisecond,
// and a restore may move it forward, never back: nothing from before the
// account was made is later than it.
func (u User) CreatedAbout() time.Time {
	if u.Ver < userVerTime || u.Ver > math.MaxInt64 {
		return time.Time{}
	}
	return time.UnixMilli(int64(u.Ver))
}

// UserStore implements Users on a Backend, one key per user.
type UserStore struct {
	b Backend
	// in is nil for a store without integrity checks (tests, tools).
	in *userIntegrity
}

// NewUserStore returns a Users backed by b.
func NewUserStore(b Backend) *UserStore { return &UserStore{b: b} }

var _ Users = (*UserStore)(nil)

// decodeUser reads a record. With integrity on, a record whose MAC is wrong
// (or missing outside the migration) is returned disabled and without groups,
// so that it cannot log in; see integrity.go.
func (s *UserStore) decodeUser(name string, raw []byte) (User, error) {
	u, _, err := s.decode(name, raw)
	return u, err
}

func (s *UserStore) encodeUser(u User) ([]byte, error) {
	if u.Groups == nil {
		u.Groups = []string{}
	}
	if u.RecoveryCodeHashes == nil {
		u.RecoveryCodeHashes = []string{}
	}
	// The format version follows from the content (the migration is lazy: a
	// record changes format only when it first needs to).
	u.Schema = 0
	if len(u.Passkeys) > 0 {
		u.Schema = UserSchemaPasskeys
	} else {
		u.Passkeys = nil
	}
	if u.Enroll != nil {
		u.Schema = UserSchemaLinks
	}
	if err := s.signUser(&u); err != nil {
		return nil, err
	}
	return json.Marshal(u)
}

// Get implements Users.
func (s *UserStore) Get(ctx context.Context, name string) (User, error) {
	if err := ValidateUsername(name); err != nil {
		return User{}, ErrNotFound
	}
	snap, err := s.b.Load(ctx)
	if err != nil {
		return User{}, err
	}
	raw, ok := snap.Data[name]
	if !ok {
		return User{}, ErrNotFound
	}
	return s.decodeUser(name, raw)
}

// List implements Users.
func (s *UserStore) List(ctx context.Context) ([]User, error) {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]User, 0, len(snap.Data))
	for name, raw := range snap.Data {
		u, err := s.decodeUser(name, raw)
		if err != nil {
			return nil, err
		}
		out = append(out, u)
	}
	slices.SortFunc(out, func(a, b User) int {
		return cmp.Compare(a.Username, b.Username)
	})
	return out, nil
}

// mutate runs a compare-and-swap loop over the whole blob.
func (s *UserStore) mutate(ctx context.Context, fn func(data map[string][]byte) error) error {
	for range maxRetries {
		snap, err := s.b.Load(ctx)
		if err != nil {
			return err
		}
		data := make(map[string][]byte, len(snap.Data)+1)
		for k, v := range snap.Data {
			data[k] = v
		}
		if err := fn(data); err != nil {
			return err
		}
		err = s.b.Save(ctx, snap, data)
		if errors.Is(err, ErrConflict) {
			continue
		}
		return err
	}
	return ErrConflict
}

// Create implements Users.
func (s *UserStore) Create(ctx context.Context, u User) error {
	if err := ValidateUsername(u.Username); err != nil {
		return err
	}
	u.ID = rand.Text()
	if s.in != nil {
		// The version starts at the creation time, not at 1: an account that
		// is deleted and created again must stay above the versions other
		// processes (replicas) have seen of the old one.
		u.Ver = uint64(time.Now().UnixMilli())
	}
	raw, err := s.encodeUser(u)
	if err != nil {
		return err
	}
	err = s.mutate(ctx, func(data map[string][]byte) error {
		if _, ok := data[u.Username]; ok {
			return ErrExists
		}
		data[u.Username] = raw
		return nil
	})
	if err == nil && s.in != nil {
		s.in.reset(u.Username, u.Ver)
	}
	return err
}

// Update implements Users.
func (s *UserStore) Update(ctx context.Context, name string, fn func(*User) error) (User, error) {
	if err := ValidateUsername(name); err != nil {
		return User{}, ErrNotFound
	}
	var out User
	err := s.mutate(ctx, func(data map[string][]byte) error {
		raw, ok := data[name]
		if !ok {
			return ErrNotFound
		}
		u, bad, err := s.decode(name, raw)
		if err != nil {
			return err
		}
		if bad {
			// Never sign a record that failed verification: that would
			// turn the tampered content into a valid one.
			return fmt.Errorf("%w: user %q", ErrIntegrity, name)
		}
		if err := fn(&u); err != nil {
			return err
		}
		if u.Username != name {
			return errors.New("store: update must not rename a user")
		}
		if s.in != nil {
			u.Ver++
		}
		enc, err := s.encodeUser(u)
		if err != nil {
			return err
		}
		data[name] = enc
		out = u
		return nil
	})
	if err != nil {
		return User{}, err
	}
	if s.in != nil {
		s.in.advance(name, out.Ver)
	}
	return out, nil
}

// Delete implements Users.
func (s *UserStore) Delete(ctx context.Context, name string) error {
	if err := ValidateUsername(name); err != nil {
		return ErrNotFound
	}
	err := s.mutate(ctx, func(data map[string][]byte) error {
		if _, ok := data[name]; !ok {
			return ErrNotFound
		}
		delete(data, name)
		return nil
	})
	if err == nil && s.in != nil {
		s.in.forget(name)
	}
	return err
}
