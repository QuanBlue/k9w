package app

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// secretKubeServer serves discovery, pods, and RBAC-enforced Secrets for
// end-to-end ADR 0021 tests.
func secretKubeServer(t *testing.T, tag string) (*httptest.Server, *sync.Mutex, *[]string) {
	t.Helper()
	var mu sync.Mutex
	var reqs []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		reqs = append(reqs, r.Method+" "+r.URL.Path+" user="+r.Header.Get("Impersonate-User")+" groups="+strings.Join(r.Header.Values("Impersonate-Group"), ","))
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			_, _ = io.WriteString(w, `{"gitVersion":"v1.31.0"}`)
		case "/readyz":
			_, _ = io.WriteString(w, "ok")
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			_, _ = io.WriteString(w, `{"status":{"allowed":true}}`)
		case "/api":
			_, _ = io.WriteString(w, `{"kind":"APIVersions","versions":["v1"]}`)
		case "/apis":
			_, _ = io.WriteString(w, `{"kind":"APIGroupList","apiVersion":"v1","groups":[]}`)
		case "/api/v1":
			_, _ = io.WriteString(w, `{"kind":"APIResourceList","groupVersion":"v1","resources":[{"name":"secrets","namespaced":true,"kind":"Secret","verbs":["get","list"]},{"name":"pods","namespaced":true,"kind":"Pod","verbs":["get","list"]}]}`)
		case "/api/v1/namespaces/app/secrets/db-pass",
			"/api/v1/namespaces/k9w/secrets/k9w-keys",
			"/api/v1/namespaces/app/secrets/k9w-keys":
			groups := r.Header.Values("Impersonate-Group")
			allowed := false
			for _, g := range groups {
				if g == "k9w:admin" || g == "k9w:super-admin" {
					allowed = true
				}
			}
			if !allowed {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"Forbidden","code":403,"message":"secrets is forbidden"}`)
				return
			}
			parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/"), "/")
			ns, name := parts[0], parts[2]
			_ = json.NewEncoder(w).Encode(map[string]any{
				"apiVersion": "v1",
				"kind":       "Secret",
				"type":       "Opaque",
				"metadata":   map[string]any{"name": name, "namespace": ns},
				"data":       map[string]any{"password": base64.StdEncoding.EncodeToString([]byte("pw-" + tag + "-" + ns + "-" + name))},
			})
		case "/api/v1/namespaces/app/secrets/bad-value":
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"bad-value","namespace":"app"},"data":{"password":"not base64!"}}`)
		case "/api/v1/namespaces/app/pods":
			_, _ = io.WriteString(w, `{"kind":"Table","apiVersion":"meta.k8s.io/v1","columnDefinitions":[{"name":"Name","type":"string"}],"rows":[{"cells":["api-0"],"object":{"metadata":{"name":"api-0","namespace":"app"}}}]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","reason":"NotFound","code":404,"message":"not found"}`)
		}
	}))
	t.Cleanup(srv.Close)
	return srv, &mu, &reqs
}

// tgPrivateStub extends tgStub behavior with per-bot usernames, private messages, and buttons.
type tgPrivateStub struct {
	srv     *httptest.Server
	mu      sync.Mutex
	next    int64
	tokens  map[string]string
	updates map[string][]map[string]any
	sent    []tgSentRec
	deleted int
}

type tgSentRec struct {
	Token   string
	Chat    int64
	Text    string
	Buttons []struct {
		Text string `json:"text"`
		URL  string `json:"url"`
		Data string `json:"callback_data"`
	}
}

func newTGPrivateStub(t *testing.T) *tgPrivateStub {
	t.Helper()
	s := &tgPrivateStub{
		tokens:  map[string]string{botToken: "k9w_bot", botToken2: "k9w_bot2"},
		updates: map[string][]map[string]any{},
	}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		rest, ok := strings.CutPrefix(r.URL.Path, "/bot")
		tok, method, cut := strings.Cut(rest, "/")
		s.mu.Lock()
		name, known := s.tokens[tok]
		s.mu.Unlock()
		if !ok || !cut || !known {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		var p struct {
			Offset    int64  `json:"offset"`
			Chat      int64  `json:"chat_id"`
			MessageID int    `json:"message_id"`
			Text      string `json:"text"`
			Markup    struct {
				Rows [][]struct {
					Text string `json:"text"`
					URL  string `json:"url"`
					Data string `json:"callback_data"`
				} `json:"inline_keyboard"`
			} `json:"reply_markup"`
		}
		_ = json.NewDecoder(r.Body).Decode(&p)
		if method == "getUpdates" {
			time.Sleep(10 * time.Millisecond)
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		var result any = true
		switch method {
		case "getMe":
			id := int64(42)
			if tok == botToken2 {
				id = 43
			}
			result = map[string]any{"id": id, "is_bot": true, "username": name}
		case "getUpdates":
			out := []map[string]any{}
			for _, u := range s.updates[tok] {
				if u["update_id"].(int64) >= p.Offset {
					out = append(out, u)
				}
			}
			result = out
		case "deleteMessage":
			s.deleted++
		case "sendMessage":
			rec := tgSentRec{Token: tok, Chat: p.Chat, Text: p.Text}
			for _, row := range p.Markup.Rows {
				rec.Buttons = append(rec.Buttons, row...)
			}
			s.sent = append(s.sent, rec)
			result = map[string]any{"message_id": len(s.sent)}
		case "editMessageText":
			rec := tgSentRec{Token: tok, Chat: p.Chat, Text: p.Text}
			for _, row := range p.Markup.Rows {
				rec.Buttons = append(rec.Buttons, row...)
			}
			if p.MessageID >= 1 && p.MessageID <= len(s.sent) {
				s.sent[p.MessageID-1] = rec
			}
			result = map[string]any{"message_id": p.MessageID}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"ok": true, "result": result})
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *tgPrivateStub) sendGroup(tok string, chatID, userID int64, firstName, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.updates[tok] = append(s.updates[tok], map[string]any{
		"update_id": s.next,
		"message": map[string]any{
			"message_id": 100 + s.next, "text": text,
			"from": map[string]any{"id": userID, "first_name": firstName},
			"chat": map[string]any{"id": chatID, "type": "supergroup", "title": "Ops"},
		},
	})
}

func (s *tgPrivateStub) sendPrivate(tok string, userID int64, firstName, username, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.next++
	s.updates[tok] = append(s.updates[tok], map[string]any{
		"update_id": s.next,
		"message": map[string]any{
			"message_id": 100 + s.next, "text": text,
			"from": map[string]any{"id": userID, "first_name": firstName, "username": username},
			"chat": map[string]any{"id": userID, "type": "private"},
		},
	})
}

func (s *tgPrivateStub) waitSent(t *testing.T, fromIdx int, match func(tgSentRec) bool) (tgSentRec, int) {
	t.Helper()
	for end := time.Now().Add(15 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		s.mu.Lock()
		for i := fromIdx; i < len(s.sent); i++ {
			if match(s.sent[i]) {
				rec := s.sent[i]
				s.mu.Unlock()
				return rec, i + 1
			}
		}
		s.mu.Unlock()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	t.Fatalf("timed out waiting for Telegram message from idx %d; got %+v", fromIdx, s.sent[fromIdx:])
	return tgSentRec{}, 0
}

func (s *tgPrivateStub) sentLen() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.sent)
}

