// The raw TCP tunnel of a forward, for `k9w port-forward`: a WebSocket at
// <base>/_pf/_tcp carries the bytes of one connection to the pod port, one
// binary message after another. The forward's token travels in the
// Authorization header, not in the path, so that proxies do not log it.
//
// Browsers are refused (they always send Origin on a WebSocket): the sandboxed
// pages of the HTTP proxy are untrusted and must not open tunnels.

package portforward

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
)

// TunnelPath is the path of the tunnel, below the base path. It is not a token
// (those have 43 characters).
const TunnelPath = Prefix + "_tcp"

// TunnelProtocol is the WebSocket subprotocol of the tunnel.
const TunnelProtocol = "k9w.tcp.v1"

// TunnelEnded is the close code of a tunnel whose forward ended; the reason of
// the close says why.
const TunnelEnded = websocket.StatusPolicyViolation

var tunnelPing = 30 * time.Second

// afterFunc is context.AfterFunc; tests replace it to hold the call back.
var afterFunc = context.AfterFunc

const tunnelReadLimit = 1 << 20

// serveTunnel answers TunnelPath. A GET without an upgrade only says whether
// the token is that of a live TCP forward (204), so that the client can fail
// before it listens.
func (m *Manager) serveTunnel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		answer(w, http.StatusMethodNotAllowed, "method not allowed\n")
		return
	}
	if len(r.Header.Values("Origin")) > 0 {
		answer(w, http.StatusForbidden, "The tunnel is for the k9w command line, not for browsers.\n")
		return
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		answer(w, http.StatusNotFound, goneText)
		return
	}
	f, ok := m.open(w, r, token)
	if !ok {
		return
	}
	if !f.spec.Target.TCP {
		answer(w, http.StatusConflict, "This port forward serves HTTP in the browser. Start one of type TCP.\n")
		return
	}
	if !isWebSocket(r.Header) {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	select {
	case f.slots <- struct{}{}:
	default:
		w.Header().Set("Retry-After", "5")
		answer(w, http.StatusServiceUnavailable, "Too many connections through this port forward at once.\n")
		return
	}
	defer func() { <-f.slots }()
	f.touch()

	// Dialed before the upgrade, so that a failure is an HTTP status.
	pod, err := f.dial(r.Context(), "", "")
	if err != nil {
		var ended *Ended
		if errors.As(err, &ended) {
			m.end(f, ended.Reason)
			answer(w, http.StatusNotFound, goneText)
			return
		}
		if context.Cause(f.ctx) != nil {
			answer(w, http.StatusNotFound, goneText)
			return
		}
		m.o.Logger.Debug("port forward tunnel failed", "id", f.id)
		answer(w, http.StatusBadGateway, "Cannot connect to the port of the pod.\n")
		return
	}
	defer pod.Close()

	// No Origin was sent, so there is nothing for Accept to compare.
	c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{TunnelProtocol}})
	if err != nil {
		return
	}
	defer c.CloseNow()
	if c.Subprotocol() != TunnelProtocol {
		_ = c.Close(websocket.StatusProtocolError, "unknown protocol")
		return
	}
	pipeTunnel(f, c, pod)
}

// open finds the live forward of token and checks that it may serve now. It
// writes the answer when it may not.
func (m *Manager) open(w http.ResponseWriter, r *http.Request, token string) (*forward, bool) {
	f, err := m.lookup(r.Context(), token)
	if err != nil {
		m.o.Logger.Warn("port forward check failed", "err", err)
		answer(w, http.StatusServiceUnavailable, uncheckedText)
		return nil, false
	}
	if f == nil {
		answer(w, http.StatusNotFound, goneText)
		return nil, false
	}
	if err := m.admit(r.Context(), f); err != nil {
		var ended *Ended
		if errors.As(err, &ended) {
			answer(w, http.StatusNotFound, goneText)
			return nil, false
		}
		m.o.Logger.Warn("port forward check failed", "id", f.id, "err", err)
		answer(w, http.StatusServiceUnavailable, uncheckedText)
		return nil, false
	}
	return f, true
}

// pipeTunnel copies between the client and the pod until one side closes or
// the forward ends. The end of the forward cuts both.
func pipeTunnel(f *forward, c *websocket.Conn, pod io.ReadWriteCloser) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.SetReadLimit(tunnelReadLimit)
	client := websocket.NetConn(ctx, c, websocket.MessageBinary)
	c.SetReadLimit(tunnelReadLimit) // NetConn lifts it

	endTunnel := func() {
		reason := "port forward ended"
		var ended *Ended
		if errors.As(context.Cause(f.ctx), &ended) {
			reason += ": " + ended.Reason
		}
		_ = c.Close(TunnelEnded, reason)
	}
	endSent := make(chan struct{})
	stop := afterFunc(f.ctx, func() {
		defer close(endSent)
		endTunnel()
	})
	defer stop()

	done := make(chan struct{}, 2)
	go func() {
		_, _ = io.Copy(pod, client)
		done <- struct{}{}
	}()
	go func() {
		_, _ = io.Copy(client, pod)
		done <- struct{}{}
	}()
	// A client that vanished without closing is noticed by the missing pong.
	t := time.NewTicker(tunnelPing)
	defer t.Stop()
	for {
		select {
		case <-done:
			switch {
			case context.Cause(f.ctx) == nil:
				_ = c.Close(websocket.StatusNormalClosure, "closed")
			case stop():
				// The end of the forward closed the pod side before the
				// AfterFunc ran: the client must still learn why.
				endTunnel()
			default:
				<-endSent // the caller's CloseNow must not cut it short
			}
			return
		case <-t.C:
			pctx, pcancel := context.WithTimeout(ctx, tunnelPing)
			err := c.Ping(pctx)
			pcancel()
			if err != nil {
				return
			}
		}
	}
}
