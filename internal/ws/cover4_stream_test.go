package ws

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
)

// unitConn is a connection without a socket, for the stream functions.
func unitConn(parent context.Context) *conn {
	ctx, cancel := context.WithCancel(parent)
	return &conn{ctx: ctx, cancel: cancel, log: slog.New(slog.DiscardHandler),
		out: make(chan outFrame, sendQueueLen), space: make(chan struct{}, 1),
		subs: map[string]*Sub{}, streams: map[string]*ioStream{}}
}

// queued decodes the text frames waiting in c's queue.
func queued(t *testing.T, c *conn) []frame {
	t.Helper()
	var out []frame
	for {
		select {
		case f := <-c.out:
			var fr frame
			if err := json.Unmarshal(f.b, &fr); err != nil {
				t.Fatalf("frame %s: %v", f.b, err)
			}
			out = append(out, fr)
		default:
			return out
		}
	}
}

// Frames of a stream that is no longer the live one of its id are not sent;
// terminal output of such a stream is dropped, not refused.
func TestSendForReplacedStream(t *testing.T) {
	c := unitConn(context.Background())
	st := c.newStream("s", true)
	if c.sendStream(st, outFrame{b: []byte(`{}`)}) {
		t.Fatal("sent for a stream that is not live")
	}
	w := &termWriter{c: c, st: st}
	if n, err := w.Write([]byte("output")); n != 6 || err != nil {
		t.Fatalf("Write = %d, %v", n, err)
	}
	if len(c.out) != 0 {
		t.Fatal("queued")
	}
	// A final frame after the connection ended is not sent either.
	c.streams["s"] = st
	c.cancel()
	c.sendStreamFinal(st, exitFrame("s", 0))
	if len(c.out) != 0 {
		t.Fatal("queued after the end")
	}
}

func TestMaxExecFromHandler(t *testing.T) {
	// Never below the per-user limit (default 8): one tab may hold them all.
	if n := (&conn{h: &Handler{MaxExec: 3, MaxExecPerUser: 2}}).maxExec(); n != 3 {
		t.Fatalf("maxExec %d", n)
	}
	if n := (&conn{h: &Handler{MaxExec: 3}}).maxExec(); n != 8 {
		t.Fatalf("maxExec %d", n)
	}
}

// A long error is cut at a rune boundary.
func TestExecErrFrameCutsAtRuneStart(t *testing.T) {
	msg := strings.Repeat("é", 200) + "x" // the 300-byte tail starts inside an é
	var f frame
	if err := json.Unmarshal(execErrFrame("e", io.ErrUnexpectedEOF), &f); err != nil || f.Code != 502 {
		t.Fatalf("%+v %v", f, err)
	}
	if err := json.Unmarshal(execErrFrame("e", errString(msg)), &f); err != nil {
		t.Fatal(err)
	}
	if !utf8.ValidString(f.Message) || !strings.HasPrefix(f.Message, "exec failed: ...é") || !strings.HasSuffix(f.Message, "éx") {
		t.Fatalf("message %q", f.Message)
	}
}

type errString string

func (e errString) Error() string { return string(e) }

func TestResize(t *testing.T) {
	c := unitConn(context.Background())
	st := c.newStream("t", true)
	c.streams["t"] = st
	c.resize(ClientMsg{ID: "t", Cols: 0, Rows: 0})
	if fs := queued(t, c); len(fs) != 1 || fs[0].Code != 400 || fs[0].Message != "invalid terminal size" {
		t.Fatalf("frames %+v", fs)
	}
	// Sizes the shell has not taken yet are replaced: the latest size wins.
	c.resize(ClientMsg{ID: "t", Cols: 100, Rows: 30})
	c.resize(ClientMsg{ID: "t", Cols: 120, Rows: 40})
	if s := <-st.sizes; s != (kube.TerminalSize{Cols: 120, Rows: 40}) || len(st.sizes) != 0 {
		t.Fatalf("size %+v, %d more", s, len(st.sizes))
	}
}

