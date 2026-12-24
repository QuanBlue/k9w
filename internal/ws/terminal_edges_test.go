package ws

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// scriptedStreamer answers the transfer commands of a session as run says.
type scriptedStreamer struct {
	*fileStreamer
	mu  sync.Mutex
	run func(ctx context.Context, o kube.ExecOptions) (int, error)
}

func (s *scriptedStreamer) set(run func(ctx context.Context, o kube.ExecOptions) (int, error)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.run = run
}

func (s *scriptedStreamer) Exec(ctx context.Context, ns, pod string, o kube.ExecOptions) (int, error) {
	s.mu.Lock()
	run := s.run
	s.mu.Unlock()
	if o.Raw && run != nil {
		return run(ctx, o)
	}
	return s.fileStreamer.Exec(ctx, ns, pod, o)
}

func newScripted(t *testing.T, opt func(*Handler)) (*transferEnv, *scriptedStreamer) {
	t.Helper()
	fs := &scriptedStreamer{fileStreamer: newFileStreamer()}
	srv, hd, aud := termServer(t, fs, opt)
	c := termDial(t, srv)
	id := "scr-" + newTermToken()
	openShell(t, c, id)
	return &transferEnv{hd: hd, fs: fs.fileStreamer, aud: aud, token: termOf(t, c, id).Session}, fs
}

// download answers the size check with stat and the read with cat.
func scripted(stat func(o kube.ExecOptions) (int, error), cat func(o kube.ExecOptions) (int, error)) func(context.Context, kube.ExecOptions) (int, error) {
	return func(_ context.Context, o kube.ExecOptions) (int, error) {
		if o.Command[0] == "cat" {
			return cat(o)
		}
		return stat(o)
	}
}

func sized(n string) func(kube.ExecOptions) (int, error) {
	return func(o kube.ExecOptions) (int, error) { _, _ = io.WriteString(o.Stdout, n); return 0, nil }
}

func exits(code int, stderr string) func(kube.ExecOptions) (int, error) {
	return func(o kube.ExecOptions) (int, error) { _, _ = io.WriteString(o.Stderr, stderr); return code, nil }
}

func failsWith(err error) func(kube.ExecOptions) (int, error) {
	return func(kube.ExecOptions) (int, error) { return -1, err }
}

