package main

import (
	"context"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/signal"
	"syscall"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
)

// clusterCommand runs `k9w cluster ...`.
func clusterCommand(args []string, stdout, stderr io.Writer, getenv func(string) string, containerLog containerLogFunc) int {
	args, deps, done, err := clusterDeps(args, stderr, getenv, containerLog)
	if err != nil {
		fmt.Fprintf(stderr, "k9w cluster: %v\n", err)
		return 1
	}
	defer done()
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return clusters.RunCommand(ctx, args, stdout, stderr, deps)
}

// clusterDeps prepares the CLI like userDeps does: K9W_GROUPS and
// K9W_USERS_FILE are the variables the server reads; K9W_CLUSTER_ALLOW_CIDRS
// and K9W_CLUSTER_DENY_CIDRS give the same network policy as the server's. In a
// pod without --users-file the clusters are in the Secret k9w-clusters and the
// audit lines also go to the container log.
func clusterDeps(args []string, stderr io.Writer, getenv func(string) string, containerLog containerLogFunc) ([]string, clusters.CLIDeps, func(), error) {
	done := func() {}
	var deps clusters.CLIDeps
	if v := getenv("K9W_GROUPS"); v != "" {
		g, err := config.ParseGroups(v)
		if err != nil {
			return nil, deps, done, fmt.Errorf("K9W_GROUPS: %w", err)
		}
		deps.Groups = g
	}
	var err error
	if deps.Allow, err = config.ParseCIDRs(getenv("K9W_CLUSTER_ALLOW_CIDRS")); err != nil {
		return nil, deps, done, fmt.Errorf("K9W_CLUSTER_ALLOW_CIDRS: %w", err)
	}
	if deps.Deny, err = config.ParseCIDRs(getenv("K9W_CLUSTER_DENY_CIDRS")); err != nil {
		return nil, deps, done, fmt.Errorf("K9W_CLUSTER_DENY_CIDRS: %w", err)
	}
	if !hasUsersFile(args) {
		if f := getenv("K9W_USERS_FILE"); f != "" {
			args = append([]string{"--users-file", f}, args...)
		}
	}
	// The install name decides the user the connection test asks about: the server's own
	// (K9W_INSTALL_NAME, which the chart sets; else k9w's namespace in a pod, "local" outside).
	mode := config.ModeLocal
	if !hasUsersFile(args) && getenv("KUBERNETES_SERVICE_HOST") != "" {
		mode = config.ModeInCluster
	}
	if deps.Install, err = config.InstallName(getenv("K9W_INSTALL_NAME"), mode, getenv); err != nil {
		return nil, deps, done, fmt.Errorf("K9W_INSTALL_NAME: %w", err)
	}
	if !hasUsersFile(args) && getenv("KUBERNETES_SERVICE_HOST") != "" {
		// In a cluster k9w must not be pointed at its own API server.
		if ip, err := netip.ParseAddr(getenv("KUBERNETES_SERVICE_HOST")); err == nil {
			deps.Own = append(deps.Own, ip)
		}
		if !isHelp(args) {
			w := stderr
			if cl, err := containerLog(); err != nil {
				fmt.Fprintf(stderr, "k9w cluster: audit lines go to stderr only: %v\n", err)
			} else {
				done = func() { _ = cl.Close() }
				w = io.MultiWriter(stderr, cl)
			}
			deps.Auditor = audit.New(w)
		}
	}
	return args, deps, done, nil
}
