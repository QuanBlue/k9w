package ws

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/kube"
)

// waitUntil polls until ok or fails the test.
func waitUntil(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(hangGuard); !ok(); time.Sleep(5 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for " + what)
		}
	}
}

// openShell starts a shell and waits until it runs.
func openShell(t *testing.T, c *websocket.Conn, id string) {
	t.Helper()
	write(t, c, execMsg(id))
	stdinFrame(t, c, id, "echo up\n")
	if _, b, ok := readAny(t, c, 2*time.Second); !ok || b == nil {
		t.Fatalf("shell %s did not start", id)
	}
}

func ended(a *recAuditor) (AuditEvent, bool) {
	for _, e := range a.events() {
		if e.Action == "exec.end" {
			return e, true
		}
	}
	return AuditEvent{}, false
}

// streams-2: closing a shell ends the process in the container (Ctrl-C, Ctrl-D
// through its terminal), whether the view or the whole socket goes.
func TestClosedShellIsHungUp(t *testing.T) {
	for name, closeIt := range map[string]func(*testing.T, *websocket.Conn){
		"close op": func(t *testing.T, c *websocket.Conn) { write(t, c, `{"op":"close","id":"s"}`) },
		"socket":   func(t *testing.T, c *websocket.Conn) { go c.Close(websocket.StatusNormalClosure, "") },
	} {
		t.Run(name, func(t *testing.T) {
			fs := &fakeStreamer{}
			aud := &recAuditor{}
			c, _ := streamServer(t, fs, func(h *Handler) {
				h.ExecEnabled, h.Auditor, h.hangupWait = true, aud, 20*time.Second
			})
			openShell(t, c, "s")
			closeIt(t, c)
			var end AuditEvent
			// Within the wait only if the process ended by itself.
			waitUntil(t, "exec.end", func() (ok bool) { end, ok = ended(aud); return })
			if in := fs.gotInput(); !strings.Contains(in, "\x03") || !strings.Contains(in, "\x04") {
				t.Fatalf("input %q: not hung up", in)
			}
			want := endClosed
			if name == "socket" {
				want = endDisconnected
			}
			if end.Outcome != want || end.Reason != want || end.ExitCode == nil || end.Duration <= 0 {
				t.Fatalf("audit %+v", end)
			}
			if first := aud.events()[0]; first.Action != "exec.start" || first.SessionID == "" || first.SessionID != end.SessionID {
				t.Fatalf("start %+v end %+v", first, end)
			}
		})
	}
}

// A program that ignores the hang-up is cut off after the wait, and input the
// user typed after the close never reaches it.
func TestHangUpGivesUp(t *testing.T) {
	fs := &fakeStreamer{ignoreHup: true}
	c, _ := streamServer(t, fs, func(h *Handler) { h.ExecEnabled, h.hangupWait = true, 100*time.Millisecond })
	openShell(t, c, "s")
	write(t, c, `{"op":"close","id":"s"}`)
	stdinFrame(t, c, "s", "echo LATE\n")
	waitUntil(t, "the exec to be cancelled", func() bool { e := fs.execs(); return len(e) == 1 && e[0].Err() != nil })
	if in := fs.gotInput(); strings.Contains(in, "LATE") || !strings.Contains(in, "\x04") {
		t.Fatalf("input %q", in)
	}
}

// streams-8: a shell has a maximum lifetime, however busy it is.
func TestShellMaxLifetime(t *testing.T) {
	fs := &fakeStreamer{}
	aud := &recAuditor{}
	c, _ := streamServer(t, fs, func(h *Handler) {
		h.ExecEnabled, h.Auditor, h.ExecMaxLifetime = true, aud, 300*time.Millisecond
	})
	openShell(t, c, "s")
	f := readFrame(t, c)
	if f.T != "err" || f.ID != "s" || f.Code != 408 || f.Reason != "max_lifetime" {
		t.Fatalf("got %+v", f)
	}
	waitUntil(t, "exec.end", func() bool { e, ok := ended(aud); return ok && e.Outcome == "max_lifetime" })
}

