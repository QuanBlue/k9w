package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// startEnroll starts an enrollment and returns the TOTP secret.
func startEnroll(t *testing.T, b *browser) string {
	t.Helper()
	rr := b.post("/api/auth/totp/enroll", `{}`)
	var start struct{ Secret string }
	_ = json.Unmarshal(rr.Body.Bytes(), &start)
	if rr.Code != 200 || start.Secret == "" {
		t.Fatalf("start: %d %s", rr.Code, rr.Body)
	}
	return start.Secret
}

// Two tabs of one browser share the cookie: the second tab's start must not
// replace the secret the user already scanned from the first.
func TestEnrollStartAgainKeepsTheSecret(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("bob", []string{"k9w:viewer"}, false)
	b := h.browser()
	b.login("bob", testPassword)
	scanned := startEnroll(t, b)
	if again := startEnroll(t, b); again != scanned {
		t.Fatalf("second start made a new secret %q, the app has %q", again, scanned)
	}
	if rr := b.post("/api/auth/totp/enroll", `{"code":"`+totpCode(t, scanned, h.clock.Now())+`"}`); rr.Code != 200 {
		t.Fatalf("confirm with the scanned secret: %d %s", rr.Code, rr.Body)
	}
	if !h.user("bob").TOTP.Enabled {
		t.Fatal("not enrolled")
	}
}

func TestRecreatedAccountRejectsOldCookies(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	h.addUser("bob", []string{"k9w:viewer"}, false)

	full := h.browser()
	full.fullLogin("alice", secret)
	pendingTOTP := h.browser()
	pendingTOTP.login("alice", testPassword)
	start := h.browser()
	start.login("bob", testPassword)
	confirm := h.browser()
	confirm.login("bob", testPassword)
	bobSecret := startEnroll(t, confirm)

	for _, n := range []string{"alice", "bob"} {
		if err := h.users.Delete(context.Background(), n); err != nil {
			t.Fatal(err)
		}
	}
	newSecret := h.addUser("alice", []string{"k9w:super-admin"}, true)
	h.addUser("bob", []string{"k9w:super-admin"}, false)
	h.clock.Advance(DefaultUserCacheTTL)

	oldCookie := full.cookie
	rr, _ := full.me()
	expect(t, rr, 401, "unauthenticated")
	full.cookie = oldCookie
	expect(t, full.post("/api/auth/totp/enroll", `{}`), 401, "unauthenticated")
	expect(t, pendingTOTP.post("/api/auth/totp", `{"code":"`+totpCode(t, newSecret, h.clock.Now())+`"}`), 401, "unauthenticated")
	expect(t, start.post("/api/auth/totp/enroll", `{}`), 401, "unauthenticated")
	expect(t, confirm.post("/api/auth/totp/enroll", `{"code":"`+totpCode(t, bobSecret, h.clock.Now())+`"}`), 401, "unauthenticated")
	if h.user("bob").TOTP.Enabled {
		t.Fatal("old cookie enrolled a factor on the new account")
	}
}

// limited builds a harness whose table of sign-in limits holds four names and
// four pairs of each kind and whose address limit is out of the way.
func limited(t *testing.T) *harness {
	smallLoginBounds(t, 4)
	h := newHarness(t, func(o *Options) {
		o.RateLimits = RateLimits{IPBurst: 100000}
	})
	// Before the bounds change back: a write of the limits that still waits for
	// its timer reads them. With nothing pending the timer does nothing.
	t.Cleanup(h.svc.Close)
	return h
}

// smallLoginBounds sets every bound of the sign-in limits to n for the test.
func smallLoginBounds(t *testing.T, n int) {
	names, accts, pairs, devs := maxSharedNames, maxSharedAccounts, maxSharedPairs, maxSharedDevices
	maxSharedNames, maxSharedAccounts, maxSharedPairs, maxSharedDevices = n, n, n, n
	t.Cleanup(func() {
		maxSharedNames, maxSharedAccounts, maxSharedPairs, maxSharedDevices = names, accts, pairs, devs
	})
}

// failLogins makes n failing logins. The overlong password skips argon2.
func failLogins(b *browser, name string, n int) {
	for range n {
		b.login(name, strings.Repeat("x", MaxPasswordLen+1))
	}
}

