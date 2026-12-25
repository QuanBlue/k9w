package ws

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/kube"
)

// fakeStreamer serves logs from a function and runs a tiny fake shell.
type fakeStreamer struct {
	logs func(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error)

	mu       sync.Mutex
	execErr  error
	sizes    []kube.TerminalSize
	execCtxs []context.Context
	opts     []kube.LogOptions
	// input is every byte a shell read.
	input     []byte
	ignoreHup bool
}

func (f *fakeStreamer) gotInput() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return string(f.input)
}

func (f *fakeStreamer) Logs(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
	f.mu.Lock()
	f.opts = append(f.opts, o)
	f.mu.Unlock()
	return f.logs(ctx, ns, pod, o)
}

// Exec echoes "echo X" as "X\r\n" and ends on "exit N", or like a terminal on
// Ctrl-D on an empty line (Ctrl-C and Ctrl-U clear the line). ignoreHup makes
// it a program that never ends by itself.
func (f *fakeStreamer) Exec(ctx context.Context, ns, pod string, o kube.ExecOptions) (int, error) {
	f.mu.Lock()
	f.execCtxs = append(f.execCtxs, ctx)
	err := f.execErr
	f.mu.Unlock()
	if err != nil {
		return -1, err
	}
	go func() {
		for {
			s, ok := o.Resize()
			if !ok {
				return
			}
			f.mu.Lock()
			f.sizes = append(f.sizes, s)
			f.mu.Unlock()
		}
	}()
	br := bufio.NewReader(o.Stdin)
	var typed []byte
	for {
		b, err := br.ReadByte()
		if err != nil {
			break
		}
		f.mu.Lock()
		f.input = append(f.input, b)
		deaf := f.ignoreHup
		f.mu.Unlock()
		switch b {
		case 0x03, 0x15:
			typed = typed[:0]
			continue
		case 0x04:
			if len(typed) == 0 && !deaf {
				return 0, nil
			}
			continue
		case '\n':
		default:
			typed = append(typed, b)
			continue
		}
		line := string(typed)
		typed = typed[:0]
		switch {
		case strings.HasPrefix(line, "echo "):
			if _, err := io.WriteString(o.Stdout, strings.TrimPrefix(line, "echo ")+"\r\n"); err != nil {
				return -1, err
			}
		case strings.HasPrefix(line, "exit "):
			n, _ := strconv.Atoi(strings.TrimPrefix(line, "exit "))
			return n, nil
		}
	}
	return -1, ctx.Err()
}

func (f *fakeStreamer) gotOpts() []kube.LogOptions {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]kube.LogOptions(nil), f.opts...)
}

func (f *fakeStreamer) execs() []context.Context {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]context.Context(nil), f.execCtxs...)
}

func (f *fakeStreamer) gotSizes() []kube.TerminalSize {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]kube.TerminalSize(nil), f.sizes...)
}

type recAuditor struct {
	mu  sync.Mutex
	evs []AuditEvent
}

func (a *recAuditor) Audit(_ context.Context, e AuditEvent) {
	a.mu.Lock()
	a.evs = append(a.evs, e)
	a.mu.Unlock()
}

// events are the recorded events but for the write.start ones (starts).
func (a *recAuditor) events() []AuditEvent { return a.pick(false) }

func (a *recAuditor) starts() []AuditEvent { return a.pick(true) }

func (a *recAuditor) pick(starts bool) (out []AuditEvent) {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, e := range a.evs {
		if (e.Action == "write.start") == starts {
			out = append(out, e)
		}
	}
	return out
}

