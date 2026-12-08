package app

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/history"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/stats"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/volstats"
)

type failingWriter struct{ err error }

func (f failingWriter) Write([]byte) (int, error) { return 0, f.err }

type failingBackend struct {
	loadErr error
	saveErr error
}

func (b failingBackend) Load(context.Context) (store.Snapshot, error) {
	if b.loadErr != nil {
		return store.Snapshot{}, b.loadErr
	}
	return store.Snapshot{Data: map[string][]byte{}}, nil
}

func (b failingBackend) Save(context.Context, store.Snapshot, map[string][]byte) error {
	return b.saveErr
}

type stubVolumeStats struct{}

func (stubVolumeStats) Acquire() func() { return func() {} }
func (stubVolumeStats) Snapshot() (map[string]volstats.Usage, <-chan struct{}) {
	return nil, nil
}

func TestSinksAuditAuditAPIAuthStatsConvRetry(t *testing.T) {
	// sinks.go:97 — Fanout error callback logs when a sink writer fails.
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))
	sinks, err := newAuditSinks(&config.Config{Mode: config.ModeDev}, failingWriter{errors.New("broken pipe")}, "", nil, log, time.Now)
	if err != nil {
		t.Fatal(err)
	}
	defer sinks.close()
	_, _ = sinks.out.Write([]byte("{\"action\":\"login\"}\n"))
	if !strings.Contains(logBuf.String(), "events cannot be written to one of the sinks") {
		t.Fatalf("expected fanout error log, got: %s", logBuf.String())
	}

	// auditapi.go:49 — auditReader includes webhook host in cluster mode.
	_, meta := auditReader(&config.Config{
		Mode:         config.ModeInCluster,
		AuditWebhook: config.AuditWebhook{URL: "https://siem.example.com/ingest/secret-path"},
	}, &auditSinks{ring: audit.NewRing(10, time.Now())})
	if meta["webhook"] != "siem.example.com" {
		t.Fatalf("webhook meta = %v, want siem.example.com", meta["webhook"])
	}

	// auditapi.go:93 — auditHandler parses a valid ?before= RFC3339Nano parameter.
	var gotBefore time.Time
	h := auditHandler(func(q audit.Query) ([]audit.Entry, bool, error) {
		gotBefore = q.Before
		return nil, false, nil
	}, map[string]any{"source": "memory"})
	req := httptest.NewRequest(http.MethodGet, "/api/admin/audit?before=2026-05-01T12:00:00Z", nil)
	rec := httptest.NewRecorder()
	if err := h(rec, req, auth.Session{}); err != nil {
		t.Fatalf("auditHandler before: %v", err)
	}
	if gotBefore.IsZero() || gotBefore.UTC().Format(time.RFC3339) != "2026-05-01T12:00:00Z" {
		t.Fatalf("gotBefore = %v", gotBefore)
	}

	// auth.go:90 — coded maps unknown errors to errNoSession.
	if got := coded(errors.New("something else")); got != errNoSession {
		t.Fatalf("coded = %v, want errNoSession", got)
	}

	// auth.go:148 — StepUp returns false when the session's identity fails factory.CheckIdentity.
	e := newClusterEnv(t)
	c := adminClient(t, e)
	// A dev factory rejects impersonation in CheckIdentity, exercising line 148 after Revalidate+CheckStepUp pass.
	devFac := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	a := &Auth{svc: e.app.Auth, factory: devFac, log: slog.New(slog.DiscardHandler)}
	reqStep := httptest.NewRequest(http.MethodGet, e.origin+"/", nil)
	reqStep.AddCookie(&http.Cookie{Name: e.cookieName(), Value: c.cookie})
	var stepOK bool
	var stepUntil time.Time
	a.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		stepUntil, stepOK = a.StepUp(r)
	})).ServeHTTP(httptest.NewRecorder(), reqStep)
	if stepOK || !stepUntil.IsZero() {
		t.Fatalf("StepUp should fail when CheckIdentity fails: %v %v", stepUntil, stepOK)
	}

	// statsapi.go:19 — suspectedAttack parses valid IP into SourceIP.
	ev := suspectedAttack(stats.Alert{User: "alice", IP: "203.0.113.7", Signal: "brute", Count: 5, Window: 5 * time.Minute})
	if ev.SourceIP != netip.MustParseAddr("203.0.113.7") {
		t.Fatalf("SourceIP = %v", ev.SourceIP)
	}

	// convretry.go:82-84 — stop cancels a retry while waiting on the timer.
	origBase := convRetryBase
	convRetryBase = time.Hour
	t.Cleanup(func() { convRetryBase = origBase })
	var cr convRetry
	cr.start("alice", time.Now(), slog.New(slog.DiscardHandler), func(context.Context, time.Time) error {
		return errors.New("should not run")
	})
	cr.stop()
	convRetryBase = origBase
}

