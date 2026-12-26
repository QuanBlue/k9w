// Command k9w is a keyboard-first Kubernetes web UI.
package main

import (
	"context"
	"fmt"
	"io"
	stdlog "log"
	"log/slog"
	"net"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/QuanBlue/k9w/internal/app"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/web"
	"k8s.io/klog/v2"
)

// Set by the Makefile with -ldflags -X.
var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

const usage = `k9w - k9s for the browser

Usage:
  k9w serve [flags]          run the web server (see 'k9w serve -h')
  k9w user <command> [...]   manage local accounts (see 'k9w user -h')
  k9w cluster <cmd> [...]    manage remote clusters (see 'k9w cluster -h')
  k9w settings show|reset    show or remove the settings saved in the admin console
                             (see 'k9w settings -h'; 'k9w serve --ignore-settings' skips them)
  k9w ai check [flags]       test the AI assistant providers (see 'k9w ai -h')
  k9w backup [flags]         write an encrypted backup of the whole state (see 'k9w backup -h')
  k9w restore --in FILE      replace the whole state with a backup (see 'k9w restore -h')
  k9w port-forward [flags]   local TCP port for a forward of the web UI (see 'k9w port-forward -h')
  k9w security-scan [flags]  scan the images in the cluster's scanner inventory
  k9w version                print version information
`

var (
	osExit   = os.Exit
	webBuilt = web.Built
)

func main() {
	osExit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "serve":
		return serve(args[1:], stdout, stderr)
	case "user":
		return userCommand(args[1:], stdin, stdout, stderr, os.Getenv, procContainerLog)
	case "cluster":
		return clusterCommand(args[1:], stdout, stderr, os.Getenv, procContainerLog)
	case "settings":
		return settingsCommand(args[1:], stdout, stderr, os.Getenv)
	case "ai":
		return aiCommand(args[1:], stdout, stderr, os.Getenv)
	case "backup":
		return backupCommand(args[1:], stdin, stdout, stderr, os.Getenv, procContainerLog)
	case "restore":
		return restoreCommand(args[1:], stdin, stdout, stderr, os.Getenv, procContainerLog)
	case "port-forward":
		return portForwardCommand(args[1:], stdin, stdout, stderr, os.Getenv)
	// Run by the pre-delete hook of the chart; not listed in the usage.
	case "uninstall-cleanup":
		return uninstallCommand(args[1:], stdout, stderr, os.Getenv)
	case "security-scan":
		return securityScanCommand(args[1:], stderr)
	case "version":
		fmt.Fprintf(stdout, "k9w %s (commit %s, built %s)\n", version, commit, date)
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "k9w: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

// serve runs the server. Audit lines go to stdout, everything else to stderr.
// A supervisor keeps it running across in-process restarts (settings changed in
// the admin console); see supervisor.go.
func serve(args []string, stdout, stderr io.Writer) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	stdlog.SetOutput(stdLogFilter{os.Stderr})
	return serveSupervisor(args, os.Getenv, stdout, stderr).run(ctx, stop)
}

// serveSupervisor is the supervisor of 'k9w serve', ready to run.
func serveSupervisor(args []string, getenv func(string) string, stdout, stderr io.Writer) *supervisor {
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	sup := newSupervisor(args, getenv, stderr, log, signedSettings(settingsStore(args, getenv), args, getenv, log), nil)
	if sup.store != nil {
		// A restore (ADR 0016) may bring other keys: the settings file is
		// then signed with the restored integrity key.
		sup.rekey = func() { signedSettings(sup.store, args, getenv, log) }
	}
	sup.build = func(ctx context.Context, cfg *config.Config, sup *supervisor) (*built, error) {
		return buildApp(ctx, cfg, sup, stdout, stderr)
	}
	return sup
}

// settingsStore returns the settings file of a local-mode server, or nil: no
// users file (dev and in-cluster mode) or --ignore-settings.
func settingsStore(args []string, getenv func(string) string) *settings.Store {
	if v, ok := flagValue(args, "ignore-settings"); ok {
		if b, err := strconv.ParseBool(v); err != nil || b {
			return nil
		}
	}
	uf, ok := flagValue(args, "users-file")
	if !ok {
		uf = getenv("K9W_USERS_FILE")
	}
	if uf = config.ExpandHome(uf, getenv); uf == "" {
		return nil
	}
	return settings.NewStore(settings.Path(uf))
}

// signedSettings makes st sign and verify settings.json with the integrity key
// in the keys file next to the users file (created here if missing, as the app
// would). If the keys cannot be read, the settings are not used at all: they
// can only loosen the flags, so ignoring them is the safe side, and the app
// reports the keys problem when it starts.
func signedSettings(st *settings.Store, args []string, getenv func(string) string, log *slog.Logger) *settings.Store {
	if st == nil {
		return nil
	}
	uf, ok := flagValue(args, "users-file")
	if !ok {
		uf = getenv("K9W_USERS_FILE")
	}
	uf = config.ExpandHome(uf, getenv)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	keys, err := store.LoadOrCreateKeys(ctx, store.NewFileBackend(store.DefaultKeysFile(uf)))
	if err != nil {
		log.Error("cannot read the integrity key; the settings file is not used", "err", err)
		return nil
	}
	st.SetIntegrity(keys.Integrity, keys.IntegrityPending)
	return st
}

