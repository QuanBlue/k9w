package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/pquerna/otp/totp"
)

const testTOTPSecret = "JBSWY3DPEHPK3PXP"

// TestHelperProcess acts as a fake k9w binary or fake node binary when invoked
// via a small wrapper script in t.TempDir().
func TestHelperProcess(t *testing.T) {
	if os.Getenv("K9W_BENCH_HELPER") != "1" {
		return
	}
	// Strip everything up to "--".
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if len(args) == 0 {
		os.Exit(1)
	}

	mode := os.Getenv("K9W_BENCH_HELPER_MODE")
	if mode == "node-ok" {
		fmt.Println(`{"fps":60,"frames":120}`)
		os.Exit(0)
	}
	if mode == "node-bad-json" {
		fmt.Println(`not-json`)
		os.Exit(0)
	}
	if mode == "node-fail" {
		os.Exit(2)
	}

	switch args[0] {
	case "version":
		fmt.Println("k9w-test-v0.0.1")
		os.Exit(0)
	case "user":
		if os.Getenv("K9W_BENCH_USER_ADD_FAIL") == "1" {
			fmt.Fprintln(os.Stderr, "user add failed")
			os.Exit(1)
		}
		os.Exit(0)
	case "cluster":
		if os.Getenv("K9W_BENCH_CLUSTER_ACCESS_FAIL") == "1" {
			fmt.Fprintln(os.Stderr, "cluster access failed")
			os.Exit(1)
		}
		os.Exit(0)
	case "serve":
		var listen string
		for i := 1; i < len(args); i++ {
			if args[i] == "--listen" && i+1 < len(args) {
				listen = args[i+1]
				i++
			}
		}
		if mode == "ignore-term" {
			signal.Ignore(syscall.SIGTERM)
		}
		if mode == "never-healthy" {
			time.Sleep(30 * time.Second)
			os.Exit(0)
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "ok")
		})
		mux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
			if os.Getenv("K9W_BENCH_LOGIN_FAIL") == "1" {
				http.Error(w, "denied", http.StatusUnauthorized)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "k9w_sess", Value: "tok1"})
			_, _ = io.WriteString(w, `{"next":"enroll_totp"}`)
		})
		mux.HandleFunc("/api/auth/totp/enroll", func(w http.ResponseWriter, r *http.Request) {
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["code"] == "" {
				_, _ = io.WriteString(w, `{"secret":"`+testTOTPSecret+`"}`)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "k9w_sess", Value: "tok2"})
			_, _ = io.WriteString(w, `{}`)
		})
		mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer c.CloseNow()
			_, _, err = c.Read(r.Context())
			if err != nil {
				return
			}
			if os.Getenv("K9W_BENCH_NEVER_LOAD") == "1" {
				<-r.Context().Done()
				return
			}
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"t":"rows","rows":[{"uid":"1"},{"uid":"2"}]}`))
			if os.Getenv("K9W_BENCH_SEND_DIFF") == "1" {
				// Emit a diff matching probe 0 so latency is recorded.
				_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"t":"diff","add":[{"name":"bench-probe-small-2-0"}]}`))
			}
			if os.Getenv("K9W_BENCH_STREAM") == "1" {
				// A steady stream of diffs, so that a measurement window sees bytes.
				t := time.NewTicker(time.Millisecond)
				defer t.Stop()
				for {
					select {
					case <-t.C:
						if c.Write(r.Context(), websocket.MessageText, []byte(`{"t":"diff","add":[{"name":"x"}]}`)) != nil {
							return
						}
					case <-r.Context().Done():
						return
					}
				}
			}
			if os.Getenv("K9W_BENCH_DROP_ONCE") == "1" {
				_ = c.Close(websocket.StatusGoingAway, "drop")
				return
			}
			<-r.Context().Done()
		})
		ln, err := net.Listen("tcp", listen)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		srv := &http.Server{Handler: mux}
		sigCh := make(chan os.Signal, 1)
		if mode != "ignore-term" {
			signal.Notify(sigCh, syscall.SIGTERM, os.Interrupt)
		}
		go func() {
			<-sigCh
			_ = srv.Close()
		}()
		fmt.Fprintln(os.Stderr, "dropping slow websocket client")
		_ = srv.Serve(ln)
		os.Exit(0)
	}
	os.Exit(1)
}

