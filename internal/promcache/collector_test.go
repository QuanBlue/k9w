package promcache

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *testClock) add(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

func TestCollectorBoundsAndPerCallTTL(t *testing.T) {
	clock := &testClock{t: time.Unix(1000, 0)}
	c := &Collector{Now: clock.now}
	calls := 0
	q := func(context.Context, string) ([]Sample, error) {
		calls++
		return make([]Sample, MaxAnswerSeries+5), nil
	}
	s, at, err := c.DoAt(context.Background(), "a", q, "x", 30*time.Second)
	if err != nil || len(s) != MaxAnswerSeries || !at.Equal(time.Unix(1000, 0)) {
		t.Fatalf("len=%d at=%v err=%v", len(s), at, err)
	}
	// Within 30 s: cached.
	clock.add(20 * time.Second)
	if _, _, err := c.DoAt(context.Background(), "a", q, "x", 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("%d calls, want 1", calls)
	}
	// At 35 s: expired for a 30 s caller, but still fresh for a 5 min caller.
	clock.add(15 * time.Second)
	if _, err := c.Do(context.Background(), "a", q, "x", 5*time.Minute); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("%d calls for 5m caller, want 1", calls)
	}
	if _, err := c.Do(context.Background(), "a", q, "x", 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("%d calls after 30s expiry, want 2", calls)
	}
	// Another scope never shares the cache.
	if _, err := c.Do(context.Background(), "b", q, "x", 30*time.Second); err != nil {
		t.Fatal(err)
	}
	if calls != 3 {
		t.Fatalf("%d calls for other scope, want 3", calls)
	}
	// Cache size is bounded.
	for i := range MaxCached + 10 {
		if _, err := c.Do(context.Background(), "a", q, strings.Repeat("y", i+1), 0); err != nil {
			t.Fatal(err)
		}
	}
	c.mu.Lock()
	n := len(c.cache)
	c.mu.Unlock()
	if n > MaxCached {
		t.Errorf("%d cached, want <= %d", n, MaxCached)
	}
}

func TestCollectorWaitingAndEviction(t *testing.T) {
	clock := &testClock{t: time.Unix(5000, 0)}
	c := &Collector{Now: clock.now}

	// A caller whose context has ended does not start anything.
	done, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.Do(done, "a", func(context.Context, string) ([]Sample, error) { return nil, nil }, "x", DefaultTTL); !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}

	// A failed answer is reused briefly, then asked again.
	calls := 0
	failing := func(context.Context, string) ([]Sample, error) { calls++; return nil, errors.New("down") }
	for range 2 {
		if _, err := c.Do(context.Background(), "a", failing, "f", DefaultTTL); err == nil {
			t.Fatal("no error")
		}
	}
	if calls != 1 {
		t.Errorf("%d calls inside the failure window", calls)
	}
	clock.add(FailedTTL + time.Second)
	_, _ = c.Do(context.Background(), "a", failing, "f", DefaultTTL)
	if calls != 2 {
		t.Errorf("%d calls after the failure window", calls)
	}

	// A query still running: another caller waits for it and can give up; so can the first.
	started, release := make(chan struct{}), make(chan struct{})
	slow := func(context.Context, string) ([]Sample, error) {
		close(started)
		<-release
		return []Sample{{Value: 1}}, nil
	}
	first, cancelFirst := context.WithCancel(context.Background())
	firstErr := make(chan error, 1)
	go func() {
		_, err := c.Do(first, "a", slow, "slow", DefaultTTL)
		firstErr <- err
	}()
	<-started
	waiter, cancelWaiter := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancelWaiter()
	if _, err := c.Do(waiter, "a", slow, "slow", DefaultTTL); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiter: %v", err)
	}
	cancelFirst()
	if err := <-firstErr; !errors.Is(err, context.Canceled) {
		t.Errorf("first: %v", err)
	}

	// A full cache drops the answers that are old and finished, and keeps the one running.
	ok := func(context.Context, string) ([]Sample, error) { return nil, nil }
	for i := range MaxCached - 2 {
		if _, err := c.Do(context.Background(), "a", ok, fmt.Sprintf("q%d", i), 30*time.Second); err != nil {
			t.Fatal(err)
		}
	}
	clock.add(time.Minute)
	if _, err := c.Do(context.Background(), "a", ok, "new", 30*time.Second); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	n := len(c.cache)
	_, running := c.cache["a|slow"]
	c.mu.Unlock()
	if n >= MaxCached-2 || !running {
		t.Errorf("%d cached, running kept: %v", n, running)
	}
	close(release)
}

func TestCollectorSingleFlight(t *testing.T) {
	c := &Collector{}
	var runs atomic.Int32
	gate := make(chan struct{})
	q := func(context.Context, string) ([]Sample, error) {
		runs.Add(1)
		<-gate
		return []Sample{{Labels: map[string]string{"a": "b"}, Value: 42}}, nil
	}
	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			s, err := c.Do(context.Background(), "sc", q, "expr", 30*time.Second)
			if err != nil {
				errs <- err
				return
			}
			if len(s) != 1 || s[0].Value != 42 {
				errs <- fmt.Errorf("unexpected %+v", s)
			}
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	if runs.Load() != 1 {
		t.Fatalf("runs=%d, want 1", runs.Load())
	}
}
