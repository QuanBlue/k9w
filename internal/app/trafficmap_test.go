package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/metricsrc"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestClusterTrafficAdminAPI(t *testing.T) {
	e := newEnv(t)
	e.addUser("root", "k9w:super-admin")
	e.addUser("bob", "k9w:editor")
	root, bob := e.client(), e.client()
	root.enroll("root")
	bob.enroll("bob")

	// Add a remote cluster "prod".
	root.stepUp()
	remote := newFakeKube(t)
	if r := root.post(clustersPath, addBody("prod", remote.srv.URL, "")); r.status != http.StatusCreated {
		t.Fatalf("add cluster: %d %s", r.status, r.body)
	}

	path := clustersPath + "/prod/traffic"
	// Non-super-admin is refused.
	expect(t, bob.do("GET", path, ""), http.StatusForbidden, "admin_required")
	expect(t, bob.do("PUT", path, `{"enabled":true}`), http.StatusForbidden, "admin_required")

	// Default view matches section 7 Admin shape; detected is omitted when detectTraffic is nil.
	v := root.do("GET", path, "").json()
	if v["cluster"] != "prod" ||
		v["enabled"] != false ||
		v["enabledSource"] != "deployment" ||
		v["deploymentEnabled"] != false ||
		v["writable"] != true ||
		v["source"] != "auto" ||
		v["sourceSource"] != "deployment" ||
		v["deploymentSource"] != "auto" ||
		v["helmSource"] != false {
		t.Fatalf("default traffic view = %v", v)
	}
	// The app wires the probe; without a metrics source it reports that, not an error.
	if d, _ := v["detected"].(map[string]any); d == nil || d["otel"] != false || d["obi"] != false || d["error"] != "no metrics source configured" {
		t.Fatalf("detected without a metrics source = %v", v["detected"])
	}

	// PUT requires a recent step-up.
	e.clock.Advance(3 * time.Minute)
	root.me()
	e.clock.Advance(3 * time.Minute)
	root.me()
	expect(t, root.do("PUT", path, `{"enabled":true}`), http.StatusUnauthorized, "stepup_required")
	root.stepUp()

	// Validation & unknown cluster.
	expect(t, root.do("GET", clustersPath+"/nope/traffic", ""), http.StatusNotFound, "unknown_cluster")
	expect(t, root.do("PUT", clustersPath+"/nope/traffic", `{"enabled":true}`), http.StatusNotFound, "unknown_cluster")
	expect(t, root.do("PUT", path, `{}`), http.StatusBadRequest, "bad_request")
	expect(t, root.do("PUT", path, `{"source":"jaeger"}`), http.StatusBadRequest, "bad_request")
	expect(t, root.do("PUT", path, `{"unknown":true}`), http.StatusBadRequest, "bad_request")

	// Partial update: enable only -> enabledSource=web, sourceSource stays deployment.
	v = root.do("PUT", path, `{"enabled":true}`).json()
	if v["enabled"] != true || v["enabledSource"] != "web" || v["source"] != "auto" || v["sourceSource"] != "deployment" {
		t.Fatalf("after enabled=true: %v", v)
	}

	// Partial update: source=otel -> enabled stays true/web, source becomes otel/web.
	v = root.do("PUT", path, `{"source":"otel"}`).json()
	if v["enabled"] != true || v["enabledSource"] != "web" || v["source"] != "otel" || v["sourceSource"] != "web" {
		t.Fatalf("after source=otel: %v", v)
	}

	// Equal to deployment values clears overrides.
	v = root.do("PUT", path, `{"enabled":false,"source":"auto"}`).json()
	if v["enabled"] != false || v["enabledSource"] != "deployment" || v["source"] != "auto" || v["sourceSource"] != "deployment" {
		t.Fatalf("after reset: %v", v)
	}

	// Audit log contains traffic_map_switch with enabled=... source=...
	logged := e.audit.String()
	for _, want := range []string{
		`"action":"traffic_map_switch"`,
		`enabled=on source=auto`,
		`enabled=on source=otel`,
		`enabled=off source=auto`,
	} {
		if !strings.Contains(logged, want) {
			t.Errorf("audit missing %q:\n%s", want, logged)
		}
	}
}

