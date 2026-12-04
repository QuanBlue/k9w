package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/portforward"
)

const tcpPod = `{"namespace":"default","pod":"web-0","port":8080,"tcp":true}`

// dialTunnel opens one tunnelled connection as k9w port-forward does.
func (e *pfEnv) dialTunnel(t *testing.T, token string, header ...string) (*websocket.Conn, int, error) {
	t.Helper()
	h := http.Header{}
	if token != "" {
		h.Set("Authorization", "Bearer "+token)
	}
	for i := 0; i+1 < len(header); i += 2 {
		h.Add(header[i], header[i+1])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	c, res, err := websocket.Dial(ctx, e.web.URL+portforward.TunnelPath, &websocket.DialOptions{Host: appHost, HTTPHeader: h, Subprotocols: []string{portforward.TunnelProtocol}})
	status := 0
	if res != nil {
		status = res.StatusCode
	}
	return c, status, err
}

func tokenOf(f created) string { return strings.Trim(strings.TrimPrefix(f.path, "/_pf/"), "/") }

func TestTunnelCarriesTCPAndEndsWithTheSession(t *testing.T) {
	e := newPFEnv(t, false)
	f := e.start(t, tcpPod)
	token := tokenOf(f)
	if !f.TCP {
		t.Fatalf("answer %+v", f)
	}
	if got := lastAudit(t, e.rec); got != "alice port_forward success v1/pods default web-0 op=start id="+f.ID+" port=8080 proto=tcp"+" cluster=default" {
		t.Fatalf("audit %q", got)
	}
	// The link of a tunnel shows nothing of the pod in a browser.
	if res, body := e.get(t, appHost, f.path); res.StatusCode != 404 || strings.Contains(body, "hello from the pod") {
		t.Fatalf("browser: %d %q", res.StatusCode, body)
	}
	if res, _ := e.get(t, appHost, portforward.TunnelPath, "Authorization", "Bearer "+token); res.StatusCode != 204 {
		t.Fatalf("probe: %d", res.StatusCode)
	}
	if e.cluster.streams() != 0 {
		t.Fatal("a probe opened a stream")
	}

	c, _, err := e.dialTunnel(t, token)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if err := c.Write(ctx, websocket.MessageBinary, []byte("GET / HTTP/1.1\r\nHost: x\r\n\r\n")); err != nil {
		t.Fatal(err)
	}
	var got string
	for !strings.Contains(got, "hello from the pod</h1>") {
		_, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("read after %q: %v", got, err)
		}
		got += string(b)
	}
	// The stream is opened with the user's identity.
	e.cluster.set(func() {
		if len(e.cluster.streamGroups) != 1 || e.cluster.streamGroups[0] != "k9w:editor" {
			t.Errorf("groups %q", e.cluster.streamGroups)
		}
	})

	// A logout cuts the open connection and refuses new ones.
	e.auth.end("s1", &AuthError{Status: 401, Code: "unauthenticated"})
	e.s.pf.Sweep(context.Background())
	var ce websocket.CloseError
	for {
		if _, _, err = c.Read(ctx); err != nil {
			break
		}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &ce) && ce.Code != portforward.TunnelEnded {
		t.Fatalf("end: %v", err)
	}
	if _, status, err := e.dialTunnel(t, token); err == nil || status != 404 {
		t.Fatalf("after logout: %d %v", status, err)
	}
	stopped := lastAudit(t, e.rec)
	if !strings.Contains(stopped, "op=stop id="+f.ID+" end=logout") && !strings.Contains(stopped, "end=session-ended") {
		t.Fatalf("audit %q", stopped)
	}
	if !strings.HasSuffix(stopped, "proto=tcp cluster=default") || strings.Contains(stopped, "in=0 ") {
		t.Fatalf("audit %q", stopped)
	}
	e.web.Close()
	for _, secret := range []string{token, "hello from the pod"} {
		if strings.Contains(e.logs.String(), secret) {
			t.Errorf("the log holds %q", secret)
		}
	}
}

func TestTunnelRefusals(t *testing.T) {
	e := newPFEnv(t, false)
	tcp, web := tokenOf(e.start(t, tcpPod)), tokenOf(e.start(t, webPod))
	for _, tt := range []struct {
		name, token string
		header      []string
		status      int
	}{
		{"no token", "", nil, 404},
		{"unknown token", strings.Repeat("a", 43), nil, 404},
		{"an HTTP forward", web, nil, 409},
		{"a browser", tcp, []string{"Origin", "http://127.0.0.1:8080"}, 403},
		{"the sandboxed page", tcp, []string{"Origin", "null"}, 403},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if c, status, err := e.dialTunnel(t, tt.token, tt.header...); err == nil || status != tt.status {
				if c != nil {
					c.CloseNow()
				}
				t.Fatalf("%d %v, want %d", status, err, tt.status)
			}
		})
	}
	if e.cluster.streams() != 0 {
		t.Fatal("a refused request opened a stream")
	}
	// RBAC taken away after the forward started: the API server refuses.
	e.cluster.set(func() { e.cluster.denyStream = true })
	if _, status, err := e.dialTunnel(t, tcp); err == nil || status != 404 {
		t.Fatalf("revoked: %d %v", status, err)
	}
	if got := lastAudit(t, e.rec); !strings.Contains(got, "end=access-revoked") {
		t.Fatalf("audit %q", got)
	}
}

func TestTunnelLimits(t *testing.T) {
	e := newPFEnv(t, false)
	token := tokenOf(e.start(t, tcpPod))
	var open []*websocket.Conn
	defer func() {
		for _, c := range open {
			c.CloseNow()
		}
	}()
	for i := 0; i < portforward.DefaultMaxConns; i++ {
		c, status, err := e.dialTunnel(t, token)
		if err != nil {
			t.Fatalf("connection %d: %d %v", i, status, err)
		}
		open = append(open, c)
	}
	if _, status, err := e.dialTunnel(t, token); err == nil || status != 503 {
		t.Fatalf("one too many: %d %v", status, err)
	}
	// The per-user limit counts both kinds together.
	for i := 1; i < portforward.DefaultMaxPerUser; i++ {
		e.start(t, webPod)
	}
	if w := e.do("POST", "/api/portforward", tcpPod, true); w.Code != 429 {
		t.Fatalf("limit: %d %s", w.Code, w.Body)
	}
	_ = io.Discard
}
