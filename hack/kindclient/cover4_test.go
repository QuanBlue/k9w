package main

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
)

// A socket that is gone before the subscription is written fails listPods
// with the write error.
func TestListPodsWriteError(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_, _, _ = c.Read(r.Context())
	}))
	defer srv.Close()
	old := wsDial
	wsDial = func(ctx context.Context, u string, o *websocket.DialOptions) (*websocket.Conn, *http.Response, error) {
		c, resp, err := old(ctx, u, o)
		if err == nil {
			_ = c.CloseNow()
		}
		return c, resp, err
	}
	t.Cleanup(func() { wsDial = old })
	c := &client{base: srv.URL, origin: srv.URL, hc: srv.Client(), sum: &summary{}}
	if _, err := c.listPods(context.Background(), "", "kube-system"); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("err = %v", err)
	}
}
