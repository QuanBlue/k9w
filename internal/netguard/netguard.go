// Package netguard is the address policy of every outbound connection k9w makes
// on behalf of an administrator: to the API server of a remote cluster
// (internal/clusters) and to a model provider (internal/ai). The URL of both is
// typed in the admin console, so without a policy a stolen admin session, or an
// admin's mistake, could point k9w at the cloud metadata service
// (169.254.169.254), at the pod's own loopback or at k9w's own API server, and
// use the error messages as a port scanner.
//
// The decision is made on the address that is dialed, after name resolution
// and in the dialer, not on the URL: a name that resolved to a public address
// when it was saved and to 169.254.169.254 a minute later (DNS rebinding) is
// refused when it is dialed. Order of the rules, first match wins:
//
//  1. Link-local (169.254.0.0/16, fe80::/10), the cloud metadata addresses,
//     unspecified addresses and "this network" (0.0.0.0/8), and multicast
//     addresses are always refused. An IPv6 address that embeds an IPv4 one
//     (NAT64 64:ff9b::/96 and 64:ff9b:1::/48, 6to4 2002::/16, IPv4-mapped and
//     the old IPv4-compatible ::/96) is checked as the IPv4 address it carries.
//     A host written as a legacy number (2130706433, 0x7f000001, 0177.0.0.1,
//     127.1) is read as the IPv4 address the C library would make of it.
//  2. A range in Deny is refused.
//  3. A range in Allow is accepted.
//  4. Loopback is refused unless AllowLoopback; so are the addresses in Own
//     (k9w's own cluster).
//  5. Anything else is accepted.
//
// The zero value is the strictest policy: no loopback, nothing allowed.
package netguard

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"syscall"
	"time"

	"k8s.io/client-go/rest"
)

// Policy decides which addresses k9w may connect to.
type Policy struct {
	// Allow ranges are accepted even where rule 4 would refuse them.
	Allow []netip.Prefix
	// Deny ranges are refused even when Allow lists them.
	Deny []netip.Prefix
	// AllowLoopback accepts 127.0.0.0/8 and ::1 (local mode).
	AllowLoopback bool
	// Own are k9w's own cluster addresses (the API server service and its
	// endpoints when k9w runs in a cluster). They are refused unless Allow
	// lists them.
	Own []netip.Addr
	// Resolver looks names up; nil is the system resolver. Tests inject one.
	Resolver Resolver
	// AllowFlag and DenyFlag name the options that edit Allow and Deny, for the
	// messages ("--cluster-allow-cidrs" when empty). AllowFlag NoOption: no
	// option edits Allow, so the messages offer none.
	AllowFlag, DenyFlag string
}

// NoOption as Policy.AllowFlag says that Allow cannot be edited.
const NoOption = "-"

// allowHint ends a refusal that Allow would lift.
func (p *Policy) allowHint(prefix, suffix string) string {
	if p != nil && p.AllowFlag == NoOption {
		return ""
	}
	return prefix + p.allowFlag() + suffix
}

// Resolver is the part of *net.Resolver the policy uses.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// ErrBlocked is the error of a refused address. Compare with errors.Is.
var ErrBlocked = errors.New("address refused by the network policy")

// BlockedError says which address was refused and why. The text is shown to
// admins, so it explains the rule without echoing anything secret.
type BlockedError struct {
	Addr   netip.Addr
	Reason string
}

func (e *BlockedError) Error() string {
	return fmt.Sprintf("the address %s is refused (SSRF protection): %s", e.Addr, e.Reason)
}

// Unwrap lets errors.Is(err, ErrBlocked) match.
func (e *BlockedError) Unwrap() error { return ErrBlocked }

// metadataExtra are addresses that are never a cluster or a model provider:
// the cloud metadata services that are not in 169.254.0.0/16 (AWS IMDS over
// IPv6, Alibaba Cloud, the Azure WireServer, Oracle Cloud).
var metadataExtra = []netip.Prefix{
	netip.MustParsePrefix("fd00:ec2::254/128"),
	netip.MustParsePrefix("100.100.100.200/32"),
	netip.MustParsePrefix("168.63.129.16/32"),
	netip.MustParsePrefix("192.0.0.192/32"),
}

var (
	thisNet    = netip.MustParsePrefix("0.0.0.0/8")
	v4Compat   = netip.MustParsePrefix("::/96")
	nat64Well  = netip.MustParsePrefix("64:ff9b::/96")
	nat64Local = netip.MustParsePrefix("64:ff9b:1::/48")
	sixToFour  = netip.MustParsePrefix("2002::/16")
)

