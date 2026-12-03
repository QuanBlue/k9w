package auth

import (
	"context"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/chacha20poly1305"

	"github.com/QuanBlue/k9w/internal/store"
)

// stage is how far a login has got. Only stageFull authenticates requests.
type stage uint8

const (
	stageNone   stage = iota
	stageTOTP         // password accepted, TOTP code pending
	stageEnroll       // password accepted, TOTP enrollment pending
	stageFull         // session established
	// stageChangePw: password accepted, but it is a temporary one (set by an
	// admin); only POST /api/auth/password may follow, then TOTP.
	stageChangePw
)

// payload is the cookie content. It is sealed with XChaCha20-Poly1305, so
// the client can neither read nor change it. Times are Unix seconds.
type payload struct {
	V    int    `json:"v"`
	SID  string `json:"sid"`
	User string `json:"u"`
	// UID is the account's random ID (store.User.ID).
	UID    string `json:"uid,omitempty"`
	Epoch  uint64 `json:"e"`
	Stage  stage  `json:"st"`
	Issued int64  `json:"iat"`
	Seen   int64  `json:"ls"`
	StepUp int64  `json:"su,omitempty"`
	// LID is random per login and kept when a step-up replaces the session
	// (LoginID). Absent from the cookies of older releases.
	LID string `json:"lid,omitempty"`
	// Rot: a step-up replaced an earlier session of this login, and what is
	// still open on that one follows the whole login (CheckOpen).
	Rot bool `json:"rot,omitempty"`
	// Pending is the TOTP secret during enrollment, between "start" and
	// "confirm". The cookie is encrypted, so it stays confidential.
	Pending string `json:"pe,omitempty"`
}

// matches reports whether the cookie belongs to this very account, not an
// earlier one of the same name, and to its current epoch.
func (p payload) matches(u store.User) bool {
	return u.ID == p.UID && u.SessionEpoch == p.Epoch
}

const (
	payloadVersion  = 1
	cookieVersion   = 0x01
	maxCookieLength = 4096
)

var errBadCookie = errors.New("auth: invalid session cookie")

// codec seals and opens cookies. aeads[0] seals; all are tried to open.
type codec struct {
	aeads []cipher.AEAD
	aad   []byte
}

func newCodec(keys [][]byte) (*codec, error) {
	if len(keys) == 0 {
		return nil, errors.New("auth: no session key")
	}
	c := &codec{aad: cookieAAD(CookieName, "/")}
	for _, k := range keys {
		a, err := chacha20poly1305.NewX(k)
		if err != nil {
			return nil, err
		}
		c.aeads = append(c.aeads, a)
	}
	return c, nil
}

// cookieAAD binds the ciphertext to the cookie name and format version and,
// under a base path, to that path, so a cookie of one instance does not open
// in another that shares the keys. The root value is unchanged from v1.
func cookieAAD(name, path string) []byte {
	if path == "/" {
		return []byte(name + "\x00v1")
	}
	return []byte(name + "\x00v1\x00" + path)
}

// bind sets the cookie the codec seals for.
func (c *codec) bind(name, path string) { c.aad = cookieAAD(name, path) }

func (c *codec) seal(p payload) (string, error) {
	pt, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	a := c.aeads[0]
	out := make([]byte, 1+a.NonceSize(), 1+a.NonceSize()+len(pt)+a.Overhead())
	out[0] = cookieVersion
	if _, err := rand.Read(out[1:]); err != nil {
		return "", err
	}
	out = a.Seal(out, out[1:1+a.NonceSize()], pt, c.aad)
	return base64.RawURLEncoding.EncodeToString(out), nil
}

func (c *codec) open(s string) (payload, error) {
	if len(s) == 0 || len(s) > maxCookieLength {
		return payload{}, errBadCookie
	}
	raw, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || len(raw) < 1 || raw[0] != cookieVersion {
		return payload{}, errBadCookie
	}
	raw = raw[1:]
	for _, a := range c.aeads {
		if len(raw) < a.NonceSize()+a.Overhead() {
			return payload{}, errBadCookie
		}
		pt, err := a.Open(nil, raw[:a.NonceSize()], raw[a.NonceSize():], c.aad)
		if err != nil {
			continue
		}
		var p payload
		if err := json.Unmarshal(pt, &p); err != nil || p.V != payloadVersion || p.SID == "" || p.User == "" {
			return payload{}, errBadCookie
		}
		return p, nil
	}
	return payload{}, errBadCookie
}

