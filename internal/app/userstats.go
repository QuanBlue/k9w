package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
)

// The stores of the statistics per user and of the event log. Both are newer
// than the state k9w cannot do without: when the chart does not have their
// Secrets yet, or its Role does not name them, k9w says so once and runs
// without them.

const upgradeForUserStats = "upgrade the Helm chart to use it"

// optionalSecrets opens Secrets of the release and reads each once.
func optionalSecrets(ctx context.Context, names ...string) ([]store.Backend, error) {
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	out := make([]store.Backend, 0, len(names))
	for _, n := range names {
		b, err := inClusterSecretBackend("", n)
		if err != nil {
			return nil, fmt.Errorf("Secret %s: %w", n, err)
		}
		out = append(out, b)
	}
	return out, readable(ctx, names, out)
}

func readable(ctx context.Context, names []string, bs []store.Backend) error {
	for i, b := range bs {
		if _, err := b.Load(ctx); err != nil {
			return fmt.Errorf("reading the Secret %s: %w", names[i], err)
		}
	}
	return nil
}

// trackUsers gives the collector the store of the counters per user: a file
// next to stats.json in local mode, memory without a directory.
func trackUsers(ctx context.Context, c *stats.Collector, cfg *config.Config, d Deps, dir string, log *slog.Logger) {
	b, kind := d.UserStatsBackend, stats.KindSecret
	var err error
	switch {
	case b != nil:
		err = readable(ctx, []string{store.UserStatsSecretName}, []store.Backend{b})
	case cfg.Mode == config.ModeInCluster && d.UsersBackend == nil:
		var bs []store.Backend
		if bs, err = optionalSecrets(ctx, store.UserStatsSecretName); err == nil {
			b = bs[0]
		}
	case cfg.Mode == config.ModeInCluster || dir == "":
		b, kind = store.NewMemoryBackend(), stats.KindMemory
	default:
		b, kind = stats.UserFile(dir), stats.KindFile
	}
	if err != nil {
		log.Warn("stats: no statistics per user; "+upgradeForUserStats, "err", err)
		return
	}
	c.TrackUsers(d.guard.wrap(b), kind)
}

// openEvents gives the event log its stores; without them, or without a key to
// seal the records with, it keeps nothing.
func (a *App) openEvents(ctx context.Context, cfg *config.Config, d Deps, log *slog.Logger) {
	shards, err := eventShards(ctx, cfg, d)
	if err == nil {
		err = a.events.Open(d.guard.wrapAll(shards), a.keys.Conv)
	}
	if err != nil {
		a.events.Disable()
		log.Warn("events: no event log; "+upgradeForUserStats, "err", err)
	}
}

func eventShards(ctx context.Context, cfg *config.Config, d Deps) ([]store.Backend, error) {
	switch {
	case d.EventsBackends != nil:
		return d.EventsBackends, readable(ctx, store.EventsSecretNames(), d.EventsBackends)
	case d.UsersBackend != nil:
		out := make([]store.Backend, store.EventsShards)
		for i := range out {
			out[i] = store.NewMemoryBackend()
		}
		return out, nil
	case cfg.Mode == config.ModeInCluster:
		return optionalSecrets(ctx, store.EventsSecretNames()...)
	}
	dir := filepath.Join(filepath.Dir(cfg.UsersFile), "events")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	out := make([]store.Backend, store.EventsShards)
	for i := range out {
		out[i] = store.NewFileBackend(filepath.Join(dir, "events-"+strconv.Itoa(i)+".json"))
	}
	return out, nil
}

// questionLevel is the level of the question log as the admin API reports it:
// the default without an assistant.
func (a *App) questionLevel() string {
	if a.ai == nil {
		return events.LevelRefused
	}
	return a.ai.QuestionLogLevel()
}
