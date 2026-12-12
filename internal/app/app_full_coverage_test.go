package app

import (
	"context"
	"errors"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/volstats"
)

type notifyVolStats struct {
	acquired chan struct{}
}

func (n *notifyVolStats) Acquire() func() {
	select {
	case n.acquired <- struct{}{}:
	default:
	}
	return func() {}
}

func (n *notifyVolStats) Snapshot() (map[string]volstats.Usage, <-chan struct{}) { return nil, nil }

type failTempFile struct {
	path     string
	chmodErr error
	writeErr error
	syncErr  error
	closeErr error
}

func (f *failTempFile) Name() string              { return f.path }
func (f *failTempFile) Chmod(os.FileMode) error   { return f.chmodErr }
func (f *failTempFile) Write([]byte) (int, error) { return 0, f.writeErr }
func (f *failTempFile) Sync() error               { return f.syncErr }
func (f *failTempFile) Close() error              { return f.closeErr }

func TestAppFullCoverage(t *testing.T) {
	// 1. alerts.go: groupAssistant.reader unknown cluster, clusterClientset unknown cluster,
	//    Volumes callback returning non-nil vs, record truncating detail > 160,
	//    and unknown-cluster 404s on putToken/deleteToken/linkCode/unlink.
	tg := newTGStub(t)
	tokenFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokenFile, []byte(botToken), 0o600); err != nil {
		t.Fatal(err)
	}
	vols := &notifyVolStats{acquired: make(chan struct{}, 1)}
	e := newEnvDeps(t, "", func(d *Deps) {
		d.TelegramAPI = tg.srv.URL
		d.AlertsTick = 20 * time.Millisecond
		d.VolumeStats = vols
	}, "--alerts", "--alerts-telegram-token-file="+tokenFile, "--alerts-telegram-poll-timeout=1s")

	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()

	// Enable KindPVCUsage and link the group so the primary alert engine runs and acquires the VolumeStats poller.
	expect(t, root.do("PUT", defaultAlertsPath+"/settings", `{"rules":{"`+alerts.KindPVCUsage+`":{"enabled":true,"threshold":85}}}`), 200, "")
	code, _ := root.post(defaultAlertsPath+"/link-code", `{}`).json()["code"].(string)
	if code == "" {
		t.Fatal("no link code")
	}
	tg.say("/link " + code)
	tg.waitFor(t, "Group linked to k9w")
	select {
	case <-vols.acquired:
	case <-time.After(3 * time.Second):
		t.Fatal("alerts engine did not acquire VolumeStats")
	}

	// Unknown cluster returns 404 on token/link-code/unlink endpoints.
	missing := "/api/admin/clusters/missing-cluster/alerts"
	expect(t, root.do("PUT", missing+"/token", `{"token":"`+botToken+`"}`), 404, "unknown_cluster")
	expect(t, root.do("DELETE", missing+"/token", ""), 404, "unknown_cluster")
	expect(t, root.post(missing+"/link-code", `{}`), 404, "unknown_cluster")
	expect(t, root.do("DELETE", missing+"/link", ""), 404, "unknown_cluster")

	// groupAssistant.reader and clusterClientset fail on unknown cluster.
	ga := groupAssistant{cfg: &config.Config{}, reg: e.app.Clusters}
	if _, err := ga.reader("missing-cluster", alerts.GroupIdentity{}, false, nil); err == nil {
		t.Fatal("groupAssistant.reader accepted unknown cluster")
	}
	if _, err := clusterClientset(e.app.Clusters, "missing-cluster"); err == nil {
		t.Fatal("clusterClientset accepted unknown cluster")
	}

	// alertsAPI.record clips detail to 160 characters.
	rec := &audit.Recorder{}
	api := &alertsAPI{svc: e.app.Auth, audit: rec, now: e.clock.Now}
	req := httptest.NewRequest("POST", "/", nil)
	api.record(req, auth.Session{Username: "root"}, audit.AlertSettings, "default", audit.Success, strings.Repeat("x", 200))
	evs := rec.Events()
	if len(evs) != 1 || len(evs[0].Detail) != 160 {
		t.Fatalf("record clipped detail: %+v", evs)
	}

	// 2. app.go:716 — New returns error when newAlerts fails (AlertsBackend Load fails during Migrate).
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kc, []byte("apiVersion: v1\nkind: Config\nclusters: [{name: c, cluster: {server: https://127.0.0.1:1}}]\nusers: [{name: u, user: {token: t}}]\ncontexts: [{name: x, context: {cluster: c, user: u}}]\ncurrent-context: x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load([]string{
		"--kubeconfig=" + kc,
		"--users-file=" + filepath.Join(t.TempDir(), "users.json"),
		"--external-url=http://127.0.0.1:8080",
	}, func(string) string { return "" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(context.Background(), cfg, Deps{
		AlertsBackend: brokenBackend{},
	}); err == nil || !strings.Contains(err.Error(), "alerts") {
		t.Fatalf("New with broken AlertsBackend = %v, want alerts error", err)
	}

	// 3. objbackupcreds.go: writeFileAtomic error paths (Chmod, Write, Sync, Close) clean up temp file.
	dir := t.TempDir()
	dst := filepath.Join(dir, "creds.json")
	origCreate := createCredsTemp
	t.Cleanup(func() { createCredsTemp = origCreate })
	for _, tc := range []struct {
		name string
		f    failTempFile
	}{
		{"chmod", failTempFile{chmodErr: errors.New("chmod boom")}},
		{"write", failTempFile{writeErr: errors.New("write boom")}},
		{"sync", failTempFile{syncErr: errors.New("sync boom")}},
		{"close", failTempFile{closeErr: errors.New("close boom")}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tmpPath := filepath.Join(dir, "tmp-"+tc.name)
			if err := os.WriteFile(tmpPath, nil, 0o600); err != nil {
				t.Fatal(err)
			}
			f := tc.f
			f.path = tmpPath
			createCredsTemp = func(string, string) (atomicTempFile, error) { return &f, nil }
			if err := writeFileAtomic(dst, []byte("hello")); err == nil {
				t.Fatalf("writeFileAtomic(%s): expected error", tc.name)
			}
			if _, err := os.Stat(tmpPath); !os.IsNotExist(err) {
				t.Fatalf("writeFileAtomic(%s): temp file not removed", tc.name)
			}
		})
	}
	createCredsTemp = origCreate

	// 4. settingsapi.go: absPath falls back to original path when filepathAbs fails.
	origAbs := filepathAbs
	t.Cleanup(func() { filepathAbs = origAbs })
	filepathAbs = func(string) (string, error) { return "", errors.New("getwd failed") }
	if got := absPath("relative/settings.json"); got != "relative/settings.json" {
		t.Fatalf("absPath fallback = %q", got)
	}
}
