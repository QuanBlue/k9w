// Package integrity signs and verifies stored records with HMAC-SHA256.
//
// k9w keeps its accounts and settings where an operator or a misconfigured
// role may be able to write them (a JSON file next to the users file, a
// Kubernetes Secret). Base64 is not protection: without a MAC anyone who can
// write the record can add a group to a user. A record carries
// MAC = HMAC-SHA256(key, domain || 0x00 || canonical JSON of the record), where
// the key is "integrity-key" in the keys blob (users.keys.json, Secret
// k9w-keys) and the domain names the record ("user/alice", "settings"), so a
// valid record cannot be moved to another name.
//
// The package is small and free of other k9w imports on purpose: anything
// that stores a record an attacker should not be able to edit (the
// multi-cluster agent stores cluster credentials) can use Sign and Verify.
package integrity

import (
	"bytes"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
)

// KeySize is the length of the key in bytes.
const KeySize = 32

// Verify errors. Compare with errors.Is.
var (
	// ErrMissing: the record carries no MAC.
	ErrMissing = errors.New("integrity: record is not signed")
	// ErrInvalid: the MAC does not match the record.
	ErrInvalid = errors.New("integrity: MAC does not match the record")
)

var jsonMarshal = json.Marshal

// Canonical returns the canonical JSON of v: v encoded, decoded into generic
// values and encoded again, so that object keys are sorted and the bytes do
// not depend on struct field order or on insignificant whitespace. Numbers
// keep their text.
func Canonical(v any) ([]byte, error) {
	b, err := jsonMarshal(v)
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.UseNumber()
	var g any
	if err := dec.Decode(&g); err != nil {
		return nil, err
	}
	return json.Marshal(g)
}

func mac(key []byte, domain string, v any) ([]byte, error) {
	if len(key) != KeySize {
		return nil, errors.New("integrity: key must be 32 bytes")
	}
	c, err := Canonical(v)
	if err != nil {
		return nil, err
	}
	h := hmac.New(sha256.New, key)
	h.Write([]byte(domain))
	h.Write([]byte{0})
	h.Write(c)
	return h.Sum(nil), nil
}

// Sign returns the base64 MAC of v under key, bound to domain. The record v
// must not contain its own MAC (clear that field before signing).
func Sign(key []byte, domain string, v any) (string, error) {
	m, err := mac(key, domain, v)
	if err != nil {
		return "", err
	}
	return base64.RawStdEncoding.EncodeToString(m), nil
}

// Verify checks sig against v: ErrMissing for an empty sig, ErrInvalid for a
// wrong or malformed one. The comparison takes constant time.
func Verify(key []byte, domain string, v any, sig string) error {
	if sig == "" {
		return ErrMissing
	}
	want, err := mac(key, domain, v)
	if err != nil {
		return err
	}
	got, err := base64.RawStdEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, want) {
		return ErrInvalid
	}
	return nil
}
