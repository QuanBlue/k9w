package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestLoginTOTPSessionFlow(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:super-admin"}, true)
	b := h.browser()

	rr := b.login("alice", testPassword)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"next":"totp"`) {
		t.Fatalf("login: %d %s", rr.Code, rr.Body)
	}
	if rr.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("auth response cacheable")
	}
	c := rr.Result().Cookies()[0]
	if c.Name != "__Host-k9w" || !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteStrictMode || c.Path != "/" || c.Domain != "" {
		t.Fatalf("cookie attributes: %+v", c)
	}
	raw := rr.Header().Get("Set-Cookie")
	if strings.Contains(strings.ToLower(raw), "domain=") {
		t.Fatalf("cookie has Domain: %s", raw)
	}
	preTOTP := b.cookie

	// The pre-TOTP cookie authenticates nothing.
	rr, _ = b.me()
	expect(t, rr, 401, "totp_required")
	expect(t, b.post("/api/write", "{}"), 401, "totp_required")

	rr = b.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"next":"done"`) {
		t.Fatalf("totp: %d %s", rr.Code, rr.Body)
	}
	if b.cookie == preTOTP {
		t.Fatal("cookie not replaced")
	}
	pPre, _ := h.svc.codec.open(preTOTP)
	pFull, _ := h.svc.codec.open(b.cookie)
	if pPre.SID == pFull.SID {
		t.Fatal("session ID reused across stages")
	}

	rr, m := b.me()
	if rr.Code != 200 || m["username"] != "alice" || m["stepUpValidUntil"] == nil {
		t.Fatalf("me: %d %v", rr.Code, m)
	}
	if !slices.Equal(toStrings(m["groups"]), []string{"k9w:super-admin"}) {
		t.Fatalf("groups %v", m["groups"])
	}
	// Completing TOTP at login counts as a step-up.
	if rr := b.post("/api/exec", "{}"); rr.Code != 200 {
		t.Fatalf("exec after login: %d %s", rr.Code, rr.Body)
	}
	// Replaying the old pre-TOTP cookie still gets nowhere.
	old := &browser{h: h, cookie: preTOTP, origin: testOrigin, ip: b.ip}
	rr, _ = old.me()
	expect(t, rr, 401, "totp_required")

	want := []string{"login:success", "totp_verify:success"}
	if got := h.actions(); !slices.Equal(got, want) {
		t.Fatalf("audit %v, want %v", got, want)
	}
	for _, e := range h.rec.Events() {
		if e.User != "alice" || e.SourceIP.String() != "192.0.2.10" {
			t.Fatalf("audit event %+v", e)
		}
	}
}

