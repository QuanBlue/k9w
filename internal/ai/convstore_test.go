package ai

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// ---- harness ----

func memShards() []store.Backend {
	out := make([]store.Backend, store.ConvShards)
	for i := range out {
		out[i] = store.NewMemoryBackend()
	}
	return out
}

func convKey() []byte {
	k := make([]byte, store.KeySize)
	_, _ = rand.Read(k)
	return k
}

func newTestConvStore(t *testing.T, shards []store.Backend, key []byte, now func() time.Time) *ConvStore {
	t.Helper()
	cs, err := NewConvStore(shards, key, ConvSecret, nil, now)
	if err != nil {
		t.Fatal(err)
	}
	return cs
}

// replicas are two Services over one store, as two pods are.
func replicas(t *testing.T) (a, b *env, shards []store.Backend) {
	t.Helper()
	shards, key := memShards(), convKey()
	a, b = newEnv(t), newEnv(t)
	b.clk = a.clk
	b.svc.now = a.clk.Now
	a.svc.SetConversations(newTestConvStore(t, shards, key, a.clk.Now))
	b.svc.SetConversations(newTestConvStore(t, shards, key, a.clk.Now))
	return a, b, shards
}

// flush saves what the service has not saved yet, as the timer would.
func (e *env) flush() {
	e.t.Helper()
	s := e.svc
	var cs []*conv
	s.mu.Lock()
	for _, c := range s.convs {
		if c.dirty && !c.running {
			cs = append(cs, c)
		}
	}
	s.mu.Unlock()
	ctx := context.Background()
	for _, c := range cs {
		if err := s.save(ctx, c, false); err != nil && !errors.Is(err, errConvConflict) && !errors.Is(err, errConvTooBig) {
			e.t.Fatal(err)
		}
	}
}

func randText(n int) string {
	b := make([]byte, n*3/4+1)
	_, _ = rand.Read(b)
	return base64.StdEncoding.EncodeToString(b)[:n]
}

// idInShard returns a conversation ID of shard.
func idInShard(shard int) string {
	for {
		id := newID()
		if shardOf(id) == shard {
			return id
		}
	}
}

func testRecord(id, user string, last time.Time, text string) *convRecord {
	return &convRecord{
		V: convRecordVersion, ID: id, Key: kube.Identity{Username: user}.Key(), User: user, Rev: "1.x",
		Model: modelRef, Title: "title " + id[:4], Last: last,
		History: []Message{{Role: RoleUser, Text: "q " + text}, {Role: RoleAssistant, Text: "a"}},
		Items:   []Item{{Kind: ItemUser, Text: "q"}, {Kind: ItemText, Text: "a"}},
	}
}

// ---- the store ----

func TestShardOfIsStableAndSpread(t *testing.T) {
	seen := map[int]bool{}
	for range 2000 {
		id := newID()
		s := shardOf(id)
		if s < 0 || s >= store.ConvShards || shardOf(id) != s {
			t.Fatalf("shard %d of %s", s, id)
		}
		seen[s] = true
	}
	if len(seen) != store.ConvShards {
		t.Fatalf("only %d shards used", len(seen))
	}
	conv := newID()
	for range 50 {
		if c := cardIDFor(conv); shardOf(c) != shardOf(conv) || !validConvID(c) {
			t.Fatalf("card %s not in the shard of %s", c, conv)
		}
	}
}

