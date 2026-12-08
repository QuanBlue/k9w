package prefs

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// fakeBackend is a store.Backend whose Load and Save results the test sets.
type fakeBackend struct {
	data    map[string][]byte
	loadErr error
	saveErr error
	loads   int
	saves   int
	saved   map[string][]byte
}

func (f *fakeBackend) Load(context.Context) (store.Snapshot, error) {
	f.loads++
	if f.loadErr != nil {
		return store.Snapshot{}, f.loadErr
	}
	return store.Snapshot{Data: f.data}, nil
}

func (f *fakeBackend) Save(_ context.Context, _ store.Snapshot, data map[string][]byte) error {
	f.saves++
	if f.saveErr != nil {
		return f.saveErr
	}
	f.saved = data
	return nil
}

func TestValidateBounds(t *testing.T) {
	for name, p := range map[string]Prefs{
		"width too long":       {"k9w.aiDockWidth": "0." + strings.Repeat("1", 15)},
		"auto too long":        {"k9w.theme.auto": `{"dark":"` + strings.Repeat("d", 200) + `"}`},
		"auto null":            {"k9w.theme.auto": `null`},
		"auto bad id":          {"k9w.theme.auto": `{"dark":"Nord"}`},
		"sizes too long":       {"k9w.overview.sizes": `{"a":{"col":0.5}}` + strings.Repeat(" ", 4096)},
		"sizes null":           {"k9w.overview.sizes": `null`},
		"sizes too many":       {"k9w.overview.sizes": manyShapes(33)},
		"sizes too many cards": {"k9w.overview.sizes": manyCards(17)},
		"sizes bad card id":    {"k9w.overview.sizes": `{"a":{"Col":0.5}}`},
		"sizes too small":      {"k9w.overview.sizes": `{"a":{"col":0.01}}`},
		"model bad utf8":       {"k9w.ai.model": "a\xffb"},
	} {
		if err := Validate(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
	// The bounds themselves still pass.
	for name, p := range map[string]Prefs{
		"width 16 bytes":   {"k9w.aiDockWidth": "0." + strings.Repeat("1", 14)},
		"32 shapes":        {"k9w.overview.sizes": manyShapes(32)},
		"16 cards":         {"k9w.overview.sizes": manyCards(16)},
		"auto one of pair": {"k9w.theme.auto": `{"light":"nord"}`},
	} {
		if err := Validate(p); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func manyShapes(n int) string {
	m := map[string]map[string]float64{}
	for i := range n {
		m[strings.Repeat("s", i+1)] = map[string]float64{"col": 0.5}
	}
	raw, _ := json.Marshal(m)
	return string(raw)
}

func manyCards(n int) string {
	cards := map[string]float64{}
	for i := range n {
		cards[strings.Repeat("c", i+1)] = 0.5
	}
	raw, _ := json.Marshal(map[string]map[string]float64{"a": cards})
	return string(raw)
}

// Each value has its own bound, but JSON escaping can grow a value when the
// document is encoded: the whole-document cap still applies.
func TestValidateDocumentCap(t *testing.T) {
	// 4094 newlines are valid JSON whitespace (4096 bytes in all) but encode
	// as two bytes each; 200 '<' encode as \u003c, six bytes each.
	sizes := "{" + strings.Repeat("\n", 4094) + "}"
	model := strings.Repeat("<", 200)
	for k, v := range map[string]string{"k9w.overview.sizes": sizes, "k9w.ai.model": model} {
		if !keys[k](v) {
			t.Fatalf("%s does not check on its own", k)
		}
	}
	err := Validate(Prefs{"k9w.overview.sizes": sizes, "k9w.ai.model": model})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "at most 8192") {
		t.Fatalf("got %v", err)
	}
}

func TestTruncateLongKey(t *testing.T) {
	err := Validate(Prefs{strings.Repeat("k", 100): "1"})
	if !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), strings.Repeat("k", 64)+"...") ||
		strings.Contains(err.Error(), strings.Repeat("k", 65)) {
		t.Fatalf("got %v", err)
	}
	if err := Check(map[string][]byte{strings.Repeat("x", 70): nil}); err == nil ||
		!strings.Contains(err.Error(), strings.Repeat("x", 64)+"...") {
		t.Fatalf("check: %v", err)
	}
}

func TestGetErrorsAndFiltering(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")
	if _, _, err := New(&fakeBackend{loadErr: boom}, nil).Get(ctx, "alice"); !errors.Is(err, boom) {
		t.Fatalf("load error: %v", err)
	}
	// A damaged record reads as none saved.
	f := &fakeBackend{data: map[string][]byte{DataKey("alice"): []byte("{not json")}}
	if p, saved, err := New(f, nil).Get(ctx, "alice"); err != nil || saved || p == nil || len(p) != 0 {
		t.Fatalf("damaged: %v %v %v", p, saved, err)
	}
	// A newer schema is an error, not an empty document.
	newer, _ := json.Marshal(record{V: Schema + 1, User: "alice"})
	f.data[DataKey("alice")] = newer
	if _, _, err := New(f, nil).Get(ctx, "alice"); !errors.Is(err, ErrNewer) || !errors.Is(err, store.ErrNewerSchema) {
		t.Fatalf("newer: %v", err)
	}
	// Unknown keys and values that do not check are left out.
	raw, _ := json.Marshal(record{V: Schema, User: "alice", Prefs: Prefs{
		"k9w.theme": "nord", "k9w.text.wrap": "0", "k9w.later": "x",
	}})
	f.data[DataKey("alice")] = raw
	p, saved, err := New(f, nil).Get(ctx, "alice")
	if err != nil || !saved || len(p) != 1 || p["k9w.theme"] != "nord" {
		t.Fatalf("filtered: %v %v %v", p, saved, err)
	}
}

func TestPutAndDeleteErrors(t *testing.T) {
	ctx := context.Background()
	s := New(store.NewMemoryBackend(), nil)
	if err := s.Put(ctx, "", Prefs{}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("no account: %v", err)
	}
	// A nil document is saved as an empty one.
	if err := s.Put(ctx, "alice", nil); err != nil {
		t.Fatal(err)
	}
	if p, saved, err := s.Get(ctx, "alice"); err != nil || !saved || p == nil || len(p) != 0 {
		t.Fatalf("nil document: %v %v %v", p, saved, err)
	}
	// A clock that cannot be encoded (year 10000) fails the write.
	f := &fakeBackend{}
	late := New(f, func() time.Time { return time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) })
	if err := late.Put(ctx, "alice", Prefs{}); err == nil || f.loads != 0 {
		t.Fatalf("year 10000: %v, %d loads", err, f.loads)
	}
	// The stamp is the store's clock, in UTC.
	at := time.Date(2026, 3, 4, 5, 6, 7, 0, time.FixedZone("x", 3600))
	f = &fakeBackend{}
	if err := New(f, func() time.Time { return at }).Put(ctx, "alice", Prefs{"k9w.theme": "nord"}); err != nil {
		t.Fatal(err)
	}
	var r record
	if err := json.Unmarshal(f.saved[DataKey("alice")], &r); err != nil || !r.Updated.Equal(at) ||
		r.Updated.Location() != time.UTC || r.User != "alice" || r.V != Schema {
		t.Fatalf("record: %+v %v", r, err)
	}
	boom := errors.New("boom")
	if err := New(&fakeBackend{loadErr: boom}, nil).Delete(ctx, "alice"); !errors.Is(err, boom) {
		t.Fatalf("load error: %v", err)
	}
	if err := New(&fakeBackend{saveErr: boom}, nil).Put(ctx, "alice", Prefs{}); !errors.Is(err, boom) {
		t.Fatalf("save error: %v", err)
	}
}

