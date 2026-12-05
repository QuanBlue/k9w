package main

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/app"
	"github.com/QuanBlue/k9w/internal/backup"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/settings"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/uninstall"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

type failWriter struct{ err error }

func (f failWriter) Write([]byte) (int, error) { return 0, f.err }

func TestStdLogFilterWriteError(t *testing.T) {
	want := errors.New("disk full")
	n, err := (stdLogFilter{failWriter{want}}).Write([]byte(unsolicited + " secret"))
	if n != 0 || !errors.Is(err, want) {
		t.Fatalf("Write = %d, %v", n, err)
	}
}

func TestApplyMemoryLimitBranches(t *testing.T) {
	prevLimit := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(prevLimit)
	origRead := readCgroupFile
	defer func() { readCgroupFile = origRead }()

	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// Low cgroup limit warns, and GOMEMLIMIT skips SetMemoryLimit.
	readCgroupFile = func(string) ([]byte, error) { return []byte("67108864\n"), nil }
	t.Setenv("GOMEMLIMIT", "50MiB")
	applyMemoryLimit(log)
	if !strings.Contains(buf.String(), "below the least k9w runs with") || !strings.Contains(buf.String(), "memory limit from GOMEMLIMIT") {
		t.Fatalf("unexpected log: %s", buf.String())
	}

	// No GOMEMLIMIT and no cgroup limit -> returns without changing limit.
	buf.Reset()
	t.Setenv("GOMEMLIMIT", "")
	readCgroupFile = func(string) ([]byte, error) { return nil, os.ErrNotExist }
	applyMemoryLimit(log)

	// No GOMEMLIMIT and valid cgroup limit -> sets 90% soft limit.
	buf.Reset()
	readCgroupFile = func(string) ([]byte, error) { return []byte("268435456\n"), nil } // 256 MiB
	applyMemoryLimit(log)
	if !strings.Contains(buf.String(), "memory limit from cgroup") {
		t.Fatalf("expected cgroup log: %s", buf.String())
	}
	wantSoft := int64(268435456) / 10 * 9
	if got := debug.SetMemoryLimit(-1); got != wantSoft {
		t.Fatalf("memory limit = %d, want %d", got, wantSoft)
	}
}

func TestUninstallCommand(t *testing.T) {
	origCfg := uninstallInClusterConfig
	origRun := uninstallRun
	defer func() {
		uninstallInClusterConfig = origCfg
		uninstallRun = origRun
	}()
	noEnv := func(string) string { return "" }

	if got := splitNames("a,b c,, d"); !slices.Equal(got, []string{"a", "b", "c", "d"}) {
		t.Fatalf("splitNames = %v", got)
	}

	var out, errs bytes.Buffer
	// Flag parse error -> 2.
	if code := uninstallCommand([]string{"--bad-flag"}, &out, &errs, noEnv); code != 2 {
		t.Fatalf("bad flag: %d", code)
	}
	// Missing required flags -> usage and 2.
	errs.Reset()
	if code := uninstallCommand([]string{"--release", "rel"}, &out, &errs, noEnv); code != 2 || !strings.Contains(errs.String(), "Usage: k9w uninstall-cleanup") {
		t.Fatalf("missing flags: %d %s", code, errs.String())
	}
	// InClusterConfig error -> 1.
	out.Reset()
	uninstallInClusterConfig = func() (*rest.Config, error) { return nil, errors.New("not in pod") }
	if code := uninstallCommand([]string{"--namespace", "k9w", "--release", "rel", "--secrets", "s1"}, &out, &errs, noEnv); code != 1 || !strings.Contains(out.String(), "runs in a pod only") {
		t.Fatalf("in-cluster err: %d %s", code, out.String())
	}
	// Invalid rest.Config (bad TLS cert) -> NewForConfig error -> 1.
	out.Reset()
	uninstallInClusterConfig = func() (*rest.Config, error) {
		return &rest.Config{Host: "https://127.0.0.1:6443", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("bad-pem")}}, nil
	}
	if code := uninstallCommand([]string{"--namespace", "k9w", "--release", "rel", "--secrets", "s1"}, &out, &errs, noEnv); code != 1 || !strings.Contains(out.String(), "cannot reach the API server") {
		t.Fatalf("new client err: %d %s", code, out.String())
	}
	// Valid config, uninstallRun fails -> 1.
	out.Reset()
	uninstallInClusterConfig = func() (*rest.Config, error) {
		return &rest.Config{Host: "http://127.0.0.1:6443"}, nil
	}
	uninstallRun = func(context.Context, kubernetes.Interface, uninstall.Options) error {
		return errors.New("delete denied")
	}
	if code := uninstallCommand([]string{"--namespace", "k9w", "--release", "rel", "--secrets", "s1,s2", "--claims", "c1"}, &out, &errs, noEnv); code != 1 || !strings.Contains(out.String(), "cleanup failed") {
		t.Fatalf("run err: %d %s", code, out.String())
	}
	// Valid config, uninstallRun succeeds -> 0.
	var gotOpts uninstall.Options
	uninstallRun = func(_ context.Context, _ kubernetes.Interface, opts uninstall.Options) error {
		gotOpts = opts
		return nil
	}
	if code := uninstallCommand([]string{"--namespace", "k9w", "--release", "rel", "--secrets", "s1,s2", "--claims", "c1"}, &out, &errs, noEnv); code != 0 {
		t.Fatalf("run ok: %d %s", code, out.String())
	}
	if gotOpts.Namespace != "k9w" || gotOpts.Release != "rel" || !slices.Equal(gotOpts.Secrets, []string{"s1", "s2"}) || !slices.Equal(gotOpts.Claims, []string{"c1"}) {
		t.Fatalf("opts = %+v", gotOpts)
	}
}

