package app

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// restorePoll is how often a server reads the keys for a restore
// (internal/backup.RestorePoll; not imported here to keep the app's
// dependencies flat).
const restorePoll = 2 * time.Second

// restoreFailedPolls is how many reads of the keys in a row may fail before
// the server pauses as if a restore held the lock: one that cannot see the
// lock must not keep serving through a restore (3 polls are the restore's
// settle time).
const restoreFailedPolls = 3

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

	mu     sync.Mutex
	clock  store.LockClock
	failed int

	paused   atomic.Bool
	reloaded atomic.Bool
	// stale: the state was restored and this generation waits to reload
	// (deferred by hold, or asked of the supervisor, which may retry for some
	// time): it would serve with the replaced keys, so it answers 503 as if
	// paused until it is replaced.
	stale atomic.Bool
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
		rctx, cancel := context.WithTimeout(ctx, max(interval, 5*time.Second))
		w.check(rctx)
		cancel()
	}
}

// check reads the keys once.
func (w *restoreWatch) check(ctx context.Context) {
	snap, err := w.b.Load(ctx)
	w.mu.Lock()
	var locked, restored bool
	if err != nil {
		// Cannot see a lock: after a few failures in a row, act as if there
		// were one.
		w.failed++
		locked = w.paused.Load() || w.failed >= restoreFailedPolls
	} else {
		w.failed = 0
		_, locked = w.clock.Active(snap.Data, w.now())
		restored = string(snap.Data[store.KeyRestoreID]) != w.id
	}
	w.mu.Unlock()
	w.setPaused(locked, err)
	if restored && !w.reloaded.Swap(true) {
		if w.reload == nil {
			w.log.Error("restore: the state was restored; restart k9w to use it")
			return
		}
		w.mu.Lock()
		if w.holds > 0 {
			w.deferred = RestoreReason
			w.stale.Store(true)
			w.mu.Unlock()
			w.log.Warn("restore: the state was restored; reloading when the restore's request ends")
			return
		}
		w.mu.Unlock()
		w.stale.Store(true) // until the reload replaces this generation, also while it retries
		w.log.Warn("restore: the state was restored; reloading")
		w.reload(RestoreReason)
	}
}

func (w *restoreWatch) setPaused(locked bool, err error) {
	if was := w.paused.Swap(locked); was == locked {
		return
	}
	switch {
	case locked && err != nil:
		w.log.Warn("restore: the keys cannot be read, so a restore may be running unseen; requests are refused until they can", "err", err)
	case locked:
		w.log.Warn("restore: a restore is writing the state; requests are refused until it ends")
	default:
		w.log.Info("restore: no restore lock; serving again")
	}
	if locked && w.onPause != nil {
		w.onPause()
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

// Paused reports whether a restore holds the lock, or the state was restored
// and this generation has not been replaced yet (the reload waits for this
// server's own restore request to end, or is being retried).
func (w *restoreWatch) Paused() bool { return w != nil && (w.paused.Load() || w.stale.Load()) }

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
