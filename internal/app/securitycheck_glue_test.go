package app

import (
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/store"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestProxyGetter(t *testing.T) {
	const base = "/api/v1/namespaces/shop/services/http:auth:8080/proxy"
	var followed bool
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != "Bearer own-token" {
			t.Errorf("unexpected request %s", r.Method)
		}
		switch strings.TrimPrefix(r.URL.Path, base) {
		case "/big":
			io.WriteString(w, strings.Repeat("a", 100))
		case "/redirect":
			http.Redirect(w, r, base+"/followed", http.StatusFound)
		case "/followed":
			followed = true
		case "/login":
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"error":"unauthorized"}`)
		case "/credential":
			w.WriteHeader(http.StatusUnauthorized)
			io.WriteString(w, `{"kind":"Status","reason":"Unauthorized"}`)
		case "/down":
			w.WriteHeader(http.StatusServiceUnavailable)
			io.WriteString(w, `{"kind":"Status","reason":"ServiceUnavailable"}`)
		case "/down-text":
			w.WriteHeader(http.StatusBadGateway)
			io.WriteString(w, "Error trying to reach service: 'refused'")
		case "/own-error":
			w.WriteHeader(http.StatusInternalServerError)
			io.WriteString(w, "workload error")
		case "/cut":
			w.Header().Set("Content-Length", "50")
			io.WriteString(w, "short")
		}
	}))
	defer s.Close()
	cs, err := kubernetes.NewForConfig(&rest.Config{Host: s.URL, BearerToken: "own-token"})
	if err != nil {
		t.Fatal(err)
	}
	g := proxyGetter{cs.Discovery().RESTClient()}
	for path, want := range map[string]int{"/big": 200, "/redirect": 302, "/login": 401, "/own-error": 500} {
		status, body, err := g.Get(t.Context(), base+path, 16)
		if err != nil || status != want || len(body) > 16 {
			t.Errorf("%s: status %d, %d bytes, %v", path, status, len(body), err)
		}
	}
	if followed {
		t.Error("a redirect was followed")
	}
	if _, _, err := g.Get(t.Context(), base+"/credential", 8192); !apierrors.IsForbidden(err) {
		t.Errorf("refused credential: %v", err)
	}
	for _, path := range []string{"/down", "/down-text", "/cut"} {
		if _, _, err := g.Get(t.Context(), base+path, 8192); err == nil {
			t.Errorf("%s counted as an answer of the workload", path)
		}
	}
	s.Close()
	if _, _, err := g.Get(t.Context(), base+"/big", 16); err == nil {
		t.Error("closed API server gave no error")
	}
	if _, _, err := (proxyGetter{}).Get(t.Context(), base, 16); err == nil {
		t.Error("missing client gave no error")
	}
	bare, err := rest.NewRESTClient(cs.Discovery().RESTClient().Get().AbsPath("/").URL(), "", rest.ClientContentConfig{}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := (proxyGetter{bare}).Get(t.Context(), base, 16); err == nil {
		t.Error("closed API server gave no error without an own HTTP client")
	}
}

func TestSecurityCheckGlue(t *testing.T) {
	log := slog.New(slog.DiscardHandler)
	dir := t.TempDir()
	local := securityCheckGlue(&config.Config{}, Deps{}, dir, nil, log)
	if local.DirectProber != nil || local.ProxyProber(nil) == nil || local.Scan == nil {
		t.Fatal("outside a cluster only the API server proxy can probe")
	}
	if a := local.Advice("actuator-env"); a.Fix == "" {
		t.Fatal("no advice for an open environment endpoint")
	}
	if err := local.WriteImageList(t.Context(), "default", []string{"shop:v1"}); err != nil {
		t.Fatal(err)
	}
	doc, err := secscan.LoadImageDocument(t.Context(), securityImagesBackend(&config.Config{}, Deps{}, dir, log))
	if err != nil || len(doc.Images["default"]) != 1 {
		t.Fatalf("image list: %+v, %v", doc.Images, err)
	}
	if local.Images(nil) == nil {
		t.Fatal("no image source")
	}
	inCluster := &config.Config{Mode: config.ModeInCluster}
	if e := securityCheckGlue(inCluster, Deps{}, "", nil, log); e.DirectProber == nil || e.DirectProber() == nil {
		t.Fatal("no direct prober inside a cluster")
	}
	if b, ok := securityImagesBackend(inCluster, Deps{}, "", log).(*securityBackend); !ok || b.name != store.SecurityImagesSecretName {
		t.Fatalf("in-cluster backend %T", b)
	}
	for _, cfg := range []*config.Config{{Dev: true}, {}} {
		if _, ok := securityImagesBackend(cfg, Deps{}, "", log).(*store.MemoryBackend); !ok {
			t.Fatal("expected memory")
		}
	}
}
