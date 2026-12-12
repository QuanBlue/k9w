package alerts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/store"
)

type noticeSent struct {
	Token          string
	Chat           int64
	Text           string
	ParseMode      string
	DisablePreview bool
	HasButtons     bool
}

type noticeTGStub struct {
	*httptest.Server
	mu      sync.Mutex
	sent    []noticeSent
	sentCh  chan noticeSent
	failBot map[string]struct {
		code int
		desc string
	}
	blockCh chan struct{}
	inCall  chan struct{}
}

func newNoticeTGStub(t *testing.T) *noticeTGStub {
	t.Helper()
	st := &noticeTGStub{
		sentCh: make(chan noticeSent, 256),
		failBot: map[string]struct {
			code int
			desc string
		}{},
	}
	st.Server = httptest.NewServer(http.HandlerFunc(st.serve))
	t.Cleanup(st.Close)
	return st
}

func (st *noticeTGStub) serve(w http.ResponseWriter, r *http.Request) {
	rest, ok := strings.CutPrefix(r.URL.Path, "/bot")
	tok, method, cut := strings.Cut(rest, "/")
	if !ok || !cut || (tok != testToken && tok != testToken2) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
		return
	}
	if method != "sendMessage" {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": true})
		return
	}
	st.mu.Lock()
	block := st.blockCh
	inCall := st.inCall
	st.mu.Unlock()
	if inCall != nil {
		select {
		case inCall <- struct{}{}:
		default:
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-r.Context().Done():
			return
		}
	}
	var p struct {
		Chat           int64  `json:"chat_id"`
		Text           string `json:"text"`
		ParseMode      string `json:"parse_mode"`
		DisablePreview bool   `json:"disable_web_page_preview"`
		Markup         any    `json:"reply_markup"`
	}
	_ = json.NewDecoder(r.Body).Decode(&p)

	st.mu.Lock()
	f, shouldFail := st.failBot[tok]
	st.mu.Unlock()
	if shouldFail {
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": f.code, "description": f.desc})
		return
	}
	rec := noticeSent{
		Token:          tok,
		Chat:           p.Chat,
		Text:           p.Text,
		ParseMode:      p.ParseMode,
		DisablePreview: p.DisablePreview,
		HasButtons:     p.Markup != nil,
	}
	st.mu.Lock()
	st.sent = append(st.sent, rec)
	st.mu.Unlock()
	select {
	case st.sentCh <- rec:
	default:
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": 1, "chat": map[string]any{"id": p.Chat}}})
}

func (st *noticeTGStub) setFail(tok string, code int, desc string) {
	st.mu.Lock()
	defer st.mu.Unlock()
	if code == 0 {
		delete(st.failBot, tok)
		return
	}
	st.failBot[tok] = struct {
		code int
		desc string
	}{code: code, desc: desc}
}

func (st *noticeTGStub) messages() []noticeSent {
	st.mu.Lock()
	defer st.mu.Unlock()
	return append([]noticeSent(nil), st.sent...)
}

func (st *noticeTGStub) waitOne(t *testing.T) noticeSent {
	t.Helper()
	select {
	case m := <-st.sentCh:
		return m
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for security notice")
		return noticeSent{}
	}
}

type noticeFakeAuth struct {
	mu       sync.Mutex
	accounts map[string]AccountInfo
	disabled map[string]bool
}

func (a *noticeFakeAuth) Account(_ context.Context, username string) (AccountInfo, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	acct, ok := a.accounts[username]
	if !ok || a.disabled[username] {
		return AccountInfo{}, ErrAccountInactive
	}
	return acct, nil
}

func (a *noticeFakeAuth) VerifyTOTP(context.Context, string, string) (AccountInfo, error) {
	return AccountInfo{}, ErrInvalidOTP
}

func (a *noticeFakeAuth) AccountID(_ context.Context, username string) (string, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	acct, ok := a.accounts[username]
	if !ok {
		return "", false, nil
	}
	return acct.ID, true, nil
}

