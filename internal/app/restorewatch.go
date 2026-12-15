package app

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/server"
	"github.com/QuanBlue/k9w/internal/store"
)

// restorePoll is how often a server reads the keys for a restore
// (internal/backup.RestorePoll; not imported here to keep the app's
// dependencies flat).
const restorePoll = 2 * time.Second

const (
	restoreReadTimeout = 10 * time.Second
	// Writes always need a fresh read. Keep serving reads through short outages.
	restoreUnreadableAfter = time.Minute
)

// RestoreReason is the reason of the reload a restore causes; the supervisor
// treats it apart (it retries, then exits, but never keeps the old state).
const RestoreReason = "state restored from a backup"

// restoreWatch follows a restore (docs/decisions/0016-backup-restore.md)
// through the keys blob:
//
//   - while the restore's write lock holds, the server answers 503 to every
//     request but /healthz, and onPause has cut what was running (sockets,
//     port forwards, assistant turns, unsaved conversations);
//   - when the restore ID differs from the one this generation started with,
//     the state was replaced and the server reloads (a new generation reads
//     the restored keys and records);
//   - allowWrite fences the stores a restore replaces: a write from this
//     generation is refused while the lock holds or after the restore ID
//     changed, so nothing sealed with the replaced keys lands in the restored
//     state.
type restoreWatch struct {
	b       store.Backend
	log     *slog.Logger
	now     func() time.Time
	reload  func(reason string)
	onPause func()

	// id is the restore ID this generation started with.
	id string

	mu          sync.Mutex
	clock       store.LockClock
	failedSince time.Time
	reason      server.PauseReason
	// Once the restore ID changes this generation stays paused until replaced,
	// including while the reload is deferred or retried.
	stale bool
	// holds counts the restores this server is running itself (the admin
	// console): their request must end before the server reloads, or the
	// reload would drop the answer and close the audit sinks under it.
	// deferred is a reload that waits for them. Both under mu.
	holds    int
	deferred string
	cancel   context.CancelFunc
	done     chan struct{}
	once     sync.Once
}

// newRestoreWatch reads the keys once; start polls them. id is the restore ID
// of the keys this generation was built from.
func newRestoreWatch(ctx context.Context, b store.Backend, id string, reload func(string), onPause func(), log *slog.Logger, now func() time.Time) *restoreWatch {
	w := &restoreWatch{b: b, id: id, log: log, now: now, reload: reload, onPause: onPause, done: make(chan struct{})}
	w.check(ctx)
	return w
}

// start polls the keys every interval, once the generation is built (onPause
// uses its parts).
func (w *restoreWatch) start(interval time.Duration) {
	if w == nil || w.cancel != nil {
		return
	}
	cctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	go w.run(cctx, interval)
}

func (w *restoreWatch) run(ctx context.Context, interval time.Duration) {
	defer close(w.done)
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		w.check(ctx) // synchronous, even when a read outlasts the interval
	}
}

// check reads the keys once.
func (w *restoreWatch) check(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, restoreReadTimeout)
	snap, err := w.b.Load(ctx)
	cancel()

	w.mu.Lock()
	now := w.now()
	previous := w.reason
	var reload bool
	if err != nil {
		// A failed read can neither establish a restore nor clear a known one.
		if w.failedSince.IsZero() {
			w.failedSince = now
		}
		if w.reason == "" && now.Sub(w.failedSince) >= restoreUnreadableAfter {
			w.reason = server.StateUnreadable
		}
	} else {
		w.failedSince = time.Time{}
		_, locked := w.clock.Active(snap.Data, now)
		if !w.stale && string(snap.Data[store.KeyRestoreID]) != w.id {
			w.stale = true
			reload = true
		}
		if locked || w.stale {
			w.reason = server.RestoreInProgress
		} else {
			w.reason = ""
		}
	}
	reason := w.reason
	w.mu.Unlock()

	if reason != previous {
		switch reason {
		case server.StateUnreadable:
			w.log.Warn("restore: cannot read the keys, refusing requests until reads recover", "err", err)
		case server.RestoreInProgress:
			w.log.Warn("restore: the state is being replaced, refusing requests")
			if w.onPause != nil {
				w.onPause()
			}
		default:
			w.log.Info("restore: keys readable and no restore lock, serving again")
		}
	}
	if reload {
		if w.reload == nil {
			w.log.Error("restore: the state was restored; restart k9w to use it")
			return
		}
		w.mu.Lock()
		if w.holds > 0 {
			w.deferred = RestoreReason
			w.mu.Unlock()
			w.log.Warn("restore: the state was restored; reloading when the restore's request ends")
			return
		}
		w.mu.Unlock()
		w.log.Warn("restore: the state was restored; reloading")
		w.reload(RestoreReason)
	}
}

