package clusters

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/store"
)

// fakeResolver answers names from a table; a function entry is asked on every
// lookup (DNS rebinding: the answer changes).
type fakeResolver struct {
	mu    sync.Mutex
	names map[string]func(n int) []netip.Addr
	calls map[string]int
}

func resolverOf(names map[string]func(n int) []netip.Addr) *fakeResolver {
	return &fakeResolver{names: names, calls: map[string]int{}}
}

func fixed(ips ...string) func(int) []netip.Addr {
	var out []netip.Addr
	for _, s := range ips {
		out = append(out, netip.MustParseAddr(s))
	}
	return func(int) []netip.Addr { return out }
}

func (f *fakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn, ok := f.names[host]
	if !ok {
		return nil, &net.DNSError{Err: "no such host", Name: host, IsNotFound: true}
	}
	f.calls[host]++
	return fn(f.calls[host]), nil
}

func TestNetPolicyCheck(t *testing.T) {
	pfx := func(s ...string) []netip.Prefix {
		var out []netip.Prefix
		for _, x := range s {
			out = append(out, netip.MustParsePrefix(x))
		}
		return out
	}
	local := &NetPolicy{AllowLoopback: true}
	cluster := &NetPolicy{Own: []netip.Addr{netip.MustParseAddr("10.96.0.1")}}
	tests := []struct {
		name string
		p    *NetPolicy
		ip   string
		ok   bool
	}{
		{"metadata", local, "169.254.169.254", false},
		{"metadata, allowed by CIDR", &NetPolicy{Allow: pfx("169.254.0.0/16"), AllowLoopback: true}, "169.254.169.254", false},
		{"link-local v4", local, "169.254.1.1", false},
		{"link-local v6", local, "fe80::1", false},
		{"link-local v6 with zone", local, "fe80::1%eth0", false},
		{"v4-mapped metadata", local, "::ffff:169.254.169.254", false},
		{"aws imds v6", local, "fd00:ec2::254", false},
		{"alibaba metadata", local, "100.100.100.200", false},
		{"unspecified v4", local, "0.0.0.0", false},
		{"unspecified v6", local, "::", false},
		{"multicast", local, "224.0.0.1", false},
		{"loopback in local mode", local, "127.0.0.1", true},
		{"loopback v6 in local mode", local, "::1", true},
		{"loopback in a cluster", cluster, "127.0.0.1", false},
		{"loopback allowed by CIDR in a cluster", &NetPolicy{Allow: pfx("127.0.0.1/32")}, "127.0.0.1", true},
		{"own API server in a cluster", cluster, "10.96.0.1", false},
		{"own API server allowed by CIDR", &NetPolicy{Own: cluster.Own, Allow: pfx("10.96.0.0/12")}, "10.96.0.1", true},
		{"another private address", cluster, "10.1.2.3", true},
		{"public address", cluster, "93.184.216.34", true},
		{"denied range", &NetPolicy{Deny: pfx("10.0.0.0/8")}, "10.1.2.3", false},
		{"deny beats allow", &NetPolicy{Deny: pfx("10.1.0.0/16"), Allow: pfx("10.0.0.0/8")}, "10.1.2.3", false},
		{"outside the deny", &NetPolicy{Deny: pfx("10.0.0.0/8")}, "192.168.0.1", true},
		{"the zero policy refuses loopback", &NetPolicy{}, "127.0.0.1", false},
		{"nil policy", nil, "127.0.0.1", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := tt.p.Check(netip.MustParseAddr(tt.ip))
			if (err == nil) != tt.ok {
				t.Fatalf("Check(%s) = %v, want ok=%v", tt.ip, err, tt.ok)
			}
			if err != nil && (!errors.Is(err, ErrBlocked) || !IsBlocked(err) || !strings.Contains(err.Error(), "SSRF")) {
				t.Fatalf("the error does not say what it is: %v", err)
			}
		})
	}
}

