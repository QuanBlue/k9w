package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"testing"

	"k8s.io/client-go/rest"
)

func TestCheckMetadataAndEmbeddedIPv4(t *testing.T) {
	local := &Policy{AllowLoopback: true}
	cases := []struct {
		name string
		addr string
		ok   bool
	}{
		{"aws/gcp/azure imds", "169.254.169.254", false},
		{"azure wireserver", "168.63.129.16", false},
		{"oracle", "192.0.0.192", false},
		{"alibaba", "100.100.100.200", false},
		{"aws imds v6", "fd00:ec2::254", false},
		{"next to the wireserver", "168.63.129.17", true},
		{"nat64 metadata", "64:ff9b::a9fe:a9fe", false},
		{"nat64 metadata, dotted", "64:ff9b::169.254.169.254", false},
		{"nat64 wireserver", "64:ff9b::a83f:8110", false},
		{"nat64 loopback", "64:ff9b::7f00:1", true}, // loopback is allowed in this policy
		{"nat64 public", "64:ff9b::808:808", true},
		{"nat64 local-use metadata", "64:ff9b:1:a9fe:a9:fe00:0:0", false},
		{"nat64 local-use public", "64:ff9b:1:808:8:800:0:0", true},
		{"6to4 metadata", "2002:a9fe:a9fe::1", false},
		{"6to4 oracle", "2002:c000:00c0::1", false},
		{"6to4 public", "2002:808:808::1", true},
		{"mapped metadata", "::ffff:169.254.169.254", false},
		{"link-local v6", "fe80::1", false},
		{"public v6", "2606:4700:4700::1111", true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			err := local.Check(netip.MustParseAddr(c.addr))
			if (err == nil) != c.ok {
				t.Fatalf("Check(%s) = %v, want ok=%v", c.addr, err, c.ok)
			}
			if err != nil && (!errors.Is(err, ErrBlocked) || !IsBlocked(err)) {
				t.Fatalf("error %v is not recognised as a policy refusal", err)
			}
		})
	}
}

func TestEmbeddedUnwrap(t *testing.T) {
	for in, want := range map[string]string{
		"64:ff9b::1.2.3.4":        "1.2.3.4",
		"64:ff9b:1:102:3:400:0:0": "1.2.3.4",
		"2002:102:304::":          "1.2.3.4",
	} {
		got, ok := Embedded(netip.MustParseAddr(in))
		if !ok || got.String() != want {
			t.Errorf("Embedded(%s) = %v %v, want %s", in, got, ok, want)
		}
	}
	if _, ok := Embedded(netip.MustParseAddr("2606:4700::1")); ok {
		t.Error("an ordinary IPv6 address carries no IPv4 address")
	}
}

func TestDenyRangeAppliesToTheEmbeddedAddressAndMessagesNameTheFlags(t *testing.T) {
	p := &Policy{Deny: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}, DenyFlag: "--ai-deny-cidrs", AllowFlag: "--ai-allow-cidrs"}
	err := p.Check(netip.MustParseAddr("64:ff9b::a01:203"))
	if err == nil || !strings.Contains(err.Error(), "--ai-deny-cidrs") || !strings.Contains(err.Error(), "10.1.2.3") {
		t.Fatalf("got %v", err)
	}
	err = (&Policy{}).Check(netip.MustParseAddr("127.0.0.1"))
	if err == nil || !strings.Contains(err.Error(), "--cluster-allow-cidrs") {
		t.Fatalf("default flag name: %v", err)
	}
}

type fixedResolver map[string][]netip.Addr

func (f fixedResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	return f[host], nil
}

func TestGuardProxyChecksTheDestinationTheProxyWouldReach(t *testing.T) {
	proxyURL, _ := url.Parse("http://proxy.internal:3128")
	always := func(*http.Request) (*url.URL, error) { return proxyURL, nil }
	none := func(*http.Request) (*url.URL, error) { return nil, nil }
	p := &Policy{AllowLoopback: true, Resolver: fixedResolver{"evil.test": {netip.MustParseAddr("169.254.169.254")}, "ok.test": {netip.MustParseAddr("93.184.216.34")}}}
	req := func(u string) *http.Request {
		r, _ := http.NewRequest("GET", u, nil)
		return r
	}
	if _, err := p.GuardProxy(always)(req("https://169.254.169.254/latest")); !IsBlocked(err) {
		t.Fatalf("metadata literal through the proxy: %v", err)
	}
	if _, err := p.GuardProxy(always)(req("https://evil.test/")); !IsBlocked(err) {
		t.Fatalf("a name that resolves to metadata through the proxy: %v", err)
	}
	if got, err := p.GuardProxy(always)(req("https://ok.test/")); err != nil || got != proxyURL {
		t.Fatalf("an allowed destination: %v %v", got, err)
	}
	if got, err := p.GuardProxy(none)(req("https://169.254.169.254/")); err != nil || got != nil {
		t.Fatalf("without a proxy the dialer decides: %v %v", got, err)
	}
}