func TestInventedNamesCannotDenyLogins(t *testing.T) {
	for _, n := range []int{4, 5} { // just below the lockout, and locked out
		t.Run(itoa(n), func(t *testing.T) {
			h := limited(t)
			secret := h.addUser("alice", []string{"k9w:viewer"}, true)
			b := h.browser()
			for i := range 8 {
				failLogins(b, "invented"+itoa(i), n)
			}
			b.fullLogin("alice", secret)
			// An invented name is not refused either, so refusals tell nothing.
			expect(t, b.login("another", wrongPassword), 401, "invalid_credentials")
		})
	}
}

func TestAccountLockoutStateSurvivesChurn(t *testing.T) {
	h := limited(t)
	h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	churn := func(prefix string) {
		for i := range 12 {
			failLogins(b, prefix+itoa(i), 1)
			h.clock.Advance(time.Millisecond)
		}
	}
	failLogins(b, "alice", 2)
	churn("a")
	failLogins(b, "alice", 1) // the third failure: a minute
	churn("b")
	expect(t, b.login("alice", testPassword), 429, "locked")
	// The schedule goes on after the wait ends: the fourth failure waits 5 min.
	h.clock.Advance(time.Minute)
	churn("c")
	failLogins(b, "alice", 1)
	h.clock.Advance(time.Minute)
	churn("d")
	expect(t, b.login("alice", testPassword), 429, "locked")
	h.clock.Advance(4 * time.Minute)
	if rr := b.login("alice", testPassword); rr.Code != 200 {
		t.Fatalf("after the wait: %d %s", rr.Code, rr.Body)
	}
}

// slowUsers delays writes, so that parallel verifications overlap.
type slowUsers struct{ store.Users }

func (s slowUsers) Update(ctx context.Context, name string, fn func(*store.User) error) (store.User, error) {
	time.Sleep(200 * time.Millisecond)
	return s.Users.Update(ctx, name, fn)
}

func TestConcurrentCodesCannotExceedLockout(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.Users = slowUsers{o.Users} })
	h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.login("alice", testPassword)
	var mu sync.Mutex
	got := map[int]int{}
	var wg sync.WaitGroup
	for range 10 {
		wg.Add(1)
		go func(c browser) {
			defer wg.Done()
			rr := c.post("/api/auth/totp", `{"code":"000000"}`)
			mu.Lock()
			got[rr.Code]++
			mu.Unlock()
		}(*b)
	}
	wg.Wait()
	// The third failure starts a wait: at most three codes are checked.
	if n := (RateLimits{}).withDefaults().freeFailures() + 1; got[401] != n || got[429] != 10-n {
		t.Fatalf("statuses %v, want %d evaluated and the rest refused", got, n)
	}
}

func TestEnrollFromFullSessionNeedsPassword(t *testing.T) {
	h := newOptionalHarness(t, nil)
	h.addUser("carol", []string{"k9w:viewer"}, false)
	b, other := h.browser(), h.browser()
	b.fullLogin("carol", "")
	other.fullLogin("carol", "")

	rr := b.post("/api/auth/totp/enroll", `{}`)
	var start struct {
		Secret           string
		PasswordRequired bool
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &start)
	if rr.Code != 200 || !start.PasswordRequired {
		t.Fatalf("start: %d %s", rr.Code, rr.Body)
	}
	code := `"code":"` + totpCode(t, start.Secret, h.clock.Now()) + `"`
	expect(t, b.post("/api/auth/totp/enroll", `{`+code+`}`), 400, "bad_request")
	expect(t, b.post("/api/auth/totp/enroll", `{`+code+`,"password":"`+wrongPassword+`"}`), 401, "invalid_credentials")
	if h.user("carol").TOTP.Enabled {
		t.Fatal("enrolled without the password")
	}
	old := b.cookie
	if rr := b.post("/api/auth/totp/enroll", `{`+code+`,"password":"`+testPassword+`"}`); rr.Code != 200 {
		t.Fatalf("confirm: %d %s", rr.Code, rr.Body)
	}
	if rr, _ := b.me(); rr.Code != 200 {
		t.Fatalf("enrolling browser signed out: %d %s", rr.Code, rr.Body)
	}
	rr, _ = other.me()
	expect(t, rr, 401, "unauthenticated")
	b.cookie = old
	rr, _ = b.me()
	expect(t, rr, 401, "unauthenticated")
}

func TestEnrollPasswordIsRateLimited(t *testing.T) {
	h := newOptionalHarness(t, nil)
	h.addUser("carol", []string{"k9w:viewer"}, false)
	b := h.browser()
	b.fullLogin("carol", "")
	startEnroll(t, b)
	body := `{"code":"000000","password":"` + wrongPassword + `"}`
	// From a session the wrong passwords count against the session, which
	// ends after five of them; the account never waits.
	for range 4 {
		expect(t, b.post("/api/auth/totp/enroll", body), 401, "invalid_credentials")
	}
	expect(t, b.post("/api/auth/totp/enroll", body), 401, "unauthenticated")
	rr, _ := b.me()
	expect(t, rr, 401, "unauthenticated")
	b.fullLogin("carol", "")
}

