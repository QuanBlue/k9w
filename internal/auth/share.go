package auth

// Sessions and sealed data that processes with the same keys hand to each
// other: a port forward made on one replica is served by another, which has to
// check the login it was made in (docs/decisions/0015-central-state.md).

import (
	"context"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"

	"golang.org/x/crypto/chacha20poly1305"
)

// sharedKeyLabel derives the key of shared data from a session key, so that no
// sealed record opens as a cookie, or a cookie as a record.
const sharedKeyLabel = "k9w/shared-record/v1"

var errBadShared = errors.New("auth: the shared data cannot be opened")

type sharedSession struct {
	P        payload  `json:"p"`
	Username string   `json:"u"`
	Groups   []string `json:"g"`
}

// ExportSession returns what ImportSession needs to check sess in another
// process. It holds the session ID: keep it only sealed (SealShared).
func (s *Service) ExportSession(sess Session) ([]byte, error) {
	if sess.p.SID == "" || sess.p.Stage != stageFull {
		return nil, ErrUnauthenticated
	}
	return json.Marshal(sharedSession{P: sess.p, Username: sess.Username, Groups: sess.Groups})
}

// ImportSession rebuilds a session another process exported. It says nothing
// about whether the session is still good: pass it to RevalidateShared before
// every use.
func (s *Service) ImportSession(data []byte) (Session, error) {
	var in sharedSession
	if json.Unmarshal(data, &in) != nil || in.P.V != payloadVersion || in.P.SID == "" || in.P.Stage != stageFull ||
		in.Username == "" || in.P.User != in.Username {
		return Session{}, ErrUnauthenticated
	}
	if in.Groups == nil {
		in.Groups = []string{}
	}
	return Session{Username: in.Username, Groups: in.Groups, ExpiresAt: s.expiry(in.P), p: in.P}, nil
}

// RevalidateShared is Revalidate for a session that may be newer than what this
// process last read of its account: a refusal is checked again against a fresh
// read.
func (s *Service) RevalidateShared(ctx context.Context, sess Session) (Session, error) {
	cur, err := s.Revalidate(ctx, sess)
	if err == nil || errors.Is(err, ErrUnavailable) {
		return cur, err
	}
	s.invalidate(sess.Username)
	return s.Revalidate(ctx, sess)
}

func (s *Service) sharedAEAD(sessionKey []byte) (cipher.AEAD, error) {
	m := hmac.New(sha256.New, sessionKey)
	m.Write([]byte(sharedKeyLabel))
	return chacha20poly1305.NewX(m.Sum(nil))
}

// SealShared encrypts data for processes with the same session keys, bound to
// aad: it opens only with the same aad.
func (s *Service) SealShared(aad, data []byte) ([]byte, error) {
	if len(s.keys.Session) == 0 {
		return nil, errors.New("auth: no session key")
	}
	a, err := s.sharedAEAD(s.keys.Session[0])
	if err != nil {
		return nil, err
	}
	out := make([]byte, a.NonceSize(), a.NonceSize()+len(data)+a.Overhead())
	if _, err := rand.Read(out); err != nil {
		return nil, err
	}
	return a.Seal(out, out, data, aad), nil
}

// OpenShared decrypts what SealShared sealed with any of the session keys.
func (s *Service) OpenShared(aad, sealed []byte) ([]byte, error) {
	for _, k := range s.keys.Session {
		a, err := s.sharedAEAD(k)
		if err != nil {
			return nil, err
		}
		if len(sealed) < a.NonceSize()+a.Overhead() {
			break
		}
		if data, err := a.Open(nil, sealed[:a.NonceSize()], sealed[a.NonceSize():], aad); err == nil {
			return data, nil
		}
	}
	return nil, errBadShared
}
