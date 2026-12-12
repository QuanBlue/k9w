package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/alerts"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/coder/websocket"
	"k8s.io/client-go/rest"
)

const (
	appMMToken  = "mm-app-secret-token-value-9876543210"
	appMMChanID = "a1b2c3d4e5f6g7h8i9j0k1l2m3"
	appMMBotID  = "botid000000000000000000001"
	appMMUserID = "usrid000000000000000000001"
	appMMDMChan = "dmchn000000000000000000001"
)

type mmAppStub struct {
	srv      *httptest.Server
	mu       sync.Mutex
	posts    []string
	postFail bool
	chanFail int
	meFail   int
	wsQueue  chan []byte
}

func newMMAppStub(t *testing.T) *mmAppStub {
	t.Helper()
	s := &mmAppStub{wsQueue: make(chan []byte, 32)}
	s.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+appMMToken {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = io.WriteString(w, `{"id":"api.context.session_expired.app_error","message":"bad token"}`)
			return
		}
		if r.URL.Path == "/api/v4/websocket" {
			conn, err := websocket.Accept(w, r, nil)
			if err != nil {
				return
			}
			defer conn.CloseNow()
			readCtx := conn.CloseRead(r.Context())
			_ = conn.Write(readCtx, websocket.MessageText, []byte(`{"event":"hello","broadcast":{"user_id":"`+appMMBotID+`"}}`))
			for {
				select {
				case <-readCtx.Done():
					return
				case raw := <-s.wsQueue:
					if err := conn.Write(readCtx, websocket.MessageText, raw); err != nil {
						return
					}
				}
			}
		}
		w.Header().Set("Content-Type", "application/json")
		s.mu.Lock()
		meFail, chanFail, postFail := s.meFail, s.chanFail, s.postFail
		s.mu.Unlock()
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/users/me":
			if meFail != 0 {
				w.WriteHeader(meFail)
				_, _ = io.WriteString(w, `{"id":"auth_err","message":"bad"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": appMMBotID, "username": "k9w_mm_bot", "is_bot": true})
		case r.Method == http.MethodGet && r.URL.Path == "/api/v4/channels/"+appMMChanID:
			if chanFail != 0 {
				w.WriteHeader(chanFail)
				_, _ = io.WriteString(w, `{"id":"cap_chan","message":"denied"}`)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"id": appMMChanID, "name": "ops", "display_name": "Ops Alerts", "type": "O"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/channels/direct":
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": appMMDMChan, "type": "D"})
		case r.Method == http.MethodPost && r.URL.Path == "/api/v4/posts":
			if postFail {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"message":"post failed"}`)
				return
			}
			var in struct {
				Message string `json:"message"`
			}
			_ = json.NewDecoder(r.Body).Decode(&in)
			s.mu.Lock()
			s.posts = append(s.posts, in.Message)
			id := len(s.posts)
			s.mu.Unlock()
			w.WriteHeader(http.StatusCreated)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "p" + strings.Repeat("0", 24) + string(rune('0'+id%10)), "message": in.Message})
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, `{"status":"OK"}`)
		}
	}))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *mmAppStub) wsURL() string {
	return "ws" + strings.TrimPrefix(s.srv.URL, "http") + "/api/v4/websocket"
}

func (s *mmAppStub) allPosts() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.posts...)
}

func (s *mmAppStub) waitPost(t *testing.T, substr string) {
	t.Helper()
	for end := time.Now().Add(8 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		for _, p := range s.allPosts() {
			if strings.Contains(p, substr) {
				return
			}
		}
	}
	t.Fatalf("no MM post containing %q in %q", substr, s.allPosts())
}

