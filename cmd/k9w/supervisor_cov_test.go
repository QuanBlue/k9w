package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/app"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
)

var baseArgs = []string{"--kubeconfig=/kc", "--users-file=/x/users.json", "--external-url=http://127.0.0.1:8080", "--listen=127.0.0.1:0"}

// supWithStore is a supervisor over a settings store in a temporary dir,
// logging to the returned buffer. Nothing runs.
func supWithStore(t *testing.T) (*supervisor, *settings.Store, *syncBuffer) {
	t.Helper()
	st := settings.NewStore(settings.Path(filepath.Join(t.TempDir(), "users.json")))
	logs := &syncBuffer{}
	sup := newSupervisor(baseArgs, func(string) string { return "" }, io.Discard, slog.New(slog.NewTextHandler(logs, nil)), st, nil)
	return sup, st, logs
}

func TestPendingUnreadableFile(t *testing.T) {
	sup, st, _ := supWithStore(t)
	if err := os.WriteFile(st.Path(), []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if p := sup.Pending(); p != nil {
		t.Fatalf("pending from an unreadable file: %+v", p)
	}
}

// --help prints the usage and ends serve with 0, without trying the other
// candidates.
func TestRunHelp(t *testing.T) {
	apps := &fakeApps{audit: &audit.Recorder{}, addrs: make(chan net.Addr, 1)}
	var out bytes.Buffer
	sup := newSupervisor([]string{"--help"}, func(string) string { return "" }, &out, slog.New(slog.DiscardHandler), nil, apps.build)
	if code := sup.run(context.Background(), func() {}); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if !strings.Contains(out.String(), "-listen") {
		t.Fatalf("no usage: %q", out.String())
	}
	if n, _ := apps.counts(); n != 0 {
		t.Fatalf("%d apps built", n)
	}
}

func TestPersistRollbackWithoutStore(t *testing.T) {
	sup := newSupervisor(nil, func(string) string { return "" }, io.Discard, slog.New(slog.DiscardHandler), nil, nil)
	sup.persistRollback(candidate{file: emptyFile(), rollback: true, keys: []string{"listen"}})
	if len(sup.queued) != 0 {
		t.Fatalf("queued %v", sup.queued)
	}
}

// An unusable file that was replaced (a restore) between the read and the
// quarantine stays as it is; the rollback is still audited.
func TestPersistRollbackFailedFileChanged(t *testing.T) {
	sup, st, logs := supWithStore(t)
	if err := os.WriteFile(st.Path(), []byte(`{"version":1,"values":{}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	sup.persistRollback(candidate{file: emptyFile(), rollback: true, failed: true, token: "the file before", keys: []string{"listen"}})
	if _, err := os.Stat(settings.FailedPath(st.Path())); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the replaced file was moved aside: %v", err)
	}
	if b, _ := os.ReadFile(st.Path()); string(b) != `{"version":1,"values":{}}` {
		t.Fatalf("file rewritten: %s", b)
	}
	if !strings.Contains(logs.String(), "the settings file changed while the app was started") {
		t.Fatalf("log: %s", logs.String())
	}
	if len(sup.queued) != 1 || sup.queued[0].Action != audit.SettingsRollback || sup.queued[0].Name != "listen" {
		t.Fatalf("queued %+v", sup.queued)
	}
}

// When the unusable file cannot be moved aside, it is overwritten with the
// settings that started.
func TestPersistRollbackQuarantineFails(t *testing.T) {
	sup, st, logs := supWithStore(t)
	if err := os.WriteFile(st.Path(), []byte(`{"version":1,"values":{"read-only":"false"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	// A non-empty directory where the copy goes: the rename fails.
	if err := os.MkdirAll(filepath.Join(settings.FailedPath(st.Path()), "x"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, token, err := st.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	sup.persistRollback(candidate{file: emptyFile(), rollback: true, failed: true, token: token})
	if !strings.Contains(logs.String(), "cannot move the unusable settings file aside") {
		t.Fatalf("log: %s", logs.String())
	}
	if f, err := st.Load(); err != nil || len(f.Values) != 0 {
		t.Fatalf("file not reset: %+v %v", f, err)
	}
	// No keys: one audit line with an empty detail.
	if len(sup.queued) != 1 || sup.queued[0].Detail != "" {
		t.Fatalf("queued %+v", sup.queued)
	}
}

// A rollback to settings without values (a pending change whose previous
// values were none) writes an empty map, never null.
func TestPersistRollbackNilValues(t *testing.T) {
	sup, st, _ := supWithStore(t)
	setValues(t, st, map[string]string{"read-only": "false"}, nil)
	_, token, err := st.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	sup.persistRollback(candidate{file: &settings.File{Version: settings.Version}, rollback: true, token: token, keys: []string{"read-only"}})
	// Settings without values are no file at all.
	if _, err := os.Stat(st.Path()); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("file kept: %v", err)
	}
	if f, err := st.Load(); err != nil || f.Values == nil || len(f.Values) != 0 {
		t.Fatalf("load: %+v %v", f, err)
	}
}

func TestPersistRollbackSaveFails(t *testing.T) {
	sup, st, logs := supWithStore(t)
	setValues(t, st, map[string]string{"read-only": "false"}, nil)
	_, token, err := st.Snapshot()
	if err != nil {
		t.Fatal(err)
	}
	// The lock file cannot be opened: a directory is in its place.
	_ = os.Remove(settings.LockPath(st.Path()))
	if err := os.Mkdir(settings.LockPath(st.Path()), 0o700); err != nil {
		t.Fatal(err)
	}
	sup.persistRollback(candidate{file: emptyFile(), rollback: true, token: token, keys: []string{"read-only"}})
	if !strings.Contains(logs.String(), "cannot save the restored settings") {
		t.Fatalf("log: %s", logs.String())
	}
	if f, _ := st.Load(); f.Values["read-only"] != "false" {
		t.Fatalf("file changed: %+v", f)
	}
	if len(sup.queued) != 1 {
		t.Fatalf("queued %+v", sup.queued)
	}
}

func TestFlushAuditWithoutAuditor(t *testing.T) {
	sup := newSupervisor(nil, func(string) string { return "" }, io.Discard, slog.New(slog.DiscardHandler), nil, nil)
	sup.queueRollback(candidate{keys: []string{"listen"}})
	sup.flushAudit(&generation{b: &built{}})
	if len(sup.queued) != 0 {
		t.Fatalf("queue not emptied: %+v", sup.queued)
	}
}

// A kubeconfig set in the settings that cannot be read is refused, and the
// reason goes to the log.
func TestPrepareUnreadableSettingsKubeconfig(t *testing.T) {
	sup, _, logs := supWithStore(t)
	apps := &fakeApps{}
	sup.build = apps.build
	dir := t.TempDir() // a directory is not a kubeconfig
	_, err := sup.prepare(context.Background(), &settings.File{Values: map[string]string{"kubeconfig": dir}}, nil, io.Discard)
	if err == nil || !strings.Contains(err.Error(), "kubeconfig from the settings") {
		t.Fatalf("got %v", err)
	}
	if !strings.Contains(logs.String(), "settings: reading the kubeconfig") {
		t.Fatalf("log: %s", logs.String())
	}
	if n, _ := apps.counts(); n != 0 {
		t.Fatalf("%d apps built", n)
	}
}

// Another host on the running server's port that cannot be swapped in: the
// new app is released and the error returned.
func TestPrepareSwapFails(t *testing.T) {
	sup, _, _ := supWithStore(t)
	apps := &fakeApps{}
	sup.build = apps.build
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	cur := &generation{cfg: &config.Config{Listen: "127.0.0.1:8099"}, relay: newRelay(ln)}
	defer cur.relay.Close()
	sup.listen = func(string) (net.Listener, error) {
		return nil, &net.OpError{Op: "listen", Net: "tcp", Err: os.NewSyscallError("bind", syscall.EADDRINUSE)}
	}
	f := &settings.File{Values: map[string]string{"listen": "0.0.0.0:8099"}}
	_, err = sup.prepare(context.Background(), f, cur, io.Discard)
	if !errors.Is(err, syscall.EADDRINUSE) {
		t.Fatalf("got %v", err)
	}
	if n, closed := apps.counts(); n != 1 || closed != 1 {
		t.Fatalf("built %d, closed %d", n, closed)
	}
}

func TestRetireShutdownTimesOut(t *testing.T) {
	logs := &syncBuffer{}
	sup := newSupervisor(nil, func(string) string { return "" }, io.Discard, slog.New(slog.NewTextHandler(logs, nil)), nil, nil)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	closed := false
	old := &generation{relay: newRelay(ln), b: &built{
		stop:  func(context.Context) error { return context.DeadlineExceeded },
		close: func() { closed = true },
	}}
	sup.retire(old, nil)
	if !closed || !strings.Contains(logs.String(), "shutdown did not finish") {
		t.Fatalf("closed %v, log %s", closed, logs.String())
	}
	if _, err := net.Dial("tcp", ln.Addr().String()); err == nil {
		t.Fatal("the socket of the last generation is still open")
	}
}

// The socket fails for good: the server ends and so does the process, with 1.
func TestRunServerFails(t *testing.T) {
	gate := make(chan struct{})
	fl := newFakeListener("127.0.0.1:0", func() (net.Conn, error) { <-gate; return nil, net.ErrClosed })
	apps := &fakeApps{audit: &audit.Recorder{}, addrs: make(chan net.Addr, 1)}
	logs := &syncBuffer{}
	sup := newSupervisor(baseArgs, func(string) string { return "" }, io.Discard, slog.New(slog.NewTextHandler(logs, nil)), nil, apps.build)
	sup.listen = func(string) (net.Listener, error) { return fl, nil }
	done := make(chan int, 1)
	go func() { done <- sup.run(context.Background(), func() {}) }()
	select {
	case <-apps.addrs:
	case <-time.After(5 * time.Second):
		t.Fatal("no start")
	}
	close(gate)
	select {
	case code := <-done:
		if code != 1 {
			t.Fatalf("exit %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("run did not end")
	}
	if !strings.Contains(logs.String(), "server failed") {
		t.Fatalf("log: %s", logs.String())
	}
	if n, closed := apps.counts(); n != 1 || closed != 1 {
		t.Fatalf("built %d, closed %d", n, closed)
	}
}

// srvApps is fakeApps that also hands the test each generation's server.
type srvApps struct {
	fakeApps
	srvs chan *http.Server
}

func (s *srvApps) build(ctx context.Context, cfg *config.Config, sup *supervisor) (*built, error) {
	b, err := s.fakeApps.build(ctx, cfg, sup)
	if err == nil {
		s.srvs <- b.srv
	}
	return b, err
}

// A server that reports it was closed while it is the current one does not
// end the loop: only a retired server returns that.
func TestRunIgnoresServerClosed(t *testing.T) {
	st := settings.NewStore(filepath.Join(t.TempDir(), "settings.json"))
	now := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	setValues(t, st, map[string]string{}, &settings.Pending{
		Previous: map[string]string{}, Deadline: now.Add(time.Hour), Keys: []string{"session-idle-timeout"},
	})
	apps := &srvApps{fakeApps: fakeApps{audit: &audit.Recorder{}, addrs: make(chan net.Addr, 4)}, srvs: make(chan *http.Server, 4)}
	sup := newSupervisor(baseArgs, func(string) string { return "" }, io.Discard, slog.New(slog.DiscardHandler), st, apps.build)
	tick := make(chan struct{}, 64)
	sup.now = func() time.Time {
		select {
		case tick <- struct{}{}:
		default:
		}
		return now
	}
	var rekeys atomic.Int32
	sup.rekey = func() { rekeys.Add(1) }
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan int, 1)
	go func() { done <- sup.run(ctx, func() {}) }()
	srv := <-apps.srvs
	addr := <-apps.addrs
	// Wait for start (candidatesFrom + activate) and iteration 1's pendingTimer.
	for range 3 {
		<-tick
	}
	if err := srv.Close(); err != nil {
		t.Fatal(err)
	}
	// Wait until run receives ErrServerClosed, continues, and enters iteration 2's pendingTimer.
	<-tick
	// The loop goes on: a restart still works (and reads the keys again).
	sup.Restart("test")
	h := &harness{t: t}
	h.waitFor(addr, "gen=2 idle=30m0s")
	if rekeys.Load() != 1 {
		t.Fatalf("rekey ran %d times", rekeys.Load())
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("exit %d", code)
	}
}

// A shutdown during the wait between two tries of the start after a restore
// ends the process normally.
func TestRestoreBackoffInterruptedByShutdown(t *testing.T) {
	h := startSup(t, nil)
	h.waitFor(h.addr, "gen=1 idle=30m0s")
	var rekeys atomic.Int32
	h.sup.rekey = func() { rekeys.Add(1) }
	h.sup.restoreBackoff = []time.Duration{time.Hour}
	tried := make(chan struct{}, 1)
	h.apps.setFail(func(*config.Config) error {
		select {
		case tried <- struct{}{}:
		default:
		}
		return errors.New("the API server is not ready")
	})
	h.sup.Restart(app.RestoreReason)
	select {
	case <-tried:
	case <-time.After(5 * time.Second):
		t.Fatal("no try")
	}
	if code := h.stop(); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if rekeys.Load() != 1 {
		t.Fatalf("rekey ran %d times", rekeys.Load())
	}
}
