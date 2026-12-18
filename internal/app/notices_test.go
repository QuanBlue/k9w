package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
)

type appNoticeMsg struct {
	Token      string
	Chat       int64
	Text       string
	ParseMode  string
	HasButtons bool
}

type appNoticeTG struct {
	*httptest.Server
	mu   sync.Mutex
	sent []appNoticeMsg
	ch   chan appNoticeMsg
	fail map[string]struct {
		code int
		desc string
	}
	blockCh chan struct{}
}

func newAppNoticeTG(t *testing.T) *appNoticeTG {
	t.Helper()
	s := &appNoticeTG{
		ch: make(chan appNoticeMsg, 256),
		fail: map[string]struct {
			code int
			desc string
		}{},
	}
	s.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, "/bot")
		tok, method, cut := strings.Cut(rest, "/")
		if !ok || !cut || (tok != botToken && tok != botToken2) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"ok":false,"error_code":401,"description":"Unauthorized"}`))
			return
		}
		if method != "sendMessage" {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"id": 42, "is_bot": true, "username": "k9w_bot"}})
			return
		}
		s.mu.Lock()
		block := s.blockCh
		f, shouldFail := s.fail[tok]
		s.mu.Unlock()
		if block != nil {
			select {
			case <-block:
			case <-r.Context().Done():
				return
			}
		}
		var p struct {
			Chat      int64  `json:"chat_id"`
			Text      string `json:"text"`
			ParseMode string `json:"parse_mode"`
			Markup    any    `json:"reply_markup"`
		}
		_ = json.NewDecoder(r.Body).Decode(&p)
		if shouldFail {
			_ = json.NewEncoder(w).Encode(map[string]any{"ok": false, "error_code": f.code, "description": f.desc})
			return
		}
		msg := appNoticeMsg{Token: tok, Chat: p.Chat, Text: p.Text, ParseMode: p.ParseMode, HasButtons: p.Markup != nil}
		s.mu.Lock()
		s.sent = append(s.sent, msg)
		msgID := len(s.sent)
		s.mu.Unlock()
		select {
		case s.ch <- msg:
		default:
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": map[string]any{"message_id": msgID}})
	}))
	t.Cleanup(s.Close)
	return s
}

func (s *appNoticeTG) waitNotice(t *testing.T, match func(appNoticeMsg) bool) appNoticeMsg {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		select {
		case m := <-s.ch:
			if match(m) {
				return m
			}
		case <-deadline:
			s.mu.Lock()
			defer s.mu.Unlock()
			t.Fatalf("timed out waiting for notice; received so far: %+v", s.sent)
			return appNoticeMsg{}
		}
	}
}

func (s *appNoticeTG) setFail(tok string, code int, desc string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if code == 0 {
		delete(s.fail, tok)
		return
	}
	s.fail[tok] = struct {
		code int
		desc string
	}{code: code, desc: desc}
}

func (s *appNoticeTG) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sent)
}

func extractDeviceCookie(r resp) string {
	for _, h := range r.header.Values("Set-Cookie") {
		part, _, _ := strings.Cut(h, ";")
		if strings.HasPrefix(part, "__Host-k9w-device=") || strings.HasPrefix(part, "k9w-device=") {
			return part
		}
	}
	return ""
}

func doWithHeaders(t *testing.T, c *client, method, path, body string, hdrs map[string]string) resp {
	t.Helper()
	pairs := make([]string, 0, len(hdrs)*2)
	for k, v := range hdrs {
		pairs = append(pairs, k, v)
	}
	return c.do(method, path, body, pairs...)
}

func pairUserForNotices(t *testing.T, e *env, c *client, secret string, tgID int64, botHash string) {
	t.Helper()
	e.clock.Advance(35 * time.Second)
	expect(t, c.post("/api/auth/stepup", `{"code":"`+e.code(secret)+`"}`), http.StatusOK, "")
	expect(t, c.me(), http.StatusOK, "")
	cr := c.post("/api/auth/telegram/code", `{}`)
	expect(t, cr, http.StatusOK, "")
	code := cr.json()["code"].(string)
	if _, _, err := e.app.alerts.ClaimPairCodeWithBot(t.Context(), code, tgID, "tg_"+jsonNum(tgID), "User", botHash); err != nil {
		t.Fatal(err)
	}
	expect(t, c.post("/api/auth/telegram/confirm", `{"tgUserId":`+jsonNum(tgID)+`}`), http.StatusOK, "")
}

func TestAccountSecurityNoticesAllEventKindsAndRedaction(t *testing.T) {
	tg := newAppNoticeTG(t)
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.TelegramAPI = tg.URL
		d.AlertsTick = 20 * time.Millisecond
	}, "--trusted-proxies=127.0.0.0/8")

	root := adminClient(t, e)
	e.addUser("alice", "k9w:viewer")
	alice := e.client()
	aliceSecret, aliceCodes := alice.enroll("alice")

	// Set bot token on primary cluster, leaving cluster alerts switch OFF!
	e.clock.Advance(35 * time.Second)
	expect(t, root.post("/api/auth/stepup", `{"code":"`+e.code(root.totp)+`"}`), http.StatusOK, "")
	expect(t, root.me(), http.StatusOK, "")
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`), http.StatusOK, "")
	if on, err := e.app.alerts.Enabled(t.Context(), clusters.DefaultID); err != nil || on {
		t.Fatalf("expected cluster alerts OFF, got on=%v err=%v", on, err)
	}

	// 1. Pairing: step=code and step=claimed send nothing; step=confirmed sends "Telegram account paired".
	e.clock.Advance(35 * time.Second)
	expect(t, alice.post("/api/auth/stepup", `{"code":"`+e.code(aliceSecret)+`"}`), http.StatusOK, "")
	expect(t, alice.me(), http.StatusOK, "")
	cr := alice.post("/api/auth/telegram/code", `{}`)
	expect(t, cr, http.StatusOK, "")
	pairCode := cr.json()["code"].(string)
	if _, _, err := e.app.alerts.ClaimPairCodeWithBot(t.Context(), pairCode, 700, "alice_tg", "Alice", ""); err != nil {
		t.Fatal(err)
	}
	// Confirm pairing with Alice's IP & Browser.
	confR := doWithHeaders(t, alice, http.MethodPost, "/api/auth/telegram/confirm", `{"tgUserId":700}`, map[string]string{
		"X-Forwarded-For": "198.51.100.22",
		"User-Agent":      "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/120.0.0.0",
	})
	expect(t, confR, http.StatusOK, "")
	m := tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "Telegram account paired") })
	if m.HasButtons || !strings.Contains(m.Text, "<code>198.51.100.22</code>") || !strings.Contains(m.Text, "<b>Browser:</b> Chrome on Linux") || !strings.Contains(m.Text, `/ns/_/k9w-profile/security">Open k9w &gt; Profile &gt; Security</a>`) {
		t.Fatalf("unexpected paired notice: %+v", m)
	}
	// Verify only 1 notice so far (step=code and step=claimed sent nothing).
	if tg.count() != 1 {
		t.Fatalf("expected 1 notice after pairing, got %d", tg.count())
	}

	// 2. New-browser TOTP sign-in sends notice with IP + browser; repeating with the device cookie sends NOTHING.
	newBr := e.client()
	e.clock.Advance(35 * time.Second)
	expect(t, doWithHeaders(t, newBr, http.MethodPost, "/api/auth/login", `{"username":"alice","password":"`+testPassword+`"}`, map[string]string{
		"X-Forwarded-For": "198.51.100.33",
		"User-Agent":      "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) Firefox/121.0",
	}), http.StatusOK, "")
	totpR := doWithHeaders(t, newBr, http.MethodPost, "/api/auth/totp", `{"code":"`+e.code(aliceSecret)+`"}`, map[string]string{
		"X-Forwarded-For": "198.51.100.33",
		"User-Agent":      "Mozilla/5.0 (Macintosh; Intel Mac OS X 14_0) Firefox/121.0",
	})
	expect(t, totpR, http.StatusOK, "")
	devCookie := extractDeviceCookie(totpR)
	if devCookie == "" {
		t.Fatalf("expected device cookie on completed sign-in, headers=%v", totpR.header)
	}
	m = tg.waitNotice(t, func(m appNoticeMsg) bool {
		return m.Chat == 700 && strings.Contains(m.Text, "Sign-in from a new browser")
	})
	if !strings.Contains(m.Text, "198.51.100.33") || !strings.Contains(m.Text, "Firefox on macOS") {
		t.Fatalf("unexpected new-browser sign-in notice:\n%s", m.Text)
	}

	// Sign in again carrying the remembered device cookie: must NOT send a new-browser notice.
	knownBr := e.client()
	e.clock.Advance(35 * time.Second)
	expect(t, doWithHeaders(t, knownBr, http.MethodPost, "/api/auth/login", `{"username":"alice","password":"`+testPassword+`"}`, map[string]string{
		"Cookie": devCookie,
	}), http.StatusOK, "")
	expect(t, doWithHeaders(t, knownBr, http.MethodPost, "/api/auth/totp", `{"code":"`+e.code(aliceSecret)+`"}`, map[string]string{
		"Cookie": e.cookieName() + "=" + knownBr.cookie + "; " + devCookie,
	}), http.StatusOK, "")
	expect(t, knownBr.me(), http.StatusOK, "")

	// 3. New-browser recovery-code sign-in sends notice.
	recBr := e.client()
	e.clock.Advance(35 * time.Second)
	expect(t, recBr.login("alice", testPassword), http.StatusOK, "")
	expect(t, recBr.post("/api/auth/totp", `{"recoveryCode":"`+aliceCodes[0]+`"}`), http.StatusOK, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool {
		return m.Chat == 700 && strings.Contains(m.Text, "Sign-in from a new browser (recovery code)")
	})
	if tg.count() != 3 {
		t.Fatalf("expected 3 notices total (known browser sent nothing), got %d", tg.count())
	}

	// 4. Renew recovery codes.
	e.clock.Advance(35 * time.Second)
	expect(t, alice.post("/api/auth/stepup", `{"code":"`+e.code(aliceSecret)+`"}`), http.StatusOK, "")
	expect(t, alice.me(), http.StatusOK, "")
	expect(t, alice.post("/api/auth/recovery-codes", `{}`), http.StatusOK, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "Recovery codes renewed") })

	// 5. Replace TOTP authenticator.
	beg := alice.post("/api/auth/totp/change/begin", `{}`)
	expect(t, beg, http.StatusOK, "")
	newSecret := beg.json()["secret"].(string)
	pendingTok := beg.json()["pending"].(string)
	// Wrong code -> failed action must send NOTHING.
	expect(t, alice.post("/api/auth/totp/change/finish", `{"pending":"`+pendingTok+`","code":"000000"}`), http.StatusUnauthorized, "invalid_credentials")
	// Right code -> "Authenticator app replaced".
	expect(t, alice.post("/api/auth/totp/change/finish", `{"pending":"`+pendingTok+`","code":"`+e.code(newSecret)+`"}`), http.StatusOK, "")
	aliceSecret = newSecret
	expect(t, alice.me(), http.StatusOK, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool {
		return m.Chat == 700 && strings.Contains(m.Text, "Authenticator app replaced")
	})

	// 6. Account lockout (3 wrong passwords from unknown IP).
	atk := e.client()
	for range 3 {
		expect(t, doWithHeaders(t, atk, http.MethodPost, "/api/auth/login", `{"username":"alice","password":"wrong-password-1234"}`, map[string]string{
			"X-Forwarded-For": "203.0.113.77",
			"User-Agent":      "BadBot/1.0",
		}), http.StatusUnauthorized, "invalid_credentials")
	}
	m = tg.waitNotice(t, func(m appNoticeMsg) bool {
		return m.Chat == 700 && strings.Contains(m.Text, "Account sign-in temporarily locked")
	})
	if !strings.Contains(m.Text, "203.0.113.77") || !strings.Contains(m.Text, "BadBot") {
		t.Fatalf("unexpected lockout notice:\n%s", m.Text)
	}

	// 7. Password change (and failed password change sends nothing).
	expect(t, alice.post("/api/auth/password", `{"current":"wrong-password-1234","new":"AnotherStrongPass99!"}`), http.StatusUnauthorized, "invalid_credentials")
	expect(t, alice.post("/api/auth/password", `{"current":"`+testPassword+`","new":"AnotherStrongPass99!"}`), http.StatusOK, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "Password changed") })

	// 8. Admin actions on alice (group change, disable, enable, reset-password, reset-2fa, unpair):
	//    every one must show admin's name ("root") and NEVER leak admin's IP ("203.0.113.88") or detail!
	adminHdrs := map[string]string{
		"X-Forwarded-For": "203.0.113.88",
		"User-Agent":      "AdminSecretBrowser/9.0",
	}
	e.clock.Advance(35 * time.Second)
	expect(t, root.post("/api/auth/stepup", `{"code":"`+e.code(root.totp)+`"}`), http.StatusOK, "")
	expect(t, root.me(), http.StatusOK, "")

	checkAdminNotice := func(wantTitle string) {
		t.Helper()
		msg := tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, wantTitle) })
		if !strings.Contains(msg.Text, "<b>By:</b> <code>root</code>") {
			t.Fatalf("admin notice %q missing actor root:\n%s", wantTitle, msg.Text)
		}
		for _, leak := range []string{"203.0.113.88", "AdminSecretBrowser", "IP:", "Browser:"} {
			if strings.Contains(msg.Text, leak) {
				t.Fatalf("admin notice %q leaked %q:\n%s", wantTitle, leak, msg.Text)
			}
		}
	}

	expect(t, doWithHeaders(t, root, http.MethodPatch, "/api/admin/users/alice", `{"groups":["k9w:editor"]}`, adminHdrs), http.StatusOK, "")
	checkAdminNotice("Account groups changed by administrator")

	expect(t, doWithHeaders(t, root, http.MethodPatch, "/api/admin/users/alice", `{"disabled":true}`, adminHdrs), http.StatusOK, "")
	checkAdminNotice("Account disabled by administrator")

	expect(t, doWithHeaders(t, root, http.MethodPatch, "/api/admin/users/alice", `{"disabled":false}`, adminHdrs), http.StatusOK, "")
	checkAdminNotice("Account enabled by administrator")

	expect(t, doWithHeaders(t, root, http.MethodPost, "/api/admin/users/alice/reset-password", `{}`, adminHdrs), http.StatusOK, "")
	checkAdminNotice("Password reset by administrator")

	expect(t, doWithHeaders(t, root, http.MethodPost, "/api/admin/users/alice/reset-2fa", `{}`, adminHdrs), http.StatusOK, "")
	checkAdminNotice("Two-factor authentication reset by administrator")

	// Removing TOTP (via reset-2fa above) must NOT stop notices: alice has TOTP=false now,
	// yet admin unpairing her STILL delivers the unpaired notice using the removed Pairing!
	expect(t, doWithHeaders(t, root, http.MethodDelete, "/api/admin/users/alice/telegram", "", adminHdrs), http.StatusNoContent, "")
	checkAdminNotice("Telegram account unpaired")

	// 9. Verify remaining event mappings (passkey add/rename/remove/login, TOTP added/removed, failed events, admin-on-self).
	pairUserForNotices(t, e, root, root.totp, 900, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 900 && strings.Contains(m.Text, "Telegram account paired") })

	// Emit passkey and TOTP-removed events + failed events + admin-on-self event through e.app.Audit (alertTee).
	e.clock.Advance(time.Minute)
	now := e.clock.Now()
	ip := netip.MustParseAddr("198.51.100.55")
	// Failed events must all be ignored:
	for _, ev := range []audit.Event{
		{Time: now, User: "root", SourceIP: ip, Action: audit.TOTPVerify, Outcome: audit.Failure, Detail: "device=new"},
		{Time: now, User: "root", SourceIP: ip, Action: audit.WebAuthnLogin, Outcome: audit.Success, Detail: "cred=12345678"}, // known device!
		{Time: now, User: "root", SourceIP: ip, Action: audit.PasswordChange, Outcome: audit.Failure},
		{Time: now, User: "root", SourceIP: ip, Action: audit.TOTPEnroll, Outcome: audit.Denied, Detail: "step=removed"},
		{Time: now, User: "root", SourceIP: ip, Action: audit.WebAuthnRegister, Outcome: audit.Failure},
		{Time: now, User: "root", SourceIP: ip, Action: audit.WebAuthnRename, Outcome: audit.Failure},
		{Time: now, User: "root", SourceIP: ip, Action: audit.WebAuthnDelete, Outcome: audit.Denied},
		{Time: now, User: "root", SourceIP: ip, Action: audit.RecoveryCodesRenew, Outcome: audit.Denied},
		{Time: now, User: "root", SourceIP: ip, Action: audit.UserDisable, Resource: "users", Name: "root", Outcome: audit.Denied},
	} {
		e.app.Audit.Record(ev)
	}
	// Successful passkey & TOTP events + admin acting on own account (ONE notice, not two):
	e.app.Audit.Record(audit.Event{Time: now, User: "root", SourceIP: ip, Action: audit.WebAuthnRegister, Outcome: audit.Success, Detail: "cred=abcdef01"})
	e.app.Audit.Record(audit.Event{Time: now, User: "root", SourceIP: ip, Action: audit.WebAuthnRename, Outcome: audit.Success, Detail: "cred=abcdef01"})
	e.app.Audit.Record(audit.Event{Time: now, User: "root", SourceIP: ip, Action: audit.WebAuthnDelete, Outcome: audit.Success, Detail: "cred=abcdef01"})
	e.app.Audit.Record(audit.Event{Time: now, User: "root", SourceIP: ip, Action: audit.WebAuthnLogin, Outcome: audit.Success, Detail: "cred=abcdef01 device=new", Agent: "Safari on macOS"})
	e.app.Audit.Record(audit.Event{Time: now, User: "root", SourceIP: ip, Action: audit.TOTPEnroll, Outcome: audit.Success, Detail: "step=added"})
	e.app.Audit.Record(audit.Event{Time: now, User: "root", SourceIP: ip, Action: audit.TOTPEnroll, Outcome: audit.Success, Detail: "step=removed"})
	e.app.Audit.Record(audit.Event{Time: now, User: "root", SourceIP: ip, Action: audit.UserGroups, Resource: "users", Name: "root", Outcome: audit.Success})

	for _, want := range []string{
		"Passkey added",
		"Passkey renamed",
		"Passkey removed",
		"Sign-in from a new browser",
		"Authenticator app added",
		"Authenticator app removed",
		"Account groups changed by administrator",
	} {
		tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 900 && strings.Contains(m.Text, want) })
	}
	// Verify admin acting on own account sent exactly ONE "Account groups changed" notice, not two!
	// Drain one more known notice to synchronize the single FIFO worker queue.
	e.app.Audit.Record(audit.Event{Time: now, User: "root", SourceIP: ip, Action: audit.RecoveryCodesRenew, Outcome: audit.Success})
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 900 && strings.Contains(m.Text, "Recovery codes renewed") })

	tg.mu.Lock()
	groupNotices := 0
	for _, sent := range tg.sent {
		if sent.Chat == 900 && strings.Contains(sent.Text, "Account groups changed") {
			groupNotices++
		}
	}
	tg.mu.Unlock()
	if groupNotices != 1 {
		t.Fatalf("admin acting on own account sent %d group-change notices, want 1", groupNotices)
	}
}

