package app

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/go-openapi/strfmt"
	"github.com/prometheus/alertmanager/api/v2/models"
	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/pulses"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/ws"
)

func TestAIAnswersHelmManagedFieldsAndAuditsAKeyReset(t *testing.T) {
	err := aiError(slog.New(slog.DiscardHandler), ai.ErrFileField)
	if err.Status != http.StatusConflict || err.Code != "helm_managed" {
		t.Fatalf("%+v", err)
	}
	e := newAIApp(t)
	root := adminClient(t, e)
	before := len(e.audit.String())
	if r := root.do(http.MethodDelete, "/api/admin/ai/config?resetKeys=true", ""); r.status != http.StatusOK {
		t.Fatalf("%d %s", r.status, r.body)
	}
	if got := e.audit.String()[before:]; !strings.Contains(got, `"resetKeys=true"`) {
		t.Fatalf("audit %s", got)
	}
}

func TestShellAuditDetailKeepsTheTargetAndCutsWhatCannotBeDropped(t *testing.T) {
	got := wsDetail(ws.AuditEvent{Name: "web", Pod: "web-debug", Node: "n1"})
	if got != "pod=web-debug node=n1" {
		t.Fatalf("%q", got)
	}
	// Target fields go first; what is left and still too long is cut.
	got = wsDetail(ws.AuditEvent{Name: "web", Pod: "web-debug", SessionID: strings.Repeat("s", maxWSDetail)})
	if len(got) != maxWSDetail || !strings.HasPrefix(got, "session=sss") {
		t.Fatalf("%d %q", len(got), got)
	}
}

func TestNoAuditSinksMeansNoAuditRoute(t *testing.T) {
	if auditRoute(&config.Config{}, nil) != nil {
		t.Fatal("a route with nothing to read")
	}
}

func TestActivityRefusesWhatItCannotReadOrAttribute(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", "k9w:viewer")
	alice := e.client()
	alice.enroll("alice")
	deps := &activityDeps{
		svc:   e.app.Auth,
		read:  func(audit.Query) ([]audit.Entry, bool, error) { return nil, false, errors.New("disk") },
		now:   e.clock.Now,
		limit: newNetLimiter(10, time.Minute),
		reads: make(chan struct{}, 1),
	}
	call := func(query string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, e.origin+"/api/auth/activity", nil)
		req.URL.RawQuery = query
		req.AddCookie(&http.Cookie{Name: e.cookieName(), Value: alice.cookie})
		rec := httptest.NewRecorder()
		deps.activity(rec, req)
		return rec
	}
	if rec := call("limit=%zz"); rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "invalid query parameters") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if rec := call("limit=5"); rec.Code != http.StatusInternalServerError || !strings.Contains(rec.Body.String(), "audit_unavailable") {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if len(deps.reads) != 0 {
		t.Fatal("a failed read kept its slot")
	}
	// An account that went away after it was authenticated reads nothing.
	rec := httptest.NewRecorder()
	_, release, ok := deps.acquire(rec, httptest.NewRequest(http.MethodGet, "/", nil), "gone", e.clock.Now())
	if ok || release != nil || rec.Code != http.StatusUnauthorized || len(deps.reads) != 0 {
		t.Fatalf("ok=%t %d %s", ok, rec.Code, rec.Body)
	}
}

func TestAlertsWithoutANamespaceAreNotReadByNamespaceGrant(t *testing.T) {
	c := caller{res: clusters.Resolved{Grant: clusters.Grant{All: true}}}
	if (&amAPI{}).readNS(c, "") {
		t.Fatal("an alert without a namespace was readable as a namespace")
	}
}

func TestPendingSilencesAreListedNextToStartFirst(t *testing.T) {
	pending := func(id string, start int) *models.GettableSilence {
		s := amSilence(id, "pending")
		at := strfmt.DateTime(time.Unix(int64(start), 0))
		s.StartsAt = &at
		return s
	}
	list := models.GettableSilences{pending("later", 200), pending("soon", 100)}
	sortSilences(list)
	if *list[0].ID != "soon" || *list[1].ID != "later" {
		t.Fatalf("%s %s", *list[0].ID, *list[1].ID)
	}
}

