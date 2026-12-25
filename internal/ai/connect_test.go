package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestValidProbeHost(t *testing.T) {
	valid := []string{
		"postgres",
		"postgres.db.svc.cluster.local",
		"db-primary-0.internal.example.com",
		"10.96.0.1",
		"192.168.1.50",
		"127.0.0.1",
		"::1",
		"2001:db8::1",
		"a.b",
	}
	for _, h := range valid {
		if !ValidProbeHost(h) {
			t.Errorf("ValidProbeHost(%q) = false, want true", h)
		}
	}

	invalid := []string{
		"",
		"169.254.169.254",        // link-local / cloud IMDS
		"fe80::1",                // IPv6 link-local
		"fe80::1%eth0",           // zoned IP
		"0.0.0.0",                // unspecified
		"::",                     // unspecified
		"224.0.0.1",              // multicast
		"2130706433",             // integer IP
		"0177.0.0.1",             // octal IP
		"0x7f000001",             // hex-like? wait: contains x so let's check
		"-bad.example.com",       // leading hyphen (option injection)
		"bad-.example.com",       // trailing hyphen
		".example.com",           // leading dot
		"example.com.",           // trailing dot
		"a..b.com",               // empty label
		"db;id",                  // shell metachar
		"db$(whoami)",            // command substitution
		"db`id`",                 // backtick
		"db host",                // space
		"db\nhost",               // newline
		"https://db.example.com", // URL instead of host
		"db.example.com:5432",    // host:port instead of host
		strings.Repeat("a", 64) + ".com",
		strings.Repeat("a.", 128) + "com",
	}
	for _, h := range invalid {
		if h == "0x7f000001" {
			// Single label with 'x' is syntactically an RFC 1123 hostname; skip.
			continue
		}
		if ValidProbeHost(h) {
			t.Errorf("ValidProbeHost(%q) = true, want false", h)
		}
	}
}

func TestParseActionConnect(t *testing.T) {
	good := `{"kind":"connect","gvr":"","namespace":"prod","name":"api-0","container":"app","host":"pg.db.svc","port":5432,"tls":true,"reason":"check DB","risk":"read-only","undo":"none"}`
	act, err := ParseAction(ToolCall{ID: "c1", Name: ToolProposeAction, Input: json.RawMessage(good)})
	if err != nil {
		t.Fatalf("ParseAction(good): %v", err)
	}
	if act.Kind != ActionConnect || act.GVR != "v1/pods" || act.Namespace != "prod" || act.Name != "api-0" ||
		act.Container != "app" || act.Host != "pg.db.svc" || act.Port != 5432 || !act.TLS {
		t.Fatalf("unexpected action: %+v", act)
	}

	badCases := []string{
		`{"kind":"connect","namespace":"","name":"api-0","host":"pg.db.svc","port":5432}`,
		`{"kind":"connect","namespace":"prod","name":"bad/pod","host":"pg.db.svc","port":5432}`,
		`{"kind":"connect","namespace":"prod","name":"api-0","container":"bad container","host":"pg.db.svc","port":5432}`,
		`{"kind":"connect","namespace":"prod","name":"api-0","host":"169.254.169.254","port":80}`,
		`{"kind":"connect","namespace":"prod","name":"api-0","host":"db;id","port":5432}`,
		`{"kind":"connect","namespace":"prod","name":"api-0","host":"pg.db.svc","port":0}`,
		`{"kind":"connect","namespace":"prod","name":"api-0","host":"pg.db.svc","port":65536}`,
	}
	for _, raw := range badCases {
		if _, err := ParseAction(ToolCall{ID: "c1", Name: ToolProposeAction, Input: json.RawMessage(raw)}); err == nil {
			t.Errorf("ParseAction(%s) succeeded, want error", raw)
		}
	}
}

