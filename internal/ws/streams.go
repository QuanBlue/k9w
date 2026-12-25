package ws

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Stream limits.
const (
	logTick          = 100 * time.Millisecond
	maxLogLine       = 16 << 10 // longer lines are cut
	maxLogBatchBytes = 64 << 10
	maxLogBatchLines = 1000
	maxTermChunk     = 32 << 10
	stdinQueue       = 64
	stdinQueueBytes  = 1 << 20 // input a shell has been sent and has not read yet
	stdinWait        = 5 * time.Second
	truncMarker      = " ...[line truncated]"
)

type streamExpire struct {
	code    int
	reason  string
	message string
}

// ioStream is one logs or exec stream of a connection.
type ioStream struct {
	id        string
	exec      bool
	debug     bool
	debugMode string
	ai        bool // an assistant turn; counts against neither limit
	aiDone    bool // the closing event of the turn was sent (under conn.mu)
	ctx       context.Context
	cancel    context.CancelFunc

	// What a logs or exec stream reads, for the access re-check.
	ns, pod, container string
	why                atomic.Pointer[string]       // why it was ended (lifecycle.go)
	expireErr          atomic.Pointer[streamExpire] // deferred final error frame for debug streams

	// exec only
	// proc is the connection to the API server. It outlives ctx while the
	// shell is hung up; kill cuts it.
	proc      context.Context
	kill      context.CancelFunc
	hang      chan []byte // the input of the hang-up
	up        atomic.Bool // the API server accepted the exec
	onUp      func()
	stdin     chan []byte
	stdinSize atomic.Int64  // bytes queued or being read
	stdinFree chan struct{} // signalled when the shell has read some input
	sizes     chan kube.TerminalSize
	lastInput atomic.Int64 // unix nanoseconds

	// term is the token of the live terminal session (terminal.go), and
	// termOver says it may not get one any more; both under Handler.mu.
	term     string
	termOver bool
}

// connected records, at the first use of the terminal, that the exec is open:
// client-go reads the input and the sizes only once the API server accepted it.
func (st *ioStream) connected() {
	if st.up.CompareAndSwap(false, true) && st.onUp != nil {
		st.onUp()
	}
}

func (c *conn) newStream(id string, exec bool) *ioStream {
	ctx, cancel := context.WithCancel(c.ctx)
	st := &ioStream{id: id, exec: exec, ctx: ctx, cancel: cancel}
	if exec {
		st.stdin = make(chan []byte, stdinQueue)
		st.stdinFree = make(chan struct{}, 1)
		st.sizes = make(chan kube.TerminalSize, 1)
		st.proc, st.kill = context.WithCancel(context.WithoutCancel(c.ctx))
		st.hang = make(chan []byte)
		st.lastInput.Store(time.Now().UnixNano())
	}
	return st
}

// sendStream queues f for st, waiting for queue space first. It returns
// false when st is no longer the live stream for its id.
//
// One stream at a time waits and queues. Dozens of log streams that passed the
// marks together would each add a batch on top of them, and that could push a
// slow but healthy client over the hard cap.
func (c *conn) sendStream(st *ioStream, f outFrame) bool { return c.sendStreamFrame(st, f, false) }

// sendLast is sendStream for the frame that ends st: st gives up its slot
// before the client can read the frame, so that a client at its limit may
// subscribe again at once.
func (c *conn) sendLast(st *ioStream, f outFrame) { c.sendStreamFrame(st, f, true) }

