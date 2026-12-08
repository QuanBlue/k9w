package app

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

// The sampler runs only while right-sizing is on: off at the start it does not
// sample, the switch starts it, and switching off stops it.
func TestWatchRightSizingStartsAndStopsTheSampler(t *testing.T) {
	old := rightSizingWatchEvery
	rightSizingWatchEvery = 10 * time.Millisecond
	defer func() { rightSizingWatchEvery = old }()
	var n atomic.Int32
	eng := rightsizing.New(rightsizing.Options{Interval: 20 * time.Millisecond, Sample: func(context.Context) ([]rightsizing.PodSample, error) {
		n.Add(1)
		return nil, nil
	}})
	src := metricsrc.New(metricsrc.Options{Backend: store.NewMemoryBackend()})
	a := &App{sources: src, rightSizing: eng}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cfg := &config.Config{}
	a.watchRightSizing(ctx, cfg)
	time.Sleep(100 * time.Millisecond)
	if n.Load() != 0 || a.rightSizingOn(cfg) {
		t.Fatalf("sampled while off: %d", n.Load())
	}
	if err := src.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the sampler to start", func() bool { return n.Load() > 0 })
	if err := src.SetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	// The sources read the store again within their snapshot time.
	waitFor(t, "the sampler to stop", func() bool {
		before := n.Load()
		time.Sleep(100 * time.Millisecond)
		return n.Load() == before
	})
	// The deployment's default is on, and the switch off wins over it.
	on := &config.Config{}
	on.Features.RightSizing = true
	if a.rightSizingOn(on) {
		t.Fatal("the switch must win over the deployment's default")
	}
}
