package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/app"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/settings"
)

// fakeApps builds generations that answer "gen=N idle=D" and can be told to fail.
type fakeApps struct {
	mu     sync.Mutex
	n      int
	closed int
	stops  int
	fail   func(*config.Config) error
	audit  *audit.Recorder
	addrs  chan net.Addr
}

func (f *fakeApps) build(_ context.Context, cfg *config.Config, _ *supervisor) (*built, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != nil {
		if err := f.fail(cfg); err != nil {
			return nil, err
		}
	}
	f.n++
	id := f.n
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, "gen=%d idle=%s", id, cfg.SessionIdle)
	})}
	return &built{
		srv:   srv,
		stop:  func(ctx context.Context) error { f.mu.Lock(); f.stops++; f.mu.Unlock(); return srv.Shutdown(ctx) },
		close: func() { f.mu.Lock(); f.closed++; f.mu.Unlock() },
		audit: f.audit,
		announce: func(a net.Addr) {
			select {
			case f.addrs <- a:
			default:
			}
		},
	}, nil
}

func (f *fakeApps) setFail(fn func(*config.Config) error) {
	f.mu.Lock()
	f.fail = fn
	f.mu.Unlock()
}

func (f *fakeApps) counts() (n, closed int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.n, f.closed
}

// testBase is where the supervisor's clock stands until a test moves it.
// Deadlines in these tests are relative to it, so a slow machine cannot make
// a pending change expire before the test looks at it.
var testBase = time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)

type testClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *testClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *testClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type harness struct {
	clk    *testClock
	t      *testing.T
	sup    *supervisor
	apps   *fakeApps
	st     *settings.Store
	addr   net.Addr
	cancel context.CancelFunc
	done   chan int
}

func startSup(t *testing.T, pre func(*settings.Store), args ...string) *harness {
	t.Helper()
	dir := t.TempDir()
	users := filepath.Join(dir, "users.json")
	st := settings.NewStore(settings.Path(users))
	if pre != nil {
		pre(st)
	}
	apps := &fakeApps{audit: &audit.Recorder{}, addrs: make(chan net.Addr, 16)}
	all := append([]string{"--kubeconfig=/kc", "--users-file=" + users, "--external-url=http://127.0.0.1:8080", "--listen=127.0.0.1:0"}, args...)
	sup := newSupervisor(all, func(string) string { return "" }, io.Discard, slog.New(slog.DiscardHandler), st, apps.build)
	clk := &testClock{t: testBase}
	sup.now = clk.Now
	sup.restartTimeout = time.Second
	sup.exitTimeout = time.Second
	sup.restoreBackoff = []time.Duration{10 * time.Millisecond, 10 * time.Millisecond}
	ctx, cancel := context.WithCancel(context.Background())
	h := &harness{clk: clk, t: t, sup: sup, apps: apps, st: st, cancel: cancel, done: make(chan int, 1)}
	go func() { h.done <- sup.run(ctx, func() {}) }()
	select {
	case h.addr = <-apps.addrs:
	case code := <-h.done:
		t.Fatalf("run exited with %d", code)
	case <-time.After(5 * time.Second):
		t.Fatal("no start")
	}
	t.Cleanup(func() { h.stop() })
	return h
}

func (h *harness) stop() int {
	h.cancel()
	select {
	case code := <-h.done:
		h.done <- code
		return code
	case <-time.After(5 * time.Second):
		h.t.Error("run did not return")
		return -1
	}
}

var noKeepAlive = &http.Client{Transport: &http.Transport{DisableKeepAlives: true}, Timeout: 2 * time.Second}

func get(addr net.Addr) string {
	r, err := noKeepAlive.Get("http://" + addr.String() + "/")
	if err != nil {
		return "error: " + err.Error()
	}
	defer r.Body.Close()
	b, _ := io.ReadAll(r.Body)
	return string(b)
}

// waitFor polls until the server at addr answers want.
func (h *harness) waitFor(addr net.Addr, want string) {
	h.t.Helper()
	var got string
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		if got = get(addr); got == want {
			return
		}
	}
	h.t.Fatalf("answer %q, want %q", got, want)
}

