package diag

import (
	"context"
	"sync"
	"time"
)

// Shared shares one computation between all callers with the same key (the
// identity, its cluster and the scope) for a short time, and limits how many
// computations run at once. A value is therefore computed at most once per ttl
// per key, however many tabs ask. The diagnostic (Cache) and the cluster
// overview (internal/overview) use it.
type Shared[T any] struct {
	ttl time.Duration
	max int
	sem chan struct{}
	now func() time.Time

	mu sync.Mutex
	m  map[string]*entry[T]
}

// Cache is the cache of diagnostic reports.
type Cache = Shared[*Report]

type entry[T any] struct {
	done     chan struct{} // closed when val is set
	val      T
	finished bool      // val is set
	at       time.Time // when the computation started
}

// NewCache returns a cache keeping reports for ttl, with at most running
// computations at once and at most max keys.
func NewCache(ttl time.Duration, running, max int) *Cache {
	return NewShared[*Report](ttl, running, max)
}

// NewShared returns a cache keeping values for ttl, with at most running
// computations at once and at most max keys.
func NewShared[T any](ttl time.Duration, running, max int) *Shared[T] {
	return &Shared[T]{ttl: ttl, max: max, sem: make(chan struct{}, running), m: map[string]*entry[T]{}, now: time.Now}
}

// Get returns the value of key: the cached one when it is younger than the
// ttl, else the result of build. Callers that arrive while it runs wait for
// it. build runs detached from the caller's context (it has its own time
// boxes), so a caller that leaves does not spoil the answer for the others;
// the caller's context only ends its own wait.
func (c *Shared[T]) Get(ctx context.Context, key string, build func(context.Context) T) (T, error) {
	c.mu.Lock()
	e := c.m[key]
	if e == nil || (e.finished && c.now().Sub(e.at) >= c.ttl) {
		e = &entry[T]{done: make(chan struct{}), at: c.now()}
		c.m[key] = e
		c.evictLocked()
		go c.run(e, build)
	}
	c.mu.Unlock()
	select {
	case <-e.done:
		c.mu.Lock()
		v := e.val
		c.mu.Unlock()
		return v, nil
	case <-ctx.Done():
		var zero T
		return zero, ctx.Err()
	}
}

func (c *Shared[T]) run(e *entry[T], build func(context.Context) T) {
	defer close(e.done)
	// A waiting computation does not hold the caller up past its own limit.
	c.sem <- struct{}{}
	defer func() { <-c.sem }()
	v := build(context.Background())
	c.mu.Lock()
	e.val, e.finished = v, true
	c.mu.Unlock()
}

// evictLocked drops values that are long stale and, over the cap, the oldest.
func (c *Shared[T]) evictLocked() {
	now := c.now()
	for k, e := range c.m {
		if e.finished && now.Sub(e.at) > 4*c.ttl {
			delete(c.m, k)
		}
	}
	for len(c.m) > c.max {
		oldest, ok := "", false
		var at time.Time
		for k, e := range c.m {
			if !e.finished {
				continue // still computing
			}
			if !ok || e.at.Before(at) {
				oldest, at, ok = k, e.at, true
			}
		}
		if !ok {
			return
		}
		delete(c.m, oldest)
	}
}