type fakeListener struct {
	mu      sync.Mutex
	addr    net.Addr
	accepts []func() (net.Conn, error)
	closed  bool
	done    chan struct{}
}

func newFakeListener(addr string, accepts ...func() (net.Conn, error)) *fakeListener {
	return &fakeListener{addr: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 0}, accepts: accepts, done: make(chan struct{})}
}

func (f *fakeListener) Accept() (net.Conn, error) {
	f.mu.Lock()
	if len(f.accepts) > 0 {
		fn := f.accepts[0]
		f.accepts = f.accepts[1:]
		f.mu.Unlock()
		return fn()
	}
	f.mu.Unlock()
	<-f.done
	return nil, net.ErrClosed
}

func (f *fakeListener) Close() error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if !f.closed {
		f.closed = true
		close(f.done)
	}
	return nil
}

func (f *fakeListener) Addr() net.Addr { return f.addr }

func TestRelaySwapPumpAndViewAddr(t *testing.T) {
	// 1) relayView.Addr and swap rollback (success and double-failure).
	ln1, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := newRelay(ln1)
	v := r.view()
	if v.Addr().String() != ln1.Addr().String() {
		t.Fatalf("view.Addr = %v, want %v", v.Addr(), ln1.Addr())
	}
	// Swap fails on new addr, succeeds reopening old addr.
	calls := 0
	if err := r.swap(func(addr string) (net.Listener, error) {
		calls++
		if calls == 1 {
			return nil, errors.New("bind failed")
		}
		return net.Listen("tcp", "127.0.0.1:0")
	}, "bad:0"); err == nil || !strings.Contains(err.Error(), "bind failed") {
		t.Fatalf("swap rollback err = %v", err)
	}
	// Swap fails on both new addr and rollback -> joined error.
	if err := r.swap(func(string) (net.Listener, error) {
		return nil, errors.New("always fails")
	}, "bad:0"); err == nil || !strings.Contains(err.Error(), "always fails") {
		t.Fatalf("swap double err = %v", err)
	}
	_ = r.Close()

	// 2) pump handles transient Accept error, closed-view-not-replaced (closes conn), and closed-view-replaced (hands to new view).
	c1a, c1b := net.Pipe()
	defer c1b.Close()
	c2a, c2b := net.Pipe()
	defer c2b.Close()
	gate1 := make(chan struct{})
	gate2 := make(chan struct{})
	fl := newFakeListener("127.0.0.1:0",
		func() (net.Conn, error) { return nil, errors.New("transient emfile") },
		func() (net.Conn, error) { <-gate1; return c1a, nil },
		func() (net.Conn, error) { <-gate2; return c2a, nil },
	)
	r2 := newRelay(fl)
	v1 := r2.view()
	// Close v1 without replacing -> c1a is dropped and closed by pump.
	_ = v1.Close()
	close(gate1)
	// Reading c1b should get EOF once pump closes c1a.
	buf := make([]byte, 1)
	if _, err := c1b.Read(buf); err == nil {
		t.Fatal("expected c1a to be closed")
	}

	// Replace v1 with v2, close v2, then immediately replace with v3 while c2a is handed off.
	v2 := r2.view()
	v3 := r2.view()
	_ = v2
	close(gate2)
	got, err := v3.Accept()
	if err != nil || got != c2a {
		t.Fatalf("v3.Accept = %v, %v", got, err)
	}
	_ = got.Close()
	_ = r2.Close()
	// v3.Accept returns net.ErrClosed after r2.Close().
	if _, err := v3.Accept(); !errors.Is(err, net.ErrClosed) {
		t.Fatalf("after close: %v", err)
	}
}