func (c *conn) sendStreamFrame(st *ioStream, f outFrame, last bool) bool {
	if c.gate != nil {
		select {
		case c.gate <- struct{}{}:
			defer func() { <-c.gate }()
		case <-st.ctx.Done():
			return false
		}
	}
	if !c.waitSpace(st.ctx) {
		return false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.streams[st.id] != st {
		return false
	}
	if last {
		delete(c.streams, st.id)
	}
	c.enqueueFrame(f)
	return true
}

// endStream removes st (if still live) and stops it.
func (c *conn) endStream(st *ioStream) {
	c.mu.Lock()
	if c.streams[st.id] == st {
		delete(c.streams, st.id)
	}
	c.mu.Unlock()
	st.cancel()
}

// refusedByCluster tells Handler.Refused of a log read or shell the cluster
// refused; ev is its audit record.
func (c *conn) refusedByCluster(ev AuditEvent) {
	if c.h != nil && c.h.Refused != nil {
		c.h.Refused(c.req, false, c.id.Username, ev)
	}
}

// streamer returns the Streamer for the connection's identity, or sends an
// err frame.
func (c *conn) streamer(id string) (Streamer, bool) {
	if c.h == nil || c.h.Streams == nil {
		c.enqueue(errFrame(id, http.StatusNotImplemented, "streams are not available"))
		return nil, false
	}
	s, err := c.h.Streams(c.id)
	if err != nil {
		code := http.StatusInternalServerError
		if kube.IsIdentityError(err) {
			code = http.StatusForbidden
		}
		c.log.Error("no streamer for identity", "err", err)
		c.enqueue(errFrame(id, code, "cannot open the stream"))
		return nil, false
	}
	return s, true
}

// start registers st unless the limit for its kind is reached.
func (c *conn) start(st *ioStream) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	n, execs := c.countsLocked()
	if (!st.exec && n >= c.maxSubs+c.logHeadroom()) || (st.exec && execs >= c.maxExec()) {
		return false
	}
	c.streams[st.id] = st
	return true
}

// maxExec is the per-connection terminal limit: never below the per-user one,
// since one browser tab may hold all of its user's terminals.
func (c *conn) maxExec() int {
	n := defaultMaxExec
	if c.h != nil && c.h.MaxExec > 0 {
		n = c.h.MaxExec
	}
	if c.h != nil {
		n = max(n, c.h.userExecLimit())
	}
	return n
}

func (c *conn) execIdle() time.Duration {
	if c.h != nil && c.h.ExecIdleFn != nil {
		if d := c.h.ExecIdleFn(); d > 0 {
			return d
		}
	}
	if c.h != nil && c.h.ExecIdleTimeout > 0 {
		return c.h.ExecIdleTimeout
	}
	return defaultExecIdle
}

func (c *conn) execEnabled() bool {
	if c.h != nil && c.h.ExecEnabledFn != nil {
		return c.h.ExecEnabledFn()
	}
	return c.h != nil && c.h.ExecEnabled
}

func streamErrFrame(id string, err error) []byte {
	if kube.IsTimeout(err) {
		msg := "the Kubernetes API server did not answer in time"
		if se, ok := kube.AsStatus(err); ok && se.Message != "" {
			msg = se.Message
		}
		return errReasonFrame(id, http.StatusGatewayTimeout, ReasonAPIServerTimeout, msg)
	}
	if se, ok := kube.AsStatus(err); ok {
		if se.Code == http.StatusServiceUnavailable {
			return errReasonFrame(id, http.StatusServiceUnavailable, ReasonAPIServerUnavailable, se.Message)
		}
		if im, ok := kube.AsImpersonationForbidden(err); ok {
			return errImpersonationFrame(id, im, se.Message)
		}
		return errFrame(id, se.Code, se.Message)
	}
	if kube.IsIdentityError(err) {
		return errFrame(id, http.StatusForbidden, "not allowed for this user")
	}
	return errReasonFrame(id, http.StatusServiceUnavailable, ReasonAPIServerUnavailable, "cannot reach the Kubernetes API server")
}

func validTarget(m ClientMsg) string {
	switch {
	case m.NS == "" || !kube.ValidNamespace(m.NS):
		return "invalid namespace"
	case !kube.ValidPodName(m.Pod):
		return "invalid pod name"
	case !kube.ValidContainerName(m.Container):
		return "invalid container name"
	}
	return ""
}

