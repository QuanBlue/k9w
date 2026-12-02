package auth

import (
	"net/netip"
	"testing"
	"time"
)

// allowedOver counts the attempts a limiter lets through when one arrives every
// step for the whole duration.
func allowedOver(l *ipLimiter, ip netip.Addr, start time.Time, step, total time.Duration) int {
	n := 0
	for at := time.Duration(0); at < total; at += step {
		if _, ok := l.allow(ip, start.Add(at)); ok {
			n++
		}
	}
	return n
}

// docs/security.md (Replicas, Limits): each replica allows 20/replicas attempts
// at once and refills that many times slower. An address whose attempts are
// spread over the replicas gets about what it gets with one replica; one that
// stays on a single replica gets that replica's share.
func TestIPLimitIsDividedBetweenReplicas(t *testing.T) {
	start := time.Unix(1_800_000_000, 0)
	ip := netip.MustParseAddr("203.0.113.9")
	const total = 90 * time.Second
	single := allowedOver(newIPLimiter(RateLimits{}.withDefaults()), ip, start, time.Second, total)

	for _, n := range []int{2, 3, 10} {
		cfg := RateLimits{}.withDefaults().perReplica(n)
		spread := 0
		for range n {
			// Each replica sees every n-th attempt of an even stream.
			spread += allowedOver(newIPLimiter(cfg), ip, start, time.Duration(n)*time.Second, total)
		}
		// The rounding up of the burst is the only excess.
		if spread < single-n || spread > single*3/2 {
			t.Errorf("%d replicas, spread: %d attempts allowed, %d with one replica", n, spread, single)
		}
		pinned := allowedOver(newIPLimiter(cfg), ip, start, time.Second, total)
		if want := cfg.IPBurst + int(total/cfg.IPEvery); pinned < want-1 || pinned > want+1 {
			t.Errorf("%d replicas, pinned: %d attempts allowed, want about %d", n, pinned, want)
		}
		if pinned >= single {
			t.Errorf("%d replicas: an address pinned to one replica got %d, as many as with one replica (%d)", n, pinned, single)
		}
	}
}