func newNoticeTestEnv(t *testing.T, optsFn func(*Options)) (*Service, *noticeTGStub, *noticeFakeAuth, *clock, *syncBuffer) {
	t.Helper()
	tg := newNoticeTGStub(t)
	clk := &clock{t: time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC)}
	logs := &syncBuffer{}
	auth := &noticeFakeAuth{
		accounts: map[string]AccountInfo{
			"alice": {Username: "alice", ID: "uid-alice-1", Groups: []string{"k9w:viewer"}, TOTPEnabled: true},
			"bob":   {Username: "bob", ID: "uid-bob-1", Groups: []string{"k9w:viewer"}, TOTPEnabled: true},
		},
		disabled: map[string]bool{},
	}
	key := make([]byte, store.KeySize)
	for i := range key {
		key[i] = byte(i + 1)
	}
	o := Options{
		Backend: store.NewMemoryBackend(),
		// Deliberately OFF: notices must NOT depend on any cluster's alerts switch!
		Enabled:  false,
		TokenKey: key,
		APIBase:  tg.URL,
		Auth:     auth,
		Clusters: func() []ClusterInfo {
			return []ClusterInfo{
				{ID: clusters.DefaultID, DisplayName: "Primary", Primary: true},
				{ID: "prod", DisplayName: "Prod"},
			}
		},
		Now:    clk.now,
		Logger: slog.New(slog.NewTextHandler(logs, nil)),
	}
	if optsFn != nil {
		optsFn(&o)
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return s, tg, auth, clk, logs
}

