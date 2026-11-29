package kube

import (
	"errors"
	"net/http"
)

// ErrReadOnly is returned by a read-only client for anything but a read.
var ErrReadOnly = errors.New("kube: this client is read-only")

// ReadOnly returns a client with the same identity as c that can only read:
// its transport refuses every request whose method is not GET, before the
// request leaves the process, and it cannot open a shell. The assistant
// (internal/ai) is given such a client and nothing else, so no code path in
// it, and nothing a model says, can change the cluster.
//
// The guard is the outermost transport, so the impersonation guard still
// checks each request that passes.
func (c *Client) ReadOnly() *Client {
	hc := *c.hc
	hc.Transport = &readOnlyGuard{next: c.hc.Transport}
	return &Client{hc: &hc, base: c.base, cfg: nil, readOnly: true, discTTL: c.discTTL}
}

// IsReadOnly reports whether c was made by ReadOnly.
func (c *Client) IsReadOnly() bool { return c.readOnly }

type readOnlyGuard struct{ next http.RoundTripper }

func (g *readOnlyGuard) RoundTrip(req *http.Request) (*http.Response, error) {
	// HEAD is not used by the client and stays refused: one allowed method is
	// easier to reason about than two.
	if req.Method != http.MethodGet || req.Header.Get("Upgrade") != "" {
		if req.Body != nil {
			_ = req.Body.Close()
		}
		return nil, ErrReadOnly
	}
	next := g.next
	if next == nil {
		next = http.DefaultTransport
	}
	return next.RoundTrip(req)
}
