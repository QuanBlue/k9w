package prefs

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestValidate(t *testing.T) {
	good := Prefs{
		"k9w.theme":          "dracula",
		"k9w.theme.auto":     `{"dark":"nord","light":"k9w-light"}`,
		"k9w.text.wrap":      "1",
		"k9w.guide.seen":     "1",
		"k9w.aiDockWidth":    "0.3",
		"k9w.adminSideWidth": "0.25",
		"k9w.overview.sizes": `{"attention+events|namespaces+cluster":{"col":0.6,"row0":0.4}}`,
		"k9w.ai.model":       "openai/gpt-4o",
	}
	if err := Validate(good); err != nil {
		t.Fatal(err)
	}
	if err := Validate(Prefs{"k9w.theme": "auto"}); err != nil {
		t.Fatal(err)
	}
	for name, p := range map[string]Prefs{
		"unknown key":      {"k9w.bookmarks:/": "[]"},
		"session key":      {"k9w.ai.conv": "abc"},
		"theme markup":     {"k9w.theme": "<script>"},
		"theme upper":      {"k9w.theme": "Dracula"},
		"wrap 0":           {"k9w.text.wrap": "0"},
		"width too big":    {"k9w.aiDockWidth": "0.99"},
		"width not number": {"k9w.aiDockWidth": "wide"},
		"auto other key":   {"k9w.theme.auto": `{"dark":"nord","x":"y"}`},
		"auto not json":    {"k9w.theme.auto": `nord`},
		"sizes bad share":  {"k9w.overview.sizes": `{"a":{"col":2}}`},
		"sizes bad shape":  {"k9w.overview.sizes": `{"A B":{"col":0.5}}`},
		"sizes not object": {"k9w.overview.sizes": `[1]`},
		"model control":    {"k9w.ai.model": "a\nb"},
		"model empty":      {"k9w.ai.model": ""},
	} {
		if err := Validate(p); !errors.Is(err, ErrInvalid) {
			t.Errorf("%s: got %v", name, err)
		}
	}
}

func TestValidateSizeCap(t *testing.T) {
	// Every value has its own bound, so a document of the largest values
	// stays under MaxBytes.
	sizes := map[string]map[string]float64{}
	for i := 0; ; i++ {
		sizes[fmt.Sprintf("%s%03d", strings.Repeat("a", 180), i)] = map[string]float64{"col": 0.5, "row0": 0.5, "row1": 0.5}
		if raw, _ := json.Marshal(sizes); len(raw) > 4096 {
			delete(sizes, fmt.Sprintf("%s%03d", strings.Repeat("a", 180), i))
			break
		}
	}
	raw, _ := json.Marshal(sizes)
	largest := Prefs{
		"k9w.theme": strings.Repeat("t", 40), "k9w.theme.auto": `{"dark":"` + strings.Repeat("d", 40) + `","light":"` + strings.Repeat("l", 40) + `"}`,
		"k9w.text.wrap": "1", "k9w.guide.seen": "1", "k9w.aiDockWidth": "0.123456789", "k9w.adminSideWidth": "0.123456789",
		"k9w.overview.sizes": string(raw), "k9w.ai.model": strings.Repeat("m", 200),
	}
	if err := Validate(largest); err != nil {
		t.Fatalf("largest document: %v", err)
	}
	if n, _ := json.Marshal(largest); len(n) > MaxBytes {
		t.Fatalf("largest document is %d bytes", len(n))
	}
	sizes[strings.Repeat("c", 183)] = map[string]float64{"col": 0.5, "row0": 0.5, "row1": 0.5}
	raw, _ = json.Marshal(sizes)
	if err := Validate(Prefs{"k9w.overview.sizes": string(raw)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("sizes over their bound: %v", err)
	}
	if err := Validate(Prefs{"k9w.ai.model": strings.Repeat("m", 201)}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("model over its bound: %v", err)
	}
}

func TestStorePerUser(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	s := New(b, nil)
	if p, saved, err := s.Get(ctx, "alice"); err != nil || saved || len(p) != 0 {
		t.Fatalf("empty: %v %v %v", p, saved, err)
	}
	if err := s.Put(ctx, "alice", Prefs{"k9w.theme": "nord"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Put(ctx, "bob", Prefs{"k9w.theme": "dracula", "k9w.text.wrap": "1"}); err != nil {
		t.Fatal(err)
	}
	if p, saved, _ := s.Get(ctx, "alice"); !saved || len(p) != 1 || p["k9w.theme"] != "nord" {
		t.Fatalf("alice: %v %v", p, saved)
	}
	if p, _, _ := s.Get(ctx, "bob"); p["k9w.theme"] != "dracula" || p["k9w.text.wrap"] != "1" {
		t.Fatalf("bob: %v", p)
	}
	// A PUT replaces the whole document.
	if err := s.Put(ctx, "alice", Prefs{}); err != nil {
		t.Fatal(err)
	}
	if p, saved, _ := s.Get(ctx, "alice"); !saved || len(p) != 0 {
		t.Fatalf("alice emptied: %v %v", p, saved)
	}
	if err := s.Put(ctx, "alice", Prefs{"x": "y"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("unknown key stored: %v", err)
	}
	if err := s.Delete(ctx, "bob"); err != nil {
		t.Fatal(err)
	}
	if _, saved, _ := s.Get(ctx, "bob"); saved {
		t.Fatal("bob kept his preferences")
	}
	if err := s.Delete(ctx, "nobody"); err != nil {
		t.Fatal(err)
	}
	snap, _ := b.Load(ctx)
	if err := Check(snap.Data); err != nil {
		t.Fatal(err)
	}
	for k := range snap.Data {
		if strings.Contains(k, "alice") || !strings.HasPrefix(k, "u-") {
			t.Fatalf("data key %q", k)
		}
	}
}

func TestStoreRecordOfAnotherName(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	raw, _ := json.Marshal(record{V: Schema, User: "mallory", Prefs: Prefs{"k9w.theme": "nord"}})
	snap, _ := b.Load(ctx)
	_ = b.Save(ctx, snap, map[string][]byte{DataKey("alice"): raw})
	if _, saved, err := New(b, nil).Get(ctx, "alice"); err != nil || saved {
		t.Fatalf("got the record of another name: %v %v", saved, err)
	}
	snap, _ = b.Load(ctx)
	if err := Check(snap.Data); err == nil {
		t.Fatal("Check took a record under the key of another name")
	}
	if err := Check(map[string][]byte{"other": []byte("{}")}); err == nil {
		t.Fatal("Check took an unknown key")
	}
	newer, _ := json.Marshal(record{V: Schema + 1, User: "alice"})
	if err := Check(map[string][]byte{DataKey("alice"): newer}); !errors.Is(err, store.ErrNewerSchema) {
		t.Fatalf("newer: %v", err)
	}
}

func TestStoreConcurrentWriters(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	var wg sync.WaitGroup
	users := []string{"a", "b", "c", "d", "e", "f"}
	for _, u := range users {
		wg.Add(1)
		go func() {
			defer wg.Done()
			// Two replicas: two stores over one backend.
			if err := New(b, nil).Put(ctx, u, Prefs{"k9w.theme": "nord"}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for _, u := range users {
		if _, saved, _ := New(b, nil).Get(ctx, u); !saved {
			t.Fatalf("%s lost", u)
		}
	}
}
