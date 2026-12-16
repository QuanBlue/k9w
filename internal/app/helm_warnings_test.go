package app

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestHelmRBACWarningsWhenConsoleEnablesFeatures(t *testing.T) {
	ctx := context.Background()
	extURL, _ := url.Parse("https://k9w.example.com")
	base := config.Config{
		Mode:                 config.ModeInCluster,
		ExternalURL:          extURL,
		Features:             config.Features{Debug: false, RightSizing: false},
		SessionIdle:          30 * time.Minute,
		SessionMax:           12 * time.Hour,
		ExecIdleTimeout:      15 * time.Minute,
		StateReadTimeout:     5 * time.Second,
		StateUnreadableAfter: 30 * time.Second,
		LogLevel:             slog.LevelInfo,
	}

	// 1. feature-debug turned ON in k9w-settings while Helm has features.debug=false.
	rs := mustRuntimeSettings(t, store.NewMemoryBackend(), &base, new(slog.LevelVar), false, false, slog.New(slog.DiscardHandler))
	if _, err := rs.Update(ctx, map[string]*string{"feature-debug": new("true")}); err != nil {
		t.Fatal(err)
	}
	sapi := &settingsAPI{cfg: &base, runtime: rs, started: time.Now()}
	rec := httptest.NewRecorder()
	if err := sapi.get(rec, httptest.NewRequest(http.MethodGet, "/api/admin/settings", nil), auth.Session{}); err != nil {
		t.Fatal(err)
	}
	var sResp struct {
		Settings []settingRow `json:"settings"`
		Warnings []string     `json:"warnings"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &sResp); err != nil {
		t.Fatal(err)
	}
	var dbgWarn string
	for _, r := range sResp.Settings {
		if r.Key == "feature-debug" {
			dbgWarn = r.HelmWarning
		}
	}
	if !strings.Contains(dbgWarn, "features.debug=true") {
		t.Fatalf("expected feature-debug helmWarning, got %q", dbgWarn)
	}
	if len(sResp.Warnings) == 0 || !strings.Contains(sResp.Warnings[0], "features.debug=true") {
		t.Fatalf("expected settings warnings to include features.debug=true, got %v", sResp.Warnings)
	}

	// 2. debugAPI view for default cluster also carries HelmWarning when inCluster && !deployDebug && global debug on.
	reg := clusters.New(nil, nil, clusters.Options{})
	dapi := &debugAPI{
		reg:         reg,
		features:    rs.Features,
		inCluster:   true,
		deployDebug: false,
	}
	dv := dapi.view(clusters.DefaultID, clusters.DebugState{Source: "default"}, true)
	if !strings.Contains(dv.HelmWarning, "features.debug=true") {
		t.Fatalf("expected debugAPI HelmWarning, got %q", dv.HelmWarning)
	}

	// 3. rightsizing enabled in console on primary cluster while Helm has rightsizing.enabled=false.
	src := metricsrc.New(metricsrc.Options{Backend: store.NewMemoryBackend()})
	if err := src.SetClusterRightSizing(ctx, clusters.DefaultID, true, false); err != nil {
		t.Fatal(err)
	}
	mapi := &metricsAPI{src: src, deployOn: false, inCluster: true}
	rv, err := mapi.clusterRightSizingView(ctx, clusters.DefaultID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(rv.HelmWarning, "rightsizing.enabled=true") {
		t.Fatalf("expected rightsizing HelmWarning, got %q", rv.HelmWarning)
	}

	// 4. alerts enabled in console on primary cluster while Helm has alerts.enabled=false and no primary Helm channel.
	asvc, err := alerts.New(alerts.Options{Backend: store.NewMemoryBackend(), Enabled: false})
	if err != nil {
		t.Fatal(err)
	}
	if err := asvc.SetEnabled(ctx, clusters.DefaultID, true, "admin"); err != nil {
		t.Fatal(err)
	}
	aapi := &alertsAPI{alerts: asvc, inCluster: true}
	arec := httptest.NewRecorder()
	if err := aapi.writeView(arec, httptest.NewRequest(http.MethodGet, "/api/admin/clusters/default/alerts", nil), clusters.DefaultID); err != nil {
		t.Fatal(err)
	}
	var aResp alerts.View
	if err := json.Unmarshal(arec.Body.Bytes(), &aResp); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(aResp.HelmWarning, "alerts.enabled=true") {
		t.Fatalf("expected alerts HelmWarning, got %q", aResp.HelmWarning)
	}
}
