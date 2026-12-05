package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// fakeAPI is a cluster that accepts everything and has no pods; failMetrics
// makes metrics-server fail.
func fakeAPI(t *testing.T, failMetrics *atomic.Bool) string {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/apis/metrics.k8s.io/v1beta1/pods" && failMetrics != nil && failMetrics.Load():
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{}`)
		case r.URL.Path == "/apis/metrics.k8s.io/v1beta1/pods":
			_, _ = io.WriteString(w, `{"items":[{"containers":[]}]}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods"):
			_, _ = io.WriteString(w, `{"kind":"PodList","apiVersion":"v1","items":[]}`)
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(srv.Close)
	return writeKubeconfig(t, srv.URL)
}

// fastScenario makes the waits of a scenario short and pause return at once
// (failing with ctx's error once it ends) unless hook answers for d.
func fastScenario(t *testing.T, hook func(ctx context.Context, d time.Duration) (error, bool)) {
	t.Helper()
	oLT, oW, oPE, oIP, oPW, oPM, oKeep, oPause := loadTimeout, warmup, probeEvery, idlePause, postWindowPause, probeTailMargin, churnKeepSeconds, pause
	loadTimeout, probeEvery, probeTailMargin, churnKeepSeconds = time.Hour, 5*time.Millisecond, 0, 0
	// Distinct durations, so that hook can tell the pauses apart.
	idlePause, warmup, postWindowPause = time.Millisecond, 2*time.Millisecond, 3*time.Millisecond
	pause = func(ctx context.Context, d time.Duration) error {
		if hook != nil {
			if err, ok := hook(ctx, d); ok {
				return err
			}
		}
		return ctx.Err()
	}
	t.Cleanup(func() {
		loadTimeout, warmup, probeEvery, idlePause, postWindowPause, probeTailMargin, churnKeepSeconds, pause = oLT, oW, oPE, oIP, oPW, oPM, oKeep, oPause
	})
}

