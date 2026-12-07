package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"errors"
)

// ErrDecrypt is returned by Open when a ciphertext does not open: wrong key,
// wrong additional data, or corrupt bytes. It says nothing more on purpose.
var ErrDecrypt = errors.New("store: cannot decrypt")

// Hooks for tests: the standard library never fails on these for valid input.
var (
	aesNewCipher = aes.NewCipher
	randRead     = rand.Read
)

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != KeySize {
		return nil, errors.New("store: encryption key must be 32 bytes")
	}
	b, err := aesNewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

// Seal encrypts plaintext with AES-256-GCM under key, bound to aad, and
// returns a random 12-byte nonce followed by the ciphertext. Secrets at rest
// (TOTP secrets, assistant API keys) all use it, each with its own aad so that
// a ciphertext copied to another record does not open there.
func Seal(key, aad, plaintext []byte) ([]byte, error) {
	g, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := randRead(nonce); err != nil {
		return nil, err
	}
	return g.Seal(nonce, nonce, plaintext, aad), nil
}

// Open reverses Seal. Any failure other than a bad key length is ErrDecrypt.
func Open(key, aad, sealed []byte) ([]byte, error) {
	g, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(sealed) < g.NonceSize()+g.Overhead() {
		return nil, ErrDecrypt
	}
	pt, err := g.Open(nil, sealed[:g.NonceSize()], sealed[g.NonceSize():], aad)
	if err != nil {
		return nil, ErrDecrypt
	}
	return pt, nil
}
