package auth

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// c4BPasskeyLogin is a login that waits for its passkey: the password was sent.
func c4BPasskeyLogin(t *testing.T, mod func(*Options)) (*harness, *softKey, *browser) {
	t.Helper()
	h := newHarness(t, mod)
	k := h.passkeyUser("ann", viewer)
	b := h.browser()
	ok(t, b.login("ann", testPassword))
	return h, k, b
}

// c4BSigned is a user with a passkey, signed in with it.
func c4BSigned(t *testing.T, mod func(*Options)) (*harness, *softKey, *browser) {
	t.Helper()
	h := newHarness(t, mod)
	k := h.passkeyUser("ann", viewer)
	return h, k, h.signedIn("ann", k)
}

// c4BTotpSigned is a user with TOTP, signed in with it, and a passkey.
func c4BTotpSigned(t *testing.T, mod func(*Options)) (*harness, *softKey, *browser, string) {
	t.Helper()
	h := newHarness(t, mod)
	secret := h.addUser("tom", viewer, true)
	k := newSoftKey(t)
	id := h.addPasskey("tom", k, "key")
	b := h.browser()
	b.fullLogin("tom", secret)
	return h, k, b, id
}

func c4BMarkSuspect(t *testing.T, h *harness, name string) {
	t.Helper()
	u := h.user(name)
	k, err := openPasskey(h.keys.TOTP, u, u.Passkeys[0])
	if err != nil {
		t.Fatal(err)
	}
	k.Suspect = h.clock.Now().UTC()
	p, err := sealPasskey(h.keys.TOTP, u, k.passkeyData)
	if err != nil {
		t.Fatal(err)
	}
	h.update(name, func(u *store.User) { u.Passkeys[0] = p })
}

func c4BEditorsOnly(t *testing.T, h *harness) {
	t.Helper()
	gp, err := NewGroupPolicy([]string{"k9w:editor"})
	if err != nil {
		t.Fatal(err)
	}
	h.svc.groups = gp
}

// --- login ------------------------------------------------------------------