func TestClusterTrafficAdminClusterAdminForbidden(t *testing.T) {
	_, _, pat := scopedEnv(t)
	expect(t, pat.do("GET", clustersPath+"/prod/traffic", ""), http.StatusForbidden, "admin_required")
	expect(t, pat.do("PUT", clustersPath+"/prod/traffic", `{"enabled":true}`), http.StatusForbidden, "admin_required")
}

func TestClusterTrafficPartialHelmLock(t *testing.T) {
	// Only trafficMap.source=obi set by deployment: enabled stays editable, source is locked.
	e := newClusterEnvWithDeps(t, "", nil, "--traffic-map-source=obi")
	c := adminClient(t, e)

	v := c.do(http.MethodGet, "/api/admin/clusters/default/traffic", "").json()
	if v["deploymentEnabled"] != false || v["deploymentSource"] != "obi" || v["helmSource"] != true {
		t.Fatalf("view = %v", v)
	}
	expect(t, c.do(http.MethodPut, "/api/admin/clusters/default/traffic", `{"source":"otel"}`), http.StatusConflict, "helm_managed")
	// Enabled is not locked, so toggling it works even while source is locked.
	v = c.do(http.MethodPut, "/api/admin/clusters/default/traffic", `{"enabled":true}`).json()
	if v["enabled"] != true || v["enabledSource"] != "web" || v["source"] != "obi" || v["helmSource"] != true {
		t.Fatalf("after enabling with locked source: %v", v)
	}
	// Sending locked source unchanged alongside enabled=false works.
	v = c.do(http.MethodPut, "/api/admin/clusters/default/traffic", `{"enabled":false,"source":"obi"}`).json()
	if v["enabled"] != false || v["enabledSource"] != "deployment" || v["source"] != "obi" {
		t.Fatalf("after resetting enabled with unchanged locked source: %v", v)
	}
}

