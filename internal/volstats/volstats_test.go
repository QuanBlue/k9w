package volstats

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	authv1 "k8s.io/api/authentication/v1"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"
	"k8s.io/client-go/rest"
	k8stesting "k8s.io/client-go/testing"
)

const summaryJSON = `{
 "node": {"nodeName": "n1", "fs": {"usedBytes": 1}},
 "pods": [
  {"podRef": {"name": "db-0", "namespace": "app"},
   "containers": [{"name": "c", "logs": {"usedBytes": 5}}],
   "volume": [
     {"name": "data", "pvcRef": {"name": "data-db-0", "namespace": "app"}, "usedBytes": 300, "capacityBytes": 1000, "availableBytes": 700},
     {"name": "cfg", "usedBytes": 4, "capacityBytes": 8},
     {"name": "tok", "pvcRef": {"name": "nocap", "namespace": "app"}}
   ]},
  {"podRef": {"name": "db-1", "namespace": "app"},
   "volume": [{"name": "data", "pvcRef": {"name": "data-db-0", "namespace": "app"}, "usedBytes": 350, "capacityBytes": 1000}]}
 ]}`

// kubelet starts a TLS server standing for a kubelet and returns a client of
// it that trusts its certificate, and its address.
func kubelet(t *testing.T, h http.Handler) (*Kubelet, netip.Addr, *httptest.Server) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	return kubeletWith(t, srv, &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
}

func kubeletWith(t *testing.T, srv *httptest.Server, cfg *tls.Config) (*Kubelet, netip.Addr, *httptest.Server) {
	t.Helper()
	u, _ := url.Parse(srv.URL)
	ap := netip.MustParseAddrPort(u.Host)
	k := NewKubelet(bearer{src: FileTokenStatic("tok-secret"), next: &http.Transport{TLSClientConfig: cfg}}, int(ap.Port()), 2*time.Second)
	return k, ap.Addr(), srv
}

// FileTokenStatic is a fixed token, for tests.
type FileTokenStatic string

func (f FileTokenStatic) Token(context.Context) (string, error) { return string(f), nil }

func TestSummaryReadsClaimVolumes(t *testing.T) {
	var path, auth atomic.Value
	k, ip, _ := kubelet(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path.Store(r.URL.RequestURI())
		auth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(summaryJSON))
	}))
	got, err := k.Summary(context.Background(), ip)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["app/data-db-0"] != (Usage{Used: 350, Capacity: 1000}) {
		t.Fatalf("got %+v", got) // the larger figure of the two pods; volumes without a claim or capacity are skipped
	}
	if path.Load() != "/stats/summary" {
		t.Errorf("path %v", path.Load())
	}
	if auth.Load() != "Bearer tok-secret" {
		t.Errorf("authorization %v", auth.Load())
	}
}

func TestSummaryRefusesRedirects(t *testing.T) {
	var followed atomic.Bool
	target := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { followed.Store(true) }))
	defer target.Close()
	k, ip, _ := kubelet(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/stats/summary", http.StatusFound)
	}))
	if _, err := k.Summary(context.Background(), ip); err == nil || !strings.Contains(err.Error(), "302") {
		t.Fatalf("err = %v", err)
	}
	if followed.Load() {
		t.Fatal("the redirect was followed: the credential went to another address")
	}
}

