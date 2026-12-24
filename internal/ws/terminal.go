package ws

// Terminal sessions: every shell and debug session that is open gets an
// opaque token (the "term" frame). The token names the session to the file
// transfer routes (POST /api/terminal/{session}/upload, GET
// /api/terminal/{session}/download), which run in the session's container as
// the session's identity, with the same rights as the shell. A token dies with
// its stream.

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/kube"
)

// File transfer limits.
const (
	defaultTerminalFileMax = 20 << 20
	// maxTransfersPerUser is how many uploads and downloads one user may run at once.
	maxTransfersPerUser = 3
	// transferTimeout bounds one transfer, the slowest link included.
	transferTimeout = 10 * time.Minute
	// maxNameBytes and maxPathBytes bound a file name and a path.
	maxNameBytes = 255
	maxPathBytes = 4096
	// maxStderr is how much error output of a transfer command is kept.
	maxStderr = 1 << 10
)

// Error codes of the file transfer routes.
const (
	ReasonUnknownSession = "unknown_session"
	ReasonFileTooLarge   = "file_too_large"
	ReasonNoTools        = "no_tools"
	ReasonNotFound       = "not_found"
)

// Exit codes of the transfer scripts.
const (
	exitNoDir       = 3
	exitMissing     = 3
	exitIsDir       = 4
	exitNotRegular  = 5
	exitNotReadable = 6
	exitNoCommand   = 127
	exitNoExec      = 126
)

// uploadScript writes the $3 bytes of its stdin to $2 when the directory $1
// exists, and prints the size the file then has. The paths are arguments,
// never part of the script.
//
// It counts the bytes instead of reading to the end of stdin: container
// runtimes drop what the program has not read yet when stdin is closed, and
// `cat` then ends well with half a file. So stdin stays open until the script
// ends (uploadBody). An image without head -c says "cat" first, and gets the
// end of its stdin a moment after the last byte.
const uploadScript = `[ -d "$1" ] || exit 3; ` +
	`if head -c 0 </dev/null >/dev/null 2>&1; then echo head; head -c "$3" > "$2" || exit; ` +
	`else echo cat; cat > "$2" || exit; fi; ` +
	`stat -L -c %s -- "$2" 2>/dev/null || wc -c < "$2"`

// catEOFDelay is how long an image without head gets to read the last bytes
// before its stdin is closed. The size check has the last word.
const catEOFDelay = time.Second

// statScript prints the size of the regular file $1, or exits with why not.
const statScript = `[ -e "$1" ] || exit 3; [ -d "$1" ] && exit 4; [ -f "$1" ] || exit 5; [ -r "$1" ] || exit 6; ` +
	`s=$(stat -L -c %s -- "$1" 2>/dev/null) || s=$(wc -c < "$1") || exit 127; echo "$s"`

// termSession is one live terminal: whose it is, where it runs and as whom.
type termSession struct {
	token    string
	identity kube.Identity
	ns       string
	pod      string
	// container is empty when the shell runs in the pod's default container.
	container string
	// ctx ends with the stream.
	ctx context.Context
}

// newTermToken is 128 random bits, base64url without padding.
func newTermToken() string {
	var b [16]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	return base64.RawURLEncoding.EncodeToString(b[:])
}

// openTerm registers the session of st, once it is ready, and tells the client
// its token in a "term" frame.
func (c *conn) openTerm(st *ioStream, ns, pod, container string) {
	if c.h == nil || st.ctx.Err() != nil {
		return
	}
	s := &termSession{token: newTermToken(), identity: c.id, ns: ns, pod: pod, container: container, ctx: st.ctx}
	h := c.h
	h.mu.Lock()
	if st.termOver || st.term != "" {
		h.mu.Unlock()
		return
	}
	if h.terms == nil {
		h.terms = map[string]*termSession{}
	}
	h.terms[s.token] = s
	st.term = s.token
	h.mu.Unlock()
	c.sendStream(st, outFrame{b: termFrame(st.id, s.token, normClusterID(c.id.Cluster), ns, pod, container)})
}

// dropTerm ends the session of st: its token is unknown from now on.
func (c *conn) dropTerm(st *ioStream) {
	if c.h == nil {
		return
	}
	h := c.h
	h.mu.Lock()
	defer h.mu.Unlock()
	st.termOver = true
	if st.term != "" {
		delete(h.terms, st.term)
	}
}