func TestReplicasCentralStateAndConvBranches(t *testing.T) {
	ctx := context.Background()
	// centralConv: UsersBackend != nil with ConvBackends == nil returns nil, nil.
	shards, err := centralConv(ctx, Deps{UsersBackend: store.NewMemoryBackend()})
	if err != nil || shards != nil {
		t.Fatalf("centralConv with UsersBackend: %v %v", shards, err)
	}

	// centralConv: inClusterConvBackends succeeds.
	origConv := inClusterConvBackends
	t.Cleanup(func() { inClusterConvBackends = origConv })
	inClusterConvBackends = func(string) ([]store.Backend, error) {
		return []store.Backend{store.NewMemoryBackend()}, nil
	}
	shards, err = centralConv(ctx, Deps{})
	if err != nil || len(shards) != 1 {
		t.Fatalf("centralConv in-cluster ok: %v %v", shards, err)
	}
	inClusterConvBackends = origConv

	// centralState: AI enabled and centralConv fails -> propagates error.
	cfg := &config.Config{Mode: config.ModeInCluster, Features: config.Features{AI: true}}
	_, err = centralState(ctx, cfg, Deps{
		UsersBackend: store.NewMemoryBackend(),
		ConvBackends: []store.Backend{failingBackend{loadErr: errors.New("shard 0 unreadable")}},
	})
	if err == nil || !strings.Contains(err.Error(), "shard 0 unreadable") {
		t.Fatalf("centralState AI conv err = %v", err)
	}
}

func TestObjBackupCredsMarshalError(t *testing.T) {
	key := make([]byte, 32)
	cs := &credsStore{path: filepath.Join(t.TempDir(), "creds.json"), key: key}
	// Year > 9999 causes time.Time.MarshalJSON inside json.MarshalIndent to fail.
	err := cs.save(webCreds{
		AccessKeyID: "AKIAIOSFODNN7EXAMPLE",
		Secret:      "wJalrXUtnFEMI/K7MDENG/bPxRfiCYEXAMPLEKEY",
		Updated:     time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC),
		By:          "admin",
	})
	if err == nil {
		t.Fatal("expected json.MarshalIndent error for year 10000")
	}
}

func TestPrefsNewAndDropBranches(t *testing.T) {
	ctx := context.Background()
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))

	// Dev mode returns nil.
	if p := newPrefs(ctx, &config.Config{Dev: true}, Deps{}, log, time.Now); p != nil {
		t.Fatalf("dev newPrefs = %v, want nil", p)
	}

	// Local mode with empty UsersFile and no explicit backends hits default -> nil.
	if p := newPrefs(ctx, &config.Config{Mode: config.ModeLocal}, Deps{}, log, time.Now); p != nil {
		t.Fatalf("local empty newPrefs = %v, want nil", p)
	}

	// In-cluster mode: secret backend fails -> logs warn and returns nil.
	origSecret := inClusterSecretBackend
	t.Cleanup(func() { inClusterSecretBackend = origSecret })
	inClusterSecretBackend = func(string, string) (store.Backend, error) {
		return failingBackend{loadErr: errors.New("forbidden")}, nil
	}
	if p := newPrefs(ctx, &config.Config{Mode: config.ModeInCluster}, Deps{}, log, time.Now); p != nil {
		t.Fatalf("in-cluster failing newPrefs = %v, want nil", p)
	}
	if !strings.Contains(logBuf.String(), "cannot read the Secret") {
		t.Fatalf("expected warn log, got %s", logBuf.String())
	}

	// In-cluster mode: secret backend loads cleanly -> returns store.
	inClusterSecretBackend = func(string, string) (store.Backend, error) {
		return store.NewMemoryBackend(), nil
	}
	if p := newPrefs(ctx, &config.Config{Mode: config.ModeInCluster}, Deps{}, log, time.Now); p == nil {
		t.Fatal("in-cluster ok newPrefs = nil")
	}
	inClusterSecretBackend = origSecret

	// dropPrefs logs on delete failure.
	logBuf.Reset()
	badPrefs := prefs.New(failingBackend{loadErr: errors.New("store down")}, time.Now)
	dropPrefs(ctx, badPrefs, "alice", log)
	if !strings.Contains(logBuf.String(), "cannot delete the preferences") {
		t.Fatalf("expected dropPrefs error log, got %s", logBuf.String())
	}
}