func pairAccountOnBot(t *testing.T, s *Service, username, userID string, tgID int64, botHash string) Pairing {
	t.Helper()
	ctx := t.Context()
	code, _, err := s.StartPairing(ctx, username, userID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.ClaimPairCodeWithBot(ctx, code, tgID, username+"_tg", username, botHash); err != nil {
		t.Fatal(err)
	}
	p, err := s.ConfirmPairing(ctx, username, userID, tgID)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func TestNoticesRightPersonRightBotAndAlertsSwitchIndependent(t *testing.T) {
	ctx := t.Context()
	s, tg, _, clk, logs := newNoticeTestEnv(t, nil)
	// Configure two bots (cluster alerts switches stay OFF for both clusters!).
	if err := s.SetToken(ctx, clusters.DefaultID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetToken(ctx, "prod", testToken2, "root"); err != nil {
		t.Fatal(err)
	}
	// Link a cluster alert group too: security notices must NEVER go to groupID.
	code, _, _ := s.LinkCode(ctx, clusters.DefaultID)
	_, _ = s.useCode(ctx, clusters.DefaultID, code, tgChat{ID: groupID, Type: "supergroup", Title: "Ops"}, "7", true)

	// Pair alice via bot2 and bob via bot1.
	pAlice := pairAccountOnBot(t, s, "alice", "uid-alice-1", 700, tokenHash(testToken2))
	if pAlice.Bot != tokenHash(testToken2) || pAlice.MuteSecurity {
		t.Fatalf("unexpected alice pairing: %+v", pAlice)
	}
	pairAccountOnBot(t, s, "bob", "uid-bob-1", 800, tokenHash(testToken))

	// Both clusters have alerts OFF, yet NoticesStatus says available=true!
	ns := s.NoticesStatus(ctx, true, &pAlice)
	if !ns.Security || !ns.Available || ns.Reason != "" {
		t.Fatalf("unexpected NoticesStatus: %+v", ns)
	}

	s.Start()
	defer s.Close()

	s.NotifyAccount("alice", AccountNotice{
		Kind:    NoticeNewBrowserSignIn,
		At:      clk.now(),
		IP:      "203.0.113.10",
		Browser: "Chrome on Linux",
	})
	m := tg.waitOne(t)
	if m.Token != testToken2 || m.Chat != 700 {
		t.Fatalf("wrong bot/chat: token=%q chat=%d", m.Token, m.Chat)
	}
	if m.ParseMode != "HTML" || !m.DisablePreview || m.HasButtons {
		t.Fatalf("unexpected send options: %+v", m)
	}
	for _, want := range []string{
		"🔐 <b>Sign-in from a new browser</b>",
		"<b>Account:</b> <code>alice</code>",
		"<b>When:</b> 1 Jul 2026, 12:00 UTC",
		"<b>IP:</b> <code>203.0.113.10</code>",
		"<b>Browser:</b> Chrome on Linux",
		"Not you? Open k9w &gt; Profile &gt; Security",
	} {
		if !strings.Contains(m.Text, want) {
			t.Fatalf("notice missing %q:\n%s", want, m.Text)
		}
	}
	if strings.Contains(m.Text, "<code>1 Jul") || strings.Contains(m.Text, "<code>Chrome on Linux</code>") {
		t.Fatalf("time and browser should not be wrapped in <code>:\n%s", m.Text)
	}
	if strings.Contains(m.Text, "http://") || strings.Contains(m.Text, "https://") {
		t.Fatalf("notice must contain no sign-in link:\n%s", m.Text)
	}

	// Verify bob's notice uses bot1 and chat 800, never groupID.
	s.NotifyAccount("bob", AccountNotice{Kind: NoticePasswordChanged, At: clk.now(), IP: "198.51.100.5"})
	m2 := tg.waitOne(t)
	if m2.Token != testToken || m2.Chat != 800 {
		t.Fatalf("wrong bob bot/chat: %+v", m2)
	}
	for _, sent := range tg.messages() {
		if sent.Chat == groupID || sent.Chat <= 0 {
			t.Fatalf("security notice leaked to non-private chat: %+v", sent)
		}
	}
	// Never log bot tokens.
	if strings.Contains(logs.String(), testToken) || strings.Contains(logs.String(), testToken2) {
		t.Fatalf("logs leaked bot token: %s", logs.String())
	}
}

func TestNoticesOldPairingJSONRoundTripAndBotDiscovery(t *testing.T) {
	ctx := t.Context()
	// 1. Old Pairing JSON without "bot" or "muteSecurity" round-trips cleanly.
	oldJSON := `{"username":"alice","userId":"uid-alice-1","tgUserId":700,"tgUsername":"alice_tg","tgName":"Alice","pairedAt":"2026-07-01T12:00:00Z"}`
	var p Pairing
	if err := json.Unmarshal([]byte(oldJSON), &p); err != nil {
		t.Fatalf("unmarshal old Pairing: %v", err)
	}
	if p.Bot != "" || p.MuteSecurity {
		t.Fatalf("old Pairing defaults wrong: %+v", p)
	}
	roundTrip, err := json.Marshal(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(roundTrip), `"bot"`) || strings.Contains(string(roundTrip), `"muteSecurity"`) {
		t.Fatalf("zero Bot/MuteSecurity should be omitted: %s", roundTrip)
	}

	// 2. Old stored pairing without Bot tries configured bots in turn and stores the delivering bot.
	s, tg, _, clk, _ := newNoticeTestEnv(t, nil)
	if err := s.SetToken(ctx, clusters.DefaultID, testToken, "root"); err != nil {
		t.Fatal(err)
	}
	if err := s.SetToken(ctx, "prod", testToken2, "root"); err != nil {
		t.Fatal(err)
	}
	// Store legacy pairing with Bot == "" using ClaimPairCode (no bot hash).
	code, _, _ := s.StartPairing(ctx, "alice", "uid-alice-1")
	_, _, _ = s.ClaimPairCode(ctx, code, 700, "alice_tg", "Alice")
	paired, err := s.ConfirmPairing(ctx, "alice", "uid-alice-1", 700)
	if err != nil || paired.Bot != "" {
		t.Fatalf("expected legacy empty Bot, got %+v err=%v", paired, err)
	}

	// Bot 1 rejects (user never started chat with bot 1); Bot 2 succeeds!
	tg.setFail(testToken, http.StatusForbidden, "Forbidden: bot can't initiate conversation with a user")

	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: clk.now()}})
	msgs := tg.messages()
	if len(msgs) != 1 || msgs[0].Token != testToken2 || msgs[0].Chat != 700 {
		t.Fatalf("expected delivery via bot2, got %+v", msgs)
	}
	// Pairing.Bot must now be persisted as tokenHash(testToken2)!
	st, err := s.GetPairingStatus(ctx, "alice", "uid-alice-1")
	if err != nil || st.Pairing == nil || st.Pairing.Bot != tokenHash(testToken2) {
		t.Fatalf("expected persisted Bot=%q, got %+v err=%v", tokenHash(testToken2), st.Pairing, err)
	}

	// Even if bot 1 starts succeeding later, future notices go directly to bot 2!
	tg.setFail(testToken, 0, "")
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticeRecoveryCodesRenewed, At: clk.now()}})
	msgs = tg.messages()
	if len(msgs) != 2 || msgs[1].Token != testToken2 {
		t.Fatalf("expected second notice on stored bot2, got %+v", msgs)
	}
}