// Embedded returns the IPv4 address an IPv6 address carries: NAT64
// (64:ff9b::/96 and, per RFC 6052, 64:ff9b:1::/48), 6to4 (2002::/16) and the
// deprecated IPv4-compatible form (::/96, RFC 4291 2.5.5.1; :: and ::1 are the
// unspecified and loopback addresses, not IPv4 ones).
func Embedded(a netip.Addr) (netip.Addr, bool) {
	if !a.Is6() || a.Is4In6() {
		return netip.Addr{}, false
	}
	b := a.As16()
	switch {
	case v4Compat.Contains(a):
		if a.IsUnspecified() || a.IsLoopback() {
			return netip.Addr{}, false
		}
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	case nat64Well.Contains(a):
		return netip.AddrFrom4([4]byte{b[12], b[13], b[14], b[15]}), true
	case nat64Local.Contains(a):
		// RFC 6052 section 2.2, a /48 prefix: the IPv4 address sits in bytes 6, 7,
		// skips the reserved byte 8, and continues in bytes 9, 10.
		return netip.AddrFrom4([4]byte{b[6], b[7], b[9], b[10]}), true
	case sixToFour.Contains(a):
		return netip.AddrFrom4([4]byte{b[2], b[3], b[4], b[5]}), true
	}
	return netip.Addr{}, false
}

func in(list []netip.Prefix, a netip.Addr) bool {
	for _, p := range list {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

func (p *Policy) allowFlag() string {
	if p != nil && p.AllowFlag != "" {
		return p.AllowFlag
	}
	return "--cluster-allow-cidrs"
}

func (p *Policy) denyFlag() string {
	if p != nil && p.DenyFlag != "" {
		return p.DenyFlag
	}
	return "--cluster-deny-cidrs"
}

// Check reports whether k9w may connect to a.
func (p *Policy) Check(a netip.Addr) error {
	if err := p.check(a); err != nil {
		return err
	}
	return nil
}

func (p *Policy) check(a netip.Addr) *BlockedError {
	a = a.WithZone("").Unmap()
	if !a.IsValid() {
		return &BlockedError{a, "not an IP address"}
	}
	if v4, ok := Embedded(a); ok {
		if be := p.check(v4); be != nil {
			return &BlockedError{a, "it carries the IPv4 address " + v4.String() + ": " + be.Reason}
		}
	}
	switch {
	case a.IsUnspecified():
		return &BlockedError{a, "the unspecified address"}
	case thisNet.Contains(a):
		return &BlockedError{a, "0.0.0.0/8 (\"this network\") reaches the host itself on some systems"}
	case a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast():
		return &BlockedError{a, "link-local addresses (169.254.0.0/16, fe80::/10) include the cloud metadata service and are always refused"}
	case a.IsMulticast():
		return &BlockedError{a, "a multicast address"}
	case in(metadataExtra, a):
		return &BlockedError{a, "a cloud metadata address, always refused"}
	}
	if p == nil {
		p = &Policy{}
	}
	switch {
	case in(p.Deny, a):
		return &BlockedError{a, "in a range of " + p.denyFlag()}
	case in(p.Allow, a):
		return nil
	case a.IsLoopback() && !p.AllowLoopback:
		return &BlockedError{a, "loopback is refused when k9w runs in a cluster" + p.allowHint("; allow it with ", "")}
	}
	for _, o := range p.Own {
		if o.Unmap() == a {
			return &BlockedError{a, "this is k9w's own cluster" + p.allowHint("; allow it with ", " if it is meant")}
		}
	}
	return nil
}

// LegacyIPv4 reads host the way inet_aton(3) does: one to four parts separated
// by dots, each decimal, octal (leading 0) or hexadecimal (0x), the last part
// filling the remaining bytes (127.1 is 127.0.0.1, 2130706433 and 0x7f000001
// are too). Go's resolver treats such a host as a name, but the C library, a
// proxy or another client may not, so the policy checks the address it spells.
func LegacyIPv4(host string) (netip.Addr, bool) {
	if host == "" || len(host) > 64 {
		return netip.Addr{}, false
	}
	parts := strings.Split(host, ".")
	if len(parts) > 4 {
		return netip.Addr{}, false
	}
	vals := make([]uint64, len(parts))
	for i, s := range parts {
		base := 10
		switch {
		case len(s) > 2 && (s[:2] == "0x" || s[:2] == "0X"):
			s, base = s[2:], 16
		case len(s) > 1 && s[0] == '0':
			s, base = s[1:], 8
		}
		v, err := strconv.ParseUint(s, base, 32)
		if err != nil || s == "" {
			return netip.Addr{}, false
		}
		vals[i] = v
	}
	var n uint64
	last := len(vals) - 1
	for i := 0; i < last; i++ {
		if vals[i] > 0xff {
			return netip.Addr{}, false
		}
		n |= vals[i] << (8 * (3 - i))
	}
	if vals[last] >= 1<<(8*(4-last)) {
		return netip.Addr{}, false
	}
	n |= vals[last]
	return netip.AddrFrom4([4]byte{byte(n >> 24), byte(n >> 16), byte(n >> 8), byte(n)}), true
}

// Private are the ranges the keyword "private" stands for in an address list
// (--cluster-deny-cidrs private, --ai-deny-cidrs private): RFC 1918, shared
// address space (100.64.0.0/10, carrier-grade NAT and some pod networks), IPv6
// unique local addresses. Loopback, link-local and k9w's own cluster have rules
// of their own.
var Private = []netip.Prefix{
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("fc00::/7"),
}

func (p *Policy) resolver() Resolver {
	if p != nil && p.Resolver != nil {
		return p.Resolver
	}
	return net.DefaultResolver
}

// lookup returns the addresses of host, which is an IP literal or a name.
func (p *Policy) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip.WithZone("").Unmap()}, nil
	}
	if ip, ok := LegacyIPv4(host); ok {
		return []netip.Addr{ip}, nil
	}
	ips, err := p.resolver().LookupNetIP(ctx, "ip", host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, fmt.Errorf("%s did not resolve to an address", host)
	}
	for i := range ips {
		ips[i] = ips[i].WithZone("").Unmap()
	}
	return ips, nil
}

