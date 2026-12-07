package ai

import (
	"bytes"
	"compress/gzip"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// c4AIAShards are conversation shards that fail on demand; fs[i] is shard i.
func c4AIAShards() ([]store.Backend, []*c4AIAFlaky) {
	out := make([]store.Backend, store.ConvShards)
	fs := make([]*c4AIAFlaky, store.ConvShards)
	for i := range out {
		fs[i] = c4AIANewFlaky()
		out[i] = fs[i]
	}
	return out, fs
}

func c4AIAConvStore(t *testing.T, shards []store.Backend) *ConvStore {
	t.Helper()
	return newTestConvStore(t, shards, convKey(), func() time.Time { return c4AIANow })
}

// c4AIARawPut writes raw into shard backend b under id, as another version of
// k9w (or damage) would have left it.
func c4AIARawPut(t *testing.T, b store.Backend, id string, raw []byte) {
	t.Helper()
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{}
	for k, v := range snap.Data {
		data[k] = v
	}
	data[id] = raw
	if err := b.Save(context.Background(), snap, data); err != nil {
		t.Fatal(err)
	}
}

func TestC4AIA_NewConvStoreChecksItsInput(t *testing.T) {
	key := convKey()
	if _, err := NewConvStore(memShards()[:3], key, ConvFile, nil, nil); err == nil || !strings.Contains(err.Error(), "number of conversation shards") {
		t.Errorf("shards: %v", err)
	}
	if _, err := NewConvStore(memShards(), key[:5], ConvFile, nil, nil); err == nil || !strings.Contains(err.Error(), "32 bytes") {
		t.Errorf("key: %v", err)
	}
	holes := memShards()
	holes[4] = nil
	if _, err := NewConvStore(holes, key, ConvFile, nil, nil); err == nil || !strings.Contains(err.Error(), "missing conversation shard") {
		t.Errorf("hole: %v", err)
	}
	cs, err := NewConvStore(memShards(), key, ConvFile, nil, nil)
	if err != nil || cs.Kind() != ConvFile || cs.now == nil || cs.log == nil {
		t.Fatalf("defaults: %+v %v", cs, err)
	}
	if _, err := DeleteStoredOwnerBefore(context.Background(), memShards()[:2], "alice", c4AIANow); err == nil {
		t.Error("deleting from the wrong number of shards")
	}
}

func TestC4AIA_EntryHeaderAndOrder(t *testing.T) {
	if (convMeta{Last: 5}).lastMs() != 5000 || (convMeta{Last: 5, LastMs: 5123}).lastMs() != 5123 {
		t.Error("lastMs")
	}
	a, b := convMeta{LastMs: 10, Born: 1}, convMeta{LastMs: 20, Born: 1}
	if !older(a, "z", b, "a") || older(b, "a", a, "z") {
		t.Error("older by last use")
	}
	a, b = convMeta{LastMs: 10, Born: 1}, convMeta{LastMs: 10, Born: 2}
	if !older(a, "z", b, "a") || older(b, "a", a, "z") {
		t.Error("older by start")
	}
	a, b = convMeta{LastMs: 10, Born: 1}, convMeta{LastMs: 10, Born: 1}
	if !older(a, "a", b, "b") || older(b, "b", a, "a") {
		t.Error("older by id")
	}

	good, err := convEntry{meta: convMeta{Owner: "alice", Rev: "1"}, body: []byte("body")}.encode()
	if err != nil {
		t.Fatal(err)
	}
	if e, ok := parseEntry(good); !ok || e.meta.Owner != "alice" || string(e.body) != "body" || e.meta.Body != 4 {
		t.Errorf("round trip: %+v %v", e, ok)
	}
	for name, raw := range map[string][]byte{
		"empty":             nil,
		"short header":      {0, 0, 1},
		"length too big":    {0, 0, 0, 200, '{', '}'},
		"not json":          append([]byte{0, 0, 0, 3}, "abc"...),
		"no owner":          append([]byte{0, 0, 0, 2}, "{}"...),
		"owner is not text": append([]byte{0, 0, 0, 9}, `{"o":123}`...),
	} {
		if _, ok := parseEntry(raw); ok {
			t.Errorf("%s was parsed", name)
		}
	}
	if validConvID(strings.Repeat("g", 32)) || validConvID(strings.Repeat("A", 32)) || validConvID("abc") || !validConvID(newID()) {
		t.Error("validConvID")
	}
}

func TestC4AIA_StoredBodiesAreBounded(t *testing.T) {
	if _, err := gunzip([]byte("not gzip at all")); err == nil {
		t.Error("gunzip of garbage")
	}
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(bytes.Repeat([]byte("a"), 4096))
	_ = zw.Close()
	if _, err := gunzip(buf.Bytes()[:buf.Len()-10]); err == nil {
		t.Error("gunzip of a truncated body")
	}
	big, err := gz(bytes.Repeat([]byte{0}, maxStoredRaw+1))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gunzip(big); err == nil || !strings.Contains(err.Error(), "too large") {
		t.Errorf("a body that expands past the limit: %v", err)
	}
	if out, err := gunzip(buf.Bytes()); err != nil || len(out) != 4096 {
		t.Errorf("a good body: %d %v", len(out), err)
	}
}

func TestC4AIA_CompressDropsTheOldestItemsLast(t *testing.T) {
	items := func(n int) []Item {
		out := make([]Item, n)
		for i := range out {
			out[i] = Item{Kind: ItemText, Text: randText(100 << 10)}
		}
		return out
	}
	id := newID()
	t.Run("half of the items go at each step", func(t *testing.T) {
		rec := testRecord(id, "alice", c4AIANow, "x")
		rec.History = rec.History[:2] // one question: nothing older to summarise
		rec.Items = items(8)
		last := rec.Items[7].Text
		z, err := compress(rec)
		if err != nil {
			t.Fatal(err)
		}
		if len(z) > maxStoredConv || len(rec.Items) >= 8 || rec.Items[0].Kind != ItemSys || rec.Items[0].Text != noteDropped || rec.Items[len(rec.Items)-1].Text != last {
			t.Errorf("%d bytes, %d items, first %+v", len(z), len(rec.Items), rec.Items[0].Kind)
		}
		raw, err := gunzip(z)
		if err != nil {
			t.Fatal(err)
		}
		var back convRecord
		if err := json.Unmarshal(raw, &back); err != nil || len(back.Items) != len(rec.Items) {
			t.Errorf("stored items %d: %v", len(back.Items), err)
		}
	})
	t.Run("a pending question moves with its item", func(t *testing.T) {
		rec := testRecord(id, "alice", c4AIANow, "x")
		rec.Items = items(8)
		rec.Pend = &pendRec{Kind: "question", ItemIdx: 7}
		want := rec.Items[7].Text
		if _, err := compress(rec); err != nil {
			t.Fatal(err)
		}
		if rec.Items[rec.Pend.ItemIdx].Text != want {
			t.Errorf("the pending item is %d of %d and is no longer the question", rec.Pend.ItemIdx, len(rec.Items))
		}
	})
	t.Run("a pending item that would be dropped stops the compaction", func(t *testing.T) {
		rec := testRecord(id, "alice", c4AIANow, "x")
		rec.Items = items(8)
		rec.Pend = &pendRec{Kind: "question", ItemIdx: 0}
		if _, err := compress(rec); !errors.Is(err, errConvTooBig) {
			t.Errorf("err %v", err)
		}
	})
	t.Run("two big items are too big", func(t *testing.T) {
		rec := testRecord(id, "alice", c4AIANow, "x")
		rec.Items = []Item{{Kind: ItemText, Text: randText(300 << 10)}, {Kind: ItemText, Text: randText(300 << 10)}}
		if _, err := compress(rec); !errors.Is(err, errConvTooBig) {
			t.Errorf("err %v", err)
		}
	})
	t.Run("a history that cannot be encoded", func(t *testing.T) {
		rec := testRecord(id, "alice", c4AIANow, "x")
		rec.History[1].Raw = json.RawMessage("{not json")
		if _, err := compress(rec); err == nil {
			t.Error("compressed a record with invalid JSON in it")
		}
		cs := c4AIAConvStore(t, memShards())
		if _, err := cs.seal(rec, c4AIANow, ""); err == nil {
			t.Error("sealed a record that cannot be compressed")
		}
	})
	if got := recordSize(&convRecord{Memo: "ab", History: []Message{{Text: "abc"}}, Items: []Item{{Proposal: &Card{Before: "12", After: "345"}}, {}}}); got != 2+3+5 {
		t.Errorf("recordSize %d", got)
	}
}

func TestC4AIA_SealingWithABadKeyFails(t *testing.T) {
	cs := &ConvStore{key: []byte("short")}
	rec := testRecord(newID(), "alice", c4AIANow, "x")
	if _, err := cs.seal(rec, c4AIANow, ""); err == nil {
		t.Error("sealed with a key of the wrong size")
	}
}

func TestC4AIA_OpenRefusesWhatDoesNotHoldTogether(t *testing.T) {
	cs := c4AIAConvStore(t, memShards())
	id := newID()
	wrongAAD, err := store.Seal(cs.key, convAAD("body", id, "mallory", ""), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cs.open(id, convEntry{meta: convMeta{Owner: "alice"}, body: wrongAAD}); ok {
		t.Error("a body sealed for another owner opened")
	}
	notGzip, err := store.Seal(cs.key, convAAD("body", id, "alice", ""), []byte("this is not gzip"))
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cs.open(id, convEntry{meta: convMeta{Owner: "alice"}, body: notGzip}); ok {
		t.Error("a body that is not gzip opened")
	}
	// A body that opens but holds another conversation than its header says.
	rec := testRecord(newID(), "alice", c4AIANow, "x")
	rawRec, _ := json.Marshal(rec)
	z, err := gz(rawRec)
	if err != nil {
		t.Fatal(err)
	}
	body, err := store.Seal(cs.key, convAAD("body", id, "alice", ""), z)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := cs.open(id, convEntry{meta: convMeta{Owner: "alice", Rev: rec.Rev, Key: keyHash(rec.Key)}, body: body}); ok {
		t.Error("a record moved to another conversation id opened")
	}
}

func TestC4AIA_StoreOperationsReportShardFailures(t *testing.T) {
	ctx := context.Background()
	shards, fs := c4AIAShards()
	cs := c4AIAConvStore(t, shards)
	id := newID()
	rec := testRecord(id, "alice", c4AIANow, "x")
	if _, err := cs.put(ctx, rec, 0, rec.Last, cardIDFor(id)); err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		f.failLoads.Store(true)
	}
	card := cardIDFor(id)
	for name, err := range map[string]error{
		"get":             func() error { _, _, _, err := cs.get(ctx, id, "alice", ""); return err }(),
		"remove":          func() error { _, err := cs.remove(ctx, id, func(convEntry) bool { return true }); return err }(),
		"list":            func() error { _, err := cs.list(ctx, "alice", "", rec.Key); return err }(),
		"findProposal":    func() error { _, _, err := cs.findProposal(ctx, card, "alice"); return err }(),
		"usage":           func() error { _, err := cs.Usage(ctx); return err }(),
		"sweep":           func() error { _, err := cs.Sweep(ctx, nil); return err }(),
		"trimOwner":       cs.trimOwner(ctx, "alice", id),
		"deletedAfter":    func() error { _, err := cs.deletedAfter(ctx, id, "alice", c4AIANow); return err }(),
		"put":             func() error { _, err := cs.put(ctx, rec, 1, rec.Last, ""); return err }(),
		"load":            func() error { _, err := cs.load(ctx, 0); return err }(),
		"deleteOwner":     func() error { _, err := cs.DeleteOwner(ctx, "alice"); return err }(),
		"deleteOwnerSwep": func() error { _, err := cs.DeleteOwnerBefore(ctx, "alice", c4AIANow); return err }(),
	} {
		if !errors.Is(err, errStoreDown) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestC4AIA_DeleteOwnerGoesOnAfterAFailingShard(t *testing.T) {
	ctx := context.Background()
	shards, fs := c4AIAShards()
	cs := c4AIAConvStore(t, shards)
	var ids []string
	for _, shard := range []int{1, 2, 3} {
		id := idInShard(shard)
		ids = append(ids, id)
		rec := testRecord(id, "alice", c4AIANow.Add(-time.Hour), "x")
		if _, err := cs.put(ctx, rec, 0, rec.Last, ""); err != nil {
			t.Fatal(err)
		}
	}
	fs[2].failLoads.Store(true)
	n, err := cs.DeleteOwner(ctx, "alice")
	if !errors.Is(err, errStoreDown) || n != 2 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	fs[2].failLoads.Store(false)
	if _, _, ok, _ := cs.get(ctx, ids[1], "alice", ""); !ok {
		t.Error("the conversation of the failing shard was deleted")
	}
	for _, i := range []int{0, 2} {
		if _, _, ok, _ := cs.get(ctx, ids[i], "alice", ""); ok {
			t.Errorf("conversation %d survived", i)
		}
	}
}

func TestC4AIA_DeleteOwnerBeforeKeepsWhatCameLater(t *testing.T) {
	ctx := context.Background()
	cs := c4AIAConvStore(t, memShards())
	old, fresh := newID(), newID()
	for id, last := range map[string]time.Time{old: c4AIANow.Add(-time.Hour), fresh: c4AIANow} {
		rec := testRecord(id, "alice", last, "x")
		if _, err := cs.put(ctx, rec, 0, last, ""); err != nil {
			t.Fatal(err)
		}
	}
	n, err := cs.DeleteOwnerBefore(ctx, "alice", c4AIANow.Add(-30*time.Minute))
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, _, ok, _ := cs.get(ctx, old, "alice", ""); ok {
		t.Error("the old conversation was kept")
	}
	if _, _, ok, _ := cs.get(ctx, fresh, "alice", ""); !ok {
		t.Error("the newer conversation was deleted")
	}
}

func TestC4AIA_ShardWritesRetryAndGiveUp(t *testing.T) {
	ctx := context.Background()
	t.Run("conflicts forever", func(t *testing.T) {
		shards, fs := c4AIAShards()
		cs := c4AIAConvStore(t, shards)
		conflict := error(store.ErrConflict)
		for _, f := range fs {
			f.saveErr.Store(&conflict)
		}
		rec := testRecord(newID(), "alice", c4AIANow, "x")
		if _, err := cs.put(ctx, rec, 0, rec.Last, ""); !errors.Is(err, store.ErrConflict) {
			t.Errorf("err %v", err)
		}
	})
	t.Run("the caller stops waiting", func(t *testing.T) {
		cctx, cancel := context.WithCancel(ctx)
		id := newID()
		shards := memShards()
		shards[shardOf(id)] = &c4AIAHook{Backend: store.NewMemoryBackend(), save: func(context.Context, store.Snapshot, map[string][]byte) error {
			cancel()
			return store.ErrConflict
		}}
		cs := c4AIAConvStore(t, shards)
		rec := testRecord(id, "alice", c4AIANow, "x")
		if _, err := cs.put(cctx, rec, 0, rec.Last, ""); !errors.Is(err, context.Canceled) {
			t.Errorf("err %v", err)
		}
	})
	t.Run("entries of a newer version and damaged markers are kept or reset", func(t *testing.T) {
		shards := memShards()
		cs := c4AIAConvStore(t, shards)
		id := newID()
		b := shards[shardOf(id)]
		c4AIARawPut(t, b, "future-entry", []byte("from a newer k9w"))
		c4AIARawPut(t, b, tombKey, []byte("{damaged"))
		rec := testRecord(id, "alice", c4AIANow, "x")
		if _, err := cs.put(ctx, rec, 0, rec.Last, ""); err != nil {
			t.Fatal(err)
		}
		snap, _ := b.Load(ctx)
		if string(snap.Data["future-entry"]) != "from a newer k9w" || snap.Data[id] == nil {
			t.Errorf("shard keys: %v", sortedNames(snap.Data))
		}
		if dead, err := cs.deletedAfter(ctx, id, "alice", c4AIANow); dead || err != nil {
			t.Errorf("a damaged marker list means no markers: %v %v", dead, err)
		}
	})
}

func TestC4AIA_InvalidIDsAreNotFound(t *testing.T) {
	cs := c4AIAConvStore(t, memShards())
	if _, _, ok, err := cs.get(context.Background(), "../etc/passwd", "alice", ""); ok || err != nil {
		t.Errorf("get: %v %v", ok, err)
	}
	if ok, err := cs.remove(context.Background(), "nope", func(convEntry) bool { return true }); ok || err != nil {
		t.Errorf("remove: %v %v", ok, err)
	}
}

func TestC4AIA_ListAndFindProposal(t *testing.T) {
	ctx := context.Background()
	shards := memShards()
	cs := c4AIAConvStore(t, shards)
	id := newID()
	rec := testRecord(id, "alice", c4AIANow, "x")
	card := cardIDFor(id)
	if _, err := cs.put(ctx, rec, 0, rec.Last, card); err != nil {
		t.Fatal(err)
	}
	if got, ok, err := cs.findProposal(ctx, card, "alice"); err != nil || !ok || got != id {
		t.Errorf("findProposal: %q %v %v", got, ok, err)
	}
	if _, ok, err := cs.findProposal(ctx, card, "bob"); err != nil || ok {
		t.Errorf("another owner: %v %v", ok, err)
	}
	if _, ok, err := cs.findProposal(ctx, cardIDFor(id), "alice"); err != nil || ok {
		t.Errorf("another card: %v %v", ok, err)
	}
	if l, err := cs.list(ctx, "alice", "", rec.Key); err != nil || len(l) != 1 || l[0].ID != id {
		t.Fatalf("list: %+v %v", l, err)
	}
	// An entry whose summary does not open is left out of the list.
	b := shards[shardOf(id)]
	snap, _ := b.Load(ctx)
	e, ok := parseEntry(snap.Data[id])
	if !ok {
		t.Fatal("stored entry does not parse")
	}
	e.meta.Sum = []byte("damaged")
	raw, _ := e.encode()
	c4AIARawPut(t, b, id, raw)
	if l, err := cs.list(ctx, "alice", "", rec.Key); err != nil || len(l) != 0 {
		t.Errorf("list with a damaged summary: %+v %v", l, err)
	}
}

func TestC4AIA_UsageOrder(t *testing.T) {
	ctx := context.Background()
	shards := memShards()
	cs := c4AIAConvStore(t, shards)
	put := func(owner, body string) {
		id := newID()
		raw, err := convEntry{meta: convMeta{Owner: owner, Last: 1}, body: []byte(body)}.encode()
		if err != nil {
			t.Fatal(err)
		}
		c4AIARawPut(t, shards[shardOf(id)], id, raw)
	}
	put("zed", "same")
	put("amy", "same")
	put("bob", "a much longer body")
	u, err := cs.Usage(ctx)
	if err != nil || len(u) != 3 {
		t.Fatalf("%+v %v", u, err)
	}
	if u[0].User != "bob" || u[1].User != "amy" || u[2].User != "zed" || u[1].Bytes != u[2].Bytes || u[0].Bytes <= u[1].Bytes {
		t.Errorf("order: %+v", u)
	}
}

func TestC4AIA_SweepKeepsWhatIsInUse(t *testing.T) {
	ctx := context.Background()
	shards := memShards()
	cs := c4AIAConvStore(t, shards)
	stale, busy := newID(), newID()
	for _, id := range []string{stale, busy} {
		last := c4AIANow.Add(-convRetention - time.Hour)
		rec := testRecord(id, "alice", last, "x")
		if _, err := cs.put(ctx, rec, 0, last, ""); err != nil {
			t.Fatal(err)
		}
	}
	n, err := cs.Sweep(ctx, func(id string) bool { return id == busy })
	if err != nil || n != 1 {
		t.Fatalf("n=%d err=%v", n, err)
	}
	if _, _, ok, _ := cs.get(ctx, busy, "alice", ""); !ok {
		t.Error("a conversation in use was swept")
	}
	if _, _, ok, _ := cs.get(ctx, stale, "alice", ""); ok {
		t.Error("an expired conversation was kept")
	}
}

func TestC4AIA_TrimOwnerReportsAFailedDelete(t *testing.T) {
	ctx := context.Background()
	shards, fs := c4AIAShards()
	cs := c4AIAConvStore(t, shards)
	var ids []string
	for i := range maxStoredPerUser + 2 {
		id := newID()
		ids = append(ids, id)
		last := c4AIANow.Add(time.Duration(i) * time.Minute)
		rec := testRecord(id, "alice", last, "x")
		if _, err := cs.put(ctx, rec, 0, last, ""); err != nil {
			t.Fatal(err)
		}
	}
	fail := error(errStoreDown)
	for _, f := range fs {
		f.saveErr.Store(&fail)
	}
	if err := cs.trimOwner(ctx, "alice", ids[len(ids)-1]); !errors.Is(err, errStoreDown) {
		t.Errorf("err %v", err)
	}
	for _, f := range fs {
		f.saveErr.Store(nil)
	}
	if err := cs.trimOwner(ctx, "alice", ids[len(ids)-1]); err != nil {
		t.Fatal(err)
	}
	var left []string
	for _, id := range ids {
		if _, _, ok, _ := cs.get(ctx, id, "alice", ""); ok {
			left = append(left, id)
		}
	}
	if len(left) != maxStoredPerUser || slices.Contains(left, ids[0]) || slices.Contains(left, ids[1]) {
		t.Errorf("%d left, the oldest two must be gone: %v", len(left), left)
	}
}
