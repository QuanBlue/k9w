package app

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

// The state kept outside the process in a cluster, and what changes when
// several replicas serve (--replicas above 1): docs/decisions/0012 and 0015.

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

// centralStores are where the state lives that every replica shares and that
// survives a restart: Secrets of the release namespace in a cluster, whether
// one replica serves or several. A nil field is state this process keeps by
// itself: all of them outside a cluster, and what a feature that is off would
// need.
type centralStores struct {
	logins, activity, stats, aiUsage, forwards, challenges store.Backend
	// conv are the shards of the assistant's conversations (ADR 0014).
	conv []store.Backend
	// alerts is the state of the Telegram alerts.
	alerts store.Backend
	// settings is the live Admin overrides (Secret k9w-settings).
	settings store.Backend
}

// inCluster* open the pod's ServiceAccount / Secrets; vars so tests can stand
// in for a pod.
var (
	inClusterSecretBackend   = func(ns, name string) (store.Backend, error) { return store.InClusterSecretBackend(ns, name) }
	inClusterConvBackends    = store.InClusterConvBackends
	inClusterBackends        = func(ns string) (store.Backend, store.Backend, error) { return store.InClusterBackends(ns) }
	inClusterAIBackend       = func(ns string) (store.Backend, error) { return store.InClusterAIBackend(ns) }
	inClusterClustersBackend = func(ns string) (store.Backend, error) { return store.InClusterClustersBackend(ns) }
	inClusterConfig          = rest.InClusterConfig
	inClusterNamespace       = store.InClusterNamespace
)

// clusterMonitorInterval is the time between two checks of a cluster (0: the
// registry's default); a var so tests can watch a cluster come back quickly.
var clusterMonitorInterval time.Duration

// centralState returns them. They must be readable now: a replica that cannot
// reach the state of the others is not one that should serve.
func centralState(ctx context.Context, cfg *config.Config, d Deps) (c centralStores, err error) {
	if cfg.Mode != config.ModeInCluster {
		return c, nil
	}
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	for _, s := range []struct {
		name  string
		used  bool
		given store.Backend
		to    *store.Backend
	}{
		{store.LoginsSecretName, true, d.LoginsBackend, &c.logins},
		{store.ActivitySecretName, true, d.ActivityBackend, &c.activity},
		{store.StatsSecretName, true, d.StatsBackend, &c.stats},
		{store.AIUsageSecretName, cfg.Features.AI, d.AIUsageBackend, &c.aiUsage},
		{store.ForwardsSecretName, cfg.Features.PortForward, d.ForwardsBackend, &c.forwards},
		{store.ChallengesSecretName, true, d.ChallengesBackend, &c.challenges},
		{store.AlertsSecretName, true, d.AlertsBackend, &c.alerts},
	} {
		if !s.used {
			continue
		}
		b := s.given
		switch {
		case b != nil:
		case d.UsersBackend != nil:
			// Tests that give their own user store get in-memory ones.
			b = store.NewMemoryBackend()
		default:
			if b, err = inClusterSecretBackend("", s.name); err != nil {
				return c, fmt.Errorf("central state: Secret %s: %w", s.name, err)
			}
		}
		if _, err := b.Load(ctx); err != nil {
			return c, fmt.Errorf("central state: reading the Secret %s (the Helm chart creates it): %w", s.name, err)
		}
		*s.to = b
	}
	if c.settings, err = settingsState(ctx, d); err != nil {
		return c, err
	}
	// Optional port-forward coordination Secret when PortForward starts off:
	// allows enabling feature-port-forward live if the Secret exists.
	if cfg.Shared() && c.forwards == nil {
		b := d.ForwardsBackend
		if b == nil && d.UsersBackend == nil {
			if fb, ferr := inClusterSecretBackend("", store.ForwardsSecretName); ferr == nil {
				b = fb
			}
		}
		if b != nil {
			if _, lerr := b.Load(ctx); lerr == nil {
				c.forwards = b
			}
		}
	}
	if cfg.Features.AI {
		if c.conv, err = centralConv(ctx, d); err != nil {
			return c, err
		}
	}
	return c, nil
}

