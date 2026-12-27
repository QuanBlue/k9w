package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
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

	// Only the 4 global debug settings remain in Admin > Server > Debug; node settings moved per-cluster.
	rows := (&settingsAPI{cfg: &base, runtime: rs}).rows(t.Context(), nil)
	found := map[string]settingRow{}
	for _, r := range rows {
		if r.Group == settings.GroupDebug {
			found[r.Key] = r
			if r.ReadOnly {
				t.Errorf("debug setting %q should be live-editable (ReadOnly=false), got reason=%q", r.Key, r.ReadOnlyReason)
			}
		}
	}
	for _, k := range []string{
		"feature-debug", "debug-images", "debug-sysadmin-profile", "debug-node-role", "debug-pod-ttl",
	} {
		if _, ok := found[k]; !ok {
			t.Errorf("missing debug setting %q in admin settings rows", k)
		}
	}
	for _, retired := range []string{"debug-custom-images", "debug-node-enabled", "debug-node-namespace"} {
		if _, ok := found[retired]; ok {
			t.Errorf("retired %q should not be exposed in admin settings rows", retired)
		}
	}
	if found["debug-images"].Kind != settings.KindJSONList {
		t.Fatalf("debug-images kind = %q, want %q", found["debug-images"].Kind, settings.KindJSONList)
	}

	strPtr := func(s string) *string { return &s }

	// Valid live update of all 4 global settings using the structured JSON-list format.
	wantImgs := []config.DebugImage{
		{Image: "busybox:1.36", Description: "shell tools"},
		{Image: "alpine:3.21", Description: "apk tools"},
	}
	if _, err := rs.Update(ctx, map[string]*string{
		"feature-debug":          strPtr("true"),
		"debug-images":           strPtr(config.MarshalDebugImages(wantImgs)),
		"debug-sysadmin-profile": strPtr("true"),
		"debug-pod-ttl":          strPtr("30m"),
	}); err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if !rs.Features().Debug {
		t.Fatal("feature-debug did not flip to true")
	}
	got := rs.Debug()
	if !slices.Equal(got.Images, wantImgs) || !got.SysadminProfile || got.PodTTL != 30*time.Minute {
		t.Fatalf("Debug() = %+v", got)
	}

	// Reordering debug-images counts as a change and persists the new order (first row is default).
	reordered := []config.DebugImage{wantImgs[1], wantImgs[0]}
	if _, err := rs.Update(ctx, map[string]*string{
		"debug-images": strPtr(config.MarshalDebugImages(reordered)),
	}); err != nil {
		t.Fatalf("reorder update failed: %v", err)
	}
	if !slices.Equal(rs.Debug().Images, reordered) {
		t.Fatalf("reordered Debug().Images = %+v, want %+v", rs.Debug().Images, reordered)
	}

	// Exact TTL bounds: 5m and 24h succeed; 4m59s and 24h1s fail.
	for _, okTTL := range []string{"5m", "24h", "30m"} {
		if _, err := rs.Update(ctx, map[string]*string{"debug-pod-ttl": strPtr(okTTL)}); err != nil {
			t.Fatalf("ttl %s: unexpected error: %v", okTTL, err)
		}
	}

	// Validation refusals and retired keys leave live settings unchanged.
	for name, patch := range map[string]map[string]*string{
		"bad image":          {"debug-images": strPtr("NOT A VALID IMAGE")},
		"duplicate image":    {"debug-images": strPtr(`[{"image":"busybox:1.36","description":"a"},{"image":"docker.io/library/busybox:1.36","description":"b"}]`)},
		"long description":   {"debug-images": strPtr(`[{"image":"busybox:1.36","description":"` + strings.Repeat("x", config.MaxDebugImageDescLen+1) + `"}]`)},
		"unknown json field": {"debug-images": strPtr(`[{"image":"busybox:1.36","imagePullSecret":"regcred"}]`)},
		"ttl too small":      {"debug-pod-ttl": strPtr("4m59s")},
		"ttl too large":      {"debug-pod-ttl": strPtr("24h1s")},
		"bad ttl":            {"debug-pod-ttl": strPtr("soon")},
		"retired custom":     {"debug-custom-images": strPtr("true")},
		"retired node on":    {"debug-node-enabled": strPtr("true")},
		"retired node ns":    {"debug-node-namespace": strPtr("ops")},
	} {
		if _, err := rs.Update(ctx, patch); err == nil {
			t.Errorf("%s: expected error", name)
		}
	}
	if rs.Debug().PodTTL != 30*time.Minute || !slices.Equal(rs.Debug().Images, reordered) {
		t.Fatalf("failed updates mutated state: %+v", rs.Debug())
	}

	// Legacy comma-separated stored value and retired keys in k9w-settings are captured for migration and dropped cleanly.
	legacyBackend := store.NewMemoryBackend()
	snap, err := legacyBackend.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	legacyDoc := `{"version":1,"values":{"feature-debug":"true","debug-images":"busybox:1.36,alpine:3.21","debug-custom-images":"true","debug-node-enabled":"true","debug-node-namespace":"ops"}}`
	if err := legacyBackend.Save(ctx, snap, map[string][]byte{settingsSecretDataKey: []byte(legacyDoc)}); err != nil {
		t.Fatal(err)
	}
	rsLegacy := mustRuntimeSettings(t, legacyBackend, &base, new(slog.LevelVar), false, false, slog.New(slog.DiscardHandler))
	wantMigrated := []config.DebugImage{
		{Image: "busybox:1.36", Description: ""},
		{Image: "alpine:3.21", Description: ""},
	}
	if !slices.Equal(rsLegacy.Debug().Images, wantMigrated) {
		t.Fatalf("migrated Debug().Images = %+v, want %+v", rsLegacy.Debug().Images, wantMigrated)
	}
	leg := rsLegacy.LegacyDebug()
	if !leg.HasNodeSettings() || leg.NodeEnabled == nil || !*leg.NodeEnabled || leg.NodeNamespace != "ops" || leg.FeatureDebug == nil || !*leg.FeatureDebug {
		t.Fatalf("LegacyDebug = %+v", leg)
	}
	for _, rk := range []string{"debug-custom-images", "debug-node-enabled", "debug-node-namespace"} {
		if _, ok := rsLegacy.Overrides()[rk]; ok {
			t.Fatalf("retired %q remained in overrides: %+v", rk, rsLegacy.Overrides())
		}
	}
	rsLegacy.DropRetired(ctx)
	snapAfter, _ := legacyBackend.Load(ctx)
	valsAfter, _ := decodeRuntimeDoc(snapAfter.Data[settingsSecretDataKey])
	if _, ok := valsAfter["debug-node-enabled"]; ok {
		t.Fatalf("DropRetired left debug-node-enabled in k9w-settings: %+v", valsAfter)
	}

	// Resetting to nil reverts to deployment defaults.
	if _, err := rs.Update(ctx, map[string]*string{
		"feature-debug": nil,
		"debug-images":  nil,
		"debug-pod-ttl": nil,
	}); err != nil {
		t.Fatalf("reset failed: %v", err)
	}
	if rs.Features().Debug || !slices.Equal(rs.Debug().Images, config.DefaultDebugImages) || rs.Debug().PodTTL != time.Hour {
		t.Fatalf("reset did not restore defaults: feat=%+v dbg=%+v", rs.Features(), rs.Debug())
	}

	// GET /api/admin/settings returns the 4 global debug rows plus read-only debugSweeper status.
	lastRun := time.Date(2026, 12, 12, 10, 0, 0, 0, time.UTC)
	api := &settingsAPI{
		cfg:     &base,
		runtime: rs,
		sweeperStatus: func() kube.DebugSweeperStatus {
			return kube.DebugSweeperStatus{Enabled: true, LastRun: &lastRun, LastRemoved: 2, TotalRemoved: 5, LastError: "warn"}
		},
	}
	rec := httptest.NewRecorder()
	api.get(rec, httptest.NewRequest(http.MethodGet, "/api/admin/settings", nil), auth.Session{Username: "root"})
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/admin/settings = %d: %s", rec.Code, rec.Body.String())
	}
	var payload struct {
		Settings     []settingRow            `json:"settings"`
		DebugSweeper kube.DebugSweeperStatus `json:"debugSweeper"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
		t.Fatal(err)
	}
	var dbgCount int
	var dbgImgRow settingRow
	for _, r := range payload.Settings {
		if r.Group == settings.GroupDebug {
			dbgCount++
			if r.Key == "debug-images" {
				dbgImgRow = r
			}
		}
	}
	if dbgCount != 5 {
		t.Fatalf("HTTP /api/admin/settings returned %d debug rows, want 5", dbgCount)
	}
	if dbgImgRow.Kind != settings.KindJSONList || dbgImgRow.Value != config.MarshalDebugImages(config.DefaultDebugImages) {
		t.Fatalf("debug-images row = %+v", dbgImgRow)
	}
	if !payload.DebugSweeper.Enabled || payload.DebugSweeper.LastRemoved != 2 || payload.DebugSweeper.TotalRemoved != 5 || payload.DebugSweeper.LastError != "warn" || payload.DebugSweeper.LastRun == nil {
		t.Fatalf("debugSweeper = %+v", payload.DebugSweeper)
	}
}

func TestSettingsAPIDebugImagesRoundTrip(t *testing.T) {
	e, sup := newSettingsEnv(t, true, nil)
	c := adminClient(t, e)

	// 1) Round-trip 32 structured images (> 4 KiB JSON body, exercises AdminOnlyBody cap).
	var imgs32 []config.DebugImage
	for i := range config.MaxDebugImages {
		imgs32 = append(imgs32, config.DebugImage{
			Image:       "registry.internal.example/platform/debug-tools:v1.0." + string(rune('a'+i/26)) + string(rune('a'+i%26)),
			Description: "internal debugging image with common network and shell utilities",
		})
	}
	body, err := json.Marshal(map[string]any{
		"values": map[string]string{
			"debug-images": config.MarshalDebugImages(imgs32),
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(body) <= 4<<10 {
		t.Fatalf("expected > 4 KiB payload to exercise maxSettingsBody, got %d bytes", len(body))
	}
	if r := c.do(http.MethodPut, "/api/admin/settings", string(body)); r.status != http.StatusAccepted {
		t.Fatalf("PUT 32 debug-images = %d: %s", r.status, r.body)
	}
	stored, err := sup.st.Load()
	if err != nil {
		t.Fatal(err)
	}
	if stored.Values["debug-images"] != config.MarshalDebugImages(imgs32) {
		t.Fatalf("stored debug-images mismatch: len=%d", len(stored.Values["debug-images"]))
	}

	// 2) Legacy comma payload via PUT is accepted and stored in canonical JSON format.
	if r := c.do(http.MethodPut, "/api/admin/settings", `{"values":{"debug-images":"busybox:1.36,alpine:3.21"}}`); r.status != http.StatusAccepted {
		t.Fatalf("PUT legacy CSV debug-images = %d: %s", r.status, r.body)
	}
	stored, err = sup.st.Load()
	if err != nil {
		t.Fatal(err)
	}
	wantCSVCanonical := `[{"image":"busybox:1.36","description":""},{"image":"alpine:3.21","description":""}]`
	if stored.Values["debug-images"] != wantCSVCanonical {
		t.Fatalf("stored legacy CSV = %q, want %q", stored.Values["debug-images"], wantCSVCanonical)
	}

	// 3) Duplicate after docker.io/library/ normalisation is refused with 400 invalid_setting.
	r := c.do(http.MethodPut, "/api/admin/settings", `{"values":{"debug-images":"[{\"image\":\"busybox:1.36\",\"description\":\"a\"},{\"image\":\"docker.io/library/busybox:1.36\",\"description\":\"b\"}]"}}`)
	expect(t, r, http.StatusBadRequest, "invalid_setting")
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

	// The line before the container is made: the longest one keeps the op and the pod.
	buf.Reset()
	pod := strings.Repeat("p", 57) + "-ab12c"
	a.Audit(context.Background(), ws.AuditEvent{
		Action: "write.start", Outcome: "started", Op: "9f2c41d07ab3", User: "alice", Resource: "pods/debug", Namespace: "prod", Name: "web-0",
		Cluster: "production-eu", Mode: "copy", Profile: "general", Image: "busybox:1.36", Pod: pod, Container: "debugger-ab12c", SessionID: "0123456789ab",
	})
	a.Audit(context.Background(), ws.AuditEvent{Action: "debug.start", Outcome: "unknown", Op: "9f2c41d07ab3", User: "alice", Name: "web-0", Mode: "ephemeral"})
	var start, unknown audit.Entry
	dec := json.NewDecoder(&buf)
	if err := errors.Join(dec.Decode(&start), dec.Decode(&unknown)); err != nil {
		t.Fatal(err)
	}
	if start.Action != "write_start" || start.Outcome != "started" || !strings.HasPrefix(start.Detail, "op=9f2c41d07ab3 action=debug_start cluster=production-eu mode=copy pod="+pod) {
		t.Fatalf("write_start = %+v", start)
	}
	if unknown.Outcome != "unknown" || unknown.Detail != "op=9f2c41d07ab3 mode=ephemeral" {
		t.Fatalf("no answer = %+v", unknown)
	}
}

func TestClusterDebugAPIAndMigration(t *testing.T) {
	// Pre-seed k9w-settings with legacy debug-node-enabled + debug-node-namespace to verify end-to-end startup migration.
	sb := store.NewMemoryBackend()
	snap, err := sb.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	legacyDoc := `{"version":1,"values":{"feature-debug":"true","debug-node-enabled":"true","debug-node-namespace":"ops"}}`
	if err := sb.Save(context.Background(), snap, map[string][]byte{settingsSecretDataKey: []byte(legacyDoc)}); err != nil {
		t.Fatal(err)
	}

	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.SettingsBackend = sb
	}, "--feature-exec=true")
	c := adminClient(t, e)

	// Startup migration seeded primary cluster from legacy k9w-settings and dropped the retired keys.
	r := c.do(http.MethodGet, "/api/admin/clusters/default/debug", "")
	if r.status != http.StatusOK {
		t.Fatalf("GET cluster debug = %d: %s", r.status, r.body)
	}
	var view clusterDebugView
	if err := json.Unmarshal([]byte(r.body), &view); err != nil {
		t.Fatal(err)
	}
	if !view.Enabled || !view.NodeEnabled || view.NodeNamespace != "ops" || view.Source != "web" || !view.CanEdit || !view.GlobalEnabled {
		t.Fatalf("migrated view = %+v", view)
	}

	// Super-admin updates per-cluster debug settings.
	r = c.do(http.MethodPut, "/api/admin/clusters/default/debug", `{"enabled":true,"nodeEnabled":false,"nodeNamespace":"dbg-ns"}`)
	if r.status != http.StatusOK {
		t.Fatalf("PUT cluster debug = %d: %s", r.status, r.body)
	}
	if err := json.Unmarshal([]byte(r.body), &view); err != nil {
		t.Fatal(err)
	}
	if !view.Enabled || view.NodeEnabled || view.NodeNamespace != "dbg-ns" {
		t.Fatalf("updated view = %+v", view)
	}
	// Invalid namespace is rejected with 400.
	r = c.do(http.MethodPut, "/api/admin/clusters/default/debug", `{"enabled":true,"nodeEnabled":true,"nodeNamespace":"Bad_NS"}`)
	expect(t, r, http.StatusBadRequest, "invalid_debug_settings")

	// Cluster-admin of default can GET (canEdit=false) and POST /debug/test, but gets 403 on PUT.
	if _, err := e.app.Clusters.SetAccess(context.Background(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectUser, Name: "cadmin", Role: clusters.RoleClusterAdmin, Namespaces: []string{}},
	}); err != nil {
		t.Fatal(err)
	}
	e.addUser("cadmin", "k9w:viewer")
	ca := e.client()
	ca.enroll("cadmin")
	r = ca.do(http.MethodGet, "/api/admin/clusters/default/debug", "")
	if r.status != http.StatusOK {
		t.Fatalf("cluster-admin GET = %d: %s", r.status, r.body)
	}
	if err := json.Unmarshal([]byte(r.body), &view); err != nil {
		t.Fatal(err)
	}
	if view.CanEdit {
		t.Fatalf("cluster-admin should have canEdit=false: %+v", view)
	}
	r = ca.do(http.MethodPut, "/api/admin/clusters/default/debug", `{"enabled":true,"nodeEnabled":true,"nodeNamespace":"default"}`)
	if r.status != http.StatusForbidden {
		t.Fatalf("cluster-admin PUT = %d, want 403: %s", r.status, r.body)
	}
	r = ca.do(http.MethodPost, "/api/admin/clusters/default/debug/test", `{"nodeNamespace":"default"}`)
	if r.status != http.StatusOK {
		t.Fatalf("cluster-admin POST /debug/test = %d: %s", r.status, r.body)
	}
	var testRes clusters.DebugTestResult
	if err := json.Unmarshal([]byte(r.body), &testRes); err != nil {
		t.Fatal(err)
	}
	if testRes.Cluster != clusters.DefaultID || testRes.NodeNamespace != "default" || len(testRes.Checks) != 4 {
		t.Fatalf("testRes = %+v", testRes)
	}
}