func TestNoticesBlockedBot403AndTokenScrubbed(t *testing.T) {
	ctx := t.Context()
	s, tg, _, clk, logs := newNoticeTestEnv(t, nil)
	_ = s.SetToken(ctx, clusters.DefaultID, testToken, "root")
	_ = s.SetToken(ctx, "prod", testToken2, "root")
	pairAccountOnBot(t, s, "alice", "uid-alice-1", 700, tokenHash(testToken))

	// User blocked bot1 (403); notice fails cleanly without touching bot2 and without leaking token.
	tg.setFail(testToken, http.StatusForbidden, "Forbidden: bot was blocked by the user "+testToken)
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticeNewBrowserSignIn, At: clk.now()}})
	if got := tg.messages(); len(got) != 0 {
		t.Fatalf("blocked bot should not fall back to another configured bot: %+v", got)
	}
	logStr := logs.String()
	if !strings.Contains(logStr, "403") {
		t.Fatalf("expected 403 warning logged, got: %s", logStr)
	}
	if strings.Contains(logStr, testToken) || strings.Contains(logStr, "SECRET-token-value") {
		t.Fatalf("logs leaked bot token: %s", logStr)
	}
}

func TestNoticesQueueFullDropsWithoutBlockingAndCleanShutdown(t *testing.T) {
	ctx := t.Context()
	s, _, _, clk, logs := newNoticeTestEnv(t, nil)
	_ = s.SetToken(ctx, clusters.DefaultID, testToken, "root")
	pairAccountOnBot(t, s, "alice", "uid-alice-1", 700, tokenHash(testToken))

	// Worker NOT started: filling beyond noticeQueueSize must NEVER block and must log a drop warning.
	for i := range noticeQueueSize + 10 {
		s.NotifyAccount(fmt.Sprintf("user-%d", i), AccountNotice{Kind: NoticePasswordChanged, At: clk.now()})
	}
	if !strings.Contains(logs.String(), "queue full") {
		t.Fatalf("expected queue full warning in logs, got: %s", logs.String())
	}

	// Clean shutdown while Telegram is hung on a sendMessage call.
	s2, tg2, _, clk2, _ := newNoticeTestEnv(t, nil)
	_ = s2.SetToken(ctx, clusters.DefaultID, testToken, "root")
	pairAccountOnBot(t, s2, "alice", "uid-alice-1", 700, tokenHash(testToken))
	tg2.blockCh = make(chan struct{})
	tg2.inCall = make(chan struct{}, 1)
	s2.Start()
	s2.NotifyAccount("alice", AccountNotice{Kind: NoticePasswordChanged, At: clk2.now()})
	select {
	case <-tg2.inCall:
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not reach Telegram sendMessage")
	}
	done := make(chan struct{})
	go func() {
		s2.Close()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		close(tg2.blockCh)
		t.Fatal("Close() hung while Telegram call was blocked")
	}
	close(tg2.blockCh)
}

func TestNoticesRateLimitsAndSummary(t *testing.T) {
	ctx := t.Context()
	s, tg, _, clk, _ := newNoticeTestEnv(t, nil)
	_ = s.SetToken(ctx, clusters.DefaultID, testToken, "root")
	pairAccountOnBot(t, s, "alice", "uid-alice-1", 700, tokenHash(testToken))

	// 1. Lockout cooldown: max 1 lockout notice per 15 min per account.
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticeLockout, At: clk.now(), IP: "198.51.100.1"}})
	clk.add(5 * time.Minute)
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticeLockout, At: clk.now(), IP: "198.51.100.2"}})
	clk.add(9 * time.Minute)
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticeLockout, At: clk.now(), IP: "198.51.100.3"}})
	if got := len(tg.messages()); got != 1 {
		t.Fatalf("expected 1 lockout notice within 15m, got %d", got)
	}
	// After 15 minutes have elapsed, another lockout notice IS sent.
	clk.add(2 * time.Minute)
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticeLockout, At: clk.now(), IP: "198.51.100.4"}})
	if got := len(tg.messages()); got != 2 {
		t.Fatalf("expected 2nd lockout notice after 15m, got %d", got)
	}

	// 2. Hourly limit: 20 notices/hour total (we already sent 2 in this hour -> 18 more allowed),
	// then 21st triggers ONE summarising message, then 22..25 are dropped!
	for i := range 18 {
		clk.add(time.Second)
		s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasskeyRenamed, At: clk.now(), IP: "198.51.100.10"}})
		if got := len(tg.messages()); got != 2+i+1 {
			t.Fatalf("notice %d not sent: total=%d", i+3, got)
		}
	}
	// 21st notice -> ONE summarising message!
	clk.add(time.Second)
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: clk.now()}})
	msgs := tg.messages()
	if len(msgs) != 21 || !strings.Contains(msgs[20].Text, "Multiple security events") || !strings.Contains(msgs[20].Text, "20") {
		t.Fatalf("expected summarising message at #21, got len=%d last=%q", len(msgs), msgs[len(msgs)-1].Text)
	}
	// 22nd..25th -> all dropped!
	for range 4 {
		clk.add(time.Second)
		s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: clk.now()}})
	}
	if got := len(tg.messages()); got != 21 {
		t.Fatalf("notices past summary should be dropped: got %d", got)
	}

	// After 1 hour passes on the fake clock, notices flow again.
	clk.add(time.Hour + time.Minute)
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: clk.now()}})
	if got := len(tg.messages()); got != 22 || !strings.Contains(tg.messages()[21].Text, "Password changed") {
		t.Fatalf("expected normal notice after 1 hour: len=%d", got)
	}
}

