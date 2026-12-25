package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

const (
	testMMToken   = "mm-secret-token-value-1234567890"
	testMMToken2  = "mm-second-token-value-abcdefghij"
	testMMChanID  = "a1b2c3d4e5f6g7h8i9j0k1l2m3"
	testMMChanID2 = "z9y8x7w6v5u4t3s2r1q0p9o8n7"
	testMMBotID   = "botid000000000000000000001"
	testMMUserID  = "usrid000000000000000000001"
	testMMDMChan  = "dmchn000000000000000000001"
)

type mmSentPost struct {
	ID        string
	Token     string
	ChannelID string
	RootID    string
	Message   string
	Props     map[string]any
}

type mmEditedPost struct {
	Token   string
	PostID  string
	Message string
	At      time.Time
}

type fakeMM struct {
	*httptest.Server
	mu          sync.Mutex
	tokens      map[string]mmUser
	users       map[string]mmUser
	channels    map[string]mmChannel
	posts       []mmSentPost
	edits       []mmEditedPost
	deleted     []string
	typingCalls []string
	reqs        []string
	nextPost    int
	wsConns     int

	// wsHelloEmpty omits broadcast.user_id in hello to test /users/me fallback.
	wsHelloEmpty bool
	wsQueue      chan []byte
	onREST       func(w http.ResponseWriter, r *http.Request) bool
	onWS         func(w http.ResponseWriter, r *http.Request) bool
}

