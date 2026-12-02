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
	active  map[string]bool
	wg      sync.WaitGroup
}

// start tries try again, with a growing wait, until it succeeds, convRetryFor
// has passed or stop is called. An account that already has a retry running
// gets none more: that one deletes whatever is stored when it succeeds.
func (r *convRetry) start(name string, log *slog.Logger, try func(context.Context) error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stopped || r.active[name] {
		return
	}
	if r.ctx == nil {
		r.ctx, r.cancel = context.WithCancel(context.Background())
		r.active = map[string]bool{}
	}
	r.active[name] = true
	r.wg.Add(1)
	go r.run(r.ctx, name, log, try)
}

func (r *convRetry) run(ctx context.Context, name string, log *slog.Logger, try func(context.Context) error) {
	defer r.wg.Done()
	defer func() {
		r.mu.Lock()
		delete(r.active, name)
		r.mu.Unlock()
	}()
	deadline := time.Now().Add(convRetryFor)
	delay := convRetryBase
	for {
		t := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
		tctx, cancel := context.WithTimeout(ctx, convRetryTry)
		err := try(tctx)
		cancel()
		switch {
		case err == nil:
			log.Info("assistant: the conversations of an account were deleted on a retry", "user", name)
			return
		case ctx.Err() != nil:
			return
		case time.Now().After(deadline):
			log.Error("assistant: giving up deleting the conversations of an account; the retention removes them", "user", name, "err", err)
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
