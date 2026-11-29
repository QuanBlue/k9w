package auth

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/hotp"
	"github.com/pquerna/otp/totp"
)

// TOTP parameters (spec 8.2): 6 digits, 30 s step, ±1 step.
const (
	totpPeriod     = 30
	totpSkew       = 1
	totpSecretSize = 20 // 160 bits, RFC 4226 recommendation
)

// newTOTPKey returns a fresh base32 secret and its otpauth:// URL.
func newTOTPKey(issuer, account string) (secret, url string, err error) {
	raw := make([]byte, totpSecretSize)
	if _, err := rand.Read(raw); err != nil {
		return "", "", err
	}
	k, err := totp.Generate(totp.GenerateOpts{
		Issuer: issuer, AccountName: account, Period: totpPeriod,
		Secret: raw, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1,
	})
	if err != nil {
		return "", "", err
	}
	return k.Secret(), k.URL(), nil
}

func isDigits(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for i := 0; i < n; i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// matchTOTP checks code against the steps around now and returns the
// matching step. A step at or before lastStep is never accepted: an accepted
// code cannot be replayed, and neither can any older one. All candidate steps
// are computed every time.
func matchTOTP(secret, code string, now time.Time, lastStep int64) (int64, bool) {
	code = strings.TrimSpace(code)
	if !isDigits(code, 6) {
		return 0, false
	}
	cur := now.Unix() / totpPeriod
	found := int64(-1)
	for d := int64(-totpSkew); d <= totpSkew; d++ {
		step := cur + d
		if step < 0 {
			continue
		}
		want, err := hotp.GenerateCodeCustom(secret, uint64(step), hotp.ValidateOpts{Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		if err != nil {
			return 0, false
		}
		if subtle.ConstantTimeCompare([]byte(want), []byte(code)) == 1 && step > lastStep && step > found {
			found = step
		}
	}
	return found, found >= 0
}

// TOTP secrets at rest: "v1:" + base64(nonce || AES-256-GCM ciphertext). The
// username is the additional data, so a ciphertext copied into another user's
// record does not decrypt.
const totpEncPrefix = "v1:"

var errTOTPDecrypt = errors.New("auth: cannot decrypt TOTP secret")

func totpAAD(username string) []byte { return []byte("k9w/totp/v1\x00" + username) }

func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != 32 {
		return nil, errors.New("auth: TOTP key must be 32 bytes")
	}
	b, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(b)
}

func sealTOTPSecret(key []byte, username, secret string) (string, error) {
	g, err := newGCM(key)
	if err != nil {
		return "", err
	}
	nonce := make([]byte, g.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return "", err
	}
	ct := g.Seal(nonce, nonce, []byte(secret), totpAAD(username))
	return totpEncPrefix + base64.RawStdEncoding.EncodeToString(ct), nil
}

func openTOTPSecret(key []byte, username, enc string) (string, error) {
	g, err := newGCM(key)
	if err != nil {
		return "", err
	}
	s, ok := strings.CutPrefix(enc, totpEncPrefix)
	if !ok {
		return "", errTOTPDecrypt
	}
	raw, err := base64.RawStdEncoding.DecodeString(s)
	if err != nil || len(raw) < g.NonceSize()+g.Overhead() {
		return "", errTOTPDecrypt
	}
	pt, err := g.Open(nil, raw[:g.NonceSize()], raw[g.NonceSize():], totpAAD(username))
	if err != nil {
		return "", errTOTPDecrypt
	}
	return string(pt), nil
}

// Recovery codes: 10 codes of 20 base32 characters (100 bits each), shown as
// xxxxx-xxxxx-xxxxx-xxxxx. With 100 bits of entropy an unsalted fast hash is
// safe against offline guessing; the username is mixed in so equal codes of
// two users hash differently.
const (
	recoveryCodeCount = 10
	recoveryCodeLen   = 20
	recoveryAlphabet  = "abcdefghijklmnopqrstuvwxyz234567"
)

func newRecoveryCodes(username string) (codes, hashes []string, err error) {
	for range recoveryCodeCount {
		raw := make([]byte, recoveryCodeLen)
		if _, err := rand.Read(raw); err != nil {
			return nil, nil, err
		}
		var sb strings.Builder
		for i, b := range raw {
			if i > 0 && i%5 == 0 {
				sb.WriteByte('-')
			}
			sb.WriteByte(recoveryAlphabet[b&31]) // 256 is a multiple of 32: uniform
		}
		code := sb.String()
		norm, _ := normalizeRecoveryCode(code)
		codes = append(codes, code)
		hashes = append(hashes, hashRecoveryCode(username, norm))
	}
	return codes, hashes, nil
}

func normalizeRecoveryCode(s string) (string, bool) {
	if len(s) > 64 {
		return "", false
	}
	var sb strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '-' || c == ' ':
			continue
		case c >= 'A' && c <= 'Z':
			c += 'a' - 'A'
		}
		if !strings.ContainsRune(recoveryAlphabet, rune(c)) {
			return "", false
		}
		sb.WriteByte(c)
	}
	if sb.Len() != recoveryCodeLen {
		return "", false
	}
	return sb.String(), true
}

func hashRecoveryCode(username, norm string) string {
	h := sha256.Sum256([]byte("k9w/recovery/v1\x00" + username + "\x00" + norm))
	return hex.EncodeToString(h[:])
}

// consumeRecoveryCode removes the hash matching code. Every stored hash is
// compared, so the time does not depend on which one matched.
func consumeRecoveryCode(hashes []string, username, code string) ([]string, bool) {
	norm, ok := normalizeRecoveryCode(code)
	if !ok {
		return hashes, false
	}
	want := []byte(hashRecoveryCode(username, norm))
	idx := -1
	for i, h := range hashes {
		if subtle.ConstantTimeCompare([]byte(h), want) == 1 {
			idx = i
		}
	}
	if idx < 0 {
		return hashes, false
	}
	out := make([]string, 0, len(hashes)-1)
	out = append(out, hashes[:idx]...)
	return append(out, hashes[idx+1:]...), true
}
