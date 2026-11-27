package auth

import (
	"net/netip"
	"sync"
	"time"
)

// Brute-force protection (spec 8.4). All state is in memory, which is why the
// Deployment runs exactly one replica.

// RateLimits configures the limiters. Zero fields take the defaults.
type RateLimits struct {
	IPBurst      int           // attempts an address may make at once (default 20)
	IPEvery      time.Duration // one more attempt per interval (default 3 s)
	UserBurst    int           // attempts per username at once (default 10)
	UserEvery    time.Duration // default 30 s
	MaxEntries   int           // entries per map (default 10000)
	LockoutAfter int           // failures before lockout starts (default 5)
	LockoutBase  time.Duration // first lockout, doubled per further failure (default 1 m)
	LockoutMax   time.Duration // cap (default 15 m)
	ForgetAfter  time.Duration // failures are forgotten after this long without one (default 24 h)
}

func (r RateLimits) withDefaults() RateLimits {
	def := func(v *int, d int) {
		if *v <= 0 {
			*v = d
		}
	}
	defd := func(v *time.Duration, d time.Duration) {
		if *v <= 0 {
			*v = d
		}
	}
	def(&r.IPBurst, 20)
	defd(&r.IPEvery, 3*time.Second)
	def(&r.UserBurst, 10)
	defd(&r.UserEvery, 30*time.Second)
	def(&r.MaxEntries, 10000)
	def(&r.LockoutAfter, 5)
	defd(&r.LockoutBase, time.Minute)
	defd(&r.LockoutMax, 15*time.Minute)
	defd(&r.ForgetAfter, 24*time.Hour)
	return r
}

// bucket is a token bucket.
type bucket struct {
	tokens float64
	last   time.Time
}

func (b *bucket) refill(now time.Time, burst float64, every time.Duration) {
	if el := now.Sub(b.last); el > 0 {
		b.tokens += float64(el) / float64(every)
		if b.tokens > burst {
			b.tokens = burst
		}
		b.last = now
	}
}

// full reports whether the bucket would be full at now, without changing it.
func (b *bucket) full(now time.Time, burst float64, every time.Duration) bool {
	return b.tokens+float64(now.Sub(b.last))/float64(every) >= burst
}

// take consumes a token or returns how long until one is available.
func (b *bucket) take(now time.Time, burst float64, every time.Duration) (time.Duration, bool) {
	b.refill(now, burst, every)
	if b.tokens >= 1 {
		b.tokens--
		return 0, true
	}
	return time.Duration((1 - b.tokens) * float64(every)), false
}

// ipLimiter is a token bucket per client address. IPv6 addresses are grouped
// by /64, the smallest block a single client usually controls.
type ipLimiter struct {
	mu    sync.Mutex
	cfg   RateLimits
	m     map[netip.Prefix]*bucket
	burst float64
}

func newIPLimiter(cfg RateLimits) *ipLimiter {
	return &ipLimiter{cfg: cfg, m: map[netip.Prefix]*bucket{}, burst: float64(cfg.IPBurst)}
}

func ipKey(a netip.Addr) netip.Prefix {
	if a.Is4() {
		return netip.PrefixFrom(a, 32)
	}
	p, _ := a.Prefix(64)
	return p
}

func (l *ipLimiter) allow(a netip.Addr, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := ipKey(a)
	b, ok := l.m[k]
	if !ok {
		if len(l.m) >= l.cfg.MaxEntries {
			l.evict(now)
		}
		b = &bucket{tokens: l.burst, last: now}
		l.m[k] = b
	}
	return b.take(now, l.burst, l.cfg.IPEvery)
}