// hold keeps the server from reloading until the returned release is called
// (once): a restore made by this server waits for its own request. Nil w
// holds nothing.
func (w *restoreWatch) hold() func() {
	if w == nil {
		return func() {}
	}
	w.mu.Lock()
	w.holds++
	w.mu.Unlock()
	var once sync.Once
	return func() {
		once.Do(func() {
			w.mu.Lock()
			w.holds--
			reason := ""
			if w.holds == 0 {
				reason, w.deferred = w.deferred, ""
			}
			w.mu.Unlock()
			if reason != "" && w.reload != nil {
				w.log.Warn("restore: the state was restored; reloading")
				w.reload(reason)
			}
		})
	}
}

func (w *restoreWatch) pauseReason() server.PauseReason {
	if w == nil {
		return ""
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.reason
}

// Paused also stops background work during a prolonged keys outage.
func (w *restoreWatch) Paused() bool { return w.pauseReason() != "" }

// allowWrite reads the keys now and refuses a write while a restore holds the
// lock, after a restore (the ID changed: this generation's keys are the
// replaced ones), or when the keys cannot be read.
func (w *restoreWatch) allowWrite(ctx context.Context) error {
	snap, err := w.b.Load(ctx)
	if err != nil {
		return fmt.Errorf("%w (the keys cannot be read to rule a restore out: %v)", store.ErrRestoring, err)
	}
	if string(snap.Data[store.KeyRestoreID]) != w.id {
		return store.ErrRestoring
	}
	w.mu.Lock()
	_, locked := w.clock.Active(snap.Data, w.now())
	w.mu.Unlock()
	if locked {
		return store.ErrRestoring
	}
	return nil
}

func (w *restoreWatch) stop() {
	if w == nil {
		return
	}
	w.once.Do(func() {
		if w.cancel != nil {
			w.cancel()
			<-w.done
		}
	})
}

// restoreGuard wraps the stores a restore replaces (fencedBackend). It is made
// before the stores and armed once the keys, and so the watch, exist; until
// then (the start of a generation) writes pass.
type restoreGuard struct {
	w atomic.Pointer[restoreWatch]
}

func (g *restoreGuard) arm(w *restoreWatch) {
	if g != nil {
		g.w.Store(w)
	}
}

// wrap fences b. A nil guard or backend is returned as is.
func (g *restoreGuard) wrap(b store.Backend) store.Backend {
	if g == nil || b == nil {
		return b
	}
	if _, ok := b.(*fencedBackend); ok {
		return b
	}
	return &fencedBackend{Backend: b, g: g}
}

func (g *restoreGuard) wrapAll(bs []store.Backend) []store.Backend {
	if g == nil || bs == nil {
		return bs
	}
	out := make([]store.Backend, len(bs))
	for i, b := range bs {
		out[i] = g.wrap(b)
	}
	return out
}

// fencedBackend is a store whose writes a restore can refuse.
type fencedBackend struct {
	store.Backend
	g *restoreGuard
}

func (f *fencedBackend) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	if w := f.g.w.Load(); w != nil {
		if err := w.allowWrite(ctx); err != nil {
			return err
		}
	}
	return f.Backend.Save(ctx, base, data)
}
