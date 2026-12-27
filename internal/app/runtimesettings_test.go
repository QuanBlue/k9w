package app

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
)

type rtTestBackend struct {
	store.Backend
	loadErr   error
	saveErr   error
	conflicts int
	nilData   bool
}

func (b *rtTestBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.loadErr != nil {
		return store.Snapshot{}, b.loadErr
	}
	if b.nilData {
		return store.Snapshot{}, nil
	}
	return b.Backend.Load(ctx)
}

func (b *rtTestBackend) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	if b.conflicts > 0 {
		b.conflicts--
		return store.ErrConflict
	}
	if b.saveErr != nil {
		return b.saveErr
	}
	return b.Backend.Save(ctx, base, data)
}

func mustRuntimeSettings(t *testing.T, b store.Backend, base *config.Config, lv *slog.LevelVar, aiReady, pfReady bool, log *slog.Logger) *runtimeSettings {
	t.Helper()
	rs, err := newRuntimeSettings(context.Background(), b, base, lv, aiReady, pfReady, log)
	if err != nil {
		t.Fatal(err)
	}
	return rs
}

// A setting put back to the value of the Helm chart is no override any more, so
// that a later helm upgrade shows.
func TestRuntimeSettingsBackToDeployment(t *testing.T) {
	ctx := context.Background()
	extURL, _ := url.Parse("https://k9w.example.com")
	base := config.Config{
		ExternalURL: extURL, Features: config.Features{ReadOnly: true},
		SessionIdle: 20 * time.Minute, SessionMax: 8 * time.Hour, ExecIdleTimeout: 15 * time.Minute, LogLevel: slog.LevelInfo,
	}
	rs := mustRuntimeSettings(t, store.NewMemoryBackend(), &base, new(slog.LevelVar), false, false, slog.New(slog.DiscardHandler))
	own := settings.Value(&base, "exec-idle-timeout")
	other, long := "5m0s", own
	if _, err := rs.Update(ctx, map[string]*string{"exec-idle-timeout": &other}); err != nil {
		t.Fatal(err)
	}
	if ov := rs.Overrides(); ov["exec-idle-timeout"] == "" {
		t.Fatalf("no override: %v", ov)
	}
	for _, r := range (&settingsAPI{cfg: &base, runtime: rs}).rows(t.Context(), nil) {
		if r.Key == "exec-idle-timeout" && (r.Default != own || r.Source != "web") {
			t.Fatalf("row %+v, want the default %s of the chart", r, own)
		}
	}
	if _, err := rs.Update(ctx, map[string]*string{"exec-idle-timeout": &long}); err != nil {
		t.Fatal(err)
	}
	if ov := rs.Overrides(); len(ov) != 0 || rs.ExecIdle() != 15*time.Minute {
		t.Fatalf("still overridden: %v", ov)
	}
}

