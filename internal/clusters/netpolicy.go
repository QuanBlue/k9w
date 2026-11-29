package clusters

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"syscall"
	"time"

	"k8s.io/client-go/rest"
)

// NetPolicy decides which addresses k9w may connect to on behalf of a remote
// cluster. The server URL of a cluster is typed by an admin, so without it a
// stolen admin session, or an admin's mistake, could point k9w at the cloud
// metadata service (169.254.169.254), at the pod's own loopback or at k9w's
// own API server.
//
// The decision is made on the address that is dialed, after name resolution
// and in the dialer, not on the URL: a name that resolved to a public address
// when the cluster was saved and to 169.254.169.254 a minute later (DNS
// rebinding) is refused when it is dialed. Order of the rules, first match wins:
//
//  1. Link-local (169.254.0.0/16, fe80::/10, the cloud metadata addresses),
//     unspecified and multicast addresses are always refused.
//  2. A range in Deny is refused.
//  3. A range in Allow is accepted.
//  4. Loopback is refused unless AllowLoopback (local mode: a kind cluster
//     listens on 127.0.0.1); so are the addresses in Own (k9w's own cluster).
//  5. Anything else is accepted.
//
// The zero value is the strictest policy: no loopback, nothing allowed.
type NetPolicy struct {
	// Allow ranges are accepted even where rule 4 would refuse them.
	Allow []netip.Prefix
	// Deny ranges are refused even when Allow lists them.
	Deny []netip.Prefix
	// AllowLoopback accepts 127.0.0.0/8 and ::1 (local mode).
	AllowLoopback bool
	// Own are k9w's own cluster addresses (the API server service when k9w
	// runs in a cluster). They are refused unless Allow lists them.
	Own []netip.Addr
	// Resolver looks names up; nil is the system resolver. Tests inject one.
	Resolver Resolver
}

// Resolver is the part of *net.Resolver the policy uses.
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// ErrBlocked is the error of a refused address. Compare with errors.Is.
var ErrBlocked = errors.New("clusters: address refused by the network policy")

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

// Addresses that are never a cluster: the cloud metadata services that are not
// in 169.254.0.0/16 (AWS IMDS over IPv6, Alibaba Cloud).
var metadataExtra = []netip.Prefix{
	netip.MustParsePrefix("fd00:ec2::254/128"),
	netip.MustParsePrefix("100.100.100.200/32"),
}

func in(list []netip.Prefix, a netip.Addr) bool {
	for _, p := range list {
		if p.Contains(a) {
			return true
		}
	}
	return false
}

// Check reports whether k9w may connect to a.
func (p *NetPolicy) Check(a netip.Addr) error {
	a = a.WithZone("").Unmap()
	switch {
	case !a.IsValid():
		return &BlockedError{a, "not an IP address"}
	case a.IsUnspecified():
		return &BlockedError{a, "the unspecified address"}
	case a.IsLinkLocalUnicast() || a.IsLinkLocalMulticast() || a.IsInterfaceLocalMulticast():
		return &BlockedError{a, "link-local addresses (169.254.0.0/16, fe80::/10) include the cloud metadata service and are always refused"}
	case a.IsMulticast():
		return &BlockedError{a, "a multicast address"}
	case in(metadataExtra, a):
		return &BlockedError{a, "a cloud metadata address, always refused"}
	}
	if p == nil {
		p = &NetPolicy{}
	}
	switch {
	case in(p.Deny, a):
		return &BlockedError{a, "in a range of --cluster-deny-cidrs"}
	case in(p.Allow, a):
		return nil
	case a.IsLoopback() && !p.AllowLoopback:
		return &BlockedError{a, "loopback is refused when k9w runs in a cluster; allow it with --cluster-allow-cidrs"}
	}
	for _, o := range p.Own {
		if o.Unmap() == a {
			return &BlockedError{a, "this is k9w's own cluster; allow it with --cluster-allow-cidrs if it is meant"}
		}
	}
	return nil
}

func (p *NetPolicy) resolver() Resolver {
	if p != nil && p.Resolver != nil {
		return p.Resolver
	}
	return net.DefaultResolver
}

// lookup returns the addresses of host, which is an IP literal or a name.
func (p *NetPolicy) lookup(ctx context.Context, host string) ([]netip.Addr, error) {
	if ip, err := netip.ParseAddr(host); err == nil {
		return []netip.Addr{ip.WithZone("").Unmap()}, nil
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

// CheckServer checks the host of a server URL when it is saved or tested: an
// IP literal at once, a name by resolving it. A name that does not resolve
// passes (the dial reports it); the dial is the check that cannot be raced.
func (p *NetPolicy) CheckServer(ctx context.Context, server string) error {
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
func (p *NetPolicy) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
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
	d := net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second, Control: p.control}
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

// control runs after the kernel socket exists and before it connects, with the
// address that will be connected.
func (p *NetPolicy) control(_, address string, _ syscall.RawConn) error {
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
func (p *NetPolicy) Apply(cfg *rest.Config) {
	cfg.Dial = p.DialContext
	cfg.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
}

// IsBlocked reports whether err comes from the network policy, anywhere in the
// chain or in the text of a wrapped transport error.
func IsBlocked(err error) bool {
	if errors.Is(err, ErrBlocked) {
		return true
	}
	return err != nil && strings.Contains(err.Error(), "(SSRF protection)")
}
