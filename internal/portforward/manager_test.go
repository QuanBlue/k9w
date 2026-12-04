package portforward

import (
	"context"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type clock struct{ now atomic.Int64 }

func newClock() *clock {
	c := &clock{}
	c.now.Store(time.Date(2026, 3, 1, 12, 0, 0, 0, time.UTC).UnixNano())
	return c
}

func (c *clock) Now() time.Time          { return time.Unix(0, c.now.Load()) }
func (c *clock) advance(d time.Duration) { c.now.Add(int64(d)) }

type stops struct {
	mu   sync.Mutex
	list []string
}

func (s *stops) add(i Info, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.list = append(s.list, i.User+" "+i.Target.Pod+" "+reason)
}

func (s *stops) all() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := slices.Clone(s.list)
	slices.Sort(out)
	return out
}

// newTestManager starts a manager whose sweeper does not run on its own.
func newTestManager(t *testing.T, o Options) *Manager {
	t.Helper()
	if o.Sweep == 0 {
		o.Sweep = time.Hour
	}
	m := New(o)
	t.Cleanup(m.Close)
	return m
}

// find, list and stop are lookup, List and Stop of a Manager that does not
// share its forwards, where they cannot fail.
func find(m *Manager, token string) *forward {
	f, _ := m.lookup(context.Background(), token)
	return f
}

func list(m *Manager, user string) []Info {
	l, _ := m.List(context.Background(), user)
	return l
}

func stop(m *Manager, user, id string) bool {
	ok, _ := m.Stop(context.Background(), user, id)
	return ok
}

func noDial(context.Context) (net.Conn, error) { return nil, errors.New("no pod in this test") }

func spec(user, pod string) Spec {
	return Spec{User: user, Session: "session-" + user, Target: Target{Namespace: "default", Pod: pod, Port: 8080}, Dial: noDial}
}

func create(t *testing.T, m *Manager, s Spec) (Info, string) {
	t.Helper()
	info, token, err := m.Create(context.Background(), s)
	if err != nil {
		t.Fatal(err)
	}
	return info, token
}

func TestTokens(t *testing.T) {
	m := newTestManager(t, Options{MaxPerUser: 100, MaxTotal: 100})
	tokens, ids := map[string]bool{}, map[string]bool{}
	for i := range 20 {
		info, token := create(t, m, spec("alice", fmt.Sprintf("web-%d", i)))
		raw, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || len(raw) != 32 || len(token) != tokenLen {
			t.Fatalf("token of %d characters: %v", len(token), err)
		}
		if b, err := hex.DecodeString(info.ID); err != nil || len(b) != 8 {
			t.Fatalf("id %q", info.ID)
		}
		if tokens[token] || ids[info.ID] {
			t.Fatal("a token or id repeated")
		}
		tokens[token], ids[info.ID] = true, true
		if strings.Contains(fmt.Sprintf("%+v", info), token) {
			t.Fatal("Info holds the token")
		}
		f := find(m, token)
		if f == nil || f.id != info.ID {
			t.Fatalf("lookup %v", f)
		}
		// Only the hash is kept.
		if string(f.token[:]) == token[:len(f.token)] {
			t.Fatal("the token itself is kept")
		}
		for _, bad := range []string{"", token[:tokenLen-1], token + "x", strings.Repeat("A", tokenLen)} {
			if find(m, bad) != nil {
				t.Fatalf("lookup accepted %q", bad)
			}
		}
	}
}

func TestCreateRefusesAndCapsLifetime(t *testing.T) {
	c := newClock()
	m := newTestManager(t, Options{Now: c.Now})
	for name, change := range map[string]func(*Spec){
		"no user":      func(s *Spec) { s.User = "" },
		"no dialer":    func(s *Spec) { s.Dial = nil },
		"no pod":       func(s *Spec) { s.Target.Pod = "" },
		"port 0":       func(s *Spec) { s.Target.Port = 0 },
		"port too big": func(s *Spec) { s.Target.Port = 65536 },
		"expired":      func(s *Spec) { s.Expires = c.Now() },
	} {
		s := spec("alice", "web")
		change(&s)
		if _, token, err := m.Create(context.Background(), s); err == nil || token != "" {
			t.Errorf("%s: accepted", name)
		}
	}
	for _, expires := range []time.Time{{}, c.Now().Add(48 * time.Hour)} {
		s := spec("alice", "web")
		s.Expires = expires
		info, _ := create(t, m, s)
		if !info.Expires.Equal(c.Now().Add(MaxLifetime)) {
			t.Errorf("expires %v", info.Expires)
		}
	}
}

