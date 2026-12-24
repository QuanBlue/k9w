package alerts

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

func TestHTMLSubsetKeepsBrokenTagsAsText(t *testing.T) {
	for in, want := range map[string]string{
		"a<":  "a<",
		"<b ": "<b ",
		`<a href = "https://x.example.com">x</a>`: "[x](https://x.example.com)",
		`<a href= "https://x.example.com">x</a>`:  "[x](https://x.example.com)",
	} {
		var b strings.Builder
		renderHTMLChildren(&b, parseHTMLSubset(in).children, mdRenderState{})
		got := b.String()
		if strings.HasPrefix(in, "<a ") {
			if got != want {
				t.Errorf("%q: %q", in, got)
			}
			continue
		}
		if raw := parseHTMLSubset(in); len(raw.children) == 0 || raw.children[0].tag != "" || !strings.HasPrefix(want, raw.children[0].text) {
			t.Errorf("%q is not kept as text: %+v", in, raw.children)
		}
	}
}

func TestLongMarkdownKeepsFencesBalancedAndDropsBlankRuns(t *testing.T) {
	if got := splitMMMarkdown(strings.Repeat("\n", 100), 40); len(got) != 0 {
		t.Fatalf("blank text: %q", got)
	}
	in := "```\none\n```\n```\ntwo\n" + strings.Repeat("x\n", 40)
	got := clipMMChunk(in, 30)
	if utf8.RuneCountInString(got) > 34 || strings.Count(got, "```")%2 != 0 || !strings.Contains(got, "two") {
		t.Fatalf("%q", got)
	}
}

func TestSendRateGateWaitsAndKeepsTheLongerSuspension(t *testing.T) {
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	g := newMMTokenGate(mmGateLimits{SuspendFor: time.Minute, Now: func() time.Time { return now }})
	later := now.Add(time.Hour)
	g.seedSuspension(later)
	var until time.Time
	var susp bool
	for range mmSuspend429Count {
		susp, until = g.record429(time.Second)
	}
	if !susp || !until.Equal(later) {
		t.Fatal("a shorter pause must not replace a longer one: ", susp, until)
	}
	// Retry-After holds the next request back.
	real := newMMTokenGate(mmGateLimits{})
	real.record429(30 * time.Millisecond)
	start := time.Now()
	if err := real.wait(t.Context(), false); err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d < 20*time.Millisecond {
		t.Fatal("did not wait: ", d)
	}
	var none *mmClient
	if none.limit() != mmMaxPostChars {
		t.Fatal(none.limit())
	}
}

func edgeMMClient(t *testing.T, fm *fakeMM, lim mmGateLimits) *mmClient {
	t.Helper()
	if lim.ReqsPerMin == 0 {
		lim.ReqsPerMin, lim.Burst, lim.PostsPerMin = 100000, 1000, 100000
	}
	c, err := newMMClient(fm.URL, fm.wsURL(), testMMToken, fm.Client(), newMMTokenGate(lim))
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestRequestsThatCannotBeMadeAreReported(t *testing.T) {
	fm := newFakeMM(t)
	c := edgeMMClient(t, fm, mmGateLimits{})
	ctx := t.Context()
	if err := c.call(ctx, http.MethodPost, "/x", make(chan int), nil, false); err == nil || !strings.Contains(err.Error(), "encode") {
		t.Fatal(err)
	}
	if err := c.call(ctx, "BAD METHOD", "/x", nil, nil, false); err == nil || !strings.Contains(err.Error(), "build") {
		t.Fatal(err)
	}
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, _ *http.Request) bool {
		w.Header().Set("Content-Length", "100")
		_, _ = w.Write([]byte("{"))
		return true
	}
	fm.mu.Unlock()
	if _, err := c.getMe(ctx); err == nil || !strings.Contains(err.Error(), "cannot read response") {
		t.Fatal(err)
	}
}

func TestChannelTitleAndReplyPost(t *testing.T) {
	if got := (mmChannel{Type: "D", DisplayName: "x"}).title(); got != "direct message" {
		t.Fatal(got)
	}
	if id, u, m := mmReplyPostInfo(mmPost{Props: map[string]any{"reply_post": "p1"}}); id+u+m != "" {
		t.Fatal(id, u, m)
	}
}