// CheckServer checks the host of a URL when it is saved or tested: an IP
// literal at once, a name by resolving it. A name that does not resolve passes
// (the dial reports it); the dial is the check that cannot be raced.
func (p *Policy) CheckServer(ctx context.Context, server string) error {
	u, err := url.Parse(server)
	if err != nil || u.Hostname() == "" {
		return nil // the validation says what is wrong with the URL
	}
	host := u.Hostname()
	if _, err := netip.ParseAddr(host); err != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, 3*time.Second)
		defer cancel()
	}
	ips, err := p.lookup(ctx, host)
	if err != nil {
		return nil
	}
	for _, ip := range ips {
		if err := p.Check(ip); err != nil {
			return err
		}
	}
	return nil
}

// DialContext resolves addr, checks every address, and connects to one of
// them. It connects to the checked address itself, not to the name, and the
// socket's Control hook checks it once more at connect time. A name with any
// refused address is refused as a whole.
func (p *Policy) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := p.lookup(ctx, host)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if err := p.Check(ip); err != nil {
			return nil, err
		}
	}
	d := net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: p.Control}
	var last error
	for _, ip := range ips {
		c, err := d.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
		if err == nil {
			return c, nil
		}
		last = err
		if ctx.Err() != nil {
			break
		}
	}
	return nil, last
}

// Control runs after the kernel socket exists and before it connects, with the
// address that will be connected. It is the Control of a net.Dialer.
func (p *Policy) Control(_, address string, _ syscall.RawConn) error {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return err
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return err
	}
	return p.Check(ip)
}

// Apply makes cfg connect through the policy: its dialer, and no proxy (a
// proxy would make the connection from somewhere the policy cannot see; the
// environment's HTTPS_PROXY must not apply to a cluster an admin typed in).
func (p *Policy) Apply(cfg *rest.Config) {
	cfg.Dial = p.DialContext
	cfg.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
}

// GuardProxy wraps a proxy function (http.ProxyFromEnvironment) for a transport
// whose dialer is p.DialContext. The dialer then checks the address of the
// proxy, and this wrapper checks the destination the proxy is asked to reach,
// which the dialer never sees: without it HTTPS_PROXY would be a way around the
// policy.
func (p *Policy) GuardProxy(proxy func(*http.Request) (*url.URL, error)) func(*http.Request) (*url.URL, error) {
	return func(r *http.Request) (*url.URL, error) {
		pu, err := proxy(r)
		if err != nil || pu == nil {
			return pu, err
		}
		if err := p.CheckServer(r.Context(), r.URL.String()); err != nil {
			return nil, err
		}
		return pu, nil
	}
}

// IsBlocked reports whether err comes from the network policy: a *BlockedError
// (or ErrBlocked) anywhere in the chain. The text of an error is never looked
// at, so words in a remote server's answer cannot pass for the policy.
func IsBlocked(err error) bool {
	var be *BlockedError
	return errors.Is(err, ErrBlocked) || errors.As(err, &be)
}
