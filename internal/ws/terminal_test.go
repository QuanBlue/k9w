package ws

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/kube"
)

// fileStreamer is the fake shell of the exec tests for a terminal, and a tiny
// container file system for the raw execs of a file transfer.
type fileStreamer struct {
	fakeStreamer
	fmu     sync.Mutex
	files   map[string][]byte
	dirs    map[string]bool
	noTools bool // the image has no sh
	noCat   bool // sh, but no cat
	noHead  bool // sh and cat, but no head
	lose    int  // how many of the last bytes the container runtime drops
	noSize  bool // neither stat nor wc
	raws    [][]string
}

func newFileStreamer() *fileStreamer {
	return &fileStreamer{files: map[string][]byte{}, dirs: map[string]bool{"/": true, "/tmp": true}}
}

func (f *fileStreamer) Exec(ctx context.Context, ns, pod string, o kube.ExecOptions) (int, error) {
	if !o.Raw {
		return f.fakeStreamer.Exec(ctx, ns, pod, o)
	}
	f.fmu.Lock()
	f.raws = append(f.raws, o.Command)
	noTools, noCat, noHead, lose, noSize := f.noTools, f.noCat, f.noHead, f.lose, f.noSize
	f.fmu.Unlock()
	if noTools {
		return -1, errors.New(`OCI runtime exec failed: exec failed: unable to start container process: exec: "` + o.Command[0] + `": executable file not found in $PATH`)
	}
	cmd := o.Command
	switch {
	case len(cmd) == 7 && cmd[0] == "sh" && cmd[2] == uploadScript:
		if noCat {
			return exitNoCommand, nil
		}
		dir, p := cmd[4], cmd[5]
		f.fmu.Lock()
		ok := f.dirs[dir]
		f.fmu.Unlock()
		if !ok {
			return exitNoDir, nil
		}
		var b []byte
		var err error
		if noHead {
			fmt.Fprintln(o.Stdout, "cat")
			b, err = io.ReadAll(o.Stdin)
		} else {
			// As head -c: it never reads to the end of stdin.
			fmt.Fprintln(o.Stdout, "head")
			want, _ := strconv.Atoi(cmd[6])
			b = make([]byte, want)
			var n int
			n, err = io.ReadFull(o.Stdin, b)
			b = b[:n]
			if errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
				err = nil
			}
		}
		if err != nil {
			return 1, nil
		}
		b = b[:max(len(b)-lose, 0)]
		if !noSize {
			fmt.Fprintln(o.Stdout, len(b))
		}
		f.fmu.Lock()
		f.files[p] = b
		f.fmu.Unlock()
		return 0, nil
	case len(cmd) == 5 && cmd[0] == "sh" && cmd[2] == statScript:
		p := cmd[4]
		f.fmu.Lock()
		b, isFile := f.files[p]
		isDir := f.dirs[p]
		f.fmu.Unlock()
		switch {
		case isDir:
			return exitIsDir, nil
		case !isFile:
			return exitMissing, nil
		}
		fmt.Fprintf(o.Stdout, "%d\n", len(b))
		return 0, nil
	case len(cmd) == 2 && cmd[0] == "cat":
		if noCat {
			return -1, errors.New(`exec: "cat": executable file not found in $PATH`)
		}
		f.fmu.Lock()
		b := f.files[cmd[1]]
		f.fmu.Unlock()
		if _, err := o.Stdout.Write(b); err != nil {
			return -1, err
		}
		return 0, nil
	}
	return 2, nil
}

func (f *fileStreamer) put(p string, b []byte) {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	f.files[p] = b
}

func (f *fileStreamer) get(p string) ([]byte, bool) {
	f.fmu.Lock()
	defer f.fmu.Unlock()
	b, ok := f.files[p]
	return b, ok
}

