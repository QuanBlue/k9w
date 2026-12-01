package diag

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Cache shares one computation between all callers with the same key (the
// identity, its cluster and the namespace scope) for a short time, and limits
// how many computations run at once. A report is therefore computed at most
// once per ttl per key, however many tabs ask.
type Cache struct {
	ttl time.Duration
	max int
	sem chan struct{}
	now func() time.Time

	mu sync.Mutex
	m  map[string]*entry
}

type entry struct {
	done chan struct{} // closed when rep is set
	rep  *Report
	at   time.Time // when the computation started
}

// NewCache returns a cache keeping reports for ttl, with at most running
// computations at once and at most max keys.
func NewCache(ttl time.Duration, running, max int) *Cache {
	return &Cache{ttl: ttl, max: max, sem: make(chan struct{}, running), m: map[string]*entry{}, now: time.Now}
}

// Get returns the report of key: the cached one when it is younger than the
// ttl, else the result of build. Callers that arrive while it runs wait for
// it. build runs detached from the caller's context (it has its own time
// boxes), so a caller that leaves does not spoil the answer for the others;
// the caller's context only ends its own wait.
func (c *Cache) Get(ctx context.Context, key string, build func(context.Context) *Report) (*Report, error) {
	c.mu.Lock()
	e := c.m[key]
	if e == nil || (e.rep != nil && c.now().Sub(e.at) >= c.ttl) {
		e = &entry{done: make(chan struct{}), at: c.now()}
		c.m[key] = e
		c.evictLocked()
		go c.run(e, build)
	}
	c.mu.Unlock()
	select {
	case <-e.done:
		c.mu.Lock()
		rep := e.rep
		c.mu.Unlock()
		if rep == nil {
			return nil, errors.New("diag: the report could not be built")
		}
		return rep, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (c *Cache) run(e *entry, build func(context.Context) *Report) {
	defer close(e.done)
	// A waiting computation does not hold the caller up past its own limit.
	c.sem <- struct{}{}
	defer func() { <-c.sem }()
	rep := build(context.Background())
	c.mu.Lock()
	e.rep = rep
	c.mu.Unlock()
}

// evictLocked drops reports that are long stale and, over the cap, the oldest.
func (c *Cache) evictLocked() {
	now := c.now()
	for k, e := range c.m {
		if e.rep != nil && now.Sub(e.at) > 4*c.ttl {
			delete(c.m, k)
		}
	}
	for len(c.m) > c.max {
		oldest, ok := "", false
		var at time.Time
		for k, e := range c.m {
			if e.rep == nil {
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
