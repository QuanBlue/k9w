package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func setFakeMMStatus(fm *fakeMM, path string, status int, body string) {
	fm.mu.Lock()
	defer fm.mu.Unlock()
	if status == 0 {
		fm.onREST = nil
		return
	}
	fm.onREST = func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == path {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(status)
			_, _ = w.Write([]byte(body))
			return true
		}
		return false
	}
}

func TestMMClientAndWSEdgeCases(t *testing.T) {
	ctx := t.Context()

	// deriveMMWSURL variants & errors.
	if u := deriveMMWSURL("http://127.0.0.1:8065/sub/", ""); u != "ws://127.0.0.1:8065/sub/api/v4/websocket" {
		t.Fatalf("derive http: %q", u)
	}
	if u := deriveMMWSURL("https://chat.example.com", ""); u != "wss://chat.example.com/api/v4/websocket" {
		t.Fatalf("derive https: %q", u)
	}
	if u := deriveMMWSURL("https://chat.example.com", "wss://ws.example.com"); u != "wss://ws.example.com/api/v4/websocket" {
		t.Fatalf("derive custom ws: %q", u)
	}
	if u := deriveMMWSURL("://bad", ""); u != "" {
		t.Fatalf("derive bad api: %q", u)
	}
	if u := deriveMMWSURL("https://chat.example.com", "://bad"); u != "://bad" {
		t.Fatalf("derive bad ws: %q", u)
	}

	// mmError.Error formatting variants & rateLimitRetryAfter.
	if got := (&mmError{Status: 401}).Error(); !strings.Contains(got, "token rejected") {
		t.Fatalf("401: %q", got)
	}
	if got := (&mmError{Status: 403, ID: "cap_x"}).Error(); !strings.Contains(got, "missing capability: cap_x") {
		t.Fatalf("403: %q", got)
	}
	if got := (&mmError{Status: 403}).Error(); !strings.Contains(got, "web firewall") {
		t.Fatalf("403 bare: %q", got)
	}
	if got := (&mmError{Status: 429, Suspended: true, Message: "paused"}).Error(); !strings.Contains(got, "paused") {
		t.Fatalf("429 susp: %q", got)
	}
	if got := (&mmError{Status: 429, RetryAfter: 5 * time.Second}).Error(); !strings.Contains(got, "5s") {
		t.Fatalf("429 retry: %q", got)
	}
	if got := (&mmError{Status: 500, Message: "boom"}).Error(); !strings.Contains(got, "boom") {
		t.Fatalf("500 msg: %q", got)
	}
	if got := (&mmError{Status: 500}).Error(); !strings.Contains(got, "500") {
		t.Fatalf("500 bare: %q", got)
	}
	if d, ok := (&mmError{Status: 429, RetryAfter: 3 * time.Second}).rateLimitRetryAfter(); !ok || d != 3*time.Second {
		t.Fatalf("rateLimitRetryAfter 429: %v %v", d, ok)
	}
	if d, ok := (&mmError{Status: 429, Suspended: true}).rateLimitRetryAfter(); ok || d != 0 {
		t.Fatalf("rateLimitRetryAfter suspended: %v %v", d, ok)
	}
	if d, ok := rateLimitRetryAfter(&mmError{Status: 429, RetryAfter: 2 * time.Second}); !ok || d != 2*time.Second {
		t.Fatalf("helper rateLimitRetryAfter: %v %v", d, ok)
	}

	// parseMMRetryAfter: HTTP-date, X-Ratelimit-Reset, invalid, empty.
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	h := http.Header{}
	h.Set("Retry-After", now.Add(7*time.Second).Format(http.TimeFormat))
	if got := parseMMRetryAfter(h, now); got != 7*time.Second {
		t.Fatalf("HTTP-date Retry-After: %v", got)
	}
	h2 := http.Header{}
	h2.Set("X-Ratelimit-Reset", "4")
	if got := parseMMRetryAfter(h2, now); got != 4*time.Second {
		t.Fatalf("X-Ratelimit-Reset: %v", got)
	}
	h3 := http.Header{}
	h3.Set("Retry-After", "not-a-date")
	h3.Set("X-Ratelimit-Reset", "-1")
	if got := parseMMRetryAfter(h3, now); got != 0 {
		t.Fatalf("invalid Retry-After: %v", got)
	}

	// mmTokenGate wait while suspended and ctx cancel + recordSuspended.
	clk := &clock{t: now}
	var suspHit atomic.Int32
	gate := newMMTokenGate(mmGateLimits{
		ReqsPerMin:  60,
		Burst:       1,
		PostsPerMin: 20,
		SuspendFor:  15 * time.Minute,
		Now:         clk.now,
		OnSuspend:   func(time.Time) { suspHit.Add(1) },
	})
	gate.recordSuspended()
	gate.recordSuspended() // second hit exercises else branch (until <= suspendedUntil)
	if susp, _ := gate.suspended(); !susp || suspHit.Load() != 2 {
		t.Fatalf("recordSuspended failed: susp=%v hits=%d", susp, suspHit.Load())
	}
	if err := gate.wait(ctx, true); err == nil {
		t.Fatal("expected suspended error from gate.wait")
	}
	clk.add(20 * time.Minute)
	// Consume burst token, then cancel ctx while waiting for refill.
	if err := gate.wait(ctx, false); err != nil {
		t.Fatalf("first wait: %v", err)
	}
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if err := gate.wait(cctx, false); err == nil {
		t.Fatal("expected context canceled from gate.wait")
	}

	// mmReplyPostInfo & parseMMPostedEvent edge cases.
	if id, uid, msg := mmReplyPostInfo(mmPost{Props: map[string]any{"reply_post": map[string]any{"id": "p1", "user_id": "u1", "message": "hi"}}}); id != "p1" || uid != "u1" || msg != "hi" {
		t.Fatalf("mmReplyPostInfo: %q %q %q", id, uid, msg)
	}
	if _, ok := parseMMPostedEvent(nil); ok {
		t.Fatal("expected nil data rejected")
	}
	if _, ok := parseMMPostedEvent(json.RawMessage(`{"post":"bad-json"}`)); ok {
		t.Fatal("expected bad post string rejected")
	}

	// mmMessenger.Send multi-chunk + Typing empty/error + jitterDuration bounds.
	if jitterDuration(0) != time.Millisecond || jitterDuration(10*time.Minute) != mmWSBackoffMax {
		t.Fatalf("jitterDuration bounds: zero=%v max=%v", jitterDuration(0), jitterDuration(10*time.Minute))
	}
	fm := newFakeMM(t)
	c, err := newMMClient(fm.URL, fm.wsURL(), testMMToken, fm.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}
	mm := &mmMessenger{c: c, botUserID: "", editInterval: time.Second}
	mm.Typing(ctx, testMMChanID, "") // empty botUserID -> noop
	mm.botUserID = testMMBotID
	mm.Typing(ctx, testMMChanID, "")
	big := strings.Repeat("word ", 4000)
	pid, err := mm.Send(ctx, testMMChanID, big, "root-1", []button{{Text: "Open", URL: "https://k9w.example.com/"}})
	if err != nil || pid == "" || len(fm.allPosts()) < 2 {
		t.Fatalf("chunked Send: pid=%q err=%v posts=%d", pid, err, len(fm.allPosts()))
	}
	// Error on Typing & Send.
	setFakeMMStatus(fm, "/api/v4/users/"+testMMBotID+"/typing", http.StatusInternalServerError, `{"message":"err"}`)
	mm.Typing(ctx, testMMChanID, "")
	setFakeMMStatus(fm, "/api/v4/posts", http.StatusBadRequest, `{"message":"bad"}`)
	if _, err := mm.Send(ctx, testMMChanID, "hi", "", nil); err == nil {
		t.Fatal("expected Send error")
	}

	// runWS: 429 -> 500 -> hello + invalid JSON + bot post + ping tick + disconnect -> 403 stop.
	var step atomic.Int32
	wsSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := step.Add(1)
		switch n {
		case 1:
			w.Header().Set("Retry-After", "0")
			w.WriteHeader(http.StatusTooManyRequests)
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
		case 3:
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`not-json`))
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"event":"posted","data":{"post":"bad"}}`))
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"event":"hello","broadcast":{"user_id":"bot1"}}`))
			_ = conn.Write(r.Context(), websocket.MessageText, []byte(`{"event":"posted","data":{"post":{"id":"p-bot","channel_id":"c","user_id":"bot1","message":"self"}}}`))
			time.Sleep(40 * time.Millisecond)
			_ = conn.Close(websocket.StatusGoingAway, "bye")
		default:
			w.WriteHeader(http.StatusForbidden)
		}
	}))
	defer wsSrv.Close()

	wsURL := "ws" + strings.TrimPrefix(wsSrv.URL, "http") + "/api/v4/websocket"
	cws, err := newMMClient(wsSrv.URL, wsURL, testMMToken, wsSrv.Client(), nil)
	if err != nil {
		t.Fatal(err)
	}
	cws.pingInt = 15 * time.Millisecond
	var errCount atomic.Int32
	var helloCount atomic.Int32
	runCtx, runCancel := context.WithTimeout(ctx, 5*time.Second)
	defer runCancel()
	cws.runWS(runCtx, mmWSHandlers{
		BackoffMin: 5 * time.Millisecond,
		BackoffMax: 15 * time.Millisecond,
		OnHello: func(_ context.Context, botID string) (string, error) {
			helloCount.Add(1)
			return botID, nil
		},
		OnError: func(_ context.Context, _ error) {
			errCount.Add(1)
		},
	})
	if helloCount.Load() != 1 || errCount.Load() < 3 {
		t.Fatalf("runWS edge sequence: hello=%d errs=%d step=%d", helloCount.Load(), errCount.Load(), step.Load())
	}

	// runWS with suspended gate waits then exits cleanly on ctx cancel.
	gSusp := newMMTokenGate(mmGateLimits{SuspendFor: time.Minute, Now: clk.now})
	gSusp.recordSuspended()
	cSusp, _ := newMMClient(wsSrv.URL, wsURL, testMMToken, wsSrv.Client(), gSusp)
	sctx, scancel := context.WithTimeout(ctx, 40*time.Millisecond)
	defer scancel()
	var suspErrSeen atomic.Bool
	cSusp.runWS(sctx, mmWSHandlers{
		BackoffMin: 5 * time.Millisecond,
		BackoffMax: 10 * time.Millisecond,
		OnError: func(_ context.Context, e error) {
			var me *mmError
			if errors.As(e, &me) && me.Suspended {
				suspErrSeen.Store(true)
			}
		},
	})
	if !suspErrSeen.Load() {
		t.Fatal("expected suspended error from runWS")
	}

	// OnHello returning transient error then 401 stops.
	fmHello := newFakeMM(t)
	cH, _ := newMMClient(fmHello.URL, fmHello.wsURL(), testMMToken, fmHello.Client(), nil)
	var hTry atomic.Int32
	hctx, hcancel := context.WithTimeout(ctx, 3*time.Second)
	defer hcancel()
	cH.runWS(hctx, mmWSHandlers{
		BackoffMin: 5 * time.Millisecond,
		BackoffMax: 10 * time.Millisecond,
		OnHello: func(_ context.Context, _ string) (string, error) {
			if hTry.Add(1) == 1 {
				return "", errors.New("temp error")
			}
			return "", &mmError{Status: http.StatusUnauthorized}
		},
	})
	if hTry.Load() != 2 {
		t.Fatalf("OnHello retry+401: tries=%d", hTry.Load())
	}

	// Dial failure (unreachable URL) backs off and exits on ctx cancel.
	cBad, _ := newMMClient("http://127.0.0.1:1", "ws://127.0.0.1:1/api/v4/websocket", testMMToken, &http.Client{Timeout: 50 * time.Millisecond}, nil)
	dctx, dcancel := context.WithTimeout(ctx, 80*time.Millisecond)
	defer dcancel()
	var dialErrSeen atomic.Bool
	cBad.runWS(dctx, mmWSHandlers{
		BackoffMin: 5 * time.Millisecond,
		BackoffMax: 10 * time.Millisecond,
		OnError:    func(_ context.Context, _ error) { dialErrSeen.Store(true) },
	})
	if !dialErrSeen.Load() {
		t.Fatal("expected dial error callback")
	}
}

