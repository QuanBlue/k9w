package app

import (
	"context"
	"net/netip"
	"slices"
	"strconv"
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

// Audit implements ws.Auditor. The container, the program, the shell session
// and how it ended have no field in the audit format; they go into Detail.
// Terminal data and log lines never reach this point.
func (b WSAuditor) Audit(_ context.Context, e ws.AuditEvent) {
	if b.Auditor == nil {
		return
	}
	ev := audit.Event{User: e.User, Resource: e.Resource, Namespace: e.Namespace, Name: e.Name, Detail: wsDetail(e)}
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
	case "logs":
		ev.Action = audit.LogRead
	}
	switch {
	case e.Outcome == "denied: feature_disabled":
		ev.Action, ev.Outcome = audit.FeatureDenied, audit.Denied
	case strings.HasPrefix(e.Outcome, "denied"):
		ev.Outcome = audit.Denied
	case e.Outcome == "error":
		ev.Outcome = audit.Failure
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
	"cluster_removed": true, "input_stalled": true,
}

// maxWSDetail is the longest detail the audit log keeps (internal/audit).
const maxWSDetail = 160

// wsDetail is the "key=value" note of a stream record. What pairs and ends a
// shell comes first to be kept: when the whole is too long for the audit log,
// the program and then the container are left out.
func wsDetail(e ws.AuditEvent) string {
	var head, target, tail []string
	if e.Cluster != "" {
		head = append(head, "cluster="+e.Cluster)
	}
	if e.Container != "" {
		target = append(target, "container="+e.Container)
	}
	if e.Command != "" {
		target = append(target, "cmd="+e.Command)
	}
	if e.Previous {
		tail = append(tail, "previous=true")
	}
	if e.Follow {
		tail = append(tail, "follow=true")
	}
	if e.SessionID != "" {
		tail = append(tail, "session="+e.SessionID)
	}
	if e.Reason != "" {
		tail = append(tail, "end="+e.Reason)
		if e.SessionID != "" {
			tail = append(tail, "seconds="+strconv.FormatInt(int64(e.Duration.Round(time.Second)/time.Second), 10))
		}
	}
	if e.ExitCode != nil {
		tail = append(tail, "exit="+strconv.Itoa(*e.ExitCode))
	}
	for {
		d := strings.Join(slices.Concat(head, target, tail), " ")
		if len(d) <= maxWSDetail || len(target) == 0 {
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
