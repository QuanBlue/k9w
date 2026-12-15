package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/portforward"
)

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

func TestPortForwardCommand(t *testing.T) {
	// The pod: a TCP server that greets, then echoes.
	pod, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pod.Close()
	go func() {
		for {
			c, err := pod.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				_, _ = io.WriteString(c, "hello\n")
				_, _ = io.Copy(c, c)
			}()
		}
	}()
	m := portforward.New(portforward.Options{Sweep: 50 * time.Millisecond})
	defer m.Close()
	info, token, err := m.Create(context.Background(), portforward.Spec{
		User: "alice", Target: portforward.Target{Namespace: "default", Pod: "db-0", Port: 5432, TCP: true},
		Dial: func(ctx context.Context) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "tcp", pod.Addr().String())
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(m)
	defer srv.Close()
	link := srv.URL + "/_pf/" + token + "/"

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var out, errs syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- runPortForward(ctx, nil, strings.NewReader(""), &out, &errs, func(k string) string {
			if k == pfLinkEnv {
				return link
			}
			return ""
		})
	}()
	var addr string
	for addr == "" {
		if m := regexp.MustCompile(`Forwarding from (\S+) `).FindStringSubmatch(out.String()); m != nil {
			addr = m[1]
		} else if ctx.Err() != nil {
			t.Fatalf("not listening: %s %s", out.String(), errs.String())
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !strings.HasPrefix(addr, "127.0.0.1:") {
		t.Fatalf("listening on %s", addr)
	}
	// Two connections at once, each with its own bytes.
	var conns []net.Conn
	for _, word := range []string{"one\n", "two\n"} {
		c, err := net.Dial("tcp", addr)
		if err != nil {
			t.Fatal(err)
		}
		defer c.Close()
		_ = c.SetDeadline(time.Now().Add(10 * time.Second))
		conns = append(conns, c)
		if _, err := io.WriteString(c, word); err != nil {
			t.Fatal(err)
		}
		got := make([]byte, len("hello\n")+len(word))
		if _, err := io.ReadFull(c, got); err != nil || string(got) != "hello\n"+word {
			t.Fatalf("%q %v", got, err)
		}
	}
	// Stopping the forward cuts the connections and ends the command.
	if ok, err := m.Stop(ctx, "alice", info.ID); !ok || err != nil {
		t.Fatal(ok, err)
	}
	for _, c := range conns {
		if _, err := c.Read(make([]byte, 1)); err == nil {
			t.Fatal("still connected")
		}
	}
	select {
	case code := <-done:
		if code != 1 || !strings.Contains(errs.String(), "has ended") {
			t.Fatalf("exit %d: %s", code, errs.String())
		}
	case <-ctx.Done():
		t.Fatal("the command went on")
	}
	if strings.Contains(out.String()+errs.String(), token) {
		t.Fatal("the key was printed")
	}
}

func TestPortForwardCommandRefusals(t *testing.T) {
	token := strings.Repeat("A", 43)
	good := "https://k9w.example/a/k9w/_pf/" + token + "/"
	l, err := parseForwardLink(good, false)
	if err != nil || l.token != token || l.tunnel.String() != "https://k9w.example/a/k9w/_pf/_tcp" {
		t.Fatalf("%+v %v", l, err)
	}
	for _, bad := range []string{
		"", "k9w.example", "ftp://k9w.example/_pf/" + token + "/", "https://k9w.example/", "https://k9w.example/_pf/short/",
		"https://k9w.example/_pf/" + token + "/x", "https://user@k9w.example/_pf/" + token + "/", good + "?a=1",
		"http://k9w.example/_pf/" + token + "/",
	} {
		if _, err := parseForwardLink(bad, false); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	for _, ok := range []string{"http://127.0.0.1:8080/_pf/" + token + "/", "http://localhost/_pf/" + token} {
		if _, err := parseForwardLink(ok, false); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	if _, err := parseForwardLink("http://k9w.example/_pf/"+token+"/", true); err != nil {
		t.Errorf("--insecure-http: %v", err)
	}
	for name, args := range map[string][]string{
		"link as argument": {good},
		"public address":   {"--address", "0.0.0.0"},
		"no link":          nil,
	} {
		var out, errs bytes.Buffer
		if code := runPortForward(context.Background(), args, strings.NewReader(""), &out, &errs, func(string) string { return "" }); code == 0 || out.Len() > 0 {
			t.Errorf("%s: exit %d %s", name, code, errs.String())
		}
	}
}

func TestPortForwardFlagsAndHelpers(t *testing.T) {
	noEnv := func(string) string { return "" }

	// portForwardCommand --help returns 0 and prints usage.
	var out, errs bytes.Buffer
	if code := portForwardCommand([]string{"--help"}, strings.NewReader(""), &out, &errs, noEnv); code != 0 || !strings.Contains(errs.String(), "Usage: k9w port-forward") {
		t.Fatalf("help: code=%d stderr=%q", code, errs.String())
	}

	// Unknown flag returns 2.
	errs.Reset()
	if code := runPortForward(context.Background(), []string{"--no-such-flag"}, strings.NewReader(""), &out, &errs, noEnv); code != 2 {
		t.Fatalf("bad flag: code=%d", code)
	}

	// Out-of-range --local-port returns 1.
	errs.Reset()
	if code := runPortForward(context.Background(), []string{"--local-port", "70000"}, strings.NewReader(""), &out, &errs, noEnv); code != 1 || !strings.Contains(errs.String(), "--local-port") {
		t.Fatalf("bad port: code=%d stderr=%q", code, errs.String())
	}

	// Missing --link-file returns 1.
	errs.Reset()
	if code := runPortForward(context.Background(), []string{"--link-file", filepath.Join(t.TempDir(), "missing")}, strings.NewReader(""), &out, &errs, noEnv); code != 1 {
		t.Fatalf("missing link-file: code=%d", code)
	}

	// Valid --link-file with bad link returns 1 from parseForwardLink.
	linkPath := filepath.Join(t.TempDir(), "link")
	if err := os.WriteFile(linkPath, []byte("not-a-link\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	errs.Reset()
	if code := runPortForward(context.Background(), []string{"--link-file", linkPath}, strings.NewReader(""), &out, &errs, noEnv); code != 1 || !strings.Contains(errs.String(), "not a port forward link") {
		t.Fatalf("bad link from file: code=%d stderr=%q", code, errs.String())
	}

	// readForwardLink reads from stdin when not a terminal.
	token := strings.Repeat("B", 43)
	gotLink, err := readForwardLink("", strings.NewReader("http://127.0.0.1:8080/_pf/"+token+"/\nignored\n"), &errs, noEnv)
	if err != nil || !strings.Contains(gotLink, token) {
		t.Fatalf("readForwardLink stdin = %q %v", gotLink, err)
	}

	// tunnelClient: missing file, invalid PEM, valid PEM + CheckRedirect.
	if _, err := tunnelClient(filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Fatal("expected missing CA error")
	}
	badCA := filepath.Join(t.TempDir(), "bad.pem")
	if err := os.WriteFile(badCA, []byte("not pem"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := tunnelClient(badCA); err == nil || !strings.Contains(err.Error(), "holds no certificate") {
		t.Fatalf("bad CA: %v", err)
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	der, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
	}, &x509.Certificate{SerialNumber: big.NewInt(1)}, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	goodCA := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(goodCA, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	hc, err := tunnelClient(goodCA)
	if err != nil {
		t.Fatalf("valid CA: %v", err)
	}
	if err := hc.CheckRedirect(nil, nil); !errors.Is(err, http.ErrUseLastResponse) {
		t.Fatalf("CheckRedirect = %v", err)
	}

	// Bad --ca-file fails in runPortForward.
	errs.Reset()
	if code := runPortForward(context.Background(), []string{"--ca-file", badCA}, strings.NewReader("http://127.0.0.1:8080/_pf/"+token+"/\n"), &out, &errs, noEnv); code != 1 {
		t.Fatalf("bad ca-file: code=%d stderr=%q", code, errs.String())
	}

	// refused: 404, 502 text/plain, 502 html/empty.
	if err := refused(&http.Response{StatusCode: http.StatusNotFound}); !errors.Is(err, errForwardEnded) {
		t.Fatalf("404: %v", err)
	}
	rPlain := &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{"Content-Type": {"text/plain; charset=utf-8"}},
		Body:       io.NopCloser(strings.NewReader("pod refused\n")),
	}
	if err := refused(rPlain); err == nil || !strings.Contains(err.Error(), "pod refused") {
		t.Fatalf("plain 502: %v", err)
	}
	rHTML := &http.Response{
		StatusCode: http.StatusBadGateway,
		Header:     http.Header{"Content-Type": {"text/html"}},
		Body:       io.NopCloser(strings.NewReader("<html>nope</html>")),
	}
	if err := refused(rHTML); err == nil || !strings.Contains(err.Error(), "is this a k9w server") {
		t.Fatalf("html 502: %v", err)
	}
}

func TestPortForwardTunnelLifecycleAndErrors(t *testing.T) {
	token := strings.Repeat("C", 43)
	noEnv := func(string) string { return "" }

	// Server that handles probe (204), then on WS sends TunnelEnded or normal close or 502.
	var mode sync.Mutex
	wsAction := "ended"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Upgrade") == "" {
			mode.Lock()
			act := wsAction
			mode.Unlock()
			if act == "probe500" {
				w.Header().Set("Content-Type", "text/plain")
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, "server broke")
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		mode.Lock()
		act := wsAction
		mode.Unlock()
		if act == "http502" {
			w.Header().Set("Content-Type", "text/plain")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, "dial failed")
			return
		}
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{portforward.TunnelProtocol}})
		if err != nil {
			return
		}
		defer c.CloseNow()
		switch act {
		case "ended":
			_ = c.Close(portforward.TunnelEnded, "stopped")
		case "normal":
			_ = c.Close(websocket.StatusNormalClosure, "bye")
		case "hold":
			// Wait until client closes or request context ends.
			_, _, _ = c.Read(r.Context())
		case "flood":
			_ = c.Write(r.Context(), websocket.MessageBinary, []byte("hello"))
			_, _, _ = c.Read(r.Context())
		}
	}))
	defer srv.Close()
	link := srv.URL + "/_pf/" + token + "/"

	// Probe returns 500 -> runPortForward fails with code 1.
	mode.Lock()
	wsAction = "probe500"
	mode.Unlock()
	var out, errs syncBuffer
	if code := runPortForward(context.Background(), nil, strings.NewReader(link), &out, &errs, noEnv); code != 1 || !strings.Contains(errs.String(), "server broke") {
		t.Fatalf("probe 500: code=%d stderr=%q", code, errs.String())
	}

	// Probe unreachable -> "cannot reach the server".
	closedSrv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closedLink := closedSrv.URL + "/_pf/" + token + "/"
	closedSrv.Close()
	if code := runPortForward(context.Background(), nil, strings.NewReader(closedLink), &out, &errs, noEnv); code != 1 || !strings.Contains(errs.String(), "cannot reach the server") {
		t.Fatalf("probe unreachable: code=%d stderr=%q", code, errs.String())
	}

	// Listen port already busy -> fails with code 1.
	mode.Lock()
	wsAction = "hold"
	mode.Unlock()
	busy, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Close()
	busyPort := strings.Split(busy.Addr().String(), ":")[1]
	if code := runPortForward(context.Background(), []string{"--local-port", busyPort}, strings.NewReader(link), &out, &errs, noEnv); code != 1 {
		t.Fatalf("busy port: code=%d", code)
	}

	// Clean ctx cancellation returns 0; also exercise normal close, 502 error logging, and client close (toPod).
	ctx, cancel := context.WithCancel(context.Background())
	out = syncBuffer{}
	errs = syncBuffer{}
	done := make(chan int, 1)
	go func() {
		done <- runPortForward(ctx, nil, strings.NewReader(link), &out, &errs, noEnv)
	}()
	var addr string
	for addr == "" {
		if m := regexp.MustCompile(`Forwarding from (\S+) `).FindStringSubmatch(out.String()); m != nil {
			addr = m[1]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	// 1) Client closes immediately (toPod path).
	c1, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_ = c1.Close()

	// 2) Server sends normal closure (fromPod non-TunnelEnded path).
	mode.Lock()
	wsAction = "normal"
	mode.Unlock()
	c2, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c2.Read(make([]byte, 1))
	_ = c2.Close()

	// 3) Server answers 502 on WS upgrade -> logs "connection failed".
	mode.Lock()
	wsAction = "http502"
	mode.Unlock()
	c3, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = c3.Read(make([]byte, 1))
	_ = c3.Close()

	// 4) Cancel ctx while a connection is held open -> clean exit 0.
	mode.Lock()
	wsAction = "hold"
	mode.Unlock()
	c4, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c4.Close()
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("cancel exit=%d stderr=%q", code, errs.String())
	}
	if !strings.Contains(errs.String(), "connection failed") {
		t.Fatalf("expected connection failed log, got %q", errs.String())
	}

	// Deterministic TunnelEnded close frame ends runPortForward with code 1.
	mode.Lock()
	wsAction = "ended"
	mode.Unlock()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel2()
	out = syncBuffer{}
	errs = syncBuffer{}
	go func() {
		done <- runPortForward(ctx2, nil, strings.NewReader(link), &out, &errs, noEnv)
	}()
	addr = ""
	for addr == "" {
		if m := regexp.MustCompile(`Forwarding from (\S+) `).FindStringSubmatch(out.String()); m != nil {
			addr = m[1]
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	c5, err := net.Dial("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c5.Close()
	if code := <-done; code != 1 || !strings.Contains(errs.String(), "has ended") {
		t.Fatalf("TunnelEnded: code=%d stderr=%q", code, errs.String())
	}

	// serve returns Accept error when listener is closed without ctx cancel.
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	_ = ln.Close()
	fl, _ := parseForwardLink(link, false)
	tun := &tunnel{link: fl, hc: srv.Client()}
	if err := tun.serve(context.Background(), ln, &errs); err == nil {
		t.Fatal("expected Accept error from closed listener")
	}

	// connect returns raw dial error when server is unreachable.
	closedFL, _ := parseForwardLink(closedLink, false)
	badTun := &tunnel{link: closedFL, hc: &http.Client{}}
	p1, p2 := net.Pipe()
	_ = p2.Close()
	defer p1.Close()
	if err := badTun.connect(context.Background(), p1); err == nil {
		t.Fatal("expected dial error")
	}
}

type writeFailConn struct {
	net.Conn
	block chan struct{}
}

func (c *writeFailConn) Read([]byte) (int, error) {
	<-c.block
	return 0, io.EOF
}

func (c *writeFailConn) Write([]byte) (int, error) {
	return 0, errors.New("local write failed")
}

func TestPortForwardConnectLocalWriteError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{portforward.TunnelProtocol}})
		if err != nil {
			return
		}
		defer c.CloseNow()
		_ = c.Write(r.Context(), websocket.MessageBinary, []byte("hello from pod"))
		<-r.Context().Done()
	}))
	defer srv.Close()
	fl, err := parseForwardLink(srv.URL+"/_pf/"+strings.Repeat("A", 43)+"/", false)
	if err != nil {
		t.Fatal(err)
	}
	p1, p2 := net.Pipe()
	defer p1.Close()
	defer p2.Close()
	block := make(chan struct{})
	defer close(block)
	tun := &tunnel{link: fl, hc: srv.Client()}
	if err := tun.connect(context.Background(), &writeFailConn{Conn: p1, block: block}); err != nil {
		t.Fatalf("connect returned %v, want nil on local write failure", err)
	}
}

func TestPortForwardCommandSubPathOutput(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/k9w"+portforward.TunnelPath {
			http.NotFound(w, r)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()

	token := strings.Repeat("B", 43)
	link := srv.URL + "/k9w/_pf/" + token + "/"
	fl, err := parseForwardLink(link, false)
	if err != nil {
		t.Fatal(err)
	}
	if fl.base != "/k9w" {
		t.Fatalf("base = %q, want /k9w", fl.base)
	}

	ctx, cancel := context.WithCancel(context.Background())
	var out, errs syncBuffer
	done := make(chan int, 1)
	go func() {
		done <- runPortForward(ctx, nil, strings.NewReader(link), &out, &errs, func(string) string { return "" })
	}()
	wantHost := strings.TrimPrefix(srv.URL, "http://") + "/k9w"
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if strings.Contains(out.String(), "through "+wantHost+"\n") {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("code=%d stdout=%q stderr=%q", code, out.String(), errs.String())
	}
	if !strings.Contains(out.String(), "through "+wantHost+"\n") {
		t.Fatalf("stdout = %q, want substring %q", out.String(), "through "+wantHost)
	}
}
