package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/ws"
)

type captureAudit struct{ evs []audit.Event }

func (c *captureAudit) Record(e audit.Event) { c.evs = append(c.evs, e) }

// The exec audit record names the container and the program as well as the pod.
func TestWSAuditorRecordsTarget(t *testing.T) {
	c := &captureAudit{}
	WSAuditor{Auditor: c}.Audit(context.Background(), ws.AuditEvent{
		Action: "exec.start", User: "alice", Resource: "pods/exec", Namespace: "team-a", Name: "web-1",
		Container: "app", Command: "/bin/sh", Cluster: "prod", SourceIP: "10.0.0.1", Outcome: "started",
	})
	if len(c.evs) != 1 {
		t.Fatalf("%d events", len(c.evs))
	}
	e := c.evs[0]
	if e.Namespace != "team-a" || e.Name != "web-1" || e.Detail != "cluster=prod container=app cmd=/bin/sh" {
		t.Fatalf("%+v", e)
	}
}

// streams-4 and streams-5: the end of a shell names its session, reason,
// duration and exit code, and a log read is its own action.
func TestWSAuditorShellEndAndLogRead(t *testing.T) {
	rec := &audit.Recorder{}
	a := WSAuditor{Auditor: rec}
	code := 130
	a.Audit(context.Background(), ws.AuditEvent{Action: "exec.end", User: "alice", Resource: "pods/exec", Namespace: "n", Name: "p",
		Container: "app", Command: "/bin/sh", Outcome: "idle_timeout", Reason: "idle_timeout", SessionID: "0123456789ab",
		Duration: 90 * time.Second, ExitCode: &code})
	a.Audit(context.Background(), ws.AuditEvent{Action: "logs", User: "alice", Resource: "pods/log", Namespace: "n", Name: "p",
		Container: "app", Outcome: "started", Previous: true})
	// Too long for the log's detail: the program and the container give way.
	long := strings.Repeat("c", 63)
	a.Audit(context.Background(), ws.AuditEvent{Action: "exec.end", Cluster: strings.Repeat("k", 40), Container: long,
		Command: strings.Repeat("x", 64), Outcome: "exited", Reason: "exited", SessionID: "0123456789ab", ExitCode: &code})
	ev := rec.Events()
	if len(ev) != 3 {
		t.Fatalf("%+v", ev)
	}
	if want := "container=app cmd=/bin/sh session=0123456789ab end=idle_timeout seconds=90 exit=130"; ev[0].Detail != want ||
		ev[0].Action != audit.ExecEnd || ev[0].Outcome != audit.Success {
		t.Errorf("shell end: %+v", ev[0])
	}
	if ev[1].Action != audit.LogRead || ev[1].Outcome != audit.Success || ev[1].Detail != "container=app previous=true" || ev[1].Resource != "pods/log" {
		t.Errorf("log read: %+v", ev[1])
	}
	if len(ev[2].Detail) > maxWSDetail || !strings.Contains(ev[2].Detail, "session=0123456789ab end=exited seconds=0 exit=130") {
		t.Errorf("long: %d %q", len(ev[2].Detail), ev[2].Detail)
	}
}
