// Command w9s is a keyboard-first Kubernetes web UI.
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
	"syscall"
	"time"

	"github.com/QuanBlue/w9s/internal/config"
	"github.com/QuanBlue/w9s/internal/kube"
	"github.com/QuanBlue/w9s/internal/server"
	"github.com/QuanBlue/w9s/internal/ws"
	"github.com/QuanBlue/w9s/web"
)

// Set by the Makefile with -ldflags -X.
var (
	version = "dev"
	commit  = "unknown"
	date    = "unknown"
)

const usage = `w9s - k9s for the browser

Usage:
  w9s serve [flags]   run the web server (see 'w9s serve -h')
  w9s version         print version information
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		fmt.Fprint(stderr, usage)
		return 2
	}
	switch args[0] {
	case "serve":
		return serve(args[1:], stderr)
	case "version":
		fmt.Fprintf(stdout, "w9s %s (commit %s, built %s)\n", version, commit, date)
		return 0
	case "help", "-h", "--help":
		fmt.Fprint(stdout, usage)
		return 0
	default:
		fmt.Fprintf(stderr, "w9s: unknown command %q\n\n%s", args[0], usage)
		return 2
	}
}

func serve(args []string, stderr io.Writer) int {
	cfg, err := config.Load(args, os.Getenv, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return 0
	}
	if err != nil {
		fmt.Fprintf(stderr, "w9s: %v\n", err)
		return 1
	}
	log := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: cfg.LogLevel}))
	applyMemoryLimit(log)

	factory, err := kube.NewDevFactory(cfg.Kubeconfig, cfg.Context, "w9s/"+version)
	if err != nil {
		fmt.Fprintf(stderr, "w9s: load kubeconfig: %v\n", err)
		return 1
	}

	hub := ws.NewHub(ws.ClientSource(factory), ws.HubOptions{Logger: log})
	defer hub.Close()
	srv, err := server.New(server.Options{
		Config: cfg, Kube: factory, Auth: server.DevAuth{}, Hub: hub,
		Static: web.FS(), Built: web.Built(), Logger: log,
	})
	if err != nil {
		fmt.Fprintf(stderr, "w9s: %v\n", err)
		return 1
	}

	ln, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		fmt.Fprintf(stderr, "w9s: %v\n", err)
		return 1
	}

	fmt.Fprintf(stderr, devBanner, cfg.Origin(), factory.Host())
	log.Warn("dev mode: no login, requests use the local kubeconfig credentials", "listen", ln.Addr().String(), "externalURL", cfg.Origin())
	if !web.Built() {
		log.Warn("frontend not built; serving a placeholder page")
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	hs := srv.HTTPServer(ctx)
	errc := make(chan error, 1)
	go func() { errc <- hs.Serve(ln) }()
	log.Info("w9s started", "version", version, "listen", ln.Addr().String())

	select {
	case err := <-errc:
		if !errors.Is(err, http.ErrServerClosed) {
			log.Error("server failed", "err", err)
			return 1
		}
	case <-ctx.Done():
	}
	log.Info("shutting down")
	sctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = hs.Shutdown(sctx)
	return 0
}

const devBanner = `
  ************************************************************
  *  WARNING: w9s is running in DEV MODE                      *
  *  - There is NO LOGIN. Every request acts with your local  *
  *    kubeconfig credentials.                                *
  *  - Bound to 127.0.0.1 only. Do not forward or expose it.  *
  ************************************************************
  URL:        %s
  API server: %s

`