// streams-9: one user cannot hold more shells than the cap, over all sockets.
func TestShellsPerUser(t *testing.T) {
	fs := &fakeStreamer{}
	aud := &recAuditor{}
	c, hd := streamServer(t, fs, func(h *Handler) { h.ExecEnabled, h.Auditor, h.MaxExecPerUser = true, aud, 2 })
	url := hd.Origin
	openShell(t, c, "a")
	c2, _, err := dial(t, url, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c2.CloseNow() })
	openShell(t, c2, "b")
	// Both shells have audited their start before the refusal below is read
	// as the last audit line.
	waitUntil(t, "2 live sessions", func() bool { return hd.TerminalSessions() == 2 })
	c3, _, err := dial(t, url, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c3.CloseNow() })
	write(t, c3, execMsg("c"))
	if f := readFrame(t, c3); f.T != "err" || f.ID != "c" || f.Code != 429 || f.Reason != "too_many_terminals" {
		t.Fatalf("got %+v", f)
	}
	if last := aud.events()[len(aud.events())-1]; last.Outcome != "denied: too_many_terminals" {
		t.Fatalf("audit %+v", last)
	}
	write(t, c, `{"op":"close","id":"a"}`)
	waitUntil(t, "the slot", func() bool { hd.mu.Lock(); defer hd.mu.Unlock(); return hd.shells["dev"] == 1 })
	openShell(t, c3, "c")
}

// streams-3: a stdin frame over its own limit is dropped with an error; the
// shell and the socket stay.
func TestStdinFrameLimit(t *testing.T) {
	fs := &fakeStreamer{}
	c, _ := streamServer(t, fs, func(h *Handler) { h.ExecEnabled = true })
	openShell(t, c, "s")
	stdinFrame(t, c, "s", strings.Repeat("x", maxStdinFrame+1))
	if f := readFrame(t, c); f.T != "err" || f.ID != "" || f.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %+v", f)
	}
	stdinFrame(t, c, "s", "exit 3\n")
	if f := readFrame(t, c); f.T != "exit" || f.Code != 3 {
		t.Fatalf("got %+v", f)
	}
	if strings.Contains(fs.gotInput(), "xx") {
		t.Fatal("the oversized frame reached the shell")
	}
}

// streams-4: a refused exec is one record, not a shell that started.
func TestRefusedExecAudit(t *testing.T) {
	fs := &fakeStreamer{execErr: &kube.StatusError{Code: 403, Reason: "Forbidden", Message: "no"}}
	aud := &recAuditor{}
	c, _ := streamServer(t, fs, func(h *Handler) { h.ExecEnabled, h.Auditor = true, aud })
	write(t, c, execMsg("e"))
	if f := readFrame(t, c); f.T != "err" || f.Code != 403 {
		t.Fatalf("got %+v", f)
	}
	// The record is written after the error frame is queued (runExec).
	waitUntil(t, "the record", func() bool { return len(aud.events()) > 0 })
	evs := aud.events()
	if len(evs) != 1 || evs[0].Action != "exec.start" || evs[0].Outcome != "denied: rbac" || evs[0].SessionID == "" {
		t.Fatalf("audit %+v", evs)
	}
}

// streams-5: log reads are recorded once, without their content.
func TestLogReadAudit(t *testing.T) {
	fs := &fakeStreamer{logs: func(_ context.Context, _, pod string, _ kube.LogOptions) (io.ReadCloser, error) {
		if pod == "denied" {
			return nil, &kube.StatusError{Code: 403, Reason: "Forbidden", Message: "no"}
		}
		return io.NopCloser(strings.NewReader("SECRET-LINE\n")), nil
	}}
	aud := &recAuditor{}
	c, _ := streamServer(t, fs, func(h *Handler) { h.Auditor = aud })
	read := func(id, pod, extra string) {
		write(t, c, `{"op":"logs","id":"`+id+`","ns":"team-a","pod":"`+pod+`","container":"app"`+extra+`}`)
		for {
			if f := readFrame(t, c); f.T == "end" || f.T == "err" {
				return
			}
		}
	}
	read("1", "web", `,"follow":true`)
	read("2", "web", `,"follow":true`) // the same read again: not recorded twice
	read("3", "web", `,"previous":true`)
	read("4", "denied", "")
	evs := aud.events()
	if len(evs) != 3 {
		t.Fatalf("audit %+v", evs)
	}
	e := evs[0]
	if e.Action != "logs" || e.Outcome != "started" || e.User != "dev" || e.Namespace != "team-a" || e.Name != "web" || e.Container != "app" || !e.Follow {
		t.Fatalf("audit %+v", e)
	}
	if !evs[1].Previous || evs[2].Outcome != "denied: rbac" {
		t.Fatalf("audit %+v", evs)
	}
}

