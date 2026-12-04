package ws

import (
	"context"
	"encoding/json"
	"io"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
)

// fakeAssistant runs a function as the turn.
type fakeAssistant struct {
	turn func(ctx context.Context, id kube.Identity, ip netip.Addr, msg json.RawMessage, emit func(ai.Event) bool)
}

func (f *fakeAssistant) Turn(ctx context.Context, id kube.Identity, ip netip.Addr, msg json.RawMessage, emit func(ai.Event) bool) {
	f.turn(ctx, id, ip, msg, emit)
}

// aiIn is an "ai" frame as the browser reads it.
type aiIn struct {
	ID      string         `json:"id"`
	T       string         `json:"t"`
	Ev      string         `json:"ev"`
	Conv    string         `json:"conv"`
	Text    string         `json:"text"`
	Tool    *ai.ToolEvent  `json:"tool"`
	End     string         `json:"end"`
	Code    int            `json:"code"`
	Reason  string         `json:"reason"`
	Message string         `json:"message"`
	Usage   map[string]any `json:"usage"`
	Lines   []string       `json:"lines"`
}

func readAI(t *testing.T, c *websocket.Conn) aiIn {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_, b, err := c.Read(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var f aiIn
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	return f
}

func aiServer(t *testing.T, a Assistant) *websocket.Conn {
	t.Helper()
	fs := &fakeStreamer{logs: func(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
		return io.NopCloser(strings.NewReader("hello\n")), nil
	}}
	c, _ := streamServer(t, fs, func(h *Handler) {
		h.MaxSubs = 1
		if a != nil {
			h.AI = a
		}
	})
	return c
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func waitFor(t *testing.T, ch <-chan struct{}, what string) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(3 * time.Second):
		t.Fatalf("timeout waiting for %s", what)
	}
}

func TestAIFramesAndTextOrder(t *testing.T) {
	type call struct {
		id  kube.Identity
		ip  netip.Addr
		msg json.RawMessage
	}
	calls := make(chan call, 2)
	a := &fakeAssistant{turn: func(_ context.Context, id kube.Identity, ip netip.Addr, msg json.RawMessage, emit func(ai.Event) bool) {
		calls <- call{id, ip, msg}
		emit(ai.Event{Ev: ai.EvConv, Conv: "abc"})
		emit(ai.Event{Ev: ai.EvText, Text: "Hel"})
		emit(ai.Event{Ev: ai.EvText, Text: "lo "})
		emit(ai.Event{Ev: ai.EvTool, Tool: &ai.ToolEvent{Call: "c1", Name: "list", Target: "pods", State: "start"}})
		emit(ai.Event{Ev: ai.EvText, Text: "world"})
		emit(ai.Event{Ev: ai.EvDone, End: ai.EndAnswer, Usage: &ai.Usage{InputTokens: 3, OutputTokens: 4}})
	}}
	c := aiServer(t, a)
	write(t, c, `{"op":"ai","id":"q1","ai":{"kind":"ask","text":"why"}}`)

	want := []struct{ ev, text string }{
		{"conv", ""}, {"text", "Hello "}, {"tool", ""}, {"text", "world"}, {"done", ""},
	}
	for i, w := range want {
		f := readAI(t, c)
		if f.ID != "q1" || f.T != "ai" || f.Ev != w.ev || f.Text != w.text {
			t.Fatalf("frame %d: %+v, want %+v", i, f, w)
		}
		switch f.Ev {
		case "conv":
			if f.Conv != "abc" {
				t.Fatalf("conv %+v", f)
			}
		case "tool":
			if f.Tool == nil || f.Tool.Name != "list" || f.Tool.State != "start" {
				t.Fatalf("tool %+v", f)
			}
		case "done":
			if f.End != "answer" || f.Usage["in"] != float64(3) || f.Usage["out"] != float64(4) {
				t.Fatalf("done %+v", f)
			}
		}
	}
	got := <-calls
	if string(got.msg) != `{"kind":"ask","text":"why"}` {
		t.Fatalf("payload %s", got.msg)
	}
	if got.id.Username != kube.DevIdentity().Username || !got.ip.IsValid() || !got.ip.IsLoopback() {
		t.Fatalf("identity %+v ip %v", got.id, got.ip)
	}

	// The id of a finished turn is free again.
	write(t, c, `{"op":"ai","id":"q1","ai":{"kind":"ask"}}`)
	if f := readAI(t, c); f.Ev != "conv" || f.ID != "q1" {
		t.Fatalf("second turn: %+v", f)
	}
}

