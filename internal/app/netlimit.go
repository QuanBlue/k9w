package app

import (
	"sync"
	"time"
)

// netLimiter limits how often one admin may make k9w connect to a cluster
// (test, add, update): each of those calls out to a network address the admin
// typed. It is a sliding window in memory: each replica has its own.
// internal/auth's limiters are made for login attempts per address and per
// username, with lockouts, and do not fit.
type netLimiter struct {
	mu     sync.Mutex
	limit  int
	window time.Duration
	hits   map[string][]time.Time
}

const (
	netLimitPerMinute = 5
	netLimitMaxUsers  = 1000
)

func newNetLimiter(limit int, window time.Duration) *netLimiter {
	return &netLimiter{limit: limit, window: window, hits: map[string][]time.Time{}}
}

// allow records one call by user at now. When the user is over the limit it
// returns how long until the oldest call leaves the window, and false.
func (l *netLimiter) allow(user string, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	h := l.hits[user]
	cut := 0
	for cut < len(h) && now.Sub(h[cut]) >= l.window {
		cut++
	}
	h = h[cut:]
	if len(h) >= l.limit {
		l.hits[user] = h
		return h[0].Add(l.window).Sub(now), false
	}
	if _, known := l.hits[user]; !known && len(l.hits) >= netLimitMaxUsers {
		// Drop the users whose calls have all left the window.
		for k, v := range l.hits {
			if len(v) == 0 || now.Sub(v[len(v)-1]) >= l.window {
				delete(l.hits, k)
			}
		}
	}
	l.hits[user] = append(h, now)
	return 0, true
}

// refund takes back the newest call of user: it turned out to reach nothing.
func (l *netLimiter) refund(user string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if h := l.hits[user]; len(h) > 0 {
		l.hits[user] = h[:len(h)-1]
	}
}
