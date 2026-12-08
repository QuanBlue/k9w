package kube

import (
	"context"
	"io"
	"net"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"k8s.io/client-go/rest"
)

// The exec executors of client-go do not use rest.Config.Dial: the WebSocket
// transport dials with its own net.Dialer and the SPDY one reads only the
// TLS config and the proxy (client-go v0.37, transport/websocket and
// transport/spdy), so an address policy that lives in Config.Dial, the SSRF
// protection of remote clusters (internal/netguard), would not apply to a
// shell. A session on a cluster that has such a Dial therefore connects through
// a loopback forwarder: the executor dials 127.0.0.1:<port>, the forwarder
// dials the API server with Config.Dial (which checks the address that is
// dialed), and TLS runs end to end through it, verified against the real host
// name, so nothing weaker than a direct connection is used.

// listen is net.Listen; tests replace it to make the listener fail.
var listen = net.Listen

// execForward is a loopback listener that relays connections through dial.
type execForward struct {
	ln     net.Listener
	target string
	dial   func(ctx context.Context, network, addr string) (net.Conn, error)
	// err is the last error of dialing the target (a refusal by the policy).
	err atomic.Pointer[error]

	mu    sync.Mutex
	conns map[net.Conn]struct{}
	wg    sync.WaitGroup
}

// newExecForward listens on a loopback port and relays to target ("host:port")
// until close is called or ctx ends.
func newExecForward(ctx context.Context, target string, dial func(ctx context.Context, network, addr string) (net.Conn, error)) (*execForward, error) {
	ln, err := listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	f := &execForward{ln: ln, target: target, dial: dial, conns: map[net.Conn]struct{}{}}
	f.wg.Add(1)
	go f.serve(ctx)
	go func() {
		<-ctx.Done()
		_ = f.close()
	}()
	return f, nil
}

func (f *execForward) addr() string { return f.ln.Addr().String() }

// dialErr is the reason the last connection to the target was refused or failed.
func (f *execForward) dialErr() error {
	if p := f.err.Load(); p != nil {
		return *p
	}
	return nil
}

func (f *execForward) track(c net.Conn) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.conns == nil {
		return false
	}
	f.conns[c] = struct{}{}
	return true
}

func (f *execForward) untrack(c net.Conn) {
	f.mu.Lock()
	delete(f.conns, c)
	f.mu.Unlock()
}

func (f *execForward) serve(ctx context.Context) {
	defer f.wg.Done()
	for {
		c, err := f.ln.Accept()
		if err != nil {
			return
		}
		f.wg.Add(1)
		go f.relay(ctx, c)
	}
}

func (f *execForward) relay(ctx context.Context, in net.Conn) {
	defer f.wg.Done()
	if !f.track(in) {
		_ = in.Close()
		return
	}
	defer f.untrack(in)
	defer in.Close()
	dctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	out, err := f.dial(dctx, "tcp", f.target)
	cancel()
	if err != nil {
		f.err.Store(&err)
		return
	}
	if !f.track(out) {
		_ = out.Close()
		return
	}
	defer f.untrack(out)
	defer out.Close()
	done := make(chan struct{}, 2)
	cp := func(dst, src net.Conn) {
		_, _ = io.Copy(dst, src)
		// One side is done: end the other so that both copies return.
		_ = dst.Close()
		_ = src.Close()
		done <- struct{}{}
	}
	go cp(out, in)
	go cp(in, out)
	<-done
	<-done
}

// close stops the listener and every relayed connection.
func (f *execForward) close() error {
	f.mu.Lock()
	conns := f.conns
	f.conns = nil
	f.mu.Unlock()
	err := f.ln.Close()
	for c := range conns {
		_ = c.Close()
	}
	f.wg.Wait()
	return err
}

// execTransport returns the config and URL an exec session must use. A cluster
// without a Dial (the primary one) is used as it is. Otherwise the session goes
// through a forwarder; done must be called when the session ends, and fwd is
// asked why a failed session failed.
func execTransport(ctx context.Context, cfg *rest.Config, u *url.URL) (*rest.Config, *url.URL, *execForward, error) {
	if cfg.Dial == nil {
		return cfg, u, nil, nil
	}
	host, port := u.Hostname(), u.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[u.Scheme]
	}
	fwd, err := newExecForward(ctx, net.JoinHostPort(host, port), cfg.Dial)
	if err != nil {
		return nil, nil, nil, err
	}
	nc := rest.CopyConfig(cfg)
	if nc.TLSClientConfig.ServerName == "" && u.Scheme == "https" {
		// The certificate is checked against the real name, not 127.0.0.1.
		nc.TLSClientConfig.ServerName = host
	}
	nu := *u
	nu.Host = fwd.addr()
	nc.Host = nu.Scheme + "://" + nu.Host
	return nc, &nu, fwd, nil
}