func newFakeMM(t *testing.T) *fakeMM {
	t.Helper()
	f := &fakeMM{
		tokens: map[string]mmUser{
			testMMToken:  {ID: testMMBotID, Username: "k9w_mm_bot", IsBot: true},
			testMMToken2: {ID: "botid000000000000000000002", Username: "k9w_mm_bot2", IsBot: true},
		},
		users: map[string]mmUser{
			testMMUserID: {ID: testMMUserID, Username: "alice_mm", FirstName: "Alice", Locale: "en"},
		},
		channels: map[string]mmChannel{
			testMMChanID:  {ID: testMMChanID, Name: "ops-alerts", DisplayName: "Ops Alerts", Type: "O"},
			testMMChanID2: {ID: testMMChanID2, Name: "prod-alerts", DisplayName: "Prod Alerts", Type: "P"},
		},
		wsQueue: make(chan []byte, 64),
	}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

func (f *fakeMM) wsURL() string {
	return "ws" + strings.TrimPrefix(f.URL, "http") + "/api/v4/websocket"
}

func (f *fakeMM) serve(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == "/api/v4/websocket" {
		f.serveWS(w, r)
		return
	}
	f.mu.Lock()
	f.reqs = append(f.reqs, r.Method+" "+r.URL.Path)
	hook := f.onREST
	f.mu.Unlock()
	if hook != nil && hook(w, r) {
		return
	}
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	bot, known := f.tokens[tok]
	f.mu.Unlock()
	if !ok || !known {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"id":"api.context.session_expired.app_error","message":"Invalid or expired session","status_code":401}`))
		return
	}
	w.Header().Set("Content-Type", "application/json")
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v4/users/me":
		_ = json.NewEncoder(w).Encode(bot)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v4/users/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v4/users/")
		f.mu.Lock()
		u, found := f.users[id]
		f.mu.Unlock()
		if !found {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"id":"app.user.missing_account.const","message":"user not found","status_code":404}`))
			return
		}
		_ = json.NewEncoder(w).Encode(u)
	case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v4/channels/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v4/channels/")
		f.mu.Lock()
		ch, found := f.channels[id]
		f.mu.Unlock()
		if !found {
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"id":"app.channel.get.existing.app_error","message":"channel not found","status_code":404}`))
			return
		}
		_ = json.NewEncoder(w).Encode(ch)
	case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
		var body struct {
			ChannelID string         `json:"channel_id"`
			Message   string         `json:"message"`
			RootID    string         `json:"root_id"`
			Props     map[string]any `json:"props"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.nextPost++
		id := fmt.Sprintf("post%022d", f.nextPost)
		f.posts = append(f.posts, mmSentPost{
			ID: id, Token: tok, ChannelID: body.ChannelID, RootID: body.RootID, Message: body.Message, Props: body.Props,
		})
		f.mu.Unlock()
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(mmPost{ID: id, ChannelID: body.ChannelID, UserID: bot.ID, RootID: body.RootID, Message: body.Message})
	case r.Method == http.MethodPut && strings.HasPrefix(r.URL.Path, "/api/v4/posts/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v4/posts/")
		var body struct {
			ID      string `json:"id"`
			Message string `json:"message"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.edits = append(f.edits, mmEditedPost{Token: tok, PostID: id, Message: body.Message, At: time.Now()})
		for i := range f.posts {
			if f.posts[i].ID == id {
				f.posts[i].Message = body.Message
				break
			}
		}
		f.mu.Unlock()
		_ = json.NewEncoder(w).Encode(mmPost{ID: id, Message: body.Message})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/api/v4/posts/"):
		id := strings.TrimPrefix(r.URL.Path, "/api/v4/posts/")
		f.mu.Lock()
		f.deleted = append(f.deleted, id)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"OK"}`))
	case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/direct":
		var pair []string
		_ = json.NewDecoder(r.Body).Decode(&pair)
		dmID := testMMDMChan
		if len(pair) == 2 && pair[1] != testMMUserID {
			dmID = "dm" + pair[1][:min(24, len(pair[1]))]
		}
		w.WriteHeader(http.StatusCreated)
		_ = json.NewEncoder(w).Encode(mmChannel{ID: dmID, Type: "D"})
	case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/typing"):
		var body struct {
			ChannelID string `json:"channel_id"`
			ParentID  string `json:"parent_id"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		f.mu.Lock()
		f.typingCalls = append(f.typingCalls, body.ChannelID+":"+body.ParentID)
		f.mu.Unlock()
		_, _ = w.Write([]byte(`{"status":"OK"}`))
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

func (f *fakeMM) serveWS(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	hook := f.onWS
	f.mu.Unlock()
	if hook != nil && hook(w, r) {
		return
	}
	tok, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	f.mu.Lock()
	bot, known := f.tokens[tok]
	helloEmpty := f.wsHelloEmpty
	f.mu.Unlock()
	if !ok || !known {
		w.WriteHeader(http.StatusUnauthorized)
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	f.mu.Lock()
	f.wsConns++
	f.mu.Unlock()

	ctx := r.Context()
	// Drain incoming frames so Ping/Pong works.
	readDone := make(chan struct{})
	go func() {
		defer close(readDone)
		for {
			if _, _, rerr := conn.Read(ctx); rerr != nil {
				return
			}
		}
	}()

	uid := bot.ID
	if helloEmpty {
		uid = ""
	}
	hello, _ := json.Marshal(map[string]any{
		"event":     "hello",
		"data":      map[string]any{"server_version": "15.0.0"},
		"broadcast": map[string]any{"user_id": uid},
	})
	if err := conn.Write(ctx, websocket.MessageText, hello); err != nil {
		return
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-readDone:
			return
		case msg := <-f.wsQueue:
			if string(msg) == "__CLOSE__" {
				_ = conn.Close(websocket.StatusGoingAway, "restart")
				return
			}
			if err := conn.Write(ctx, websocket.MessageText, msg); err != nil {
				return
			}
		}
	}
}

func (f *fakeMM) pushPostedString(channelType, senderName string, p mmPost) {
	postBytes, _ := json.Marshal(p)
	ev, _ := json.Marshal(map[string]any{
		"event": "posted",
		"data": map[string]any{
			"channel_type": channelType,
			"sender_name":  senderName,
			"post":         string(postBytes),
		},
	})
	f.wsQueue <- ev
}

func (f *fakeMM) pushPostedObject(channelType, senderName string, p mmPost) {
	ev, _ := json.Marshal(map[string]any{
		"event": "posted",
		"data": map[string]any{
			"channel_type": channelType,
			"sender_name":  senderName,
			"post":         p,
		},
	})
	f.wsQueue <- ev
}

func (f *fakeMM) allPosts() []mmSentPost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mmSentPost(nil), f.posts...)
}

func (f *fakeMM) allEdits() []mmEditedPost {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]mmEditedPost(nil), f.edits...)
}

func (f *fakeMM) allDeleted() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.deleted...)
}

func (f *fakeMM) allReqs() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.reqs...)
}

func (f *fakeMM) resetReqs() {
	f.mu.Lock()
	f.reqs = nil
	f.mu.Unlock()
}

func TestMMValidationAndDerivation(t *testing.T) {
	if got, err := validateMMAPIURL("https://chat.example.com/api/v4/"); err != nil || got != "https://chat.example.com" {
		t.Fatalf("api url norm: %q %v", got, err)
	}
	if got, err := validateMMAPIURL("http://127.0.0.1:8065/"); err != nil || got != "http://127.0.0.1:8065" {
		t.Fatalf("loopback api url: %q %v", got, err)
	}
	for _, bad := range []string{"", "http://chat.example.com", "ftp://chat.example.com", "https://user:pass@chat.example.com", "https://chat.example.com?a=1", "https://"} {
		if _, err := validateMMAPIURL(bad); err == nil {
			t.Errorf("validateMMAPIURL(%q) accepted", bad)
		}
	}

	if got, err := validateMMWSURL(""); err != nil || got != "" {
		t.Fatalf("empty ws url: %q %v", got, err)
	}
	if got, err := validateMMWSURL("wss://chat.example.com/"); err != nil || got != "wss://chat.example.com" {
		t.Fatalf("wss url: %q %v", got, err)
	}
	if got, err := validateMMWSURL("ws://localhost:8065/api/v4/websocket"); err != nil || got != "ws://localhost:8065/api/v4/websocket" {
		t.Fatalf("loopback ws url: %q %v", got, err)
	}
	for _, bad := range []string{"ws://chat.example.com", "https://chat.example.com", "wss://u@chat.example.com", "wss://chat.example.com?x=1"} {
		if _, err := validateMMWSURL(bad); err == nil {
			t.Errorf("validateMMWSURL(%q) accepted", bad)
		}
	}

	if got := deriveMMWSURL("https://gw.example.com/sub", ""); got != "wss://gw.example.com/sub/api/v4/websocket" {
		t.Fatalf("derive subpath: %q", got)
	}
	if got := deriveMMWSURL("http://127.0.0.1:8065", ""); got != "ws://127.0.0.1:8065/api/v4/websocket" {
		t.Fatalf("derive loopback: %q", got)
	}
	if got := deriveMMWSURL("https://gw.example.com", "wss://chat.example.com"); got != "wss://chat.example.com/api/v4/websocket" {
		t.Fatalf("derive explicit root: %q", got)
	}
	if got := deriveMMWSURL("https://gw.example.com", "wss://chat.example.com/custom/ws"); got != "wss://chat.example.com/custom/ws" {
		t.Fatalf("derive explicit path: %q", got)
	}

	if got, err := validateMMChannelID(""); err != nil || got != "" {
		t.Fatalf("empty channel id (DM-only): %q %v", got, err)
	}
	if _, err := validateMMChannelID(testMMChanID); err != nil {
		t.Fatalf("valid channel id: %v", err)
	}
	for _, bad := range []string{"short", "UPPERCASE12345678901234567", "a1b2c3d4e5f6g7h8i9j0k1l2m!", testMMChanID + "a"} {
		if _, err := validateMMChannelID(bad); err == nil {
			t.Errorf("validateMMChannelID(%q) accepted", bad)
		}
	}
	if _, err := validateMMToken(testMMToken); err != nil {
		t.Fatalf("valid token: %v", err)
	}
	for _, bad := range []string{"", "has space", "has\nnewline", strings.Repeat("a", 513)} {
		if _, err := validateMMToken(bad); err == nil {
			t.Errorf("validateMMToken(%q) accepted", bad)
		}
	}
}

func TestMMClientRESTStatusCodesAndScrub(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	clk := &clock{t: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)}
	gate := newMMTokenGate(mmGateLimits{ReqsPerMin: 600, Burst: 100, PostsPerMin: 100, Now: clk.now})
	c, err := newMMClient(fm.URL, "", testMMToken, fm.Client(), gate)
	if err != nil {
		t.Fatal(err)
	}

	// Happy paths for every REST endpoint.
	me, err := c.getMe(ctx)
	if err != nil || me.ID != testMMBotID || me.Username != "k9w_mm_bot" {
		t.Fatalf("getMe: %+v %v", me, err)
	}
	u, err := c.getUser(ctx, testMMUserID)
	if err != nil || u.Username != "alice_mm" || u.Locale != "en" {
		t.Fatalf("getUser: %+v %v", u, err)
	}
	ch, err := c.getChannel(ctx, testMMChanID)
	if err != nil || ch.title() != "Ops Alerts" {
		t.Fatalf("getChannel: %+v %v", ch, err)
	}
	if (mmChannel{Name: "fallback"}).title() != "fallback" {
		t.Fatal("channel title fallback")
	}
	post, err := c.createPost(ctx, testMMChanID, "hello", "root1", map[string]any{"k": "v"})
	if err != nil || post.ID == "" {
		t.Fatalf("createPost: %+v %v", post, err)
	}
	if _, err := c.updatePost(ctx, post.ID, "edited", map[string]any{"a": 1}); err != nil {
		t.Fatalf("updatePost: %v", err)
	}
	if err := c.deletePost(ctx, post.ID); err != nil {
		t.Fatalf("deletePost: %v", err)
	}
	dm, err := c.directChannel(ctx, testMMBotID, testMMUserID)
	if err != nil || dm.ID != testMMDMChan {
		t.Fatalf("directChannel: %+v %v", dm, err)
	}
	if err := c.typing(ctx, testMMBotID, testMMChanID, "root1"); err != nil {
		t.Fatalf("typing: %v", err)
	}

	// 401 unauthorized + error mapping.
	cBad, _ := newMMClient(fm.URL, "", "wrong-secret-token-xyz", fm.Client(), nil)
	_, err = cBad.getMe(ctx)
	if err == nil || !strings.Contains(err.Error(), "token rejected or bot disabled") || mmStateOf(err) != MMStateUnauthorized {
		t.Fatalf("401 err: %v state=%s", err, mmStateOf(err))
	}

	// 403 missing capability + token scrub.
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusForbidden)
		_, _ = fmt.Fprintf(w, `{"id":"api.bot.endpoint_not_allowed","message":"blocked %s","status_code":403}`, testMMToken)
		return true
	}
	fm.mu.Unlock()
	_, err = c.getMe(ctx)
	if err == nil || !strings.Contains(err.Error(), "missing capability: api.bot.endpoint_not_allowed") || mmStateOf(err) != MMStateForbidden {
		t.Fatalf("403 err: %v state=%s", err, mmStateOf(err))
	}
	if strings.Contains(err.Error(), testMMToken) {
		t.Fatalf("token leaked in error: %v", err)
	}

	// 403 without id + 500 with plain body containing token.
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusInternalServerError)
		_, _ = fmt.Fprintf(w, "boom %s", testMMToken)
		return true
	}
	fm.mu.Unlock()
	_, err = c.getMe(ctx)
	if err == nil || strings.Contains(err.Error(), testMMToken) || mmStateOf(err) != MMStateError {
		t.Fatalf("500 err: %v state=%s", err, mmStateOf(err))
	}
	if mmStateOf(nil) != MMStateOK {
		t.Fatal("mmStateOf(nil)")
	}
	if !strings.Contains((&mmError{Status: http.StatusForbidden}).Error(), "proxy or web firewall") {
		t.Fatal("403 default id")
	}
	if (&mmError{Status: http.StatusBadGateway}).Error() != "mattermost: HTTP 502" {
		t.Fatal("502 default msg")
	}
	if (&mmError{Suspended: true}).Error() != "mattermost: bot suspended" {
		t.Fatal("suspended default msg")
	}
	if (&mmError{Status: http.StatusTooManyRequests}).Error() != "mattermost: rate limited" {
		t.Fatal("429 default msg")
	}

	// Bad JSON answer.
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		_, _ = w.Write([]byte("{not-json"))
		return true
	}
	fm.mu.Unlock()
	if _, err := c.getMe(ctx); err == nil || !strings.Contains(err.Error(), "unexpected answer") {
		t.Fatalf("bad json: %v", err)
	}

	// Reset onREST and test redirect rejection & newMMClient errors.
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		http.Redirect(w, r, "https://other.example.com/", http.StatusFound)
		return true
	}
	fm.mu.Unlock()
	if _, err := c.getMe(ctx); err == nil {
		t.Fatal("expected redirect refusal")
	}
	fm.mu.Lock()
	fm.onREST = nil
	fm.mu.Unlock()

	if _, err := newMMClient("http://remote.example.com", "", testMMToken, nil, nil); err == nil {
		t.Fatal("accepted non-https")
	}
	if _, err := newMMClient("https://chat.example.com", "ws://remote.example.com", testMMToken, nil, nil); err == nil {
		t.Fatal("accepted non-wss")
	}
	if _, err := newMMClient("https://chat.example.com", "", "", nil, nil); err == nil {
		t.Fatal("accepted empty token")
	}
}

func TestMMClientRateLimitAndSuspension(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	clk := &clock{t: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)}
	var suspendedAt time.Time
	gate := newMMTokenGate(mmGateLimits{
		ReqsPerMin:  600,
		Burst:       100,
		PostsPerMin: 2,
		SuspendFor:  15 * time.Minute,
		Now:         clk.now,
		OnSuspend:   func(u time.Time) { suspendedAt = u },
	})
	c, err := newMMClient(fm.URL, "", testMMToken, fm.Client(), gate)
	if err != nil {
		t.Fatal(err)
	}

	// parseMMRetryAfter: seconds, HTTP-date, X-Ratelimit-Reset relative & epoch.
	h1 := http.Header{"Retry-After": {"7"}}
	if d := parseMMRetryAfter(h1, clk.now()); d != 7*time.Second {
		t.Fatalf("Retry-After secs: %v", d)
	}
	h2 := http.Header{"Retry-After": {clk.now().Add(12 * time.Second).UTC().Format(http.TimeFormat)}}
	if d := parseMMRetryAfter(h2, clk.now()); d != 12*time.Second {
		t.Fatalf("Retry-After date: %v", d)
	}
	h3 := http.Header{"X-Ratelimit-Reset": {"9"}}
	if d := parseMMRetryAfter(h3, clk.now()); d != 9*time.Second {
		t.Fatalf("X-Ratelimit-Reset rel: %v", d)
	}
	h4 := http.Header{"X-Ratelimit-Reset": {fmt.Sprintf("%d", clk.now().Add(15*time.Second).Unix())}}
	if d := parseMMRetryAfter(h4, clk.now()); d != 15*time.Second {
		t.Fatalf("X-Ratelimit-Reset epoch: %v", d)
	}

	// 3x429 within 5 minutes triggers 15-minute suspension.
	var calls atomic.Int32
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		calls.Add(1)
		w.Header().Set("X-Ratelimit-Reset", "2")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"id":"api.ratelimit","message":"slow down","status_code":429}`))
		return true
	}
	fm.mu.Unlock()

	for i := range 2 {
		_, err := c.getMe(ctx)
		if d, ok := rateLimitRetryAfter(err); !ok || d != 2*time.Second {
			t.Fatalf("429 #%d: err=%v retry=%v ok=%v", i+1, err, d, ok)
		}
		// Advance past RetryAfter so next call proceeds.
		clk.add(3 * time.Second)
	}
	_, err = c.getMe(ctx)
	if mmStateOf(err) != MMStateSuspended || suspendedAt.IsZero() {
		t.Fatalf("3rd 429 should suspend: err=%v state=%s until=%v", err, mmStateOf(err), suspendedAt)
	}
	before := calls.Load()
	if _, err := c.getMe(ctx); mmStateOf(err) != MMStateSuspended || calls.Load() != before {
		t.Fatalf("suspended call must not hit server: err=%v calls=%d/%d", err, calls.Load(), before)
	}
	if susp, _ := gate.suspended(); !susp {
		t.Fatal("gate should report suspended")
	}

	// After 15 min, suspension lifts; response mentioning "suspended" immediately re-suspends.
	clk.add(16 * time.Minute)
	if susp, _ := gate.suspended(); susp {
		t.Fatal("suspension should have expired")
	}
	fm.mu.Lock()
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte(`{"id":"api.bot.suspended","message":"Bot is soft-suspended","status_code":403}`))
		return true
	}
	fm.mu.Unlock()
	_, err = c.getMe(ctx)
	if mmStateOf(err) != MMStateSuspended {
		t.Fatalf("suspend response: err=%v state=%s", err, mmStateOf(err))
	}

	// Test per-minute new-post cap & token bucket wait cancellation.
	gate2 := newMMTokenGate(mmGateLimits{ReqsPerMin: 60, Burst: 2, PostsPerMin: 1, Now: time.Now})
	if err := gate2.wait(ctx, true); err != nil {
		t.Fatal(err)
	}
	cctx, cancel := context.WithTimeout(ctx, 25*time.Millisecond)
	defer cancel()
	if err := gate2.wait(cctx, true); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected post rate limit wait cancel, got %v", err)
	}
	// seedSuspension helper.
	gate2.seedSuspension(time.Now().Add(time.Minute))
	if susp, _ := gate2.suspended(); !susp {
		t.Fatal("seedSuspension failed")
	}
}

