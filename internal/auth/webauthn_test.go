package auth

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

var viewer = []string{"k9w:viewer"}

// loginNext is the answer of the password step.
type loginNext struct {
	Next    string      `json:"next"`
	Methods authMethods `json:"methods"`
}

func nextOf(t *testing.T, rr *httptest.ResponseRecorder) loginNext {
	t.Helper()
	var n loginNext
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &n); err != nil {
		t.Fatal(err)
	}
	return n
}

func ok(t *testing.T, rr *httptest.ResponseRecorder) *httptest.ResponseRecorder {
	t.Helper()
	if rr.Code != http.StatusOK {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	return rr
}

// events returns the audit events of one action.
func (h *harness) events(a audit.Action) []audit.Event {
	var out []audit.Event
	for _, e := range h.rec.Events() {
		if e.Action == a {
			out = append(out, e)
		}
	}
	return out
}

func (h *harness) lastEvent(a audit.Action) audit.Event {
	h.t.Helper()
	ev := h.events(a)
	if len(ev) == 0 {
		h.t.Fatalf("no %s event in %v", a, h.actions())
	}
	return ev[len(ev)-1]
}

// passkeyUser makes an account whose only second factor is a new passkey.
func (h *harness) passkeyUser(name string, groups []string) *softKey {
	h.t.Helper()
	h.addUser(name, groups, false)
	k := newSoftKey(h.t)
	h.addPasskey(name, k, "key")
	return k
}

// signedIn returns a browser with a full session made with k.
func (h *harness) signedIn(name string, k *softKey) *browser {
	h.t.Helper()
	b := h.browser()
	ok(h.t, b.login(name, testPassword))
	ok(h.t, b.passkeyLogin(k))
	ok(h.t, firstOf(b.me()))
	return b
}

func firstOf(rr *httptest.ResponseRecorder, _ map[string]any) *httptest.ResponseRecorder { return rr }

func TestRelyingParty(t *testing.T) {
	for _, c := range []struct {
		origin, id string
	}{
		{"https://k9w.example.com", "k9w.example.com"},
		{"https://k9w.example.com:8443", "k9w.example.com"},
		{"http://localhost:8080", "localhost"},
		{"https://localhost", "localhost"},
		// No passkeys: an IP address, plain HTTP elsewhere, a bare host name.
		{"http://127.0.0.1:8080", ""},
		{"http://[::1]:8080", ""},
		{"https://10.0.0.5", ""},
		{"https://[2001:db8::1]:8443", ""},
		{"http://k9w.example.com", ""},
		{"https://k9w", ""},
	} {
		rp := newRelyingParty(c.origin)
		if rp.id != c.id || (rp.wa != nil) != (c.id != "") || (rp.reason == "") != (c.id != "") {
			t.Errorf("%s: id %q reason %q, want id %q", c.origin, rp.id, rp.reason, c.id)
		}
	}
}

func TestPasskeyEnrollAtFirstLogin(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("ann", viewer, false)
	b := h.browser()
	n := nextOf(t, b.login("ann", testPassword))
	if n.Next != "enroll_totp" || !n.Methods.WebAuthn.Available || n.Methods.Enrolled {
		t.Fatalf("next %+v", n)
	}
	o := parseOptions(t, b.post(pathRegisterBegin, `{}`))
	if o.PasswordRequired || o.PublicKey.RP.ID != "k9w.example.test" || o.PublicKey.User.Name != "ann" ||
		o.PublicKey.Attestation != "none" || o.PublicKey.Selection.ResidentKey != "discouraged" ||
		o.PublicKey.Selection.UserVerification != "preferred" || o.PublicKey.Timeout != 120000 {
		t.Fatalf("options %+v", o)
	}
	k := newSoftKey(t)
	rr := ok(t, b.post(pathRegisterFinish, registerBody("  my laptop ", k.attest(o), "")))
	var out struct {
		ID            string
		RecoveryCodes []string
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &out); err != nil || out.ID != passkeyID(k.id) || len(out.RecoveryCodes) != recoveryCodeCount {
		t.Fatalf("finish %s: %v", rr.Body, err)
	}
	// A full session that counts as a step-up.
	ok(t, firstOf(b.me()))
	ok(t, b.post("/api/exec", `{}`))

	u := h.user("ann")
	if len(u.Passkeys) != 1 || u.TOTP.Enabled || len(u.RecoveryCodeHashes) != recoveryCodeCount || u.Schema != store.UserSchemaPasskeys {
		t.Fatalf("user %+v", u)
	}
	p, err := openPasskey(h.keys.TOTP, u, u.Passkeys[0])
	if err != nil || p.Label != "my laptop" || p.RPID != "k9w.example.test" || strings.Join(p.Transports, ",") != "internal" || p.Flags&(flagUP|flagUV) != flagUP|flagUV {
		t.Fatalf("passkey %+v: %v", p, err)
	}
	// The record holds nothing readable of the credential.
	raw, _ := json.Marshal(u)
	for _, leak := range []string{"my laptop", b64(k.id), "publicKey"} {
		if strings.Contains(string(raw), leak) {
			t.Fatalf("record shows %q: %s", leak, raw)
		}
	}
	if e := h.lastEvent(audit.WebAuthnRegister); e.Outcome != audit.Success || e.Detail != "cred="+out.ID[:8] || e.User != "ann" {
		t.Fatalf("audit %+v", e)
	}

	// The next login asks for the passkey, and a recovery code still works.
	b2 := h.browser()
	n = nextOf(t, b2.login("ann", testPassword))
	if n.Next != "totp" || n.Methods.TOTP || !n.Methods.Passkey || !n.Methods.Recovery || !n.Methods.Enrolled {
		t.Fatalf("next %+v", n)
	}
	expect(t, b2.post("/api/auth/totp", `{"code":"123456"}`), 403, "totp_not_enrolled")
	if b2.cookie == "" {
		t.Fatal("the pending login was dropped")
	}
	ok(t, b2.post("/api/auth/totp", `{"recoveryCode":"`+out.RecoveryCodes[0]+`"}`))
	ok(t, firstOf(b2.me()))
	// A recovery code is no step-up, and there is no TOTP to step up with.
	expect(t, b2.post("/api/exec", `{}`), 401, "stepup_required")
	expect(t, b2.post("/api/auth/stepup", `{"code":"123456"}`), 403, "totp_not_enrolled")
}

func TestPasskeyLogin(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("ann", viewer, true)
	k := newSoftKey(t)
	h.addPasskey("ann", k, "phone")
	b := h.browser()
	n := nextOf(t, b.login("ann", testPassword))
	if n.Next != "totp" || !n.Methods.TOTP || !n.Methods.Passkey {
		t.Fatalf("next %+v", n)
	}
	expect(t, firstOf(b.me()), 401, "totp_required")
	o := parseOptions(t, b.post(pathLoginBegin, `{}`))
	if o.PublicKey.RPID != "k9w.example.test" || len(o.PublicKey.AllowCredentials) != 1 || o.PublicKey.AllowCredentials[0].ID != b64(k.id) ||
		o.PublicKey.UserVerification != "preferred" || o.PublicKey.Timeout != 120000 {
		t.Fatalf("options %+v", o)
	}
	k.counter = 7
	ok(t, b.post(pathLoginFinish, assertionBody(k.assert(o))))
	ok(t, firstOf(b.me()))
	ok(t, b.post("/api/exec", `{}`))
	p, err := openPasskey(h.keys.TOTP, h.user("ann"), h.user("ann").Passkeys[0])
	if err != nil || p.SignCount != 7 || !p.LastUsed.Equal(h.clock.Now()) {
		t.Fatalf("passkey %+v: %v", p, err)
	}
	e := h.lastEvent(audit.WebAuthnLogin)
	if e.Outcome != audit.Success || e.Detail != "cred="+passkeyID(k.id)[:8] {
		t.Fatalf("audit %+v", e)
	}
	for _, e := range h.rec.Events() {
		for _, leak := range []string{b64(k.id), passkeyID(k.id), b64(k.publicKey())} {
			if strings.Contains(e.Detail+e.Name+e.Resource, leak) {
				t.Fatalf("audit leaked the credential: %+v", e)
			}
		}
	}
	// TOTP stays an equal choice.
	b2 := h.browser()
	h.clock.Advance(time.Minute)
	b2.fullLogin("ann", secret)
}

func TestPasskeyRefusesBadAssertions(t *testing.T) {
	for _, c := range []struct {
		name   string
		answer func(h *harness, k *softKey, o options) string
	}{
		{"wrong origin", func(_ *harness, k *softKey, o options) string {
			k.origin = "https://evil.example.test"
			return k.assert(o)
		}},
		{"origin with another port", func(_ *harness, k *softKey, o options) string {
			k.origin = testOrigin + ":8443"
			return k.assert(o)
		}},
		{"wrong RP ID hash", func(_ *harness, k *softKey, o options) string {
			k.rpID = "evil.example.test"
			return k.assert(o)
		}},
		{"user not present", func(_ *harness, k *softKey, o options) string {
			k.flags = flagUV
			return k.assert(o)
		}},
		{"wrong ceremony type", func(_ *harness, k *softKey, o options) string { return k.assertType(o, "webauthn.create") }},
		{"wrong challenge", func(_ *harness, k *softKey, o options) string {
			o.PublicKey.Challenge = b64([]byte("another challenge, 32 bytes long"))
			return k.assert(o)
		}},
		{"signed by another key", func(h *harness, k *softKey, o options) string {
			other := newSoftKey(h.t)
			other.id = k.id
			return other.assert(o)
		}},
		{"unknown credential", func(h *harness, _ *softKey, o options) string { return newSoftKey(h.t).assert(o) }},
		{"not an assertion", func(_ *harness, _ *softKey, _ options) string { return `{"id":"x"}` }},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, nil)
			k := h.passkeyUser("ann", viewer)
			b := h.browser()
			ok(t, b.login("ann", testPassword))
			o := parseOptions(t, b.post(pathLoginBegin, `{}`))
			expect(t, b.post(pathLoginFinish, assertionBody(c.answer(h, k, o))), 401, "invalid_credentials")
			expect(t, firstOf(b.me()), 401, "totp_required")
			e := h.lastEvent(audit.WebAuthnLogin)
			if e.Outcome != audit.Failure || !strings.HasPrefix(e.Detail, "reason=") {
				t.Fatalf("audit %+v", e)
			}
		})
	}
}