func TestNoticesEscapingAndAdminRedaction(t *testing.T) {
	at := time.Date(2026, 7, 1, 12, 34, 56, 0, time.UTC)

	// Hostile browser and username with HTML tags, quotes, ampersands, newlines.
	msg := formatAccountNotice(AccountNotice{
		User:    `alice<b>&"x"</b>`,
		Kind:    NoticeNewBrowserSignIn,
		At:      at,
		IP:      `203.0.113.1<script>`,
		Browser: "<script>alert(1)</script> & <b>Evil</b>\nInjected: line",
	}, time.UTC, "", "")
	for _, forbidden := range []string{"<script>", "<b>Evil</b>", "<b>&", "\nInjected:"} {
		if strings.Contains(msg, forbidden) {
			t.Fatalf("unescaped hostile text %q in:\n%s", forbidden, msg)
		}
	}
	for _, want := range []string{"&lt;script&gt;alert(1)&lt;/script&gt; &amp; &lt;b&gt;Evil&lt;/b&gt; Injected: line", "alice&lt;b&gt;&amp;&#34;x&#34;&lt;/b&gt;"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("missing escaped text %q in:\n%s", want, msg)
		}
	}

	// Admin action (D5): shows admin name (escaped), NEVER leaks IP or Browser even if passed.
	adminMsg := formatAccountNotice(AccountNotice{
		User:    "alice",
		Kind:    NoticeAdminReset2FA,
		At:      at,
		Actor:   `root<img src=x>`,
		IP:      "198.51.100.99",
		Browser: "SecretAdminBrowser",
	}, time.UTC, "", "")
	if !strings.Contains(adminMsg, "root&lt;img src=x&gt;") {
		t.Fatalf("missing escaped admin actor:\n%s", adminMsg)
	}
	for _, leaked := range []string{"198.51.100.99", "SecretAdminBrowser", "IP:", "Browser:"} {
		if strings.Contains(adminMsg, leaked) {
			t.Fatalf("admin notice leaked %q:\n%s", leaked, adminMsg)
		}
	}
}

func TestNoticesRecreatedAccountDisabledAndNoTOTP(t *testing.T) {
	ctx := t.Context()
	s, tg, auth, clk, _ := newNoticeTestEnv(t, nil)
	_ = s.SetToken(ctx, clusters.DefaultID, testToken, "root")
	pairAccountOnBot(t, s, "alice", "uid-alice-1", 700, tokenHash(testToken))

	// 1. Removing TOTP must NOT stop notices.
	auth.mu.Lock()
	a := auth.accounts["alice"]
	a.TOTPEnabled = false
	auth.accounts["alice"] = a
	auth.mu.Unlock()
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticeTOTPRemoved, At: clk.now()}})
	if got := len(tg.messages()); got != 1 {
		t.Fatalf("removing TOTP must not stop notices, got %d", got)
	}

	// 2. Disabling account must still deliver the "disabled by administrator" notice.
	auth.mu.Lock()
	auth.disabled["alice"] = true
	auth.mu.Unlock()
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticeAdminDisabled, Actor: "root", At: clk.now()}})
	if got := len(tg.messages()); got != 2 {
		t.Fatalf("disabled account should still receive disabled notice, got %d", got)
	}

	// 3. Recreated account with new ID must NEVER send notices to predecessor's pairing.
	auth.mu.Lock()
	auth.disabled["alice"] = false
	auth.accounts["alice"] = AccountInfo{Username: "alice", ID: "uid-alice-2", Groups: []string{"k9w:viewer"}, TOTPEnabled: true}
	auth.mu.Unlock()
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: clk.now()}})
	if got := len(tg.messages()); got != 2 {
		t.Fatalf("recreated account leaked notice to predecessor's Telegram! got %d", got)
	}
	if _, _, err := s.SetSecurityNotices(ctx, "alice", "uid-alice-2", false); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("SetSecurityNotices on recreated account = %v, want ErrNotPaired", err)
	}
	if _, err := s.SendTestNotice(ctx, "alice", "uid-alice-2"); !errors.Is(err, ErrNotPaired) {
		t.Fatalf("SendTestNotice on recreated account = %v, want ErrNotPaired", err)
	}
}