func TestC4AuthB_PasskeyLoginStops(t *testing.T) {
	t.Run("without a login waiting", func(t *testing.T) {
		h := newHarness(t, nil)
		expect(t, h.browser().post(pathLoginFinish, assertionBody("{}")), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("from an address over its limit", func(t *testing.T) {
		_, _, b := c4BPasskeyLogin(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 1} })
		expect(t, b.post(pathLoginFinish, assertionBody("{}")), http.StatusTooManyRequests, "rate_limited")
	})
	t.Run("for an account that was disabled", func(t *testing.T) {
		h, _, b := c4BPasskeyLogin(t, nil)
		h.update("ann", func(u *store.User) { u.Disabled = true })
		expect(t, b.post(pathLoginBegin, `{}`), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("with the accounts unreadable at the start", func(t *testing.T) {
		h, _, b := c4BPasskeyLogin(t, nil)
		h.c4BWrap().onGet = func(string) error { return errC4BBoom }
		expect(t, b.post(pathLoginBegin, `{}`), http.StatusServiceUnavailable, "auth_unavailable")
	})
	t.Run("with a relying party that cannot make a request", func(t *testing.T) {
		h, _, b := c4BPasskeyLogin(t, nil)
		h.svc.rp.wa.Config.RPID = ""
		expect(t, b.post(pathLoginBegin, `{}`), http.StatusInternalServerError, "internal")
	})
	t.Run("with the accounts failing while the answer is checked", func(t *testing.T) {
		h, k, b := c4BPasskeyLogin(t, nil)
		o := parseOptions(t, b.post(pathLoginBegin, `{}`))
		h.c4BWrap().onUpdate = func(string) error { return errC4BBoom }
		expect(t, b.post(pathLoginFinish, assertionBody(k.assert(o))), http.StatusServiceUnavailable, "auth_unavailable")
	})
	t.Run("with the account deleted while the answer is checked", func(t *testing.T) {
		h, k, b := c4BPasskeyLogin(t, nil)
		o := parseOptions(t, b.post(pathLoginBegin, `{}`))
		h.c4BWrap().onUpdate = func(string) error { return store.ErrNotFound }
		expect(t, b.post(pathLoginFinish, assertionBody(k.assert(o))), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("when the passkey turns suspect meanwhile", func(t *testing.T) {
		h, k, b := c4BPasskeyLogin(t, nil)
		o := parseOptions(t, b.post(pathLoginBegin, `{}`))
		c4BMarkSuspect(t, h, "ann")
		expect(t, b.post(pathLoginFinish, assertionBody(k.assert(o))), http.StatusUnauthorized, "passkey_cloned")
	})
	t.Run("when the passkey stops opening meanwhile", func(t *testing.T) {
		h, k, b := c4BPasskeyLogin(t, nil)
		o := parseOptions(t, b.post(pathLoginBegin, `{}`))
		h.update("ann", func(u *store.User) { u.Passkeys[0].Data = "garbage" })
		expect(t, b.post(pathLoginFinish, assertionBody(k.assert(o))), http.StatusUnauthorized, "invalid_credentials")
	})
	t.Run("when the groups are no longer allowed", func(t *testing.T) {
		h, k, b := c4BPasskeyLogin(t, nil)
		o := parseOptions(t, b.post(pathLoginBegin, `{}`))
		c4BEditorsOnly(t, h)
		expect(t, b.post(pathLoginFinish, assertionBody(k.assert(o))), http.StatusForbidden, "forbidden")
		if e := h.lastEvent(audit.WebAuthnLogin); e.Outcome != audit.Denied || !strings.Contains(e.Detail, "group_not_allowed") {
			t.Fatalf("%+v", e)
		}
	})
	t.Run("with no entropy for the session", func(t *testing.T) {
		// The two IDs of the session, then the nonce of its cookie.
		for _, n := range []int{1, 3} {
			h, k, b := c4BPasskeyLogin(t, nil)
			_ = h
			o := parseOptions(t, b.post(pathLoginBegin, `{}`))
			restore := c4BEntropyFails(t, n)
			rr := b.post(pathLoginFinish, assertionBody(k.assert(o)))
			restore()
			if rr.Code != http.StatusInternalServerError {
				t.Errorf("entropy fails from read %d: %d %s", n, rr.Code, rr.Body)
			}
		}
	})
}

// A step-up that is answered wrongly again and again ends the session.
func TestC4AuthB_PasskeyStepUpFailuresEndTheSession(t *testing.T) {
	_, _, b := c4BSigned(t, nil)
	for range DefaultLimitsStepUpFailures - 1 {
		expect(t, b.post(pathStepUpFinish, assertionBody("{}")), http.StatusUnauthorized, "challenge_expired")
	}
	expect(t, b.post(pathStepUpFinish, assertionBody("{}")), http.StatusUnauthorized, "unauthenticated")
	if rr, _ := b.me(); rr.Code != http.StatusUnauthorized {
		t.Fatalf("the session lives: %d", rr.Code)
	}
}

// DefaultLimitsStepUpFailures is how many wrong step-up answers end a session.
var DefaultLimitsStepUpFailures = RateLimits{}.withDefaults().StepUpFailures

func TestC4AuthB_PasskeyStepUpStops(t *testing.T) {
	t.Run("from another origin", func(t *testing.T) {
		_, _, b := c4BSigned(t, nil)
		b.origin = "https://evil.example"
		expect(t, b.post(pathStepUpBegin, `{}`), http.StatusForbidden, "invalid_origin")
		expect(t, b.post(pathStepUpFinish, assertionBody("{}")), http.StatusForbidden, "invalid_origin")
	})
	t.Run("with a body that is not JSON", func(t *testing.T) {
		_, _, b := c4BSigned(t, nil)
		expect(t, b.post(pathStepUpBegin, `{nope`), http.StatusBadRequest, "bad_request")
		expect(t, b.post(pathStepUpFinish, `{nope`), http.StatusBadRequest, "bad_request")
	})
	t.Run("without a session", func(t *testing.T) {
		h := newHarness(t, nil)
		expect(t, h.browser().post(pathStepUpFinish, assertionBody("{}")), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("from an address over its limit", func(t *testing.T) {
		// The three steps of the sign-in took the burst.
		_, _, b := c4BSigned(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 3} })
		expect(t, b.post(pathStepUpBegin, `{}`), http.StatusTooManyRequests, "rate_limited")
	})
	t.Run("with the accounts unreadable", func(t *testing.T) {
		h, _, b := c4BSigned(t, nil)
		h.c4BWrap().onGet = func(string) error { return errC4BBoom }
		expect(t, b.post(pathStepUpBegin, `{}`), http.StatusServiceUnavailable, "auth_unavailable")
	})
	t.Run("with a relying party that cannot make a request", func(t *testing.T) {
		h, _, b := c4BSigned(t, nil)
		h.svc.rp.wa.Config.RPID = ""
		expect(t, b.post(pathStepUpBegin, `{}`), http.StatusInternalServerError, "internal")
	})
}

// With an external URL that passkeys cannot work at, every passkey request is
// refused for that.
func TestC4AuthB_PasskeysRefusedWhereTheyCannotWork(t *testing.T) {
	const origin = "https://10.0.0.5"
	h := newHarness(t, func(o *Options) { o.ExternalOrigin = origin })
	secret := h.addUser("tom", viewer, true)
	b := h.browser()
	b.origin = origin
	b.fullLogin("tom", secret)
	body := registerBody("key", `{}`, "")
	for path, req := range map[string]string{
		pathLoginFinish:    assertionBody("{}"),
		pathStepUpBegin:    `{}`,
		pathStepUpFinish:   assertionBody("{}"),
		pathRegisterFinish: body,
	} {
		expect(t, b.post(path, req), http.StatusForbidden, "webauthn_unavailable")
	}
}

// --- registration ---------------------------------------------------------

func TestC4AuthB_PasskeyRegistrationStopsBeforeTheCeremony(t *testing.T) {
	t.Run("without a login", func(t *testing.T) {
		h := newHarness(t, nil)
		expect(t, h.browser().post(pathRegisterBegin, `{}`), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("with a session that ended", func(t *testing.T) {
		h, _, b, _ := c4BTotpSigned(t, nil)
		saved := b.cookie
		ok(t, b.post("/api/auth/logout", "{}"))
		b.cookie = saved
		expect(t, b.post(pathRegisterBegin, `{}`), http.StatusUnauthorized, "unauthenticated")
		_ = h
	})
	t.Run("for an account that was disabled while enrolling", func(t *testing.T) {
		h := newHarness(t, nil)
		h.addUser("pat", viewer, false)
		b := h.browser()
		ok(t, b.login("pat", testPassword))
		h.update("pat", func(u *store.User) { u.Disabled = true })
		expect(t, b.post(pathRegisterBegin, `{}`), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("from another origin", func(t *testing.T) {
		_, _, b, _ := c4BTotpSigned(t, nil)
		b.origin = "https://evil.example"
		expect(t, b.post(pathRegisterBegin, `{}`), http.StatusForbidden, "invalid_origin")
	})
	t.Run("after the step-up grew old", func(t *testing.T) {
		h, _, b, _ := c4BTotpSigned(t, nil)
		h.clock.Advance(StepUpWindow + time.Minute)
		expect(t, b.post(pathRegisterBegin, `{}`), http.StatusUnauthorized, "stepup_required")
	})
	t.Run("with a body that is not JSON", func(t *testing.T) {
		_, _, b, _ := c4BTotpSigned(t, nil)
		expect(t, b.post(pathRegisterBegin, `{nope`), http.StatusBadRequest, "bad_request")
		expect(t, b.post(pathRegisterFinish, `{nope`), http.StatusBadRequest, "bad_request")
	})
	t.Run("from an address over its limit while enrolling", func(t *testing.T) {
		h := newHarness(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 1} })
		h.addUser("pat", viewer, false)
		b := h.browser()
		ok(t, b.login("pat", testPassword))
		expect(t, b.post(pathRegisterBegin, `{}`), http.StatusTooManyRequests, "rate_limited")
	})
	t.Run("with a relying party that cannot make a request", func(t *testing.T) {
		h, _, b, _ := c4BTotpSigned(t, nil)
		h.svc.rp.wa.Config.RPID = ""
		expect(t, b.post(pathRegisterBegin, `{}`), http.StatusInternalServerError, "internal")
	})
	// A session that has no second factor yet, on a server that did not need one
	// when it was made, is told so; but the account has one since (the cached
	// record is older than the stored one).
	t.Run("with a cached record older than the second factor", func(t *testing.T) {
		h := newOptionalHarness(t, nil)
		h.addUser("pat", viewer, false)
		b := h.browser()
		ok(t, b.login("pat", testPassword))
		ok(t, firstOf(b.me()))
		h.svc.require2FA = true
		h.update("pat", func(u *store.User) {
			u.TOTP = store.TOTP{Enabled: true, SecretEnc: "x"}
		})
		expect(t, b.post(pathRegisterBegin, `{}`), http.StatusUnauthorized, "enroll_required")
	})
}

func TestC4AuthB_PasskeyRegistrationFinishStops(t *testing.T) {
	// enrolling: a login that waits for its second factor to be enrolled, with
	// the options of the passkey it asked for.
	enrolling := func(t *testing.T, mod func(*Options)) (*harness, *softKey, *browser, options) {
		t.Helper()
		h := newHarness(t, mod)
		h.addUser("pat", viewer, false)
		b := h.browser()
		ok(t, b.login("pat", testPassword))
		o := parseOptions(t, b.post(pathRegisterBegin, `{}`))
		return h, newSoftKey(t), b, o
	}
	finish := func(b *browser, k *softKey, o options, label, password string) *httptest.ResponseRecorder {
		return b.post(pathRegisterFinish, registerBody(label, k.attest(o), password))
	}

	t.Run("with a name that is not one", func(t *testing.T) {
		_, k, b, o := enrolling(t, nil)
		expect(t, finish(b, k, o, " ", ""), http.StatusBadRequest, "invalid_label")
	})
	t.Run("without the credential", func(t *testing.T) {
		_, _, b, _ := enrolling(t, nil)
		expect(t, b.post(pathRegisterFinish, `{"label":"key"}`), http.StatusBadRequest, "bad_request")
	})
	t.Run("from an address over its limit", func(t *testing.T) {
		_, k, b, o := enrolling(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 2} })
		expect(t, finish(b, k, o, "key", ""), http.StatusTooManyRequests, "rate_limited")
	})
	t.Run("without a request to answer", func(t *testing.T) {
		h := newHarness(t, nil)
		h.addUser("pat", viewer, false)
		b := h.browser()
		ok(t, b.login("pat", testPassword))
		k := newSoftKey(t)
		o := options{}
		o.PublicKey.Challenge = b64([]byte("0123456789abcdef"))
		expect(t, finish(b, k, o, "key", ""), http.StatusUnauthorized, "challenge_expired")
	})
	t.Run("with a key that cannot be sealed", func(t *testing.T) {
		h, k, b, o := enrolling(t, nil)
		keys := *h.svc.keys
		keys.TOTP = keys.TOTP[:16]
		h.svc.keys = &keys
		expect(t, finish(b, k, o, "key", ""), http.StatusInternalServerError, "internal")
	})
	t.Run("with the accounts unreadable while looking for the credential", func(t *testing.T) {
		h, k, b, o := enrolling(t, nil)
		h.c4BWrap().onList = func() error { return errC4BBoom }
		expect(t, finish(b, k, o, "key", ""), http.StatusServiceUnavailable, "auth_unavailable")
	})
	t.Run("with the accounts unreadable while measuring them", func(t *testing.T) {
		h, k, b, o := enrolling(t, nil)
		lists := 0
		h.c4BWrap().onList = func() error {
			lists++
			if lists > 1 {
				return errC4BBoom
			}
			return nil
		}
		expect(t, finish(b, k, o, "key", ""), http.StatusServiceUnavailable, "auth_unavailable")
	})
	t.Run("with no entropy for the recovery codes", func(t *testing.T) {
		_, k, b, o := enrolling(t, nil)
		restore := c4BEntropyFails(t, 1)
		rr := finish(b, k, o, "key", "")
		restore()
		if rr.Code != http.StatusInternalServerError {
			t.Fatalf("%d %s", rr.Code, rr.Body)
		}
	})
	t.Run("with no entropy for the session", func(t *testing.T) {
		// Ten reads for the recovery codes, then the two IDs and the cookie.
		for _, n := range []int{11, 13} {
			_, k, b, o := enrolling(t, nil)
			restore := c4BEntropyFails(t, n)
			rr := finish(b, k, o, "key", "")
			restore()
			if rr.Code != http.StatusInternalServerError {
				t.Errorf("entropy fails from read %d: %d %s", n, rr.Code, rr.Body)
			}
		}
	})
	t.Run("when the account is disabled meanwhile", func(t *testing.T) {
		h, k, b, o := enrolling(t, nil)
		h.c4BWrap().onUpdate = func(name string) error {
			h.update(name, func(u *store.User) { u.Disabled = true })
			return nil
		}
		expect(t, finish(b, k, o, "key", ""), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("when a second factor is enrolled meanwhile", func(t *testing.T) {
		h, k, b, o := enrolling(t, nil)
		h.c4BWrap().onUpdate = func(name string) error {
			h.update(name, func(u *store.User) { u.TOTP = store.TOTP{Enabled: true, SecretEnc: "x"} })
			return nil
		}
		expect(t, finish(b, k, o, "key", ""), http.StatusConflict, "already_enrolled")
	})
	t.Run("when the groups are no longer allowed", func(t *testing.T) {
		h, k, b, o := enrolling(t, nil)
		c4BEditorsOnly(t, h)
		expect(t, finish(b, k, o, "key", ""), http.StatusForbidden, "forbidden")
	})
}

func TestC4AuthB_PasskeyRegistrationOfAStaleEnrollmentStops(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("pat", viewer, false)
	b := h.browser()
	ok(t, b.login("pat", testPassword))
	h.clock.Advance(2 * time.Hour)
	expect(t, b.post(pathRegisterBegin, `{}`), http.StatusUnauthorized, "unauthenticated")
}

func TestC4AuthB_PasskeyRegistrationOfASessionStops(t *testing.T) {
	t.Run("with the accounts unreadable only at the password", func(t *testing.T) {
		h := newOptionalHarness(t, nil)
		h.addUser("pat", viewer, false)
		b := h.browser()
		ok(t, b.login("pat", testPassword))
		o := parseOptions(t, b.post(pathRegisterBegin, `{}`))
		w := h.c4BWrap()
		reads := 0
		w.onGet = func(string) error {
			reads++
			if reads > 1 {
				return errC4BBoom
			}
			return nil
		}
		expect(t, b.post(pathRegisterFinish, registerBody("key", newSoftKey(t).attest(o), testPassword)), http.StatusServiceUnavailable, "auth_unavailable")
	})
	begin := func(t *testing.T, b *browser) options {
		t.Helper()
		return parseOptions(t, b.post(pathRegisterBegin, `{}`))
	}
	t.Run("with the accounts unreadable while the password is checked", func(t *testing.T) {
		h := newOptionalHarness(t, nil)
		h.addUser("pat", viewer, false)
		b := h.browser()
		ok(t, b.login("pat", testPassword))
		o := begin(t, b)
		h.c4BWrap().onGet = func(string) error { return errC4BBoom }
		expect(t, b.post(pathRegisterFinish, registerBody("key", newSoftKey(t).attest(o), testPassword)), http.StatusServiceUnavailable, "auth_unavailable")
	})
	t.Run("when the second factor goes away meanwhile", func(t *testing.T) {
		h, _, b, _ := c4BTotpSigned(t, nil)
		o := begin(t, b)
		h.c4BWrap().onUpdate = func(name string) error {
			h.update(name, func(u *store.User) { u.TOTP = store.TOTP{}; u.Passkeys = nil })
			return nil
		}
		expect(t, b.post(pathRegisterFinish, registerBody("key", newSoftKey(t).attest(o), "")), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("when the same passkey is added meanwhile", func(t *testing.T) {
		h, _, b, _ := c4BTotpSigned(t, nil)
		o := begin(t, b)
		k := newSoftKey(t)
		h.c4BWrap().onUpdate = func(name string) error {
			h.addPasskey(name, k, "twin")
			return nil
		}
		expect(t, b.post(pathRegisterFinish, registerBody("key", k.attest(o), "")), http.StatusConflict, "passkey_exists")
	})
}

// --- the passkeys of an account ------------------------------------------

func TestC4AuthB_PasskeyListShowsWhatItCannotRead(t *testing.T) {
	h, _, b, _ := c4BTotpSigned(t, nil)
	u := h.user("tom")
	aaguid := []byte{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13, 14, 15, 16}
	k := newSoftKey(t)
	p, err := sealPasskey(h.keys.TOTP, u, passkeyData{
		Label: "hardware", CredentialID: k.id, PublicKey: k.publicKey(), AAGUID: aaguid,
		Flags: k.flags, RPID: "k9w.example.test", Created: h.clock.Now().UTC(),
	})
	if err != nil {
		t.Fatal(err)
	}
	h.update("tom", func(u *store.User) {
		u.Passkeys = append(u.Passkeys, p, store.Passkey{ID: "junk", Data: "garbage"})
	})
	h.svc.invalidate("tom")

	var out struct {
		Credentials []passkeyInfo `json:"credentials"`
	}
	rr := b.do(http.MethodGet, pathCredentials, "")
	if rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	decodeBody(t, rr, &out)
	byID := map[string]passkeyInfo{}
	for _, c := range out.Credentials {
		byID[c.ID] = c
	}
	if got := byID[p.ID]; got.Label != "hardware" || got.AAGUID != "01020304-0506-0708-090a-0b0c0d0e0f10" || !got.Usable {
		t.Fatalf("%+v", got)
	}
	if got := byID["junk"]; got.Label != "unreadable passkey" || got.Usable {
		t.Fatalf("%+v", got)
	}

	expect(t, h.browser().do(http.MethodGet, pathCredentials, ""), http.StatusUnauthorized, "unauthenticated")
	h.c4BWrap().onGet = func(string) error { return errC4BBoom }
	expect(t, b.do(http.MethodGet, pathCredentials, ""), http.StatusServiceUnavailable, "auth_unavailable")
}

func TestC4AuthB_FormatAAGUID(t *testing.T) {
	if got := formatAAGUID([]byte{0xab, 0xcd, 0xef, 1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 11, 12, 13}); got != "abcdef01-0203-0405-0607-08090a0b0c0d" {
		t.Fatalf("%q", got)
	}
	for _, in := range [][]byte{nil, make([]byte, 16), {1, 2, 3}} {
		if got := formatAAGUID(in); got != "" {
			t.Errorf("formatAAGUID(%v) = %q, want none", in, got)
		}
	}
}

func TestC4AuthB_PasskeyManagementStops(t *testing.T) {
	rename := func(b *browser, id string) *httptest.ResponseRecorder {
		return b.post(pathRename, `{"id":"`+id+`","label":"new name"}`)
	}
	del := func(b *browser, id string) *httptest.ResponseRecorder {
		return b.post(pathDelete, `{"id":"`+id+`"}`)
	}
	t.Run("with a body that is not JSON", func(t *testing.T) {
		_, _, b, _ := c4BTotpSigned(t, nil)
		expect(t, b.post(pathRename, `{nope`), http.StatusBadRequest, "bad_request")
		expect(t, b.post(pathDelete, `{nope`), http.StatusBadRequest, "bad_request")
	})
	t.Run("from an address over its limit", func(t *testing.T) {
		// Password and code took two of the three.
		_, _, b, id := c4BTotpSigned(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 2} })
		expect(t, rename(b, id), http.StatusTooManyRequests, "rate_limited")
	})
	t.Run("an account that was disabled meanwhile", func(t *testing.T) {
		h, _, b, id := c4BTotpSigned(t, nil)
		h.c4BWrap().onUpdate = func(name string) error {
			h.update(name, func(u *store.User) { u.Disabled = true })
			return nil
		}
		expect(t, rename(b, id), http.StatusUnauthorized, "unauthenticated")
		h2, _, b2, id2 := c4BTotpSigned(t, nil)
		h2.c4BWrap().onUpdate = func(name string) error {
			h2.update(name, func(u *store.User) { u.Disabled = true })
			return nil
		}
		expect(t, del(b2, id2), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("a passkey that does not open", func(t *testing.T) {
		h, _, b, _ := c4BTotpSigned(t, nil)
		h.update("tom", func(u *store.User) { u.Passkeys = append(u.Passkeys, store.Passkey{ID: "junk", Data: "garbage"}) })
		h.svc.invalidate("tom")
		expect(t, rename(b, "junk"), http.StatusNotFound, "passkey_not_found")
	})
	t.Run("a passkey that is not there", func(t *testing.T) {
		_, _, b, _ := c4BTotpSigned(t, nil)
		expect(t, del(b, "nothing-of-the-kind"), http.StatusNotFound, "passkey_not_found")
	})
	t.Run("with no entropy for the new session", func(t *testing.T) {
		// The new session ID, then the nonce of its cookie.
		for _, n := range []int{1, 2} {
			_, _, b, id := c4BTotpSigned(t, nil)
			restore := c4BEntropyFails(t, n)
			rr := del(b, id)
			restore()
			if rr.Code != http.StatusInternalServerError {
				t.Errorf("entropy fails from read %d: %d %s", n, rr.Code, rr.Body)
			}
		}
	})
	t.Run("a session that ended meanwhile", func(t *testing.T) {
		h, _, b, id := c4BTotpSigned(t, nil)
		sess := c4BSession(t, h, b)
		h.c4BWrap().onUpdate = func(string) error {
			if !h.svc.table.revoke(sess.p.SID, h.clock.Now(), h.svc.expiry(sess.p)) {
				t.Error("could not revoke")
			}
			return nil
		}
		expect(t, del(b, id), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("a store that fails after the change", func(t *testing.T) {
		for _, n := range []int{0, 2} {
			h, _, b, id := c4BTotpSigned(t, nil)
			h.c4BWrap().afterUpdate = func(string) error { return errC4BBoom }
			var restore func()
			if n > 0 {
				// The new session ID was read; the cookie of the spent session is not.
				restore = c4BEntropyFails(t, n)
			}
			rr := del(b, id)
			if restore != nil {
				restore()
			}
			want := http.StatusServiceUnavailable
			if n > 0 {
				want = http.StatusInternalServerError
			}
			if rr.Code != want {
				t.Errorf("entropy fails from read %d: %d %s, want %d", n, rr.Code, rr.Body, want)
			}
		}
	})
}

func TestC4AuthB_PasskeyUpdateErrorMapping(t *testing.T) {
	h := newHarness(t, nil)
	ip := h.svc.ClientIP(httptest.NewRequest(http.MethodGet, "/", nil))
	for _, c := range []struct {
		err    error
		want   error
		detail string
		clear  bool
	}{
		{errStale, ErrUnauthenticated, "account_changed", true},
		{store.ErrNotFound, ErrUnauthenticated, "account_changed", true},
		{errReplaced, ErrUnauthenticated, "session_replaced", false},
		{errPasskeyNotFound, errPasskeyNotFound, "passkey_not_found", false},
		{errC4BBoom, ErrUnavailable, "", false},
	} {
		rec := httptest.NewRecorder()
		got := h.svc.passkeyUpdateError(rec, c.err, "ann", ip, audit.WebAuthnDelete, "0123456789abcdef")
		if !errors.Is(got, c.want) {
			t.Errorf("%v: %v, want %v", c.err, got, c.want)
		}
		if cleared := len(rec.Header().Values("Set-Cookie")) > 0; cleared != c.clear {
			t.Errorf("%v: cookie cleared = %v", c.err, cleared)
		}
		if e := h.lastEvent(audit.WebAuthnDelete); !strings.Contains(e.Detail, c.detail) || !strings.Contains(e.Detail, "cred=01234567") {
			t.Errorf("%v: audit detail %q", c.err, e.Detail)
		}
	}
}

// --- stored passkeys, relying party ----------------------------------------

func TestC4AuthB_RelyingPartyNeedsAHost(t *testing.T) {
	for _, origin := range []string{"https://", "://bad", "https://%zz"} {
		rp := newRelyingParty(origin)
		if rp.wa != nil || rp.id != "" || !strings.Contains(rp.reason, "no host name") {
			t.Errorf("%q: %+v", origin, rp)
		}
	}
}

func TestC4AuthB_SealedPasskeysRefuseWhatIsNotTheirs(t *testing.T) {
	h := newHarness(t, nil)
	u := store.User{Username: "ann", ID: "id1"}
	d := passkeyData{Label: "k", CredentialID: []byte("credential"), PublicKey: []byte("key"), Created: h.clock.Now().UTC()}

	if _, err := sealPasskey(h.keys.TOTP[:16], u, d); err == nil {
		t.Error("sealed with a short key")
	}
	bad := d
	bad.Created = time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC) // not a year JSON can write
	if _, err := sealPasskey(h.keys.TOTP, u, bad); err == nil {
		t.Error("sealed a time that cannot be encoded")
	}
	p, err := sealPasskey(h.keys.TOTP, u, d)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := openPasskey(h.keys.TOTP, u, p); err != nil || got.Label != "k" {
		t.Fatalf("%+v %v", got, err)
	}

	if _, err := openPasskey(h.keys.TOTP[:16], u, p); !errors.Is(err, errPasskeyDecrypt) {
		t.Errorf("opened with a short key: %v", err)
	}
	if _, err := openPasskey(h.keys.TOTP, u, store.Passkey{ID: p.ID, Data: passkeyEncPrefix + "!!!not base64!!!"}); !errors.Is(err, errPasskeyDecrypt) {
		t.Errorf("opened bad base64: %v", err)
	}
	// Sealed properly, but not a passkey of this ID.
	seal := func(id string, plain []byte) store.Passkey {
		t.Helper()
		ct, err := store.Seal(h.keys.TOTP, passkeyAAD(u, id), plain)
		if err != nil {
			t.Fatal(err)
		}
		return store.Passkey{ID: id, Data: passkeyEncPrefix + base64.RawStdEncoding.EncodeToString(ct)}
	}
	for name, sealed := range map[string]store.Passkey{
		"not JSON":      seal(p.ID, []byte("{not json")),
		"no credential": seal(p.ID, []byte(`{"label":"k"}`)),
		"another ID":    seal("0000", []byte(`{"label":"k","credentialId":"Y3JlZGVudGlhbA=="}`)),
	} {
		if _, err := openPasskey(h.keys.TOTP, u, sealed); !errors.Is(err, errPasskeyDecrypt) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

// An assertion that is right, checked at a time that cannot be written down.
func TestC4AuthB_VerifyAssertionNeedsATimeThatCanBeStored(t *testing.T) {
	h, k, b := c4BPasskeyLogin(t, nil)
	o := parseOptions(t, b.post(pathLoginBegin, `{}`))
	req := httptest.NewRequest(http.MethodPost, testOrigin+pathLoginFinish, nil)
	name, _ := h.svc.Cookie()
	req.AddCookie(&http.Cookie{Name: name, Value: b.cookie})
	p, err := h.svc.readCookie(req)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	c, found, err := h.svc.challenges.take(ctx, challengeKey{p.SID, ceremonyLogin}, p, h.clock.Now())
	if err != nil || !found {
		t.Fatalf("%v %v", found, err)
	}
	far := time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)
	if _, _, _, err := h.svc.verifyAssertion(ctx, p, c, []byte(k.assert(o)), ceremonyLogin, far); err == nil {
		t.Fatal("the record of the use was written with a time that cannot be encoded")
	}
}

// --- the shared challenges of several replicas ----------------------------

func TestC4AuthB_PasskeyRequestsNeedTheSharedChallenges(t *testing.T) {
	setup := func(t *testing.T) (*replicas, *softKey) {
		t.Helper()
		r := newReplicas(t, nil)
		k := r.a.passkeyUser("ann", viewer)
		r.a.addUser("pat", viewer, false)
		return r, k
	}
	down := func(r *replicas) { r.challenges.set(func(f *flaky) { f.down = true }) }

	t.Run("to start a sign-in", func(t *testing.T) {
		r, _ := setup(t)
		b := r.a.browser()
		ok(t, b.login("ann", testPassword))
		down(r)
		expect(t, b.post(pathLoginBegin, `{}`), http.StatusServiceUnavailable, "auth_unavailable")
	})
	t.Run("to finish a sign-in", func(t *testing.T) {
		r, k := setup(t)
		b := r.a.browser()
		ok(t, b.login("ann", testPassword))
		o := parseOptions(t, b.post(pathLoginBegin, `{}`))
		down(r)
		expect(t, b.post(pathLoginFinish, assertionBody(k.assert(o))), http.StatusServiceUnavailable, "auth_unavailable")
	})
	t.Run("to finish a step-up", func(t *testing.T) {
		r, k := setup(t)
		b := r.a.signedIn("ann", k)
		o := parseOptions(t, b.post(pathStepUpBegin, `{}`))
		down(r)
		expect(t, b.post(pathStepUpFinish, assertionBody(k.assert(o))), http.StatusServiceUnavailable, "auth_unavailable")
	})
	t.Run("to start a registration", func(t *testing.T) {
		r, _ := setup(t)
		b := r.a.browser()
		ok(t, b.login("pat", testPassword))
		down(r)
		expect(t, b.post(pathRegisterBegin, `{}`), http.StatusServiceUnavailable, "auth_unavailable")
	})
	t.Run("to finish a registration", func(t *testing.T) {
		r, _ := setup(t)
		b := r.a.browser()
		ok(t, b.login("pat", testPassword))
		o := parseOptions(t, b.post(pathRegisterBegin, `{}`))
		down(r)
		expect(t, b.post(pathRegisterFinish, registerBody("key", newSoftKey(t).attest(o), "")), http.StatusServiceUnavailable, "auth_unavailable")
	})
}
