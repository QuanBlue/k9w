package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/coder/websocket"
	"k8s.io/client-go/rest"
)

// execServer speaks the v5 channel protocol of exec: it writes out on stdout
// (channel 1), then status on the error channel (3), and closes.
func execServer(t *testing.T, out, status string) *Client {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, &websocket.AcceptOptions{Subprotocols: []string{"v5.channel.k8s.io"}})
		if err != nil {
			return
		}
		defer ws.CloseNow()
		ctx := r.Context()
		_ = ws.Write(ctx, websocket.MessageBinary, append([]byte{1}, out...))
		_ = ws.Write(ctx, websocket.MessageBinary, append([]byte{3}, status...))
		_ = ws.Close(websocket.StatusNormalClosure, "")
	}))
	t.Cleanup(srv.Close)
	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestExecExitCodes(t *testing.T) {
	for name, tc := range map[string]struct {
		status string
		code   int
	}{
		"success": {`{"metadata":{},"status":"Success"}`, 0},
		"exit 3":  {`{"metadata":{},"status":"Failure","message":"command terminated with non-zero exit code","reason":"NonZeroExitCode","details":{"causes":[{"reason":"ExitCode","message":"3"}]}}`, 3},
	} {
		t.Run(name, func(t *testing.T) {
			c := execServer(t, "hello", tc.status)
			var out bytes.Buffer
			n, err := c.Exec(context.Background(), "default", "p", ExecOptions{Command: []string{"sh"}, Stdin: strings.NewReader(""), Stdout: &out})
			if err != nil || n != tc.code || out.String() != "hello" {
				t.Fatalf("Exec = %d, %v, out %q", n, err, out.String())
			}
		})
	}
}

// The note of a factory is added to a refusal, JSON or not; without a note,
// or once it is unset, the refusal is passed on as it came.
func TestForbiddenNoteEdges(t *testing.T) {
	var body string
	g := &noteGuard{next: rtFunc(func(*http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusForbidden, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body))}, nil
	}), note: func() string { return "Apply the RBAC manifest again." }}
	read := func() string {
		req := httptest.NewRequest(http.MethodGet, "/api", nil)
		resp, err := g.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(resp.Body)
		return string(b)
	}
	body = `{"kind":"Status","code":403}`
	var st struct{ Message string }
	if err := json.Unmarshal([]byte(read()), &st); err != nil || st.Message != "Forbidden. Apply the RBAC manifest again." {
		t.Fatalf("%q %v", st.Message, err)
	}
	body = "forbidden\n"
	if got := read(); got != "forbidden Apply the RBAC manifest again." {
		t.Fatalf("%q", got)
	}

	f := NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	f.SetForbiddenNote(func() string { return "x" })
	if f.forbiddenNote() != "x" {
		t.Fatal("note not set")
	}
	f.SetForbiddenNote(nil)
	if f.forbiddenNote() != "" {
		t.Fatal("note still set")
	}
}
