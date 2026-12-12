package app

import (
	"context"
	"testing"

	"github.com/QuanBlue/k9w/internal/pulses"
)

func TestPulsesWiring(t *testing.T) {
	e := newEnv(t)
	a := e.app
	if a.pulses == nil {
		t.Fatal("a.pulses is nil")
	}

	// pulseTargets lists the primary cluster and builds a read-only Own client.
	targets := a.pulseTargets()
	if len(targets) != 1 {
		t.Fatalf("targets = %d, want 1", len(targets))
	}
	c, err := targets[0].Client()
	if err != nil || c == nil {
		t.Fatalf("target client: %v %v", c, err)
	}

	// RecordUsage / Query works through a.pulses.
	a.pulses.RecordUsage("default", 30, 40)
	h := a.pulses.Query("default", pulses.QueryOptions{Range: pulses.Range20m, AllowUsage: true})
	if h.Usage == nil || len(h.Usage.CPU) == 0 || *h.Usage.CPU[0] != 30 {
		t.Fatalf("usage = %+v", h.Usage)
	}

	// StartMonitor starts the pulses sampler alongside the cluster monitor.
	ctx, cancel := context.WithCancel(context.Background())
	a.StartMonitor(ctx)
	cancel()
}
