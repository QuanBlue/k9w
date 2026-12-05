package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// TestFakeK9wHelper acts as a fake k9w binary when BENCH_FAKE_K9W=1 is set.
func TestFakeK9wHelper(t *testing.T) {
	if os.Getenv("BENCH_FAKE_K9W") != "1" {
		return
	}
	// Strip test flags up to "--".
	var args []string
	for i, a := range os.Args {
		if a == "--" {
			args = os.Args[i+1:]
			break
		}
	}
	if len(args) == 0 {
		os.Exit(0)
	}
	switch args[0] {
	case "version":
		fmt.Println("k9w test-v1")
		os.Exit(0)
	case "user":
		_, _ = io.ReadAll(os.Stdin)
		os.Exit(0)
	case "serve":
		var listen string
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "--listen" {
				listen = args[i+1]
			}
		}
		mux := http.NewServeMux()
		mux.HandleFunc("/healthz", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "ok")
		})
		mux.HandleFunc("/api/auth/login", func(w http.ResponseWriter, r *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: "k9w_session", Value: "tok1", Path: "/"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"next":"enroll_totp"}`)
		})
		mux.HandleFunc("/api/auth/totp/enroll", func(w http.ResponseWriter, r *http.Request) {
			http.SetCookie(w, &http.Cookie{Name: "k9w_session", Value: "tok2", Path: "/"})
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"secret":"JBSWY3DPEHPK3PXP"}`)
		})
		mux.HandleFunc("/ws", func(w http.ResponseWriter, r *http.Request) {
			c, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer c.CloseNow()
			ctx := r.Context()
			_, _, _ = c.Read(ctx) // subscribe
			snap := `{"t":"rows","id":"1","rows":[{"uid":"u1","ns":"default","name":"p1","cells":["p1"]}]}`
			_ = c.Write(ctx, websocket.MessageText, []byte(snap))
			tk := time.NewTicker(15 * time.Millisecond)
			defer tk.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tk.C:
					diff := `{"t":"diff","id":"1","added":[{"uid":"u2","ns":"bench-00","name":"bench-probe-tiny-1-0","cells":["bench-probe-tiny-1-0"]}]}`
					if err := c.Write(ctx, websocket.MessageText, []byte(diff)); err != nil {
						return
					}
				}
			}
		})
		srv := &http.Server{Addr: listen, Handler: mux}
		ln, err := net.Listen("tcp", listen)
		if err != nil {
			os.Exit(2)
		}
		go func() { _ = srv.Serve(ln) }()
		ch := make(chan os.Signal, 1)
		signal.Notify(ch, syscall.SIGTERM, os.Interrupt)
		<-ch
		_ = srv.Close()
		os.Exit(0)
	}
	os.Exit(0)
}

func makeFakeK9wScript(t *testing.T, dir string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "fake-k9w.sh")
	script := fmt.Sprintf("#!/bin/sh\nexport BENCH_FAKE_K9W=1\nexec %q -test.run=^TestFakeK9wHelper$ -- \"$@\"\n", exe)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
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