// termFrame is {"id":..,"t":"term","session":..,"cluster":..,"ns":..,"pod":..,"container":..}.
func termFrame(id, token, cluster, ns, pod, container string) []byte {
	b, _ := json.Marshal(struct {
		T         string `json:"t"`
		Session   string `json:"session"`
		Cluster   string `json:"cluster"`
		NS        string `json:"ns"`
		Pod       string `json:"pod"`
		Container string `json:"container"`
	}{"term", token, cluster, ns, pod, container})
	return withID(id, b)
}

// lookupTerm returns the live session of token when it belongs to user. Every
// token is compared in constant time.
func (h *Handler) lookupTerm(token, user string) *termSession {
	h.mu.Lock()
	defer h.mu.Unlock()
	var found *termSession
	for k, s := range h.terms {
		if subtle.ConstantTimeCompare([]byte(k), []byte(token)) == 1 {
			found = s
		}
	}
	if found == nil || subtle.ConstantTimeCompare([]byte(found.identity.Username), []byte(user)) != 1 || found.ctx.Err() != nil {
		return nil
	}
	return found
}

// TerminalSessions is how many terminal sessions are live (tests, metrics).
func (h *Handler) TerminalSessions() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.terms)
}

// TerminalFileLimit is the live cap of one file transfer.
func (h *Handler) TerminalFileLimit() int64 {
	if h == nil {
		return defaultTerminalFileMax
	}
	if h.TerminalFileMaxFn != nil {
		if n := h.TerminalFileMaxFn(); n > 0 {
			return n
		}
	}
	if h.TerminalFileMax > 0 {
		return h.TerminalFileMax
	}
	return defaultTerminalFileMax
}

// TerminalSessionLimit is the live per-user terminal cap.
func (h *Handler) TerminalSessionLimit() int { return h.userExecLimit() }

// takeTransfer counts one more running transfer of user, up to maxTransfersPerUser.
func (h *Handler) takeTransfer(user string) (func(), bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.transfers[user] >= maxTransfersPerUser {
		return nil, false
	}
	if h.transfers == nil {
		h.transfers = map[string]int{}
	}
	h.transfers[user]++
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.transfers[user]--; h.transfers[user] <= 0 {
			delete(h.transfers, user)
		}
	}, true
}

func (h *Handler) execEnabledNow() bool {
	if h.ExecEnabledFn != nil {
		return h.ExecEnabledFn()
	}
	return h.ExecEnabled
}

func (h *Handler) auditEvent(ctx context.Context, ev AuditEvent) {
	a := h.Auditor
	if a == nil {
		lg := h.Logger
		if lg == nil {
			lg = slog.New(slog.DiscardHandler)
		}
		a = SlogAuditor{Logger: lg}
	}
	a.Audit(ctx, ev)
}

func (h *Handler) requestIP(r *http.Request) string {
	if h.ClientIP != nil {
		return h.ClientIP(r)
	}
	return remoteHost(r.RemoteAddr)
}

func remoteHost(addr string) string {
	if i := strings.LastIndexByte(addr, ':'); i > 0 {
		return strings.Trim(addr[:i], "[]")
	}
	return addr
}

// transfer is one file transfer request on its way through the checks.
type transfer struct {
	h    *Handler
	w    http.ResponseWriter
	r    *http.Request
	ev   AuditEvent
	up   bool
	path string
	size int64
	sess *termSession
	// done is set once the audit line is written.
	done bool
}

// finish writes the audit line of the transfer, once.
func (t *transfer) finish(outcome, reason string) {
	if t.done {
		return
	}
	t.done = true
	ev := t.ev
	ev.Outcome = outcome
	container, cluster := "", ""
	if t.sess != nil {
		ev.Namespace, ev.Name = t.sess.ns, t.sess.pod
		container, cluster = t.sess.container, normClusterID(t.sess.identity.Cluster)
	}
	ev.Detail = fileDetail(t.up, t.path, t.size, container, cluster, reason)
	t.h.auditEvent(t.r.Context(), ev)
}

// refuse answers status with code and message, and audits it.
func (t *transfer) refuse(status int, code, message string) {
	outcome := "denied: " + code
	if status >= 500 || code == "write_failed" || code == "exec_failed" || code == ReasonNoTools || code == "incomplete_body" {
		outcome = "failed"
	}
	t.finish(outcome, code)
	writeErr(t.w, status, code, message)
}