func TestMMWebSocketLoop(t *testing.T) {
	fm := newFakeMM(t)
	fm.wsHelloEmpty = true // test fallback to /users/me

	c, err := newMMClient(fm.URL, fm.wsURL(), testMMToken, fm.Client(), newMMTokenGate(mmGateLimits{ReqsPerMin: 600, Burst: 100}))
	if err != nil {
		t.Fatal(err)
	}
	c.pingInt = 25 * time.Millisecond

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	gotEvents := make(chan mmPostedEvent, 10)
	hellos := make(chan string, 4)

	done := make(chan struct{})
	go func() {
		defer close(done)
		c.runWS(ctx, mmWSHandlers{
			BackoffMin: 15 * time.Millisecond,
			BackoffMax: 50 * time.Millisecond,
			OnHello: func(hctx context.Context, botID string) (string, error) {
				if botID == "" {
					me, err := c.getMe(hctx)
					if err != nil {
						return "", err
					}
					botID = me.ID
				}
				hellos <- botID
				return botID, nil
			},
			OnPosted: func(_ context.Context, ev mmPostedEvent) {
				gotEvents <- ev
			},
		})
	}()

	select {
	case id := <-hellos:
		if id != testMMBotID {
			t.Fatalf("hello fallback botID=%q", id)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for hello")
	}

	// Own post and bot post must be ignored.
	fm.pushPostedString("O", "@k9w_mm_bot", mmPost{ID: "p-own", ChannelID: testMMChanID, UserID: testMMBotID, Message: "self"})
	fm.pushPostedString("O", "@other_bot", mmPost{ID: "p-bot", ChannelID: testMMChanID, UserID: "otherbot", Message: "hi", Props: map[string]any{"from_bot": "true"}})
	fm.pushPostedString("O", "@other_bot2", mmPost{ID: "p-bot2", ChannelID: testMMChanID, UserID: "otherbot2", Message: "hi", Props: map[string]any{"from_bot": true}})

	// Valid user posts: both JSON string and JSON object formats.
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "p1", ChannelID: testMMChanID, UserID: testMMUserID, Message: "from string"})
	fm.pushPostedObject("D", "alice_mm", mmPost{
		ID: "p2", ChannelID: testMMDMChan, UserID: testMMUserID, Message: "from object",
		Props: map[string]any{"reply_post": map[string]any{"id": "parent-99", "user_id": testMMBotID, "message": "prev"}},
	})

	for _, want := range []string{"p1", "p2"} {
		select {
		case ev := <-gotEvents:
			if ev.Post.ID != want {
				t.Fatalf("got post %q, want %q", ev.Post.ID, want)
			}
			if want == "p2" && mmParentID(ev.Post) != "parent-99" {
				t.Fatalf("reply_post parent: %q", mmParentID(ev.Post))
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for post %s", want)
		}
	}

	// Force server close -> client reconnects and gets a second hello.
	fm.wsQueue <- []byte("__CLOSE__")
	select {
	case <-hellos:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for reconnect hello")
	}

	cancel()
	<-done

	// 401 on WebSocket dial stops the loop immediately without retrying.
	var attempts atomic.Int32
	fm.mu.Lock()
	fm.onWS = func(w http.ResponseWriter, r *http.Request) bool {
		attempts.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		return true
	}
	fm.mu.Unlock()
	var got401 error
	c.runWS(t.Context(), mmWSHandlers{
		BackoffMin: 10 * time.Millisecond,
		OnError:    func(_ context.Context, err error) { got401 = err },
	})
	if attempts.Load() != 1 || mmStateOf(got401) != MMStateUnauthorized {
		t.Fatalf("401 WS stop: attempts=%d err=%v", attempts.Load(), got401)
	}
	fm.mu.Lock()
	fm.onWS = nil
	fm.mu.Unlock()
}

