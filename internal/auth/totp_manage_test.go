package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	pathTOTPChangeBegin  = "/api/auth/totp/change/begin"
	pathTOTPChangeFinish = "/api/auth/totp/change/finish"
	pathTOTPRemove       = "/api/auth/totp/remove"
	pathRecoveryCodes    = "/api/auth/recovery-codes"
)

type totpBeginResp struct {
	Secret     string `json:"secret"`
	OTPAuthURL string `json:"otpauthUrl"`
	Pending    string `json:"pending"`
}

func beginTOTPChange(t *testing.T, b *browser) totpBeginResp {
	t.Helper()
	rr := ok(t, b.post(pathTOTPChangeBegin, `{}`))
	var out totpBeginResp
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Secret == "" || out.OTPAuthURL == "" || out.Pending == "" {
		t.Fatalf("incomplete begin response: %+v", out)
	}
	return out
}

func finishBody(pending, code string) string {
	b, _ := json.Marshal(totpChangeFinishRequest{Pending: pending, Code: code})
	return string(b)
}

func TestSelfServiceFactorGuards(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("ann", viewer, true)
	k := newSoftKey(t)
	h.addPasskey("ann", k, "key")

	routes := []struct {
		path string
		body string
	}{
		{pathTOTPChangeBegin, `{}`},
		{pathTOTPChangeFinish, `{"pending":"x","code":"123456"}`},
		{pathTOTPRemove, `{}`},
		{pathRecoveryCodes, `{}`},
	}

	// Unauthenticated, wrong method, wrong content-type, unknown field.
	anon := h.browser()
	for _, rt := range routes {
		expect(t, anon.do(http.MethodGet, rt.path, ""), 405, "method_not_allowed")
		expect(t, anon.post(rt.path, rt.body, "Content-Type", "text/plain"), 415, "unsupported_media_type")
		expect(t, anon.post(rt.path, `{"unknown":1}`), 400, "bad_request")
		expect(t, anon.post(rt.path, rt.body), 401, "unauthenticated")
	}

	// Recovery-code login is NEVER a step-up, so every route refuses it.
	rec := h.browser()
	ok(t, rec.login("ann", testPassword))
	ok(t, rec.post("/api/auth/totp", `{"recoveryCode":"`+h.codes["ann"][0]+`"}`))
	ok(t, firstOf(rec.me()))
	for _, rt := range routes {
		expect(t, rec.post(rt.path, rt.body), 401, "stepup_required")
	}

	// Fresh TOTP login has a step-up, but CSRF and Origin are still enforced.
	b := h.browser()
	b.fullLogin("ann", secret)
	tok := b.csrf
	for _, rt := range routes {
		b.csrf = ""
		expect(t, b.post(rt.path, rt.body), 403, "csrf_failed")
		b.csrf = "wrong-token"
		expect(t, b.post(rt.path, rt.body), 403, "csrf_failed")
		b.csrf = tok
		b.origin = "https://evil.example.test"
		expect(t, b.post(rt.path, rt.body), 403, "invalid_origin")
		b.origin = testOrigin
	}

	// Step-up older than 5 minutes (6 min) is refused even though StepUpWindow is 15 min.
	h.clock.Advance(6 * time.Minute)
	ok(t, firstOf(b.me()))
	for _, rt := range routes {
		expect(t, b.post(rt.path, rt.body), 401, "stepup_required")
	}

	// Per-address rate limit applies.
	hLim := newHarness(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 10, IPEvery: time.Hour} })
	sec2 := hLim.addUser("ann", viewer, true)
	bl := hLim.browser()
	bl.fullLogin("ann", sec2)
	// Drain the remaining IP tokens with begin calls.
	var limited bool
	for range 15 {
		rr := bl.post(pathTOTPChangeBegin, `{}`)
		if rr.Code == http.StatusTooManyRequests {
			expect(t, rr, 429, "rate_limited")
			limited = true
			break
		}
		ok(t, rr)
	}
	if !limited {
		t.Fatal("per-address rate limit never triggered")
	}
}

