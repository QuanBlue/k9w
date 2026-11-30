package ws

import (
	"context"
	"log/slog"
)

// AuditEvent is one audit record of a WebSocket action. It never holds
// terminal data.
type AuditEvent struct {
	Action    string // "exec.start", "exec.end"
	User      string
	SourceIP  string
	Resource  string // "pods/exec"
	Namespace string
	Name      string // pod
	Container string
	// Command is the program the shell runs (argv[0] only); empty for events
	// that have none.
	Command string
	// Cluster is the id of a remote cluster; empty for the primary one.
	Cluster string
	// Outcome: "started", "exited", "closed", "disconnected", "idle_timeout",
	// "error", "denied: <reason>".
	Outcome  string
	ExitCode *int // set when Outcome is "exited"
}

// Auditor records audit events. The audit package replaces the default.
type Auditor interface {
	Audit(ctx context.Context, e AuditEvent)
}

// SlogAuditor writes audit events as structured log lines.
type SlogAuditor struct{ Logger *slog.Logger }

// Audit implements Auditor.
func (a SlogAuditor) Audit(ctx context.Context, e AuditEvent) {
	if a.Logger == nil {
		return
	}
	attrs := []slog.Attr{
		slog.String("action", e.Action), slog.String("user", e.User), slog.String("sourceIP", e.SourceIP),
		slog.String("resource", e.Resource), slog.String("namespace", e.Namespace), slog.String("name", e.Name),
		slog.String("container", e.Container), slog.String("command", e.Command), slog.String("outcome", e.Outcome),
	}
	if e.ExitCode != nil {
		attrs = append(attrs, slog.Int("exitCode", *e.ExitCode))
	}
	a.Logger.LogAttrs(ctx, slog.LevelInfo, "audit", attrs...)
}