// fileDetail is the audit note: "dir=up path=/tmp/a size=12 container=app
// cluster=default reason=..". The path keeps only characters the audit log
// takes and is cut to fit its 160 bytes.
func fileDetail(up bool, p string, size int64, container, cluster, reason string) string {
	dir := "down"
	if up {
		dir = "up"
	}
	if container == "" {
		container = "-"
	}
	rest := " size=" + strconv.FormatInt(max(size, 0), 10) + " container=" + auditToken(container, 63) + " cluster=" + auditToken(cluster, 63)
	if reason != "" {
		rest += " reason=" + auditToken(reason, 32)
	}
	head := "dir=" + dir + " path="
	room := 160 - len(head) - len(rest)
	cp := auditToken(p, max(room, 0))
	if len(cp) > room {
		cp = cp[:max(room, 0)]
	}
	return head + cp + rest
}

// auditToken keeps the characters the audit log takes in a detail value (others
// become '_') and cuts the value to limit bytes, marking the cut with "...".
func auditToken(s string, limit int) string {
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_.:/", c) >= 0 {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	out := b.String()
	if len(out) > limit {
		if limit > 3 {
			return out[:limit-3] + "..."
		}
		return out[:limit]
	}
	return out
}

// validFileName: no slash, no NUL or other control character, no "..", at
// most 255 bytes of UTF-8, not "." or empty.
func validFileName(n string) bool {
	if n == "" || n == "." || len(n) > maxNameBytes || !utf8.ValidString(n) || strings.Contains(n, "..") || strings.ContainsRune(n, '/') {
		return false
	}
	return !strings.ContainsFunc(n, func(r rune) bool { return r < ' ' || r == 0x7f })
}

// validAbsPath: absolute, no NUL, at most 4096 bytes of UTF-8.
func validAbsPath(p string) bool {
	return strings.HasPrefix(p, "/") && len(p) <= maxPathBytes && utf8.ValidString(p) && !strings.ContainsRune(p, 0)
}

