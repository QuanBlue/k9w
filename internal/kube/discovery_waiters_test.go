package kube

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
)

// Callers share one discovery fetch; it is cancelled only when the last of
// them gives up.
func TestDiscoveryWaiters(t *testing.T) {
	started, cancelled := make(chan struct{}), make(chan struct{})
	c := c4Client(t, func(_ http.ResponseWriter, r *http.Request) {
		close(started)
		<-r.Context().Done()
		close(cancelled)
	})
	if _, _, cached := c.ScopeCached(GVR{Resource: "pods"}); cached {
		t.Fatal("cached before any fetch")
	}
	ctx1, cancel1 := context.WithCancel(context.Background())
	ctx2, cancel2 := context.WithCancel(context.Background())
	defer cancel1()
	defer cancel2()
	res := make(chan error, 2)
	get := func(ctx context.Context) { _, err := c.Resources(ctx); res <- err }
	go get(ctx1)
	<-started
	go get(ctx2)
	waiters := func() int {
		c.discMu.Lock()
		defer c.discMu.Unlock()
		if c.discCall == nil {
			return 0
		}
		return c.discCall.waiters
	}
	for waiters() != 2 {
		time.Sleep(time.Millisecond)
	}
	cancel1()
	if err := <-res; !errors.Is(err, context.Canceled) || waiters() != 1 {
		t.Fatalf("first: %v, %d waiters", err, waiters())
	}
	cancel2()
	if err := <-res; !errors.Is(err, context.Canceled) || waiters() != 0 {
		t.Fatalf("second: %v", err)
	}
	<-cancelled
}

func TestScopeCachedAnswersFromMemory(t *testing.T) {
	c := &Client{disc: []APIResource{{Resource: "nodes"}, {Resource: "pods", Namespaced: true}}}
	for res, want := range map[string][2]bool{"nodes": {false, true}, "pods": {true, true}, "missing": {false, false}} {
		namespaced, found, cached := c.ScopeCached(GVR{Resource: res})
		if !cached || namespaced != want[0] || found != want[1] {
			t.Errorf("%s: %v %v %v", res, namespaced, found, cached)
		}
	}
	if _, err := deadClient(t).Resources(noCtx); err == nil {
		t.Error("no context was accepted")
	}
}

func versionFactory(rt func(*http.Request) (*http.Response, error)) *Factory {
	f := NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	f.probeOnce.Do(func() {})
	f.dev = false
	f.probe, _ = newClient(&rest.Config{Host: "http://127.0.0.1:1"})
	f.probe.hc = &http.Client{Transport: rtFunc(rt)}
	return f
}

// A slow API server does not hold up /api/me: the version is empty until the
// shared fetch ends.
func TestServerVersionWhileTheServerIsSlow(t *testing.T) {
	release := make(chan struct{})
	f := versionFactory(func(r *http.Request) (*http.Response, error) {
		select {
		case <-release:
		case <-r.Context().Done():
			return nil, r.Context().Err()
		}
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(`{"gitVersion":"v9"}`))}, nil
	})
	ended, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := f.ServerVersion(ended); !errors.Is(err, context.Canceled) {
		t.Fatalf("%v", err)
	}
	if v := f.ServerVersionFast(ended); v != "" {
		t.Fatalf("cancelled caller got %q", v)
	}
	// The wait is over for a fetch that started long ago.
	f.verMu.Lock()
	call := f.verCall
	call.started = time.Now().Add(-time.Hour)
	f.verMu.Unlock()
	if v := f.ServerVersionFast(context.Background()); v != "" {
		t.Fatalf("%q", v)
	}
	close(release)
	<-call.done
	if v := f.ServerVersionFast(context.Background()); v != "v9" {
		t.Fatalf("%q", v)
	}
}

func TestServerVersionFastOutcomes(t *testing.T) {
	answer := func(body string) func(*http.Request) (*http.Response, error) {
		return func(*http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
		}
	}
	if v := versionFactory(answer(`{"gitVersion":"v1"}`)).ServerVersionFast(context.Background()); v != "v1" {
		t.Errorf("first fetch: %q", v)
	}
	bad := versionFactory(answer(`{`))
	if v := bad.ServerVersionFast(context.Background()); v != "" {
		t.Errorf("failed fetch: %q", v)
	}
	// A recent failure is not retried.
	if v := bad.ServerVersionFast(context.Background()); v != "" || bad.verCall != nil {
		t.Errorf("retried at once: %q", v)
	}
	// A fetch that already failed, found after the wait ran out.
	done := make(chan struct{})
	close(done)
	for _, tt := range []struct {
		err  error
		want string
	}{{errors.New("x"), ""}, {nil, "v2"}} {
		f := versionFactory(answer(`{}`))
		f.verCall = &verCall{done: done, started: time.Now().Add(-time.Hour), ver: "v2", err: tt.err}
		if v := f.ServerVersionFast(context.Background()); v != tt.want {
			t.Errorf("late %v: %q", tt.err, v)
		}
	}
	// A stale version is served while it is read again.
	stale := versionFactory(answer(`{"gitVersion":"v3"}`))
	stale.ver, stale.verAt = "v2", time.Now().Add(-time.Hour)
	stale.verCall = &verCall{done: done}
	if v := stale.ServerVersionFast(context.Background()); v != "v2" {
		t.Errorf("stale: %q", v)
	}
}