func TestSealBindsIDOwnerAndKey(t *testing.T) {
	ctx := context.Background()
	shards, key := memShards(), convKey()
	cs := newTestConvStore(t, shards, key, time.Now)
	id := newID()
	rec := testRecord(id, "alice", time.Now(), "secret pod logs")
	if _, err := cs.put(ctx, rec, 0, rec.Last, ""); err != nil {
		t.Fatal(err)
	}
	got, _, ok, err := cs.get(ctx, id, "alice", "")
	if err != nil || !ok || got.History[0].Text != "q secret pod logs" {
		t.Fatalf("%v %v %+v", ok, err, got)
	}
	// The content is not in the Secret in the clear.
	b := shards[shardOf(id)].(*store.MemoryBackend)
	snap, _ := b.Load(ctx)
	if strings.Contains(string(snap.Data[id]), "secret pod logs") || strings.Contains(string(snap.Data[id]), "title") {
		t.Fatal("content stored in the clear")
	}
	// Wrong owner or cluster: not found.
	if _, _, ok, _ := cs.get(ctx, id, "bob", ""); ok {
		t.Fatal("another owner read it")
	}
	if _, _, ok, _ := cs.get(ctx, id, "alice", "other"); ok {
		t.Fatal("read on another cluster")
	}
	// Without the key: nothing opens.
	other := newTestConvStore(t, shards, convKey(), time.Now)
	if _, _, ok, _ := other.get(ctx, id, "alice", ""); ok {
		t.Fatal("opened with another key")
	}

	// A record moved to another ID (same shard) does not open there.
	cs2 := newTestConvStore(t, memShards(), key, time.Now)
	_, _ = cs2.put(ctx, testRecord(id, "alice", time.Now(), "x"), 0, time.Now(), "")
	moved := cardIDFor(id)
	sb := cs2.shards[shardOf(id)]
	snap, _ = sb.Load(ctx)
	data := map[string][]byte{moved: snap.Data[id]}
	if err := sb.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := cs2.get(ctx, moved, "alice", ""); ok {
		t.Fatal("a record moved to another ID opened")
	}

	// A record given to another owner (header rewritten) does not open.
	cs3 := newTestConvStore(t, memShards(), key, time.Now)
	_, _ = cs3.put(ctx, testRecord(id, "alice", time.Now(), "x"), 0, time.Now(), "")
	sb = cs3.shards[shardOf(id)]
	snap, _ = sb.Load(ctx)
	e, ok := parseEntry(snap.Data[id])
	if !ok {
		t.Fatal("entry")
	}
	e.meta.Owner = "mallory"
	raw := e.encode()
	if err := sb.Save(ctx, snap, map[string][]byte{id: raw}); err != nil {
		t.Fatal(err)
	}
	if _, _, ok, _ := cs3.get(ctx, id, "mallory", ""); ok {
		t.Fatal("a record given to another owner opened")
	}
	if _, ok := cs3.openSummary(id, e); ok {
		t.Fatal("its summary opened")
	}
}

func TestShardEvictsLeastRecentlyUsed(t *testing.T) {
	ctx := context.Background()
	cs := newTestConvStore(t, memShards(), convKey(), time.Now)
	base := time.Now()
	var ids []string
	// Each record is about 200 KiB compressed (random text does not compress).
	for i := range 6 {
		id := idInShard(3)
		ids = append(ids, id)
		rec := testRecord(id, "u"+string(rune('a'+i)), base.Add(time.Duration(i)*time.Minute), randText(270<<10))
		if _, err := cs.put(ctx, rec, 0, rec.Last, ""); err != nil {
			t.Fatal(err)
		}
	}
	snap, _ := cs.shards[3].Load(ctx)
	total := 0
	for k, v := range snap.Data {
		total += len(k) + len(v)
	}
	if total > maxShardBytes {
		t.Fatalf("shard holds %d bytes", total)
	}
	if _, ok := snap.Data[ids[0]]; ok {
		t.Fatal("the least recently used conversation is still there")
	}
	if _, ok := snap.Data[ids[5]]; !ok {
		t.Fatal("the newest conversation was evicted")
	}
}

func TestStoredConversationIsCappedAndCompacted(t *testing.T) {
	ctx := context.Background()
	cs := newTestConvStore(t, memShards(), convKey(), time.Now)
	id := newID()
	rec := testRecord(id, "alice", time.Now(), "")
	rec.History, rec.Items = nil, nil
	for i := range 12 {
		big := randText(60 << 10)
		rec.History = append(rec.History,
			Message{Role: RoleUser, Text: "question " + string(rune('A'+i))},
			Message{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "c" + string(rune('a'+i)), Name: ToolLogs, Input: json.RawMessage(`{}`)}}},
			Message{Role: RoleUser, ToolResults: []ToolResult{{CallID: "c" + string(rune('a'+i)), Content: big}}},
			Message{Role: RoleAssistant, Text: "answer " + randText(20<<10)},
		)
		rec.Items = append(rec.Items, Item{Kind: ItemUser, Text: "question"}, Item{Kind: ItemText, Text: randText(20 << 10)})
	}
	if _, err := cs.put(ctx, rec, 0, rec.Last, ""); err != nil {
		t.Fatal(err)
	}
	snap, _ := cs.shards[shardOf(id)].Load(ctx)
	e, _ := parseEntry(snap.Data[id])
	if len(e.body) > maxStoredConv+64 {
		t.Fatalf("stored %d bytes", len(e.body))
	}
	got, _, ok, _ := cs.get(ctx, id, "alice", "")
	if !ok {
		t.Fatal("not stored")
	}
	if h := got.History; len(h) == 0 || h[0].Role != RoleUser || h[0].Text == "" {
		t.Fatal("the compacted history does not start at a question")
	}
	if last := got.History[len(got.History)-1]; !strings.HasPrefix(last.Text, "answer ") {
		t.Fatal("the latest turn was not kept")
	}
	if len(got.History) >= len(rec.History) && !strings.Contains(got.Memo, "dropped") {
		t.Fatal("nothing was compacted")
	}
}