// accessStreamer is a fakeStreamer whose cluster answers access reviews.
type accessStreamer struct {
	*fakeStreamer
	mu     sync.Mutex
	denied func(kube.Access) bool
	broken bool
	asked  []kube.Access
}

func (a *accessStreamer) Can(_ context.Context, q kube.Access) (bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.asked = append(a.asked, q)
	if a.broken {
		return false, io.ErrUnexpectedEOF
	}
	return a.denied == nil || !a.denied(q), nil
}

func (a *accessStreamer) set(denied func(kube.Access) bool) {
	a.mu.Lock()
	a.denied = denied
	a.mu.Unlock()
}

func following() *fakeStreamer {
	return &fakeStreamer{logs: func(ctx context.Context, _, _ string, _ kube.LogOptions) (io.ReadCloser, error) {
		r, w := io.Pipe()
		go func() { <-ctx.Done(); w.Close() }()
		return r, nil
	}}
}

// streams-1: removing the user's RBAC closes the open shell, log follow and
// watch at the next access re-check; what is still allowed stays.
func TestAccessRecheckClosesStreams(t *testing.T) {
	as := &accessStreamer{fakeStreamer: following()}
	aud := &recAuditor{}
	src := newFakeSource([]kube.Row{testRow("u1", "a", "x")})
	url, hd := limitServer(t, limitHub(src, HubOptions{}), func(h *Handler) {
		h.Streams = func(kube.Identity) (Streamer, error) { return as, nil }
		h.ExecEnabled, h.Dev, h.Auditor, h.AccessInterval = true, true, aud, 30*time.Millisecond
	})
	c, _, err := dial(t, url, url)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	openShell(t, c, "sh")
	write(t, c, `{"op":"logs","id":"lg","ns":"team-a","pod":"p","container":"app","follow":true}`)
	write(t, c, `{"op":"sub","id":"tb","gvr":"v1/configmaps","ns":"team-a"}`)
	for { // the snapshot
		if f := readFrame(t, c); f.ID == "tb" && f.T == "rows" {
			break
		}
	}
	waitUntil(t, "a check of all three", func() bool {
		as.mu.Lock()
		defer as.mu.Unlock()
		got := map[string]bool{}
		for _, q := range as.asked {
			got[q.Verb+" "+q.Resource+"/"+q.Subresource+" "+q.Namespace] = true
		}
		return got["create pods/exec default"] && got["get pods/log team-a"] && got["list configmaps/ team-a"] && got["watch configmaps/ team-a"]
	})
	// Another namespace going away changes nothing here.
	as.set(func(q kube.Access) bool { return q.Namespace == "other" })
	time.Sleep(100 * time.Millisecond)
	as.set(func(kube.Access) bool { return true })

	got := map[string]frame{}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	for len(got) < 3 {
		typ, b, err := c.Read(ctx)
		if err != nil {
			t.Fatalf("%v; got %+v", err, got)
		}
		if typ == websocket.MessageText {
			var f frame
			if err := json.Unmarshal(b, &f); err != nil {
				t.Fatal(err)
			}
			if f.T == "err" {
				got[f.ID] = f
			}
		}
	}
	for id, f := range got {
		if f.Code != 403 || f.Reason != "access_removed" {
			t.Errorf("%s: %+v", id, f)
		}
	}
	waitUntil(t, "exec.end", func() bool { e, ok := ended(aud); return ok && e.Outcome == "access_removed" })
	if n := hd.Hub.Watches(); n != 0 {
		t.Errorf("%d watches left with cached rows", n)
	}
}