func TestLimits(t *testing.T) {
	m := newTestManager(t, Options{MaxPerUser: 2, MaxTotal: 3})
	if per, idle := m.Limits(); per != 2 || idle != DefaultIdle {
		t.Fatalf("limits %d %v", per, idle)
	}
	first, _ := create(t, m, spec("alice", "a"))
	create(t, m, spec("alice", "b"))
	if err := m.Room(context.Background(), "alice"); !errors.Is(err, ErrUserLimit) {
		t.Fatalf("room: %v", err)
	}
	if _, _, err := m.Create(context.Background(), spec("alice", "c")); !errors.Is(err, ErrUserLimit) {
		t.Fatalf("third of one user: %v", err)
	}
	create(t, m, spec("bob", "d"))
	if _, _, err := m.Create(context.Background(), spec("carol", "e")); !errors.Is(err, ErrServerLimit) {
		t.Fatalf("fourth of the server: %v", err)
	}
	if !stop(m, "alice", first.ID) {
		t.Fatal("stop")
	}
	if err := m.Room(context.Background(), "carol"); err != nil {
		t.Fatalf("room after a stop: %v", err)
	}
}

func TestLimitsHoldUnderConcurrency(t *testing.T) {
	m := newTestManager(t, Options{MaxPerUser: 5})
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 40 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := m.Create(context.Background(), spec("alice", "web")); err == nil {
				ok.Add(1)
			}
		}()
	}
	wg.Wait()
	if ok.Load() != 5 || len(list(m, "alice")) != 5 {
		t.Fatalf("%d accepted, %d listed", ok.Load(), len(list(m, "alice")))
	}
}

func TestStop(t *testing.T) {
	var s stops
	m := newTestManager(t, Options{OnStop: s.add})
	info, token := create(t, m, spec("alice", "web"))
	if stop(m, "bob", info.ID) || find(m, token) == nil {
		t.Fatal("another user stopped it")
	}
	if !stop(m, "alice", info.ID) || stop(m, "alice", info.ID) || find(m, token) != nil {
		t.Fatal("stop did not work exactly once")
	}
	if got := s.all(); !slices.Equal(got, []string{"alice web stopped"}) {
		t.Fatalf("stops %q", got)
	}
}

func TestStopBySessionUserAndCluster(t *testing.T) {
	var s stops
	m := newTestManager(t, Options{OnStop: s.add})
	a := spec("alice", "a")
	a.Session = "one"
	b := spec("alice", "b")
	b.Session = "two"
	c := spec("bob", "c")
	c.Target.Cluster = "edge"
	d := spec("carol", "d")
	d.Session = ""
	for _, x := range []Spec{a, b, c, d} {
		create(t, m, x)
	}
	// No session must not match forwards without one.
	m.StopSession("", ReasonLogout)
	m.StopSession("one", ReasonLogout)
	if got := s.all(); !slices.Equal(got, []string{"alice a logout"}) {
		t.Fatalf("after the session: %q", got)
	}
	m.StopUser("alice", ReasonLogout)
	m.StopCluster("edge", ReasonCluster)
	want := []string{"alice a logout", "alice b logout", "bob c cluster-removed"}
	if got := s.all(); !slices.Equal(got, want) {
		t.Fatalf("stops %q", got)
	}
	if len(list(m, "carol")) != 1 {
		t.Fatal("the forward on the primary cluster went too")
	}
}

func TestListIsPerUserOldestFirst(t *testing.T) {
	c := newClock()
	m := newTestManager(t, Options{Now: c.Now})
	for _, pod := range []string{"z", "a", "m"} {
		create(t, m, spec("alice", pod))
		c.advance(time.Second)
	}
	create(t, m, spec("bob", "b"))
	var pods []string
	for _, i := range list(m, "alice") {
		pods = append(pods, i.Target.Pod)
	}
	if !slices.Equal(pods, []string{"z", "a", "m"}) || len(list(m, "nobody")) != 0 {
		t.Fatalf("list %q", pods)
	}
}