// The next turn may start as soon as the browser has read "done", even when the
// finished one has not returned yet.
func TestAINextTurnRightAfterDone(t *testing.T) {
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })
	a := &fakeAssistant{turn: func(_ context.Context, _ kube.Identity, _ netip.Addr, _ json.RawMessage, emit func(ai.Event) bool) {
		emit(ai.Event{Ev: ai.EvDone, End: ai.EndAnswer})
		<-release
	}}
	c := aiServer(t, a)
	for _, id := range []string{"q1", "q2", "q2"} {
		write(t, c, `{"op":"ai","id":"`+id+`","ai":{"kind":"ask"}}`)
		if f := readAI(t, c); f.ID != id || f.Ev != "done" {
			t.Fatalf("turn %s: %+v", id, f)
		}
	}
}

func TestAITextFlushesWithoutFollowingEvent(t *testing.T) {
	release := make(chan struct{})
	a := &fakeAssistant{turn: func(ctx context.Context, _ kube.Identity, _ netip.Addr, _ json.RawMessage, emit func(ai.Event) bool) {
		emit(ai.Event{Ev: ai.EvText, Text: "partial"})
		<-release // the turn is still running: the timer must send the text
	}}
	c := aiServer(t, a)
	write(t, c, `{"op":"ai","id":"q","ai":{}}`)
	if f := readAI(t, c); f.Ev != "text" || f.Text != "partial" {
		t.Fatalf("got %+v", f)
	}
	close(release)
}

func TestAICloseCancelsTurn(t *testing.T) {
	started, ended := make(chan struct{}, 1), make(chan struct{}, 1)
	emitted := true
	a := &fakeAssistant{turn: func(ctx context.Context, _ kube.Identity, _ netip.Addr, _ json.RawMessage, emit func(ai.Event) bool) {
		emit(ai.Event{Ev: ai.EvConv, Conv: "x"})
		signal(started)
		<-ctx.Done()
		emitted = emit(ai.Event{Ev: ai.EvDone, End: ai.EndStopped})
		signal(ended)
	}}
	c := aiServer(t, a)
	write(t, c, `{"op":"ai","id":"q","ai":{}}`)
	if f := readAI(t, c); f.Ev != "conv" {
		t.Fatalf("got %+v", f)
	}
	waitFor(t, started, "turn start")
	write(t, c, `{"op":"close","id":"q"}`)
	waitFor(t, ended, "cancel")
	if emitted {
		t.Fatal("emit succeeded after the stream was closed")
	}
	// Nothing was sent for q after the close: the next frame is the answer to
	// a logs stream with another id.
	write(t, c, `{"op":"logs","id":"l","ns":"default","pod":"p"}`)
	if f := readAI(t, c); f.ID != "l" || f.T != "log" {
		t.Fatalf("got %+v", f)
	}
}