func TestMattermostAdminAPIAndDelivery(t *testing.T) {
	tg, mm, prov := newTGStub(t), newMMAppStub(t), &groupProvider{}
	e, _, logs := newAlertsEnv(t, tg, prov)
	var bodies []string
	keep := func(r resp) resp { bodies = append(bodies, string(r.body)); return r }

	e.addUser("root", "k9w:super-admin")
	e.addUser("cadmin", "k9w:viewer")
	e.addUser("bob", "k9w:viewer")
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectGroup, Name: "k9w:super-admin", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "cadmin", Role: clusters.RoleClusterAdmin},
		{Subject: clusters.SubjectUser, Name: "bob", Role: clusters.RoleViewer},
	}); err != nil {
		t.Fatal(err)
	}
	root := e.client()
	root.enroll("root")
	cadmin := e.client()
	cadmin.enroll("cadmin")
	bob := e.client()
	bob.enroll("bob")

	// Guards: viewer and cluster-admin cannot manage Mattermost config or change delivery.
	for _, r := range []resp{
		bob.do("PUT", defaultAlertsPath+"/mattermost", `{}`),
		bob.do("DELETE", defaultAlertsPath+"/mattermost", ""),
		bob.post(defaultAlertsPath+"/mattermost/test", `{}`),
		cadmin.do("PUT", defaultAlertsPath+"/mattermost", `{}`),
		cadmin.do("DELETE", defaultAlertsPath+"/mattermost", ""),
		cadmin.post(defaultAlertsPath+"/mattermost/test", `{}`),
	} {
		expect(t, keep(r), http.StatusForbidden, "admin_required")
	}
	// Cluster admin cannot change delivery, but submitting unchanged delivery ("") works.
	expect(t, keep(cadmin.do("PUT", defaultAlertsPath+"/settings", `{"delivery":"mattermost"}`)), http.StatusForbidden, "cluster_admin_required")
	expect(t, keep(cadmin.do("PUT", defaultAlertsPath+"/settings", `{"delivery":"telegram"}`)), http.StatusForbidden, "cluster_admin_required")
	expect(t, keep(cadmin.do("PUT", defaultAlertsPath+"/settings", `{"delivery":""}`)), http.StatusOK, "")

	// Unknown cluster -> 404.
	expect(t, keep(root.do("PUT", "/api/admin/clusters/missing/alerts/mattermost", `{}`)), http.StatusNotFound, "unknown_cluster")
	expect(t, keep(root.do("DELETE", "/api/admin/clusters/missing/alerts/mattermost", "")), http.StatusNotFound, "unknown_cluster")
	expect(t, keep(root.post("/api/admin/clusters/missing/alerts/mattermost/test", `{}`)), http.StatusNotFound, "unknown_cluster")

	// Bad JSON and validation errors -> 400 invalid_mattermost.
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/mattermost", `{bad`)), http.StatusBadRequest, "invalid_mattermost")
	expect(t, keep(root.post(defaultAlertsPath+"/mattermost/test", `{bad`)), http.StatusBadRequest, "invalid_mattermost")
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/mattermost", `{"apiUrl":"http://chat.example.com","channelId":"`+appMMChanID+`","token":"`+appMMToken+`"}`)), http.StatusBadRequest, "invalid_mattermost")
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/mattermost", `{"apiUrl":"`+mm.srv.URL+`","channelId":"bad","token":"`+appMMToken+`"}`)), http.StatusBadRequest, "invalid_mattermost")
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/settings", `{"delivery":"invalid"}`)), http.StatusBadRequest, "invalid_settings")

	// Test before saving (unsaved candidate) -> ok:true with botName & channelName, posts NOTHING.
	r := keep(root.post(defaultAlertsPath+"/mattermost/test", `{"apiUrl":"`+mm.srv.URL+`","channelId":"`+appMMChanID+`","token":"`+appMMToken+`"}`))
	tj := r.json()
	if r.status != http.StatusOK || tj["ok"] != true || tj["botName"] != "k9w_mm_bot" || tj["channelName"] != "Ops Alerts" {
		t.Fatalf("test before save: %d %s", r.status, r.body)
	}
	if len(mm.allPosts()) != 0 {
		t.Fatalf("mattermost/test posted messages: %q", mm.allPosts())
	}

	// Test failure modes: channel 403 keeps botName; users/me 401 omits botName.
	mm.mu.Lock()
	mm.chanFail = http.StatusForbidden
	mm.mu.Unlock()
	r = keep(root.post(defaultAlertsPath+"/mattermost/test", `{"apiUrl":"`+mm.srv.URL+`","channelId":"`+appMMChanID+`","token":"`+appMMToken+`"}`))
	tj = r.json()
	if r.status != http.StatusOK || tj["ok"] != false || tj["botName"] != "k9w_mm_bot" || !strings.Contains(tj["error"].(string), "missing capability") {
		t.Fatalf("test 403: %d %s", r.status, r.body)
	}
	mm.mu.Lock()
	mm.chanFail = 0
	mm.meFail = http.StatusUnauthorized
	mm.mu.Unlock()
	r = keep(root.post(defaultAlertsPath+"/mattermost/test", `{"apiUrl":"`+mm.srv.URL+`","channelId":"`+appMMChanID+`","token":"`+appMMToken+`"}`))
	tj = r.json()
	if r.status != http.StatusOK || tj["ok"] != false || tj["botName"] != nil {
		t.Fatalf("test 401: %d %s", r.status, r.body)
	}
	mm.mu.Lock()
	mm.meFail = 0
	mm.mu.Unlock()

	// Save Mattermost config via PUT, then update URL without resending token (keeps stored token).
	r = keep(root.do("PUT", defaultAlertsPath+"/mattermost", `{"apiUrl":"`+mm.srv.URL+`","wsUrl":"`+mm.wsURL()+`","channelId":"`+appMMChanID+`","token":"`+appMMToken+`"}`))
	v := r.json()
	mmv, _ := v["mattermost"].(map[string]any)
	if r.status != http.StatusOK || mmv["configured"] != true || mmv["source"] != "web" || mmv["channelId"] != appMMChanID {
		t.Fatalf("PUT mattermost: %d %s", r.status, r.body)
	}
	r = keep(root.do("PUT", defaultAlertsPath+"/mattermost", `{"apiUrl":"`+mm.srv.URL+`","wsUrl":"`+mm.wsURL()+`","channelId":"`+appMMChanID+`","token":""}`))
	if r.status != http.StatusOK {
		t.Fatalf("PUT mattermost keep token: %d %s", r.status, r.body)
	}

	// Set delivery = mattermost and send test alert -> lands in Mattermost only!
	expect(t, keep(root.do("PUT", defaultAlertsPath+"/settings", `{"delivery":"mattermost"}`)), http.StatusOK, "")
	expect(t, keep(root.post(defaultAlertsPath+"/test", `{}`)), http.StatusNoContent, "")
	mm.waitPost(t, "k9w test message")

	// Delete Mattermost config -> clears MM, and POST .../test now returns 409 not_linked with generic channel message.
	r = keep(root.do("DELETE", defaultAlertsPath+"/mattermost", ""))
	if r.status != http.StatusOK || r.json()["mattermost"].(map[string]any)["configured"] != false {
		t.Fatalf("DELETE mattermost: %d %s", r.status, r.body)
	}
	r = keep(root.post(defaultAlertsPath+"/test", `{}`))
	expect(t, r, http.StatusConflict, "not_linked")
	if !strings.Contains(string(r.body), "no alert channel") {
		t.Fatalf("expected generic not_linked message for MM delivery, got %s", r.body)
	}

	// Token must NEVER appear in any response body or log!
	for _, b := range bodies {
		if strings.Contains(b, appMMToken) {
			t.Fatalf("HARD RULE 4 VIOLATED: MM token leaked in HTTP response: %s", b)
		}
	}
	if strings.Contains(logs.String(), appMMToken) {
		t.Fatalf("HARD RULE 4 VIOLATED: MM token leaked in logs")
	}
}

