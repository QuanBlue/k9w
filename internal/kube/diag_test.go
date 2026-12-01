package kube

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

func diagClient(t *testing.T, h http.HandlerFunc) *Client {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c, err := NewDevFactoryForConfig(&rest.Config{Host: srv.URL}).For(DevIdentity())
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRequestStats(t *testing.T) {
	c := diagClient(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/boom":
			w.WriteHeader(http.StatusInternalServerError)
		case "/api/v1/nope":
			w.WriteHeader(http.StatusForbidden) // the user's own mistake, not the server's
		default:
			time.Sleep(5 * time.Millisecond)
			_, _ = w.Write([]byte(`{"items":[]}`))
		}
	})
	ctx := context.Background()
	for i := 0; i < 8; i++ {
		if _, err := c.ListPage(ctx, GVR{Version: "v1", Resource: "pods"}, "", Selectors{}, 10, ""); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = c.ListPage(ctx, GVR{Version: "v1", Resource: "boom"}, "", Selectors{}, 10, "")
	_, _ = c.ListPage(ctx, GVR{Version: "v1", Resource: "nope"}, "", Selectors{}, 10, "")
	st := c.RequestStats()
	if st.N != 10 || st.Errors != 1 {
		t.Errorf("%+v", st)
	}
	if st.P50 < 5*time.Millisecond || st.P95 < st.P50 {
		t.Errorf("latency %+v", st)
	}

	// A request the caller cancelled is not the API server's failure.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	_, _ = c.ListPage(cctx, GVR{Version: "v1", Resource: "pods"}, "", Selectors{}, 10, "")
	if got := c.RequestStats(); got.N != 10 {
		t.Errorf("cancelled request counted: %+v", got)
	}
}

func TestRequestStatsWindowAndRing(t *testing.T) {
	var l reqLog
	old := time.Now().Add(-reqWindow - time.Minute)
	l.record(old, &http.Response{StatusCode: 200}, nil, context.Background())
	for i := 0; i < reqRing+50; i++ {
		l.record(time.Now(), &http.Response{StatusCode: 200}, nil, context.Background())
	}
	if st := l.stats(time.Now()); st.N != reqRing {
		t.Errorf("ring keeps the latest %d: %+v", reqRing, st)
	}
	var l3 reqLog
	l3.record(old, &http.Response{StatusCode: 200}, nil, context.Background())
	if st := l3.stats(time.Now()); st.N != 0 {
		t.Errorf("older than the window: %+v", st)
	}
}

func TestHealthText(t *testing.T) {
	c := diagClient(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/readyz" && r.URL.RawQuery == "verbose" {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte("[+]ping ok\n[-]etcd failed: reason withheld\n"))
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})
	code, body, err := c.HealthText(context.Background(), "readyz")
	if err != nil || code != 500 || !strings.Contains(body, "[-]etcd") {
		t.Errorf("%d %q %v", code, body, err)
	}
	if code, _, err := c.HealthText(context.Background(), "livez"); err != nil || code != 403 {
		t.Errorf("%d %v", code, err)
	}
	if st := c.RequestStats(); st.N != 2 || st.Errors != 1 {
		t.Errorf("%+v", st)
	}
}