// logs starts a log stream. It counts against the subscription limit.
func (c *conn) logs(m ClientMsg) {
	if msg := validTarget(m); msg != "" {
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, msg))
		return
	}
	if c.protected(m, "logs") {
		return
	}
	if !c.sessionFresh() {
		return
	}
	if (m.TailLines != nil && *m.TailLines < 0) || m.SinceSeconds < 0 {
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, "tailLines and sinceSeconds must not be negative"))
		return
	}
	// Each log stream costs the API server a request: the same bucket as sub.
	if !c.allowSub(time.Now()) {
		c.release(m.ID)
		c.enqueue(errReasonFrame(m.ID, http.StatusTooManyRequests, "rate_limited", "too many subscription requests; wait a few seconds"))
		return
	}
	src, ok := c.streamer(m.ID)
	if !ok {
		return
	}
	c.release(m.ID)
	st := c.newStream(m.ID, false)
	st.ns, st.pod, st.container = m.NS, m.Pod, m.Container
	if !c.start(st) {
		st.cancel()
		c.enqueue(errFrame(m.ID, http.StatusTooManyRequests, "too many subscriptions on this connection"))
		return
	}
	opts := kube.LogOptions{
		Container: m.Container, Follow: m.Follow, Previous: m.Previous, Timestamps: m.Timestamps,
		TailLines: m.TailLines, SinceSeconds: m.SinceSeconds,
	}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer c.endStream(st)
		c.runLogs(st, src, opts)
	}()
}

// auditLogs records that the user reads the log of a container (never what
// is in it).
func (c *conn) auditLogs(st *ioStream, opts kube.LogOptions, err error) {
	ev := AuditEvent{Action: "logs", User: c.id.Username, SourceIP: c.clientIP(), Resource: "pods/log", Namespace: st.ns,
		Name: st.pod, Container: st.container, Cluster: c.id.Cluster, Outcome: "started", Previous: opts.Previous, Follow: opts.Follow}
	if err != nil {
		ev.Outcome = "error"
		if forbidden(err) {
			ev.Outcome = "denied: rbac"
		}
	}
	key := strings.Join([]string{ev.User, ev.Cluster, ev.Namespace, ev.Name, ev.Container, strconv.FormatBool(opts.Previous), ev.Outcome}, "/")
	if c.h != nil && !c.h.auditedLog(key, time.Now()) {
		return
	}
	if ev.Outcome == "denied: rbac" {
		c.refusedByCluster(ev)
	}
	c.audit(ev)
}

// auditList records that the user opened a list, or was refused it. The Auditor
// decides whether the first is written.
func (c *conn) auditList(gvr kube.GVR, ns string, err error) {
	ev := AuditEvent{Action: "list", User: c.id.Username, SourceIP: c.clientIP(), Resource: gvr.String(), Namespace: ns,
		Cluster: c.id.Cluster, Outcome: "started"}
	if err != nil {
		if !forbidden(err) {
			return
		}
		ev.Outcome = "denied: rbac"
	}
	c.audit(ev)
}

func forbidden(err error) bool {
	se, ok := kube.AsStatus(err)
	return kube.IsIdentityError(err) || ok && se.Code == http.StatusForbidden
}

func (c *conn) runLogs(st *ioStream, src Streamer, opts kube.LogOptions) {
	rc, err := src.Logs(st.ctx, st.ns, st.pod, opts)
	if err == nil || st.ctx.Err() == nil {
		c.auditLogs(st, opts, err)
	}
	if err != nil {
		if st.ctx.Err() == nil {
			c.sendLast(st, outFrame{b: streamErrFrame(st.id, err)})
		}
		return
	}
	defer rc.Close()
	err = pumpLogs(st.ctx, rc, func(lines []string) bool {
		return c.sendStream(st, outFrame{b: logFrame(st.id, lines)})
	})
	switch {
	case st.ctx.Err() != nil:
		// closed by the client or the connection; send nothing
	case err == nil:
		c.sendLast(st, outFrame{b: endFrame(st.id)})
	default:
		c.log.Debug("log stream failed", "err", err)
		c.sendLast(st, outFrame{b: errFrame(st.id, http.StatusBadGateway, "log stream interrupted")})
	}
}