// ID names the login session without giving away its cookie's session ID. It
// changes when a step-up replaces the session. "" for the zero Session.
func (s Session) ID() string {
	if s.p.SID == "" {
		return ""
	}
	h := sha256.Sum256([]byte("k9w/session-ref/v1\x00" + s.p.SID))
	return base64.RawURLEncoding.EncodeToString(h[:18])
}

// LoginID names the login a session belongs to. Unlike ID it stays the same
// when a step-up replaces the session (the new session keeps the account and
// the time of the login), and it differs for every other login, also of the
// same account in another browser. "" for the zero Session.
func (s Session) LoginID() string {
	if s.p.SID == "" {
		return ""
	}
	if s.p.LID != "" {
		h := sha256.Sum256([]byte("k9w/login-ref/v2\x00" + s.p.LID))
		return base64.RawURLEncoding.EncodeToString(h[:18])
	}
	// A cookie of an older release: the account and the second of the login.
	h := sha256.Sum256([]byte("k9w/login-ref/v1\x00" + s.p.UID + "\x00" + s.p.User + "\x00" + strconv.FormatInt(s.p.Issued, 10)))
	return base64.RawURLEncoding.EncodeToString(h[:18])
}

// loginRefPrefix marks the entry of a whole login in the session table, the
// revocation list and the shared activity, next to those of its sessions. It is
// a reference (store.SessionRef keeps it as it is); no session ID looks so.
const loginRefPrefix = "h:login."

func loginRef(p payload) string { return loginRefPrefix + Session{p: p}.LoginID() }

// StepUpAt is when the session's last second-factor verification was made;
// zero when it has none.
func (s Session) StepUpAt() time.Time { return unixTime(s.p.StepUp) }