// shellWithFullInput is a live shell whose input queue is full.
func shellWithFullInput() (*conn, *ioStream) {
	c := unitConn(context.Background())
	st := c.newStream("t", true)
	c.streams["t"] = st
	for range stdinQueue {
		st.stdin <- []byte("x")
	}
	return c, st
}

// Input for a shell that does not read waits: it goes in when the shell reads,
// is dropped when the stream ends, and ends a shell that reads nothing for
// stdinWait.
func TestStdinWaitsForTheShell(t *testing.T) {
	t.Run("read meanwhile", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, st := shellWithFullInput()
			done := make(chan struct{})
			go func() { c.stdin(encodeBinary("t", []byte("y"))); close(done) }()
			synctest.Wait()
			<-st.stdin
			st.stdinConsumed(1)
			<-done
			var last []byte
			for len(st.stdin) > 0 {
				last = <-st.stdin
			}
			if string(last) != "y" {
				t.Fatalf("last input %q", last)
			}
		})
	})
	t.Run("stream ends", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, st := shellWithFullInput()
			done := make(chan struct{})
			go func() { c.stdin(encodeBinary("t", []byte("y"))); close(done) }()
			synctest.Wait()
			st.cancel()
			<-done
			if len(st.stdin) != stdinQueue || len(c.out) != 0 {
				t.Fatal("the input or a frame went somewhere")
			}
		})
	})
	t.Run("stalled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			c, st := shellWithFullInput()
			c.stdin(encodeBinary("t", []byte("y"))) // returns after stdinWait (fake time)
			fs := queued(t, c)
			if len(fs) != 1 || fs[0].ID != "t" || fs[0].Code != http.StatusServiceUnavailable {
				t.Fatalf("frames %+v", fs)
			}
			if st.reason() != endStalled || st.ctx.Err() == nil || c.streams["t"] != nil {
				t.Fatalf("reason %q", st.reason())
			}
		})
	})
}

func TestStdinReaderEnds(t *testing.T) {
	// The exec connection is gone: end of input.
	c := unitConn(context.Background())
	st := c.newStream("t", true)
	st.kill()
	if n, err := (&stdinReader{st: st}).Read(make([]byte, 8)); n != 0 || err != io.EOF {
		t.Fatalf("Read = %d, %v", n, err)
	}
	// The stream is over and the connection gone: end of input too.
	st2 := c.newStream("u", true)
	st2.cancel()
	st2.kill()
	if n, err := (&stdinReader{st: st2}).Read(make([]byte, 8)); n != 0 || err != io.EOF {
		t.Fatalf("Read = %d, %v", n, err)
	}
	// Over: what was typed and not read is dropped; the hang-up follows.
	st3 := c.newStream("v", true)
	st3.cancel()
	go func() { st3.hang <- []byte{0x04} }()
	r := &stdinReader{st: st3, buf: []byte("rm -rf"), held: 6}
	p := make([]byte, 8)
	if n, err := r.Read(p); n != 1 || err != nil || p[0] != 0x04 {
		t.Fatalf("Read = %d %v %q", n, err, p[:n])
	}
	st3.kill()
}

func TestHangUp(t *testing.T) {
	// Never connected: nothing to hang up, the exec connection is cut.
	c := unitConn(context.Background())
	st := c.newStream("t", true)
	st.cancel()
	st.hangUp(time.Hour, make(chan struct{}))
	if st.proc.Err() == nil {
		t.Fatal("not killed")
	}
	// The process ends while the hang-up waits to be read.
	synctest.Test(t, func(t *testing.T) {
		c := unitConn(context.Background())
		st := c.newStream("t", true)
		st.up.Store(true)
		st.cancel()
		done, fin := make(chan struct{}), make(chan struct{})
		go func() { st.hangUp(time.Hour, done); close(fin) }()
		synctest.Wait() // blocked sending the first step: nobody reads
		close(done)
		<-fin
		if st.proc.Err() == nil {
			t.Fatal("not killed")
		}
	})
}

func TestExpireReplacedStream(t *testing.T) {
	c := unitConn(context.Background())
	st := c.newStream("t", false)
	c.expire(st, endIdle, 408, "idle")
	if len(c.out) != 0 || st.ctx.Err() != nil {
		t.Fatal("a stream that is not live was expired")
	}
}

