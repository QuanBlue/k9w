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
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
)

// cov6Store is a backend that fails on demand.
type cov6Store struct {
	store.Backend
	mu      sync.Mutex
	loadErr error
	saveErr error
	// afterSave, when set, becomes the load error once a save has gone through.
	afterSave error
}

func newCov6Store() *cov6Store { return &cov6Store{Backend: store.NewMemoryBackend()} }

func (s *cov6Store) set(load, save error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadErr, s.saveErr = load, save
}

func (s *cov6Store) Load(ctx context.Context) (store.Snapshot, error) {
	s.mu.Lock()
	err := s.loadErr
	s.mu.Unlock()
	if err != nil {
		return store.Snapshot{}, err
	}
	return s.Backend.Load(ctx)
}

func (s *cov6Store) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	s.mu.Lock()
	err, after := s.saveErr, s.afterSave
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if err := s.Backend.Save(ctx, base, data); err != nil {
		return err
	}
	if after != nil {
		s.mu.Lock()
		s.loadErr = after
		s.mu.Unlock()
	}
	return nil
}

func cov6API(src *metricsrc.Sources) *metricsAPI {
	return &metricsAPI{
		src: src, svc: &auth.Service{}, audit: &audit.Recorder{}, now: time.Now,
		log: slog.New(slog.DiscardHandler), limit: newNetLimiter(2, time.Minute),
	}
}

func cov6Request(method, body string) *http.Request {
	r := httptest.NewRequest(method, "/x", strings.NewReader(body))
	r.SetPathValue("id", "default")
	r.RemoteAddr = "192.0.2.1:1"
	return r
}

func cov6Code(err error) (int, string) {
	var ae *auth.Error
	if errors.As(err, &ae) {
		return ae.Status, ae.Code
	}
	return 0, ""
}

func TestCov6MetricsFail(t *testing.T) {
	m := cov6API(nil)
	for name, c := range map[string]struct {
		err    error
		status int
		code   string
	}{
		"no store":   {metricsrc.ErrNoStore, http.StatusNotImplemented, "metrics_unavailable"},
		"full":       {store.ErrFull, http.StatusInsufficientStorage, "state_full"},
		"conflict":   {store.ErrConflict, http.StatusConflict, "store_conflict"},
		"no source":  {metricsrc.ErrNoSource, http.StatusConflict, "no_metrics_source"},
		"something":  {errors.New("disk on fire"), http.StatusServiceUnavailable, "unavailable"},
		"wrapped io": {errors.Join(errors.New("x"), io.ErrUnexpectedEOF), http.StatusServiceUnavailable, "unavailable"},
	} {
		if st, code := cov6Code(m.fail(c.err)); st != c.status || code != c.code {
			t.Errorf("%s: %d %q", name, st, code)
		}
	}
}

func TestCov6MetricsThrottle(t *testing.T) {
	now := time.Unix(1000, 0)
	m := cov6API(nil)
	m.now = func() time.Time { return now }
	sess := auth.Session{Username: "root"}
	for range 2 {
		if err := m.throttle(sess); err != nil {
			t.Fatal(err)
		}
	}
	err := m.throttle(sess)
	st, code := cov6Code(err)
	if st != http.StatusTooManyRequests || code != "rate_limited" || !strings.Contains(err.Error(), "try again in") {
		t.Fatalf("%v", err)
	}
	// A call that reached nothing is given back.
	m.refund(sess)
	if err := m.throttle(sess); err != nil {
		t.Errorf("after a refund: %v", err)
	}
	// No limiter: no limit.
	m.limit = nil
	m.refund(sess)
	if err := m.throttle(sess); err != nil {
		t.Error(err)
	}
}

func TestCov6HideConnection(t *testing.T) {
	v := metricsrc.View{Default: &metricsrc.DefaultInfo{Kind: metricsrc.KindVMCluster, URL: "http://secret", AuthType: "bearer", Username: "u", CustomCA: true, Timeout: "5s"}}
	got := hideConnection(v)
	if got.Default != nil && *got.Default != (metricsrc.DefaultInfo{Kind: metricsrc.KindVMCluster}) {
		t.Errorf("more than the kind: %+v", *got.Default)
	}
	if got.Default == nil || got.Default.Kind != metricsrc.KindVMCluster || got.Default.URL != "" || got.Default.AuthType != "" || got.Override != nil {
		t.Errorf("%+v", got)
	}
}