func TestRetentionSevenDaysAndTenPerUser(t *testing.T) {
	ctx := context.Background()
	clk := newClock()
	cs := newTestConvStore(t, memShards(), convKey(), clk.Now)
	now := clk.Now()
	old := newID()
	r := testRecord(old, "bob", now.Add(-8*24*time.Hour), "x")
	_, _ = cs.put(ctx, r, 0, r.Last, "")
	recent := newID()
	r = testRecord(recent, "bob", now.Add(-6*24*time.Hour), "x")
	_, _ = cs.put(ctx, r, 0, r.Last, "")
	var alice []string
	for i := range 12 {
		id := newID()
		alice = append(alice, id)
		r := testRecord(id, "alice", now.Add(time.Duration(i)*time.Minute), "x")
		if _, err := cs.put(ctx, r, 0, r.Last, ""); err != nil {
			t.Fatal(err)
		}
	}
	n, err := cs.Sweep(ctx, nil)
	if err != nil || n != 3 {
		t.Fatalf("swept %d %v", n, err)
	}
	has := func(id, owner string) bool { _, _, ok, _ := cs.get(ctx, id, owner, ""); return ok }
	if has(old, "bob") || !has(recent, "bob") {
		t.Fatal("7-day retention")
	}
	if has(alice[0], "alice") || has(alice[1], "alice") || !has(alice[2], "alice") || !has(alice[11], "alice") {
		t.Fatal("10 per user")
	}
	// A new conversation trims the account at once.
	id := newID()
	r = testRecord(id, "alice", now.Add(time.Hour), "x")
	_, _ = cs.put(ctx, r, 0, r.Last, "")
	if err := cs.trimOwner(ctx, "alice", id); err != nil {
		t.Fatal(err)
	}
	if has(alice[2], "alice") || !has(id, "alice") {
		t.Fatal("trim on a new conversation")
	}
}

func TestPutNamesItsBase(t *testing.T) {
	ctx := context.Background()
	cs := newTestConvStore(t, memShards(), convKey(), time.Now)
	id := newID()
	r := testRecord(id, "alice", time.Now(), "x")
	seq, err := cs.put(ctx, r, 0, r.Last, "")
	if err != nil || seq != 1 {
		t.Fatal(seq, err)
	}
	if _, err := cs.put(ctx, r, 0, r.Last, ""); !errors.Is(err, errConvConflict) {
		t.Fatalf("a second new write: %v", err)
	}
	if seq, err = cs.put(ctx, r, 1, r.Last, ""); err != nil || seq != 2 {
		t.Fatal(seq, err)
	}
	if _, err := cs.put(ctx, r, 1, r.Last, ""); !errors.Is(err, errConvConflict) {
		t.Fatalf("a write on an old base: %v", err)
	}
	if _, err := cs.remove(ctx, id, func(convEntry) bool { return true }); err != nil {
		t.Fatal(err)
	}
	if _, err := cs.put(ctx, r, 2, r.Last, ""); !errors.Is(err, errConvConflict) {
		t.Fatalf("a write of a deleted one: %v", err)
	}
}