func TestMattermostAlertsAPIErrorBranches(t *testing.T) {
	ctx := t.Context()
	log := slog.New(slog.DiscardHandler)
	e := newClusterEnv(t)
	e.addUser("root", "k9w:super-admin")
	root := e.client()
	root.enroll("root")
	var superCtx context.Context
	probe := httptest.NewRequest(http.MethodGet, e.origin+"/api/admin/probe", nil)
	cname, _ := e.app.Auth.Cookie()
	probe.AddCookie(&http.Cookie{Name: cname, Value: root.cookie})
	e.app.Auth.AdminOnly(false, func(w http.ResponseWriter, r *http.Request, _ auth.Session) error {
		superCtx = r.Context()
		return nil
	}).ServeHTTP(httptest.NewRecorder(), probe)
	adminReq := func(method, target, body string) *http.Request {
		var rdr io.Reader
		if body != "" {
			rdr = strings.NewReader(body)
		}
		req := httptest.NewRequest(method, target, rdr)
		req.SetPathValue("id", clusters.DefaultID)
		return req.WithContext(superCtx)
	}

	// alerts == nil -> errAlertsOff on all 3 MM routes.
	offAPI := &alertsAPI{reg: e.app.Clusters, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, limit: newNetLimiter(alertTestsPerMinute, time.Minute)}
	if err := offAPI.putMattermost(httptest.NewRecorder(), adminReq(http.MethodPut, defaultAlertsPath+"/mattermost", `{}`), auth.Session{}); err != errAlertsOff {
		t.Fatalf("off putMattermost: %v", err)
	}
	if err := offAPI.deleteMattermost(httptest.NewRecorder(), adminReq(http.MethodDelete, defaultAlertsPath+"/mattermost", ""), auth.Session{}); err != errAlertsOff {
		t.Fatalf("off deleteMattermost: %v", err)
	}
	if err := offAPI.testMattermost(httptest.NewRecorder(), adminReq(http.MethodPost, defaultAlertsPath+"/mattermost/test", `{}`), auth.Session{}); err != errAlertsOff {
		t.Fatalf("off testMattermost: %v", err)
	}

	// Rate limit on testMattermost, ErrTokenFromFile (409), ErrNoTokenKey (501), store error (503).
	mmDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(mmDir, clusters.DefaultID), []byte(appMMToken), 0o600)
	fileSvc, _ := alerts.New(alerts.Options{Backend: store.NewMemoryBackend(), MMTokensDir: mmDir, TokenKey: bytes.Repeat([]byte{1}, store.KeySize)})
	fileAPI := &alertsAPI{alerts: fileSvc, reg: e.app.Clusters, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log, limit: newNetLimiter(1, time.Minute)}
	var ae *auth.Error
	err := fileAPI.putMattermost(httptest.NewRecorder(), adminReq(http.MethodPut, defaultAlertsPath+"/mattermost", `{"apiUrl":"https://chat.example.com","channelId":"`+appMMChanID+`","token":"`+appMMToken+`"}`), auth.Session{Username: "root"})
	if !errors.As(err, &ae) || ae.Code != "token_from_file" {
		t.Fatalf("token_from_file: %v", err)
	}
	// Rate limit on testMattermost (limit = 1).
	_ = fileAPI.testMattermost(httptest.NewRecorder(), adminReq(http.MethodPost, defaultAlertsPath+"/mattermost/test", `{}`), auth.Session{Username: "root"})
	err = fileAPI.testMattermost(httptest.NewRecorder(), adminReq(http.MethodPost, defaultAlertsPath+"/mattermost/test", `{}`), auth.Session{Username: "root"})
	if !errors.As(err, &ae) || ae.Code != "rate_limited" {
		t.Fatalf("testMattermost rate_limited: %v", err)
	}

	// ErrNoTokenKey -> 501 token_unavailable.
	noKeySvc, _ := alerts.New(alerts.Options{Backend: store.NewMemoryBackend()})
	noKeyAPI := &alertsAPI{alerts: noKeySvc, reg: e.app.Clusters, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log}
	err = noKeyAPI.putMattermost(httptest.NewRecorder(), adminReq(http.MethodPut, defaultAlertsPath+"/mattermost", `{"apiUrl":"https://chat.example.com","channelId":"`+appMMChanID+`","token":"`+appMMToken+`"}`), auth.Session{Username: "root"})
	if !errors.As(err, &ae) || ae.Code != "token_unavailable" {
		t.Fatalf("token_unavailable: %v", err)
	}

	// Failing store -> 503 unavailable on deleteMattermost & testMattermost.
	failSvc, _ := alerts.New(alerts.Options{Backend: failingBackend{loadErr: errors.New("down"), saveErr: errors.New("down")}, TokenKey: bytes.Repeat([]byte{2}, store.KeySize)})
	failAPI := &alertsAPI{alerts: failSvc, reg: e.app.Clusters, svc: e.app.Auth, audit: audit.New(io.Discard), now: time.Now, log: log}
	if err := failAPI.deleteMattermost(httptest.NewRecorder(), adminReq(http.MethodDelete, defaultAlertsPath+"/mattermost", ""), auth.Session{Username: "root"}); !errors.As(err, &ae) || ae.Status != http.StatusServiceUnavailable {
		t.Fatalf("fail deleteMattermost: %v", err)
	}
	if err := failAPI.testMattermost(httptest.NewRecorder(), adminReq(http.MethodPost, defaultAlertsPath+"/mattermost/test", `{}`), auth.Session{Username: "root"}); !errors.As(err, &ae) || ae.Status != http.StatusServiceUnavailable {
		t.Fatalf("fail testMattermost: %v", err)
	}
	_ = ctx
}