// A user whose role allows only "get" on pods/exec keeps the shell, and a
// cluster that does not answer closes it only after several checks.
func TestAccessRecheckExecVerbAndNoAnswer(t *testing.T) {
	as := &accessStreamer{fakeStreamer: &fakeStreamer{}, denied: func(q kube.Access) bool { return q.Verb == "create" }}
	var checks atomic.Int32
	c, _ := streamServer(t, as.fakeStreamer, func(h *Handler) {
		h.ExecEnabled, h.AccessInterval = true, 20*time.Millisecond
		h.Streams = func(kube.Identity) (Streamer, error) { checks.Add(1); return as, nil }
	})
	openShell(t, c, "s")
	base := checks.Load()
	waitUntil(t, "several checks", func() bool { return checks.Load() > base+maxUnverified+1 })
	as.mu.Lock()
	as.broken = true
	n := len(as.asked)
	as.mu.Unlock()
	f := readFrame(t, c)
	if f.T != "err" || f.ID != "s" || f.Reason != "access_unverified" {
		t.Fatalf("got %+v", f)
	}
	as.mu.Lock()
	defer as.mu.Unlock()
	// Two questions (create or get) per check. A check already running when
	// the cluster broke asked its first question before n was read.
	if asked := len(as.asked) - n; asked < 2*maxUnverified-1 {
		t.Fatalf("closed after %d questions", asked)
	}
}

// streams-6: an administrator's action closes the user's sockets at once, and
// a periodic check of what is open does not let anything new start.
func TestRecheckUserAndOpenSessions(t *testing.T) {
	var gone, replaced atomic.Bool
	fs := &fakeStreamer{}
	aud := &recAuditor{}
	check := func(*http.Request) error {
		if gone.Load() || replaced.Load() {
			return io.ErrClosedPipe
		}
		return nil
	}
	open := func(*http.Request) error {
		if gone.Load() {
			return io.ErrClosedPipe
		}
		return nil
	}
	c, hd := streamServer(t, fs, func(h *Handler) {
		h.ExecEnabled, h.Auditor = true, aud
		h.Recheck, h.RecheckOpen, h.RecheckInterval, h.RecheckFresh = check, open, 20*time.Millisecond, time.Nanosecond
	})
	openShell(t, c, "s")
	// A step-up replaced the session: the shell goes on over many checks.
	replaced.Store(true)
	time.Sleep(150 * time.Millisecond)
	stdinFrame(t, c, "s", "echo still\n")
	if _, b, ok := readAny(t, c, 2*time.Second); !ok || b == nil {
		t.Fatal("the shell did not survive")
	}
	hd.RecheckUser("dev")
	stdinFrame(t, c, "s", "echo still\n")
	if _, b, ok := readAny(t, c, 2*time.Second); !ok || b == nil {
		t.Fatal("the shell did not survive RecheckUser")
	}
	// Nothing new on it.
	write(t, c, `{"op":"sub","id":"t","gvr":"v1/pods","ns":"default"}`)
	expectClosed(t, c)
	waitUntil(t, "exec.end", func() bool { e, ok := ended(aud); return ok && e.Outcome == "session_ended" })

	// A revoked account: closed by RecheckUser long before the next period.
	replaced.Store(false)
	c2, hd2 := streamServer(t, fs, func(h *Handler) {
		h.ExecEnabled = true
		h.Recheck, h.RecheckOpen, h.RecheckInterval = check, open, time.Hour
	})
	openShell(t, c2, "s")
	hd2.RecheckUser("someone-else")
	stdinFrame(t, c2, "s", "echo here\n")
	if _, b, ok := readAny(t, c2, 2*time.Second); !ok || b == nil {
		t.Fatal("another user's recheck closed it")
	}
	gone.Store(true)
	hd2.RecheckUser("dev")
	expectClosed(t, c2)
}
