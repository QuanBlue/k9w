package metricsrc

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"log/slog"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/store"
)

func writeTestCertPEM(t *testing.T, dir string) string {
	t.Helper()
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tpl, tpl, &k.PublicKey, k)
	if err != nil {
		t.Fatal(err)
	}
	b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	p := filepath.Join(dir, "ca.crt")
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadFileAndPrecedence(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	secretsDir := filepath.Join(dir, "secrets")
	if err := os.Mkdir(secretsDir, 0o700); err != nil {
		t.Fatal(err)
	}

	srvDefault := newPromServer(t)
	srvVM := newPromServer(t)
	srvOverride := newPromServer(t)
	srvLegacy := newPromServer(t)

	if err := os.WriteFile(filepath.Join(secretsDir, "prod"), []byte("  vm-token-1 \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	caPath := writeTestCertPEM(t, dir)

	cfgPath := filepath.Join(dir, "metrics.yaml")
	yamlBody := `
secretsDir: ` + secretsDir + `
clusters:
  default:
    kind: prometheus
    url: ` + srvDefault.URL + `
    timeout: 15s
    allowRawPromQL: true
  prod:
    kind: victoriametrics-cluster
    url: ` + srvVM.URL + `
    tenant: "100:2"
    auth:
      type: bearer
    caFile: ` + caPath + `
    allowRawPromQL: false
`
	if err := os.WriteFile(cfgPath, []byte(yamlBody), 0o600); err != nil {
		t.Fatal(err)
	}

	dep, err := LoadFile(cfgPath)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}

	legacyEP, err := ai.NewPromEndpoint(nil, ai.PromSpec{URL: srvLegacy.URL}, nil)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	s, mem := newSources(t, func(o *Options) {
		o.Deployment = dep
		o.Now = func() time.Time { return now }
		o.Default = func() *ai.PromEndpoint { return legacyEP }
		o.DefaultInfo = func() *DefaultInfo { return &DefaultInfo{URL: srvLegacy.URL, AuthType: AuthNone} }
	})

	// Primary cluster uses per-cluster deployment config over legacy ai.metrics.prometheus default.
	vDef, err := s.View(ctx, "default")
	if err != nil || vDef.Source != "default" || vDef.Default == nil || vDef.Default.Kind != KindPrometheus || vDef.Default.URL != srvDefault.URL {
		t.Fatalf("default view = %+v, err=%v", vDef, err)
	}
	q, scDef := s.Query("default")
	if q == nil || !strings.HasPrefix(scDef, "default#m") {
		t.Fatalf("default query scope = %q, q=%v", scDef, q)
	}
	if _, err := q(ctx, "vector(1)"); err != nil {
		t.Fatal(err)
	}
	if srvDefault.lastPath() != "/api/v1/query" || srvLegacy.lastPath() != "" {
		t.Fatalf("unexpected targets: default=%q legacy=%q", srvDefault.lastPath(), srvLegacy.lastPath())
	}
	if !s.AllowRawPromQL("default") {
		t.Error("AllowRawPromQL(default) = false, want true")
	}

	// Remote cluster uses VictoriaMetrics cluster path with tenant and rotating secret from secretsDir.
	srvVM.set(func(p *promServer) { p.wantAuth = "Bearer vm-token-1" })
	vProd, err := s.View(ctx, "prod")
	if err != nil || vProd.Source != "default" || vProd.Default == nil || vProd.Default.Kind != KindVMCluster || vProd.Default.Tenant != "100:2" || vProd.Default.AuthType != AuthBearer {
		t.Fatalf("prod view = %+v, err=%v", vProd, err)
	}
	qProd, _ := s.Query("prod")
	if _, err := qProd(ctx, "vector(1)"); err != nil {
		t.Fatalf("prod query: %v", err)
	}
	if srvVM.lastPath() != "/select/100:2/prometheus/api/v1/query" {
		t.Fatalf("vm path = %q", srvVM.lastPath())
	}
	if ep := s.AssistantEndpoint("prod"); ep == nil {
		t.Error("AssistantEndpoint(prod) = nil")
	}
	if s.AllowRawPromQL("prod") {
		t.Error("AllowRawPromQL(prod) = true, want false")
	}

	// Secret rotation takes effect after snapshotTTL.
	if err := os.WriteFile(filepath.Join(secretsDir, "prod"), []byte("vm-token-2"), 0o600); err != nil {
		t.Fatal(err)
	}
	srvVM.set(func(p *promServer) { p.wantAuth = "Bearer vm-token-2" })
	now = now.Add(snapshotTTL + time.Second)
	qProd2, _ := s.Query("prod")
	if _, err := qProd2(ctx, "vector(1)"); err != nil {
		t.Fatalf("prod query after rotation: %v", err)
	}

	// Console override on default wins over deployment while preserving Helm's AllowRawPromQL gate.
	if _, err := s.put(ctx, "default", PutInput{Config: Config{Kind: KindVMSingle, URL: srvOverride.URL}}, "admin", true); err != nil {
		t.Fatal(err)
	}
	qOver, scOver := s.Query("default")
	if _, err := qOver(ctx, "vector(1)"); err != nil {
		t.Fatal(err)
	}
	if srvOverride.lastPath() != "/api/v1/query" || !strings.HasPrefix(scOver, "default#o") {
		t.Fatalf("override not used: path=%q scope=%q", srvOverride.lastPath(), scOver)
	}
	if !s.AllowRawPromQL("default") {
		t.Error("AllowRawPromQL(default) should stay true after console override when enabled in Helm")
	}
	if ep := s.AssistantEndpoint("default"); ep == nil || ep.Test(ctx).OK != true {
		t.Error("AssistantEndpoint(default) failed after override")
	}

	// A broken console override fails closed and surfaces the error instead of silently falling back to deployment.
	snap, err := mem.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	snap.Data[entryOf("default")] = []byte("{corrupt")
	if err := mem.Save(ctx, snap, snap.Data); err != nil {
		t.Fatal(err)
	}
	s.Forget("default")
	now = now.Add(snapshotTTL + time.Second)
	if _, _, ok := s.Effective("default"); ok {
		t.Error("Effective(default) silently fell back to deployment despite broken console override")
	}
	if ep, reason := s.AssistantEndpointStatus("default"); ep != nil || reason == "" {
		t.Errorf("AssistantEndpointStatus(default) = (%v, %q), want nil with error reason", ep, reason)
	}
	if v, verr := s.View(ctx, "default"); verr != nil || v.Override == nil || v.Override.Problem == "" {
		t.Errorf("View(default) should surface broken override problem: %+v err=%v", v, verr)
	}

	// Legacy SetEnabledWithDefault clears override when matching deployment default.
	if err := s.SetEnabledWithDefault(ctx, true, false); err != nil {
		t.Fatal(err)
	}
	if on, set := s.ClusterRightSizing("default"); !set || !on {
		t.Fatalf("expected override on=true set=true, got on=%v set=%v", on, set)
	}
	if err := s.SetEnabledWithDefault(ctx, false, false); err != nil {
		t.Fatal(err)
	}
	if _, set := s.ClusterRightSizing("default"); set {
		t.Fatal("expected SetEnabledWithDefault matching deployment default to clear override")
	}
}

func TestParseDeploymentRejectsInvalid(t *testing.T) {
	dir := t.TempDir()
	badCA := filepath.Join(dir, "bad.crt")
	_ = os.WriteFile(badCA, []byte("not-a-cert"), 0o600)
	emptySec := filepath.Join(dir, "empty")
	_ = os.WriteFile(emptySec, []byte("  \n"), 0o600)

	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"unknown field", "clusters:\n  default:\n    url: http://prom:9090\n    secret: inline\n", "unknown field"},
		{"invalid cluster id", "clusters:\n  Bad_ID:\n    url: http://prom:9090\n", "invalid cluster id"},
		{"tenant on prometheus", "clusters:\n  default:\n    kind: prometheus\n    url: http://prom:9090\n    tenant: \"1\"\n", "tenant"},
		{"select path on vm", "clusters:\n  default:\n    kind: victoriametrics-cluster\n    url: http://vm:8481/select/0/prometheus\n", "vmselect"},
		{"ca and insecure", "clusters:\n  default:\n    url: https://prom:9090\n    caFile: " + badCA + "\n    insecureSkipTLSVerify: true\n", "exclude each other"},
		{"bad ca", "clusters:\n  default:\n    url: https://prom:9090\n    caFile: " + badCA + "\n", "PEM"},
		{"secret on none", "clusters:\n  default:\n    url: http://prom:9090\n    auth:\n      type: none\n      secretFile: " + emptySec + "\n", "only for bearer or basic"},
		{"missing secret on bearer", "clusters:\n  default:\n    url: http://prom:9090\n    auth:\n      type: bearer\n", "secretFile or secretsDir is required"},
		{"empty secret file", "clusters:\n  default:\n    url: http://prom:9090\n    auth:\n      type: bearer\n      secretFile: " + emptySec + "\n", "empty"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseDeployment([]byte(tc.yaml)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}

func TestNetguardAppliesToDirectURLs(t *testing.T) {
	ctx := context.Background()
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"success","data":{"resultType":"vector","result":[]}}`))
	}))
	defer srv.Close()

	// Default strict netguard blocks loopback (127.0.0.1).
	strictNet := &netguard.Policy{}

	// 1. Console direct URL is blocked by netguard (both Test and Query).
	key := make([]byte, store.KeySize)
	sConsole := New(Options{Backend: store.NewMemoryBackend(), Key: key, Net: strictNet})
	if _, err := sConsole.Put(ctx, "prod", PutInput{
		Config: Config{URL: srv.URL, Direct: true, AuthType: AuthNone},
	}, "admin"); err != nil {
		t.Fatalf("Put: %v", err)
	}
	res, err := sConsole.Test(ctx, "prod", TestInput{})
	if err != nil || res.OK || !strings.Contains(strings.ToLower(res.Error), "network policy") {
		t.Fatalf("console direct Test = (%+v, %v), want netguard policy refusal", res, err)
	}
	if q, _ := sConsole.Query("prod"); q != nil {
		if _, qerr := q(ctx, "up"); qerr == nil || !strings.Contains(strings.ToLower(qerr.Error()), "network policy") {
			t.Fatalf("console direct Query = %v, want netguard policy refusal", qerr)
		}
	}

	// 2. Deployment (--metrics-config) direct URL is also blocked by netguard.
	dep, err := ParseDeployment([]byte("clusters:\n  prod:\n    url: " + srv.URL + "\n    direct: true\n"))
	if err != nil {
		t.Fatal(err)
	}
	sDeploy := New(Options{Deployment: dep, Net: strictNet})
	q, _ := sDeploy.Query("prod")
	if q == nil {
		t.Fatal("expected deployment query func")
	}
	if _, qerr := q(ctx, "up"); qerr == nil || !strings.Contains(strings.ToLower(qerr.Error()), "network policy") {
		t.Fatalf("deployment direct Query = %v, want netguard policy refusal", qerr)
	}
	if hits.Load() != 0 {
		t.Fatalf("blocked direct URLs still hit server %d times", hits.Load())
	}
}

func TestDeploymentRotationAndSecretsNeverLeak(t *testing.T) {
	ctx := context.Background()
	dir := t.TempDir()
	var logBuf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logBuf, nil))

	srvA := newPromServer(t)
	srvB := newPromServer(t)

	// Simulate Kubernetes projected Secret mount via atomic ..data symlink swap.
	secRoot := filepath.Join(dir, "secrets")
	v1Dir := filepath.Join(secRoot, "..v1")
	v2Dir := filepath.Join(secRoot, "..v2")
	if err := os.MkdirAll(v1Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(v2Dir, 0o700); err != nil {
		t.Fatal(err)
	}
	const pass1 = "basic-secret-alpha-1111"
	const pass2 = "basic-secret-beta-2222"
	if err := os.WriteFile(filepath.Join(v1Dir, "prod"), []byte(pass1), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(v2Dir, "prod"), []byte(pass2), 0o600); err != nil {
		t.Fatal(err)
	}
	dataLink := filepath.Join(secRoot, "..data")
	if err := os.Symlink(v1Dir, dataLink); err != nil {
		t.Fatal(err)
	}
	prodSecLink := filepath.Join(secRoot, "prod")
	if err := os.Symlink(filepath.Join("..data", "prod"), prodSecLink); err != nil {
		t.Fatal(err)
	}

	caPath := writeTestCertPEM(t, dir)
	cfgPath := filepath.Join(dir, "metrics.yaml")
	writeCfg := func(targetURL string) {
		body := "clusters:\n  prod:\n    url: " + targetURL + "\n    direct: true\n    auth:\n      type: basic\n      username: metrics\n      secretFile: " + prodSecLink + "\n    caFile: " + caPath + "\n"
		tmp := cfgPath + ".tmp"
		if err := os.WriteFile(tmp, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(tmp, cfgPath); err != nil {
			t.Fatal(err)
		}
	}
	writeCfg(srvA.URL)

	dep, err := LoadFile(cfgPath)
	if err != nil {
		t.Fatalf("LoadFile: %v", err)
	}
	now := time.Unix(2000, 0)
	s, _ := newSources(t, func(o *Options) {
		o.Deployment = dep
		o.Log = logger
		o.Now = func() time.Time { return now }
	})

	basicHdr := func(pw string) string {
		return "Basic " + base64.StdEncoding.EncodeToString([]byte("metrics:"+pw))
	}
	srvA.set(func(p *promServer) { p.wantAuth = basicHdr(pass1) })
	q, _ := s.Query("prod")
	if _, err := q(ctx, "vector(1)"); err != nil {
		t.Fatalf("initial query: %v", err)
	}

	// Rotate Secret via atomic symlink swap (..data_tmp -> rename over ..data).
	tmpLink := filepath.Join(secRoot, "..data_tmp")
	if err := os.Symlink(v2Dir, tmpLink); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(tmpLink, dataLink); err != nil {
		t.Fatal(err)
	}
	srvA.set(func(p *promServer) { p.wantAuth = basicHdr(pass2) })
	now = now.Add(snapshotTTL + time.Second)
	q2, _ := s.Query("prod")
	if _, err := q2(ctx, "vector(1)"); err != nil {
		t.Fatalf("query after symlink secret rotation: %v", err)
	}

	// Rotate CA file on disk as well.
	_ = writeTestCertPEM(t, dir)
	now = now.Add(snapshotTTL + time.Second)
	q3, _ := s.Query("prod")
	if _, err := q3(ctx, "vector(1)"); err != nil {
		t.Fatalf("query after CA rotation: %v", err)
	}

	// Rotate --metrics-config itself atomically to point to srvB.
	writeCfg(srvB.URL)
	srvB.set(func(p *promServer) { p.wantAuth = basicHdr(pass2) })
	now = now.Add(snapshotTTL + time.Second)
	if info := dep.Info("prod"); info == nil || info.URL != srvB.URL {
		t.Fatalf("Info after config rotation = %+v, want %s", info, srvB.URL)
	} else if info.Username != "metrics" || !info.CustomCA || info.InsecureSkipTLSVerify || info.Timeout != "10s" {
		t.Fatalf("Info misses what the form shows: %+v", info)
	}
	q4, _ := s.Query("prod")
	if _, err := q4(ctx, "vector(1)"); err != nil {
		t.Fatalf("query after config rotation: %v", err)
	}

	// Corrupt rotated config keeps previous valid entries cleanly.
	if err := os.WriteFile(cfgPath, []byte(":::bad yaml::: ["), 0o600); err != nil {
		t.Fatal(err)
	}
	now = now.Add(snapshotTTL + time.Second)
	if info := dep.Info("prod"); info == nil || info.URL != srvB.URL {
		t.Fatalf("corrupt config overwrote valid entries: %+v", info)
	}

	// Unreadable (deleted) config keeps previous valid entries cleanly.
	if err := os.Remove(cfgPath); err != nil {
		t.Fatal(err)
	}
	now = now.Add(snapshotTTL + time.Second)
	if info := dep.Info("prod"); info == nil || info.URL != srvB.URL {
		t.Fatalf("missing config overwrote valid entries: %+v", info)
	}

	// Non-regular file (directory) and oversized files are rejected safely.
	if _, err := LoadFile(dir); err == nil || !strings.Contains(err.Error(), "regular file") {
		t.Fatalf("directory LoadFile = %v, want regular file error", err)
	}
	bigFile := filepath.Join(dir, "big.yaml")
	if err := os.WriteFile(bigFile, bytes.Repeat([]byte(" "), maxMetricsFileBytes+10), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadFile(bigFile); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("oversized LoadFile = %v", err)
	}
	bigSec := filepath.Join(dir, "big.sec")
	if err := os.WriteFile(bigSec, bytes.Repeat([]byte("a"), maxSecretFileBytes+10), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readSecretFile(bigSec); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("oversized secret = %v", err)
	}

	// Ensure neither plaintext passwords nor base64 credentials leaked into logs or views.
	v, err := s.View(ctx, "prod")
	if err != nil {
		t.Fatal(err)
	}
	checkText := logBuf.String() + v.Default.URL + v.Default.AuthType
	for _, secret := range []string{pass1, pass2, base64.StdEncoding.EncodeToString([]byte("metrics:" + pass1)), base64.StdEncoding.EncodeToString([]byte("metrics:" + pass2))} {
		if strings.Contains(checkText, secret) {
			t.Fatalf("secret %q leaked into logs/view: %s", secret, checkText)
		}
	}
}