func TestMMStateAndTokenEdgeCases(t *testing.T) {
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, func(o *Options) {
		o.MMEditInterval = 0
	})
	if e.s.mmEditInterval() != defaultMMEditInterval {
		t.Fatalf("default mmEditInterval: %v", e.s.mmEditInterval())
	}

	// mmDirectLimiter rate limit, first warning, minute reset.
	var dl mmDirectLimiter
	t0 := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < directPerMinute; i++ {
		if ok, _ := dl.allow("u1", t0); !ok {
			t.Fatalf("allow #%d failed", i)
		}
	}
	if ok, first := dl.allow("u1", t0); ok || !first {
		t.Fatalf("first over limit: ok=%v first=%v", ok, first)
	}
	if ok, first := dl.allow("u1", t0); ok || first {
		t.Fatalf("second over limit: ok=%v first=%v", ok, first)
	}
	if ok, _ := dl.allow("u1", t0.Add(2*time.Minute)); !ok {
		t.Fatal("expected reset after minute")
	}

	// mmDirToken / mmTokenFromFile edge cases.
	dir := t.TempDir()
	e.s.o.MMTokensDir = dir
	if _, ok := e.s.mmDirToken("../bad"); ok {
		t.Fatal("invalid cluster ID accepted in mmDirToken")
	}
	if e.s.mmTokenFromFile("../bad") {
		t.Fatal("invalid cluster ID accepted in mmTokenFromFile")
	}
	_ = os.Mkdir(filepath.Join(dir, "isdir"), 0o700)
	if e.s.mmTokenFromFile("isdir") {
		t.Fatal("directory treated as token file")
	}
	_ = os.WriteFile(filepath.Join(dir, primaryID), []byte("   \n"), 0o600)
	if _, src, err := e.s.mmTokenFromData(map[string][]byte{}, primaryID); src != SourceFile || !errors.Is(err, errNoMMToken) {
		t.Fatalf("empty file token: src=%q err=%v", src, err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); !errors.Is(err, ErrTokenFromFile) {
		t.Fatalf("SetMattermost with file token: %v", err)
	}
	_ = os.Remove(filepath.Join(dir, primaryID))
	e.s.o.MMTokensDir = ""

	// SetMattermost validation errors & no TokenKey & empty token without saved one.
	if err := e.s.SetMattermost(ctx, "../bad", MMConfigInput{}, "root"); err == nil {
		t.Fatal("expected bad cluster error")
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: "http://chat.example.com", ChannelID: testMMChanID, Token: testMMToken}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("non-https APIURL: %v", err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: "http://bad", ChannelID: testMMChanID, Token: testMMToken}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad WSURL: %v", err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: "short", Token: testMMToken}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad ChannelID: %v", err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: "bad token with space"}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("bad token: %v", err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID}, "root"); !errors.Is(err, ErrInvalid) {
		t.Fatalf("missing token on first save: %v", err)
	}
	savedKey := e.s.o.TokenKey
	e.s.o.TokenKey = nil
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); !errors.Is(err, ErrNoTokenKey) {
		t.Fatalf("no TokenKey: %v", err)
	}
	e.s.o.TokenKey = savedKey

	// ClearMattermost: invalid cluster, already empty, and clears MM runtime fields.
	if err := e.s.ClearMattermost(ctx, "../bad"); err == nil {
		t.Fatal("ClearMattermost bad cluster")
	}
	if err := e.s.ClearMattermost(ctx, primaryID); err != nil {
		t.Fatalf("ClearMattermost empty: %v", err)
	}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.MMThreads = []mmThread{{Message: "m1", Conv: "c1"}}
		rt.MMActiveConv = "c1"
		return nil
	})
	if err := e.s.ClearMattermost(ctx, primaryID); err != nil {
		t.Fatal(err)
	}

	// Corrupt stored token -> mmViewFromData reports error state; corrupt JSON in keyMMToken & keyMM.
	badData := map[string][]byte{
		clusterKey(primaryID, keyMM):      []byte(`{"apiUrl":"https://chat.example.com","channelId":"` + testMMChanID + `"}`),
		clusterKey(primaryID, keyMMToken): []byte(`{"v":1,"sealed":"dG9vLXNob3J0"}`),
	}
	vBad := e.s.mmViewFromData(badData, primaryID, true)
	if vBad.Configured || vBad.State != MMStateError || vBad.LastError == "" {
		t.Fatalf("corrupt sealed token view: %+v", vBad)
	}
	if _, _, err := e.s.mmTokenFromData(map[string][]byte{clusterKey(primaryID, keyMMToken): []byte(`{bad`)}, primaryID); err == nil {
		t.Fatal("expected corrupt token JSON error")
	}
	if _, _, _, err := e.s.mmConfigFromData(map[string][]byte{clusterKey(primaryID, keyMM): []byte(`{bad`)}, primaryID); err == nil {
		t.Fatal("expected corrupt mmConfig JSON error")
	}
	if _, _, _, _, err := e.s.mmClientFromData(map[string][]byte{}, primaryID); err == nil {
		t.Fatal("expected mmClientFromData error when unconfigured")
	}
	if !e.s.hasTGConfiguredData(map[string][]byte{}) {
		t.Fatal("expected hasTGConfiguredData true with TokenFile")
	}
	origTF := e.s.o.TokenFile
	e.s.o.TokenFile = ""
	if e.s.hasTGConfiguredData(map[string][]byte{}) {
		t.Fatal("expected hasTGConfiguredData false without TG token")
	}
	e.s.o.TokenFile = origTF

	// mmViewFromData: expired suspension transitions to OK / Off; in-memory gate suspension; disabled cluster -> Off.
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	th := tokenHash(testMMToken)
	past := e.clock.now().Add(-time.Hour)
	_ = mutate(ctx, e.s.o.Backend, mmBotKey(th), func(bs *mmBotState) error {
		bs.State = MMStateSuspended
		bs.SuspendedUntil = past
		bs.LastConnect = past
		bs.LastError = ""
		return nil
	})
	snap, _ := e.s.o.Backend.Load(ctx)
	if v := e.s.mmViewFromData(snap.Data, primaryID, true); v.State != MMStateOK {
		t.Fatalf("expired suspension with LastConnect -> want ok, got %+v", v)
	}
	_ = mutate(ctx, e.s.o.Backend, mmBotKey(th), func(bs *mmBotState) error {
		bs.LastConnect = time.Time{}
		bs.LastError = "old err"
		return nil
	})
	snap, _ = e.s.o.Backend.Load(ctx)
	if v := e.s.mmViewFromData(snap.Data, primaryID, true); v.State != MMStateOff {
		t.Fatalf("expired suspension without LastConnect -> want off, got %+v", v)
	}
	e.s.mmGateFor(th).recordSuspended()
	snap, _ = e.s.o.Backend.Load(ctx)
	if v := e.s.mmViewFromData(snap.Data, primaryID, true); v.State != MMStateSuspended || v.SuspendedUntil == "" {
		t.Fatalf("in-memory gate suspension: %+v", v)
	}
	if v := e.s.mmViewFromData(snap.Data, primaryID, false); v.State != MMStateOff {
		t.Fatalf("disabled cluster MMView: %+v", v)
	}

	// TestMattermost error branches.
	if _, err := e.s.TestMattermost(ctx, "../bad", MMConfigInput{}); err == nil {
		t.Fatal("TestMattermost bad cluster")
	}
	if _, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{APIURL: "http://bad.example.com", ChannelID: testMMChanID, Token: testMMToken}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("TestMattermost bad APIURL: %v", err)
	}
	if _, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: "ftp://x", ChannelID: testMMChanID, Token: testMMToken}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("TestMattermost bad WSURL: %v", err)
	}
	if _, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: "bad", Token: testMMToken}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("TestMattermost bad ChannelID: %v", err)
	}
	if _, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: "bad tok"}); !errors.Is(err, ErrInvalid) {
		t.Fatalf("TestMattermost bad Token: %v", err)
	}
	fm2 := newFakeMM(t)
	fm2.tokens["fresh-token-123456"] = mmUser{ID: testMMBotID, Username: "k9w_mm_bot", IsBot: true}
	setFakeMMStatus(fm2, "/api/v4/channels/"+testMMChanID, http.StatusForbidden, `{"id":"cap_channel","message":"no access"}`)
	res, err := e.s.TestMattermost(ctx, primaryID, MMConfigInput{APIURL: fm2.URL, ChannelID: testMMChanID, Token: "fresh-token-123456"})
	if err != nil || res.OK || res.BotName != "k9w_mm_bot" || !strings.Contains(res.Error, "missing capability") {
		t.Fatalf("TestMattermost channel 403: %+v %v", res, err)
	}
	setFakeMMStatus(fm2, "/api/v4/users/me", http.StatusUnauthorized, `{"message":"bad"}`)
	res, err = e.s.TestMattermost(ctx, primaryID, MMConfigInput{APIURL: fm2.URL, ChannelID: testMMChanID, Token: "fresh-token-123456"})
	if err != nil || res.OK || !strings.Contains(res.Error, "token rejected") {
		t.Fatalf("TestMattermost me 401: %+v %v", res, err)
	}

	// MMBotNames on store load error returns nil.
	ss := &scriptedStore{loadErr: errors.New("boom")}
	eErr := newEnv(t, func(o *Options) { o.Backend = ss })
	if names := eErr.s.MMBotNames(ctx); len(names) != 0 {
		t.Fatalf("MMBotNames on loadErr: %v", names)
	}
}