func TestPasskeyFirstAddsTOTP(t *testing.T) {
	h := newHarness(t, nil)
	k := h.passkeyUser("ann", viewer)
	codes, hashes, err := newRecoveryCodes("ann")
	if err != nil {
		t.Fatal(err)
	}
	h.codes["ann"] = codes
	h.update("ann", func(u *store.User) { u.RecoveryCodeHashes = hashes })

	b := h.signedIn("ann", k)
	other := h.signedIn("ann", k)
	epochBefore := h.user("ann").SessionEpoch

	// handleEnroll stays refused for an account that already has a passkey.
	expect(t, b.post("/api/auth/totp/enroll", `{}`), 409, "already_enrolled")

	// Begin returns secret, otpauthUrl and sealed pending token (not in cookie).
	cookieBefore := b.cookie
	beg := beginTOTPChange(t, b)
	if b.cookie != cookieBefore {
		t.Fatal("begin modified session cookie")
	}
	if !strings.HasPrefix(beg.OTPAuthURL, "otpauth://totp/k9w:ann?") || !strings.Contains(beg.OTPAuthURL, "secret="+beg.Secret) {
		t.Fatalf("unexpected otpauthUrl: %s", beg.OTPAuthURL)
	}
	if strings.Contains(beg.Pending, beg.Secret) || strings.Contains(beg.Pending, "ann") {
		t.Fatalf("pending leaks plaintext: %s", beg.Pending)
	}

	// Step-up expires after 6 min; a fresh passkey step-up changes SID while
	// keeping loginRef, so the same pending token still works within 10 min.
	h.clock.Advance(6 * time.Minute)
	ok(t, firstOf(b.me()))
	expect(t, b.post(pathTOTPChangeFinish, finishBody(beg.Pending, totpCode(t, beg.Secret, h.clock.Now()))), 401, "stepup_required")
	o := parseOptions(t, b.post(pathStepUpBegin, `{}`))
	ok(t, b.post(pathStepUpFinish, assertionBody(k.assert(o))))
	ok(t, firstOf(b.me()))

	code := totpCode(t, beg.Secret, h.clock.Now())
	ok(t, b.post(pathTOTPChangeFinish, finishBody(beg.Pending, code)))

	u := h.user("ann")
	if !u.TOTP.Enabled || u.TOTP.SecretEnc == "" || u.TOTP.LastStep <= 0 {
		t.Fatalf("TOTP not saved properly: %+v", u.TOTP)
	}
	if u.SessionEpoch != epochBefore {
		t.Fatalf("adding TOTP bumped epoch from %d to %d", epochBefore, u.SessionEpoch)
	}
	if len(u.RecoveryCodeHashes) != len(hashes) || u.RecoveryCodeHashes[0] != hashes[0] {
		t.Fatal("recovery codes changed when adding TOTP")
	}
	// Other sessions survive when adding TOTP.
	ok(t, firstOf(other.me()))

	// Audit event records step=added and never leaks secret or code.
	ev := h.lastEvent(audit.TOTPEnroll)
	if ev.User != "ann" || ev.Outcome != audit.Success || ev.Detail != "step=added" {
		t.Fatalf("audit: %+v", ev)
	}
	for _, e := range h.rec.Events() {
		if strings.Contains(e.Detail, beg.Secret) || strings.Contains(e.Detail, code) {
			t.Fatalf("secret or code leaked in audit: %+v", e)
		}
	}

	// GET /api/auth/webauthn/credentials reflects totp=true.
	rr := ok(t, b.do(http.MethodGet, pathCredentials, ""))
	var creds struct {
		TOTP          bool `json:"totp"`
		RecoveryCodes int  `json:"recoveryCodes"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &creds)
	if !creds.TOTP || creds.RecoveryCodes != recoveryCodeCount {
		t.Fatalf("credentials: %+v", creds)
	}

	// Replay protection after adding TOTP:
	// 1) Replaying the same code on step-up or VerifyTOTPForUser fails (LastStep recorded).
	expect(t, b.post("/api/auth/stepup", `{"code":"`+code+`"}`), 401, "invalid_credentials")
	if _, err := h.svc.VerifyTOTPForUser(t.Context(), "ann", code); err == nil {
		t.Fatal("VerifyTOTPForUser accepted code already used in finish")
	}
	// 2) Replaying pending immediately fails.
	expect(t, b.post(pathTOTPChangeFinish, finishBody(beg.Pending, code)), 401, "pending_expired")
	// 3) Replaying pending 60s later with a fresh valid code STILL fails (PrevFP changed!).
	h.clock.Advance(time.Minute)
	nextCode := totpCode(t, beg.Secret, h.clock.Now())
	expect(t, b.post(pathTOTPChangeFinish, finishBody(beg.Pending, nextCode)), 401, "pending_expired")

	// The new TOTP works for a fresh login.
	fresh := h.browser()
	fresh.fullLogin("ann", beg.Secret)
}

func TestReplaceTOTPEndsOtherSessionsAndRotatesCookie(t *testing.T) {
	h := newHarness(t, nil)
	oldSecret := h.addUser("ann", viewer, true)
	acctBefore, err := h.svc.Account(t.Context(), "ann")
	if err != nil {
		t.Fatal(err)
	}

	b1 := h.browser()
	b1.fullLogin("ann", oldSecret)
	h.clock.Advance(time.Minute)
	b2 := h.browser()
	b2.fullLogin("ann", oldSecret)

	beg := beginTOTPChange(t, b1)
	oldCookie := b1.cookie
	epochBefore := h.user("ann").SessionEpoch
	oldHashes := append([]string(nil), h.user("ann").RecoveryCodeHashes...)

	code := totpCode(t, beg.Secret, h.clock.Now())
	ok(t, b1.post(pathTOTPChangeFinish, finishBody(beg.Pending, code)))

	// New cookie issued, epoch incremented, recovery codes preserved.
	if b1.cookie == "" || b1.cookie == oldCookie {
		t.Fatal("replace did not issue a new cookie")
	}
	u := h.user("ann")
	if u.SessionEpoch != epochBefore+1 {
		t.Fatalf("epoch = %d, want %d", u.SessionEpoch, epochBefore+1)
	}
	if len(u.RecoveryCodeHashes) != len(oldHashes) || u.RecoveryCodeHashes[0] != oldHashes[0] {
		t.Fatal("recovery codes changed when replacing TOTP")
	}
	if ev := h.lastEvent(audit.TOTPEnroll); ev.Outcome != audit.Success || ev.Detail != "step=replaced" {
		t.Fatalf("audit: %+v", ev)
	}

	// b1 keeps working with the new cookie; b2 and the old cookie end.
	ok(t, firstOf(b1.me()))
	expect(t, firstOf(b2.me()), 401, "unauthenticated")

	// An in-flight request carrying the old cookie gets 401 and must NOT clear
	// the browser's new cookie (old.SID was rotated in table before epoch stored).
	stale := h.browser()
	stale.cookie = oldCookie
	rr := stale.do(http.MethodGet, "/api/me", "")
	expect(t, rr, 401, "unauthenticated")
	for _, c := range rr.Result().Cookies() {
		if name, _ := h.svc.Cookie(); c.Name == name && c.MaxAge < 0 {
			t.Fatal("in-flight old cookie cleared the new cookie")
		}
	}

	// Pending token cannot be replayed with the new session (epoch + PrevFP changed).
	h.clock.Advance(time.Minute)
	expect(t, b1.post(pathTOTPChangeFinish, finishBody(beg.Pending, totpCode(t, beg.Secret, h.clock.Now()))), 401, "pending_expired")

	// Old TOTP secret no longer works; new one works.
	h.clock.Advance(time.Minute)
	b3 := h.browser()
	ok(t, b3.login("ann", testPassword))
	expect(t, b3.post("/api/auth/totp", `{"code":"`+totpCode(t, oldSecret, h.clock.Now())+`"}`), 401, "invalid_credentials")
	ok(t, b3.post("/api/auth/totp", `{"code":"`+totpCode(t, beg.Secret, h.clock.Now())+`"}`))

	// Telegram TOTPFingerprint and SessionEpoch both changed.
	acctAfter, err := h.svc.Account(t.Context(), "ann")
	if err != nil {
		t.Fatal(err)
	}
	if acctAfter.TOTPFingerprint == "" || acctAfter.TOTPFingerprint == acctBefore.TOTPFingerprint {
		t.Fatalf("TOTPFingerprint did not change: before=%q after=%q", acctBefore.TOTPFingerprint, acctAfter.TOTPFingerprint)
	}
	if acctAfter.SessionEpoch != acctBefore.SessionEpoch+1 {
		t.Fatalf("SessionEpoch = %d, want %d", acctAfter.SessionEpoch, acctBefore.SessionEpoch+1)
	}
}

func TestPendingTokenValidationAndBudget(t *testing.T) {
	h := newHarness(t, nil)
	secAnn := h.addUser("ann", viewer, true)
	secBob := h.addUser("bob", viewer, true)

	ann1 := h.browser()
	ann1.fullLogin("ann", secAnn)
	h.clock.Advance(time.Minute)
	ann2 := h.browser()
	ann2.fullLogin("ann", secAnn)
	bob := h.browser()
	bob.fullLogin("bob", secBob)

	beg := beginTOTPChange(t, ann1)
	validCode := totpCode(t, beg.Secret, h.clock.Now())

	// Empty pending -> 400.
	expect(t, ann1.post(pathTOTPChangeFinish, finishBody("", validCode)), 400, "bad_request")

	// Another account's pending token is refused.
	expect(t, bob.post(pathTOTPChangeFinish, finishBody(beg.Pending, validCode)), 401, "pending_expired")

	// Another login of the SAME account (different loginRef) is refused.
	expect(t, ann2.post(pathTOTPChangeFinish, finishBody(beg.Pending, validCode)), 401, "pending_expired")

	// A stored TOTP secret ciphertext (totpAAD, not totpPendingAAD) is refused.
	expect(t, ann1.post(pathTOTPChangeFinish, finishBody(h.user("ann").TOTP.SecretEnc, validCode)), 401, "pending_expired")

	// Tampered token is refused.
	expect(t, ann1.post(pathTOTPChangeFinish, finishBody(beg.Pending+"A", validCode)), 401, "pending_expired")

	// Expired pending token (> 10 minutes) is refused even after a fresh step-up.
	h.clock.Advance(totpPendingTTL)
	ok(t, firstOf(ann1.me()))
	ok(t, ann1.post("/api/auth/stepup", `{"code":"`+totpCode(t, secAnn, h.clock.Now())+`"}`))
	ok(t, firstOf(ann1.me()))
	expect(t, ann1.post(pathTOTPChangeFinish, finishBody(beg.Pending, totpCode(t, beg.Secret, h.clock.Now()))), 401, "pending_expired")

	// Pending from an earlier epoch (e.g. session epoch bumped in store) is refused.
	begEpoch := beginTOTPChange(t, ann1)
	// Simulate an older epoch inside a freshly signed cookie? Instead, delete & recreate
	// or bump epoch via another change: here check that a freshly issued pending with a
	// stale epoch is rejected when cookie has newer epoch.
	k := newSoftKey(t)
	id := h.addPasskey("ann", k, "k")
	ok(t, ann1.post(pathDelete, `{"id":"`+id+`"}`)) // bumps epoch & issues new cookie to ann1
	ok(t, firstOf(ann1.me()))
	expect(t, ann1.post(pathTOTPChangeFinish, finishBody(begEpoch.Pending, totpCode(t, begEpoch.Secret, h.clock.Now()))), 401, "pending_expired")

	// Wrong codes consume the sessionAttempt budget (5 failures end the session)
	// without locking the account.
	h.clock.Advance(time.Minute)
	b := h.browser()
	b.fullLogin("bob", secBob)
	begBob := beginTOTPChange(t, b)
	for i := range 4 {
		expect(t, b.post(pathTOTPChangeFinish, finishBody(begBob.Pending, "000000")), 401, "invalid_credentials")
		if ev := h.lastEvent(audit.TOTPEnroll); ev.Outcome != audit.Failure || ev.Detail != "step=replaced reason=wrong_code" {
			t.Fatalf("attempt %d audit: %+v", i, ev)
		}
	}
	// 5th failure ends the session.
	expect(t, b.post(pathTOTPChangeFinish, finishBody(begBob.Pending, "000000")), 401, "unauthenticated")
	if b.cookie != "" {
		t.Fatal("cookie not cleared after sessionAttempt exhaustion")
	}
	// Account itself is NOT locked: another browser logs in cleanly.
	h.clock.Advance(time.Minute)
	otherBob := h.browser()
	otherBob.fullLogin("bob", secBob)
}

func TestPendingRecreatedAccountDifferentUID(t *testing.T) {
	h := newHarness(t, nil)
	sec1 := h.addUser("ann", viewer, true)
	b1 := h.browser()
	b1.fullLogin("ann", sec1)
	beg1 := beginTOTPChange(t, b1)

	// Delete and recreate ann with the same username (different UID, same epoch=0).
	if err := h.users.Delete(t.Context(), "ann"); err != nil {
		t.Fatal(err)
	}
	sec2 := h.addUser("ann", viewer, true)
	h.clock.Advance(time.Minute)
	b2 := h.browser()
	b2.fullLogin("ann", sec2)

	expect(t, b2.post(pathTOTPChangeFinish, finishBody(beg1.Pending, totpCode(t, beg1.Secret, h.clock.Now()))), 401, "pending_expired")
}

func TestConcurrentTOTPFinishSingleWinner(t *testing.T) {
	for _, mode := range []string{"add", "replace"} {
		t.Run(mode, func(t *testing.T) {
			h := newHarness(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 100} })
			var b *browser
			if mode == "add" {
				k := h.passkeyUser("ann", viewer)
				b = h.signedIn("ann", k)
			} else {
				sec := h.addUser("ann", viewer, true)
				b = h.browser()
				b.fullLogin("ann", sec)
			}
			beg := beginTOTPChange(t, b)
			code := totpCode(t, beg.Secret, h.clock.Now())
			body := finishBody(beg.Pending, code)
			cookie, csrf := b.cookie, b.csrf

			var wins atomic.Int32
			var fails atomic.Int32
			start := make(chan struct{})
			var wg sync.WaitGroup
			for range 6 {
				wg.Add(1)
				go func() {
					defer wg.Done()
					c := h.browser()
					c.cookie, c.csrf = cookie, csrf
					<-start
					rr := c.post(pathTOTPChangeFinish, body)
					if rr.Code == http.StatusOK {
						wins.Add(1)
					} else if rr.Code == http.StatusUnauthorized {
						fails.Add(1)
					} else {
						t.Errorf("unexpected status %d: %s", rr.Code, rr.Body)
					}
				}()
			}
			close(start)
			wg.Wait()
			if wins.Load() != 1 || fails.Load() != 5 {
				t.Fatalf("mode %s: wins=%d fails=%d, want 1 and 5", mode, wins.Load(), fails.Load())
			}
		})
	}
}

func TestTOTPRemoveRules(t *testing.T) {
	h := newHarness(t, nil)

	// 1) Passkey-only user (TOTP not enrolled) -> 403 totp_not_enrolled.
	pk := h.passkeyUser("pkonly", viewer)
	bpk := h.signedIn("pkonly", pk)
	expect(t, bpk.post(pathTOTPRemove, `{}`), 403, "totp_not_enrolled")
	if ev := h.lastEvent(audit.TOTPEnroll); ev.Outcome != audit.Denied || ev.Detail != "step=removed reason=totp_not_enrolled" {
		t.Fatalf("audit: %+v", ev)
	}

	// 2) TOTP-only user -> 409 last_factor.
	secOnly := h.addUser("totponly", viewer, true)
	bt := h.browser()
	bt.fullLogin("totponly", secOnly)
	expect(t, bt.post(pathTOTPRemove, `{}`), 409, "last_factor")
	if !h.user("totponly").TOTP.Enabled {
		t.Fatal("TOTP removed when it was the last factor")
	}
	if ev := h.lastEvent(audit.TOTPEnroll); ev.Outcome != audit.Denied || ev.Detail != "step=removed reason=last_factor" {
		t.Fatalf("audit: %+v", ev)
	}

	// 3) TOTP + passkey for ANOTHER host -> NOT usable -> 409 last_factor.
	secOther := h.addUser("otherhost", viewer, true)
	wrongHost := newSoftKey(t)
	wrongHost.rpID = "other.example.test"
	h.addPasskey("otherhost", wrongHost, "wrong-host")
	bo := h.browser()
	bo.fullLogin("otherhost", secOther)
	expect(t, bo.post(pathTOTPRemove, `{}`), 409, "last_factor")
	if !h.user("otherhost").TOTP.Enabled {
		t.Fatal("TOTP removed with only wrong-host passkey")
	}

	// 3b) TOTP + a passkey that never verified its user: it signs in but is no
	// step-up, so removing TOTP would leave the account unable to manage itself.
	secOld := h.addUser("oldkey", viewer, true)
	legacy := newSoftKey(t)
	legacy.flags = flagUP
	h.addPasskey("oldkey", legacy, "no-pin")
	bl := h.browser()
	bl.fullLogin("oldkey", secOld)
	expect(t, bl.post(pathTOTPRemove, `{}`), 409, "last_factor")

	// 4) TOTP + suspect (cloned) passkey -> NOT usable -> 409 last_factor.
	secSuspect := h.addUser("suspect", viewer, true)
	sk := newSoftKey(t)
	h.addPasskey("suspect", sk, "cloned")
	h.update("suspect", func(u *store.User) {
		k, err := openPasskey(h.keys.TOTP, *u, u.Passkeys[0])
		if err != nil {
			t.Fatal(err)
		}
		k.Suspect = h.clock.Now()
		u.Passkeys[0], _ = sealPasskey(h.keys.TOTP, *u, k.passkeyData)
	})
	bs := h.browser()
	bs.fullLogin("suspect", secSuspect)
	expect(t, bs.post(pathTOTPRemove, `{}`), 409, "last_factor")

	// 5) TOTP + usable passkey -> succeeds, ends other sessions, keeps recovery codes.
	secBoth := h.addUser("both", viewer, true)
	goodKey := newSoftKey(t)
	h.addPasskey("both", goodKey, "good")
	b1 := h.browser()
	b1.fullLogin("both", secBoth)
	h.clock.Advance(time.Minute)
	b2 := h.browser()
	b2.fullLogin("both", secBoth)

	oldCookie := b1.cookie
	epochBefore := h.user("both").SessionEpoch
	ok(t, b1.post(pathTOTPRemove, `{}`))

	u := h.user("both")
	if u.TOTP.Enabled || u.TOTP.SecretEnc != "" {
		t.Fatalf("TOTP still present: %+v", u.TOTP)
	}
	if len(u.RecoveryCodeHashes) != recoveryCodeCount {
		t.Fatalf("recovery codes lost: %d", len(u.RecoveryCodeHashes))
	}
	if u.SessionEpoch != epochBefore+1 {
		t.Fatalf("epoch = %d, want %d", u.SessionEpoch, epochBefore+1)
	}
	if b1.cookie == "" || b1.cookie == oldCookie {
		t.Fatal("remove did not issue a new cookie")
	}
	ok(t, firstOf(b1.me()))
	expect(t, firstOf(b2.me()), 401, "unauthenticated")

	// In-flight old cookie does not clear the new cookie.
	stale := h.browser()
	stale.cookie = oldCookie
	rr := stale.do(http.MethodGet, "/api/me", "")
	expect(t, rr, 401, "unauthenticated")
	for _, c := range rr.Result().Cookies() {
		if name, _ := h.svc.Cookie(); c.Name == name && c.MaxAge < 0 {
			t.Fatal("in-flight old cookie cleared new cookie after remove")
		}
	}
	if ev := h.lastEvent(audit.TOTPEnroll); ev.Outcome != audit.Success || ev.Detail != "step=removed" {
		t.Fatalf("audit: %+v", ev)
	}
	acct, err := h.svc.Account(t.Context(), "both")
	if err != nil {
		t.Fatal(err)
	}
	if acct.TOTPEnabled || acct.TOTPFingerprint != "" {
		t.Fatalf("AccountState after remove: %+v", acct)
	}
}

func TestStoreFailureRestoresCookieOnReplaceAndRemove(t *testing.T) {
	for _, op := range []string{"replace", "remove"} {
		t.Run(op, func(t *testing.T) {
			fb := newFlaky()
			h := newHarness(t, func(o *Options) { o.Users = store.NewUserStore(fb) })
			h.users = store.NewUserStore(fb)
			sec := h.addUser("ann", viewer, true)
			h.addPasskey("ann", newSoftKey(t), "key")
			b := h.browser()
			b.fullLogin("ann", sec)

			var beg totpBeginResp
			if op == "replace" {
				beg = beginTOTPChange(t, b)
			}
			oldCookie := b.cookie
			fb.set(func(f *flaky) { f.failSave = func(int) bool { return true } })

			var rr *httptest.ResponseRecorder
			if op == "replace" {
				rr = b.post(pathTOTPChangeFinish, finishBody(beg.Pending, totpCode(t, beg.Secret, h.clock.Now())))
			} else {
				rr = b.post(pathTOTPRemove, `{}`)
			}
			expect(t, rr, 503, "auth_unavailable")
			if b.cookie == "" || b.cookie == oldCookie {
				t.Fatalf("%s: expected restored usable cookie on store failure", op)
			}

			// Store recovers; the restored cookie works cleanly and oldCookie stays spent.
			fb.set(func(f *flaky) { f.failSave = nil })
			ok(t, firstOf(b.me()))
			stale := h.browser()
			stale.cookie = oldCookie
			expect(t, firstOf(stale.me()), 401, "unauthenticated")
		})
	}
}

func TestRecoveryCodesRenew(t *testing.T) {
	h := newHarness(t, nil)
	sec := h.addUser("ann", viewer, true)
	oldCodes := append([]string(nil), h.codes["ann"]...)

	b1 := h.browser()
	b1.fullLogin("ann", sec)
	h.clock.Advance(time.Minute)
	b2 := h.browser()
	b2.fullLogin("ann", sec)
	epochBefore := h.user("ann").SessionEpoch

	rr := ok(t, b1.post(pathRecoveryCodes, `{}`))
	var out struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.RecoveryCodes) != recoveryCodeCount {
		t.Fatalf("got %d codes, want %d", len(out.RecoveryCodes), recoveryCodeCount)
	}
	// Sessions kept (epoch unchanged).
	if h.user("ann").SessionEpoch != epochBefore {
		t.Fatal("recovery-codes bumped session epoch")
	}
	ok(t, firstOf(b1.me()))
	ok(t, firstOf(b2.me()))

	// Audit event recorded; no recovery codes in audit.
	if ev := h.lastEvent(audit.RecoveryCodesRenew); ev.User != "ann" || ev.Outcome != audit.Success {
		t.Fatalf("audit: %+v", ev)
	}
	for _, e := range h.rec.Events() {
		for _, c := range out.RecoveryCodes {
			if strings.Contains(e.Detail, c) {
				t.Fatalf("recovery code leaked in audit: %+v", e)
			}
		}
	}

	// Old recovery code is refused; new one works.
	b3 := h.browser()
	ok(t, b3.login("ann", testPassword))
	expect(t, b3.post("/api/auth/totp", `{"recoveryCode":"`+oldCodes[0]+`"}`), 401, "invalid_credentials")
	ok(t, b3.post("/api/auth/totp", `{"recoveryCode":"`+out.RecoveryCodes[0]+`"}`))

	// Works for passkey-only account too.
	pk := h.passkeyUser("pkuser", viewer)
	bp := h.signedIn("pkuser", pk)
	rr = ok(t, bp.post(pathRecoveryCodes, `{}`))
	out.RecoveryCodes = nil
	_ = json.Unmarshal(rr.Body.Bytes(), &out)
	if len(out.RecoveryCodes) != recoveryCodeCount || len(h.user("pkuser").RecoveryCodeHashes) != recoveryCodeCount {
		t.Fatalf("passkey-only renewal failed: %d", len(out.RecoveryCodes))
	}

	// Account without any second factor (only reachable in optional harness with contrived step-up) is refused.
	oh := newOptionalHarness(t, nil)
	oh.addUser("nofactor", viewer, false)
	bn := oh.browser()
	bn.fullLogin("nofactor", "")
	p, err := oh.svc.codec.open(bn.cookie)
	if err != nil {
		t.Fatal(err)
	}
	p.StepUp = oh.clock.Now().Unix()
	bn.cookie, _ = oh.svc.codec.seal(p)
	expect(t, bn.post(pathRecoveryCodes, `{}`), 401, "enroll_required")
	if ev := oh.lastEvent(audit.RecoveryCodesRenew); ev.Outcome != audit.Denied || ev.Detail != "reason=enroll_required" {
		t.Fatalf("audit: %+v", ev)
	}
}

func TestSelfServiceFactorsAcrossReplicas(t *testing.T) {
	r := newReplicas(t, nil)
	k := r.a.passkeyUser("ann", viewer)
	b1 := r.a.signedIn("ann", k)
	b2 := r.b.signedIn("ann", k)

	// 1) Add TOTP: begin on A, finish on B.
	beg := beginTOTPChange(t, b1.on(r.a))
	code := totpCode(t, beg.Secret, r.a.clock.Now())
	ok(t, b1.on(r.b).post(pathTOTPChangeFinish, finishBody(beg.Pending, code)))
	// Replay on A fails too.
	r.a.clock.Advance(time.Minute)
	expect(t, b1.on(r.a).post(pathTOTPChangeFinish, finishBody(beg.Pending, totpCode(t, beg.Secret, r.a.clock.Now()))), 401, "pending_expired")
	// Other session on B survived add.
	ok(t, firstOf(b2.on(r.b).me()))

	// 2) Replace TOTP: begin on B, finish on A; other session on B ends.
	beg2 := beginTOTPChange(t, b1.on(r.b))
	ok(t, b1.on(r.a).post(pathTOTPChangeFinish, finishBody(beg2.Pending, totpCode(t, beg2.Secret, r.a.clock.Now()))))
	// Caller's new cookie works on B.
	ok(t, firstOf(b1.on(r.b).me()))
	// After user cache TTL, b2 on B sees the new epoch and is rejected.
	r.a.clock.Advance(DefaultUserCacheTTL + time.Second)
	expect(t, firstOf(b2.on(r.b).me()), 401, "unauthenticated")

	// 3) Renew recovery codes on A; new code works on B.
	o := parseOptions(t, b1.on(r.a).post(pathStepUpBegin, `{}`))
	ok(t, b1.on(r.b).post(pathStepUpFinish, assertionBody(k.assert(o))))
	ok(t, firstOf(b1.on(r.a).me()))
	rr := ok(t, b1.on(r.a).post(pathRecoveryCodes, `{}`))
	var rc struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &rc)
	b3 := r.b.browser()
	ok(t, b3.login("ann", testPassword))
	ok(t, b3.post("/api/auth/totp", `{"recoveryCode":"`+rc.RecoveryCodes[0]+`"}`))

	// 4) Remove TOTP on B; caller's new cookie works on A.
	ok(t, b1.on(r.b).post(pathTOTPRemove, `{}`))
	ok(t, firstOf(b1.on(r.a).me()))
	if u, err := r.a.users.Get(context.Background(), "ann"); err != nil || u.TOTP.Enabled {
		t.Fatalf("TOTP still enabled across replicas: %+v %v", u.TOTP, err)
	}
}