// The forecast rule reads the cluster's metrics source: without one it says
// so, and a stored source that cannot be used is reported as unavailable.
func TestAlertsViewReportsTheMetricsSourceOfForecasts(t *testing.T) {
	ctx := context.Background()
	e := newClusterEnv(t)
	broken := store.NewMemoryBackend()
	snap, err := broken.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := broken.Save(ctx, snap, map[string][]byte{"metrics.cluster." + clusters.DefaultID: []byte("not json")}); err != nil {
		t.Fatal(err)
	}
	for name, c := range map[string]struct {
		sources    *metricsrc.Sources
		configured bool
	}{
		"no sources":     {nil, false},
		"none set":       {metricsrc.New(metricsrc.Options{Backend: store.NewMemoryBackend(), Log: slogDiscard()}), false},
		"unusable store": {metricsrc.New(metricsrc.Options{Backend: broken, Log: slogDiscard()}), true},
	} {
		a := &App{restore: &restoreWatch{}, keys: &store.Keys{}, sources: c.sources}
		svc, err := a.newAlerts(ctx, &config.Config{}, Deps{AlertsBackend: store.NewMemoryBackend()}, nil, e.app.Clusters, nil, audit.New(io.Discard), slogDiscard(), time.Now, nil)
		if err != nil {
			t.Fatal(err)
		}
		v, err := svc.View(ctx, clusters.DefaultID)
		svc.Close()
		if err != nil || v.ForecastMetricsConfigured != c.configured {
			t.Errorf("%s: configured=%t errors=%v err=%v", name, v.ForecastMetricsConfigured, v.Status.RuleErrors, err)
		}
		if got := v.Status.RuleErrors[alerts.KindDiskFillForecast]; c.configured && !strings.Contains(got, "unavailable") {
			t.Errorf("%s: rule error %q", name, got)
		}
	}
}

func TestAlertsPullRoutesWhenAStoreFails(t *testing.T) {
	pullState := newAMFlakyStore()
	e := newClusterEnvWithDeps(t, "", func(d *Deps) { d.AlertmanagerBackend = pullState })
	root := adminClient(t, e)
	src := &loadDiesAfterSave{Backend: store.NewMemoryBackend()}
	e.app.sources.Configure(src, e.app.keys.AI)
	const path = "/api/admin/clusters/default/alerts/pull"
	failed := func() int { return strings.Count(e.audit.String(), `"outcome":"failure"`) }

	expect(t, root.do(http.MethodPut, path, "{"), http.StatusBadRequest, "bad_request")

	src.down.Store(true)
	e.clock.Advance(20 * time.Second) // past the snapshot of the sources
	expect(t, root.do(http.MethodGet, path, ""), http.StatusServiceUnavailable, "unavailable")
	before := failed()
	expect(t, root.do(http.MethodPut, path, `{"enabled":true}`), http.StatusServiceUnavailable, "unavailable")
	if failed() != before+1 {
		t.Fatalf("a switch that was not stored: %s", e.audit.String())
	}

	// The switch is stored, then the store cannot be read back.
	src.down.Store(false)
	src.dieAfterSave.Store(true)
	expect(t, root.do(http.MethodPut, path, `{"enabled":true}`), http.StatusServiceUnavailable, "unavailable")
	if !strings.Contains(e.audit.String(), "alerts_pull=on") {
		t.Fatalf("the stored switch was not audited: %s", e.audit.String())
	}

	// The switch is on and readable, the pull's own snapshot is not.
	src.dieAfterSave.Store(false)
	src.down.Store(false)
	pullState.loadDown.Store(true)
	expect(t, root.do(http.MethodGet, path, ""), http.StatusServiceUnavailable, "unavailable")
}

// loadDiesAfterSave fails its reads while down, which it becomes by itself
// after a write when dieAfterSave is set.
type loadDiesAfterSave struct {
	store.Backend
	down, dieAfterSave atomic.Bool
}

func (b *loadDiesAfterSave) Load(ctx context.Context) (store.Snapshot, error) {
	if b.down.Load() {
		return store.Snapshot{}, errors.New("store down")
	}
	return b.Backend.Load(ctx)
}

func (b *loadDiesAfterSave) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	err := b.Backend.Save(ctx, base, data)
	if err == nil && b.dieAfterSave.Load() {
		b.down.Store(true)
	}
	return err
}