func writeHelperScript(t *testing.T, env map[string]string) string {
	t.Helper()
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	var lines []string
	lines = append(lines, "#!/bin/sh")
	lines = append(lines, "export K9W_BENCH_HELPER=1")
	for k, v := range env {
		lines = append(lines, fmt.Sprintf("export %s=%q", k, v))
	}
	lines = append(lines, fmt.Sprintf("exec %q -test.run=^TestHelperProcess$ -- \"$@\"", bin))
	p := filepath.Join(t.TempDir(), "helper.sh")
	if err := os.WriteFile(p, []byte(strings.Join(lines, "\n")+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func freePort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return port
}

func writeKubeconfig(t *testing.T, serverURL string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "kc.yaml")
	data := "apiVersion: v1\nkind: Config\nclusters:\n- name: c\n  cluster:\n    server: " + serverURL + "\ncontexts:\n- name: c\n  context:\n    cluster: c\n    user: u\ncurrent-context: c\nusers:\n- name: u\n  user: {}\n"
	if err := os.WriteFile(p, []byte(data), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, errors.New("boom") }

func TestAuditErrorPaths(t *testing.T) {
	now := time.Now()
	if _, err := countAudit(errReader{}, now, now.Add(time.Second)); err == nil {
		t.Fatal("expected read error")
	}
	p := filepath.Join(t.TempDir(), "a.log")
	_ = os.WriteFile(p, []byte("{}\n"), 0o600)
	if _, err := auditSince(p, -1, now, now.Add(time.Second)); err == nil {
		t.Fatal("expected seek error for negative offset")
	}
}

func TestStatsLoadAvgError(t *testing.T) {
	orig := loadavgPath
	defer func() { loadavgPath = orig }()
	loadavgPath = filepath.Join(t.TempDir(), "nonexistent")
	if got := loadAvg(); got != "" {
		t.Fatalf("loadAvg = %q, want empty", got)
	}
}

func TestWriteJSONMkdirError(t *testing.T) {
	dir := t.TempDir()
	blocker := filepath.Join(dir, "file")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	if err := writeJSON(filepath.Join(blocker, "sub", "out.json"), map[string]int{"a": 1}); err == nil {
		t.Fatal("expected mkdir error")
	}
}

func TestMainEntry(t *testing.T) {
	origRun, origFatal := runFunc, fatalFunc
	defer func() { runFunc, fatalFunc = origRun, origFatal }()

	var gotFatal any
	runFunc = func([]string) error { return nil }
	fatalFunc = func(v ...any) { gotFatal = v }
	main()
	if gotFatal != nil {
		t.Fatalf("unexpected fatal: %v", gotFatal)
	}

	runFunc = func([]string) error { return errors.New("fail") }
	main()
	if gotFatal == nil {
		t.Fatal("expected fatalFunc call")
	}
}

func TestClusterEdgeCasesAndErrors(t *testing.T) {
	origRetry, origWR, origWM, origKeep := createRetryDelay, waitRunningInterval, waitMetricsInterval, churnKeepSeconds
	createRetryDelay = time.Microsecond
	waitRunningInterval = time.Millisecond
	waitMetricsInterval = time.Millisecond
	churnKeepSeconds = 0
	defer func() {
		createRetryDelay, waitRunningInterval, waitMetricsInterval, churnKeepSeconds = origRetry, origWR, origWM, origKeep
	}()

	// newCluster error from kubernetes.NewForConfig (invalid CA data).
	badCAKC := filepath.Join(t.TempDir(), "badca.yaml")
	_ = os.WriteFile(badCAKC, []byte("apiVersion: v1\nkind: Config\nclusters:\n- name: c\n  cluster:\n    server: https://127.0.0.1:6443\n    certificate-authority-data: bm90LWEtY2VydA==\ncontexts:\n- name: c\n  context:\n    cluster: c\n    user: u\ncurrent-context: c\nusers:\n- name: u\n  user: {}\n"), 0o600)
	if _, err := newCluster(badCAKC); err == nil {
		t.Fatal("expected NewForConfig error for invalid CA")
	}

	// Configurable fake API server for all error/retry branches.
	var (
		failClusterRole        atomic.Bool
		failClusterRoleBinding atomic.Bool
		failNamespace          atomic.Bool
		failNode               atomic.Bool
		failPodList            atomic.Bool
		podCreateMode          atomic.Int32 // 0=ok, 1=429 always, 2=500, 3=403 serviceaccount once then ok
		podCreateCalls         atomic.Int32
		pendingCount           atomic.Int32
		failPendingList        atomic.Bool
		metricsReady           atomic.Bool
		failDelete             atomic.Bool
		failDeleteColl         atomic.Bool
		existingPod            atomic.Bool
	)
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "clusterroles") && r.Method == http.MethodPost:
			if failClusterRole.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"cr err","code":500}`)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		case strings.Contains(r.URL.Path, "clusterrolebindings") && r.Method == http.MethodPost:
			if failClusterRoleBinding.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"crb err","code":500}`)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/namespaces") && r.Method == http.MethodPost:
			if failNamespace.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"ns err","code":500}`)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		case strings.HasSuffix(r.URL.Path, "/nodes") && r.Method == http.MethodPost:
			if failNode.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"node err","code":500}`)
				return
			}
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		case r.URL.Path == "/apis/metrics.k8s.io/v1beta1/pods":
			if metricsReady.Load() {
				_, _ = io.WriteString(w, `{"items":[{"containers":[]}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[]}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods"):
			if strings.Contains(r.URL.Query().Get("fieldSelector"), "Pending") {
				if failPendingList.Load() {
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"pend err","code":500}`)
					return
				}
				if pendingCount.Add(-1) >= 0 {
					_, _ = io.WriteString(w, `{"kind":"PodList","apiVersion":"v1","items":[{"metadata":{"name":"p1"}}]}`)
					return
				}
				_, _ = io.WriteString(w, `{"kind":"PodList","apiVersion":"v1","items":[]}`)
				return
			}
			if failPodList.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"list err","code":500}`)
				return
			}
			if existingPod.Load() {
				_, _ = io.WriteString(w, `{"kind":"PodList","apiVersion":"v1","items":[{"metadata":{"name":"bench-app-00000"}}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"kind":"PodList","apiVersion":"v1","items":[]}`)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/pods"):
			n := podCreateCalls.Add(1)
			switch podCreateMode.Load() {
			case 1:
				w.WriteHeader(http.StatusTooManyRequests)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"TooManyRequests","message":"busy","code":429}`)
			case 2:
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"boom","code":500}`)
			case 3:
				if n == 1 {
					w.WriteHeader(http.StatusForbidden)
					_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","message":"serviceaccount default not found","code":403}`)
					return
				}
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, `{}`)
			default:
				w.WriteHeader(http.StatusCreated)
				_, _ = io.WriteString(w, `{}`)
			}
		case r.Method == http.MethodDelete && strings.HasSuffix(r.URL.Path, "/pods"):
			if failDeleteColl.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"del coll err","code":500}`)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		case r.Method == http.MethodDelete:
			if failDelete.Load() {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","message":"del err","code":500}`)
				return
			}
			_, _ = io.WriteString(w, `{}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer apiSrv.Close()

	cl, err := newCluster(writeKubeconfig(t, apiSrv.URL))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	p := preset{Name: "t", Nodes: 1, Pods: 2, Namespaces: 1, ChurnRate: 100}

	// rbac errors
	failClusterRole.Store(true)
	if err := cl.fill(ctx, p); err == nil {
		t.Fatal("expected clusterrole error")
	}
	failClusterRole.Store(false)
	failClusterRoleBinding.Store(true)
	if err := cl.rbac(ctx); err == nil {
		t.Fatal("expected clusterrolebinding error")
	}
	failClusterRoleBinding.Store(false)

	// namespace, node, pod list errors
	failNamespace.Store(true)
	if err := cl.fill(ctx, p); err == nil {
		t.Fatal("expected namespace error")
	}
	failNamespace.Store(false)
	failNode.Store(true)
	if err := cl.fill(ctx, p); err == nil {
		t.Fatal("expected node error")
	}
	failNode.Store(false)
	failPodList.Store(true)
	if err := cl.fill(ctx, p); err == nil {
		t.Fatal("expected pod list error")
	}
	failPodList.Store(false)

	// fill with existing pod (have[...] skip) and create failure
	existingPod.Store(true)
	podCreateMode.Store(2)
	if err := cl.fill(ctx, p); err == nil {
		t.Fatal("expected create error from fill")
	}
	// fill with canceled ctx during dispatch
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	podCreateMode.Store(0)
	_ = cl.fill(cctx, preset{Name: "t", Nodes: 0, Pods: 10, Namespaces: 0})
	existingPod.Store(false)

	// create: retryable 403 serviceaccount then ok
	podCreateCalls.Store(0)
	podCreateMode.Store(3)
	if err := cl.create(ctx, benchPod("p1", "bench-000", "n0", kindStatic, 0)); err != nil {
		t.Fatalf("create retry ok: %v", err)
	}
	// create: retryable 429 exhausted all 60 attempts
	podCreateMode.Store(1)
	if err := cl.create(ctx, benchPod("p2", "bench-000", "n0", kindStatic, 1)); err == nil {
		t.Fatal("expected error after 60 retries")
	}
	// create: retryable 429 canceled mid-wait
	createRetryDelay = time.Second
	cctx2, cancel2 := context.WithTimeout(ctx, 15*time.Millisecond)
	defer cancel2()
	if err := cl.create(cctx2, benchPod("p3", "bench-000", "n0", kindStatic, 2)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("create retry canceled = %v", err)
	}
	createRetryDelay = time.Microsecond
	podCreateMode.Store(0)

	// waitRunning: list error, pending then ready, deadline exceeded, ctx canceled
	failPendingList.Store(true)
	if err := cl.waitRunning(ctx, time.Second); err == nil {
		t.Fatal("expected waitRunning list error")
	}
	failPendingList.Store(false)
	pendingCount.Store(1)
	if err := cl.waitRunning(ctx, time.Second); err != nil {
		t.Fatalf("waitRunning retry ok: %v", err)
	}
	pendingCount.Store(100)
	if err := cl.waitRunning(ctx, -time.Second); err == nil {
		t.Fatal("expected waitRunning timeout")
	}
	waitRunningInterval = time.Second
	cctx3, cancel3 := context.WithTimeout(ctx, 15*time.Millisecond)
	defer cancel3()
	if err := cl.waitRunning(cctx3, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitRunning canceled = %v", err)
	}
	waitRunningInterval = time.Millisecond
	pendingCount.Store(0)

	// waitMetrics: timeout, ctx canceled, retry then ok
	metricsReady.Store(false)
	if err := cl.waitMetrics(ctx, 1, 5*time.Millisecond); err == nil {
		t.Fatal("expected waitMetrics timeout")
	}
	waitMetricsInterval = time.Second
	cctx4, cancel4 := context.WithTimeout(ctx, 15*time.Millisecond)
	defer cancel4()
	if err := cl.waitMetrics(cctx4, 1, time.Minute); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waitMetrics canceled = %v", err)
	}
	waitMetricsInterval = time.Millisecond

	// churn: exercise create success + delete success, then create error + delete error + deleteCollection error
	// How many ticks fit in a wait depends on the load of the machine: wait
	// longer until a pod was both created and deleted.
	var cr, del int
	for wait := 50 * time.Millisecond; wait < 20*time.Second && (cr == 0 || del == 0); wait *= 2 {
		stop1 := cl.churn(ctx, p)
		time.Sleep(wait)
		cr, del = stop1()
	}
	if cr == 0 || del == 0 {
		t.Fatalf("expected churn create and delete > 0, got %d %d", cr, del)
	}
	failDelete.Store(true)
	failDeleteColl.Store(true)
	stop2 := cl.churn(ctx, p)
	time.Sleep(40 * time.Millisecond)
	stop2()
	podCreateMode.Store(2)
	// A refused create is reported; wait for that rather than for a fixed time.
	var logged lockedBuffer
	prev := log.Writer()
	log.SetOutput(&logged)
	stop3 := cl.churn(ctx, p)
	for end := time.Now().Add(20 * time.Second); !strings.Contains(logged.String(), "churn create:") && time.Now().Before(end); {
		time.Sleep(time.Millisecond)
	}
	stop3()
	log.SetOutput(prev)
	if !strings.Contains(logged.String(), "churn create:") {
		t.Fatal("a refused create was not reported")
	}

	// probes: success, create error, ctx canceled
	origProbe := probeEvery
	probeEvery = time.Millisecond
	defer func() { probeEvery = origProbe }()
	podCreateMode.Store(0)
	gotProbes := <-cl.probes(ctx, "r1", p, 10*time.Millisecond)
	if len(gotProbes) == 0 {
		t.Fatal("expected probes sent")
	}
	podCreateMode.Store(2)
	<-cl.probes(ctx, "r2", p, 10*time.Millisecond)
	cctx5, cancel5 := context.WithCancel(ctx)
	cancel5()
	<-cl.probes(cctx5, "r3", p, time.Minute)
}

func TestServerLifecycleAndProcMetrics(t *testing.T) {
	origStop, origSample := serverStopTimeout, sampleInterval
	serverStopTimeout = 50 * time.Millisecond
	sampleInterval = 5 * time.Millisecond
	defer func() {
		serverStopTimeout, sampleInterval = origStop, origSample
	}()

	dir := t.TempDir()
	ctx := context.Background()

	// startServer: log file create error
	if _, err := startServer(ctx, options{k9w: "/bin/true", port: freePort(t), logs: filepath.Join(dir, "no-such-dir")}, "x"); err == nil {
		t.Fatal("expected log create error")
	}
	// startServer: exec Start error
	if _, err := startServer(ctx, options{k9w: filepath.Join(dir, "no-such-bin"), port: freePort(t), logs: dir}, "x"); err == nil {
		t.Fatal("expected cmd.Start error")
	}

	// startServer: healthy server, proc metrics, sampler, normal SIGTERM stop
	k9wScript := writeHelperScript(t, nil)
	srv, err := startServer(ctx, options{k9w: k9wScript, port: freePort(t), logs: dir}, "ok")
	if err != nil {
		t.Fatalf("startServer ok: %v", err)
	}
	if rss := srv.memKiB("VmRSS"); rss <= 0 {
		t.Fatalf("memKiB = %d", rss)
	}
	_ = srv.resetPeak()
	_ = srv.cpuTime()
	sm := srv.sample()
	time.Sleep(20 * time.Millisecond)
	samples := sm.finish()
	if len(samples) == 0 {
		t.Fatal("expected sampler to record RSS samples")
	}
	srv.stop()
	if got := srv.logCount("dropping slow websocket client"); got != 1 {
		t.Fatalf("logCount = %d", got)
	}

	// Missing log / invalid pid error paths
	badFile, _ := os.Create(filepath.Join(dir, "tmp.log"))
	badName := badFile.Name()
	_ = badFile.Close()
	_ = os.Remove(badName)
	badSrv := &server{
		cmd:  &exec.Cmd{Process: &os.Process{Pid: -1}},
		logs: []*os.File{badFile, badFile},
	}
	if got := badSrv.logCount("x"); got != 0 {
		t.Fatalf("bad logCount = %d", got)
	}
	if got := badSrv.memKiB("VmRSS"); got != 0 {
		t.Fatalf("bad memKiB = %d", got)
	}
	if got := badSrv.cpuTime(); got != 0 {
		t.Fatalf("bad cpuTime = %v", got)
	}

	// startServer: never healthy -> ctx canceled -> stop() called
	neverHealthy := writeHelperScript(t, map[string]string{"K9W_BENCH_HELPER_MODE": "never-healthy"})
	cctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	if _, err := startServer(cctx, options{k9w: neverHealthy, port: freePort(t), logs: dir}, "nh"); err == nil {
		t.Fatal("expected never-healthy error")
	}

	// stop(): process ignores SIGTERM -> killed after serverStopTimeout
	ignoreTerm := writeHelperScript(t, map[string]string{"K9W_BENCH_HELPER_MODE": "ignore-term"})
	srv2, err := startServer(ctx, options{k9w: ignoreTerm, port: freePort(t), logs: dir}, "kill")
	if err != nil {
		t.Fatalf("startServer ignore-term: %v", err)
	}
	srv2.stop()
}

func TestViewerAndLoginExtraPaths(t *testing.T) {
	origReconnect := viewerReconnectDelay
	viewerReconnectDelay = time.Millisecond
	defer func() { viewerReconnectDelay = origReconnect }()

	// connect failed (unreachable)
	v := newViewer("ws://127.0.0.1:1/ws", nil)
	if reason := v.session(context.Background()); !strings.HasPrefix(reason, "connect failed:") {
		t.Fatalf("session unreachable = %q", reason)
	}

	// connection lost (raw hijack close without close frame) + reconnect after loaded
	var calls atomic.Int32
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		n := calls.Add(1)
		if n == 1 {
			_, _, _ = c.Read(r.Context())
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"t":"rows","rows":[{"uid":"1"}]}`))
		}
		// Close without sending a close frame.
		_ = c.CloseNow()
	}))
	defer wsSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	v2 := newViewer(wsURL, nil)
	if reason := v2.session(context.Background()); reason != "connection lost" {
		t.Fatalf("session 1 = %q, want connection lost", reason)
	}
	// Reconnect after already loaded (covers <-v.loaded branch in session).
	if reason := v2.session(context.Background()); reason != "connection lost" {
		t.Fatalf("session 2 = %q", reason)
	}
	// viewer.run: reconnects and stops cleanly on ctx cancel
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	v2.run(ctx)

	// login error paths: bad URL, unreachable, read error, enroll error, bad secret, confirm error.
	if _, err := login(context.Background(), "://bad-url", "u", "p"); err == nil {
		t.Fatal("expected NewRequest error")
	}
	if _, err := login(context.Background(), "http://127.0.0.1:1", "u", "p"); err == nil {
		t.Fatal("expected Do error")
	}
	var loginMode atomic.Int32
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch loginMode.Load() {
		case 1: // truncated body -> io.ReadAll error
			w.Header().Set("Content-Length", "100")
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("short"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			hj, ok := w.(http.Hijacker)
			if ok {
				conn, _, _ := hj.Hijack()
				if conn != nil {
					_ = conn.Close()
				}
			}
		case 2: // enroll step 1 fails
			if r.URL.Path == "/api/auth/login" {
				_, _ = io.WriteString(w, `{"next":"enroll_totp"}`)
				return
			}
			http.Error(w, "enroll fail", http.StatusInternalServerError)
		case 3: // enroll returns invalid base32 secret -> totp.GenerateCode error
			if r.URL.Path == "/api/auth/login" {
				_, _ = io.WriteString(w, `{"next":"enroll_totp"}`)
				return
			}
			_, _ = io.WriteString(w, `{"secret":"!!!invalid!!!"}`)
		case 4: // enroll step 2 fails
			if r.URL.Path == "/api/auth/login" {
				_, _ = io.WriteString(w, `{"next":"enroll_totp"}`)
				return
			}
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["code"] == "" {
				_, _ = io.WriteString(w, `{"secret":"`+testTOTPSecret+`"}`)
				return
			}
			http.Error(w, "bad code", http.StatusBadRequest)
		}
	}))
	defer authSrv.Close()
	for _, m := range []int32{1, 2, 3, 4} {
		loginMode.Store(m)
		if _, err := login(context.Background(), authSrv.URL, "u", "p"); err == nil {
			t.Fatalf("expected login error for mode %d", m)
		}
	}
	// Verify totp code generation works for our constant secret.
	if _, err := totp.GenerateCode(testTOTPSecret, time.Now()); err != nil {
		t.Fatal(err)
	}
}