func newSessionID() (string, error) {
	b := make([]byte, 18)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// csrfToken is HMAC(csrfKey, sid): nothing to store server-side, and a token
// is useless for any other session.
func csrfToken(key []byte, sid string) string {
	m := hmac.New(sha256.New, key)
	m.Write([]byte("k9w/csrf/v1\x00" + sid))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

// sessionTable is the small in-memory state that stateless cookies cannot
// carry: logged-out and replaced session IDs, and the latest activity per
// session so a long-lived WebSocket sees what later HTTP requests did.
// Step-up is not kept here: only the cookie of a request proves it.
// Losing it (restart, eviction) only makes sessions end sooner. Revoked IDs
// are also written to the revocation list (store.Revocations) and loaded at
// start, so a logged-out cookie stays refused after a restart.
//
// The table is keyed by session reference (store.SessionRef), like the shared
// state, so that the two can be compared. Methods take an ID or a reference.
type sessionTable struct {
	mu  sync.Mutex
	max int
	m   map[string]*sessionEntry
}

type sessionEntry struct {
	seen    time.Time
	expires time.Time
	revoked bool
	// rotated marks an ID that a step-up replaced with a new one.
	rotated bool
}

func newSessionTable(max int) *sessionTable {
	return &sessionTable{max: max, m: map[string]*sessionEntry{}}
}

// load adds persisted revocations at start.
func (t *sessionTable) load(m map[string]store.Revocation) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for id, r := range m {
		t.m[store.SessionRef(id)] = &sessionEntry{revoked: true, rotated: r.Rotated, expires: r.Expires}
	}
}

func (t *sessionTable) pruneLocked(now time.Time) {
	for k, e := range t.m {
		if !now.Before(e.expires) {
			delete(t.m, k)
		}
	}
}

// makeRoomLocked frees one slot, evicting the least recently seen live
// session. Revoked entries are never evicted. It reports false when full of
// revoked entries.
func (t *sessionTable) makeRoomLocked(now time.Time) bool {
	if len(t.m) < t.max {
		return true
	}
	t.pruneLocked(now)
	if len(t.m) < t.max {
		return true
	}
	var victim string
	var vt time.Time
	for k, e := range t.m {
		if !e.revoked && (vt.IsZero() || e.seen.Before(vt)) {
			victim, vt = k, e.seen
		}
	}
	if victim == "" {
		return false
	}
	delete(t.m, victim)
	return true
}

// touch records activity. It returns false if sid is revoked.
func (t *sessionTable) touch(sid string, now, expires time.Time) bool {
	sid = store.SessionRef(sid)
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.m[sid]
	if !ok {
		if !t.makeRoomLocked(now) {
			return true // not tracked; the cookie alone decides
		}
		e = &sessionEntry{expires: expires}
		t.m[sid] = e
	}
	if e.revoked {
		return false
	}
	if now.After(e.seen) {
		e.seen = now
	}
	return true
}

// get returns the recorded activity and whether sid is revoked.
func (t *sessionTable) get(sid string) (seen time.Time, revoked bool) {
	sid = store.SessionRef(sid)
	t.mu.Lock()
	defer t.mu.Unlock()
	if e, ok := t.m[sid]; ok {
		return e.seen, e.revoked
	}
	return time.Time{}, false
}

// rotated reports whether a step-up replaced sid.
func (t *sessionTable) rotated(sid string) bool {
	sid = store.SessionRef(sid)
	t.mu.Lock()
	defer t.mu.Unlock()
	e, ok := t.m[sid]
	return ok && e.rotated
}

// revoke marks sid logged out until it would have expired anyway. It
// returns false if the table is full of revoked sessions; the caller then
// falls back to bumping the user's epoch.
func (t *sessionTable) revoke(sid string, now, expires time.Time) bool {
	sid = store.SessionRef(sid)
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.entryLocked(sid, now)
	if e == nil {
		return false
	}
	e.revoked = true
	e.expires = expires
	return true
}

// rotate revokes sid because a new ID replaces it. live is false if sid was
// revoked already (a concurrent logout or step-up won), and then no new
// session may be issued. ok is false if the table is full, as for revoke.
func (t *sessionTable) rotate(sid string, now, expires time.Time) (live, ok bool) {
	sid = store.SessionRef(sid)
	t.mu.Lock()
	defer t.mu.Unlock()
	e := t.entryLocked(sid, now)
	if e == nil {
		return true, false
	}
	if e.revoked {
		return false, true
	}
	e.revoked, e.rotated = true, true
	e.expires = expires
	return true, true
}

// entryLocked returns the entry of sid, adding one if there is room.
func (t *sessionTable) entryLocked(sid string, now time.Time) *sessionEntry {
	if e, ok := t.m[sid]; ok {
		return e
	}
	if !t.makeRoomLocked(now) {
		return nil
	}
	e := &sessionEntry{}
	t.m[sid] = e
	return e
}

// active returns the references of the sessions that were used within idle and have
// not ended.
func (t *sessionTable) active(now time.Time, idle time.Duration) map[string]bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	ids := map[string]bool{}
	for id, e := range t.m {
		if !e.revoked && !e.rotated && !strings.HasPrefix(id, loginRefPrefix) && now.Before(e.expires) && !e.seen.IsZero() && now.Sub(e.seen) < idle {
			ids[id] = true
		}
	}
	return ids
}

// ActiveSessions is the number of sessions in use now: not logged out or
// expired, and active within the idle timeout. Without shared state it counts
// what this process saw since it started (a session of before a restart counts
// at its first request). With it, it counts those of every replica, as they
// published them: a new one within about a second, the end of an idle one up to
// about a minute and a half off.
func (s *Service) ActiveSessions() int {
	now := s.now()
	ids := s.table.active(now, s.idle)
	if s.activity == nil {
		return len(ids)
	}
	ctx, cancel := context.WithTimeout(context.Background(), revocationReadTimeout)
	defer cancel()
	if s.remote != nil {
		// Best effort: with an old copy a session just ended may count once more.
		_ = s.remote.ensure(ctx, revocationFresh)
	}
	for _, id := range s.activity.live(ctx, now, s.idle) {
		if _, revoked := s.table.get(id); !revoked && !strings.HasPrefix(id, loginRefPrefix) {
			ids[id] = true
		}
	}
	if s.remote != nil {
		// Ended on another replica, whether or not this one served it too.
		for id := range ids {
			if _, ended := s.remote.lookup(id); ended {
				delete(ids, id)
			}
		}
	}
	return len(ids)
}
