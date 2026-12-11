package metricsrc

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

type errBackend struct {
	store.Backend
	loadErr error
}

func (b *errBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.loadErr != nil {
		return store.Snapshot{}, b.loadErr
	}
	return b.Backend.Load(ctx)
}

func TestClusterAIFailsClosed(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	eb := &errBackend{Backend: mem}
	s := New(Options{Backend: eb})

	// Missing record defaults to "all".
	p, err := s.ClusterAIWithError(ctx, "prod")
	if err != nil || p.Mode != AIModeAll {
		t.Fatalf("missing record = (%+v, %v), want mode=%s err=nil", p, err, AIModeAll)
	}
	// Empty cluster defaults to "default".
	if got := s.ClusterAI(""); got.Mode != AIModeAll {
		t.Fatalf("empty cluster = %+v", got)
	}

	// Nil Sources or nil backend defaults to "all".
	var nilSrc *Sources
	if got := nilSrc.ClusterAI("prod"); got.Mode != AIModeAll {
		t.Fatalf("nil Sources = %+v", got)
	}
	if got := New(Options{}).ClusterAI("prod"); got.Mode != AIModeAll {
		t.Fatalf("nil backend = %+v", got)
	}

	// Store read error must fail closed to "off" (never fail open to "all").
	s.forget()
	eb.loadErr = errors.New("backend unreachable")
	p, err = s.ClusterAIWithError(ctx, "prod")
	if err == nil || p.Mode != AIModeOff {
		t.Fatalf("store error = (%+v, %v), want mode=%s err!=nil", p, err, AIModeOff)
	}
	if got := s.ClusterAI("prod"); got.Mode != AIModeOff {
		t.Fatalf("ClusterAI on store error = %+v, want off", got)
	}
	eb.loadErr = nil

	// Helper to inject raw bytes for ai.cluster.prod and check fail-closed.
	putRaw := func(key string, val []byte) {
		snap, err := mem.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		data := map[string][]byte{}
		for k, v := range snap.Data {
			data[k] = v
		}
		data[key] = val
		if err := mem.Save(ctx, snap, data); err != nil {
			t.Fatal(err)
		}
		s.forget()
	}

	// Empty record value (key exists, zero bytes) fails closed.
	putRaw(entryAIPrefix+"prod", []byte{})
	if p, err := s.ClusterAIWithError(ctx, "prod"); !errors.Is(err, ErrCorrupt) || p.Mode != AIModeOff {
		t.Fatalf("empty record = (%+v, %v), want off + ErrCorrupt", p, err)
	}

	// Corrupt JSON fails closed.
	putRaw(entryAIPrefix+"prod", []byte("{not json"))
	if p, err := s.ClusterAIWithError(ctx, "prod"); !errors.Is(err, ErrCorrupt) || p.Mode != AIModeOff {
		t.Fatalf("corrupt JSON = (%+v, %v), want off + ErrCorrupt", p, err)
	}

	// Unknown mode fails closed.
	putRaw(entryAIPrefix+"prod", []byte(`{"mode":"everything"}`))
	if p, err := s.ClusterAIWithError(ctx, "prod"); !errors.Is(err, ErrCorrupt) || p.Mode != AIModeOff {
		t.Fatalf("unknown mode = (%+v, %v), want off + ErrCorrupt", p, err)
	}

	// Selected mode with invalid model ref fails closed.
	putRaw(entryAIPrefix+"prod", []byte(`{"mode":"selected","models":["not-a-ref"]}`))
	if p, err := s.ClusterAIWithError(ctx, "prod"); !errors.Is(err, ErrCorrupt) || p.Mode != AIModeOff {
		t.Fatalf("invalid model ref = (%+v, %v), want off + ErrCorrupt", p, err)
	}

	// Selected mode with too many models fails closed.
	many := make([]string, maxClusterAIModels+1)
	for i := range many {
		many[i] = `"p/m"`
	}
	putRaw(entryAIPrefix+"prod", []byte(`{"mode":"selected","models":[`+strings.Join(many, ",")+`]}`))
	if p, err := s.ClusterAIWithError(ctx, "prod"); !errors.Is(err, ErrCorrupt) || p.Mode != AIModeOff {
		t.Fatalf("too many models = (%+v, %v), want off + ErrCorrupt", p, err)
	}

	// Selected mode with empty models list returns selected with empty slice (allows 0 models).
	putRaw(entryAIPrefix+"prod", []byte(`{"mode":"selected"}`))
	if p, err := s.ClusterAIWithError(ctx, "prod"); err != nil || p.Mode != AIModeSelected || len(p.Models) != 0 {
		t.Fatalf("selected empty = (%+v, %v)", p, err)
	}

	// Valid saved policy works and clears Models when mode != selected.
	saved, err := s.PutClusterAI(ctx, "prod", ClusterAIPolicy{Mode: AIModeSelected, Models: []string{"p1/m1"}}, "admin")
	if err != nil || saved.Mode != AIModeSelected {
		t.Fatalf("PutClusterAI = (%+v, %v)", saved, err)
	}
	if p, err := s.ClusterAIWithError(ctx, "prod"); err != nil || p.Mode != AIModeSelected || len(p.Models) != 1 || p.Models[0] != "p1/m1" {
		t.Fatalf("stored selected = (%+v, %v)", p, err)
	}
}

func TestClusterRightSizingFailsClosed(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	eb := &errBackend{Backend: mem}
	s := New(Options{Backend: eb})

	// Missing record -> (false, false, nil) so deployment default applies.
	if on, set, err := s.ClusterRightSizingWithError(ctx, "prod"); err != nil || on || set {
		t.Fatalf("missing = (%v, %v, %v)", on, set, err)
	}
	var nilSrc *Sources
	if on, set := nilSrc.ClusterRightSizing("prod"); on || set {
		t.Fatalf("nil Sources = (%v, %v)", on, set)
	}

	// Store read error returns error and falls back to deployment default (set=false).
	s.forget()
	eb.loadErr = errors.New("store down")
	if on, set, err := s.ClusterRightSizingWithError(ctx, "prod"); err == nil || on || set {
		t.Fatalf("store error = (%v, %v, %v), want (false, false, err)", on, set, err)
	}
	eb.loadErr = nil

	putRaw := func(key string, val []byte) {
		snap, err := mem.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		data := map[string][]byte{}
		for k, v := range snap.Data {
			data[k] = v
		}
		data[key] = val
		if err := mem.Save(ctx, snap, data); err != nil {
			t.Fatal(err)
		}
		s.forget()
	}

	// Corrupt per-cluster record fails closed.
	putRaw(entryRightSizingPrefix+"prod", []byte("{bad"))
	if on, set, err := s.ClusterRightSizingWithError(ctx, "prod"); !errors.Is(err, ErrCorrupt) || on || !set {
		t.Fatalf("corrupt cluster record = (%v, %v, %v)", on, set, err)
	}
	// Empty per-cluster record fails closed.
	putRaw(entryRightSizingPrefix+"prod", []byte{})
	if on, set, err := s.ClusterRightSizingWithError(ctx, "prod"); !errors.Is(err, ErrCorrupt) || on || !set {
		t.Fatalf("empty cluster record = (%v, %v, %v)", on, set, err)
	}
	// Corrupt legacy metrics.settings fails closed on default cluster.
	putRaw(entrySettings, []byte("{bad"))
	if on, set, err := s.ClusterRightSizingWithError(ctx, ""); !errors.Is(err, ErrCorrupt) || on || !set {
		t.Fatalf("corrupt global settings = (%v, %v, %v)", on, set, err)
	}
}
