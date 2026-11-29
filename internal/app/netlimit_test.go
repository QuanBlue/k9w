package app

import (
	"testing"
	"time"
)

func TestNetLimiterSlidingWindow(t *testing.T) {
	l := newNetLimiter(3, time.Minute)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 3 {
		if _, ok := l.allow("a", t0.Add(time.Duration(i)*10*time.Second)); !ok {
			t.Fatalf("call %d refused", i)
		}
	}
	wait, ok := l.allow("a", t0.Add(30*time.Second))
	if ok || wait != 30*time.Second {
		t.Fatalf("4th call: ok=%v wait=%v, want to wait until the first call leaves the window", ok, wait)
	}
	// A refused call does not count: the first call leaving frees exactly one place.
	if _, ok := l.allow("a", t0.Add(61*time.Second)); !ok {
		t.Fatal("still refused after the first call left the window")
	}
	if _, ok := l.allow("a", t0.Add(61*time.Second)); ok {
		t.Fatal("two places came free")
	}
	// Admins are independent.
	if _, ok := l.allow("b", t0.Add(30*time.Second)); !ok {
		t.Fatal("another admin is refused")
	}
	// A long quiet time frees everything.
	for i := range 3 {
		if _, ok := l.allow("a", t0.Add(10*time.Minute+time.Duration(i))); !ok {
			t.Fatalf("after a quiet time, call %d refused", i)
		}
	}
}

func TestNetLimiterBoundsItsMemory(t *testing.T) {
	l := newNetLimiter(1, time.Minute)
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range netLimitMaxUsers + 50 {
		l.allow(string(rune('a'+i%26))+time.Duration(i).String(), t0.Add(time.Duration(i)*time.Second*2))
	}
	l.mu.Lock()
	n := len(l.hits)
	l.mu.Unlock()
	if n > netLimitMaxUsers {
		t.Fatalf("%d users are remembered", n)
	}
}
