// Package app assembles k9w: Kubernetes client factory, user store and keys,
// authentication, audit log, WebSocket hub and HTTP server, for the mode in
// the configuration. It is the only package that knows both internal/auth
// and internal/server.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/server"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/ws"
)

// Deps are the optional inputs of New. Zero values select production
// behaviour for the configured mode.
type Deps struct {
	Logger  *slog.Logger
	Static  fs.FS
	Built   bool
	Version string
	// Audit receives the audit log (JSON lines). Default os.Stdout.
	Audit io.Writer

	// For tests: a ready factory and store backends instead of the ones the
	// mode implies, a clock, cheap password hashing and a short WebSocket
	// re-check interval.
	Factory         *kube.Factory
	UsersBackend    store.Backend
	KeysBackend     store.Backend
	Now             func() time.Time
	PasswordParams  auth.PasswordParams
	RecheckInterval time.Duration

	// For tests of the assistant: a configuration instead of the file named
	// by Config.AIConfig, and a model provider instead of the real adapters.
	AIConfig   *ai.Config
	AIProvider func(*ai.ProviderConfig) (ai.Provider, error)

	// Supervisor runs the app and restarts it with new settings (local mode).
	// Nil: the settings routes answer 501.
	Supervisor Supervisor
	// ClusterCheck replaces the kubeconfig reachability check of the settings
	// API, for tests.
	ClusterCheck func(context.Context, *config.Config) error
}

// App is an assembled server.
type App struct {
	Server  *server.Server
	Factory *kube.Factory
	// Auth is nil in dev mode.
	Auth *auth.Service
	// UsersFile and KeysFile are set in local mode.
	UsersFile, KeysFile string
	// NoUsers reports that the user store was empty at start.
	NoUsers bool
	// Audit records audit events to the same sinks as the app itself.
	Audit audit.Auditor

	users     *store.UserStore
	hub       *ws.Hub
	ai        *ai.Service // nil unless the assistant is on
	auditFile *audit.File
}

// Close stops the assistant's turns and the watches, and closes the audit file.
func (a *App) Close() {
	if a.ai != nil {
		a.ai.Close()
	}
	a.hub.Close()
	if a.auditFile != nil {
		_ = a.auditFile.Close()
	}
}

// startupTimeout bounds reading the stores at start.
const startupTimeout = 30 * time.Second

// New builds the application for cfg. Outside dev mode it always wires real
// authentication; there is no configuration that serves cluster data
// without either dev mode or a login.
func New(ctx context.Context, cfg *config.Config, d Deps) (*App, error) {
	if cfg == nil {
		return nil, errors.New("app: nil config")
	}
	log := d.Logger
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	if d.Audit == nil {
		d.Audit = os.Stdout
	}
	now := d.Now
	if now == nil {
		now = time.Now
	}
	factory := d.Factory
	if factory == nil {
		var err error
		if factory, err = newFactory(cfg, d.Version); err != nil {
			return nil, err
		}
	}
	// One writer for every audit line: auth events and WebSocket events.
	a := &App{Factory: factory}
	auditOut := d.Audit
	auditPath := ""
	if cfg.UsersFile != "" {
		// Local mode: keep the log next to the users file as well, for the
		// admin console. A missing directory is reported by the stores below.
		dir := filepath.Dir(cfg.UsersFile)
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			auditPath = filepath.Join(dir, "audit.jsonl")
			af, err := audit.OpenFile(auditPath)
			if err != nil {
				return nil, fmt.Errorf("audit file: %w", err)
			}
			a.auditFile = af
			auditOut = io.MultiWriter(d.Audit, af)
		}
	}
	auditLog := audit.New(auditOut)
	fail := func(err error) (*App, error) {
		if a.auditFile != nil {
			_ = a.auditFile.Close()
		}
		return nil, err
	}
	opts := server.Options{
		Config: cfg, Kube: factory, Static: d.Static, Built: d.Built, Logger: log, Version: d.Version,
		Auditor:           WSAuditor{Auditor: auditLog, Now: now},
		Audit:             timedAuditor{auditLog, now},
		WSRecheckInterval: d.RecheckInterval,
	}
	if cfg.Dev {
		da, err := server.NewDevAuth()
		if err != nil {
			return fail(err)
		}
		opts.Auth = da
	} else {
		svc, err := a.newAuthService(ctx, cfg, d, auditLog, log, now)
		if err != nil {
			return fail(err)
		}
		ad := NewAuth(svc, factory, log)
		a.Auth = svc
		opts.Auth = ad
		opts.AuthHandler = svc.Handler()
		adm := http.NewServeMux()
		adm.Handle("/api/admin/", svc.AdminHandler())
		if auditPath != "" {
			adm.Handle("GET /api/admin/audit", svc.AdminOnly(false, auditList(auditPath)))
			adm.Handle("GET /api/admin/audit/actions", svc.AdminOnly(false, auditActions))
		}
		if cfg.UsersFile != "" {
			(&settingsAPI{
				sup: d.Supervisor, cfg: cfg, users: a.users, svc: svc, audit: opts.Audit, now: now,
				version: d.Version, checkCluster: d.ClusterCheck,
			}).mount(adm)
		}
		opts.AdminHandler = adm
		opts.AuthMiddleware = ad.Middleware
		opts.WSRecheck = ad.Recheck
	}
	if cfg.Features.AI {
		svc, err := newAssistant(cfg, d, factory, opts.Audit, log, now)
		if err != nil {
			return fail(err)
		}
		a.ai = svc
		opts.AI = svc
	}
	a.hub = ws.NewHub(ws.ClientSource(factory), ws.HubOptions{Logger: log})
	opts.Hub = a.hub
	srv, err := server.New(opts)
	if err != nil {
		a.Close()
		return nil, err
	}
	a.Server = srv
	a.Audit = opts.Audit
	return a, nil
}