// ServeTerminalFile serves the file transfer routes for id, the caller the
// server authenticated (no cluster: the session names it). op is "upload"
// (POST) or "download" (GET). The server has checked the origin and the CSRF
// token; the session, the shell rights, the step-up and the limits are checked
// here.
func (h *Handler) ServeTerminalFile(w http.ResponseWriter, r *http.Request, id kube.Identity, token, op string) {
	w.Header().Set("Cache-Control", "no-store")
	t := &transfer{h: h, w: w, r: r, up: op == "upload", ev: AuditEvent{Action: "terminal_file", User: id.Username, SourceIP: h.requestIP(r), Resource: "pods"}}
	q := r.URL.Query()
	if t.up {
		t.path = path.Join(q.Get("dir"), q.Get("name"))
		t.size = max(r.ContentLength, 0)
	} else {
		t.path = q.Get("path")
	}
	sess := h.lookupTerm(token, id.Username)
	if sess == nil {
		t.refuse(http.StatusNotFound, ReasonUnknownSession, "no open terminal session of yours has this id; it may have ended")
		return
	}
	// The caller's identity on the session's cluster now must still be the
	// session's: a changed role or access ends what the session may do.
	cur := id
	cur.Cluster = sess.identity.Cluster
	var err error
	if h.TermResolve != nil {
		cur, err = h.TermResolve(r, id, sess.identity.Cluster)
	}
	t.sess = sess
	if err != nil || cur.Key() != sess.identity.Key() {
		t.refuse(http.StatusNotFound, ReasonUnknownSession, "no open terminal session of yours has this id; it may have ended")
		return
	}
	if !h.execEnabledNow() {
		t.refuse(http.StatusForbidden, "feature_disabled", "shell access is disabled on this server")
		return
	}
	if !h.Dev && (h.StepUp == nil || h.StepUp(r) != nil) {
		t.refuse(http.StatusUnauthorized, "stepup_required", "verify your second factor to transfer files")
		return
	}
	if h.Protect != nil && sess.ns != "" {
		if msg := h.Protect(sess.identity, t.ev.SourceIP, "exec", sess.ns, sess.pod); msg != "" {
			t.refuse(http.StatusForbidden, "namespace_protected", msg)
			return
		}
	}
	limit := h.TerminalFileLimit()
	if t.up {
		dir, name := q.Get("dir"), q.Get("name")
		switch {
		case !validAbsPath(dir):
			t.refuse(http.StatusBadRequest, "invalid_path", "dir must be an absolute path without NUL characters")
			return
		case !validFileName(name):
			t.refuse(http.StatusBadRequest, "invalid_name", "the file name must be 1 to 255 bytes, without '/', '..' or control characters")
			return
		}
		t.path = path.Join(path.Clean(dir), name)
		if len(t.path) > maxPathBytes {
			t.refuse(http.StatusBadRequest, "invalid_path", "the path is too long")
			return
		}
		if r.ContentLength < 0 {
			t.refuse(http.StatusLengthRequired, "length_required", "send the file with a Content-Length")
			return
		}
		if r.ContentLength > limit {
			t.refuse(http.StatusRequestEntityTooLarge, ReasonFileTooLarge, fmt.Sprintf("the file is larger than the limit of %s", humanBytes(limit)))
			return
		}
	} else {
		if !validAbsPath(t.path) || strings.HasSuffix(t.path, "/") {
			t.refuse(http.StatusBadRequest, "invalid_path", "path must be the absolute path of a file, without NUL characters")
			return
		}
		t.path = path.Clean(t.path)
	}
	free, ok := h.takeTransfer(id.Username)
	if !ok {
		t.refuse(http.StatusTooManyRequests, "too_many_transfers", fmt.Sprintf("at most %d file transfers at once; wait for one to finish", maxTransfersPerUser))
		return
	}
	defer free()
	if h.Streams == nil {
		t.refuse(http.StatusNotImplemented, "exec_failed", "streams are not available")
		return
	}
	src, err := h.Streams(sess.identity)
	if err != nil {
		code := http.StatusInternalServerError
		if kube.IsIdentityError(err) {
			code = http.StatusForbidden
		}
		t.refuse(code, "exec_failed", "cannot reach the container")
		return
	}
	// A transfer may outlast the server's read and write timeouts; it is
	// bounded by transferTimeout and ends with the session.
	rc := http.NewResponseController(w)
	_ = rc.SetReadDeadline(time.Now().Add(transferTimeout))
	_ = rc.SetWriteDeadline(time.Now().Add(transferTimeout))
	ctx, cancel := context.WithTimeout(r.Context(), transferTimeout)
	defer cancel()
	stop := context.AfterFunc(sess.ctx, cancel)
	defer stop()
	if t.up {
		t.upload(ctx, src, limit)
	} else {
		t.download(ctx, src, limit)
	}
}

func (t *transfer) execOpts(cmd []string, stdin io.Reader, stdout, stderr io.Writer) kube.ExecOptions {
	return kube.ExecOptions{Container: t.sess.container, Command: cmd, Stdin: stdin, Stdout: stdout, Stderr: stderr, Raw: true}
}

func (t *transfer) upload(ctx context.Context, src Streamer, limit int64) {
	want := t.r.ContentLength
	ended := make(chan struct{})
	out := &uploadOut{cat: make(chan struct{})}
	body := &uploadBody{r: io.LimitReader(http.MaxBytesReader(t.w, t.r.Body, limit), want), want: want, cat: out.cat, ended: ended}
	var stderr limitedBuffer
	dir := path.Dir(t.path)
	code, err := src.Exec(ctx, t.sess.ns, t.sess.pod, t.execOpts([]string{"sh", "-c", uploadScript, "sh", dir, t.path, strconv.FormatInt(want, 10)}, body, out, &stderr))
	close(ended)
	if err != nil {
		t.execFailed(ctx, err)
		return
	}
	switch {
	case code == exitNoCommand || code == exitNoExec:
		t.refuse(http.StatusUnprocessableEntity, ReasonNoTools, "the container image has no shell tools (sh and cat) to write the file")
		return
	case code == exitNoDir:
		t.refuse(http.StatusNotFound, ReasonNotFound, "the directory "+dir+" does not exist in the container")
		return
	case code != 0:
		t.refuse(http.StatusUnprocessableEntity, "write_failed", "cannot write the file"+stderr.tail())
		return
	case body.n.Load() != want:
		t.refuse(http.StatusBadRequest, "incomplete_body", "the upload ended before the file did")
		return
	}
	if got, ok := out.size(); !ok {
		t.refuse(http.StatusUnprocessableEntity, "write_failed", "cannot tell whether the whole file arrived; check "+t.path+" before you use it")
		return
	} else if got != want {
		t.refuse(http.StatusUnprocessableEntity, "write_failed", fmt.Sprintf("only %d of %d bytes arrived, so %s is incomplete; upload it again", got, want, t.path))
		return
	}
	t.size = want
	t.finish("success", "")
	w := t.w
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)
	_ = json.NewEncoder(w).Encode(map[string]any{"path": t.path, "size": want})
}

