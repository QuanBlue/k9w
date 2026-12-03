package ai

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Tests for the review of the stored conversations (ADR 0014): each one
// fails without its fix.

// flakyBackend fails its saves while fail is set, answers the first save with
// a conflict when conflictOnce is set, and holds the first save until release
// is closed when hold is set.
type flakyBackend struct {
	store.Backend
	fail         atomic.Bool
	conflictOnce atomic.Bool
	hold         atomic.Bool
	held         chan struct{} // closed when a save is held
	release      chan struct{}
}

func (f *flakyBackend) Save(ctx context.Context, prev store.Snapshot, data map[string][]byte) error {
	if f.fail.Load() {
		return errors.New("the API server cannot be reached")
	}
	if f.conflictOnce.CompareAndSwap(true, false) {
		return store.ErrConflict
	}
	if f.hold.CompareAndSwap(true, false) {
		close(f.held)
		<-f.release
	}
	return f.Backend.Save(ctx, prev, data)
}

func flakyShards() ([]store.Backend, []*flakyBackend) {
	out := make([]store.Backend, store.ConvShards)
	fs := make([]*flakyBackend, store.ConvShards)
	for i := range out {
		fs[i] = &flakyBackend{Backend: store.NewMemoryBackend(), held: make(chan struct{}), release: make(chan struct{})}
		out[i] = fs[i]
	}
	return out, fs
}

// flakyReplicas are replicas() over flaky shards.
func flakyReplicas(t *testing.T) (a, b *env, fs []*flakyBackend) {
	t.Helper()
	shards, fs := flakyShards()
	key := convKey()
	a, b = newEnv(t), newEnv(t)
	b.clk = a.clk
	b.svc.now = a.clk.Now
	a.svc.SetConversations(newTestConvStore(t, shards, key, a.clk.Now))
	b.svc.SetConversations(newTestConvStore(t, shards, key, a.clk.Now))
	return a, b, fs
}

func (e *env) cached(conv string) *conv {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	return e.svc.convs[conv]
}

// askUnsaved is a turn whose save fails, so the conversation stays unsaved on
// this replica until something saves it (no retry timer is left running).
func (e *env) askUnsaved(fs []*flakyBackend, text string) []Event {
	return e.unsaved(fs, "", func() []Event { return e.ask(idAlice, "", text) })
}

// unsaved runs turn while the store refuses writes; conv is its conversation
// when the events do not name it.
func (e *env) unsaved(fs []*flakyBackend, conv string, turn func() []Event) []Event {
	for _, f := range fs {
		f.fail.Store(true)
	}
	evs := turn()
	if conv == "" {
		conv = convOf(evs)
	}
	c := e.cached(conv)
	e.svc.mu.Lock()
	c.saveTimer.Stop()
	e.svc.mu.Unlock()
	for _, f := range fs {
		f.fail.Store(false)
	}
	return evs
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(3 * time.Second); time.Now().Before(deadline); time.Sleep(5 * time.Millisecond) {
		if ok() {
			return
		}
	}
	t.Fatal(what)
}

// 1. A turn that starts between marking a proposal used and storing it must
// not let the write run: the store would still say unused, and another
// replica could run it again.
func TestProposalIsNotRunWhenUsedIsNotStored(t *testing.T) {
	a, b, _ := replicas(t)
	for _, e := range []*env{a, b} {
		e.put("apps/v1/deployments", "default", "web", deployment(3))
	}
	card, conv := a.proposal(actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))
	a.flush()
	testHookProposalSave = func() {
		a.svc.mu.Lock()
		a.svc.convs[conv].running = true // a chat message admitted meanwhile
		a.svc.mu.Unlock()
	}
	_, err := a.svc.BeginProposal(idAlice, card.ID, exOf(card))
	testHookProposalSave = nil
	a.svc.mu.Lock()
	a.svc.convs[conv].running = false
	a.svc.mu.Unlock()
	if err == nil {
		t.Fatal("the write was allowed while \"used\" was not stored")
	}
	// Nothing ran, so the proposal is still usable once, on any replica.
	if _, err := b.svc.BeginProposal(idAlice, card.ID, exOf(card)); err != nil {
		t.Fatalf("begin on b: %v", err)
	}
	if _, err := a.svc.BeginProposal(idAlice, card.ID, exOf(card)); err == nil {
		t.Fatal("used twice")
	}
}