// centralConv returns the Secrets of the conversations, each readable now.
func centralConv(ctx context.Context, d Deps) ([]store.Backend, error) {
	shards := d.ConvBackends
	switch {
	case shards != nil:
	case d.UsersBackend != nil:
		return nil, nil
	default:
		b, err := inClusterConvBackends("")
		if err != nil {
			return nil, fmt.Errorf("central state: conversation Secrets: %w", err)
		}
		shards = b
	}
	for i, b := range shards {
		if _, err := b.Load(ctx); err != nil {
			return nil, fmt.Errorf("central state: reading the Secret %s%d (the Helm chart creates it): %w", store.ConvSecretPrefix, i, err)
		}
	}
	return shards, nil
}

// auth is the sign-in state the authentication keeps centrally; nil outside a
// cluster.
func (c centralStores) auth(cfg *config.Config) *auth.Shared {
	if c.logins == nil {
		return nil
	}
	return &auth.Shared{Replicas: max(cfg.Replicas, 1), Logins: c.logins, Activity: c.activity, Challenges: c.challenges}
}

// settingsState returns the store of the live Admin overrides, or nil when the
// chart is older than it: the Secret is missing, or the Role does not name it.
// The settings are then read-only in the console. Any other failure stops the
// start: the overrides may hold back what the deployment allows (read-only, no
// shells), and serving without them would undo that.
func settingsState(ctx context.Context, d Deps) (store.Backend, error) {
	b := d.SettingsBackend
	switch {
	case b != nil:
	case d.UsersBackend != nil:
		return store.NewMemoryBackend(), nil
	default:
		var err error
		if b, err = inClusterSecretBackend("", store.SettingsSecretName); err != nil {
			return nil, fmt.Errorf("central state: Secret %s: %w", store.SettingsSecretName, err)
		}
	}
	switch _, err := b.Load(ctx); {
	case err == nil:
		return b, nil
	case errors.Is(err, store.ErrNotFound), errors.Is(err, store.ErrForbidden):
		slog.Warn("settings: live Admin settings are not available; upgrade the Helm chart to use them", "secret", store.SettingsSecretName, "err", err)
		return nil, nil
	default:
		return nil, fmt.Errorf("central state: reading the Secret %s: %w", store.SettingsSecretName, err)
	}
}

// newStats is the statistics collector: its totals are in the central Secret in
// a cluster, else in stats.json in dir (memory without one). The file an
// earlier version kept on a cluster's data volume is added to the Secret once.
func newStats(ctx context.Context, central store.Backend, dir string, now func() time.Time, log *slog.Logger) (*stats.Collector, error) {
	if central == nil {
		return stats.New(dir, now, log)
	}
	c := stats.NewShared(central, now, log)
	if dir == "" {
		return c, nil
	}
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	added, err := c.Import(ctx, filepath.Join(dir, stats.FileName))
	if err != nil {
		return c, fmt.Errorf("stats: the statistics file of the data directory was not imported: %w", err)
	}
	if added {
		log.Info("stats: added the statistics file of the data directory to the central statistics", "secret", store.StatsSecretName)
	}
	return c, nil
}

// syncReplica reads the stores of the clusters, assistant settings, live
// runtime settings, and the files of --clusters-config every interval, so that what another replica saved applies
// here. It returns the function that stops it.
func syncReplica(interval time.Duration, log *slog.Logger, reg *clusters.Registry, admin *ai.Admin, rt *runtimeSettings, static func(context.Context) error) (stop func()) {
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
	if rt != nil {
		reloads = append(reloads, struct {
			what string
			run  func(context.Context) error
		}{"runtime settings", rt.Reload})
	}
	if static != nil {
		reloads = append(reloads, struct {
			what string
			run  func(context.Context) error
		}{"--clusters-config", static})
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
					log.Warn("replicas: cannot read the shared store or configuration again; what changed in it is not applied here", "store", r.what, "err", err)
				}
			}
		}
	}()
	return func() {
		cancel()
		<-done
	}
}