func scenarioOptions(t *testing.T, kc string, env map[string]string) options {
	t.Helper()
	dir := t.TempDir()
	audit := filepath.Join(dir, "audit.log")
	if err := os.WriteFile(audit, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	return options{kubeconfig: kc, k9w: writeHelperScript(t, env), port: freePort(t), audit: audit,
		out: filepath.Join(dir, "out.json"), logs: dir, duration: 10 * time.Millisecond}
}

func newTestCluster(t *testing.T, kc string) *cluster {
	t.Helper()
	cl, err := newCluster(kc)
	if err != nil {
		t.Fatal(err)
	}
	return cl
}

var small = preset{Name: "small", Nodes: 1, Pods: 1, Namespaces: 1, ChurnRate: 50}

// Each pause of the measurement that fails ends the scenario with its error,
// and what was measured so far comes back.
func TestScenarioPauseErrors(t *testing.T) {
	kc := fakeAPI(t, nil)
	cl := newTestCluster(t, kc)
	stop := errors.New("stop here")
	for _, at := range []string{"window", "post-window"} {
		t.Run(at, func(t *testing.T) {
			o := scenarioOptions(t, kc, nil)
			o.duration = 4 * time.Millisecond
			var want time.Duration
			fastScenario(t, func(_ context.Context, d time.Duration) (error, bool) { return stop, d == want })
			want = map[string]time.Duration{"window": o.duration, "post-window": postWindowPause}[at]
			sc, err := runScenario(context.Background(), o, cl, small, 1)
			if !errors.Is(err, stop) || sc == nil || sc.Viewers != 1 {
				t.Fatalf("sc %+v, err %v", sc, err)
			}
		})
	}
}

// The audit log gone before the window is counted ends the scenario.
func TestScenarioAuditGoneAfterWindow(t *testing.T) {
	kc := fakeAPI(t, nil)
	cl := newTestCluster(t, kc)
	o := scenarioOptions(t, kc, nil)
	fastScenario(t, func(_ context.Context, d time.Duration) (error, bool) {
		if d == postWindowPause {
			return os.Remove(o.audit), true
		}
		return nil, false
	})
	sc, err := runScenario(context.Background(), o, cl, small, 1)
	if !errors.Is(err, os.ErrNotExist) || sc == nil {
		t.Fatalf("sc %+v, err %v", sc, err)
	}
}

// A run cancelled while the viewers connect stops waiting for them: they
// count as never loaded, and the next pause returns the cancellation.
func TestScenarioCancelWhileLoading(t *testing.T) {
	kc := fakeAPI(t, nil)
	cl := newTestCluster(t, kc)
	o := scenarioOptions(t, kc, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	fastScenario(t, func(_ context.Context, d time.Duration) (error, bool) {
		if d == idlePause {
			cancel() // after the idle pause: the viewers connect next
			return nil, true
		}
		return nil, false
	})
	start := time.Now()
	sc, err := runScenario(ctx, o, cl, small, 2)
	if !errors.Is(err, context.Canceled) || sc == nil || sc.NeverLoaded != 2 {
		t.Fatalf("sc %+v, err %v", sc, err)
	}
	if time.Since(start) > time.Minute {
		t.Fatal("waited for the load timeout")
	}
}

// Viewers that receive frames in the window give the share of diffs; a peak
// RSS that cannot be reset is a warning only.
func TestScenarioDiffShareAndPeakWarning(t *testing.T) {
	kc := fakeAPI(t, nil)
	cl := newTestCluster(t, kc)
	o := scenarioOptions(t, kc, map[string]string{"K9W_BENCH_STREAM": "1"})
	o.duration = 200 * time.Millisecond
	fastScenario(t, func(ctx context.Context, d time.Duration) (error, bool) {
		if d != o.duration {
			return nil, false
		}
		// The window: real time, for the stream to arrive.
		select {
		case <-time.After(d):
			return nil, true
		case <-ctx.Done():
			return ctx.Err(), true
		}
	})
	oldRefs := clearRefs
	clearRefs = filepath.Join(t.TempDir(), "missing", "%d")
	t.Cleanup(func() { clearRefs = oldRefs })
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	sc, err := runScenario(context.Background(), o, cl, small, 1)
	if err != nil {
		t.Fatal(err)
	}
	if sc.DiffShare <= 0 || sc.DiffShare > 1 {
		t.Fatalf("diff share %v", sc.DiffShare)
	}
	if !strings.Contains(logs.String(), "cannot reset the peak RSS") {
		t.Fatalf("logs: %s", logs.String())
	}
}

// A socket gone before the subscription is written ends the session.
func TestViewerWriteFailed(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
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
	v := newViewer("ws"+strings.TrimPrefix(srv.URL, "http"), nil)
	if got := v.session(context.Background()); got != "write failed" {
		t.Fatalf("session = %q", got)
	}
}

// fill cancelled while it hands out pods stops handing them out.
func TestFillCancelledWhileCreating(t *testing.T) {
	old := createJobs
	createJobs = 0 // nobody takes a pod: only the cancellation ends the wait
	t.Cleanup(func() { createJobs = old })
	cl := newTestCluster(t, fakeAPI(t, nil))
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	if err := cl.fill(ctx, small); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("err = %v", err)
	}
}

// A run goes on when metrics-server does not catch up, and fails when the
// result cannot be saved after the browser run.
func TestRunMetricsWarningAndBrowserSaveError(t *testing.T) {
	var failMetrics atomic.Bool
	failMetrics.Store(true)
	kc := fakeAPI(t, &failMetrics)
	oldWait, oldEvery, oldNode := metricsWait, waitMetricsInterval, nodeBin
	metricsWait, waitMetricsInterval = time.Millisecond, time.Millisecond
	t.Cleanup(func() { metricsWait, waitMetricsInterval, nodeBin = oldWait, oldEvery, oldNode })
	fastScenario(t, nil)
	o := scenarioOptions(t, kc, nil)
	// The browser run turns the result file into a directory.
	nodeBin = filepath.Join(t.TempDir(), "node.sh")
	script := fmt.Sprintf("#!/bin/sh\nrm -f %q && mkdir %q && echo '{\"fps\":60}'\n", o.out, o.out)
	if err := os.WriteFile(nodeBin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	var logs bytes.Buffer
	log.SetOutput(&logs)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	err := run([]string{"-kubeconfig", kc, "-k9w", o.k9w, "-port", fmt.Sprint(o.port), "-audit", o.audit, "-out", o.out,
		"-presets", "small", "-viewers", "1", "-duration", "10ms", "-browser", "scroll.mjs", "-browser-presets", "small"})
	if err == nil || !strings.Contains(err.Error(), "is a directory") {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(logs.String(), "warning: metrics-server reports") {
		t.Fatalf("logs: %s", logs.String())
	}
}