// Every way a download can fail has its own answer and audit line; none of
// them sends part of a file as a whole one.
func TestTerminalDownloadFailures(t *testing.T) {
	e, fs := newScripted(t, func(h *Handler) { h.TerminalFileMax = 100 })
	dev := kube.DevIdentity()
	ok := sized("4")
	for name, tt := range map[string]struct {
		stat, cat func(kube.ExecOptions) (int, error)
		status    int
		code      string
		message   string
		outcome   string
	}{
		"not a regular file":            {stat: exits(exitNotRegular, ""), status: 404, code: "not_found", message: "is not a regular file", outcome: "denied: not_found"},
		"not readable":                  {stat: exits(exitNotReadable, ""), status: 403, code: "not_readable", message: "cannot read", outcome: "denied: not_readable"},
		"no tools":                      {stat: exits(exitNoCommand, ""), status: 422, code: "no_tools", message: "no shell tools", outcome: "failed"},
		"stat fails":                    {stat: exits(2, "first\n bad\x01 thing \n"), status: 422, code: "read_failed", message: "bad thing", outcome: "denied: read_failed"},
		"no size":                       {stat: sized("many"), status: 422, code: "no_tools", message: "cannot tell the size", outcome: "failed"},
		"grew before it was read":       {stat: ok, cat: sized(strings.Repeat("x", 101)), status: 413, code: "file_too_large", message: "grew past", outcome: "denied: file_too_large"},
		"no cat":                        {stat: ok, cat: exits(exitNoExec, ""), status: 422, code: "no_tools", message: "no cat", outcome: "failed"},
		"cat fails":                     {stat: ok, cat: exits(1, strings.Repeat("e", 300)), status: 422, code: "read_failed", message: strings.Repeat("e", 200), outcome: "denied: read_failed"},
		"the exec is refused":           {stat: ok, cat: failsWith(&kube.StatusError{Code: 403, Message: "no"}), status: 403, code: "forbidden", message: "the cluster refused", outcome: "denied: forbidden"},
		"the pod is gone":               {stat: failsWith(&kube.StatusError{Code: 404, Message: "gone"}), status: 404, code: "not_found", message: "pod or container is gone", outcome: "denied: not_found"},
		"the cluster cannot be reached": {stat: failsWith(errors.New("dial")), status: 502, code: "exec_failed", message: "cannot run the transfer", outcome: "failed"},
	} {
		t.Run(name, func(t *testing.T) {
			fs.set(scripted(tt.stat, tt.cat))
			w := e.download(dev, e.token, "/tmp/f")
			if w.Code != tt.status || errCodeOf(t, w) != tt.code || !strings.Contains(w.Body.String(), tt.message) {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if ev := e.lastAudit(t); ev.Outcome != tt.outcome || !strings.Contains(ev.Detail, "reason="+tt.code) {
				t.Fatalf("audit %+v", ev)
			}
		})
	}
}

// Once bytes are on the wire a failure cuts the response.
func TestTerminalDownloadCutMidway(t *testing.T) {
	e, fs := newScripted(t, func(h *Handler) { h.TerminalFileMax = 100 })
	half := func(o kube.ExecOptions) { _, _ = io.WriteString(o.Stdout, "half") }
	for name, tt := range map[string]struct {
		cat    func(kube.ExecOptions) (int, error)
		reason string
	}{
		"the read fails": {func(o kube.ExecOptions) (int, error) { half(o); return 1, nil }, "read_failed"},
		"the file grows": {func(o kube.ExecOptions) (int, error) {
			half(o)
			_, err := o.Stdout.Write(make([]byte, 100))
			return -1, err
		}, "file_too_large"},
	} {
		t.Run(name, func(t *testing.T) {
			fs.set(scripted(sized("8"), tt.cat))
			var panicked any
			func() {
				defer func() { panicked = recover() }()
				e.download(kube.DevIdentity(), e.token, "/tmp/f")
			}()
			if panicked != http.ErrAbortHandler {
				t.Fatalf("panic %v", panicked)
			}
			if ev := e.lastAudit(t); ev.Outcome != "failed" || !strings.Contains(ev.Detail, "reason="+tt.reason) || !strings.Contains(ev.Detail, "size=4") {
				t.Fatalf("audit %+v", ev)
			}
		})
	}
}

func TestTerminalUploadFailures(t *testing.T) {
	e, fs := newScripted(t, nil)
	dev := kube.DevIdentity()
	fs.set(func(_ context.Context, o kube.ExecOptions) (int, error) {
		_, _ = io.WriteString(o.Stderr, "disk full")
		return 1, nil
	})
	w := e.upload(dev, e.token, "/tmp", "a", []byte("x"), 1)
	if w.Code != 422 || errCodeOf(t, w) != "write_failed" || !strings.Contains(w.Body.String(), "cannot write the file: disk full") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if ev := e.lastAudit(t); ev.Outcome != "failed" {
		t.Fatalf("audit %+v", ev)
	}
	fs.set(nil)

	long := "/" + strings.Repeat("d", maxPathBytes-2)
	w = e.upload(dev, e.token, long, "name", []byte("x"), 1)
	if w.Code != 400 || errCodeOf(t, w) != "invalid_path" || !strings.Contains(w.Body.String(), "too long") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestTerminalTransferWithoutAContainerClient(t *testing.T) {
	e, _ := newScripted(t, nil)
	dev := kube.DevIdentity()
	for name, tt := range map[string]struct {
		streams func(kube.Identity) (Streamer, error)
		status  int
	}{
		"no streams":       {nil, 501},
		"no client":        {func(kube.Identity) (Streamer, error) { return nil, errors.New("no") }, 500},
		"refused identity": {func(kube.Identity) (Streamer, error) { return nil, identityErr(t) }, 403},
	} {
		e.hd.Streams = tt.streams
		w := e.download(dev, e.token, "/tmp/a")
		if w.Code != tt.status || errCodeOf(t, w) != "exec_failed" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		if ev := e.lastAudit(t); ev.Name != "p" || !strings.Contains(ev.Detail, "reason=exec_failed") {
			t.Errorf("%s: audit %+v", name, ev)
		}
	}
}

// A transfer that outlives its time or its terminal says which.
func TestTerminalTransferEndedEarly(t *testing.T) {
	h := &Handler{Auditor: &recAuditor{}}
	ended, end := context.WithCancel(context.Background())
	end()
	late, stop := context.WithCancel(context.Background())
	stop()
	for name, tt := range map[string]struct {
		sess   context.Context
		status int
		code   string
	}{
		"the session ended": {ended, 404, "unknown_session"},
		"it took too long":  {context.Background(), 504, "exec_failed"},
	} {
		w := httptest.NewRecorder()
		tr := &transfer{h: h, w: w, r: httptest.NewRequest("GET", "/x", nil), sess: &termSession{ctx: tt.sess}}
		tr.execFailed(late, errors.New("canceled"))
		if w.Code != tt.status || errCodeOf(t, w) != tt.code {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
		// The audit line is written once.
		n := len(h.Auditor.(*recAuditor).events())
		tr.finish("success", "")
		if len(h.Auditor.(*recAuditor).events()) != n {
			t.Error("a second audit line")
		}
	}
}

func TestTerminalHelpers(t *testing.T) {
	var none *Handler
	if none.TerminalFileLimit() != defaultTerminalFileMax || none.userExecLimit() != defaultMaxUserExec {
		t.Error("defaults of no handler")
	}
	h := &Handler{TerminalFileMaxFn: func() int64 { return 7 }, ClientIP: func(*http.Request) string { return "1.2.3.4" }, MaxExecPerUser: 3}
	if h.TerminalFileLimit() != 7 || h.TerminalSessionLimit() != 3 || h.requestIP(nil) != "1.2.3.4" {
		t.Error("live settings")
	}
	if remoteHost("pipe") != "pipe" || remoteHost("[::1]:80") != "::1" {
		t.Error("remote host")
	}
	(&Handler{}).auditEvent(context.Background(), AuditEvent{Action: "x"}) // discarded, not a crash
	if got := auditToken("abcdef", 2); got != "ab" {
		t.Errorf("%q", got)
	}
	// No room left for the path: it is left out, the rest is kept.
	long := strings.Repeat("c", 63)
	got := fileDetail(true, "/tmp/a", 1, long, long, strings.Repeat("r", 32))
	if !strings.HasPrefix(got, "dir=up path= size=1 container="+long) {
		t.Errorf("%q", got)
	}
	if got := contentDisposition("..."); !strings.Contains(got, `filename="download"`) {
		t.Errorf("%q", got)
	}
	for n, want := range map[int64]string{5: "5 bytes", 2048: "2.0 KiB", 3 << 20: "3 MiB", 3<<20 + 1<<19: "3.5 MiB"} {
		if got := humanBytes(n); got != want {
			t.Errorf("%d: %q", n, got)
		}
	}
	lb := &limitedBuffer{}
	_, _ = lb.Write([]byte("\x01\x02"))
	if lb.tail() != "" {
		t.Errorf("only control characters: %q", lb.tail())
	}
}

// A stream that already ended, or a handler without terminal sessions, gets no
// token.
func TestNoTerminalSessionForAnEndedStream(t *testing.T) {
	bare := &conn{}
	bare.openTerm(&ioStream{}, "ns", "p", "c")
	bare.dropTerm(&ioStream{})
	h := &Handler{}
	c := &conn{h: h}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c.openTerm(&ioStream{ctx: ctx, termOver: true}, "ns", "p", "c")
	cancel()
	c.openTerm(&ioStream{ctx: ctx}, "ns", "p", "c")
	if h.TerminalSessions() != 0 {
		t.Fatal("a session was opened")
	}
}