// A post that takes longer than a ping waits keeps the connection, itself and the next post.
func TestMMSlowPostKeepsTheConnection(t *testing.T) {
	fm := newFakeMM(t)
	c, err := newMMClient(fm.URL, fm.wsURL(), testMMToken, fm.Client(), newMMTokenGate(mmGateLimits{ReqsPerMin: 600, Burst: 100, PostsPerMin: 100}))
	if err != nil {
		t.Fatal(err)
	}
	c.pingInt = 200 * time.Millisecond
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "slow", ChannelID: testMMChanID, UserID: testMMUserID, Message: "a"})
	fm.pushPostedString("O", "@alice_mm", mmPost{ID: "next", ChannelID: testMMChanID, UserID: testMMUserID, Message: "b"})
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var got []string
	c.runWS(ctx, mmWSHandlers{
		BackoffMin: 10 * time.Millisecond,
		OnPosted: func(pctx context.Context, ev mmPostedEvent) {
			if ev.Post.ID == "slow" {
				select {
				case <-pctx.Done():
					t.Error("the post was cancelled")
				case <-time.After(time.Second):
				}
			}
			if got = append(got, ev.Post.ID); ev.Post.ID == "next" {
				cancel()
			}
		},
	})
	if fmt.Sprint(got) != "[slow next]" {
		t.Fatalf("posts: %v", got)
	}
}

