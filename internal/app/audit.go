package app

import (
	"cmp"
	"context"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/ws"
)

// WSAuditor writes WebSocket audit events (exec start and end, feature
// denials) to the same audit log as the auth events.
type WSAuditor struct {
	Auditor audit.Auditor
	Now     func() time.Time
	// Reads takes the lists; nil records none.
	Reads *audit.Reads
}

var _ ws.Auditor = WSAuditor{}

// Audit implements ws.Auditor. The container, the program, the shell session
// and how it ended have no field in the audit format; they go into Detail.
// Terminal data and log lines never reach this point.
func (b WSAuditor) Audit(_ context.Context, e ws.AuditEvent) {
	if b.Auditor == nil && b.Reads == nil {
		return
	}
	ev := audit.Event{User: e.User, Resource: e.Resource, Namespace: e.Namespace, Name: e.Name, Detail: wsDetail(e), Cluster: e.Cluster}
	if b.Now != nil {
		ev.Time = b.Now()
	}
	if ip, err := netip.ParseAddr(e.SourceIP); err == nil {
		ev.SourceIP = ip.Unmap()
	}
	if e.Action == "terminal_file" {
		// The detail is built (and cleaned) by the ws package.
		ev.Action, ev.Detail = audit.TerminalFile, e.Detail
		switch {
		case e.Outcome == "success":
			ev.Outcome = audit.Success
		case strings.HasPrefix(e.Outcome, "denied"):
			ev.Outcome = audit.Denied
		default:
			ev.Outcome = audit.Failure
		}
		b.Auditor.Record(ev)
		return
	}
	if e.Action == "list" {
		ev.Outcome, ev.Detail = audit.Success, ""
		if strings.HasPrefix(e.Outcome, "denied") {
			ev.Outcome = audit.Denied
		}
		b.Reads.Record(audit.ReadEvent{User: e.User, Cluster: cmp.Or(e.Cluster, clusters.DefaultID), Event: ev, View: "list"})
		return
	}
	switch e.Action {
	case "write.start":
		ev.Action, ev.Outcome = audit.WriteStart, audit.Started
		b.Auditor.Record(ev)
		return
	case "exec.start":
		ev.Action = audit.ExecStart
	case "exec.end":
		ev.Action = audit.ExecEnd
	case "debug.start":
		ev.Action = audit.DebugStart
	case "debug.end":
		ev.Action = audit.DebugEnd
	case "logs":
		ev.Action = audit.LogRead
	}
	switch {
	case e.Outcome == "denied: feature_disabled":
		ev.Verb, _, _ = strings.Cut(e.Action, ".")
		ev.Action, ev.Outcome = audit.FeatureDenied, audit.Denied
	case strings.HasPrefix(e.Outcome, "denied"):
		ev.Outcome = audit.Denied
	case e.Outcome == "error":
		ev.Outcome = audit.Failure
	case e.Outcome == "unknown":
		ev.Outcome = audit.Unknown
	case wsOutcomes[e.Outcome]:
		ev.Outcome = audit.Success
	default:
		ev.Outcome = audit.Failure
	}
	b.Auditor.Record(ev)
}

// wsOutcomes are the outcomes of a stream that ran: it started, or it ended
// for one of these reasons.
var wsOutcomes = map[string]bool{
	"started": true, "exited": true, "closed": true, "disconnected": true, "idle_timeout": true,
	"max_lifetime": true, "access_removed": true, "access_unverified": true, "session_ended": true,
	"cluster_removed": true, "input_stalled": true, "feature_disabled": true,
}

// maxWSDetail is the longest detail the audit log keeps (internal/audit).
const maxWSDetail = 160

// sanitizeAuditVal keeps only characters audit.Logger accepts in a detail token
// (letters, digits, - _ . : /), replacing '@' (image digest) with ':' and
// bounding length so one long image ref never crowds out the rest of Detail.
func sanitizeAuditVal(s string, limit int) string {
	var b strings.Builder
	for i := 0; i < len(s) && b.Len() < limit; i++ {
		c := s[i]
		if c == '@' {
			b.WriteByte(':')
			continue
		}
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
			c == '-' || c == '_' || c == '.' || c == ':' || c == '/' {
			b.WriteByte(c)
		}
	}
	return b.String()
}

// wsDetail is the "key=value" note of a stream record. What pairs and ends a
// shell comes first to be kept: when the whole is too long for the audit log,
// target fields are trimmed from the end so session, end and cleanup stay.
func wsDetail(e ws.AuditEvent) string {
	var head, target, tail []string
	if e.Op != "" {
		head = append(head, "op="+e.Op)
	}
	if e.Action == "write.start" {
		// Only a debug session writes; the rest of it is in its debug_start.
		head = append(head, "action="+audit.DebugStart.String())
		e.Profile, e.Image, e.Command, e.Target, e.SessionID = "", "", "", "", ""
	}
	if e.Cluster != "" {
		head = append(head, "cluster="+sanitizeAuditVal(e.Cluster, 63))
	}
	if e.Mode != "" {
		head = append(head, "mode="+sanitizeAuditVal(e.Mode, 16))
	}
	if e.Profile != "" {
		head = append(head, "profile="+sanitizeAuditVal(e.Profile, 16))
	}
	if e.Pod != "" && e.Pod != e.Name {
		target = append(target, "pod="+sanitizeAuditVal(e.Pod, 63))
	}
	if e.Container != "" {
		target = append(target, "container="+sanitizeAuditVal(e.Container, 63))
	}
	if e.Target != "" {
		target = append(target, "target="+sanitizeAuditVal(e.Target, 63))
	}
	if e.Node != "" && e.Node != e.Name {
		target = append(target, "node="+sanitizeAuditVal(e.Node, 63))
	}
	if e.Image != "" {
		target = append(target, "image="+sanitizeAuditVal(e.Image, 64))
	}
	if e.Command != "" {
		target = append(target, "cmd="+sanitizeAuditVal(e.Command, 64))
	}
	if e.Previous {
		tail = append(tail, "previous=true")
	}
	if e.Follow {
		tail = append(tail, "follow=true")
	}
	if r, ok := strings.CutPrefix(e.Outcome, "denied: "); ok && r != "" && (e.Action == "debug.start" || e.Action == "debug.end") {
		tail = append(tail, "reason="+sanitizeAuditVal(r, 32))
	}
	if e.SessionID != "" {
		tail = append(tail, "session="+e.SessionID)
	}
	if e.Reason != "" {
		tail = append(tail, "end="+sanitizeAuditVal(e.Reason, 32))
		if e.SessionID != "" {
			tail = append(tail, "seconds="+strconv.FormatInt(int64(e.Duration.Round(time.Second)/time.Second), 10))
		}
	}
	if e.ExitCode != nil {
		tail = append(tail, "exit="+strconv.Itoa(*e.ExitCode))
	}
	if e.Cleanup != "" {
		tail = append(tail, "cleanup="+sanitizeAuditVal(e.Cleanup, 16))
	}
	for {
		d := strings.Join(slices.Concat(head, target, tail), " ")
		if len(d) <= maxWSDetail || len(target) == 0 {
			if len(d) > maxWSDetail {
				d = d[:maxWSDetail]
			}
			return d
		}
		target = target[:len(target)-1]
	}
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
