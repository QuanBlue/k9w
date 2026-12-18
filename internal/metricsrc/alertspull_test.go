package metricsrc

import (
	"context"
	"errors"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestAlertsPullSwitch(t *testing.T) {
	ctx := context.Background()
	b := store.NewMemoryBackend()
	s := New(Options{Backend: b})
	if s.AlertsPull("prod") {
		t.Fatal("off by default")
	}
	if err := s.SetAlertsPull(ctx, "prod", true); err != nil {
		t.Fatal(err)
	}
	if on, err := s.AlertsPullWithError(ctx, "prod"); err != nil || !on {
		t.Fatalf("prod = %v, %v", on, err)
	}
	if !s.AlertsPull("prod") || s.AlertsPull("staging") {
		t.Fatal("the switch is per cluster")
	}
	if on, _ := s.AlertsPullWithError(ctx, ""); on {
		t.Fatal("the empty cluster is the primary one, which is off")
	}
	if err := s.SetAlertsPull(ctx, "prod", false); err != nil {
		t.Fatal(err)
	}
	if s.AlertsPull("prod") {
		t.Fatal("off again")
	}
	if err := s.SetAlertsPull(ctx, "Bad ID!", true); !errors.Is(err, ErrInvalid) {
		t.Fatalf("invalid id: %v", err)
	}

	// A corrupt record fails closed.
	snap, _ := b.Load(ctx)
	data := map[string][]byte{entryAlertsPullPrefix + "prod": []byte("{not json")}
	if err := b.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	s.forget()
	if on, err := s.AlertsPullWithError(ctx, "prod"); on || !errors.Is(err, ErrCorrupt) {
		t.Fatalf("corrupt = %v, %v", on, err)
	}
	if s.AlertsPull("prod") {
		t.Fatal("corrupt must be off")
	}

	// No store: off, and not writable.
	n := New(Options{})
	if n.AlertsPull("prod") {
		t.Fatal("no store")
	}
	if err := n.SetAlertsPull(ctx, "prod", true); !errors.Is(err, ErrNoStore) {
		t.Fatalf("no store: %v", err)
	}
}