func TestShadowedRecordOfADeclaredClusterIsCleared(t *testing.T) {
	cfg := scratchFile(t, "clusters:\n  - id: prod\n    server: https://127.0.0.1:1\n    insecure: true\n    tokenFile: "+scratchFile(t, clusterToken)+"\n")
	e := newEnv(t, "--clusters-config="+cfg)
	root := adminClient(t, e)
	root.stepUp()
	before := len(e.audit.String())
	expect(t, root.do(http.MethodDelete, clustersPath+"/prod/shadowed", ""), http.StatusNoContent, "")
	expect(t, root.do(http.MethodDelete, clustersPath+"/nope/shadowed", ""), http.StatusNotFound, "unknown_cluster")
	got := e.audit.String()[before:]
	if !strings.Contains(got, `"name":"prod","outcome":"success","detail":"action=clear_shadowed_console_state"`) || !strings.Contains(got, `"name":"nope","outcome":"failure"`) {
		t.Fatalf("audit %s", got)
	}
}

func TestMattermostSecretIsRefusedWithoutAWindow(t *testing.T) {
	e := newClusterEnv(t, "--alerts")
	_, err := e.app.tgAPI.revealForChat(t.Context(), alerts.SecretTicket{Username: "alice", MMUserID: "mm1", Cluster: clusters.DefaultID, Namespace: "app", Name: "db-pass"})
	var refused *alerts.RevealRefused
	if !errors.As(err, &refused) {
		t.Fatalf("err = %v", err)
	}
	if got := e.audit.String(); !strings.Contains(got, "via=mattermost-chat mm_user=mm1 cluster=default reason=window_invalid") {
		t.Fatalf("audit %s", got)
	}
}

func TestAdminMattermostUnpairWhenTheStoreFails(t *testing.T) {
	ab := newAMFlakyStore()
	e := newEnvDeps(t, "", func(d *Deps) { d.AlertsBackend = ab }, "--alerts")
	root := adminClient(t, e)
	e.addUser("bob", "k9w:viewer")
	root.stepUp()
	ab.loadDown.Store(true)
	expect(t, root.do(http.MethodDelete, "/api/admin/users/bob/mattermost", ""), http.StatusServiceUnavailable, "unavailable")
	if strings.Contains(e.audit.String(), "channel=mattermost") {
		t.Fatal("an unpairing that did not happen was audited")
	}
}

func TestShutdownFlushReportsAnEventLogThatCannotBeWritten(t *testing.T) {
	logs := &syncBuffer{}
	shards := make([]store.Backend, len(store.EventsSecretNames()))
	flaky := make([]*amFlakyStore, len(shards))
	for i := range shards {
		flaky[i] = newAMFlakyStore()
		shards[i] = flaky[i]
	}
	e := newEnvDeps(t, "", func(d *Deps) {
		d.EventsBackends, d.Logger = shards, debugLogger(logs)
	})
	for _, b := range flaky {
		b.loadDown.Store(true)
		b.saveDown.Store(true)
	}
	e.app.events.Add(events.Event{User: "alice", Type: events.TypeAbnormal, Outcome: "denied"})
	e.app.Flush()
	if got := logs.String(); !strings.Contains(got, "events: cannot write the event log") {
		t.Fatalf("log %s", got)
	}
}