func (t *transfer) download(ctx context.Context, src Streamer, limit int64) {
	var out, stderr limitedBuffer
	code, err := src.Exec(ctx, t.sess.ns, t.sess.pod, t.execOpts([]string{"sh", "-c", statScript, "sh", t.path}, nil, &out, &stderr))
	if err != nil {
		t.execFailed(ctx, err)
		return
	}
	switch code {
	case 0:
	case exitMissing:
		t.refuse(http.StatusNotFound, ReasonNotFound, "no such file: "+t.path)
		return
	case exitIsDir:
		t.refuse(http.StatusNotFound, ReasonNotFound, t.path+" is a directory; download one file at a time")
		return
	case exitNotRegular:
		t.refuse(http.StatusNotFound, ReasonNotFound, t.path+" is not a regular file")
		return
	case exitNotReadable:
		t.refuse(http.StatusForbidden, "not_readable", "the shell's user cannot read "+t.path)
		return
	case exitNoCommand, exitNoExec:
		t.refuse(http.StatusUnprocessableEntity, ReasonNoTools, "the container image has no shell tools (sh, cat and stat or wc) to read the file")
		return
	default:
		t.refuse(http.StatusUnprocessableEntity, "read_failed", "cannot read the file"+stderr.tail())
		return
	}
	size, perr := strconv.ParseInt(strings.TrimSpace(out.String()), 10, 64)
	if perr != nil || size < 0 {
		t.refuse(http.StatusUnprocessableEntity, ReasonNoTools, "cannot tell the size of the file: the image lacks working shell tools")
		return
	}
	t.size = size
	if size > limit {
		t.refuse(http.StatusRequestEntityTooLarge, ReasonFileTooLarge, fmt.Sprintf("the file is %s, larger than the limit of %s", humanBytes(size), humanBytes(limit)))
		return
	}
	cw := &capWriter{w: t.w, limit: limit, header: func() {
		h := t.w.Header()
		h.Set("Content-Type", "application/octet-stream")
		h.Set("Content-Disposition", contentDisposition(path.Base(t.path)))
		h.Set("X-K9w-File-Size", strconv.FormatInt(size, 10))
		t.w.WriteHeader(http.StatusOK)
	}}
	stderr.Reset()
	code, err = src.Exec(ctx, t.sess.ns, t.sess.pod, t.execOpts([]string{"cat", t.path}, nil, cw, &stderr))
	t.size = cw.n
	switch {
	case cw.over && !cw.started:
		t.refuse(http.StatusRequestEntityTooLarge, ReasonFileTooLarge, "the file grew past the limit of "+humanBytes(limit))
	case cw.over:
		t.finish("failed", ReasonFileTooLarge)
		panic(http.ErrAbortHandler) // the file grew past the limit: cut the response
	case err == nil && code == 0:
		cw.start()
		t.finish("success", "")
	case cw.started:
		t.finish("failed", "read_failed")
		panic(http.ErrAbortHandler) // half a file must not look whole
	case err != nil:
		t.execFailed(ctx, err)
	case code == exitNoCommand || code == exitNoExec:
		t.refuse(http.StatusUnprocessableEntity, ReasonNoTools, "the container image has no cat to read the file")
	default:
		t.refuse(http.StatusUnprocessableEntity, "read_failed", "cannot read the file"+stderr.tail())
	}
}

// execFailed answers an exec that did not run: the API server refused it, the
// image has no sh, or the session ended.
func (t *transfer) execFailed(ctx context.Context, err error) {
	switch {
	case ctx.Err() != nil && t.sess.ctx.Err() != nil:
		t.refuse(http.StatusNotFound, ReasonUnknownSession, "the terminal session ended during the transfer")
	case ctx.Err() != nil:
		t.refuse(http.StatusGatewayTimeout, "exec_failed", "the transfer took too long")
	case noShell(err):
		t.refuse(http.StatusUnprocessableEntity, ReasonNoTools, "the container image has no shell tools (sh) for file transfer")
	case forbidden(err):
		t.refuse(http.StatusForbidden, "forbidden", "the cluster refused the exec for this user")
	default:
		if se, ok := kube.AsStatus(err); ok && se.Code == http.StatusNotFound {
			t.refuse(http.StatusNotFound, ReasonNotFound, "the pod or container is gone")
			return
		}
		t.refuse(http.StatusBadGateway, "exec_failed", "cannot run the transfer in the container")
	}
}

