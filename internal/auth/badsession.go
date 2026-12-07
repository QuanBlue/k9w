package auth

import (
	"crypto/sha256"
	"net/http"
	"sync"
	"time"
)

// A session cookie that does not sign in: forged, or of a session that ended or
// expired. Options.BadSession is told, for the statistics.

const (
	// badSessionQuiet is how long the same cookie counts once: a page sends
	// several requests before it learns that its session ended.
	badSessionQuiet = 10 * time.Second
	maxBadSessions  = 1024
)

type badSessions struct {
	mu   sync.Mutex
	seen map[[sha256.Size]byte]time.Time
}

// first reports whether the cookie was not seen in the last badSessionQuiet.
// Only its hash is held.
func (b *badSessions) first(cookie string, now time.Time) bool {
	k := sha256.Sum256([]byte(cookie))
	b.mu.Lock()
	defer b.mu.Unlock()
	if at, ok := b.seen[k]; ok && now.Sub(at) < badSessionQuiet {
		return false
	}
	if b.seen == nil || len(b.seen) >= maxBadSessions {
		b.seen = map[[sha256.Size]byte]time.Time{}
	}
	b.seen[k] = now
	return true
}

// noteBadSession reports the cookie of r; user is "" when it cannot be opened.
// The WebSocket upgrade is left out: its refusal is counted there.
func (s *Service) noteBadSession(r *http.Request, user string) {
	if s.badSession == nil || r.URL.Path == "/ws" {
		return
	}
	c, err := r.Cookie(s.cookieName)
	if err != nil || !s.bad.first(c.Value, s.now()) {
		return
	}
	s.badSession(user, s.ClientIP(r))
}
