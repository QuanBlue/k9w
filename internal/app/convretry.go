package app

import (
	"context"
	"log/slog"
	"sync"
	"time"
)

// The deletion of the conversations of an account that has ended (ADR 0014) is
// tried again in the background when it fails, so that a store that was
// unreachable for a moment does not leave them (and no deletion marker) behind
// until the retention.

var (
	// convRetryBase is the wait before the first retry; it doubles up to
	// convRetryMax (variables for the tests).
	convRetryBase = 10 * time.Second
	convRetryMax  = 10 * time.Minute
	// convRetryFor ends the retries: after the 7 days of the conversation
	// retention what nobody used is gone anyway.
	convRetryFor = 7 * 24 * time.Hour
	// convRetryTry bounds one try.
	convRetryTry = time.Minute
)

// convRetry runs the retries, one per account name. Its zero value is ready.
type convRetry struct {
	mu      sync.Mutex
	ctx     context.Context
	cancel  context.CancelFunc
	stopped bool
	// active holds the time of the latest deletion of each name being retried.
	active map[string]time.Time
	wg     sync.WaitGroup
}

// start tries try again, with a growing wait, until it succeeds, convRetryFor
// has passed or stop is called. try gets the time of the deletion it repeats.
// A name that already has a retry running gets none more: that one takes the
// later time, which covers both deletions.
func (r *convRetry) start(name string, at time.Time, log *slog.Logger, try func(context.Context, time.Time) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped {
		return
	}
	if prev, ok := r.active[name]; ok {
		if at.After(prev) {
			r.active[name] = at
		}
		return
	}
	if r.ctx == nil {
		r.ctx, r.cancel = context.WithCancel(context.Background())
		r.active = map[string]time.Time{}
	}
	r.active[name] = at
	r.wg.Add(1)
	go r.run(r.ctx, name, log, try)
}

func (r *convRetry) run(ctx context.Context, name string, log *slog.Logger, try func(context.Context, time.Time) error) {
	defer r.wg.Done()
	// done ends the retry of name unless a later deletion came in after the
	// try that succeeded (with at): that one is tried next.
	done := func(ok bool, at time.Time) bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		if ok && r.active[name].After(at) {
			return false
		}
		delete(r.active, name)
		return true
	}
	deadline := time.Now().Add(convRetryFor)
	delay := convRetryBase
	for {
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			done(false, time.Time{})
			return
		case <-t.C:
		}
		r.mu.Lock()
		at := r.active[name]
		r.mu.Unlock()
		tctx, cancel := context.WithTimeout(ctx, convRetryTry)
		err := try(tctx, at)
		cancel()
		switch {
		case err == nil:
			log.Info("assistant: the conversations of an account were deleted on a retry", "user", name)
			if done(true, at) {
				return
			}
			delay = convRetryBase
			continue
		case ctx.Err() != nil:
			done(false, time.Time{})
			return
		case time.Now().After(deadline):
			log.Error("assistant: giving up deleting the conversations of an account; the retention removes them", "user", name, "err", err)
			done(false, time.Time{})
			return
		}
		delay = min(delay*2, convRetryMax)
	}
}

// stop ends the retries and waits for the one that is running.
func (r *convRetry) stop() {
	r.mu.Lock()
	r.stopped = true
	cancel := r.cancel
	r.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	r.wg.Wait()
}
