package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/ws"
	"k8s.io/client-go/rest"
)

// TestSlowAPIServerIsolation proves that a hanging Kubernetes API server never
// freezes k9w as a whole:
//   - /api/me and unrelated endpoints (/api/session, /api/clusters, static /)
//     answer in well under 1s while resource requests hang;
//   - a hung resource request returns HTTP 504 with code "apiserver_timeout"
//     within the configured APITimeout;
//   - cancelling the HTTP request cancels the in-flight apiserver call;
//   - an unreachable apiserver returns HTTP 503 with code "apiserver_unavailable".
func TestSlowAPIServerIsolation(t *testing.T) {
	release := make(chan struct{})
	var (
		nsStarted  = make(chan struct{}, 4)
		nsCanceled = make(chan struct{}, 4)
	)
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/namespaces":
			select {
			case nsStarted <- struct{}{}:
			default:
			}
			select {
			case <-release:
			case <-r.Context().Done():
				select {
				case nsCanceled <- struct{}{}:
				default:
				}
			}
			return
		default:
			// /version, /api, /apis, etc. also hang until the test ends.
			select {
			case <-release:
			case <-r.Context().Done():
			}
		}
	}))
	t.Cleanup(func() {
		close(release)
		api.Close()
	})

	cfg, err := config.Load([]string{"--dev-kubeconfig"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: api.URL})
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	t.Cleanup(hub.Close)
	auth, err := NewDevAuth()
	if err != nil {
		t.Fatal(err)
	}

	const shortTimeout = 250 * time.Millisecond
	fsys := fstest.MapFS{
		"index.html": {Data: []byte("<!doctype html><title>k9w</title>")},
	}
	s, err := New(Options{
		Config:     cfg,
		Kube:       f,
		Auth:       auth,
		Hub:        hub,
		Static:     fsys,
		Built:      true,
		APITimeout: shortTimeout,
	})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Start a hanging resource list in the background.
	type resp struct {
		code int
		body string
		dur  time.Duration
	}
	hungDone := make(chan resp, 1)
	go func() {
		start := time.Now()
		w := do(s, "GET", "/api/namespaces", "127.0.0.1:8080")
		hungDone <- resp{code: w.Code, body: w.Body.String(), dur: time.Since(start)}
	}()

	select {
	case <-nsStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("hanging /api/namespaces request never reached fake apiserver")
	}

	// 2. While the list hangs, /api/me and unrelated endpoints must answer fast (< 1s).
	for _, path := range []string{"/api/me", "/api/me", "/api/session", "/api/clusters", "/"} {
		start := time.Now()
		w := do(s, "GET", path, "127.0.0.1:8080")
		dur := time.Since(start)
		if w.Code != http.StatusOK {
			t.Fatalf("GET %s while apiserver hung: status=%d body=%s", path, w.Code, w.Body.String())
		}
		if dur >= time.Second {
			t.Fatalf("GET %s took %v while apiserver hung (want < 1s)", path, dur)
		}
	}

	// 3. The hung list must time out with 504 apiserver_timeout within the short timeout.
	select {
	case r := <-hungDone:
		if r.code != http.StatusGatewayTimeout {
			t.Fatalf("hung /api/namespaces: status=%d want 504 body=%s", r.code, r.body)
		}
		var env struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(r.body), &env); err != nil {
			t.Fatalf("invalid error JSON %q: %v", r.body, err)
		}
		if env.Error.Code != "apiserver_timeout" {
			t.Fatalf("error code = %q, want apiserver_timeout (body=%s)", env.Error.Code, r.body)
		}
		if r.dur > 2*time.Second {
			t.Fatalf("hung /api/namespaces took %v, expected near %v", r.dur, shortTimeout)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("hung /api/namespaces did not time out")
	}

	select {
	case <-nsCanceled:
	case <-time.After(time.Second):
		t.Fatal("apiserver /api/v1/namespaces handler did not observe cancellation on timeout")
	}

	// 4. Cancelling the incoming HTTP request must immediately cancel the apiserver call.
	reqCtx, cancel := context.WithCancel(context.Background())
	req := httptest.NewRequest(http.MethodGet, "/api/namespaces", nil).WithContext(reqCtx)
	req.Host = "127.0.0.1:8080"
	cancelDone := make(chan struct{})
	go func() {
		defer close(cancelDone)
		s.Handler().ServeHTTP(httptest.NewRecorder(), req)
	}()
	select {
	case <-nsStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("second /api/namespaces request never reached fake apiserver")
	}
	cancel()
	select {
	case <-nsCanceled:
	case <-time.After(time.Second):
		t.Fatal("cancelling HTTP request did not cancel in-flight apiserver call")
	}
	select {
	case <-cancelDone:
	case <-time.After(time.Second):
		t.Fatal("HTTP handler did not exit after request cancellation")
	}

	// 5. Unreachable apiserver returns 503 apiserver_unavailable.
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	deadURL := dead.URL
	dead.Close()
	sDead := newTestServer(t, nil, deadURL)
	w := do(sDead, "GET", "/api/namespaces", "127.0.0.1:8080")
	if w.Code != http.StatusServiceUnavailable || errorCode(t, w) != "apiserver_unavailable" {
		t.Fatalf("unreachable apiserver: status=%d body=%s", w.Code, w.Body.String())
	}
}

// TestDiscoveryNoLockOverNetwork proves that concurrent Client.Resources calls
// share one in-flight request without holding a mutex across I/O, and that a
// cancelled caller unblocks immediately while another caller stays waiting.
func TestDiscoveryNoLockOverNetwork(t *testing.T) {
	release := make(chan struct{})
	var hits atomic.Int32
	started := make(chan struct{}, 2)
	canceled := make(chan struct{}, 2)

	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		select {
		case <-release:
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[]}`)
		case <-r.Context().Done():
			select {
			case canceled <- struct{}{}:
			default:
			}
		}
	}))
	t.Cleanup(func() {
		close(release)
		api.Close()
	})

	f := kube.NewDevFactoryForConfig(&rest.Config{Host: api.URL})
	c, err := f.For(kube.DevIdentity())
	if err != nil {
		t.Fatal(err)
	}

	ctxA, cancelA := context.WithCancel(context.Background())
	ctxB, cancelB := context.WithCancel(context.Background())
	defer cancelB()

	errA := make(chan error, 1)
	errB := make(chan error, 1)
	go func() { _, err := c.Resources(ctxA); errA <- err }()
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("discovery never started")
	}
	go func() { _, err := c.Resources(ctxB); errB <- err }()
	time.Sleep(25 * time.Millisecond)

	// Cancelling caller A must return immediately even though B is still waiting.
	cancelA()
	select {
	case err := <-errA:
		if err == nil {
			t.Fatal("expected cancellation error for caller A")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("caller A blocked on discovery lock after cancellation")
	}

	// Only one upstream request was issued (singleflight).
	if got := hits.Load(); got != 1 {
		t.Fatalf("discovery upstream requests = %d, want 1", got)
	}

	// Cancelling the last waiter B cancels the in-flight upstream request.
	cancelB()
	select {
	case <-errB:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("caller B did not unblock on cancellation")
	}
	select {
	case <-canceled:
	case <-time.After(time.Second):
		t.Fatal("upstream discovery request was not canceled when last waiter left")
	}
}