// pumpLogs reads r line by line and hands batches of lines to emit, at most
// every logTick. Memory is bounded: one read buffer, one line, and two
// batches. While emit blocks the reader stops at a full batch, which stops
// reading from the API server. It returns nil at EOF.
func pumpLogs(ctx context.Context, r io.Reader, emit func([]string) bool) error {
	b := &lineBatch{full: make(chan struct{}, 1), space: make(chan struct{}, 1)}
	done := make(chan error, 1)
	go func() { done <- b.read(ctx, r) }()
	t := time.NewTicker(logTick)
	defer t.Stop()
	flush := func() bool {
		lines := b.take()
		return len(lines) == 0 || emit(lines)
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		case <-b.full:
		case err := <-done:
			if !flush() {
				return ctx.Err()
			}
			if errors.Is(err, io.EOF) {
				return nil
			}
			return err
		}
		if !flush() {
			if err := ctx.Err(); err != nil {
				return err
			}
			return errors.New("log stream released")
		}
	}
}

type lineBatch struct {
	mu    sync.Mutex
	lines []string
	size  int
	full  chan struct{} // reader -> pump: batch is full
	space chan struct{} // pump -> reader: batch was taken
}

func (b *lineBatch) isFull() bool {
	return b.size >= maxLogBatchBytes || len(b.lines) >= maxLogBatchLines
}

func (b *lineBatch) add(ctx context.Context, line string) bool {
	b.mu.Lock()
	for b.isFull() {
		b.mu.Unlock()
		select {
		case <-b.space:
		case <-ctx.Done():
			return false
		}
		b.mu.Lock()
	}
	b.lines = append(b.lines, line)
	b.size += len(line) + 4
	if b.isFull() {
		select {
		case b.full <- struct{}{}:
		default:
		}
	}
	b.mu.Unlock()
	return true
}

func (b *lineBatch) take() []string {
	b.mu.Lock()
	l := b.lines
	b.lines, b.size = nil, 0
	b.mu.Unlock()
	select {
	case b.space <- struct{}{}:
	default:
	}
	return l
}

func (b *lineBatch) read(ctx context.Context, r io.Reader) error {
	br := bufio.NewReaderSize(r, maxLogLine)
	skipping := false // inside the rest of a cut line
	for {
		chunk, err := br.ReadSlice('\n')
		if len(chunk) > 0 {
			complete := chunk[len(chunk)-1] == '\n'
			switch {
			case skipping:
				skipping = !complete
			case errors.Is(err, bufio.ErrBufferFull):
				skipping = true
				if !b.add(ctx, string(chunk)+truncMarker) {
					return ctx.Err()
				}
			default:
				line := chunk
				if complete {
					line = line[:len(line)-1]
				}
				if n := len(line); n > 0 && line[n-1] == '\r' {
					line = line[:n-1]
				}
				if !b.add(ctx, string(line)) {
					return ctx.Err()
				}
			}
		}
		if errors.Is(err, bufio.ErrBufferFull) {
			continue
		}
		if err != nil {
			return err
		}
	}
}