func TestMattermostPairingNoticesAndSecretRedeem(t *testing.T) {
	ctx := t.Context()
	kubeSrv, _, _ := secretKubeServer(t, "primary")
	mm := newMMAppStub(t)
	tg := newTGStub(t)

	logs := &syncBuffer{}
	e := newEnvDeps(t, "", func(d *Deps) {
		f, err := kube.NewImpersonatingFactory(&rest.Config{Host: kubeSrv.URL}, "primary", config.DefaultGroups, 0)
		if err != nil {
			t.Fatal(err)
		}
		d.Factory = f
		d.Logger = debugLogger(logs)
		d.TelegramAPI = tg.srv.URL
		d.AlertsTick = 20 * time.Millisecond
	}, "--feature-secret-reveal", "--alerts", "--alerts-mattermost-burst=100", "--alerts-mattermost-requests-per-minute=600", "--alerts-mattermost-posts-per-minute=200")
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("logs:\n%s", logs.String())
		}
	})

	e.addUser("root", "k9w:super-admin")
	e.addUser("alice", "k9w:admin")
	e.addUser("bob", "k9w:viewer")
	root := e.client()
	root.enroll("root")
	alice := e.client()
	aliceSecret, _ := alice.enroll("alice")
	bob := e.client()
	bob.enroll("bob")

	// Configure Mattermost-compatible bot on default cluster + enable privateSecrets + secretsInChat.
	expect(t, root.do("PUT", defaultAlertsPath+"/mattermost", `{"apiUrl":"`+mm.srv.URL+`","wsUrl":"`+mm.wsURL()+`","channelId":"`+appMMChanID+`","token":"`+appMMToken+`"}`), http.StatusOK, "")
	expect(t, root.do("PUT", defaultAlertsPath+"/settings", `{"delivery":"mattermost","privateSecrets":true,"secretsInChat":true}`), http.StatusOK, "")

	// Wait for MM WS hello so mmBots is populated.
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(20 * time.Millisecond) {
		r := alice.do(http.MethodGet, "/api/auth/telegram", "")
		if r.status == 200 && strings.Contains(string(r.body), `"k9w_mm_bot"`) {
			break
		}
	}

	// 1. Pair alice on Mattermost via Profile code + confirm with mmUserId.
	e.clock.Advance(35 * time.Second)
	expect(t, alice.post("/api/auth/stepup", `{"code":"`+e.code(aliceSecret)+`"}`), http.StatusOK, "")
	expect(t, alice.me(), http.StatusOK, "")
	codeR := alice.post("/api/auth/telegram/code", `{}`)
	expect(t, codeR, http.StatusOK, "")
	pairCode := codeR.json()["code"].(string)

	// Claim via alerts service (simulating DM `pair CODE`).
	if _, _, err := e.app.alerts.ClaimMMPairCode(ctx, pairCode, appMMUserID, "alice_mm", ""); err != nil {
		t.Fatalf("ClaimMMPairCode: %v", err)
	}
	// Passing both tgUserId and mmUserId -> 400.
	expect(t, alice.post("/api/auth/telegram/confirm", `{"tgUserId":123,"mmUserId":"`+appMMUserID+`"}`), http.StatusBadRequest, "bad_request")
	// Wrong mmUserId -> 409 pair_mismatch.
	expect(t, alice.post("/api/auth/telegram/confirm", `{"mmUserId":"wrong"}`), http.StatusConflict, "pair_mismatch")
	// Correct mmUserId -> 200 + sends NoticeMattermostPaired!
	confR := alice.post("/api/auth/telegram/confirm", `{"mmUserId":"`+appMMUserID+`"}`)
	expect(t, confR, http.StatusOK, "")
	mm.waitPost(t, "Mattermost-compatible account paired")

	// GET /api/auth/telegram shows mattermost.paired = true, paired (TG) = false, notices available & on.
	stR := alice.do(http.MethodGet, "/api/auth/telegram", "")
	stJ := stR.json()
	mmObj := stJ["mattermost"].(map[string]any)
	noticesObj := stJ["notices"].(map[string]any)
	if stJ["paired"] != false || mmObj["paired"] != true || mmObj["username"] != "alice_mm" || noticesObj["security"] != true || noticesObj["available"] != true {
		t.Fatalf("GET /api/auth/telegram after MM pair: %s", stR.body)
	}

	// 2. MM-only account can toggle security notices and send test notice (including 502 on MM failure).
	expect(t, alice.post("/api/auth/telegram/notices/test", `{}`), http.StatusNoContent, "")
	mm.waitPost(t, "account security notices — test message")

	mm.mu.Lock()
	mm.postFail = true
	mm.mu.Unlock()
	expect(t, alice.post("/api/auth/telegram/notices/test", `{}`), http.StatusBadGateway, "telegram_failed")
	mm.mu.Lock()
	mm.postFail = false
	mm.mu.Unlock()

	expect(t, alice.do(http.MethodPut, "/api/auth/telegram/notices", `{"security":false}`), http.StatusOK, "")
	expect(t, alice.do(http.MethodPut, "/api/auth/telegram/notices", `{"security":true}`), http.StatusOK, "")

	// 3. One-time Secret link redemption for Mattermost ticket (and never posting Secret value to MM).
	acct, err := e.app.Auth.Account(ctx, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.alerts.OpenMMAuthWindow(ctx, alerts.AuthWindow{
		Username: acct.Username, UserID: acct.ID, MMUserID: appMMUserID,
		Epoch: acct.SessionEpoch, TOTPHash: acct.TOTPFingerprint,
	}); err != nil {
		t.Fatal(err)
	}
	tokValid, _, err := e.app.alerts.CreateSecretTicket(ctx, alerts.SecretTicket{
		Username: acct.Username, UserID: acct.ID, MMUserID: appMMUserID,
		Epoch: acct.SessionEpoch, TOTPHash: acct.TOTPFingerprint,
		Cluster: clusters.DefaultID, Namespace: "app", Name: "db-pass",
	})
	if err != nil {
		t.Fatal(err)
	}
	redeemR := alice.post("/api/auth/telegram-secret", `{"token":"`+tokValid+`"}`)
	expect(t, redeemR, http.StatusOK, "")
	if !strings.Contains(string(redeemR.body), "password") {
		t.Fatalf("redeem Secret body: %s", redeemR.body)
	}
	// Ensure no Secret value was ever posted to Mattermost!
	for _, p := range mm.allPosts() {
		if strings.Contains(p, "pw-primary-app-db-pass") {
			t.Fatalf("HARD RULE 3 VIOLATED: Secret value posted to Mattermost: %s", p)
		}
	}
	// Lock MM window, then create a ticket against the closed window -> redemption returns 403 window_invalid.
	_, _ = e.app.alerts.LockMMWindow(ctx, acct.Username, appMMUserID)
	tokLocked, _, _ := e.app.alerts.CreateSecretTicket(ctx, alerts.SecretTicket{
		Username: acct.Username, UserID: acct.ID, MMUserID: appMMUserID,
		Epoch: acct.SessionEpoch, TOTPHash: acct.TOTPFingerprint,
		Cluster: clusters.DefaultID, Namespace: "app", Name: "db-pass",
	})
	expect(t, alice.post("/api/auth/telegram-secret", `{"token":"`+tokLocked+`"}`), http.StatusForbidden, "window_invalid")

	// 4. Dual pairing: also pair Telegram (requires TG token set on cluster), verify Admin pairings shows both,
	//    DELETE /api/auth/telegram preserves MM, then DELETE /api/auth/mattermost unpairs MM!
	expect(t, root.do("PUT", defaultAlertsPath+"/token", `{"token":"`+botToken+`"}`), http.StatusOK, "")
	codeTG := alice.post("/api/auth/telegram/code", `{}`).json()["code"].(string)
	_, _, _ = e.app.alerts.ClaimPairCode(ctx, codeTG, 700, "alice_tg", "Alice")
	expect(t, alice.post("/api/auth/telegram/confirm", `{"tgUserId":700}`), http.StatusOK, "")

	adminList := root.do(http.MethodGet, "/api/admin/telegram/pairings", "").json()
	alicePair := adminList["pairings"].(map[string]any)["alice"].(map[string]any)
	if alicePair["tgUserId"] != float64(700) || alicePair["mmUserId"] != appMMUserID {
		t.Fatalf("admin pairings missing dual fields: %v", alicePair)
	}

	// Advance past the 15-minute step-up window: pairing code creation now requires
	// step-up, while both DELETE /api/auth/telegram and DELETE /api/auth/mattermost
	// follow the identical rule (session + Origin + CSRF, no step-up).
	e.clock.Advance(16 * time.Minute)
	expect(t, alice.post("/api/auth/telegram/code", `{}`), http.StatusUnauthorized, "stepup_required")

	// DELETE /api/auth/telegram keeps Mattermost pairing!
	expect(t, alice.do(http.MethodDelete, "/api/auth/telegram", ""), http.StatusNoContent, "")
	stAfterTG := alice.do(http.MethodGet, "/api/auth/telegram", "").json()
	if stAfterTG["paired"] != false || stAfterTG["mattermost"].(map[string]any)["paired"] != true {
		t.Fatalf("DELETE /api/auth/telegram dropped MM: %v", stAfterTG)
	}

	// DELETE /api/auth/mattermost: method check, Origin, CSRF, session, and unpair + unpaired notice (no step-up, matching Telegram)!
	expect(t, alice.do(http.MethodGet, "/api/auth/mattermost", ""), http.StatusMethodNotAllowed, "method_not_allowed")
	reqNoOrig, _ := http.NewRequest(http.MethodDelete, e.srv.URL+"/api/auth/mattermost", nil)
	reqNoOrig.Header.Set("Origin", "https://evil.example")
	if rNoOrig, err := http.DefaultClient.Do(reqNoOrig); err != nil || rNoOrig.StatusCode != http.StatusForbidden {
		t.Fatalf("bad origin DELETE /api/auth/mattermost: %v %v", rNoOrig, err)
	} else {
		_ = rNoOrig.Body.Close()
	}
	savedCSRF := alice.csrf
	alice.csrf = "wrong-csrf"
	expect(t, alice.do(http.MethodDelete, "/api/auth/mattermost", ""), http.StatusForbidden, "csrf_failed")
	alice.csrf = savedCSRF
	unauth := e.client()
	expect(t, unauth.do(http.MethodDelete, "/api/auth/mattermost", ""), http.StatusUnauthorized, "unauthenticated")
	expect(t, alice.do(http.MethodDelete, "/api/auth/mattermost", ""), http.StatusNoContent, "")
	mm.waitPost(t, "Mattermost-compatible account unpaired")

	// 5. Admin unpair on MM-only and dual-paired users.
	// Pair bob MM-only, then admin unpairs bob.
	e.clock.Advance(35 * time.Second)
	expect(t, bob.post("/api/auth/stepup", `{"code":"`+e.code(bob.totp)+`"}`), http.StatusOK, "")
	expect(t, bob.me(), http.StatusOK, "")
	bobCode := bob.post("/api/auth/telegram/code", `{}`).json()["code"].(string)
	_, _, _ = e.app.alerts.ClaimMMPairCode(ctx, bobCode, "mmbob000000000000000000001", "bob_mm", "")
	expect(t, bob.post("/api/auth/telegram/confirm", `{"mmUserId":"mmbob000000000000000000001"}`), http.StatusOK, "")
	e.clock.Advance(35 * time.Second)
	expect(t, root.post("/api/auth/stepup", `{"code":"`+e.code(root.totp)+`"}`), http.StatusOK, "")
	expect(t, root.me(), http.StatusOK, "")
	expect(t, root.do(http.MethodDelete, "/api/admin/users/bob/telegram", ""), http.StatusNoContent, "")

	// Pair alice on BOTH again, then admin unpairs alice (covers dual adminUnpair detail branch).
	e.clock.Advance(35 * time.Second)
	expect(t, alice.post("/api/auth/stepup", `{"code":"`+e.code(aliceSecret)+`"}`), http.StatusOK, "")
	expect(t, alice.me(), http.StatusOK, "")
	cA1 := alice.post("/api/auth/telegram/code", `{}`).json()["code"].(string)
	_, _, _ = e.app.alerts.ClaimPairCode(ctx, cA1, 701, "alice_tg", "Alice")
	expect(t, alice.post("/api/auth/telegram/confirm", `{"tgUserId":701}`), http.StatusOK, "")
	cA2 := alice.post("/api/auth/telegram/code", `{}`).json()["code"].(string)
	_, _, _ = e.app.alerts.ClaimMMPairCode(ctx, cA2, appMMUserID, "alice_mm", "")
	expect(t, alice.post("/api/auth/telegram/confirm", `{"mmUserId":"`+appMMUserID+`"}`), http.StatusOK, "")
	expect(t, root.do(http.MethodDelete, "/api/admin/users/alice/telegram", ""), http.StatusNoContent, "")

	// Failing store on DELETE /api/auth/mattermost -> 503.
	failAlerts, _ := alerts.New(alerts.Options{
		Backend: failingBackend{loadErr: errors.New("down")}, TokenKey: bytes.Repeat([]byte{0x11}, store.KeySize), Now: e.clock.Now,
	})
	e.app.tgAPI.alerts = failAlerts
	expect(t, alice.do(http.MethodDelete, "/api/auth/mattermost", ""), http.StatusServiceUnavailable, "unavailable")

	// ValidateMMWindow store error during POST /api/auth/telegram-secret -> 503.
	badKeys, _ := store.LoadOrCreateKeys(ctx, store.NewMemoryBackend())
	badSvc, _ := auth.New(auth.Options{Users: failingUsersStore{}, Keys: badKeys, ExternalOrigin: e.origin, PasswordParams: cheap})
	alMMFail, _ := alerts.New(alerts.Options{
		Backend: store.NewMemoryBackend(), TokenKey: bytes.Repeat([]byte{0x22}, store.KeySize),
		Auth: alertsAuth{svc: badSvc}, Now: e.clock.Now,
	})
	cFail, _, _ := alMMFail.StartPairing(ctx, "alice", "u1")
	_, _, _ = alMMFail.ClaimMMPairCode(ctx, cFail, appMMUserID, "alice_mm", "")
	_, _ = alMMFail.ConfirmMMPairing(ctx, "alice", "u1", appMMUserID)
	tFail, _, _ := alMMFail.CreateSecretTicket(ctx, alerts.SecretTicket{
		Username: "alice", UserID: "u1", MMUserID: appMMUserID, Epoch: 1, TOTPHash: "fp",
		Cluster: clusters.DefaultID, Namespace: "app", Name: "db-pass",
	})
	tgFail := &telegramAPI{
		alerts: alMMFail, svc: e.app.Auth, srv: e.app.Server, audit: audit.Nop{},
		now: e.clock.Now, log: slog.New(slog.DiscardHandler), redeemLimit: newNetLimiter(20, time.Minute),
	}
	wFail := httptest.NewRecorder()
	rFail := httptest.NewRequest(http.MethodPost, "/api/auth/telegram-secret", strings.NewReader(`{"token":"`+tFail+`"}`))
	rFail.Header.Set("Origin", e.origin)
	rFail.Header.Set("Content-Type", "application/json")
	tgFail.handleRedeemSecret(wFail, rFail)
	if wFail.Code != http.StatusServiceUnavailable {
		t.Fatalf("MM ValidateMMWindow store err: %d %s", wFail.Code, wFail.Body.String())
	}
}

