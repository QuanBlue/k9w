package app

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
	"k8s.io/client-go/rest"
)

// toggleBackend wraps a MemoryBackend so tests can fail Load or Save on demand.
type toggleBackend struct {
	store.Backend
	failLoad atomic.Bool
	failSave atomic.Bool
	// failLoadAfterSave flips failLoad to true right after a successful Save.
	failLoadAfterSave atomic.Bool
}

func (b *toggleBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.failLoad.Load() {
		return store.Snapshot{}, errors.New("backend read failed")
	}
	return b.Backend.Load(ctx)
}

func (b *toggleBackend) Save(ctx context.Context, snap store.Snapshot, data map[string][]byte) error {
	if b.failSave.Load() {
		return errors.New("backend write failed")
	}
	err := b.Backend.Save(ctx, snap, data)
	if err == nil && b.failLoadAfterSave.Load() {
		b.failLoadAfterSave.Store(false)
		b.failLoad.Store(true)
	}
	return err
}

func TestMetricsAndClusterAICoveragePaths(t *testing.T) {
	ctx := context.Background()

	// 1. --metrics-config load failure stops App startup.
	cfgBad, err := config.Load([]string{
		"--kubeconfig=/unused", "--users-file=/unused/users.json",
		"--external-url", "http://127.0.0.1:8080",
		"--metrics-config", "/nonexistent/metrics-config-does-not-exist.yaml",
	}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	fkBad := newFakeKube(t)
	facBad, err := kube.NewImpersonatingFactory(&rest.Config{Host: fkBad.srv.URL}, "test", cfgBad.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := New(ctx, cfgBad, Deps{Factory: facBad, UsersBackend: store.NewMemoryBackend(), KeysBackend: store.NewMemoryBackend(), Audit: io.Discard}); err == nil || !strings.Contains(err.Error(), "metrics config") {
		t.Fatalf("expected New to fail on missing --metrics-config, got %v", err)
	}

	// 2. settingsState in-cluster fallback error when neither SettingsBackend nor UsersBackend is set.
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	if _, err := settingsState(ctx, Deps{}); err == nil {
		t.Fatal("expected settingsState error without in-cluster config")
	}

	// 3. Full App with AI on, toggleable ClustersBackend, and a remote cluster.
	tb := &toggleBackend{Backend: store.NewMemoryBackend()}
	e := newEnvDeps(t, "", func(d *Deps) {
		d.ClustersBackend = tb
		d.AIConfig = testAIConfig(t)
		d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return answerProvider{}, nil }
	}, "--feature-ai", "--rightsizing", "--ai-allow-cidrs=127.0.0.1/32")
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()

	// groupAssistant.Models() delegates to ai.UsableModels.
	if got := (groupAssistant{ai: e.app.ai}).Models(); len(got) == 0 {
		t.Fatal("groupAssistant.Models returned empty")
	}

	// Unknown cluster -> 404 on GET/PUT rightsizing and GET/PUT ai.
	expect(t, root.do("GET", clustersPath+"/nope/rightsizing", ""), 404, "unknown_cluster")
	expect(t, root.do("PUT", clustersPath+"/nope/rightsizing", `{"enabled":true}`), 404, "unknown_cluster")
	expect(t, root.do("GET", clustersPath+"/nope/ai", ""), 404, "unknown_cluster")
	expect(t, root.do("PUT", clustersPath+"/nope/ai", `{"mode":"off"}`), 404, "unknown_cluster")

	// Malformed JSON -> 400 on PUT rightsizing and PUT ai.
	expect(t, root.do("PUT", clustersPath+"/default/rightsizing", `{bad`), 400, "bad_request")
	expect(t, root.do("PUT", clustersPath+"/default/ai", `{bad`), 400, "bad_request")

	// Cluster AI with --feature-ai on: GET returns configured models + aiEnabled=true;
	// PUT selected validates known vs unknown model refs and stops turns.
	aiGet := root.do("GET", clustersPath+"/default/ai", "")
	expect(t, aiGet, 200, "")
	if aiGet.json()["aiEnabled"] != true {
		t.Fatalf("GET /ai aiEnabled = %v, want true", aiGet.json()["aiEnabled"])
	}
	expect(t, root.do("PUT", clustersPath+"/default/ai", `{"mode":"selected","models":["no/such"]}`), 400, "invalid_metrics_source")
	expect(t, root.do("PUT", clustersPath+"/default/ai", `{"mode":"selected","models":["p/m"]}`), 200, "")

	// Store read failures -> 503 on GET /rightsizing and GET /ai.
	tb.failLoad.Store(true)
	e.app.sources.Forget("default")
	// Force cache miss by advancing clock past snapshotTTL (15s).
	e.clock.Advance(30_000_000_000)
	expect(t, root.do("GET", clustersPath+"/default/rightsizing", ""), 503, "unavailable")
	expect(t, root.do("GET", clustersPath+"/default/ai", ""), 503, "unavailable")
	tb.failLoad.Store(false)

	// Store write failures -> 503 on PUT /rightsizing and PUT /ai.
	tb.failSave.Store(true)
	expect(t, root.do("PUT", clustersPath+"/default/rightsizing", `{"enabled":false}`), 503, "unavailable")
	expect(t, root.do("PUT", clustersPath+"/default/ai", `{"mode":"off"}`), 503, "unavailable")
	tb.failSave.Store(false)

	// Read failure immediately after Save -> 503 on post-save view fetch.
	tb.failLoadAfterSave.Store(true)
	expect(t, root.do("PUT", clustersPath+"/default/rightsizing", `{"enabled":true}`), 503, "unavailable")
	tb.failLoad.Store(false)

	tb.failLoadAfterSave.Store(true)
	expect(t, root.do("PUT", clustersPath+"/default/ai", `{"mode":"all"}`), 503, "unavailable")
	tb.failLoad.Store(false)

	// 4. rightSizingOnCluster("") + rightSizingForCluster (nil engine, "", remote without source, remote with source ok & err).
	cfgRS := &config.Config{Features: config.Features{RightSizing: true}}
	if !e.app.rightSizingOnCluster(cfgRS, "") {
		t.Fatal("rightSizingOnCluster empty should default to primary")
	}
	if (&App{}).rightSizingForCluster(cfgRS) != nil {
		t.Fatal("expected nil rightSizingForCluster when rightSizing engine is nil")
	}
	rsFor := e.app.rightSizingForCluster(cfgRS)
	if rsFor("") == nil {
		t.Fatal("expected rightSizingForCluster for empty cluster")
	}

	remote := newFakeKube(t)
	if r := root.post(clustersPath, addBody("prod", remote.srv.URL, "")); r.status != 201 {
		t.Fatalf("add cluster: %d %s", r.status, r.body)
	}
	// Remote cluster with no metrics source -> returns nil tool.
	if rsFor("prod") != nil {
		t.Fatal("expected nil rightSizingForCluster for remote cluster without metrics source")
	}
	// Configure a remote metrics source that can fail or succeed.
	var promFail atomic.Bool
	rProm := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if promFail.Load() {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":"boom"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer rProm.Close()
	expect(t, root.do("PUT", clustersPath+"/prod/metrics", `{"url":"`+rProm.URL+`"}`), 200, "")
	fnProd := rsFor("prod")
	if fnProd == nil {
		t.Fatal("expected rightSizingForCluster for remote cluster with metrics source")
	}
	gvr := kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"}
	obj := kube.Object{"metadata": map[string]any{"name": "web", "namespace": "default"}}
	if out, err := fnProd(ctx, gvr, obj); err != nil || !strings.Contains(out, "prometheus") {
		t.Fatalf("remote rightSizing ok = (%q, %v)", out, err)
	}
	promFail.Store(true)
	// Change metrics URL slightly so scope changes and UsageFrom runs uncached.
	expect(t, root.do("PUT", clustersPath+"/prod/metrics", `{"url":"`+rProm.URL+`/v2"}`), 200, "")
	if _, err := rsFor("prod")(ctx, gvr, obj); err == nil {
		t.Fatal("expected remote rightSizing UsageFrom error")
	}

	// 5. In-cluster runtimeSettings path for metricsAPI aiOn closure (app.go:698-700).
	srvIC := httptest.NewUnstartedServer(nil)
	addrIC := srvIC.Listener.Addr().String()
	cfgIC, err := config.Load([]string{
		"--kubeconfig=/unused", "--users-file=/unused/users.json",
		"--external-url", "http://" + addrIC, "--listen", addrIC,
		"--feature-ai",
	}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfgIC.Mode, cfgIC.UsersFile = config.ModeInCluster, ""
	fkIC := newFakeKube(t)
	facIC, err := kube.NewImpersonatingFactory(&rest.Config{Host: fkIC.srv.URL}, "in-cluster", cfgIC.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	ubIC := store.NewMemoryBackend()
	clkIC := &fakeClock{t: e.clock.Now()}
	aIC, err := New(ctx, cfgIC, Deps{
		Factory:         facIC,
		UsersBackend:    ubIC,
		KeysBackend:     store.NewMemoryBackend(),
		SettingsBackend: store.NewMemoryBackend(),
		AIConfig:        testAIConfig(t),
		AIProvider:      func(*ai.ProviderConfig) (ai.Provider, error) { return answerProvider{}, nil },
		Now:             clkIC.Now,
		PasswordParams:  cheap,
		Audit:           io.Discard,
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(aIC.Close)
	openPrimary(t, aIC, cfgIC.Groups)
	srvIC.Config.Handler = aIC.Server.Handler()
	srvIC.Start()
	t.Cleanup(srvIC.Close)
	eIC := &env{t: t, srv: srvIC, origin: "http://" + addrIC, app: aIC, clock: clkIC, users: signedUsers(t, aIC, ubIC), kube: fkIC}
	eIC.addUser("root", "k9w:super-admin")
	rootIC := eIC.client()
	rootIC.enroll("root")
	if r := rootIC.do("GET", clustersPath+"/default/ai", ""); r.status != 200 || r.json()["aiEnabled"] != true {
		t.Fatalf("in-cluster GET /ai = %d %s", r.status, r.body)
	}
}