func TestCheckServer(t *testing.T) {
	res := resolverOf(map[string]func(int) []netip.Addr{
		"meta.test":   fixed("169.254.169.254"),
		"mixed.test":  fixed("93.184.216.34", "169.254.169.254"),
		"public.test": fixed("93.184.216.34"),
	})
	p := &NetPolicy{Resolver: res}
	for server, want := range map[string]bool{
		"https://169.254.169.254":          false,
		"https://169.254.169.254:6443/x":   false,
		"https://[fe80::1]:6443":           false,
		"https://[::ffff:169.254.169.254]": false,
		"https://0.0.0.0":                  false,
		"https://127.0.0.1:6443":           false,
		"https://meta.test:6443":           false,
		"https://mixed.test":               false,
		"https://public.test:6443":         true,
		"https://93.184.216.34":            true,
		"https://does-not-resolve.test":    true, // the dial reports it
		"::not a url":                      true, // the validation reports it
	} {
		err := p.CheckServer(context.Background(), server)
		if (err == nil) != want {
			t.Errorf("CheckServer(%q) = %v, want ok=%v", server, err, want)
		}
	}
}

// echo is a plain HTTP server on 127.0.0.1.
func echo(t *testing.T) (host string, port string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, "reached") }))
	t.Cleanup(srv.Close)
	h, p, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	return h, p
}

func get(t *testing.T, np *NetPolicy, url string) (string, error) {
	t.Helper()
	cfg := &rest.Config{Host: url}
	np.Apply(cfg)
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := hc.Get(url + "/x")
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return string(b), nil
}

func TestDialRefusesAHostnameThatResolvesToTheMetadataService(t *testing.T) {
	_, port := echo(t)
	res := resolverOf(map[string]func(int) []netip.Addr{"cluster.test": fixed("169.254.169.254")})
	_, err := get(t, &NetPolicy{AllowLoopback: true, Resolver: res}, "http://cluster.test:"+port)
	if err == nil || !IsBlocked(err) || !strings.Contains(err.Error(), "169.254.169.254") {
		t.Fatalf("not refused at dial time: %v", err)
	}
}

func TestDialReachesAllowedAddresses(t *testing.T) {
	host, port := echo(t)
	res := resolverOf(map[string]func(int) []netip.Addr{"cluster.test": fixed(host)})
	if got, err := get(t, &NetPolicy{AllowLoopback: true, Resolver: res}, "http://cluster.test:"+port); err != nil || got != "reached" {
		t.Fatalf("%q %v", got, err)
	}
	// An IP literal too.
	if got, err := get(t, &NetPolicy{AllowLoopback: true}, "http://"+host+":"+port); err != nil || got != "reached" {
		t.Fatalf("%q %v", got, err)
	}
	// The same server in a cluster: loopback is refused, unless allowed.
	if _, err := get(t, &NetPolicy{Resolver: res}, "http://cluster.test:"+port); !IsBlocked(err) {
		t.Fatalf("loopback in a cluster: %v", err)
	}
	if got, err := get(t, &NetPolicy{Resolver: res, Allow: []netip.Prefix{netip.MustParsePrefix("127.0.0.0/8")}}, "http://cluster.test:"+port); err != nil || got != "reached" {
		t.Fatalf("allowed by CIDR: %q %v", got, err)
	}
}

// DNS rebinding: the name resolves to an allowed address when the cluster is
// checked and to the metadata service when it is dialed.
func TestDialDefeatsDNSRebinding(t *testing.T) {
	host, port := echo(t)
	res := resolverOf(map[string]func(int) []netip.Addr{
		"rebind.test": func(n int) []netip.Addr {
			if n == 1 {
				return []netip.Addr{netip.MustParseAddr(host)}
			}
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}
		},
	})
	np := &NetPolicy{AllowLoopback: true, Resolver: res}
	if err := np.CheckServer(context.Background(), "http://rebind.test:"+port); err != nil {
		t.Fatalf("the first look should pass: %v", err)
	}
	if _, err := get(t, np, "http://rebind.test:"+port); !IsBlocked(err) {
		t.Fatalf("the dial after the rebinding was not refused: %v", err)
	}
	// A name with one bad address among good ones is refused as a whole.
	res2 := resolverOf(map[string]func(int) []netip.Addr{"mixed.test": fixed(host, "169.254.169.254")})
	if _, err := get(t, &NetPolicy{AllowLoopback: true, Resolver: res2}, "http://mixed.test:"+port); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
}

