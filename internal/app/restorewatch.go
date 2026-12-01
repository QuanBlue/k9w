package app

import (
	"context"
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

// restoreWatch follows a restore (docs/decisions/0016-backup-restore.md)
// through the keys blob: while the restore's write lock is there, the server
// answers 503 to every request but /healthz; when the restore ID changes, the
// state was replaced and the server reloads (a new generation reads the
// restored keys and records).
type restoreWatch struct {
	b      store.Backend
	log    *slog.Logger
	now    func() time.Time
	reload func(reason string)

	id       string
	paused   atomic.Bool
	reloaded atomic.Bool
	// holds counts the restores this server is running itself (the admin
	// console): their request must end before the server reloads, or the
	// reload would drop the answer and close the audit sinks under it.
	// deferred is a reload that waits for them.
	mu       sync.Mutex
	holds    int
	deferred string
	cancel   context.CancelFunc
	done     chan struct{}
	once     sync.Once
}

// newRestoreWatch reads the keys once (the restore ID this generation started
// with, and a lock already held) and polls them every interval.
func newRestoreWatch(ctx context.Context, b store.Backend, interval time.Duration, reload func(string), log *slog.Logger, now func() time.Time) *restoreWatch {
	w := &restoreWatch{b: b, log: log, now: now, reload: reload, done: make(chan struct{})}
	if snap, err := b.Load(ctx); err == nil {
		w.id = string(snap.Data[store.KeyRestoreID])
		_, locked := store.ActiveRestoreLock(snap.Data, now())
		w.paused.Store(locked)
	}
	cctx, cancel := context.WithCancel(context.Background())
	w.cancel = cancel
	go w.run(cctx, interval)
	return w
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
	if err != nil {
		// Unreadable keys: keep the last state; the sign-in checks report it.
		return
	}
	_, locked := store.ActiveRestoreLock(snap.Data, w.now())
	if was := w.paused.Swap(locked); was != locked {
		if locked {
			w.log.Warn("restore: a restore is writing the state; requests are refused until it ends")
		} else {
			w.log.Info("restore: the restore lock is gone; serving again")
		}
	}
	if id := string(snap.Data[store.KeyRestoreID]); id != w.id && !w.reloaded.Swap(true) {
		if w.reload == nil {
			w.log.Error("restore: the state was restored; restart k9w to use it")
			return
		}
		w.mu.Lock()
		if w.holds > 0 {
			w.deferred = "state restored from a backup"
			w.mu.Unlock()
			w.log.Warn("restore: the state was restored; reloading when the restore's request ends")
			return
		}
		w.mu.Unlock()
		w.log.Warn("restore: the state was restored; reloading")
		w.reload("state restored from a backup")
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

// Paused reports whether a restore holds the lock.
func (w *restoreWatch) Paused() bool { return w != nil && w.paused.Load() }

func (w *restoreWatch) stop() {
	if w == nil {
		return
	}
	w.once.Do(func() {
		w.cancel()
		<-w.done
	})
}
