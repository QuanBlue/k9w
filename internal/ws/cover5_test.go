package ws

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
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
			Refused: func(r *http.Request, upgrade bool, user string, _ AuditEvent) {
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
		c.refusedByCluster(AuditEvent{})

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

		// Do not read on the server side so a 16 MiB write fills the TCP buffer and
		// fails deterministically when its short context expires:
		// 1) Large head fails in w.Write(f.head).
		big := bytes.Repeat([]byte("a"), 16<<20)
		ctx1, cancel1 := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel1()
		if err := c.write(ctx1, websocket.MessageText, outFrame{head: big, b: []byte("b")}); err == nil {
			t.Fatal("expected head write error on stalled peer")
		}

		// 2) Small head fits in the TCP buffer; large body fails in w.Write(f.b).
		cli2, _, err := websocket.Dial(context.Background(), wsURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer cli2.CloseNow()
		srvWS2 := <-serverConnCh
		defer srvWS2.CloseNow()
		c2 := &conn{ws: cli2}
		ctx2, cancel2 := context.WithTimeout(context.Background(), 50*time.Millisecond)
		defer cancel2()
		if err := c2.write(ctx2, websocket.MessageText, outFrame{head: []byte("h"), b: big}); err == nil {
			t.Fatal("expected body write error on stalled peer")
		}
	})

	t.Run("conn.write returns error directly from w.Write(f.head)", func(t *testing.T) {
		ln, err := net.Listen("tcp", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		defer ln.Close()
		srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ws, err := websocket.Accept(w, r, nil)
			if err == nil {
				<-r.Context().Done()
				ws.CloseNow()
			}
		}))
		srv.Listener = ln
		srv.Start()
		defer srv.Close()

		var failLarge atomic.Bool
		hc := &http.Client{
			Transport: &http.Transport{
				DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
					raw, err := (&net.Dialer{}).DialContext(ctx, network, addr)
					if err != nil {
						return nil, err
					}
					return &failWriteConn{Conn: raw, failLarge: &failLarge}, nil
				},
			},
		}
		cli, _, err := websocket.Dial(context.Background(), "ws://"+ln.Addr().String(), &websocket.DialOptions{HTTPClient: hc})
		if err != nil {
			t.Fatal(err)
		}
		defer cli.CloseNow()
		failLarge.Store(true)
		c := &conn{ws: cli}
		if err := c.write(context.Background(), websocket.MessageText, outFrame{head: bytes.Repeat([]byte("a"), 128<<10), b: []byte("tail")}); err == nil {
			t.Fatal("expected head write error")
		}
	})

	t.Run("execIdle and execEnabled dynamic callbacks", func(t *testing.T) {
		h := &Handler{
			ExecIdleTimeout: 5 * time.Minute,
			ExecIdleFn:      func() time.Duration { return 42 * time.Second },
			ExecEnabledFn:   func() bool { return false },
		}
		c := &conn{h: h}
		if got := c.execIdle(); got != 42*time.Second {
			t.Fatalf("execIdle = %v, want 42s", got)
		}
		if c.execEnabled() {
			t.Fatal("execEnabled = true, want false")
		}
		h.ExecEnabledFn = func() bool { return true }
		if !c.execEnabled() {
			t.Fatal("execEnabled = false, want true")
		}
	})

	t.Run("watch.list stops immediately when send returns false", func(t *testing.T) {
		src := newFakeSource([]kube.Row{testRow("u1", "default", "p1")})
		h := hubOf(src, HubOptions{})
		w := &watch{hub: h, src: src, key: watchKey{gvr: pods}, ns: "default"}
		ctx, cancel := context.WithCancel(context.Background())
		_, err := w.list(ctx, func(msg) bool {
			cancel()
			return false
		})
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("watch.list err = %v, want context.Canceled", err)
		}
	})
}

type failWriteConn struct {
	net.Conn
	failLarge *atomic.Bool
}

func (f *failWriteConn) Write(p []byte) (int, error) {
	if f.failLarge.Load() && len(p) > 1024 {
		return 0, errors.New("injected write error")
	}
	return f.Conn.Write(p)
}