func TestIdleAndExpiry(t *testing.T) {
	c := newClock()
	var s stops
	m := newTestManager(t, Options{Now: c.Now, OnStop: s.add})
	_, idle := create(t, m, spec("alice", "idle"))
	busy := spec("alice", "busy")
	busy.Expires = c.Now().Add(40 * time.Minute)
	_, used := create(t, m, busy)

	// "busy" carries something every ten minutes, "idle" nothing.
	for range 3 {
		c.advance(10 * time.Minute)
		find(m, used).touch()
		m.Sweep(context.Background())
	}
	if find(m, idle) != nil || find(m, used) == nil {
		t.Fatalf("after 30 minutes: %q", s.all())
	}
	c.advance(10 * time.Minute)
	find(m, used).touch()
	m.Sweep(context.Background())
	if got := s.all(); !slices.Equal(got, []string{"alice busy expired", "alice idle idle"}) {
		t.Fatalf("stops %q", got)
	}
}

func TestIdleBoundary(t *testing.T) {
	c := newClock()
	m := newTestManager(t, Options{Now: c.Now})
	_, token := create(t, m, spec("alice", "web"))
	c.advance(DefaultIdle - time.Second)
	if err := m.admit(context.Background(), find(m, token)); err != nil {
		t.Fatal(err)
	}
	c.advance(time.Second)
	var ended *Ended
	if err := m.admit(context.Background(), find(m, token)); !errors.As(err, &ended) || ended.Reason != ReasonIdle {
		t.Fatalf("at the idle timeout: %v", err)
	}
}

func TestCheckAndVerify(t *testing.T) {
	c := newClock()
	var s stops
	m := newTestManager(t, Options{Now: c.Now, OnStop: s.add, VerifyEvery: time.Minute})
	var checkErr, verifyErr error
	var checks, verifies int
	x := spec("alice", "web")
	x.Check = func(context.Context) error { checks++; return checkErr }
	x.Verify = func(context.Context) error { verifies++; return verifyErr }
	_, token := create(t, m, x)
	admit := func() error { return m.admit(context.Background(), find(m, token)) }

	// Creating it has just verified it; Check runs every time.
	for range 3 {
		if err := admit(); err != nil {
			t.Fatal(err)
		}
	}
	if checks != 3 || verifies != 0 {
		t.Fatalf("%d checks, %d verifications", checks, verifies)
	}
	c.advance(time.Minute)
	for range 3 {
		if err := admit(); err != nil {
			t.Fatal(err)
		}
	}
	if verifies != 1 {
		t.Fatalf("%d verifications in one period", verifies)
	}

	// An error that is not an end refuses and keeps the forward, and a failed
	// verification is asked again.
	c.advance(time.Minute)
	verifyErr = errors.New("API server unreachable")
	if err := admit(); err == nil || find(m, token) == nil {
		t.Fatalf("transient verification error: %v", err)
	}
	if err := admit(); err == nil || verifies != 3 {
		t.Fatalf("%v after %d verifications", err, verifies)
	}
	verifyErr = nil
	checkErr = errors.New("user store busy")
	if err := admit(); err == nil || find(m, token) == nil {
		t.Fatalf("transient check error: %v", err)
	}

	checkErr = fmt.Errorf("wrapped: %w", &Ended{ReasonSession})
	if err := admit(); err == nil || find(m, token) != nil {
		t.Fatalf("end by check: %v", err)
	}
	if got := s.all(); !slices.Equal(got, []string{"alice web session-ended"}) {
		t.Fatalf("stops %q", got)
	}
}

func TestVerifyEndsForward(t *testing.T) {
	c := newClock()
	var s stops
	m := newTestManager(t, Options{Now: c.Now, OnStop: s.add})
	x := spec("alice", "web")
	x.Verify = func(context.Context) error { return &Ended{ReasonPodGone} }
	_, token := create(t, m, x)
	c.advance(DefaultVerifyEvery)
	m.Sweep(context.Background())
	if find(m, token) != nil || !slices.Equal(s.all(), []string{"alice web pod-gone"}) {
		t.Fatalf("stops %q", s.all())
	}
}

func TestRecheckCluster(t *testing.T) {
	var s stops
	m := newTestManager(t, Options{OnStop: s.add})
	for _, cluster := range []string{"", "edge"} {
		x := spec("alice", "web-"+cluster)
		x.Target.Cluster = cluster
		x.Check = func(context.Context) error { return &Ended{ReasonAccess} }
		create(t, m, x)
	}
	m.RecheckCluster(context.Background(), "edge")
	if got := s.all(); !slices.Equal(got, []string{"alice web-edge access-revoked"}) {
		t.Fatalf("stops %q", got)
	}
}