// IsBlocked goes by type, never by words: text from a remote server that
// happens to hold the policy's phrase is not the policy.
func TestIsBlockedMatchesTheTypeNotTheText(t *testing.T) {
	be := &BlockedError{Addr: netip.MustParseAddr("169.254.169.254"), Reason: "metadata"}
	if !IsBlocked(be) || !IsBlocked(fmt.Errorf("dial: %w", be)) || !IsBlocked(&net.OpError{Op: "dial", Err: be}) || !IsBlocked(ErrBlocked) {
		t.Error("a typed policy error is not recognised")
	}
	for _, err := range []error{
		nil,
		errors.New("the address 10.0.0.1 is refused (SSRF protection): a remote server said so"),
		fmt.Errorf("server answered: %s", be.Error()),
	} {
		if IsBlocked(err) {
			t.Errorf("%v counted as the policy", err)
		}
	}
}

type errResolver struct {
	ips []netip.Addr
	err error
}

func (r errResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return r.ips, r.err
}

func TestCheckAllRulesAndEdgeCases(t *testing.T) {
	// Invalid address.
	if err := (&Policy{}).Check(netip.Addr{}); !IsBlocked(err) || !strings.Contains(err.Error(), "not an IP address") {
		t.Fatalf("invalid addr: %v", err)
	}
	// Non-link-local multicast.
	if err := (&Policy{}).Check(netip.MustParseAddr("239.0.0.1")); !IsBlocked(err) || !strings.Contains(err.Error(), "multicast") {
		t.Fatalf("multicast: %v", err)
	}
	// Nil policy uses strictest defaults (refuses loopback, allows public).
	if err := (*Policy)(nil).Check(netip.MustParseAddr("127.0.0.1")); !IsBlocked(err) {
		t.Fatalf("nil policy loopback: %v", err)
	}
	if err := (*Policy)(nil).Check(netip.MustParseAddr("8.8.8.8")); err != nil {
		t.Fatalf("nil policy public: %v", err)
	}
	// Default deny flag when DenyFlag is empty.
	pDeny := &Policy{Deny: []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}}
	if err := pDeny.Check(netip.MustParseAddr("10.0.0.1")); !IsBlocked(err) || !strings.Contains(err.Error(), "--cluster-deny-cidrs") {
		t.Fatalf("default deny flag: %v", err)
	}
	// Allow overrides loopback and Own, and custom AllowFlag / NoOption messages.
	pAllow := &Policy{
		Allow:     []netip.Prefix{netip.MustParsePrefix("127.0.0.1/32"), netip.MustParsePrefix("10.96.0.1/32")},
		Own:       []netip.Addr{netip.MustParseAddr("10.96.0.1"), netip.MustParseAddr("10.96.0.2")},
		AllowFlag: "--custom-allow",
	}
	if err := pAllow.Check(netip.MustParseAddr("127.0.0.1")); err != nil {
		t.Fatalf("allowed loopback: %v", err)
	}
	if err := pAllow.Check(netip.MustParseAddr("10.96.0.1")); err != nil {
		t.Fatalf("allowed own: %v", err)
	}
	if err := pAllow.Check(netip.MustParseAddr("10.96.0.2")); !IsBlocked(err) || !strings.Contains(err.Error(), "--custom-allow") {
		t.Fatalf("own refused: %v", err)
	}
	pNoOpt := &Policy{AllowFlag: NoOption}
	if err := pNoOpt.Check(netip.MustParseAddr("127.0.0.1")); !IsBlocked(err) || strings.Contains(err.Error(), "--") {
		t.Fatalf("NoOption hint: %v", err)
	}
}

