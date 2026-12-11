package metricsrc

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestParseInClusterServiceURL(t *testing.T) {
	cases := []struct {
		url      string
		wantSvc  bool
		wantNS   string
		wantName string
		wantSeg  string
		wantSub  string
		wantErr  bool
	}{
		{url: "https://prom.example.com:9090", wantSvc: false},
		{url: "", wantSvc: false},
		{url: "http://prometheus-prometheus.monitoring.svc:9090", wantSvc: true, wantNS: "monitoring", wantName: "prometheus-prometheus", wantSeg: "prometheus-prometheus:9090"},
		{url: "https://vmselect.monitoring.svc.cluster.local:8481/select/0:1/prometheus/", wantSvc: true, wantNS: "monitoring", wantName: "vmselect", wantSeg: "https:vmselect:8481", wantSub: "/select/0:1/prometheus"},
		{url: "http://prometheus.monitoring.svc.cluster.local.", wantSvc: true, wantNS: "monitoring", wantName: "prometheus", wantSeg: "prometheus"},
		{url: "http://prometheus.svc:9090", wantSvc: true, wantErr: true},
		{url: "http://pod.prometheus.monitoring.svc:9090", wantSvc: true, wantErr: true},
		{url: "ftp://prometheus.monitoring.svc:9090", wantSvc: true, wantErr: true},
		{url: "http://1bad.monitoring.svc:9090", wantSvc: true, wantErr: true},
		{url: "http://prom.-bad.svc:9090", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc..local:9090", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc.bad_label:9090", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:0", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:09090", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:65536", wantSvc: true, wantErr: true},
		{url: "http://user:pass@prom.monitoring.svc:9090", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:9090/select?a=1", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:9090/select#frag", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:9090/../../api/v1/secrets", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:9090/select/./prom", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:9090/%2e%2e/secrets", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:9090/select/%2f/prom", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:9090/select/%62/prom", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:9090/select\\..\\secrets", wantSvc: true, wantErr: true},
		{url: "http://prom.monitoring.svc:9090/select//prom", wantSvc: true, wantErr: true},
		{url: "://bad", wantSvc: false, wantErr: true},
		{url: "http:///nohost", wantSvc: false},
	}
	for _, tc := range cases {
		target, isSvc, err := ParseInClusterServiceURL(tc.url)
		if isSvc != tc.wantSvc {
			t.Errorf("%s: isSvc=%v want %v", tc.url, isSvc, tc.wantSvc)
			continue
		}
		if tc.wantErr {
			if err == nil {
				t.Errorf("%s: expected error, got nil", tc.url)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: unexpected err: %v", tc.url, err)
			continue
		}
		if !isSvc {
			continue
		}
		if target.Namespace != tc.wantNS || target.Service != tc.wantName || target.ServiceSegment() != tc.wantSeg || target.SubPath != tc.wantSub {
			t.Errorf("%s: got %+v (seg=%q)", tc.url, target, target.ServiceSegment())
		}
	}
}

func TestRemoteSvcRoutesThroughProxyAndFilterApplies(t *testing.T) {
	ctx := context.Background()
	var seenPath, seenQuery string
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenPath = r.URL.Path
		seenQuery = r.URL.Query().Get("query")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[{"metric":{},"value":[1,"7"]}]}}`))
	}))
	defer apiSrv.Close()

	var proxyCalls int
	s, _ := newSources(t, func(o *Options) {
		o.Proxy = func(cluster, ns, seg, sub string) (*http.Client, string, error) {
			proxyCalls++
			return apiSrv.Client(), apiSrv.URL + "/api/v1/namespaces/" + ns + "/services/" + seg + "/proxy" + sub, nil
		}
	})

	// Remote cluster with *.svc URL must reject bearer auth when Direct is false.
	_, err := s.Put(ctx, "staging", PutInput{
		Config: Config{URL: "http://prometheus.monitoring.svc:9090", AuthType: AuthBearer},
		Secret: str("tok-123456"),
	}, "admin")
	if err == nil || !strings.Contains(err.Error(), "service proxy") {
		t.Fatalf("expected service proxy auth refusal, got %v", err)
	}

	// Remote cluster with *.svc URL and AuthNone saves cleanly and uses Proxy.
	if _, err := s.Put(ctx, "staging", PutInput{
		Config: Config{
			URL:    "http://vmselect.monitoring.svc:8481/select/12/prometheus",
			Filter: `cluster="staging"`,
		},
	}, "admin"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	target, ok := s.InClusterProxyTarget("staging")
	if !ok || target.Namespace != "monitoring" || target.Service != "vmselect" {
		t.Fatalf("InClusterProxyTarget = (%+v, %v)", target, ok)
	}
	if _, ok := s.InClusterProxyTarget("default"); ok {
		t.Fatal("default cluster must not require service proxy RBAC")
	}

	q, _ := s.Query("staging")
	if q == nil {
		t.Fatal("Query(staging) = nil")
	}
	if _, err := q(ctx, "kubelet_volume_stats_used_bytes"); err != nil {
		t.Fatal(err)
	}
	if proxyCalls != 1 {
		t.Fatalf("proxyCalls = %d, want 1", proxyCalls)
	}
	wantPath := "/api/v1/namespaces/monitoring/services/vmselect:8481/proxy/select/12/prometheus/api/v1/query"
	if seenPath != wantPath {
		t.Fatalf("path = %q, want %q", seenPath, wantPath)
	}
	wantQ := `kubelet_volume_stats_used_bytes{cluster="staging"}`
	if seenQuery != wantQ {
		t.Fatalf("query = %q, want %q", seenQuery, wantQ)
	}

	// Forget clears cache so rotated cluster credentials rebuild the proxy client.
	s.Forget("staging")
	q2, _ := s.Query("staging")
	if _, err := q2(ctx, "up"); err != nil {
		t.Fatal(err)
	}
	if proxyCalls != 2 {
		t.Fatalf("proxyCalls after Forget = %d, want 2", proxyCalls)
	}

	// Direct: true bypasses Proxy and allows bearer auth.
	srvDirect := newPromServer(t)
	srvDirect.set(func(p *promServer) { p.wantAuth = "Bearer " + token })
	if _, err := s.Put(ctx, "central", PutInput{
		Config: Config{
			URL:      srvDirect.URL,
			Direct:   true,
			Filter:   `cluster="central"`,
			AuthType: AuthBearer,
		},
		Secret: str(token),
	}, "admin"); err != nil {
		t.Fatalf("Direct Put: %v", err)
	}
	if _, ok := s.InClusterProxyTarget("central"); ok {
		t.Fatal("Direct source must not require service proxy RBAC")
	}
	res, err := s.Test(ctx, "central", TestInput{})
	if err != nil || !res.OK {
		t.Fatalf("Test central: %+v, %v", res, err)
	}
}

func TestClusterRightSizingPreference(t *testing.T) {
	ctx := context.Background()
	st := store.NewMemoryBackend()
	s := New(Options{Backend: st})
	if _, set := s.ClusterRightSizing("prod"); set {
		t.Fatal("expected unset for prod")
	}
	// Legacy global setting applies as default fallback.
	if err := s.SetEnabled(ctx, false); err != nil {
		t.Fatal(err)
	}
	if on, set := s.ClusterRightSizing("default"); !set || on {
		t.Fatalf("default fallback = (%v, %v), want (false, true)", on, set)
	}
	if err := s.SetClusterRightSizing(ctx, "prod", true, false); err != nil {
		t.Fatal(err)
	}
	if on, set := s.ClusterRightSizing("prod"); !set || !on {
		t.Fatalf("prod = (%v, %v), want (true, true)", on, set)
	}
}
