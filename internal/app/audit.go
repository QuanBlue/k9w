package app

import (
	"context"
	"net/netip"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/ws"
)

// WSAuditor writes WebSocket audit events (exec start and end, feature
// denials) to the same audit log as the auth events.
type WSAuditor struct {
	Auditor audit.Auditor
	Now     func() time.Time
}

var _ ws.Auditor = WSAuditor{}

// Audit implements ws.Auditor. The container and exit code have no field in
// the audit format; the container and the program go into Detail, the exit
// code is dropped. Terminal data never reaches this point.
func (b WSAuditor) Audit(_ context.Context, e ws.AuditEvent) {
	if b.Auditor == nil {
		return
	}
	ev := audit.Event{User: e.User, Resource: e.Resource, Namespace: e.Namespace, Name: e.Name}
	// The target container and the program are part of what was run where.
	var detail []string
	if e.Cluster != "" {
		detail = append(detail, "cluster="+e.Cluster)
	}
	if e.Container != "" {
		detail = append(detail, "container="+e.Container)
	}
	if e.Command != "" {
		detail = append(detail, "cmd="+e.Command)
	}
	ev.Detail = strings.Join(detail, " ")
	if b.Now != nil {
		ev.Time = b.Now()
	}
	if ip, err := netip.ParseAddr(e.SourceIP); err == nil {
		ev.SourceIP = ip.Unmap()
	}
	switch e.Action {
	case "exec.start":
		ev.Action = audit.ExecStart
	case "exec.end":
		ev.Action = audit.ExecEnd
	}
	switch {
	case e.Outcome == "denied: feature_disabled":
		ev.Action, ev.Outcome = audit.FeatureDenied, audit.Denied
	case strings.HasPrefix(e.Outcome, "denied"):
		ev.Outcome = audit.Denied
	case e.Outcome == "started", e.Outcome == "exited", e.Outcome == "closed",
		e.Outcome == "disconnected", e.Outcome == "idle_timeout":
		ev.Outcome = audit.Success
	default:
		ev.Outcome = audit.Failure
	}
	b.Auditor.Record(ev)
}

// timedAuditor stamps events with the app clock (tests use a fake one).
type timedAuditor struct {
	a   audit.Auditor
	now func() time.Time
}

func (t timedAuditor) Record(e audit.Event) {
	if e.Time.IsZero() {
		e.Time = t.now()
	}
	t.a.Record(e)
}