func TestHistoryAndHistoryAPIBranches(t *testing.T) {
	ctx := context.Background()
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))
	fac := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})

	// historyShards: explicit HistoryBackends.
	custom := make([]store.Backend, store.HistoryShards)
	for i := range custom {
		custom[i] = store.NewMemoryBackend()
	}
	gotShards, err := historyShards(ctx, &config.Config{}, Deps{HistoryBackends: custom})
	if err != nil || len(gotShards) != store.HistoryShards {
		t.Fatalf("custom historyShards: %v %v", len(gotShards), err)
	}

	// historyShards: ModeLocal MkdirAll failure (file in place of history dir) -> newHistory disables feature.
	tmp := t.TempDir()
	if err := os.WriteFile(filepath.Join(tmp, "history"), []byte("block"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgBadLocal := &config.Config{Mode: config.ModeLocal, UsersFile: filepath.Join(tmp, "users.json"), Features: config.Features{History: true}}
	if rec := newHistory(ctx, cfgBadLocal, Deps{}, fac, nil, log, time.Now); rec != nil || cfgBadLocal.Features.History {
		t.Fatalf("expected nil recorder and disabled feature: rec=%v enabled=%v", rec, cfgBadLocal.Features.History)
	}

	// historyShards: ModeInCluster — backend creation error, load error, and success.
	origSecret := inClusterSecretBackend
	t.Cleanup(func() { inClusterSecretBackend = origSecret })
	inClusterSecretBackend = func(string, string) (store.Backend, error) {
		return nil, errors.New("no pod")
	}
	if _, err := historyShards(ctx, &config.Config{Mode: config.ModeInCluster}, Deps{}); err == nil || !strings.Contains(err.Error(), "no pod") {
		t.Fatalf("in-cluster create err = %v", err)
	}
	inClusterSecretBackend = func(string, string) (store.Backend, error) {
		return failingBackend{loadErr: errors.New("read failed")}, nil
	}
	if _, err := historyShards(ctx, &config.Config{Mode: config.ModeInCluster}, Deps{}); err == nil || !strings.Contains(err.Error(), "read failed") {
		t.Fatalf("in-cluster load err = %v", err)
	}
	inClusterSecretBackend = func(string, string) (store.Backend, error) {
		return store.NewMemoryBackend(), nil
	}
	cfgCluster := &config.Config{Mode: config.ModeInCluster, Features: config.Features{History: true}, ProtectedNamespaces: []string{"k9w"}}
	rec := newHistory(ctx, cfgCluster, Deps{}, fac, nil, log, time.Now)
	if rec == nil {
		t.Fatal("expected in-cluster history recorder")
	}
	// Cover the Own callback in history.go:49.
	_ = rec.Own(kube.GVR{Version: "v1", Resource: "secrets"}, "k9w", "k9w-users")
	inClusterSecretBackend = origSecret

	// historyAPI: view/get and put when store fails.
	failShards := make([]store.Backend, store.HistoryShards)
	for i := range failShards {
		failShards[i] = failingBackend{loadErr: errors.New("io error"), saveErr: errors.New("io error")}
	}
	failRec := history.New(history.Options{Shards: failShards, Client: fac.OwnClient, Logger: log, Now: time.Now})
	e := newClusterEnv(t)
	hapi := &historyAPI{
		rec:   func() *history.Recorder { return failRec },
		svc:   e.app.Auth,
		audit: audit.New(io.Discard),
		log:   log,
		now:   time.Now,
	}
	if err := hapi.get(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, historyPath, nil), auth.Session{Username: "admin"}); err != errHistoryStore {
		t.Fatalf("historyAPI.get err = %v, want errHistoryStore", err)
	}
	putReq := httptest.NewRequest(http.MethodPut, historyPath, strings.NewReader(`{"secrets":true}`))
	if err := hapi.put(httptest.NewRecorder(), putReq, auth.Session{Username: "admin"}); err != errHistoryStore {
		t.Fatalf("historyAPI.put err = %v, want errHistoryStore", err)
	}

	// historyAPI: put with cancelled context while SecretsStatus is WatchStarting.
	// A fake k8s server that blocks on /api/v1/secrets keeps the watch in WatchStarting.
	blockDone := make(chan struct{})
	slowAPI := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-blockDone:
		case <-r.Context().Done():
		}
	}))
	defer slowAPI.Close()
	defer close(blockDone)
	slowFac := kube.NewDevFactoryForConfig(&rest.Config{Host: slowAPI.URL})
	memShards := make([]store.Backend, store.HistoryShards)
	for i := range memShards {
		memShards[i] = store.NewMemoryBackend()
	}
	slowRec := history.New(history.Options{Shards: memShards, Client: slowFac.OwnClient, Logger: log, Now: time.Now})
	recCtx, recCancel := context.WithCancel(context.Background())
	defer recCancel()
	slowRec.Start(recCtx)
	hapiSlow := &historyAPI{
		rec:   func() *history.Recorder { return slowRec },
		svc:   e.app.Auth,
		audit: audit.New(io.Discard),
		log:   log,
		now:   time.Now,
	}
	rctx, rcancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer rcancel()
	reqCancel := httptest.NewRequest(http.MethodPut, historyPath, strings.NewReader(`{"secrets":true}`)).WithContext(rctx)
	if err := hapiSlow.put(httptest.NewRecorder(), reqCancel, auth.Session{Username: "admin"}); err != nil {
		t.Fatalf("historyAPI.put cancelled = %v, want nil", err)
	}
}

