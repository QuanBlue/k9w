package app

import (
	"fmt"
	"io"
	"log/slog"
	"net/netip"
	"path/filepath"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/netguard"
)

// auditSinks is where the audit log goes: always the process's output, and
// optionally a file and a webhook.
type auditSinks struct {
	out io.Writer
	// path is the audit file the admin console reads (with several replicas
	// the name their files are derived from); empty: there is none.
	path string
	// ring keeps the latest events for the console of a cluster without a file.
	ring    *audit.Ring
	file    *audit.File
	webhook *audit.Webhook
}

// close sends what waits for the webhook (bounded) and closes the file. It is
// safe on nil.
func (s *auditSinks) close() {
	if s == nil {
		return
	}
	if s.webhook != nil {
		_ = s.webhook.Close()
	}
	if s.file != nil {
		_ = s.file.Close()
	}
}

// webhookNetPolicy is the address policy of the audit webhook (docs/security.md).
// Its URL comes from the operator, not from the admin console: private and
// loopback addresses are expected (a collector in the cluster, a sidecar).
// Link-local and cloud metadata addresses and k9w's own API server stay refused.
func webhookNetPolicy(own []netip.Addr) *netguard.Policy {
	return &netguard.Policy{AllowLoopback: true, Own: slices.Clone(own), AllowFlag: netguard.NoOption}
}

// newAuditSinks opens the sinks of the configuration. dataDir is the directory
// for k9w's own data (empty: none); its audit.jsonl is the audit file unless
// --audit-file names another.
func newAuditSinks(cfg *config.Config, stdout io.Writer, dataDir string, own []netip.Addr, log *slog.Logger, now func() time.Time) (*auditSinks, error) {
	inCluster := cfg.Mode == config.ModeInCluster
	s := &auditSinks{path: cfg.AuditFile}
	if s.path == "" && dataDir != "" {
		s.path = filepath.Join(dataDir, "audit.jsonl")
	}
	writers := []io.Writer{stdout}
	switch {
	case s.path != "":
		if dir := filepath.Dir(s.path); !isDir(dir) {
			return nil, fmt.Errorf("audit file: %s is not a directory", dir)
		}
		write := s.path
		if cfg.Shared() {
			// Every replica its own file: the volume may be shared.
			write = audit.ReplicaPath(s.path, cfg.ReplicaName)
		}
		if inCluster {
			// Pod names change with every rollout.
			if _, err := audit.PruneReplicas(s.path, write, now()); err != nil {
				log.Warn("audit: cannot remove the files of old replicas", "err", err)
			}
		}
		f, err := audit.OpenFile(write)
		if err != nil {
			return nil, fmt.Errorf("audit file: %w", err)
		}
		s.file = f
		writers = append(writers, f)
	case inCluster:
		// No audit file: the admin console shows the latest events of this pod
		// from memory; the full log is the pod's stdout.
		s.ring = audit.NewRing(audit.RingSize, now())
		writers = append(writers, s.ring)
	}
	if w := cfg.AuditWebhook; w.URL != "" {
		hook, err := audit.NewWebhook(audit.WebhookOptions{
			URL: w.URL, TokenFile: w.TokenFile, CAFile: w.CAFile, Policy: webhookNetPolicy(own), Logger: log,
		})
		if err != nil {
			s.close()
			return nil, fmt.Errorf("audit webhook: %w", err)
		}
		s.webhook = hook
		writers = append(writers, hook)
	}
	s.out = audit.Fanout(func(err error) {
		log.Error("audit: events cannot be written to one of the sinks", "err", err)
	}, writers...)
	return s, nil
}
