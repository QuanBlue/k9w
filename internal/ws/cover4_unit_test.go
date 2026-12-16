package ws

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestWatchNeedOfHelmReadsSecrets(t *testing.T) {
	n := watchNeed(watchKey{gvr: kube.HelmGVR, ns: "team-a", sel: kube.Selectors{Field: "metadata.name=web"}})
	if len(n.of) != 2 || n.anyOf {
		t.Fatalf("need %+v", n)
	}
	for i, verb := range []string{"list", "watch"} {
		a := n.of[i]
		if a.Verb != verb || a.Group != "" || a.Version != "v1" || a.Resource != "secrets" || a.Namespace != "team-a" || a.Name != "web" {
			t.Fatalf("access %d: %+v", i, a)
		}
	}
}

func TestSelectedName(t *testing.T) {
	for sel, want := range map[string]string{
		"metadata.name=web":                    "web",
		"metadata.name==web":                   "web",
		"status.phase=Running,metadata.name=x": "x",
		"status.phase=Running":                 "",
		"":                                     "",
	} {
		if got := selectedName(kube.Selectors{Field: sel}); got != want {
			t.Errorf("%q: %q, want %q", sel, got, want)
		}
	}
}

// One pass asks each question once.
func TestAccessCheckAsksOnce(t *testing.T) {
	as := &accessStreamer{fakeStreamer: &fakeStreamer{}}
	k := &accessCheck{ac: as, seen: map[kube.Access]verdict{}}
	q := kube.Access{Verb: "get", Version: "v1", Resource: "pods"}
	first := k.ask(context.Background(), q)
	if second := k.ask(context.Background(), q); first != accessAllowed || second != accessAllowed {
		t.Fatal("not allowed")
	}
	if len(as.asked) != 1 {
		t.Fatalf("asked %d times", len(as.asked))
	}
}

// With anyOf, a question that gets no answer makes the verdict unknown unless
// another one is allowed.
func TestVerdictAnyOfUnknown(t *testing.T) {
	as := &accessStreamer{fakeStreamer: &fakeStreamer{}, broken: true}
	k := &accessCheck{ac: as, seen: map[kube.Access]verdict{}}
	if v := k.verdict(context.Background(), execNeed("a", "p")); v != accessUnknown {
		t.Fatalf("verdict %v", v)
	}
	// One denied, one unknown: still unknown.
	as2 := &accessStreamer{fakeStreamer: &fakeStreamer{}, denied: func(q kube.Access) bool { return q.Verb == "create" }}
	k2 := &accessCheck{ac: as2, seen: map[kube.Access]verdict{
		{Verb: "get", Version: "v1", Resource: "pods", Subresource: "exec", Namespace: "a", Name: "p"}: accessUnknown,
	}}
	if v := k2.verdict(context.Background(), execNeed("a", "p")); v != accessUnknown {
		t.Fatalf("verdict %v", v)
	}
}

// accessConn is a connection with one subscription that has no watch (header
// figures) and, with stream, one log stream.
func accessConn(t *testing.T, streams func(kube.Identity) (Streamer, error), stream bool) *conn {
	t.Helper()
	h := testHub(newFakeSource())
	t.Cleanup(h.Close)
	c := &conn{
		h: &Handler{Streams: streams}, hub: h, log: slog.New(slog.DiscardHandler), id: kube.DevIdentity(),
		subs:    map[string]*Sub{"hdr": {ID: "hdr"}},
		streams: map[string]*ioStream{},
	}
	if stream {
		c.streams["lg"] = &ioStream{id: "lg", ns: "a", pod: "p"}
	}
	return c
}

