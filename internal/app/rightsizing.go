package app

// Right-sizing (internal/rightsizing): where its hours are kept, what samples
// them and which Prometheus it asks.

import (
	"context"
	"log/slog"
	"path/filepath"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

// rightSizingFile is the file of the samples in the data directory.
const rightSizingFile = "rightsizing.json"

// newRightSizing builds the engine. It is built whether the feature is on or
// not: the switch of the admin console starts and stops its sampler at runtime
// (watchRightSizing), and it holds nothing and reads nothing until then. In a
// cluster the hours are in the Secret k9w-rightsizing, which every replica
// writes; else in the data directory, or in memory without one. A Secret that
// cannot be read does not stop k9w: the samples then stay in memory.
func newRightSizing(ctx context.Context, cfg *config.Config, d Deps, factory *kube.Factory, dataDir string, now func() time.Time, log *slog.Logger) *rightsizing.Engine {
	o := rightsizing.Options{
		Interval:  cfg.RightSizing.SampleInterval,
		Retention: time.Duration(cfg.RightSizing.RetentionDays) * 24 * time.Hour,
		Now:       now,
		Logger:    log,
		Sample:    sampleCluster(factory),
	}
	var open func() store.Backend
	switch {
	case d.RightSizingBackend != nil:
		o.Limit = rightsizing.MaxStored
		open = func() store.Backend { return d.guard.wrap(d.RightSizingBackend) }
	case cfg.Mode == config.ModeInCluster && d.UsersBackend == nil:
		o.Limit = rightsizing.MaxStored
		open = func() store.Backend {
			b, err := inClusterSecretBackend("", store.RightSizingSecretName)
			if err == nil {
				ctx, cancel := context.WithTimeout(ctx, startupTimeout)
				_, err = b.Load(ctx)
				cancel()
			}
			if err != nil {
				log.Warn("rightsizing: cannot read the Secret (the Helm chart creates it); the samples are kept in memory", "secret", store.RightSizingSecretName, "err", err)
				return store.NewMemoryBackend()
			}
			return d.guard.wrap(b)
		}
	case cfg.Mode != config.ModeInCluster && !cfg.Dev && dataDir != "":
		open = func() store.Backend {
			return d.guard.wrap(store.NewFileBackend(filepath.Join(dataDir, rightSizingFile)))
		}
	}
	if open != nil {
		o.Backend = &lazyBackend{open: open}
	}
	return rightsizing.New(o)
}

// lazyBackend opens its store at the first use: with right-sizing off, nothing
// is read.
type lazyBackend struct {
	open func() store.Backend
	once sync.Once
	b    store.Backend
}

func (l *lazyBackend) backend() store.Backend {
	l.once.Do(func() { l.b = l.open() })
	return l.b
}

func (l *lazyBackend) Load(ctx context.Context) (store.Snapshot, error) { return l.backend().Load(ctx) }

func (l *lazyBackend) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	return l.backend().Save(ctx, base, data)
}

// rightSizingOn is whether right-sizing is on for the primary cluster.
func (a *App) rightSizingOn(cfg *config.Config) bool {
	return a.rightSizingOnCluster(cfg, clusters.DefaultID)
}

// rightSizingOnCluster is whether right-sizing is enabled for cluster: the
// per-cluster web switch (or legacy default switch) over deployment default.
func (a *App) rightSizingOnCluster(cfg *config.Config, cluster string) bool {
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	if a.sources != nil {
		if on, set := a.sources.ClusterRightSizing(cluster); set {
			return on
		}
	}
	return cfg.Features.RightSizing
}

// rightSizingForCluster supplies the assistant's workload right-sizing tool per cluster.
func (a *App) rightSizingForCluster(cfg *config.Config) func(string) ai.RightSizingFunc {
	if a.rightSizing == nil {
		return nil
	}
	return func(cluster string) ai.RightSizingFunc {
		if cluster == "" {
			cluster = clusters.DefaultID
		}
		if !a.rightSizingOnCluster(cfg, cluster) {
			return nil
		}
		if cluster == clusters.DefaultID {
			return rightSizingText(a.rightSizing)
		}
		var q rightsizing.Query
		var scope string
		if a.sources != nil {
			q, scope = a.sources.Query(cluster)
		}
		if q == nil {
			return nil
		}
		return func(ctx context.Context, gvr kube.GVR, obj kube.Object) (string, error) {
			kind, _ := rightsizing.KindOf(gvr)
			u, err := a.rightSizing.UsageFrom(ctx, scope, q, rightsizing.DefaultPeriod)
			if err != nil {
				return "", err
			}
			return rightsizing.Describe(u.Source, rightsizing.Rows(kind.Name, obj, u)), nil
		}
	}
}

// rightSizingWatchEvery is how often the switch is read (a variable for the tests).
var rightSizingWatchEvery = 10 * time.Second

// watchRightSizing starts the sampler while right-sizing is on and stops it,
// freeing its memory, when it goes off. The stored hours stay: switching on
// again continues them. It checks every 10 s, which is how fast a change made
// on another replica applies.
func (a *App) watchRightSizing(ctx context.Context, cfg *config.Config) {
	if a.rightSizing == nil {
		return
	}
	var running bool
	apply := func() {
		on := a.rightSizingOn(cfg)
		switch {
		case on && !running:
			a.rightSizing.Start()
		case !on && running:
			a.rightSizing.Pause()
			if a.Server != nil {
				a.Server.DropRightSizing()
			}
		}
		running = on
	}
	apply()
	wctx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	every := rightSizingWatchEvery
	go func() {
		defer close(done)
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-wctx.Done():
				return
			case <-t.C:
				apply()
			}
		}
	}()
	a.stopRightSizing = func() {
		cancel()
		<-done
	}
}

// sampleCluster reads the usage of every workload container of the primary
// cluster with k9w's own account.
func sampleCluster(factory *kube.Factory) func(context.Context) ([]rightsizing.PodSample, error) {
	return func(ctx context.Context) ([]rightsizing.PodSample, error) {
		c, err := factory.Own()
		if err != nil {
			return nil, err
		}
		usage, err := c.ContainerMetrics(ctx)
		if err != nil {
			return nil, err
		}
		owners, err := c.PodWorkloads(ctx)
		if err != nil {
			return nil, err
		}
		out := make([]rightsizing.PodSample, 0, len(usage))
		for _, u := range usage {
			w, ok := owners[u.Namespace+"/"+u.Pod]
			if !ok {
				continue
			}
			out = append(out, rightsizing.PodSample{
				Key: rightsizing.Key{Namespace: u.Namespace, Kind: w.Kind, Name: w.Name, Container: u.Container},
				CPU: u.Usage.CPU, Mem: u.Usage.Mem,
			})
		}
		return out, nil
	}
}

// rightSizingText answers the assistant's tool from the engine.
func rightSizingText(e *rightsizing.Engine) func(context.Context, kube.GVR, kube.Object) (string, error) {
	if e == nil {
		return nil
	}
	return func(ctx context.Context, gvr kube.GVR, obj kube.Object) (string, error) {
		kind, _ := rightsizing.KindOf(gvr)
		u, err := e.Usage(ctx, rightsizing.DefaultPeriod)
		if err != nil {
			return "", err
		}
		return rightsizing.Describe(u.Source, rightsizing.Rows(kind.Name, obj, u)), nil
	}
}
