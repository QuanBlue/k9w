package ws

import (
	"context"
	"log/slog"
	"time"
)

// AuditEvent is one audit record of a WebSocket action. It never holds
// terminal data.
type AuditEvent struct {
	Action    string // "exec.start", "exec.end", "write.start", "debug.start", "debug.end", "logs", "list"
	User      string
	SourceIP  string
	Resource  string // "pods/exec", "pods/ephemeralcontainers", "pods/debug", "nodes/debug", "pods/log"
	Namespace string
	Name      string // pod (or node for node debug)
	Container string
	// Command is the program the shell runs (argv[0] only); empty for events
	// that have none.
	Command string
	// Cluster is the id of a remote cluster; empty for the primary one.
	Cluster string
	// Outcome: "started", "error", "unknown" (sent, no answer), "denied: <reason>", and for exec.end / debug.end
	// why the session ended (the Reason).
	Outcome  string
	ExitCode *int // set when the process ended by itself

	// SessionID pairs the records of one shell; Reason is why it ended and
	// Duration how long it was open. None of them on a refused request.
	SessionID string
	Reason    string
	Duration  time.Duration
	// Previous and Follow describe a log read.
	Previous, Follow bool

	// Op pairs the write.start of a debug session, recorded just before its
	// container or pod is made, with the debug.start that says how that went.
	Op string

	// Debug session fields (empty for logs and exec).
	Mode    string // "ephemeral", "copy", "node"
	Image   string
	Profile string
	Target  string // ephemeral targetContainerName
	Pod     string // created debug pod (copy/node)
	Node    string // node debug target node
	Cleanup string // "deleted", "kept", "failed", "ephemeral"

	// Detail is the ready "key=value" note of a terminal_file record (only
	// characters the audit log keeps, at most 160 bytes).
	Detail string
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
	if e.Op != "" {
		attrs = append(attrs, slog.String("op", e.Op))
	}
	if e.SessionID != "" {
		attrs = append(attrs, slog.String("session", e.SessionID))
	}
	if e.Reason != "" {
		attrs = append(attrs, slog.String("end", e.Reason), slog.Duration("duration", e.Duration))
	}
	if e.Mode != "" {
		attrs = append(attrs, slog.String("mode", e.Mode), slog.String("image", e.Image), slog.String("profile", e.Profile))
	}
	if e.Target != "" {
		attrs = append(attrs, slog.String("target", e.Target))
	}
	if e.Pod != "" {
		attrs = append(attrs, slog.String("pod", e.Pod))
	}
	if e.Node != "" {
		attrs = append(attrs, slog.String("node", e.Node))
	}
	if e.Cleanup != "" {
		attrs = append(attrs, slog.String("cleanup", e.Cleanup))
	}
	if e.Detail != "" {
		attrs = append(attrs, slog.String("detail", e.Detail))
	}
	a.Logger.LogAttrs(ctx, slog.LevelInfo, "audit", attrs...)
}
