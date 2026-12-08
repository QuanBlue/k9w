package ws

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestWSCover5(t *testing.T) {
	t.Run("Handler Refused callback on bad origin and refusedByCluster", func(t *testing.T) {
		var calls []string
		h := &Handler{
			Origin: "http://good.example",
			Refused: func(r *http.Request, upgrade bool, user string) {
				if upgrade {
					calls = append(calls, "upgrade:"+user)
				} else {
					calls = append(calls, "cluster:"+user)
				}
			},
		}
		r := httptest.NewRequest(http.MethodGet, "/ws", nil)
		r.Header.Set("Origin", "http://evil.example")
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden {
			t.Fatalf("code = %d, want 403", w.Code)
		}

		c := &conn{h: h, req: r, id: kube.Identity{Username: "alice"}}
		c.refusedByCluster()

		if len(calls) != 2 || calls[0] != "upgrade:" || calls[1] != "cluster:alice" {
			t.Fatalf("calls = %v", calls)
		}
	})

	t.Run("register s.Send enqueues frame for live sub", func(t *testing.T) {
		c := &conn{
			maxSubs: 4,
			subs:    map[string]*Sub{},
			out:     make(chan outFrame, 4),
		}
		s := &Sub{ID: "sub-1"}
		if !c.register(s) {
			t.Fatal("register returned false")
		}
		s.Send([]byte(`{"type":"ping"}`))
		select {
		case f := <-c.out:
			if string(f.b) != `{"type":"ping"}` {
				t.Fatalf("got frame %q", f.b)
			}
		default:
			t.Fatal("expected frame in c.out")
		}
	})

	t.Run("conn.write errors with head on canceled ctx and broken peer", func(t *testing.T) {
		serverConnCh := make(chan *websocket.Conn, 1)
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			serverConnCh <- ws
			<-r.Context().Done()
		}))
		t.Cleanup(srv.Close)

		wsURL := "ws" + strings.TrimPrefix(srv.URL, "http")
		cli, _, err := websocket.Dial(context.Background(), wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer cli.CloseNow()
		srvWS := <-serverConnCh
		defer srvWS.CloseNow()

		c := &conn{ws: cli}

		// Canceled ctx fails c.ws.Writer.
		canceled, cancel := context.WithCancel(context.Background())
		cancel()
		if err := c.write(canceled, websocket.MessageText, outFrame{head: []byte(`{"id":"1",`), b: []byte(`"x":1}`)}); err == nil {
			t.Fatal("expected Writer error on canceled ctx")
		}

		// Close server side abruptly so large writes flush and fail on head and body.
		_ = srvWS.CloseNow()
		srv.CloseClientConnections()

		// Large head (>32 KiB) forces w.Write(f.head) to flush to the closed socket.
		big := bytes.Repeat([]byte("a"), 128<<10)
		ctx, cancel2 := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel2()
		var headErr error
		for range 10 {
			if headErr = c.write(ctx, websocket.MessageText, outFrame{head: big, b: []byte("b")}); headErr != nil {
				break
			}
		}
		if headErr == nil {
			t.Fatal("expected head write error on closed connection")
		}

		// Open a fresh connection, close server side, write small head + large body to fail on w.Write(f.b).
		cli2, _, err := websocket.Dial(context.Background(), wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer cli2.CloseNow()
		srvWS2 := <-serverConnCh
		_ = srvWS2.CloseNow()
		srv.CloseClientConnections()
		c2 := &conn{ws: cli2}
		var bodyErr error
		for range 10 {
			if bodyErr = c2.write(ctx, websocket.MessageText, outFrame{head: []byte("h"), b: big}); bodyErr != nil {
				break
			}
		}
		if bodyErr == nil {
			t.Fatal("expected body write error on closed connection")
		}
	})
}
