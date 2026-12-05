package app

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"k8s.io/client-go/rest"
)

type stubResolver struct {
	ips []netip.Addr
	err error
}

func (s stubResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return s.ips, s.err
}

func TestOwnClusterAddrsAndNewFactory(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"apiVersion":"discovery.k8s.io/v1","kind":"EndpointSliceList","items":[{"endpoints":[{"addresses":["10.96.0.1","not-an-ip"]}]}]}`)
	}))
	defer srv.Close()

	fac := kube.NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	res := stubResolver{ips: []netip.Addr{netip.MustParseAddr("10.96.0.2")}}
	addrs := ownClusterAddrs(context.Background(), fac, res)
	if len(addrs) != 2 {
		t.Fatalf("ownClusterAddrs = %v", addrs)
	}

	// newFactory branches: invalid mode -> ErrNoMode; missing kubeconfig -> error.
	if _, err := newFactory(&config.Config{}, "v1"); err != config.ErrNoMode {
		t.Fatalf("newFactory empty mode = %v", err)
	}
	if _, err := newFactory(&config.Config{Mode: config.ModeDev, Kubeconfig: "/nonexistent"}, "v1"); err == nil {
		t.Fatal("expected ModeDev error for missing kubeconfig")
	}
	if _, err := newFactory(&config.Config{Mode: config.ModeLocal, Kubeconfig: "/nonexistent"}, "v1"); err == nil {
		t.Fatal("expected ModeLocal error for missing kubeconfig")
	}
	if _, err := newFactory(&config.Config{Mode: config.ModeInCluster}, "v1"); err == nil {
		t.Fatal("expected ModeInCluster error outside pod")
	}
}