func toStrings(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestTOTPCodeReuseAndWrongCode(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	code := totpCode(t, secret, h.clock.Now())

	b := h.browser()
	b.login("alice", testPassword)
	expect(t, b.post("/api/auth/totp", `{"code":"000000x"}`), 401, "invalid_credentials")
	if rr := b.post("/api/auth/totp", `{"code":"`+code+`"}`); rr.Code != 200 {
		t.Fatalf("totp: %d %s", rr.Code, rr.Body)
	}

	// A second login in the same 30 s step cannot reuse the code.
	b2 := h.browser()
	b2.login("alice", testPassword)
	expect(t, b2.post("/api/auth/totp", `{"code":"`+code+`"}`), 401, "invalid_credentials")
	// Nor in the next step, where it is still inside the ±1 window.
	h.clock.Advance(30 * time.Second)
	expect(t, b2.post("/api/auth/totp", `{"code":"`+code+`"}`), 401, "invalid_credentials")
	// A fresh code works.
	if rr := b2.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`); rr.Code != 200 {
		t.Fatalf("fresh code: %d %s", rr.Code, rr.Body)
	}
	if h.user("alice").TOTP.LastStep != h.clock.Now().Unix()/30 {
		t.Fatal("last step not persisted")
	}
}

func TestRecoveryCodeLogin(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("alice", []string{"k9w:viewer"}, true)
	code := h.codes["alice"][3]

	b := h.browser()
	b.login("alice", testPassword)
	expect(t, b.post("/api/auth/totp", `{"code":"123456","recoveryCode":"x"}`), 400, "bad_request")
	expect(t, b.post("/api/auth/totp", `{}`), 400, "bad_request")
	// Case and dashes do not matter.
	if rr := b.post("/api/auth/totp", `{"recoveryCode":"`+strings.ToUpper(strings.ReplaceAll(code, "-", ""))+`"}`); rr.Code != 200 {
		t.Fatalf("recovery: %d %s", rr.Code, rr.Body)
	}
	if n := len(h.user("alice").RecoveryCodeHashes); n != recoveryCodeCount-1 {
		t.Fatalf("%d codes left", n)
	}
	// A recovery code is not a TOTP verification: no step-up comes with it.
	if rr, m := b.me(); rr.Code != 200 || m["stepUpValidUntil"] != nil {
		t.Fatalf("me after recovery login: %d %v", rr.Code, m)
	}
	expect(t, b.post("/api/exec", `{}`), 401, "stepup_required")
	b2 := h.browser()
	b2.login("alice", testPassword)
	expect(t, b2.post("/api/auth/totp", `{"recoveryCode":"`+code+`"}`), 401, "invalid_credentials")
	if got := h.actions(); !slices.Contains(got, "recovery_code:success") || !slices.Contains(got, "recovery_code:failure") {
		t.Fatalf("audit %v", got)
	}
}

func TestRecoveryCodeSingleUseUnderConcurrency(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("alice", []string{"k9w:viewer"}, true)
	code := h.codes["alice"][0]
	u := h.user("alice")
	p := payload{User: "alice", UID: u.ID, Epoch: u.SessionEpoch}

	const n = 8
	var ok atomic.Int32
	var wg sync.WaitGroup
	start := make(chan struct{})
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := h.svc.useRecoveryCode(context.Background(), p, code); err == nil {
				ok.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if ok.Load() != 1 {
		t.Fatalf("recovery code accepted %d times", ok.Load())
	}
}

func TestEnrollFlow(t *testing.T) {
	h := newHarness(t, nil) // require2FA is the default
	h.addUser("bob", []string{"k9w:viewer"}, false)
	b := h.browser()

	rr := b.login("bob", testPassword)
	if !strings.Contains(rr.Body.String(), `"next":"enroll_totp"`) {
		t.Fatalf("login: %s", rr.Body)
	}
	preEnroll := b.cookie
	rr, _ = b.me()
	expect(t, rr, 401, "enroll_required")

	// Confirm before start.
	expect(t, b.post("/api/auth/totp/enroll", `{"code":"123456"}`), 400, "bad_request")
	// The TOTP endpoint does not accept an enrollment-stage cookie.
	expect(t, b.post("/api/auth/totp", `{"code":"123456"}`), 401, "unauthenticated")
	b.cookie = preEnroll

	rr = b.post("/api/auth/totp/enroll", `{}`)
	var start struct {
		Secret     string `json:"secret"`
		OtpauthURL string `json:"otpauthUrl"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &start); err != nil || rr.Code != 200 || start.Secret == "" {
		t.Fatalf("start: %d %s", rr.Code, rr.Body)
	}
	if !strings.HasPrefix(start.OtpauthURL, "otpauth://totp/k9w:bob?") || !strings.Contains(start.OtpauthURL, "secret="+start.Secret) ||
		!strings.Contains(start.OtpauthURL, "digits=6") || !strings.Contains(start.OtpauthURL, "period=30") {
		t.Fatalf("url %s", start.OtpauthURL)
	}
	if h.user("bob").TOTP.Enabled {
		t.Fatal("enabled before confirmation")
	}

	expect(t, b.post("/api/auth/totp/enroll", `{"code":"000000"}`), 401, "invalid_credentials")
	code := totpCode(t, start.Secret, h.clock.Now())
	rr = b.post("/api/auth/totp/enroll", `{"code":"`+code+`"}`)
	var conf struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &conf); err != nil || rr.Code != 200 || len(conf.RecoveryCodes) != 10 {
		t.Fatalf("confirm: %d %s", rr.Code, rr.Body)
	}
	pPre, _ := h.svc.codec.open(preEnroll)
	pFull, _ := h.svc.codec.open(b.cookie)
	if pFull.Stage != stageFull || pFull.SID == pPre.SID || pFull.Pending != "" {
		t.Fatalf("payload after enroll: %+v", pFull)
	}
	if rr, _ := b.me(); rr.Code != 200 {
		t.Fatalf("me after enroll: %d %s", rr.Code, rr.Body)
	}
	u := h.user("bob")
	if !u.TOTP.Enabled || len(u.RecoveryCodeHashes) != 10 || strings.Contains(u.TOTP.SecretEnc, start.Secret) {
		t.Fatalf("stored %+v", u.TOTP)
	}
}

func TestEnrollFlowDetails(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("bob", []string{"k9w:viewer"}, false)
	b := h.browser()
	b.login("bob", testPassword)
	rr := b.post("/api/auth/totp/enroll", ``)
	var start struct{ Secret string }
	_ = json.Unmarshal(rr.Body.Bytes(), &start)
	withSecret := b.cookie
	code := totpCode(t, start.Secret, h.clock.Now())
	if rr := b.post("/api/auth/totp/enroll", `{"code":"`+code+`"}`); rr.Code != 200 {
		t.Fatalf("confirm: %d %s", rr.Code, rr.Body)
	}
	// Replaying the pre-confirmation cookie: already enrolled.
	b.cookie = withSecret
	h.clock.Advance(30 * time.Second)
	expect(t, b.post("/api/auth/totp/enroll", `{"code":"`+totpCode(t, start.Secret, h.clock.Now())+`"}`), 409, "already_enrolled")

	// Next login asks for TOTP, and the enrollment code cannot be replayed.
	b2 := h.browser()
	if rr := b2.login("bob", testPassword); !strings.Contains(rr.Body.String(), `"next":"totp"`) {
		t.Fatalf("login after enroll: %s", rr.Body)
	}
	if rr := b2.post("/api/auth/totp", `{"code":"`+totpCode(t, start.Secret, h.clock.Now())+`"}`); rr.Code != 200 {
		t.Fatalf("totp after enroll: %d %s", rr.Code, rr.Body)
	}
	if got := h.actions(); !slices.Contains(got, "totp_enroll:success") {
		t.Fatalf("audit %v", got)
	}
}

