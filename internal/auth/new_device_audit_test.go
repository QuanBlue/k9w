package auth

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestNewDeviceMarkedOnCompletedSignInNotEnrollment(t *testing.T) {
	h := newHarness(t, nil)
	// First enrollment with TOTP must NOT mark device=new.
	h.addUser("alice", viewer, false)
	b1 := h.browser()
	ok(t, b1.login("alice", testPassword))
	st := b1.post("/api/auth/totp/enroll", `{}`)
	ok(t, st)
	var start struct {
		Secret string `json:"secret"`
	}
	if err := json.Unmarshal(st.Body.Bytes(), &start); err != nil {
		t.Fatal(err)
	}
	conf := b1.post("/api/auth/totp/enroll", `{"code":"`+totpCode(t, start.Secret, h.clock.Now())+`"}`)
	ok(t, conf)
	var codesOut struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	if err := json.Unmarshal(conf.Body.Bytes(), &codesOut); err != nil {
		t.Fatal(err)
	}
	if ev := h.lastEvent(audit.TOTPEnroll); ev.Outcome != audit.Success || strings.Contains(ev.Detail, "device=new") {
		t.Fatalf("first TOTP enrollment should not mark device=new: %+v", ev)
	}

	// Known browser (b1 already has device cookie from enrollment) signing in again with TOTP: NO device=new.
	h.clock.Advance(time.Minute)
	ok(t, b1.login("alice", testPassword))
	ok(t, b1.post("/api/auth/totp", `{"code":"`+totpCode(t, start.Secret, h.clock.Now())+`"}`))
	if ev := h.lastEvent(audit.TOTPVerify); ev.Outcome != audit.Success || strings.Contains(ev.Detail, "device=new") {
		t.Fatalf("known browser TOTP login should not mark device=new: %+v", ev)
	}

	// Brand-new browser (b2) signing in with TOTP: MUST mark device=new and carry Agent.
	h.clock.Advance(time.Minute)
	b2 := h.browser()
	ok(t, b2.login("alice", testPassword))
	ok(t, b2.post("/api/auth/totp", `{"code":"`+totpCode(t, start.Secret, h.clock.Now())+`"}`,
		"User-Agent", "Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 Chrome/120.0.0.0"))
	if ev := h.lastEvent(audit.TOTPVerify); ev.Outcome != audit.Success || ev.Detail != "device=new" || ev.Agent != "Chrome on Linux" {
		t.Fatalf("new browser TOTP login: got %+v, want device=new and Chrome on Linux", ev)
	}

	// Same browser (b2) signing in again now that it has the device cookie: NO device=new.
	h.clock.Advance(time.Minute)
	ok(t, b2.login("alice", testPassword))
	ok(t, b2.post("/api/auth/totp", `{"code":"`+totpCode(t, start.Secret, h.clock.Now())+`"}`))
	if ev := h.lastEvent(audit.TOTPVerify); ev.Outcome != audit.Success || strings.Contains(ev.Detail, "device=new") {
		t.Fatalf("second TOTP login on remembered browser should not mark device=new: %+v", ev)
	}

	// Brand-new browser (b3) signing in with recovery code: MUST mark device=new.
	h.clock.Advance(time.Minute)
	b3 := h.browser()
	ok(t, b3.login("alice", testPassword))
	ok(t, b3.post("/api/auth/totp", `{"recoveryCode":"`+codesOut.RecoveryCodes[0]+`"}`))
	if ev := h.lastEvent(audit.RecoveryCode); ev.Outcome != audit.Success || ev.Detail != "device=new" {
		t.Fatalf("new browser recovery login: got %+v, want device=new", ev)
	}

	// After epoch bump (e.g. password change), previously known b1 becomes unknown again: MUST mark device=new.
	h.update("alice", func(u *store.User) { u.SessionEpoch++ })
	h.clock.Advance(time.Minute)
	ok(t, b1.login("alice", testPassword))
	ok(t, b1.post("/api/auth/totp", `{"code":"`+totpCode(t, start.Secret, h.clock.Now())+`"}`))
	if ev := h.lastEvent(audit.TOTPVerify); ev.Outcome != audit.Success || ev.Detail != "device=new" {
		t.Fatalf("login after epoch bump should mark device=new: %+v", ev)
	}
}

func TestNewDeviceMarkedOnPasskeyLoginNotFirstEnrollment(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("bob", viewer, false)
	k := newSoftKey(t)

	// Very first enrollment via passkey: MUST NOT mark device=new.
	b1 := h.browser()
	ok(t, b1.login("bob", testPassword))
	opts := parseOptions(t, b1.post(pathRegisterBegin, `{}`))
	ok(t, b1.post(pathRegisterFinish, registerBody("laptop", k.attest(opts), "")))
	if ev := h.lastEvent(audit.WebAuthnRegister); ev.Outcome != audit.Success || strings.Contains(ev.Detail, "device=new") {
		t.Fatalf("first passkey enrollment should not mark device=new: %+v", ev)
	}

	// Same browser (b1) signing in with passkey: NO device=new.
	h.clock.Advance(time.Minute)
	ok(t, b1.login("bob", testPassword))
	lo := parseOptions(t, b1.post(pathLoginBegin, `{}`))
	ok(t, b1.post(pathLoginFinish, assertionBody(k.assert(lo))))
	if ev := h.lastEvent(audit.WebAuthnLogin); ev.Outcome != audit.Success || strings.Contains(ev.Detail, "device=new") {
		t.Fatalf("known browser passkey login should not mark device=new: %+v", ev)
	}

	// New browser (b2) signing in with passkey: MUST mark device=new alongside cred=.
	h.clock.Advance(time.Minute)
	b2 := h.browser()
	ok(t, b2.login("bob", testPassword))
	lo2 := parseOptions(t, b2.post(pathLoginBegin, `{}`))
	ok(t, b2.post(pathLoginFinish, assertionBody(k.assert(lo2))))
	if ev := h.lastEvent(audit.WebAuthnLogin); ev.Outcome != audit.Success || ev.Detail != "cred="+passkeyID(k.id)[:8]+" device=new" {
		t.Fatalf("new browser passkey login: got %+v", ev)
	}

	// Second login on b2 (now known): NO device=new.
	h.clock.Advance(time.Minute)
	ok(t, b2.login("bob", testPassword))
	lo3 := parseOptions(t, b2.post(pathLoginBegin, `{}`))
	ok(t, b2.post(pathLoginFinish, assertionBody(k.assert(lo3))))
	if ev := h.lastEvent(audit.WebAuthnLogin); ev.Outcome != audit.Success || ev.Detail != "cred="+passkeyID(k.id)[:8] {
		t.Fatalf("remembered browser passkey login: got %+v", ev)
	}
}