func TestMMBotChannelAndDirectEdgeCases(t *testing.T) {
	ctx := t.Context()
	e, fm, auth := newMMEnv(t, func(o *Options) {
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{
				{ID: primaryID, DisplayName: "Primary", Primary: true},
				{ID: "prod", DisplayName: "Prod"},
			}
		}
	})
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetMattermost(ctx, "prod", MMConfigInput{APIURL: fm.URL, WSURL: fm.wsURL(), ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelMattermost
	st.PrivateSecrets = true
	_, _ = e.s.PutSettings(ctx, primaryID, st)
	_, _ = e.s.PutSettings(ctx, "prod", st)

	snap, _ := e.s.o.Backend.Load(ctx)
	c, _, th, _, err := e.s.mmClientFromData(snap.Data, primaryID)
	if err != nil {
		t.Fatal(err)
	}
	self := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}
	clusters := []string{primaryID, "prod"}
	cache := &mmUserCache{}

	// mmUserCache: empty userID, cache miss + hit, getUser 404.
	if got := cache.resolveName(ctx, c, "", ""); got != "" {
		t.Fatalf("empty userID: %q", got)
	}
	if got := cache.resolveName(ctx, c, testMMUserID, ""); got != "alice_mm" {
		t.Fatalf("resolveName miss: %q", got)
	}
	if got := cache.resolveName(ctx, c, testMMUserID, ""); got != "alice_mm" {
		t.Fatalf("resolveName hit: %q", got)
	}
	if got := cache.resolveName(ctx, c, "missinguser", ""); got != "" {
		t.Fatalf("resolveName 404: %q", got)
	}

	// mmCommand & alertClusterFromText & findDeliveryByID edges.
	if cmd, rest := mmCommand(""); cmd != "" || rest != "" {
		t.Fatalf("empty cmd: %q %q", cmd, rest)
	}
	if cmd, rest := mmCommand("/ask\nwhy?"); cmd != "ask" || rest != "why?" {
		t.Fatalf("newline cmd: %q %q", cmd, rest)
	}
	if got := alertClusterFromText(`\[prod\] CrashLoop`); got != "prod" {
		t.Fatalf("alertClusterFromText: %q", got)
	}
	if _, _, ok := e.s.findDeliveryByID(snap.Data, clusters, "has space"); ok {
		t.Fatal("findDeliveryByID accepted space")
	}
	if _, _, ok := e.s.findDeliveryByID(snap.Data, clusters, "nonexistent"); ok {
		t.Fatal("findDeliveryByID found nonexistent")
	}

	// onMMPosted ignores empty/self/bot posts.
	before := len(fm.allPosts())
	getCl := func() []string { return clusters }
	getCh := func(ch string) []string {
		if ch == testMMChanID {
			return clusters
		}
		return nil
	}
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{ChannelType: "O", Post: mmPost{ID: "x1", ChannelID: testMMChanID, UserID: testMMBotID, Message: "hi"}}, getCl, getCh, cache)
	e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{ChannelType: "O", Post: mmPost{ID: "x2", ChannelID: testMMChanID, UserID: testMMUserID, Message: "hi", Props: map[string]any{"from_bot": "true"}}}, getCl, getCh, cache)
	if len(fm.allPosts()) != before {
		t.Fatal("self/bot post produced reply")
	}

	sendCh := func(p mmPost) {
		if p.ChannelID == "" {
			p.ChannelID = testMMChanID
		}
		if p.UserID == "" {
			p.UserID = testMMUserID
		}
		e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{ChannelType: "O", SenderName: "alice_mm", Post: p}, getCl, getCh, cache)
		drainAsksInTest(t, e)
	}

	sendCh(mmPost{ID: "ch-pair-novoid", Message: "@k9w_mm_bot pair NOPE"})
	sendCh(mmPost{ID: "ch-ign-help", Message: "helpfulness is nice"})
	sendCh(mmPost{ID: "ch-ign-sec", Message: "secretly working"})
	sendCh(mmPost{ID: "ch-ign-new", Message: "newscaster"})
	sendCh(mmPost{ID: "ch-ign-plain", Message: "random chatter"})
	sendCh(mmPost{ID: "ch-bare-ask", Message: "@k9w_mm_bot ask"})
	sendCh(mmPost{ID: "ch-empty-mention", Message: "@k9w_mm_bot"})
	_ = mutate(ctx, e.s.o.Backend, clusterKey("prod", keyRuntime), func(rt *runtime) error {
		rt.MMAlerts = []mmAlertPost{{PostID: "mm-al-1", DeliveryID: "d1", Kind: KindCrashLoop, Items: []string{"web/p1"}}}
		rt.MMActiveConv = "conv-active-1"
		rt.MMActiveAt = e.clock.now()
		return nil
	})
	sendCh(mmPost{ID: "ch-ask-free", Message: "@k9w_mm_bot ask prod why is it slow?"})
	sendCh(mmPost{ID: "ch-reply-al-q", RootID: "mm-al-1", Message: "what caused this?"})
	sendCh(mmPost{ID: "ch-reply-bot-rp", ReplyToID: "unknown-bot-post", Props: map[string]any{"reply_post": map[string]any{"id": "unknown-bot-post", "user_id": testMMBotID, "message": `\[prod\] CrashLoop`}}, Message: "explain"})
	sendCh(mmPost{ID: "ch-new-prod", Message: "@k9w_mm_bot new prod"})
	sendCh(mmPost{ID: "ch-new-prod-again", Message: "@k9w_mm_bot new prod"})
	sendCh(mmPost{ID: "ch-new-prod-q", Message: "@k9w_mm_bot new prod check nodes"})
	sendCh(mmPost{ID: "ch-help-multi", Message: "@k9w_mm_bot help"})

	// Stale channel-set entry (in-memory claims channel, store has different channel) -> silent.
	e.s.onMMChannelMessage(ctx, c, &mmMessenger{c: c}, th, self, mmPost{ID: "ch-stale", ChannelID: "stale000000000000000000000", UserID: testMMUserID, Message: "@k9w_mm_bot help"}, func() string { return "alice_mm" }, "@k9w_mm_bot help", clusters)
	e.s.onMMChannelMessage(ctx, c, &mmMessenger{c: c}, th, self, mmPost{ID: "ch-empty-cl", ChannelID: testMMChanID, UserID: testMMUserID, Message: "@k9w_mm_bot help"}, func() string { return "alice_mm" }, "@k9w_mm_bot help", nil)

	// mmNotLinked pruning old entry >24h.
	_ = mutate(ctx, e.s.o.Backend, mmBotKey(th), func(bs *mmBotState) error {
		bs.NotLinked = map[string]time.Time{"old": e.clock.now().Add(-48 * time.Hour)}
		return nil
	})
	e.s.mmNotLinked(ctx, th, &mmMessenger{c: c}, testMMChanID, "", "fresh", "not linked")

	sendDM := func(uid, msg string) {
		e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
			ChannelType: "D", SenderName: "alice_mm",
			Post: mmPost{ID: "dm-" + randomText(4), ChannelID: testMMDMChan, UserID: uid, Message: msg},
		}, getCl, getCh, cache)
		drainAsksInTest(t, e)
	}

	// Unpaired DM commands.
	sendDM("unpaired-u", "help")
	sendDM("unpaired-u", "new")
	sendDM("unpaired-u", "lock")
	sendDM("unpaired-u", "unpair")
	sendDM("unpaired-u", "secret web/db")
	sendDM("unpaired-u", "123456")

	// Pair rate limit.
	for i := 0; i < failLimit+1; i++ {
		sendDM("brute-u", "pair WRONG-"+string(rune('A'+i)))
	}

	// Pair alice.
	code, _, err := e.s.StartPairing(ctx, "alice", "uid-alice")
	if err != nil {
		t.Fatal(err)
	}
	sendDM(testMMUserID, "pair "+code)
	if _, err := e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", testMMUserID); err != nil {
		t.Fatal(err)
	}
	sendDM(testMMUserID, "pair "+code)

	// Secret usage errors & needCluster & PrivateSecrets off.
	if got := formatMMSecretUsage([]string{primaryID}); !strings.Contains(got, "secret <namespace>/<name>") {
		t.Fatalf("single secret usage: %q", got)
	}
	sendDM(testMMUserID, "secret badargs")
	sendDM(testMMUserID, "secret web/db")
	stOff := st
	stOff.PrivateSecrets = false
	_, _ = e.s.PutSettings(ctx, "prod", stOff)
	sendDM(testMMUserID, "secret prod web/db")
	_, _ = e.s.PutSettings(ctx, "prod", st)

	// No TOTP enrolled.
	origAcct := auth.accounts["alice"]
	noTOTP := origAcct
	noTOTP.TOTPEnabled = false
	auth.accounts["alice"] = noTOTP
	sendDM(testMMUserID, "secret prod web/db")
	sendDM(testMMUserID, "123456")
	sendDM(testMMUserID, "prod check pods")
	auth.accounts["alice"] = origAcct

	// OTP VerifyTOTP error variants + 5 wrong tries -> locked.
	auth.verifyErr = ErrTOTPNotEnrolled
	sendDM(testMMUserID, "123456")
	auth.verifyErr = ErrAccountInactive
	sendDM(testMMUserID, "123456")
	auth.verifyErr = errors.New("db down")
	sendDM(testMMUserID, "123456")
	auth.verifyErr = nil
	for i := 0; i < failLimit+1; i++ {
		sendDM(testMMUserID, "000000")
	}
	// Advance clock past OTP lock, then valid OTP with NO pending secret request.
	e.clock.add(failLockDuration + time.Minute)
	sendDM(testMMUserID, "123456")
	sendDM(testMMUserID, "help")
	sendDM(testMMUserID, "secret prod web/db")

	// sendMMSecretLink edge cases: PrivateSecrets off, empty PublicURL.
	req := SecretRequest{ID: "r1", MMUserID: testMMUserID, BotHash: th, Cluster: "prod", Namespace: "web", Name: "db"}
	_, _ = e.s.PutSettings(ctx, "prod", stOff)
	e.s.sendMMSecretLink(ctx, &mmMessenger{c: c}, testMMDMChan, Pairing{MMUserID: testMMUserID}, origAcct, req, "")
	_, _ = e.s.PutSettings(ctx, "prod", st)
	origPub := e.s.o.PublicURL
	e.s.o.PublicURL = ""
	e.s.sendMMSecretLink(ctx, &mmMessenger{c: c}, testMMDMChan, Pairing{MMUserID: testMMUserID}, origAcct, req, "")
	e.s.o.PublicURL = origPub

	// Multi-cluster DM question: no cluster -> prompt; named cluster -> saves PrivateConv; follow-up reuses PrivateConv.
	e.ai.answer = Answer{Conv: "dm-conv-1", Text: "ok"}
	sendDM(testMMUserID, "why is api crashing?")
	sendDM(testMMUserID, "prod why is api crashing?")
	sendDM(testMMUserID, "follow up without cluster")
	e.s.onMMDirectQuestion(ctx, &mmMessenger{c: c}, th, self, mmPost{ID: "dm-nocl", ChannelID: testMMDMChan, UserID: testMMUserID, RootID: "r0"}, func() string { return "alice_mm" }, "hi", nil)

	// ValidateMMWindow & checkPairedMMAccount failure branches.
	if _, ok, _ := e.s.ValidateMMWindow(ctx, "wrong", testMMUserID, origAcct.ID, origAcct.SessionEpoch, origAcct.TOTPFingerprint); ok {
		t.Fatal("ValidateMMWindow accepted wrong username")
	}
	if _, ok, _ := e.s.ValidateMMWindow(ctx, "alice", testMMUserID, origAcct.ID, origAcct.SessionEpoch+1, origAcct.TOTPFingerprint); ok {
		t.Fatal("ValidateMMWindow accepted wrong epoch")
	}
	if _, ok, _ := e.s.ValidateMMWindow(ctx, "alice", "", origAcct.ID, origAcct.SessionEpoch, origAcct.TOTPFingerprint); ok {
		t.Fatal("ValidateMMWindow accepted empty mmUserID")
	}
	auth.failErr = ErrAccountInactive
	if _, ok, _ := e.s.ValidateMMWindow(ctx, "alice", testMMUserID, origAcct.ID, origAcct.SessionEpoch, origAcct.TOTPFingerprint); ok {
		t.Fatal("ValidateMMWindow accepted inactive")
	}
	if _, _, stC, _ := e.s.checkPairedMMAccount(ctx, testMMUserID); stC != pairInactive {
		t.Fatalf("checkPairedMMAccount inactive: %v", stC)
	}
	auth.failErr = errors.New("auth down")
	if _, _, err := e.s.ValidateMMWindow(ctx, "alice", testMMUserID, origAcct.ID, origAcct.SessionEpoch, origAcct.TOTPFingerprint); err == nil {
		t.Fatal("ValidateMMWindow expected auth err")
	}
	if _, _, _, err := e.s.checkPairedMMAccount(ctx, testMMUserID); err == nil {
		t.Fatal("checkPairedMMAccount expected auth err")
	}
	auth.failErr = nil
	badID := origAcct
	badID.ID = "different-uid"
	auth.accounts["alice"] = badID
	if _, _, stC, _ := e.s.checkPairedMMAccount(ctx, testMMUserID); stC != pairInactive {
		t.Fatalf("checkPairedMMAccount bad ID: %v", stC)
	}
	auth.accounts["alice"] = origAcct

	// DM direct rate limit hit via onMMPosted.
	for i := 0; i < directPerMinute+2; i++ {
		e.s.onMMPosted(ctx, c, th, self, mmPostedEvent{
			ChannelType: "D", SenderName: "spammer",
			Post: mmPost{ID: "sp-" + randomText(4), ChannelID: testMMDMChan, UserID: "spam-u", Message: "hi"},
		}, getCl, getCh, cache)
	}

	// answerOne MM error branches.
	mmM := &mmMessenger{c: c, botUserID: testMMBotID, editInterval: time.Second}
	e.s.answerOne(ctx, ask{channel: ChannelMattermost, cluster: "prod", chat: testMMDMChan, private: true, mmUserID: testMMUserID, username: "alice", botHash: "wrong-hash", text: "q"})
	e.s.answerOne(ctx, ask{channel: ChannelMattermost, cluster: "prod", chat: testMMDMChan, private: true, mmUserID: "nobody", username: "alice", botHash: th, text: "q"})
	e.s.answerOne(ctx, ask{channel: ChannelMattermost, cluster: "prod", chat: testMMDMChan, private: true, mmUserID: testMMUserID, username: "other", botHash: th, text: "q"})
	_, _ = e.s.LockMMWindow(ctx, "alice", testMMUserID)
	e.s.answerOne(ctx, ask{channel: ChannelMattermost, cluster: "prod", chat: testMMDMChan, private: true, mmUserID: testMMUserID, username: "alice", botHash: th, text: "q"})
	e.s.answerOne(ctx, ask{channel: ChannelMattermost, cluster: "prod", chat: "other000000000000000000000", botHash: th, text: "q"})

	// Unavailable (no TokenKey / no Auth) paths.
	eNoPriv := newEnv(t, func(o *Options) { o.TokenKey = nil; o.Auth = nil })
	eNoPriv.s.onMMDirectPair(ctx, c, mmM, th, mmPost{ID: "p1", ChannelID: testMMDMChan, UserID: "u"}, func() string { return "u" }, "CODE")
	eNoPriv.s.onMMDirectLock(ctx, mmM, th, mmPost{ID: "p2", ChannelID: testMMDMChan, UserID: "u"})
	eNoPriv.s.onMMDirectUnpair(ctx, mmM, mmPost{ID: "p3", ChannelID: testMMDMChan, UserID: "u"})
	eNoPriv.s.replyIfMMNotPaired(ctx, th, mmM, testMMDMChan, "u", pairInactive, false)
	eNoPriv.s.replyIfMMNotPaired(ctx, th, mmM, testMMDMChan, "u", pairUnavailable, false)

	// setMMBotStatus with already-canceled ctx + error state.
	cctx, ccancel := context.WithCancel(ctx)
	ccancel()
	e.s.setMMBotStatus(cctx, th, testMMBotID, "k9w_mm_bot", &mmError{Status: http.StatusUnauthorized})
	rctx, rcancel := context.WithTimeout(ctx, 30*time.Millisecond)
	defer rcancel()
	e.s.mmRunToken(rctx, testMMToken, th, "http://bad.example.com", "", getCl, getCh)

	// mmRunToken with /users/me 401 triggers OnHello 401 stop and records status.
	fm401 := newFakeMM(t)
	fm401.tokens["tok-401-test"] = mmUser{ID: testMMBotID, Username: "k9w_mm_bot", IsBot: true}
	setFakeMMStatus(fm401, "/api/v4/users/me", http.StatusUnauthorized, `{"message":"bad"}`)
	rctx2, rcancel2 := context.WithTimeout(ctx, 200*time.Millisecond)
	defer rcancel2()
	e.s.mmRunToken(rctx2, "tok-401-test", tokenHash("tok-401-test"), fm401.URL, fm401.wsURL(), getCl, getCh)
}

