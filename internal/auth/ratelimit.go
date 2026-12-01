package auth

import (
	"net/netip"
	"sync"
	"time"
)

// Brute-force protection (spec 8.4). The limiters here are in memory. Several
// replicas share the per-username rules through one document (shared_logins.go)
// and divide the limit per address between them (shared.go).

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
// Attempted names are limited alike whether or not the account exists, so the
// answers do not reveal which names exist. Only the storage differs: state of
// existing accounts is kept apart, where invented names can neither evict it
// nor crowd it out.
type userLimiter struct {
	mu  sync.Mutex
	cfg RateLimits
	// m holds names not (yet) known to be accounts, at most MaxEntries.
	m map[string]*userEntry
	// known holds existing accounts, so their number bounds it.
	known map[string]*userEntry
	burst float64
}

type userEntry struct {
	bucket
	failures    int
	lastFailure time.Time
	lockedUntil time.Time
	// inflight counts admitted attempts whose outcome is still open.
	inflight int
}

func newUserLimiter(cfg RateLimits) *userLimiter {
	return &userLimiter{cfg: cfg, m: map[string]*userEntry{}, known: map[string]*userEntry{}, burst: float64(cfg.UserBurst)}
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

func (l *userLimiter) lookupLocked(k string) *userEntry {
	if e := l.known[k]; e != nil {
		return e
	}
	return l.m[k]
}

// promoteLocked moves an entry of an existing account out of the shared table.
func (l *userLimiter) promoteLocked(k string, e *userEntry) {
	if l.m[k] == e {
		delete(l.m, k)
	}
	l.known[k] = e
}

// recentFailures is the number of failures that still count.
func (l *userLimiter) recentFailures(e *userEntry, now time.Time) int {
	if now.Sub(e.lastFailure) > l.cfg.ForgetAfter {
		return 0
	}
	return e.failures
}

// check is called before an attempt. It refuses while locked out, while the
// attempts in flight could already reach the lockout, or when the bucket is
// empty. Otherwise it consumes a token, reserves the attempt and returns
// release, which the caller must call once the outcome is recorded. exists
// says that the name is a real account.
func (l *userLimiter) check(name string, now time.Time) (release func(exists bool), wait time.Duration, ok bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := userKey(name)
	e := l.lookupLocked(k)
	if e == nil {
		if len(l.m) >= l.cfg.MaxEntries && !l.evict(now) {
			return nil, time.Second, false
		}
		e = &userEntry{bucket: bucket{tokens: l.burst, last: now}}
		l.m[k] = e
	}
	if now.Before(e.lockedUntil) {
		return nil, e.lockedUntil.Sub(now), false
	}
	// Past the threshold one attempt at a time is left per lockout period.
	if e.inflight > 0 && l.recentFailures(e, now)+e.inflight >= l.cfg.LockoutAfter {
		return nil, time.Second, false
	}
	if d, ok := e.take(now, l.burst, l.cfg.UserEvery); !ok {
		return nil, d, false
	}
	e.inflight++
	var once sync.Once
	return func(exists bool) { once.Do(func() { l.release(k, e, exists) }) }, 0, true
}

func (l *userLimiter) release(k string, e *userEntry, exists bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e.inflight--
	if exists {
		l.promoteLocked(k, e)
	}
	// Drop an entry with nothing left to remember, as after a success.
	if e.inflight == 0 && e.failures == 0 && e.tokens >= l.burst {
		if l.m[k] == e {
			delete(l.m, k)
		}
		if l.known[k] == e {
			delete(l.known, k)
		}
	}
}

// fail records a failed attempt and returns the lockout it started, if any.
func (l *userLimiter) fail(name string, exists bool, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := userKey(name)
	e := l.lookupLocked(k)
	if e == nil {
		e = &userEntry{bucket: bucket{tokens: l.burst, last: now}}
		l.m[k] = e
	}
	if exists {
		l.promoteLocked(k, e)
	}
	e.failures = l.recentFailures(e, now) + 1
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

// success forgets the name: failures, lockout and bucket. An entry with
// attempts in flight stays until they are released.
func (l *userLimiter) success(name string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	k := userKey(name)
	e := l.lookupLocked(k)
	if e == nil {
		return
	}
	if e.inflight == 0 {
		delete(l.m, k)
		delete(l.known, k)
		return
	}
	e.failures, e.lastFailure, e.lockedUntil, e.tokens = 0, time.Time{}, time.Time{}, l.burst
}

// evict makes room in the shared table, which never holds an existing
// account's failures. It drops entries with nothing worth keeping, then one
// entry: an unlocked one before a locked one, then the fewest failures and the
// least recently used, or the lockout ending soonest. No number of failed
// names can therefore make it refuse a new one. It reports false only when
// every entry has an attempt in flight.
func (l *userLimiter) evict(now time.Time) bool {
	var victim string
	var best *userEntry
	less := func(a, b *userEntry) bool {
		al, bl := now.Before(a.lockedUntil), now.Before(b.lockedUntil)
		switch {
		case al != bl:
			return bl
		case al:
			return a.lockedUntil.Before(b.lockedUntil)
		}
		if af, bf := l.recentFailures(a, now), l.recentFailures(b, now); af != bf {
			return af < bf
		}
		return a.last.Before(b.last)
	}
	for k, e := range l.m {
		if e.inflight > 0 {
			continue
		}
		if l.recentFailures(e, now) == 0 && e.full(now, l.burst, l.cfg.UserEvery) && !now.Before(e.lockedUntil) {
			delete(l.m, k)
			continue
		}
		if best == nil || less(e, best) {
			victim, best = k, e
		}
	}
	if len(l.m) < l.cfg.MaxEntries {
		return true
	}
	if best == nil {
		return false
	}
	delete(l.m, victim)
	return true
}