// A user verification flag is asked for but not required: the password is the
// other factor.
func TestPasskeyWithoutUserVerification(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("ann", viewer, false)
	k := newSoftKey(t)
	k.flags = flagUP
	b := h.browser()
	ok(t, b.login("ann", testPassword))
	ok(t, b.register(k, "security key", ""))
	b2 := h.browser()
	ok(t, b2.login("ann", testPassword))
	ok(t, b2.passkeyLogin(k))
}

func TestPasskeyRegistrationRefusals(t *testing.T) {
	for _, c := range []struct {
		name  string
		spoil func(k *softKey, o *options)
	}{
		{"wrong origin", func(k *softKey, _ *options) { k.origin = "https://evil.example.test" }},
		{"wrong RP ID hash", func(k *softKey, _ *options) { k.rpID = "evil.example.test" }},
		{"user not present", func(k *softKey, _ *options) { k.flags = 0 }},
		{"wrong challenge", func(_ *softKey, o *options) { o.PublicKey.Challenge = b64([]byte("another challenge, 32 bytes long")) }},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.addUser("ann", viewer, false)
			b := h.browser()
			ok(t, b.login("ann", testPassword))
			o := parseOptions(t, b.post(pathRegisterBegin, `{}`))
			k := newSoftKey(t)
			c.spoil(k, &o)
			expect(t, b.post(pathRegisterFinish, registerBody("k", k.attest(o), "")), 401, "invalid_credentials")
			if u := h.user("ann"); u.HasSecondFactor() {
				t.Fatalf("stored %+v", u)
			}
		})
	}
}