func TestMMPrivateAndNoticesEdgeCases(t *testing.T) {
	ctx := t.Context()
	e, fm1, _ := newMMEnv(t, func(o *Options) {
		o.Clusters = func() []ClusterInfo {
			return []ClusterInfo{{ID: primaryID, Primary: true}, {ID: "prod"}}
		}
	})
	fm2 := newFakeMM(t)

	tok1 := "mm-bot-token-one-1111"
	tok2 := "mm-bot-token-two-2222"
	fm1.tokens[tok1] = mmUser{ID: testMMBotID, Username: "k9w_mm_1", IsBot: true}
	fm2.tokens[tok2] = mmUser{ID: "botid000000000000000000002", Username: "k9w_mm_2", IsBot: true}
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm1.URL, ChannelID: testMMChanID, Token: tok1}, "root"); err != nil {
		t.Fatal(err)
	}
	if err := e.s.SetMattermost(ctx, "prod", MMConfigInput{APIURL: fm2.URL, ChannelID: testMMChanID, Token: tok2}, "root"); err != nil {
		t.Fatal(err)
	}

	c1, _, _ := e.s.StartPairing(ctx, "alice", "uid-alice")
	if _, _, err := e.s.ClaimMMPairCode(ctx, c1, testMMUserID, "alice_mm", tokenHash(tok1)); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ConfirmPairing(ctx, "alice", "uid-alice", 999); !errors.Is(err, ErrPairMismatch) {
		t.Fatalf("TG confirm on MM claim: %v", err)
	}
	if _, err := e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", "other-mm"); !errors.Is(err, ErrPairMismatch) {
		t.Fatalf("wrong MM confirm: %v", err)
	}
	if _, err := e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", testMMUserID); err != nil {
		t.Fatal(err)
	}
	if _, err := e.s.ConfirmMMPairing(ctx, "alice", "uid-alice", testMMUserID); !errors.Is(err, ErrAlreadyPaired) {
		t.Fatalf("re-confirm MM: %v", err)
	}

	_, _ = e.s.OpenMMAuthWindow(ctx, AuthWindow{Username: "alice", UserID: "uid-alice", MMUserID: testMMUserID, Epoch: 1, TOTPHash: "fp"})
	req, _ := e.s.CreateSecretRequest(ctx, SecretRequest{MMUserID: testMMUserID, BotHash: tokenHash(tok1), Cluster: primaryID, Namespace: "web", Name: "db"})
	_ = e.s.SetMMPendingRequest(ctx, testMMUserID, tokenHash(tok1), req.ID)
	_, _, _ = e.s.CreateSecretTicket(ctx, SecretTicket{Username: "alice", UserID: "uid-alice", MMUserID: testMMUserID, Cluster: primaryID, Namespace: "web", Name: "db"})
	_ = e.s.SetMMPrivateConv(ctx, testMMUserID, tokenHash(tok1), primaryID, "conv-x")
	if pc, ok, err := e.s.GetMMPrivateConv(ctx, testMMUserID, tokenHash(tok1)); err != nil || !ok || pc.Conv != "conv-x" {
		t.Fatalf("GetMMPrivateConv: %+v %v %v", pc, ok, err)
	}
	if locked, err := e.s.LockMMWindow(ctx, "alice", testMMUserID); err != nil || !locked {
		t.Fatalf("LockMMWindow: %v %v", locked, err)
	}
	if locked, err := e.s.LockMMWindow(ctx, "alice", testMMUserID); err != nil || locked {
		t.Fatalf("LockMMWindow second time: %v %v", locked, err)
	}

	if _, ok, err := e.s.PairingByTG(ctx, 0); err != nil || ok {
		t.Fatalf("PairingByTG(0): %v %v", ok, err)
	}
	if _, ok, err := e.s.PairingByMM(ctx, ""); err != nil || ok {
		t.Fatalf("PairingByMM empty: %v %v", ok, err)
	}
	if (PairingStatus{}).AnyPairing() != nil {
		t.Fatal("AnyPairing on empty status != nil")
	}

	// Notices when the paired bot is unknown: with two chat servers and none on record nobody gets it, since the ID may be
	// another person's there; else a bot of the server that is on record sends it and is remembered.
	_ = e.s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		p := st.Pairings["alice"]
		p.MMBot = ""
		st.Pairings["alice"] = p
		return nil
	})
	if _, err := e.s.SendTestNotice(ctx, "alice", "uid-alice"); !errors.Is(err, ErrNoBotConfigured) || len(fm1.allPosts())+len(fm2.allPosts()) != 0 {
		t.Fatalf("a notice for an unknown server: %v", err)
	}
	_ = e.s.mutatePrivate(ctx, func(st *privateState, _ time.Time) error {
		p := st.Pairings["alice"]
		p.MMServer = fm2.URL
		st.Pairings["alice"] = p
		return nil
	})
	if _, err := e.s.SendTestNotice(ctx, "alice", "uid-alice"); err != nil {
		t.Fatalf("SendTestNotice through fm2: %v", err)
	}
	if len(fm2.allPosts()) != 1 {
		t.Fatalf("expected fallback post on fm2, got %d", len(fm2.allPosts()))
	}
	pNow, found, _ := e.s.PairingByMM(ctx, testMMUserID)
	if !found || pNow.MMBot != tokenHash(tok2) {
		t.Fatalf("expected MMBot updated to tok2, got %+v", pNow)
	}

	setFakeMMStatus(fm2, "/api/v4/posts", http.StatusInternalServerError, `{"message":"fail"}`)
	if _, err := e.s.SendTestNotice(ctx, "alice", "uid-alice"); err == nil {
		t.Fatal("expected SendTestNotice error when all MM bots fail")
	}
	setFakeMMStatus(fm2, "", 0, "")

	pOff, changed, err := e.s.SetSecurityNotices(ctx, "alice", "uid-alice", false)
	if err != nil || !changed || !pOff.MuteSecurity {
		t.Fatalf("SetSecurityNotices(false): %+v %v %v", pOff, changed, err)
	}
	if _, changed2, err := e.s.SetSecurityNotices(ctx, "alice", "uid-alice", false); err != nil || changed2 {
		t.Fatalf("SetSecurityNotices(false) unchanged: %v %v", changed2, err)
	}
	if _, _, err := e.s.SetSecurityNotices(ctx, "nobody", "uid-nobody", false); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("SetSecurityNotices unpaired: %v", err)
	}
	e.s.NotifyNoticesOff(pOff, AccountNotice{User: "alice", Kind: NoticeNoticesOff, At: e.clock.now()})
	e.s.NotifyUnpaired(pOff, AccountNotice{User: "alice", Kind: NoticeMattermostUnpaired, At: e.clock.now()})
	e.s.NotifyAccount("alice", AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: e.clock.now()})

	for _, k := range []NoticeKind{
		NoticeNewBrowserSignIn, NoticeNewBrowserRecoverySignIn, NoticePasswordChanged,
		NoticeTOTPAdded, NoticeTOTPReplaced, NoticeTOTPRemoved, NoticePasskeyAdded,
		NoticePasskeyRenamed, NoticePasskeyRemoved, NoticeRecoveryCodesRenewed,
		NoticeLockout, NoticeTelegramPaired, NoticeTelegramUnpaired,
		NoticeMattermostPaired, NoticeMattermostUnpaired, NoticeNoticesOff,
		NoticeAdminReset2FA, NoticeAdminResetPassword, NoticeAdminDisabled,
		NoticeAdminEnabled, NoticeAdminGroupsChanged, NoticeKind("unknown"),
	} {
		_, _ = noticeHeading(k)
	}

	if ns := e.s.NoticesStatus(ctx, false, nil); ns.Security || !ns.Available {
		t.Fatalf("NoticesStatus unpaired: %+v", ns)
	}
	_ = e.s.ClearMattermost(ctx, primaryID)
	_ = e.s.ClearMattermost(ctx, "prod")
	e.s.o.TokenFile = ""
	if ns := e.s.NoticesStatus(ctx, true, &pNow); ns.Available || ns.Reason == "" {
		t.Fatalf("NoticesStatus no bot: %+v", ns)
	}
	if _, err := e.s.SendTestNotice(ctx, "alice", "uid-alice"); !errors.Is(err, ErrNoBotConfigured) {
		t.Fatalf("SendTestNotice no bot: %v", err)
	}

	_ = e.s.SetMMPrivateConv(ctx, testMMUserID, tokenHash(tok1), primaryID, "c1")
	_ = e.s.SetMMPendingRequest(ctx, testMMUserID, tokenHash(tok1), "req1")
	_, _, _ = e.s.CreateSecretTicket(ctx, SecretTicket{Username: "alice", UserID: "uid-alice", MMUserID: testMMUserID, Cluster: primaryID, Namespace: "web", Name: "db"})
	if _, existed, err := e.s.UnpairMattermost(ctx, "alice"); err != nil || !existed {
		t.Fatalf("UnpairMattermost: %v %v", existed, err)
	}
	if _, existed, err := e.s.UnpairMattermost(ctx, "alice"); err != nil || existed {
		t.Fatalf("UnpairMattermost noop: %v %v", existed, err)
	}
	if _, existed, err := e.s.UnpairTelegram(ctx, "alice"); err != nil || existed {
		t.Fatalf("UnpairTelegram noop: %v %v", existed, err)
	}

	tc, _, _ := e.s.StartPairing(ctx, "alice", "uid-alice")
	_, _, _ = e.s.ClaimPairCode(ctx, tc, 555, "a_tg", "Alice")
	_, _ = e.s.ConfirmPairing(ctx, "alice", "uid-alice", 555)
	_, _, _ = e.s.CreateSecretTicket(ctx, SecretTicket{Username: "alice", UserID: "uid-alice", TGUserID: 555, Cluster: primaryID, Namespace: "web", Name: "db"})
	if _, existed, err := e.s.UnpairTelegram(ctx, "alice"); err != nil || !existed {
		t.Fatalf("UnpairTelegram single: %v %v", existed, err)
	}

	// Leader reconciles MM pollers on config change & removal.
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm2.URL, WSURL: fm2.wsURL(), ChannelID: testMMChanID, Token: tok2}, "root"); err != nil {
		t.Fatal(err)
	}
	stM := DefaultSettings()
	stM.Delivery = ChannelMattermost
	_, _ = e.s.PutSettings(ctx, primaryID, stM)
	e.s.Start()
	defer e.s.Close()
	waitFor(t, "MM poller started", func() bool {
		v, err := e.s.View(ctx, primaryID)
		return err == nil && v.Mattermost.State == MMStateOK
	})
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm2.URL, WSURL: fm2.wsURL(), ChannelID: testMMChanID}, "root"); err != nil {
		t.Fatal(err)
	}
	e.s.Kick()
	time.Sleep(40 * time.Millisecond)
	if err := e.s.ClearMattermost(ctx, primaryID); err != nil {
		t.Fatal(err)
	}
	e.s.Kick()
	time.Sleep(40 * time.Millisecond)
}