func TestTelegramNoticesEndpointSwitchStepUpCSRFAndTestMessage(t *testing.T) {
	tg := newAppNoticeTG(t)
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.TelegramAPI = tg.URL
		d.AlertsTick = 20 * time.Millisecond
	})

	root := adminClient(t, e)
	e.addUser("alice", "k9w:viewer")
	e.addUser("bob", "k9w:viewer")
	alice := e.client()
	aliceSecret, aliceCodes := alice.enroll("alice")
	bob := e.client()
	bobSecret, _ := bob.enroll("bob")

	// 1. Before any bot token is configured, GET /api/auth/telegram reports notices.available=false with reason.
	st0 := alice.do(http.MethodGet, "/api/auth/telegram", "")
	expect(t, st0, http.StatusOK, "")
	n0 := st0.json()["notices"].(map[string]any)
	if n0["available"] != false || n0["security"] != false || n0["reason"] == "" {
		t.Fatalf("expected notices unavailable before bot config: %+v", n0)
	}

	// Pair alice before configuring any bot token.
	pairUserForNotices(t, e, alice, aliceSecret, 700, "")
	stNoBot := alice.do(http.MethodGet, "/api/auth/telegram", "")
	expect(t, stNoBot, http.StatusOK, "")
	nNoBot := stNoBot.json()["notices"].(map[string]any)
	if nNoBot["available"] != false || nNoBot["security"] != true || nNoBot["reason"] == "" {
		t.Fatalf("paired without bot should report security=true available=false with reason: %+v", nNoBot)
	}
	// Test message without bot configured returns 409 no_bot.
	expect(t, alice.post("/api/auth/telegram/notices/test", `{}`), http.StatusConflict, "no_bot")

	// Configure bot token (cluster alerts switch remains OFF!).
	e.clock.Advance(35 * time.Second)
	expect(t, root.post("/api/auth/stepup", `{"code":"`+e.code(root.totp)+`"}`), http.StatusOK, "")
	expect(t, root.me(), http.StatusOK, "")
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`), http.StatusOK, "")

	stReady := alice.do(http.MethodGet, "/api/auth/telegram", "")
	expect(t, stReady, http.StatusOK, "")
	nReady := stReady.json()["notices"].(map[string]any)
	if nReady["available"] != true || nReady["security"] != true {
		t.Fatalf("paired with bot should report security=true available=true: %+v", nReady)
	}

	// 2. Method, Origin, CSRF, Content-Type, body validation on PUT /api/auth/telegram/notices.
	expect(t, alice.do(http.MethodGet, "/api/auth/telegram/notices", ""), http.StatusMethodNotAllowed, "method_not_allowed")
	expect(t, alice.post("/api/auth/telegram/notices", `{"security":false}`), http.StatusMethodNotAllowed, "method_not_allowed")
	expect(t, doWithHeaders(t, alice, http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`, map[string]string{"Origin": ""}), http.StatusForbidden, "invalid_origin")
	expect(t, doWithHeaders(t, alice, http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`, map[string]string{"Origin": "https://evil.example"}), http.StatusForbidden, "invalid_origin")
	expect(t, doWithHeaders(t, alice, http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`, map[string]string{auth.CSRFHeader: "wrong"}), http.StatusForbidden, "csrf_failed")
	expect(t, doWithHeaders(t, alice, http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`, map[string]string{"Content-Type": "text/plain"}), http.StatusUnsupportedMediaType, "unsupported_media_type")
	expect(t, alice.do(http.MethodPut, "/api/auth/telegram/notices", `{}`), http.StatusBadRequest, "bad_request")
	expect(t, alice.do(http.MethodPut, "/api/auth/telegram/notices", `{"security":false,"username":"bob"}`), http.StatusBadRequest, "bad_request")

	// 3. Another account (bob, unpaired) cannot touch alice's notices.
	e.clock.Advance(35 * time.Second)
	expect(t, bob.post("/api/auth/stepup", `{"code":"`+e.code(bobSecret)+`"}`), http.StatusOK, "")
	expect(t, bob.me(), http.StatusOK, "")
	expect(t, bob.do(http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`), http.StatusConflict, "not_paired")
	expect(t, bob.post("/api/auth/telegram/notices/test", `{}`), http.StatusConflict, "not_paired")

	// 4. Turning OFF requires a recent step-up; recovery-code login is NOT a step-up.
	recAlice := e.client()
	e.clock.Advance(35 * time.Second)
	expect(t, recAlice.login("alice", testPassword), http.StatusOK, "")
	expect(t, recAlice.post("/api/auth/totp", `{"recoveryCode":"`+aliceCodes[0]+`"}`), http.StatusOK, "")
	expect(t, recAlice.me(), http.StatusOK, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "recovery code") })
	expect(t, recAlice.do(http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`), http.StatusUnauthorized, "stepup_required")

	// Expired step-up on alice also gets 401 stepup_required.
	e.clock.Advance(16 * time.Minute)
	expect(t, alice.do(http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`), http.StatusUnauthorized, "stepup_required")

	// Fresh step-up lets alice turn OFF, and sends ONE last notice!
	e.clock.Advance(35 * time.Second)
	expect(t, alice.post("/api/auth/stepup", `{"code":"`+e.code(aliceSecret)+`"}`), http.StatusOK, "")
	expect(t, alice.me(), http.StatusOK, "")
	offR := alice.do(http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`)
	expect(t, offR, http.StatusOK, "")
	if offR.json()["security"] != false || offR.json()["available"] != true {
		t.Fatalf("unexpected OFF response: %s", offR.body)
	}
	offMsg := tg.waitNotice(t, func(m appNoticeMsg) bool {
		return m.Chat == 700 && strings.Contains(m.Text, "Account security notices turned off")
	})
	if offMsg.HasButtons || !strings.Contains(offMsg.Text, `/ns/_/k9w-profile/telegram">k9w &gt; Profile &gt; Telegram</a>`) || !strings.Contains(offMsg.Text, `/ns/_/k9w-profile/security">Open k9w &gt; Profile &gt; Security</a>`) {
		t.Fatalf("unexpected OFF notice: %+v", offMsg)
	}

	// Idempotent second OFF sends no duplicate notice; security events while OFF send nothing!
	beforeMuted := tg.count()
	expect(t, alice.do(http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`), http.StatusOK, "")
	expect(t, alice.post("/api/auth/recovery-codes", `{}`), http.StatusOK, "")
	// Wait for the background notice worker to drop the muted event before re-enabling,
	// otherwise the worker could inspect the re-enabled pairing after line 502.
	e.app.alerts.DrainNotices(t.Context())

	// 5. Turning ON needs NO step-up (works even after step-up expires, or from recovery-code session!).
	e.clock.Advance(16 * time.Minute)
	onR := alice.do(http.MethodPut, "/api/auth/telegram/notices", `{"security":true}`)
	expect(t, onR, http.StatusOK, "")
	if onR.json()["security"] != true || onR.json()["available"] != true {
		t.Fatalf("unexpected ON response: %s", onR.body)
	}
	// Confirm nothing was sent during the muted window before turning back ON:
	// now trigger a notice via a fresh step-up + recovery-codes renew and verify count grew by only 1.
	e.clock.Advance(35 * time.Second)
	expect(t, alice.post("/api/auth/stepup", `{"code":"`+e.code(aliceSecret)+`"}`), http.StatusOK, "")
	expect(t, alice.me(), http.StatusOK, "")
	expect(t, alice.post("/api/auth/recovery-codes", `{}`), http.StatusOK, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "Recovery codes renewed") })
	if tg.count() != beforeMuted+1 {
		t.Fatalf("expected exactly 1 notice after re-enabling (0 while muted), got +%d", tg.count()-beforeMuted)
	}

	// 6. POST /api/auth/telegram/notices/test: validation, no free text, rate limit, 502 failure, audit.
	expect(t, alice.do(http.MethodGet, "/api/auth/telegram/notices/test", ""), http.StatusMethodNotAllowed, "method_not_allowed")
	expect(t, doWithHeaders(t, alice, http.MethodPost, "/api/auth/telegram/notices/test", `{}`, map[string]string{"Origin": ""}), http.StatusForbidden, "invalid_origin")
	expect(t, doWithHeaders(t, alice, http.MethodPost, "/api/auth/telegram/notices/test", `{}`, map[string]string{auth.CSRFHeader: "wrong"}), http.StatusForbidden, "csrf_failed")
	expect(t, alice.post("/api/auth/telegram/notices/test", `{"text":"free text"}`), http.StatusBadRequest, "bad_request")
	expect(t, doWithHeaders(t, alice, http.MethodPost, "/api/auth/telegram/notices/test", `hello`, map[string]string{"Content-Type": "text/plain"}), http.StatusUnsupportedMediaType, "unsupported_media_type")

	// 3 calls in 1 minute succeed (including empty body and {}); 4th gets 429 with Retry-After.
	expect(t, alice.post("/api/auth/telegram/notices/test", `{}`), http.StatusNoContent, "")
	testMsg := tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "test message") })
	if testMsg.HasButtons {
		t.Fatalf("test notice must have no buttons: %+v", testMsg)
	}
	expect(t, alice.post("/api/auth/telegram/notices/test", ""), http.StatusNoContent, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "test message") })
	expect(t, alice.post("/api/auth/telegram/notices/test", `{}`), http.StatusNoContent, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "test message") })

	limR := alice.post("/api/auth/telegram/notices/test", `{}`)
	expect(t, limR, http.StatusTooManyRequests, "rate_limited")
	if limR.header.Get("Retry-After") == "" {
		t.Fatalf("429 missing Retry-After header")
	}

	// After 1 minute on fake clock, test message works again; Telegram 403 returns 502 without leaking token!
	e.clock.Advance(61 * time.Second)
	tg.setFail(botToken, http.StatusForbidden, "Forbidden: bot was blocked by the user "+botToken)
	failR := alice.post("/api/auth/telegram/notices/test", `{}`)
	expect(t, failR, http.StatusBadGateway, "telegram_failed")
	if strings.Contains(string(failR.body), botToken) || strings.Contains(string(failR.body), "SECRET-token") {
		t.Fatalf("502 error leaked bot token: %s", failR.body)
	}
	tg.setFail(botToken, 0, "")

	// 7. Web self-unpair sends "Telegram account unpaired" using the removed Pairing.
	expect(t, alice.do(http.MethodDelete, "/api/auth/telegram", ""), http.StatusNoContent, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool {
		return m.Chat == 700 && strings.Contains(m.Text, "Telegram account unpaired")
	})

	// Audit log recorded both telegram_notices and telegram_notice_test and never leaked botToken.
	aud := e.audit.String()
	for _, want := range []string{`"action":"telegram_notices"`, `tg_user=700 security=off`, `tg_user=700 security=on`, `"action":"telegram_notice_test"`} {
		if !strings.Contains(aud, want) {
			t.Fatalf("audit missing %s:\n%s", want, aud)
		}
	}
	if strings.Contains(aud, botToken) {
		t.Fatalf("audit leaked bot token")
	}
}