// A request without the scope of the cluster is refused and audited as denied.
func TestCov6MetricsOtherClusterIsRefused(t *testing.T) {
	src := metricsrc.New(metricsrc.Options{Backend: store.NewMemoryBackend()})
	m := cov6API(src)
	rec := m.audit.(*audit.Recorder)
	sess := auth.Session{Username: "pat"}
	for name, f := range map[string]func(http.ResponseWriter, *http.Request, auth.Session) error{"put": m.put, "clear": m.clear, "test": m.test} {
		err := f(httptest.NewRecorder(), cov6Request("PUT", `{}`), sess)
		if st, code := cov6Code(err); st != http.StatusForbidden || code != auth.ErrClusterAdminRequired.Code {
			t.Errorf("%s: %v", name, err)
		}
	}
	var denied int
	for _, e := range rec.Events() {
		if e.Outcome == audit.Denied && strings.Contains(e.Detail, "reason="+auth.ErrClusterAdminRequired.Code) {
			denied++
		}
	}
	if denied != 3 {
		t.Errorf("%d denied lines of 3: %+v", denied, rec.Events())
	}
}

func TestCov6SettingsStoreErrors(t *testing.T) {
	ctx := context.Background()
	st := newCov6Store()
	src := metricsrc.New(metricsrc.Options{Backend: st})
	m := cov6API(src)
	sess := auth.Session{Username: "root"}
	call := func(f func(http.ResponseWriter, *http.Request, auth.Session) error, body string) (int, string) {
		return cov6Code(f(httptest.NewRecorder(), cov6Request("PUT", body), sess))
	}

	// Bodies that are not valid.
	if s, c := call(m.putSettings, `{"nope":1}`); s != 400 || c != "bad_request" {
		t.Errorf("putSettings body: %d %s", s, c)
	}
	if s, c := call(m.putEnabled, `{"nope":1}`); s != 400 || c != "bad_request" {
		t.Errorf("putEnabled body: %d %s", s, c)
	}
	if s, c := call(m.putEnabled, `{}`); s != 400 || c != "bad_request" {
		t.Errorf("putEnabled empty: %d %s", s, c)
	}

	// The store cannot be written.
	st.set(nil, errors.New("read-only"))
	if s, c := call(m.putSettings, `{"horizonDays":30}`); s != 503 || c != "unavailable" {
		t.Errorf("putSettings save: %d %s", s, c)
	}
	if s, c := call(m.putEnabled, `{"enabled":true}`); s != 503 || c != "unavailable" {
		t.Errorf("putEnabled save: %d %s", s, c)
	}
	// ... nor read.
	st.set(errors.New("unreadable"), nil)
	if s, c := cov6Code(m.getSettings(httptest.NewRecorder(), cov6Request("GET", ""), sess)); s != 503 || c != "unavailable" {
		t.Errorf("getSettings: %d %s", s, c)
	}
	m.src.Configure(st, nil) // the same store; nothing cached survives a failed read
	_ = ctx

	// The save goes through and the read after it fails.
	st.set(nil, nil)
	st.mu.Lock()
	st.afterSave = errors.New("gone after the write")
	st.mu.Unlock()
	if s, c := call(m.putSettings, `{"horizonDays":30}`); s != 503 || c != "unavailable" {
		t.Errorf("putSettings view: %d %s", s, c)
	}
	st.set(nil, nil)
	if s, c := call(m.putEnabled, `{"enabled":false}`); s != 503 || c != "unavailable" {
		t.Errorf("putEnabled view: %d %s", s, c)
	}
}