func TestRuntimeSettingsEdgeBranches(t *testing.T) {
	ctx := context.Background()
	var logBuf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&logBuf, nil))

	extURL, _ := url.Parse("https://k9w.example.com")
	base := config.Config{
		ExternalURL:     extURL,
		Features:        config.Features{ReadOnly: true, Exec: false, SecretReveal: false, PortForward: false, AI: false},
		SessionIdle:     30 * time.Minute,
		SessionMax:      12 * time.Hour,
		ExecIdleTimeout: 15 * time.Minute,
		LogLevel:        slog.LevelInfo,
	}

	// Nil receiver / backend Reload & SetAuth no-op safely.
	var nilRS *runtimeSettings
	if err := nilRS.Reload(ctx); err != nil {
		t.Fatalf("nil Reload = %v", err)
	}
	nilRS.SetAuth(nil)

	// Saved settings that cannot be read stop the start: they may be stricter
	// than the deployment.
	failInit := &rtTestBackend{Backend: store.NewMemoryBackend(), loadErr: errors.New("load failed")}
	if rs, err := newRuntimeSettings(ctx, failInit, &base, new(slog.LevelVar), false, false, log); err == nil || rs != nil || !strings.Contains(err.Error(), "k9w-settings") {
		t.Fatalf("newRuntimeSettings with an unreadable store = %v, %v", rs, err)
	}
	rsWarn := mustRuntimeSettings(t, store.NewMemoryBackend(), &base, new(slog.LevelVar), false, false, log)
	rsWarn.SetAuth(nil)

	// SetAuth logs warning if initial timeouts are invalid (< MinIdleTimeout).
	badBase := base
	badBase.SessionIdle = 5 * time.Second
	rsBadAuth := mustRuntimeSettings(t, store.NewMemoryBackend(), &badBase, nil, false, false, log)
	keys, _ := store.LoadOrCreateKeys(ctx, store.NewMemoryBackend())
	authSvc, err := auth.New(auth.Options{
		Users:          store.NewUserStore(store.NewMemoryBackend()),
		Keys:           keys,
		ExternalOrigin: "https://k9w.example.com",
		PasswordParams: cheap,
	})
	if err != nil {
		t.Fatal(err)
	}
	rsBadAuth.SetAuth(authSvc)
	if !strings.Contains(logBuf.String(), "cannot apply initial runtime session timeouts") {
		t.Fatalf("expected SetAuth warning log, got: %s", logBuf.String())
	}

	// ExecIdle and canEditLive branches for pfReady, aiReady, logLevel nil, and unknown keys.
	if got := rsWarn.ExecIdle(); got != 15*time.Minute {
		t.Fatalf("ExecIdle = %v, want 15m", got)
	}
	if ok, _ := rsBadAuth.canEditLive("log-level"); ok {
		t.Fatal("log-level with nil LevelVar should not be live-editable")
	}
	if ok, _ := rsBadAuth.canEditLive("feature-port-forward"); ok {
		t.Fatal("feature-port-forward with pfReady=false should not be live-editable")
	}
	rsReady := mustRuntimeSettings(t, store.NewMemoryBackend(), &base, new(slog.LevelVar), true, true, log)
	rsReady.SetAuth(authSvc)
	for _, key := range []string{"feature-port-forward", "feature-ai", "log-level"} {
		if ok, why := rsReady.canEditLive(key); !ok {
			t.Fatalf("canEditLive(%q) = false (%s), want true", key, why)
		}
	}

	// decodeRuntimeDoc handles corrupt JSON and {"version":1} without values.
	if _, err := decodeRuntimeDoc([]byte("{bad")); err == nil {
		t.Fatal("expected JSON error")
	}
	vals, err := decodeRuntimeDoc([]byte(`{"version":1}`))
	if err != nil || len(vals) != 0 {
		t.Fatalf("decodeRuntimeDoc nil values = %v, %v", vals, err)
	}

	// Reload returns backend Load error and decode error.
	rsWarn.backend = failInit
	if err := rsWarn.Reload(ctx); err == nil {
		t.Fatal("expected Reload load error")
	}
	corruptMem := store.NewMemoryBackend()
	csnap, err := corruptMem.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := corruptMem.Save(ctx, csnap, map[string][]byte{settingsSecretDataKey: []byte("{corrupt")}); err != nil {
		t.Fatal(err)
	}
	rsCorrupt := mustRuntimeSettings(t, store.NewMemoryBackend(), &base, new(slog.LevelVar), true, true, log)
	rsCorrupt.backend = corruptMem
	if err := rsCorrupt.Reload(ctx); err == nil {
		t.Fatal("expected Reload decode error")
	}

	// Non-strict applyOverrides drops & logs bad / managed stored values cleanly.
	logBuf.Reset()
	stored := map[string]string{
		"listen":                   "0.0.0.0:9999",
		"feature-secret-reveal":    "true",
		"feature-port-forward":     "true",
		"feature-ai":               "true",
		"feature-exec":             "not-a-bool",
		"session-idle-timeout":     "bad-dur",
		"session-absolute-timeout": "bad-dur",
		"exec-idle-timeout":        "500ms",
		"log-level":                "verbose",
		"timezone":                 "Mars/Olympus",
	}
	ncfg, clean, err := rsReady.applyOverrides(base, stored, false)
	if err != nil {
		t.Fatalf("non-strict applyOverrides: %v", err)
	}
	if !ncfg.Features.SecretReveal || !ncfg.Features.PortForward || !ncfg.Features.AI || len(clean) != 3 {
		t.Fatalf("non-strict result: cfg=%+v clean=%v", ncfg.Features, clean)
	}

	// Non-strict invalid session timeout ordering & SessionMax > MaxSessionAbsolute (with/without idle > max).
	lowBase := base
	lowBase.SessionIdle = 20 * time.Minute
	ncfg2, clean2, _ := rsReady.applyOverrides(lowBase, map[string]string{
		"session-idle-timeout":     "5s",
		"session-absolute-timeout": "2m",
	}, false)
	if ncfg2.SessionIdle != lowBase.SessionIdle || len(clean2) != 0 {
		t.Fatalf("expected fallback on invalid session order: %+v %v", ncfg2, clean2)
	}
	maxBase := base
	maxBase.SessionMax = 6 * time.Hour
	maxBase.SessionIdle = time.Hour
	ncfg3, clean3, _ := rsReady.applyOverrides(maxBase, map[string]string{
		"session-idle-timeout":     "12h",
		"session-absolute-timeout": "13h",
	}, false)
	if ncfg3.SessionMax != maxBase.SessionMax || ncfg3.SessionIdle != maxBase.SessionIdle || len(clean3) != 0 {
		t.Fatalf("expected fallback on session-absolute-timeout > max: %+v %v", ncfg3, clean3)
	}

	// Strict applyOverrides rejects managed keys directly, returns validation errors, and triggers live side-effects.
	if _, _, err := rsReady.applyOverrides(base, map[string]string{"listen": "127.0.0.1:1"}, true); err == nil {
		t.Fatal("expected strict applyOverrides error on non-live key")
	}
	for _, diff := range []map[string]*string{
		{"unknown-key": new("x")},
		{"backup-s3-bucket": new("x")},
		{"listen": new("127.0.0.1:8080")},
		{"read-only": new("bad\nval")},
		{"read-only": new("notabool")},
		{"session-idle-timeout": new("bad")},
		{"session-absolute-timeout": new("bad")},
		{"exec-idle-timeout": new("100ms")},
		{"log-level": new("trace")},
		{"timezone": new("Invalid/Zone")},
		{"session-idle-timeout": new("20h")},
		{"session-absolute-timeout": new("13h")},
	} {
		if _, err := rsReady.Update(ctx, diff); err == nil {
			t.Errorf("expected Update error for %+v", diff)
		}
	}

	// Valid live update exercising exec-idle-timeout, feature-secret-reveal, session timeouts, side-effects, and no-op update.
	if _, err := rsReady.Update(ctx, map[string]*string{
		"exec-idle-timeout":        new("2m"),
		"session-absolute-timeout": new("6h"),
		"feature-secret-reveal":    new("true"),
	}); err != nil {
		t.Fatalf("valid Update failed: %v", err)
	}
	if _, err := rsReady.Update(ctx, map[string]*string{"exec-idle-timeout": new("2m")}); !errors.Is(err, errNothingToChange) {
		t.Fatalf("no-op Update = %v, want errNothingToChange", err)
	}

	// Update with corrupt stored doc MUST fail loudly (log + error) and never wipe k9w-settings!
	logBuf.Reset()
	if _, err := rsCorrupt.Update(ctx, map[string]*string{"timezone": new("UTC")}); err == nil || !strings.Contains(err.Error(), "could not be decoded") {
		t.Fatalf("corrupt Update = %v, want decode error", err)
	}
	if !strings.Contains(logBuf.String(), "cannot decode k9w-settings") {
		t.Fatalf("expected error log on corrupt decode, got: %s", logBuf.String())
	}
	if afterSnap, lerr := corruptMem.Load(ctx); lerr != nil || string(afterSnap.Data[settingsSecretDataKey]) != "{corrupt" {
		t.Fatalf("corrupt k9w-settings was wiped: %q err=%v", string(afterSnap.Data[settingsSecretDataKey]), lerr)
	}

	conflicting := &rtTestBackend{Backend: store.NewMemoryBackend(), conflicts: 10}
	rsConf := mustRuntimeSettings(t, conflicting, &base, new(slog.LevelVar), true, true, log)
	if _, err := rsConf.Update(ctx, map[string]*string{"timezone": new("UTC")}); err == nil || !strings.Contains(err.Error(), "cannot write") {
		t.Fatalf("conflict Update = %v, want settings_unwritable", err)
	}
	nilSnapBE := &rtTestBackend{Backend: store.NewMemoryBackend(), nilData: true, saveErr: errors.New("save fail")}
	rsSaveErr := mustRuntimeSettings(t, nilSnapBE, &base, new(slog.LevelVar), true, true, log)
	if _, err := rsSaveErr.Update(ctx, map[string]*string{"timezone": new("UTC")}); err == nil || !strings.Contains(err.Error(), "cannot write") {
		t.Fatalf("saveErr Update = %v, want settings_unwritable", err)
	}
	rsConf.backend = &rtTestBackend{Backend: store.NewMemoryBackend(), loadErr: settingsErr(http.StatusServiceUnavailable, "restore_in_progress", "restoring")}
	var ae *auth.Error
	if _, err := rsConf.Update(ctx, map[string]*string{"timezone": new("UTC")}); !errors.As(err, &ae) || ae.Code != "restore_in_progress" {
		t.Fatalf("*auth.Error passthrough = %v", err)
	}

	// Direct settingsAPI.put: non-super-admin denial + reset override that matches default (len(changes) == 0 audit line).
	rec := &audit.Recorder{}
	sb := store.NewMemoryBackend()
	sbsnap, err := sb.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := sb.Save(ctx, sbsnap, map[string][]byte{settingsSecretDataKey: []byte(`{"version":1,"values":{"read-only":"true"}}`)}); err != nil {
		t.Fatal(err)
	}
	rsReset := mustRuntimeSettings(t, sb, &base, nil, false, false, log)
	sapi := &settingsAPI{cfg: &base, svc: authSvc, audit: rec, now: time.Now, runtime: rsReset}

	reqDenied := httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(`{"values":{"read-only":"false"}}`))
	wDenied := httptest.NewRecorder()
	if err := sapi.put(wDenied, reqDenied, auth.Session{Username: "eve", Groups: []string{"k9w:editor"}}); !errors.Is(err, auth.ErrAdminRequired) {
		t.Fatalf("non-admin put = %v, want ErrAdminRequired", err)
	}

	reqReset := httptest.NewRequest(http.MethodPut, "/api/admin/settings", strings.NewReader(`{"values":{"read-only":null}}`))
	wReset := httptest.NewRecorder()
	if err := sapi.put(wReset, reqReset, auth.Session{Username: "root", Groups: []string{"k9w:super-admin"}}); err != nil {
		t.Fatalf("reset matching default put = %v", err)
	}
	evs := rec.Events()
	if len(evs) < 2 || evs[len(evs)-1].Detail != "reset to deployment value" {
		t.Fatalf("audit events = %+v", evs)
	}

	// Non-super-admin attempt also updates side-effects error branch when auth fails SetTimeouts.
	if err := rsBadAuth.Reload(ctx); err != nil {
		t.Fatalf("rsBadAuth Reload = %v", err)
	}
}

