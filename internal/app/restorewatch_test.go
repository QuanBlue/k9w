package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"sync/atomic"
	"testing"
	"time"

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

func TestRestoreWatchPausesAndReloads(t *testing.T) {
	b := store.NewMemoryBackend()
	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreID] = []byte("first") })
	var reloads atomic.Int32
	w := newRestoreWatch(context.Background(), b, 10*time.Millisecond, func(string) { reloads.Add(1) }, slog.New(slog.DiscardHandler), time.Now)
	defer w.stop()
	if w.Paused() {
		t.Fatal("paused without a lock")
	}
	lock, _ := json.Marshal(store.RestoreLock{ID: "r1", Until: time.Now().Add(time.Minute)})
	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreLock] = lock })
	eventually(t, "the pause", w.Paused)

	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreID] = []byte("r1") })
	eventually(t, "the reload", func() bool { return reloads.Load() == 1 })
	setKeys(t, b, func(d map[string][]byte) { delete(d, store.KeyRestoreLock) })
	eventually(t, "the end of the pause", func() bool { return !w.Paused() })
	time.Sleep(50 * time.Millisecond)
	if n := reloads.Load(); n != 1 {
		t.Fatalf("%d reloads, want 1", n)
	}
}

func TestRestoreWatchIgnoresAnExpiredLock(t *testing.T) {
	b := store.NewMemoryBackend()
	lock, _ := json.Marshal(store.RestoreLock{ID: "old", Until: time.Now().Add(-time.Second)})
	setKeys(t, b, func(d map[string][]byte) { d[store.KeyRestoreLock] = lock })
	w := newRestoreWatch(context.Background(), b, time.Hour, nil, slog.New(slog.DiscardHandler), time.Now)
	defer w.stop()
	if w.Paused() {
		t.Fatal("an expired lock pauses")
	}
}