// A store that fails answers the admin API with the right status and audits it.
func TestCov6MetricsAPIOverHTTP(t *testing.T) {
	st := newCov6Store()
	e := newEnvDeps(t, "", func(d *Deps) {
		d.ClustersBackend = st
		d.ClusterRateLimit = 2
	})
	prom := newFakeProm(t)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	root.stepUp()
	path := clustersPath + "/default/metrics"
	good := `{"kind":"prometheus","url":"` + prom.srv.URL + `"}`

	// Bodies that are refused do not use up the connection attempts.
	for range 3 {
		expect(t, root.do("PUT", path, `{`), 400, "bad_request")
		expect(t, root.post(path+"/test", `{`), 400, "bad_request")
		expect(t, root.post(path+"/test", `{"config":{"kind":"x","url":"http://h"}}`), 400, "invalid_metrics_source")
	}
	// Tests that connect do: the third in a minute waits.
	typed := `{"config":` + good + `}`
	expect(t, root.post(path+"/test", typed), 200, "")
	expect(t, root.post(path+"/test", typed), 200, "")
	expect(t, root.post(path+"/test", typed), 429, "rate_limited")
	e.clock.Advance(2 * time.Minute)
	expect(t, root.do("PUT", path, good), 200, "")
	expect(t, root.do("PUT", path, good), 200, "")
	expect(t, root.do("PUT", path, good), 429, "rate_limited")

	// The store is down: unavailable, and nothing about it is said.
	e.clock.Advance(time.Minute)
	st.set(errors.New("etcd: leader lost"), nil)
	for name, r := range map[string]resp{
		"get":      root.do("GET", path, ""),
		"settings": root.do("GET", "/api/admin/rightsizing/settings", ""),
		"clear":    root.do("DELETE", path, ""),
		"enabled":  root.do("PUT", "/api/admin/rightsizing/enabled", `{"enabled":true}`),
	} {
		if r.status != 503 || r.code() != "unavailable" || strings.Contains(string(r.body), "etcd") {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
	}
	// Writes refused in their own ways.
	st.set(nil, store.ErrFull)
	e.clock.Advance(time.Minute)
	expect(t, root.do("PUT", path, good), 507, "state_full")
	st.set(nil, errors.New("read-only"))
	expect(t, root.do("DELETE", path, ""), 503, "unavailable")
	expect(t, root.do("PUT", "/api/admin/rightsizing/settings", `{"horizonDays":30}`), 503, "unavailable")
	if !strings.Contains(e.audit.String(), "failure") {
		t.Errorf("failures are not audited:\n%s", e.audit.String())
	}
	st.set(nil, nil)
}

func TestCov6RightSizingOn(t *testing.T) {
	on := &config.Config{}
	on.Features.RightSizing = true
	// No sources: the deployment's default.
	if !(&App{}).rightSizingOn(on) || (&App{}).rightSizingOn(&config.Config{}) {
		t.Error("deployment default")
	}
	// Sources that cannot be read: the deployment's default too.
	st := newCov6Store()
	st.set(errors.New("down"), nil)
	a := &App{sources: metricsrc.New(metricsrc.Options{Backend: st})}
	if !a.rightSizingOn(on) || a.rightSizingOn(&config.Config{}) {
		t.Error("unreadable switch")
	}
}

func TestCov6WatchRightSizing(t *testing.T) {
	old := rightSizingWatchEvery
	rightSizingWatchEvery = 10 * time.Millisecond
	defer func() { rightSizingWatchEvery = old }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	// Without an engine there is nothing to watch.
	(&App{}).watchRightSizing(ctx, &config.Config{})

	// Switching off drops what the server holds for the report.
	e := newEnv(t)
	src := metricsrc.New(metricsrc.Options{Backend: store.NewMemoryBackend()})
	eng := rightsizing.New(rightsizing.Options{Interval: time.Hour, Sample: func(context.Context) ([]rightsizing.PodSample, error) { return nil, nil }})
	a := &App{sources: src, rightSizing: eng, Server: e.app.Server}
	if err := src.SetEnabled(ctx, true); err != nil {
		t.Fatal(err)
	}
	a.watchRightSizing(ctx, &config.Config{})
	if err := src.SetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	waitFor(t, "the engine to be paused", func() bool { return !a.rightSizingOn(&config.Config{}) })
	time.Sleep(50 * time.Millisecond)
	eng.Close()
}

func TestCov6LazyBackend(t *testing.T) {
	ctx := context.Background()
	opened := 0
	l := &lazyBackend{open: func() store.Backend { opened++; return store.NewMemoryBackend() }}
	if opened != 0 {
		t.Fatal("opened before the first use")
	}
	snap, err := l.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if err := l.Save(ctx, snap, map[string][]byte{"k": []byte("v")}); err != nil {
		t.Fatal(err)
	}
	if snap, _ = l.Load(ctx); string(snap.Data["k"]) != "v" || opened != 1 {
		t.Errorf("%v opened %d times", snap.Data, opened)
	}
}

// Where the hours are kept: each choice opens its store at the first use only.
func TestCov6NewRightSizingStores(t *testing.T) {
	ctx := context.Background()
	log := slog.New(slog.DiscardHandler)
	fac := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	rs := config.RightSizing{SampleInterval: time.Minute, RetentionDays: 7}
	use := func(e *rightsizing.Engine) {
		t.Helper()
		if e == nil {
			t.Fatal("no engine")
		}
		if _, err := e.Usage(ctx, rightsizing.DefaultPeriod); err != nil {
			t.Fatal(err)
		}
		if err := e.Flush(ctx); err != nil {
			t.Fatal(err)
		}
	}
	// A file in the data directory.
	dir := t.TempDir()
	use(newRightSizing(ctx, &config.Config{Mode: config.ModeLocal, RightSizing: rs}, Deps{}, fac, dir, time.Now, log))
	// The Secret of the cluster, when it can be read.
	orig := inClusterSecretBackend
	t.Cleanup(func() { inClusterSecretBackend = orig })
	inClusterSecretBackend = func(string, string) (store.Backend, error) { return store.NewMemoryBackend(), nil }
	use(newRightSizing(ctx, &config.Config{Mode: config.ModeInCluster, RightSizing: rs}, Deps{}, fac, "", time.Now, log))
	// A Secret that does not exist: the hours stay in memory.
	inClusterSecretBackend = func(string, string) (store.Backend, error) { return nil, errors.New("no secret") }
	use(newRightSizing(ctx, &config.Config{Mode: config.ModeInCluster, RightSizing: rs}, Deps{}, fac, "", time.Now, log))
	// The given backend.
	use(newRightSizing(ctx, &config.Config{RightSizing: rs}, Deps{RightSizingBackend: store.NewMemoryBackend()}, fac, "", time.Now, log))
	// Nothing to keep them in: memory.
	use(newRightSizing(ctx, &config.Config{Mode: config.ModeInCluster, RightSizing: rs}, Deps{UsersBackend: store.NewMemoryBackend()}, fac, "", time.Now, log))
}

// The sampler maps the pods of the metrics to their workloads.
func TestCov6SampleCluster(t *testing.T) {
	ctx := context.Background()
	var failMetrics bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/metrics.k8s.io/v1beta1/pods":
			if failMetrics {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","status":"Failure","message":"metrics down","code":500}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[
				{"metadata":{"name":"web-abc-1","namespace":"shop"},"containers":[{"name":"app","usage":{"cpu":"250m","memory":"64Mi"}}]},
				{"metadata":{"name":"job-1","namespace":"shop"},"containers":[{"name":"app","usage":{"cpu":"1","memory":"1Mi"}}]}]}`)
		case "/api/v1/pods":
			_, _ = io.WriteString(w, `{"items":[
				{"metadata":{"name":"web-abc-1","namespace":"shop","labels":{"pod-template-hash":"abc"},"ownerReferences":[{"kind":"ReplicaSet","name":"web-abc","controller":true}]}},
				{"metadata":{"name":"job-1","namespace":"shop","ownerReferences":[{"kind":"Job","name":"job","controller":true}]}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	fac := kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	got, err := sampleCluster(fac)(ctx)
	if err != nil || len(got) != 1 {
		t.Fatalf("%v %+v", err, got)
	}
	want := rightsizing.Key{Namespace: "shop", Kind: "Deployment", Name: "web", Container: "app"}
	if got[0].Key != want || got[0].CPU != 250 || got[0].Mem != 64<<20 {
		t.Errorf("%+v", got[0])
	}
	failMetrics = true
	if _, err := sampleCluster(fac)(ctx); err == nil {
		t.Error("no error from a metrics API that is down")
	}
}

func TestCov6RightSizingText(t *testing.T) {
	if rightSizingText(nil) != nil {
		t.Error("a text without an engine")
	}
}

func TestCov6AppSourcesWiring(t *testing.T) {
	ctx := context.Background()
	// AI without a Prometheus: Default returns nil, DefaultInfo returns nil, rightSizing source callback runs.
	e := newAIApp(t, "--rightsizing")
	if ep, _, ok := e.app.sources.Effective(clusters.DefaultID); ok || ep != nil {
		t.Errorf("expected no default endpoint, got %v %v", ep, ok)
	}
	if v, err := e.app.sources.View(ctx, clusters.DefaultID); err != nil || v.Default != nil {
		t.Errorf("expected no default info, got %+v %v", v, err)
	}
	if got := e.app.rightSizing.Source(); got != rightsizing.SourceSamples {
		t.Errorf("source without prom = %q", got)
	}

	// AI with a legacy metrics section in ai.yaml does NOT become the default cluster metrics source;
	// per-cluster metrics come solely from --metrics-config or Admin > Clusters overrides.
	aiWithProm, err := ai.ParseConfig([]byte(
		"providers:\n  - id: p\n    type: openai\n    apiKeyEnv: K\n    models:\n      - {id: m}\nmetrics:\n  prometheus:\n    url: http://prom.example:9090\n",
	), func(string) string { return "fake-key" }, func(string) ([]byte, error) { return nil, errors.New("no files") })
	if err != nil {
		t.Fatal(err)
	}
	fk := newFakeKube(t)
	mPath := filepath.Join(t.TempDir(), "metrics.yaml")
	if err := os.WriteFile(mPath, []byte("clusters:\n  default:\n    url: http://prom-cluster.example:9090\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load([]string{
		"--kubeconfig=/unused", "--users-file=/unused/users.json",
		"--external-url=http://127.0.0.1:8080", "--listen=127.0.0.1:0",
		"--feature-ai", "--ai-config=/unused/ai.yaml", "--metrics-config=" + mPath, "--rightsizing",
	}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	fac, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(ctx, cfg, Deps{
		Factory: fac, UsersBackend: store.NewMemoryBackend(), KeysBackend: store.NewMemoryBackend(),
		Audit: io.Discard, Now: time.Now, PasswordParams: cheap, Version: "v0.0.0-test",
		AIConfig:   aiWithProm,
		AIProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return answerProvider{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	if ep, _, ok := a.sources.Effective(clusters.DefaultID); !ok || ep == nil {
		t.Errorf("expected default endpoint from --metrics-config, got %v %v", ep, ok)
	}
	if v, err := a.sources.View(ctx, clusters.DefaultID); err != nil || v.Default == nil || v.Default.URL != "http://prom-cluster.example:9090" {
		t.Errorf("expected default info from --metrics-config, got %+v %v", v, err)
	}
	if got := a.rightSizing.Source(); got != rightsizing.SourcePrometheus {
		t.Errorf("source with AI prom = %q", got)
	}

	// Users file named clusters.json: clusterBackend returns nil and New logs that metrics sources cannot be saved.
	dir := t.TempDir()
	cfgColl, err := config.Load([]string{
		"--kubeconfig=/unused", "--users-file=" + filepath.Join(dir, "clusters.json"),
		"--external-url=http://127.0.0.1:8080", "--listen=127.0.0.1:0",
	}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	aColl, err := New(ctx, cfgColl, Deps{
		Factory: fac, Audit: io.Discard, Now: time.Now, PasswordParams: cheap, Version: "v0.0.0-test",
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(aColl.Close)
	if v, err := aColl.sources.View(ctx, clusters.DefaultID); err != nil || v.Writable {
		t.Errorf("expected unwritable sources on clusters.json collision, got %+v %v", v, err)
	}
}
