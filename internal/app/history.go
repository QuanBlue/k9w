package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/history"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/store"
)

// newHistory builds the object change history, or nil when it is off. Its
// documents are in the Secrets k9w-history-* in a cluster, in the history
// directory next to the users file in local mode, and in memory in dev mode.
// A store that cannot be used turns the history off, never the server.
func newHistory(ctx context.Context, cfg *config.Config, d Deps, f *kube.Factory, keys *store.Keys, log *slog.Logger, now func() time.Time) *history.Recorder {
	if !cfg.Features.History {
		return nil
	}
	shards, err := historyShards(ctx, cfg, d)
	if err != nil {
		log.Warn("object history is off: its store cannot be used", "err", err)
		cfg.Features.History = false
		return nil
	}
	for i := range shards {
		shards[i] = d.guard.wrap(shards[i])
	}
	// The key that seals the conversations is shared by the replicas; the
	// history derives keys of its own from it.
	var key []byte
	if keys != nil {
		key = keys.Conv
	}
	own := ""
	if cfg.Mode == config.ModeInCluster {
		own = config.OwnNamespace(os.Getenv)
	}
	policy := protect.ForConfig(cfg)
	return history.New(history.Options{
		Shards: shards, Key: key, Client: f.OwnClient,
		Own:       func(gvr kube.GVR, ns, name string) bool { return policy.Own(own, gvr, ns, name) },
		Retention: cfg.HistoryRetention, MaxVersions: cfg.HistoryMaxVersions,
		Logger: log, Now: now,
	})
}

func historyShards(ctx context.Context, cfg *config.Config, d Deps) ([]store.Backend, error) {
	if d.HistoryBackends != nil {
		return append([]store.Backend(nil), d.HistoryBackends...), nil
	}
	memory := func() []store.Backend {
		out := make([]store.Backend, store.HistoryShards)
		for i := range out {
			out[i] = store.NewMemoryBackend()
		}
		return out
	}
	switch {
	case d.UsersBackend != nil || cfg.Dev:
		return memory(), nil
	case cfg.Mode == config.ModeLocal:
		dir := filepath.Join(filepath.Dir(cfg.UsersFile), "history")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		out := make([]store.Backend, store.HistoryShards)
		for i := range out {
			out[i] = store.NewFileBackend(filepath.Join(dir, "history-"+strconv.Itoa(i)+".json"))
		}
		return out, nil
	}
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	var out []store.Backend
	for _, name := range store.HistorySecretNames() {
		b, err := store.InClusterSecretBackend("", name)
		if err != nil {
			return nil, err
		}
		if _, err := b.Load(ctx); err != nil {
			return nil, fmt.Errorf("reading the Secret %s (the Helm chart creates it): %w", name, err)
		}
		out = append(out, b)
	}
	return out, nil
}