func TestMMMessengerAndFlushEdges(t *testing.T) {
	if got := HTMLToMarkdown("<>text<a href=\"\">empty</a><a href=\"https://example.com\"></a><span data-x='1'>hi</span>"); !strings.Contains(got, "hi") {
		t.Fatalf("HTMLToMarkdown edges: %q", got)
	}
	longWord := strings.Repeat("a", 500)
	chunks := splitMMMarkdown(longWord, 100)
	if len(chunks) < 5 {
		t.Fatalf("splitMMMarkdown long word: %d chunks", len(chunks))
	}
	ctx := t.Context()
	e, fm, _ := newMMEnv(t, nil)
	e.linkGroup(t)
	if err := e.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root"); err != nil {
		t.Fatal(err)
	}
	st := DefaultSettings()
	st.Delivery = ChannelBoth
	_, _ = e.s.PutSettings(ctx, primaryID, st)
	setFakeMMStatus(fm, "/api/v4/posts", http.StatusInternalServerError, `{"message":"fail"}`)
	if err := e.s.SendTest(ctx, primaryID); err == nil {
		t.Fatal("expected SendTest error when MM fails in both mode")
	}
	_ = mutate(ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime), func(rt *runtime) error {
		rt.Open = map[string]*Open{"k": {Kind: KindCrashLoop, Namespace: "a", Name: "p", FirstSeen: e.clock.now().Add(-time.Hour)}}
		return nil
	})
	e.s.flush(ctx, primaryID, st, groupID)
	rt, _ := read[runtime](ctx, e.s.o.Backend, clusterKey(primaryID, keyRuntime))
	if len(rt.Deliveries) < 2 || rt.Deliveries[len(rt.Deliveries)-1].Result != "failed" {
		t.Fatalf("partial delivery in both mode: %+v", rt.Deliveries)
	}

	// Store error paths in mm_bot.go, mm_state.go, notices.go & noticeLimiter pruning/eviction.
	ss := &scriptedStore{loadErr: errors.New("store down"), saveErr: errors.New("store down")}
	eFail := newEnv(t, func(o *Options) {
		o.Backend = ss
		o.TokenKey = mmTestKey()
		o.Auth = &fakeMMAuth{accounts: map[string]AccountInfo{"alice": {Username: "alice", ID: "u1", TOTPEnabled: true}}}
	})
	c2, _ := newMMClient(fm.URL, fm.wsURL(), testMMToken, fm.Client(), nil)
	mmM := &mmMessenger{c: c2, botUserID: testMMBotID, editInterval: time.Second}
	th := tokenHash(testMMToken)
	self := mmBotSelf{id: testMMBotID, name: "k9w_mm_bot"}
	p0 := mmPost{ID: "p0", ChannelID: testMMDMChan, UserID: testMMUserID, Message: "hi"}
	eFail.s.onMMChannelMessage(ctx, c2, mmM, th, self, p0, func() string { return "alice" }, "@k9w_mm_bot help", []string{primaryID})
	eFail.s.onMMDirectPair(ctx, c2, mmM, th, p0, func() string { return "alice" }, "CODE")
	eFail.s.onMMDirectLock(ctx, mmM, th, p0)
	eFail.s.onMMDirectUnpair(ctx, mmM, p0)
	eFail.s.onMMDirectSecret(ctx, mmM, th, p0, "web/db", []string{primaryID})
	eFail.s.onMMDirectOTP(ctx, c2, mmM, th, p0, "123456", []string{primaryID})
	eFail.s.onMMDirectQuestion(ctx, mmM, th, self, p0, func() string { return "alice" }, "hi", []string{primaryID})
	eFail.s.sendMMSecretLink(ctx, mmM, testMMDMChan, Pairing{MMUserID: testMMUserID}, AccountInfo{Username: "alice"}, SecretRequest{Cluster: primaryID}, "")
	_, _, _ = eFail.s.ValidateMMWindow(ctx, "alice", testMMUserID, "u1", 1, "fp")
	eFail.s.setMMBotStatus(ctx, th, testMMBotID, "bot", nil)
	_, _, _ = eFail.s.mmMessengerCtx(ctx, primaryID)
	_ = eFail.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID, Token: testMMToken}, "root")
	_ = eFail.s.SetMattermost(ctx, primaryID, MMConfigInput{APIURL: fm.URL, ChannelID: testMMChanID}, "root")
	_ = eFail.s.ClearMattermost(ctx, primaryID)
	_, _ = eFail.s.TestMattermost(ctx, primaryID, MMConfigInput{})
	_ = eFail.s.NoticesStatus(ctx, true, &Pairing{Username: "alice", MMUserID: testMMUserID})
	_, _ = eFail.s.SendTestNotice(ctx, "alice", "u1")
	eFail.s.savePairingMMBot(ctx, "alice", "u1", testMMUserID, "")
	eFail.s.savePairingBot(ctx, "alice", "u1", 1, "")
	_ = eFail.s.deliverMMNotice(ctx, Pairing{}, "hi", nil, false)
	_ = eFail.s.deliverMMNotice(ctx, Pairing{MMUserID: testMMUserID}, "hi", nil, false)
	eFail.s.NotifyAccount("", AccountNotice{})
	eFail.s.NotifyUnpaired(Pairing{Username: "alice", MMUserID: testMMUserID}, AccountNotice{})
	eFail.s.NotifyNoticesOff(Pairing{}, AccountNotice{})

	// No TokenKey branches in NoticesStatus & SendTestNotice.
	eNoKey := newEnv(t, func(o *Options) { o.TokenKey = nil })
	_ = eNoKey.s.NoticesStatus(ctx, false, nil)
	_, _ = eNoKey.s.SendTestNotice(ctx, "alice", "u1")

	// noticeLimiter pruneLocked, latest, and eviction at maxNoticeLimitUsers.
	lim := newNoticeLimiter()
	now := time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)
	for i := 0; i < maxNoticeLimitUsers; i++ {
		k := "u-" + string(rune('0'+i%10)) + "-" + randomText(4)
		lim.users[k] = &userNoticeRate{
			sent:        []time.Time{now.Add(-time.Duration(i) * time.Second)},
			off:         []time.Time{now.Add(-2 * time.Second)},
			lastLockout: now.Add(-3 * time.Second),
			lastSummary: now.Add(-1 * time.Second),
		}
	}
	lim.allow("new-user-evict", NoticePasswordChanged, now, false)
	// Also test pruneLocked removing expired entries.
	lim.pruneLocked(now.Add(2 * time.Hour))
}