// The socket's own Control hook checks the address that is connected.
func TestControlHook(t *testing.T) {
	np := &NetPolicy{AllowLoopback: true}
	if err := np.Control("tcp", "169.254.169.254:443", nil); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
	if err := np.Control("tcp", "[fe80::1]:443", nil); !IsBlocked(err) {
		t.Fatalf("%v", err)
	}
	if err := np.Control("tcp", "127.0.0.1:443", nil); err != nil {
		t.Fatalf("%v", err)
	}
}

// No proxy from the environment: a proxy would connect from where the policy
// cannot see.
func TestApplyIgnoresProxyEnvironment(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://proxy.invalid:3128")
	t.Setenv("HTTP_PROXY", "http://proxy.invalid:3128")
	host, port := echo(t)
	cfg := &rest.Config{Host: "http://" + host + ":" + port}
	(&NetPolicy{AllowLoopback: true}).Apply(cfg)
	u, err := cfg.Proxy(httptest.NewRequest("GET", "http://example.com", nil))
	if u != nil || err != nil {
		t.Fatalf("proxy %v %v", u, err)
	}
	if got, err := get(t, &NetPolicy{AllowLoopback: true}, "http://"+host+":"+port); err != nil || got != "reached" {
		t.Fatalf("%q %v", got, err)
	}
}

// ---- through the registry ----

func TestRegistryRefusesSSRFTargets(t *testing.T) {
	ctx := context.Background()
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{
		Net: &NetPolicy{AllowLoopback: true, Resolver: resolverOf(map[string]func(int) []netip.Addr{"meta.test": fixed("169.254.169.254")})},
		Test: func(context.Context, Credentials) TestResult {
			t.Error("the connection test ran for a refused address")
			return TestResult{OK: true}
		},
	})
	for _, server := range []string{"https://169.254.169.254", "https://meta.test:6443", "https://[fe80::1]:6443"} {
		// Even forced, and for the test as well.
		_, err := r.Add(ctx, Spec{ID: "evil", Server: server, Token: "t"}, true)
		var inv *InvalidError
		if !errors.As(err, &inv) || inv.Field != "server" || !strings.Contains(inv.Msg, "SSRF") {
			t.Errorf("Add %s: %v", server, err)
		}
		if _, err := r.Test(ctx, "", Spec{Server: server, Token: "t"}); !errors.As(err, &inv) {
			t.Errorf("Test %s: %v", server, err)
		}
	}
	if len(r.Admin()) != 1 {
		t.Fatal("a refused cluster was stored")
	}
}

// The test and the health check of a cluster use the same dialer: a name that
// changes its answer is refused when dialed.
func TestConnectionTestAndHealthUseTheDialer(t *testing.T) {
	remote := newFakeAPI(t, true)
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(remote.srv.URL, "https://"))
	res := resolverOf(map[string]func(int) []netip.Addr{
		"api.test": func(n int) []netip.Addr {
			if n <= 1 { // the check at Add
				return []netip.Addr{netip.MustParseAddr("127.0.0.1")}
			}
			return []netip.Addr{netip.MustParseAddr("169.254.169.254")}
		},
	})
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{Net: &NetPolicy{AllowLoopback: true, Resolver: res}})
	ctx := context.Background()
	// force: the connection test is skipped, the check of the name is not.
	if _, err := r.Add(ctx, Spec{ID: "rebind", Server: "https://api.test:" + port, CAData: remote.ca(), Token: "t"}, true); err != nil {
		t.Fatal(err)
	}
	tr, err := r.Test(ctx, "rebind", Spec{})
	if err != nil {
		// The registry's own look at the name may already be the refusal.
		if !strings.Contains(err.Error(), "SSRF") {
			t.Fatal(err)
		}
	} else if tr.OK || !strings.Contains(tr.Error, "SSRF") {
		t.Fatalf("the connection test reached a refused address: %+v", tr)
	}
	// The health check dials too.
	e := r.lookup("rebind")
	r.probe(context.Background(), e)
	if i := r.info(e, false); i.Status != StatusUnreachable {
		t.Fatalf("health: %+v", i)
	}
	if h := r.adminInfo(e).Health; !strings.Contains(h.LastError, "SSRF") {
		t.Fatalf("last error: %q", h.LastError)
	}
	for _, q := range remote.requests() {
		t.Errorf("the API server was reached: %s", q)
	}
	_ = fmt.Sprint()
}
