package ws

// How a stream ends: why, the hang-up of a shell, its limits and the end of
// everything on a connection whose session is over.

import (
	"fmt"
	"net/http"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Why a stream was ended by the server or its connection. They are the "end="
// of the audit records.
const (
	endClosed       = "closed"       // the client closed or replaced it
	endDisconnected = "disconnected" // the socket went away, or the server stops
	endIdle         = "idle_timeout"
	endLifetime     = "max_lifetime"
	endAccess       = "access_removed"
	endUnverified   = "access_unverified"
	endSession      = "session_ended"
	endCluster      = "cluster_removed"
	endFeatureOff   = "feature_disabled" // shells were switched off on the server
	endStalled      = "input_stalled"
	endExited       = "exited"
	endError        = "error"
)

const (
	defaultExecLifetime = 4 * time.Hour
	defaultMaxUserExec  = 8
	// defaultHangupWait is how long a shell gets to end after it was hung up,
	// before its connection to the API server is cut.
	defaultHangupWait = 1500 * time.Millisecond
	// maxStdinFrame bounds the input in one frame. The page splits a paste
	// into smaller frames (web/src/ws/client.ts).
	maxStdinFrame = 32 << 10
)

// mark records why st ends; the first reason stays.
func (st *ioStream) mark(reason string) { st.why.CompareAndSwap(nil, &reason) }

func (st *ioStream) reason() string {
	if p := st.why.Load(); p != nil {
		return *p
	}
	return ""
}

// stop ends st for a reason. A shell is hung up (hangUp).
func (st *ioStream) stop(reason string) {
	st.mark(reason)
	st.cancel()
}

// expire ends a live stream and tells the client why, in one step: the frame
// is queued while the stream is still the one of its id, and nothing is sent
// for it afterwards.
func (c *conn) expire(st *ioStream, reason string, code int, message string) {
	c.mu.Lock()
	if c.streams[st.id] != st {
		c.mu.Unlock()
		return
	}
	st.mark(reason)
	if st.debug {
		// Debug streams send their final error frame after pod cleanup so the
		// client receives the cleanup outcome on the final frame.
		st.expireErr.CompareAndSwap(nil, &streamExpire{code: code, reason: reason, message: message})
		c.mu.Unlock()
		st.cancel()
		return
	}
	delete(c.streams, st.id)
	c.enqueue(errReasonFrame(st.id, code, reason, message))
	c.mu.Unlock()
	st.cancel()
}

// endAll ends every subscription and stream of the connection, without frames:
// the socket is about to be closed. After it, input that is still on its way
// reaches no shell.
func (c *conn) endAll(reason string) {
	c.mu.Lock()
	subs, streams := c.subs, c.streams
	c.subs = map[string]*Sub{}
	c.streams = map[string]*ioStream{}
	for _, st := range streams {
		st.mark(reason)
	}
	c.mu.Unlock()
	for _, s := range subs {
		c.hub.Unsubscribe(s)
	}
	for _, st := range streams {
		st.cancel()
	}
}

// Closing the connection of an exec does not end the process: the kubelet's
// runtime leaves the shell running in the container. So a shell that is closed
// is first hung up through its terminal: Ctrl-C interrupts what runs in the
// foreground, then Ctrl-U (clear the line) and Ctrl-D (end of input) make the
// shell, or a program reading its input, exit. They are repeated for nested
// shells until the process ends or the wait is over. A full-screen program that
// ignores both is left behind (docs/security.md).
func (st *ioStream) hangUp(wait time.Duration, done <-chan struct{}) {
	select {
	case <-done:
		return
	case <-st.ctx.Done():
	}
	defer st.kill()
	if !st.up.Load() {
		return // never connected: there is nothing to hang up
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	gap := time.NewTicker(max(wait/10, time.Millisecond))
	defer gap.Stop()
	steps := [][]byte{{0x03}, {0x15, 0x04}, {0x04}}
	for i := 0; ; i++ {
		select {
		case st.hang <- steps[i%len(steps)]:
		case <-done:
			return
		case <-deadline.C:
			return
		}
		select {
		case <-gap.C:
		case <-done:
			return
		case <-deadline.C:
			return
		}
	}
}

func (c *conn) hangupWait() time.Duration {
	if c.h != nil && c.h.hangupWait > 0 {
		return c.h.hangupWait
	}
	return defaultHangupWait
}

func (c *conn) execLifetime() time.Duration {
	if c.h != nil && c.h.ExecMaxLifetime > 0 {
		return c.h.ExecMaxLifetime
	}
	return defaultExecLifetime
}

// watchShell ends a shell that gets no input for the idle timeout, or that has
// been open for the maximum lifetime.
func (c *conn) watchShell(st *ioStream) {
	life := c.execLifetime()
	tick := min(max(c.execIdle()/10, 10*time.Millisecond), 30*time.Second)
	t := time.NewTicker(tick)
	defer t.Stop()
	end := time.NewTimer(life)
	defer end.Stop()
	for {
		select {
		case <-st.ctx.Done():
			return
		case <-end.C:
			c.expire(st, endLifetime, http.StatusRequestTimeout, "shell closed: it reached the maximum lifetime of "+life.String())
			return
		case <-t.C:
			// Read again each time: the timeout can be changed at runtime.
			if time.Since(time.Unix(0, st.lastInput.Load())) > c.execIdle() {
				c.expire(st, endIdle, http.StatusRequestTimeout, "shell closed after inactivity")
				return
			}
		}
	}
}

// userExecLimit is the live cap on one user's terminals.
func (h *Handler) userExecLimit() int {
	if h == nil {
		return defaultMaxUserExec
	}
	if h.MaxExecPerUserFn != nil {
		if n := h.MaxExecPerUserFn(); n > 0 {
			return n
		}
	}
	if h.MaxExecPerUser > 0 {
		return h.MaxExecPerUser
	}
	return defaultMaxUserExec
}

// tooManyTerminals is the err frame of a terminal over the user's limit.
func tooManyTerminals(id string, limit int) []byte {
	return errReasonFrame(id, http.StatusTooManyRequests, ReasonTooManyTerminals, fmt.Sprintf("at most %d terminals at once; close one", limit))
}

// ReasonTooManyTerminals refuses a shell or debug session over the per-user cap.
const ReasonTooManyTerminals = "too_many_terminals"

// takeShell counts one more terminal (shell or debug session) of user, unless
// the user has the maximum already. The returned function gives the slot back;
// limit is the cap that applied.
func (h *Handler) takeShell(user string) (free func(), limit int, ok bool) {
	limit = h.userExecLimit()
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.shells[user] >= limit {
		return nil, limit, false
	}
	if h.shells == nil {
		h.shells = map[string]int{}
	}
	h.shells[user]++
	return func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.shells[user]--; h.shells[user] <= 0 {
			delete(h.shells, user)
		}
	}, limit, true
}

// CloseShells ends every open shell: shell access was switched off at runtime.
// Each page is told, and watches and log streams stay open.
func (h *Handler) CloseShells() {
	for _, c := range h.openConns(func(*conn) bool { return true }) {
		c.closeShells()
	}
}

func (c *conn) closeShells() {
	c.mu.Lock()
	var shells []*ioStream
	for _, st := range c.streams {
		if st.exec {
			shells = append(shells, st)
		}
	}
	c.mu.Unlock()
	for _, st := range shells {
		c.expire(st, endFeatureOff, http.StatusForbidden, "shell access was disabled on this server")
	}
}

func normClusterID(cluster string) string {
	if cluster == "" {
		return "default"
	}
	return cluster
}

// CloseDebug ends open debug sessions across all clusters when global
// feature-debug (nodeOnly false) or node debug (nodeOnly true) is switched off.
func (h *Handler) CloseDebug(nodeOnly bool) {
	msg := "debug containers were disabled on this server (feature-debug is off)"
	if nodeOnly {
		msg = "node debug was disabled on this server"
	}
	for _, c := range h.openConns(func(*conn) bool { return true }) {
		c.closeDebug(nodeOnly, msg)
	}
}

// CloseClusterDebug ends open debug sessions on one cluster when that cluster's
// debug switch (nodeOnly false) or node-debug switch (nodeOnly true) is turned off.
func (h *Handler) CloseClusterDebug(cluster string, nodeOnly bool) {
	want := normClusterID(cluster)
	msg := "debug containers were disabled on this cluster (Admin > Clusters > Edit > Debug)"
	if nodeOnly {
		msg = "node debug was disabled on this cluster (Admin > Clusters > Edit > Debug)"
	}
	for _, c := range h.openConns(func(c *conn) bool { return normClusterID(c.id.Cluster) == want }) {
		c.closeDebug(nodeOnly, msg)
	}
}

func (c *conn) closeDebug(nodeOnly bool, msg string) {
	c.mu.Lock()
	var list []*ioStream
	for _, st := range c.streams {
		if !st.debug {
			continue
		}
		if !nodeOnly || st.debugMode == string(kube.DebugModeNode) {
			list = append(list, st)
		}
	}
	c.mu.Unlock()
	for _, st := range list {
		c.expire(st, endFeatureOff, http.StatusForbidden, msg)
	}
}

// logAuditEvery is how often the same log read of the same user is recorded.
const logAuditEvery = time.Minute

// auditedLog reports whether a log read with this key is to be recorded: not if
// it was within logAuditEvery (a view that reconnects, a repeated key press).
func (h *Handler) auditedLog(key string, now time.Time) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t, ok := h.logSeen[key]; ok && now.Sub(t) < logAuditEvery {
		return false
	}
	if h.logSeen == nil {
		h.logSeen = map[string]time.Time{}
	}
	if len(h.logSeen) >= 4096 {
		for k, t := range h.logSeen {
			if now.Sub(t) >= logAuditEvery {
				delete(h.logSeen, k)
			}
		}
		if len(h.logSeen) >= 4096 {
			// Too many distinct reads to remember: record them all.
			return true
		}
	}
	h.logSeen[key] = now
	return true
}

// openConns returns the open sockets that match.
func (h *Handler) openConns(match func(*conn) bool) []*conn {
	h.mu.Lock()
	defer h.mu.Unlock()
	var cs []*conn
	for c := range h.conns {
		if match(c) {
			cs = append(cs, c)
		}
	}
	return cs
}

// RecheckUser re-checks the sessions of the user's open sockets now, instead of
// at their next periodic check, and closes the ones that are no longer valid:
// after a logout, a password change or a deleted passkey.
func (h *Handler) RecheckUser(username string) {
	for _, c := range h.openConns(func(c *conn) bool { return c.id.Username == username }) {
		go c.stillValid() // closing waits for the client's reply
	}
}

// RecheckAll is RecheckUser for every open socket: an administrator changed
// accounts or groups.
func (h *Handler) RecheckAll() {
	for _, c := range h.openConns(func(*conn) bool { return true }) {
		go c.stillValid()
	}
}