func TestNoticeTimeFallsBackToTheServerZoneWhenPreferencesCannotBeRead(t *testing.T) {
	tg := newAppNoticeTG(t)
	pref, logs := newAMFlakyStore(), &syncBuffer{}
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.TelegramAPI, d.AlertsTick = tg.URL, 20*time.Millisecond
		d.PrefsBackend, d.Logger = pref, debugLogger(logs)
	})
	root := adminClient(t, e)
	e.addUser("alice", "k9w:viewer")
	alice := e.client()
	secret, _ := alice.enroll("alice")
	root.stepUp()
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`), http.StatusOK, "")
	pairUserForNotices(t, e, alice, secret, 700, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return strings.Contains(m.Text, "Telegram account paired") })
	expect(t, alice.do(http.MethodPut, "/api/me/prefs", `{"prefs":{"k9w.timezone":"Asia/Ho_Chi_Minh"}}`), http.StatusNoContent, "")

	pref.loadDown.Store(true)
	expect(t, alice.post("/api/auth/telegram/notices/test", `{}`), http.StatusNoContent, "")
	m := tg.waitNotice(t, func(m appNoticeMsg) bool { return strings.Contains(m.Text, "test message") })
	if !strings.Contains(m.Text, " UTC\n") {
		t.Fatalf("zone of an unreadable preference:\n%s", m.Text)
	}
	if got := logs.String(); !strings.Contains(got, "alerts: cannot read user timezone preference") {
		t.Fatalf("log %s", got)
	}
}

func TestPulseTargetOfARemovedClusterHasNoClient(t *testing.T) {
	e := newClusterEnv(t, "--cluster-allow-cidrs=127.0.0.0/8")
	root := adminClient(t, e)
	root.stepUp()
	remote := newFakeKube(t)
	if r := root.post(clustersPath, addBody("east", remote.srv.URL, "")); r.status != http.StatusCreated {
		t.Fatalf("add: %d %s", r.status, r.body)
	}
	targets := e.app.pulseTargets()
	expect(t, root.do(http.MethodDelete, clustersPath+"/east", ""), http.StatusNoContent, "")
	for _, c := range targets {
		if c.ID != "east" {
			continue
		}
		if l, err := c.Client(); err == nil || l != nil {
			t.Fatalf("client of a removed cluster: %v %v", l, err)
		}
		return
	}
	t.Fatalf("east was not a target: %v", targets)
}

func TestDebugMigrationTakesTheGivenLegacySettings(t *testing.T) {
	on := true
	seed := (&App{}).debugMigrationSeed(&config.Config{}, Deps{LegacyDebug: &settings.LegacyDebug{NodeEnabled: &on, NodeNamespace: "ops", FeatureDebug: &on}})
	if !seed.HasLegacyKeys || !seed.NodeEnabled || seed.NodeNamespace != "ops" || !seed.FeatureDebug {
		t.Fatalf("%+v", seed)
	}
}

func TestDebugSweeperDeletesByTheCurrentPodTTL(t *testing.T) {
	t.Run("from the flags", func(t *testing.T) {
		e := newEnv(t, "--debug-sweeper", "--debug-pod-ttl=2h")
		if got := e.app.debugSweeper.TTLFn(); got != 2*time.Hour {
			t.Fatalf("ttl %s", got)
		}
	})
	t.Run("changed in the console", func(t *testing.T) {
		e := newClusterEnv(t, "--debug-sweeper")
		root := adminClient(t, e)
		root.stepUp()
		if r := put(root, `{"values":{"debug-pod-ttl":"3h"}}`); r.status != http.StatusOK {
			t.Fatalf("%d %s", r.status, r.body)
		}
		if got := e.app.debugSweeper.TTLFn(); got != 3*time.Hour {
			t.Fatalf("ttl %s", got)
		}
		r := root.do(http.MethodGet, "/api/admin/settings", "")
		if s, _ := r.json()["debugSweeper"].(map[string]any); s["enabled"] != true {
			t.Fatalf("%d %s", r.status, r.body)
		}
	})
	t.Run("without a client", func(t *testing.T) {
		logs := &syncBuffer{}
		e := newClusterEnvWithDeps(t, "", func(d *Deps) {
			f, err := kube.NewImpersonatingFactory(&rest.Config{Host: "https://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("not-pem")}}, "test", config.DefaultGroups, 0)
			if err != nil {
				t.Fatal(err)
			}
			d.Factory = f
			d.Logger = debugLogger(logs)
		}, "--debug-sweeper")
		root := adminClient(t, e)
		r := root.do(http.MethodGet, "/api/admin/settings", "")
		s, _ := r.json()["debugSweeper"].(map[string]any)
		if msg, _ := s["lastError"].(string); s["enabled"] != false || !strings.HasPrefix(msg, "cannot build cluster client: ") {
			t.Fatalf("%d %s", r.status, r.body)
		}
		if e.app.debugSweeper != nil || !strings.Contains(logs.String(), "sweeper disabled") {
			t.Fatalf("log %s", logs.String())
		}
	})
}

func TestClusterDebugViewInLocalModeFollowsTheFlags(t *testing.T) {
	e := newEnv(t, "--feature-debug")
	root := adminClient(t, e)
	r := root.do(http.MethodGet, clustersPath+"/default/debug", "")
	if r.status != http.StatusOK || r.json()["globalEnabled"] != true {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

// The traffic map reads the kind of metrics the server is told to use.
func TestTrafficMapAsksTheConfiguredSource(t *testing.T) {
	e := newClusterEnv(t, "--traffic-map", "--traffic-map-source=obi", "--ai-allow-cidrs=127.0.0.0/8")
	root := adminClient(t, e)
	prom := newFakeProm(t)
	if _, err := e.app.sources.Put(t.Context(), clusters.DefaultID, metricsrc.PutInput{Config: metricsrc.Config{Kind: metricsrc.KindPrometheus, URL: prom.srv.URL}}, "root"); err != nil {
		t.Fatal(err)
	}
	r := root.do(http.MethodGet, "/api/traffic", "")
	if r.status != http.StatusOK || r.json()["source"] != "obi" {
		t.Fatalf("%d %s", r.status, r.body)
	}
}

// usageCluster is a cluster API with one node at a quarter of its CPU and memory.
func usageCluster(t *testing.T) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.34.0"}`)
		case "/readyz":
			_, _ = io.WriteString(w, "ok")
		case "/api/v1/nodes":
			_, _ = io.WriteString(w, `{"kind":"Table","apiVersion":"meta.k8s.io/v1","metadata":{},"columnDefinitions":[{"name":"Name","type":"string"},{"name":"Status","type":"string"}],"rows":[{"cells":["n1","Ready"],"object":{"metadata":{"name":"n1"},"status":{"allocatable":{"cpu":"4","memory":"8Gi"}}}}]}`)
		case "/apis/metrics.k8s.io/v1beta1/nodes":
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"n1"},"usage":{"cpu":"1","memory":"2Gi"}}]}`)
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			_, _ = io.WriteString(w, `{"status":{"allowed":true}}`)
		default:
			_, _ = io.WriteString(w, `{"metadata":{},"items":[]}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// The CPU and memory of a cluster reach the header graph's history from the
