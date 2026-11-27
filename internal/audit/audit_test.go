package audit

import (
	"bytes"
	"encoding/json"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestLoggerFormat(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf)
	l.now = func() time.Time { return time.Date(2026, 1, 2, 3, 4, 5, 6, time.FixedZone("x", 3600)) }
	l.Record(Event{User: "alice", SourceIP: netip.MustParseAddr("192.0.2.1"), Action: ExecStart, Resource: "v1/pods", Namespace: "default", Name: "web-0", Outcome: Success})
	l.Record(Event{})

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("%d lines", len(lines))
	}
	want := `{"time":"2026-01-02T02:04:05.000000006Z","user":"alice","sourceIP":"192.0.2.1","action":"exec_start","resource":"v1/pods","namespace":"default","name":"web-0","outcome":"success"}`
	if lines[0] != want {
		t.Fatalf("got  %s\nwant %s", lines[0], want)
	}
	var m map[string]string
	if err := json.Unmarshal([]byte(lines[1]), &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != 8 || m["action"] != "unknown" || m["outcome"] != "unknown" || m["sourceIP"] != "" {
		t.Fatalf("zero event: %v", m)
	}
}

func TestFreeTextIsConstrained(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf)
	// Things that look like secrets or log injection never reach the output.
	l.Record(Event{
		User:      "Hunter2 password!",
		Resource:  "v1/secrets\n{\"forged\":1}",
		Namespace: "ns with space",
		Name:      strings.Repeat("a", 300),
		Action:    Login, Outcome: Failure,
	})
	out := buf.String()
	if strings.Count(out, "\n") != 1 || strings.Contains(out, "Hunter2") || strings.Contains(out, "forged") || strings.Contains(out, "with space") {
		t.Fatalf("leaked: %s", out)
	}
	if strings.Count(out, "<invalid>") != 4 {
		t.Fatalf("not sanitized: %s", out)
	}
	buf.Reset()
	l.Record(Event{User: "bob.smith_1", Resource: "apps/v1/deployments", Namespace: "kube-system", Name: "system:node:x", Action: ObjectDelete, Outcome: Denied})
	if strings.Contains(buf.String(), "<invalid>") {
		t.Fatalf("valid names rejected: %s", buf.String())
	}
}

func TestConcurrentLinesDoNotInterleave(t *testing.T) {
	var buf bytes.Buffer
	l := New(&buf)
	var wg sync.WaitGroup
	for range 50 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			l.Record(Event{User: "alice", Action: StepUp, Outcome: Success})
		}()
	}
	wg.Wait()
	for _, line := range strings.Split(strings.TrimSpace(buf.String()), "\n") {
		if !json.Valid([]byte(line)) {
			t.Fatalf("bad line %q", line)
		}
	}
}

func TestNopAndRecorder(t *testing.T) {
	Nop{}.Record(Event{Action: Login})
	var r Recorder
	r.Record(Event{Action: Login, Outcome: Success})
	ev := r.Events()
	ev[0].User = "changed"
	if len(r.Events()) != 1 || r.Events()[0].User != "" || r.Events()[0].Action.String() != "login" {
		t.Fatal("recorder")
	}
}