func TestMMMessengerAndParentHelpers(t *testing.T) {
	ctx := t.Context()
	fm := newFakeMM(t)
	c, err := newMMClient(fm.URL, "", testMMToken, fm.Client(), newMMTokenGate(mmGateLimits{ReqsPerMin: 600, Burst: 100, PostsPerMin: 100}))
	if err != nil {
		t.Fatal(err)
	}
	m := &mmMessenger{c: c, botUserID: testMMBotID}
	if m.Kind() != ChannelMattermost || m.EditInterval() != defaultMMEditInterval || m.TypingInterval() != mmTypingInterval {
		t.Fatalf("mmMessenger props: %s %v %v", m.Kind(), m.EditInterval(), m.TypingInterval())
	}
	id, err := m.Send(ctx, testMMChanID, m.FromHTML("<b>hi</b>"), "r1", []button{{Text: "Open", URL: "https://k9w.example.com"}})
	if err != nil || id == "" {
		t.Fatalf("Send: %q %v", id, err)
	}
	if err := m.Edit(ctx, testMMChanID, id, "updated", nil); err != nil {
		t.Fatalf("Edit: %v", err)
	}
	if err := m.EditRaw(ctx, testMMChanID, id, "raw", false); err != nil {
		t.Fatalf("EditRaw: %v", err)
	}
	m.Typing(ctx, testMMChanID, "r1")
	if !m.Delete(ctx, testMMChanID, id) || m.Delete(ctx, testMMChanID, "") {
		t.Fatal("Delete behavior")
	}
	if _, err := m.SendPlain(ctx, testMMChanID, "plain", "", nil); err != nil {
		t.Fatalf("SendPlain: %v", err)
	}
	// RenderAnswer cuts beyond maxChunks and AppendTail converts HTML footer.
	huge := strings.Repeat("line of diagnostics\n", 5000)
	chunks := m.RenderAnswer(huge)
	if len(chunks) != maxChunks || !strings.Contains(chunks[len(chunks)-1], "the answer was cut") {
		t.Fatalf("RenderAnswer cut: len=%d", len(chunks))
	}
	if got := m.AppendTail("body", "\n\n<i>k9w AI</i>"); got != "body\n\n*k9w AI*" {
		t.Fatalf("AppendTail: %q", got)
	}
	// mmParentID precedence: root_id > reply_to_id > props.reply_post.id.
	if got := mmParentID(mmPost{RootID: "r", ReplyToID: "q", Props: map[string]any{"reply_post": map[string]any{"id": "p"}}}); got != "r" {
		t.Fatalf("parent root: %q", got)
	}
	if got := mmParentID(mmPost{ReplyToID: "q", Props: map[string]any{"reply_post": map[string]any{"id": "p"}}}); got != "q" {
		t.Fatalf("parent reply_to: %q", got)
	}
	if got := mmParentID(mmPost{}); got != "" {
		t.Fatalf("parent empty: %q", got)
	}
	// parseMMPostedEvent invalid inputs.
	for _, raw := range []string{`{`, `{}`, `{"post":"{bad"}`, `{"post":123}`} {
		if _, ok := parseMMPostedEvent(json.RawMessage(raw)); ok {
			t.Errorf("parseMMPostedEvent(%s) succeeded", raw)
		}
	}
}