func TestPostsAreSplitAtTheSizeTheServerKeeps(t *testing.T) {
	fm := newFakeMM(t)
	c := edgeMMClient(t, fm, mmGateLimits{})
	m := &mmMessenger{c: c}
	ctx := t.Context()
	// A body of blank lines has no parts; it is sent as it is and refused or kept by the server.
	blank := strings.Repeat("\n", mmMaxPostChars+10)
	if _, err := m.Send(ctx, testMMChanID, blank, "", nil); err != nil {
		t.Fatal(err)
	}
	posts := 0
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		if r.Method == http.MethodPut || posts > 0 {
			w.WriteHeader(http.StatusInternalServerError)
			if r.Method == http.MethodPut {
				return true
			}
		} else {
			w.WriteHeader(http.StatusRequestEntityTooLarge)
		}
		posts++
		return true
	}
	fm.mu.Unlock()
	if _, err := m.Send(ctx, testMMChanID, strings.Repeat("word ", 1500), "", nil); err == nil {
		t.Fatal("the part failed")
	}
	if c.limit() != mmSafePostChars || posts != 2 {
		t.Fatal(c.limit(), posts)
	}
	c.postLimit.Store(0)
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, _ *http.Request) bool {
		w.WriteHeader(http.StatusBadRequest)
		return true
	}
	fm.mu.Unlock()
	if err := m.Edit(ctx, testMMChanID, "p1", strings.Repeat("y", mmSafePostChars+1), nil); err == nil || c.limit() != mmSafePostChars {
		t.Fatal(err, c.limit())
	}
}

// runEdgeWS runs the socket loop until it returns; stop ends it.
func runEdgeWS(t *testing.T, c *mmClient, h func(stop context.CancelFunc) mmWSHandlers) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ctx, stop := context.WithCancel(ctx)
	defer stop()
	done := make(chan struct{})
	go func() { defer close(done); c.runWS(ctx, h(stop)) }()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the socket loop does not stop")
	}
}

func onSocket(fm *fakeMM, f func(w http.ResponseWriter, r *http.Request)) {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	fm.onWS = func(w http.ResponseWriter, r *http.Request) bool { f(w, r); return true }
}

func TestSocketPausesAfterTooManyRequestsAndGoesOn(t *testing.T) {
	fm := newFakeMM(t)
	c := edgeMMClient(t, fm, mmGateLimits{SuspendFor: 30 * time.Millisecond})
	onSocket(fm, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", "1")
		w.WriteHeader(http.StatusTooManyRequests)
	})
	var refused, paused int
	runEdgeWS(t, c, func(stop context.CancelFunc) mmWSHandlers {
		return mmWSHandlers{BackoffMin: time.Millisecond, BackoffMax: 2 * time.Millisecond, OnError: func(_ context.Context, err error) {
			me := err.(*mmError)
			switch {
			case me.Suspended:
				paused++
			default:
				refused++
			}
			if paused > 1 && refused > mmSuspend429Count {
				stop()
			}
		}}
	})
	if paused < 2 || refused < mmSuspend429Count {
		t.Fatal(paused, refused)
	}
}

func TestSocketStopsWhileDialingAndWhileWaiting(t *testing.T) {
	fm := newFakeMM(t)
	c := edgeMMClient(t, fm, mmGateLimits{})
	var errs int
	runEdgeWS(t, c, func(stop context.CancelFunc) mmWSHandlers {
		onSocket(fm, func(_ http.ResponseWriter, r *http.Request) {
			stop()
			<-r.Context().Done()
		})
		return mmWSHandlers{OnError: func(context.Context, error) { errs++ }}
	})
	if errs != 0 {
		t.Fatal("stopping is not an error: ", errs)
	}
	// The server closes each connection; stop during the pause before the next.
	onSocket(fm, func(w http.ResponseWriter, r *http.Request) {
		conn, err := websocket.Accept(w, r, nil)
		if err == nil {
			_ = conn.Close(websocket.StatusNormalClosure, "bye")
		}
	})
	c.pingInt = 0 // the default interval
	var last error
	runEdgeWS(t, c, func(stop context.CancelFunc) mmWSHandlers {
		return mmWSHandlers{BackoffMin: time.Minute, BackoffMax: time.Minute, OnError: func(_ context.Context, err error) {
			last = err
			time.AfterFunc(20*time.Millisecond, stop)
		}}
	})
	if last == nil || !strings.Contains(last.Error(), "websocket closed") {
		t.Fatal(last)
	}
}