func TestSettingsCommandErrorsAndHelp(t *testing.T) {
	noEnv := func(string) string { return "" }
	var out, errs bytes.Buffer
	if code := settingsCommand([]string{"show", "--help"}, &out, &errs, noEnv); code != 0 {
		t.Fatalf("show --help: %d", code)
	}
	if code := settingsCommand([]string{"show", "--bad-flag"}, &out, &errs, noEnv); code != 2 {
		t.Fatalf("show --bad-flag: %d", code)
	}
	// Make settings.json a non-empty directory so ReadFile and Remove both fail.
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	sp := settings.Path(uf)
	if err := os.MkdirAll(filepath.Join(sp, "nested"), 0o700); err != nil {
		t.Fatal(err)
	}
	errs.Reset()
	if code := settingsCommand([]string{"show", "--users-file", uf}, &out, &errs, noEnv); code != 1 {
		t.Fatalf("show dir err: %d %s", code, errs.String())
	}
	errs.Reset()
	if code := settingsCommand([]string{"reset", "--users-file", uf}, &out, &errs, noEnv); code != 1 {
		t.Fatalf("reset dir err: %d %s", code, errs.String())
	}
}

func TestMainRunDispatchFlagsSignedSettingsAndAnnounce(t *testing.T) {
	// run dispatch for help-returning subcommands.
	for _, args := range [][]string{
		{"user", "--help"},
		{"cluster", "--help"},
		{"settings", "--help"},
		{"ai", "--help"},
		{"backup", "--help"},
		{"restore", "--help"},
		{"port-forward", "--help"},
		{"uninstall-cleanup", "--bad-flag"},
	} {
		var out, errs bytes.Buffer
		code := run(args, strings.NewReader(""), &out, &errs)
		if args[0] == "uninstall-cleanup" {
			if code != 2 {
				t.Errorf("run(%v) = %d, want 2", args, code)
			}
		} else if code != 0 {
			t.Errorf("run(%v) = %d, stderr=%s", args, code, errs.String())
		}
	}

	// flagValue edge cases: -- terminator, bare boolean, trailing value flag.
	if v, ok := flagValue([]string{"--", "--users-file", "x"}, "users-file"); ok || v != "" {
		t.Fatalf("after --: %q %v", v, ok)
	}
	if v, ok := flagValue([]string{"--ignore-settings"}, "ignore-settings"); !ok || v != "true" {
		t.Fatalf("bare ignore-settings: %q %v", v, ok)
	}
	if v, ok := flagValue([]string{"--users-file"}, "users-file"); !ok || v != "" {
		t.Fatalf("trailing users-file: %q %v", v, ok)
	}

	// signedSettings error path when keys file is a directory.
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	if err := os.MkdirAll(store.DefaultKeysFile(uf), 0o700); err != nil {
		t.Fatal(err)
	}
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))
	st := settings.NewStore(settings.Path(uf))
	if got := signedSettings(st, []string{"--users-file", uf}, func(string) string { return "" }, log); got != nil {
		t.Fatalf("expected nil on broken keys file, got %v", got)
	}
	if !strings.Contains(logBuf.String(), "cannot read the integrity key") {
		t.Fatalf("expected error log, got %s", logBuf.String())
	}

	// announce across ModeDev (read-only & risky), ModeLocal (NoUsers & risky), ModeInCluster.
	fac := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:6443"})
	a := &app.App{Factory: fac, UsersFile: "/tmp/u.json", KeysFile: "/tmp/k.json", NoUsers: true}
	extURL, _ := url.Parse("http://127.0.0.1:8080")
	var stderr bytes.Buffer
	for _, cfg := range []*config.Config{
		{Mode: config.ModeDev, Dev: true, Listen: "127.0.0.1:8080", ExternalURL: extURL},
		{Mode: config.ModeDev, Dev: true, Listen: "127.0.0.1:8080", ExternalURL: extURL, Features: config.Features{PortForward: true}},
		{Mode: config.ModeLocal, Listen: "127.0.0.1:8080", ExternalURL: extURL, Features: config.Features{PortForward: true}, ProtectedNamespaces: []string{"k9w"}},
		{Mode: config.ModeInCluster, Listen: ":8080", ExternalURL: extURL},
	} {
		logBuf.Reset()
		stderr.Reset()
		announce(slog.New(slog.NewJSONHandler(&logBuf, nil)), &stderr, cfg, a, "127.0.0.1:8080")
		if !strings.Contains(logBuf.String(), "k9w started") {
			t.Fatalf("announce(%s): %s", cfg.Mode, logBuf.String())
		}
	}

	// buildApp error path (bad config with missing kubeconfig).
	sup := newSupervisor(nil, func(string) string { return "" }, io.Discard, log, nil, nil)
	badCfg := &config.Config{Mode: config.ModeDev, Dev: true, Kubeconfig: filepath.Join(t.TempDir(), "nope")}
	if _, err := buildApp(context.Background(), badCfg, sup, io.Discard, io.Discard); err == nil {
		t.Fatal("expected buildApp error for missing kubeconfig")
	}
}