func TestCentralStateDiscoversOptionalInClusterSecrets(t *testing.T) {
	ctx := context.Background()
	prev := inClusterSecretBackend
	t.Cleanup(func() { inClusterSecretBackend = prev })
	inClusterSecretBackend = func(ns, name string) (store.Backend, error) {
		return store.NewMemoryBackend(), nil
	}
	cfg, err := config.Load([]string{
		"--kubeconfig=/unused",
		"--users-file=" + filepath.Join(t.TempDir(), "users.json"),
		"--external-url=https://k9w.example.com",
		"--feature-port-forward=false",
	}, func(string) string { return "" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode = config.ModeInCluster
	cfg.Replicas = 2
	c, err := centralState(ctx, cfg, Deps{})
	if err != nil {
		t.Fatalf("centralState = %v", err)
	}
	if c.settings == nil || c.forwards == nil {
		t.Fatalf("optional secrets not loaded: settings=%v forwards=%v", c.settings, c.forwards)
	}
	var _ = settings.Version
}

func TestRuntimeSettingsUpdatePreservesUntouchedOverrides(t *testing.T) {
	ctx := context.Background()
	extURL, _ := url.Parse("https://k9w.example.com")
	base := config.Config{
		ExternalURL:          extURL,
		Features:             config.Features{ReadOnly: false, AI: false},
		SessionIdle:          30 * time.Minute,
		SessionMax:           1 * time.Hour, // lower than stored session-idle-timeout (2h)
		ExecIdleTimeout:      15 * time.Minute,
		StateReadTimeout:     5 * time.Second,
		StateUnreadableAfter: 30 * time.Second,
		LogLevel:             slog.LevelInfo,
	}
	mem := store.NewMemoryBackend()
	snap, err := mem.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	initial := `{"version":1,"values":{"feature-ai":"false","session-idle-timeout":"2h","future-setting":"keep-me"}}`
	if err := mem.Save(ctx, snap, map[string][]byte{settingsSecretDataKey: []byte(initial)}); err != nil {
		t.Fatal(err)
	}

	// aiReady=false so feature-ai is non-live; session-idle-timeout (2h) > base.SessionMax (1h) conflicts.
	rs := mustRuntimeSettings(t, mem, &base, new(slog.LevelVar), false, false, slog.New(slog.DiscardHandler))
	if len(rs.Warnings()) == 0 {
		t.Fatal("expected diagnostic warnings for non-live/conflicting stored overrides")
	}

	// Save an unrelated setting (timezone): none of the untouched overrides may be dropped!
	if _, err := rs.Update(ctx, map[string]*string{"timezone": new("UTC")}); err != nil {
		t.Fatalf("Update(timezone): %v", err)
	}
	afterSnap, err := mem.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	saved, err := decodeRuntimeDoc(afterSnap.Data[settingsSecretDataKey])
	if err != nil {
		t.Fatalf("decode saved doc: %v", err)
	}
	for k, want := range map[string]string{
		"timezone":             "UTC",
		"feature-ai":           "false",
		"session-idle-timeout": "2h",
		"future-setting":       "keep-me",
	} {
		if saved[k] != want {
			t.Errorf("saved[%q] = %q, want %q (all=%v)", k, saved[k], want, saved)
		}
	}
}