// What the client sends is stored, so its size is bounded.
func TestPasskeyRegistrationSizeLimits(t *testing.T) {
	for _, c := range []struct {
		name    string
		pad, id int
		stored  bool
	}{
		{"padded key within the limit", 1024, 32, true},
		{"oversized public key", maxPublicKey, 32, false},
		{"longest credential ID", 0, maxCredentialID, true},
		{"credential ID too long", 0, maxCredentialID + 1, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			h := newHarness(t, nil)
			h.addUser("ann", viewer, false)
			b := h.browser()
			ok(t, b.login("ann", testPassword))
			o := parseOptions(t, b.post(pathRegisterBegin, `{}`))
			k := newSoftKey(t)
			k.pad = c.pad
			k.id = bytes.Repeat([]byte{7}, c.id)
			rr := b.post(pathRegisterFinish, registerBody("k", k.attest(o), ""))
			if c.stored {
				ok(t, rr)
			} else {
				expect(t, rr, 401, "invalid_credentials")
			}
			if u := h.user("ann"); u.HasSecondFactor() != c.stored {
				t.Fatalf("stored %v, want %v", u.HasSecondFactor(), c.stored)
			}
		})
	}
}

func TestPasskeyChallengeIsSingleUse(t *testing.T) {
	h := newHarness(t, func(o *Options) {
		// Many failures in a row; the waits are tested elsewhere.
		o.RateLimits = RateLimits{Schedule: []time.Duration{0}}
	})
	k := h.passkeyUser("ann", viewer)
	b := h.browser()
	ok(t, b.login("ann", testPassword))
	pending := b.cookie
	o := parseOptions(t, b.post(pathLoginBegin, `{}`))
	cred := k.assert(o)
	ok(t, b.post(pathLoginFinish, assertionBody(cred)))

	// The same request again, from a copy of the pending cookie.
	replay := h.browser()
	replay.cookie = pending
	expect(t, replay.post(pathLoginFinish, assertionBody(cred)), 401, "challenge_expired")
	// A captured assertion does not answer a new challenge.
	parseOptions(t, replay.post(pathLoginBegin, `{}`))
	expect(t, replay.post(pathLoginFinish, assertionBody(cred)), 401, "invalid_credentials")
	// And a refused answer spends the challenge too.
	o = parseOptions(t, replay.post(pathLoginBegin, `{}`))
	expect(t, replay.post(pathLoginFinish, assertionBody(newSoftKey(t).assert(o))), 401, "invalid_credentials")
	expect(t, replay.post(pathLoginFinish, assertionBody(k.assert(o))), 401, "challenge_expired")
}

// A challenge belongs to one pending login and one purpose.
func TestPasskeyChallengeIsBound(t *testing.T) {
	h := newHarness(t, nil)
	k := h.passkeyUser("ann", viewer)
	one, two := h.browser(), h.browser()
	ok(t, one.login("ann", testPassword))
	ok(t, two.login("ann", testPassword))
	o := parseOptions(t, one.post(pathLoginBegin, `{}`))
	expect(t, two.post(pathLoginFinish, assertionBody(k.assert(o))), 401, "challenge_expired")
	ok(t, one.post(pathLoginFinish, assertionBody(k.assert(o))))
	ok(t, firstOf(one.me()))
	// A registration challenge does not finish a step-up.
	reg := parseOptions(t, one.post(pathRegisterBegin, `{}`))
	expect(t, one.post(pathStepUpFinish, assertionBody(k.assert(reg))), 401, "challenge_expired")
}

func TestPasskeyChallengeExpires(t *testing.T) {
	h := newHarness(t, nil)
	k := h.passkeyUser("ann", viewer)
	b := h.browser()
	ok(t, b.login("ann", testPassword))
	o := parseOptions(t, b.post(pathLoginBegin, `{}`))
	h.clock.Advance(passkeyChallengeTTL)
	expect(t, b.post(pathLoginFinish, assertionBody(k.assert(o))), 401, "challenge_expired")
	if e := h.lastEvent(audit.WebAuthnLogin); e.Detail != "reason=challenge_expired" {
		t.Fatalf("audit %+v", e)
	}
	o = parseOptions(t, b.post(pathLoginBegin, `{}`))
	h.clock.Advance(passkeyChallengeTTL - time.Second)
	ok(t, b.post(pathLoginFinish, assertionBody(k.assert(o))))
}

