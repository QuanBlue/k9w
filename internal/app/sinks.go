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
	// reads takes the object_read lines: stdout and the webhook. The file and the
	// ring hold only so much, and reads would push the changes out of them.
	reads io.Writer
	// path is the audit file the admin console reads; empty: there is none.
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
// --audit-file names another. Several replicas keep no audit file: no one of
// them would have the whole log, which is their stdout and the webhook.
func newAuditSinks(cfg *config.Config, stdout io.Writer, dataDir string, own []netip.Addr, log *slog.Logger, now func() time.Time) (*auditSinks, error) {
	s := &auditSinks{}
	switch {
	case cfg.Shared():
		if dataDir != "" {
			log.Warn("audit: with several replicas no audit file is written to the data directory; keep the log from stdout or --audit-webhook-url")
		}
	case cfg.AuditFile != "":
		s.path = cfg.AuditFile
	case dataDir != "":
		s.path = filepath.Join(dataDir, "audit.jsonl")
	}
	writers, reads := []io.Writer{stdout}, []io.Writer{stdout}
	switch {
	case s.path != "":
		if dir := filepath.Dir(s.path); !isDir(dir) {
			return nil, fmt.Errorf("audit file: %s is not a directory", dir)
		}
		f, err := audit.OpenFile(s.path)
		if err != nil {
			return nil, fmt.Errorf("audit file: %w", err)
		}
		s.file = f
		writers = append(writers, f)
	case cfg.Mode == config.ModeInCluster:
		// No audit file: the admin console shows the latest events of this pod
		// from memory; the full log is stdout and the webhook.
		s.ring = audit.NewRing(audit.RingSize, now())
		writers = append(writers, s.ring)
	}
	if w := cfg.AuditWebhook; w.URL != "" {
		hook, err := audit.NewWebhook(audit.WebhookOptions{
			URL: w.URL, TokenFile: w.TokenFile, CAFile: w.CAFile,
			Format: w.Format, LokiTenant: w.LokiTenant, AllowHTTP: w.AllowHTTP, Policy: webhookNetPolicy(own), Logger: log,
		})
		if err != nil {
			s.close()
			return nil, fmt.Errorf("audit webhook: %w", err)
		}
		s.webhook = hook
		writers, reads = append(writers, hook), append(reads, hook.Reads())
	} else if cfg.AuditReads != audit.ReadsOff && cfg.AuditReads != "" {
		log.Warn("audit: reads are recorded on stdout only; without a log collector that keeps it they are lost with the pod", "audit-reads", cfg.AuditReads)
	}
	failed := func(err error) { log.Error("audit: events cannot be written to one of the sinks", "err", err) }
	s.out, s.reads = audit.Fanout(failed, writers...), audit.Fanout(failed, reads...)
	return s, nil
}