func TestEnrollFromFullSessionWhenOptional(t *testing.T) {
	h := newOptionalHarness(t, nil)
	h.addUser("carol", []string{"k9w:viewer"}, false)
	b := h.browser()
	if rr := b.login("carol", testPassword); !strings.Contains(rr.Body.String(), `"next":"done"`) {
		t.Fatalf("login: %s", rr.Body)
	}
	if rr, _ := b.me(); rr.Code != 200 {
		t.Fatal("no full session")
	}
	// No TOTP: step-up is impossible, so exec is refused.
	expect(t, b.post("/api/exec", "{}"), 401, "stepup_required")
	expect(t, b.post("/api/auth/stepup", `{"code":"123456"}`), 403, "totp_not_enrolled")

	// Enroll from the full session; the Origin check is required.
	expect(t, b.post("/api/auth/totp/enroll", `{}`, "Origin", ""), 403, "invalid_origin")
	rr := b.post("/api/auth/totp/enroll", `{}`)
	var start struct{ Secret string }
	_ = json.Unmarshal(rr.Body.Bytes(), &start)
	if rr.Code != 200 || start.Secret == "" {
		t.Fatalf("start: %d %s", rr.Code, rr.Body)
	}
	rr = b.post("/api/auth/totp/enroll", `{"code":"`+totpCode(t, start.Secret, h.clock.Now())+`","password":"`+testPassword+`"}`)
	if rr.Code != 200 {
		t.Fatalf("confirm: %d %s", rr.Code, rr.Body)
	}
	b.me()
	if rr := b.post("/api/exec", "{}"); rr.Code != 200 {
		t.Fatalf("exec after enroll: %d %s", rr.Code, rr.Body)
	}
	expect(t, b.post("/api/auth/totp/enroll", `{}`), 409, "already_enrolled")
}

func TestRequire2FAAppliesToExistingFullSessions(t *testing.T) {
	// A full session made while 2FA was optional is sent to enrollment once
	// it becomes mandatory.
	h := newOptionalHarness(t, nil)
	h.addUser("carol", []string{"k9w:viewer"}, false)
	b := h.browser()
	b.login("carol", testPassword)
	strict, err := New(Options{Users: h.users, Keys: h.keys, ExternalOrigin: testOrigin, Now: h.clock.Now, PasswordParams: testParams})
	if err != nil {
		t.Fatal(err)
	}
	req, _ := http.NewRequest(http.MethodGet, testOrigin+"/api/me", nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: b.cookie})
	if _, err := strict.Authenticate(req); err != ErrEnrollRequired {
		t.Fatalf("got %v", err)
	}
}

func TestUnknownUserLooksLikeWrongPassword(t *testing.T) {
	h := newOptionalHarness(t, nil)
	h.addUser("alice", []string{"k9w:viewer"}, false)
	h.addUser("dave", []string{"k9w:viewer"}, false)
	h.update("dave", func(u *store.User) { u.Disabled = true })
	h.addUser("eve", []string{"k9w:viewer"}, false)
	h.update("eve", func(u *store.User) { u.PasswordHash = "$argon2id$garbage" })

	var calls atomic.Int32
	orig := argon2Verify
	argon2Verify = func(pw, salt []byte, t, m uint32, p uint8, l uint32) []byte {
		calls.Add(1)
		return orig(pw, salt, t, m, p, l)
	}
	defer func() { argon2Verify = orig }()

	cases := []struct{ name, user, pw string }{
		{"wrong password", "alice", wrongPassword},
		{"unknown user", "nobody", wrongPassword},
		{"unknown user right password", "nobody", testPassword},
		{"invalid username", "Not A Name!", testPassword},
		{"disabled user right password", "dave", testPassword},
		{"malformed hash", "eve", testPassword},
		{"empty", "", ""},
	}
	var first string
	for _, c := range cases {
		calls.Store(0)
		b := h.browser()
		rr := b.login(c.user, c.pw)
		expect(t, rr, 401, "invalid_credentials")
		if rr.Header().Get("Set-Cookie") != "" {
			t.Fatalf("%s: cookie set", c.name)
		}
		if first == "" {
			first = rr.Body.String()
		} else if rr.Body.String() != first {
			t.Fatalf("%s: body %q differs from %q", c.name, rr.Body, first)
		}
		if calls.Load() != 1 {
			t.Fatalf("%s: %d argon2 runs, want exactly 1", c.name, calls.Load())
		}
	}
	// Failed logins of unknown names are logged without the name.
	for _, e := range h.rec.Events() {
		if e.User != "" && e.User != "alice" && e.User != "dave" && e.User != "eve" {
			t.Fatalf("unknown username logged: %+v", e)
		}
	}
}