func TestFileShards(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir() + "/conversations"
	b, err := store.ConvFileBackends(dir)
	if err != nil {
		t.Fatal(err)
	}
	key := convKey()
	cs := newTestConvStore(t, b, key, time.Now)
	id := newID()
	r := testRecord(id, "alice", time.Now(), "kept in a file")
	if _, err := cs.put(ctx, r, 0, r.Last, ""); err != nil {
		t.Fatal(err)
	}
	b2, _ := store.ConvFileBackends(dir)
	got, _, ok, err := newTestConvStore(t, b2, key, time.Now).get(ctx, id, "alice", "")
	if err != nil || !ok || got.History[0].Text != "q kept in a file" {
		t.Fatal(ok, err)
	}
}

// ---- two replicas ----

func TestAskOnOneReplicaContinueOnAnother(t *testing.T) {
	a, b, _ := replicas(t)
	a.script(stepText("first answer"))
	evs := a.ask(idAlice, "", "why is web failing?")
	conv := convOf(evs)
	rev := last(evs).Rev
	if rev == "" {
		t.Fatal("no revision")
	}
	a.flush()

	list := b.svc.Conversations(idAlice)
	if len(list) != 1 || list[0].ID != conv || list[0].Title != "why is web failing?" {
		t.Fatalf("list on b: %+v", list)
	}
	if snap, ok := b.svc.Conversation(idAlice, conv); !ok || snap.Rev != rev || len(snap.Items) != 2 {
		t.Fatalf("snapshot on b: %v %+v", ok, snap)
	}
	b.script(stepText("second answer"))
	evs = b.turn(idAlice, ClientTurn{Conv: conv, Rev: rev, Model: modelRef, Kind: TurnAsk, Text: "and now?"})
	if last(evs).End != EndAnswer {
		t.Fatalf("continue on b: %+v", last(evs))
	}
	req := b.prov.req(0)
	if len(req.Messages) != 3 || !strings.Contains(req.Messages[0].Text, "why is web failing?") || req.Messages[1].Text != "first answer" {
		t.Fatalf("b did not get the history: %+v", req.Messages)
	}
	b.flush()

	// A restart: a new replica over the same store.
	c := newEnv(t)
	c.svc.SetConversations(b.svc.cs)
	snap, ok := c.svc.Conversation(idAlice, conv)
	if !ok || len(snap.Items) != 4 || snap.Rev != last(evs).Rev {
		t.Fatalf("after restart: %v %+v", ok, snap)
	}
}

// The conversation is stored when "done" is sent: the next message may reach
// another replica at once (state-3), and a crash loses nothing shown (r2life-7).
func TestStoredWhenDoneIsSent(t *testing.T) {
	a, b, _ := replicas(t)
	a.script(stepText("first"))
	evs := a.ask(idAlice, "", "q")
	conv, rev := convOf(evs), last(evs).Rev
	// No flush, no wait.
	b.script(stepText("second"))
	evs = b.turn(idAlice, ClientTurn{Conv: conv, Rev: rev, Model: modelRef, Kind: TurnAsk, Text: "and now?"})
	if d := last(evs); d.End != EndAnswer {
		t.Fatalf("follow-up on the other replica: %+v", d)
	}
}

func TestCloseSavesWhatIsPending(t *testing.T) {
	a, b, _ := replicas(t)
	a.script(stepText("answer"))
	conv := convOf(a.ask(idAlice, "", "q"))
	a.svc.Close() // no flush: Close saves
	if _, ok := b.svc.Conversation(idAlice, conv); !ok {
		t.Fatal("the conversation was lost at shutdown")
	}
}

func TestStaleTabGetsConflict(t *testing.T) {
	a, b, _ := replicas(t)
	a.script(stepText("one"))
	evs := a.ask(idAlice, "", "q")
	conv, rev1 := convOf(evs), last(evs).Rev
	a.flush()
	// Tab 2 continues on b.
	b.script(stepText("two"))
	evs = b.turn(idAlice, ClientTurn{Conv: conv, Rev: rev1, Model: modelRef, Kind: TurnAsk, Text: "q2"})
	if last(evs).End != EndAnswer {
		t.Fatal(last(evs))
	}
	b.flush()
	// Tab 1 still shows revision 1 and asks on a.
	a.script(stepText("never"))
	evs = a.turn(idAlice, ClientTurn{Conv: conv, Rev: rev1, Model: modelRef, Kind: TurnAsk, Text: "q3"})
	if d := last(evs); d.Code != "conflict" || d.Note != noteConflict {
		t.Fatalf("stale tab: %+v", d)
	}
	if a.prov.calls() != 0 {
		t.Fatal("the model was called")
	}
}

