package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/server"
	"github.com/QuanBlue/k9w/internal/store"
)

func setKeys(t *testing.T, b store.Backend, edit func(map[string][]byte)) {
	t.Helper()
	ctx := context.Background()
	s, err := b.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	d := maps.Clone(s.Data)
	if d == nil {
		d = map[string][]byte{}
	}
	edit(d)
	if err := b.Save(ctx, s, d); err != nil {
		t.Fatal(err)
	}
}

func eventually(t *testing.T, what string, cond func() bool) {
	t.Helper()
	for range 400 {
		if cond() {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func lockJSON(t *testing.T, id string, at time.Time) []byte {
	t.Helper()
	b, err := json.Marshal(store.RestoreLock{ID: id, TTLSeconds: 60, At: at})
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// flaky is a keys store whose reads can be made to fail.
type flaky struct {
	*store.MemoryBackend
	fail atomic.Bool
}

func (f *flaky) Load(ctx context.Context) (store.Snapshot, error) {
	if f.fail.Load() {
		return store.Snapshot{}, errors.New("the API server is away")
	}
	return f.MemoryBackend.Load(ctx)
}

var quiet = slog.New(slog.DiscardHandler)

func TestRestoreWatchPausesAndReloads(t *testing.T) {
	b := store.NewMemoryBackend()
	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreID] = []byte("first") })
	var reloads, pauses atomic.Int32
	var reason atomic.Value
	w := newRestoreWatch(context.Background(), b, "first", func(r string) { reason.Store(r); reloads.Add(1) }, func() { pauses.Add(1) }, quiet, time.Now)
	w.start(10 * time.Millisecond)
	defer w.stop()
	if w.Paused() {
		t.Fatal("paused without a lock")
	}
	// The restoring host's clock is an hour behind: the lock holds anyway
	// (its TTL runs from when this server saw it).
	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreLock] = lockJSON(t, "r1", time.Now().Add(-time.Hour)) })
	eventually(t, "the pause", func() bool { return pauses.Load() == 1 })
	if w.pauseReason() != server.RestoreInProgress {
		t.Fatalf("pause reason %q", w.pauseReason())
	}

	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreID] = []byte("r1") })
	eventually(t, "the reload", func() bool { return reloads.Load() == 1 })
	if reason.Load() != RestoreReason {
		t.Fatalf("reason %v", reason.Load())
	}
	setKeys(t, b, func(d map[string][]byte) { delete(d, store.KeyRestoreLock) })
	w.stop()
	w.check(context.Background())
	if n := reloads.Load(); n != 1 {
		t.Fatalf("%d reloads, want 1", n)
	}
	// The state was replaced: the generation keeps refusing until the
	// supervisor replaces it, lock or not.
	if !w.Paused() {
		t.Fatal("the generation with the replaced keys serves again after the lock ended")
	}
}

// From the moment the reload is asked for, the old generation answers 503: the
// supervisor may retry the start for several seconds, and the generation would
// serve with the replaced keys meanwhile.
func TestRestoreWatchIsStaleWhileTheReloadRuns(t *testing.T) {
	b := store.NewMemoryBackend()
	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreID] = []byte("first") })
	var w *restoreWatch
	var staleAtReload atomic.Bool
	var reloads atomic.Int32
	w = newRestoreWatch(context.Background(), b, "first", func(string) { staleAtReload.Store(w.Paused()); reloads.Add(1) }, nil, quiet, time.Now)
	w.start(10 * time.Millisecond)
	defer w.stop()
	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreID] = []byte("r1") }) // no lock left
	eventually(t, "the reload", func() bool { return reloads.Load() == 1 })
	if !staleAtReload.Load() {
		t.Fatal("the old generation served while the reload was retried")
	}
	if !w.Paused() {
		t.Fatal("the old generation serves again")
	}
}

func TestRestoreWatchLockExpiresByItsOwnClock(t *testing.T) {
	b := store.NewMemoryBackend()
	now := time.Now()
	clock := func() time.Time { return now }
	// Written by a host far ahead: an absolute expiry would hold for hours.
	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreLock] = lockJSON(t, "r", now.Add(5*time.Hour)) })
	w := newRestoreWatch(context.Background(), b, "", nil, nil, quiet, clock)
	if !w.Paused() {
		t.Fatal("a fresh lock does not pause")
	}
	now = now.Add(61 * time.Second)
	w.check(context.Background())
	if w.Paused() {
		t.Fatal("the lock outlives its TTL from first sight")
	}
}

