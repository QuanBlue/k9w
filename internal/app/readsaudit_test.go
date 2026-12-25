package app

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/ws"
)

func TestWSAuditorLists(t *testing.T) {
	rec := &audit.Recorder{}
	a := WSAuditor{Reads: audit.NewReads(rec, audit.ReadsAll, time.Now), Now: time.Now}
	for _, o := range []string{"started", "denied: rbac"} {
		a.Audit(context.Background(), ws.AuditEvent{Action: "list", User: "ann", SourceIP: "10.0.0.1", Resource: "v1/pods", Outcome: o})
	}
	ev := rec.Events()
	if len(ev) != 2 || ev[0].Outcome != audit.Success || ev[1].Outcome != audit.Denied || ev[1].Action != audit.ObjectRead ||
		ev[0].Detail != "cluster=default view=list" || ev[0].SourceIP.String() != "10.0.0.1" {
		t.Fatalf("%+v", ev)
	}
	WSAuditor{Auditor: rec}.Audit(context.Background(), ws.AuditEvent{Action: "list", Outcome: "started"})
	if len(rec.Events()) != 2 {
		t.Fatal("a list was written without Reads")
	}
}

// Reads reach stdout, not what the console keeps; without a webhook k9w says
// that nothing else holds them.
func TestReadsStayOutOfTheConsole(t *testing.T) {
	var out, logs bytes.Buffer
	s, err := newAuditSinks(&config.Config{Mode: config.ModeInCluster, AuditReads: audit.ReadsAll}, &out, "", nil, slog.New(slog.NewTextHandler(&logs, nil)), time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer s.close()
	l := audit.NewSplit(s.out, s.reads)
	l.Record(audit.Event{Action: audit.ObjectRead, Name: "r"})
	l.Record(audit.Event{Action: audit.WriteStart, Name: "w", Outcome: audit.Started})
	ev, _ := s.ring.Query(audit.Query{})
	if len(ev) != 1 || ev[0].Action != "write_start" || ev[0].Outcome != "started" || strings.Count(out.String(), "\n") != 2 {
		t.Fatalf("%+v\n%s", ev, out.String())
	}
	if !strings.Contains(logs.String(), "stdout only") {
		t.Errorf("no warning: %s", logs.String())
	}
}