func makeFakeK8sServer(t *testing.T) (*httptest.Server, string) {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.31.0"}`)
		case strings.Contains(r.URL.Path, "/apis/metrics.k8s.io/"):
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"p1"},"containers":[]}]}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/nodes"):
			_, _ = io.WriteString(w, `{"items":[]}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/namespaces"):
			_, _ = io.WriteString(w, `{"items":[]}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods"):
			if strings.Contains(r.URL.RawQuery, "Pending") {
				_, _ = io.WriteString(w, `{"items":[]}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"bench-pod-0","namespace":"bench-00"},"status":{"phase":"Running"}}]}`)
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{"metadata":{"name":"ok"}}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(srv.Close)
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	body := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: bench
clusters:
- name: c
  cluster:
    server: %s
users:
- name: u
  user:
    token: t
contexts:
- name: bench
  context:
    cluster: c
    user: u
`, srv.URL)
	if err := os.WriteFile(kc, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return srv, kc
}

func TestScenarioBrowserServerAndRun(t *testing.T) {
	// Save and shorten global timing vars for fast deterministic test execution.
	origMax, origPer, origLoad, origWarm, origProbe := maxPerUser, viewersPerUser, loadTimeout, warmup, probeEvery
	origIdle, origPeak, origLead, origNode := idlePause, peakPause, probeLead, nodeBin
	origPresets := presets
	t.Cleanup(func() {
		maxPerUser, viewersPerUser, loadTimeout, warmup, probeEvery = origMax, origPer, origLoad, origWarm, origProbe
		idlePause, peakPause, probeLead, nodeBin = origIdle, origPeak, origLead, origNode
		presets = origPresets
	})

	maxPerUser = 1
	viewersPerUser = 1
	loadTimeout = 5 * time.Second
	warmup = 20 * time.Millisecond
	probeEvery = 20 * time.Millisecond
	idlePause = 10 * time.Millisecond
	peakPause = 10 * time.Millisecond
	probeLead = 10 * time.Millisecond

	dir := t.TempDir()
	fakeK9w := makeFakeK9wScript(t, dir)
	_, kc := makeFakeK8sServer(t)
	auditPath := filepath.Join(dir, "audit.log")
	if err := os.WriteFile(auditPath, []byte(""), 0o600); err != nil {
		t.Fatal(err)
	}
	logsDir := filepath.Join(dir, "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		t.Fatal(err)
	}

	cl, err := newCluster(kc)
	if err != nil {
		t.Fatalf("newCluster: %v", err)
	}

	// Test server lifecycle, memKiB, resetPeak, cpuTime, sample/finish, logCount, stop
	port := freePort(t)
	o := options{
		kubeconfig: kc,
		k9w:        fakeK9w,
		port:       port,
		audit:      auditPath,
		logs:       logsDir,
		duration:   80 * time.Millisecond,
		goMemLimit: "512MiB",
	}
	srv, err := startServer(context.Background(), o, "srv-test")
	if err != nil {
		t.Fatalf("startServer: %v", err)
	}
	if rss := srv.memKiB("VmRSS"); rss <= 0 {
		t.Fatalf("memKiB(VmRSS) = %d, want > 0", rss)
	}
	_ = srv.resetPeak()
	_ = srv.cpuTime()
	sm := srv.sample()
	time.Sleep(30 * time.Millisecond)
	samples := sm.finish()
	if len(samples) == 0 {
		t.Fatal("expected at least one RSS sample")
	}
	_ = srv.logCount("dropping slow websocket client")
	srv.stop()

	// Test runScenario in dev mode (n=1 <= maxPerUser=1) and accounts mode (n=2 > maxPerUser=1)
	p := preset{Name: "tiny", Nodes: 1, Pods: 1, Namespaces: 1, ChurnRate: 1}
	o.port = freePort(t)
	scDev, err := runScenario(context.Background(), o, cl, p, 1)
	if err != nil {
		t.Fatalf("runScenario dev: %v", err)
	}
	if scDev.Mode != "dev" || scDev.RowsPerViewer != 1 {
		t.Fatalf("scDev = %+v", scDev)
	}

	o.port = freePort(t)
	scAcc, err := runScenario(context.Background(), o, cl, p, 2)
	if err != nil {
		t.Fatalf("runScenario accounts: %v", err)
	}
	if scAcc.Mode != "accounts" || scAcc.Users != 2 {
		t.Fatalf("scAcc = %+v", scAcc)
	}

	// Test runBrowser: success, bad JSON, and non-zero exit
	fakeNode := filepath.Join(dir, "fake-node.sh")
	if err := os.WriteFile(fakeNode, []byte("#!/bin/sh\nexec sh \"$1\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	nodeBin = fakeNode
	okScript := filepath.Join(dir, "ok.mjs")
	_ = os.WriteFile(okScript, []byte("#!/bin/sh\necho '{\"fps\":60}'\n"), 0o755)
	badJSONScript := filepath.Join(dir, "badjson.mjs")
	_ = os.WriteFile(badJSONScript, []byte("#!/bin/sh\necho 'not-json'\n"), 0o755)
	failScript := filepath.Join(dir, "fail.mjs")
	_ = os.WriteFile(failScript, []byte("#!/bin/sh\nexit 1\n"), 0o755)

	o.port = freePort(t)
	o.browser = okScript
	bRes, err := runBrowser(context.Background(), o, cl, p)
	if err != nil || !strings.Contains(string(bRes), "serverPeakRssMiB") {
		t.Fatalf("runBrowser ok = %s err=%v", bRes, err)
	}
	o.port = freePort(t)
	o.browser = badJSONScript
	if _, err := runBrowser(context.Background(), o, cl, p); err == nil {
		t.Fatal("expected runBrowser bad JSON error")
	}
	o.port = freePort(t)
	o.browser = failScript
	if _, err := runBrowser(context.Background(), o, cl, p); err == nil {
		t.Fatal("expected runBrowser exit error")
	}

	// Test full run() end-to-end with tiny preset
	presets = []preset{p}
	outFile := filepath.Join(dir, "report.json")
	err = run([]string{
		"-kubeconfig", kc,
		"-k9w", fakeK9w,
		"-port", fmt.Sprintf("%d", freePort(t)),
		"-audit", auditPath,
		"-out", outFile,
		"-logs", logsDir,
		"-presets", "tiny",
		"-viewers", "1",
		"-duration", "80ms",
		"-browser", okScript,
		"-browser-presets", "tiny",
	})
	if err != nil {
		t.Fatalf("run end-to-end: %v", err)
	}
	raw, err := os.ReadFile(outFile)
	if err != nil || !strings.Contains(string(raw), `"name": "tiny"`) {
		t.Fatalf("report.json = %s err=%v", raw, err)
	}
}