func TestConcurrentTurnsOnTwoReplicasLoserIsRefused(t *testing.T) {
	a, b, fs := flakyReplicas(t)
	a.script(stepText("one"))
	evs := a.ask(idAlice, "", "q")
	conv, rev1 := convOf(evs), last(evs).Rev
	a.flush()
	if _, ok := b.svc.Conversation(idAlice, conv); !ok {
		t.Fatal("b cannot read it")
	}
	// Both tabs ask at the same time, one on each replica.
	a.script(stepText("from a"))
	b.script(stepText("from b"))
	// Neither save of the end of a turn works, so both run on revision 1.
	evA := a.unsaved(fs, conv, func() []Event {
		return a.turn(idAlice, ClientTurn{Conv: conv, Rev: rev1, Model: modelRef, Kind: TurnAsk, Text: "qa"})
	})
	evB := b.unsaved(fs, conv, func() []Event {
		return b.turn(idAlice, ClientTurn{Conv: conv, Rev: rev1, Model: modelRef, Kind: TurnAsk, Text: "qb"})
	})
	a.flush()
	b.flush() // conflict: b's copy is dropped
	if _, ok := b.svc.convs[conv]; ok {
		t.Fatal("the losing copy is still cached")
	}
	b.script(stepText("never"))
	evs = b.turn(idAlice, ClientTurn{Conv: conv, Rev: last(evB).Rev, Model: modelRef, Kind: TurnAsk, Text: "again"})
	if d := last(evs); d.Code != "conflict" {
		t.Fatalf("loser: %+v", d)
	}
	// The winner's tab goes on.
	a.script(stepText("fine"))
	evs = a.turn(idAlice, ClientTurn{Conv: conv, Rev: last(evA).Rev, Model: modelRef, Kind: TurnAsk, Text: "next"})
	if last(evs).End != EndAnswer {
		t.Fatalf("winner: %+v", last(evs))
	}
}

func TestProposalIsUsedOnceAcrossReplicas(t *testing.T) {
	a, b, _ := replicas(t)
	for _, e := range []*env{a, b} {
		e.put("apps/v1/deployments", "default", "web", deployment(3))
	}
	card, conv := a.proposal(actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))
	if shardOf(card.ID) != shardOf(conv) {
		t.Fatal("card not in its conversation's shard")
	}
	a.flush()
	// The write lands on b.
	finish, err := b.svc.BeginProposal(idAlice, card.ID, exOf(card))
	if err != nil {
		t.Fatalf("begin on b: %v", err)
	}
	// Replayed on a, or again on b: refused.
	if _, err := a.svc.BeginProposal(idAlice, card.ID, exOf(card)); err == nil {
		t.Fatal("the proposal was used twice (a)")
	}
	if _, err := b.svc.BeginProposal(idAlice, card.ID, exOf(card)); err == nil {
		t.Fatal("the proposal was used twice (b)")
	}
	finish(OutcomeDone, "")
	// The browser reports on a: the outcome b recorded is what counts.
	evs := a.result(conv, card, OutcomeDone, "")
	if last(evs).End != EndAnswer {
		t.Fatalf("result on a: %+v", last(evs))
	}
	if got := lastMsg(a.prov.req(1)).ToolResults[0].Content; !strings.Contains(got, "carried out successfully") {
		t.Fatalf("model told %q", got)
	}
}

func TestOwnerOnlyAndAdminSeesCountsOnly(t *testing.T) {
	a, _, _ := replicas(t)
	a.script(stepText("secret answer"))
	conv := convOf(a.ask(idAlice, "", "private question"))
	a.flush()
	admin := kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}
	for _, id := range []kube.Identity{admin, idBob, {Username: "alice", Groups: []string{"k9w:super-admin"}}} {
		if _, ok := a.svc.Conversation(id, conv); ok {
			t.Fatalf("%+v read alice's conversation", id)
		}
		if len(a.svc.Conversations(id)) != 0 {
			t.Fatalf("%+v listed it", id)
		}
		if a.svc.Delete(id, conv) {
			t.Fatalf("%+v deleted it", id)
		}
	}
	rows, err := a.svc.ConversationUsage(context.Background())
	if err != nil || len(rows) != 1 || rows[0].User != "alice" || rows[0].Count != 1 || rows[0].Bytes == 0 {
		t.Fatalf("%+v %v", rows, err)
	}
	raw, _ := json.Marshal(rows)
	if strings.Contains(string(raw), "private") || strings.Contains(string(raw), conv) {
		t.Fatalf("usage shows content: %s", raw)
	}
	// The owner can delete it, everywhere.
	if !a.svc.Delete(idAlice, conv) {
		t.Fatal("owner delete")
	}
	if rows, _ := a.svc.ConversationUsage(context.Background()); len(rows) != 0 {
		t.Fatalf("still stored: %+v", rows)
	}
}