func extractTGSecretToken(t *testing.T, msg tgSentRec) string {
	t.Helper()
	const marker = "/#tgsecret="
	i := strings.Index(msg.Text, marker)
	if i < 0 {
		t.Fatalf("no %s in message: %s", marker, msg.Text)
	}
	rest := msg.Text[i+len(marker):]
	if j := strings.IndexAny(rest, "\"< \n"); j >= 0 {
		rest = rest[:j]
	}
	if rest == "" {
		t.Fatalf("empty token in message: %s", msg.Text)
	}
	return rest
}

func TestTelegramSecretEndToEndAndSecurityMatrix(t *testing.T) {
	primaryKube, _, _ := secretKubeServer(t, "primary")
	remoteKube, _, _ := secretKubeServer(t, "remote")
	tg := newTGPrivateStub(t)
	prov := &groupProvider{}

	e := newClusterEnvWithDeps(t, "", func(d *Deps) {
		f, err := kube.NewImpersonatingFactory(&rest.Config{Host: primaryKube.URL}, "primary", config.DefaultGroups, 0)
		if err != nil {
			t.Fatal(err)
		}
		d.Factory = f
		d.TelegramAPI = tg.srv.URL
		d.AlertsTick = 20 * time.Millisecond
		d.AIConfig = testAIConfig(t)
		d.AIProvider = func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil }
	}, "--feature-ai", "--feature-secret-reveal", "--protected-namespaces=k9w", "--cluster-allow-cidrs=127.0.0.0/8")

	// Set up accounts: root (super-admin), cadmin (primary cluster-admin), alice (editor account with cluster admin role), bob (viewer).
	root := adminClient(t, e)
	e.addUser("cadmin", "k9w:viewer")
	e.addUser("alice", "k9w:editor")
	e.addUser("bob", "k9w:viewer")
	cadmin := e.client()
	cadminSecret, _ := cadmin.enroll("cadmin")
	alice := e.client()
	aliceSecret, _ := alice.enroll("alice")
	bob := e.client()
	bobSecret, _ := bob.enroll("bob")

	// Grant cadmin cluster-admin on primary, alice admin on primary, bob viewer on primary.
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectGroup, Name: "k9w:super-admin", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "cadmin", Role: clusters.RoleClusterAdmin},
		{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "bob", Role: clusters.RoleViewer},
	}); err != nil {
		t.Fatal(err)
	}
	// Add remote cluster "prod" (second bot token) with alice as admin.
	expect(t, root.post("/api/admin/clusters", `{"id":"prod","displayName":"Prod","server":"`+remoteKube.URL+`","token":"t","insecure":true,"access":[
		{"subject":"group","name":"k9w:super-admin","role":"admin","namespaces":[]},
		{"subject":"user","name":"alice","role":"admin","namespaces":[]}
	]}`), http.StatusCreated, "")
	e.app.Clusters.ReadModes(t.Context(), 5*time.Second)

	stepUp := func(c *client, secret string) {
		t.Helper()
		e.clock.Advance(35 * time.Second)
		expect(t, c.post("/api/auth/stepup", `{"code":"`+e.code(secret)+`"}`), http.StatusOK, "")
		expect(t, c.me(), http.StatusOK, "")
	}

	// Configure primary and remote alerts bots.
	stepUp(root, root.totp)
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`), http.StatusOK, "")
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/enabled", `{"enabled":true}`), http.StatusOK, "")
	expect(t, root.do(http.MethodPut, prodAlertsPath+"/token", `{"token":"`+botToken2+`"}`), http.StatusOK, "")
	expect(t, root.do(http.MethodPut, prodAlertsPath+"/enabled", `{"enabled":true}`), http.StatusOK, "")

	// 1. Cluster admin MUST be refused when changing privateSecrets via API.
	stepUp(cadmin, cadminSecret)
	expect(t, cadmin.do(http.MethodPut, defaultAlertsPath+"/settings", `{"privateSecrets":true}`), http.StatusForbidden, "cluster_admin_required")
	// Super-admin turns privateSecrets ON for default and prod.
	stepUp(root, root.totp)
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/settings", `{"privateSecrets":true}`), http.StatusOK, "")
	expect(t, root.do(http.MethodPut, prodAlertsPath+"/settings", `{"privateSecrets":true}`), http.StatusOK, "")

	// Link group -100 to primary cluster.
	lc := root.post(defaultAlertsPath+"/link-code", `{}`)
	expect(t, lc, http.StatusOK, "")
	linkCode := lc.json()["code"].(string)
	pos := tg.sentLen()
	tg.sendGroup(botToken, -100, 700, "Alice", "/link "+linkCode)
	_, pos = tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == -100 && strings.Contains(m.Text, "linked") })

	// 2. Pairing + pair code taken by attacker (TG 999) and NOT confirmed!
	// Step-up required to create pair code: advance past step-up window first.
	e.clock.Advance(16 * time.Minute)
	expect(t, alice.post("/api/auth/telegram/code", `{}`), http.StatusUnauthorized, "stepup_required")
	stepUp(alice, aliceSecret)
	st0 := alice.do(http.MethodGet, "/api/auth/telegram", "")
	expect(t, st0, http.StatusOK, "")
	if st0.json()["available"] != true || st0.json()["paired"] != false || st0.json()["totpEnabled"] != true {
		t.Fatalf("initial status: %s", st0.body)
	}
	codeResp := alice.post("/api/auth/telegram/code", `{}`)
	expect(t, codeResp, http.StatusOK, "")
	pairCode := codeResp.json()["code"].(string)
	// Attacker claims code in private chat.
	tg.sendPrivate(botToken, 999, "Mallory", "mallory", "/pair "+pairCode)
	_, pos = tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == 999 && strings.Contains(m.Text, "999") })
	// Alice sees pending claim by Mallory (999), NOT paired yet!
	stClaimed := alice.do(http.MethodGet, "/api/auth/telegram", "")
	expect(t, stClaimed, http.StatusOK, "")
	if stClaimed.json()["paired"] != false {
		t.Fatal("attacker claim paired account without confirmation!")
	}
	pend := stClaimed.json()["pending"].(map[string]any)
	if pend["claimed"] != true || pend["tgUserId"].(float64) != 999 || pend["tgName"] != "Mallory" {
		t.Fatalf("unexpected pending view: %+v", pend)
	}
	// Confirming with a different tgUserId returns pair_mismatch; cancelling drops Mallory's claim.
	expect(t, alice.post("/api/auth/telegram/confirm", `{"tgUserId":700}`), http.StatusConflict, "pair_mismatch")
	expect(t, alice.do(http.MethodDelete, "/api/auth/telegram/code", ""), http.StatusNoContent, "")
	// Mallory is NOT paired!
	tg.sendPrivate(botToken, 999, "Mallory", "mallory", "/help")
	_, pos = tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == 999 && strings.Contains(m.Text, "Pair your Telegram account") })

	// Helper to pair a user cleanly via HTTP + Telegram.
	pairUser := func(c *client, secret string, tgID int64, name, handle string) {
		t.Helper()
		stepUp(c, secret)
		cr := c.post("/api/auth/telegram/code", `{}`)
		expect(t, cr, http.StatusOK, "")
		pc := cr.json()["code"].(string)
		from := tg.sentLen()
		tg.sendPrivate(botToken, tgID, name, handle, "/pair "+pc)
		_, pos = tg.waitSent(t, from, func(m tgSentRec) bool { return m.Chat == tgID && strings.Contains(m.Text, "Code accepted") })
		expect(t, c.post("/api/auth/telegram/confirm", `{"tgUserId":`+jsonNum(tgID)+`}`), http.StatusOK, "")
	}
	pairUser(alice, aliceSecret, 700, "Alice", "alice_tg")
	pairUser(bob, bobSecret, 800, "Bob", "bob_tg")

	// Super-admin sees both pairings; cluster admin is refused.
	expect(t, cadmin.do(http.MethodGet, "/api/admin/telegram/pairings", ""), http.StatusForbidden, "admin_required")
	plist := root.do(http.MethodGet, "/api/admin/telegram/pairings", "")
	expect(t, plist, http.StatusOK, "")
	pmap := plist.json()["pairings"].(map[string]any)
	if pmap["alice"] == nil || pmap["bob"] == nil {
		t.Fatalf("expected alice & bob in pairings: %+v", pmap)
	}

	// 3. Group /secret -> button; different person & second bot refused!
	tg.sendGroup(botToken, -100, 700, "Alice", "/secret app/db-pass")
	btnMsg, nextPos := tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == -100 && len(m.Buttons) == 1 })
	pos = nextPos
	payload := strings.TrimPrefix(btnMsg.Buttons[0].URL, "https://t.me/k9w_bot?start=")

	// Different person (bob, 800) pressing alice's button -> refused.
	tg.sendPrivate(botToken, 800, "Bob", "bob_tg", "/start "+payload)
	_, pos = tg.waitSent(t, pos, func(m tgSentRec) bool {
		return m.Chat == 800 && strings.Contains(m.Text, "Secret request invalid or expired")
	})

	// Same person (alice, 700) using request through ANOTHER bot (botToken2) -> refused.
	tg.sendPrivate(botToken2, 700, "Alice", "alice_tg", "/start "+payload)
	_, pos = tg.waitSent(t, pos, func(m tgSentRec) bool {
		return m.Token == botToken2 && m.Chat == 700 && strings.Contains(m.Text, "Secret request invalid or expired")
	})

	// 4. OTP wrong-attempt limit (5 tries) MUST NOT lock web sign-in!
	tg.sendPrivate(botToken, 700, "Alice", "alice_tg", "/start "+payload)
	_, pos = tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == 700 && strings.Contains(m.Text, "6 digits (TOTP)") })
	for range 5 {
		from := tg.sentLen()
		tg.sendPrivate(botToken, 700, "Alice", "alice_tg", "000000")
		_, pos = tg.waitSent(t, from, func(m tgSentRec) bool { return m.Chat == 700 })
	}
	// Web login with password + TOTP STILL SUCCEEDS immediately!
	e.clock.Advance(35 * time.Second)
	webBr := e.client()
	expect(t, webBr.login("alice", testPassword), http.StatusOK, "")
	webCode := e.code(aliceSecret)
	expect(t, webBr.post("/api/auth/totp", `{"code":"`+webCode+`"}`), http.StatusOK, "")
	expect(t, webBr.me(), http.StatusOK, "")

	// Advance past 15-min Telegram OTP lock; replaying webCode in Telegram fails!
	e.clock.Advance(16 * time.Minute)
	from := tg.sentLen()
	tg.sendPrivate(botToken, 700, "Alice", "alice_tg", webCode)
	_, pos = tg.waitSent(t, from, func(m tgSentRec) bool { return m.Chat == 700 && strings.Contains(m.Text, "Wrong authenticator code") })

	// Re-request & unlock with fresh OTP -> gets #tgsecret= link, and replaying THAT OTP in web step-up fails!
	tg.sendGroup(botToken, -100, 700, "Alice", "/secret app/db-pass")
	btnMsg, pos = tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == -100 && len(m.Buttons) == 1 })
	payload = strings.TrimPrefix(btnMsg.Buttons[0].URL, "https://t.me/k9w_bot?start=")
	tg.sendPrivate(botToken, 700, "Alice", "alice_tg", "/start "+payload)
	_, pos = tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == 700 && strings.Contains(m.Text, "6 digits (TOTP)") })
	e.clock.Advance(35 * time.Second)
	tgOTP := e.code(aliceSecret)
	tg.sendPrivate(botToken, 700, "Alice", "alice_tg", tgOTP)
	linkMsg, pos := tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == 700 && strings.Contains(m.Text, "/#tgsecret=") })
	tok1 := extractTGSecretToken(t, linkMsg)
	// Replaying tgOTP in web step-up MUST fail!
	expect(t, webBr.post("/api/auth/stepup", `{"code":"`+tgOTP+`"}`), http.StatusUnauthorized, "invalid_credentials")

	// Helper for public unauthenticated POST /api/auth/telegram-secret.
	redeemRaw := func(origin, ip, token string) (*http.Response, []byte) {
		req, err := http.NewRequest(http.MethodPost, e.srv.URL+"/api/auth/telegram-secret", strings.NewReader(`{"token":"`+token+`"}`))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if origin != "" {
			req.Header.Set("Origin", origin)
		}
		if ip != "" {
			req.Header.Set("X-Forwarded-For", ip)
		}
		r, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(r.Body)
		r.Body.Close()
		return r, b
	}

	// 5. Missing/wrong Origin refused without consuming token!
	if r, _ := redeemRaw("", "", tok1); r.StatusCode != http.StatusForbidden {
		t.Fatalf("missing origin: %d", r.StatusCode)
	}
	if r, _ := redeemRaw("https://evil.example", "", tok1); r.StatusCode != http.StatusForbidden {
		t.Fatalf("wrong origin: %d", r.StatusCode)
	}

	// 6. Two simultaneous redeems -> EXACTLY ONE succeeds, NO Set-Cookie, Cache-Control: no-store!
	var wins, invalids atomic.Int32
	var winBody, usedBody []byte
	var winCC, winCookie string
	var bmu sync.Mutex
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 2 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			r, b := redeemRaw(e.origin, "", tok1)
			bmu.Lock()
			defer bmu.Unlock()
			if r.StatusCode == http.StatusOK {
				wins.Add(1)
				winBody = b
				winCC = r.Header.Get("Cache-Control")
				winCookie = r.Header.Get("Set-Cookie")
			} else if r.StatusCode == http.StatusForbidden {
				invalids.Add(1)
				usedBody = b
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 || invalids.Load() != 1 {
		t.Fatalf("simultaneous redeems: wins=%d invalids=%d", wins.Load(), invalids.Load())
	}
	if winCC != "no-store" || winCookie != "" {
		t.Fatalf("headers: Cache-Control=%q Set-Cookie=%q", winCC, winCookie)
	}
	wantVal := base64.StdEncoding.EncodeToString([]byte("pw-primary-app-db-pass"))
	if !strings.Contains(string(winBody), wantVal) {
		t.Fatalf("redeem body missing secret: %s", winBody)
	}

	// Identical error for unknown, used, and expired tokens!
	rUnk, unkBody := redeemRaw(e.origin, "", "totally-unknown-token")
	tg.sendPrivate(botToken, 700, "Alice", "alice_tg", "/secret app/db-pass")
	expMsg, pos := tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == 700 && strings.Contains(m.Text, "/#tgsecret=") })
	expTok := extractTGSecretToken(t, expMsg)
	e.clock.Advance(61 * time.Second)
	rExp, expBody := redeemRaw(e.origin, "", expTok)
	if rUnk.StatusCode != http.StatusForbidden || rExp.StatusCode != http.StatusForbidden ||
		!bytes.Equal(unkBody, usedBody) || !bytes.Equal(unkBody, expBody) {
		t.Fatalf("errors differ:\nunk=%s\nused=%s\nexp=%s", unkBody, usedBody, expBody)
	}

	// 7. Viewer (bob) with right OTP -> passes OTP, refused by RBAC on redeem, token is used up!
	e.clock.Advance(35 * time.Second)
	tg.sendPrivate(botToken, 800, "Bob", "bob_tg", e.code(bobSecret))
	_, pos = tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == 800 && strings.Contains(m.Text, "Verified") })
	tg.sendPrivate(botToken, 800, "Bob", "bob_tg", "/secret app/db-pass")
	bobLink, pos := tg.waitSent(t, pos, func(m tgSentRec) bool { return m.Chat == 800 && strings.Contains(m.Text, "/#tgsecret=") })
	bobTok := extractTGSecretToken(t, bobLink)
	rBob, bobBody := redeemRaw(e.origin, "", bobTok)
	if rBob.StatusCode != http.StatusForbidden || strings.Contains(string(bobBody), "pw-primary") {
		t.Fatalf("viewer redeem: %d %s", rBob.StatusCode, bobBody)
	}
	// Token was consumed even on RBAC failure!
	if rBob2, b2 := redeemRaw(e.origin, "", bobTok); rBob2.StatusCode != http.StatusForbidden || !bytes.Equal(b2, unkBody) {
		t.Fatalf("viewer token not consumed: %d %s", rBob2.StatusCode, b2)
	}

	// Helper to get a fresh token for alice on default cluster while her window is open.
	aliceTok := func(ref string) string {
		t.Helper()
		from := tg.sentLen()
		tg.sendPrivate(botToken, 700, "Alice", "alice_tg", "/secret "+ref)
		m, np := tg.waitSent(t, from, func(m tgSentRec) bool { return m.Chat == 700 && strings.Contains(m.Text, "/#tgsecret=") })
		pos = np
		return extractTGSecretToken(t, m)
	}

	// 8. Secret in protected namespace k9w stays hidden!
	k9wTok := aliceTok("k9w/k9w-keys")
	if r, b := redeemRaw(e.origin, "", k9wTok); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "namespace_protected") {
		t.Fatalf("k9w protected ns redeem: %d %s", r.StatusCode, b)
	}

	// 9. privateSecrets switched off LIVE between OTP and redeem refuses already-sent link!
	tokOffSwitch := aliceTok("app/db-pass")
	stepUp(root, root.totp)
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/settings", `{"privateSecrets":false}`), http.StatusOK, "")
	if r, b := redeemRaw(e.origin, "", tokOffSwitch); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "feature_disabled") {
		t.Fatalf("privateSecrets off live redeem: %d %s", r.StatusCode, b)
	}
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/settings", `{"privateSecrets":true}`), http.StatusOK, "")

	// 10. features.secretReveal switched off LIVE between OTP and redeem refuses already-sent link!
	tokOffFeat := aliceTok("app/db-pass")
	storeLiveOverride(t, e, "feature-secret-reveal", "false")
	if r, b := redeemRaw(e.origin, "", tokOffFeat); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "feature_disabled") {
		t.Fatalf("secretReveal off live redeem: %d %s", r.StatusCode, b)
	}
	expect(t, put(root, `{"values":{"feature-secret-reveal":"true"}}`), http.StatusOK, "")

	// 11. Remote cluster ("prod") via botToken2!
	from = tg.sentLen()
	tg.sendPrivate(botToken2, 700, "Alice", "alice_tg", "/secret app/db-pass")
	remMsg, pos := tg.waitSent(t, from, func(m tgSentRec) bool {
		return m.Token == botToken2 && m.Chat == 700 && strings.Contains(m.Text, "/#tgsecret=")
	})
	remTok := extractTGSecretToken(t, remMsg)
	rRem, remBody := redeemRaw(e.origin, "", remTok)
	wantRemVal := base64.StdEncoding.EncodeToString([]byte("pw-remote-app-db-pass"))
	if rRem.StatusCode != http.StatusOK || !strings.Contains(string(remBody), `"cluster":"prod"`) || !strings.Contains(string(remBody), wantRemVal) {
		t.Fatalf("remote cluster redeem: %d %s", rRem.StatusCode, remBody)
	}

	// 11b. Values in the private chat: only a super-admin may allow it; every gate still applies.
	stepUp(cadmin, cadminSecret)
	expect(t, cadmin.do(http.MethodPut, defaultAlertsPath+"/settings", `{"secretsInChat":true}`), http.StatusForbidden, "cluster_admin_required")
	stepUp(root, root.totp)
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/settings", `{"secretsInChat":true}`), http.StatusOK, "")
	inChat := func(user int64, name, ref, want string) tgSentRec {
		t.Helper()
		from := tg.sentLen()
		tg.sendPrivate(botToken, user, name, name, "/secret "+ref)
		m, _ := tg.waitSent(t, from, func(m tgSentRec) bool { return m.Chat == user })
		if !strings.Contains(m.Text, want) || strings.Contains(m.Text, "/#tgsecret=") {
			t.Fatalf("in chat, %s %s: %s", name, ref, m.Text)
		}
		return m
	}
	e.clock.Advance(35 * time.Second)
	fromV := tg.sentLen()
	tg.sendPrivate(botToken, 700, "Alice", "alice_tg", e.code(aliceSecret))
	tg.waitSent(t, fromV, func(m tgSentRec) bool { return m.Chat == 700 && strings.Contains(m.Text, "Verified") })
	fromV = tg.sentLen()
	tg.sendPrivate(botToken, 800, "Bob", "bob_tg", e.code(bobSecret))
	tg.waitSent(t, fromV, func(m tgSentRec) bool { return m.Chat == 800 && strings.Contains(m.Text, "Verified") })
	inChat(700, "Alice", "app/db-pass", "pw-primary-app-db-pass")
	if a := e.audit.String(); !strings.Contains(a, "via=telegram-chat") {
		t.Fatal("no secret_reveal with via=telegram-chat in the audit log")
	}
	if m := inChat(800, "Bob", "app/db-pass", "Could not show Secret"); strings.Contains(m.Text, "pw-primary") {
		t.Fatal("a viewer saw a Secret in the chat")
	}
	inChat(700, "Alice", "k9w/k9w-keys", "Could not show Secret")
	storeLiveOverride(t, e, "feature-secret-reveal", "false")
	inChat(700, "Alice", "app/db-pass", "Could not show Secret")
	expect(t, put(root, `{"values":{"feature-secret-reveal":"true"}}`), http.StatusOK, "")
	if _, rerr := e.app.tgAPI.revealForChat(t.Context(), alerts.SecretTicket{Username: "alice", TGUserID: 800, Cluster: clusters.DefaultID, Namespace: "app", Name: "db-pass"}); rerr == nil {
		t.Fatal("revealed without a valid window")
	}
	acct, err := alertsAuth{svc: e.app.Auth}.Account(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	ticket := alerts.SecretTicket{Username: "alice", TGUserID: 700, UserID: acct.ID, Epoch: acct.SessionEpoch, TOTPHash: acct.TOTPFingerprint, Cluster: clusters.DefaultID, Namespace: "app"}
	// A value the cluster answers that is not base64 is not shown.
	ticket.Name = "bad-value"
	if data, rerr := e.app.tgAPI.revealForChat(t.Context(), ticket); rerr == nil || rerr.Error() != "the Secret could not be decoded" || data != nil {
		t.Fatalf("a damaged value: %q %v", data, rerr)
	}
	expect(t, root.do(http.MethodPut, defaultAlertsPath+"/settings", `{"secretsInChat":false}`), http.StatusOK, "")
	ticket.Name = "db-pass"
	if data, rerr := e.app.tgAPI.revealForChat(t.Context(), ticket); rerr == nil || !strings.Contains(rerr.Error(), "disabled for this cluster") || data != nil {
		t.Fatalf("values in the chat switched off: %q %v", data, rerr)
	}

	// 12. Window invalidated by password change (epoch bump), disabling, TOTP reset, and unpairing!
	reopenAlice := func() {
		t.Helper()
		e.clock.Advance(35 * time.Second)
		from := tg.sentLen()
		tg.sendPrivate(botToken, 700, "Alice", "alice_tg", e.code(aliceSecret))
		_, pos = tg.waitSent(t, from, func(m tgSentRec) bool { return m.Chat == 700 && strings.Contains(m.Text, "Verified") })
	}

	// (a) Password change (SessionEpoch bump) during window.
	tokPw := aliceTok("app/db-pass")
	e.update("alice", func(u *store.User) { u.SessionEpoch++ })
	if r, b := redeemRaw(e.origin, "", tokPw); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "window_invalid") {
		t.Fatalf("password change during window: %d %s", r.StatusCode, b)
	}

	// (b) Disabling account during window.
	reopenAlice()
	tokDis := aliceTok("app/db-pass")
	e.update("alice", func(u *store.User) { u.Disabled = true })
	if r, b := redeemRaw(e.origin, "", tokDis); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "window_invalid") {
		t.Fatalf("disable during window: %d %s", r.StatusCode, b)
	}
	e.update("alice", func(u *store.User) { u.Disabled = false })

	// (c) TOTP reset during window.
	reopenAlice()
	tokReset := aliceTok("app/db-pass")
	e.update("alice", func(u *store.User) { u.TOTP = store.TOTP{} })
	if r, b := redeemRaw(e.origin, "", tokReset); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "window_invalid") {
		t.Fatalf("TOTP reset during window: %d %s", r.StatusCode, b)
	}
	// Restore alice's TOTP for unpair tests.
	alice = e.client()
	aliceSecret, _ = alice.enroll("alice")

	// (d) Self unpair via DELETE /api/auth/telegram during window purges active tickets and window.
	reopenAlice()
	tokUnpair := aliceTok("app/db-pass")
	expect(t, alice.do(http.MethodDelete, "/api/auth/telegram", ""), http.StatusNoContent, "")
	if r, b := redeemRaw(e.origin, "", tokUnpair); r.StatusCode != http.StatusForbidden || !strings.Contains(string(b), "invalid_link") {
		t.Fatalf("unpair during window: %d %s", r.StatusCode, b)
	}
	from = tg.sentLen()
	tg.sendPrivate(botToken, 700, "Alice", "alice_tg", "/secret app/db-pass")
	_, pos = tg.waitSent(t, from, func(m tgSentRec) bool { return m.Chat == 700 && strings.Contains(m.Text, "Pair your Telegram account") })

	// (e) Super-admin unpairs bob (cluster admin is refused).
	stepUp(cadmin, cadminSecret)
	expect(t, cadmin.do(http.MethodDelete, "/api/admin/users/bob/telegram", ""), http.StatusForbidden, "admin_required")
	stepUp(root, root.totp)
	expect(t, root.do(http.MethodDelete, "/api/admin/users/bob/telegram", ""), http.StatusNoContent, "")
	if stBob := bob.do(http.MethodGet, "/api/auth/telegram", ""); stBob.json()["paired"] != false {
		t.Fatalf("bob still paired after admin unpair: %s", stBob.body)
	}

	// 13. Deleting a paired user via aiUsers.Delete unpairs them.
	pairUser(bob, bobSecret, 800, "Bob", "bob_tg")
	stepUp(root, root.totp)
	expect(t, root.do(http.MethodDelete, "/api/admin/users/bob", ""), http.StatusNoContent, "")
	if _, found, _ := e.app.alerts.PairingByTG(t.Context(), 800); found {
		t.Fatal("deleted user kept Telegram pairing")
	}

	// 14. Per-IP rate limit on public POST /api/auth/telegram-secret (after 20 calls -> 429 + Retry-After).
	e.clock.Advance(2 * time.Minute)
	for range telegramRedeemPerMinute {
		r, _ := redeemRaw(e.origin, "", "missing")
		if r.StatusCode != http.StatusForbidden {
			t.Fatalf("expected 403 before IP limit, got %d", r.StatusCode)
		}
	}
	rLim, _ := redeemRaw(e.origin, "", "missing")
	if rLim.StatusCode != http.StatusTooManyRequests || rLim.Header.Get("Retry-After") == "" {
		t.Fatalf("expected 429 with Retry-After, got %d %q", rLim.StatusCode, rLim.Header.Get("Retry-After"))
	}

	// Audit log must NEVER contain pair codes, OTPs, Secret tokens, or Secret values!
	auditText := e.audit.String()
	for _, secret := range []string{pairCode, tgOTP, tok1, "pw-primary", "pw-remote", wantVal, wantRemVal} {
		if strings.Contains(auditText, secret) {
			t.Fatalf("audit log leaked %q!", secret)
		}
	}
}

func TestTelegramObjectsModeHidesOwnSecretsAndPrivateAssistant(t *testing.T) {
	primaryKube, reqMu, reqs := secretKubeServer(t, "obj")
	prov := &groupProvider{}

	// Shared-namespace objects mode: k9w runs in namespace "k9w" with release objects hidden (404).
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	cfg, err := config.Load([]string{
		"--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url", origin, "--listen", addr,
		"--feature-ai", "--feature-secret-reveal",
	}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Mode, cfg.UsersFile = config.ModeInCluster, ""
	cfg.ReleaseObjects, cfg.ReleaseNamespace, cfg.ReleaseName, cfg.ReleaseFullname = true, "k9w", "k9w", "k9w"
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: primaryKube.URL}, "primary", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	ub := store.NewMemoryBackend()
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	ab := &syncBuffer{}
	a, err := New(context.Background(), cfg, Deps{
		Factory: f, UsersBackend: ub, KeysBackend: store.NewMemoryBackend(), ClusterTest: fakeClusterTest,
		Audit: ab, Now: clk.Now, PasswordParams: cheap, Version: "v0.0.0-test",
		AIConfig: testAIConfig(t), AIProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	openPrimary(t, a, cfg.Groups)
	srv.Config.Handler = a.Server.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	e := &env{t: t, srv: srv, origin: origin, app: a, clock: clk, audit: ab, users: signedUsers(t, a, ub)}

	e.addUser("alice", "k9w:editor")
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectGroup, Name: "k9w:super-admin", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "alice", Role: clusters.RoleAdmin},
	}); err != nil {
		t.Fatal(err)
	}
	alice := e.client()
	alice.enroll("alice")
	acct, err := e.app.Auth.Account(t.Context(), "alice")
	if err != nil {
		t.Fatal(err)
	}
	// Enable privateSecrets, pair alice, open window, issue ticket for k9w-keys in k9w's shared namespace ("k9w").
	st, _ := e.app.alerts.Settings(t.Context(), clusters.DefaultID)
	st.PrivateSecrets = true
	_, _ = e.app.alerts.PutSettings(t.Context(), clusters.DefaultID, st)
	code, _, _ := e.app.alerts.StartPairing(t.Context(), "alice", acct.ID)
	_, _, _ = e.app.alerts.ClaimPairCode(t.Context(), code, 700, "alice_tg", "Alice")
	if _, err := e.app.alerts.ConfirmPairing(t.Context(), "alice", acct.ID, 700); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.alerts.OpenAuthWindow(t.Context(), alerts.AuthWindow{
		Username: "alice", UserID: acct.ID, TGUserID: 700, Epoch: acct.SessionEpoch, TOTPHash: acct.TOTPFingerprint,
	}); err != nil {
		t.Fatal(err)
	}
	tok, _, err := e.app.alerts.CreateSecretTicket(t.Context(), alerts.SecretTicket{
		Username: "alice", UserID: acct.ID, TGUserID: 700, Epoch: acct.SessionEpoch, TOTPHash: acct.TOTPFingerprint,
		Cluster: clusters.DefaultID, Namespace: "k9w", Name: "k9w-keys",
	})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/auth/telegram-secret", strings.NewReader(`{"token":"`+tok+`"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Origin", e.origin)
	r, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(r.Body)
	r.Body.Close()
	if r.StatusCode != http.StatusNotFound || strings.Contains(string(body), "pw-obj") {
		t.Fatalf("objects mode k9w-keys should be 404 hidden, got %d %s", r.StatusCode, body)
	}

	// Private-chat assistant question (ADR item 4): runs as alice's own identity, refuses Secrets & captures RefusedSecret.
	ga := groupAssistant{cfg: cfg, reg: e.app.Clusters, ai: e.app.ai}
	kid := acct.Identity()
	ans := ga.Ask(t.Context(), alerts.Question{
		Cluster: clusters.DefaultID, PrivateUser: &kid, PrivateSecrets: true, Text: "inspect secret web/db", Asker: "telegram-user-alice",
	})
	if ans.RefusedSecret == nil || ans.RefusedSecret.Namespace != "web" || ans.RefusedSecret.Name != "db" {
		t.Fatalf("expected RefusedSecret web/db, got %+v", ans)
	}
	// A change asked for in the private chat waits in alice's own conversation, which the web UI opens.
	prov.mu.Lock()
	prov.propose = `{"kind":"delete","gvr":"v1/pods","namespace":"app","name":"api-0","reason":"stuck","risk":"","undo":""}`
	prov.mu.Unlock()
	ans = ga.Ask(t.Context(), alerts.Question{Cluster: clusters.DefaultID, PrivateUser: &kid, Text: "delete pod api-0", Asker: "telegram-user-alice"})
	if ans.Proposal == nil || ans.Proposal.Name != "api-0" || ans.Conv == "" {
		t.Fatalf("expected a proposal, got %+v", ans)
	}
	if r := alice.do(http.MethodGet, "/api/ai/conversations/"+ans.Conv, ""); r.status != http.StatusOK || !strings.Contains(string(r.body), ans.Proposal.ID) {
		t.Fatalf("the web UI does not show the proposal: %d %s", r.status, r.body)
	}
	// Check privateReader error branches: user with no access to cluster, and Factory.For failure.
	noAccessID := kube.Identity{Username: "nobody", Groups: []string{"no-group"}}
	ansDenied := ga.Ask(t.Context(), alerts.Question{Cluster: "unknown-cluster", PrivateUser: &noAccessID, Text: "hi"})
	if !strings.Contains(ansDenied.Text, "no access") && !strings.Contains(ansDenied.Text, "do not have access") {
		t.Fatalf("expected no access answer: %+v", ansDenied)
	}
	// A viewer may read the cluster, but not use the assistant: the web UI refuses
	// them, so the private chat must too.
	viewer := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	if got := ga.Ask(t.Context(), alerts.Question{Cluster: clusters.DefaultID, PrivateUser: &viewer, Text: "hi"}); !strings.Contains(got.Text, "may not use the assistant") {
		t.Fatalf("a viewer reached the assistant through Telegram: %+v", got)
	}
	badForID := kube.Identity{Username: "alice", Groups: []string{"k9w:super-admin"}, Dev: true}
	if _, _, _, err := ga.privateReader(clusters.DefaultID, badForID, true, nil); err == nil {
		t.Fatal("expected Factory.For error for Dev identity on non-dev factory")
	}
	// Verify no request to /secrets reached Kubernetes!
	reqMu.Lock()
	for _, line := range *reqs {
		if strings.Contains(line, "/secrets/") {
			t.Fatalf("private assistant reached Kubernetes secrets: %s", line)
		}
	}
	reqMu.Unlock()
}

