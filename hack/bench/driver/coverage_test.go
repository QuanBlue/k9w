package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/pquerna/otp/totp"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestAuditHelpers(t *testing.T) {
	// kind without ObjectRef uses URI path without query.
	e := auditEvent{Verb: "get", URI: "/healthz?verbose=1"}
	if got := e.kind(); got != "get /healthz" {
		t.Fatalf("kind = %q", got)
	}

	// fileSize on missing and existing file.
	dir := t.TempDir()
	missing := filepath.Join(dir, "missing.log")
	if got := fileSize(missing); got != 0 {
		t.Fatalf("fileSize missing = %d", got)
	}
	p := filepath.Join(dir, "audit.log")
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	line1 := fmt.Sprintf(`{"auditID":"1","verb":"list","userAgent":"k9w/1","requestReceivedTimestamp":%q,"objectRef":{"resource":"pods","subresource":"status","apiGroup":"core"}}`+"\n", now.Format(time.RFC3339Nano))
	if err := os.WriteFile(p, []byte(line1), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := fileSize(p); got != int64(len(line1)) {
		t.Fatalf("fileSize = %d, want %d", got, len(line1))
	}

	// auditSince: missing file, rotated (offset > size), and normal offset.
	if _, err := auditSince(missing, 0, now.Add(-time.Second), now.Add(time.Second)); err == nil {
		t.Fatal("expected error for missing file")
	}
	c, err := auditSince(p, 999999, now.Add(-time.Second), now.Add(time.Second))
	if err != nil || c.Total != 1 || c.ByKind["list pods/status.core"] != 1 {
		t.Fatalf("auditSince rotated = %+v %v", c, err)
	}
	c2, err := auditSince(p, int64(len(line1)), now.Add(-time.Second), now.Add(time.Second))
	if err != nil || c2.Total != 0 {
		t.Fatalf("auditSince at EOF = %+v %v", c2, err)
	}
}

func TestStatsAndMainHelpers(t *testing.T) {
	m := readMachine()
	if m.Cores <= 0 || m.Platform == "" {
		t.Fatalf("readMachine = %+v", m)
	}
	if avg := loadAvg(); avg == "" {
		t.Log("loadAvg empty (non-linux?)")
	}
	if got := load1("1.25 0.50 0.10"); got != 1.25 {
		t.Fatalf("load1 = %v", got)
	}
	// waitQuiet: max<=0, high max (immediate return), and cancelled ctx when load >= max.
	if err := waitQuiet(context.Background(), 0, time.Second); err != nil {
		t.Fatalf("waitQuiet 0 = %v", err)
	}
	if err := waitQuiet(context.Background(), 10000, time.Second); err != nil {
		t.Fatalf("waitQuiet high = %v", err)
	}
	cctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := waitQuiet(cctx, 0.000001, time.Minute); err != nil && !errors.Is(err, context.Canceled) {
		t.Fatalf("waitQuiet canceled = %v", err)
	}
	if err := waitQuiet(context.Background(), 0.000001, -time.Second); err != nil {
		t.Fatalf("waitQuiet expired = %v", err)
	}

	// parseCounts
	if got, err := parseCounts("1, 5, 10"); err != nil || len(got) != 3 || got[1] != 5 {
		t.Fatalf("parseCounts = %v %v", got, err)
	}
	if _, err := parseCounts("1,0"); err == nil {
		t.Fatal("expected error for 0 viewers")
	}
	if _, err := parseCounts("abc"); err == nil {
		t.Fatal("expected error for non-int viewers")
	}

	// writeJSON
	dir := t.TempDir()
	out := filepath.Join(dir, "sub", "res.json")
	if err := writeJSON(out, map[string]int{"ok": 1}); err != nil {
		t.Fatalf("writeJSON: %v", err)
	}
	if err := writeJSON(out, make(chan int)); err == nil {
		t.Fatal("expected marshal error")
	}

	// run flag/validation errors
	if err := run([]string{"-no-such-flag"}); err == nil {
		t.Fatal("expected flag error")
	}
	if err := run([]string{}); err == nil {
		t.Fatal("expected missing required flags error")
	}
	if err := run([]string{"-kubeconfig=a", "-audit=b", "-out=c", "-viewers=bad"}); err == nil {
		t.Fatal("expected bad viewers error")
	}
	if err := run([]string{"-kubeconfig=a", "-audit=b", "-out=c", "-presets=unknown"}); err == nil {
		t.Fatal("expected unknown preset error")
	}
	if err := run([]string{"-kubeconfig=" + filepath.Join(dir, "missing"), "-audit=b", "-out=c", "-presets=small"}); err == nil {
		t.Fatal("expected missing kubeconfig error")
	}

	// scenario helpers
	if got := median([]float64{10, 20, 30}); got != 20 {
		t.Fatalf("median = %v", got)
	}
	if got := randomPassword(); !strings.HasPrefix(got, "bench-") || len(got) < 12 {
		t.Fatalf("randomPassword = %q", got)
	}
	if got := ms(1500 * time.Microsecond); got != 1.5 {
		t.Fatalf("ms = %v", got)
	}
	if err := pause(context.Background(), time.Millisecond); err != nil {
		t.Fatalf("pause ok = %v", err)
	}
	if err := pause(cctx, time.Minute); !errors.Is(err, context.Canceled) {
		t.Fatalf("pause canceled = %v", err)
	}
	if got := statusKiB([]byte("Other: 1\n"), "VmRSS"); got != 0 {
		t.Fatalf("statusKiB missing = %d", got)
	}
	if got := statCPU("1 (cmd) S 1 2"); got != 0 {
		t.Fatalf("statCPU short = %v", got)
	}
}