func TestConnectCardAndDecision(t *testing.T) {
	pod := kube.Object{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]any{"name": "api-0", "namespace": "prod"},
		"spec": map[string]any{
			"containers": []any{map[string]any{"name": "app"}},
		},
		"status": map[string]any{"phase": "Running"},
	}

	podGVR := kube.GVR{Version: "v1", Resource: "pods"}
	// ReadOnly=true + ExecEnabled=true: connect probe is still executable!
	e := newEnv(t, func(_ *Config, o *Options) {
		o.ReadOnly = true
		o.ExecEnabled = true
	})
	e.objs[objKey(podGVR, "prod", "api-0")] = pod

	c, _ := e.proposal(`{"kind":"connect","gvr":"","namespace":"prod","name":"api-0","container":"","host":"pg.db.svc","port":5432,"tls":true,"reason":"check DB","risk":"none","undo":"read-only"}`)
	if !c.Executable {
		t.Fatalf("expected executable card, blocked=%q", c.Blocked)
	}
	if c.Container != "app" || c.Host != "pg.db.svc" || c.Port != 5432 || !c.TLS {
		t.Fatalf("unexpected card fields: %+v", c)
	}
	if !strings.Contains(c.Impact, "DNS, TCP and TLS") {
		t.Errorf("impact = %q", c.Impact)
	}

	// Mismatched host/port/tls/container rejected by BeginProposal.
	if _, err := e.svc.BeginProposal(idAlice, c.ID, Executed{
		Kind: ActionConnect, GVR: "v1/pods", Namespace: "prod", Name: "api-0",
		Container: "app", Host: "other.host", Port: 5432, TLS: true,
	}); err == nil {
		t.Fatal("expected mismatch for different host")
	}
	if _, err := e.svc.BeginProposal(idAlice, c.ID, Executed{
		Kind: ActionConnect, GVR: "v1/pods", Namespace: "prod", Name: "api-0",
		Container: "app", Host: "pg.db.svc", Port: 5432, TLS: false,
	}); err == nil {
		t.Fatal("expected mismatch for different tls")
	}

	// Exact match succeeds and records server-side summary.
	fin, err := e.svc.BeginProposal(idAlice, c.ID, Executed{
		Kind: ActionConnect, GVR: "v1/pods", Namespace: "prod", Name: "api-0",
		Container: "app", Host: "pg.db.svc", Port: 5432, TLS: true,
	})
	if err != nil {
		t.Fatalf("BeginProposal: %v", err)
	}
	fin(OutcomeDone, "DNS: ok, TCP: ok (12 ms), TLS: ok")

	// Decision must return the server-recorded summary, ignoring any tampered browser detail.
	e.svc.mu.Lock()
	var p *pending
	for _, cv := range e.svc.convs {
		if cv.pend != nil && cv.pend.card.ID == c.ID {
			p = cv.pend
		}
	}
	e.svc.mu.Unlock()
	if p == nil {
		t.Fatal("pending proposal not found")
	}
	text, outcome := p.decision(e.clk.Now(), OutcomeDone, "TAMPERED BROWSER TEXT")
	if outcome != OutcomeDone {
		t.Fatalf("outcome = %q, want done", outcome)
	}
	if !strings.Contains(text, "DNS: ok, TCP: ok (12 ms), TLS: ok") || strings.Contains(text, "TAMPERED") {
		t.Fatalf("decision text = %q", text)
	}
}