func TestDummyHashUsesCurrentParams(t *testing.T) {
	h := newHarness(t, nil)
	p, _, _, err := parseHash(h.svc.dummyHash)
	if err != nil || p != testParams {
		t.Fatalf("dummy params %+v %v", p, err)
	}
}

func TestRehashOnLogin(t *testing.T) {
	h := newOptionalHarness(t, nil)
	old := PasswordParams{Memory: 32, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}
	hash, _ := HashPassword(testPassword, old)
	if err := h.users.Create(context.Background(), store.User{Username: "alice", PasswordHash: hash, Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatal(err)
	}
	if rr := h.browser().login("alice", testPassword); rr.Code != 200 {
		t.Fatalf("login %d", rr.Code)
	}
	p, _, _, _ := parseHash(h.user("alice").PasswordHash)
	if p != testParams {
		t.Fatalf("not rehashed: %+v", p)
	}
}

func TestSessionTimeouts(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)

	t.Run("idle", func(t *testing.T) {
		b := h.browser()
		b.fullLogin("alice", secret)
		h.clock.Advance(29 * time.Minute)
		if rr, _ := b.me(); rr.Code != 200 {
			t.Fatal("expired before idle timeout")
		}
		// That request slid lastSeen; 29 more minutes are fine again.
		h.clock.Advance(29 * time.Minute)
		if rr, _ := b.me(); rr.Code != 200 {
			t.Fatal("lastSeen did not slide")
		}
		h.clock.Advance(30 * time.Minute)
		rr, _ := b.me()
		expect(t, rr, 401, "unauthenticated")
		if b.cookie != "" {
			t.Fatal("expired cookie not cleared")
		}
		h.clock.Advance(time.Minute)
	})

	t.Run("absolute", func(t *testing.T) {
		b := h.browser()
		b.fullLogin("alice", secret)
		for range 12 * 3 {
			h.clock.Advance(20 * time.Minute)
			if rr, _ := b.me(); rr.Code != 200 {
				break
			}
		}
		rr, _ := b.me()
		expect(t, rr, 401, "unauthenticated")
		h.clock.Advance(time.Minute)
	})

	t.Run("pending", func(t *testing.T) {
		b := h.browser()
		b.login("alice", testPassword)
		h.clock.Advance(pendingTTL)
		rr, _ := b.me()
		expect(t, rr, 401, "unauthenticated")
		b.login("alice", testPassword)
		h.clock.Advance(pendingTTL)
		expect(t, b.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`), 401, "unauthenticated")
	})
}

func TestCookieRefreshCadence(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)

	h.clock.Advance(30 * time.Second)
	if rr := b.do(http.MethodGet, "/api/me", ""); rr.Header().Get("Set-Cookie") != "" {
		t.Fatal("cookie re-issued within a minute")
	}
	h.clock.Advance(31 * time.Second)
	rr := b.do(http.MethodGet, "/api/me", "")
	if rr.Header().Get("Set-Cookie") == "" {
		t.Fatal("cookie not re-issued after a minute")
	}
	p, _ := h.svc.codec.open(b.cookie)
	if p.Seen != h.clock.Now().Unix() {
		t.Fatal("lastSeen not updated")
	}
	c := rr.Result().Cookies()[0]
	if c.MaxAge != int(h.svc.idle/time.Second) {
		t.Fatalf("max-age %d", c.MaxAge)
	}
	// The ID and CSRF token stay the same across refreshes.
	tok := b.csrf
	b.me()
	if b.csrf != tok {
		t.Fatal("CSRF token changed on refresh")
	}
}

func TestLogoutAllAndEpoch(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b1, b2 := h.browser(), h.browser()
	b1.fullLogin("alice", secret)
	h.clock.Advance(30 * time.Second)
	b2.fullLogin("alice", secret)
	old := b1.cookie

	expect(t, b1.post("/api/auth/logout-all", `{}`, CSRFHeader, ""), 403, "csrf_failed")
	if rr := b1.post("/api/auth/logout-all", ``); rr.Code != 200 {
		t.Fatalf("logout-all: %d %s", rr.Code, rr.Body)
	}
	if h.user("alice").SessionEpoch != 1 {
		t.Fatal("epoch not bumped")
	}
	rr, _ := b2.me()
	expect(t, rr, 401, "unauthenticated")
	b1.cookie = old
	rr, _ = b1.me()
	expect(t, rr, 401, "unauthenticated")
	if !slices.Contains(h.actions(), "logout_all:success") {
		t.Fatal("not audited")
	}
}

func TestLogout(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	stolen := b.cookie

	expect(t, b.post("/api/auth/logout", `{}`, CSRFHeader, "nope"), 403, "csrf_failed")
	expect(t, b.post("/api/auth/logout", `{}`, "Origin", "https://evil.example"), 403, "invalid_origin")
	if rr := b.post("/api/auth/logout", ``); rr.Code != 200 {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body)
	}
	if b.cookie != "" {
		t.Fatal("cookie not cleared")
	}
	// The copied cookie is dead too.
	thief := &browser{h: h, cookie: stolen, origin: testOrigin, ip: "203.0.113.9:1"}
	rr, _ := thief.me()
	expect(t, rr, 401, "unauthenticated")

	// Logging out a pending login needs the Origin.
	b2 := h.browser()
	b2.login("alice", testPassword)
	expect(t, b2.post("/api/auth/logout", `{}`, "Origin", ""), 403, "invalid_origin")
	if rr := b2.post("/api/auth/logout", `{}`); rr.Code != 200 || b2.cookie != "" {
		t.Fatalf("pending logout: %d", rr.Code)
	}
}

func TestLogoutFallsBackToEpochWhenTableFull(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	h.svc.table = newSessionTable(1)
	h.svc.table.revoke("someone-else", h.clock.Now(), h.clock.Now().Add(time.Hour))
	b := h.browser()
	b.fullLogin("alice", secret)
	if rr := b.post("/api/auth/logout", `{}`); rr.Code != 200 {
		t.Fatalf("logout %d %s", rr.Code, rr.Body)
	}
	if h.user("alice").SessionEpoch != 1 {
		t.Fatal("no epoch fallback")
	}
}

func TestDisabledDeletedAndStaleness(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)

	// A change made by another process (the CLI) is seen after the TTL.
	h.update("alice", func(u *store.User) { u.Disabled = true })
	if rr, _ := b.me(); rr.Code != 200 {
		t.Fatal("cache not used within TTL")
	}
	h.clock.Advance(DefaultUserCacheTTL)
	rr, _ := b.me()
	expect(t, rr, 401, "unauthenticated")

	h.update("alice", func(u *store.User) { u.Disabled = false })
	h.clock.Advance(time.Minute)
	b.fullLogin("alice", secret)
	if err := h.users.Delete(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(DefaultUserCacheTTL)
	rr, _ = b.me()
	expect(t, rr, 401, "unauthenticated")
}

func TestStoreDownFailsClosed(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	h.clock.Advance(DefaultUserCacheTTL)
	h.svc.users = brokenUsers{}
	rr, _ := b.me()
	expect(t, rr, 503, "auth_unavailable")
	if b.cookie == "" {
		t.Fatal("cookie cleared on a transient error")
	}
	expect(t, b.login("alice", testPassword), 503, "auth_unavailable")
}

type brokenUsers struct{ store.Users }

func (brokenUsers) Get(context.Context, string) (store.User, error) {
	return store.User{}, context.DeadlineExceeded
}

func (brokenUsers) Update(context.Context, string, func(*store.User) error) (store.User, error) {
	return store.User{}, context.DeadlineExceeded
}

func TestCSRF(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	h.addUser("bob", []string{"k9w:viewer"}, true)
	a := h.browser()
	a.fullLogin("alice", secret)

	other := h.browser()
	h.clock.Advance(30 * time.Second)
	other.fullLogin("alice", secret)

	tests := []struct {
		name   string
		token  string
		status int
		code   string
	}{
		{"valid", a.csrf, 200, ""},
		{"missing", "", 403, "csrf_failed"},
		{"wrong", "AAAA", 403, "csrf_failed"},
		{"other session of the same user", other.csrf, 403, "csrf_failed"},
		{"truncated", a.csrf[:len(a.csrf)-1], 403, "csrf_failed"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			expect(t, a.post("/api/write", "{}", CSRFHeader, tt.token), tt.status, tt.code)
		})
	}
	// GET needs no token.
	if rr := (&browser{h: h, cookie: a.cookie, ip: a.ip}).do(http.MethodGet, "/api/write", ""); rr.Code != 200 {
		t.Fatalf("GET: %d", rr.Code)
	}
	// No session at all.
	expect(t, h.browser().post("/api/write", "{}"), 401, "unauthenticated")
}

func TestOriginAndRequestValidation(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("alice", []string{"k9w:viewer"}, true)
	good := `{"username":"alice","password":"` + testPassword + `"}`

	tests := []struct {
		name   string
		method string
		path   string
		body   string
		hdr    []string
		status int
		code   string
	}{
		{"no origin", "POST", "/api/auth/login", good, []string{"Origin", ""}, 403, "invalid_origin"},
		{"other origin", "POST", "/api/auth/login", good, []string{"Origin", "https://evil.example"}, 403, "invalid_origin"},
		{"origin with path", "POST", "/api/auth/login", good, []string{"Origin", testOrigin + "/"}, 403, "invalid_origin"},
		{"http origin", "POST", "/api/auth/login", good, []string{"Origin", "http://k9w.example.test"}, 403, "invalid_origin"},
		{"null origin", "POST", "/api/auth/login", good, []string{"Origin", "null"}, 403, "invalid_origin"},
		{"totp without origin", "POST", "/api/auth/totp", `{"code":"123456"}`, []string{"Origin", ""}, 403, "invalid_origin"},
		{"enroll without origin", "POST", "/api/auth/totp/enroll", `{}`, []string{"Origin", ""}, 403, "invalid_origin"},
		{"stepup wrong origin", "POST", "/api/auth/stepup", `{"code":"1"}`, []string{"Origin", "https://evil.example"}, 403, "invalid_origin"},
		{"GET", "GET", "/api/auth/login", "", nil, 405, "method_not_allowed"},
		{"text/plain", "POST", "/api/auth/login", good, []string{"Content-Type", "text/plain"}, 415, "unsupported_media_type"},
		{"form", "POST", "/api/auth/login", "username=alice", []string{"Content-Type", "application/x-www-form-urlencoded"}, 415, "unsupported_media_type"},
		{"unknown field", "POST", "/api/auth/login", `{"username":"alice","password":"x","admin":true}`, nil, 400, "bad_request"},
		{"trailing data", "POST", "/api/auth/login", good + `{}`, nil, 400, "bad_request"},
		{"not an object", "POST", "/api/auth/login", `[]`, nil, 400, "bad_request"},
		{"empty body", "POST", "/api/auth/login", ``, nil, 400, "bad_request"},
		{"too large", "POST", "/api/auth/login", `{"username":"` + strings.Repeat("a", maxAuthBody) + `"}`, nil, 413, "body_too_large"},
		{"unknown path", "POST", "/api/auth/admin", `{}`, nil, 404, "not_found"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			b := h.browser()
			rr := b.do(tt.method, tt.path, tt.body, tt.hdr...)
			expect(t, rr, tt.status, tt.code)
			if tt.status == 405 && rr.Header().Get("Allow") != "POST" {
				t.Fatal("no Allow header")
			}
		})
	}
	// JSON with a charset parameter is fine.
	if rr := h.browser().do("POST", "/api/auth/login", good, "Content-Type", "application/json; charset=utf-8"); rr.Code != 200 {
		t.Fatalf("charset: %d %s", rr.Code, rr.Body)
	}
}

func TestLockoutProgression(t *testing.T) {
	h := newOptionalHarness(t, func(o *Options) {
		o.RateLimits = RateLimits{IPBurst: 1000}
	})
	h.addUser("alice", []string{"k9w:viewer"}, false)

	for _, name := range []string{"alice", "ghost"} { // existing and unknown behave the same
		t.Run(name, func(t *testing.T) {
			b := h.browser()
			// Failures 1 and 2 cost no wait; the 3rd starts 1 m, the 4th 5 m,
			// every later one 30 m.
			expect(t, b.login(name, wrongPassword), 401, "invalid_credentials")
			expect(t, b.login(name, wrongPassword), 401, "invalid_credentials")
			expect(t, b.login(name, wrongPassword), 401, "invalid_credentials")
			for _, wait := range []int{60, 300, 1800, 1800} {
				rr := b.login(name, testPassword) // even the right password waits
				expect(t, rr, 429, "locked")
				if got := rr.Header().Get("Retry-After"); got != itoa(wait) {
					t.Fatalf("Retry-After %s, want %d", got, wait)
				}
				h.clock.Advance(time.Duration(wait) * time.Second)
				expect(t, b.login(name, wrongPassword), 401, "invalid_credentials")
			}
			// Another address is not held up by this one's failures.
			other := h.browser()
			other.ip = "198.51.100.7:1"
			if name == "alice" {
				if rr := other.login(name, testPassword); rr.Code != 200 {
					t.Fatalf("login from another address: %d %s", rr.Code, rr.Body)
				}
			} else {
				expect(t, other.login(name, wrongPassword), 401, "invalid_credentials")
			}
			h.clock.Advance(30 * time.Minute)
		})
	}

	// Success resets the counter of the pair.
	b := h.browser()
	if rr := b.login("alice", testPassword); rr.Code != 200 {
		t.Fatalf("login after the wait: %d %s", rr.Code, rr.Body)
	}
	expect(t, b.login("alice", wrongPassword), 401, "invalid_credentials")
	expect(t, b.login("alice", wrongPassword), 401, "invalid_credentials")
	if rr := b.login("alice", testPassword); rr.Code != 200 {
		t.Fatal("reset did not happen")
	}
	if got := h.actions(); !slices.Contains(got, "lockout:denied") || !slices.Contains(got, "login_refused:denied") {
		t.Fatalf("waits and refusals not audited: %v", got)
	}
}

func itoa(i int) string {
	b, _ := json.Marshal(i)
	return string(b)
}

func TestTOTPFailuresCountTowardLockout(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 1000} })
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.login("alice", testPassword)
	for range 3 {
		expect(t, b.post("/api/auth/totp", `{"code":"000000"}`), 401, "invalid_credentials")
	}
	expect(t, b.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`), 429, "locked")
	// The password step does not reset the counter.
	h.clock.Advance(time.Minute)
	b.login("alice", testPassword)
	expect(t, b.post("/api/auth/totp", `{"code":"000000"}`), 401, "invalid_credentials")
	rr := b.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`)
	expect(t, rr, 429, "locked")
	if rr.Header().Get("Retry-After") != "300" {
		t.Fatalf("Retry-After %s", rr.Header().Get("Retry-After"))
	}
}

func TestIPRateLimit(t *testing.T) {
	h := newOptionalHarness(t, func(o *Options) {
		o.RateLimits = RateLimits{IPBurst: 3, IPEvery: 10 * time.Second}
	})
	b := h.browser()
	for i := range 3 {
		expect(t, b.login("user"+itoa(i), wrongPassword), 401, "invalid_credentials")
	}
	rr := b.login("other", wrongPassword)
	expect(t, rr, 429, "rate_limited")
	if rr.Header().Get("Retry-After") != "10" {
		t.Fatalf("Retry-After %s", rr.Header().Get("Retry-After"))
	}
	// Another address in the same IPv6 /64 shares the bucket.
	v6a, v6b := h.browser(), h.browser()
	v6a.ip, v6b.ip = "[2001:db8:1:2::1]:1", "[2001:db8:1:2:ffff::9]:1"
	for range 3 {
		v6a.login("x", wrongPassword)
	}
	expect(t, v6b.login("x", wrongPassword), 429, "rate_limited")
	h.clock.Advance(10 * time.Second)
	expect(t, b.login("other", wrongPassword), 401, "invalid_credentials")
}

func TestHashQueueFull(t *testing.T) {
	h := newOptionalHarness(t, nil)
	h.svc.hashes = newHashQueue(1, 20*time.Millisecond, nil)
	release, _ := h.svc.hashes.acquire(context.Background(), hashClass{prio: true})
	defer release()
	rr := h.browser().login("alice", testPassword)
	expect(t, rr, 503, "busy")
	if rr.Header().Get("Retry-After") != "2" {
		t.Fatal("no Retry-After")
	}
	if got := h.actions(); !slices.Contains(got, "login_refused:denied") {
		t.Fatalf("busy refusal not audited: %v", got)
	}
}

func TestStepUp(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	ctx := context.Background()
	req := func() *http.Request {
		r, _ := http.NewRequest(http.MethodGet, testOrigin+"/", nil)
		r.AddCookie(&http.Cookie{Name: CookieName, Value: b.cookie})
		return r
	}
	sess, err := h.svc.Authenticate(req())
	if err != nil || h.svc.CheckStepUp(sess) != nil {
		t.Fatalf("login step-up not counted: %v", err)
	}

	h.clock.Advance(StepUpWindow)
	b.me()
	expect(t, b.post("/api/exec", "{}"), 401, "stepup_required")
	if err := h.svc.CheckStepUp(sess); err != ErrStepUpRequired {
		t.Fatalf("CheckStepUp = %v", err)
	}

	expect(t, b.post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`, CSRFHeader, ""), 403, "csrf_failed")
	expect(t, b.post("/api/auth/stepup", `{"code":"000000"}`), 401, "invalid_credentials")
	code := totpCode(t, secret, h.clock.Now())
	rr := b.post("/api/auth/stepup", `{"code":"`+code+`"}`)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), "stepUpValidUntil") {
		t.Fatalf("stepup: %d %s", rr.Code, rr.Body)
	}
	b.me() // the new session has a new CSRF token
	if rr := b.post("/api/exec", "{}"); rr.Code != 200 {
		t.Fatalf("exec after stepup: %d %s", rr.Code, rr.Body)
	}
	// A Session obtained before the step-up (a WebSocket) gains nothing: the
	// session was replaced.
	if err := h.svc.CheckStepUp(sess); err != ErrUnauthenticated {
		t.Fatalf("old session after step-up: %v", err)
	}
	if _, err := h.svc.Revalidate(ctx, sess); err != ErrUnauthenticated {
		t.Fatalf("Revalidate of the old session: %v", err)
	}
	sess, err = h.svc.Authenticate(req())
	if err != nil || h.svc.CheckStepUp(sess) != nil {
		t.Fatalf("new session lacks the step-up: %v", err)
	}
	// The same code cannot step up twice.
	b.me()
	expect(t, b.post("/api/auth/stepup", `{"code":"`+code+`"}`), 401, "invalid_credentials")
	if !slices.Contains(h.actions(), "stepup:success") || !slices.Contains(h.actions(), "stepup:failure") {
		t.Fatalf("audit %v", h.actions())
	}
	if err := h.svc.CheckStepUp(Session{}); err != ErrUnauthenticated {
		t.Fatal("zero session accepted")
	}
}