// exec starts an interactive session. Gating happens before anything else.
func (c *conn) exec(m ClientMsg) {
	ev := AuditEvent{Action: "exec.start", User: c.id.Username, SourceIP: c.clientIP(), Resource: "pods/exec",
		Namespace: m.NS, Name: m.Pod, Container: m.Container, Cluster: c.id.Cluster, Command: auditCommand(m.Command)}
	if !c.execEnabled() {
		ev.Outcome = "denied: feature_disabled"
		c.audit(ev)
		c.enqueue(errReasonFrame(m.ID, http.StatusForbidden, "feature_disabled", "shell access is disabled on this server"))
		return
	}
	if !c.h.Dev && (c.h.StepUp == nil || c.h.StepUp(c.req) != nil) {
		ev.Outcome = "denied: stepup_required"
		c.audit(ev)
		c.enqueue(errReasonFrame(m.ID, http.StatusUnauthorized, "stepup_required", "verify your second factor to open a shell"))
		return
	}
	// The upgrade authenticated the socket once. The step-up check above
	// revalidated the session; this applies the socket's own re-check (the
	// identity, the cluster) now too, always fresh, since the periodic one is up
	// to a minute away. A shell is not started on a session that fails it.
	if !c.sessionValid() {
		ev.Outcome = "denied: session_invalid"
		c.audit(ev)
		return
	}
	if !validStreamID(m.ID) {
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, "exec ids must be printable ASCII"))
		return
	}
	if msg := validTarget(m); msg != "" {
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, msg))
		return
	}
	if c.protected(m, "exec") {
		ev.Outcome = "denied: namespace_protected"
		c.audit(ev)
		return
	}
	if !validCommand(m.Command) {
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, "invalid command"))
		return
	}
	cols, rows := m.Cols, m.Rows
	if cols == 0 && rows == 0 {
		cols, rows = 80, 24
	}
	if !validTermSize(cols, rows) {
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, "invalid terminal size"))
		return
	}
	src, ok := c.streamer(m.ID)
	if !ok {
		return
	}
	c.release(m.ID)
	st := c.newStream(m.ID, true)
	st.ns, st.pod, st.container = m.NS, m.Pod, m.Container
	done := func() {}
	if c.h != nil {
		free, limit, ok := c.h.takeShell(c.id.Username)
		if !ok {
			st.cancel()
			st.kill()
			ev.Outcome = "denied: " + ReasonTooManyTerminals
			c.audit(ev)
			c.enqueue(tooManyTerminals(m.ID, limit))
			return
		}
		done = free
	}
	if !c.start(st) {
		st.cancel()
		st.kill()
		done()
		ev.Outcome = "denied: " + ReasonTooManyTerminals
		c.audit(ev)
		c.enqueue(tooManyTerminals(m.ID, c.maxExec()))
		return
	}
	st.sizes <- kube.TerminalSize{Cols: uint16(cols), Rows: uint16(rows)}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer done()
		defer c.endStream(st)
		defer c.dropTerm(st)
		c.runExec(st, src, m, ev)
	}()
}

func (c *conn) runExec(st *ioStream, src Streamer, m ClientMsg, ev AuditEvent) {
	start := time.Now()
	ev.SessionID = newExecID()
	// exec.start is recorded when the API server has accepted the exec, so a
	// refused one is not a shell that ran.
	// Copied now: the first use of the terminal can come from the resize
	// goroutine after Exec returned, while the end of ev is being filled in.
	opened := ev
	opened.Outcome = "started"
	var once sync.Once
	started := func() {
		once.Do(func() { c.audit(opened) })
	}
	st.onUp = func() {
		started()
		c.openTerm(st, m.NS, m.Pod, m.Container)
	}
	go c.watchShell(st)
	returned := make(chan struct{})
	go st.hangUp(c.hangupWait(), returned)

	code, err := src.Exec(st.proc, m.NS, m.Pod, kube.ExecOptions{
		Container: m.Container, Command: m.Command,
		Stdin:  &stdinReader{st: st},
		Stdout: &termWriter{c: c, st: st},
		Resize: st.nextSize,
	})
	close(returned)
	st.kill()

	reason := st.reason()
	switch {
	case reason != "":
	case c.ctx.Err() != nil:
		reason = endDisconnected
	case st.ctx.Err() != nil:
		reason = endClosed
	case err == nil:
		reason = endExited
		c.sendStreamFinal(st, exitFrame(st.id, code))
	default:
		reason = endError
		c.log.Debug("exec failed", "err", err)
		c.sendStreamFinal(st, execErrFrame(st.id, err))
	}
	ev.Reason, ev.Duration = reason, time.Since(start)
	if err == nil {
		ev.ExitCode = &code
	}
	if !st.up.Load() && err != nil {
		// Never accepted: one record, and no shell ran.
		ev.Outcome = "error"
		if forbidden(err) {
			ev.Outcome = "denied: rbac"
			c.refusedByCluster(ev)
		}
		once.Do(func() { c.audit(ev) })
		return
	}
	started()
	ev.Action, ev.Outcome = "exec.end", reason
	c.audit(ev)
}

