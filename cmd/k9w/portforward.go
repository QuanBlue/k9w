package main

// k9w port-forward is the local end of a TCP port forward made in the web UI
// (shift-f, type TCP). It listens on a loopback port and carries every
// connection over a WebSocket to the k9w server (internal/portforward,
// tunnel.go). The only credential it needs is the forward's link, which is
// read from a prompt, a file or the environment, never from the arguments:
// those are visible to other users of the machine.

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/coder/websocket"
	"golang.org/x/term"

	"github.com/QuanBlue/k9w/internal/portforward"
)

const pfLinkEnv = "K9W_PF_LINK"

const pfUsage = `Usage: k9w port-forward [flags]

Opens a local TCP port that leads to a pod port, through a k9w server. Start a
forward of type TCP in the web UI first (shift-f on a pod or Service), copy its
link, and paste it at the prompt (or set K9W_PF_LINK, or use --link-file).
The link is a key: anyone who has it can use the forward until it ends.

Flags:
`

// forwardLink is the server and token of a forward's link.
type forwardLink struct {
	tunnel *url.URL
	base   string
	token  string
}

// parseForwardLink reads <scheme>://<host>[<base>]/_pf/<token>/.
func parseForwardLink(s string, allowHTTP bool) (forwardLink, error) {
	bad := errors.New("that is not a port forward link (it ends in /_pf/<token>/)")
	u, err := url.Parse(strings.TrimSpace(s))
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return forwardLink{}, bad
	}
	path := strings.TrimSuffix(u.Path, "/")
	i := strings.LastIndex(path, portforward.Prefix)
	if i < 0 {
		return forwardLink{}, bad
	}
	base, token := path[:i], path[i+len(portforward.Prefix):]
	if len(token) < 20 || strings.ContainsFunc(token, func(c rune) bool {
		return !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '-' || c == '_')
	}) {
		return forwardLink{}, bad
	}
	switch u.Scheme {
	case "https":
	case "http":
		if !allowHTTP && !isLoopbackHost(u.Hostname()) {
			return forwardLink{}, errors.New("the link is plain http to another machine, which would send the key and the data unencrypted; use https, or --insecure-http on a network you trust")
		}
	default:
		return forwardLink{}, bad
	}
	return forwardLink{tunnel: &url.URL{Scheme: u.Scheme, Host: u.Host, Path: base + portforward.TunnelPath}, base: base, token: token}, nil
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	a, err := netip.ParseAddr(h)
	return err == nil && a.IsLoopback()
}

func portForwardCommand(args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	return runPortForward(ctx, args, stdin, stdout, stderr, getenv)
}

func runPortForward(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	fs := flag.NewFlagSet("port-forward", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.Usage = func() {
		fmt.Fprint(stderr, pfUsage)
		fs.PrintDefaults()
	}
	port := fs.Int("local-port", 0, "local port to listen on (0 picks a free one)")
	address := fs.String("address", "127.0.0.1", "loopback address to listen on (127.0.0.1 or ::1)")
	linkFile := fs.String("link-file", "", "read the forward's link from this file")
	caFile := fs.String("ca-file", "", "PEM certificates to trust for the k9w server, besides the system's")
	insecureHTTP := fs.Bool("insecure-http", false, "allow a plain http link to another machine (key and data are not encrypted)")
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintln(stderr, "k9w port-forward: no arguments; the link is read from the prompt, K9W_PF_LINK or --link-file")
		return 2
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, "k9w port-forward: %v\n", err)
		return 1
	}
	// Other machines must not reach the tunnel: only loopback is listened on.
	if !isLoopbackHost(*address) {
		return fail(errors.New("--address must be a loopback address"))
	}
	if *port < 0 || *port > 65535 {
		return fail(errors.New("--local-port must be between 0 and 65535"))
	}
	raw, err := readForwardLink(*linkFile, stdin, stderr, getenv)
	if err != nil {
		return fail(err)
	}
	link, err := parseForwardLink(raw, *insecureHTTP)
	if err != nil {
		return fail(err)
	}
	hc, err := tunnelClient(*caFile)
	if err != nil {
		return fail(err)
	}
	t := &tunnel{link: link, hc: hc}
	if err := t.probe(ctx); err != nil {
		return fail(err)
	}
	ln, err := net.Listen("tcp", net.JoinHostPort(*address, strconv.Itoa(*port)))
	if err != nil {
		return fail(err)
	}
	fmt.Fprintf(stdout, "Forwarding from %s through %s\n", ln.Addr(), link.tunnel.Host+link.base)
	fmt.Fprintln(stderr, "Any program on this machine can use that port. Ctrl-C stops listening; stop the forward itself in k9w (:pf).")
	if err := t.serve(ctx, ln, stderr); err != nil {
		return fail(err)
	}
	return 0
}