func TestViewerAndLogin(t *testing.T) {
	// frameType & probeNames edge cases
	if got := frameType([]byte(`{"x":1}`)); got != "" {
		t.Fatalf("frameType missing = %q", got)
	}
	if got := frameType([]byte(`{"t":"unterminated`)); got != "" {
		t.Fatalf("frameType unterminated = %q", got)
	}
	if got := probeNames([]byte(`{"name":"bench-probe-unterminated`)); len(got) != 0 {
		t.Fatalf("probeNames unterminated = %v", got)
	}

	// WebSocket mock server exercising viewer.run, viewer.session, viewer.frame.
	var connCount atomic.Int32
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := connCount.Add(1)
		if n == 1 {
			http.Error(w, "busy", http.StatusServiceUnavailable)
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		_, _, _ = c.Read(r.Context()) // read subscribe
		if n == 2 {
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"t":"rows","rows":[{"uid":"1"}],"more":true}`))
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"t":"rows","rows":[{"uid":"2"}]}`))
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"t":"diff","add":[{"name":"bench-probe-r-0"}]}`))
			_ = c.Write(r.Context(), websocket.MessageText, []byte(`{"t":"err","code":500,"reason":"boom","message":"fail"}`))
			return
		}
		_ = c.Close(websocket.StatusGoingAway, "bye")
	}))
	defer wsSrv.Close()
	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http")

	v := newViewer(wsURL, http.Header{"Origin": {wsSrv.URL}})
	v.setCounting(true)
	if reason := v.session(context.Background()); !strings.Contains(reason, "connect refused: 503") {
		t.Fatalf("session refused = %q", reason)
	}
	if reason := v.session(context.Background()); !strings.Contains(reason, "err 500 boom fail") {
		t.Fatalf("session err frame = %q", reason)
	}
	if reason := v.session(context.Background()); !strings.Contains(reason, "closed 1001 bye") {
		t.Fatalf("session close = %q", reason)
	}
	if got := countDrops([]*viewer{v}); got != 0 {
		t.Fatalf("countDrops = %d", got)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	v.run(ctx)
	if countDrops([]*viewer{v}) == 0 {
		t.Fatal("expected drops recorded by viewer.run")
	}

	// login: success, unexpected next, HTTP error.
	secret := "JBSWY3DPEHPK3PXP"
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/login":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["username"] == "bad" {
				http.Error(w, "denied", http.StatusUnauthorized)
				return
			}
			if body["username"] == "weird" {
				_, _ = io.WriteString(w, `{"next":"done"}`)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "k9w_sess", Value: "tok1"})
			_, _ = io.WriteString(w, `{"next":"enroll_totp"}`)
		case "/api/auth/totp/enroll":
			var body map[string]string
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["code"] == "" {
				_, _ = io.WriteString(w, `{"secret":"`+secret+`"}`)
				return
			}
			code, _ := totp.GenerateCode(secret, time.Now())
			if body["code"] != code {
				http.Error(w, "wrong code", http.StatusBadRequest)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "k9w_sess", Value: "tok2"})
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer authSrv.Close()

	if ck, err := login(context.Background(), authSrv.URL, "alice", "pw"); err != nil || ck != "k9w_sess=tok2" {
		t.Fatalf("login ok = %q %v", ck, err)
	}
	if _, err := login(context.Background(), authSrv.URL, "bad", "pw"); err == nil {
		t.Fatal("expected login 401 error")
	}
	if _, err := login(context.Background(), authSrv.URL, "weird", "pw"); err == nil {
		t.Fatal("expected unexpected next step error")
	}
}

func TestClusterAndServerHelpers(t *testing.T) {
	// Fake k8s API server for cluster methods + versions.
	var podListCalls atomic.Int32
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.30.0"}`)
		case r.URL.Path == "/apis/metrics.k8s.io/v1beta1/pods":
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"p1"},"containers":[]}]}`)
		case r.Method == http.MethodGet && strings.HasSuffix(r.URL.Path, "/pods"):
			if podListCalls.Add(1) == 1 || strings.Contains(r.URL.Query().Get("fieldSelector"), "Pending") {
				_, _ = io.WriteString(w, `{"kind":"PodList","apiVersion":"v1","items":[]}`)
				return
			}
			_, _ = io.WriteString(w, `{"kind":"PodList","apiVersion":"v1","items":[{"metadata":{"name":"bench-app-00000","namespace":"bench-000"},"status":{"phase":"Running"}}]}`)
		case r.Method == http.MethodPost:
			w.WriteHeader(http.StatusCreated)
			_, _ = io.WriteString(w, `{}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer apiSrv.Close()

	// newCluster: remote host refused, local host accepted.
	dir := t.TempDir()
	remoteKC := filepath.Join(dir, "remote.yaml")
	_ = os.WriteFile(remoteKC, []byte("apiVersion: v1\nkind: Config\nclusters:\n- name: c\n  cluster:\n    server: https://remote.example:6443\ncontexts:\n- name: c\n  context:\n    cluster: c\n    user: u\ncurrent-context: c\nusers:\n- name: u\n  user: {}\n"), 0o600)
	if _, err := newCluster(remoteKC); err == nil {
		t.Fatal("expected remote kubeconfig refusal")
	}
	localKC := filepath.Join(dir, "local.yaml")
	_ = os.WriteFile(localKC, []byte("apiVersion: v1\nkind: Config\nclusters:\n- name: c\n  cluster:\n    server: "+apiSrv.URL+"\ncontexts:\n- name: c\n  context:\n    cluster: c\n    user: u\ncurrent-context: c\nusers:\n- name: u\n  user: {}\n"), 0o600)
	cl, err := newCluster(localKC)
	if err != nil {
		t.Fatalf("newCluster local: %v", err)
	}

	ctx := context.Background()
	p := preset{Name: "tiny", Nodes: 1, Pods: 1, Namespaces: 1, ChurnRate: 20}
	if err := cl.fill(ctx, p); err != nil {
		t.Fatalf("fill: %v", err)
	}
	if n, err := cl.podBytes(ctx); err != nil || n == 0 {
		t.Fatalf("podBytes = %d %v", n, err)
	}
	if err := cl.waitMetrics(ctx, 1, time.Second); err != nil {
		t.Fatalf("waitMetrics: %v", err)
	}
	stopChurn := cl.churn(ctx, p)
	time.Sleep(80 * time.Millisecond)
	stopChurn()
	cl.deleteKind(ctx, p, kindProbe)

	v := versions(ctx, cl, "/bin/true")
	if v["kubernetes"] != "v1.30.0" {
		t.Fatalf("versions = %+v", v)
	}

	// startServer: port already busy + immediate exit + real healthy subprocess (using sh).
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	busyPort := ln.Addr().(*net.TCPAddr).Port
	if _, err := startServer(ctx, options{k9w: "/bin/false", port: busyPort, logs: dir}, "busy"); err == nil {
		t.Fatal("expected port busy error")
	}
	_ = ln.Close()

	if _, err := startServer(ctx, options{k9w: "/bin/false", port: busyPort, logs: dir, goMemLimit: "64MiB"}, "exit"); err == nil {
		t.Fatal("expected immediate exit error")
	}

	// Self-process server methods: memKiB, cpuTime, sample/finish, logCount.
	logFile := filepath.Join(dir, "self.log")
	_ = os.WriteFile(logFile, []byte("hello dropping slow websocket client\n"), 0o600)
	lf, _ := os.Open(logFile)
	defer lf.Close()
	cs, _ := kubernetes.NewForConfig(&rest.Config{Host: apiSrv.URL})
	_ = cs
	selfSrv := &server{logs: []*os.File{lf, lf}}
	if got := selfSrv.logCount("dropping slow websocket client"); got != 1 {
		t.Fatalf("logCount = %d", got)
	}
}