// stepUpCopy logs in, lets the step-up expire, copies the cookie and steps up
// in the original browser.
func stepUpCopy(t *testing.T, h *harness) (owner, copied *browser) {
	t.Helper()
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	owner = h.browser()
	owner.fullLogin("alice", secret)
	h.clock.Advance(StepUpWindow)
	owner.me()
	c := *owner
	if rr := owner.post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`); rr.Code != 200 {
		t.Fatalf("stepup: %d %s", rr.Code, rr.Body)
	}
	return owner, &c
}

func TestStepUpDoesNotElevateCopies(t *testing.T) {
	for _, full := range []bool{false, true} {
		h := newHarness(t, nil)
		if full {
			h.svc.table = newSessionTable(1)
			h.svc.table.revoke("someone-else", h.clock.Now(), h.clock.Now().Add(24*time.Hour))
		}
		owner, copied := stepUpCopy(t, h)
		stale := copied.cookie
		rr := copied.post("/api/exec", `{}`)
		expect(t, rr, 401, "unauthenticated")
		// A late request with the replaced cookie must not clear the new one.
		if !full && len(rr.Result().Cookies()) != 0 {
			t.Fatalf("cookies %v", rr.Result().Cookies())
		}
		if rr, m := owner.me(); rr.Code != 200 || m["stepUpValidUntil"] == nil {
			t.Fatalf("owner me: %d %s", rr.Code, rr.Body)
		}
		if rr := owner.post("/api/exec", `{}`); rr.Code != 200 {
			t.Fatalf("owner exec: %d %s", rr.Code, rr.Body)
		}
		// The absolute timeout does not move.
		before, _ := h.svc.codec.open(stale)
		after, _ := h.svc.codec.open(owner.cookie)
		if before.SID == after.SID || before.Issued != after.Issued {
			t.Fatalf("payloads %+v %+v", before, after)
		}
	}
}

func TestStepUpFromReplacedSessionIsRefused(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	p, _ := h.svc.codec.open(b.cookie)
	if _, err := h.svc.rotate(context.Background(), p, h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	// The loser of two concurrent step-ups, or a step-up crossing a logout.
	if _, err := h.svc.rotate(context.Background(), p, h.clock.Now()); err != errReplaced {
		t.Fatalf("second rotation: %v", err)
	}
}

// get sends a GET through the middleware to next and returns the response.
func get(h *harness, cookie, path string, next http.HandlerFunc) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, testOrigin+path, nil)
	req.AddCookie(&http.Cookie{Name: CookieName, Value: cookie})
	rr := httptest.NewRecorder()
	h.svc.Middleware(next).ServeHTTP(rr, req)
	return rr
}

func TestCookieOnlyOnUncacheableResponses(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	h.clock.Advance(2 * time.Minute)
	ok := func(http.ResponseWriter, *http.Request) {}
	static := []string{"/", "/index.html", "/assets/app.js", "/assets/missing.js", "/api/../assets/app.js", "/healthz"}
	for _, cookie := range []string{b.cookie, "not-a-session"} {
		for _, p := range static {
			if c := get(h, cookie, p, ok).Header().Values("Set-Cookie"); len(c) != 0 {
				t.Errorf("%s: Set-Cookie %v", p, c)
			}
		}
		rr := get(h, cookie, "/api/unknown", ok)
		if rr.Header().Get("Set-Cookie") == "" || rr.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("api headers %v", rr.Header())
		}
	}
}

func TestSlowRequestDoesNotRestoreReplacedCookie(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	h.clock.Advance(2 * time.Minute)
	p, _ := h.svc.codec.open(b.cookie)
	for _, write := range []bool{true, false} {
		rr := get(h, b.cookie, "/api/slow", func(w http.ResponseWriter, _ *http.Request) {
			// A step-up replaces the session while this request runs.
			if write {
				h.svc.table.rotate(p.SID, h.clock.Now(), h.clock.Now().Add(time.Hour))
				_, _ = w.Write([]byte("ok"))
			}
		})
		if write && rr.Header().Get("Set-Cookie") != "" {
			t.Fatalf("stale cookie sent: %v", rr.Header())
		}
	}
}
