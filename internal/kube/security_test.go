package kube

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

func TestParseGVRRefusesPathVerbs(t *testing.T) {
	for _, s := range []string{"v1/watch", "v1/proxy", "_/v1/watch", "apps/v1/watch", "apps/v1/proxy"} {
		if g, err := ParseGVR(s); err == nil {
			t.Errorf("%q accepted as %v", s, g)
		}
	}
}

func clientFor(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestGetObjectRefusesAnotherObject(t *testing.T) {
	for _, body := range []string{
		`{"type":"ADDED","object":{"kind":"Secret","metadata":{"name":"db"},"data":{"pw":"eA=="}}}`,
		`{"kind":"Secret","metadata":{"name":"other","namespace":"default"}}`,
		`{"kind":"Secret","metadata":{"name":"db","namespace":"elsewhere"}}`,
	} {
		c := clientFor(t, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, body) })
		obj, err := c.GetObject(context.Background(), GVR{Version: "v1", Resource: "secrets"}, "default", "db")
		if se, ok := AsStatus(err); !ok || se.Reason != "UnexpectedObject" || obj != nil {
			t.Errorf("%s: %v %v", body, obj, err)
		}
	}
}

func TestRetryAfterAndUnsentWrite(t *testing.T) {
	c := clientFor(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "7")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	pod := GVR{Version: "v1", Resource: "pods"}
	err := c.Delete(context.Background(), pod, "default", "a", nil, "")
	if se, ok := AsStatus(err); !ok || se.RetryAfter != 7*time.Second {
		t.Fatalf("%v", err)
	}
	// A request that never left is a plain failure, not an unknown outcome.
	c, err = newClient(&rest.Config{Host: "http://127.0.0.1:1"})
	if err != nil {
		t.Fatal(err)
	}
	err = c.Delete(context.Background(), pod, "default", "a", nil, "")
	if err == nil || errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("%v", err)
	}
}
