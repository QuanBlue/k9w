package kube

import (
	"context"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/netguard"
)

type metaResolver struct{}

func (metaResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("169.254.169.254")}, nil
}

// A shell session on a cluster with a dial-time policy connects through the
// forwarder, and TLS runs end to end through it, checked against the real name.
func TestExecTransportRelaysTLSThroughThePolicyDialer(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { _, _ = io.WriteString(w, "hello") }))
	defer srv.Close()
	ca := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
	pol := &netguard.Policy{AllowLoopback: true}
	cfg := &rest.Config{Host: srv.URL, TLSClientConfig: rest.TLSClientConfig{CAData: ca}}
	pol.Apply(cfg)
	u, _ := url.Parse(srv.URL + "/ping")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nc, nu, fwd, err := execTransport(ctx, cfg, u)
	if err != nil || fwd == nil {
		t.Fatalf("%v %v", fwd, err)
	}
	defer fwd.close()
	if !strings.HasPrefix(nu.Host, "127.0.0.1:") || nu.Host == u.Host {
		t.Fatalf("the session does not go through the forwarder: %s", nu.Host)
	}
	hc, err := rest.HTTPClientFor(nc)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := hc.Get(nu.String())
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if string(b) != "hello" {
		t.Fatalf("%q", b)
	}
	// The certificate is still verified: a client that trusts no CA is refused.
	bad := rest.CopyConfig(nc)
	bad.TLSClientConfig.CAData = nil
	bad.TLSClientConfig.CAFile = ""
	if hc, err := rest.HTTPClientFor(bad); err == nil {
		if resp, err := hc.Get(nu.String()); err == nil {
			resp.Body.Close()
			t.Fatal("an unverified certificate was accepted through the forwarder")
		}
	}
}

func TestExecForwardRefusesWhatThePolicyRefuses(t *testing.T) {
	pol := &netguard.Policy{AllowLoopback: true, Resolver: metaResolver{}}
	cfg := &rest.Config{Host: "https://api.example.test:6443"}
	pol.Apply(cfg)
	u, _ := url.Parse("https://api.example.test:6443/api/v1/namespaces/a/pods/p/exec")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nc, nu, fwd, err := execTransport(ctx, cfg, u)
	if err != nil {
		t.Fatal(err)
	}
	defer fwd.close()
	if nc.TLSClientConfig.ServerName != "api.example.test" {
		t.Fatalf("server name %q", nc.TLSClientConfig.ServerName)
	}
	c, err := net.Dial("tcp", nu.Host)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_ = c.SetReadDeadline(time.Now().Add(5 * time.Second))
	if n, err := c.Read(make([]byte, 1)); n != 0 || err == nil {
		t.Fatalf("the forwarder relayed to a refused address: %d %v", n, err)
	}
	if derr := fwd.dialErr(); derr == nil || !netguard.IsBlocked(derr) {
		t.Fatalf("dial error %v", derr)
	}
}

// Exec on a cluster whose policy refuses the address fails with the policy's
// reason, and without a Dial (the primary cluster) nothing is forwarded.
func TestExecOnARefusedClusterReportsThePolicy(t *testing.T) {
	pol := &netguard.Policy{AllowLoopback: true, Resolver: metaResolver{}}
	cfg := &rest.Config{Host: "https://api.example.test:6443"}
	pol.Apply(cfg)
	c, err := newClient(cfg)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_, err = c.Exec(ctx, "default", "p", ExecOptions{Command: []string{"sh"}, Stdin: strings.NewReader(""), Stdout: io.Discard})
	if err == nil || !errors.Is(err, netguard.ErrBlocked) {
		t.Fatalf("exec reached a refused address: %v", err)
	}

	plain := &rest.Config{Host: "https://127.0.0.1:1"}
	u, _ := url.Parse(plain.Host)
	if _, _, fwd, err := execTransport(ctx, plain, u); err != nil || fwd != nil {
		t.Fatalf("a cluster without a Dial is forwarded: %v %v", fwd, err)
	}
}