// termServer serves h over WebSocket; dialing it again is another browser tab
// of the same user.
func termServer(t *testing.T, fs Streamer, opt func(*Handler)) (*httptest.Server, *Handler, *recAuditor) {
	t.Helper()
	hub := testHub(newFakeSource())
	t.Cleanup(hub.Close)
	srv := httptest.NewServer(nil)
	aud := &recAuditor{}
	hd := &Handler{
		Hub: hub, Origin: srv.URL, MaxSubs: 8,
		Identify:    func(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil },
		Streams:     func(kube.Identity) (Streamer, error) { return fs, nil },
		Dev:         true,
		ExecEnabled: true,
		Auditor:     aud,
	}
	if opt != nil {
		opt(hd)
	}
	srv.Config.Handler = hd
	t.Cleanup(srv.Close)
	return srv, hd, aud
}

func termDial(t *testing.T, srv *httptest.Server) *websocket.Conn {
	t.Helper()
	c, _, err := dial(t, srv.URL, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.CloseNow() })
	return c
}

// termOf waits for the term frame of stream id, draining c if openShell's
// initial read returned stdout before the server's "term" frame arrived.
func termOf(t *testing.T, c *websocket.Conn, id string) wireTerm {
	t.Helper()
	if v, ok := termFrames.Load(id); ok {
		return v.(wireTerm)
	}
	// A read whose context ends closes the connection, and the session with it:
	// read frame by frame until the term frame, never with a short timeout.
	ctx, cancel := context.WithTimeout(context.Background(), hangGuard)
	defer cancel()
	for {
		if v, ok := termFrames.Load(id); ok {
			return v.(wireTerm)
		}
		if c == nil {
			if ctx.Err() != nil {
				t.Fatal("timed out waiting for term frame of " + id)
			}
			time.Sleep(5 * time.Millisecond)
			continue
		}
		if _, _, _, err := readOne(ctx, c); err != nil {
			t.Fatalf("reading term frame of %s: %v", id, err)
		}
	}
}

// Terminals are counted per user over all their connections: 8 in two tabs
// open, the 9th is refused with too_many_terminals, exec and debug alike.
func TestTerminalLimitPerUserAcrossConnections(t *testing.T) {
	fs := newFileStreamer()
	srv, hd, aud := termServer(t, fs, nil)
	c1, c2 := termDial(t, srv), termDial(t, srv)
	for i := range 8 {
		c := c1
		if i >= 5 {
			c = c2
		}
		openShell(t, c, fmt.Sprintf("lim-%d", i))
	}
	// A shell's output may reach the client before its session is registered
	// (another of the exec's goroutines is still doing it): wait for all 8, so
	// that none of them audits its start after the refusal below.
	waitUntil(t, "8 live sessions", func() bool { return hd.TerminalSessions() == 8 })
	write(t, c2, execMsg("lim-8"))
	f := readFrame(t, c2)
	if f.T != "err" || f.ID != "lim-8" || f.Code != 429 || f.Reason != "too_many_terminals" || f.Message != "at most 8 terminals at once; close one" {
		t.Fatalf("9th terminal: %+v", f)
	}
	if last := aud.events()[len(aud.events())-1]; last.Outcome != "denied: too_many_terminals" {
		t.Fatalf("audit %+v", last)
	}
	if n := hd.TerminalSessions(); n != 8 {
		t.Fatalf("%d live sessions, want 8", n)
	}
	// Closing one frees a slot for any tab of the user.
	write(t, c1, `{"op":"close","id":"lim-0"}`)
	waitUntil(t, "a free slot", func() bool { return hd.TerminalSessions() == 7 })
	waitUntil(t, "the shell slot", func() bool {
		hd.mu.Lock()
		defer hd.mu.Unlock()
		return hd.shells["dev"] == 7
	})
	openShell(t, c2, "lim-9")
}

// The live setting applies to the next terminal, and the per-connection cap
// follows it up: one tab may hold all of them.
func TestTerminalLimitLive(t *testing.T) {
	limit := 3
	var mu sync.Mutex
	srv, _, _ := termServer(t, newFileStreamer(), func(h *Handler) {
		h.MaxExec = 2
		h.MaxExecPerUserFn = func() int { mu.Lock(); defer mu.Unlock(); return limit }
	})
	c := termDial(t, srv)
	for i := range 3 {
		openShell(t, c, fmt.Sprintf("live-%d", i))
	}
	write(t, c, execMsg("live-3"))
	if f := readFrame(t, c); f.Reason != "too_many_terminals" || f.Message != "at most 3 terminals at once; close one" {
		t.Fatalf("4th: %+v", f)
	}
	mu.Lock()
	limit = 4
	mu.Unlock()
	openShell(t, c, "live-4")
}

