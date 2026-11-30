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