func TestLookupCheckServerDialControlApplyAndProxy(t *testing.T) {
	ctx := context.Background()

	// Default resolver fallback when Resolver is nil.
	if got := (*Policy)(nil).resolver(); got != net.DefaultResolver {
		t.Fatalf("nil policy resolver = %v", got)
	}

	// lookup error and empty result.
	pErr := &Policy{Resolver: errResolver{err: errors.New("dns down")}}
	if _, err := pErr.lookup(ctx, "example.test"); err == nil || !strings.Contains(err.Error(), "dns down") {
		t.Fatalf("lookup err = %v", err)
	}
	pEmpty := &Policy{Resolver: errResolver{}}
	if _, err := pEmpty.lookup(ctx, "empty.test"); err == nil || !strings.Contains(err.Error(), "did not resolve") {
		t.Fatalf("lookup empty = %v", err)
	}

	// CheckServer: invalid URL, empty host, lookup error (passes), allowed literal.
	if err := pErr.CheckServer(ctx, "://bad"); err != nil {
		t.Fatalf("bad url: %v", err)
	}
	if err := pErr.CheckServer(ctx, "/relative"); err != nil {
		t.Fatalf("empty host: %v", err)
	}
	if err := pErr.CheckServer(ctx, "https://unresolved.test"); err != nil {
		t.Fatalf("unresolved passes CheckServer: %v", err)
	}
	if err := pErr.CheckServer(ctx, "https://8.8.8.8:443"); err != nil {
		t.Fatalf("allowed literal: %v", err)
	}

	// DialContext: bad addr, lookup failure, successful loopback dial, failed dial, cancelled ctx.
	if _, err := pErr.DialContext(ctx, "tcp", "no-port"); err == nil {
		t.Fatal("expected SplitHostPort error")
	}
	if _, err := pErr.DialContext(ctx, "tcp", "unresolved.test:443"); err == nil {
		t.Fatal("expected lookup error")
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		if c, err := ln.Accept(); err == nil {
			_ = c.Close()
		}
	}()
	pLocal := &Policy{AllowLoopback: true}
	c, err := pLocal.DialContext(ctx, "tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("DialContext loopback: %v", err)
	}
	_ = c.Close()

	// Closed listener port -> dial fails and returns last error.
	closedLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closedAddr := closedLn.Addr().String()
	_ = closedLn.Close()
	if _, err := pLocal.DialContext(ctx, "tcp", closedAddr); err == nil {
		t.Fatal("expected dial error on closed port")
	}

	// Cancelled context breaks out of the IP loop.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	pMulti := &Policy{
		AllowLoopback: true,
		Resolver:      fixedResolver{"multi.test": {netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::1")}},
	}
	if _, err := pMulti.DialContext(cctx, "tcp", "multi.test:1"); err == nil {
		t.Fatal("expected cancelled dial error")
	}

	// Control: bad host:port, bad IP, allowed IP, refused IP.
	if err := pLocal.Control("tcp4", "no-port", nil); err == nil {
		t.Fatal("Control bad addr")
	}
	if err := pLocal.Control("tcp4", "not-an-ip:80", nil); err == nil {
		t.Fatal("Control bad IP")
	}
	if err := pLocal.Control("tcp4", "127.0.0.1:80", nil); err != nil {
		t.Fatalf("Control allowed: %v", err)
	}
	if err := (&Policy{}).Control("tcp4", "127.0.0.1:80", nil); !IsBlocked(err) {
		t.Fatalf("Control blocked: %v", err)
	}

	// Apply sets Dial and a no-proxy Proxy func.
	cfg := &rest.Config{}
	pLocal.Apply(cfg)
	if cfg.Dial == nil || cfg.Proxy == nil {
		t.Fatal("Apply did not set Dial and Proxy")
	}
	if pu, err := cfg.Proxy(nil); pu != nil || err != nil {
		t.Fatalf("Apply Proxy = %v, %v", pu, err)
	}

	// GuardProxy propagates proxy function errors.
	wantErr := errors.New("proxy err")
	req, _ := http.NewRequest("GET", "https://8.8.8.8/", nil)
	if _, err := pLocal.GuardProxy(func(*http.Request) (*url.URL, error) { return nil, wantErr })(req); !errors.Is(err, wantErr) {
		t.Fatalf("GuardProxy err = %v", err)
	}
}
