// Command k9w is a keyboard-first Kubernetes web UI.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/QuanBlue/k9w/internal/app"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/server"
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
  k9w version                print version information
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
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
func serve(args []string, stdout, stderr io.Writer) int {
	cfg, err := config.Load(args, os.Getenv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "k9w: %v\n", err)
		return 1
	}
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	// client-go logs through klog; keep its lines in the same JSON stream.
	klog.SetSlogLogger(log.With("component", "client-go"))
	applyMemoryLimit(log)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	a, err := app.New(ctx, cfg, app.Deps{
		Logger: log, Audit: stdout, Static: web.FS(), Built: web.Built(), Version: version,
	})
	if err != nil {
		fmt.Fprintf(stderr, "k9w: %s mode: %v\n", cfg.Mode, err)
		return 1
	}
	defer a.Close()

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		fmt.Fprintf(stderr, "k9w: %v\n", err)
		return 1
	}

	switch cfg.Mode {
	case config.ModeDev:
		features := "read-only"
		if risky := cfg.Features.Risky(); len(risky) > 0 {
			features = strings.Join(risky, ", ") + " (no step-up in dev mode)"
		}
		fmt.Fprintf(stderr, devBanner, cfg.AppURL(), a.Factory.Host(), features)
		log.Warn("dev mode: no login, requests use the local kubeconfig credentials", "listen", ln.Addr().String(), "externalURL", cfg.AppURL())
	case config.ModeLocal:
		log.Info("local mode: local accounts, requests impersonate the logged-in user",
			"usersFile", a.UsersFile, "keysFile", a.KeysFile, "apiServer", a.Factory.Host(), "externalURL", cfg.AppURL())
	default:
		log.Info("in-cluster mode: accounts in Secret k9w-users, requests impersonate the logged-in user", "externalURL", cfg.AppURL())
	}
	if risky := cfg.Features.Risky(); len(risky) > 0 {
		stepUp := "each needs a TOTP step-up within 15 minutes"
		if cfg.Dev {
			stepUp = "dev mode: no step-up"
		}
		log.Warn("risky features enabled: "+strings.Join(risky, ", "), "stepUp", stepUp)
	} else {
		log.Info("read-only: no write actions, no shell, Secret values hidden")
	}
	if a.NoUsers {
		log.Warn("no user accounts exist yet; create one with 'k9w user add <name> --group <group>'")
	}
	if !web.Built() {
		log.Warn("frontend not built; serving a placeholder page")
	}

	hs := a.Server.HTTPServer(ctx)
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(ln) }()
	log.Info("k9w started", "version", version, "mode", string(cfg.Mode), "listen", ln.Addr().String())

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "err", err)
			return 1
		}
	case <-ctx.Done():
	}
	log.Info("shutting down")
	stop() // a second signal ends the process at once
	sctx, cancel := context.WithTimeout(context.Background(), server.ShutdownTimeout)
	defer cancel()
	if err := a.Server.Shutdown(sctx, hs); err != nil {
		log.Warn("shutdown did not finish; some audit lines may be missing", "err", err)
	}
	return 0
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