func TestSweeperRuns(t *testing.T) {
	var s stops
	m := newTestManager(t, Options{Sweep: time.Millisecond, OnStop: s.add})
	x := spec("alice", "web")
	x.Check = func(context.Context) error { return &Ended{ReasonSession} }
	create(t, m, x)
	for deadline := time.Now().Add(5 * time.Second); len(s.all()) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the sweeper did not end it")
		}
	}
}

func TestClose(t *testing.T) {
	var s stops
	m := New(Options{Sweep: time.Hour, OnStop: s.add})
	_, token := create(t, m, spec("alice", "a"))
	create(t, m, spec("bob", "b"))
	m.Close()
	m.Close()
	if got := s.all(); !slices.Equal(got, []string{"alice a shutdown", "bob b shutdown"}) {
		t.Fatalf("stops %q", got)
	}
	if find(m, token) != nil {
		t.Fatal("the token still works")
	}
	if _, _, err := m.Create(context.Background(), spec("alice", "c")); !errors.Is(err, ErrClosed) {
		t.Fatalf("create after close: %v", err)
	}
	if err := m.Room(context.Background(), "alice"); !errors.Is(err, ErrClosed) {
		t.Fatalf("room after close: %v", err)
	}
}

func TestEndClosesConnections(t *testing.T) {
	m := newTestManager(t, Options{})
	var far net.Conn
	x := spec("alice", "web")
	x.Dial = func(context.Context) (net.Conn, error) {
		near, f := net.Pipe()
		far = f
		return near, nil
	}
	info, token := create(t, m, x)
	f := find(m, token)
	conn, err := f.dial(context.Background(), "tcp", "ignored:80")
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 16)
		n, _ := far.Read(buf)
		_, _ = far.Write(buf[:n])
		_, _ = far.Write([]byte("!"))
	}()
	if _, err := conn.Write([]byte("ping")); err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	for got := 0; got < 5; {
		n, err := conn.Read(buf)
		if err != nil {
			t.Fatal(err)
		}
		got += n
	}
	if l := list(m, "alice"); len(l) != 1 || l[0].BytesIn != 4 || l[0].BytesOut != 5 {
		t.Fatalf("counted %+v", l)
	}
	stop(m, "alice", info.ID)
	if _, err := conn.Read(buf); err == nil {
		t.Fatal("the connection to the pod survived the forward")
	}
	if _, err := f.dial(context.Background(), "tcp", "ignored:80"); err == nil {
		t.Fatal("a stopped forward dialled")
	}
}

// A connection still being opened is dropped when its forward ends.
// holdConn is a pod connection whose Write returns only when released, as when
// the answer of the pod overtakes the writer.
type holdConn struct {
	net.Conn
	writing, release chan struct{}
	n                int
}

func (c *holdConn) Write([]byte) (int, error) {
	c.writing <- struct{}{}
	<-c.release
	if c.n < 4 {
		return c.n, io.ErrShortWrite
	}
	return c.n, nil
}

func TestBytesToThePodCountBeforeWriteReturns(t *testing.T) {
	for _, written := range []int{4, 1, 0} {
		m := newTestManager(t, Options{})
		near, far := net.Pipe()
		defer far.Close()
		pod := &holdConn{Conn: near, writing: make(chan struct{}), release: make(chan struct{}), n: written}
		x := spec("alice", "web")
		x.Dial = func(context.Context) (net.Conn, error) { return pod, nil }
		_, token := create(t, m, x)
		conn, err := find(m, token).dial(context.Background(), "tcp", "ignored:80")
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			_, _ = conn.Write([]byte("ping"))
		}()
		<-pod.writing
		if got := list(m, "alice")[0].BytesIn; got != 4 {
			t.Errorf("while writing: %d bytes in, want 4", got)
		}
		close(pod.release)
		<-done
		if got := list(m, "alice")[0].BytesIn; got != int64(written) {
			t.Errorf("after writing %d: %d bytes in", written, got)
		}
	}
}

func TestEndCancelsDial(t *testing.T) {
	m := newTestManager(t, Options{})
	dialling := make(chan struct{})
	x := spec("alice", "web")
	x.Dial = func(ctx context.Context) (net.Conn, error) {
		close(dialling)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	info, token := create(t, m, x)
	done := make(chan error, 1)
	f := find(m, token)
	go func() {
		_, err := f.dial(context.Background(), "tcp", "x:1")
		done <- err
	}()
	<-dialling
	stop(m, "alice", info.ID)
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("dial succeeded")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("dial still waiting")
	}
}