// A shell that is ready gets a term frame with a 128-bit token; the token dies
// with the stream.
func TestTermFrame(t *testing.T) {
	srv, hd, _ := termServer(t, newFileStreamer(), nil)
	c := termDial(t, srv)
	openShell(t, c, "tf-1")
	tf := termOf(t, c, "tf-1")
	raw, err := base64.RawURLEncoding.DecodeString(tf.Session)
	if err != nil || len(raw) != 16 {
		t.Fatalf("token %q: %v", tf.Session, err)
	}
	if tf.Cluster != "default" || tf.NS != "default" || tf.Pod != "p" || tf.Container != "c" {
		t.Fatalf("term frame %+v", tf)
	}
	if hd.lookupTerm(tf.Session, "dev") == nil || hd.lookupTerm(tf.Session, "eve") != nil || hd.lookupTerm(tf.Session+"x", "dev") != nil {
		t.Fatal("lookup by token and owner")
	}
	write(t, c, `{"op":"close","id":"tf-1"}`)
	waitUntil(t, "the session to end", func() bool { return hd.lookupTerm(tf.Session, "dev") == nil })
	if b := termFrame("x", "tok", "prod", "ns", "pod", ""); string(b) != `{"id":"x","t":"term","session":"tok","cluster":"prod","ns":"ns","pod":"pod","container":""}` {
		t.Fatalf("frame %s", b)
	}
}

type transferEnv struct {
	hd    *Handler
	fs    *fileStreamer
	aud   *recAuditor
	token string
}

func newTransferEnv(t *testing.T, opt func(*Handler)) *transferEnv {
	t.Helper()
	fs := newFileStreamer()
	srv, hd, aud := termServer(t, fs, opt)
	c := termDial(t, srv)
	id := fmt.Sprintf("xfer-%d", time.Now().UnixNano())
	openShell(t, c, id)
	return &transferEnv{hd: hd, fs: fs, aud: aud, token: termOf(t, c, id).Session}
}

func (e *transferEnv) upload(id kube.Identity, token, dir, name string, body []byte, length int64) *httptest.ResponseRecorder {
	q := url.Values{"dir": {dir}, "name": {name}}
	r := httptest.NewRequest(http.MethodPost, "/api/terminal/"+token+"/upload?"+q.Encode(), bytes.NewReader(body))
	r.ContentLength = length
	w := httptest.NewRecorder()
	e.hd.ServeTerminalFile(w, r, id, token, "upload")
	return w
}

func (e *transferEnv) download(id kube.Identity, token, p string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodGet, "/api/terminal/"+token+"/download?"+url.Values{"path": {p}}.Encode(), nil)
	w := httptest.NewRecorder()
	e.hd.ServeTerminalFile(w, r, id, token, "download")
	return w
}

func (e *transferEnv) lastAudit(t *testing.T) AuditEvent {
	t.Helper()
	evs := e.aud.events()
	for i := len(evs) - 1; i >= 0; i-- {
		if evs[i].Action == "terminal_file" {
			return evs[i]
		}
	}
	t.Fatal("no terminal_file audit line")
	return AuditEvent{}
}

func errCodeOf(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	var body struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &body); err != nil {
		t.Fatalf("%d %s: %v", w.Code, w.Body, err)
	}
	return body.Error.Code
}

