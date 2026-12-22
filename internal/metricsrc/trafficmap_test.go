package metricsrc

import (
	"context"
	"errors"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestClusterTrafficMapOverridesAndDefaults(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	s := New(Options{Backend: mem})

	// Missing record -> zero value (follows deployment defaults).
	rec, err := s.ClusterTrafficMapWithError(ctx, "prod")
	if err != nil || rec.Enabled != nil || rec.Source != "" {
		t.Fatalf("missing = (%+v, %v)", rec, err)
	}
	var nilSrc *Sources
	if rec := nilSrc.ClusterTrafficMap("prod"); rec.Enabled != nil || rec.Source != "" {
		t.Fatalf("nil Sources = %+v", rec)
	}
	if rec := New(Options{}).ClusterTrafficMap("prod"); rec.Enabled != nil || rec.Source != "" {
		t.Fatalf("nil backend = %+v", rec)
	}
	if err := New(Options{}).SetClusterTrafficMap(ctx, "prod", boolPtr(true), nil, false, TrafficSourceAuto); !errors.Is(err, ErrNoStore) {
		t.Fatalf("nil backend set = %v, want ErrNoStore", err)
	}

	// Invalid cluster id or source rejected.
	if err := s.SetClusterTrafficMap(ctx, "Bad_ID", boolPtr(true), nil, false, TrafficSourceAuto); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad cluster = %v, want ErrInvalid", err)
	}
	badSrc := "jaeger"
	if err := s.SetClusterTrafficMap(ctx, "prod", nil, &badSrc, false, TrafficSourceAuto); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad source = %v, want ErrInvalid", err)
	}

	// Set enabled=true only (defEnabled=false, defSource=auto): source stays unset.
	if err := s.SetClusterTrafficMap(ctx, "prod", boolPtr(true), nil, false, TrafficSourceAuto); err != nil {
		t.Fatal(err)
	}
	rec, err = s.ClusterTrafficMapWithError(ctx, "prod")
	if err != nil || rec.Enabled == nil || !*rec.Enabled || rec.Source != "" {
		t.Fatalf("after enabled=true: (%+v, %v)", rec, err)
	}

	// Update source=otel only: enabled=true is preserved.
	otel := TrafficSourceOTel
	if err := s.SetClusterTrafficMap(ctx, "prod", nil, &otel, false, TrafficSourceAuto); err != nil {
		t.Fatal(err)
	}
	rec = s.ClusterTrafficMap("prod")
	if rec.Enabled == nil || !*rec.Enabled || rec.Source != TrafficSourceOTel {
		t.Fatalf("after source=otel: %+v", rec)
	}

	// Reset enabled back to deployment default (false): enabled cleared, source=otel stays.
	if err := s.SetClusterTrafficMap(ctx, "prod", boolPtr(false), nil, false, TrafficSourceAuto); err != nil {
		t.Fatal(err)
	}
	rec, err = s.ClusterTrafficMapWithError(ctx, "prod")
	if err != nil || rec.Enabled != nil || rec.Source != TrafficSourceOTel {
		t.Fatalf("after reset enabled: (%+v, %v)", rec, err)
	}

	// Reset source back to deployment default (auto): whole key deleted from store.
	auto := TrafficSourceAuto
	if err := s.SetClusterTrafficMap(ctx, "prod", nil, &auto, false, TrafficSourceAuto); err != nil {
		t.Fatal(err)
	}
	snap, err := mem.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := snap.Data[entryTrafficMapPrefix+"prod"]; exists {
		t.Fatalf("record still present in store after resetting to deployment defaults: %s", snap.Data[entryTrafficMapPrefix+"prod"])
	}

	// Empty cluster id maps to default.
	obi := TrafficSourceOBI
	if err := s.SetClusterTrafficMap(ctx, clusters.DefaultID, boolPtr(true), &obi, false, TrafficSourceAuto); err != nil {
		t.Fatal(err)
	}
	rec = s.ClusterTrafficMap("")
	if rec.Enabled == nil || !*rec.Enabled || rec.Source != TrafficSourceOBI {
		t.Fatalf("empty cluster id = %+v", rec)
	}
}

func TestClusterTrafficMapFailsClosed(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	eb := &errBackend{Backend: mem}
	s := New(Options{Backend: eb})

	// Unreadable store fails closed (Enabled=false) on both WithError and hot path.
	s.forget()
	eb.loadErr = errors.New("store down")
	rec, err := s.ClusterTrafficMapWithError(ctx, "prod")
	if err == nil || rec.Enabled == nil || *rec.Enabled || rec.Source != "" {
		t.Fatalf("store error WithError = (%+v, %v), want Enabled=false + err", rec, err)
	}
	if hot := s.ClusterTrafficMap("prod"); hot.Enabled == nil || *hot.Enabled {
		t.Fatalf("store error hot = %+v, want Enabled=false", hot)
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

	for name, raw := range map[string][]byte{
		"empty":          {},
		"invalid json":   []byte("{bad"),
		"unknown source": []byte(`{"enabled":true,"source":"jaeger"}`),
		"empty object":   []byte(`{}`),
	} {
		putRaw(entryTrafficMapPrefix+"prod", raw)
		rec, err := s.ClusterTrafficMapWithError(ctx, "prod")
		if !errors.Is(err, ErrCorrupt) || rec.Enabled == nil || *rec.Enabled || rec.Source != "" {
			t.Errorf("%s: WithError = (%+v, %v), want Enabled=false + ErrCorrupt", name, rec, err)
		}
		if hot := s.ClusterTrafficMap("prod"); hot.Enabled == nil || *hot.Enabled {
			t.Errorf("%s: hot = %+v, want Enabled=false", name, hot)
		}
	}

	// Overwriting a corrupt record with a valid write recovers cleanly.
	if err := s.SetClusterTrafficMap(ctx, "prod", boolPtr(true), nil, false, TrafficSourceAuto); err != nil {
		t.Fatalf("recover from corrupt: %v", err)
	}
	rec, err = s.ClusterTrafficMapWithError(ctx, "prod")
	if err != nil || rec.Enabled == nil || !*rec.Enabled {
		t.Fatalf("after recovery = (%+v, %v)", rec, err)
	}
}

func TestClusterTrafficMapSurvivesClusterDelete(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	key := make([]byte, store.KeySize)
	cs, err := clusters.NewStore(mem, key, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := cs.Create(ctx, clusters.Stored{
		ID:          "prod",
		DisplayName: "Prod",
		Creds:       clusters.Credentials{Server: "https://prod.example:6443", Token: "tok"},
	}); err != nil {
		t.Fatal(err)
	}
	s := New(Options{Backend: mem})
	otel := TrafficSourceOTel
	if err := s.SetClusterTrafficMap(ctx, "prod", boolPtr(true), &otel, false, TrafficSourceAuto); err != nil {
		t.Fatal(err)
	}
	if err := s.SetClusterRightSizing(ctx, "prod", true, false); err != nil {
		t.Fatal(err)
	}
	if err := cs.Delete(ctx, "prod"); err != nil {
		t.Fatal(err)
	}
	s.forget()
	rec, err := s.ClusterTrafficMapWithError(ctx, "prod")
	if err != nil || rec.Enabled == nil || !*rec.Enabled || rec.Source != TrafficSourceOTel {
		t.Fatalf("after cluster delete: traffic map = (%+v, %v)", rec, err)
	}
	if on, set := s.ClusterRightSizing("prod"); !set || !on {
		t.Fatalf("after cluster delete: rightsizing = (%v, %v)", on, set)
	}
}