// readForwardLink takes the link from the file, the environment or a prompt
// that does not echo it.
func readForwardLink(file string, stdin io.Reader, stderr io.Writer, getenv func(string) string) (string, error) {
	if file != "" {
		b, err := os.ReadFile(file)
		return strings.TrimSpace(string(b)), err
	}
	if v := strings.TrimSpace(getenv(pfLinkEnv)); v != "" {
		return v, nil
	}
	if f, ok := stdin.(*os.File); ok && term.IsTerminal(int(f.Fd())) {
		fmt.Fprint(stderr, "Port forward link (hidden): ")
		b, err := term.ReadPassword(int(f.Fd()))
		fmt.Fprintln(stderr)
		return strings.TrimSpace(string(b)), err
	}
	b, err := io.ReadAll(io.LimitReader(stdin, 4<<10))
	line, _, _ := strings.Cut(strings.TrimSpace(string(b)), "\n")
	if err == nil && line == "" {
		err = errors.New("no port forward link given")
	}
	return strings.TrimSpace(line), err
}

// systemCertPool is x509.SystemCertPool; a var so that a test can make it fail.
var systemCertPool = x509.SystemCertPool

func tunnelClient(caFile string) (*http.Client, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if caFile != "" {
		pem, err := os.ReadFile(caFile)
		if err != nil {
			return nil, err
		}
		pool, err := systemCertPool()
		if err != nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("%s holds no certificate", caFile)
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &http.Client{
		Transport: tr,
		// The key never follows a redirect.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}, nil
}

// errForwardEnded stops the command: nothing can come through any more.
var errForwardEnded = errors.New("the port forward does not exist or has ended; start it again in k9w")

type tunnel struct {
	link forwardLink
	hc   *http.Client
}

func (t *tunnel) header() http.Header {
	return http.Header{"Authorization": {"Bearer " + t.link.token}}
}

// refused turns an answer of the server into an error.
func refused(res *http.Response) error {
	if res.StatusCode == http.StatusNotFound {
		return errForwardEnded
	}
	var text []byte
	if res.Body != nil {
		text, _ = io.ReadAll(io.LimitReader(res.Body, 512))
	}
	msg := strings.TrimSpace(string(text))
	if !strings.HasPrefix(res.Header.Get("Content-Type"), "text/plain") || msg == "" {
		msg = "is this a k9w server, and does the proxy in front of it let WebSockets through?"
	}
	return fmt.Errorf("the server answered %d: %s", res.StatusCode, msg)
}

// probe checks the link before anything listens.
func (t *tunnel) probe(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, t.link.tunnel.String(), nil)
	if err != nil {
		return err
	}
	req.Header = t.header()
	res, err := t.hc.Do(req)
	if err != nil {
		return fmt.Errorf("cannot reach the server: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNoContent {
		return refused(res)
	}
	return nil
}

// serve accepts local connections until ctx ends or the forward does.
func (t *tunnel) serve(ctx context.Context, ln net.Listener, stderr io.Writer) error {
	ctx, cancel := context.WithCancelCause(ctx)
	var wg sync.WaitGroup
	defer func() {
		cancel(nil)
		wg.Wait()
	}()
	context.AfterFunc(ctx, func() { _ = ln.Close() })
	var mu sync.Mutex // stderr
	for {
		conn, err := ln.Accept()
		if err != nil {
			if cause := context.Cause(ctx); cause != nil {
				if errors.Is(cause, context.Canceled) {
					return nil
				}
				return cause
			}
			return err
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer conn.Close()
			err := t.connect(ctx, conn)
			switch {
			case err == nil || ctx.Err() != nil:
			case errors.Is(err, errForwardEnded):
				cancel(err)
			default:
				mu.Lock()
				defer mu.Unlock()
				fmt.Fprintf(stderr, "k9w port-forward: connection failed: %v\n", err)
			}
		}()
	}
}

// connect carries one local connection.
func (t *tunnel) connect(ctx context.Context, local net.Conn) error {
	dctx, dcancel := context.WithTimeout(ctx, 45*time.Second)
	defer dcancel()
	c, res, err := websocket.Dial(dctx, t.link.tunnel.String(), &websocket.DialOptions{
		HTTPClient: t.hc, HTTPHeader: t.header(), Subprotocols: []string{portforward.TunnelProtocol},
	})
	if err != nil {
		if res != nil && res.StatusCode != http.StatusSwitchingProtocols {
			return refused(res)
		}
		return err
	}
	defer c.CloseNow()
	pctx, pcancel := context.WithCancel(ctx)
	defer pcancel()
	remote := websocket.NetConn(pctx, c, websocket.MessageBinary)
	c.SetReadLimit(1 << 20)

	fromPod := make(chan error, 1)
	toPod := make(chan struct{})
	go func() {
		// io.Copy hides how the WebSocket closed: keep the read error.
		buf := make([]byte, 32<<10)
		for {
			n, rerr := remote.Read(buf)
			if n > 0 {
				if _, werr := local.Write(buf[:n]); werr != nil {
					fromPod <- nil
					return
				}
			}
			if rerr != nil {
				fromPod <- rerr
				return
			}
		}
	}()
	go func() {
		defer close(toPod)
		_, _ = io.Copy(remote, local)
	}()
	select {
	case err := <-fromPod:
		var ce websocket.CloseError
		if errors.As(err, &ce) && ce.Code == portforward.TunnelEnded {
			return errForwardEnded
		}
		return nil
	case <-toPod:
		_ = c.Close(websocket.StatusNormalClosure, "closed")
		return nil
	case <-ctx.Done():
		return nil
	}
}
