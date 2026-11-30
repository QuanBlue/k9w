package app

import (
	"context"
	"testing"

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