func TestPasskeyCounterRegression(t *testing.T) {
	h := newHarness(t, nil)
	k := h.passkeyUser("ann", viewer)
	login := func(counter uint32) *httptest.ResponseRecorder {
		h.clock.Advance(time.Minute)
		k.counter = counter
		b := h.browser()
		ok(t, b.login("ann", testPassword))
		return b.passkeyLogin(k)
	}
	// An authenticator without a counter says 0 every time.
	ok(t, login(0))
	ok(t, login(0))
	ok(t, login(5))
	for _, bad := range []uint32{5, 3, 0} {
		expect(t, login(bad), 401, "passkey_cloned")
		e := h.lastEvent(audit.WebAuthnLogin)
		if e.Outcome != audit.Denied || e.Detail != "reason=possible_clone cred="+passkeyID(k.id)[:8] {
			t.Fatalf("audit %+v", e)
		}
	}
	ok(t, login(6))
	// The same holds for a step-up.
	b := h.browser()
	h.clock.Advance(time.Minute)
	k.counter = 7
	ok(t, b.login("ann", testPassword))
	ok(t, b.passkeyLogin(k))
	ok(t, firstOf(b.me()))
	o := parseOptions(t, b.post(pathStepUpBegin, `{}`))
	expect(t, b.post(pathStepUpFinish, assertionBody(k.assert(o))), 401, "passkey_cloned")
	if e := h.lastEvent(audit.StepUp); e.Detail != "method=passkey reason=possible_clone cred="+passkeyID(k.id)[:8] {
		t.Fatalf("audit %+v", e)
	}
}

func TestPasskeyWrongUser(t *testing.T) {
	h := newHarness(t, nil)
	ann := h.passkeyUser("ann", viewer)
	h.passkeyUser("bob", viewer)
	b := h.browser()
	ok(t, b.login("bob", testPassword))
	o := parseOptions(t, b.post(pathLoginBegin, `{}`))
	for _, c := range o.PublicKey.AllowCredentials {
		if c.ID == b64(ann.id) {
			t.Fatal("bob is offered ann's passkey")
		}
	}
	expect(t, b.post(pathLoginFinish, assertionBody(ann.assert(o))), 401, "invalid_credentials")
	expect(t, firstOf(b.me()), 401, "totp_required")
}

func TestPasskeyStepUp(t *testing.T) {
	h := newHarness(t, nil)
	k := h.passkeyUser("ann", viewer)
	b := h.signedIn("ann", k)
	h.clock.Advance(StepUpWindow)
	ok(t, firstOf(b.me()))
	expect(t, b.post("/api/exec", `{}`), 401, "stepup_required")

	token := b.csrf
	b.csrf = ""
	expect(t, b.post(pathStepUpBegin, `{}`), 403, "csrf_failed")
	b.csrf = token
	o := parseOptions(t, b.post(pathStepUpBegin, `{}`))
	old := b.cookie
	cred := k.assert(o)
	rr := ok(t, b.post(pathStepUpFinish, assertionBody(cred)))
	if !strings.Contains(rr.Body.String(), `"stepUpValidUntil":"`+h.clock.Now().Add(StepUpWindow).Format(time.RFC3339)) {
		t.Fatalf("answer %s", rr.Body)
	}
	if b.cookie == old {
		t.Fatal("the session was not rotated")
	}
	ok(t, firstOf(b.me()))
	ok(t, b.post("/api/exec", `{}`))
	stale := h.browser()
	stale.cookie = old
	expect(t, firstOf(stale.me()), 401, "unauthenticated")
	if e := h.lastEvent(audit.StepUp); e.Outcome != audit.Success || e.Detail != "method=passkey cred="+passkeyID(k.id)[:8] {
		t.Fatalf("audit %+v", e)
	}
	// Replayed against the new session.
	expect(t, b.post(pathStepUpFinish, assertionBody(cred)), 401, "challenge_expired")
}

// A cookie that only proves the password never adds a second factor to an
// account that has one.
func TestPendingLoginCannotAddAFactor(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("totp", viewer, true)
	h.passkeyUser("key", viewer)
	for _, name := range []string{"totp", "key"} {
		b := h.browser()
		ok(t, b.login(name, testPassword))
		expect(t, b.post(pathRegisterBegin, `{}`), 401, "unauthenticated")
		expect(t, b.post("/api/auth/totp/enroll", `{}`), 401, "unauthenticated")
	}

	// Two logins waiting for enrollment: once one enrolls, the other cannot.
	h.addUser("new", viewer, false)
	h.clock.Advance(time.Minute)
	owner, other, otp := h.browser(), h.browser(), h.browser()
	for _, b := range []*browser{owner, other, otp} {
		ok(t, b.login("new", testPassword))
	}
	late := parseOptions(t, other.post(pathRegisterBegin, `{}`))
	rr := ok(t, otp.post("/api/auth/totp/enroll", `{}`))
	var start struct{ Secret string }
	if err := json.Unmarshal(rr.Body.Bytes(), &start); err != nil {
		t.Fatal(err)
	}
	ok(t, owner.register(newSoftKey(t), "mine", ""))
	expect(t, other.post(pathRegisterFinish, registerBody("theirs", newSoftKey(t).attest(late), "")), 409, "already_enrolled")
	expect(t, other.post(pathRegisterBegin, `{}`), 409, "already_enrolled")
	expect(t, otp.post("/api/auth/totp/enroll", `{"code":"`+totpCode(t, start.Secret, h.clock.Now())+`"}`), 409, "already_enrolled")
	expect(t, other.post("/api/auth/totp/enroll", `{}`), 409, "already_enrolled")
	if u := h.user("new"); len(u.Passkeys) != 1 || u.TOTP.Enabled {
		t.Fatalf("user %+v", u)
	}

	// Nor does a signed-in user with only a passkey start TOTP enrollment.
	k := h.passkeyUser("kim", viewer)
	h.clock.Advance(time.Minute)
	b := h.signedIn("kim", k)
	expect(t, b.post("/api/auth/totp/enroll", `{}`), 409, "already_enrolled")
}

