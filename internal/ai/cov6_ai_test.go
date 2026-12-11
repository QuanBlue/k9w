package ai

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func cov6Prom(t *testing.T, h http.HandlerFunc) (*httptest.Server, PromSpec) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	return srv, PromSpec{URL: srv.URL, AuthType: PromAuthNone}
}

func cov6VectorHandler(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	switch {
	case strings.HasSuffix(r.URL.Path, "/status/buildinfo"):
		_, _ = w.Write([]byte(`{"status":"success","data":{"version":"2.51.0"}}`))
	default:
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{"a":"b"},"value":[1,"2.5"]}]}}`))
	}
}

func TestCov6PromEndpoint(t *testing.T) {
	ctx := context.Background()
	srv, spec := cov6Prom(t, cov6VectorHandler)

	ep, err := NewPromEndpoint(nil, spec, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	vals, err := ep.Query(ctx, "up")
	if err != nil || len(vals) != 1 || vals[0].Value != 2.5 || vals[0].Labels["a"] != "b" {
		t.Fatalf("%v %+v", err, vals)
	}
	if res := ep.Test(ctx); !res.OK || res.Version != "2.51.0" || res.Error != "" {
		t.Errorf("%+v", res)
	}
	if ep.ID() == "" {
		t.Error("no id")
	}
	if other, _ := NewPromEndpoint(nil, spec, srv.Client()); other.ID() == ep.ID() {
		t.Error("two clients share an id")
	}

	// A bearer server needs a secret that is a key.
	bearer := spec
	bearer.AuthType = PromAuthBearer
	if _, err := NewPromEndpoint(nil, bearer, srv.Client()); !errors.Is(err, ErrPromSpec) {
		t.Errorf("no secret: %v", err)
	}
	bearer.Secret = "a\x01b"
	if _, err := NewPromEndpoint(nil, bearer, srv.Client()); !errors.Is(err, ErrPromSpec) {
		t.Errorf("bad secret: %v", err)
	}
	bearer.Secret = "tok-1"
	if _, err := NewPromEndpoint(nil, bearer, srv.Client()); err != nil {
		t.Errorf("good secret: %v", err)
	}
	// A secret given for no authentication is dropped.
	spec.Secret = "ignored"
	if _, err := NewPromEndpoint(nil, spec, srv.Client()); err != nil {
		t.Errorf("secret without auth: %v", err)
	}
	// A spec whose client cannot be built (invalid CA PEM) fails with ErrPromSpec.
	if _, err := NewPromEndpoint(nil, PromSpec{URL: srv.URL, AuthType: PromAuthNone, CAPEM: "not-a-pem"}, nil); !errors.Is(err, ErrPromSpec) {
		t.Errorf("bad CA: %v", err)
	}
	// A spec that is wrong in itself names the field and not its package.
	_, err = NewPromEndpoint(nil, PromSpec{URL: "ftp://x"}, nil)
	if !errors.Is(err, ErrPromSpec) || strings.Contains(err.Error(), "ai config") {
		t.Errorf("%v", err)
	}
}

func TestCov6PromEndpointErrors(t *testing.T) {
	ctx := context.Background()
	srv, spec := cov6Prom(t, func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	})
	ep, err := NewPromEndpoint(nil, spec, srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	_, qerr := ep.Query(ctx, "up")
	if qerr == nil || PromKind(qerr) != "auth" {
		t.Fatalf("%v kind %q", qerr, PromKind(qerr))
	}
	if strings.Contains(qerr.Error(), srv.URL) {
		t.Errorf("the address is in the error: %v", qerr)
	}
	if res := ep.Test(ctx); res.OK || res.Error == "" {
		t.Errorf("%+v", res)
	}
	if PromKind(errors.New("plain")) != "" || PromKind(nil) != "" {
		t.Error("PromKind of an error that is not from a call")
	}
}

func TestCov6CheckPromSpecAndTrim(t *testing.T) {
	got, err := CheckPromSpec(PromSpec{URL: "http://prom:9090/", Timeout: "20s"})
	if err != nil || got.URL != "http://prom:9090" || got.AuthType != PromAuthNone || got.Timeout != "20s" {
		t.Fatalf("%+v %v", got, err)
	}
	if _, err := CheckPromSpec(PromSpec{URL: "http://u:p@h"}); !errors.Is(err, ErrPromSpec) {
		t.Errorf("%v", err)
	}
	if _, err := CheckPromSpec(PromSpec{URL: "http://h", AuthType: "digest"}); !errors.Is(err, ErrPromSpec) {
		t.Errorf("%v", err)
	}
	if trimConfigPrefix("ai config: metrics.prometheus: url: bad") != "url: bad" || trimConfigPrefix("short") != "short" {
		t.Error("trimConfigPrefix")
	}
}

func TestCov6ServicePromSource(t *testing.T) {
	srv, spec := cov6Prom(t, cov6VectorHandler)
	cfg, err := ParseConfig([]byte("providers:\n  - id: p\n    type: openai\n    apiKeyEnv: K\n    models:\n      - {id: m}\n"),
		func(string) string { return "key" }, func(string) ([]byte, error) { return nil, errors.New("no") })
	if err != nil {
		t.Fatal(err)
	}
	build := func(c *Config, hc *http.Client) *Service {
		t.Helper()
		s, err := NewService(Options{
			Config:         c,
			Reader:         func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
			NewProvider:    func(*ProviderConfig) (Provider, error) { return simpleProvider{text: "ok"}, nil },
			PromHTTPClient: hc,
		})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(s.Close)
		return s
	}

	// No Prometheus in the configuration.
	none := build(cfg, srv.Client())
	if none.PromEndpoint() != nil {
		t.Error("an endpoint without a configuration")
	}
	if _, _, ok := none.PromDefaultInfo(); ok {
		t.Error("default info without a configuration")
	}

	withProm := *cfg
	withProm.Metrics = MetricsConfig{Prometheus: &PrometheusConfig{URL: srv.URL, Auth: PrometheusAuth{Type: PromAuthNone}}}
	s := build(&withProm, srv.Client())
	ep := s.PromEndpoint()
	if ep == nil {
		t.Fatal("no endpoint")
	}
	if vals, err := ep.Query(context.Background(), "up"); err != nil || len(vals) != 1 {
		t.Errorf("%v %+v", err, vals)
	}
	if u, auth, ok := s.PromDefaultInfo(); !ok || u != srv.URL || auth != PromAuthNone {
		t.Errorf("%q %q %v", u, auth, ok)
	}

	// A configuration whose client cannot be built gives no endpoint.
	badCA := *cfg
	badCA.Metrics = MetricsConfig{Prometheus: &PrometheusConfig{URL: srv.URL, Auth: PrometheusAuth{Type: PromAuthNone}, CAPEM: "not-a-pem"}}
	if build(&badCA, nil).PromEndpoint() != nil {
		t.Error("an endpoint from a bad CA")
	}

	// The per-cluster source is set, replaced and removed, and metricsFor uses it.
	var seenClusters []string
	s.SetPromSource(func(cluster string) *PromEndpoint {
		seenClusters = append(seenClusters, cluster)
		if cluster == "none" {
			return nil
		}
		return ep
	})
	if f := s.promFor.Load(); f == nil {
		t.Fatal("source not set")
	}
	if ms := s.metricsFor(s.state(), kube.Identity{}); ms == nil {
		t.Error("no metrics source for empty cluster")
	}
	if ms := s.metricsFor(s.state(), kube.Identity{Cluster: "prod"}); ms == nil {
		t.Error("no metrics source for remote cluster with override")
	}
	if ms := s.metricsFor(s.state(), kube.Identity{Cluster: "none"}); ms != nil {
		t.Error("metrics source on remote cluster when override returned nil")
	}
	if len(seenClusters) != 3 || seenClusters[0] != "default" || seenClusters[1] != "prod" || seenClusters[2] != "none" {
		t.Errorf("seenClusters = %v", seenClusters)
	}
	s.SetPromRawAllowed(func(cluster string) bool { return cluster == "prod" })
	if ms := s.metricsFor(s.state(), kube.Identity{Cluster: "prod"}); ms == nil || !ms.Raw {
		t.Errorf("metricsFor prod Raw = false: %+v", ms)
	}
	s.SetPromRawAllowed(nil)
	s.SetPromSource(nil)
	if s.promFor.Load() != nil {
		t.Error("source not removed")
	}
	_ = spec
}

func TestCov6DynamicFlagsAndRetryTimer(t *testing.T) {
	// Dynamic ReadOnlyFn / SecretRevealFn callbacks override static options.
	ro, sr := true, true
	e := newEnv(t, func(_ *Config, o *Options) {
		o.ReadOnlyFn = func() bool { return ro }
		o.SecretRevealFn = func() bool { return sr }
	})
	if !e.svc.readOnly() || !e.svc.secretReveal() {
		t.Fatal("dynamic feature callbacks did not return true")
	}
	ro, sr = false, false
	if e.svc.readOnly() || e.svc.secretReveal() {
		t.Fatal("dynamic feature callbacks did not track updates")
	}

	// retryAfter timer callback runs saveLater when convRetryDelay expires.
	prevDelay := convRetryDelay
	convRetryDelay = 10 * time.Millisecond
	t.Cleanup(func() { convRetryDelay = prevDelay })

	shards, fs := c4AIAShards()
	e2, _ := c4AIAReplica(t, shards, convKey(), nil)
	e2.script(stepText("ok"))
	down := error(errStoreDown)
	for _, f := range fs {
		f.saveErr.Store(&down)
	}
	evs := e2.ask(idAlice, "", "q")
	cid := convOf(evs)
	for _, f := range fs {
		f.saveErr.Store(nil)
	}
	eventually(t, "retryAfter timer saved the dirty conversation", func() bool {
		c := e2.cached(cid)
		if c == nil {
			return false
		}
		_, _, _, err := e2.svc.cs.get(context.Background(), cid, idAlice.Key(), "")
		e2.svc.mu.Lock()
		dirty := c.dirty
		e2.svc.mu.Unlock()
		return !dirty && err == nil
	})
	var _ = store.ConvShards
}
