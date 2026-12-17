package ws

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/kube"
)

func wsServer(t *testing.T, src *fakeSource) (*httptest.Server, string) {
	t.Helper()
	h := testHub(src)
	t.Cleanup(h.Close)
	srv := httptest.NewServer(nil)
	origin := srv.URL // http://127.0.0.1:port
	srv.Config.Handler = &Handler{
		Hub: h, Origin: origin, MaxSubs: 8,
		Identify: func(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil },
		Logger:   nil,
	}
	t.Cleanup(srv.Close)
	return srv, origin
}

func dial(t *testing.T, url, origin string) (*websocket.Conn, *http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	h := http.Header{}
	if origin != "" {
		h.Set("Origin", origin)
	}
	return websocket.Dial(ctx, "ws"+url[len("http"):], &websocket.DialOptions{HTTPHeader: h})
}

func TestUpgradeOrigin(t *testing.T) {
	srv, origin := wsServer(t, newFakeSource())
	tests := []struct {
		name   string
		origin string
		ok     bool
	}{
		{"exact", origin, true},
		{"missing", "", false},
		{"other site", "http://evil.example.com", false},
		{"other port", "http://127.0.0.1:1", false},
		{"https variant", "https" + origin[len("http"):], false},
		{"trailing slash", origin + "/", false},
		{"null", "null", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, resp, err := dial(t, srv.URL, tt.origin)
			if tt.ok {
				if err != nil {
					t.Fatal(err)
				}
				c.CloseNow()
				return
			}
			if err == nil {
				c.CloseNow()
				t.Fatal("upgrade accepted")
			}
			if resp == nil || resp.StatusCode != http.StatusForbidden {
				t.Fatalf("resp %v err %v", resp, err)
			}
		})
	}
}

func readFrame(t *testing.T, c *websocket.Conn) frame {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, b, err := readSkipTerm(ctx, c)
	if err != nil {
		t.Fatal(err)
	}
	var f frame
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	return f
}

func write(t *testing.T, c *websocket.Conn, s string) {
	t.Helper()
	if err := c.Write(context.Background(), websocket.MessageText, []byte(s)); err != nil {
		t.Fatal(err)
	}
}

func TestConnProtocol(t *testing.T) {
	srv, origin := wsServer(t, newFakeSource([]kube.Row{testRow("u1", "a", "x")}))
	c, _, err := dial(t, srv.URL, origin)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()

	tests := []struct {
		name string
		send string
		want frame
	}{
		{"bad json", `{nope`, frame{ID: "", T: "err", Code: 400}},
		{"no id", `{"op":"sub","gvr":"v1/pods"}`, frame{ID: "", T: "err", Code: 400}},
		{"unknown op", `{"op":"dance","id":"9"}`, frame{ID: "9", T: "err", Code: 400}},
		{"bad gvr", `{"op":"sub","id":"9","gvr":"../secrets"}`, frame{ID: "9", T: "err", Code: 400}},
		{"bad ns", `{"op":"sub","id":"9","gvr":"v1/pods","ns":"A/B"}`, frame{ID: "9", T: "err", Code: 400}},
		{"bad selector", `{"op":"sub","id":"9","gvr":"v1/pods","labelSelector":"a\nb"}`, frame{ID: "9", T: "err", Code: 400}},
		{"logs without streams", `{"op":"logs","id":"l","ns":"default","pod":"p"}`, frame{ID: "l", T: "err", Code: 501}},
		{"exec disabled", `{"op":"exec","id":"e","command":["sh"]}`, frame{ID: "e", T: "err", Code: 403}},
		{"bad binary", "\x00", frame{ID: "", T: "err", Code: 400}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if tt.name == "bad binary" {
				if err := c.Write(context.Background(), websocket.MessageBinary, []byte(tt.send)); err != nil {
					t.Fatal(err)
				}
			} else {
				write(t, c, tt.send)
			}
			f := readFrame(t, c)
			if f.ID != tt.want.ID || f.T != tt.want.T || f.Code != tt.want.Code || f.Message == "" {
				t.Fatalf("got %+v, want %+v", f, tt.want)
			}
		})
	}

	write(t, c, `{"op":"sub","id":"p","gvr":"_/v1/pods","ns":"default"}`)
	if f := readFrame(t, c); f.T != "cols" || f.ID != "p" {
		t.Fatalf("got %+v", f)
	}
	if f := readFrame(t, c); f.T != "rows" || len(f.Rows) != 1 || f.Rows[0].UID != "u1" {
		t.Fatalf("got %+v", f)
	}
	// Re-subscribing the same id replaces the stream with a fresh snapshot.
	write(t, c, `{"op":"sub","id":"p","gvr":"v1/pods","ns":""}`)
	if f := readFrame(t, c); f.T != "cols" || f.ID != "p" {
		t.Fatalf("got %+v", f)
	}
	readFrame(t, c)
}

func TestConnSubscriptionLimit(t *testing.T) {
	srv, origin := wsServer(t, newFakeSource())
	c, _, err := dial(t, srv.URL, origin)
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	sub := func(id string, ns string) {
		write(t, c, fmt.Sprintf(`{"op":"sub","id":%q,"gvr":"v1/pods","ns":%q}`, id, ns))
	}
	for i := range 8 {
		sub(fmt.Sprint(i), fmt.Sprintf("ns%d", i))
		if f := readFrame(t, c); f.T != "cols" {
			t.Fatalf("sub %d: %+v", i, f)
		}
		readFrame(t, c)
	}
	sub("8", "ns8")
	if f := readFrame(t, c); f.T != "err" || f.ID != "8" || f.Code != http.StatusTooManyRequests {
		t.Fatalf("got %+v", f)
	}
	// Freeing a slot allows a new subscription.
	write(t, c, `{"op":"unsub","id":"0"}`)
	sub("8", "ns8")
	if f := readFrame(t, c); f.T != "cols" || f.ID != "8" {
		t.Fatalf("got %+v", f)
	}
}

func TestSlowClientDropped(t *testing.T) {
	// No writer drains the queue; ws is only closed by slow().
	srv, origin := wsServer(t, newFakeSource())
	wc, _, err := dial(t, srv.URL, origin)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &conn{out: make(chan outFrame, 2), cancel: cancel, log: slog.New(slog.DiscardHandler), ws: wc}
	c.enqueue([]byte("a"))
	c.enqueue([]byte("b"))
	if ctx.Err() != nil {
		t.Fatal("dropped too early")
	}
	c.enqueue([]byte("c")) // queue full
	if ctx.Err() == nil {
		t.Fatal("slow client not dropped")
	}

	c2ctx, c2cancel := context.WithCancel(context.Background())
	defer c2cancel()
	c2 := &conn{out: make(chan outFrame, 1024), cancel: c2cancel, log: slog.New(slog.DiscardHandler), ws: wc}
	c2.enqueue(make([]byte, sendQueueBytes+1)) // byte cap
	if c2ctx.Err() == nil {
		t.Fatal("byte cap not enforced")
	}
}
