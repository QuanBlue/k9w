package auth

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"net/netip"
	"runtime/debug"
	"sync"
	"sync/atomic"
	"time"
)

// hashQueue bounds the concurrent argon2 runs and decides fairly who runs
// next (auth-2 of assessment 1). Each run allocates the full memory parameter
// (64 MiB by default), so the number of slots follows the memory limit
// (hashSlots). Waiting requests are served:
//
//   - first those of a known device, a signed-in user or an administrator
//     (priority), which an anonymous flood cannot hold up;
//   - then the others in turn per client (an IPv4 address or an IPv6 /56), so
//     that many requests from one client take one turn each round, not the
//     whole queue.
//
// A client may have maxPerClient requests waiting and the queue maxWaiting in
// all; beyond that, or after timeout, the request is refused as busy.
type hashQueue struct {
	mu           sync.Mutex
	free         int
	prio         []*hashWaiter
	byClient     map[netip.Prefix][]*hashWaiter
	order        []netip.Prefix
	waiting      int
	maxWaiting   int
	maxPerClient int
	timeout      time.Duration

	// busy counts refusals for the log line (busyLog).
	busy   atomic.Int64
	logged atomic.Int64 // unix seconds of the last log line
	log    *slog.Logger
}

type hashWaiter struct {
	ch      chan struct{}
	granted bool
}

var errHashBusy = errors.New("auth: password hashing at capacity")

// hashClass is who asks for a hash: a client, and whether it has priority.
type hashClass struct {
	client netip.Prefix
	prio   bool
}

// hashClient is the queue's key of an address.
func hashClient(a netip.Addr) netip.Prefix {
	if a.Is4() || !a.IsValid() {
		return netip.PrefixFrom(a, a.BitLen())
	}
	p, _ := a.Prefix(56)
	return p
}

// hashSlots derives the number of concurrent hashes from the Go memory limit
// (cmd/k9w sets it to 90% of the container's limit): about 48 MiB for the
// rest of the process and memory + 16 MiB per hash. The chart's default limit
// of 192 MiB gives 1; 256 MiB gives 2. Without a limit it is 2.
func hashSlots(memoryKiB uint32) int {
	limit := debug.SetMemoryLimit(-1)
	if limit <= 0 || limit == math.MaxInt64 {
		return 2
	}
	per := int64(memoryKiB)*1024 + 16<<20
	n := (limit - 48<<20) / per
	return int(min(max(n, 1), 4))
}

func newHashQueue(slots int, timeout time.Duration, log *slog.Logger) *hashQueue {
	return &hashQueue{
		free: slots, byClient: map[netip.Prefix][]*hashWaiter{},
		maxWaiting: 8 * slots, maxPerClient: 2, timeout: timeout, log: log,
	}
}

func (q *hashQueue) acquire(ctx context.Context, c hashClass) (func(), error) {
	q.mu.Lock()
	if q.free > 0 {
		q.free--
		q.mu.Unlock()
		return q.release, nil
	}
	if q.waiting >= q.maxWaiting || (!c.prio && len(q.byClient[c.client]) >= q.maxPerClient) {
		q.mu.Unlock()
		q.refused()
		return nil, errHashBusy
	}
	w := &hashWaiter{ch: make(chan struct{})}
	q.waiting++
	if c.prio {
		q.prio = append(q.prio, w)
	} else {
		if len(q.byClient[c.client]) == 0 {
			q.order = append(q.order, c.client)
		}
		q.byClient[c.client] = append(q.byClient[c.client], w)
	}
	q.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, q.timeout)
	defer cancel()
	select {
	case <-w.ch:
		return q.release, nil
	case <-ctx.Done():
	}
	q.mu.Lock()
	if w.granted {
		// The slot came as the wait ended: hand it on.
		q.mu.Unlock()
		q.release()
	} else {
		q.removeLocked(w, c)
		q.mu.Unlock()
	}
	q.refused()
	return nil, errHashBusy
}

// release hands the slot to the next waiter, or frees it.
func (q *hashQueue) release() {
	q.mu.Lock()
	defer q.mu.Unlock()
	var w *hashWaiter
	switch {
	case len(q.prio) > 0:
		w, q.prio = q.prio[0], q.prio[1:]
	case len(q.order) > 0:
		c := q.order[0]
		ws := q.byClient[c]
		w = ws[0]
		q.order = q.order[1:]
		if len(ws) > 1 {
			q.byClient[c] = ws[1:]
			q.order = append(q.order, c)
		} else {
			delete(q.byClient, c)
		}
	default:
		q.free++
		return
	}
	q.waiting--
	w.granted = true
	close(w.ch)
}

func (q *hashQueue) removeLocked(w *hashWaiter, c hashClass) {
	q.waiting--
	if c.prio {
		for i, x := range q.prio {
			if x == w {
				q.prio = append(q.prio[:i:i], q.prio[i+1:]...)
				return
			}
		}
		return
	}
	ws := q.byClient[c.client]
	for i, x := range ws {
		if x == w {
			ws = append(ws[:i:i], ws[i+1:]...)
			break
		}
	}
	if len(ws) > 0 {
		q.byClient[c.client] = ws
		return
	}
	delete(q.byClient, c.client)
	for i, x := range q.order {
		if x == c.client {
			q.order = append(q.order[:i:i], q.order[i+1:]...)
			break
		}
	}
}

// refused counts a busy refusal and writes a log line at most every 10 s.
func (q *hashQueue) refused() {
	q.busy.Add(1)
	if q.log == nil {
		return
	}
	now := time.Now().Unix()
	last := q.logged.Load()
	if now-last < 10 || !q.logged.CompareAndSwap(last, now) {
		return
	}
	q.log.Warn("auth: password checks are at capacity; sign-in attempts are refused as busy (see the login_refused audit lines with reason=busy)",
		"refusedSinceLastLine", q.busy.Swap(0))
}
