package ai

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// c4AIAReplica is a Service over shared conversation shards with a log the
// test can read.
func c4AIAReplica(t *testing.T, shards []store.Backend, key []byte, clk *fakeClock) (*env, *c4AIALog) {
	t.Helper()
	var lg c4AIALog
	e := newEnv(t, func(_ *Config, o *Options) {
		o.Logger = slog.New(slog.NewTextHandler(&lg, nil))
		if clk != nil {
			o.Now = clk.Now
		}
	})
	if clk != nil {
		e.clk = clk
	}
	if shards != nil {
		e.svc.SetConversations(newTestConvStore(t, shards, key, e.clk.Now))
	}
	return e, &lg
}

// c4AIAAskWithStoreDown runs a turn while every shard refuses writes and leaves
// the conversation unsaved, with no retry timer.
func c4AIAAskWithStoreDown(e *env, fs []*c4AIAFlaky) []Event {
	down := error(errStoreDown)
	for _, f := range fs {
		f.saveErr.Store(&down)
	}
	evs := e.ask(idAlice, "", "q")
	c := e.cached(convOf(evs))
	e.svc.mu.Lock()
	c.saveTimer.Stop()
	e.svc.mu.Unlock()
	for _, f := range fs {
		f.saveErr.Store(nil)
	}
	return evs
}

