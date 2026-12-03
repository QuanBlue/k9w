package auth

import (
	"net/netip"
	"sync"
	"time"
)

// Brute-force protection (spec 8.4, docs/security.md "Rate limiting and
// lockout"). Four limits apply to a sign-in attempt:
//
//   - per client address: a token bucket in memory, divided between the
//     replicas (ipLimiter below);
//   - per (name, client address) from a device that is not known: a wait that
//     grows with the failures, never permanent (Schedule);
//   - per name over every address: a cap on the failures per hour (NameCap);
//     above it devices that are not known wait, known ones do not;
//   - per known device (the signed device cookie, device.go): the same
//     schedule, kept apart, instead of the two above.
//
// The last three are kept in loginState (limits.go), shared by the replicas
// and written to the store in batches (guard.go).

// RateLimits configures the limiters. Zero fields take the defaults.
type RateLimits struct {
	IPBurst    int           // attempts an address may make at once (default 20)
	IPEvery    time.Duration // one more attempt per interval (default 3 s)
	MaxEntries int           // addresses kept in memory (default 10000)
	// Schedule is the wait after each consecutive failure of a (name,
	// address) pair or of a known device: Schedule[i] follows failure i+1, and
	// the last entry every failure after. Default 0, 0, 1 m, 5 m, 30 m.
	Schedule []time.Duration
	// NameCap failures per NameCapPer on one name, from every address, make
	// devices that are not known wait (default 30 per hour).
	NameCap    int
	NameCapPer time.Duration
	// ForgetAfter: the failures of a pair or a device are forgotten after this
	// long without one (default 24 h).
	ForgetAfter time.Duration
	// StepUpFailures wrong step-up answers end the session (default 5).
	StepUpFailures int
}

// DefaultSchedule is the default RateLimits.Schedule.
var DefaultSchedule = []time.Duration{0, 0, time.Minute, 5 * time.Minute, 30 * time.Minute}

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
	def(&r.MaxEntries, 10000)
	if len(r.Schedule) == 0 {
		r.Schedule = DefaultSchedule
	}
	def(&r.NameCap, 30)
	defd(&r.NameCapPer, time.Hour)
	defd(&r.ForgetAfter, 24*time.Hour)
	def(&r.StepUpFailures, 5)
	return r
}

// waitAfter is the wait that follows the n-th consecutive failure.
func (r RateLimits) waitAfter(n int) time.Duration {
	if n <= 0 {
		return 0
	}
	if n > len(r.Schedule) {
		n = len(r.Schedule)
	}
	return r.Schedule[n-1]
}

// freeFailures is how many failures in a row cost no wait.
func (r RateLimits) freeFailures() int {
	n := 0
	for n < len(r.Schedule) && r.Schedule[n] <= 0 {
		n++
	}
	return n
}

// relaxed is the limit per address for a peer that forwards for others but is
// not a trusted proxy: every client behind it shares its address, so the
// normal limit would let one of them deny sign-in to all the others.
func (r RateLimits) relaxed() RateLimits {
	r.IPBurst *= untrustedProxyRelax
	r.IPEvery /= untrustedProxyRelax
	return r
}

// untrustedProxyRelax multiplies the burst and the rate per address of such a
// peer. The limits per name and per device still apply to everyone behind it.
const untrustedProxyRelax = 10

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
// by /64, the smallest block a single client usually controls, and every /48
// has a second bucket, wideFactor times larger and faster, that all its /64s
// share (r2web-4 of assessment 1: one client with a /48, or a provider block,
// had a fresh bucket for each of its 65 536 /64s).
type ipLimiter struct {
	mu    sync.Mutex
	cfg   RateLimits
	m     map[netip.Prefix]*bucket
	burst float64
}

// wideFactor is how much more the /48 bucket of IPv6 holds and refills than
// one /64: room for a few busy homes or offices behind one /48.
const wideFactor = 8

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

// wideKey is the /48 of an IPv6 address; false for IPv4.
func wideKey(a netip.Addr) (netip.Prefix, bool) {
	if a.Is4() {
		return netip.Prefix{}, false
	}
	p, _ := a.Prefix(48)
	return p, true
}

// bucketLocked returns the bucket of k, made full when new. l.mu is held.
func (l *ipLimiter) bucketLocked(k netip.Prefix, burst float64, now time.Time) *bucket {
	b, ok := l.m[k]
	if !ok {
		if len(l.m) >= l.cfg.MaxEntries {
			l.evict(now)
		}
		b = &bucket{tokens: burst, last: now}
		l.m[k] = b
	}
	return b
}

func (l *ipLimiter) allow(a netip.Addr, now time.Time) (time.Duration, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	b := l.bucketLocked(ipKey(a), l.burst, now)
	wk, wide := wideKey(a)
	if !wide {
		return b.take(now, l.burst, l.cfg.IPEvery)
	}
	wb := l.bucketLocked(wk, l.burst*wideFactor, now)
	wEvery := l.cfg.IPEvery / wideFactor
	b.refill(now, l.burst, l.cfg.IPEvery)
	wb.refill(now, l.burst*wideFactor, wEvery)
	if b.tokens >= 1 && wb.tokens >= 1 {
		b.tokens--
		wb.tokens--
		return 0, true
	}
	wait := time.Duration(max(1-b.tokens, 0) * float64(l.cfg.IPEvery))
	return max(wait, time.Duration(max(1-wb.tokens, 0)*float64(wEvery))), false
}

// evict drops buckets that have refilled (forgetting them loses nothing),
// then, if still full, the least recently used one. Evicting a partly used
// bucket gives that address a fresh burst; the limits per name still apply,
// so this only matters to an attacker who controls MaxEntries addresses.
func (l *ipLimiter) evict(now time.Time) {
	var oldest netip.Prefix
	var oldestT time.Time
	for k, b := range l.m {
		burst, every := l.burst, l.cfg.IPEvery
		if k.Addr().Is6() && k.Bits() == 48 {
			burst, every = burst*wideFactor, every/wideFactor
		}
		if b.full(now, burst, every) {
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

// maxKeyLen bounds what a typed name costs. Longer inputs are not valid
// usernames and share one key.
const maxKeyLen = 64

func userKey(name string) string {
	if len(name) > maxKeyLen {
		return "\x00long"
	}
	return name
}
