package app

import (
	"context"
	"log/slog"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/store"
)

// newPrefs returns the store of the accounts' UI preferences: the Secret
// k9w-prefs in a cluster, prefs.json next to the users file in local mode,
// nil in dev mode (no accounts: the browser keeps them). Every read goes to
// the store, so the replicas need no polling. A Secret that cannot be read
// does not stop the start, unlike the rest of the central state: the
// preferences are a convenience, and without the store each browser keeps
// its own (GET /api/me/prefs answers 501).
func newPrefs(ctx context.Context, cfg *config.Config, d Deps, log *slog.Logger, now func() time.Time) *prefs.Store {
	if cfg.Dev {
		return nil
	}
	b := d.PrefsBackend
	switch {
	case b != nil:
	case d.UsersBackend != nil:
		// Tests that give their own user store.
		b = store.NewMemoryBackend()
	case cfg.Mode == config.ModeInCluster:
		sb, err := store.InClusterSecretBackend("", store.PrefsSecretName)
		if err == nil {
			lctx, cancel := context.WithTimeout(ctx, startupTimeout)
			_, err = sb.Load(lctx)
			cancel()
		}
		if err != nil {
			log.Warn("preferences: cannot read the Secret (the Helm chart creates it); each browser keeps its own preferences", "secret", store.PrefsSecretName, "err", err)
			return nil
		}
		b = sb
	case cfg.UsersFile != "":
		b = store.NewFileBackend(store.DefaultPrefsFile(cfg.UsersFile))
	default:
		return nil
	}
	return prefs.New(d.guard.wrap(b), now)
}

// dropPrefs deletes the preferences of an account; a failure is logged.
func dropPrefs(ctx context.Context, p *prefs.Store, name string, log *slog.Logger) {
	if p == nil {
		return
	}
	if err := p.Delete(ctx, name); err != nil {
		log.Error("preferences: cannot delete the preferences of an account", "user", name, "err", err)
	}
}