// Text of a turn is flushed at once beyond aiTextBytes; an event that follows
// text the client can no longer get ends the turn.
func TestAIOutFlushes(t *testing.T) {
	c := unitConn(context.Background())
	st := c.newStream("a", false)
	c.streams["a"] = st
	o := &aiOut{c: c, st: st}
	big := strings.Repeat("x", aiTextBytes)
	if !o.emit(ai.Event{Ev: ai.EvText, Text: big}) {
		t.Fatal("emit failed")
	}
	if len(c.out) != 1 || o.timer != nil {
		t.Fatalf("%d frames, timer %v", len(c.out), o.timer)
	}
	var body struct{ T, Ev, Text string }
	if err := json.Unmarshal((<-c.out).b, &body); err != nil || body.T != "ai" || body.Text != big {
		t.Fatalf("frame %+v %v", body.T, err)
	}
	// Not live any more (replaced), though not cancelled.
	delete(c.streams, "a")
	if !o.emit(ai.Event{Ev: ai.EvText, Text: "y"}) {
		t.Fatal("buffering failed")
	}
	if o.emit(ai.Event{Ev: ai.EvDone}) {
		t.Fatal("the turn went on")
	}
	o.finish()
	if len(c.out) != 0 {
		t.Fatal("sent for a stream that is not live")
	}
}

// wsPair returns the server side of a socket and its client.
func wsPair(t *testing.T, opts *websocket.DialOptions) (*websocket.Conn, *websocket.Conn) {
	t.Helper()
	got := make(chan *websocket.Conn, 1)
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		got <- c
		<-release
	}))
	t.Cleanup(srv.Close)
	t.Cleanup(func() { close(release) })
	cl, _, err := websocket.Dial(context.Background(), "ws"+strings.TrimPrefix(srv.URL, "http"), opts)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cl.CloseNow() })
	s := <-got
	t.Cleanup(func() { _ = s.CloseNow() })
	return s, cl
}

func TestPinger(t *testing.T) {
	old := pingInterval
	pingInterval = 5 * time.Millisecond
	t.Cleanup(func() { pingInterval = old })

	// Answered pings go on until the connection ends.
	var pings atomic.Int32
	srv, cl := wsPair(t, &websocket.DialOptions{OnPingReceived: func(context.Context, []byte) bool { pings.Add(1); return true }})
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() { _, _, _ = cl.Read(ctx) }()  // answers pings
	go func() { _, _, _ = srv.Read(ctx) }() // reads the pongs
	c := &conn{ws: srv, cancel: func() {}}  // a ping cut by the end may fail
	done := make(chan struct{})
	go func() { c.pinger(ctx); close(done) }()
	waitUntil(t, "two pings", func() bool { return pings.Load() >= 2 })
	cancel()
	<-done

	// A ping that fails ends the connection.
	srv2, _ := wsPair(t, nil)
	_ = srv2.CloseNow()
	cctx, ccancel := context.WithCancel(context.Background())
	c2 := &conn{ws: srv2, cancel: ccancel}
	c2.pinger(cctx)
	if cctx.Err() == nil {
		t.Fatal("the connection was not ended")
	}
}

// A client that does not answer the close is cut after closeWait.
func TestCleanupDoesNotWaitForTheClient(t *testing.T) {
	old := closeWait
	closeWait = 10 * time.Millisecond
	t.Cleanup(func() { closeWait = old })
	srv, cl := wsPair(t, nil) // the client does not read until the end
	t.Cleanup(func() { go func() { _, _, _ = cl.Read(context.Background()) }() })
	h := testHub(newFakeSource())
	t.Cleanup(h.Close)
	ctx, cancel := context.WithCancel(context.Background())
	c := &conn{ws: srv, hub: h, ctx: ctx, cancel: cancel, subs: map[string]*Sub{}, streams: map[string]*ioStream{}}
	start := time.Now()
	c.cleanup()
	if d := time.Since(start); d > 3*time.Second {
		t.Fatalf("waited %v", d)
	}
	if ctx.Err() == nil {
		t.Fatal("not cancelled")
	}
}