func TestPasskeyAddNeedsFreshStepUp(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("ann", viewer, true)
	b := h.browser()
	b.fullLogin("ann", secret)
	h.clock.Advance(AdminStepUpWindow)
	expect(t, b.post(pathRegisterBegin, `{}`), 401, "stepup_required")

	ok(t, b.post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`))
	ok(t, firstOf(b.me()))
	token := b.csrf
	b.csrf = ""
	expect(t, b.post(pathRegisterBegin, `{}`), 403, "csrf_failed")
	b.csrf = token
	cookie := b.cookie
	k := newSoftKey(t)
	rr := ok(t, b.register(k, "second", ""))
	if strings.Contains(rr.Body.String(), "recoveryCodes") || b.cookie != cookie {
		t.Fatalf("adding a factor changed the login: %s", rr.Body)
	}
	u := h.user("ann")
	if len(u.Passkeys) != 1 || len(u.RecoveryCodeHashes) != recoveryCodeCount || !u.TOTP.Enabled {
		t.Fatalf("user %+v", u)
	}
	// The browser is told what is registered already.
	o := parseOptions(t, b.post(pathRegisterBegin, `{}`))
	if len(o.PublicKey.ExcludeCredentials) != 1 || o.PublicKey.ExcludeCredentials[0].ID != b64(k.id) {
		t.Fatalf("exclude %+v", o.PublicKey.ExcludeCredentials)
	}
}

func TestPasskeyEnrollFromSessionNeedsPassword(t *testing.T) {
	h := newOptionalHarness(t, nil)
	h.addUser("ann", viewer, false)
	b, other := h.browser(), h.browser()
	b.fullLogin("ann", "")
	other.fullLogin("ann", "")
	o := parseOptions(t, b.post(pathRegisterBegin, `{}`))
	if !o.PasswordRequired {
		t.Fatalf("options %+v", o)
	}
	k := newSoftKey(t)
	expect(t, b.post(pathRegisterFinish, registerBody("k", k.attest(o), "")), 400, "bad_request")
	expect(t, b.post(pathRegisterFinish, registerBody("k", k.attest(o), wrongPassword)), 401, "invalid_credentials")
	if h.user("ann").HasSecondFactor() {
		t.Fatal("stored without the password")
	}
	rr := ok(t, b.register(k, "k", testPassword))
	if !strings.Contains(rr.Body.String(), "recoveryCodes") {
		t.Fatalf("answer %s", rr.Body)
	}
	ok(t, firstOf(b.me()))
	h.svc.invalidate("ann")
	expect(t, firstOf(other.me()), 401, "unauthenticated")
}

func TestPasskeyLimitAndDuplicates(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("ann", viewer, true)
	for range MaxPasskeys - 1 {
		h.addPasskey("ann", newSoftKey(t), "k")
	}
	b := h.browser()
	b.fullLogin("ann", secret)
	// Two registrations started with one place left: the later one is refused.
	late := parseOptions(t, b.post(pathRegisterBegin, `{}`))
	last := newSoftKey(t)
	h.addPasskey("ann", last, "tenth")
	expect(t, b.post(pathRegisterFinish, registerBody("eleventh", newSoftKey(t).attest(late), "")), 409, "too_many_passkeys")
	expect(t, b.post(pathRegisterBegin, `{}`), 409, "too_many_passkeys")

	// A credential registered to one account cannot be registered to another.
	h.addUser("bob", viewer, false)
	bob := h.browser()
	ok(t, bob.login("bob", testPassword))
	expect(t, bob.register(last, "stolen", ""), 409, "passkey_exists")
	if h.user("bob").HasSecondFactor() {
		t.Fatal("stored a second copy")
	}
}

func TestPasskeyListRenameDelete(t *testing.T) {
	h := newHarness(t, nil)
	k := h.passkeyUser("ann", viewer)
	first := passkeyID(k.id)
	b := h.signedIn("ann", k)
	second := newSoftKey(t)
	ok(t, b.register(second, "spare", ""))

	rr := ok(t, b.do(http.MethodGet, pathCredentials, ""))
	var list struct {
		Available   bool
		RPID        string `json:"rpId"`
		Max         int
		TOTP        bool
		Credentials []passkeyInfo
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &list); err != nil || !list.Available || list.RPID != "k9w.example.test" || list.Max != MaxPasskeys || list.TOTP || len(list.Credentials) != 2 {
		t.Fatalf("list %s: %v", rr.Body, err)
	}
	if c := list.Credentials[1]; c.ID != passkeyID(second.id) || c.Label != "spare" || !c.Usable || c.CreatedAt.IsZero() || !c.LastUsedAt.IsZero() {
		t.Fatalf("entry %+v", c)
	}
	if body := rr.Body.String(); strings.Contains(body, b64(k.id)) || strings.Contains(body, b64(k.publicKey())) || strings.Contains(body, "publicKey") {
		t.Fatalf("list shows the credential: %s", body)
	}

	for _, label := range []string{"", "   ", strings.Repeat("x", maxPasskeyLabel+1), "bad\u0007label", "bidi\u202elabel"} {
		body, _ := json.Marshal(map[string]string{"id": first, "label": label})
		expect(t, b.post(pathRename, string(body)), 400, "invalid_label")
	}
	expect(t, b.post(pathRename, `{"id":"nope","label":"x"}`), 404, "passkey_not_found")
	ok(t, b.post(pathRename, `{"id":"`+first+`","label":"Điện thoại"}`))
	if p, err := openPasskey(h.keys.TOTP, h.user("ann"), h.user("ann").Passkeys[0]); err != nil || p.Label != "Điện thoại" {
		t.Fatalf("label %+v %v", p, err)
	}
	if e := h.lastEvent(audit.WebAuthnRename); e.Outcome != audit.Success || e.Detail != "cred="+first[:8] {
		t.Fatalf("audit %+v", e)
	}

	// Renaming and deleting need the CSRF token and a fresh step-up.
	h.clock.Advance(AdminStepUpWindow)
	ok(t, firstOf(b.me()))
	expect(t, b.post(pathRename, `{"id":"`+first+`","label":"y"}`), 401, "stepup_required")
	expect(t, b.post(pathDelete, `{"id":"`+first+`"}`), 401, "stepup_required")
	b2 := h.signedIn("ann", second)
	token := b2.csrf
	b2.csrf = ""
	expect(t, b2.post(pathDelete, `{"id":"`+first+`"}`), 403, "csrf_failed")
	b2.csrf = token
	b2.origin = "https://evil.example.test"
	expect(t, b2.post(pathDelete, `{"id":"`+first+`"}`), 403, "invalid_origin")
	b2.origin = testOrigin

	oldCookie := b2.cookie
	ok(t, b2.post(pathDelete, `{"id":"`+first+`"}`))
	if u := h.user("ann"); len(u.Passkeys) != 1 || u.Passkeys[0].ID != passkeyID(second.id) {
		t.Fatalf("user %+v", u)
	}
	if e := h.lastEvent(audit.WebAuthnDelete); e.Outcome != audit.Success || e.Detail != "cred="+first[:8] {
		t.Fatalf("audit %+v", e)
	}
	// This session goes on with a new cookie; every other one ends.
	if b2.cookie == oldCookie || b2.cookie == "" {
		t.Fatal("no new cookie")
	}
	ok(t, firstOf(b2.me()))
	expect(t, firstOf(b.me()), 401, "unauthenticated")
	stale := h.browser()
	stale.cookie = oldCookie
	expect(t, firstOf(stale.me()), 401, "unauthenticated")
	// The step-up survives, so the next change needs none.
	expect(t, b2.post(pathDelete, `{"id":"`+passkeyID(second.id)+`"}`), 409, "last_factor")
	if e := h.lastEvent(audit.WebAuthnDelete); e.Outcome != audit.Denied || e.Detail != "reason=last_factor cred="+passkeyID(second.id)[:8] {
		t.Fatalf("audit %+v", e)
	}
	if len(h.user("ann").Passkeys) != 1 {
		t.Fatal("the last factor is gone")
	}
	ok(t, firstOf(b2.me()))
}

func TestPasskeyDeletedCredential(t *testing.T) {
	h := newHarness(t, nil)
	lost := h.passkeyUser("ann", viewer)
	kept := newSoftKey(t)
	h.addPasskey("ann", kept, "kept")
	// A login that began before the passkey was deleted ends with the account's
	// sessions.
	pending := h.browser()
	ok(t, pending.login("ann", testPassword))
	o := parseOptions(t, pending.post(pathLoginBegin, `{}`))
	owner := h.signedIn("ann", kept)
	ok(t, owner.post(pathDelete, `{"id":"`+passkeyID(lost.id)+`"}`))
	expect(t, pending.post(pathLoginFinish, assertionBody(lost.assert(o))), 401, "unauthenticated")

	// A new login is not offered it and does not accept it.
	h.clock.Advance(time.Minute)
	b := h.browser()
	ok(t, b.login("ann", testPassword))
	o = parseOptions(t, b.post(pathLoginBegin, `{}`))
	if len(o.PublicKey.AllowCredentials) != 1 || o.PublicKey.AllowCredentials[0].ID != b64(kept.id) {
		t.Fatalf("allowed %+v", o.PublicKey.AllowCredentials)
	}
	expect(t, b.post(pathLoginFinish, assertionBody(lost.assert(o))), 401, "invalid_credentials")
	if e := h.lastEvent(audit.WebAuthnLogin); e.Detail != "reason=unknown_credential cred="+passkeyID(lost.id)[:8] {
		t.Fatalf("audit %+v", e)
	}
}

func TestPasskeyDeleteWithOtherFactors(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("ann", viewer, true)
	id := h.addPasskey("ann", newSoftKey(t), "only")
	b := h.browser()
	b.fullLogin("ann", secret)
	ok(t, b.post(pathDelete, `{"id":"`+id+`"}`))
	if u := h.user("ann"); len(u.Passkeys) != 0 || u.Schema != 0 || len(u.RecoveryCodeHashes) != recoveryCodeCount {
		t.Fatalf("user %+v", u)
	}

	// Without a required factor the last one may go, and its recovery codes with it.
	o := newOptionalHarness(t, nil)
	k := o.passkeyUser("bob", viewer)
	o.update("bob", func(u *store.User) { u.RecoveryCodeHashes = []string{"x"} })
	bob := o.signedIn("bob", k)
	ok(t, bob.post(pathDelete, `{"id":"`+passkeyID(k.id)+`"}`))
	if u := o.user("bob"); u.HasSecondFactor() || len(u.RecoveryCodeHashes) != 0 {
		t.Fatalf("user %+v", u)
	}

	// A passkey made for another host name does not count as a factor that is left.
	here := h.passkeyUser("cat", viewer)
	elsewhere := newSoftKey(t)
	elsewhere.rpID = "old.example.test"
	h.addPasskey("cat", elsewhere, "old host")
	h.clock.Advance(time.Minute)
	cat := h.signedIn("cat", here)
	expect(t, cat.post(pathDelete, `{"id":"`+passkeyID(here.id)+`"}`), 409, "last_factor")
	ok(t, cat.post(pathDelete, `{"id":"`+passkeyID(elsewhere.id)+`"}`))
}

func TestPasskeyFailuresLockOut(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("ann", viewer, true)
	k := newSoftKey(t)
	h.addPasskey("ann", k, "k")
	b := h.browser()
	ok(t, b.login("ann", testPassword))
	for range 2 {
		o := parseOptions(t, b.post(pathLoginBegin, `{}`))
		expect(t, b.post(pathLoginFinish, assertionBody(newSoftKey(t).assert(o))), 401, "invalid_credentials")
	}
	o := parseOptions(t, b.post(pathLoginBegin, `{}`))
	expect(t, b.post(pathLoginFinish, assertionBody(newSoftKey(t).assert(o))), 401, "invalid_credentials")
	if e := h.lastEvent(audit.Lockout); e.User != "ann" {
		t.Fatalf("audit %+v", e)
	}
	rr := b.post(pathLoginBegin, `{}`)
	expect(t, rr, 429, "locked")
	if rr.Header().Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
	expect(t, b.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`), 429, "locked")
}

