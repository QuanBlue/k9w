package auth

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// #13: an account that filled its share of the revocation list ends its own
// sessions by epoch; another account's logout is unaffected.
func TestRevocationCapOfOneAccountDoesNotTouchOthers(t *testing.T) {
	kb := store.NewMemoryBackend()
	rv := store.NewRevocations(kb)
	h := newHarness(t, func(o *Options) { o.Revocations = rv })
	as := h.addUser("alice", []string{"k9w:viewer"}, true)
	bs := h.addUser("bob", []string{"k9w:viewer"}, true)
	now := h.clock.Now()
	for i := range store.MaxRevocationsPerUser {
		if err := rv.Revoke(t.Context(), fmt.Sprintf("old%d", i), store.Revocation{Expires: now.Add(time.Hour), User: "alice"}, now); err != nil {
			t.Fatal(err)
		}
	}
	ba, bb := h.browser(), h.browser()
	ba.fullLogin("alice", as)
	h.clock.Advance(31 * time.Second) // a fresh TOTP step for bob
	bb.fullLogin("bob", bs)
	ea, eb := h.user("alice").SessionEpoch, h.user("bob").SessionEpoch
	if rr := ba.post("/api/auth/logout", `{}`); rr.Code >= 300 {
		t.Fatalf("alice logout: %d %s", rr.Code, rr.Body)
	}
	if rr := bb.post("/api/auth/logout", `{}`); rr.Code >= 300 {
		t.Fatalf("bob logout: %d %s", rr.Code, rr.Body)
	}
	if got := h.user("alice").SessionEpoch; got != ea+1 {
		t.Fatalf("alice (over her cap) epoch %d, want %d", got, ea+1)
	}
	if got := h.user("bob").SessionEpoch; got != eb {
		t.Fatalf("bob's sessions were ended: epoch %d, want %d", got, eb)
	}
}

// #14: a damaged list is reported loudly (audit), and logout still works.
func TestDamagedRevocationListIsAudited(t *testing.T) {
	kb := store.NewMemoryBackend()
	h := newHarness(t, func(o *Options) { o.Revocations = store.NewRevocations(kb) })
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	snap, _ := kb.Load(t.Context())
	if err := kb.Save(t.Context(), snap, map[string][]byte{"revoked-sessions": []byte("garbage")}); err != nil {
		t.Fatal(err)
	}
	if rr := b.post("/api/auth/logout", `{}`); rr.Code >= 300 {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body)
	}
	found := false
	for _, a := range h.actions() {
		if strings.HasPrefix(a, audit.IntegrityViolation.String()+":") {
			found = true
		}
	}
	if !found {
		t.Fatalf("no integrity_violation audit event: %v", h.actions())
	}
}

// #17: starting an enrolment is limited per account, not only per address.
func TestEnrollStartHasThePerUserLimit(t *testing.T) {
	h := newHarness(t, func(o *Options) {
		o.RateLimits = RateLimits{IPBurst: 1000, UserBurst: 3, UserEvery: time.Minute}
	})
	h.addUser("bob", []string{"k9w:viewer"}, false)
	b := h.browser()
	if rr := b.login("bob", testPassword); rr.Code != 200 {
		t.Fatalf("login: %d %s", rr.Code, rr.Body)
	}
	cookie := b.cookie
	ok := 0
	var last int
	for range 10 {
		b.cookie = cookie
		rr := b.post("/api/auth/totp/enroll", `{}`)
		last = rr.Code
		if rr.Code == 200 {
			ok++
			continue
		}
		expect(t, rr, 429, "rate_limited")
		break
	}
	if last != 429 || ok == 0 || ok > 3 {
		t.Fatalf("%d starts allowed, last status %d", ok, last)
	}
	// Another address does not help: the limit is the account's.
	other := h.browser()
	other.ip = "198.51.100.7:1234"
	other.cookie = cookie
	expect(t, other.post("/api/auth/totp/enroll", `{}`), 429, "rate_limited")
	// It refills with time.
	h.clock.Advance(2 * time.Minute)
	b.cookie = cookie
	if rr := b.post("/api/auth/totp/enroll", `{}`); rr.Code != 200 {
		t.Fatalf("after the wait: %d %s", rr.Code, rr.Body)
	}
}
