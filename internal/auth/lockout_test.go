package auth

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// The sign-in limits of D2 (assessment 1, REPORT 5.2).

func TestWaitSchedule(t *testing.T) {
	cfg := RateLimits{}.withDefaults()
	s := newLoginState(cfg)
	at := time.Unix(1_000_000, 0)
	want := []time.Duration{0, 0, time.Minute, 5 * time.Minute, 30 * time.Minute, 30 * time.Minute, 30 * time.Minute}
	for i, w := range want {
		res := s.fail(failure{nk: "n", pk: "p", exists: true, at: at})
		if res.wait != w || res.scope != "pair" {
			t.Fatalf("failure %d: wait %v scope %q, want %v", i+1, res.wait, res.scope, w)
		}
		if got := s.waitFor(s.pairs["p"], 0, at); got != w {
			t.Fatalf("failure %d: waitFor %v, want %v", i+1, got, w)
		}
		at = at.Add(w) // the next attempt comes when the wait is over
	}
	// Never permanent: a wait always ends.
	if got := s.waitFor(s.pairs["p"], 0, at); got != 0 {
		t.Fatalf("after the wait: %v", got)
	}
	// A day without a failure forgets the count.
	at = at.Add(cfg.ForgetAfter + time.Second)
	if res := s.fail(failure{nk: "n", pk: "p", exists: true, at: at}); res.wait != 0 {
		t.Fatalf("after a day: %v", res.wait)
	}
	// A success ends the wait of its pair.
	for range 3 {
		s.fail(failure{nk: "n", pk: "p", exists: true, at: at})
	}
	if s.waitFor(s.pairs["p"], 0, at) == 0 {
		t.Fatal("no wait after three more failures")
	}
	rec := s.succeed("n", "p", "", at)
	if rec.Count != 4 || s.waitFor(s.pairs["p"], 0, at) != 0 {
		t.Fatalf("after success: %+v, wait %v", rec, s.waitFor(s.pairs["p"], 0, at))
	}
	// Open attempts count: with two failures behind, a second parallel try
	// waits for the first.
	s.fail(failure{nk: "n", pk: "q", at: at})
	s.fail(failure{nk: "n", pk: "q", at: at})
	if s.waitFor(s.pairs["q"], 0, at) != 0 || s.waitFor(s.pairs["q"], 1, at) == 0 {
		t.Fatal("open attempts are not counted")
	}
}

func TestNameCapOnlyStopsUnknownDevices(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.RateLimits = RateLimits{NameCap: 5, IPBurst: 1000} })
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	owner := h.browser()
	owner.fullLogin("alice", secret)
	if owner.device == "" {
		t.Fatal("no device cookie after a full sign-in")
	}
	// Five addresses, one failure each: no pair waits, the name reaches its cap.
	for i := range 5 {
		a := h.browser()
		// The level drains meanwhile: the cap is still "reached" (a regression
		// when the event waited for a level of exactly the cap).
		h.clock.Advance(time.Second)
		a.ip = "198.51.100." + itoa(i+1) + ":1"
		expect(t, a.login("alice", wrongPassword), 401, "invalid_credentials")
	}
	if e := h.lastEvent(audit.LoginCap); e.User != "alice" {
		t.Fatalf("no login_cap event: %+v", e)
	}
	// A new device must wait, even with the right password...
	fresh := h.browser()
	fresh.ip = "203.0.113.9:1"
	expect(t, fresh.login("alice", testPassword), 429, "locked")
	// The admin console sees it.
	st, err := h.svc.SignInStatus(context.Background())
	if err != nil || len(st.Delayed) != 1 || st.Delayed[0].Username != "alice" || !st.Delayed[0].OverCap {
		t.Fatalf("status %+v %v", st, err)
	}
	found := false
	for _, w := range h.svc.SignInWarnings(context.Background()) {
		found = found || (w.Kind == "SignInCap" && strings.Contains(w.Message, "alice"))
	}
	if !found {
		t.Fatal("no SignInCap warning")
	}
	// ...the known device signs in.
	h.clock.Advance(time.Minute)
	owner.cookie = ""
	owner.fullLogin("alice", secret)
}

