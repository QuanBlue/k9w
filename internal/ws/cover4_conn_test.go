package ws

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"testing/iotest"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
)

// A removed cluster ends the subscriptions on it, each with its own frame.
func TestCloseClusterEndsSubscriptions(t *testing.T) {
	c, hd := streamServer(t, &fakeStreamer{}, nil)
	write(t, c, `{"op":"sub","id":"tb","gvr":"v1/configmaps","ns":"default"}`)
	for f := readFrame(t, c); f.T != "rows"; f = readFrame(t, c) {
	}
	hd.CloseCluster("")
	for {
		f := readFrame(t, c)
		if f.ID == "tb" && f.T == "err" {
			if f.Reason != ReasonUnknownCluster {
				t.Fatalf("got %+v", f)
			}
			break
		}
	}
	if n := hd.Hub.Watches(); n != 0 {
		t.Fatalf("%d watches", n)
	}
}

// An identity that has no client gets an error frame for a stream or a shell.
func TestStreamsUnavailable(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{{errors.New("no client"), 500}, {kube.ErrNoImpersonation, 403}} {
		c, _ := streamServer(t, &fakeStreamer{}, func(h *Handler) {
			h.ExecEnabled = true
			h.Streams = func(kube.Identity) (Streamer, error) { return nil, tc.err }
		})
		write(t, c, `{"op":"logs","id":"l","ns":"default","pod":"p","container":"c"}`)
		if f := readFrame(t, c); f.ID != "l" || f.Code != tc.code || f.Message != "cannot open the stream" {
			t.Fatalf("logs: %+v", f)
		}
		write(t, c, execMsg("e"))
		if f := readFrame(t, c); f.ID != "e" || f.Code != tc.code || f.Message != "cannot open the stream" {
			t.Fatalf("exec: %+v", f)
		}
	}
}

// A log stream that breaks after some lines says so.
func TestLogStreamInterrupted(t *testing.T) {
	fs := &fakeStreamer{logs: func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(io.MultiReader(strings.NewReader("one\n"), iotest.ErrReader(io.ErrUnexpectedEOF))), nil
	}}
	c, _ := streamServer(t, fs, nil)
	write(t, c, `{"op":"logs","id":"l","ns":"default","pod":"p","container":"c"}`)
	var lines []string
	for {
		f := readFrame(t, c)
		lines = append(lines, f.Lines...)
		if f.T == "err" {
			if f.Code != 502 || f.Message != "log stream interrupted" || len(lines) != 1 || lines[0] != "one" {
				t.Fatalf("got %+v, lines %v", f, lines)
			}
			return
		}
	}
}

// A subscription with the id of a log stream replaces the stream.
func TestSubReplacesLogStream(t *testing.T) {
	opened := make(chan context.Context, 1)
	fs := &fakeStreamer{logs: func(ctx context.Context, _, _ string, _ kube.LogOptions) (io.ReadCloser, error) {
		opened <- ctx
		r, w := io.Pipe()
		go func() { <-ctx.Done(); w.Close() }()
		return r, nil
	}}
	c, _ := streamServer(t, fs, nil)
	write(t, c, `{"op":"logs","id":"x","ns":"default","pod":"p","container":"c","follow":true}`)
	ctx := <-opened
	write(t, c, `{"op":"sub","id":"x","gvr":"v1/configmaps","ns":"default"}`)
	select {
	case <-ctx.Done():
	case <-time.After(3 * time.Second):
		t.Fatal("the log stream goes on")
	}
	if f := readFrame(t, c); f.ID != "x" || f.T != "cols" {
		t.Fatalf("got %+v", f)
	}
}

// A hub that cannot act as the identity answers sub and stats with an error.
func TestSubscribeFails(t *testing.T) {
	for _, tc := range []struct {
		err  error
		code int
	}{{errors.New("no client"), 500}, {kube.ErrInvalidIdentity, 403}} {
		hub := NewHub(func(kube.Identity) (Source, error) { return nil, tc.err }, HubOptions{})
		url, _ := limitServer(t, hub, nil)
		c, _, err := dial(t, url+"/?u=alice", url)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.CloseNow() })
		write(t, c, `{"op":"sub","id":"s","gvr":"v1/pods","ns":"default"}`)
		if f := readFrame(t, c); f.ID != "s" || f.Code != tc.code || f.Message != "cannot open the watch" {
			t.Fatalf("sub: %+v", f)
		}
		write(t, c, `{"op":"stats","id":"h"}`)
		if f := readFrame(t, c); f.ID != "h" || f.Code != tc.code || f.Message != "cannot open the watch" {
			t.Fatalf("stats: %+v", f)
		}
	}
}

