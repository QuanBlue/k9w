package clusters

import (
	"context"
	"slices"
	"strings"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestServiceProxyClient(t *testing.T) {
	ctx := context.Background()

	// Nil registry fails with ErrUnknown.
	if _, _, err := (*Registry)(nil).ServiceProxyClient("prod", "monitoring", "prometheus:9090", ""); err == nil {
		t.Fatal("expected error for nil registry")
	}

	api := newFakeAPI(t, true)
	hb := &hookBackend{Backend: store.NewMemoryBackend()}
	r, _ := newRegistry(t, hb, Options{
		Groups:  StaticGroups(allowlist),
		Net:     &NetPolicy{AllowLoopback: true},
		HomeTLS: func(context.Context) *HomeTLS { return otherCA(t) },
		Test:    func(context.Context, Credentials) TestResult { return TestResult{OK: true} },
	})
	r.SetStatic([]StaticCluster{staticCluster("prod", api, "tok-1")})
	if err := r.Load(ctx); err != nil {
		t.Fatal(err)
	}

	// Primary ("default" / "") and unknown clusters are refused.
	for _, id := range []string{"", DefaultID, "missing"} {
		if _, _, err := r.ServiceProxyClient(id, "monitoring", "prometheus:9090", ""); err == nil {
			t.Errorf("expected error for cluster %q", id)
		}
	}

	// Valid remote cluster returns proxy client & URL.
	hc, base, err := r.ServiceProxyClient("prod", "monitoring", "prometheus:9090", "/select/0/prometheus")
	if err != nil || hc == nil {
		t.Fatalf("ServiceProxyClient = (%v, %q, %v)", hc, base, err)
	}
	wantSuffix := "/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/select/0/prometheus"
	if !strings.HasSuffix(base, wantSuffix) {
		t.Fatalf("base = %q, want suffix %q", base, wantSuffix)
	}

	// Traversal subPath is refused by ProxyHTTPClient as well.
	if _, _, err := r.ServiceProxyClient("prod", "monitoring", "prometheus:9090", "/../../secrets"); err == nil {
		t.Fatal("expected error for traversal subPath")
	}

	// GroupsAllowed reflects the configured allowlist.
	if got := r.GroupsAllowed(); !slices.Equal(got, allowlist) {
		t.Fatalf("GroupsAllowed = %v, want %v", got, allowlist)
	}

	// MetricsProxyRBACYAML renders both plain and port/scheme-qualified resourceNames.
	y1 := MetricsProxyRBACYAML("monitoring", "prometheus", "prometheus")
	if !strings.Contains(y1, `name: k9w-metrics-proxy`) || !strings.Contains(y1, `"prometheus"`) {
		t.Fatalf("MetricsProxyRBACYAML plain = %s", y1)
	}
	y2 := MetricsProxyRBACYAML("monitoring", "prometheus", "https:prometheus:9090")
	if !strings.Contains(y2, `"prometheus"`) || !strings.Contains(y2, `"https:prometheus:9090"`) {
		t.Fatalf("MetricsProxyRBACYAML qualified = %s", y2)
	}

	// OwnClient failure propagates cleanly.
	badFac, err := kube.NewImpersonatingFactory(&rest.Config{
		Host:            "https://127.0.0.1:1",
		TLSClientConfig: rest.TLSClientConfig{CAData: []byte("not-a-valid-pem")},
	}, "bad", allowlist, 0)
	if err != nil {
		t.Fatal(err)
	}
	r.lookup("prod").factory = badFac
	if _, _, err := r.ServiceProxyClient("prod", "monitoring", "prometheus:9090", ""); err == nil {
		t.Fatal("expected error when OwnClient fails")
	}
}
