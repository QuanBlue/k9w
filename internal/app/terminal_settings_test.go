package app

import (
	"context"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/ws"
)

func terminalBase(maxSessions int, fileMax int64) config.Config {
	ext, _ := url.Parse("https://k9w.example.com")
	return config.Config{
		ExternalURL: ext, Features: config.Features{ReadOnly: true, Exec: true},
		SessionIdle: config.DefaultSessionIdle, SessionMax: config.DefaultSessionAbsolute, ExecIdleTimeout: config.DefaultExecIdle, LogLevel: slog.LevelInfo,
		TerminalMaxSessions: maxSessions, TerminalFileMaxBytes: fileMax,
	}
}

// The two terminal settings edit live within their ranges and refuse the rest.
func TestTerminalSettingsLive(t *testing.T) {
	ctx := context.Background()
	base := terminalBase(config.DefaultTerminalMaxSessions, config.DefaultTerminalFileMaxBytes)
	rs := mustRuntimeSettings(t, store.NewMemoryBackend(), &base, new(slog.LevelVar), false, false, slog.New(slog.DiscardHandler))
	if rs.deploymentSet("terminal-max-sessions") || rs.deploymentSet("terminal-file-max-bytes") {
		t.Fatal("defaults are not set by the deployment")
	}
	for _, k := range []string{"terminal-max-sessions", "terminal-file-max-bytes"} {
		if ok, why := rs.canEditLive(k); !ok {
			t.Fatalf("%s not live: %s", k, why)
		}
		if key, ok := settings.Lookup(k); !ok || key.Group != settings.GroupFeatures {
			t.Fatalf("%s: %+v", k, key)
		}
	}
	for _, bad := range []map[string]string{
		{"terminal-max-sessions": "0"}, {"terminal-max-sessions": "33"}, {"terminal-max-sessions": "eight"}, {"terminal-max-sessions": "-1"},
		{"terminal-file-max-bytes": "1048575"}, {"terminal-file-max-bytes": "1073741825"}, {"terminal-file-max-bytes": "20MiB"}, {"terminal-file-max-bytes": "0"},
	} {
		for k, v := range bad {
			if _, err := rs.Update(ctx, map[string]*string{k: &v}); err == nil || !strings.Contains(err.Error(), "invalid_setting") {
				t.Fatalf("%s=%s: %v", k, v, err)
			}
		}
	}
	twelve, fifty := " 12 ", "52428800"
	if _, err := rs.Update(ctx, map[string]*string{"terminal-max-sessions": &twelve, "terminal-file-max-bytes": &fifty}); err != nil {
		t.Fatal(err)
	}
	if rs.TerminalMaxSessions() != 12 || rs.TerminalFileMaxBytes() != 50<<20 {
		t.Fatalf("live values %d %d", rs.TerminalMaxSessions(), rs.TerminalFileMaxBytes())
	}
	if ov := rs.Overrides(); ov["terminal-max-sessions"] != "12" || ov["terminal-file-max-bytes"] != "52428800" {
		t.Fatalf("overrides %v", ov)
	}
	// The bounds are accepted.
	one, hi := "1", "1073741824"
	if _, err := rs.Update(ctx, map[string]*string{"terminal-max-sessions": &one, "terminal-file-max-bytes": &hi}); err != nil {
		t.Fatal(err)
	}
	// A bad stored value is dropped at reload: the deployment's applies.
	storeRuntimeOverride(t, rs, map[string]string{"terminal-max-sessions": "99"})
	if rs.TerminalMaxSessions() != config.DefaultTerminalMaxSessions {
		t.Fatalf("stored bad value applied: %d", rs.TerminalMaxSessions())
	}
	// Removing the override goes back to the deployment's value.
	if _, err := rs.Update(ctx, map[string]*string{"terminal-file-max-bytes": nil}); err != nil {
		t.Fatal(err)
	}
	if rs.TerminalFileMaxBytes() != config.DefaultTerminalFileMaxBytes {
		t.Fatalf("reset: %d", rs.TerminalFileMaxBytes())
	}
}

// A value Helm sets is read-only in the console (409 helm_managed); its own
// value is nothing to change.
func TestTerminalSettingsHelmLock(t *testing.T) {
	ctx := context.Background()
	base := terminalBase(4, 10<<20)
	rs := mustRuntimeSettings(t, store.NewMemoryBackend(), &base, new(slog.LevelVar), false, false, slog.New(slog.DiscardHandler))
	if !rs.deploymentSet("terminal-max-sessions") || !rs.deploymentSet("terminal-file-max-bytes") {
		t.Fatal("Helm values other than the defaults are the deployment's")
	}
	six, twenty := "6", "20971520"
	if _, err := rs.Update(ctx, map[string]*string{"terminal-max-sessions": &six}); err == nil || !strings.Contains(err.Error(), "helm_managed") {
		t.Fatalf("Helm-set terminal-max-sessions changed: %v", err)
	}
	if _, err := rs.Update(ctx, map[string]*string{"terminal-file-max-bytes": &twenty}); err == nil || !strings.Contains(err.Error(), "helm_managed") {
		t.Fatalf("Helm-set terminal-file-max-bytes changed: %v", err)
	}
	four := "4"
	if _, err := rs.Update(ctx, map[string]*string{"terminal-max-sessions": &four}); err != errNothingToChange {
		t.Fatalf("Helm value: %v", err)
	}
	if rs.TerminalMaxSessions() != 4 || rs.TerminalFileMaxBytes() != 10<<20 {
		t.Fatalf("values %d %d", rs.TerminalMaxSessions(), rs.TerminalFileMaxBytes())
	}
}

func TestWSAuditorTerminalFile(t *testing.T) {
	rec := &audit.Recorder{}
	a := WSAuditor{Auditor: rec}
	detail := "dir=up path=/tmp/a size=3 container=app cluster=default"
	for _, o := range []string{"success", "denied: unknown_session", "failed"} {
		a.Audit(context.Background(), ws.AuditEvent{Action: "terminal_file", User: "alice", SourceIP: "10.0.0.1", Resource: "pods", Namespace: "ns", Name: "p", Outcome: o, Detail: detail})
	}
	evs := rec.Events()
	want := []audit.Outcome{audit.Success, audit.Denied, audit.Failure}
	for i, ev := range evs {
		if ev.Action != audit.TerminalFile || ev.Outcome != want[i] || ev.Detail != detail || ev.Resource != "pods" || ev.Name != "p" || ev.SourceIP.String() != "10.0.0.1" {
			t.Fatalf("event %d: %+v", i, ev)
		}
	}
}
