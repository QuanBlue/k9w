package events

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// warned collects the warnings of the log.
type warned struct {
	slog.Handler
	mu  sync.Mutex
	got []string
}

func (w *warned) Enabled(context.Context, slog.Level) bool { return true }

func (w *warned) Handle(_ context.Context, r slog.Record) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.got = append(w.got, r.Message)
	return nil
}

func (w *warned) count(part string) (n int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	for _, m := range w.got {
		if strings.Contains(m, part) {
			n++
		}
	}
	return n
}

func TestLoopWritesAndWarnsNoMoreThanEveryTenMinutes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		b := &flaky{Backend: store.NewMemoryBackend(), down: true}
		h := &warned{Handler: slog.DiscardHandler}
		l := New(Options{Logger: slog.New(h)})
		if err := l.Open([]store.Backend{b}, testKey); err != nil {
			t.Fatal(err)
		}
		l.Add(denied("alice", "x"))
		l.Start()
		sleep := func(d time.Duration) {
			time.Sleep(d)
			synctest.Wait()
		}
		sleep(5 * time.Minute)
		if n := h.count("cannot write the event log"); n != 1 || !l.Behind() {
			t.Fatalf("%d warnings", n)
		}
		sleep(10 * time.Minute)
		if n := h.count("cannot write the event log"); n != 2 {
			t.Fatalf("%d warnings after 15 minutes", n)
		}
		b.mu.Lock()
		b.down = false
		b.mu.Unlock()
		sleep(FlushEvery)
		if l.Behind() {
			t.Fatal("still behind")
		}
		b.mu.Lock()
		b.down = true
		b.mu.Unlock()
		l.Add(denied("alice", "y"))
		l.Close()
		if h.count("are lost") != 1 {
			t.Fatalf("the loss is not said: %v", h.got)
		}
	})
}

func TestFullQueueOfRefusedQuestionsTakesNoMore(t *testing.T) {
	ck := &clock{t: t0}
	l := newLog(t, memory(1), ck)
	q := strings.Repeat("x", maxRaw)
	for i := range maxQueueBytes/maxRaw + 3 {
		l.Add(Event{User: fmt.Sprint("u", i%3), Type: TypeAIBlocked, Question: q, Name: fmt.Sprint(i)})
	}
	if len(l.queue) != maxQueueBytes/maxRaw || l.dropped != 3 {
		t.Fatalf("%d queued, %d dropped", len(l.queue), l.dropped)
	}
}

func TestWaitingIsBoundedWhileAShardCannotBeWritten(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(1)
	h := &warned{Handler: slog.DiscardHandler}
	l := New(Options{Now: ck.now, Logger: slog.New(h)})
	if err := l.Open(shards, testKey); err != nil {
		t.Fatal(err)
	}
	b := shards[0].(*flaky)
	b.down = true
	n := 0
	for round := 0; round < 8; round++ {
		for range maxQueueUser {
			l.Add(denied(fmt.Sprint("u", round), fmt.Sprint(n)))
			n++
		}
		if l.Flush(t.Context()) == nil {
			t.Fatal("no error")
		}
	}
	if len(l.waiting[0]) != maxWaiting || h.count("some records are lost") == 0 {
		t.Fatalf("%d waiting", len(l.waiting[0]))
	}
	// The newest are the ones kept.
	if got := l.waiting[0][maxWaiting-1].Name; got != fmt.Sprint(n-1) {
		t.Errorf("last %s", got)
	}
}