// open header of a user and from the health check of the cluster.
func TestClusterUsageReachesTheGraphHistory(t *testing.T) {
	newUsageEnv := func(t *testing.T) *env {
		api := usageCluster(t)
		return newEnvDeps(t, "", func(d *Deps) {
			f, err := kube.NewImpersonatingFactory(&rest.Config{Host: api.URL}, "test", config.DefaultGroups, 0)
			if err != nil {
				t.Fatal(err)
			}
			d.Factory = f
		})
	}
	recorded := func(e *env) func() bool {
		return func() bool {
			u := e.app.pulses.Query("", pulses.QueryOptions{AllowUsage: true}).Usage
			if u == nil {
				return false
			}
			for _, v := range u.CPU {
				if v != nil && *v == 25 {
					return true
				}
			}
			return false
		}
	}
	t.Run("header figures", func(t *testing.T) {
		e := newUsageEnv(t)
		conn := adminClient(t, e).mustDial()
		if f := send(t, conn, `{"op":"stats","id":"s"}`); f.T != "stats" {
			t.Fatalf("%+v", f)
		}
		waitFor(t, "the polled usage in the history", recorded(e))
	})
	t.Run("health check", func(t *testing.T) {
		e := newUsageEnv(t)
		e.app.StartMonitor(t.Context())
		waitFor(t, "the checked usage in the history", recorded(e))
	})
}

// Switching node debug off ends a node debug session that is still starting.
func TestNodeDebugSwitchedOffEndsTheOpenSession(t *testing.T) {
	api := usageCluster(t)
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		f, err := kube.NewImpersonatingFactory(&rest.Config{Host: api.URL}, "test", config.DefaultGroups, 0)
		if err != nil {
			t.Fatal(err)
		}
		d.Factory = f
	}, "--feature-exec", "--feature-debug", `--debug-clusters={"default":{"enabled":true,"node":{"enabled":true,"namespace":"ops"}}}`)
	root := adminClient(t, e)
	root.stepUp()
	cfg := e.app.runtime.Effective()
	cfg.Debug.NodeEnabled = true
	e.app.runtime.applyLiveSideEffects(cfg, nil, nil)

	conn := root.mustDial()
	if err := conn.Write(t.Context(), websocket.MessageText, []byte(`{"op":"debug","id":"d","mode":"node","node":"n1","profile":"general","image":"`+config.DefaultDebugImages[0].Image+`","cols":80,"rows":24}`)); err != nil {
		t.Fatal(err)
	}
	readUntil := func(part string) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		for {
			_, b, err := conn.Read(ctx)
			if err != nil {
				t.Fatalf("waiting for %q: %v", part, err)
			}
			if strings.Contains(string(b), part) {
				return
			}
		}
	}
	readUntil(`"text":"starting"`)

	cfg.Debug.NodeEnabled = false
	e.app.runtime.applyLiveSideEffects(cfg, nil, nil)
	readUntil("node debug was disabled on this server")
}

// scratchFile writes content to a new file of the test and returns its path.
func scratchFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