func TestEditNilDataAndConflicts(t *testing.T) {
	ctx := context.Background()
	// A store with no data at all (a new Secret) takes a first record.
	f := &fakeBackend{}
	if err := New(f, nil).Put(ctx, "alice", Prefs{}); err != nil || len(f.saved) != 1 {
		t.Fatalf("nil data: %v %v", err, f.saved)
	}
	// Deleting from a store with no data writes nothing.
	f = &fakeBackend{}
	if err := New(f, nil).Delete(ctx, "alice"); err != nil || f.saves != 0 {
		t.Fatalf("delete none: %v, %d saves", err, f.saves)
	}
	// Another writer always first: give up after CASAttempts tries (the
	// backoff between them adds up to well under a second).
	f = &fakeBackend{saveErr: store.ErrConflict}
	if err := New(f, nil).Put(ctx, "alice", Prefs{}); !errors.Is(err, store.ErrConflict) || f.saves != store.CASAttempts {
		t.Fatalf("conflicts: %v after %d saves", err, f.saves)
	}
}

func TestEditCanceledDuringBackoff(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &conflictThenCancel{cancel: cancel}
	if err := New(f, nil).Put(ctx, "alice", Prefs{}); !errors.Is(err, context.Canceled) || f.saves != 1 {
		t.Fatalf("got %v after %d saves", err, f.saves)
	}
}

// conflictThenCancel reports a conflict and cancels the context, so the next
// attempt stops in its backoff.
type conflictThenCancel struct {
	cancel func()
	saves  int
}

func (c *conflictThenCancel) Load(context.Context) (store.Snapshot, error) {
	return store.Snapshot{}, nil
}

func (c *conflictThenCancel) Save(context.Context, store.Snapshot, map[string][]byte) error {
	c.saves++
	c.cancel()
	return store.ErrConflict
}

func TestCheckErrors(t *testing.T) {
	if err := Check(map[string][]byte{DataKey("alice"): []byte("nope")}); err == nil ||
		!strings.Contains(err.Error(), "record "+DataKey("alice")) {
		t.Fatalf("damaged: %v", err)
	}
	bad, _ := json.Marshal(record{V: Schema, User: "alice", Prefs: Prefs{"k9w.theme": "Bad Theme"}})
	if err := Check(map[string][]byte{DataKey("alice"): bad}); err == nil || !strings.Contains(err.Error(), "bad value for k9w.theme") {
		t.Fatalf("bad value: %v", err)
	}
	// Keys of a later release are not an error.
	later, _ := json.Marshal(record{V: Schema, User: "alice", Prefs: Prefs{"k9w.later": "x", "k9w.theme": "nord"}})
	if err := Check(map[string][]byte{DataKey("alice"): later}); err != nil {
		t.Fatalf("later keys: %v", err)
	}
}