func TestPasskeyEndpointsRefuseWrongCalls(t *testing.T) {
	h := newHarness(t, nil)
	k := h.passkeyUser("ann", viewer)
	anon := h.browser()
	for _, p := range []string{pathRegisterBegin, pathLoginBegin, pathStepUpBegin} {
		expect(t, anon.post(p, `{}`), 401, "unauthenticated")
	}
	expect(t, anon.do(http.MethodGet, "/api/auth/methods", ""), 401, "unauthenticated")
	expect(t, anon.do(http.MethodGet, pathCredentials, ""), 401, "unauthenticated")
	expect(t, anon.do(http.MethodGet, pathLoginBegin, ""), 405, "method_not_allowed")
	expect(t, anon.post(pathCredentials, `{}`), 405, "method_not_allowed")
	expect(t, anon.post("/api/auth/webauthn/other", `{}`), 404, "not_found")

	b := h.browser()
	ok(t, b.login("ann", testPassword))
	expect(t, b.do(http.MethodGet, pathCredentials, ""), 401, "totp_required")
	expect(t, b.post(pathStepUpBegin, `{}`), 401, "totp_required")
	for _, origin := range []string{"", "https://evil.example.test"} {
		b.origin = origin
		expect(t, b.post(pathLoginBegin, `{}`), 403, "invalid_origin")
		expect(t, b.post(pathLoginFinish, `{"credential":{}}`), 403, "invalid_origin")
	}
	b.origin = testOrigin
	expect(t, b.post(pathLoginFinish, `{"credential":"`+strings.Repeat("A", maxPasskeyBody)+`"}`), 413, "body_too_large")
	expect(t, b.post(pathLoginBegin, `{"x":1}`), 400, "bad_request")
	var m authMethods
	rr := ok(t, b.do(http.MethodGet, "/api/auth/methods", ""))
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil || !m.Passkey || m.TOTP || !m.Enrolled || !m.WebAuthn.Available {
		t.Fatalf("methods %s: %v", rr.Body, err)
	}
	ok(t, b.passkeyLogin(k))
	ok(t, b.do(http.MethodGet, "/api/auth/methods", ""))
}

