package ai

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

type sseItem struct{ event, data string }

func TestSSEReader(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []sseItem
	}{
		{"simple", "event: a\ndata: 1\n\nevent: b\ndata: 2\n\n", []sseItem{{"a", "1"}, {"b", "2"}}},
		{"data only", "data: x\n\n", []sseItem{{"", "x"}}},
		{"multi-line data", "data: l1\ndata: l2\ndata:l3\n\n", []sseItem{{"", "l1\nl2\nl3"}}},
		{"comments and keep-alive", ": hi\nevent: p\n: mid\ndata: {}\n\n:\n\n", []sseItem{{"p", "{}"}}},
		{"crlf", "event: a\r\ndata: 1\r\n\r\ndata: 2\r\n\r\n", []sseItem{{"a", "1"}, {"", "2"}}},
		{"final event without blank line", "data: 1\n\ndata: last", []sseItem{{"", "1"}, {"", "last"}}},
		{"final event with line ending only", "data: last\n", []sseItem{{"", "last"}}},
		{"event without data is skipped", "event: a\n\ndata: 2\n\n", []sseItem{{"", "2"}}},
		{"ignored fields and extra blank lines", "id: 7\nretry: 5\n\n\n\ndata: ok\n\n", []sseItem{{"", "ok"}}},
		{"only one leading space stripped", "data:  two\n\n", []sseItem{{"", " two"}}},
		{"empty stream", "", nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := newSSEReader(strings.NewReader(tt.in))
			var got []sseItem
			for {
				ev, d, err := r.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatalf("Next: %v", err)
				}
				got = append(got, sseItem{ev, d})
			}
			if fmt.Sprint(got) != fmt.Sprint(tt.want) {
				t.Fatalf("got %q, want %q", got, tt.want)
			}
		})
	}
}

func TestSSEReaderTooLarge(t *testing.T) {
	tests := []struct {
		name string
		in   string
	}{
		{"one long line", "data: " + strings.Repeat("x", maxSSEEvent+10) + "\n\n"},
		{"many lines", strings.Repeat("data: "+strings.Repeat("y", 1000)+"\n", 2000)},
		{"no line ending", "data: " + strings.Repeat("z", maxSSEEvent+10)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, _, err := newSSEReader(strings.NewReader(tt.in)).Next()
			if !errors.Is(err, errSSEEventTooLarge) {
				t.Fatalf("err = %v, want errSSEEventTooLarge", err)
			}
		})
	}
}

func TestSSEReaderBigButAllowed(t *testing.T) {
	in := "data: " + strings.Repeat("x", maxSSEEvent-100) + "\n\n"
	_, d, err := newSSEReader(strings.NewReader(in)).Next()
	if err != nil || len(d) != maxSSEEvent-100 {
		t.Fatalf("len=%d err=%v", len(d), err)
	}
}

func TestSSEReaderPropagatesReadError(t *testing.T) {
	boom := errors.New("boom")
	r := newSSEReader(io.MultiReader(strings.NewReader("data: 1\n\ndata: 2"), errReader{boom}))
	if _, d, err := r.Next(); err != nil || d != "1" {
		t.Fatalf("first: %q %v", d, err)
	}
	if _, _, err := r.Next(); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}
}

type errReader struct{ err error }

func (e errReader) Read([]byte) (int, error) { return 0, e.err }

// ---- helpers shared by the adapter tests ----

// writeSSE writes one event and flushes it.
func writeSSE(w http.ResponseWriter, event, data string) {
	if event != "" {
		fmt.Fprintf(w, "event: %s\n", event)
	}
	fmt.Fprintf(w, "data: %s\n\n", data)
	w.(http.Flusher).Flush()
}

// completeWithin runs Complete and fails if it does not return in time.
func completeWithin(t *testing.T, d time.Duration, p Provider, ctx context.Context, req Request, on func(string)) (*Response, error) {
	t.Helper()
	type result struct {
		r   *Response
		err error
	}
	ch := make(chan result, 1)
	go func() {
		r, err := p.Complete(ctx, req, on)
		ch <- result{r, err}
	}()
	select {
	case res := <-ch:
		return res.r, res.err
	case <-time.After(d):
		t.Fatal("Complete did not return in time")
		return nil, nil
	}
}

// stalledServer sends one SSE event, then holds the connection open until the
// client leaves. started closes once the event was flushed.
func stalledServer(first func(w http.ResponseWriter)) (srv *httptest.Server, started chan struct{}) {
	started = make(chan struct{})
	srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		first(w)
		close(started)
		<-r.Context().Done()
	}))
	return srv, started
}
