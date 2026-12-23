package stats

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// flaky is a store whose reads and writes can be made to fail.
type flaky struct {
	store.Backend
	mu sync.Mutex
	// down fails every call; unclear fails the next writes after doing them.
	down    bool
	unclear int
	writes  int
}

var errDown = errors.New("store is down")

func (f *flaky) Load(ctx context.Context) (store.Snapshot, error) {
	f.mu.Lock()
	down := f.down
	f.mu.Unlock()
	if down {
		return store.Snapshot{}, errDown
	}
	return f.Backend.Load(ctx)
}

func (f *flaky) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errDown
	}
	err := f.Backend.Save(ctx, base, data)
	if err == nil {
		f.writes++
		if f.unclear > 0 {
			f.unclear--
			return errors.New("timeout while writing")
		}
	}
	return err
}

func (f *flaky) set(down bool, unclear int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down, f.unclear = down, unclear
}

func shared(b store.Backend, ck *clock) *Collector { return NewShared(b, ck.now, nil) }

func questions(t *testing.T, c *Collector) int64 {
	t.Helper()
	r, err := c.Snapshot(t.Context(), "24h", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	return r.Totals.Questions
}

func ask(c *Collector, user string) {
	c.Turn(TurnRec{User: user, Model: "p/m", Ask: true, In: 10, Out: 1, Dur: time.Second, Outcome: OutDone})
}

// stored is the document in b.
func stored(t *testing.T, b store.Backend) *document {
	t.Helper()
	snap, err := b.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	d, err := decode(snap.Data[dataKey])
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func count(d *document) (q int64) {
	for _, list := range [][]*Bucket{d.Hours, d.Days} {
		for _, b := range list {
			for _, p := range b.Pairs {
				q += p.Q
			}
		}
	}
	return q
}

func TestOneTotalForAllProcesses(t *testing.T) {
	b, ck := store.NewMemoryBackend(), &clock{t0}
	a, z := shared(b, ck), shared(b, ck)
	ask(a, "ann")
	ask(a, "ann")
	ask(z, "bob")
	// Each sees the central totals and its own counts that are not written yet.
	if x, y := questions(t, a), questions(t, z); x != 2 || y != 1 {
		t.Fatalf("before a flush: %d %d", x, y)
	}
	if err := a.Flush(); err != nil {
		t.Fatal(err)
	}
	ck.t = ck.t.Add(readFresh)
	if x, y := questions(t, a), questions(t, z); x != 2 || y != 3 {
		t.Fatalf("after one flush: %d %d", x, y)
	}
	if err := z.Flush(); err != nil {
		t.Fatal(err)
	}
	for range 3 {
		if err := errors.Join(a.Flush(), z.Flush()); err != nil {
			t.Fatal(err)
		}
	}
	ck.t = ck.t.Add(readFresh)
	if x, y := questions(t, a), questions(t, z); x != 3 || y != 3 {
		t.Fatalf("after both: %d %d", x, y)
	}
	r, _ := a.Snapshot(t.Context(), "24h", nil, 0)
	if !r.Persisted || r.Store != KindSecret || r.Stale || len(r.Top.Users) != 2 {
		t.Fatalf("%+v", r)
	}
	snap, _ := b.Load(t.Context())
	if raw := snap.Data[dataKey]; len(raw) < 2 || raw[0] != 0x1f || raw[1] != 0x8b {
		t.Fatalf("the Secret holds uncompressed data: %q", raw)
	}
	// A process that starts later shows the same totals.
	if n := questions(t, shared(b, ck)); n != 3 {
		t.Fatalf("a new process: %d", n)
	}
}

func TestRestartLosesNothingWritten(t *testing.T) {
	b, ck := store.NewMemoryBackend(), &clock{t0}
	a := shared(b, ck)
	a.Start(nil)
	ask(a, "ann")
	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if n := questions(t, shared(b, ck)); n != 1 {
		t.Fatalf("after a restart: %d", n)
	}
}

func TestUnreachableStoreKeepsCounts(t *testing.T) {
	f, ck := &flaky{Backend: store.NewMemoryBackend()}, &clock{t0}
	c := shared(f, ck)
	ask(c, "ann")
	f.set(true, 0)
	if c.Flush() == nil {
		t.Fatal("a write to a store that is down succeeded")
	}
	ask(c, "ann")
	if c.Flush() == nil {
		t.Fatal("still down")
	}
	r, err := c.Snapshot(t.Context(), "24h", nil, 0)
	if err != nil || r.Totals.Questions != 2 || !r.Stale {
		t.Fatalf("while down: %v %+v", err, r.Totals)
	}
	f.set(false, 0)
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	if n := count(stored(t, f)); n != 2 {
		t.Fatalf("stored %d", n)
	}
}

func TestUnclearWriteIsCountedOnce(t *testing.T) {
	f, ck := &flaky{Backend: store.NewMemoryBackend()}, &clock{t0}
	c := shared(f, ck)
	ask(c, "ann")
	f.set(false, 1)
	if c.Flush() == nil {
		t.Fatal("want the error")
	}
	// The store has it although the writer was told otherwise.
	if n := count(stored(t, f)); n != 1 {
		t.Fatalf("stored %d", n)
	}
	ck.t = ck.t.Add(readFresh)
	if n := questions(t, c); n != 1 {
		t.Fatalf("shown %d", n)
	}
	ask(c, "ann")
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	if n := count(stored(t, f)); n != 2 || questions(t, c) != 2 {
		t.Fatalf("stored %d, shown %d", n, questions(t, c))
	}
}

func TestConcurrentWriters(t *testing.T) {
	b := store.NewMemoryBackend()
	const writers, turns = 4, 25
	var wg sync.WaitGroup
	for i := range writers {
		wg.Go(func() {
			c := NewShared(b, nil, nil)
			for range turns {
				ask(c, fmt.Sprintf("u%d", i))
				_ = c.Flush() // a lost race is tried again
				_, _ = c.Snapshot(context.Background(), "24h", nil, 0)
			}
			for range 20 {
				// Twice: one for a batch that waits, one for what is new.
				err := c.Flush()
				if err == nil {
					err = c.Flush()
				}
				if err == nil {
					return
				}
			}
			t.Error("cannot write")
		})
	}
	wg.Wait()
	if n := count(stored(t, b)); n != writers*turns {
		t.Fatalf("stored %d of %d", n, writers*turns)
	}
}

func TestIdleSamplesAreNotWritten(t *testing.T) {
	f, ck := &flaky{Backend: store.NewMemoryBackend()}, &clock{t0}
	c := shared(f, ck)
	step := func(sessions int) int {
		c.Sample(sessions)
		if err := c.Flush(); err != nil {
			t.Fatal(err)
		}
		return f.writes
	}
	if n := step(0); n != 0 {
		t.Fatalf("an idle deployment writes: %d", n)
	}
	if n := step(3); n != 1 {
		t.Fatalf("first peak: %d", n)
	}
	if n := step(3); n != 1 {
		t.Fatalf("same peak written again: %d", n)
	}
	if n := step(4); n != 2 {
		t.Fatalf("higher peak: %d", n)
	}
	r, _ := c.Snapshot(t.Context(), "24h", nil, 0)
	if r.Totals.Sessions != 4 {
		t.Fatalf("peaks of processes must not add up: %d", r.Totals.Sessions)
	}
	ck.t = ck.t.Add(time.Hour)
	if n := step(1); n != 3 {
		t.Fatalf("a new hour: %d", n)
	}
}

func TestCentralNameBounds(t *testing.T) {
	b, ck := store.NewMemoryBackend(), &clock{t0}
	for p := range 3 {
		c := shared(b, ck)
		for i := range MaxUsers {
			ask(c, fmt.Sprintf("p%d-u%03d", p, i))
		}
		for i := range MaxTools {
			c.Tool("ann", fmt.Sprintf("p%d-t%02d", p, i))
		}
		if err := c.Flush(); err != nil {
			t.Fatal(err)
		}
	}
	d := stored(t, b)
	hours, days := d.maps()
	n := namesOf(hours, days)
	if len(n.users) > MaxUsers || len(n.tools) > MaxTools {
		t.Fatalf("users %d tools %d", len(n.users), len(n.tools))
	}
	if q := count(d); q != 3*MaxUsers {
		t.Fatalf("lost %d", q)
	}
}

// big is a document with a bucket per day and pairs distinct users each.
func big(days, pairs int) *document {
	d := &document{Version: fileVersion}
	r := rand.New(rand.NewPCG(1, 2))
	for i := range days {
		b := &Bucket{T: t0.Add(-time.Duration(days-i) * 24 * time.Hour).Truncate(24 * time.Hour).Unix()}
		for range pairs {
			p := b.pair(fmt.Sprintf("user-%016x%016x", r.Uint64(), r.Uint64()), fmt.Sprintf("provider/model-%016x", r.Uint64()))
			p.Q, p.T, p.In = 1, 1, r.Int64N(1<<30)
		}
		d.Days = append(d.Days, b)
	}
	return d
}

func TestSizeCap(t *testing.T) {
	d := big(90, MaxPairs)
	before := count(d)
	raw, err := encode(d, MaxStored)
	if err != nil {
		t.Fatal(err)
	}
	if len(raw) > MaxStored {
		t.Fatalf("%d bytes", len(raw))
	}
	back, err := decode(raw)
	if err != nil {
		t.Fatal(err)
	}
	// Merging keeps every count; the oldest days go first.
	if count(back) != before {
		t.Fatalf("lost %d of %d", before-count(back), before)
	}
	if n := len(back.Days); n >= 90 || n == 0 || back.Days[n-1].T != t0.Add(-24*time.Hour).Truncate(24*time.Hour).Unix() {
		t.Fatalf("days %d", n)
	}
	// A limit that merging cannot meet drops detail and still ends.
	d = big(5, 100)
	d.Hours = []*Bucket{{T: hourOf(t0), LoginOK: 1}}
	if raw, err = encode(d, 600); err != nil || len(raw) > 600 {
		t.Fatalf("%v %d", err, len(raw))
	}
	if _, err = encode(big(1, 3), 10); err == nil {
		t.Fatal("an impossible limit was met")
	}
}

func TestNewerVersionIsLeftAlone(t *testing.T) {
	b, ck := store.NewMemoryBackend(), &clock{t0}
	snap, _ := b.Load(t.Context())
	newer := []byte(`{"version":2,"something":true}`)
	if err := b.Save(t.Context(), snap, map[string][]byte{dataKey: newer}); err != nil {
		t.Fatal(err)
	}
	c := shared(b, ck)
	ask(c, "ann")
	if err := c.Flush(); !errors.Is(err, errNewer) {
		t.Fatalf("%v", err)
	}
	if got, _ := b.Load(t.Context()); string(got.Data[dataKey]) != string(newer) {
		t.Fatalf("overwritten: %s", got.Data[dataKey])
	}
	r, _ := c.Snapshot(t.Context(), "24h", nil, 0)
	if !r.Stale || r.Totals.Questions != 1 {
		t.Fatalf("%+v", r)
	}
}

func TestDamagedSecretIsReplaced(t *testing.T) {
	b, ck := store.NewMemoryBackend(), &clock{t0}
	snap, _ := b.Load(t.Context())
	if err := b.Save(t.Context(), snap, map[string][]byte{dataKey: {0x1f, 0x8b, 1, 2, 3}, "other": []byte("kept")}); err != nil {
		t.Fatal(err)
	}
	c := shared(b, ck)
	ask(c, "ann")
	if err := c.Flush(); err != nil {
		t.Fatal(err)
	}
	got, _ := b.Load(t.Context())
	if count(stored(t, b)) != 1 || string(got.Data["other"]) != "kept" {
		t.Fatalf("%v", got.Data)
	}
}

func TestImportOnce(t *testing.T) {
	dir := t.TempDir()
	old, ck := newC(t, dir, t0.Add(-24*time.Hour))
	ask(old, "ann")
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, FileName)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	b := store.NewMemoryBackend()
	ck.t = t0
	a, z := shared(b, ck), shared(b, ck)
	ask(a, "bob")
	if err := a.Flush(); err != nil {
		t.Fatal(err)
	}
	if added, err := a.Import(t.Context(), path); !added || err != nil {
		t.Fatalf("%v %v", added, err)
	}
	if _, err := os.Stat(path + ".imported"); err != nil {
		t.Fatal(err)
	}
	// Another replica that still sees the file does not add it again.
	if err := os.WriteFile(path, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if added, err := z.Import(t.Context(), path); added || err != nil {
		t.Fatalf("%v %v", added, err)
	}
	r, _ := a.Snapshot(t.Context(), "7d", nil, 0)
	if r.Totals.Questions != 2 || r.Since > t0.Add(-24*time.Hour).Unix() {
		t.Fatalf("%+v since %d", r.Totals, r.Since)
	}
	if added, err := a.Import(t.Context(), filepath.Join(dir, "missing.json")); added || err != nil {
		t.Fatalf("no file: %v %v", added, err)
	}
}

func TestAppliedIsBounded(t *testing.T) {
	d := &document{Applied: map[string]applied{"old": {1, t0.Add(-appliedKeep - time.Hour).Unix()}}}
	for i := range maxApplied + 20 {
		d.Applied[fmt.Sprint(i)] = applied{1, t0.Unix() - int64(i)}
	}
	d.pruneApplied(t0)
	if _, ok := d.Applied["old"]; ok || len(d.Applied) != maxApplied {
		t.Fatalf("%d", len(d.Applied))
	}
	if _, ok := d.Applied["0"]; !ok {
		t.Fatal("the newest was dropped")
	}
}

func TestTwoCollectorsOneFile(t *testing.T) {
	// A settings restart in local mode: the new app writes while the old one
	// has not closed yet.
	dir := t.TempDir()
	a, ck := newC(t, dir, t0)
	z := func() *Collector {
		c, err := New(dir, ck.now, nil)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}()
	ask(a, "ann")
	ask(z, "bob")
	if err := errors.Join(z.Flush(), a.Close()); err != nil {
		t.Fatal(err)
	}
	last, _ := newC(t, dir, t0)
	if n := questions(t, last); n != 2 {
		t.Fatalf("%d", n)
	}
}