func TestAISecondTurnRefused(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	a := &fakeAssistant{turn: func(ctx context.Context, _ kube.Identity, _ netip.Addr, _ json.RawMessage, emit func(ai.Event) bool) {
		signal(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		emit(ai.Event{Ev: ai.EvDone, End: ai.EndAnswer})
	}}
	c := aiServer(t, a)
	write(t, c, `{"op":"ai","id":"one","ai":{}}`)
	waitFor(t, started, "first turn")
	write(t, c, `{"op":"ai","id":"two","ai":{}}`)
	if f := readAI(t, c); f.ID != "two" || f.T != "err" || f.Code != 429 {
		t.Fatalf("got %+v", f)
	}
	close(release)
	if f := readAI(t, c); f.ID != "one" || f.Ev != "done" {
		t.Fatalf("got %+v", f)
	}
}

func TestAIDisabled(t *testing.T) {
	c := aiServer(t, nil)
	write(t, c, `{"op":"ai","id":"q","ai":{}}`)
	f := readAI(t, c)
	if f.ID != "q" || f.T != "err" || f.Code != 403 || f.Reason != "feature_disabled" || f.Message != "the assistant is not enabled on this server" {
		t.Fatalf("got %+v", f)
	}
}

func TestAIPayloadChecks(t *testing.T) {
	sizes := make(chan int, 1)
	a := &fakeAssistant{turn: func(_ context.Context, _ kube.Identity, _ netip.Addr, msg json.RawMessage, emit func(ai.Event) bool) {
		sizes <- len(msg)
		emit(ai.Event{Ev: ai.EvDone, End: ai.EndAnswer})
	}}
	c := aiServer(t, a)
	pad := func(n int) string { return `{"text":"` + strings.Repeat("x", n-len(`{"text":""}`)) + `"}` }

	for _, tt := range []struct{ name, msg string }{
		{"too large", `{"op":"ai","id":"q","ai":` + pad(ai.MaxTurnBytes+1) + `}`},
		{"missing", `{"op":"ai","id":"q"}`},
		{"null", `{"op":"ai","id":"q","ai":null}`},
		{"string", `{"op":"ai","id":"q","ai":"hi"}`},
		{"array", `{"op":"ai","id":"q","ai":[1]}`},
		{"no id", `{"op":"ai","ai":{}}`},
	} {
		write(t, c, tt.msg)
		if f := readAI(t, c); f.T != "err" || f.Code != 400 {
			t.Fatalf("%s: got %+v", tt.name, f)
		}
	}

	// A payload of exactly MaxTurnBytes fits the socket.
	write(t, c, `{"op":"ai","id":"big","ai":`+pad(ai.MaxTurnBytes)+`}`)
	if f := readAI(t, c); f.ID != "big" || f.Ev != "done" {
		t.Fatalf("got %+v", f)
	}
	if got := <-sizes; got != ai.MaxTurnBytes {
		t.Fatalf("assistant got %d bytes", got)
	}
}

func TestAIConnectionDropCancelsTurn(t *testing.T) {
	started, ended := make(chan struct{}, 1), make(chan struct{}, 1)
	a := &fakeAssistant{turn: func(ctx context.Context, _ kube.Identity, _ netip.Addr, _ json.RawMessage, _ func(ai.Event) bool) {
		signal(started)
		<-ctx.Done()
		signal(ended)
	}}
	c := aiServer(t, a)
	write(t, c, `{"op":"ai","id":"q","ai":{}}`)
	waitFor(t, started, "turn start")
	c.CloseNow()
	waitFor(t, ended, "cancel after the connection dropped")
}

func TestAINextToOtherStreams(t *testing.T) {
	started, release := make(chan struct{}, 1), make(chan struct{})
	a := &fakeAssistant{turn: func(ctx context.Context, _ kube.Identity, _ netip.Addr, _ json.RawMessage, _ func(ai.Event) bool) {
		signal(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}}
	c := aiServer(t, a) // MaxSubs is 1: the turn must not take that slot
	write(t, c, `{"op":"ai","id":"q","ai":{}}`)
	waitFor(t, started, "turn start")

	write(t, c, `{"op":"logs","id":"l","ns":"default","pod":"p"}`)
	var sawLog, sawEnd bool
	for !sawEnd {
		f := readAI(t, c)
		if f.ID != "l" {
			t.Fatalf("got %+v", f)
		}
		sawLog = sawLog || f.T == "log"
		sawEnd = f.T == "end"
	}
	if !sawLog {
		t.Fatal("no log frame")
	}
	write(t, c, `{"op":"sub","id":"s","gvr":"v1/pods","ns":"default"}`)
	if f := readAI(t, c); f.ID != "s" || f.T == "err" {
		t.Fatalf("sub: %+v", f)
	}
	close(release)
}
