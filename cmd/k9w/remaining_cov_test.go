//go:build unix

package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"log/slog"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/objstore"
	"github.com/QuanBlue/k9w/internal/portforward"
	"github.com/QuanBlue/k9w/internal/prefs"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestAICheckRemainingBranches(t *testing.T) {
	cfgPath := writeAIConfig(t, twoModelsYAML)
	// -h returns 0.
	var out, errb bytes.Buffer
	if code := aiCheck(context.Background(), []string{"-h"}, &out, &errb, noEnv, nil); code != 0 {
		t.Fatalf("help: %d %s", code, errb.String())
	}

	// Cancelled context stops before checking models.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	out.Reset()
	errb.Reset()
	if code := aiCheck(ctx, []string{"--ai-config", cfgPath}, &out, &errb, noEnv, func(*ai.ProviderConfig) (ai.Provider, error) {
		t.Fatal("should not create provider on cancelled context")
		return nil, nil
	}); code != 1 || !strings.Contains(errb.String(), "interrupted") {
		t.Fatalf("cancelled: %d %s", code, errb.String())
	}

	// Generic (non-ProviderError, non-DeadlineExceeded) error prints plain message.
	out.Reset()
	errb.Reset()
	code := aiCheck(context.Background(), []string{"--ai-config", cfgPath, "--model", "local/qwen"}, &out, &errb, noEnv, func(*ai.ProviderConfig) (ai.Provider, error) {
		return &fakeProvider{fn: func(ai.Request) (*ai.Response, error) {
			return nil, errors.New("connection refused")
		}}, nil
	})
	if code != 1 || !strings.Contains(out.String(), "FAIL  local/qwen  connection refused") {
		t.Fatalf("generic err: %d %q %q", code, out.String(), errb.String())
	}
}

func TestClusterCommandDepsError(t *testing.T) {
	var out, errb bytes.Buffer
	env := func(k string) string {
		if k == "K9W_CLUSTER_ALLOW_CIDRS" {
			return "not-a-cidr"
		}
		return ""
	}
	if code := clusterCommand([]string{"list"}, &out, &errb, env, noContainerLog); code != 1 || !strings.Contains(errb.String(), "k9w cluster: K9W_CLUSTER_ALLOW_CIDRS:") {
		t.Fatalf("code %d stderr %q", code, errb.String())
	}
}

func TestServeSupervisorRekeyAndSignedSettingsEnv(t *testing.T) {
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	env := func(k string) string {
		if k == "K9W_USERS_FILE" {
			return uf
		}
		return ""
	}
	var out, errb bytes.Buffer
	sup := serveSupervisor(nil, env, &out, &errb)
	if sup.store == nil || sup.rekey == nil {
		t.Fatalf("expected store and rekey for local mode: store=%v rekey=%t", sup.store, sup.rekey != nil)
	}
	// Invoking rekey re-reads the keys file and updates integrity keys on sup.store.
	sup.rekey()

	// signedSettings also picks up K9W_USERS_FILE from env when --users-file is absent.
	st := settings.NewStore(settings.Path(uf))
	log := slog.New(slog.NewJSONHandler(&errb, nil))
	if got := signedSettings(st, nil, env, log); got != st {
		t.Fatalf("signedSettings returned %v, want %v", got, st)
	}
}