func TestTelegramAPIErrorAndEdgeCoverage(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, "--feature-secret-reveal")
	e.addUser("root", "k9w:super-admin")
	e.addUser("alice", "k9w:editor")
	e.addUser("nototp", "k9w:viewer")
	root := e.client()
	root.enroll("root")
	alice := e.client()
	aliceSecret, _ := alice.enroll("alice")

	// Method-not-allowed (405) on all 4 routes.
	expect(t, alice.do(http.MethodPut, "/api/auth/telegram", `{}`), http.StatusMethodNotAllowed, "method_not_allowed")
	expect(t, alice.do(http.MethodGet, "/api/auth/telegram/code", ""), http.StatusMethodNotAllowed, "method_not_allowed")
	expect(t, alice.do(http.MethodGet, "/api/auth/telegram/confirm", ""), http.StatusMethodNotAllowed, "method_not_allowed")
	expect(t, alice.do(http.MethodGet, "/api/auth/telegram-secret", ""), http.StatusMethodNotAllowed, "method_not_allowed")

	// Unauthenticated GET /api/auth/telegram.
	anon := e.client()
	expect(t, anon.do(http.MethodGet, "/api/auth/telegram", ""), http.StatusUnauthorized, "unauthenticated")

	// Missing Origin / bad CSRF / unauthenticated on authedWrite.
	reqNoOrig, _ := http.NewRequest(http.MethodPost, e.srv.URL+"/api/auth/telegram/code", strings.NewReader(`{}`))
	reqNoOrig.Header.Set("Content-Type", "application/json")
	if r, err := http.DefaultClient.Do(reqNoOrig); err != nil || r.StatusCode != http.StatusForbidden {
		t.Fatalf("missing origin authedWrite: %v %v", r, err)
	}
	// Unauthenticated and bad-CSRF rejections on all authedWrite endpoints.
	expect(t, anon.post("/api/auth/telegram/code", `{}`), http.StatusUnauthorized, "unauthenticated")
	expect(t, anon.do(http.MethodDelete, "/api/auth/telegram", ""), http.StatusUnauthorized, "unauthenticated")
	expect(t, anon.do(http.MethodDelete, "/api/auth/telegram/code", ""), http.StatusUnauthorized, "unauthenticated")
	expect(t, anon.post("/api/auth/telegram/confirm", `{"tgUserId":700}`), http.StatusUnauthorized, "unauthenticated")
	// Authenticated request with wrong CSRF token fails CheckCSRF.
	savedCSRF := alice.csrf
	alice.csrf = "wrong-csrf-token"
	expect(t, alice.do(http.MethodDelete, "/api/auth/telegram", ""), http.StatusForbidden, "csrf_failed")
	alice.csrf = savedCSRF
	// Authenticated session (warm user cache) when direct Account lookup sees user disabled -> 401 on GET and authedWrite.
	expect(t, alice.me(), http.StatusOK, "")
	e.update("alice", func(u *store.User) { u.Disabled = true })
	expect(t, alice.do(http.MethodGet, "/api/auth/telegram", ""), http.StatusUnauthorized, "unauthenticated")
	expect(t, alice.do(http.MethodDelete, "/api/auth/telegram", ""), http.StatusUnauthorized, "unauthenticated")
	e.update("alice", func(u *store.User) { u.Disabled = false })
	// Bad Content-Type and bad JSON and missing tgUserId on confirm & redeem.
	e.clock.Advance(35 * time.Second)
	expect(t, alice.post("/api/auth/stepup", `{"code":"`+e.code(aliceSecret)+`"}`), http.StatusOK, "")
	expect(t, alice.me(), http.StatusOK, "")
	expect(t, alice.post("/api/auth/telegram/confirm", `{}`, "Content-Type", "text/plain"), http.StatusUnsupportedMediaType, "unsupported_media_type")
	expect(t, alice.post("/api/auth/telegram/confirm", `{bad`), http.StatusBadRequest, "bad_request")
	expect(t, alice.post("/api/auth/telegram/confirm", `{"tgUserId":0}`), http.StatusBadRequest, "bad_request")
	expect(t, alice.post("/api/auth/telegram/confirm", `{"tgUserId":700}`), http.StatusNotFound, "no_pending_pair")
	expect(t, alice.post("/api/auth/telegram-secret", `{bad`), http.StatusBadRequest, "bad_request")

	// Start code, confirm before claimed -> 409 pair_not_claimed.
	expect(t, alice.post("/api/auth/telegram/code", `{}`), http.StatusOK, "")
	expect(t, alice.post("/api/auth/telegram/confirm", `{"tgUserId":700}`), http.StatusConflict, "pair_not_claimed")

	// alertsAuth error mapping (Account & VerifyTOTP for inactive, not enrolled, wrong OTP, transient error).
	aa := alertsAuth{svc: e.app.Auth}
	if _, err := aa.Account(ctx, "nobody"); !errors.Is(err, alerts.ErrAccountInactive) {
		t.Fatalf("Account nobody: %v", err)
	}
	if _, err := aa.VerifyTOTP(ctx, "nototp", "123456"); !errors.Is(err, alerts.ErrTOTPNotEnrolled) {
		t.Fatalf("VerifyTOTP nototp: %v", err)
	}
	if _, err := aa.VerifyTOTP(ctx, "alice", "000000"); !errors.Is(err, alerts.ErrInvalidOTP) {
		t.Fatalf("VerifyTOTP wrong: %v", err)
	}
	if _, err := aa.VerifyTOTP(ctx, "nobody", "123456"); !errors.Is(err, alerts.ErrAccountInactive) {
		t.Fatalf("VerifyTOTP nobody: %v", err)
	}
	// Valid VerifyTOTP through alertsAuth.
	e.clock.Advance(35 * time.Second)
	if info, err := aa.VerifyTOTP(ctx, "alice", e.code(aliceSecret)); err != nil || info.Username != "alice" {
		t.Fatalf("VerifyTOTP valid: %+v %v", info, err)
	}
	// Backend store failure through alertsAuth -> propagates non-sentinel error.
	badKeys, _ := store.LoadOrCreateKeys(ctx, store.NewMemoryBackend())
	badSvc, _ := auth.New(auth.Options{Users: failingUsersStore{}, Keys: badKeys, ExternalOrigin: e.origin, PasswordParams: cheap})
	badAA := alertsAuth{svc: badSvc}
	if _, err := badAA.Account(ctx, "alice"); err == nil || errors.Is(err, alerts.ErrAccountInactive) {
		t.Fatalf("badAA Account: %v", err)
	}
	if _, err := badAA.VerifyTOTP(ctx, "alice", "123456"); err == nil || errors.Is(err, alerts.ErrAccountInactive) {
		t.Fatalf("badAA VerifyTOTP: %v", err)
	}

	// pairErr mappings for every error type.
	tg := &telegramAPI{log: slog.New(slog.DiscardHandler)}
	for _, tc := range []struct {
		err  error
		code string
	}{
		{alerts.ErrAlreadyPaired, "already_paired"},
		{alerts.ErrNoPendingPair, "no_pending_pair"},
		{alerts.ErrPairNotClaimed, "pair_not_claimed"},
		{alerts.ErrPairMismatch, "pair_mismatch"},
		{alerts.ErrPrivateFull, "storage_full"},
		{alerts.ErrNoTokenKey, "unavailable"},
		{errors.New("other"), "unavailable"},
	} {
		if got := tg.pairErr(tc.err); got.Code != tc.code {
			t.Fatalf("pairErr(%v) = %q, want %q", tc.err, got.Code, tc.code)
		}
	}

	// Failing alerts store covers error paths on GET/DELETE/POST pairing, adminList, adminUnpair, and redeem.
	failAlerts, _ := alerts.New(alerts.Options{
		Backend: failingBackend{loadErr: errors.New("alerts store down")}, TokenKey: bytes.Repeat([]byte{0x11}, store.KeySize),
		Auth: aa, Now: e.clock.Now,
	})
	e.app.tgAPI.alerts = failAlerts
	expect(t, alice.do(http.MethodGet, "/api/auth/telegram", ""), http.StatusServiceUnavailable, "unavailable")
	expect(t, alice.do(http.MethodDelete, "/api/auth/telegram", ""), http.StatusServiceUnavailable, "unavailable")
	expect(t, alice.post("/api/auth/telegram/code", `{}`), http.StatusServiceUnavailable, "unavailable")
	expect(t, alice.do(http.MethodDelete, "/api/auth/telegram/code", ""), http.StatusServiceUnavailable, "unavailable")
	expect(t, alice.post("/api/auth/telegram-secret", `{"token":"abc"}`), http.StatusServiceUnavailable, "unavailable")
	expect(t, root.do(http.MethodGet, "/api/admin/telegram/pairings", ""), http.StatusServiceUnavailable, "unavailable")
	e.clock.Advance(35 * time.Second)
	expect(t, root.post("/api/auth/stepup", `{"code":"`+e.code(root.totp)+`"}`), http.StatusOK, "")
	expect(t, root.me(), http.StatusOK, "")
	expect(t, root.do(http.MethodDelete, "/api/admin/users/alice/telegram", ""), http.StatusServiceUnavailable, "unavailable")

	// ValidateWindow error during redeem (ticket consumed from working alerts, then Auth.Account returns ErrUnavailable).
	e2 := newEnv(t, "--feature-secret-reveal")
	e2.addUser("alice", "k9w:admin")
	a2 := e2.client()
	a2.enroll("alice")
	acct2, _ := e2.app.Auth.Account(ctx, "alice")
	tok2, _, err := e2.app.alerts.CreateSecretTicket(ctx, alerts.SecretTicket{
		Username: "alice", UserID: acct2.ID, TGUserID: 700, Epoch: acct2.SessionEpoch, TOTPHash: acct2.TOTPFingerprint,
		Cluster: clusters.DefaultID, Namespace: "app", Name: "db",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Replace alerts service's Auth with failing auth after ticket exists by testing through a dedicated telegramAPI.
	bMem := store.NewMemoryBackend()
	alFailAuth, _ := alerts.New(alerts.Options{Backend: bMem, TokenKey: bytes.Repeat([]byte{0x22}, store.KeySize), Auth: badAA, Now: e2.clock.Now})
	cFail, _, _ := alFailAuth.StartPairing(ctx, "alice", "u1")
	_, _, _ = alFailAuth.ClaimPairCode(ctx, cFail, 700, "alice_tg", "Alice")
	_, _ = alFailAuth.ConfirmPairing(ctx, "alice", "u1", 700)
	tFail, _, _ := alFailAuth.CreateSecretTicket(ctx, alerts.SecretTicket{Username: "alice", UserID: "u1", TGUserID: 700, Epoch: 1, TOTPHash: "fp", Cluster: "default", Namespace: "app", Name: "s"})
	tgFail := &telegramAPI{alerts: alFailAuth, svc: e2.app.Auth, srv: e2.app.Server, audit: audit.Nop{}, now: e2.clock.Now, log: slog.New(slog.DiscardHandler), redeemLimit: newNetLimiter(20, time.Minute)}
	wFail := httptest.NewRecorder()
	rFail := httptest.NewRequest(http.MethodPost, "/api/auth/telegram-secret", strings.NewReader(`{"token":"`+tFail+`"}`))
	rFail.Header.Set("Origin", e2.origin)
	rFail.Header.Set("Content-Type", "application/json")
	tgFail.handleRedeemSecret(wFail, rFail)
	if wFail.Code != http.StatusServiceUnavailable {
		t.Fatalf("ValidateWindow store err: %d %s", wFail.Code, wFail.Body.String())
	}
	_ = tok2
}

type failingUsersStore struct{ store.Users }

func (failingUsersStore) Get(context.Context, string) (store.User, error) {
	return store.User{}, errors.New("users store down")
}
func (failingUsersStore) Update(context.Context, string, func(*store.User) error) (store.User, error) {
	return store.User{}, errors.New("users store down")
}

func jsonNum(n int64) string {
	b, _ := json.Marshal(n)
	return string(b)
}

func TestAdminUnpairPerChannelPreservesOtherChannel(t *testing.T) {
	ctx := t.Context()
	e := newEnv(t, "--feature-secret-reveal")
	e.addUser("root", "k9w:super-admin")
	e.addUser("alice", "k9w:viewer")
	root := e.client()
	root.enroll("root")
	alice := e.client()
	alice.enroll("alice")
	acct, err := e.app.Auth.Account(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}

	bMem := store.NewMemoryBackend()
	al, err := alerts.New(alerts.Options{
		Backend:  bMem,
		TokenKey: bytes.Repeat([]byte{0x33}, store.KeySize),
		Auth:     alertsAuth{svc: e.app.Auth},
		Now:      e.clock.Now,
	})
	if err != nil {
		t.Fatal(err)
	}
	e.app.tgAPI.alerts = al

	// Configure both Telegram and Mattermost channels so StartPairing permits
	// pairing alice on each channel independently.
	if err := al.SetChannels(ctx, clusters.DefaultID, alerts.ChannelsInput{Channels: []alerts.ChannelInput{
		{
			ID:      alerts.ChannelTelegram,
			Type:    alerts.ChannelTelegram,
			Enabled: true,
			Token:   "123456:AAAAAAAAAA_test_token",
		},
		{
			ID:        alerts.ChannelMattermost,
			Type:      alerts.ChannelMattermost,
			Enabled:   true,
			APIURL:    "http://127.0.0.1:8065",
			ChannelID: "abcdefghijklmnopqrstuvwxyz",
			Token:     "mm-bot-token",
		},
	}}, "root"); err != nil {
		t.Fatal(err)
	}

	// Pair alice on BOTH Telegram and Mattermost.
	codeTG, _, err := al.StartPairing(ctx, "alice", acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := al.ClaimPairCode(ctx, codeTG, 700, "alice_tg", "Alice"); err != nil {
		t.Fatal(err)
	}
	if _, err := al.ConfirmPairing(ctx, "alice", acct.ID, 700); err != nil {
		t.Fatal(err)
	}
	codeMM, _, err := al.StartPairing(ctx, "alice", acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := al.ClaimMMPairCode(ctx, codeMM, "mm-u-alice", "alice_mm", "bot-hash"); err != nil {
		t.Fatal(err)
	}
	if _, err := al.ConfirmMMPairing(ctx, "alice", acct.ID, "mm-u-alice"); err != nil {
		t.Fatal(err)
	}

	// Step up root once and unpair Telegram via HTTP DELETE /api/admin/users/alice/telegram: Mattermost MUST remain paired.
	e.clock.Advance(35 * time.Second)
	expect(t, root.post("/api/auth/stepup", `{"code":"`+e.code(root.totp)+`"}`), http.StatusOK, "")
	expect(t, root.me(), http.StatusOK, "")
	expect(t, root.do(http.MethodDelete, "/api/admin/users/alice/telegram", ""), http.StatusNoContent, "")
	listAfterTG, err := al.ListPairings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pAfterTG, ok := listAfterTG["alice"]
	if !ok || pAfterTG.TGUserID != 0 || pAfterTG.MMUserID != "mm-u-alice" {
		t.Fatalf("after Telegram unpair: %+v (ok=%v), want TG cleared and MM preserved", pAfterTG, ok)
	}

	// Re-pair Telegram, then unpair Mattermost via HTTP DELETE /api/admin/users/alice/mattermost: Telegram MUST remain paired.
	codeTG2, _, err := al.StartPairing(ctx, "alice", acct.ID)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := al.ClaimPairCode(ctx, codeTG2, 701, "alice_tg2", "Alice2"); err != nil {
		t.Fatal(err)
	}
	if _, err := al.ConfirmPairing(ctx, "alice", acct.ID, 701); err != nil {
		t.Fatal(err)
	}

	expect(t, root.do(http.MethodDelete, "/api/admin/users/alice/mattermost", ""), http.StatusNoContent, "")
	listAfterMM, err := al.ListPairings(ctx)
	if err != nil {
		t.Fatal(err)
	}
	pAfterMM, ok := listAfterMM["alice"]
	if !ok || pAfterMM.TGUserID != 701 || pAfterMM.MMUserID != "" {
		t.Fatalf("after Mattermost unpair: %+v (ok=%v), want MM cleared and TG preserved", pAfterMM, ok)
	}
}
