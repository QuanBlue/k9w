package backup

// The public-key recipient of a backup (ADR 0017): X25519, the design of
// age's X25519 recipient (age-encryption.org/v1, "X25519 recipient type"),
// with its own label so a stanza of one format is never taken for the
// other's:
//
//	ephemeral   a new X25519 key pair for every file and recipient
//	shared      X25519(ephemeral secret, recipient)            (all zero: refused)
//	wrap key    HKDF-SHA256(ikm shared, salt share || recipient, "k9w-backup/v1 X25519")
//	stanza key  ChaCha20-Poly1305(wrap key, nonce 0, file key)
//
// The nonce can be zero because the wrap key is used once: it depends on the
// ephemeral key. The keys are written as age writes them ("age1..." and
// "AGE-SECRET-KEY-1...", bech32), so age-keygen makes a key pair for k9w.
//
// A file has either one passphrase stanza or one to 16 X25519 stanzas, never
// both: the cluster holds the public keys only, so that the bucket and the
// cluster together do not open a scheduled backup; a passphrase next to them
// would open the same file with a guess, the weakest link of the two. (age
// refuses an scrypt stanza next to any other for the same reason.)

import (
	"bufio"
	"bytes"
	"crypto/ecdh"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"strings"

	"golang.org/x/crypto/chacha20poly1305"
)

const (
	x25519Type  = "X25519"
	x25519Label = "k9w-backup/v1 X25519"
	// RecipientPrefix and IdentityPrefix are the human-readable parts of the
	// key strings (age's).
	recipientHRP = "age"
	identityHRP  = "age-secret-key-"
	// maxRecipients bounds the X25519 stanzas of a file (and the header's
	// recipients in general).
	maxRecipients = 16
	// MaxRecipients is maxRecipients for the callers.
	MaxRecipients = maxRecipients
)

// X25519Recipient is a public key a backup is encrypted to.
type X25519Recipient struct{ pub *ecdh.PublicKey }

// X25519Identity is the private key that opens a backup encrypted to its
// public key.
type X25519Identity struct{ priv *ecdh.PrivateKey }

// ParseRecipient reads an "age1..." public key.
func ParseRecipient(s string) (*X25519Recipient, error) {
	hrp, data, err := bech32Decode(strings.TrimSpace(s))
	if err != nil {
		return nil, fmt.Errorf("backup: recipient: %w", err)
	}
	if hrp != recipientHRP || len(data) != 32 {
		return nil, errors.New("backup: a recipient is an age X25519 public key (age1...)")
	}
	pub, err := ecdh.X25519().NewPublicKey(data)
	if err != nil {
		return nil, fmt.Errorf("backup: recipient: %w", err)
	}
	// A low-order point makes every shared secret zero: whoever knows the
	// file key format could open the file. crypto/ecdh refuses the zero
	// result, so one exchange with any scalar finds such a point.
	if _, err := lowOrderProbe.ECDH(pub); err != nil {
		return nil, errors.New("backup: recipient: not a usable X25519 public key (low order)")
	}
	return &X25519Recipient{pub: pub}, nil
}

// ParseRecipients reads public keys separated by commas, spaces or new lines.
func ParseRecipients(s string) ([]*X25519Recipient, error) {
	var out []*X25519Recipient
	seen := map[string]bool{}
	for _, f := range strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\r' || r == '\t' }) {
		r, err := ParseRecipient(f)
		if err != nil {
			return nil, err
		}
		if k := r.String(); !seen[k] {
			seen[k] = true
			out = append(out, r)
		}
	}
	if len(out) > maxRecipients {
		return nil, fmt.Errorf("backup: at most %d recipients", maxRecipients)
	}
	return out, nil
}

// String is the "age1..." form.
func (r *X25519Recipient) String() string {
	s, _ := bech32Encode(recipientHRP, r.pub.Bytes())
	return s
}

// GenerateIdentity makes a new key pair.
func GenerateIdentity() (*X25519Identity, error) {
	k, err := genX25519()
	if err != nil {
		return nil, err
	}
	return &X25519Identity{priv: k}, nil
}

