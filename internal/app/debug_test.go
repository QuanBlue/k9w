package app

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/ws"
)

func TestRuntimeSettingsDebug(t *testing.T) {
	ctx := context.Background()
	extURL, _ := url.Parse("https://k9w.example.com")
	base := config.Config{
		ExternalURL:     extURL,
		Features:        config.Features{ReadOnly: true, Exec: true},
		Debug:           config.DefaultDebug(),
		SessionIdle:     30 * time.Minute,
		SessionMax:      8 * time.Hour,
		ExecIdleTimeout: 15 * time.Minute,
		LogLevel:        slog.LevelInfo,
	}
	rs := mustRuntimeSettings(t, store.NewMemoryBackend(), &base, new(slog.LevelVar), false, false, slog.New(slog.DiscardHandler))

	var onDebugCalls int
	var lastOld, lastNew config.Debug
	rs.SetOnDebug(func(old, cur config.Debug) {
		onDebugCalls++
		lastOld, lastNew = old, cur
	})

	// All 7 debug settings are exposed under group "debug" and live-editable.
	rows := (&settingsAPI{cfg: &base, runtime: rs}).rows(nil)
	found := map[string]bool{}
	for _, r := range rows {
		if r.Group == settings.GroupDebug {
			found[r.Key] = true
			if r.ReadOnly {
				t.Errorf("debug setting %q should be live-editable (ReadOnly=false), got reason=%q", r.Key, r.ReadOnlyReason)
			}
		}
	}
	for _, k := range []string{
		"feature-debug", "debug-images", "debug-custom-images",
		"debug-sysadmin-profile", "debug-node-enabled", "debug-node-namespace", "debug-pod-ttl",
	} {
		if !found[k] {
			t.Errorf("missing debug setting %q in admin settings rows", k)
		}
	}

	strPtr := func(s string) *string { return &s }

	// Valid live update of all 7 settings.
	if _, err := rs.Update(ctx, map[string]*string{
		"feature-debug":          strPtr("true"),
		"debug-images":           strPtr("busybox:1.36,alpine:3.21"),
		"debug-custom-images":    strPtr("true"),
		"debug-sysadmin-profile": strPtr("true"),
		"debug-node-enabled":     strPtr("true"),
		"debug-node-namespace":   strPtr("ops"),
		"debug-pod-ttl":          strPtr("30m"),
	}); err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if !rs.Features().Debug {
		t.Fatal("feature-debug did not flip to true")
	}
	got := rs.Debug()
	if !slices.Equal(got.Images, []string{"busybox:1.36", "alpine:3.21"}) ||
		!got.CustomImages || !got.SysadminProfile || !got.NodeEnabled ||
		got.NodeNamespace != "ops" || got.PodTTL != 30*time.Minute {
		t.Fatalf("Debug() = %+v", got)
	}
	if onDebugCalls != 1 || lastOld.NodeEnabled || !lastNew.NodeEnabled {
		t.Fatalf("onDebugCalls=%d old=%+v new=%+v", onDebugCalls, lastOld, lastNew)
	}

	// Exact TTL bounds: 5m and 24h succeed; 4m59s and 24h1s fail.
	for _, okTTL := range []string{"5m", "24h", "30m"} {
		if _, err := rs.Update(ctx, map[string]*string{"debug-pod-ttl": strPtr(okTTL)}); err != nil {
			t.Fatalf("ttl %s: unexpected error: %v", okTTL, err)
		}
	}

	// Validation refusals leave live settings unchanged.
	for name, patch := range map[string]map[string]*string{
		"bad image":     {"debug-images": strPtr("NOT A VALID IMAGE")},
		"ttl too small": {"debug-pod-ttl": strPtr("4m59s")},
		"ttl too large": {"debug-pod-ttl": strPtr("24h1s")},
		"bad ttl":       {"debug-pod-ttl": strPtr("soon")},
		"bad namespace": {"debug-node-namespace": strPtr("Bad_NS")},
		"bad bool":      {"debug-node-enabled": strPtr("maybe")},
	} {
		if _, err := rs.Update(ctx, patch); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if rs.Debug().NodeNamespace != "ops" || rs.Debug().PodTTL != 30*time.Minute {
		t.Fatalf("failed updates mutated state: %+v", rs.Debug())
	}

	// Resetting to nil reverts to deployment defaults.
	if _, err := rs.Update(ctx, map[string]*string{
		"feature-debug":        nil,
		"debug-node-enabled":   nil,
		"debug-node-namespace": nil,
		"debug-pod-ttl":        nil,
	}); err != nil {
		t.Fatalf("reset failed: %v", err)
	}
	if rs.Features().Debug || rs.Debug().NodeEnabled || rs.Debug().NodeNamespace != "default" || rs.Debug().PodTTL != time.Hour {
		t.Fatalf("reset did not restore defaults: feat=%+v dbg=%+v", rs.Features(), rs.Debug())
	}

	// GET /api/admin/settings returns the debug group over HTTP.
	api := &settingsAPI{cfg: &base, runtime: rs}
	rec := httptest.NewRecorder()
	api.get(rec, httptest.NewRequest(http.MethodGet, "/api/admin/settings", nil), auth.Session{Username: "root"})
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/settings = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Settings []settingRow `json:"settings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	var dbgCount int
	for _, r := range payload.Settings {
		if r.Group == settings.GroupDebug {
			dbgCount++
		}
	}
	if dbgCount != 7 {
		t.Fatalf("HTTP /api/admin/settings returned %d debug rows, want 7", dbgCount)
	}
}

func TestWSAuditorDebugAndStats(t *testing.T) {
	var buf bytes.Buffer
	now := time.Now().UTC().Truncate(time.Second)
	logger := audit.New(&buf)
	coll, err := stats.New("", func() time.Time { return now }, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	a := WSAuditor{Auditor: coll.Tee(logger)}

	digest := "sha256:" + strings.Repeat("a", 64)
	a.Audit(context.Background(), ws.AuditEvent{
		Action: "debug.start", User: "alice", SourceIP: "10.0.0.1",
		Resource: "pods/ephemeralcontainers", Namespace: "prod", Name: "web-0",
		Cluster: "eu", Mode: "ephemeral", Profile: "netadmin",
		Image: "busybox@" + digest, Target: "app", Container: "debugger-ab12c",
		SessionID: "0123456789ab", Outcome: "started",
	})
	code := 0
	a.Audit(context.Background(), ws.AuditEvent{
		Action: "debug.end", User: "alice", SourceIP: "10.0.0.1",
		Resource: "pods/ephemeralcontainers", Namespace: "prod", Name: "web-0",
		Cluster: "eu", Mode: "ephemeral", Profile: "netadmin",
		Container: "debugger-ab12c", Cleanup: "ephemeral",
		SessionID: "0123456789ab", Reason: "exited", Duration: 12 * time.Second,
		ExitCode: &code, Outcome: "exited",
	})
	a.Audit(context.Background(), ws.AuditEvent{
		Action: "debug.start", User: "alice", SourceIP: "10.0.0.1",
		Resource: "nodes/debug", Namespace: "default", Name: "node-1",
		Mode: "node", Profile: "sysadmin", Image: "evil:1", Node: "node-1",
		Outcome: "denied: image_not_allowed",
	})

	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 3 {
		t.Fatalf("got %d audit lines: %s", len(lines), buf.String())
	}
	var entries []audit.Entry
	for _, line := range lines {
		var e audit.Entry
		if err := json.Unmarshal([]byte(line), &e); err != nil {
			t.Fatalf("unmarshal %s: %v", line, err)
		}
		if e.Detail == "<invalid>" || len(e.Detail) > 160 {
			t.Fatalf("invalid or overlong audit detail: %+v", e)
		}
		entries = append(entries, e)
	}
	if entries[0].Action != audit.DebugStart.String() || entries[0].Outcome != audit.Success.String() ||
		!strings.Contains(entries[0].Detail, "mode=ephemeral") || !strings.Contains(entries[0].Detail, "profile=netadmin") ||
		!strings.Contains(entries[0].Detail, "session=0123456789ab") {
		t.Fatalf("start entry = %+v", entries[0])
	}
	if entries[1].Action != audit.DebugEnd.String() || entries[1].Outcome != audit.Success.String() ||
		!strings.Contains(entries[1].Detail, "cleanup=ephemeral") || !strings.Contains(entries[1].Detail, "exit=0") {
		t.Fatalf("end entry = %+v", entries[1])
	}
	if entries[2].Action != audit.DebugStart.String() || entries[2].Outcome != audit.Denied.String() ||
		!strings.Contains(entries[2].Detail, "reason=image_not_allowed") {
		t.Fatalf("denied entry = %+v", entries[2])
	}

	// Stats collector counts debug_start in Actions, keeps debug_end quiet, and counts refusal in Refused.
	snap, err := coll.Snapshot(context.Background(), "24h", nil, 0)
	if err != nil {
		t.Fatal(err)
	}
	countOf := func(list []stats.Count, name string) int {
		for _, c := range list {
			if c.Name == name {
				return c.Count
			}
		}
		return 0
	}
	if countOf(snap.Top.Actions, audit.DebugStart.String()) != 1 {
		t.Fatalf("Actions = %+v, want debug_start=1", snap.Top.Actions)
	}
	if countOf(snap.Top.Actions, audit.DebugEnd.String()) != 0 {
		t.Fatalf("debug_end should be quiet in Actions: %+v", snap.Top.Actions)
	}
	if countOf(snap.Top.Refused, "forbidden") != 1 {
		t.Fatalf("Refused = %+v, want forbidden=1", snap.Top.Refused)
	}

	// Per-user stats count debug_start under Execs and denied under Refused.
	ures, err := stats.FromUserEntries(entries, "alice", "24h", time.Now().UTC().Add(time.Second))
	if err != nil {
		t.Fatal(err)
	}
	if ures.Totals.Execs != 1 || ures.Totals.Refused != 1 {
		t.Fatalf("user totals = %+v, want Execs=1 Refused=1", ures.Totals)
	}
}