// An attacker cannot lock out a user who has a known device: not from the
// user's own address, not by spending the address's budget.
func TestDeviceCookieBypassesAddressAndNameLimits(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 6, IPEvery: time.Hour} })
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	owner := h.browser()
	owner.fullLogin("alice", secret)
	attacker := h.browser() // the same address, no cookie
	for range 3 {
		expect(t, attacker.login("alice", wrongPassword), 401, "invalid_credentials")
	}
	expect(t, attacker.login("alice", testPassword), 429, "locked")
	for range 3 {
		attacker.login("bob", wrongPassword)
	}
	expect(t, attacker.login("carol", wrongPassword), 429, "rate_limited")
	h.clock.Advance(30 * time.Second)
	owner.cookie = ""
	owner.fullLogin("alice", secret)

	// The device has a schedule of its own, which does not touch others.
	owner.cookie = ""
	for range 3 {
		expect(t, owner.login("alice", wrongPassword), 401, "invalid_credentials")
	}
	if e := h.lastEvent(audit.Lockout); !strings.Contains(e.Detail, "scope=device") {
		t.Fatalf("lockout %+v", e)
	}
	expect(t, owner.login("alice", testPassword), 429, "locked")
	other := h.browser()
	other.ip = "198.51.100.20:1"
	h.clock.Advance(30 * time.Second)
	other.fullLogin("alice", secret)
}

