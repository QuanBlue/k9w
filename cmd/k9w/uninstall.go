package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/uninstall"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

var (
	uninstallInClusterConfig = rest.InClusterConfig
	uninstallRun             = uninstall.Run
)

// uninstallCommand is what the pre-delete hook of the chart runs: it removes
// the state Secrets and volume claims of the release. It works in a pod only,
// with that pod's ServiceAccount.
func uninstallCommand(args []string, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("uninstall-cleanup", flag.ContinueOnError)
	fs.SetOutput(stderr)
	namespace := fs.String("namespace", getenv("POD_NAMESPACE"), "the namespace of the release (env POD_NAMESPACE)")
	release := fs.String("release", "", "the name of the Helm release")
	secrets := fs.String("secrets", "", "the state Secrets to delete, comma-separated")
	claims := fs.String("claims", "", "the PersistentVolumeClaims to delete if this release created them, comma-separated")
	timeout := fs.Duration("timeout", 90*time.Second, "give up after this long")
	fs.Usage = func() {
		fmt.Fprint(stderr, "Usage: k9w uninstall-cleanup --release NAME --secrets a,b [--claims c,d]\n\n"+
			"Run by the pre-delete hook of the Helm chart: DELETES k9w's accounts, keys and every other\n"+
			"stored state of the release. Not for use by hand.\n\n")
		fs.PrintDefaults()
	}
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if *namespace == "" {
		*namespace, _ = store.InClusterNamespace()
	}
	if *release == "" || *secrets == "" || *namespace == "" || fs.NArg() > 0 {
		fs.Usage()
		return 2
	}
	log := slog.New(slog.NewJSONHandler(stdout, nil))
	cfg, err := uninstallInClusterConfig()
	if err != nil {
		log.Error("uninstall-cleanup runs in a pod only", "err", err)
		return 1
	}
	cs, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		log.Error("cannot reach the API server", "err", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	err = uninstallRun(ctx, cs, uninstall.Options{
		Namespace: *namespace, Release: *release, Secrets: splitNames(*secrets), Claims: splitNames(*claims), Log: log,
	})
	if err != nil {
		log.Error("cleanup failed", "err", err)
		return 1
	}
	return 0
}

func splitNames(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool { return r == ',' || r == ' ' })
}