func TestNoticesNoBotConfiguredAndNegativeChatGuard(t *testing.T) {
	ctx := t.Context()
	s, tg, _, clk, _ := newNoticeTestEnv(t, nil)
	p := pairAccountOnBot(t, s, "alice", "uid-alice-1", 700, "")

	// No bot token configured -> NoticesStatus says unavailable with reason, SendTestNotice returns ErrNoBotConfigured.
	ns := s.NoticesStatus(ctx, true, &p)
	if ns.Available || !ns.Security || ns.Reason == "" {
		t.Fatalf("unexpected NoticesStatus without bot: %+v", ns)
	}
	if _, err := s.SendTestNotice(ctx, "alice", "uid-alice-1"); !errors.Is(err, ErrNoBotConfigured) {
		t.Fatalf("SendTestNotice without bot = %v, want ErrNoBotConfigured", err)
	}

	// Negative chat ID (group) must ALWAYS be refused by processNotice/deliverNotice.
	_ = s.SetToken(ctx, clusters.DefaultID, testToken, "root")
	badPair := p
	badPair.TGUserID = groupID
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: clk.now()}, pairing: &badPair})
	if len(tg.messages()) != 0 {
		t.Fatalf("group chat ID received a security notice: %+v", tg.messages())
	}
}

// One account that fills its share of the queue, or keeps turning its notices
// off, takes nothing from the others.
func TestNoticesOneAccountCannotStarveOthers(t *testing.T) {
	ctx := t.Context()
	s, tg, _, clk, _ := newNoticeTestEnv(t, nil)
	_ = s.SetToken(ctx, clusters.DefaultID, testToken, "root")
	p := pairAccountOnBot(t, s, "alice", "uid-alice-1", 700, tokenHash(testToken))

	// The worker is not running: alice gets her share, and bob still fits.
	for range noticeQueueSize * 2 {
		s.NotifyNoticesOff(p, AccountNotice{At: clk.now()})
	}
	if got := len(s.notices.ch); got != noticeQueuePerUser {
		t.Fatalf("alice holds %d places, want %d", got, noticeQueuePerUser)
	}
	s.NotifyAccount("bob", AccountNotice{Kind: NoticePasswordChanged, At: clk.now()})
	if got := len(s.notices.ch); got != noticeQueuePerUser+1 {
		t.Fatalf("bob's notice was dropped: %d queued", got)
	}
	for range noticeQueuePerUser + 1 {
		job := <-s.notices.ch
		s.notices.took(job.notice.User)
		s.processNotice(ctx, job)
	}
	if len(s.notices.queued) != 0 {
		t.Fatalf("places not given back: %v", s.notices.queued)
	}
	// "Turned off" has a cap of its own, and leaves the hourly one alone.
	if got := len(tg.messages()); got != noticeMaxOffPerHour {
		t.Fatalf("%d messages, want %d", got, noticeMaxOffPerHour)
	}
	s.processNotice(ctx, noticeJob{notice: AccountNotice{User: "alice", Kind: NoticePasswordChanged, At: clk.now()}})
	if got := len(tg.messages()); got != noticeMaxOffPerHour+1 {
		t.Fatalf("a normal notice was stopped: %d messages", got)
	}
}