func TestPasskeysUnavailableAtAnIPAddress(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.ExternalOrigin = "http://127.0.0.1:8080" })
	if h.svc.PasskeysUnavailable() == "" {
		t.Fatal("passkeys offered at an IP address")
	}
	h.addUser("new", viewer, false)
	b := h.browser()
	b.origin = "http://127.0.0.1:8080"
	n := nextOf(t, b.login("new", testPassword))
	if n.Methods.WebAuthn.Available || n.Methods.WebAuthn.Reason == "" {
		t.Fatalf("next %+v", n)
	}
	expect(t, b.post(pathRegisterBegin, `{}`), 403, "webauthn_unavailable")
	// An account whose passkeys cannot be used here is not offered enrollment.
	h.passkeyUser("ann", viewer)
	n = nextOf(t, b.login("ann", testPassword))
	if n.Next != "totp" || n.Methods.Passkey || n.Methods.TOTP || !n.Methods.Enrolled {
		t.Fatalf("next %+v", n)
	}
	expect(t, b.post(pathLoginBegin, `{}`), 403, "webauthn_unavailable")
	expect(t, b.post("/api/auth/totp/enroll", `{}`), 401, "unauthenticated")
}

func TestPasskeySealIsBoundToTheAccount(t *testing.T) {
	h := newHarness(t, nil)
	h.passkeyUser("ann", viewer)
	h.addUser("bob", viewer, false)
	ann := h.user("ann")
	stolen := ann.Passkeys[0]
	if _, err := openPasskey(h.keys.TOTP, ann, stolen); err != nil {
		t.Fatal(err)
	}
	// Copied into another record.
	if _, err := openPasskey(h.keys.TOTP, h.user("bob"), stolen); err == nil {
		t.Fatal("opened for another account")
	}
	// A later account of the same name.
	again := ann
	again.ID = "another"
	if _, err := openPasskey(h.keys.TOTP, again, stolen); err == nil {
		t.Fatal("opened for a recreated account")
	}
	// Under another ID, or changed.
	renamed := stolen
	renamed.ID = passkeyID([]byte("x"))
	changed := stolen
	changed.Data = changed.Data[:len(changed.Data)-4] + "AAAA"
	for _, p := range []store.Passkey{renamed, changed, {ID: stolen.ID, Data: "v1:"}, {ID: stolen.ID, Data: "plain"}} {
		if _, err := openPasskey(h.keys.TOTP, ann, p); err == nil {
			t.Fatalf("opened %+v", p)
		}
	}
	// In a record it does not open in, it still is a factor (no enrollment),
	// but answers nothing.
	h.update("bob", func(u *store.User) { u.Passkeys = []store.Passkey{stolen} })
	b := h.browser()
	n := nextOf(t, b.login("bob", testPassword))
	if n.Next != "totp" || n.Methods.Passkey {
		t.Fatalf("next %+v", n)
	}
	expect(t, b.post(pathLoginBegin, `{}`), 409, "no_passkey")
}

