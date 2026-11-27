package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"runtime/debug"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/crypto/argon2"
)

// PasswordParams are argon2id parameters.
type PasswordParams struct {
	Memory  uint32 // KiB
	Time    uint32
	Threads uint8
	SaltLen uint32
	KeyLen  uint32
}

// DefaultPasswordParams match spec 8.1: m=64 MiB, t=3, p=2.
var DefaultPasswordParams = PasswordParams{Memory: 64 * 1024, Time: 3, Threads: 2, SaltLen: 16, KeyLen: 32}

// Password length policy. The maximum bounds the work an attacker can make
// the server do per attempt.
const (
	MinPasswordLen = 12  // characters
	MaxPasswordLen = 256 // bytes
)

// Limits on parameters read from a stored hash, so a corrupt or hostile
// record cannot make one verification exhaust memory or CPU.
const (
	maxHashMemory  = 128 * 1024
	maxHashTime    = 16
	maxHashThreads = 16
)

var (
	errPasswordShort   = fmt.Errorf("password must have at least %d characters", MinPasswordLen)
	errPasswordLong    = fmt.Errorf("password must have at most %d bytes", MaxPasswordLen)
	errPasswordInvalid = errors.New("password must be valid UTF-8 without control characters")
	errBadHash         = errors.New("auth: malformed password hash")
)

// CheckPasswordPolicy enforces the length policy and rejects control
// characters (usually a pasted newline or terminal escape).
func CheckPasswordPolicy(pw string) error {
	if !utf8.ValidString(pw) {
		return errPasswordInvalid
	}
	if len(pw) > MaxPasswordLen {
		return errPasswordLong
	}
	if utf8.RuneCountInString(pw) < MinPasswordLen {
		return errPasswordShort
	}
	for _, r := range pw {
		if unicode.IsControl(r) {
			return errPasswordInvalid
		}
	}
	return nil
}

func (p PasswordParams) orDefault() PasswordParams {
	if p == (PasswordParams{}) {
		return DefaultPasswordParams
	}
	return p
}

// HashPassword returns the PHC string for pw with a random salt.
func HashPassword(pw string, p PasswordParams) (string, error) {
	p = p.orDefault()
	salt := make([]byte, p.SaltLen)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}
	key := argon2.IDKey([]byte(pw), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
	collect(p.Memory)
	b64 := base64.RawStdEncoding
	return fmt.Sprintf("$argon2id$v=%d$m=%d,t=%d,p=%d$%s$%s",
		argon2.Version, p.Memory, p.Time, p.Threads, b64.EncodeToString(salt), b64.EncodeToString(key)), nil
}

func parseUint(s, prefix string, max uint64) (uint64, error) {
	v, ok := strings.CutPrefix(s, prefix)
	if !ok {
		return 0, errBadHash
	}
	n, err := strconv.ParseUint(v, 10, 32)
	if err != nil || n == 0 || n > max {
		return 0, errBadHash
	}
	return n, nil
}

// parseHash parses "$argon2id$v=19$m=..,t=..,p=..$salt$key".
func parseHash(s string) (PasswordParams, []byte, []byte, error) {
	parts := strings.Split(s, "$")
	if len(parts) != 6 || parts[0] != "" || parts[1] != "argon2id" || parts[2] != "v="+strconv.Itoa(argon2.Version) {
		return PasswordParams{}, nil, nil, errBadHash
	}
	ps := strings.Split(parts[3], ",")
	if len(ps) != 3 {
		return PasswordParams{}, nil, nil, errBadHash
	}
	m, err1 := parseUint(ps[0], "m=", maxHashMemory)
	t, err2 := parseUint(ps[1], "t=", maxHashTime)
	th, err3 := parseUint(ps[2], "p=", maxHashThreads)
	if err := errors.Join(err1, err2, err3); err != nil {
		return PasswordParams{}, nil, nil, errBadHash
	}
	b64 := base64.RawStdEncoding.Strict()
	salt, err := b64.DecodeString(parts[4])
	if err != nil || len(salt) < 8 || len(salt) > 64 {
		return PasswordParams{}, nil, nil, errBadHash
	}
	key, err := b64.DecodeString(parts[5])
	if err != nil || len(key) < 16 || len(key) > 64 {
		return PasswordParams{}, nil, nil, errBadHash
	}
	p := PasswordParams{Memory: uint32(m), Time: uint32(t), Threads: uint8(th), SaltLen: uint32(len(salt)), KeyLen: uint32(len(key))}
	return p, salt, key, nil
}

// argon2Verify is the key derivation used for verification; tests count
// calls to prove unknown users take the same path.
var argon2Verify = argon2.IDKey

// verifyPassword reports whether pw matches the PHC hash, and the hash's
// parameters (so the caller can rehash when they are outdated).
func verifyPassword(encoded, pw string) (bool, PasswordParams, error) {
	p, salt, key, err := parseHash(encoded)
	if err != nil {
		return false, PasswordParams{}, err
	}
	got := argon2Verify([]byte(pw), salt, p.Time, p.Memory, p.Threads, p.KeyLen)
	collect(p.Memory)
	return subtle.ConstantTimeCompare(got, key) == 1, p, nil
}

// collect frees an argon2 work area (memory KiB) and returns it to the OS at
// once. Otherwise the next run's 64 MiB allocation can become resident
// before the previous one is released: two are resident (about 150 MB
// measured, GOMEMLIMIT or not), which a 128 MiB container does not survive.
func collect(memory uint32) {
	if memory >= 8<<10 {
		debug.FreeOSMemory()
	}
}

// hashLimiter bounds concurrent argon2 runs. Each run allocates the full
// memory parameter (64 MiB by default) and the pod limit is 128 MiB, so by
// default one runs at a time and a few more may wait briefly. Beyond that the
// caller answers 429 rather than queueing without bound.
type hashLimiter struct {
	slots   chan struct{}
	waiting atomic.Int32
	maxWait int32
	timeout time.Duration
}

var errHashBusy = errors.New("auth: password hashing at capacity")

func newHashLimiter(concurrent, queue int, timeout time.Duration) *hashLimiter {
	return &hashLimiter{slots: make(chan struct{}, concurrent), maxWait: int32(queue), timeout: timeout}
}

func (h *hashLimiter) acquire(ctx context.Context) (func(), error) {
	release := func() { <-h.slots }
	select {
	case h.slots <- struct{}{}:
		return release, nil
	default:
	}
	if h.waiting.Add(1) > h.maxWait {
		h.waiting.Add(-1)
		return nil, errHashBusy
	}
	defer h.waiting.Add(-1)
	ctx, cancel := context.WithTimeout(ctx, h.timeout)
	defer cancel()
	select {
	case h.slots <- struct{}{}:
		return release, nil
	case <-ctx.Done():
		return nil, errHashBusy
	}
}