// evict drops buckets that have refilled (forgetting them loses nothing),
// then, if still full, the least recently used one. Evicting a partly used
// bucket gives that address a fresh burst; the per-username lockout still
// applies, so this only matters to an attacker who controls MaxEntries
// addresses.
func (l *ipLimiter) evict(now time.Time) {
	var oldest netip.Prefix
	var oldestT time.Time
	for k, b := range l.m {
		if b.full(now, l.burst, l.cfg.IPEvery) {
			delete(l.m, k)
			continue
		}
		if oldestT.IsZero() || b.last.Before(oldestT) {
			oldest, oldestT = k, b.last
		}
	}
	if len(l.m) >= l.cfg.MaxEntries {
		delete(l.m, oldest)
	}
}

// userLimiter combines a token bucket and progressive lockout per username.
// Keys are the attempted names whether or not the account exists, so the
// answers do not reveal which names exist.
type userLimiter struct {
	mu    sync.Mutex
	cfg   RateLimits
	m     map[string]*userEntry
	burst float64
}

type userEntry struct {
	bucket
	failures    int
	lastFailure time.Time
	lockedUntil time.Time
}

func newUserLimiter(cfg RateLimits) *userLimiter {
	return &userLimiter{cfg: cfg, m: map[string]*userEntry{}, burst: float64(cfg.UserBurst)}
}

// maxKeyLen bounds the memory one entry can take. Longer inputs are not
// valid usernames and share one key.
const maxKeyLen = 64

func userKey(name string) string {
	if len(name) > maxKeyLen {
		return "\x00long"
	}
	return name
}

// check is called before an attempt. It refuses while locked out or when the
// bucket is empty, and consumes a token otherwise.
func (l *userLimiter) check(name string, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := userKey(name)
	e, ok := l.m[k]
	if !ok {
		if len(l.m) >= l.cfg.MaxEntries && !l.evict(now) {
			// Every entry is an active lockout. Failing closed keeps those
			// lockouts in force; new names wait for entries to expire.
			return l.cfg.LockoutBase, false
		}
		e = &userEntry{bucket: bucket{tokens: l.burst, last: now}}
		l.m[k] = e
	}
	if now.Before(e.lockedUntil) {
		return e.lockedUntil.Sub(now), false
	}
	return e.take(now, l.burst, l.cfg.UserEvery)
}

// fail records a failed attempt and returns the lockout it started, if any.
func (l *userLimiter) fail(name string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	e, ok := l.m[userKey(name)]
	if !ok {
		// check always runs first; an evicted entry is recreated.
		e = &userEntry{bucket: bucket{tokens: l.burst, last: now}}
		l.m[userKey(name)] = e
	}
	if !e.lastFailure.IsZero() && now.Sub(e.lastFailure) > l.cfg.ForgetAfter {
		e.failures = 0
	}
	e.failures++
	e.lastFailure = now
	if e.failures < l.cfg.LockoutAfter {
		return 0
	}
	d := l.cfg.LockoutBase
	for i := l.cfg.LockoutAfter; i < e.failures && d < l.cfg.LockoutMax; i++ {
		d *= 2
	}
	d = min(d, l.cfg.LockoutMax)
	e.lockedUntil = now.Add(d)
	return d
}

// success forgets the name: failures, lockout and bucket.
func (l *userLimiter) success(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.m, userKey(name))
}

// evict makes room for one entry. It drops entries with nothing worth
// keeping, then the least recently used entry below the lockout threshold.
// It reports false when every entry is in, or close to, lockout.
func (l *userLimiter) evict(now time.Time) bool {
	var victim string
	var victimT time.Time
	for k, e := range l.m {
		forgotten := e.failures == 0 || now.Sub(e.lastFailure) > l.cfg.ForgetAfter
		if forgotten && e.full(now, l.burst, l.cfg.UserEvery) && !now.Before(e.lockedUntil) {
			delete(l.m, k)
			continue
		}
		if e.failures < l.cfg.LockoutAfter-1 && !now.Before(e.lockedUntil) {
			if victimT.IsZero() || e.last.Before(victimT) {
				victim, victimT = k, e.last
			}
		}
	}
	if len(l.m) < l.cfg.MaxEntries {
		return true
	}
	if victimT.IsZero() {
		return false
	}
	delete(l.m, victim)
	return true
}