func TestDeviceCookieRevocation(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	h.addUser("bob", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	known := func(name string) bool {
		req := httptest.NewRequest(http.MethodPost, testOrigin+"/api/auth/login", nil)
		req.AddCookie(&http.Cookie{Name: h.svc.deviceCookieName(), Value: b.device})
		return h.svc.knownDevice(context.Background(), req, name, h.clock.Now()) != ""
	}
	if !known("alice") || known("bob") {
		t.Fatal("the cookie is for alice only")
	}
	// "Log out everywhere" ends it.
	if rr := b.post("/api/auth/logout-all", ""); rr.Code != http.StatusOK {
		t.Fatalf("logout-all: %d %s", rr.Code, rr.Body)
	}
	h.invalidateAll()
	if known("alice") {
		t.Fatal("known after logout-all")
	}
	// A new sign-in makes a new one; a password change, 2FA reset or
	// disable (each bumps the epoch) ends it, as does a new account of the
	// same name.
	h.clock.Advance(time.Minute)
	b.fullLogin("alice", secret)
	for _, change := range []func(*store.User){
		func(u *store.User) { u.SessionEpoch++ },
		func(u *store.User) { u.Disabled = true },
		func(u *store.User) { u.ID = "another" },
	} {
		if !known("alice") {
			t.Fatal("not known before the change")
		}
		before := h.user("alice")
		h.update("alice", change)
		h.invalidateAll()
		if known("alice") {
			t.Fatal("known after the change")
		}
		h.update("alice", func(u *store.User) { *u = before })
		h.invalidateAll()
	}
	// Expired after DeviceLife.
	h.clock.Advance(DeviceLife + time.Hour)
	if known("alice") {
		t.Fatal("known after its life")
	}
}

// invalidateAll drops the cached accounts, as a change made elsewhere does.
func (h *harness) invalidateAll() {
	for _, n := range []string{"alice", "bob", "root"} {
		h.svc.invalidate(n)
	}
}

func TestStepUpFailuresEndTheSessionNotTheAccount(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	for range 4 {
		expect(t, b.post("/api/auth/stepup", `{"code":"000000"}`), 401, "invalid_credentials")
	}
	expect(t, b.post("/api/auth/stepup", `{"code":"000000"}`), 401, "unauthenticated")
	if rr, _ := b.me(); rr.Code != 401 {
		t.Fatalf("session still alive: %d", rr.Code)
	}
	for _, e := range h.rec.Events() {
		if e.Action == audit.Lockout {
			t.Fatalf("the account was made to wait: %+v", e)
		}
	}
	// The account signs in at once, from the same browser.
	h.clock.Advance(30 * time.Second)
	b.fullLogin("alice", secret)
}

// auth-10: logging out ends a login that is still at its second step.
func TestLogoutEndsAPendingLogin(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	ok(t, b.login("alice", testPassword))
	copied := h.browser()
	copied.cookie = b.cookie
	if rr := b.post("/api/auth/logout", ""); rr.Code != http.StatusOK && rr.Code != http.StatusNoContent {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body)
	}
	rr := copied.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`)
	expect(t, rr, 401, "unauthenticated")
}

func TestAdminUnlock(t *testing.T) {
	h, admin, secrets := adminSetup(t)
	b := h.browser()
	b.ip = "198.51.100.30:1"
	for range 3 {
		b.login(testViewer, wrongPassword)
	}
	expect(t, b.login(testViewer, testPassword), 429, "locked")
	rr := admin.do(http.MethodGet, "/api/admin/signin", "")
	var st SignInStatus
	decodeBody(t, rr, &st)
	if len(st.Delayed) != 1 || st.Delayed[0].Username != testViewer || st.Delayed[0].Addresses != 1 || st.Delayed[0].Until.IsZero() {
		t.Fatalf("status %+v", st)
	}
	if rr := admin.post("/api/admin/users/"+testViewer+"/unlock", ""); rr.Code != http.StatusOK {
		t.Fatalf("unlock: %d %s", rr.Code, rr.Body)
	}
	if e := h.lastEvent(audit.UserUnlock); e.User != testAdmin {
		t.Fatalf("audit %+v", e)
	}
	b.fullLogin(testViewer, secrets[testViewer])
}

func TestPasswordResetsClearWaits(t *testing.T) {
	h, admin, _ := adminSetup(t)
	b := h.browser()
	for range 3 {
		b.login(testViewer, wrongPassword)
	}
	expect(t, b.login(testViewer, testPassword), 429, "locked")
	if rr := admin.post("/api/admin/users/"+testViewer+"/reset-2fa", ""); rr.Code != http.StatusOK {
		t.Fatalf("reset-2fa: %d %s", rr.Code, rr.Body)
	}
	if rr := b.login(testViewer, testPassword); rr.Code != http.StatusOK {
		t.Fatalf("after reset-2fa: %d %s", rr.Code, rr.Body)
	}
}

// k9w user unlock works on the stored limits, and a running server reads it.
func TestClearSignInDelays(t *testing.T) {
	logins := store.NewMemoryBackend()
	h := newHarness(t, func(o *Options) { o.Logins = logins })
	h.svc.guard.wall = h.clock.Now
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	for range 3 {
		b.login("alice", wrongPassword)
	}
	if err := h.svc.guard.flushNow(context.Background()); err != nil {
		t.Fatal(err)
	}
	found, err := ClearSignInDelays(context.Background(), logins, h.keys.CSRF, "Alice")
	if err != nil || !found {
		t.Fatalf("%v %v", found, err)
	}
	if found, _ := ClearSignInDelays(context.Background(), logins, h.keys.CSRF, "alice"); found {
		t.Fatal("found twice")
	}
	h.clock.Advance(2 * time.Second) // the server's copy is read again
	b.fullLogin("alice", secret)
}

// The answers do not tell whether an account exists.
func TestAnswersAreTheSameForUnknownNames(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("alice", []string{"k9w:viewer"}, true)
	run := func(name string) []string {
		b := h.browser()
		b.ip = "198.51.100." + itoa(len(name)) + ":1"
		var out []string
		for range 5 {
			rr := b.login(name, wrongPassword)
			out = append(out, itoa(rr.Code)+" "+strings.TrimSpace(rr.Body.String())+" "+rr.Header().Get("Retry-After"))
		}
		return out
	}
	a, n := run("alice"), run("nobody")
	for i := range a {
		if a[i] != n[i] {
			t.Fatalf("attempt %d differs:\n%s\n%s", i+1, a[i], n[i])
		}
	}
}

func TestRecentFailuresShownAfterSignIn(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	other := h.browser()
	other.ip = "198.51.100.40:1"
	for range 2 {
		other.login("alice", wrongPassword)
	}
	b := h.browser()
	ok(t, b.login("alice", testPassword))
	rr := b.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`)
	var m struct {
		Recent struct {
			Count int    `json:"count"`
			Last  string `json:"last"`
		} `json:"recentFailures"`
	}
	if err := json.Unmarshal(rr.Body.Bytes(), &m); err != nil || m.Recent.Count != 2 || m.Recent.Last == "" {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
}