// noShell says an exec failed because the program does not exist in the image.
func noShell(err error) bool {
	m := strings.ToLower(err.Error())
	return strings.Contains(m, "executable file not found") || strings.Contains(m, "no such file or directory") ||
		strings.Contains(m, "not found in $path")
}

// contentDisposition names the download: an ASCII fallback and the UTF-8 name.
func contentDisposition(name string) string {
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '-' || c == '_' {
			b.WriteByte(c)
		} else {
			b.WriteByte('_')
		}
	}
	ascii := strings.TrimLeft(b.String(), ".")
	if ascii == "" {
		ascii = "download"
	}
	return `attachment; filename="` + ascii + `"; filename*=UTF-8''` + url.PathEscape(name)
}

func humanBytes(n int64) string {
	switch {
	case n >= 1<<20 && n%(1<<20) == 0:
		return strconv.FormatInt(n>>20, 10) + " MiB"
	case n >= 1<<20:
		return strconv.FormatFloat(float64(n)/(1<<20), 'f', 1, 64) + " MiB"
	case n >= 1<<10:
		return strconv.FormatFloat(float64(n)/(1<<10), 'f', 1, 64) + " KiB"
	}
	return strconv.FormatInt(n, 10) + " bytes"
}

// uploadBody is the stdin of uploadScript: the want bytes of r, then nothing,
// without an end, until the script ended or said it reads with cat. A body that
// ends early ends the stdin at once.
type uploadBody struct {
	r     io.Reader
	want  int64
	n     atomic.Int64 // read after Exec, while a copy of client-go may still run
	cat   <-chan struct{}
	ended <-chan struct{}
}

func (b *uploadBody) Read(p []byte) (int, error) {
	if b.n.Load() < b.want {
		n, err := b.r.Read(p)
		if b.n.Add(int64(n)) >= b.want {
			err = nil // the end comes from below
		}
		return n, err
	}
	select {
	case <-b.ended:
	case <-b.cat:
		select {
		case <-b.ended:
		case <-time.After(catEOFDelay):
		}
	}
	return 0, io.EOF
}

// uploadOut is the output of uploadScript: the program that reads, then the
// size of the written file. cat is closed when that program is cat.
type uploadOut struct {
	limitedBuffer
	cat  chan struct{}
	once sync.Once
}

func (o *uploadOut) Write(p []byte) (int, error) {
	n, err := o.limitedBuffer.Write(p)
	if strings.HasPrefix(o.String(), "cat\n") {
		o.once.Do(func() { close(o.cat) })
	}
	return n, err
}

func (o *uploadOut) size() (int64, bool) {
	f := strings.Fields(o.String())
	if len(f) != 2 {
		return 0, false
	}
	n, err := strconv.ParseInt(f[1], 10, 64)
	return n, err == nil
}

// limitedBuffer keeps the first maxStderr bytes written to it.
type limitedBuffer struct{ bytes.Buffer }

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := maxStderr - b.Len(); room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// tail is ": <the last line of the error output>", or "".
func (b *limitedBuffer) tail() string {
	s := strings.TrimSpace(b.String())
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		s = s[i+1:]
	}
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f || r == utf8.RuneError {
			return -1
		}
		return r
	}, s)
	if len(s) > 200 {
		s = s[:200]
	}
	if s == "" {
		return ""
	}
	return ": " + s
}

// capWriter writes the download, starting the response at the first byte, and
// refuses to go past limit.
type capWriter struct {
	w       http.ResponseWriter
	limit   int64
	n       int64
	header  func()
	started bool
	over    bool
}

func (c *capWriter) start() {
	if !c.started {
		c.started = true
		c.header()
	}
}

var errOverLimit = errors.New("file over the transfer limit")

func (c *capWriter) Write(p []byte) (int, error) {
	if c.n+int64(len(p)) > c.limit {
		c.over = true
		return 0, errOverLimit
	}
	c.start()
	n, err := c.w.Write(p)
	c.n += int64(n)
	return n, err
}
