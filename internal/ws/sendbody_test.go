package ws

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A frame queued as an id head and a shared body is one message, the same
// bytes withID makes, also when the body is larger than the writer's buffer.
func TestWriteHeadAndBody(t *testing.T) {
	bodies := [][]byte{[]byte(`{"t":"end"}`), []byte(`{"t":"rows","rows":["` + strings.Repeat("x", 200<<10) + `"]}`)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer ws.CloseNow()
		c := &conn{ws: ws}
		for _, b := range bodies {
			if err := c.write(r.Context(), websocket.MessageText, outFrame{head: idHead(`s"1`), b: b[1:]}); err != nil {
				t.Error(err)
				return
			}
		}
		_, _, _ = ws.Read(r.Context()) // until the client closes
	}))
	defer srv.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cl, _, err := websocket.Dial(ctx, "ws"+srv.URL[len("http"):], nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cl.CloseNow()
	cl.SetReadLimit(1 << 20)
	for _, b := range bodies {
		typ, got, err := cl.Read(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if want := withID(`s"1`, b); typ != websocket.MessageText || string(got) != string(want) {
			t.Fatalf("got %d bytes %.60q, want %d bytes %.60q", len(got), got, len(want), want)
		}
	}
	if f := (outFrame{head: idHead("a"), b: []byte(`"t":1}`)}); f.size() != int64(len(withID("a", []byte(`{"t":1}`)))) {
		t.Errorf("size %d", f.size())
	}
}