func TestCheckAccessSkips(t *testing.T) {
	ctx := context.Background()
	t.Run("no client", func(t *testing.T) {
		c := accessConn(t, func(kube.Identity) (Streamer, error) { return nil, errors.New("cluster gone") }, true)
		unverified := map[any]int{"x": 1}
		c.checkAccess(ctx, unverified)
		if unverified["x"] != 1 {
			t.Fatal("the count changed")
		}
	})
	t.Run("no access reviews", func(t *testing.T) {
		c := accessConn(t, func(kube.Identity) (Streamer, error) { return &fakeStreamer{}, nil }, true)
		unverified := map[any]int{"x": 1}
		c.checkAccess(ctx, unverified)
		if unverified["x"] != 1 {
			t.Fatal("the count changed")
		}
	})
	for _, stream := range []bool{true, false} {
		t.Run("cancelled", func(t *testing.T) {
			as := &accessStreamer{fakeStreamer: &fakeStreamer{}}
			c := accessConn(t, func(kube.Identity) (Streamer, error) { return as, nil }, stream)
			cctx, cancel := context.WithCancel(ctx)
			cancel()
			c.checkAccess(cctx, map[any]int{})
			if len(as.asked) != 0 {
				t.Fatalf("asked %v", as.asked)
			}
		})
	}
	t.Run("header figures and forgotten items", func(t *testing.T) {
		as := &accessStreamer{fakeStreamer: &fakeStreamer{}}
		c := accessConn(t, func(kube.Identity) (Streamer, error) { return as, nil }, false)
		unverified := map[any]int{"gone": 2}
		c.checkAccess(ctx, unverified)
		if len(as.asked) != 0 || len(unverified) != 0 {
			t.Fatalf("asked %v, unverified %v", as.asked, unverified)
		}
	})
}

func TestConnHelpersWithoutHandler(t *testing.T) {
	c := &conn{}
	if !c.allowSub(time.Now()) {
		t.Fatal("the first sub was refused")
	}
	if c.logHeadroom() != 0 || c.clientIP() != "" {
		t.Fatal("defaults")
	}
	c.req = &http.Request{RemoteAddr: "no-port"}
	if got := c.clientIP(); got != "no-port" {
		t.Fatalf("clientIP %q", got)
	}
	c.h = &Handler{ClientIP: func(*http.Request) string { return "198.51.100.7" }}
	if got := c.clientIP(); got != "198.51.100.7" {
		t.Fatalf("clientIP %q", got)
	}
}