// 2 and 8. A store that cannot be written refuses the write with its own
// error, and the copy is saved later instead of staying unsaved for good.
func TestImmediateSaveThatFailsIsRetried(t *testing.T) {
	old := convRetryDelay
	convRetryDelay = 10 * time.Millisecond
	t.Cleanup(func() { convRetryDelay = old })
	a, _, fs := flakyReplicas(t)
	a.put("apps/v1/deployments", "default", "web", deployment(3))
	card, conv := a.proposal(actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))
	// The turn that waits for a decision is saved at once, by a timer: wait
	// for it, so that no save but the retry can clean the copy later.
	eventually(t, "the proposal was never saved", func() bool {
		c := a.cached(conv)
		a.svc.mu.Lock()
		defer a.svc.mu.Unlock()
		return c != nil && !c.dirty
	})
	for _, f := range fs {
		f.fail.Store(true)
	}
	_, err := a.svc.BeginProposal(idAlice, card.ID, exOf(card))
	if !errors.Is(err, ErrProposalNotStored) {
		t.Fatalf("begin while the store fails: %v", err)
	}
	for _, f := range fs {
		f.fail.Store(false)
	}
	eventually(t, "the copy was never saved after the store came back", func() bool {
		c := a.cached(conv)
		a.svc.mu.Lock()
		defer a.svc.mu.Unlock()
		return c != nil && !c.dirty
	})
}

// 3. Deleting a conversation whose first save is writing: the save must not
// bring it back.
func TestDeleteWaitsForAFirstSaveInFlight(t *testing.T) {
	a, b, fs := flakyReplicas(t)
	a.script(stepText("x"))
	conv := convOf(a.askUnsaved(fs, "one"))
	c := a.cached(conv)
	f := fs[shardOf(conv)]
	f.hold.Store(true)
	var wg sync.WaitGroup
	wg.Go(func() { _ = a.svc.save(context.Background(), c, false) })
	<-f.held
	deleted := make(chan bool)
	go func() { deleted <- a.svc.Delete(idAlice, conv) }()
	time.Sleep(50 * time.Millisecond) // Delete is waiting, or (without the fix) done
	close(f.release)
	wg.Wait()
	if !<-deleted {
		t.Fatal("not deleted")
	}
	if _, ok := b.svc.Conversation(idAlice, conv); ok {
		t.Fatal("the first save brought the deleted conversation back")
	}
}

