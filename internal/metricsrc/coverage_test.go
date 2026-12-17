package metricsrc

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

type failReader struct{}

func (failReader) Read([]byte) (int, error) { return 0, errors.New("read failed") }

func selfSignedCAPEM(t *testing.T) []byte {
	t.Helper()
	k, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "test-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func TestMetricsrcFullCoverage(t *testing.T) {
	ctx := context.Background()
	prom := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer prom.Close()

	// 1. readBoundedReader, unwrapPath, rawURLPath, Config.normalize, checkClusterTarget.
	if _, err := readBoundedReader(failReader{}, 64); err == nil {
		t.Fatal("expected readBoundedReader error")
	}
	if unwrapPath(errors.New("plain")).Error() != "plain" {
		t.Fatal("unwrapPath non-PathError mismatch")
	}
	if rawURLPath("no-scheme") != "" {
		t.Fatal("rawURLPath without scheme should be empty")
	}
	if _, err := (Config{URL: "http://prom.monitoring.svc:9090/../../secrets"}).normalize(); err == nil {
		t.Fatal("expected normalize error on traversal *.svc URL")
	}
	if err := checkClusterTarget("prod", Config{URL: "http://prom.monitoring.svc:9090/../../secrets"}); err == nil {
		t.Fatal("expected checkClusterTarget error on traversal *.svc URL")
	}

	// 2. LoadFile parse error, ParseDeployment remote *.svc with bearer, readCAFile missing, readSecretFile bad chars.
	dir := t.TempDir()
	badCfgPath := filepath.Join(dir, "bad.yaml")
	if err := os.WriteFile(badCfgPath, []byte("unknownKey: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(badCfgPath); err == nil {
		t.Fatal("expected LoadFile parse error")
	}
	if _, err := ParseDeployment([]byte("clusters:\n  prod:\n    url: http://prom.monitoring.svc:9090\n    auth:\n      type: bearer\n      secretFile: /unused\n")); err == nil {
		t.Fatal("expected ParseDeployment remote *.svc bearer refusal")
	}
	if _, err := readCAFile(filepath.Join(dir, "missing.crt")); err == nil {
		t.Fatal("expected readCAFile missing error")
	}
	badSecPath := filepath.Join(dir, "bad.sec")
	if err := os.WriteFile(badSecPath, []byte("bad\x01secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readSecretFile(badSecPath); err == nil {
		t.Fatal("expected readSecretFile invalid key error")
	}

	// 3. Deployment: nowTime with nil now, reload() early return, Info/Config/Forget/Endpoint,
	// proxy paths (nil proxy, proxy error, proxy success + cached pbase, proxy bad URL),
	// secret/CA disappearance fallback, unchanged cache hit, and NewPromEndpoint error.
	if (&Deployment{}).nowTime().IsZero() {
		t.Fatal("nowTime with nil clock returned zero")
	}
	(&Deployment{}).reload()

	secPath := filepath.Join(dir, "tok")
	caPath := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(secPath, []byte("tok-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(caPath, selfSignedCAPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	depYAML := "clusters:\n" +
		"  default:\n" +
		"    url: " + prom.URL + "\n" +
		"    caFile: " + caPath + "\n" +
		"    auth:\n" +
		"      type: bearer\n" +
		"      secretFile: " + secPath + "\n" +
		"  prod:\n" +
		"    url: http://prom.monitoring.svc:9090\n"
	cfgPath := filepath.Join(dir, "metrics.yaml")
	if err := os.WriteFile(cfgPath, []byte(depYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	dep, err := LoadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 11, 10, 0, 0, 0, time.UTC)
	dep.setRuntime(nil, func() time.Time { return now })
	if dep.Info("missing") != nil {
		t.Fatal("expected nil Info for missing cluster")
	}
	if _, ok := dep.Config("missing"); ok {
		t.Fatal("expected false Config for missing cluster")
	}
	if cfg, ok := dep.Config("prod"); !ok || cfg.URL != "http://prom.monitoring.svc:9090" {
		t.Fatalf("Config(prod) = (%+v, %v)", cfg, ok)
	}
	if dep.Endpoint("missing", nil, prom.Client()) != nil {
		t.Fatal("expected nil Endpoint for missing cluster")
	}
	epDef := dep.Endpoint("default", nil, prom.Client())
	if epDef == nil {
		t.Fatal("expected default deployment Endpoint")
	}
	// Reload due with unchanged secret & CA hits cached endpoint branch.
	now = now.Add(snapshotTTL + time.Second)
	if dep.Endpoint("default", nil, prom.Client()) != epDef {
		t.Fatal("expected cached endpoint when secret & CA unchanged")
	}
	// Secret unreadable on reload -> keeps previous epDef.
	if err := os.Remove(secPath); err != nil {
		t.Fatal(err)
	}
	now = now.Add(snapshotTTL + time.Second)
	if dep.Endpoint("default", nil, prom.Client()) != epDef {
		t.Fatal("expected previous endpoint kept when secret disappears")
	}
	if err := os.WriteFile(secPath, []byte("tok-1"), 0o600); err != nil {
		t.Fatal(err)
	}
	// CA invalid on reload -> keeps previous epDef (distinct error from secret removal).
	if err := os.WriteFile(caPath, []byte("not-a-pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(snapshotTTL + time.Second)
	if dep.Endpoint("default", nil, prom.Client()) != epDef {
		t.Fatal("expected previous endpoint kept when CA invalid")
	}
	if err := os.WriteFile(caPath, selfSignedCAPEM(t), 0o600); err != nil {
		t.Fatal(err)
	}
	dep.Forget("default")
	dep.reload() // within snapshotTTL -> early return

	// Proxy branches on Deployment.endpoint("prod").
	if ep := dep.endpoint("prod", nil, nil, nil); ep != nil {
		t.Fatal("expected nil with nil proxy")
	}
	now = now.Add(snapshotTTL + time.Second)
	if ep := dep.endpoint("prod", nil, nil, func(string, string, string, string) (*http.Client, string, error) {
		return nil, "", errors.New("proxy unavailable")
	}); ep != nil {
		t.Fatal("expected nil on proxy error")
	}
	now = now.Add(snapshotTTL + time.Second)
	if ep := dep.endpoint("prod", nil, nil, func(string, string, string, string) (*http.Client, string, error) {
		return prom.Client(), "://bad-url", nil
	}); ep != nil {
		t.Fatal("expected nil on bad proxy URL")
	}
	now = now.Add(snapshotTTL + time.Second)
	okProxy := func(string, string, string, string) (*http.Client, string, error) {
		return prom.Client(), prom.URL + "/api/v1/namespaces/monitoring/services/prom:9090/proxy", nil
	}
	epProd := dep.endpoint("prod", nil, nil, okProxy)
	if epProd == nil {
		t.Fatal("expected proxy endpoint")
	}
	now = now.Add(snapshotTTL + time.Second)
	if dep.endpoint("prod", nil, nil, okProxy) != epProd {
		t.Fatal("expected cached proxy endpoint when base unchanged")
	}

	// Synthetic invalid entry in Deployment exercises NewPromEndpoint error branch.
	badDep := &Deployment{
		entries: map[string]*deployEntry{"bad": {cfg: Config{URL: "://bad"}}},
		log:     slog.New(slog.DiscardHandler),
		now:     func() time.Time { return now },
	}
	if badDep.Endpoint("bad", nil, nil) != nil {
		t.Fatal("expected nil endpoint on invalid synthetic config")
	}

	// 4. Sources methods: Forget(nil), buildEndpoint branches, override transient proxy error,
	// AssistantEndpoint, InClusterProxyTarget, AllowRawPromQL, SetClusterRightSizing, Test proxy errors.
	(*Sources)(nil).Forget("prod")

	mem := store.NewMemoryBackend()
	key := make([]byte, store.KeySize)
	proxyFail := true
	s := New(Options{
		Backend:    mem,
		Key:        key,
		HTTP:       prom.Client(),
		Deployment: dep,
		Proxy: func(cluster, ns, seg, sub string) (*http.Client, string, error) {
			if proxyFail {
				return nil, "", errors.New("cluster not ready")
			}
			return prom.Client(), prom.URL + "/api/v1/namespaces/" + ns + "/services/" + seg + "/proxy" + sub, nil
		},
	})
	if _, _, err := s.buildEndpoint("prod", Config{URL: "http://prom.monitoring.svc:9090/../../x"}, ""); err == nil {
		t.Fatal("expected buildEndpoint invalid *.svc URL error")
	}
	if _, _, err := s.buildEndpoint("prod", Config{URL: "http://prom.monitoring.svc:9090", AuthType: AuthBearer}, "tok"); err == nil {
		t.Fatal("expected buildEndpoint remote *.svc bearer refusal")
	}
	noProxySrc := New(Options{Backend: mem, Key: key})
	if _, _, err := noProxySrc.buildEndpoint("prod", Config{URL: "http://prom.monitoring.svc:9090", AuthType: AuthNone}, ""); err == nil {
		t.Fatal("expected buildEndpoint nil proxy error")
	}
	if _, _, err := s.buildEndpoint("prod", Config{URL: "http://prom.monitoring.svc:9090", AuthType: AuthNone}, ""); err == nil {
		t.Fatal("expected buildEndpoint proxy error")
	}

	// Store a remote *.svc override while proxy fails -> override returns nil transiently, then works when proxy recovers.
	if _, err := s.put(ctx, "prod", PutInput{Config: Config{URL: "http://prom.monitoring.svc:9090", AuthType: AuthNone}}, "admin", true); err != nil {
		t.Fatal(err)
	}
	if s.Override("prod") != nil {
		t.Fatal("expected nil override while proxy failing")
	}
	proxyFail = false
	if s.Override("prod") == nil {
		t.Fatal("expected override to recover after transient proxy error")
	}

	// Test remote *.svc errors: bearer refused, proxy error returned in TestResult.Error.
	if _, err := s.Test(ctx, "prod", TestInput{Config: &Config{URL: "http://prom.monitoring.svc:9090", AuthType: AuthBearer}, Secret: "t"}); err == nil {
		t.Fatal("expected Test error for remote *.svc + bearer")
	}
	proxyFail = true
	res, err := s.Test(ctx, "prod", TestInput{Config: &Config{URL: "http://prom.monitoring.svc:9090", AuthType: AuthNone}})
	if err != nil || res.OK || !strings.Contains(res.Error, "cluster not ready") {
		t.Fatalf("Test proxy error = (%+v, %v)", res, err)
	}
	proxyFail = false

	// AssistantEndpoint(""), AssistantEndpoint nil, InClusterProxyTarget (deployment + non-svc), AllowRawPromQL("").
	if s.AssistantEndpoint("") == nil {
		t.Fatal("expected AssistantEndpoint for default")
	}
	if noProxySrc.AssistantEndpoint("none") != nil {
		t.Fatal("expected nil AssistantEndpoint without override or deployment")
	}
	if err := s.Clear(ctx, "prod"); err != nil {
		t.Fatal(err)
	}
	if tgt, ok := s.InClusterProxyTarget("prod"); !ok || tgt.Service != "prom" {
		t.Fatalf("InClusterProxyTarget from deployment = (%+v, %v)", tgt, ok)
	}
	if _, err := s.Put(ctx, "ext", PutInput{Config: Config{URL: prom.URL, AuthType: AuthNone}}, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, ok := s.InClusterProxyTarget("ext"); ok {
		t.Fatal("expected false InClusterProxyTarget for external URL")
	}
	if s.AllowRawPromQL("") {
		t.Fatal("expected false AllowRawPromQL when not enabled")
	}

	// SetClusterRightSizing edge cases.
	if err := s.SetClusterRightSizing(ctx, "bad cluster!", true, false); err == nil {
		t.Fatal("expected invalid cluster error in SetClusterRightSizing")
	}
	if err := s.SetClusterRightSizing(ctx, clusters.DefaultID, true, false); err != nil {
		t.Fatal(err)
	}
	if on, set := s.ClusterRightSizing(clusters.DefaultID); !set || !on {
		t.Fatalf("default right-sizing = (%v, %v)", on, set)
	}

	// 5. ClusterAIWithError + PutClusterAI edge cases.
	snap, err := mem.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if snap.Data == nil {
		snap.Data = map[string][]byte{}
	}
	snap.Data[entryAIPrefix+"wsref"] = mustJSON(t, ClusterAIPolicy{Mode: AIModeSelected, Models: []string{" p1/m1 "}})
	snap.Data[entryAIPrefix+"allclr"] = mustJSON(t, ClusterAIPolicy{Mode: AIModeAll, Models: []string{"p1/m1"}})
	if err := mem.Save(ctx, snap, snap.Data); err != nil {
		t.Fatal(err)
	}
	s.forget()
	if p, err := s.ClusterAIWithError(ctx, "wsref"); err == nil || p.Mode != AIModeOff {
		t.Fatalf("wsref policy = (%+v, %v), want off+err", p, err)
	}
	if p, err := s.ClusterAIWithError(ctx, "allclr"); err != nil || p.Mode != AIModeAll || p.Models != nil {
		t.Fatalf("allclr policy = (%+v, %v), want all with nil models", p, err)
	}

	if _, err := s.PutClusterAI(ctx, "bad cluster!", ClusterAIPolicy{Mode: AIModeAll}, "admin"); err == nil {
		t.Fatal("expected bad cluster error")
	}
	if _, err := s.PutClusterAI(ctx, clusters.DefaultID, ClusterAIPolicy{Mode: AIModeAll}, "admin"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.PutClusterAI(ctx, "prod", ClusterAIPolicy{Mode: "bogus"}, "admin"); err == nil {
		t.Fatal("expected invalid mode error")
	}
	tooMany := make([]string, maxClusterAIModels+1)
	for i := range tooMany {
		tooMany[i] = "p/m"
	}
	if _, err := s.PutClusterAI(ctx, "prod", ClusterAIPolicy{Mode: AIModeSelected, Models: tooMany}, "admin"); err == nil {
		t.Fatal("expected too many models error")
	}
	if _, err := s.PutClusterAI(ctx, "prod", ClusterAIPolicy{Mode: AIModeSelected, Models: []string{"  ", "p/" + strings.Repeat("a", maxModelRefLen)}}, "admin"); err == nil {
		t.Fatal("expected long model ref error")
	}
	if _, err := s.PutClusterAI(ctx, "prod", ClusterAIPolicy{Mode: AIModeSelected, Models: []string{"noslash"}}, "admin"); err == nil {
		t.Fatal("expected invalid model ref format error")
	}
	if _, err := s.PutClusterAI(ctx, "prod", ClusterAIPolicy{Mode: AIModeSelected, Models: []string{"  "}}, "admin"); err == nil {
		t.Fatal("expected empty models error")
	}
	// PutClusterAI mutate failure when store is nil (read-only).
	roSrc := New(Options{})
	if _, err := roSrc.PutClusterAI(ctx, "prod", ClusterAIPolicy{Mode: AIModeOff}, "admin"); err == nil {
		t.Fatal("expected mutate error with nil backend")
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
