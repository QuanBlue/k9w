package auth

// One-time enrollment links replace an initial password: an admin (console or
// `k9w user add|link`) hands the owner of an account a link, the owner opens
// it, chooses a password and then sets up the second factor (or, after a
// password reset, signs in with the one they have). The link works once and
// for EnrollLinkTTL. Only the SHA-256 of its secret is stored, in the user
// record. The secret is in the URL fragment, which browsers never send to a
// server, so it reaches no access log on the way.

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// EnrollLinkTTL is how long an enrollment link can be used.
const EnrollLinkTTL = 72 * time.Hour

// enrollFragment is what the page reads from the address.
const enrollFragment = "#enroll="

var errInvalidLink = &Error{Status: http.StatusForbidden, Code: "invalid_link", Message: "this link was already used, replaced or has expired; ask an administrator for a new one"}

// enrollRandRead fills the secret of a link; a variable for the tests.
var enrollRandRead = rand.Read

// NewEnrollLink makes a link for the account name: the token to hand to its
// owner and what to store in the record. now fixes the expiry.
func NewEnrollLink(name string, now time.Time) (token string, link *store.EnrollLink, err error) {
	b := make([]byte, 32)
	if _, err := enrollRandRead(b); err != nil {
		return "", nil, err
	}
	secret := base64.RawURLEncoding.EncodeToString(b)
	return name + "." + secret, &store.EnrollLink{Hash: linkHash(name, secret), Expires: now.Add(EnrollLinkTTL).UTC().Truncate(time.Second)}, nil
}

// EnrollURL is the address of a link on the k9w at base (the external URL,
// with its base path, with or without a trailing slash).
func EnrollURL(base, token string) string {
	return strings.TrimRight(base, "/") + "/" + enrollFragment + token
}

func linkHash(name, secret string) string {
	h := sha256.Sum256([]byte("k9w/enroll/v1\x00" + name + "\x00" + secret))
	return hex.EncodeToString(h[:])
}

// splitLinkToken splits a token into the username and the secret. A username
// may hold dots; the secret never does.
func splitLinkToken(token string) (name, secret string, ok bool) {
	i := strings.LastIndexByte(token, '.')
	if i <= 0 || i == len(token)-1 {
		return "", "", false
	}
	name, secret = token[:i], token[i+1:]
	return name, secret, store.ValidateUsername(name) == nil
}

// linkValid reports whether u has the unexpired link with this secret.
func linkValid(u store.User, secret string, now time.Time) bool {
	return !u.Disabled && u.Enroll != nil && now.Before(u.Enroll.Expires) &&
		subtle.ConstantTimeCompare([]byte(u.Enroll.Hash), []byte(linkHash(u.Username, secret))) == 1
}

// setEnrollLink gives u a link in place of its password: the old password stops
// working and every session of the account ends.
func setEnrollLink(u *store.User, link *store.EnrollLink) {
	u.PasswordHash = ""
	u.MustChangePassword = false
	u.Enroll = link
	u.SessionEpoch++
}

type enrollLinkRequest struct {
	Token string `json:"token"`
	// Password, when present, uses the link; without it the request only
	// says whose link it is.
	Password *string `json:"password"`
}

// handleEnrollLink serves POST /api/auth/enroll-link. Without a password it
// answers {username, expiresAt} for a valid link. With one it sets the
// password, uses the link up and goes on as a sign-in does, to enrollment of a
// second factor or to the one the account has.
func (s *Service) handleEnrollLink(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, true); err != nil {
		return err
	}
	var req enrollLinkRequest
	if err := decode(r, &req, false); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	if err := s.allowIP(ip, now, s.forwardedUntrusted(r)); err != nil {
		s.refused("", ip, audit.EnrollLink, "reason=rate_limited")
		return err
	}
	name, secret, ok := splitLinkToken(req.Token)
	var u store.User
	if ok {
		var err error
		u, err = s.users.Get(r.Context(), name)
		switch {
		case errors.Is(err, store.ErrNotFound):
			ok = false
		case err != nil:
			s.log.Error("auth: reading user record", "err", err)
			return ErrUnavailable
		default:
			ok = linkValid(u, secret, now)
		}
	}
	if !ok {
		// The name in a bad token is not logged: it is whatever was typed.
		s.record("", ip, audit.EnrollLink, audit.Denied)
		return errInvalidLink
	}
	if req.Password == nil {
		writeJSON(w, http.StatusOK, map[string]any{"username": u.Username, "expiresAt": u.Enroll.Expires.UTC().Format(time.RFC3339)})
		return nil
	}
	if err := CheckPasswordPolicy(u.Username, *req.Password); err != nil {
		return invalid("weak_password", err.Error())
	}
	release, err := s.hashes.acquire(r.Context(), hashClass{client: hashClient(ip), prio: true})
	if err != nil {
		return busy()
	}
	hash, err := hashPasswordFn(*req.Password, s.params)
	release()
	if err != nil {
		return err
	}
	u, err = s.users.Update(r.Context(), name, func(cur *store.User) error {
		if !linkValid(*cur, secret, now) {
			return errStale // used or replaced meanwhile
		}
		cur.PasswordHash = hash
		cur.Enroll = nil
		cur.MustChangePassword = false
		cur.SessionEpoch++
		return nil
	})
	s.invalidate(name)
	switch {
	case errors.Is(err, errStale), errors.Is(err, store.ErrNotFound):
		s.record(name, ip, audit.EnrollLink, audit.Denied)
		return errInvalidLink
	case err != nil:
		s.log.Error("auth: using an enrollment link", "err", err)
		s.record(name, ip, audit.EnrollLink, audit.Failure)
		return ErrUnavailable
	}
	s.clearDelays(r.Context(), u.Username)
	if err := s.groups.Validate(u.Groups); err != nil {
		s.record(u.Username, ip, audit.EnrollLink, audit.Denied)
		return ErrGroupNotAllowed
	}
	st, next := s.afterPassword(u)
	if st == stageFull {
		// Without a required factor the link still goes on to enrollment.
		st, next = stageEnroll, "enroll_totp"
	}
	p, err := newPayload(u, st, now)
	if err != nil {
		return err
	}
	if err := setCookieFn(s, w, p, now); err != nil {
		return err
	}
	s.record(u.Username, ip, audit.EnrollLink, audit.Success)
	s.writeNext(w, u, st, next, recentFailures{})
	return nil
}