func TestAdminResetClearsPasskeys(t *testing.T) {
	h := newHarness(t, nil)
	k := h.passkeyUser("root", []string{AdminGroup})
	h.passkeyUser("ann", viewer)
	h.addPasskey("ann", newSoftKey(t), "two")
	admin := h.signedIn("root", k)
	rr := ok(t, admin.do(http.MethodGet, "/api/admin/users", ""))
	if !strings.Contains(rr.Body.String(), `"username":"ann","groups":["k9w:viewer"],"totp":false,"passkeys":2`) {
		t.Fatalf("users %s", rr.Body)
	}
	ok(t, admin.post("/api/admin/users/ann/reset-2fa", `{}`))
	if u := h.user("ann"); u.HasSecondFactor() || len(u.RecoveryCodeHashes) != 0 {
		t.Fatalf("user %+v", u)
	}
	b := h.browser()
	if n := nextOf(t, b.login("ann", testPassword)); n.Next != "enroll_totp" {
		t.Fatalf("next %+v", n)
	}
}

func TestTemporaryPasswordThenPasskey(t *testing.T) {
	h := newHarness(t, nil)
	k := h.passkeyUser("ann", viewer)
	h.update("ann", func(u *store.User) { u.MustChangePassword = true })
	b := h.browser()
	if n := nextOf(t, b.login("ann", testPassword)); n.Next != "change_password" {
		t.Fatalf("next %+v", n)
	}
	expect(t, b.post(pathLoginBegin, `{}`), 401, "unauthenticated")
	expect(t, b.post(pathRegisterBegin, `{}`), 401, "unauthenticated")
	n := nextOf(t, b.post("/api/auth/password", `{"current":"`+testPassword+`","new":"another-fake-password"}`))
	if n.Next != "totp" || !n.Methods.Passkey {
		t.Fatalf("next %+v", n)
	}
	ok(t, b.passkeyLogin(k))
}

func TestChallengeStoreIsBounded(t *testing.T) {
	cs := newChallengeStore(3)
	now := time.Unix(1000, 0)
	p := payload{User: "ann"}
	ctx := context.Background()
	put := func(sid string, at time.Time) {
		if err := cs.put(ctx, challengeKey{sid, ceremonyLogin}, challenge{user: "ann", expires: at.Add(time.Minute)}, at); err != nil {
			t.Fatal(err)
		}
	}
	take := func(sid string, p payload, at time.Time) bool {
		_, ok, err := cs.take(ctx, challengeKey{sid, ceremonyLogin}, p, at)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}
	for i, sid := range []string{"a", "b", "c", "d"} {
		put(sid, now.Add(time.Duration(i)*time.Second))
	}
	if len(cs.m) != 3 {
		t.Fatalf("%d entries", len(cs.m))
	}
	if take("a", p, now) {
		t.Fatal("the oldest was kept")
	}
	// Expired entries go first.
	put("e", now.Add(time.Hour))
	if len(cs.m) != 1 {
		t.Fatalf("%d entries", len(cs.m))
	}
	// Another account does not get it, and asking spends it.
	if take("e", payload{User: "bob"}, now.Add(time.Hour)) {
		t.Fatal("given to another account")
	}
	if take("e", p, now.Add(time.Hour)) {
		t.Fatal("given twice")
	}
}

// Of two concurrent answers carrying the same counter, one passes.
func TestPasskeyConcurrentCounter(t *testing.T) {
	h := newHarness(t, nil)
	k := h.passkeyUser("ann", viewer)
	k.counter = 9
	one, two := h.browser(), h.browser()
	ok(t, one.login("ann", testPassword))
	ok(t, two.login("ann", testPassword))
	bodies := []string{
		assertionBody(k.assert(parseOptions(t, one.post(pathLoginBegin, `{}`)))),
		assertionBody(k.assert(parseOptions(t, two.post(pathLoginBegin, `{}`)))),
	}
	got := make(chan int, 2)
	for i, b := range []*browser{one, two} {
		go func() {
			got <- b.post(pathLoginFinish, bodies[i]).Code
		}()
	}
	a, c := <-got, <-got
	if a+c != 200+401 {
		t.Fatalf("answers %d and %d", a, c)
	}
}