func TestMattermostDeploymentConfigFileAPI(t *testing.T) {
	tg, mm, prov := newTGStub(t), newMMAppStub(t), &groupProvider{}
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "alerts-config.json")
	mmTokDir := filepath.Join(tmp, "mm-tokens")
	if err := os.MkdirAll(mmTokDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(mmTokDir, clusters.DefaultID), []byte(appMMToken+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	const fileTGChatID int64 = -1001234567890
	writeCfg := func(channelID, delivery string, tgChat bool) {
		t.Helper()
		mmCluster := map[string]any{
			"apiUrl": mm.srv.URL,
			"wsUrl":  mm.wsURL(),
		}
		if channelID != "" {
			mmCluster["channelId"] = channelID
		}
		if delivery != "" {
			mmCluster["delivery"] = delivery
		}
		doc := map[string]any{
			"mattermost": map[string]any{
				"clusters": map[string]any{
					clusters.DefaultID: mmCluster,
				},
			},
		}
		if tgChat {
			doc["telegram"] = map[string]any{
				"clusters": map[string]any{
					clusters.DefaultID: map[string]any{"chatId": fileTGChatID},
				},
			}
		}
		raw, err := json.Marshal(doc)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(cfgPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	writeCfg(appMMChanID, "", true)

	e, _, logs := newAlertsEnv(t, tg, prov,
		"--alerts",
		"--alerts-config="+cfgPath,
		"--alerts-mattermost-tokens-dir="+mmTokDir,
	)
	var bodies []string
	keep := func(r resp) resp { bodies = append(bodies, string(r.body)); return r }

	e.addUser("root", "k9w:super-admin")
	e.addUser("cadmin", "k9w:viewer")
	if _, err := e.app.Clusters.SetAccess(t.Context(), clusters.DefaultID, []clusters.AccessEntry{
		{Subject: clusters.SubjectGroup, Name: "k9w:super-admin", Role: clusters.RoleAdmin},
		{Subject: clusters.SubjectUser, Name: "cadmin", Role: clusters.RoleClusterAdmin},
	}); err != nil {
		t.Fatal(err)
	}
	root := e.client()
	root.enroll("root")
	cadmin := e.client()
	cadmin.enroll("cadmin")

	// View reports configSource="file", channelSource="file", source="file", configured=true, storable=false, linkSource="file".
	// Empty file delivery means automatic ("") — sends alerts to every configured channel (both TG and MM).
	r := keep(root.do(http.MethodGet, defaultAlertsPath, ""))
	v := r.json()
	mmv, _ := v["mattermost"].(map[string]any)
	stv, _ := v["settings"].(map[string]any)
	if r.status != http.StatusOK || mmv["configured"] != true || mmv["configSource"] != "file" || mmv["channelSource"] != "file" || mmv["source"] != "file" || mmv["storable"] != false || mmv["channelId"] != appMMChanID {
		t.Fatalf("GET view mm: %d %s", r.status, r.body)
	}
	if v["linked"] != true || v["linkSource"] != "file" {
		t.Fatalf("GET view tg file link: %d %s", r.status, r.body)
	}
	if del, _ := stv["delivery"].(string); del != "" {
		t.Fatalf("default delivery = %q, want empty (auto)", del)
	}

	// PUT/DELETE mattermost, link-code and unlink return 409 config_from_file when targets are from file.
	expect(t, keep(root.do(http.MethodPut, defaultAlertsPath+"/mattermost", `{"apiUrl":"`+mm.srv.URL+`","channelId":"`+appMMChanID+`"}`)), http.StatusConflict, "config_from_file")
	expect(t, keep(root.do(http.MethodDelete, defaultAlertsPath+"/mattermost", "")), http.StatusConflict, "config_from_file")
	expect(t, keep(root.post(defaultAlertsPath+"/link-code?channel=telegram", `{}`)), http.StatusConflict, "config_from_file")
	expect(t, keep(root.post(defaultAlertsPath+"/link-code?channel=mattermost", `{}`)), http.StatusConflict, "config_from_file")
	expect(t, keep(root.post(defaultAlertsPath+"/link-code?channel=bogus", `{}`)), http.StatusBadRequest, "invalid_settings")
	expect(t, keep(root.do(http.MethodDelete, defaultAlertsPath+"/link?channel=telegram", "")), http.StatusConflict, "config_from_file")
	expect(t, keep(root.do(http.MethodDelete, defaultAlertsPath+"/link?channel=mattermost", "")), http.StatusConflict, "config_from_file")
	expect(t, keep(root.do(http.MethodDelete, defaultAlertsPath+"/link?channel=bogus", "")), http.StatusBadRequest, "invalid_settings")

	// Test still works using file values + resolved token.
	r = keep(root.post(defaultAlertsPath+"/mattermost/test", `{}`))
	tj := r.json()
	if r.status != http.StatusOK || tj["ok"] != true || tj["botName"] != "k9w_mm_bot" || tj["channelName"] != "Ops Alerts" {
		t.Fatalf("mattermost/test from file: %d %s", r.status, r.body)
	}

	// POST .../alerts/test sends to BOTH the file-configured Telegram group and Mattermost channel (auto delivery).
	expect(t, keep(root.post(defaultAlertsPath+"/test", `{}`)), http.StatusNoContent, "")
	mm.waitPost(t, "k9w test message")

	// Switch file to DM-only MM (no channelId) -> link-code?channel=mattermost and DELETE .../link?channel=mattermost succeed,
	// and mattermost/test checks users/me only (no channelName).
	writeCfg("", "", true)
	r = keep(root.post(defaultAlertsPath+"/mattermost/test", `{}`))
	tj = r.json()
	if r.status != http.StatusOK || tj["ok"] != true || tj["botName"] != "k9w_mm_bot" || tj["channelName"] != nil {
		t.Fatalf("DM-only mattermost/test: %d %s", r.status, r.body)
	}
	r = keep(root.post(defaultAlertsPath+"/link-code?channel=mattermost", `{}`))
	if r.status != http.StatusOK || r.json()["code"] == "" {
		t.Fatalf("link-code?channel=mattermost for DM-only file config: %d %s", r.status, r.body)
	}
	expect(t, keep(root.do(http.MethodDelete, defaultAlertsPath+"/link?channel=mattermost", "")), http.StatusNoContent, "")

	// Cluster-admin rule update without delivery preserves unset delivery, so a file delivery change still applies!
	writeCfg(appMMChanID, "", true)
	r = keep(cadmin.do(http.MethodPut, defaultAlertsPath+"/settings", `{"repeatHours":6}`))
	if r.status != http.StatusOK {
		t.Fatalf("cluster-admin settings update: %d %s", r.status, r.body)
	}
	writeCfg(appMMChanID, "mattermost", true)
	r = keep(root.do(http.MethodGet, defaultAlertsPath, ""))
	if r.json()["settings"].(map[string]any)["delivery"] != "mattermost" {
		t.Fatalf("file delivery update should apply when console never set delivery: %s", r.body)
	}

	// Super-admin explicitly sets delivery -> saved value wins over file.
	r = keep(root.do(http.MethodPut, defaultAlertsPath+"/settings", `{"delivery":"telegram"}`))
	if r.status != http.StatusOK || r.json()["delivery"] != "telegram" {
		t.Fatalf("super-admin delivery override: %d %s", r.status, r.body)
	}
	writeCfg(appMMChanID, "both", true)
	r = keep(root.do(http.MethodGet, defaultAlertsPath, ""))
	if r.json()["settings"].(map[string]any)["delivery"] != "telegram" {
		t.Fatalf("saved delivery must win over file: %s", r.body)
	}

	// Token must never appear in any HTTP response or log.
	for _, b := range bodies {
		if strings.Contains(b, appMMToken) {
			t.Fatalf("MM token leaked in HTTP response: %s", b)
		}
	}
	if strings.Contains(logs.String(), appMMToken) {
		t.Fatalf("MM token leaked in logs")
	}
}

func TestAlertsNetPolicyAndMattermostSSRF(t *testing.T) {
	own := []netip.Addr{netip.MustParseAddr("10.96.0.1")}

	// Local mode allows loopback and private networks, refuses metadata/link-local/unspecified.
	local := alertsNetPolicy(&config.Config{Mode: config.ModeLocal}, own)
	if !local.AllowLoopback || local.AllowFlag != netguard.NoOption {
		t.Fatalf("local alertsNetPolicy: %+v", local)
	}
	if err := local.Check(netip.MustParseAddr("127.0.0.1")); err != nil {
		t.Fatalf("local mode must allow loopback: %v", err)
	}
	if err := local.Check(netip.MustParseAddr("10.20.30.40")); err != nil {
		t.Fatalf("local mode must allow internal chat server IP: %v", err)
	}
	if err := local.Check(netip.MustParseAddr("169.254.169.254")); !netguard.IsBlocked(err) {
		t.Fatalf("local mode must block cloud metadata: %v", err)
	}

	// In-cluster mode refuses loopback, Own cluster API server, and metadata/link-local; allows private & public.
	inCluster := alertsNetPolicy(&config.Config{Mode: config.ModeInCluster}, own)
	if inCluster.AllowLoopback || len(inCluster.Own) != 1 || inCluster.Own[0] != own[0] || inCluster.AllowFlag != netguard.NoOption {
		t.Fatalf("in-cluster alertsNetPolicy: %+v", inCluster)
	}
	for _, blocked := range []string{"127.0.0.1", "::1", "10.96.0.1", "169.254.169.254", "168.63.129.16", "0.0.0.0"} {
		if err := inCluster.Check(netip.MustParseAddr(blocked)); !netguard.IsBlocked(err) {
			t.Errorf("in-cluster mode must block %s, got %v", blocked, err)
		}
	}
	for _, allowed := range []string{"10.20.30.40", "192.168.1.50", "172.16.0.10", "198.51.100.10"} {
		if err := inCluster.Check(netip.MustParseAddr(allowed)); err != nil {
			t.Errorf("in-cluster mode must allow %s, got %v", allowed, err)
		}
	}

	// End-to-end HTTP API: PUT and POST /mattermost/test refuse metadata SSRF with 400 invalid_mattermost.
	tg, prov := newTGStub(t), &groupProvider{}
	e, _, _ := newAlertsEnv(t, tg, prov, "--alerts")
	root := adminClient(t, e)
	rPut := root.do(http.MethodPut, defaultAlertsPath+"/mattermost", `{"apiUrl":"https://169.254.169.254","token":"`+appMMToken+`"}`)
	expect(t, rPut, http.StatusBadRequest, "invalid_mattermost")
	if !strings.Contains(string(rPut.body), "SSRF protection") {
		t.Fatalf("PUT metadata missing SSRF protection text: %s", rPut.body)
	}
	rTest := root.post(defaultAlertsPath+"/mattermost/test", `{"apiUrl":"https://10.20.30.40","wsUrl":"wss://169.254.169.254/api/v4/websocket","token":"`+appMMToken+`"}`)
	expect(t, rTest, http.StatusBadRequest, "invalid_mattermost")
	if !strings.Contains(string(rTest.body), "SSRF protection") {
		t.Fatalf("POST test blocked wsUrl missing SSRF protection text: %s", rTest.body)
	}
}
