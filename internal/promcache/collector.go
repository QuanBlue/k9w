// Package promcache caches PromQL instant query results per cluster/source with
// single-flight deduplication and bounded concurrency. Answers held here are
// pre-filter cluster metrics shared across callers on the server only; callers
// must enforce per-user visibility before returning any data.
package promcache

import (
	"context"
	"sync"
	"time"
)

// Sample is one series of a PromQL instant query.
type Sample struct {
	Labels map[string]string
	Value  float64
}

// Query runs one PromQL instant query.
type Query func(ctx context.Context, expr string) ([]Sample, error)

// Bounds and defaults shared by cached Prometheus queries.
const (
	// DefaultTTL is used when a caller passes a non-positive TTL.
	DefaultTTL = 10 * time.Minute
	// FailedTTL bounds how long a failed query answer is reused.
	FailedTTL = 30 * time.Second
	// MaxAnswerSeries bounds the series kept from one query.
	MaxAnswerSeries = 20000
	// MaxCached bounds the entries held in one Collector.
	MaxCached = 512
	// MaxParallel is how many queries one Collector sends at the same time.
	MaxParallel = 6
	// CallTimeout bounds one query execution.
	CallTimeout = 30 * time.Second
)

// Collector runs Prometheus instant queries with single-flight deduplication
// and caches answers per (scope, expr) with a caller-supplied success TTL.
// It is safe for concurrent use.
type Collector struct {
	Now func() time.Time

	mu    sync.Mutex
	cache map[string]*cachedAnswer
	sem   chan struct{}
}

type cachedAnswer struct {
	done    chan struct{} // closed when the answer is in
	samples []Sample
	err     error
	at      time.Time
	ttl     time.Duration
}

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Do runs expr through q with success cache freshness ttl (non-positive uses
// DefaultTTL). scope names the source (cluster and its generation) so two
// sources never share an answer. A caller whose context ends stops waiting;
// the query itself finishes for any other waiting callers.
func (c *Collector) Do(ctx context.Context, scope string, q Query, expr string, ttl time.Duration) ([]Sample, error) {
	s, _, err := c.DoAt(ctx, scope, q, expr, ttl)
	return s, err
}

// DoAt is Do and also returns the timestamp of the cached or fetched answer.
func (c *Collector) DoAt(ctx context.Context, scope string, q Query, expr string, ttl time.Duration) ([]Sample, time.Time, error) {
	if err := ctx.Err(); err != nil {
		return nil, time.Time{}, err
	}
	if ttl <= 0 {
		ttl = DefaultTTL
	}
	key := scope + "|" + expr // a scope has no |
	now := c.now()
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[string]*cachedAnswer{}
		c.sem = make(chan struct{}, MaxParallel)
	}
	if a, ok := c.cache[key]; ok {
		finished := false
		select {
		case <-a.done:
			finished = true
		default:
		}
		effectiveTTL := ttl
		if finished && a.err != nil {
			effectiveTTL = FailedTTL
		}
		if !finished || now.Sub(a.at) < effectiveTTL {
			c.mu.Unlock()
			select {
			case <-a.done:
				return a.samples, a.at, a.err
			case <-ctx.Done():
				return nil, time.Time{}, ctx.Err()
			}
		}
	}
	if len(c.cache) >= MaxCached {
		for k, v := range c.cache {
			select {
			case <-v.done:
				vttl := v.ttl
				if v.err != nil {
					vttl = FailedTTL
				}
				if now.Sub(v.at) > vttl {
					delete(c.cache, k)
				}
			default:
			}
		}
		if len(c.cache) >= MaxCached {
			clear(c.cache)
		}
	}
	a := &cachedAnswer{done: make(chan struct{}), at: now, ttl: ttl}
	c.cache[key] = a
	sem := c.sem
	c.mu.Unlock()

	go func() {
		defer close(a.done)
		sem <- struct{}{}
		defer func() { <-sem }()
		// The answer is shared: it does not end when this caller goes away.
		qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), CallTimeout)
		defer cancel()
		s, err := q(qctx, expr)
		if len(s) > MaxAnswerSeries {
			s = s[:MaxAnswerSeries]
		}
		a.samples, a.err = s, err
	}()
	select {
	case <-a.done:
		return a.samples, a.at, a.err
	case <-ctx.Done():
		return nil, time.Time{}, ctx.Err()
	}
}