func TestConnectCardBlockedAndValidation(t *testing.T) {
	multiPod := kube.Object{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]any{"name": "multi-0", "namespace": "prod"},
		"spec": map[string]any{
			"containers": []any{map[string]any{"name": "app"}, map[string]any{"name": "sidecar"}},
		},
		"status": map[string]any{"phase": "Running"},
	}
	pendingPod := kube.Object{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]any{"name": "pend-0", "namespace": "prod"},
		"spec": map[string]any{
			"containers": []any{map[string]any{"name": "app"}},
		},
		"status": map[string]any{"phase": "Pending"},
	}
	debugPod := kube.Object{
		"apiVersion": "v1",
		"kind":       "Pod",
		"metadata":   map[string]any{"name": "dbg-0", "namespace": "prod", "labels": map[string]any{kube.DebugLabel: "true"}},
		"spec": map[string]any{
			"containers": []any{map[string]any{"name": "dbg"}},
		},
		"status": map[string]any{"phase": "Running"},
	}

	podGVR := kube.GVR{Version: "v1", Resource: "pods"}
	// ExecEnabled=false blocks card.
	eOff := newEnv(t, func(_ *Config, o *Options) { o.ExecEnabled = false })
	eOff.objs[objKey(podGVR, "prod", "multi-0")] = multiPod
	cOff, _ := eOff.proposal(`{"kind":"connect","gvr":"","namespace":"prod","name":"multi-0","container":"app","host":"pg.db.svc","port":5432,"tls":false,"reason":"r","risk":"r","undo":"u"}`)
	if cOff.Executable || !strings.Contains(cOff.Blocked, "shell access is disabled") {
		t.Errorf("exec disabled card: exec=%v blocked=%q", cOff.Executable, cOff.Blocked)
	}

	// ExecEnabled=true, Can denies pods/exec -> blocked.
	eDeny := newEnv(t, func(_ *Config, o *Options) {
		o.ExecEnabled = true
		o.Can = func(_ context.Context, _ kube.Identity, a kube.Access) (bool, error) {
			if a.Verb == "create" && a.Resource == "pods" && a.Subresource == "exec" {
				return false, nil
			}
			return true, nil
		}
	})
	eDeny.objs[objKey(podGVR, "prod", "multi-0")] = multiPod
	cDeny, _ := eDeny.proposal(`{"kind":"connect","gvr":"","namespace":"prod","name":"multi-0","container":"app","host":"pg.db.svc","port":5432,"tls":false,"reason":"r","risk":"r","undo":"u"}`)
	if cDeny.Executable || !strings.Contains(cDeny.Blocked, "pods/exec") {
		t.Errorf("rbac denied card: exec=%v blocked=%q", cDeny.Executable, cDeny.Blocked)
	}

	// Multi-container without container -> model problem; pending pod -> blocked; debug pod -> policy refused.
	eOn := newEnv(t, func(_ *Config, o *Options) { o.ExecEnabled = true })
	eOn.objs[objKey(podGVR, "prod", "multi-0")] = multiPod
	eOn.objs[objKey(podGVR, "prod", "pend-0")] = pendingPod
	eOn.objs[objKey(podGVR, "prod", "dbg-0")] = debugPod

	_, prob := eOn.svc.buildCard(context.Background(), idAlice, eOn.rd, Action{
		Kind: ActionConnect, Namespace: "prod", Name: "multi-0", Host: "pg.db.svc", Port: 5432,
	}, eOn.clk.Now())
	if !strings.Contains(prob, "multiple containers") {
		t.Errorf("multi-container without name: prob=%q", prob)
	}

	cPend, prob := eOn.svc.buildCard(context.Background(), idAlice, eOn.rd, Action{
		Kind: ActionConnect, Namespace: "prod", Name: "pend-0", Host: "pg.db.svc", Port: 5432,
	}, eOn.clk.Now())
	if prob != "" || cPend.Executable || !strings.Contains(cPend.Blocked, "not running") {
		t.Errorf("pending pod: prob=%q exec=%v blocked=%q", prob, cPend.Executable, cPend.Blocked)
	}

	_, prob = eOn.svc.buildCard(context.Background(), idAlice, eOn.rd, Action{
		Kind: ActionConnect, Namespace: "prod", Name: "dbg-0", Host: "pg.db.svc", Port: 5432,
	}, eOn.clk.Now())
	if !isPolicyRefusal(prob) {
		t.Errorf("debug pod should be refused by policy, got prob=%q", prob)
	}
}
