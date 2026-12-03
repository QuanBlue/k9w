package auth

import (
	"net/netip"
	"testing"
	"time"
)

// r2web-4 of assessment 1: rotating the /64 inside one /48 never met the
// per-address limit.
func TestIPLimiterGroupsA48(t *testing.T) {
	l := newIPLimiter(RateLimits{IPBurst: 20, IPEvery: 3 * time.Second, MaxEntries: 100000})
	now := time.Date(2026, 12, 4, 0, 0, 0, 0, time.UTC)
	allowed := 0
	for i := range 1000 {
		a := netip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8, 0, 1, byte(i >> 8), byte(i), 0, 0, 0, 0, 0, 0, 0, 1})
		if _, ok := l.allow(a, now); ok {
			allowed++
		}
	}
	if allowed != 20*wideFactor {
		t.Fatalf("%d attempts from one /48, want %d", allowed, 20*wideFactor)
	}
	// One /64 still has its own, smaller limit; another /48 is not affected.
	for i := range 25 {
		_, ok := l.allow(netip.MustParseAddr("2001:db8:2::1"), now)
		if ok != (i < 20) {
			t.Fatalf("attempt %d of one /64: ok=%v", i+1, ok)
		}
	}
	// IPv4 has no wide bucket.
	for i := range 21 {
		if _, ok := l.allow(netip.MustParseAddr("192.0.2.1"), now); ok != (i < 20) {
			t.Fatalf("ipv4 attempt %d: ok=%v", i+1, ok)
		}
	}
	// The /48 refills too.
	if _, ok := l.allow(netip.MustParseAddr("2001:db8:1:ffff::1"), now.Add(time.Second)); !ok {
		t.Fatal("the /48 does not refill")
	}
}