func TestServeHTTPRefusals(t *testing.T) {
	const origin = "http://k9w.test"
	serve := func(identify func(*http.Request) (kube.Identity, error), upgrade bool) *httptest.ResponseRecorder {
		h := &Handler{Origin: origin, Identify: identify}
		r := httptest.NewRequest(http.MethodGet, "/ws", nil)
		r.Header.Set("Origin", origin)
		if upgrade {
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}
	errorCode := func(w *httptest.ResponseRecorder) string {
		var body struct {
			Error struct{ Code string } `json:"error"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &body)
		return body.Error.Code
	}
	// A plain error, and a coded one below 400, are "unauthenticated".
	for _, err := range []error{errors.New("no session"), stubCodedErr{code: "odd", status: 302}} {
		w := serve(func(*http.Request) (kube.Identity, error) { return kube.Identity{}, err }, true)
		if w.Code != http.StatusUnauthorized || errorCode(w) != "unauthenticated" {
			t.Fatalf("%v: %d %s", err, w.Code, w.Body)
		}
	}
	// Not a WebSocket handshake: Accept answers.
	w := serve(func(*http.Request) (kube.Identity, error) { return kube.DevIdentity(), nil }, false)
	if w.Code != http.StatusUpgradeRequired {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestStreamErrFrame(t *testing.T) {
	for _, tc := range []struct {
		err    error
		code   int
		reason string
		msg    string
	}{
		{&kube.StatusError{Code: 404, Message: "gone"}, 404, "", "gone"},
		{kube.ErrNoImpersonation, 403, "", "not allowed for this user"},
		{context.DeadlineExceeded, http.StatusGatewayTimeout, ReasonAPIServerTimeout, "the Kubernetes API server did not answer in time"},
		{errors.New("dial tcp: refused"), http.StatusServiceUnavailable, ReasonAPIServerUnavailable, "cannot reach the Kubernetes API server"},
	} {
		var f frame
		if err := json.Unmarshal(streamErrFrame("s", tc.err), &f); err != nil {
			t.Fatal(err)
		}
		if f.ID != "s" || f.T != "err" || f.Code != tc.code || f.Reason != tc.reason || f.Message != tc.msg {
			t.Errorf("%v: %+v", tc.err, f)
		}
	}
}

func TestParseClientMsgIDTooLong(t *testing.T) {
	_, err := ParseClientMsg([]byte(`{"op":"sub","id":"` + strings.Repeat("x", maxIDLen+1) + `"}`))
	if err == nil || err.Error() != "id too long" {
		t.Fatalf("err = %v", err)
	}
}

func TestEncodeRow(t *testing.T) {
	var r kube.Row
	r.Object.Metadata.UID, r.Object.Metadata.Name = "u1", "a"
	e, err := encodeRow(&r)
	if err != nil || e.uid != "u1" || !strings.Contains(string(e.row), `"cells":[]`) {
		t.Fatalf("%s %v", e.row, err)
	}
	r.Cells = []json.RawMessage{json.RawMessage(`{bad`)}
	if _, err := encodeRow(&r); err == nil {
		t.Fatal("an invalid cell was encoded")
	}
}

func TestSlogAuditorWithoutLogger(t *testing.T) {
	SlogAuditor{}.Audit(context.Background(), AuditEvent{Action: "exec.start"}) // no logger: nothing, no panic
}

// Over 4096 remembered reads, the old ones are forgotten; when all are recent
// every read is recorded.
func TestAuditedLogBound(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	h := &Handler{logSeen: map[string]time.Time{}}
	for i := range 4096 {
		h.logSeen[string(rune(i+1))+"old"] = now.Add(-2 * logAuditEvery)
	}
	if !h.auditedLog("k", now) || len(h.logSeen) != 1 {
		t.Fatalf("remembered %d", len(h.logSeen))
	}
	for i := range 4096 {
		h.logSeen[string(rune(i+1))+"new"] = now
	}
	firstLog := h.auditedLog("k2", now)
	if secondLog := h.auditedLog("k2", now); !firstLog || !secondLog {
		t.Fatal("a read was not recorded")
	}
	if _, ok := h.logSeen["k2"]; ok {
		t.Fatal("remembered beyond the bound")
	}
}

func TestPumpLogsEnds(t *testing.T) {
	ctx := context.Background()
	// The last batch is refused: the stream is over.
	var got []string
	err := pumpLogs(ctx, strings.NewReader("a\n"), func(l []string) bool { got = append(got, l...); return false })
	if err != nil || len(got) != 1 || got[0] != "a" {
		t.Fatalf("%v %v", got, err)
	}
	// A read error is returned.
	boom := errors.New("boom")
	if err := pumpLogs(ctx, iotest.ErrReader(boom), func([]string) bool { return true }); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
	// A batch refused while the stream is open: released.
	r, w := io.Pipe()
	defer w.Close()
	go func() { _, _ = io.WriteString(w, "a\n") }()
	if err := pumpLogs(ctx, r, func([]string) bool { return false }); err == nil || err.Error() != "log stream released" {
		t.Fatalf("err = %v", err)
	}
}

// A cut line that does not fit a full batch ends the read when ctx does.
func TestLineBatchCutLineCancelled(t *testing.T) {
	b := &lineBatch{full: make(chan struct{}, 1), space: make(chan struct{}, 1), lines: make([]string, maxLogBatchLines)}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := b.read(ctx, strings.NewReader(strings.Repeat("x", maxLogLine+10))); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

func TestNodeStaticCellsWithoutNode(t *testing.T) {
	var r kube.Row
	for _, c := range nodeCols {
		if c.static != nil {
			if got := string(c.static(&r)); got != string(naCell) {
				t.Errorf("%s: %s", c.name, got)
			}
		}
	}
}

func TestExtKindOtherResource(t *testing.T) {
	h := &Hub{}
	ms := newMetricsSource(newFakeSource())
	if k := h.extKind(kube.GVR{Version: "v1", Resource: "services"}, ms, kube.DevIdentity()); k != extNone {
		t.Fatalf("kind %d", k)
	}
}