func setValues(t *testing.T, st *settings.Store, kv map[string]string, p *settings.Pending) {
	t.Helper()
	if _, err := st.Update(func(f *settings.File) error {
		for k, v := range kv {
			f.Values[k] = v
		}
		f.Pending = p
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func rollbacks(h *harness) []string {
	var out []string
	for _, e := range h.apps.audit.Events() {
		if e.Action == audit.SettingsRollback {
			out = append(out, e.Name)
		}
	}
	return out
}

func TestRestartReusesTheListener(t *testing.T) {
	h := startSup(t, nil)
	h.waitFor(h.addr, "gen=1 idle=12h0m0s")
	t0 := h.sup.RestartedAt()

	h.clk.Advance(time.Second)
	setValues(t, h.st, map[string]string{"session-idle-timeout": "45m"}, nil)
	h.sup.Restart("test")
	h.waitFor(h.addr, "gen=2 idle=45m0s")
	if !h.sup.RestartedAt().After(t0) {
		t.Fatal("RestartedAt did not move")
	}
	// No new announce with a different address: the socket is the same.
	select {
	case a := <-h.apps.addrs:
		if a.String() != h.addr.String() {
			t.Fatalf("address changed to %v", a)
		}
	default:
		t.Fatal("no announce for the new generation")
	}
	if code := h.stop(); code != 0 {
		t.Fatalf("exit %d", code)
	}
	if n, closed := h.apps.counts(); n < 2 || closed != n {
		t.Fatalf("built %d, closed %d", n, closed)
	}
	if got := rollbacks(h); len(got) != 0 {
		t.Fatalf("rollbacks %v", got)
	}
}

// A reload after a restore that fails at first is tried again.
func TestRestoreReloadRetries(t *testing.T) {
	h := startSup(t, nil)
	var tries int
	h.apps.setFail(func(*config.Config) error {
		if tries++; tries <= 2 {
			return errors.New("the API server is not ready")
		}
		return nil
	})
	h.sup.Restart(app.RestoreReason)
	h.waitFor(h.addr, "gen=2 idle=12h0m0s")
}

// A reload after a restore never falls back to the running generation or its
// settings (they are the replaced ones): when nothing starts, the process
// exits non-zero and the restored settings stay on disk.
func TestRestoreReloadNeverFallsBackAndExits(t *testing.T) {
	h := startSup(t, nil)
	h.apps.setFail(func(c *config.Config) error {
		if c.SessionIdle == 45*time.Minute {
			return errors.New("boom")
		}
		return nil
	})
	// The restored settings.json, which this build cannot start with.
	setValues(t, h.st, map[string]string{"session-idle-timeout": "45m"}, nil)
	h.sup.Restart(app.RestoreReason)
	select {
	case code := <-h.done:
		h.done <- code
		if code != 1 {
			t.Fatalf("exit %d, want 1", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still running on the replaced state")
	}
	if f, _ := h.st.Load(); f.Values["session-idle-timeout"] != "45m" {
		t.Fatalf("the restored settings were reverted: %+v", f.Values)
	}
	if got := rollbacks(h); len(got) != 0 {
		t.Fatalf("rollbacks %v", got)
	}
}

func TestFailedRestartFallsBackToTheRunningSettings(t *testing.T) {
	h := startSup(t, nil)
	h.apps.setFail(func(c *config.Config) error {
		if !c.Features.ReadOnly {
			return errors.New("boom")
		}
		return nil
	})
	setValues(t, h.st, map[string]string{"read-only": "false"}, nil)
	h.sup.Restart("test")
	h.waitFor(h.addr, "gen=2 idle=12h0m0s") // the old settings, in a new generation
	if f, _ := h.st.Load(); len(f.Values) != 0 {
		t.Fatalf("file not reverted: %+v", f)
	}
	if got := rollbacks(h); len(got) != 1 || got[0] != "read-only" {
		t.Fatalf("rollback audit %v", got)
	}
}

func TestFailedListenFallsBack(t *testing.T) {
	h := startSup(t, nil)
	setValues(t, h.st, map[string]string{"listen": "127.0.0.1:99999", "session-idle-timeout": "45m"},
		&settings.Pending{Previous: map[string]string{}, Deadline: testBase.Add(time.Hour), Keys: []string{"listen"}})
	h.sup.Restart("test")
	h.waitFor(h.addr, "gen=3 idle=12h0m0s") // gen 2 was built, then failed to listen
	f, _ := h.st.Load()
	if len(f.Values) != 0 || f.Pending != nil {
		t.Fatalf("file not reverted: %+v", f)
	}
	if got := rollbacks(h); len(got) != 1 || got[0] != "listen" {
		t.Fatalf("rollback audit %v", got)
	}
}

func TestNothingStartsKeepsTheRunningServer(t *testing.T) {
	h := startSup(t, nil, "--session-idle-timeout=40m")
	setValues(t, h.st, map[string]string{"session-idle-timeout": "45m"}, nil)
	h.apps.setFail(func(*config.Config) error { return errors.New("boom") })
	h.sup.Restart("test")
	time.Sleep(200 * time.Millisecond)
	if got := get(h.addr); got != "gen=1 idle=40m0s" {
		t.Fatalf("the running server changed: %q", got)
	}
	f, _ := h.st.Load()
	if len(f.Values) != 0 {
		t.Fatalf("file does not match the running server: %+v", f)
	}
}

func TestAddressChange(t *testing.T) {
	h := startSup(t, nil)
	old := h.addr
	setValues(t, h.st, map[string]string{"listen": "localhost:0"}, nil)
	h.sup.Restart("test")
	var next net.Addr
	select {
	case next = <-h.apps.addrs:
	case <-time.After(5 * time.Second):
		t.Fatal("no new generation")
	}
	if next.String() == old.String() {
		t.Fatal("same address")
	}
	h.waitFor(next, "gen=2 idle=12h0m0s")
	for end := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if strings.HasPrefix(get(old), "error") {
			break
		}
		if time.Now().After(end) {
			t.Fatal("the old address still answers")
		}
	}
}

func TestUnconfirmedChangeRollsBack(t *testing.T) {
	deadline := testBase.Add(400 * time.Millisecond)
	h := startSup(t, func(st *settings.Store) {
		setValues(t, st, map[string]string{"session-idle-timeout": "45m"},
			&settings.Pending{Previous: map[string]string{}, Deadline: deadline, Keys: []string{"session-idle-timeout"}})
	})
	h.waitFor(h.addr, "gen=1 idle=45m0s")
	h.clk.Advance(time.Second) // past the deadline; the armed timer fires and rolls back
	h.waitFor(h.addr, "gen=2 idle=12h0m0s")
	if f, _ := h.st.Load(); len(f.Values) != 0 || f.Pending != nil {
		t.Fatalf("file after rollback: %+v", f)
	}
	if got := rollbacks(h); len(got) != 1 || got[0] != "session-idle-timeout" {
		t.Fatalf("rollback audit %v", got)
	}
}

func TestConfirmedChangeStays(t *testing.T) {
	h := startSup(t, func(st *settings.Store) {
		setValues(t, st, map[string]string{"session-idle-timeout": "45m"},
			&settings.Pending{Previous: map[string]string{}, Deadline: testBase.Add(400 * time.Millisecond), Keys: []string{"session-idle-timeout"}})
	})
	h.waitFor(h.addr, "gen=1 idle=45m0s")
	if p := h.sup.Pending(); p == nil {
		t.Fatal("no pending")
	}
	if err := h.sup.Confirm(); err != nil {
		t.Fatal(err)
	}
	if err := h.sup.Confirm(); !errors.Is(err, settings.ErrNothingPending) {
		t.Fatalf("second confirm: %v", err)
	}
	h.clk.Advance(time.Second)         // past the deadline: a confirmed change must stay
	time.Sleep(700 * time.Millisecond) // longer than the armed timer
	if got := get(h.addr); got != "gen=1 idle=45m0s" {
		t.Fatalf("confirmed change was rolled back: %q", got)
	}
	if n, _ := h.apps.counts(); n != 1 {
		t.Fatalf("%d generations", n)
	}
}

func TestExpiredPendingAtStart(t *testing.T) {
	h := startSup(t, func(st *settings.Store) {
		setValues(t, st, map[string]string{"session-idle-timeout": "45m"},
			&settings.Pending{Previous: map[string]string{"read-only": "true"}, Deadline: testBase.Add(-time.Minute), Keys: []string{"session-idle-timeout"}})
	})
	h.waitFor(h.addr, "gen=1 idle=12h0m0s")
	f, _ := h.st.Load()
	if f.Pending != nil || f.Values["read-only"] != "true" || len(f.Values) != 1 {
		t.Fatalf("file: %+v", f)
	}
	if got := rollbacks(h); len(got) != 1 {
		t.Fatalf("rollback audit %v", got)
	}
}

func TestUnusableFileAtStart(t *testing.T) {
	var path string
	h := startSup(t, func(st *settings.Store) {
		path = st.Path()
		if err := os.WriteFile(path, []byte(`{"version":1,"values":{"Not A Key":"x"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	h.waitFor(h.addr, "gen=1 idle=12h0m0s")
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("the unusable file is still in place: %v", err)
	}
	if _, err := os.Stat(path + ".failed"); err != nil {
		t.Fatalf("no copy kept: %v", err)
	}
}

func TestInvalidValuesAtStartFallBackToNoSettings(t *testing.T) {
	h := startSup(t, func(st *settings.Store) {
		setValues(t, st, map[string]string{"session-idle-timeout": "1s"}, nil)
	})
	h.waitFor(h.addr, "gen=1 idle=12h0m0s")
	if _, err := os.Stat(h.st.Path() + ".failed"); err != nil {
		t.Fatalf("no copy kept: %v", err)
	}
}

func TestStartFailsWithoutSettings(t *testing.T) {
	apps := &fakeApps{audit: &audit.Recorder{}, addrs: make(chan net.Addr, 1), fail: func(*config.Config) error { return errors.New("boom") }}
	var out strings.Builder
	sup := newSupervisor([]string{"--kubeconfig=/kc", "--users-file=/x/users.json", "--external-url=http://127.0.0.1:8080"},
		func(string) string { return "" }, &out, slog.New(slog.DiscardHandler), nil, apps.build)
	if code := sup.run(context.Background(), func() {}); code != 1 || !strings.Contains(out.String(), "k9w: local mode: boom") {
		t.Fatalf("%d %q", code, out.String())
	}
	if sup.Pending() != nil || sup.Confirm() == nil {
		t.Fatal("no store: nothing pending")
	}
}

func TestSettingsStore(t *testing.T) {
	env := func(string) string { return "" }
	for _, tt := range []struct {
		args []string
		want string
	}{
		{[]string{"--users-file=/a/users.json"}, "/a/settings.json"},
		{[]string{"-users-file", "/b/u.json", "--listen=x"}, "/b/settings.json"},
		{[]string{"--users-file=/a/users.json", "--ignore-settings"}, ""},
		{[]string{"--ignore-settings=true", "--users-file=/a/users.json"}, ""},
		{[]string{"--ignore-settings=false", "--users-file=/a/users.json"}, "/a/settings.json"},
		{[]string{"--dev-kubeconfig"}, ""},
	} {
		st := settingsStore(tt.args, env)
		switch {
		case tt.want == "" && st != nil:
			t.Errorf("%v: store %s", tt.args, st.Path())
		case tt.want != "" && (st == nil || st.Path() != tt.want):
			t.Errorf("%v: want %s", tt.args, tt.want)
		}
	}
	if st := settingsStore(nil, func(k string) string {
		if k == "K9W_USERS_FILE" {
			return "/env/users.json"
		}
		return ""
	}); st == nil || st.Path() != "/env/settings.json" {
		t.Fatal("env users file")
	}
}

func TestRelaySwitchesViews(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	r := newRelay(ln)
	defer r.Close()
	v1 := r.view()
	accept := func(v *relayView) chan error {
		c := make(chan error, 1)
		go func() {
			conn, err := v.Accept()
			if err == nil {
				conn.Close()
			}
			c <- err
		}()
		return c
	}
	a1 := accept(v1)
	c, err := net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	c.Close()
	if err := <-a1; err != nil {
		t.Fatal(err)
	}
	// A new view takes over; the old one ends, the socket stays open.
	a1 = accept(v1)
	v2 := r.view()
	if err := <-a1; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("old view: %v", err)
	}
	a2 := accept(v2)
	c, err = net.Dial("tcp", ln.Addr().String())
	if err != nil {
		t.Fatalf("socket closed with the view: %v", err)
	}
	c.Close()
	if err := <-a2; err != nil {
		t.Fatal(err)
	}
	// Closing the socket ends the current view.
	a2 = accept(v2)
	r.Close()
	if err := <-a2; !errors.Is(err, net.ErrClosed) {
		t.Fatalf("after close: %v", err)
	}
}

// Restart requests merge while one is queued, and a restore's reload wins: a
// settings restart queued first does not swallow it (critic, audit run-3).
func TestRestartReasonsMergeRestoreFirst(t *testing.T) {
	s := &supervisor{restartc: make(chan string, 1)}
	s.Restart("settings change")
	s.Restart(app.RestoreReason)
	s.Restart("settings change")
	if got := <-s.restartc; got != app.RestoreReason {
		t.Fatalf("queued %q, want the restore's reload", got)
	}
	s.Restart("a")
	s.Restart("b")
	if got := <-s.restartc; got != "b" {
		t.Fatalf("queued %q, want the latest", got)
	}
	select {
	case got := <-s.restartc:
		t.Fatalf("a second request is queued: %q", got)
	default:
	}
}

// A restore lands (it writes settings.json outside the store) while the
// rollback of an unconfirmed change is built. The rollback must not write the
// old settings over the restored file: the reload that follows the restore
// has to start from it.
func TestRestoreDuringPendingConfirmKeepsTheRestoredSettings(t *testing.T) {
	h := startSup(t, func(st *settings.Store) {
		setValues(t, st, map[string]string{"session-idle-timeout": "45m"},
			&settings.Pending{Previous: map[string]string{}, Deadline: testBase.Add(400 * time.Millisecond), Keys: []string{"session-idle-timeout"}})
	})
	h.waitFor(h.addr, "gen=1 idle=45m0s")
	var once sync.Once
	h.apps.setFail(func(c *config.Config) error {
		if c.SessionIdle == config.DefaultSessionIdle { // the rollback's build
			once.Do(func() {
				// The restored settings.json, which the restore watch then asks to reload.
				if _, err := h.st.Update(func(f *settings.File) error {
					f.Values, f.Pending = map[string]string{"session-idle-timeout": "10m"}, nil
					return nil
				}); err != nil {
					t.Error(err)
				}
				h.sup.Restart(app.RestoreReason)
			})
		}
		return nil
	})
	h.clk.Advance(time.Second) // past the deadline: the timer rolls the change back
	h.waitFor(h.addr, "gen=3 idle=10m0s")
	if f, _ := h.st.Load(); f.Values["session-idle-timeout"] != "10m" || len(f.Values) != 1 || f.Pending != nil {
		t.Fatalf("the restored settings were overwritten: %+v", f)
	}
}

// The same when the restart cannot start anything: the rewrite that makes the
// file match the running settings must not replace a restored file.
func TestRestoreDuringFailedRestartKeepsTheRestoredSettings(t *testing.T) {
	h := startSup(t, nil)
	h.waitFor(h.addr, "gen=1 idle=12h0m0s")
	var once sync.Once
	h.apps.setFail(func(c *config.Config) error {
		once.Do(func() {
			if _, err := h.st.Update(func(f *settings.File) error {
				f.Values, f.Pending = map[string]string{"session-idle-timeout": "10m"}, nil
				return nil
			}); err != nil {
				t.Error(err)
			}
			h.sup.Restart(app.RestoreReason)
		})
		if c.SessionIdle == 10*time.Minute { // the restored settings start
			return nil
		}
		return errors.New("boom")
	})
	setValues(t, h.st, map[string]string{"read-only": "false"}, nil)
	h.sup.Restart("test")
	h.waitFor(h.addr, "gen=2 idle=10m0s")
	if f, _ := h.st.Load(); f.Values["session-idle-timeout"] != "10m" || len(f.Values) != 1 {
		t.Fatalf("the restored settings were overwritten: %+v", f)
	}
}

const execKubeconfig = `apiVersion: v1
kind: Config
current-context: c
clusters:
- name: c
  cluster: {server: "https://127.0.0.1:6443"}
users:
- name: u
  user:
    exec: {apiVersion: client.authentication.k8s.io/v1, command: /bin/true}
contexts:
- name: c
  context: {cluster: c, user: u}
`

// A kubeconfig set on the web passed the policy when it was saved, but the
// file is read again at every restart. If it now signs in with a command, the
// restart refuses it and falls back like for any other bad setting.
func TestRestartRefusesAWebKubeconfigThatNowRunsACommand(t *testing.T) {
	h := startSup(t, nil)
	h.waitFor(h.addr, "gen=1 idle=12h0m0s")
	kc := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kc, []byte(execKubeconfig), 0o600); err != nil {
		t.Fatal(err)
	}
	setValues(t, h.st, map[string]string{"kubeconfig": kc, "session-idle-timeout": "45m"}, nil)
	h.sup.Restart("test")
	h.waitFor(h.addr, "gen=2 idle=12h0m0s") // the settings before it, not 45m
	if f, _ := h.st.Load(); len(f.Values) != 0 {
		t.Fatalf("file not reverted: %+v", f)
	}
	got := rollbacks(h)
	if len(got) != 1 || !strings.Contains(got[0], "kubeconfig") {
		t.Fatalf("rollback audit %v", got)
	}
}

// The supervisor's loop may be busy (a restart, a restore's backoff) when the
// deadline passes; a confirm that arrives meanwhile does not keep the change.
func TestConfirmAfterTheDeadlineIsRefused(t *testing.T) {
	h := startSup(t, func(st *settings.Store) {
		setValues(t, st, map[string]string{"session-idle-timeout": "45m"},
			&settings.Pending{Previous: map[string]string{}, Deadline: testBase.Add(400 * time.Millisecond), Keys: []string{"session-idle-timeout"}})
	})
	h.waitFor(h.addr, "gen=1 idle=45m0s")
	h.clk.Advance(time.Second) // past the deadline; the armed timer has not fired yet
	if err := h.sup.Confirm(); !errors.Is(err, settings.ErrExpired) {
		t.Fatalf("confirm: %v", err)
	}
	h.waitFor(h.addr, "gen=2 idle=12h0m0s") // rolled back all the same
}
