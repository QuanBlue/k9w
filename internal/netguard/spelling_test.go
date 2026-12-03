package netguard

import (
	"context"
	"net/netip"
	"testing"
)

// r2web-5 and authz-8 of assessment 1: loopback and metadata spelled as an
// IPv4-compatible IPv6 address or as a legacy number passed the check and only
// failed because nothing answered.
func TestIPv4CompatibleAndThisNetworkAreChecked(t *testing.T) {
	cluster := &Policy{} // in a cluster: no loopback
	for addr, ok := range map[string]bool{
		"::127.0.0.1":      false, // loopback, IPv4-compatible
		"::7f00:1":         false,
		"::a9fe:a9fe":      false, // metadata
		"::808:808":        true,  // public
		"::1":              false, // loopback (its own rule)
		"::":               false,
		"0.0.0.1":          false,
		"0.1.2.3":          false,
		"::0.0.0.2":        false,
		"::ffff:127.0.0.1": false,
	} {
		err := cluster.Check(netip.MustParseAddr(addr))
		if (err == nil) != ok {
			t.Errorf("Check(%s) = %v, want ok=%v", addr, err, ok)
		}
	}
	// Local mode allows loopback, and ::1 stays loopback (not 0.0.0.1).
	if err := (&Policy{AllowLoopback: true}).Check(netip.MustParseAddr("::1")); err != nil {
		t.Errorf("::1 in local mode: %v", err)
	}
}

func TestLegacyIPv4(t *testing.T) {
	for in, want := range map[string]string{
		"2130706433":          "127.0.0.1",
		"0x7f000001":          "127.0.0.1",
		"0177.0.0.1":          "127.0.0.1",
		"127.1":               "127.0.0.1",
		"10.1.65535":          "10.1.255.255",
		"0xa9.0xfe.0xa9.0xfe": "169.254.169.254",
	} {
		got, ok := LegacyIPv4(in)
		if !ok || got.String() != want {
			t.Errorf("LegacyIPv4(%q) = %v %v, want %s", in, got, ok, want)
		}
	}
	for _, in := range []string{"example.com", "1e100", "08", "256.1.1.1", "1.2.3.4.5", "1.2.65536", "4294967296", "", "a.b", "0x", "1..2"} {
		if got, ok := LegacyIPv4(in); ok {
			t.Errorf("LegacyIPv4(%q) = %v, want no address", in, got)
		}
	}
}

func TestLegacySpellingsAreRefusedBeforeTheResolver(t *testing.T) {
	p := &Policy{Resolver: fixedResolver{}} // the resolver knows nothing
	for _, host := range []string{"2130706433", "0177.0.0.1", "127.1", "0x7f000001", "[::127.0.0.1]"} {
		if err := p.CheckServer(context.Background(), "https://"+host+":6443"); !IsBlocked(err) {
			t.Errorf("CheckServer(%s) = %v, want refused", host, err)
		}
		h := host
		if h[0] == '[' {
			h = h[1 : len(h)-1]
		}
		if _, err := p.DialContext(context.Background(), "tcp", "["+h+"]:6443"); !IsBlocked(err) {
			t.Errorf("DialContext(%s) = %v, want refused", host, err)
		}
	}
}

func TestPrivateRangesCanBeDenied(t *testing.T) {
	p := &Policy{Deny: Private}
	for addr, ok := range map[string]bool{
		"10.96.0.1": false, "172.20.0.5": false, "192.168.1.1": false, "100.64.0.1": false,
		"fd12::1": false, "64:ff9b::a00:1": false, "8.8.8.8": true,
	} {
		if err := p.Check(netip.MustParseAddr(addr)); (err == nil) != ok {
			t.Errorf("Check(%s) = %v, want ok=%v", addr, err, ok)
		}
	}
}