func TestHashQueueOrder(t *testing.T) {
	q := newHashQueue(1, 5*time.Second, slog.New(slog.DiscardHandler))
	hold, err := q.acquire(context.Background(), hashClass{})
	if err != nil {
		t.Fatal(err)
	}
	a := hashClass{client: netip.MustParsePrefix("192.0.2.1/32")}
	bc := hashClass{client: netip.MustParsePrefix("192.0.2.2/32")}
	prio := hashClass{client: a.client, prio: true}
	var mu sync.Mutex
	var order []string
	var wg sync.WaitGroup
	enqueue := func(name string, c hashClass) {
		q.mu.Lock()
		n := q.waiting
		q.mu.Unlock()
		wg.Go(func() {
			rel, err := q.acquire(context.Background(), c)
			if err != nil {
				t.Errorf("%s: %v", name, err)
				return
			}
			mu.Lock()
			order = append(order, name)
			mu.Unlock()
			rel()
		})
		for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(time.Millisecond) {
			q.mu.Lock()
			done := q.waiting > n
			q.mu.Unlock()
			if done {
				return
			}
		}
		t.Fatalf("%s did not queue", name)
	}
	enqueue("a1", a)
	enqueue("a2", a)
	enqueue("b1", bc)
	// A third request of one client is refused at once.
	if _, err := q.acquire(context.Background(), a); err != errHashBusy {
		t.Fatalf("third of a client: %v", err)
	}
	enqueue("p", prio)
	hold()
	wg.Wait()
	if got := strings.Join(order, ","); got != "p,a1,b1,a2" {
		t.Fatalf("order %s", got)
	}
}

func TestUntrustedProxyIsDetectedAndRelaxesTheAddressLimit(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 2, IPEvery: time.Hour} })
	b := h.browser()
	if h.svc.UntrustedProxyWarning() != nil {
		t.Fatal("warning without a header")
	}
	for i := range 10 {
		rr := b.post("/api/auth/login", `{"username":"u`+itoa(i)+`","password":"x"}`, "X-Forwarded-For", "203.0.113.7")
		if rr.Code != 401 {
			t.Fatalf("attempt %d behind the proxy: %d %s", i+1, rr.Code, rr.Body)
		}
	}
	p := h.svc.UntrustedProxyWarning()
	if p == nil || p.Peer != "192.0.2.10" || p.Count < 10 {
		t.Fatalf("warning %+v", p)
	}
	found := false
	for _, w := range h.svc.SignInWarnings(context.Background()) {
		found = found || w.Kind == "UntrustedProxy"
	}
	if !found {
		t.Fatal("no UntrustedProxy warning")
	}
	// Without the header the normal limit applies.
	c := h.browser()
	c.ip = "198.51.100.50:1"
	c.login("v1", "x")
	c.login("v2", "x")
	expect(t, c.login("v3", "x"), 429, "rate_limited")
}

func TestRefusalsAreAuditedWithoutFlooding(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 100000} })
	h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	for range 3 {
		b.login("alice", wrongPassword)
	}
	refused := 0
	for range refusalBurst + 50 {
		if rr := b.login("alice", wrongPassword); rr.Code == 429 {
			refused++
		}
	}
	h.svc.refusalSummary()
	lines, suppressed := 0, 0
	for _, e := range h.rec.Events() {
		if e.Action != audit.LoginRefused {
			continue
		}
		if n, ok := strings.CutPrefix(e.Detail, "suppressed="); ok {
			suppressed += atoi(t, n)
			continue
		}
		lines++
		if !strings.Contains(e.Detail, "reason=locked") || e.User != "alice" {
			t.Fatalf("refusal %+v", e)
		}
	}
	if lines+suppressed != refused || lines > refusalBurst+refusalRate*2 || suppressed == 0 {
		t.Fatalf("%d refused: %d lines, %d suppressed", refused, lines, suppressed)
	}
}

// A flood of failures on one replica costs about one write a second, not
// one per failure.
func TestSharedFloodWritesAreBounded(t *testing.T) {
	r := newReplicas(t, func(o *Options) { o.Shared.LoginGap = 0 })
	r.logins.set(func(f *flaky) { f.saves = 0 })
	b := r.a.browser()
	start := time.Now()
	for i := range 200 {
		failLogins(b, "invented"+itoa(i), 1)
	}
	el := time.Since(start)
	r.a.svc.guard.close()
	var saves int
	r.logins.set(func(f *flaky) { saves = f.saves })
	if max := int(el/defaultLoginGap) + 2; saves > max {
		t.Fatalf("%d writes for 200 failures in %v (at most %d)", saves, el, max)
	}
}

// auth-8: an idle timeout of a minute is accepted and refreshed in time.
func TestOneMinuteIdleTimeout(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.IdleTimeout = time.Minute })
	if h.svc.refresh != 30*time.Second {
		t.Fatalf("refresh %v", h.svc.refresh)
	}
}

func atoi(t *testing.T, s string) int {
	t.Helper()
	n := 0
	for _, c := range s {
		if c < '0' || c > '9' {
			t.Fatalf("not a number: %q", s)
		}
		n = n*10 + int(c-'0')
	}
	return n
}
