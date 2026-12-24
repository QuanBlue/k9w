package events

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func testDocs(ck *clock, b store.Backend) *docs {
	return newDocs([]store.Backend{b}, testKey, "w1", ck.now, slog.New(slog.DiscardHandler))
}

// sealed is raw stored under name, as the log seals it.
func sealed(t *testing.T, d *docs, name string, raw []byte) []byte {
	t.Helper()
	out, err := store.Seal(d.sealKey, aad(0, name), raw)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func zipped(t *testing.T, b []byte) []byte {
	t.Helper()
	var out bytes.Buffer
	w := gzip.NewWriter(&out)
	if _, err := w.Write(b); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func fill(t *testing.T, b store.Backend, data map[string][]byte) {
	t.Helper()
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Save(context.Background(), snap, data); err != nil {
		t.Fatal(err)
	}
}

func oneBatch(user string) *batch {
	e := denied(user, "x")
	e.Time, e.Count = t0, 1
	return &batch{seq: 1, events: []*queued{{e, refusalsPart}}}
}

func TestOpenRefusesDamagedValues(t *testing.T) {
	d := testDocs(&clock{t: t0}, store.NewMemoryBackend())
	ok := zipped(t, []byte(`{}`))
	for name, raw := range map[string][]byte{
		"not gzip":  []byte("plain"),
		"truncated": ok[:len(ok)-4],
		"not json":  zipped(t, []byte("nope")),
		"too large": zipped(t, make([]byte, maxDecoded+1)),
	} {
		var v value
		err := d.open(0, "n", sealed(t, d, "n", raw), &v)
		if err == nil || errors.Is(err, errNewer) {
			t.Errorf("%s: %v", name, err)
		}
		if name == "too large" && !strings.Contains(err.Error(), "too large") {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestAssistantPolicyRecordsAreKeptApartFromOthers(t *testing.T) {
	for _, typ := range []string{TypeAIPolicy, TypeAILeak, TypeAIRefused} {
		if got := partOf(&Event{Type: typ}); got != aiPart {
			t.Errorf("%s: %s", typ, got)
		}
	}
}

func TestCommitDoesNotTouchNewerRecords(t *testing.T) {
	ck := &clock{t: t0}
	for name, swept := range map[string]int64{"found by the sweep": 0, "found by the write": t0.Unix()} {
		b := store.NewMemoryBackend()
		d := testDocs(ck, b)
		v := d.key("alice") + refusalsPart
		m, _ := json.Marshal(meta{Version: Schema, Swept: swept})
		fill(t, b, map[string][]byte{
			metaKey: sealed(t, d, metaKey, zipped(t, m)),
			v:       sealed(t, d, v, zipped(t, []byte(`{"version":99}`))),
		})
		before, _ := b.Load(context.Background())
		if err := d.commit(context.Background(), 0, oneBatch("alice")); !errors.Is(err, errNewer) {
			t.Errorf("%s: %v", name, err)
		}
		if after, _ := b.Load(context.Background()); after.Version != before.Version {
			t.Errorf("%s: written", name)
		}
	}
}

// odd answers with no map for an empty store, or conflicts on every write.
type odd struct {
	store.Backend
	conflict bool
}

func (o odd) Load(ctx context.Context) (store.Snapshot, error) {
	s, err := o.Backend.Load(ctx)
	if len(s.Data) == 0 {
		s.Data = nil
	}
	return s, err
}

func (o odd) Save(ctx context.Context, s store.Snapshot, d map[string][]byte) error {
	if o.conflict {
		return store.ErrConflict
	}
	return o.Backend.Save(ctx, s, d)
}

func TestChangeAgainstOddStores(t *testing.T) {
	ck := &clock{t: t0}
	if err := testDocs(ck, odd{Backend: store.NewMemoryBackend()}).commit(context.Background(), 0, oneBatch("a")); err != nil {
		t.Errorf("no map: %v", err)
	}
	busy := testDocs(ck, odd{Backend: store.NewMemoryBackend(), conflict: true})
	if err := busy.commit(context.Background(), 0, oneBatch("a")); !errors.Is(err, store.ErrConflict) {
		t.Errorf("always conflicting: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := busy.commit(ctx, 0, oneBatch("a")); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
}

func TestMetaKeepsTheNewestWriters(t *testing.T) {
	m := meta{Applied: map[string]applied{"old": {1, t0.Add(-appliedKeep - time.Hour).Unix()}}}
	for i := range maxApplied + 2 {
		m.Applied[fmt.Sprint("w", i)] = applied{1, t0.Unix() + int64(i)}
	}
	m.prune(t0)
	_, old := m.Applied["old"]
	_, first := m.Applied["w1"]
	_, third := m.Applied["w2"]
	if len(m.Applied) != maxApplied || old || first || !third {
		t.Fatalf("%d writers, old %v first %v third %v", len(m.Applied), old, first, third)
	}
}

func TestShardThatCannotFitIsNotWritten(t *testing.T) {
	ck, b := &clock{t: t0}, store.NewMemoryBackend()
	d := testDocs(ck, b)
	// Writer notes alone, which do not compress, pass the limit of a shard.
	m := meta{Version: Schema, Swept: t0.Unix(), Applied: map[string]applied{}}
	for range maxApplied - 1 {
		noise := make([]byte, 8000)
		if _, err := rand.Read(noise); err != nil {
			t.Fatal(err)
		}
		m.Applied[base64.StdEncoding.EncodeToString(noise)] = applied{1, t0.Unix()}
	}
	raw, _ := json.Marshal(m)
	fill(t, b, map[string][]byte{metaKey: sealed(t, d, metaKey, zipped(t, raw))})
	err := d.commit(context.Background(), 0, oneBatch("a"))
	if err == nil || !strings.Contains(err.Error(), "does not fit") {
		t.Fatal(err)
	}
}

func TestFitDropsUnreadableValuesAndStopsAtNewerOnes(t *testing.T) {
	d := testDocs(&clock{t: t0}, store.NewMemoryBackend())
	w := &write{d: d, data: map[string][]byte{"junk" + refusalsPart: make([]byte, maxStored+1)}}
	if err := w.fit(); err != nil || len(w.data) != 0 {
		t.Fatalf("%v %d", err, len(w.data))
	}
	name := "n" + refusalsPart
	newer := zipped(t, []byte(`{"version":99}`))
	w.data = map[string][]byte{name: sealed(t, d, name, newer), metaKey: make([]byte, maxStored)}
	if err := w.fit(); !errors.Is(err, errNewer) {
		t.Fatal(err)
	}
}

func TestEarlierRefusalMergesWithALaterOne(t *testing.T) {
	var v value
	later := denied("a", "x")
	later.Time, later.Count = t0.Add(time.Second), 1
	v.add(&later, true)
	earlier := later
	earlier.Time = t0
	v.add(&earlier, true)
	if len(v.Records) != 1 || v.Records[0].Count != 2 {
		t.Fatalf("%+v", v.Records)
	}
}

func TestSearchReportsAStoreItCannotRead(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(1)
	l := newLog(t, shards, ck)
	shards[0].(*flaky).down = true
	if _, _, err := l.Search(t.Context(), Query{}); err == nil {
		t.Fatal("no error")
	}
	if (Query{}).limit() != defaultPage {
		t.Error("default page")
	}
}

func TestSearchRefusesRecordsOfANewerVersion(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(1)
	l := newLog(t, shards, ck)
	d := testDocs(ck, shards[0])
	name := d.key("a") + refusalsPart
	fill(t, shards[0], map[string][]byte{name: sealed(t, d, name, zipped(t, []byte(`{"version":99}`)))})
	if _, _, err := l.Search(t.Context(), Query{}); !errors.Is(err, errNewer) {
		t.Fatal(err)
	}
}
