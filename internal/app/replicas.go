package app

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

// What changes when several replicas serve (--replicas above 1, in a cluster):
// docs/decisions/0012-replicas-and-audit-sink.md.

const (
	// replicaPoll is how often a replica reads the cluster and assistant
	// stores again.
	replicaPoll = 4 * time.Second
	// clustersMaxStale is how old a replica's view of who has access to the
	// clusters may become before only administrators get in.
	clustersMaxStale = 15 * time.Second
	// sharedRecheckFresh is shorter than a single replica's: a session ended on
	// another replica is learnt of late by itself, and the two add up.
	sharedRecheckFresh = time.Second
)

// sharedState is the state of the authentication that replicas share; nil with
// one replica. The stores must be readable now: a replica that cannot share is
// not one that should serve.
func sharedState(ctx context.Context, cfg *config.Config, d Deps) (*auth.Shared, error) {
	if !cfg.Shared() {
		return nil, nil
	}
	logins, activity := d.LoginsBackend, d.ActivityBackend
	if logins == nil && activity == nil {
		if d.UsersBackend != nil {
			// Tests that give their own user store get in-memory ones.
			logins, activity = store.NewMemoryBackend(), store.NewMemoryBackend()
		} else {
			l, a, err := store.InClusterSharedBackends("")
			if err != nil {
				return nil, fmt.Errorf("shared state of the replicas: %w", err)
			}
			logins, activity = l, a
		}
	}
	if logins == nil || activity == nil {
		return nil, fmt.Errorf("app: both shared backends must be given")
	}
	for name, b := range map[string]store.Backend{store.LoginsSecretName: logins, store.ActivitySecretName: activity} {
		if _, err := b.Load(ctx); err != nil {
			return nil, fmt.Errorf("shared state of the replicas: reading the Secret %s (the Helm chart creates it when replicaCount is above 1): %w", name, err)
		}
	}
	return &auth.Shared{Replicas: cfg.Replicas, Logins: logins, Activity: activity}, nil
}

// newStats is the statistics collector of the configuration: in a cluster the
// directory may hold the files of other replicas and of earlier pods.
func newStats(cfg *config.Config, dir string, now func() time.Time, log *slog.Logger) (*stats.Collector, error) {
	if cfg.Mode != config.ModeInCluster {
		return stats.New(dir, now, log)
	}
	replica := ""
	if cfg.Shared() {
		replica = cfg.ReplicaName
	}
	return stats.NewReplica(dir, replica, now, log)
}

// syncReplica reads the stores of the clusters and of the assistant settings
// every interval, so that what another replica saved applies here. It returns
// the function that stops it.
func syncReplica(interval time.Duration, log *slog.Logger, reg *clusters.Registry, admin *ai.Admin) (stop func()) {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	reloads := []struct {
		what string
		run  func(context.Context) error
	}{{"clusters", reg.Reload}}
	if admin != nil {
		reloads = append(reloads, struct {
			what string
			run  func(context.Context) error
		}{"assistant settings", admin.Reload})
	}
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		told := map[string]time.Time{}
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
			for _, r := range reloads {
				rctx, rcancel := context.WithTimeout(ctx, max(interval, 3*time.Second))
				err := r.run(rctx)
				rcancel()
				if err != nil && ctx.Err() == nil && time.Since(told[r.what]) >= time.Minute {
					told[r.what] = time.Now()
					log.Warn("replicas: cannot read the shared store again; changes of other replicas are not applied here", "store", r.what, "err", err)
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
