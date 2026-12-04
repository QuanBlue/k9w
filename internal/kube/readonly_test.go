package kube

import (
	"context"
	"errors"
	"net/http"
	"sync"
	"testing"
	"time"
)

// A read-only client reads like the client it came from, and nothing that
// writes reaches the server.
func TestReadOnlyClientRefusesEverythingButGET(t *testing.T) {
	var mu sync.Mutex
	var methods []string
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		methods = append(methods, r.Method)
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"kind":"ConfigMap","apiVersion":"v1","metadata":{"name":"a","namespace":"d"}}`))
	}))
	ro := c.ReadOnly()
	if !ro.IsReadOnly() || c.IsReadOnly() {
		t.Fatal("IsReadOnly: want true for the copy, false for the original")
	}
	ctx := context.Background()
	cm := GVR{Version: "v1", Resource: "configmaps"}
	deploy := GVR{Group: "apps", Version: "v1", Resource: "deployments"}

	if _, err := ro.GetObject(ctx, cm, "d", "a"); err != nil {
		t.Fatalf("read through a read-only client: %v", err)
	}
	writes := map[string]func() error{
		"apply": func() error {
			_, err := ro.Apply(ctx, cm, "d", "a", []byte(`{"kind":"ConfigMap","apiVersion":"v1","metadata":{"name":"a"}}`), false)
			return err
		},
		"delete":  func() error { return ro.Delete(ctx, cm, "d", "a", nil, "") },
		"scale":   func() error { _, err := ro.Scale(ctx, deploy, "d", "a", 3); return err },
		"restart": func() error { return ro.Restart(ctx, deploy, "d", "a", time.Now()) },
		"exec": func() error {
			_, err := ro.Exec(ctx, "d", "a", ExecOptions{Command: []string{"sh"}})
			return err
		},
	}
	for name, do := range writes {
		if err := do(); !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s through a read-only client: err = %v, want ErrReadOnly", name, err)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	for _, m := range methods {
		if m != http.MethodGet {
			t.Errorf("the server saw a %s request", m)
		}
	}
	if len(methods) != 1 {
		t.Errorf("the server saw %d requests, want exactly the one read", len(methods))
	}
}

// The guard also refuses a GET that asks for a protocol upgrade (exec over
// WebSocket is a GET).
func TestReadOnlyGuardRefusesUpgrade(t *testing.T) {
	g := &readOnlyGuard{next: roundTripFunc(func(*http.Request) (*http.Response, error) {
		t.Fatal("request reached the next transport")
		return nil, nil
	})}
	for _, tc := range []struct{ method, upgrade string }{
		{http.MethodGet, "websocket"}, {http.MethodPost, ""}, {http.MethodPut, ""},
		{http.MethodPatch, ""}, {http.MethodDelete, ""}, {http.MethodHead, ""},
	} {
		req, _ := http.NewRequest(tc.method, "http://example.invalid/api", nil)
		if tc.upgrade != "" {
			req.Header.Set("Upgrade", tc.upgrade)
		}
		if _, err := g.RoundTrip(req); !errors.Is(err, ErrReadOnly) {
			t.Errorf("%s upgrade=%q: err = %v, want ErrReadOnly", tc.method, tc.upgrade, err)
		}
	}
}