func TestSummarySizeCap(t *testing.T) {
	k, ip, _ := kubelet(t, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"pods":[`))
		pod := `{"podRef":{"name":"p","namespace":"n"},"volume":[]},`
		for i := 0; i < 200; i++ {
			_, _ = w.Write([]byte(pod))
		}
		_, _ = w.Write([]byte(`{}]}`))
	}))
	k.maxBody = 1024
	if _, err := k.Summary(context.Background(), ip); err == nil || !strings.Contains(err.Error(), "larger than") {
		t.Fatalf("err = %v", err)
	}
	k.maxBody = MaxSummaryBytes
	if _, err := k.Summary(context.Background(), ip); err != nil {
		t.Fatalf("under the cap: %v", err)
	}
}

func TestSummaryErrors(t *testing.T) {
	for name, h := range map[string]http.HandlerFunc{
		"forbidden": func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no", http.StatusForbidden) },
		"not json":  func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte("<html>")) },
		"truncated": func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(`{"pods":[{"volume":[`)) },
	} {
		k, ip, _ := kubelet(t, h)
		if _, err := k.Summary(context.Background(), ip); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
	k, _, _ := kubelet(t, http.NotFoundHandler())
	if _, err := k.Summary(context.Background(), netip.Addr{}); err == nil {
		t.Error("an invalid address was accepted")
	}
}

// The certificate of the kubelet is verified: a server whose certificate the CA
// does not vouch for gets no request (and so no token).
func TestSummaryVerifiesCertificate(t *testing.T) {
	var hit atomic.Bool
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { hit.Store(true) }))
	defer srv.Close()
	pool := x509.NewCertPool() // trusts nothing
	k, ip, _ := kubeletWith(t, srv, &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12})
	if _, err := k.Summary(context.Background(), ip); err == nil {
		t.Fatal("an unverifiable certificate was accepted")
	}
	if hit.Load() {
		t.Fatal("the request reached a server with an unverified certificate")
	}
}

func writeCA(t *testing.T, srv *httptest.Server) string {
	t.Helper()
	p := t.TempDir() + "/ca.pem"
	b := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	if err := writeFile(p, b); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNewRefusesInsecureWithoutDedicatedToken(t *testing.T) {
	base := restBase()
	_, err := New(Setup{Port: 10250, Interval: time.Minute, Insecure: true, Base: base})
	if err == nil || !strings.Contains(err.Error(), "dedicated token") {
		t.Fatalf("err = %v", err)
	}
	if _, err := New(Setup{Port: 10250, Interval: time.Minute, Insecure: true, TokenFile: "/x", CAFile: "/ca", Base: base}); err == nil {
		t.Fatal("insecure with a CA file accepted")
	}
	if _, err := New(Setup{Port: 10250, Interval: time.Minute, TokenFile: "/x", ServiceAccount: "a", Base: base}); err == nil {
		t.Fatal("token file with a service account accepted")
	}
	if _, err := New(Setup{Port: 10250, Interval: time.Minute, Insecure: true, TokenFile: "/x", Base: base}); err != nil {
		t.Fatalf("insecure with a token file: %v", err)
	}
}

// With a dedicated token and --insecure, a self-signed kubelet is reached and the
// token is the only credential sent.
func TestPollerEndToEndWithTokenFileAndInsecure(t *testing.T) {
	var auth atomic.Value
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(summaryJSON))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	ap := netip.MustParseAddrPort(u.Host)
	tokenFile := t.TempDir() + "/token"
	if err := writeFile(tokenFile, []byte("abc.def\n")); err != nil {
		t.Fatal(err)
	}
	p, err := New(Setup{Port: int(ap.Port()), Interval: 50 * time.Millisecond, Insecure: true, TokenFile: tokenFile, Base: restBase()})
	if err != nil {
		t.Fatal(err)
	}
	// Replace the node list (the API server is not there).
	p.opt.Nodes = func(context.Context) ([]Node, error) { return []Node{{Name: "n1", IP: ap.Addr()}}, nil }
	release := p.Acquire()
	snap := waitSnapshot(t, p, func(m map[string]Usage) bool { return m != nil })
	if snap["app/data-db-0"].Used != 350 {
		t.Fatalf("snap %+v", snap)
	}
	if auth.Load() != "Bearer abc.def" {
		t.Errorf("authorization %v", auth.Load())
	}
	release()
	if m, _ := p.Snapshot(); m != nil || p.Running() {
		t.Fatal("figures or poll kept after the last release")
	}
}

func TestPollerCAFileVerifiesKubelet(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { _, _ = w.Write([]byte(summaryJSON)) }))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	ap := netip.MustParseAddrPort(u.Host)
	tokenFile := t.TempDir() + "/token"
	_ = writeFile(tokenFile, []byte("t"))

	// Without the CA the connection fails: n/a, not a silent downgrade.
	p, err := New(Setup{Port: int(ap.Port()), Interval: 30 * time.Millisecond, TokenFile: tokenFile, Base: restBase()})
	if err != nil {
		t.Fatal(err)
	}
	p.opt.Nodes = func(context.Context) ([]Node, error) { return []Node{{Name: "n1", IP: ap.Addr()}}, nil }
	rel := p.Acquire()
	time.Sleep(200 * time.Millisecond)
	if m, _ := p.Snapshot(); m != nil {
		t.Fatalf("figures from an unverified kubelet: %+v", m)
	}
	rel()

	// With it they arrive.
	p, err = New(Setup{Port: int(ap.Port()), Interval: 30 * time.Millisecond, TokenFile: tokenFile, CAFile: writeCA(t, srv), Base: restBase()})
	if err != nil {
		t.Fatal(err)
	}
	p.opt.Nodes = func(context.Context) ([]Node, error) { return []Node{{Name: "n1", IP: ap.Addr()}}, nil }
	rel = p.Acquire()
	defer rel()
	waitSnapshot(t, p, func(m map[string]Usage) bool { return m["app/data-db-0"].Capacity == 1000 })
}

func waitSnapshot(t *testing.T, p *Poller, ok func(map[string]Usage) bool) map[string]Usage {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for {
		m, ch := p.Snapshot()
		if ok(m) {
			return m
		}
		select {
		case <-ch:
		case <-time.After(time.Until(deadline)):
			t.Fatalf("no matching snapshot, last %+v", m)
		}
	}
}

func TestPollerPartialAndTotalFailure(t *testing.T) {
	// Every second request fails: with two nodes, one answers.
	var n atomic.Int32
	good := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if n.Add(1)%2 == 0 {
			http.Error(w, "x", 500)
			return
		}
		_, _ = w.Write([]byte(summaryJSON))
	}))
	defer good.Close()
	bad := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "x", 500) }))
	defer bad.Close()
	pool := x509.NewCertPool()
	pool.AddCert(good.Certificate())
	pool.AddCert(bad.Certificate())
	gu, _ := url.Parse(good.URL)
	bu, _ := url.Parse(bad.URL)
	gp, bp := netip.MustParseAddrPort(gu.Host), netip.MustParseAddrPort(bu.Host)
	nodes := []Node{{Name: "a", IP: gp.Addr()}, {Name: "b", IP: gp.Addr()}}
	p := NewPoller(Options{
		Interval: time.Hour, Parallel: 1,
		Kubelet: NewKubelet(&http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, int(gp.Port()), time.Second),
		Nodes:   func(context.Context) ([]Node, error) { return nodes, nil },
	})
	// Some nodes answer: their volumes are kept, the failure is reported.
	m, err := p.cycle(context.Background())
	if err == nil || m["app/data-db-0"].Used != 350 {
		t.Fatalf("partial: %v %+v", err, m)
	}
	// No node answers: no figures.
	p.opt.Kubelet = NewKubelet(&http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, int(bp.Port()), time.Second)
	if m, err = p.cycle(context.Background()); err == nil || m != nil {
		t.Fatalf("every node failed: %v %+v", err, m)
	}
	p.opt.Nodes = func(context.Context) ([]Node, error) { return nil, errors.New("boom") }
	if _, err = p.cycle(context.Background()); err == nil {
		t.Fatal("node list failure not reported")
	}
}

func TestPollerBoundsParallelism(t *testing.T) {
	var cur, peak atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		n := cur.Add(1)
		for {
			p := peak.Load()
			if n <= p || peak.CompareAndSwap(p, n) {
				break
			}
		}
		time.Sleep(30 * time.Millisecond)
		cur.Add(-1)
		_, _ = w.Write([]byte(`{"pods":[]}`))
	}))
	defer srv.Close()
	pool := x509.NewCertPool()
	pool.AddCert(srv.Certificate())
	u, _ := url.Parse(srv.URL)
	ap := netip.MustParseAddrPort(u.Host)
	var nodes []Node
	for i := 0; i < 30; i++ {
		nodes = append(nodes, Node{Name: fmt.Sprintf("n%d", i), IP: ap.Addr()})
	}
	p := NewPoller(Options{
		Interval: time.Hour, Parallel: 4,
		Kubelet: NewKubelet(&http.Transport{TLSClientConfig: &tls.Config{RootCAs: pool}}, int(ap.Port()), time.Second),
		Nodes:   func(context.Context) ([]Node, error) { return nodes, nil },
	})
	if _, err := p.cycle(context.Background()); err != nil {
		t.Fatal(err)
	}
	if peak.Load() > 4 || peak.Load() < 2 {
		t.Fatalf("peak %d concurrent requests, want at most 4", peak.Load())
	}
}

func TestNodeAddresses(t *testing.T) {
	mk := func(name string, addrs ...corev1.NodeAddress) corev1.Node {
		return corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: name}, Status: corev1.NodeStatus{Addresses: addrs}}
	}
	internal := func(a string) corev1.NodeAddress { return corev1.NodeAddress{Type: corev1.NodeInternalIP, Address: a} }
	cs := fake.NewClientset(
		&corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "ok"}, Status: mk("", internal("10.0.0.5")).Status},
		ptr(mk("hostname-only", corev1.NodeAddress{Type: corev1.NodeHostName, Address: "10.0.0.6"})),
		ptr(mk("not-an-ip", internal("node.example.com"))),
		ptr(mk("meta", internal("169.254.169.254"))),
		ptr(mk("loop", internal("127.0.0.1"))),
		ptr(mk("any", internal("0.0.0.0"))),
		ptr(mk("v6", internal("fd00::5"))),
		ptr(mk("path", internal("10.0.0.7/../x"))),
	)
	nodes, err := ListNodes(cs)(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, n := range nodes {
		names = append(names, n.Name+"="+n.IP.String())
	}
	got := strings.Join(sorted(names), ",")
	if got != "ok=10.0.0.5,v6=fd00::5" {
		t.Fatalf("nodes: %s", got)
	}
}

func TestRequestedTokenCachesAndRefreshes(t *testing.T) {
	cs := fake.NewClientset()
	var n atomic.Int32
	now := time.Now()
	cs.PrependReactor("create", "serviceaccounts", func(a k8stesting.Action) (bool, runtime.Object, error) {
		ca, ok := a.(k8stesting.CreateAction)
		if !ok || a.GetSubresource() != "token" {
			return false, nil, nil
		}
		tr := ca.GetObject().(*authv1.TokenRequest).DeepCopy()
		if tr.Spec.ExpirationSeconds == nil || *tr.Spec.ExpirationSeconds > 3600 {
			t.Errorf("token lifetime %v", tr.Spec.ExpirationSeconds)
		}
		tr.Status = authv1.TokenRequestStatus{Token: fmt.Sprintf("tok-%d", n.Add(1)), ExpirationTimestamp: metav1.NewTime(now.Add(15 * time.Minute))}
		return true, tr, nil
	})
	r := NewRequestedToken(cs, "k9w", "k9w-volstats")
	clock := now
	r.now = func() time.Time { return clock }
	for i := 0; i < 3; i++ {
		if tok, err := r.Token(context.Background()); err != nil || tok != "tok-1" {
			t.Fatalf("%q %v", tok, err)
		}
	}
	clock = now.Add(13 * time.Minute) // inside the refresh margin
	if tok, _ := r.Token(context.Background()); tok != "tok-2" {
		t.Fatalf("not refreshed: %q", tok)
	}
	if n.Load() != 2 {
		t.Fatalf("%d token requests", n.Load())
	}
}

func TestFileTokenReadsAgainAndHidesNothingElse(t *testing.T) {
	p := t.TempDir() + "/t"
	_ = writeFile(p, []byte(" one\n"))
	f := FileToken(p)
	if tok, err := f.Token(context.Background()); err != nil || tok != "one" {
		t.Fatalf("%q %v", tok, err)
	}
	_ = writeFile(p, []byte("two"))
	if tok, _ := f.Token(context.Background()); tok != "two" {
		t.Fatalf("not re-read: %q", tok)
	}
	_ = writeFile(p, []byte("\n"))
	if _, err := f.Token(context.Background()); err == nil {
		t.Fatal("empty token accepted")
	}
	if _, err := FileToken(p + "x").Token(context.Background()); err == nil || strings.Contains(err.Error(), "two") {
		t.Fatalf("err = %v", err)
	}
}

func TestPollerStartsAndStopsWithInterest(t *testing.T) {
	var cycles atomic.Int32
	p := NewPoller(Options{
		Interval: 20 * time.Millisecond,
		Kubelet:  NewKubelet(http.DefaultTransport, 1, time.Second),
		Nodes:    func(context.Context) ([]Node, error) { cycles.Add(1); return nil, nil },
	})
	time.Sleep(60 * time.Millisecond)
	if cycles.Load() != 0 {
		t.Fatal("polled with nobody interested")
	}
	r1, r2 := p.Acquire(), p.Acquire()
	waitSnapshot(t, p, func(m map[string]Usage) bool { return m != nil })
	r1()
	r1() // twice is harmless
	if !p.Running() {
		t.Fatal("stopped while one interest is left")
	}
	r2()
	time.Sleep(50 * time.Millisecond)
	n := cycles.Load()
	time.Sleep(100 * time.Millisecond)
	if cycles.Load() != n || p.Running() {
		t.Fatal("kept polling after the last release")
	}
}

func writeFile(p string, b []byte) error { return os.WriteFile(p, b, 0o600) }

func restBase() *rest.Config {
	return &rest.Config{Host: "https://127.0.0.1:1", BearerToken: "main-credential"}
}

func ptr[T any](v T) *T { return &v }

func sorted(s []string) []string { slices.Sort(s); return s }

// Without a dedicated token the kubeconfig credentials are used, over verified
// TLS only: what the kubeconfig says about skipping verification does not carry over.
func TestKubeconfigCredentialsNeedVerifiedTLS(t *testing.T) {
	var auth atomic.Value
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth.Store(r.Header.Get("Authorization"))
		_, _ = w.Write([]byte(summaryJSON))
	}))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	ap := netip.MustParseAddrPort(u.Host)
	base := restBase()
	base.TLSClientConfig.Insecure = true // a kubeconfig that skips verification for the API server
	nodes := func(context.Context) ([]Node, error) { return []Node{{Name: "n", IP: ap.Addr()}}, nil }

	p, err := New(Setup{Port: int(ap.Port()), Interval: time.Hour, Base: base})
	if err != nil {
		t.Fatal(err)
	}
	p.opt.Nodes = nodes
	if _, err := p.cycle(context.Background()); err == nil {
		t.Fatal("the kubelet was reached without verifying its certificate")
	}
	if auth.Load() != nil {
		t.Fatal("the kubeconfig credentials were sent over an unverified connection")
	}

	p, err = New(Setup{Port: int(ap.Port()), Interval: time.Hour, Base: base, CAFile: writeCA(t, srv)})
	if err != nil {
		t.Fatal(err)
	}
	p.opt.Nodes = nodes
	m, err := p.cycle(context.Background())
	if err != nil || m["app/data-db-0"].Used != 350 {
		t.Fatalf("%v %+v", err, m)
	}
	if auth.Load() != "Bearer main-credential" {
		t.Errorf("authorization %v", auth.Load())
	}
}

func TestBuildAndCAEdgeCases(t *testing.T) {
	if _, err := New(Setup{Port: 10250}); err == nil || !strings.Contains(err.Error(), "no cluster credentials") {
		t.Fatalf("nil Base: %v", err)
	}
	if _, err := New(Setup{Base: restBase(), Port: 0}); err == nil || !strings.Contains(err.Error(), "invalid kubelet port") {
		t.Fatalf("bad port: %v", err)
	}
	if _, err := New(Setup{Base: restBase(), Port: 10250, ServiceAccount: "sa"}); err == nil || !strings.Contains(err.Error(), "own client and namespace") {
		t.Fatalf("sa without own/ns: %v", err)
	}
	// Valid ServiceAccount setup succeeds.
	if p, err := New(Setup{Base: restBase(), Port: 10250, ServiceAccount: "sa", Namespace: "k9w", Own: fake.NewSimpleClientset()}); err != nil || p == nil {
		t.Fatalf("valid sa: %v", err)
	}
	// Missing CAFile fails in both dedicated-token and base-credential paths.
	if _, err := New(Setup{Base: restBase(), Port: 10250, TokenFile: "/tmp/t", CAFile: t.TempDir() + "/missing.pem"}); err == nil {
		t.Fatal("expected caPool error for missing CAFile")
	}
	if _, err := New(Setup{Base: restBase(), Port: 10250, CAFile: t.TempDir() + "/missing.pem"}); err == nil {
		t.Fatal("expected rest.TransportFor error for missing CAFile")
	}
	// Valid s.CAFile so caPool succeeds, but Base has missing CAFile so kube.NewClientset(nodeCfg) fails.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	caFile := writeCA(t, srv)
	badBase := restBase()
	badBase.TLSClientConfig.CAFile = t.TempDir() + "/missing-cluster-ca.pem"
	if _, err := New(Setup{Base: badBase, Port: 10250, TokenFile: "/tmp/t", CAFile: caFile}); err == nil {
		t.Fatal("expected NewClientset error for bad base CAFile")
	}

	// caPool branches: CAData, base CAFile (valid + missing), and non-cert PEM.
	pemBytes, err := os.ReadFile(caFile)
	if err != nil {
		t.Fatal(err)
	}
	if pool, err := caPool("", &rest.Config{TLSClientConfig: rest.TLSClientConfig{CAData: pemBytes}}); err != nil || pool == nil {
		t.Fatalf("caPool CAData: %v %v", pool, err)
	}
	if pool, err := caPool("", &rest.Config{TLSClientConfig: rest.TLSClientConfig{CAFile: caFile}}); err != nil || pool == nil {
		t.Fatalf("caPool base CAFile: %v %v", pool, err)
	}
	if _, err := caPool("", &rest.Config{TLSClientConfig: rest.TLSClientConfig{CAFile: t.TempDir() + "/nope.pem"}}); err == nil {
		t.Fatal("expected caPool error for missing base CAFile")
	}
	badPEM := t.TempDir() + "/empty.pem"
	_ = os.WriteFile(badPEM, []byte("not a cert"), 0o600)
	if _, err := caPool(badPEM, &rest.Config{}); err == nil || !strings.Contains(err.Error(), "no certificate") {
		t.Fatalf("caPool invalid PEM: %v", err)
	}
}

func TestDecodeAndKubeletEdgeCases(t *testing.T) {
	// Summary with nil context triggers NewRequestWithContext error.
	k := NewKubelet(http.DefaultTransport, 10250, time.Second)
	var nilCtx context.Context
	if _, err := k.Summary(nilCtx, netip.MustParseAddr("127.0.0.1")); err == nil {
		t.Fatal("expected error for nil context")
	}

	// decodeSummary / decodePods / expectDelim error and edge branches.
	if m, err := decodeSummary(strings.NewReader(`{"pods":null}`)); err != nil || len(m) != 0 {
		t.Fatalf("pods null: %v %+v", err, m)
	}
	// Volume with empty name / negative used / zero capacity / oversized key is skipped.
	longName := strings.Repeat("a", maxKeyLen)
	if m, err := decodeSummary(strings.NewReader(`{"pods":[{"volume":[{"pvcRef":{"name":"","namespace":"n"},"usedBytes":1,"capacityBytes":2},{"pvcRef":{"name":"` + longName + `","namespace":"n"},"usedBytes":1,"capacityBytes":2},{"pvcRef":{"name":"ok","namespace":"n"},"usedBytes":-1,"capacityBytes":2}]}]}`)); err != nil || len(m) != 0 {
		t.Fatalf("invalid volume entries should be skipped: %v %+v", err, m)
	}
	badInputs := []string{
		`[]`,                  // expectDelim('{') mismatch
		`{invalid`,            // dec.Token() error inside object
		`{"other":`,           // dec.Decode(&skip) error
		`{"other":1`,          // missing closing '}'
		`{`,                   // EOF before closing '}'
		`{]`,                  // mismatched closing delimiter
		`{"pods":`,            // decodePods dec.Token() EOF
		`{"pods":{}}`,         // decodePods not '['
		`{"pods":[{"volume":`, // decodePods item decode error
	}
	for _, in := range badInputs {
		if _, err := decodeSummary(strings.NewReader(in)); err == nil {
			t.Errorf("decodeSummary(%q): expected error", in)
		}
	}
}

func TestPollerAndTokenEdgeCases(t *testing.T) {
	// ListNodes error and pagination.
	cs := fake.NewSimpleClientset()
	cs.PrependReactor("list", "nodes", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("api down")
	})
	if _, err := ListNodes(cs)(context.Background()); err == nil || !strings.Contains(err.Error(), "api down") {
		t.Fatalf("ListNodes err: %v", err)
	}

	cs2 := fake.NewSimpleClientset()
	page := 0
	cs2.PrependReactor("list", "nodes", func(a k8stesting.Action) (bool, runtime.Object, error) {
		page++
		if page == 1 {
			return true, &corev1.NodeList{
				ListMeta: metav1.ListMeta{Continue: "tok2"},
				Items:    []corev1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "n1"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.0.1"}}}}},
			}, nil
		}
		return true, &corev1.NodeList{
			Items: []corev1.Node{{ObjectMeta: metav1.ObjectMeta{Name: "n2"}, Status: corev1.NodeStatus{Addresses: []corev1.NodeAddress{{Type: corev1.NodeInternalIP, Address: "10.0.0.2"}}}}},
		}, nil
	})
	nodes, err := ListNodes(cs2)(context.Background())
	if err != nil || len(nodes) != 2 {
		t.Fatalf("paginated ListNodes: %v %+v", err, nodes)
	}

	// NewPoller default interval, run returning immediately on cancelled ctx, publish gen mismatch & recovery.
	ctx, cancel := context.WithCancel(context.Background())
	p := NewPoller(Options{
		Nodes: func(context.Context) ([]Node, error) {
			cancel()
			return nil, nil
		},
	})
	if p.opt.Interval != time.Minute {
		t.Fatalf("default interval = %v", p.opt.Interval)
	}
	p.run(ctx, p.gen) // returns via ctx.Err() != nil after cycle

	p.publish(p.gen+1, map[string]Usage{"a/b": {Used: 1}}, nil) // mismatched gen ignored
	if snap, _ := p.Snapshot(); snap != nil {
		t.Fatalf("mismatched gen published: %+v", snap)
	}
	p.publish(p.gen, nil, errors.New("boom"))
	p.publish(p.gen, map[string]Usage{"a/b": {Used: 1}}, nil) // recovery path
	if snap, _ := p.Snapshot(); snap["a/b"].Used != 1 || p.failing != "" {
		t.Fatalf("recovery failed: snap=%+v failing=%q", snap, p.failing)
	}

	// RequestedToken error, empty token, and zero ExpirationTimestamp.
	csErr := fake.NewSimpleClientset()
	csErr.PrependReactor("create", "serviceaccounts", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, nil, errors.New("forbidden")
	})
	rt := NewRequestedToken(csErr, "ns", "sa")
	if _, err := rt.Token(context.Background()); err == nil || !strings.Contains(err.Error(), "forbidden") {
		t.Fatalf("CreateToken error: %v", err)
	}

	csEmpty := fake.NewSimpleClientset()
	csEmpty.PrependReactor("create", "serviceaccounts", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.TokenRequest{}, nil
	})
	if _, err := NewRequestedToken(csEmpty, "ns", "sa").Token(context.Background()); err == nil || !strings.Contains(err.Error(), "empty token") {
		t.Fatalf("empty token: %v", err)
	}

	csZeroExp := fake.NewSimpleClientset()
	csZeroExp.PrependReactor("create", "serviceaccounts", func(k8stesting.Action) (bool, runtime.Object, error) {
		return true, &authv1.TokenRequest{Status: authv1.TokenRequestStatus{Token: "tok-zero-exp"}}, nil
	})
	rtZero := NewRequestedToken(csZeroExp, "ns", "sa")
	if tok, err := rtZero.Token(context.Background()); err != nil || tok != "tok-zero-exp" || rtZero.until.IsZero() {
		t.Fatalf("zero exp: tok=%q err=%v until=%v", tok, err, rtZero.until)
	}

	// bearer.RoundTrip closes req.Body when TokenSource fails.
	var closed atomic.Bool
	req, _ := http.NewRequest(http.MethodPost, "https://example.invalid", closingReader{onClose: func() { closed.Store(true) }})
	b := bearer{src: errTokenSource{err: errors.New("no token")}, next: http.DefaultTransport}
	if _, err := b.RoundTrip(req); err == nil || !closed.Load() {
		t.Fatalf("bearer error: err=%v closed=%v", err, closed.Load())
	}
}

type errTokenSource struct{ err error }

func (e errTokenSource) Token(context.Context) (string, error) { return "", e.err }

type closingReader struct {
	io.Reader
	onClose func()
}

func (c closingReader) Read([]byte) (int, error) { return 0, io.EOF }
func (c closingReader) Close() error             { c.onClose(); return nil }