func TestTerminalFileUploadDownload(t *testing.T) {
	e := newTransferEnv(t, nil)
	dev := kube.DevIdentity()
	data := []byte("hello\x00\r\nworld")
	w := e.upload(dev, e.token, "/tmp", "notes.txt", data, int64(len(data)))
	if w.Code != 200 {
		t.Fatalf("upload %d %s", w.Code, w.Body)
	}
	var res struct {
		Path string `json:"path"`
		Size int64  `json:"size"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &res); err != nil || res.Path != "/tmp/notes.txt" || res.Size != int64(len(data)) {
		t.Fatalf("reply %s", w.Body)
	}
	if got, _ := e.fs.get("/tmp/notes.txt"); !bytes.Equal(got, data) {
		t.Fatalf("container got %q", got)
	}
	// The path is an argument of the script, never part of it.
	e.fs.fmu.Lock()
	cmd := e.fs.raws[len(e.fs.raws)-1]
	e.fs.fmu.Unlock()
	if len(cmd) != 7 || cmd[2] != uploadScript || cmd[4] != "/tmp" || cmd[5] != "/tmp/notes.txt" || cmd[6] != "13" {
		t.Fatalf("command %q", cmd)
	}
	ev := e.lastAudit(t)
	if ev.Outcome != "success" || ev.User != "dev" || ev.Resource != "pods" || ev.Namespace != "default" || ev.Name != "p" ||
		ev.Detail != "dir=up path=/tmp/notes.txt size=13 container=c cluster=default" {
		t.Fatalf("audit %+v", ev)
	}

	w = e.download(dev, e.token, "/tmp/notes.txt")
	if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), data) {
		t.Fatalf("download %d %q", w.Code, w.Body)
	}
	if h := w.Header(); h.Get("Content-Type") != "application/octet-stream" ||
		h.Get("Content-Disposition") != `attachment; filename="notes.txt"; filename*=UTF-8''notes.txt` || h.Get("X-K9w-File-Size") != "13" {
		t.Fatalf("headers %v", h)
	}
	if ev := e.lastAudit(t); ev.Outcome != "success" || ev.Detail != "dir=down path=/tmp/notes.txt size=13 container=c cluster=default" {
		t.Fatalf("audit %+v", ev)
	}
	// An empty file is a 200 with no body.
	e.fs.put("/tmp/empty", nil)
	if w := e.download(dev, e.token, "/tmp/empty"); w.Code != 200 || w.Body.Len() != 0 {
		t.Fatalf("empty %d %q", w.Code, w.Body)
	}
	// A name that needs escaping keeps a safe ASCII fallback.
	e.fs.put("/tmp/b\"ad name;.txt", []byte("x"))
	if w := e.download(dev, e.token, "/tmp/b\"ad name;.txt"); w.Code != 200 ||
		w.Header().Get("Content-Disposition") != `attachment; filename="b_ad_name_.txt"; filename*=UTF-8''b%22ad%20name%3B.txt` {
		t.Fatalf("disposition %q", w.Header().Get("Content-Disposition"))
	}
}

func TestTerminalFileRefusals(t *testing.T) {
	e := newTransferEnv(t, func(h *Handler) { h.TerminalFileMax = 1 << 20 })
	dev := kube.DevIdentity()
	big := make([]byte, 1<<20+1)
	tests := []struct {
		name   string
		do     func() *httptest.ResponseRecorder
		status int
		code   string
	}{
		{"upload too large", func() *httptest.ResponseRecorder { return e.upload(dev, e.token, "/tmp", "big", big, int64(len(big))) }, 413, "file_too_large"},
		{"no length", func() *httptest.ResponseRecorder { return e.upload(dev, e.token, "/tmp", "a", []byte("x"), -1) }, 411, "length_required"},
		{"unknown session", func() *httptest.ResponseRecorder { return e.upload(dev, "nope", "/tmp", "a", []byte("x"), 1) }, 404, "unknown_session"},
		{"foreign session", func() *httptest.ResponseRecorder {
			return e.download(kube.Identity{Username: "eve", Dev: true}, e.token, "/tmp/a")
		}, 404, "unknown_session"},
		{"name with slash", func() *httptest.ResponseRecorder { return e.upload(dev, e.token, "/tmp", "a/b", []byte("x"), 1) }, 400, "invalid_name"},
		{"name dotdot", func() *httptest.ResponseRecorder { return e.upload(dev, e.token, "/tmp", "..", []byte("x"), 1) }, 400, "invalid_name"},
		{"name with dotdot", func() *httptest.ResponseRecorder { return e.upload(dev, e.token, "/tmp", "a..b", []byte("x"), 1) }, 400, "invalid_name"},
		{"name NUL", func() *httptest.ResponseRecorder { return e.upload(dev, e.token, "/tmp", "a\x00b", []byte("x"), 1) }, 400, "invalid_name"},
		{"empty name", func() *httptest.ResponseRecorder { return e.upload(dev, e.token, "/tmp", "", []byte("x"), 1) }, 400, "invalid_name"},
		{"long name", func() *httptest.ResponseRecorder {
			return e.upload(dev, e.token, "/tmp", strings.Repeat("n", 256), []byte("x"), 1)
		}, 400, "invalid_name"},
		{"relative dir", func() *httptest.ResponseRecorder { return e.upload(dev, e.token, "tmp", "a", []byte("x"), 1) }, 400, "invalid_path"},
		{"dir NUL", func() *httptest.ResponseRecorder { return e.upload(dev, e.token, "/tmp\x00", "a", []byte("x"), 1) }, 400, "invalid_path"},
		{"missing dir", func() *httptest.ResponseRecorder { return e.upload(dev, e.token, "/nope", "a", []byte("x"), 1) }, 404, "not_found"},
		{"relative path", func() *httptest.ResponseRecorder { return e.download(dev, e.token, "etc/passwd") }, 400, "invalid_path"},
		{"missing file", func() *httptest.ResponseRecorder { return e.download(dev, e.token, "/tmp/none") }, 404, "not_found"},
		{"directory", func() *httptest.ResponseRecorder { return e.download(dev, e.token, "/tmp") }, 404, "not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := tt.do()
			if w.Code != tt.status || errCodeOf(t, w) != tt.code {
				t.Fatalf("%d %s, want %d %s", w.Code, w.Body, tt.status, tt.code)
			}
			ev := e.lastAudit(t)
			if ev.Outcome == "success" || !strings.Contains(ev.Detail, "reason="+tt.code) {
				t.Fatalf("audit %+v", ev)
			}
		})
	}
	// A file over the limit is refused before a byte is sent.
	e.fs.put("/tmp/big", big)
	w := e.download(dev, e.token, "/tmp/big")
	if w.Code != 413 || errCodeOf(t, w) != "file_too_large" {
		t.Fatalf("big download %d %s", w.Code, w.Body)
	}
	if ev := e.lastAudit(t); ev.Outcome != "denied: file_too_large" || ev.Detail != "dir=down path=/tmp/big size=1048577 container=c cluster=default reason=file_too_large" {
		t.Fatalf("audit %+v", ev)
	}
	// A foreign session is refused, written with the caller.
	e.download(kube.Identity{Username: "eve", Dev: true}, e.token, "/etc/shadow")
	if ev := e.lastAudit(t); ev.User != "eve" || ev.Outcome != "denied: unknown_session" || ev.Namespace != "" {
		t.Fatalf("foreign audit %+v", ev)
	}
}

func TestTerminalFileNoTools(t *testing.T) {
	e := newTransferEnv(t, nil)
	dev := kube.DevIdentity()
	e.fs.fmu.Lock()
	e.fs.noTools = true
	e.fs.fmu.Unlock()
	if w := e.upload(dev, e.token, "/tmp", "a", []byte("x"), 1); w.Code != 422 || errCodeOf(t, w) != "no_tools" || !strings.Contains(w.Body.String(), "no shell tools") {
		t.Fatalf("upload %d %s", w.Code, w.Body)
	}
	if ev := e.lastAudit(t); ev.Outcome != "failed" {
		t.Fatalf("audit %+v", ev)
	}
	if w := e.download(dev, e.token, "/tmp/a"); w.Code != 422 || errCodeOf(t, w) != "no_tools" {
		t.Fatalf("download %d %s", w.Code, w.Body)
	}
	e.fs.fmu.Lock()
	e.fs.noTools, e.fs.noCat = false, true
	e.fs.fmu.Unlock()
	if w := e.upload(dev, e.token, "/tmp", "a", []byte("x"), 1); w.Code != 422 || errCodeOf(t, w) != "no_tools" {
		t.Fatalf("upload without cat %d %s", w.Code, w.Body)
	}
}

// Shell access, step-up and protected namespaces gate a transfer as they gate
// the shell; a changed identity or an ended session loses the token.
func TestTerminalFileGates(t *testing.T) {
	var mu sync.Mutex
	execOn, stepErr, protectMsg := true, error(nil), ""
	var resolved kube.Identity
	e := newTransferEnv(t, func(h *Handler) {
		h.ExecEnabledFn = func() bool { mu.Lock(); defer mu.Unlock(); return execOn }
		h.Protect = func(_ kube.Identity, _, op, ns, _ string) string {
			mu.Lock()
			defer mu.Unlock()
			if protectMsg != "" && op == "exec" && ns == "default" {
				return protectMsg
			}
			return ""
		}
		h.TermResolve = func(_ *http.Request, id kube.Identity, cluster string) (kube.Identity, error) {
			mu.Lock()
			defer mu.Unlock()
			if resolved.Username != "" {
				return resolved, nil
			}
			id.Cluster = cluster
			return id, nil
		}
	})
	dev := kube.DevIdentity()
	set := func(f func()) { mu.Lock(); f(); mu.Unlock() }
	check := func(status int, code string) {
		t.Helper()
		w := e.upload(dev, e.token, "/tmp", "g", []byte("x"), 1)
		if w.Code != status || (code != "" && errCodeOf(t, w) != code) {
			t.Fatalf("%d %s, want %d %s", w.Code, w.Body, status, code)
		}
	}
	check(200, "")
	set(func() { execOn = false })
	check(403, "feature_disabled")
	set(func() { execOn = true; protectMsg = "protected" })
	check(403, "namespace_protected")
	set(func() { protectMsg = "" })
	e.hd.Dev = false
	e.hd.StepUp = func(*http.Request) error { mu.Lock(); defer mu.Unlock(); return stepErr }
	set(func() { stepErr = errors.New("expired") })
	check(401, "stepup_required")
	set(func() { stepErr = nil })
	check(200, "")
	set(func() { resolved = kube.Identity{Username: "dev", Groups: []string{"k9w:viewer"}} })
	check(404, "unknown_session")
	set(func() { resolved = kube.Identity{} })
	check(200, "")
	// Too many at once.
	for range maxTransfersPerUser {
		if _, ok := e.hd.takeTransfer("dev"); !ok {
			t.Fatal("slot")
		}
	}
	check(429, "too_many_transfers")
}

func TestFileDetailFitsTheAuditLog(t *testing.T) {
	d := fileDetail(true, "/very/"+strings.Repeat("long name ", 40)+"\n.txt", 5, "app", "default", "file_too_large")
	if len(d) > 160 || !strings.HasPrefix(d, "dir=up path=/very/long_name_") || !strings.HasSuffix(d, " size=5 container=app cluster=default reason=file_too_large") {
		t.Fatalf("detail %q (%d)", d, len(d))
	}
	for i := 0; i < len(d); i++ {
		c := d[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.:/= ,", c) >= 0) {
			t.Fatalf("character %q in %q", c, d)
		}
	}
	if d := fileDetail(false, "/x", 0, "", "prod", ""); d != "dir=down path=/x size=0 container=- cluster=prod" {
		t.Fatalf("detail %q", d)
	}
}

func TestValidFileNames(t *testing.T) {
	for _, n := range []string{"a.txt", "résumé.pdf", ".bashrc", "with space", strings.Repeat("n", 255)} {
		if !validFileName(n) {
			t.Errorf("%q refused", n)
		}
	}
	for _, n := range []string{"", ".", "..", "a..b", "a/b", "a\x00", "a\nb", strings.Repeat("n", 256), "\xff"} {
		if validFileName(n) {
			t.Errorf("%q accepted", n)
		}
	}
}