// ParseIdentity reads an "AGE-SECRET-KEY-1..." private key.
func ParseIdentity(s string) (*X25519Identity, error) {
	hrp, data, err := bech32Decode(strings.TrimSpace(s))
	if err != nil {
		// The error of the decoder never holds the key.
		return nil, fmt.Errorf("backup: identity: %w", err)
	}
	if hrp != identityHRP || len(data) != 32 {
		return nil, errors.New("backup: an identity is an age X25519 secret key (AGE-SECRET-KEY-1...)")
	}
	k, err := ecdh.X25519().NewPrivateKey(data)
	if err != nil {
		return nil, errors.New("backup: identity: not a valid key")
	}
	return &X25519Identity{priv: k}, nil
}

// maxIdentityFile bounds an identity file (age-keygen writes about 190 bytes
// a key).
const maxIdentityFile = 64 << 10

// ParseIdentities reads the identities of an age identity file: one
// "AGE-SECRET-KEY-1..." a line; empty lines and lines starting with '#' are
// skipped. Anything else is an error that does not quote the line (it may
// hold a key).
func ParseIdentities(r io.Reader) (Identities, error) {
	var out Identities
	sc := bufio.NewScanner(io.LimitReader(r, maxIdentityFile+1))
	n, size := 0, 0
	for sc.Scan() {
		n++
		line := strings.TrimSpace(sc.Text())
		size += len(sc.Bytes()) + 1
		if size > maxIdentityFile {
			return nil, errors.New("backup: the identity file is too large")
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		id, err := ParseIdentity(line)
		if err != nil {
			return nil, fmt.Errorf("backup: identity file, line %d: not an age X25519 secret key (AGE-SECRET-KEY-1...)", n)
		}
		out = append(out, id)
		if len(out) > maxRecipients {
			return nil, fmt.Errorf("backup: at most %d identities", maxRecipients)
		}
	}
	if err := sc.Err(); err != nil {
		return nil, errors.New("backup: the identity file cannot be read")
	}
	if len(out) == 0 {
		return nil, errors.New("backup: no identity (AGE-SECRET-KEY-1...) found")
	}
	return out, nil
}

// String is the "AGE-SECRET-KEY-1..." form. Handle it as the secret it is.
func (id *X25519Identity) String() string {
	s, _ := bech32Encode(identityHRP, id.priv.Bytes())
	return strings.ToUpper(s)
}

// Recipient is the public key of id.
func (id *X25519Identity) Recipient() *X25519Recipient {
	return &X25519Recipient{pub: id.priv.PublicKey()}
}

func x25519WrapKey(shared, share, recipient []byte) ([]byte, error) {
	if subtle.ConstantTimeCompare(shared, make([]byte, len(shared))) == 1 {
		return nil, errors.New("backup: X25519 gave the zero point")
	}
	salt := make([]byte, 0, 64)
	salt = append(append(salt, share...), recipient...)
	return hkdf.Key(sha256.New, shared, salt, x25519Label, chacha20poly1305.KeySize)
}

func (r *X25519Recipient) wrap(fileKey []byte) (stanza, error) {
	eph, err := genX25519()
	if err != nil {
		return stanza{}, err
	}
	shared, err := eph.ECDH(r.pub)
	if err != nil {
		return stanza{}, err
	}
	share := eph.PublicKey().Bytes()
	k, err := x25519WrapKey(shared, share, r.pub.Bytes())
	if err != nil {
		return stanza{}, err
	}
	aead, err := chacha20poly1305.New(k)
	if err != nil {
		return stanza{}, err
	}
	return stanza{Type: x25519Type, Share: share, Key: aead.Seal(nil, make([]byte, chacha20poly1305.NonceSize), fileKey, nil)}, nil
}

// checkX25519 is the strict form of an X25519 stanza: its two fields at their
// sizes and nothing of another kind.
func checkX25519(s stanza) error {
	if len(s.Share) != 32 || len(s.Key) != fileKeySize+tagSize ||
		s.KDF != "" || s.Salt != nil || s.Time != 0 || s.MemoryKiB != 0 || s.Threads != 0 || s.Nonce != nil {
		return fmt.Errorf("%w: unexpected X25519 stanza", ErrTampered)
	}
	return nil
}

func (id *X25519Identity) unwrap(s stanza) ([]byte, error) {
	if s.Type != x25519Type {
		return nil, ErrNoMatch
	}
	if err := checkX25519(s); err != nil {
		return nil, err
	}
	share, err := ecdh.X25519().NewPublicKey(s.Share)
	if err != nil {
		return nil, fmt.Errorf("%w: unexpected X25519 stanza", ErrTampered)
	}
	shared, err := id.priv.ECDH(share)
	if err != nil {
		return nil, fmt.Errorf("%w: unexpected X25519 stanza", ErrTampered)
	}
	k, err := x25519WrapKey(shared, s.Share, id.priv.PublicKey().Bytes())
	if err != nil {
		return nil, fmt.Errorf("%w: unexpected X25519 stanza", ErrTampered)
	}
	aead, err := chacha20poly1305.New(k)
	if err != nil {
		return nil, err
	}
	fk, err := aead.Open(nil, make([]byte, chacha20poly1305.NonceSize), s.Key, nil)
	if err != nil {
		// Another recipient's stanza, or a changed one: they cannot be told
		// apart, as in age.
		return nil, ErrNoMatch
	}
	return fk, nil
}

// Identities is several identities: the first that opens a stanza wins.
type Identities []*X25519Identity

func (ids Identities) unwrap(s stanza) ([]byte, error) {
	err := ErrNoMatch
	for _, id := range ids {
		k, e := id.unwrap(s)
		if e == nil {
			return k, nil
		}
		if !errors.Is(e, ErrNoMatch) {
			return nil, e
		}
		err = e
	}
	return nil, err
}

// Tracked is Identities that remember which one opened a file (Used), so
// the safety backup of a restore can be encrypted to that key alone.
type Tracked struct {
	ids  Identities
	used *X25519Identity
}

// Track wraps ids.
func Track(ids Identities) *Tracked { return &Tracked{ids: ids} }

func (t *Tracked) unwrap(s stanza) ([]byte, error) {
	err := ErrNoMatch
	for _, id := range t.ids {
		k, e := id.unwrap(s)
		if e == nil {
			t.used = id
			return k, nil
		}
		if !errors.Is(e, ErrNoMatch) {
			return nil, e
		}
		err = e
	}
	return nil, err
}

// Used is the identity that opened the file, or nil.
func (t *Tracked) Used() *X25519Identity { return t.used }

// Recipients are the public keys of ids, for the safety backup of a restore:
// it is encrypted to the keys that opened the backup.
func (ids Identities) Recipients() []Recipient {
	out := make([]Recipient, 0, len(ids))
	for _, id := range ids {
		out = append(out, id.Recipient())
	}
	return out
}

// MultiRecipient encrypts to several recipients at once (a Recipient that
// stands for a list, for RestoreOptions).
type MultiRecipient []Recipient

func (m MultiRecipient) wrap([]byte) (stanza, error) {
	return stanza{}, errors.New("backup: a MultiRecipient is expanded, not wrapped")
}

// expand flattens MultiRecipients.
func expand(rs []Recipient) []Recipient {
	var out []Recipient
	for _, r := range rs {
		if m, ok := r.(MultiRecipient); ok {
			out = append(out, expand(m)...)
			continue
		}
		out = append(out, r)
	}
	return out
}

// lowOrderProbe is a fixed scalar for the low-order check of ParseRecipient
// (any valid private key does).
var lowOrderProbe = func() *ecdh.PrivateKey {
	k, err := ecdh.X25519().NewPrivateKey(bytes.Repeat([]byte{0x5a}, 32))
	if err != nil {
		panic(err)
	}
	return k
}()

// genX25519 makes a new X25519 key; a var so a test can make it fail.
var genX25519 = func() (*ecdh.PrivateKey, error) { return ecdh.X25519().GenerateKey(rand.Reader) }
