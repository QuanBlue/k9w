package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
)

// storeRuntimeOverride writes console values into k9w-settings as a release
// before the deployment-set rule could, and reloads: such values still apply.
func storeRuntimeOverride(t *testing.T, rs *runtimeSettings, vals map[string]string) {
	t.Helper()
	ctx := context.Background()
	snap, err := rs.backend.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	cur, err := decodeRuntimeDoc(snap.Data[settingsSecretDataKey])
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(cur, vals)
	b, _ := json.Marshal(runtimeSettingsDoc{Version: settings.Version, Values: cur})
	data := maps.Clone(snap.Data)
	if data == nil {
		data = map[string][]byte{}
	}
	data[settingsSecretDataKey] = b
	if err := rs.backend.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	if err := rs.Reload(ctx); err != nil {
		t.Fatal(err)
	}
}

// storeLiveOverride is storeRuntimeOverride for one key of an app in a cluster.
func storeLiveOverride(t *testing.T, e *env, key, value string) {
	t.Helper()
	storeRuntimeOverride(t, e.app.runtime, map[string]string{key: value})
}

// A live setting the Helm values set (not k9w's default) is shown as set by the
// deployment and refused in the console; one they leave at the default edits;
// an older stored console value on a Helm-set key still applies and is removed.
func TestRuntimeSettingsRefuseDeploymentSet(t *testing.T) {
	ctx := context.Background()
	ext, _ := url.Parse("https://k9w.example.com")
	base := config.Config{
		ExternalURL: ext, Features: config.Features{ReadOnly: true, Exec: true},
		SessionIdle: config.DefaultSessionIdle, SessionMax: config.DefaultSessionAbsolute, ExecIdleTimeout: config.DefaultExecIdle, LogLevel: slog.LevelInfo,
	}
	rs := mustRuntimeSettings(t, store.NewMemoryBackend(), &base, new(slog.LevelVar), false, false, slog.New(slog.DiscardHandler))
	if !rs.deploymentSet("feature-exec") || rs.deploymentSet("read-only") || rs.deploymentSet("exec-idle-timeout") {
		t.Fatal("deploymentSet: feature-exec is Helm's, read-only and exec-idle-timeout are the defaults")
	}
	off := "false"
	if _, err := rs.Update(ctx, map[string]*string{"feature-exec": &off}); err == nil || !strings.Contains(err.Error(), "helm_managed") {
		t.Fatalf("Helm-set feature-exec changed: %v", err)
	}
	// Its Helm value is no change (nothing to do), not a refusal.
	on := "true"
	if _, err := rs.Update(ctx, map[string]*string{"feature-exec": &on}); err != errNothingToChange {
		t.Fatalf("Helm value: %v", err)
	}
	// A setting Helm leaves at the default edits directly.
	five := "5m"
	if _, err := rs.Update(ctx, map[string]*string{"exec-idle-timeout": &five}); err != nil || rs.ExecIdle() != 5*time.Minute {
		t.Fatalf("default setting: %v %s", err, rs.ExecIdle())
	}
	rows := map[string]settingRow{}
	for _, r := range (&settingsAPI{cfg: &base, runtime: rs}).rows(t.Context(), nil) {
		rows[r.Key] = r
	}
	if r := rows["feature-exec"]; !r.DeploymentSet || r.Source != "helm" {
		t.Fatalf("feature-exec row %+v", r)
	}
	if r := rows["read-only"]; r.DeploymentSet || r.Source != "default" {
		t.Fatalf("read-only row %+v", r)
	}
	if r := rows["exec-idle-timeout"]; r.DeploymentSet || r.Source != "web" {
		t.Fatalf("exec-idle-timeout row %+v", r)
	}

	// A console value stored before the rule still applies, and is removed.
	storeRuntimeOverride(t, rs, map[string]string{"feature-exec": "false"})
	if rs.Features().Exec {
		t.Fatal("stored console value does not apply")
	}
	if r := (&settingsAPI{cfg: &base, runtime: rs}).rows(t.Context(), nil); func() bool {
		for _, x := range r {
			if x.Key == "feature-exec" {
				return !x.DeploymentSet || x.Source != "web"
			}
		}
		return true
	}() {
		t.Fatal("stored value row should be web and deploymentSet")
	}
	// Keeping the stored value in a save that changes another setting is fine.
	if _, err := rs.Update(ctx, map[string]*string{"feature-exec": &off, "exec-idle-timeout": new("6m")}); err != nil {
		t.Fatalf("unchanged stored value refused: %v", err)
	}
	if _, err := rs.Update(ctx, map[string]*string{"feature-exec": nil}); err != nil || !rs.Features().Exec {
		t.Fatalf("remove stored value: %v exec=%v", err, rs.Features().Exec)
	}
}

// Outside a cluster a flag-set value is refused and shown as set by the
// deployment; one the flags do not set edits.
func TestSettingsLocalRefuseFlagSet(t *testing.T) {
	e, sup := newSettingsEnv(t, true, nil)
	c := adminClient(t, e)
	expect(t, put(c, `{"values":{"external-url":"http://127.0.0.1:1/other"}}`), 409, "helm_managed")
	rows := map[string]map[string]any{}
	for _, x := range c.do("GET", "/api/admin/settings", "").json()["settings"].([]any) {
		m := x.(map[string]any)
		rows[m["key"].(string)] = m
	}
	if rows["external-url"]["deploymentSet"] != true || rows["read-only"]["deploymentSet"] != nil {
		t.Fatalf("rows: external-url %v, read-only %v", rows["external-url"], rows["read-only"])
	}
	if r := put(c, `{"values":{"read-only":"false"}}`); r.status != 202 {
		t.Fatalf("flag-free setting: %d %s", r.status, r.body)
	}
	_ = sup
}