func TestBuildAppAndAnnounceReadOnly(t *testing.T) {
	// Minimal fake Kubernetes API server so app.New succeeds in dev mode.
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = io.WriteString(w, `{"major":"1","minor":"30","gitVersion":"v1.30.0"}`)
		case "/api":
			_, _ = io.WriteString(w, `{"kind":"APIVersions","versions":["v1"]}`)
		case "/api/v1":
			_, _ = io.WriteString(w, `{"kind":"APIResourceList","groupVersion":"v1","resources":[]}`)
		case "/apis":
			_, _ = io.WriteString(w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`)
		default:
			_, _ = io.WriteString(w, `{"kind":"List","apiVersion":"v1","items":[]}`)
		}
	}))
	defer api.Close()

	kc := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kc, []byte(`apiVersion: v1
kind: Config
clusters: [{name: c, cluster: {server: "`+api.URL+`"}}]
users: [{name: u, user: {token: t}}]
contexts: [{name: x, context: {cluster: c, user: u}}]
current-context: x
`), 0o600); err != nil {
		t.Fatal(err)
	}
	// The kube client reads KUBECONFIG from the process: without this it used the
	// developer's ~/.kube/config (a real cluster) and failed on CI, which has none.
	t.Setenv("KUBECONFIG", kc)
	devEnv := func(k string) string {
		if k == "KUBECONFIG" {
			return kc
		}
		return ""
	}
	cfg, err := config.Load([]string{"--dev-kubeconfig", "--listen", "127.0.0.1:0", "--external-url", "http://127.0.0.1:18080"}, devEnv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var stdout, stderr syncBuffer
	sup := newSupervisor(nil, noEnv, &stderr, slog.New(slog.DiscardHandler), nil, nil)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	b, err := buildApp(ctx, cfg, sup, &stdout, &stderr)
	if err != nil {
		t.Fatalf("buildApp: %v", err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	b.announce(ln.Addr())
	if !strings.Contains(stderr.String(), "read-only: no write actions") {
		t.Fatalf("expected read-only announce log, got %s", stderr.String())
	}
	if err := b.stop(ctx); err != nil {
		t.Fatalf("stop: %v", err)
	}
	b.close()
}

func TestPortForwardRemainingBranches(t *testing.T) {
	// readForwardLink on a PTY terminal reads hidden password line.
	master, slave := openPTY(t)
	typeOn(t, master, "https://k9w.example.com/_pf/tok123/\n")
	var errb bytes.Buffer
	got, err := readForwardLink("", slave, &errb, noEnv)
	if err != nil || got != "https://k9w.example.com/_pf/tok123/" {
		t.Fatalf("readForwardLink PTY = %q, %v", got, err)
	}
	if !strings.Contains(errb.String(), "Port forward link (hidden): ") {
		t.Fatalf("prompt missing: %q", errb.String())
	}

	// tunnelClient falls back to an empty CertPool when systemCertPool fails.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{SerialNumber: big.NewInt(1), NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	origPool := systemCertPool
	systemCertPool = func() (*x509.CertPool, error) { return nil, errors.New("no system roots") }
	t.Cleanup(func() { systemCertPool = origPool })
	hc, err := tunnelClient(caFile)
	if err != nil || hc == nil {
		t.Fatalf("tunnelClient fallback: %v %v", hc, err)
	}
	systemCertPool = origPool

	// probe returns request-construction error when tunnel URL has an invalid scheme.
	badTun := &tunnel{
		link: forwardLink{tunnel: &url.URL{Scheme: "http\n", Host: "127.0.0.1:1"}, token: "t"},
		hc:   http.DefaultClient,
	}
	if err := badTun.probe(context.Background()); err == nil {
		t.Fatal("expected probe request build error")
	}

	// connect handles local.Write error cleanly (returns nil).
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{portforward.TunnelProtocol}})
		if err != nil {
			return
		}
		defer c.CloseNow()
		if r.URL.Path == "/idle" {
			_ = c.Write(r.Context(), websocket.MessageBinary, []byte("x"))
			_, _, _ = c.Read(r.Context())
			return
		}
		_ = c.Write(r.Context(), websocket.MessageBinary, []byte("payload-from-pod"))
		_, _, _ = c.Read(r.Context())
	}))
	defer wsSrv.Close()
	wsURL, err := url.Parse(wsSrv.URL)
	if err != nil {
		t.Fatal(err)
	}
	tun := &tunnel{link: forwardLink{tunnel: wsURL, token: "t"}, hc: wsSrv.Client()}
	clientEnd, peerEnd := net.Pipe()
	// Close peerEnd immediately so any Write to clientEnd fails.
	_ = peerEnd.Close()
	defer clientEnd.Close()
	if err := tun.connect(context.Background(), clientEnd); err != nil {
		t.Fatalf("connect on local write error = %v, want nil", err)
	}

	// connect returns nil when ctx is cancelled while idle.
	idleURL, _ := url.Parse(wsSrv.URL + "/idle")
	idleTun := &tunnel{link: forwardLink{tunnel: idleURL, token: "t"}, hc: wsSrv.Client()}
	c1, c2 := net.Pipe()
	defer c1.Close()
	defer c2.Close()
	cctx, ccancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- idleTun.connect(cctx, c1) }()
	// Reading the server's first byte from c2 proves websocket.Dial finished and
	// connect is actively forwarding in its select loop before we cancel cctx.
	var one [1]byte
	if _, err := io.ReadFull(c2, one[:]); err != nil {
		t.Fatalf("read ready byte: %v", err)
	}
	ccancel()
	if err := <-done; err != nil {
		t.Fatalf("connect on cancel = %v, want nil", err)
	}
}

type countListener struct {
	net.Listener
	accepted atomic.Int32
}

func (l *countListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.accepted.Add(1)
	}
	return c, err
}

func TestRelayPumpHandoverToReplacedView(t *testing.T) {
	rawLn, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ln := &countListener{Listener: rawLn}
	r := newRelay(ln)
	defer r.Close()

	// First view: do not Accept from it, so the buffered channel fills up, then
	// one more connection blocks in pump waiting on v.conns <- c.
	v1 := r.view()
	want := int32(cap(v1.conns) + 1)
	conns := make([]net.Conn, 0, want)
	defer func() {
		for _, c := range conns {
			_ = c.Close()
		}
	}()
	for range want {
		c, err := net.Dial("tcp", r.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		conns = append(conns, c)
	}
	// Wait until pump has accepted all cap(v1.conns)+1 connections and filled v1.conns.
	deadline := time.Now().Add(5 * time.Second)
	for (ln.accepted.Load() < want || len(v1.conns) < cap(v1.conns)) && time.Now().Before(deadline) {
		runtime.Gosched()
	}

	v2 := r.view()
	_ = v1.Close()

	accepted := make(chan net.Conn, 1)
	go func() {
		c, err := v2.Accept()
		if err == nil {
			accepted <- c
		}
	}()
	select {
	case c := <-accepted:
		_ = c.Close()
	case <-time.After(5 * time.Second):
		t.Fatal("v2 did not receive handed-over connection")
	}
}

func TestS3RemainingBranches(t *testing.T) {
	// s3Flags.client: credsDir, roleARN missing tokenFile, roleARN with tokenFile.
	sf := s3Flags{region: "us-east-1", credsDir: t.TempDir()}
	if c, err := sf.client("bkt", noEnv); err != nil || c == nil {
		t.Fatalf("credsDir client: %v %v", c, err)
	}
	sf = s3Flags{region: "us-east-1", roleARN: "arn:aws:iam::123456789012:role/test"}
	if _, err := sf.client("bkt", noEnv); err == nil || !strings.Contains(err.Error(), "web-identity-token-file") {
		t.Fatalf("roleARN without token: %v", err)
	}
	sf.tokenFile = filepath.Join(t.TempDir(), "token")
	if c, err := sf.client("bkt", noEnv); err != nil || c == nil {
		t.Fatalf("roleARN with token: %v %v", c, err)
	}

	// s3ErrorCode with an *objstore.Error code.
	if got := s3ErrorCode(&objstore.Error{Code: "AccessDenied"}); got != "AccessDenied" {
		t.Fatalf("s3ErrorCode = %q", got)
	}

	// keygenCommand: GenerateIdentity failure.
	origGen := generateIdentity
	generateIdentity = func() (*backup.X25519Identity, error) { return nil, errors.New("rng failure") }
	t.Cleanup(func() { generateIdentity = origGen })
	var out, errb bytes.Buffer
	if code := keygenCommand(nil, &out, &errb); code != 1 || !strings.Contains(errb.String(), "rng failure") {
		t.Fatalf("keygen rng fail: %d %s", code, errb.String())
	}
	generateIdentity = origGen

	// keygenCommand: write/close failure on created file removes the file.
	origCreate := createFile
	outPath := filepath.Join(t.TempDir(), "id.txt")
	createFile = func(p string) (*os.File, error) {
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, err
		}
		_ = f.Close() // closed file so WriteString fails
		return f, nil
	}
	t.Cleanup(func() { createFile = origCreate })
	out.Reset()
	errb.Reset()
	if code := keygenCommand([]string{"--out", outPath}, &out, &errb); code != 1 || !strings.Contains(errb.String(), "k9w backup keygen:") {
		t.Fatalf("keygen write fail: %d %s", code, errb.String())
	}
	if _, err := os.Stat(outPath); !os.IsNotExist(err) {
		t.Fatalf("expected failed keygen output to be removed, stat err = %v", err)
	}
	createFile = origCreate

	// listCommand: flag error, wrong arg count, and ListBucket HTTP error.
	out.Reset()
	errb.Reset()
	if code := listCommand([]string{"--bad-flag"}, &out, &errb, noEnv); code != 2 {
		t.Fatalf("list bad flag: %d", code)
	}
	errb.Reset()
	if code := listCommand(nil, &out, &errb, noEnv); code != 2 || !strings.Contains(errb.String(), "need s3://BUCKET") {
		t.Fatalf("list 0 args: %d %s", code, errb.String())
	}
	failSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = io.WriteString(w, `<Error><Code>InternalError</Code><Message>boom</Message></Error>`)
	}))
	defer failSrv.Close()
	s3Env := func(k string) string {
		switch k {
		case "AWS_ACCESS_KEY_ID":
			return "AKIDTEST"
		case "AWS_SECRET_ACCESS_KEY":
			return "SECRET"
		}
		return ""
	}
	errb.Reset()
	if code := listCommand([]string{"--s3-endpoint", failSrv.URL, "--s3-allow-http", "--s3-path-style", "s3://bkt/"}, &out, &errb, s3Env); code != 1 || !strings.Contains(errb.String(), "k9w backup list:") {
		t.Fatalf("list http 500: %d %s", code, errb.String())
	}
}

func TestUserHelpersRemainingBranches(t *testing.T) {
	ctx := context.Background()

	// procContainerLog outside a k9w pod returns an error (PID 1 is not the test binary).
	if f, err := procContainerLog(); err == nil {
		_ = f.Close()
		t.Fatal("expected procContainerLog to fail outside a k9w pod")
	}
	// osExecutable error path in procContainerLog.
	origExe := osExecutable
	osExecutable = func() (string, error) { return "", errors.New("no proc") }
	t.Cleanup(func() { osExecutable = origExe })
	if _, err := procContainerLog(); err == nil || !strings.Contains(err.Error(), "no proc") {
		t.Fatalf("procContainerLog osExecutable err = %v", err)
	}
	osExecutable = origExe

	// dropAccessRows treats store.ErrNotFound as nil.
	origDrop := dropUserFromStores
	dropUserFromStores = func(context.Context, string, string, clusters.CLIDeps) error { return store.ErrNotFound }
	t.Cleanup(func() { dropUserFromStores = origDrop })
	if err := dropAccessRows(ctx, "", "alice", nil); err != nil {
		t.Fatalf("dropAccessRows ErrNotFound = %v, want nil", err)
	}
	dropUserFromStores = origDrop

	// deletePrefs: local mode with existing prefs.json (deletes user's entry).
	uf := filepath.Join(t.TempDir(), "users.json")
	pf := store.DefaultPrefsFile(uf)
	ps := prefs.New(store.NewFileBackend(pf), nil)
	if err := ps.Put(ctx, "alice", prefs.Prefs{"k9w.theme": "auto"}); err != nil {
		t.Fatal(err)
	}
	if err := deletePrefs(ctx, uf, "alice"); err != nil {
		t.Fatalf("deletePrefs local: %v", err)
	}
	got, ok, err := ps.Get(ctx, "alice")
	if err != nil || ok || len(got) != 0 {
		t.Fatalf("after deletePrefs local: %v %v %v", got, ok, err)
	}

	// deletePrefs: in-cluster default fails outside a pod (covers default var closure).
	if err := deletePrefs(ctx, "", "alice"); err == nil {
		t.Fatal("expected in-cluster deletePrefs to fail outside pod")
	}

	// deletePrefs: in-cluster stubbed backend returning ErrNotFound -> nil, and real error -> err.
	origPrefs := inClusterPrefsBackend
	t.Cleanup(func() { inClusterPrefsBackend = origPrefs })
	inClusterPrefsBackend = func() (store.Backend, error) {
		return errBackend{loadErr: store.ErrNotFound}, nil
	}
	if err := deletePrefs(ctx, "", "alice"); err != nil {
		t.Fatalf("deletePrefs ErrNotFound = %v, want nil", err)
	}
	inClusterPrefsBackend = func() (store.Backend, error) {
		return errBackend{loadErr: errors.New("backend down")}, nil
	}
	if err := deletePrefs(ctx, "", "alice"); err == nil || !strings.Contains(err.Error(), "backend down") {
		t.Fatalf("deletePrefs backend err = %v", err)
	}
	inClusterPrefsBackend = origPrefs

	// deleteConversations: local ConvFileBackends error (conv dir is a regular file).
	ufBad := filepath.Join(t.TempDir(), "users.json")
	if err := os.WriteFile(store.DefaultConvDir(ufBad), []byte("not a dir"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := deleteConversations(ctx, ufBad, "alice"); err == nil {
		t.Fatal("expected deleteConversations to fail when conv dir is a file")
	}

	// deleteConversations: in-cluster stubbed shards.
	origConv := inClusterConvBackends
	inClusterConvBackends = func(string) ([]store.Backend, error) {
		shards := make([]store.Backend, store.ConvShards)
		for i := range shards {
			shards[i] = store.NewMemoryBackend()
		}
		return shards, nil
	}
	t.Cleanup(func() { inClusterConvBackends = origConv })
	if err := deleteConversations(ctx, "", "alice"); err != nil {
		t.Fatalf("deleteConversations in-cluster: %v", err)
	}
}

type errBackend struct {
	loadErr error
}

func (e errBackend) Load(context.Context) (store.Snapshot, error) { return store.Snapshot{}, e.loadErr }
func (e errBackend) Save(context.Context, store.Snapshot, map[string][]byte) error {
	return e.loadErr
}