func TestC4AIA_ConversationStoreSetOnce(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if e.svc.ConversationStore() != "memory" {
		t.Errorf("store %q", e.svc.ConversationStore())
	}
	if u, err := e.svc.ConversationUsage(ctx); u != nil || err != nil {
		t.Errorf("usage without a store: %v %v", u, err)
	}
	e.svc.FlushConversations() // nothing to do
	if err := e.svc.DeleteUser(ctx, "alice"); err != nil {
		t.Errorf("delete user without a store: %v", err)
	}
	e.svc.dropDeleted(ctx, idAlice.Key(), "") // nothing to do

	e.svc.SetConversations(nil)
	if e.svc.ConversationStore() != "memory" {
		t.Error("a nil store was set")
	}
	first, err := NewConvStore(memShards(), convKey(), ConvFile, nil, e.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.SetConversations(first)
	second, err := NewConvStore(memShards(), convKey(), ConvSecret, nil, e.clk.Now)
	if err != nil {
		t.Fatal(err)
	}
	e.svc.SetConversations(second) // once only
	if e.svc.ConversationStore() != ConvFile {
		t.Errorf("store %q", e.svc.ConversationStore())
	}
	if u, err := e.svc.ConversationUsage(ctx); err != nil || len(u) != 0 {
		t.Errorf("usage of an empty store: %v %v", u, err)
	}

	closed := newEnv(t)
	closed.svc.Close()
	closed.svc.SetConversations(second)
	if closed.svc.ConversationStore() != "memory" {
		t.Error("a store was set on a closed service")
	}
}

func TestC4AIA_RetentionRunsAtStartAndLogs(t *testing.T) {
	t.Run("a store that cannot be read", func(t *testing.T) {
		shards, fs := c4AIAShards()
		for _, f := range fs {
			f.failLoads.Store(true)
		}
		_, lg := c4AIAReplica(t, shards, convKey(), nil)
		eventually(t, "no warning from the retention", func() bool {
			return strings.Contains(lg.String(), "the retention of the stored conversations failed")
		})
	})
	t.Run("expired conversations are deleted", func(t *testing.T) {
		shards, key := memShards(), convKey()
		clk := newClock()
		cs := newTestConvStore(t, shards, key, clk.Now)
		old := clk.Now().Add(-convRetention - time.Hour)
		for range 2 {
			rec := testRecord(newID(), "alice", old, "x")
			if _, err := cs.put(context.Background(), rec, 0, old, ""); err != nil {
				t.Fatal(err)
			}
		}
		_, lg := c4AIAReplica(t, shards, key, clk)
		eventually(t, "no line about the retention", func() bool {
			return strings.Contains(lg.String(), "stored conversations deleted by retention") && strings.Contains(lg.String(), "count=2")
		})
	})
}

func TestC4AIA_SaveWaitsForTheLockOnlyAsLongAsItsContext(t *testing.T) {
	shards, _ := c4AIAShards()
	e, _ := c4AIAReplica(t, shards, convKey(), nil)
	evs := e.ask(idAlice, "", "q")
	c := e.cached(convOf(evs))

	c.saveMu.Lock()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := e.svc.save(ctx, c, false); !errors.Is(err, context.Canceled) {
		t.Errorf("save with a lock held elsewhere: %v", err)
	}
	c.saveMu.Unlock()

	// A running turn is not saved; a caller that needs the state stored is told.
	e.svc.mu.Lock()
	c.running = true
	e.svc.mu.Unlock()
	if err := e.svc.save(context.Background(), c, false); err != nil {
		t.Errorf("save while running: %v", err)
	}
	if err := e.svc.save(context.Background(), c, true); !errors.Is(err, errConvBusy) {
		t.Errorf("must-save while running: %v", err)
	}
	e.svc.mu.Lock()
	c.running = false
	e.svc.mu.Unlock()
}

func TestC4AIA_TrimFailureAfterTheFirstSaveIsLogged(t *testing.T) {
	shards, fs := c4AIAShards()
	e, lg := c4AIAReplica(t, shards, convKey(), nil)
	e.script(stepText("hi"))
	e.svc.Turn(context.Background(), idAlice, testIP, []byte(c4AIAAsk), func(ev Event) bool {
		if ev.Ev == EvConv {
			// Another shard fails from now on: the trim of the account reads all of them.
			fs[(shardOf(ev.Conv)+1)%store.ConvShards].failLoads.Store(true)
		}
		return true
	})
	eventually(t, "no warning about the trim", func() bool {
		return strings.Contains(lg.String(), "the conversations of an account could not be trimmed")
	})
}

func TestC4AIA_FlushWritesWhatIsUnsavedAndLogsWhatFails(t *testing.T) {
	shards, fs := c4AIAShards()
	key := convKey()
	a, lg := c4AIAReplica(t, shards, key, nil)
	b, _ := c4AIAReplica(t, shards, key, a.clk)
	a.script(stepText("a1"))
	b.script(stepText("b1"))
	evs := c4AIAAskWithStoreDown(a, fs)
	cid := convOf(evs)

	// While the store refuses, the flush logs and keeps the copy dirty.
	down := error(errStoreDown)
	for _, f := range fs {
		f.saveErr.Store(&down)
	}
	a.svc.flushAll([]*conv{a.cached(cid)}, time.Minute)
	if !strings.Contains(lg.String(), "a conversation could not be saved at shutdown") {
		t.Errorf("log: %s", lg.String())
	}
	if c := a.cached(cid); !c.dirty {
		t.Error("a conversation that was not stored is no longer dirty")
	}
	// No time left: nothing is tried.
	a.svc.flushAll([]*conv{a.cached(cid), a.cached(cid)}, -time.Second)
	if !strings.Contains(lg.String(), "no time left") || !strings.Contains(lg.String(), "count=2") {
		t.Errorf("log: %s", lg.String())
	}

	// The store is back: the flush stores it and another replica continues it.
	for _, f := range fs {
		f.saveErr.Store(nil)
	}
	a.svc.FlushConversations()
	if c := a.cached(cid); c.dirty {
		t.Error("still dirty after the flush")
	}
	wantShape(t, b.ask(idAlice, cid, "next"), "conv text done:answer")
}

func TestC4AIA_ContinuingNeedsTheStoreToBeReadable(t *testing.T) {
	shards, fs := c4AIAShards()
	key := convKey()
	a, _ := c4AIAReplica(t, shards, key, nil)
	b, _ := c4AIAReplica(t, shards, key, a.clk)
	a.script(stepText("a1"))
	b.script(stepText("b1"))
	conv := convOf(a.ask(idAlice, "", "q"))
	fs[shardOf(conv)].failLoads.Store(true)
	d := last(b.ask(idAlice, conv, "next"))
	if d.End != EndError || d.Code != "busy" || d.Note != noteConvRead {
		t.Fatalf("done: %+v", d)
	}
	// Opening it says so too, instead of "no such conversation".
	if _, ok, err := b.svc.ReadConversation(idAlice, conv); ok || !errors.Is(err, ErrConvRead) {
		t.Fatalf("open with the store down: %v %v", ok, err)
	}
	fs[shardOf(conv)].failLoads.Store(false)
	wantShape(t, b.ask(idAlice, conv, "next"), "conv text done:answer")
}

func TestC4AIA_UnsavedCopyIsKeptWhenTheDeletionMarkersCannotBeRead(t *testing.T) {
	shards, fs := c4AIAShards()
	a, lg := c4AIAReplica(t, shards, convKey(), nil)
	a.script(stepText("a1"), stepText("a2"))
	conv := convOf(c4AIAAskWithStoreDown(a, fs))
	fs[shardOf(conv)].failLoads.Store(true)
	// The copy has changes the store lacks: it is used as it is, and the markers
	// of the account are looked up (and cannot be read).
	a.svc.dropDeleted(context.Background(), idAlice.Key(), conv)
	if !strings.Contains(lg.String(), "the deletion markers cannot be read") {
		t.Errorf("log: %s", lg.String())
	}
	if a.cached(conv) == nil {
		t.Error("the copy was dropped though its marker could not be read")
	}
	fs[shardOf(conv)].failLoads.Store(false)
}

func TestC4AIA_DeleteUserDropsUnsavedCopiesOfOtherReplicas(t *testing.T) {
	shards, fs := c4AIAShards()
	key := convKey()
	a, _ := c4AIAReplica(t, shards, key, nil)
	b, _ := c4AIAReplica(t, shards, key, a.clk)
	a.script(stepText("a1"))
	conv := convOf(c4AIAAskWithStoreDown(a, fs))
	// The account is deleted on another replica after the conversation started.
	a.clk.Advance(time.Second)
	if err := b.svc.DeleteUserBefore(context.Background(), idAlice.Username, a.clk.Now()); err != nil {
		t.Fatal(err)
	}
	a.svc.dropDeleted(context.Background(), idAlice.Key(), "")
	if a.cached(conv) != nil {
		t.Error("an unsaved copy of a deleted account survived")
	}
}