func TestClusterTrafficDetectTimeoutSanitizeAndThrottle(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	src := metricsrc.New(metricsrc.Options{Backend: mem})
	now := time.Unix(1000, 0)
	sess := &auth.Session{Username: "root"}

	t.Run("success", func(t *testing.T) {
		m := &metricsAPI{
			src: src, log: slog.New(slog.DiscardHandler), now: func() time.Time { return now },
			detectTraffic: func(_ context.Context, cluster string) (*TrafficDetection, error) {
				if cluster != "default" {
					t.Errorf("cluster = %q", cluster)
				}
				return &TrafficDetection{OTel: true, OBI: false, Labels: true}, nil
			},
		}
		v, err := m.clusterTrafficView(ctx, "default", sess, true)
		if err != nil || v.Detected == nil || !v.Detected.OTel || v.Detected.OBI || !v.Detected.Labels || v.Detected.Error != "" {
			t.Fatalf("view = (%+v, %v)", v, err)
		}
	})

	t.Run("error never leaks URL or secret", func(t *testing.T) {
		const secretURL = "https://prom.internal.secret:9090/api/v1/query"
		const secretTok = "super-secret-bearer-token-999"
		m := &metricsAPI{
			src: src, log: slog.New(slog.DiscardHandler), now: func() time.Time { return now },
			detectTraffic: func(_ context.Context, _ string) (*TrafficDetection, error) {
				return nil, errors.New("Get " + secretURL + ": Bearer " + secretTok + " failed")
			},
		}
		v, err := m.clusterTrafficView(ctx, "default", sess, true)
		if err != nil || v.Detected == nil || v.Detected.Error == "" {
			t.Fatalf("view = (%+v, %v)", v, err)
		}
		if strings.Contains(v.Detected.Error, secretURL) || strings.Contains(v.Detected.Error, secretTok) {
			t.Fatalf("detected.error leaked URL or secret: %q", v.Detected.Error)
		}

		// Also sanitize unsafe TrafficDetection.Error returned with err == nil.
		m.detectTraffic = func(_ context.Context, _ string) (*TrafficDetection, error) {
			return &TrafficDetection{Error: "dial https://prom.internal:9090 with Bearer " + secretTok}, nil
		}
		v, err = m.clusterTrafficView(ctx, "default", sess, true)
		if err != nil || v.Detected == nil || strings.Contains(v.Detected.Error, "prom.internal") || strings.Contains(v.Detected.Error, secretTok) {
			t.Fatalf("detected.error leaked URL or secret on nil err: %+v", v.Detected)
		}
	})

	t.Run("timeout", func(t *testing.T) {
		prev := trafficDetectTimeout
		trafficDetectTimeout = 20 * time.Millisecond
		t.Cleanup(func() { trafficDetectTimeout = prev })

		m := &metricsAPI{
			src: src, log: slog.New(slog.DiscardHandler), now: func() time.Time { return now },
			detectTraffic: func(dctx context.Context, _ string) (*TrafficDetection, error) {
				<-dctx.Done()
				return nil, dctx.Err()
			},
		}
		v, err := m.clusterTrafficView(ctx, "default", sess, true)
		if err != nil || v.Detected == nil || v.Detected.Error != "metrics source timed out" {
			t.Fatalf("timeout view = (%+v, %v)", v, err)
		}
	})

	t.Run("throttle", func(t *testing.T) {
		var calls atomic.Int32
		m := &metricsAPI{
			src:         src,
			log:         slog.New(slog.DiscardHandler),
			now:         func() time.Time { return now },
			detectLimit: newNetLimiter(2, time.Minute),
			detectTraffic: func(_ context.Context, _ string) (*TrafficDetection, error) {
				calls.Add(1)
				return &TrafficDetection{OTel: true, Labels: true}, nil
			},
		}
		for range 2 {
			v, err := m.clusterTrafficView(ctx, "default", sess, true)
			if err != nil || v.Detected == nil || !v.Detected.OTel || v.Detected.Error != "" {
				t.Fatalf("allowed call = (%+v, %v)", v, err)
			}
		}
		// 3rd call is throttled without invoking detectTraffic; settings still returned.
		v, err := m.clusterTrafficView(ctx, "default", sess, true)
		if err != nil || v.Detected == nil || !strings.Contains(v.Detected.Error, "too many") {
			t.Fatalf("throttled call = (%+v, %v)", v, err)
		}
		if got := calls.Load(); got != 2 {
			t.Fatalf("detectTraffic called %d times, want 2", got)
		}
	})

	t.Run("corrupt record fails closed in view", func(t *testing.T) {
		snap, err := mem.Load(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if err := mem.Save(ctx, snap, map[string][]byte{"metrics.trafficmap.default": []byte("{corrupt")}); err != nil {
			t.Fatal(err)
		}
		m := &metricsAPI{
			src:             metricsrc.New(metricsrc.Options{Backend: mem}),
			deployTrafficOn: true,
			log:             slog.New(slog.DiscardHandler),
		}
		v, err := m.clusterTrafficView(ctx, "default", nil, false)
		if err != nil || v.Enabled || v.EnabledSource != "web" {
			t.Fatalf("corrupt view = (%+v, %v), want Enabled=false, EnabledSource=web", v, err)
		}
	})
}

func TestTrafficSourceHelmSet(t *testing.T) {
	if trafficSourceHelmSet(nil) {
		t.Fatal("nil config should not be helm set")
	}
	if trafficSourceHelmSet(&config.Config{TrafficMap: config.TrafficMap{Source: "auto"}, Sources: map[string]string{"traffic-map-source": "default"}}) {
		t.Fatal("default auto should not be helm set")
	}
	if !trafficSourceHelmSet(&config.Config{TrafficMap: config.TrafficMap{Source: "otel"}}) {
		t.Fatal("non-default source should be helm set")
	}
	if !trafficSourceHelmSet(&config.Config{TrafficMap: config.TrafficMap{Source: "auto"}, Sources: map[string]string{"traffic-map-source": "flag"}}) {
		t.Fatal("explicit flag source should be helm set")
	}
}

func TestAppTrafficMapHelpers(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	src := metricsrc.New(metricsrc.Options{Backend: mem})
	a := &App{sources: src}

	// Read-only mode does not turn traffic map off.
	cfgOff := &config.Config{Features: config.Features{ReadOnly: true, TrafficMap: false}, TrafficMap: config.TrafficMap{Source: config.TrafficMapSourceAuto}}
	cfgOn := &config.Config{Features: config.Features{ReadOnly: true, TrafficMap: true}, TrafficMap: config.TrafficMap{Source: config.TrafficMapSourceOTel}}

	if a.trafficMapOnCluster(cfgOff, "") {
		t.Fatal("default off should be false")
	}
	if !a.trafficMapOnCluster(cfgOn, "") {
		t.Fatal("deployment on with readOnly=true should be true")
	}
	if got := a.trafficMapSource(cfgOff, ""); got != config.TrafficMapSourceAuto {
		t.Fatalf("default source = %q, want auto", got)
	}
	if got := a.trafficMapSource(cfgOn, "prod"); got != config.TrafficMapSourceOTel {
		t.Fatalf("deployment source = %q, want otel", got)
	}
	if got := (&App{}).trafficMapSource(&config.Config{}, "default"); got != config.TrafficMapSourceAuto {
		t.Fatalf("empty config source = %q, want auto", got)
	}

	// Per-cluster overrides apply independently per cluster.
	on, off := true, false
	obi := metricsrc.TrafficSourceOBI
	if err := src.SetClusterTrafficMap(ctx, "prod", &on, &obi, false, metricsrc.TrafficSourceAuto); err != nil {
		t.Fatal(err)
	}
	if !a.trafficMapOnCluster(cfgOff, "prod") {
		t.Fatal("prod override on should be true")
	}
	if a.trafficMapOnCluster(cfgOff, "default") {
		t.Fatal("default should remain false")
	}
	if got := a.trafficMapSource(cfgOff, "prod"); got != config.TrafficMapSourceOBI {
		t.Fatalf("prod override source = %q, want obi", got)
	}
	if got := a.trafficMapSource(cfgOff, ""); got != config.TrafficMapSourceAuto {
		t.Fatalf("default source should remain auto, got %q", got)
	}

	// Web override false over deployment true turns off only that cluster.
	if err := src.SetClusterTrafficMap(ctx, "default", &off, nil, true, metricsrc.TrafficSourceOTel); err != nil {
		t.Fatal(err)
	}
	if a.trafficMapOnCluster(cfgOn, "") {
		t.Fatal("default override off should be false")
	}
	if !a.trafficMapOnCluster(cfgOn, "staging") {
		t.Fatal("staging without override should follow deployment true")
	}

	// Corrupt store record fails closed even when deployment default is true.
	snap, err := mem.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{"metrics.trafficmap.staging": []byte("{bad")}
	if err := mem.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	a.sources = metricsrc.New(metricsrc.Options{Backend: mem})
	if a.trafficMapOnCluster(cfgOn, "staging") {
		t.Fatal("corrupt record must fail closed to false")
	}
	if got := a.trafficMapSource(cfgOn, "staging"); got != config.TrafficMapSourceOTel {
		t.Fatalf("corrupt record source fallback = %q, want otel", got)
	}

	// Unreadable store fails closed even when deployment default is true.
	a.sources = metricsrc.New(metricsrc.Options{Backend: failingBackend{loadErr: errors.New("unreachable")}})
	if a.trafficMapOnCluster(cfgOn, "default") {
		t.Fatal("unreadable store must fail closed to false")
	}
}