func TestRunScenarioAndBrowserAndRunEndToEnd(t *testing.T) {
	origMax, origVPU, origLT, origWarmup, origProbe, origIdle, origPost, origMargin, origNode, origMkdir :=
		maxPerUser, viewersPerUser, loadTimeout, warmup, probeEvery, idlePause, postWindowPause, probeTailMargin, nodeBin, mkdirTemp
	origPresets := presets
	origKeep := churnKeepSeconds
	maxPerUser = 2
	viewersPerUser = 2
	loadTimeout = 500 * time.Millisecond
	warmup = time.Millisecond
	probeEvery = 5 * time.Millisecond
	idlePause = time.Millisecond
	postWindowPause = time.Millisecond
	probeTailMargin = 0
	churnKeepSeconds = 0
	presets = []preset{{Name: "small", Nodes: 1, Pods: 1, Namespaces: 1, ChurnRate: 50}}
	defer func() {
		maxPerUser, viewersPerUser, loadTimeout, warmup, probeEvery, idlePause, postWindowPause, probeTailMargin, nodeBin, mkdirTemp =
			origMax, origVPU, origLT, origWarmup, origProbe, origIdle, origPost, origMargin, origNode, origMkdir
		presets = origPresets
		churnKeepSeconds = origKeep
	}()

	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.30.0"}`)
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
	defer apiSrv.Close()

	dir := t.TempDir()
	kc := writeKubeconfig(t, apiSrv.URL)
	auditPath := filepath.Join(dir, "audit.log")
	_ = os.WriteFile(auditPath, []byte(""), 0o600)
	outPath := filepath.Join(dir, "out.json")
	k9wScript := writeHelperScript(t, map[string]string{"K9W_BENCH_SEND_DIFF": "1"})
	nodeOK := writeHelperScript(t, map[string]string{"K9W_BENCH_HELPER_MODE": "node-ok"})
	nodeBin = nodeOK

	// Full end-to-end run() with 1 preset, 2 viewers (dev mode) + browser run!
	err := run([]string{
		"-kubeconfig", kc,
		"-k9w", k9wScript,
		"-port", fmt.Sprintf("%d", freePort(t)),
		"-audit", auditPath,
		"-out", outPath,
		"-presets", "small",
		"-viewers", "2",
		"-duration", "25ms",
		"-browser", "scroll.mjs",
		"-browser-presets", "small",
	})
	if err != nil {
		t.Fatalf("run e2e: %v", err)
	}
	if _, err := os.Stat(outPath); err != nil {
		t.Fatalf("out.json missing: %v", err)
	}

	// Accounts mode (n > maxPerUser) + drop recording.
	cl, err := newCluster(kc)
	if err != nil {
		t.Fatal(err)
	}
	o := options{
		kubeconfig: kc,
		k9w:        writeHelperScript(t, map[string]string{"K9W_BENCH_DROP_ONCE": "1"}),
		port:       freePort(t),
		audit:      auditPath,
		out:        outPath,
		logs:       dir,
		duration:   25 * time.Millisecond,
		browser:    "scroll.mjs",
	}
	sc, err := runScenario(context.Background(), o, cl, presets[0], 3)
	if err != nil {
		t.Fatalf("runScenario accounts: %v", err)
	}
	if sc.Mode != "accounts" || sc.Users != 2 {
		t.Fatalf("sc = %+v", sc)
	}

	// NeverLoaded path
	loadTimeout = 30 * time.Millisecond
	oNL := o
	oNL.k9w = writeHelperScript(t, map[string]string{"K9W_BENCH_NEVER_LOAD": "1"})
	oNL.port = freePort(t)
	scNL, err := runScenario(context.Background(), oNL, cl, presets[0], 1)
	if err != nil || scNL.NeverLoaded != 1 {
		t.Fatalf("never loaded = %+v %v", scNL, err)
	}
	loadTimeout = 500 * time.Millisecond

	// Error paths in runScenario: mkdirTemp error, user add error, login error, startServer error, waitQuiet canceled, missing audit file.
	mkdirTemp = func(string, string) (string, error) { return "", errors.New("tmp fail") }
	if _, err := runScenario(context.Background(), o, cl, presets[0], 3); err == nil {
		t.Fatal("expected mkdirTemp error")
	}
	mkdirTemp = os.MkdirTemp

	oBadUser := o
	oBadUser.k9w = writeHelperScript(t, map[string]string{"K9W_BENCH_USER_ADD_FAIL": "1"})
	if _, err := runScenario(context.Background(), oBadUser, cl, presets[0], 3); err == nil {
		t.Fatal("expected user add error")
	}

	oBadAccess := o
	oBadAccess.k9w = writeHelperScript(t, map[string]string{"K9W_BENCH_CLUSTER_ACCESS_FAIL": "1"})
	if _, err := runScenario(context.Background(), oBadAccess, cl, presets[0], 3); err == nil {
		t.Fatal("expected cluster access error")
	}

	oBadLogin := o
	oBadLogin.k9w = writeHelperScript(t, map[string]string{"K9W_BENCH_LOGIN_FAIL": "1"})
	oBadLogin.port = freePort(t)
	if _, err := runScenario(context.Background(), oBadLogin, cl, presets[0], 3); err == nil {
		t.Fatal("expected login error")
	}

	oBadAudit := o
	oBadAudit.k9w = k9wScript
	oBadAudit.audit = filepath.Join(dir, "missing-audit.log")
	oBadAudit.port = freePort(t)
	if _, err := runScenario(context.Background(), oBadAudit, cl, presets[0], 1); err == nil {
		t.Fatal("expected missing audit error")
	}

	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	oQuiet := o
	oQuiet.maxLoad = 0.000001
	if _, err := runScenario(cctx, oQuiet, cl, presets[0], 1); err == nil {
		t.Fatal("expected waitQuiet cancel error")
	}

	// runBrowser error paths: waitQuiet canceled, startServer error, node fail, node bad json
	if _, err := runBrowser(cctx, oQuiet, cl, presets[0]); err == nil {
		t.Fatal("expected runBrowser waitQuiet error")
	}
	oBadSrv := o
	oBadSrv.k9w = filepath.Join(dir, "no-such-bin")
	if _, err := runBrowser(context.Background(), oBadSrv, cl, presets[0]); err == nil {
		t.Fatal("expected runBrowser startServer error")
	}
	nodeBin = writeHelperScript(t, map[string]string{"K9W_BENCH_HELPER_MODE": "node-fail"})
	o.k9w = k9wScript
	o.port = freePort(t)
	if _, err := runBrowser(context.Background(), o, cl, presets[0]); err == nil {
		t.Fatal("expected runBrowser node fail error")
	}
	nodeBin = writeHelperScript(t, map[string]string{"K9W_BENCH_HELPER_MODE": "node-bad-json"})
	o.port = freePort(t)
	if _, err := runBrowser(context.Background(), o, cl, presets[0]); err == nil {
		t.Fatal("expected runBrowser bad json error")
	}

	// run() error paths: fill error, podBytes error, waitMetrics warning + runScenario error,
	// save error after scenario, runBrowser warning, save error after browser.
	var (
		failFill   atomic.Bool
		failPodGet atomic.Bool
		failMetric atomic.Bool
	)
	errAPISrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case strings.Contains(r.URL.Path, "clusterroles") && failFill.Load():
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":500}`)
		case r.URL.Path == "/api/v1/namespaces/bench-000/pods/bench-app-00000" && failPodGet.Load():
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":500}`)
		case r.URL.Path == "/apis/metrics.k8s.io/v1beta1/pods" && failMetric.Load():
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
	defer errAPISrv.Close()
	errKC := writeKubeconfig(t, errAPISrv.URL)

	failFill.Store(true)
	if err := run([]string{"-kubeconfig", errKC, "-k9w", k9wScript, "-audit", auditPath, "-out", outPath, "-presets", "small", "-viewers", "1", "-duration", "10ms"}); err == nil {
		t.Fatal("expected fill error")
	}
	failFill.Store(false)

	failPodGet.Store(true)
	if err := run([]string{"-kubeconfig", errKC, "-k9w", k9wScript, "-audit", auditPath, "-out", outPath, "-presets", "small", "-viewers", "1", "-duration", "10ms"}); err == nil {
		t.Fatal("expected podBytes error")
	}
	failPodGet.Store(false)

	// runScenario error + save error (bad outPath under a regular file)
	blocker := filepath.Join(dir, "blocker")
	_ = os.WriteFile(blocker, []byte("x"), 0o600)
	if err := run([]string{"-kubeconfig", errKC, "-k9w", filepath.Join(dir, "missing-bin"), "-port", fmt.Sprintf("%d", freePort(t)), "-audit", auditPath, "-out", filepath.Join(blocker, "sub", "out.json"), "-presets", "small", "-viewers", "1", "-duration", "10ms"}); err == nil {
		t.Fatal("expected save error")
	}
	if err := run([]string{"-kubeconfig", errKC, "-k9w", filepath.Join(dir, "missing-bin"), "-port", fmt.Sprintf("%d", freePort(t)), "-audit", auditPath, "-out", outPath, "-presets", "small", "-viewers", "1", "-duration", "10ms"}); err == nil {
		t.Fatal("expected runScenario error")
	}

	// runBrowser error handled as warning in run()
	nodeBin = writeHelperScript(t, map[string]string{"K9W_BENCH_HELPER_MODE": "node-fail"})
	if err := run([]string{"-kubeconfig", errKC, "-k9w", k9wScript, "-port", fmt.Sprintf("%d", freePort(t)), "-audit", auditPath, "-out", outPath, "-presets", "small", "-viewers", "1", "-duration", "10ms", "-browser", "scroll.mjs", "-browser-presets", "small"}); err != nil {
		t.Fatalf("run with browser warning should succeed: %v", err)
	}

	// runScenario: startServer error, idlePause cancel, warmup cancel, duration cancel, postWindowPause cancel
	oErr := options{kubeconfig: kc, k9w: filepath.Join(dir, "missing"), port: freePort(t), audit: auditPath, logs: dir, duration: 50 * time.Millisecond}
	if _, err := runScenario(context.Background(), oErr, cl, presets[0], 1); err == nil {
		t.Fatal("expected startServer error")
	}

	// idlePause cancel
	idlePause = 5 * time.Second
	cIdle, cancelIdle := context.WithTimeout(context.Background(), 350*time.Millisecond)
	defer cancelIdle()
	oFast := options{kubeconfig: kc, k9w: k9wScript, port: freePort(t), audit: auditPath, logs: dir, duration: 50 * time.Millisecond}
	_, _ = runScenario(cIdle, oFast, cl, presets[0], 1)
	idlePause = time.Millisecond

	// warmup cancel (also exercises defer stopChurn)
	warmup = 5 * time.Second
	cWarm, cancelWarm := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancelWarm()
	oFast.port = freePort(t)
	_, _ = runScenario(cWarm, oFast, cl, presets[0], 1)
	warmup = time.Millisecond

	// duration cancel
	cDur, cancelDur := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancelDur()
	oFast.port = freePort(t)
	oFast.duration = 5 * time.Second
	_, _ = runScenario(cDur, oFast, cl, presets[0], 1)
}

// lockedBuffer collects the log of concurrent writers.
type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