// flagValue finds the last value of a flag in args, in any spelling the flag
// package accepts (-f=v, --f=v, -f v, and a bare boolean flag as "true").
func flagValue(args []string, name string) (string, bool) {
	var val string
	var found bool
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			break
		}
		if !strings.HasPrefix(a, "-") {
			continue
		}
		k, v, hasV := strings.Cut(strings.TrimPrefix(strings.TrimPrefix(a, "-"), "-"), "=")
		if k != name {
			continue
		}
		found = true
		switch {
		case hasV:
			val = v
		case name == "ignore-settings":
			val = "true"
		case i+1 < len(args):
			i++
			val = args[i]
		default:
			val = ""
		}
	}
	return val, found
}

// closeTimeout bounds closing an app after its requests drained (at most
// supervisor.exitTimeout): together 25 s, well under the 45 s of
// terminationGracePeriodSeconds in the chart, so that a stuck step is logged
// (App.CloseWithin) instead of the pod being killed without a word.
const closeTimeout = 15 * time.Second

// buildApp assembles one generation: the app and its http.Server. The log
// level may change with the settings, so the logger is made here.
func buildApp(ctx context.Context, cfg *config.Config, sup *supervisor, stdout, stderr io.Writer) (*built, error) {
	levelVar := new(slog.LevelVar)
	levelVar.Set(cfg.LogLevel)
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: levelVar}))
	// client-go logs through klog; keep its lines in the same JSON stream.
	klog.SetSlogLogger(log.With("component", "client-go"))
	applyMemoryLimit(log)

	deps := app.Deps{Logger: log, LogLevel: levelVar, Audit: stdout, Static: web.FS(), Built: web.Built(), Version: version}
	// A restore of the state makes the supervisor build the app again.
	deps.Reload = sup.Restart
	if sup.store != nil {
		deps.Supervisor = sup
	}
	a, err := app.New(ctx, cfg, deps)
	if err != nil {
		return nil, err
	}
	hs := a.Server.HTTPServer(ctx)
	// Poll the clusters (health, nodes, CPU and memory) while this generation runs.
	a.StartMonitor(ctx)
	return &built{
		srv: hs,
		stop: func(c context.Context) error {
			// The counts go out while the requests drain.
			go a.Flush()
			return a.Server.Shutdown(c, hs)
		},
		close: func() { a.CloseWithin(closeTimeout) },
		audit: a.Audit,
		announce: func(addr net.Addr) {
			announce(log, stderr, cfg, a, addr.String())
		},
	}, nil
}

// announce logs what the server is about to do, once it listens.
func announce(log *slog.Logger, stderr io.Writer, cfg *config.Config, a *app.App, listen string) {
	switch cfg.Mode {
	case config.ModeDev:
		features := "read-only"
		if risky := cfg.Features.Risky(); len(risky) > 0 {
			features = strings.Join(risky, ", ") + " (no step-up in dev mode)"
		}
		fmt.Fprintf(stderr, devBanner, cfg.AppURL(), a.Factory.Host(), features)
		log.Warn("dev mode: no login, requests use the local kubeconfig credentials", "listen", listen, "externalURL", cfg.AppURL())
	case config.ModeLocal:
		log.Info("local mode: local accounts, requests impersonate the logged-in user",
			"usersFile", a.UsersFile, "keysFile", a.KeysFile, "apiServer", a.Factory.Host(), "externalURL", cfg.AppURL())
	default:
		log.Info("in-cluster mode: accounts in Secret k9w-users, requests impersonate the logged-in user", "externalURL", cfg.AppURL())
	}
	if risky := cfg.Features.Risky(); len(risky) > 0 {
		stepUp := "each needs a two-factor step-up within 15 minutes"
		if cfg.Dev {
			stepUp = "dev mode: no step-up"
		}
		log.Warn("risky features enabled: "+strings.Join(risky, ", "), "stepUp", stepUp)
	} else {
		log.Info("read-only: no write actions, no shell, Secret values hidden")
	}
	warnPortForwardOrigin(log, cfg)
	if a.NoUsers {
		log.Warn("no user accounts exist yet; create one with 'k9w user add <name> --group <group>'")
	}
	if !webBuilt() {
		log.Warn("frontend not built; serving a placeholder page")
	}
	log.Info("k9w started", "version", version, "mode", string(cfg.Mode), "listen", listen)
	if !cfg.Dev {
		log.Info("protected namespaces", "namespaces", strings.Join(cfg.ProtectedNamespaces, ","))
	}
}

// warnPortForwardOrigin says at start that port forwards are served below k9w's
// own host name: a hostile application in a pod is then shown under it and can
// imitate the sign-in page. Dev mode has no sign-in to imitate.
func warnPortForwardOrigin(log *slog.Logger, cfg *config.Config) {
	if cfg.Features.PortForward && cfg.PortForwardOrigin == "" && cfg.Mode != config.ModeDev {
		log.Warn("port forwarding is on without --port-forward-origin: forwarded pages are served under k9w's own host name, so a hostile application can imitate the sign-in page; serve them from a separate origin (docs/deploy.md, port forwarding)")
	}
}

const devBanner = `
  ************************************************************
  *  WARNING: k9w is running in DEV MODE                      *
  *  - There is NO LOGIN. Every request acts with your local  *
  *    kubeconfig credentials.                                *
  *  - Bound to 127.0.0.1 only. Do not forward or expose it.  *
  ************************************************************
  URL:        %s
  API server: %s
  Features:   %s

`