func TestRevalidate(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer", "k9w:editor"}, true)
	ctx := context.Background()
	b := h.browser()
	b.fullLogin("alice", secret)
	r, _ := http.NewRequest(http.MethodGet, testOrigin+"/", nil)
	r.AddCookie(&http.Cookie{Name: CookieName, Value: b.cookie})
	sess, err := h.svc.Authenticate(r)
	if err != nil {
		t.Fatal(err)
	}

	// HTTP activity keeps a socket's session alive past the cookie's lastSeen.
	for range 3 {
		h.clock.Advance(20 * time.Minute)
		if rr, _ := b.me(); rr.Code != 200 {
			t.Fatal("me failed")
		}
		if _, err := h.svc.Revalidate(ctx, sess); err != nil {
			t.Fatalf("Revalidate after activity: %v", err)
		}
	}
	// Revalidate itself is not activity.
	h.clock.Advance(29 * time.Minute)
	if _, err := h.svc.Revalidate(ctx, sess); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(2 * time.Minute)
	if _, err := h.svc.Revalidate(ctx, sess); err != ErrUnauthenticated {
		t.Fatalf("idle socket: %v", err)
	}

	// Group change ends the session.
	b.fullLogin("alice", secret)
	r.Header.Del("Cookie")
	r.AddCookie(&http.Cookie{Name: CookieName, Value: b.cookie})
	sess, _ = h.svc.Authenticate(r)
	h.update("alice", func(u *store.User) { u.Groups = []string{"k9w:viewer"} })
	h.clock.Advance(DefaultUserCacheTTL)
	if _, err := h.svc.Revalidate(ctx, sess); err != ErrUnauthenticated {
		t.Fatalf("group change: %v", err)
	}
	if _, err := h.svc.Revalidate(ctx, Session{}); err != ErrUnauthenticated {
		t.Fatal("zero session")
	}

	// Logout ends it at once.
	h.clock.Advance(time.Minute)
	b.fullLogin("alice", secret)
	r.Header.Del("Cookie")
	r.AddCookie(&http.Cookie{Name: CookieName, Value: b.cookie})
	sess, _ = h.svc.Authenticate(r)
	b.post("/api/auth/logout", `{}`)
	if _, err := h.svc.Revalidate(ctx, sess); err != ErrUnauthenticated {
		t.Fatalf("after logout: %v", err)
	}
	if err := h.svc.CheckStepUp(sess); err != ErrUnauthenticated {
		t.Fatalf("CheckStepUp after logout: %v", err)
	}
}