// newAssistant builds the assistant from its configuration. The assistant
// reads the cluster only through the read-only view of the user's own client.
// A configuration error stops the start; it names the file, never a key.
func newAssistant(cfg *config.Config, d Deps, factory *kube.Factory, al audit.Auditor, log *slog.Logger, now func() time.Time) (*ai.Service, error) {
	ac := d.AIConfig
	if ac == nil {
		var err error
		if ac, err = ai.LoadConfig(cfg.AIConfig, os.Getenv); err != nil {
			return nil, fmt.Errorf("assistant configuration %s: %w", cfg.AIConfig, err)
		}
	}
	svc, err := ai.NewService(ai.Options{
		Config: ac,
		Reader: func(id kube.Identity) (ai.Reader, error) {
			c, err := factory.For(id)
			if err != nil {
				return nil, err
			}
			return c.ReadOnly(), nil
		},
		ReadOnly:     cfg.Features.ReadOnly,
		SecretReveal: cfg.Features.SecretReveal,
		Audit:        al,
		Logger:       log,
		Now:          now,
		NewProvider:  d.AIProvider,
	})
	if err != nil {
		return nil, fmt.Errorf("assistant: %w", err)
	}
	ids, models := make([]string, 0, len(ac.Providers)), 0
	for _, p := range ac.Providers {
		ids = append(ids, p.ID)
		models += len(p.Models)
	}
	log.Info("assistant enabled: cluster data the user can read goes to these model providers", "providers", ids, "models", models)
	return svc, nil
}

func newFactory(cfg *config.Config, version string) (*kube.Factory, error) {
	ua := "k9w/" + version
	switch cfg.Mode {
	case config.ModeDev:
		return kube.NewDevFactory(cfg.Kubeconfig, cfg.Context, ua)
	case config.ModeLocal:
		return kube.NewKubeconfigFactory(cfg.Kubeconfig, cfg.Context, ua, cfg.Groups)
	case config.ModeInCluster:
		return kube.NewInClusterFactory(ua, cfg.Groups)
	}
	return nil, config.ErrNoMode
}

// backends returns the user and key stores for the mode.
func (a *App) backends(cfg *config.Config, d Deps) (users, keys store.Backend, err error) {
	if d.UsersBackend != nil || d.KeysBackend != nil {
		if d.UsersBackend == nil || d.KeysBackend == nil {
			return nil, nil, errors.New("app: both store backends must be given")
		}
		return d.UsersBackend, d.KeysBackend, nil
	}
	switch cfg.Mode {
	case config.ModeLocal:
		dir := filepath.Dir(cfg.UsersFile)
		if st, err := os.Stat(dir); err != nil || !st.IsDir() {
			return nil, nil, fmt.Errorf("users file %s: directory %s does not exist", cfg.UsersFile, dir)
		}
		a.UsersFile, a.KeysFile = cfg.UsersFile, store.DefaultKeysFile(cfg.UsersFile)
		if a.KeysFile == a.UsersFile {
			return nil, nil, fmt.Errorf("users file %s: cannot derive a separate keys file", cfg.UsersFile)
		}
		return store.NewFileBackend(a.UsersFile), store.NewFileBackend(a.KeysFile), nil
	case config.ModeInCluster:
		ub, kb, err := store.InClusterBackends("")
		if err != nil {
			return nil, nil, fmt.Errorf("in-cluster user store: %w", err)
		}
		return ub, kb, nil
	}
	return nil, nil, config.ErrNoMode
}

func (a *App) newAuthService(ctx context.Context, cfg *config.Config, d Deps, al audit.Auditor, log *slog.Logger, now func() time.Time) (*auth.Service, error) {
	ub, kb, err := a.backends(cfg, d)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	// Read the users once now, so a missing Secret, a bad file mode or a
	// corrupt record stops the start instead of failing every login.
	users := store.NewUserStore(ub)
	list, err := users.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("reading users: %w", err)
	}
	a.NoUsers = len(list) == 0
	a.users = users
	keys, err := store.LoadOrCreateKeys(ctx, kb)
	if err != nil {
		return nil, fmt.Errorf("loading keys: %w", err)
	}
	return auth.New(auth.Options{
		Users: users, Keys: keys, ExternalOrigin: cfg.Origin(), BasePath: cfg.BasePath,
		IdleTimeout: cfg.SessionIdle, AbsoluteTimeout: cfg.SessionMax,
		TOTPOptional:   !cfg.Require2FA,
		AllowedGroups:  cfg.Groups,
		TrustedProxies: cfg.TrustedProxies,
		Auditor:        al,
		Logger:         log,
		Now:            now,
		PasswordParams: d.PasswordParams,
	})
}