// RecheckAll checks every open socket now; one whose session ended is closed.
func TestRecheckAll(t *testing.T) {
	var gone atomic.Bool
	check := func(*http.Request) error {
		if gone.Load() {
			return io.ErrClosedPipe
		}
		return nil
	}
	c, hd := streamServer(t, &fakeStreamer{}, func(h *Handler) {
		h.Recheck, h.RecheckOpen = check, check // the periodic check: the default interval
	})
	write(t, c, `{"op":"sub","id":"tb","gvr":"v1/configmaps","ns":"default"}`)
	if f := readFrame(t, c); f.T != "cols" {
		t.Fatalf("got %+v", f)
	}
	gone.Store(true)
	hd.RecheckAll()
	expectClosed(t, c)
}

// An assistant turn on a session that ended closes the socket instead.
func TestAITurnNeedsAValidSession(t *testing.T) {
	var turns atomic.Int32
	asst := &fakeAssistant{turn: func(context.Context, kube.Identity, netip.Addr, json.RawMessage, func(ai.Event) bool) { turns.Add(1) }}
	c, _ := streamServer(t, &fakeStreamer{}, func(h *Handler) {
		h.AI = asst
		h.Recheck = func(*http.Request) error { return io.ErrClosedPipe }
		h.RecheckFresh = time.Nanosecond
	})
	write(t, c, `{"op":"ai","id":"a","ai":{"text":"hi"}}`)
	expectClosed(t, c)
	if turns.Load() != 0 {
		t.Fatal("a turn ran")
	}
}

// A subscription the connection has registered but the hub has not opened yet
// (the window between the two) is still told and released when its cluster goes.
func TestClusterGoneTellsPendingSubs(t *testing.T) {
	c := unitConn(context.Background())
	defer c.cancel()
	c.hub = NewHub(func(kube.Identity) (Source, error) { return nil, errors.New("unused") }, HubOptions{})
	s := &Sub{ID: "p"}
	c.subs["p"] = s
	c.clusterGone()
	fs := queued(t, c)
	if len(fs) != 1 || fs[0].ID != "p" || fs[0].Reason != ReasonUnknownCluster {
		t.Fatalf("got %+v", fs)
	}
	if len(c.subs) != 0 {
		t.Fatalf("subs left: %v", c.subs)
	}
}

type errChecker struct{}

func (errChecker) Can(context.Context, kube.Access) (bool, error) { return false, io.ErrUnexpectedEOF }

// A watch needs list and watch: an access that cannot be checked leaves the
// verdict unknown, not allowed.
func TestAllOfUnknown(t *testing.T) {
	k := &accessCheck{ac: errChecker{}, seen: map[kube.Access]verdict{}}
	if v := k.verdict(context.Background(), watchNeed(watchKey{gvr: kube.GVR{Version: "v1", Resource: "pods"}})); v != accessUnknown {
		t.Fatalf("verdict %v", v)
	}
}

// A row with fewer cells (testRow has two) than the table has columns sends null for the rest.
func TestEncodeMissingCell(t *testing.T) {
	lay := newLayout(extPods, []kube.Column{{Name: "Name", Type: "string"}, {Name: "Extra", Type: "string"}, {Name: "More", Type: "string"}})
	row := testRow("u1", "p1", "x")
	e, err := lay.encode(&row)
	if err != nil {
		t.Fatal(err)
	}
	var got struct{ Cells []json.RawMessage }
	if err := json.Unmarshal(e.row, &got); err != nil {
		t.Fatal(err)
	}
	if last := got.Cells[len(got.Cells)-1]; string(last) != "null" {
		t.Fatalf("cells %s", e.row)
	}
}

// A stream without a hang-up channel ends its input when it ends.
func TestStdinReaderWithoutHangUp(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		r := &stdinReader{st: &ioStream{ctx: ctx, cancel: cancel, stdin: make(chan []byte)}}
		got := make(chan error, 1)
		go func() {
			_, err := r.Read(make([]byte, 8))
			got <- err
		}()
		synctest.Wait()
		cancel()
		if err := <-got; err != io.EOF {
			t.Fatalf("Read: %v", err)
		}
	})
}