func TestGroupsCheckedAtRequestTime(t *testing.T) {
	bad := []string{
		"system:masters", "system:authenticated", "system:serviceaccounts",
		"system:serviceaccount:kube-system:default", "System:Masters", "k9w:root", "cluster-admin",
	}
	for _, g := range bad {
		t.Run(g, func(t *testing.T) {
			h := newHarness(t, nil)
			secret := h.addUser("alice", []string{"k9w:viewer"}, true)
			b := h.browser()
			b.fullLogin("alice", secret)
			// The record is edited behind k9w's back.
			h.update("alice", func(u *store.User) { u.Groups = []string{"k9w:viewer", g} })
			h.clock.Advance(DefaultUserCacheTTL)
			rr, _ := b.me()
			expect(t, rr, 403, "forbidden")
			// And login refuses it too.
			h.clock.Advance(time.Minute)
			expect(t, h.browser().login("alice", testPassword), 403, "forbidden")
		})
	}
}

func TestMiddlewarePassesThroughWithoutCookie(t *testing.T) {
	h := newHarness(t, nil)
	rr := h.browser().do(http.MethodGet, "/api/me", "")
	expect(t, rr, 401, "unauthenticated")
	if rr.Header().Get("Set-Cookie") != "" {
		t.Fatal("cookie set without one")
	}
	// A garbage cookie is cleared.
	b := h.browser()
	b.cookie = "garbage"
	rr = b.do(http.MethodGet, "/api/me", "")
	expect(t, rr, 401, "unauthenticated")
	if !strings.Contains(rr.Header().Get("Set-Cookie"), "Max-Age=0") {
		t.Fatalf("garbage cookie not cleared: %q", rr.Header().Get("Set-Cookie"))
	}
}

func TestClientIPUsedForAudit(t *testing.T) {
	h := newOptionalHarness(t, func(o *Options) {
		o.TrustedProxies = mustPrefixes("10.0.0.0/8")
	})
	b := h.browser()
	b.ip = "10.1.2.3:5000"
	b.do("POST", "/api/auth/login", `{"username":"x","password":"y"}`, "X-Forwarded-For", "203.0.113.50, 10.9.9.9")
	ev := h.rec.Events()
	if len(ev) == 0 || ev[0].SourceIP.String() != "203.0.113.50" || ev[0].Action != audit.Login {
		t.Fatalf("events %+v", ev)
	}
}