func TestDeleteUserRemovesStoredConversations(t *testing.T) {
	a, b, _ := replicas(t)
	a.script(stepText("x"), stepText("y"))
	c1 := convOf(a.ask(idAlice, "", "one"))
	a.flush()
	c2 := convOf(a.ask(idAlice, "", "two")) // not saved yet
	b.script(stepText("z"))
	cb := convOf(b.ask(idBob, "", "bob's"))
	b.flush()
	if err := b.svc.DeleteUser(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	if err := a.svc.DeleteUser(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	a.flush() // the unsaved one must not come back
	for _, conv := range []string{c1, c2} {
		if _, ok := a.svc.Conversation(idAlice, conv); ok {
			t.Fatal("alice's conversation survived on a")
		}
		if _, ok := b.svc.Conversation(idAlice, conv); ok {
			t.Fatal("alice's conversation survived on b")
		}
	}
	if _, ok := a.svc.Conversation(idBob, cb); !ok {
		t.Fatal("bob's conversation was deleted")
	}
}

// DeleteUser on one replica must also end the copies another replica holds
// that the store does not have: an unsaved one, and one too large to store.
func TestDeleteUserEndsCopiesOfOtherReplicas(t *testing.T) {
	a, b, _ := replicas(t)
	a.script(stepText("x"), stepText("y"))
	big := convOf(a.ask(idAlice, "", "too big to store"))
	a.flush()
	a.svc.mu.Lock()
	a.svc.convs[big].local = true // what save leaves a conversation that does not fit
	a.svc.mu.Unlock()
	unsaved := convOf(a.ask(idAlice, "", "not saved yet"))
	a.clk.Advance(time.Second)
	if err := b.svc.DeleteUser(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	a.clk.Advance(time.Second)
	for _, conv := range []string{unsaved, big} {
		if _, ok := a.svc.Conversation(idAlice, conv); ok {
			t.Fatalf("%s survived on a", conv)
		}
	}
	if list := a.svc.Conversations(idAlice); len(list) != 0 {
		t.Fatalf("listed after the delete: %+v", list)
	}
	// A conversation started after the delete is not touched.
	a.script(stepText("fresh"))
	fresh := convOf(a.ask(idAlice, "", "new start"))
	if _, ok := a.svc.Conversation(idAlice, fresh); !ok {
		t.Fatal("a conversation started after the delete was dropped")
	}
}

// More than 500 account endings in a week keep their deletion markers, and a
// full set still fits next to a full shard of conversations in one Secret.
func TestTombCapHoldsAWeekOfAccountEndings(t *testing.T) {
	now := time.Now()
	tb := tombs{}
	for i := range 1800 {
		tb[ownerHash("user-"+strings.Repeat("x", i%7)+string(rune('a'+i%26))+time.Duration(i).String())] = now.UnixMilli() + int64(i)
	}
	n := len(tb)
	if n <= 500 {
		t.Fatalf("test setup: %d markers", n)
	}
	raw, ok := tb.encode(now.Add(time.Hour))
	if !ok || len(readTombs(raw)) != n {
		t.Fatalf("markers dropped early: %d of %d", len(readTombs(raw)), n)
	}
	// Past the cap the newest stay, and the set stays small.
	for i := range 3000 {
		tb[ownerHash("more-"+time.Duration(i).String())] = now.UnixMilli() + 10_000 + int64(i)
	}
	raw, _ = tb.encode(now.Add(time.Hour))
	if got := readTombs(raw); len(got) != maxTombs || len(raw)+maxShardBytes >= 1<<20 {
		t.Fatalf("capped set: %d markers, %d bytes", len(got), len(raw))
	}
	// The same through the store: the first of 600 endings is still there.
	ctx := context.Background()
	cs := newTestConvStore(t, memShards(), convKey(), func() time.Time { return now })
	for i := range 600 {
		if _, err := cs.DeleteOwner(ctx, "owner-"+time.Duration(i).String()); err != nil {
			t.Fatal(err)
		}
	}
	id := idInShard(3)
	if dead, err := cs.deletedAfter(ctx, id, "owner-"+time.Duration(0).String(), now.Add(-time.Minute)); err != nil || !dead {
		t.Fatalf("the oldest marker was dropped early: %v %v", dead, err)
	}
}

func TestLogoutKeepsStoredConversations(t *testing.T) {
	a, b, _ := replicas(t)
	a.script(stepText("x"))
	conv := convOf(a.ask(idAlice, "", "one"))
	a.svc.DropUser("alice") // logout: unsaved changes stay until saved
	a.flush()
	if _, ok := b.svc.Conversation(idAlice, conv); !ok {
		t.Fatal("a logout lost the conversation")
	}
}

func TestDeleteStoredOwnerWithoutKey(t *testing.T) {
	ctx := context.Background()
	shards := memShards()
	cs := newTestConvStore(t, shards, convKey(), time.Now)
	for _, u := range []string{"alice", "alice", "bob"} {
		r := testRecord(newID(), u, time.Now(), "x")
		_, _ = cs.put(ctx, r, 0, r.Last, "")
	}
	n, err := DeleteStoredOwner(ctx, shards, "alice")
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	rows, _ := cs.Usage(ctx)
	if len(rows) != 1 || rows[0].User != "bob" {
		t.Fatalf("%+v", rows)
	}
}

// Two saved conversations of the same second list newest first, on the replica
// that holds them and on one that only reads the store (the IDs are random, so
// run it a few times).
func TestConversationsOfTheSameSecondListNewestFirst(t *testing.T) {
	for i := range 12 {
		a, b, _ := replicas(t)
		a.script(stepText("x"), stepText("y"))
		older := convOf(a.ask(idAlice, "", "older"))
		a.flush()
		a.clk.Advance(300 * time.Millisecond)
		newer := convOf(a.ask(idAlice, "", "newer"))
		a.flush()
		for name, e := range map[string]*env{"holder": a, "store only": b} {
			list := e.svc.Conversations(idAlice)
			if len(list) != 2 || list[0].ID != newer || list[1].ID != older {
				t.Fatalf("run %d, %s: want %s then %s, got %+v", i, name, newer, older, list)
			}
		}
	}
}

// A conversation asked at noon opens and goes on hours later: what leaves the
// memory of a replica after convIdleExpiry is still stored for convRetention.
func TestIdleConversationOpensAndContinues(t *testing.T) {
	setup := func(t *testing.T) (a, b *env, conv string) {
		a, b, _ = replicas(t)
		a.script(stepText("noon"))
		conv = convOf(a.ask(idAlice, "", "q"))
		a.flush()
		a.clk.Advance(4 * time.Hour)
		return a, b, conv
	}
	opens := func(t *testing.T, e *env, conv string) {
		t.Helper()
		if snap, ok := e.svc.Conversation(idAlice, conv); !ok || len(snap.Items) != 2 {
			t.Fatalf("an idle conversation did not open: %v %+v", ok, snap)
		}
	}
	t.Run("open", func(t *testing.T) {
		a, b, conv := setup(t)
		opens(t, a, conv) // still in memory
		opens(t, b, conv) // only stored
		// The copy read then is idle again later, and opens all the same.
		a.clk.Advance(2 * convIdleExpiry)
		opens(t, b, conv)
		if l := b.svc.Conversations(idAlice); len(l) != 1 {
			t.Fatalf("listed %+v", l)
		}
		opens(t, b, conv)
	})
	t.Run("continue", func(t *testing.T) {
		_, b, conv := setup(t)
		b.script(stepText("later"))
		evs := b.ask(idAlice, conv, "more")
		if last(evs).End != EndAnswer {
			t.Fatalf("the turn was refused: %+v", evs)
		}
		if snap, _ := b.svc.Conversation(idAlice, conv); len(snap.Items) != 4 {
			t.Fatalf("items %+v", snap.Items)
		}
	})
}