func TestBlockedOrHungBotDoesNotSlowOrFailSignIn(t *testing.T) {
	tg := newAppNoticeTG(t)
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.TelegramAPI = tg.URL
		d.AlertsTick = 20 * time.Millisecond
	})

	root := adminClient(t, e)
	e.addUser("alice", "k9w:viewer")
	alice := e.client()
	aliceSecret, _ := alice.enroll("alice")

	e.clock.Advance(35 * time.Second)
	expect(t, root.post("/api/auth/stepup", `{"code":"`+e.code(root.totp)+`"}`), http.StatusOK, "")
	expect(t, root.me(), http.StatusOK, "")
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`), http.StatusOK, "")
	pairUserForNotices(t, e, alice, aliceSecret, 700, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "Telegram account paired") })

	// 1. 403 blocked bot: sign-in from new browser succeeds immediately.
	tg.setFail(botToken, http.StatusForbidden, "Forbidden: bot was blocked by the user")
	br1 := e.client()
	e.clock.Advance(35 * time.Second)
	expect(t, br1.login("alice", testPassword), http.StatusOK, "")
	expect(t, br1.post("/api/auth/totp", `{"code":"`+e.code(aliceSecret)+`"}`), http.StatusOK, "")
	expect(t, br1.me(), http.StatusOK, "")

	// 2. Completely hung Telegram server: sign-in from new browser still returns immediately!
	tg.setFail(botToken, 0, "")
	tg.mu.Lock()
	tg.blockCh = make(chan struct{})
	tg.mu.Unlock()
	t.Cleanup(func() {
		tg.mu.Lock()
		if tg.blockCh != nil {
			close(tg.blockCh)
			tg.blockCh = nil
		}
		tg.mu.Unlock()
	})
	br2 := e.client()
	e.clock.Advance(35 * time.Second)
	expect(t, br2.login("alice", testPassword), http.StatusOK, "")
	start := time.Now()
	expect(t, br2.post("/api/auth/totp", `{"code":"`+e.code(aliceSecret)+`"}`), http.StatusOK, "")
	if took := time.Since(start); took > 2*time.Second {
		t.Fatalf("sign-in blocked on hung Telegram server: %v", took)
	}
}

func TestRecreatedAccountNeverGetsPredecessorNoticesEndToEnd(t *testing.T) {
	tg := newAppNoticeTG(t)
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.TelegramAPI = tg.URL
		d.AlertsTick = 20 * time.Millisecond
	})

	root := adminClient(t, e)
	e.addUser("alice", "k9w:viewer")
	alice1 := e.client()
	alice1Secret, _ := alice1.enroll("alice")

	e.clock.Advance(35 * time.Second)
	expect(t, root.post("/api/auth/stepup", `{"code":"`+e.code(root.totp)+`"}`), http.StatusOK, "")
	expect(t, root.me(), http.StatusOK, "")
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`), http.StatusOK, "")
	pairUserForNotices(t, e, alice1, alice1Secret, 700, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "Telegram account paired") })

	// Simulate CLI deletion + recreation of "alice" with a NEW account ID while the old pairing
	// record (with old UserID) remains in the alerts store.
	if err := e.users.Delete(t.Context(), "alice"); err != nil {
		t.Fatal(err)
	}
	e.addUser("alice", "k9w:viewer")
	e.expire()
	alice2 := e.client()
	alice2Secret, _ := alice2.enroll("alice")

	// Status for alice2 must show paired=false!
	st := alice2.do(http.MethodGet, "/api/auth/telegram", "")
	expect(t, st, http.StatusOK, "")
	if st.json()["paired"] != false {
		t.Fatalf("recreated account saw predecessor's pairing: %s", st.body)
	}
	expect(t, alice2.do(http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`), http.StatusConflict, "not_paired")
	expect(t, alice2.post("/api/auth/telegram/notices/test", `{}`), http.StatusConflict, "not_paired")

	// New-browser sign-in and password change by alice2 must NOT notify old TG 700.
	before := tg.count()
	br := e.client()
	e.clock.Advance(35 * time.Second)
	expect(t, br.login("alice", testPassword), http.StatusOK, "")
	expect(t, br.post("/api/auth/totp", `{"code":"`+e.code(alice2Secret)+`"}`), http.StatusOK, "")
	expect(t, br.me(), http.StatusOK, "")
	expect(t, br.post("/api/auth/password", `{"current":"`+testPassword+`","new":"BrandNewStrongPass99!"}`), http.StatusOK, "")

	// Synchronize the worker queue by sending a notice to root and waiting for it.
	pairUserForNotices(t, e, root, root.totp, 900, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 900 && strings.Contains(m.Text, "Telegram account paired") })

	tg.mu.Lock()
	defer tg.mu.Unlock()
	for _, m := range tg.sent[before:] {
		if m.Chat == 700 {
			t.Fatalf("predecessor TG 700 received notice for recreated account: %+v", m)
		}
	}
}

func TestAccountSecurityNoticeUsesUserTimezonePreference(t *testing.T) {
	tg := newAppNoticeTG(t)
	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		d.TelegramAPI = tg.URL
		d.AlertsTick = 20 * time.Millisecond
	})

	root := adminClient(t, e)
	e.addUser("alice", "k9w:viewer")
	alice := e.client()
	aliceSecret, _ := alice.enroll("alice")

	e.clock.Advance(35 * time.Second)
	expect(t, root.post("/api/auth/stepup", `{"code":"`+e.code(root.totp)+`"}`), http.StatusOK, "")
	expect(t, root.me(), http.StatusOK, "")
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`), http.StatusOK, "")
	pairUserForNotices(t, e, alice, aliceSecret, 700, "")
	tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "Telegram account paired") })

	// Set Alice's display timezone to Asia/Ho_Chi_Minh (+07) -> test notice shows UTC+07.
	expect(t, alice.do(http.MethodPut, "/api/me/prefs", `{"prefs":{"k9w.timezone":"Asia/Ho_Chi_Minh"}}`), http.StatusNoContent, "")
	expect(t, alice.post("/api/auth/telegram/notices/test", `{}`), http.StatusNoContent, "")
	m := tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "test message") })
	if !strings.Contains(m.Text, "UTC+07") {
		t.Fatalf("expected UTC+07 in test notice for Asia/Ho_Chi_Minh:\n%s", m.Text)
	}

	// Switch to "browser" -> falls back to UTC on the server.
	expect(t, alice.do(http.MethodPut, "/api/me/prefs", `{"prefs":{"k9w.timezone":"browser"}}`), http.StatusNoContent, "")
	expect(t, alice.post("/api/auth/telegram/notices/test", `{}`), http.StatusNoContent, "")
	m2 := tg.waitNotice(t, func(m appNoticeMsg) bool { return m.Chat == 700 && strings.Contains(m.Text, "test message") })
	if !strings.Contains(m2.Text, " UTC\n") {
		t.Fatalf("expected UTC fallback for browser timezone:\n%s", m2.Text)
	}
}
