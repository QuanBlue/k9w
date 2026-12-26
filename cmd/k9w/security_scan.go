package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"syscall"

	"github.com/QuanBlue/k9w/internal/secscan/scanner"
	"github.com/QuanBlue/k9w/internal/store"
)

func securityScanCommand(args []string, stderr io.Writer) int {
	fs := flag.NewFlagSet("security-scan", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var opts scanner.Options
	fs.StringVar(&opts.TrivyPath, "trivy", "trivy", "path to the Trivy executable")
	fs.StringVar(&opts.CacheDir, "cache-dir", "", "directory for the Trivy cache")
	fs.StringVar(&opts.RegistryConfigDir, "registry-config-dir", "", "directory of mounted Docker config JSON files")
	fs.DurationVar(&opts.ImageTimeout, "image-timeout", scanner.DefaultImageTimeout, "time limit per image")
	fs.DurationVar(&opts.RunTimeout, "run-timeout", scanner.DefaultRunTimeout, "time limit for the whole run")
	if err := fs.Parse(args); err != nil {
		if err == flag.ErrHelp {
			return 0
		}
		return 2
	}
	if fs.NArg() != 0 || opts.TrivyPath == "" || opts.ImageTimeout <= 0 || opts.RunTimeout <= 0 {
		fmt.Fprintln(stderr, "k9w security-scan: expected flags only, a Trivy path, and positive timeouts")
		return 2
	}
	backend, err := store.InClusterSecretBackend(os.Getenv("POD_NAMESPACE"), store.SecurityImagesSecretName)
	if err == nil {
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		opts.Logger = slog.New(slog.NewTextHandler(stderr, nil))
		err = scanner.Run(ctx, backend, opts)
	}
	if err != nil {
		fmt.Fprintf(stderr, "k9w security-scan: %v\n", err)
		return 1
	}
	return 0
}
