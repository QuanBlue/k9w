package app

// Right-sizing (internal/rightsizing): where its hours are kept, what samples
// them and which Prometheus it asks.

import (
	"context"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

// rightSizingFile is the file of the samples in the data directory.
const rightSizingFile = "rightsizing.json"

// newRightSizing builds the engine, nil when the feature is off. In a cluster
// the hours are in the Secret k9w-rightsizing, which every replica writes;
// else in the data directory, or in memory without one. A Secret that cannot
// be read does not stop k9w: the samples then stay in memory.
func newRightSizing(ctx context.Context, cfg *config.Config, d Deps, factory *kube.Factory, dataDir string, now func() time.Time, log *slog.Logger) *rightsizing.Engine {
	if !cfg.Features.RightSizing {
		return nil
	}
	o := rightsizing.Options{
		Interval:  cfg.RightSizing.SampleInterval,
		Retention: time.Duration(cfg.RightSizing.RetentionDays) * 24 * time.Hour,
		Now:       now,
		Logger:    log,
		Sample:    sampleCluster(factory),
	}
	switch {
	case d.RightSizingBackend != nil:
		o.Backend, o.Limit = d.guard.wrap(d.RightSizingBackend), rightsizing.MaxStored
	case cfg.Mode == config.ModeInCluster && d.UsersBackend == nil:
		b, err := store.InClusterSecretBackend("", store.RightSizingSecretName)
		if err == nil {
			ctx, cancel := context.WithTimeout(ctx, startupTimeout)
			_, err = b.Load(ctx)
			cancel()
		}
		if err != nil {
			log.Warn("rightsizing: cannot read the Secret (the Helm chart creates it); the samples are kept in memory", "secret", store.RightSizingSecretName, "err", err)
			break
		}
		o.Backend, o.Limit = d.guard.wrap(b), rightsizing.MaxStored
	case cfg.Mode != config.ModeInCluster && !cfg.Dev && dataDir != "":
		o.Backend = d.guard.wrap(store.NewFileBackend(filepath.Join(dataDir, rightSizingFile)))
	}
	return rightsizing.New(o)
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

// promSource is the Prometheus of the assistant's configuration; none while
// the assistant is off.
func promSource(svc *ai.Service) func() rightsizing.Query {
	if svc == nil {
		return nil
	}
	return func() rightsizing.Query {
		q := svc.PromQuery()
		if q == nil {
			return nil
		}
		return func(ctx context.Context, expr string) ([]rightsizing.Sample, error) {
			values, err := q(ctx, expr)
			if err != nil {
				return nil, err
			}
			out := make([]rightsizing.Sample, len(values))
			for i, v := range values {
				out[i] = rightsizing.Sample{Labels: v.Labels, Value: v.Value}
			}
			return out, nil
		}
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