func TestRestoreWatchKeysOutage(t *testing.T) {
	ctx := context.Background()
	b := &flaky{MemoryBackend: store.NewMemoryBackend()}
	now := time.Now()
	var log bytes.Buffer
	var pauses, reloads int
	w := newRestoreWatch(ctx, b, "", func(string) { reloads++ }, func() { pauses++ },
		slog.New(slog.NewTextHandler(&log, nil)), func() time.Time { return now })
	b.fail.Store(true)
	for i := 0; i < 2; i++ {
		w.check(ctx)
		now = now.Add(restorePoll)
	}
	if w.Paused() {
		t.Fatal("paused after two failed reads")
	}
	// Many failures still leave reads and existing sessions alone.
	for elapsed := 2 * restorePoll; elapsed < restoreUnreadableAfter; elapsed += restorePoll {
		w.check(ctx)
		if w.Paused() || pauses != 0 || !errors.Is(w.allowWrite(ctx), store.ErrRestoring) {
			t.Fatalf("short outage: reason %q, pauses %d", w.pauseReason(), pauses)
		}
		now = now.Add(restorePoll)
	}
	w.check(ctx)
	w.check(ctx)
	if !w.Paused() || w.pauseReason() != server.StateUnreadable || pauses != 0 {
		t.Fatalf("long outage: reason %q, pauses %d", w.pauseReason(), pauses)
	}
	if strings.Count(log.String(), "level=WARN") != 1 || !strings.Contains(log.String(), "the API server is away") {
		t.Fatalf("want one warning with the underlying error, got %q", log.String())
	}

	b.fail.Store(false)
	w.check(ctx)
	if w.Paused() || w.allowWrite(ctx) != nil || reloads != 0 || pauses != 0 {
		t.Fatalf("recovery: reason %q, reloads %d, pauses %d", w.pauseReason(), reloads, pauses)
	}
	b.fail.Store(true)
	now = now.Add(restoreUnreadableAfter)
	w.check(ctx)
	if w.Paused() {
		t.Fatal("a good read did not reset the outage window")
	}
}

func TestRestoreWatchLockTakesPrecedenceOverOutage(t *testing.T) {
	ctx := context.Background()
	b := &flaky{MemoryBackend: store.NewMemoryBackend()}
	now := time.Now()
	var pauses, reloads int
	w := newRestoreWatch(ctx, b, "", func(string) { reloads++ }, func() { pauses++ }, quiet, func() time.Time { return now })
	b.fail.Store(true)
	w.check(ctx)
	now = now.Add(restoreUnreadableAfter)
	w.check(ctx)
	if w.pauseReason() != server.StateUnreadable || pauses != 0 {
		t.Fatal("unreadable keys treated as a restore")
	}

	b.fail.Store(false)
	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreLock] = lockJSON(t, "r1", now) })
	w.check(ctx)
	if w.pauseReason() != server.RestoreInProgress || pauses != 1 {
		t.Fatal("did not cut sessions immediately on seeing the lock")
	}
	b.fail.Store(true)
	w.check(ctx)
	now = now.Add(restoreUnreadableAfter)
	w.check(ctx)
	if w.pauseReason() != server.RestoreInProgress || pauses != 1 {
		t.Fatal("lost or repeated a known restore during an outage")
	}

	b.fail.Store(false)
	setKeys(t, b, func(d map[string][]byte) {
		delete(d, store.KeyRestoreLock)
		d[store.KeyRestoreID] = []byte("r1")
	})
	w.check(ctx)
	w.check(ctx)
	if w.pauseReason() != server.RestoreInProgress || reloads != 1 || pauses != 1 {
		t.Fatalf("stale generation: reason %q, reloads %d, pauses %d", w.pauseReason(), reloads, pauses)
	}
}

// A first read that fails does not make the first good one look like a
// restore: the generation's restore ID comes from the keys it was built from.
func TestRestoreWatchNoSpuriousReload(t *testing.T) {
	b := &flaky{MemoryBackend: store.NewMemoryBackend()}
	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreID] = []byte("r0") })
	b.fail.Store(true)
	var reloads atomic.Int32
	w := newRestoreWatch(context.Background(), b, "r0", func(string) { reloads.Add(1) }, nil, quiet, time.Now)
	b.fail.Store(false)
	w.check(context.Background())
	if reloads.Load() != 0 {
		t.Fatal("a failed first read caused a reload")
	}
}

func TestFencedBackendRefusesWritesAcrossARestore(t *testing.T) {
	ctx := context.Background()
	keys := &flaky{MemoryBackend: store.NewMemoryBackend()}
	setKeys(t, keys, func(d map[string][]byte) { d[store.KeyRestoreID] = []byte("r0") })
	g := &restoreGuard{}
	users := g.wrap(store.NewMemoryBackend())
	write := func() error {
		s, err := users.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return users.Save(ctx, s, map[string][]byte{"x": []byte(time.Now().String())})
	}
	if err := write(); err != nil {
		t.Fatalf("an unarmed guard refused: %v", err)
	}
	w := newRestoreWatch(ctx, keys, "r0", nil, nil, quiet, time.Now)
	g.arm(w)
	if err := write(); err != nil {
		t.Fatalf("refused without a restore: %v", err)
	}
	setKeys(t, keys, func(d map[string][]byte) { d[store.KeyRestoreLock] = lockJSON(t, "r1", time.Now()) })
	if err := write(); !errors.Is(err, store.ErrRestoring) {
		t.Fatalf("under the lock: %v", err)
	}
	// The restore wrote the keys and let go: this generation's keys are the
	// replaced ones, so it still may not write.
	setKeys(t, keys, func(d map[string][]byte) {
		d[store.KeyRestoreID] = []byte("r1")
		delete(d, store.KeyRestoreLock)
	})
	if err := write(); !errors.Is(err, store.ErrRestoring) {
		t.Fatalf("after the restore: %v", err)
	}
	// A generation built after the restore writes again.
	w2 := newRestoreWatch(ctx, keys, "r1", nil, nil, quiet, time.Now)
	g.arm(w2)
	if err := write(); err != nil {
		t.Fatalf("the new generation: %v", err)
	}
	keys.fail.Store(true)
	if err := write(); !errors.Is(err, store.ErrRestoring) {
		t.Fatalf("keys unreadable: %v", err)
	}
	if g.wrap(users) != users {
		t.Fatal("wrapped twice")
	}
}
