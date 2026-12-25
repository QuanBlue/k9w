package audit

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/netguard"
)

func failStat(t *testing.T) error {
	t.Helper()
	want := errors.New("stat failed")
	old := statFile
	statFile = func(*os.File) (os.FileInfo, error) { return nil, want }
	t.Cleanup(func() { statFile = old })
	return want
}

func TestFileOpenStatError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audit.log")
	want := failStat(t)
	if _, err := openFile(p, 100); !errors.Is(err, want) {
		t.Fatalf("openFile err = %v, want %v", err, want)
	}
}

func TestEachLineStatError(t *testing.T) {
	p := filepath.Join(t.TempDir(), "audit.log")
	if err := os.WriteFile(p, []byte("a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	want := failStat(t)
	called := false
	err := eachLineNewestFirst(p, func([]byte) bool { called = true; return true })
	if !errors.Is(err, want) || called {
		t.Fatalf("err = %v, called = %v", err, called)
	}
}

// nonLoopbackIPv4 is a local address that is not loopback (the host's own
// interface), or the test skips.
func nonLoopbackIPv4(t *testing.T) netip.Addr {
	t.Helper()
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		t.Skip(err)
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok {
			if ip, ok := netip.AddrFromSlice(n.IP.To4()); ok && n.IP.To4() != nil && !ip.IsLoopback() {
				return ip
			}
		}
	}
	t.Skip("no non-loopback IPv4 address")
	return netip.Addr{}
}

// Plain http goes to loopback addresses only: a connection the policy allows
// to another address is closed and refused.
func TestWebhookPlainHTTPRefusesNonLoopback(t *testing.T) {
	ip := nonLoopbackIPv4(t)
	l, err := net.Listen("tcp", net.JoinHostPort(ip.String(), "0"))
	if err != nil {
		t.Skip(err)
	}
	defer l.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := l.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	p := &netguard.Policy{Allow: []netip.Prefix{netip.PrefixFrom(ip, 32)}}
	c := webhookClient(p, "http", nil, false)
	tr := c.Transport.(*http.Transport)
	conn, err := tr.DialContext(context.Background(), "tcp", l.Addr().String())
	if conn != nil || err == nil || !strings.Contains(err.Error(), "loopback addresses only") {
		t.Fatalf("dial = %v, %v", conn, err)
	}
	// The server side sees the connection end.
	s := <-accepted
	defer s.Close()
	if _, err := s.Read(make([]byte, 1)); err == nil {
		t.Fatal("the refused connection was left open")
	}
}
