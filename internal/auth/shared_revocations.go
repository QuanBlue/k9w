package auth

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// revocationView is what this replica knows of the shared revocation list. A
// request that finds the copy older than revocationFresh reads it again; any
// number of requests share one read. While reads fail the old copy serves for
// revocationGrace, then nothing is accepted.
type revocationView struct {
	list *store.Revocations
	now  func() time.Time
	log  *slog.Logger

	mu sync.Mutex
	// known only grows (until entries expire): a list that was reset or lost
	// cannot make a replica forget a revocation it has seen.
	known map[string]store.Revocation
	// readAt is when the last successful read started: the copy is at least
	// that recent. failedAt is when the last read that failed started.
	readAt, failedAt, loggedAt time.Time
	pending                    *revocationRead
}

type revocationRead struct{ done chan struct{} }

// newRevocationView starts from the list read at start (readAt).
func newRevocationView(list *store.Revocations, first map[string]store.Revocation, readAt time.Time, now func() time.Time, log *slog.Logger) *revocationView {
	v := &revocationView{list: list, now: now, log: log, known: map[string]store.Revocation{}, readAt: readAt}
	v.mergeLocked(first, readAt)
	return v
}

func (v *revocationView) mergeLocked(m map[string]store.Revocation, now time.Time) {
	for id, r := range v.known {
		if !now.Before(r.Expires) {
			delete(v.known, id)
		}
	}
	for id, r := range m {
		if cur, ok := v.known[id]; ok {
			r.Rotated = r.Rotated || cur.Rotated
			if cur.Expires.After(r.Expires) {
				r.Expires = cur.Expires
			}
		}
		v.known[id] = r
	}
}

// ensure makes the copy at most maxAge old, reading the list if needed. It
// returns ErrUnavailable when the list could not be read for longer than the
// grace period, or ctx ends while waiting.
func (v *revocationView) ensure(ctx context.Context, maxAge time.Duration) error {
	v.mu.Lock()
	now := v.now()
	if age := now.Sub(v.readAt); age >= 0 && age < maxAge {
		v.mu.Unlock()
		return nil
	}
	read := v.pending
	if read == nil && (v.failedAt.IsZero() || now.Sub(v.failedAt) >= revocationRetry || now.Before(v.failedAt)) {
		read = &revocationRead{done: make(chan struct{})}
		v.pending = read
		go v.read(read, now)
	}
	v.mu.Unlock()
	if read != nil {
		select {
		case <-read.done:
		case <-ctx.Done():
			return ErrUnavailable
		}
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.now().Sub(v.readAt) < max(revocationGrace, maxAge) {
		return nil
	}
	return ErrUnavailable
}

// read reads the list once. The context is not a request's: other requests
// wait for the same read.
func (v *revocationView) read(r *revocationRead, started time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), revocationReadTimeout)
	defer cancel()
	m, err := v.list.Load(ctx, started)

	v.mu.Lock()
	defer v.mu.Unlock()
	defer close(r.done)
	v.pending = nil
	if err != nil {
		v.failedAt = started
		// Once a minute: every request of an outage would repeat it.
		if started.Sub(v.loggedAt) >= time.Minute {
			v.loggedAt = started
			v.log.Error("auth: cannot read the shared list of revoked sessions; signed-in requests are refused once the last copy is older than the grace period",
				"grace", revocationGrace, "last_read", v.readAt.UTC().Format(time.RFC3339), "err", err)
		}
		return
	}
	if !v.failedAt.IsZero() {
		v.log.Info("auth: the shared list of revoked sessions is readable again")
		v.failedAt, v.loggedAt = time.Time{}, time.Time{}
	}
	v.mergeLocked(m, started)
	v.readAt = started
}

// lookup returns the revocation of a session (its ID or reference), if this
// replica knows one.
func (v *revocationView) lookup(sid string) (store.Revocation, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	r, ok := v.known[store.SessionRef(sid)]
	return r, ok
}

// add records a revocation this replica wrote itself.
func (v *revocationView) add(sid string, r store.Revocation) {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.mergeLocked(map[string]store.Revocation{store.SessionRef(sid): r}, v.now())
}