func TestAlertsAndAlertsAPIBranches(t *testing.T) {
	ctx := context.Background()
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))

	// groupAssistant.reader / Ask error when primary factory rejects identity (bad CA PEM).
	badAlertsFac := kube.NewDevFactoryForConfig(&rest.Config{Host: "https://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("not-pem")}})
	reg := clusters.New(badAlertsFac, nil, clusters.Options{NoBackgroundChecks: true})
	ga := groupAssistant{cfg: &config.Config{}, reg: reg}
	ans := ga.Ask(ctx, alerts.Question{Identity: alerts.GroupIdentity{Role: "viewer"}})
	if !strings.Contains(ans.Text, "cannot reach the cluster") {
		t.Fatalf("groupAssistant Ask error = %+v", ans)
	}

	// alertsBackend: central, d.AlertsBackend, cfg.UsersFile, and error.
	mem := store.NewMemoryBackend()
	if b, err := alertsBackend(&config.Config{}, Deps{}, mem); err != nil || b != mem {
		t.Fatalf("alertsBackend central: %v %v", b, err)
	}
	if b, err := alertsBackend(&config.Config{}, Deps{AlertsBackend: mem}, nil); err != nil || b != mem {
		t.Fatalf("alertsBackend dep: %v %v", b, err)
	}
	if b, err := alertsBackend(&config.Config{UsersFile: filepath.Join(t.TempDir(), "users.json")}, Deps{}, nil); err != nil || b == nil {
		t.Fatalf("alertsBackend file: %v %v", b, err)
	}
	if _, err := alertsBackend(&config.Config{}, Deps{}, nil); err == nil {
		t.Fatal("expected alertsBackend error when no store configured")
	}

	// newAlerts: backend error, alerts.New error (missing token file), and non-nil VolumeStats.
	a := &App{restore: &restoreWatch{}, keys: &store.Keys{}}
	if _, err := a.newAlerts(&config.Config{}, Deps{}, nil, reg, nil, audit.New(io.Discard), log, time.Now); err == nil {
		t.Fatal("expected newAlerts backend error")
	}
	svcWithVol, err := a.newAlerts(&config.Config{}, Deps{AlertsBackend: mem}, nil, reg, stubVolumeStats{}, audit.New(io.Discard), log, time.Now)
	if err != nil {
		t.Fatalf("newAlerts with VolumeStats: %v", err)
	}
	svcWithVol.Close()

	// alertsAPI when alerts == nil (get, putEnabled, putToken, deleteToken, put, unlink, test).
	e := newClusterEnv(t)
	offAPI := &alertsAPI{svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, limit: newNetLimiter(alertTestsPerMinute, time.Minute)}
	getRec := httptest.NewRecorder()
	if err := offAPI.get(getRec, httptest.NewRequest(http.MethodGet, "/api/admin/alerts", nil), auth.Session{}); err != nil || !strings.Contains(getRec.Body.String(), `"enabled":false`) {
		t.Fatalf("off get: %v %s", err, getRec.Body.String())
	}
	if err := offAPI.putEnabled(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/alerts/enabled", strings.NewReader(`{"enabled":true}`)), auth.Session{}); err != errAlertsOff {
		t.Fatalf("off putEnabled: %v", err)
	}
	if err := offAPI.putToken(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/alerts/token", strings.NewReader(`{"token":"x"}`)), auth.Session{}); err != errAlertsOff {
		t.Fatalf("off putToken: %v", err)
	}
	if err := offAPI.deleteToken(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/api/admin/alerts/token", nil), auth.Session{}); err != errAlertsOff {
		t.Fatalf("off deleteToken: %v", err)
	}
	if err := offAPI.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/alerts/settings", strings.NewReader(`{}`)), auth.Session{}); err != errAlertsOff {
		t.Fatalf("off put: %v", err)
	}
	if err := offAPI.unlink(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/api/admin/alerts/link", nil), auth.Session{}); err != errAlertsOff {
		t.Fatalf("off unlink: %v", err)
	}
	if err := offAPI.test(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/alerts/test", nil), auth.Session{}); err != errAlertsOff {
		t.Fatalf("off test: %v", err)
	}

	// alertsAPI when alerts store fails (get, put, linkCode, unlink) + test rate limit + Telegram failure.
	var tgFail atomic.Bool
	tgSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tgFail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"ok":false,"description":"upstream error"}`)
			return
		}
		_, _ = io.WriteString(w, `{"ok":true,"result":{"message_id":1}}`)
	}))
	defer tgSrv.Close()
	tokFile := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(tokFile, []byte(botToken), 0o600); err != nil {
		t.Fatal(err)
	}
	failStoreSvc, err := alerts.New(alerts.Options{
		Backend:   failingBackend{loadErr: errors.New("store down"), saveErr: errors.New("store down")},
		Enabled:   true,
		TokenFile: tokFile, APIBase: tgSrv.URL, Logger: log, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	failAPI := &alertsAPI{alerts: failStoreSvc, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, limit: newNetLimiter(alertTestsPerMinute, time.Minute)}
	sess := auth.Session{Username: "admin"}
	for name, call := range map[string]func() error{
		"get": func() error {
			return failAPI.get(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/admin/alerts", nil), sess)
		},
		"put": func() error {
			return failAPI.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/alerts/settings", strings.NewReader(`{"repeatHours":1,"maxPerHour":5,"identity":{"role":"viewer"}}`)), sess)
		},
		"linkCode": func() error {
			return failAPI.linkCode(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/alerts/link-code", nil), sess)
		},
		"unlink": func() error {
			return failAPI.unlink(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/api/admin/alerts/link", nil), sess)
		},
		"test": func() error {
			return failAPI.test(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/alerts/test", nil), sess)
		},
		"putEnabled": func() error {
			return failAPI.putEnabled(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/alerts/enabled", strings.NewReader(`{"enabled":true}`)), sess)
		},
	} {
		err := call()
		var ae *auth.Error
		if !errors.As(err, &ae) || ae.Code != "unavailable" {
			t.Fatalf("failAPI %s = %v, want unavailable", name, err)
		}
	}

	// tokenError: ErrNoTokenKey (501) and store failure (503).
	noKeySvc, err := alerts.New(alerts.Options{
		Backend: store.NewMemoryBackend(),
		Enabled: true, APIBase: tgSrv.URL, Logger: log, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	noKeyAPI := &alertsAPI{alerts: noKeySvc, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, limit: newNetLimiter(alertTestsPerMinute, time.Minute)}
	var tokenAE *auth.Error
	if err := noKeyAPI.putToken(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/alerts/token", strings.NewReader(`{"token":"`+botToken+`"}`)), sess); !errors.As(err, &tokenAE) || tokenAE.Code != "token_unavailable" {
		t.Fatalf("noKey putToken = %v, want token_unavailable", err)
	}
	tokFailSvc, err := alerts.New(alerts.Options{
		Backend:  failingBackend{loadErr: errors.New("store down"), saveErr: errors.New("store down")},
		Enabled:  true,
		TokenKey: bytes.Repeat([]byte{7}, store.KeySize),
		APIBase:  tgSrv.URL, Logger: log, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	tokFailAPI := &alertsAPI{alerts: tokFailSvc, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, limit: newNetLimiter(alertTestsPerMinute, time.Minute)}
	if err := tokFailAPI.deleteToken(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/api/admin/alerts/token", nil), sess); !errors.As(err, &tokenAE) || tokenAE.Code != "unavailable" {
		t.Fatalf("tokFail deleteToken = %v, want unavailable", err)
	}

	// save-only failure (Load succeeds so off() sees Enabled=true, then Save fails in put/linkCode/unlink).
	saveFailSvc, err := alerts.New(alerts.Options{
		Backend:   failingBackend{saveErr: errors.New("store down")},
		Enabled:   true,
		TokenFile: tokFile, APIBase: tgSrv.URL, Logger: log, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	saveFailAPI := &alertsAPI{alerts: saveFailSvc, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, limit: newNetLimiter(alertTestsPerMinute, time.Minute)}
	for name, call := range map[string]func() error{
		"put": func() error {
			return saveFailAPI.put(httptest.NewRecorder(), httptest.NewRequest(http.MethodPut, "/api/admin/alerts/settings", strings.NewReader(`{"repeatHours":1,"maxPerHour":5,"identity":{"role":"viewer"}}`)), sess)
		},
		"linkCode": func() error {
			return saveFailAPI.linkCode(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/alerts/link-code", nil), sess)
		},
		"unlink": func() error {
			return saveFailAPI.unlink(httptest.NewRecorder(), httptest.NewRequest(http.MethodDelete, "/api/admin/alerts/link", nil), sess)
		},
	} {
		err := call()
		var ae *auth.Error
		if !errors.As(err, &ae) || ae.Code != "unavailable" {
			t.Fatalf("saveFailAPI %s = %v, want unavailable", name, err)
		}
	}

	// test: telegram 500 error (non-ErrNotLinked) and rate limit exceeded.
	tgMem := store.NewMemoryBackend()
	tgSnap, err := tgMem.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := tgMem.Save(ctx, tgSnap, map[string][]byte{
		"link": []byte(`{"chatId":42,"title":"Ops"}`),
	}); err != nil {
		t.Fatal(err)
	}
	tgSvc, err := alerts.New(alerts.Options{
		Backend:   tgMem,
		Enabled:   true,
		TokenFile: tokFile, APIBase: tgSrv.URL, Logger: log, Now: time.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	tgAPI := &alertsAPI{alerts: tgSvc, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, limit: newNetLimiter(alertTestsPerMinute, time.Minute)}
	tgFail.Store(true)
	err = tgAPI.test(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/alerts/test", nil), sess)
	var ae *auth.Error
	if !errors.As(err, &ae) || ae.Code != "telegram_failed" {
		t.Fatalf("tgAPI test err = %v, want telegram_failed", err)
	}
	// Exhaust rate limiter (alertTestsPerMinute=6; 1 already used above -> 5 more allowed, 7th hits 429).
	for range alertTestsPerMinute - 1 {
		_ = tgAPI.test(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/alerts/test", nil), sess)
	}
	err = tgAPI.test(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/api/admin/alerts/test", nil), sess)
	if !errors.As(err, &ae) || ae.Code != "rate_limited" {
		t.Fatalf("rate limit err = %v, want rate_limited", err)
	}
}

func TestRightSizingBranches(t *testing.T) {
	ctx := context.Background()
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))
	fac := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})

	// Feature off -> nil.
	if e := newRightSizing(ctx, &config.Config{}, Deps{}, fac, "", time.Now, log); e != nil {
		t.Fatalf("feature off: %v", e)
	}

	// Explicit RightSizingBackend.
	cfgOn := &config.Config{Features: config.Features{RightSizing: true}, RightSizing: config.RightSizing{SampleInterval: time.Minute, RetentionDays: 7}}
	if e := newRightSizing(ctx, cfgOn, Deps{RightSizingBackend: store.NewMemoryBackend()}, fac, "", time.Now, log); e == nil {
		t.Fatal("expected engine with explicit backend")
	}

	// In-cluster secret failure (falls back to memory) and success.
	origSecret := inClusterSecretBackend
	t.Cleanup(func() { inClusterSecretBackend = origSecret })
	inClusterSecretBackend = func(string, string) (store.Backend, error) {
		return failingBackend{loadErr: errors.New("no secret")}, nil
	}
	cfgCluster := &config.Config{Mode: config.ModeInCluster, Features: config.Features{RightSizing: true}, RightSizing: config.RightSizing{SampleInterval: time.Minute, RetentionDays: 7}}
	if e := newRightSizing(ctx, cfgCluster, Deps{}, fac, "", time.Now, log); e == nil {
		t.Fatal("expected fallback in-memory engine")
	}
	if !strings.Contains(logBuf.String(), "cannot read the Secret") {
		t.Fatalf("expected warn log: %s", logBuf.String())
	}
	inClusterSecretBackend = func(string, string) (store.Backend, error) {
		return store.NewMemoryBackend(), nil
	}
	if e := newRightSizing(ctx, cfgCluster, Deps{}, fac, "", time.Now, log); e == nil {
		t.Fatal("expected in-cluster engine")
	}
	inClusterSecretBackend = origSecret

	// sampleCluster: factory.Own() error (bad TLS CA PEM).
	badFac := kube.NewDevFactoryForConfig(&rest.Config{Host: "https://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("not-pem")}})
	if _, err := sampleCluster(badFac)(ctx); err == nil {
		t.Fatal("expected sampleCluster Own error")
	}
	// sampleCluster: metrics OK, PodWorkloads fails (500).
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Path == "/apis/metrics.k8s.io/v1beta1/pods" {
			_, _ = io.WriteString(w, `{"items":[]}`)
			return
		}
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `{"kind":"Status","status":"Failure","message":"pods down","code":500}`)
	}))
	defer srv.Close()
	if _, err := sampleCluster(kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL}))(ctx); err == nil {
		t.Fatal("expected sampleCluster PodWorkloads error")
	}

	// promSource: configured Prometheus returns samples and errors.
	var failProm atomic.Bool
	promSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if failProm.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"status":"error","error":"boom"}`)
			return
		}
		_, _ = io.WriteString(w, `{"status":"success","data":{"resultType":"vector","result":[{"metric":{"namespace":"ns","pod":"p-0","container":"c"},"value":[1700000000,"0.5"]}]}}`)
	}))
	defer promSrv.Close()
	aiSvc, err := ai.NewService(ai.Options{
		Config: &ai.Config{
			Providers: []ai.ProviderConfig{{ID: "local", Type: "openai", BaseURL: "http://127.0.0.1:1/v1", AllowInsecure: true, Models: []ai.ModelConfig{{ID: "m"}}}},
			Metrics:   ai.MetricsConfig{Prometheus: &ai.PrometheusConfig{URL: promSrv.URL}},
		},
		Reader:         func(kube.Identity) (ai.Reader, error) { return nil, nil },
		PromHTTPClient: promSrv.Client(),
	})
	if err != nil {
		t.Fatal(err)
	}
	q := promSource(aiSvc)()
	if q == nil {
		t.Fatal("expected non-nil promSource query")
	}
	samples, err := q(ctx, "up")
	if err != nil || len(samples) != 1 || samples[0].Value != 0.5 || samples[0].Labels["pod"] != "p-0" {
		t.Fatalf("promSource ok: %+v %v", samples, err)
	}
	failProm.Store(true)
	if _, err := q(ctx, "up"); err == nil {
		t.Fatal("expected promSource error")
	}

	// rightSizingText: success and Usage error.
	engOK := rightsizing.New(rightsizing.Options{Now: time.Now, Logger: log})
	txt, err := rightSizingText(engOK)(ctx, kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"}, kube.Object{"metadata": map[string]any{"namespace": "ns", "name": "web"}})
	if err != nil || txt == "" {
		t.Fatalf("rightSizingText ok: %q %v", txt, err)
	}
	engErr := rightsizing.New(rightsizing.Options{
		Now:     time.Now,
		Logger:  log,
		Backend: failingBackend{loadErr: errors.New("rs store down")},
	})
	if _, err := rightSizingText(engErr)(ctx, kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"}, kube.Object{}); err == nil {
		t.Fatal("expected rightSizingText Usage error")
	}
}