// 4. A conversation another replica has not saved yet when the account's
// conversations are deleted is not stored afterwards; one started after the
// deletion is.
func TestDeletionMarkerStopsAFirstSaveOnAnotherReplica(t *testing.T) {
	a, b, fs := flakyReplicas(t)
	a.script(stepText("x"), stepText("y"))
	before := convOf(a.askUnsaved(fs, "started before")) // on a, not saved yet
	a.clk.Advance(time.Second)
	if err := b.svc.DeleteUser(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	a.flush()
	if _, ok := b.svc.Conversation(idAlice, before); ok {
		t.Fatal("a conversation started before the deletion was stored after it")
	}
	if a.cached(before) != nil {
		t.Fatal("the refused copy stays on a")
	}
	a.clk.Advance(time.Second)
	after := convOf(a.ask(idAlice, "", "started after"))
	a.flush()
	if _, ok := b.svc.Conversation(idAlice, after); !ok {
		t.Fatal("a conversation started after the deletion was not stored")
	}
}

// The markers are kept a retention period, then dropped.
func TestDeletionMarkersExpire(t *testing.T) {
	ctx := context.Background()
	clk := newClock()
	shards := memShards()
	cs := newTestConvStore(t, shards, convKey(), clk.Now)
	if _, err := cs.DeleteOwner(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	snap, _ := shards[3].Load(ctx)
	if len(readTombs(snap.Data[tombKey])) != 1 {
		t.Fatalf("marker: %q", snap.Data[tombKey])
	}
	clk.Advance(convRetention + time.Hour)
	if _, err := cs.DeleteOwner(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	snap, _ = shards[3].Load(ctx)
	if tb := readTombs(snap.Data[tombKey]); len(tb) != 1 || tb[ownerHash("bob")] == 0 {
		t.Fatalf("markers: %v", tb)
	}
}

// 6. Retention does not delete a conversation used since it read the shards.
func TestSweepRechecksLastUse(t *testing.T) {
	ctx := context.Background()
	clk := newClock()
	cs := newTestConvStore(t, memShards(), convKey(), clk.Now)
	now := clk.Now()
	var ids []string
	for i := range maxStoredPerUser + 1 {
		id := newID()
		ids = append(ids, id)
		r := testRecord(id, "alice", now.Add(time.Duration(i)*time.Minute), "x")
		if _, err := cs.put(ctx, r, 0, r.Last, ""); err != nil {
			t.Fatal(err)
		}
	}
	oldest := ids[0]
	testHookSweep = func() {
		// Used on another replica meanwhile: now the most recent one.
		rec, meta, _, _ := cs.get(ctx, oldest, "alice", "")
		rec.Last = now.Add(time.Hour)
		if _, err := cs.put(ctx, rec, meta.Seq, rec.Last, ""); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { testHookSweep = nil })
	if _, err := cs.Sweep(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := cs.get(ctx, oldest, "alice", ""); !ok {
		t.Fatal("a conversation used during the sweep was deleted")
	}
}

// 7. A conversation too large to store, on its first save, stays on its
// replica instead of vanishing at the next read.
func TestTooLargeFirstSaveStaysOnItsReplica(t *testing.T) {
	a, _, fs := flakyReplicas(t)
	a.script(stepText("x"))
	conv := convOf(a.askUnsaved(fs, "one"))
	a.svc.mu.Lock()
	c := a.svc.convs[conv]
	for i := range c.items {
		c.items[i].Text = randText(400 << 10)
	}
	for i := range c.history {
		c.history[i].Text = randText(400 << 10)
	}
	a.svc.mu.Unlock()
	if err := a.svc.save(context.Background(), c, false); !errors.Is(err, errConvTooBig) {
		t.Fatalf("save: %v", err)
	}
	if _, ok := a.svc.Conversation(idAlice, conv); !ok {
		t.Fatal("the conversation vanished from its replica")
	}
}

// 9. The count of deleted conversations is not inflated by retries.
func TestDeleteCountIgnoresRetries(t *testing.T) {
	ctx := context.Background()
	shards, fs := flakyShards()
	cs := newTestConvStore(t, shards, convKey(), time.Now)
	for _, u := range []string{"alice", "alice", "bob"} {
		r := testRecord(newID(), u, time.Now(), "x")
		if _, err := cs.put(ctx, r, 0, r.Last, ""); err != nil {
			t.Fatal(err)
		}
	}
	for _, f := range fs {
		f.conflictOnce.Store(true)
	}
	n, err := DeleteStoredOwner(ctx, shards, "alice")
	if err != nil || n != 2 {
		t.Fatalf("deleted %d %v", n, err)
	}
}

// A write of the conversation by another replica between the read and the
// compare-and-swap that marks the proposal used (a's own save of its copy)
// does not make a valid proposal unusable: it is read again.
func TestProposalSurvivesAnUnrelatedWriteOnAnotherReplica(t *testing.T) {
	a, b, _ := replicas(t)
	for _, e := range []*env{a, b} {
		e.put("apps/v1/deployments", "default", "web", deployment(3))
	}
	card, conv := a.proposal(actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))
	eventually(t, "the proposal was never saved", func() bool {
		c := a.cached(conv)
		a.svc.mu.Lock()
		defer a.svc.mu.Unlock()
		return c != nil && !c.dirty
	})
	var once sync.Once
	testHookProposalSave = func() {
		once.Do(func() {
			// a saves its copy (nothing about the proposal changed) after b read it.
			c := a.cached(conv)
			a.svc.mu.Lock()
			c.dirty = true
			c.gen++
			a.svc.mu.Unlock()
			a.flush()
		})
	}
	t.Cleanup(func() { testHookProposalSave = nil })
	if _, err := b.svc.BeginProposal(idAlice, card.ID, exOf(card)); err != nil {
		t.Fatalf("begin on b after an unrelated write: %v", err)
	}
	testHookProposalSave = nil
	// Still used once.
	if _, err := a.svc.BeginProposal(idAlice, card.ID, exOf(card)); err == nil {
		t.Fatal("used twice")
	}
}

// The proposal is never used twice, even when both replicas try at the same
// moment. (That one of them gets it is TestProposalSurvivesAnUnrelatedWrite:
// with bounded attempts, all of them may give up under heavy contention,
// which is safe.)
func TestProposalRaceOnTwoReplicasRunsOnce(t *testing.T) {
	for range 20 {
		a, b, _ := replicas(t)
		for _, e := range []*env{a, b} {
			e.put("apps/v1/deployments", "default", "web", deployment(3))
		}
		card, _ := a.proposal(actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))
		a.flush()
		var ok atomic.Int32
		var wg sync.WaitGroup
		errs := make([]error, 4)
		for i, e := range []*env{a, b, a, b} {
			wg.Go(func() {
				_, errs[i] = e.svc.BeginProposal(idAlice, card.ID, exOf(card))
				if errs[i] == nil {
					ok.Add(1)
				}
			})
		}
		wg.Wait()
		if n := ok.Load(); n > 1 {
			t.Fatalf("the proposal ran %d times: %v", n, errs)
		}
	}
}