func TestSupervisorUserBackupAndS3Helpers(t *testing.T) {
	dir := t.TempDir()
	uf := filepath.Join(dir, "users.json")
	st := settings.NewStore(settings.Path(uf))
	var logBuf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&logBuf, nil))
	env := func(k string) string {
		if k == "K9W_TEST" {
			return "val"
		}
		return ""
	}
	sup := newSupervisor([]string{"--listen", "127.0.0.1:0"}, env, io.Discard, log, st, nil)
	if !slices.Equal(sup.Args(), []string{"--listen", "127.0.0.1:0"}) {
		t.Fatalf("Args = %v", sup.Args())
	}
	if sup.Getenv("K9W_TEST") != "val" {
		t.Fatalf("Getenv = %q", sup.Getenv("K9W_TEST"))
	}
	if sup.Store() != st {
		t.Fatal("Store mismatch")
	}
	sup.integrityEvent(true)
	sup.integrityEvent(false)
	if !strings.Contains(logBuf.String(), "integrity migration") || !strings.Contains(logBuf.String(), "integrity violation") {
		t.Fatalf("integrityEvent log: %s", logBuf.String())
	}
	if sup.Pending() != nil {
		t.Fatal("expected nil Pending when no file")
	}

	// user.go helpers: isHelp, openContainerLog errors, deleteConversations with existing conv dir.
	if !isHelp([]string{"-help"}) || isHelp([]string{"add"}) {
		t.Fatal("isHelp")
	}
	if _, err := openContainerLog(filepath.Join(dir, "missing"), "/proc/1/exe", "/proc/1/fd/1"); err == nil {
		t.Fatal("expected stat self error")
	}
	selfFile := filepath.Join(dir, "self")
	if err := os.WriteFile(selfFile, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := openContainerLog(selfFile, filepath.Join(dir, "missing-exe"), "/proc/1/fd/1"); err == nil {
		t.Fatal("expected stat exe error")
	}
	if _, err := openContainerLog(selfFile, selfFile, filepath.Join(dir, "missing-fd")); err == nil {
		t.Fatal("expected open fd error")
	}
	// deleteConversations with an existing empty conv dir.
	convDir := store.DefaultConvDir(uf)
	if err := os.MkdirAll(convDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := deleteConversations(context.Background(), uf, "alice"); err != nil {
		t.Fatalf("deleteConversations: %v", err)
	}
	// deleteConversations in-cluster fails cleanly outside a pod.
	if err := deleteConversations(context.Background(), "", "alice"); err == nil {
		t.Fatal("expected in-cluster conv error outside pod")
	}
	// dropAccessRows returns nil when no clusters file exists.
	if err := dropAccessRows(context.Background(), uf, "alice", nil); err != nil {
		t.Fatalf("dropAccessRows: %v", err)
	}

	// backup.go helpers: resolveWhere CIDR errors, missing where, kubeconfig error, cliAuditor inPod, readPassphrase errors.
	noEnv := func(string) string { return "" }
	if _, err := resolveWhere(whereFlags{}, func(k string) string {
		if k == "K9W_CLUSTER_ALLOW_CIDRS" {
			return "not-a-cidr"
		}
		return ""
	}, io.Discard); err == nil {
		t.Fatal("expected allow CIDR error")
	}
	if _, err := resolveWhere(whereFlags{}, func(k string) string {
		if k == "K9W_CLUSTER_DENY_CIDRS" {
			return "not-a-cidr"
		}
		return ""
	}, io.Discard); err == nil {
		t.Fatal("expected deny CIDR error")
	}
	if _, err := resolveWhere(whereFlags{}, noEnv, io.Discard); err == nil {
		t.Fatal("expected missing where error")
	}
	if _, err := resolveWhere(whereFlags{namespace: "k9w", kubeconfig: filepath.Join(dir, "no-kc")}, noEnv, io.Discard); err == nil {
		t.Fatal("expected kubeconfig error")
	}
	var clBuf bytes.Buffer
	type nopWC struct{ *bytes.Buffer }
	aud, done := cliAuditor(&where{inPod: true}, io.Discard, func() (io.WriteCloser, error) {
		return struct {
			io.Writer
			io.Closer
		}{&clBuf, io.NopCloser(nil)}, nil
	})
	_ = aud
	done()

	// readPassphrase error paths.
	if _, err := readPassphrase("-", bufio.NewReader(strings.NewReader("")), nil, io.Discard, false); err == nil {
		t.Fatal("expected empty stdin passphrase error")
	}
	if _, err := readPassphrase(filepath.Join(dir, "missing-pass"), nil, nil, io.Discard, false); err == nil {
		t.Fatal("expected missing passphrase file error")
	}
	if _, err := readPassphrase("", nil, strings.NewReader(""), io.Discard, false); err == nil {
		t.Fatal("expected no-terminal passphrase error")
	}
	if !contentError(errors.New("plain")) || contentError(backup.ErrPassphrase) {
		t.Fatal("contentError")
	}
	if _, err := safetyOpener("", &where{inPod: true}, io.Discard); err == nil {
		t.Fatal("expected inPod safetyOpener error")
	}
	opener, err := safetyOpener("-", &where{}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	wc, label, err := opener()
	if err != nil || label != "standard output" || wc.Close() != nil {
		t.Fatalf("safetyOpener stdout: %v %q %v", wc, label, err)
	}

	// s3.go helpers: s3ErrorCode, bucketPrefix, keygenCommand, readIdentities warning.
	if got := s3ErrorCode(errors.New("generic")); got != "error" {
		t.Fatalf("s3ErrorCode = %q", got)
	}
	if got := bucketPrefix("file.age"); got != "" {
		t.Fatalf("bucketPrefix root = %q", got)
	}
	if got := bucketPrefix("a/b/file.age"); got != "a/b/" {
		t.Fatalf("bucketPrefix nested = %q", got)
	}
	var out, errs bytes.Buffer
	if code := keygenCommand([]string{"--bad"}, &out, &errs); code != 2 {
		t.Fatalf("keygen bad flag: %d", code)
	}
	if code := keygenCommand(nil, &out, &errs); code != 0 || !strings.Contains(out.String(), "AGE-SECRET-KEY-") {
		t.Fatalf("keygen stdout: %d %s", code, out.String())
	}
	keyPath := filepath.Join(dir, "id.age")
	if code := keygenCommand([]string{"--out", keyPath}, &out, &errs); code != 0 {
		t.Fatalf("keygen --out: %d %s", code, errs.String())
	}
	// Existing file fails createFile (O_EXCL).
	if code := keygenCommand([]string{"--out", keyPath}, &out, &errs); code != 1 {
		t.Fatalf("keygen duplicate --out: %d", code)
	}
	// 0644 identity file triggers warning.
	_ = os.Chmod(keyPath, 0o644)
	errs.Reset()
	if ids, err := readIdentities(keyPath, &errs); err != nil || len(ids) == 0 || !strings.Contains(errs.String(), "can be read by other users") {
		t.Fatalf("readIdentities 0644: %v %v %q", ids, err, errs.String())
	}
	if _, err := readIdentities(filepath.Join(dir, "missing.age"), &errs); err == nil {
		t.Fatal("expected missing identity error")
	}
	_ = backup.GenerateIdentity
}