// newExecID names a shell session, to pair its start with its end.
func newExecID() string {
	var b [6]byte
	_, _ = rand.Read(b[:]) // never fails (crypto/rand)
	return hex.EncodeToString(b[:])
}

// sendStreamFinal sends the last frame of a stream whose context may
// already be cancelled (idle timeout).
func (c *conn) sendStreamFinal(st *ioStream, f []byte) {
	if !c.waitSpace(c.ctx) {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.streams[st.id] == st {
		c.enqueue(f)
	}
}

func execErrFrame(id string, err error) []byte {
	if _, ok := kube.AsStatus(err); ok || kube.IsIdentityError(err) {
		return streamErrFrame(id, err)
	}
	// SPDY refusals carry the server's message only. Runtime errors nest
	// their cause at the end ("... exec: \"/bin/sh\": stat /bin/sh: no such
	// file or directory"), so a long message keeps its tail.
	msg := err.Error()
	if len(msg) > 300 {
		cut := len(msg) - 300
		for cut < len(msg) && !utf8.RuneStart(msg[cut]) {
			cut++
		}
		msg = "..." + msg[cut:]
	}
	return errFrame(id, http.StatusBadGateway, "exec failed: "+msg)
}

// auditCommand is the program a shell runs (argv[0], no arguments, which can
// hold secrets), or "other" when it has characters the audit log does not take.
func auditCommand(cmd []string) string {
	if len(cmd) == 0 {
		return ""
	}
	p := cmd[0]
	if len(p) > 64 {
		return "other"
	}
	for i := 0; i < len(p); i++ {
		c := p[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || strings.IndexByte("-_./:", c) >= 0) {
			return "other"
		}
	}
	return p
}

func (c *conn) audit(ev AuditEvent) {
	a := Auditor(nil)
	if c.h != nil {
		a = c.h.Auditor
	}
	if a == nil {
		a = SlogAuditor{Logger: c.log}
	}
	a.Audit(c.ctx, ev)
}

func (st *ioStream) nextSize() (kube.TerminalSize, bool) {
	st.connected()
	select {
	case s := <-st.sizes:
		return s, true
	case <-st.ctx.Done():
		return kube.TerminalSize{}, false
	}
}

func (c *conn) execStream(id string) *ioStream {
	c.mu.Lock()
	defer c.mu.Unlock()
	if st := c.streams[id]; st != nil && st.exec {
		return st
	}
	return nil
}

// resize applies to a live exec; for other ids it is ignored, so a resize
// racing a close produces nothing for that id.
func (c *conn) resize(m ClientMsg) {
	st := c.execStream(m.ID)
	if st == nil {
		return
	}
	if !validTermSize(m.Cols, m.Rows) {
		c.enqueue(errFrame(m.ID, http.StatusBadRequest, "invalid terminal size"))
		return
	}
	select { // latest size wins
	case <-st.sizes:
	default:
	}
	select {
	case st.sizes <- kube.TerminalSize{Cols: uint16(m.Cols), Rows: uint16(m.Rows)}:
	default:
	}
}

// stdin routes a binary frame to its exec session.
func (c *conn) stdin(data []byte) {
	id, payload, err := decodeBinary(data)
	if err != nil {
		c.enqueue(errFrame("", http.StatusBadRequest, err.Error()))
		return
	}
	st := c.execStream(id)
	if st == nil || st.ctx.Err() != nil || len(payload) == 0 {
		return
	}
	if len(payload) > maxStdinFrame {
		// Dropped, with an error of no stream: the shell goes on.
		c.enqueue(errFrame("", http.StatusRequestEntityTooLarge, "terminal input frame too large; send at most 32 KiB at a time"))
		return
	}
	st.lastInput.Store(time.Now().UnixNano())
	if st.offerStdin(payload) {
		return
	}
	// The process is not reading its input. Wait a little, then give up on
	// the session rather than block the socket or buffer without bound.
	t := time.NewTimer(stdinWait)
	defer t.Stop()
	for {
		select {
		case <-st.stdinFree:
			if st.offerStdin(payload) {
				return
			}
		case <-st.ctx.Done():
			return
		case <-t.C:
			st.mark(endStalled)
			c.sendStreamFinal(st, errFrame(id, http.StatusServiceUnavailable, "terminal input is not being read"))
			c.endStream(st)
			return
		}
	}
}

// offerStdin queues payload without waiting, unless the queue is full or
// already holds stdinQueueBytes of input the shell has not read.
func (st *ioStream) offerStdin(payload []byte) bool {
	n := int64(len(payload))
	if st.stdinSize.Add(n) > stdinQueueBytes && n < stdinQueueBytes {
		st.stdinSize.Add(-n)
		return false
	}
	select {
	case st.stdin <- payload:
		return true
	default:
		st.stdinSize.Add(-n)
		return false
	}
}

// stdinConsumed tells the writer that n bytes of input were read.
func (st *ioStream) stdinConsumed(n int) {
	st.stdinSize.Add(-int64(n))
	select {
	case st.stdinFree <- struct{}{}:
	default:
	}
}

type stdinReader struct {
	st  *ioStream
	buf []byte
	// held is the size of the chunk buf was cut from, released once it is read.
	held int
}

// Read gives the shell its input. Once the stream is over, what the user typed
// and the shell has not read is dropped, and only the hang-up follows.
func (r *stdinReader) Read(p []byte) (int, error) {
	r.st.connected()
	for {
		over := r.st.ctx.Err() != nil
		if over && r.held > 0 {
			r.buf, r.held = nil, 0
		}
		if len(r.buf) > 0 {
			break
		}
		if over {
			select {
			case r.buf = <-r.st.hang:
				r.held = 0
			case <-r.done():
				return 0, io.EOF
			}
			continue
		}
		select {
		case b := <-r.st.stdin:
			r.buf, r.held = b, len(b)
		case <-r.st.ctx.Done():
			if r.st.hang == nil {
				return 0, io.EOF
			}
		case <-r.done():
			return 0, io.EOF
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	if len(r.buf) == 0 && r.held > 0 {
		r.st.stdinConsumed(r.held)
		r.held = 0
	}
	return n, nil
}

// done is closed when the exec connection is gone.
func (r *stdinReader) done() <-chan struct{} {
	if r.st.proc == nil {
		return nil
	}
	return r.st.proc.Done()
}

// termWriter sends terminal output as binary frames, with backpressure.
type termWriter struct {
	c  *conn
	st *ioStream
}

// Write sends terminal output. Output of a stream that is over is dropped, not
// refused: an error would cut the connection before the hang-up has ended the
// shell.
func (w *termWriter) Write(p []byte) (int, error) {
	w.st.connected()
	n := 0
	for len(p) > 0 {
		k := min(len(p), maxTermChunk)
		if !w.c.sendStream(w.st, outFrame{bin: true, b: encodeBinary(w.st.id, p[:k])}) {
			return n + len(p), nil
		}
		n += k
		p = p[k:]
	}
	return n, nil
}