func streamServer(t *testing.T, fs *fakeStreamer, opt func(*Handler)) (*websocket.Conn, *Handler) {
	t.Helper()
	h := testHub(newFakeSource())
	t.Cleanup(h.Close)
	srv := httptest.NewServer(nil)
	hd := &Handler{
		Hub: h, Origin: srv.URL, MaxSubs: 8,
		Identify: func(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil },
		Streams:  func(kube.Identity) (Streamer, error) { return fs, nil },
		Dev:      true,
	}
	if opt != nil {
		opt(hd)
	}
	srv.Config.Handler = hd
	t.Cleanup(srv.Close)
	c, _, err := dial(t, srv.URL, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c, hd
}

// readAny returns the next frame, text or binary.
func readAny(t *testing.T, c *websocket.Conn, d time.Duration) (frame, []byte, bool) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), d)
	defer cancel()
	typ, b, err := readSkipTerm(ctx, c)
	if err != nil {
		return frame{}, nil, false
	}
	if typ == websocket.MessageBinary {
		return frame{}, b, true
	}
	var f frame
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	return f, nil, true
}

func TestLogsToEnd(t *testing.T) {
	fs := &fakeStreamer{logs: func(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("a\nb\r\nc")), nil
	}}
	c, _ := streamServer(t, fs, nil)
	write(t, c, `{"op":"logs","id":"2","ns":"default","pod":"p","container":"app","follow":false,"tailLines":200,"previous":true,"timestamps":true,"sinceSeconds":60}`)
	var lines []string
	for {
		f := readFrame(t, c)
		if f.ID != "2" {
			t.Fatalf("frame for %q", f.ID)
		}
		if f.T == "end" {
			break
		}
		if f.T != "log" {
			t.Fatalf("got %+v", f)
		}
		lines = append(lines, f.Lines...)
	}
	if fmt.Sprint(lines) != "[a b c]" {
		t.Fatalf("lines %q", lines)
	}
	o := fs.gotOpts()[0]
	if o.Container != "app" || o.Follow || !o.Previous || !o.Timestamps || o.TailLines == nil || *o.TailLines != 200 || o.SinceSeconds != 60 {
		t.Fatalf("options %+v", o)
	}
}

func TestLogsErrors(t *testing.T) {
	fs := &fakeStreamer{logs: func(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
		return nil, &kube.StatusError{Code: 400, Reason: "BadRequest", Message: "a container name must be specified"}
	}}
	c, _ := streamServer(t, fs, nil)
	for _, tt := range []struct {
		send string
		code int
	}{
		{`{"op":"logs","id":"1","ns":"default","pod":"p"}`, 400},
		{`{"op":"logs","id":"1","ns":"","pod":"p"}`, 400},
		{`{"op":"logs","id":"1","ns":"default","pod":"../x"}`, 400},
		{`{"op":"logs","id":"1","ns":"default","pod":"p","container":"A"}`, 400},
		{`{"op":"logs","id":"1","ns":"default","pod":"p","tailLines":-1}`, 400},
	} {
		write(t, c, tt.send)
		if f := readFrame(t, c); f.T != "err" || f.Code != tt.code || f.ID != "1" {
			t.Fatalf("%s: got %+v", tt.send, f)
		}
	}
	if n := len(fs.gotOpts()); n != 1 {
		t.Fatalf("invalid requests reached the API: %d", n)
	}
}

