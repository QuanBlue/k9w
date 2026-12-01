package ws

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net/http"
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

// ioStream is one logs or exec stream of a connection.
type ioStream struct {
	id     string
	exec   bool
	ai     bool // an assistant turn; counts against neither limit
	ctx    context.Context
	cancel context.CancelFunc

	// exec only
	stdin     chan []byte
	stdinSize atomic.Int64  // bytes queued or being read
	stdinFree chan struct{} // signalled when the shell has read some input
	sizes     chan kube.TerminalSize
	lastInput atomic.Int64 // unix nanoseconds
	idle      atomic.Bool
}

func (c *conn) newStream(id string, exec bool) *ioStream {
	ctx, cancel := context.WithCancel(c.ctx)
	st := &ioStream{id: id, exec: exec, ctx: ctx, cancel: cancel}
	if exec {
		st.stdin = make(chan []byte, stdinQueue)
		st.stdinFree = make(chan struct{}, 1)
		st.sizes = make(chan kube.TerminalSize, 1)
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
func (c *conn) sendStream(st *ioStream, f outFrame) bool {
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

func (c *conn) maxExec() int {
	if c.h != nil && c.h.MaxExec > 0 {
		return c.h.MaxExec
	}
	return defaultMaxExec
}

func (c *conn) execIdle() time.Duration {
	if c.h != nil && c.h.ExecIdleTimeout > 0 {
		return c.h.ExecIdleTimeout
	}
	return defaultExecIdle
}

func streamErrFrame(id string, err error) []byte {
	if se, ok := kube.AsStatus(err); ok {
		return errFrame(id, se.Code, se.Message)
	}
	if kube.IsIdentityError(err) {
		return errFrame(id, http.StatusForbidden, "not allowed for this user")
	}
	return errFrame(id, http.StatusBadGateway, "cannot reach the Kubernetes API server")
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
		c.runLogs(st, src, m.NS, m.Pod, opts)
	}()
}

func (c *conn) runLogs(st *ioStream, src Streamer, ns, pod string, opts kube.LogOptions) {
	rc, err := src.Logs(st.ctx, ns, pod, opts)
	if err != nil {
		if st.ctx.Err() == nil {
			c.sendStream(st, outFrame{b: streamErrFrame(st.id, err)})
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
		c.sendStream(st, outFrame{b: endFrame(st.id)})
	default:
		c.log.Debug("log stream failed", "err", err)
		c.sendStream(st, outFrame{b: errFrame(st.id, http.StatusBadGateway, "log stream interrupted")})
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
	if c.h == nil || !c.h.ExecEnabled {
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
	if !c.start(st) {
		st.cancel()
		c.enqueue(errFrame(m.ID, http.StatusTooManyRequests, "too many shell sessions on this connection"))
		return
	}
	st.sizes <- kube.TerminalSize{Cols: uint16(cols), Rows: uint16(rows)}
	c.wg.Add(1)
	go func() {
		defer c.wg.Done()
		defer c.endStream(st)
		c.runExec(st, src, m, ev)
	}()
}

func (c *conn) runExec(st *ioStream, src Streamer, m ClientMsg, ev AuditEvent) {
	ev.Outcome = "started"
	c.audit(ev)
	go st.watchIdle(c.execIdle())

	code, err := src.Exec(st.ctx, m.NS, m.Pod, kube.ExecOptions{
		Container: m.Container, Command: m.Command,
		Stdin:  &stdinReader{st: st},
		Stdout: &termWriter{c: c, st: st},
		Resize: st.nextSize,
	})

	ev.Action = "exec.end"
	switch {
	case st.idle.Load():
		ev.Outcome = "idle_timeout"
		c.sendStreamFinal(st, errReasonFrame(st.id, http.StatusRequestTimeout, "idle_timeout", "shell closed after inactivity"))
	case c.ctx.Err() != nil:
		ev.Outcome = "disconnected"
	case st.ctx.Err() != nil:
		ev.Outcome = "closed"
	case err == nil:
		ev.Outcome = "exited"
		ev.ExitCode = &code
		c.sendStreamFinal(st, exitFrame(st.id, code))
	default:
		ev.Outcome = "error"
		c.log.Debug("exec failed", "err", err)
		c.sendStreamFinal(st, execErrFrame(st.id, err))
	}
	c.audit(ev)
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

func (st *ioStream) watchIdle(d time.Duration) {
	tick := min(max(d/10, 10*time.Millisecond), 30*time.Second)
	t := time.NewTicker(tick)
	defer t.Stop()
	for {
		select {
		case <-st.ctx.Done():
			return
		case <-t.C:
			if time.Since(time.Unix(0, st.lastInput.Load())) > d {
				st.idle.Store(true)
				st.cancel()
				return
			}
		}
	}
}

func (st *ioStream) nextSize() (kube.TerminalSize, bool) {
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
	st.lastInput.Store(time.Now().UnixNano())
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
	if st == nil || len(payload) == 0 {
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

func (r *stdinReader) Read(p []byte) (int, error) {
	if len(r.buf) == 0 {
		select {
		case b := <-r.st.stdin:
			r.buf, r.held = b, len(b)
		case <-r.st.ctx.Done():
			return 0, io.EOF
		}
	}
	n := copy(p, r.buf)
	r.buf = r.buf[n:]
	if len(r.buf) == 0 {
		r.st.stdinConsumed(r.held)
	}
	return n, nil
}

// termWriter sends terminal output as binary frames, with backpressure.
type termWriter struct {
	c  *conn
	st *ioStream
}

func (w *termWriter) Write(p []byte) (int, error) {
	n := 0
	for len(p) > 0 {
		k := min(len(p), maxTermChunk)
		if !w.c.sendStream(w.st, outFrame{bin: true, b: encodeBinary(w.st.id, p[:k])}) {
			return n, io.ErrClosedPipe
		}
		n += k
		p = p[k:]
	}
	return n, nil
}
