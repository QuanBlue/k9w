package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
)

// An open socket whose role on its cluster was lowered in the access table
// ends at the next check, even with a WSRecheck hook (production always sets
// one). Before the change, the same check keeps it open.
func TestWebSocketEndsWhenAccessRoleIsLowered(t *testing.T) {
	e := newScopeEnvWith(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}, nil, func(o *Options) {
		o.WSRecheck = func(*http.Request) error { return nil } // the session stays valid
		o.WSRecheckFresh = time.Nanosecond
	})
	if _, err := e.reg.SetAccess(context.Background(), "prod", []clusters.AccessEntry{nsEntry("user", "alice", "editor")}); err != nil {
		t.Fatal(err)
	}
	web := httptest.NewServer(e.s.Handler())
	t.Cleanup(web.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, web.URL+"/ws?cluster=prod", &websocket.DialOptions{
		Host: "127.0.0.1:8080", HTTPHeader: http.Header{"Origin": {"http://127.0.0.1:8080"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := conn.Write(ctx, websocket.MessageText, []byte(`{"op":"sub","id":"s1","gvr":"v1/pods","ns":""}`)); err != nil {
		t.Fatal(err)
	}
	reads := make(chan error, 1)
	go func() {
		for {
			if _, _, err := conn.Read(ctx); err != nil {
				reads <- err
				return
			}
		}
	}()

	// A check with the same role passes.
	e.s.RecheckCluster("prod")
	select {
	case err := <-reads:
		t.Fatalf("a check with an unchanged role ended the socket: %v", err)
	case <-time.After(300 * time.Millisecond):
	}

	// Editor to viewer: the identity of the socket is no longer the current one.
	if _, err := e.reg.SetAccess(context.Background(), "prod", []clusters.AccessEntry{nsEntry("user", "alice", "viewer")}); err != nil {
		t.Fatal(err)
	}
	e.s.RecheckCluster("prod")
	select {
	case err := <-reads:
		var ce websocket.CloseError
		if !errors.As(err, &ce) || ce.Code != websocket.StatusPolicyViolation {
			t.Fatalf("the socket did not end as a policy violation: %v", err)
		}
	case <-ctx.Done():
		t.Fatal("the socket kept the lowered role")
	}
	// And the check itself names why.
	r := httptest.NewRequest("GET", "/ws?cluster=prod", nil)
	r = r.WithContext(context.WithValue(r.Context(), identityKey{}, "stale"))
	if err := e.s.recheck(r); err == nil || err.Error() != "identity changed" {
		t.Fatalf("recheck: %v", err)
	}
}
