package pulses

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// TableLister lists Kubernetes resources as Tables; *kube.Client implements it.
type TableLister interface {
	ListTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error)
}

// ClusterTarget names one cluster to sample and provides its read-only client.
type ClusterTarget struct {
	ID     string
	Client func() (TableLister, error)
}

// SamplerOptions tunes background sampling. Zero values get sensible defaults.
type SamplerOptions struct {
	Interval   time.Duration // between passes (default 30s)
	Timeout    time.Duration // per cluster pass (default 15s)
	MaxBackoff time.Duration // longest skip after repeated failures (default 5m)
	Logger     *slog.Logger
}

func (o *SamplerOptions) defaults() {
	if o.Interval <= 0 {
		o.Interval = 30 * time.Second
	}
	if o.Timeout <= 0 {
		o.Timeout = 15 * time.Second
	}
	if o.MaxBackoff <= 0 {
		o.MaxBackoff = 5 * time.Minute
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
}

const sampleParallel = 4

// Sample lists every Pulses kind through c (read-only, paged and bounded) and
// returns a Snapshot. Kinds that fail (e.g. 403 Forbidden or 404 NotFound) are
// simply left unsampled without failing the rest.
func Sample(ctx context.Context, c TableLister) Snapshot {
	var snap Snapshot
	sem := make(chan struct{}, sampleParallel)
	var wg sync.WaitGroup
	for i := range Kinds {
		spec := Kinds[i]
		wg.Add(1)
		go func() {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			var kc KindCounts
			cont := ""
			for page := 0; page < spec.MaxPages; page++ {
				t, err := c.ListTable(ctx, spec.GVR, "", kube.Selectors{}, cont)
				if err != nil {
					return
				}
				accumulate(spec, t.Columns, t.Rows, &kc)
				if cont = t.Metadata.Continue; cont == "" {
					break
				}
			}
			snap.Counts[spec.Kind] = kc
			snap.Sampled[spec.Kind] = true
		}()
	}
	wg.Wait()
	return snap
}

// Start runs background sampling for every cluster returned by targets until
// ctx is cancelled. The first pass runs immediately so a fresh server has a
// sample ready right away.
func (s *Store) Start(ctx context.Context, targets func() []ClusterTarget, opt SamplerOptions) {
	opt.defaults()
	go s.runSampler(ctx, targets, opt)
}

func (s *Store) runSampler(ctx context.Context, targets func() []ClusterTarget, opt SamplerOptions) {
	type backoff struct {
		failures int
		until    time.Time
	}
	state := map[string]backoff{}

	pass := func() {
		now := s.now()
		list := targets()
		seen := make(map[string]bool, len(list))
		okSet := make([]bool, len(list))
		attempted := make([]bool, len(list))
		var wg sync.WaitGroup
		for i, t := range list {
			id := normCluster(t.ID)
			seen[id] = true
			if b := state[id]; !b.until.IsZero() && now.Before(b.until) {
				continue
			}
			attempted[i] = true
			wg.Add(1)
			go func(idx int, t ClusterTarget, id string) {
				defer wg.Done()
				c, err := t.Client()
				if err != nil {
					return
				}
				pctx, cancel := context.WithTimeout(ctx, opt.Timeout)
				snap := Sample(pctx, c)
				cancel()
				if ctx.Err() != nil {
					return
				}
				for _, ok := range snap.Sampled {
					if ok {
						s.RecordSnapshot(id, snap)
						okSet[idx] = true
						return
					}
				}
			}(i, t, id)
		}
		wg.Wait()
		for i, t := range list {
			if !attempted[i] {
				continue
			}
			id := normCluster(t.ID)
			if okSet[i] {
				delete(state, id)
				continue
			}
			b := state[id]
			b.failures++
			d := min(opt.Interval<<min(b.failures, 4), opt.MaxBackoff)
			b.until = now.Add(d)
			state[id] = b
		}
		for id := range state {
			if !seen[id] {
				delete(state, id)
			}
		}
	}

	pass()
	tk := time.NewTicker(opt.Interval)
	defer tk.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-tk.C:
			pass()
		}
	}
}