func TestLogsFollowAndClose(t *testing.T) {
	pr, pw := io.Pipe()
	ctxs := make(chan context.Context, 1)
	fs := &fakeStreamer{logs: func(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
		ctxs <- ctx
		go func() { <-ctx.Done(); pw.CloseWithError(ctx.Err()) }()
		return pr, nil
	}}
	c, _ := streamServer(t, fs, nil)
	write(t, c, `{"op":"logs","id":"f","ns":"default","pod":"p","follow":true}`)
	io.WriteString(pw, "one\ntwo\n")
	got := []string{}
	for len(got) < 2 {
		f := readFrame(t, c)
		if f.T != "log" {
			t.Fatalf("got %+v", f)
		}
		got = append(got, f.Lines...)
	}
	write(t, c, `{"op":"close","id":"f"}`)
	select {
	case ctx := <-ctxs:
		select {
		case <-ctx.Done():
		case <-time.After(2 * time.Second):
			t.Fatal("log request not cancelled on close")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no log request")
	}
	if f, _, ok := readAny(t, c, 300*time.Millisecond); ok {
		t.Fatalf("frame after close: %+v", f)
	}
}

func TestLogsCountAgainstSubLimit(t *testing.T) {
	block := func(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
		pr, pw := io.Pipe()
		go func() { <-ctx.Done(); pw.Close() }()
		return pr, nil
	}
	c, _ := streamServer(t, &fakeStreamer{logs: block}, func(h *Handler) { h.MaxSubs = 2 })
	write(t, c, `{"op":"logs","id":"a","ns":"default","pod":"p","follow":true}`)
	write(t, c, `{"op":"sub","id":"b","gvr":"v1/pods","ns":"default"}`)
	readFrame(t, c) // cols
	readFrame(t, c) // rows
	write(t, c, `{"op":"logs","id":"c","ns":"default","pod":"p","follow":true}`)
	if f := readFrame(t, c); f.T != "err" || f.ID != "c" || f.Code != 429 {
		t.Fatalf("got %+v", f)
	}
	write(t, c, `{"op":"sub","id":"d","gvr":"v1/pods","ns":"x"}`)
	if f := readFrame(t, c); f.T != "err" || f.ID != "d" || f.Code != 429 {
		t.Fatalf("got %+v", f)
	}
	// Reusing a live id replaces the stream and does not need a new slot.
	write(t, c, `{"op":"logs","id":"a","ns":"default","pod":"q","follow":true}`)
	write(t, c, `{"op":"unsub","id":"b"}`)
	write(t, c, `{"op":"logs","id":"c","ns":"default","pod":"p","follow":true}`)
	if f, _, ok := readAny(t, c, 300*time.Millisecond); ok {
		t.Fatalf("unexpected %+v", f)
	}
}

func TestPumpLogsLines(t *testing.T) {
	long := strings.Repeat("x", maxLogLine*3)
	in := "short\r\n" + long + "\nafter\n\nlast-no-newline"
	var got []string
	err := pumpLogs(context.Background(), strings.NewReader(in), func(l []string) bool { got = append(got, l...); return true })
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 || got[0] != "short" || got[2] != "after" || got[3] != "" || got[4] != "last-no-newline" {
		t.Fatalf("lines %d: %.40q", len(got), got)
	}
	if len(got[1]) > maxLogLine+len(truncMarker) || !strings.HasSuffix(got[1], truncMarker) {
		t.Fatalf("long line not cut: %d bytes", len(got[1]))
	}
}

// endless produces log lines forever and counts what was read.
type endless struct{ n atomic.Int64 }

func (e *endless) Read(p []byte) (int, error) {
	line := "2026-11-27T10:00:00Z this is a chatty log line\n"
	n := 0
	for n+len(line) <= len(p) {
		n += copy(p[n:], line)
	}
	e.n.Add(int64(n))
	return n, nil
}

func TestPumpLogsBackpressure(t *testing.T) {
	src := &endless{}
	release := make(chan struct{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	var batches atomic.Int32
	go func() {
		done <- pumpLogs(ctx, src, func(l []string) bool {
			batches.Add(1)
			<-release // the client does not read
			return true
		})
	}()
	time.Sleep(300 * time.Millisecond)
	a := src.n.Load()
	time.Sleep(300 * time.Millisecond)
	b := src.n.Load()
	if a != b {
		t.Fatalf("reader kept going while blocked: %d -> %d", a, b)
	}
	// Bounded by the read buffer plus two batches.
	if limit := int64(maxLogLine + 3*maxLogBatchBytes); b > limit {
		t.Fatalf("read %d bytes while blocked, limit %d", b, limit)
	}
	close(release)
	time.Sleep(100 * time.Millisecond)
	if src.n.Load() == b || batches.Load() < 2 {
		t.Fatal("reading did not resume")
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pump did not stop on cancel")
	}
}

func TestWaitSpace(t *testing.T) {
	c := &conn{out: make(chan outFrame, sendQueueLen), space: make(chan struct{}, 1)}
	if !c.waitSpace(context.Background()) {
		t.Fatal("empty queue must not wait")
	}
	c.queued.Store(streamHighBytes + 1)
	ok := make(chan bool, 1)
	go func() { ok <- c.waitSpace(context.Background()) }()
	select {
	case <-ok:
		t.Fatal("did not wait above the high mark")
	case <-time.After(100 * time.Millisecond):
	}
	c.queued.Store(0)
	c.space <- struct{}{}
	if !<-ok {
		t.Fatal("waitSpace failed")
	}
	c.queued.Store(streamHighBytes + 1)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	if c.waitSpace(ctx) {
		t.Fatal("waitSpace ignored cancel")
	}
}

// TestSlowLogClientBoundedMemory runs a real socket whose client never reads.
// The log source must be slowed, not buffered.
func TestSlowLogClientBoundedMemory(t *testing.T) {
	src := &endless{}
	fs := &fakeStreamer{logs: func(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(src), nil
	}}
	c, _ := streamServer(t, fs, func(h *Handler) { h.Logger = slog.New(slog.DiscardHandler) })
	write(t, c, `{"op":"logs","id":"x","ns":"default","pod":"p","follow":true}`)
	// Socket buffers absorb some data; after that reading must stop. Filling them takes
	// longer on a loaded machine (with -race), so wait until the count settles first,
	// then require it to stay put.
	a := src.n.Load()
	for deadline := time.Now().Add(15 * time.Second); time.Now().Before(deadline); {
		time.Sleep(300 * time.Millisecond)
		n := src.n.Load()
		if n == a && n > 0 {
			break
		}
		a = n
	}
	time.Sleep(time.Second)
	b := src.n.Load()
	if a != b {
		t.Fatalf("source still read while the client is stalled: %d -> %d", a, b)
	}
	if b > 64<<20 {
		t.Fatalf("read %d bytes for a stalled client", b)
	}
}

func execMsg(id string) string {
	return fmt.Sprintf(`{"op":"exec","id":%q,"ns":"default","pod":"p","container":"c","command":["sh"],"cols":120,"rows":40}`, id)
}

func stdinFrame(t *testing.T, c *websocket.Conn, id, s string) {
	t.Helper()
	if err := c.Write(context.Background(), websocket.MessageBinary, encodeBinary(id, []byte(s))); err != nil {
		t.Fatal(err)
	}
}

func TestExecGating(t *testing.T) {
	errStep := errors.New("no step-up")
	tests := []struct {
		name   string
		opt    func(*Handler)
		code   int
		reason string
	}{
		{"feature off", func(h *Handler) { h.ExecEnabled = false }, 403, "feature_disabled"},
		{"feature off in dev", func(h *Handler) { h.ExecEnabled = false; h.Dev = true }, 403, "feature_disabled"},
		{"no step-up check outside dev", func(h *Handler) { h.ExecEnabled = true; h.Dev = false }, 401, "stepup_required"},
		{"step-up failed", func(h *Handler) {
			h.ExecEnabled = true
			h.Dev = false
			h.StepUp = func(*http.Request) error { return errStep }
		}, 401, "stepup_required"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			fs := &fakeStreamer{}
			aud := &recAuditor{}
			c, _ := streamServer(t, fs, func(h *Handler) { tt.opt(h); h.Auditor = aud })
			write(t, c, execMsg("3"))
			f := readFrame(t, c)
			if f.T != "err" || f.ID != "3" || f.Code != tt.code || f.Reason != tt.reason {
				t.Fatalf("got %+v", f)
			}
			if len(fs.execs()) != 0 {
				t.Fatal("exec reached the API")
			}
			if evs := aud.events(); len(evs) != 1 || evs[0].Outcome != "denied: "+tt.reason {
				t.Fatalf("audit %+v", evs)
			}
		})
	}
	// Step-up passes outside dev mode: the session starts.
	fs := &fakeStreamer{}
	c, _ := streamServer(t, fs, func(h *Handler) {
		h.ExecEnabled, h.Dev = true, false
		h.StepUp = func(*http.Request) error { return nil }
	})
	write(t, c, execMsg("3"))
	stdinFrame(t, c, "3", "exit 0\n")
	if f := readFrame(t, c); f.T != "exit" || f.Code != 0 {
		t.Fatalf("got %+v", f)
	}
}

func TestExecSession(t *testing.T) {
	fs := &fakeStreamer{}
	aud := &recAuditor{}
	c, _ := streamServer(t, fs, func(h *Handler) { h.ExecEnabled = true; h.Auditor = aud })
	write(t, c, execMsg("t1"))
	stdinFrame(t, c, "t1", "echo hi\n")
	_, b, ok := readAny(t, c, 2*time.Second)
	if !ok || b == nil {
		t.Fatal("no terminal output")
	}
	id, payload, err := decodeBinary(b)
	if err != nil || id != "t1" || string(payload) != "hi\r\n" {
		t.Fatalf("output %q %q %v", id, payload, err)
	}
	// The fake reads sizes in its own goroutine. A resize that arrives while
	// the first size is still queued replaces it (the latest size wins, see
	// TestResizeLatestWins), so wait until the shell has taken the first one.
	waitUntil(t, "the first size", func() bool { return len(fs.gotSizes()) == 1 })
	write(t, c, `{"op":"resize","id":"t1","cols":140,"rows":50}`)
	write(t, c, `{"op":"resize","id":"nope","cols":140,"rows":50}`) // ignored
	waitUntil(t, "the resize", func() bool { return len(fs.gotSizes()) >= 2 })
	if s := fs.gotSizes(); fmt.Sprint(s) != "[{120 40} {140 50}]" {
		t.Fatalf("sizes %v", s)
	}
	stdinFrame(t, c, "t1", "exit 7\n")
	if f := readFrame(t, c); f.T != "exit" || f.ID != "t1" || f.Code != 7 {
		t.Fatalf("got %+v", f)
	}
	// exec.end is recorded after the exit frame is queued (runExec).
	waitUntil(t, "exec.end", func() bool { return len(aud.events()) >= 2 })
	evs := aud.events()
	if len(evs) != 2 || evs[0].Action != "exec.start" || evs[0].Outcome != "started" || evs[1].Action != "exec.end" ||
		evs[1].Outcome != "exited" || evs[1].ExitCode == nil || *evs[1].ExitCode != 7 ||
		evs[0].User != "dev" || evs[0].Namespace != "default" || evs[0].Name != "p" || evs[0].Container != "c" || evs[0].SourceIP != "127.0.0.1" {
		t.Fatalf("audit %+v", evs)
	}
}

func TestExecLimitAndClose(t *testing.T) {
	fs := &fakeStreamer{}
	c, _ := streamServer(t, fs, func(h *Handler) { h.ExecEnabled = true; h.MaxExecPerUser = 2 })
	write(t, c, execMsg("a"))
	write(t, c, execMsg("b"))
	write(t, c, execMsg("c"))
	if f := readFrame(t, c); f.T != "err" || f.ID != "c" || f.Code != 429 {
		t.Fatalf("got %+v", f)
	}
	write(t, c, `{"op":"close","id":"a"}`)
	stdinFrame(t, c, "a", "echo late\n") // ignored: closed
	deadline := time.Now().Add(2 * time.Second)
	for {
		cancelled := 0
		for _, ctx := range fs.execs() {
			if ctx.Err() != nil {
				cancelled++
			}
		}
		if cancelled == 1 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("exec not cancelled on close")
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	write(t, c, execMsg("c")) // a slot is free again
	stdinFrame(t, c, "c", "exit 0\n")
	// The next frame is c's exit: nothing was sent for the closed "a".
	if f := readFrame(t, c); f.T != "exit" || f.ID != "c" {
		t.Fatalf("got %+v", f)
	}
}

func TestExecIdleTimeout(t *testing.T) {
	fs := &fakeStreamer{}
	aud := &recAuditor{}
	c, _ := streamServer(t, fs, func(h *Handler) {
		h.ExecEnabled, h.ExecIdleTimeout, h.Auditor = true, 150*time.Millisecond, aud
	})
	write(t, c, execMsg("i"))
	f := readFrame(t, c)
	if f.T != "err" || f.ID != "i" || f.Code != 408 || f.Reason != "idle_timeout" {
		t.Fatalf("got %+v", f)
	}
	// Recorded once the hung-up shell has ended.
	waitUntil(t, "exec.end", func() bool { return len(aud.events()) == 2 })
	if evs := aud.events(); evs[1].Outcome != "idle_timeout" || evs[1].Reason != "idle_timeout" {
		t.Fatalf("audit %+v", evs)
	}
}

func TestExecErrors(t *testing.T) {
	fs := &fakeStreamer{execErr: &kube.StatusError{Code: 403, Reason: "Forbidden", Message: "cannot create pods/exec"}}
	c, _ := streamServer(t, fs, func(h *Handler) { h.ExecEnabled = true })
	write(t, c, execMsg("e"))
	if f := readFrame(t, c); f.T != "err" || f.Code != 403 || f.Message != "cannot create pods/exec" {
		t.Fatalf("got %+v", f)
	}
	for _, bad := range []string{
		`{"op":"exec","id":"e","ns":"default","pod":"p","command":[]}`,
		`{"op":"exec","id":"e","ns":"default","pod":"p","command":["sh"],"cols":5000,"rows":1}`,
		`{"op":"exec","id":"e","ns":"","pod":"p","command":["sh"]}`,
		`{"op":"exec","id":"e e","ns":"default","pod":"p","command":["sh"]}`,
	} {
		write(t, c, bad)
		if f := readFrame(t, c); f.T != "err" || f.Code != 400 {
			t.Fatalf("%s: got %+v", bad, f)
		}
	}
}

func TestExecErrFrameKeepsTheCause(t *testing.T) {
	long := "Internal error occurred: " + strings.Repeat("x", 400) + `: exec: "/bin/sh": stat /bin/sh: no such file or directory: unknown`
	var f struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	}
	if err := json.Unmarshal(execErrFrame("e", errors.New(long)), &f); err != nil {
		t.Fatal(err)
	}
	if f.Code != 502 || !strings.HasSuffix(f.Message, "no such file or directory: unknown") || len(f.Message) > 320 {
		t.Fatalf("got %d %q", f.Code, f.Message)
	}
}

func TestRecheckClosesSocket(t *testing.T) {
	var calls atomic.Int32
	c, _ := streamServer(t, &fakeStreamer{}, func(h *Handler) {
		h.RecheckInterval = 50 * time.Millisecond
		h.Recheck = func(*http.Request) error {
			if calls.Add(1) > 1 {
				return errors.New("session ended")
			}
			return nil
		}
	})
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _, err := c.Read(ctx)
	if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("err = %v", err)
	}
	if calls.Load() < 2 {
		t.Fatal("recheck not called")
	}
}

// The logs op is limited like sub: a burst, then a steady rate.
func TestLogsAreRateLimited(t *testing.T) {
	fs := &fakeStreamer{logs: func(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("a")), nil
	}}
	c, _ := streamServer(t, fs, nil)
	for i := range subBurst + 10 {
		write(t, c, fmt.Sprintf(`{"op":"logs","id":"l%d","ns":"default","pod":"p"}`, i))
	}
	limited := false
	for range 3 * (subBurst + 10) {
		f, _, ok := readAny(t, c, 2*time.Second)
		if !ok {
			break
		}
		if f.T == "err" && f.Code == 429 && f.Reason == "rate_limited" {
			limited = true
			break
		}
	}
	if !limited {
		t.Fatal("no rate_limited err after a burst of log requests")
	}
}