func TestNoticesTimezoneAndLinks(t *testing.T) {
	ctx := t.Context()
	tzByUser := map[string]string{
		"alice": "Asia/Ho_Chi_Minh",
		"bob":   "America/New_York",
	}
	s, tg, _, clk, _ := newNoticeTestEnv(t, func(o *Options) {
		o.PublicURL = "https://k9w.example.com/"
		o.UserTimezone = func(_ context.Context, user string) string {
			return tzByUser[user]
		}
	})
	clk.t = time.Date(2026, 12, 12, 3, 47, 24, 0, time.UTC)
	_ = s.SetToken(ctx, clusters.DefaultID, testToken, "root")
	pAlice := pairAccountOnBot(t, s, "alice", "uid-alice-1", 700, tokenHash(testToken))
	pairAccountOnBot(t, s, "bob", "uid-bob-1", 800, tokenHash(testToken))

	// 1. Unpair notice in Asia/Ho_Chi_Minh (+07 -> UTC+07), copyable identifiers in <code>, linked "Not you?".
	s.processNotice(ctx, noticeJob{
		notice:  AccountNotice{User: "alice", Kind: NoticeTelegramUnpaired, At: clk.now(), IP: "172.22.1.1", Browser: "Chrome on Windows"},
		pairing: &pAlice,
	})
	m := tg.messages()[0]
	wantUnpair := strings.Join([]string{
		"🔓 <b>Telegram account unpaired</b>",
		"",
		"<b>Account:</b> <code>alice</code>",
		"<b>When:</b> 12 Dec 2026, 10:47 UTC+07",
		"<b>IP:</b> <code>172.22.1.1</code>",
		"<b>Browser:</b> Chrome on Windows",
		"",
		`Not you? <a href="https://k9w.example.com/ns/_/k9w-profile/security">Open k9w &gt; Profile &gt; Security</a>`,
	}, "\n")
	if m.Text != wantUnpair || m.HasButtons {
		t.Fatalf("unpair notice mismatch (HasButtons=%v):\n--- got ---\n%s\n--- want ---\n%s", m.HasButtons, m.Text, wantUnpair)
	}

	// 2. NoticeNoticesOff links both Profile > Telegram and Profile > Security, using bob's America/New_York zone.
	s.processNotice(ctx, noticeJob{
		notice:      AccountNotice{User: "bob", Kind: NoticeNoticesOff, At: clk.now(), IP: "198.51.100.7", Browser: "Firefox on Linux"},
		bypassMute:  true,
		bypassLimit: true,
	})
	mOff := tg.messages()[1]
	for _, want := range []string{
		"<b>When:</b> 11 Dec 2026, 22:47 EST",
		`<a href="https://k9w.example.com/ns/_/k9w-profile/telegram">k9w &gt; Profile &gt; Telegram</a>`,
		`Not you? <a href="https://k9w.example.com/ns/_/k9w-profile/security">Open k9w &gt; Profile &gt; Security</a>`,
	} {
		if !strings.Contains(mOff.Text, want) {
			t.Fatalf("notices-off missing %q:\n%s", want, mOff.Text)
		}
	}

	// 3. Test notice uses account's timezone too.
	if _, err := s.SendTestNotice(ctx, "alice", "uid-alice-1"); err != nil {
		t.Fatalf("SendTestNotice: %v", err)
	}
	mTest := tg.messages()[2]
	if !strings.Contains(mTest.Text, "<b>Account:</b> <code>alice</code>") || !strings.Contains(mTest.Text, "<b>When:</b> 12 Dec 2026, 10:47 UTC+07") {
		t.Fatalf("test notice: %s", mTest.Text)
	}

	// 4. Fallback to UTC for "browser", "local", empty, invalid timezone, and nil location.
	for _, badTZ := range []string{"", "browser", "Local", "Not/A_Zone"} {
		tzByUser["alice"] = badTZ
		if loc := s.noticeLocation(ctx, "alice"); loc != time.UTC {
			t.Errorf("noticeLocation(%q) = %v, want UTC", badTZ, loc)
		}
	}
	if got := formatNoticeTime(clk.now(), nil); got != "12 Dec 2026, 03:47 UTC" {
		t.Fatalf("formatNoticeTime(nil) = %q", got)
	}

	// 5. Summary notice links to Profile > Security when PublicURL is set (including localhost/IP hosts).
	sum := formatSummaryNotice("alice", clk.now(), time.UTC, "http://127.0.0.1:8080/ns/_/k9w-profile/security")
	if !strings.Contains(sum, `Not you? <a href="http://127.0.0.1:8080/ns/_/k9w-profile/security">Open k9w &gt; Profile &gt; Security</a>`) {
		t.Fatalf("summary notice missing link:\n%s", sum)
	}
}
