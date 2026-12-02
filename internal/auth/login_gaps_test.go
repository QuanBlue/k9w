package auth

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// authenticateWith asks svc about a cookie, the way a request after a
// restart would.
func authenticateWith(t *testing.T, svc *Service, cookie string) error {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, testOrigin+"/api/me", nil)
	name, _ := svc.Cookie()
	req.AddCookie(&http.Cookie{Name: name, Value: cookie})
	_, err := svc.Authenticate(req)
	return err
}

// A logged-out cookie stays refused after a restart: a new Service over the
// same backend loads the revoked IDs.
func TestRevocationSurvivesRestart(t *testing.T) {
	keysBackend := store.NewMemoryBackend()
	rev := store.NewRevocations(keysBackend)
	h := newHarness(t, func(o *Options) { o.Revocations = rev })
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)

	// Logout, and a step-up that replaces the session.
	b := h.browser()
	b.fullLogin("alice", secret)
	loggedOut := b.cookie
	if rr := b.post("/api/auth/logout", `{}`); rr.Code != http.StatusOK {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body)
	}
	c := h.browser()
	h.clock.Advance(30 * time.Second)
	c.fullLogin("alice", secret)
	replaced := c.cookie
	h.clock.Advance(30 * time.Second)
	if rr := c.post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`); rr.Code != http.StatusOK {
		t.Fatalf("stepup: %d %s", rr.Code, rr.Body)
	}
	live := c.cookie
	if err := authenticateWith(t, h.svc, loggedOut); err == nil {
		t.Fatal("logged-out cookie accepted before the restart")
	}

	restart := func(r *store.Revocations) *Service {
		svc, err := New(Options{Users: h.users, Keys: h.keys, ExternalOrigin: testOrigin, Now: h.clock.Now, PasswordParams: testParams, IdleTimeout: 30 * time.Minute, Revocations: r})
		if err != nil {
			t.Fatal(err)
		}
		return svc
	}
	svc2 := restart(store.NewRevocations(keysBackend))
	if err := authenticateWith(t, svc2, loggedOut); err != ErrUnauthenticated {
		t.Fatalf("logged-out cookie after the restart: %v", err)
	}
	if err := authenticateWith(t, svc2, replaced); err != ErrUnauthenticated {
		t.Fatalf("replaced cookie after the restart: %v", err)
	}
	if err := authenticateWith(t, svc2, live); err != nil {
		t.Fatalf("live session ended by the restart: %v", err)
	}
	// Without the persisted list the cookie would work again (the old gap).
	if err := authenticateWith(t, restart(nil), loggedOut); err != nil {
		t.Fatalf("control: %v", err)
	}
}

// Entries are pruned once the session would have expired anyway.
func TestRevocationsArePrunedAndBounded(t *testing.T) {
	ctx := t.Context()
	now := time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)
	r := store.NewRevocations(store.NewMemoryBackend())
	if err := r.Revoke(ctx, "old", store.Revocation{Expires: now.Add(time.Hour)}, now); err != nil {
		t.Fatal(err)
	}
	later := now.Add(2 * time.Hour)
	if err := r.Revoke(ctx, "new", store.Revocation{Expires: later.Add(time.Hour), Rotated: true}, later); err != nil {
		t.Fatal(err)
	}
	m, err := r.Load(ctx, later)
	if err != nil || len(m) != 1 || !m[store.SessionRef("new")].Rotated {
		t.Fatalf("after pruning: %v %v", m, err)
	}
	if m, _ := r.Load(ctx, later.Add(2*time.Hour)); len(m) != 0 {
		t.Fatalf("expired entries loaded: %v", m)
	}
}

func TestAbsoluteTimeoutIsCapped(t *testing.T) {
	h := newHarness(t, nil)
	_, err := New(Options{Users: h.users, Keys: h.keys, ExternalOrigin: testOrigin, AbsoluteTimeout: 13 * time.Hour, IdleTimeout: time.Hour})
	if err == nil || !strings.Contains(err.Error(), "maximum of 12h") {
		t.Fatalf("13h accepted: %v", err)
	}
}

func TestSessionReportsItsEnd(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	login := h.clock.Now()
	b.fullLogin("alice", secret)
	req := httptest.NewRequest(http.MethodGet, testOrigin+"/api/me", nil)
	name, _ := h.svc.Cookie()
	req.AddCookie(&http.Cookie{Name: name, Value: b.cookie})
	sess, err := h.svc.Authenticate(req)
	if err != nil {
		t.Fatal(err)
	}
	if want := login.Add(12 * time.Hour).Truncate(time.Second); !sess.ExpiresAt.Equal(want) {
		t.Fatalf("ExpiresAt %v, want %v", sess.ExpiresAt, want)
	}
	if want := login.Add(30 * time.Minute).Truncate(time.Second); !sess.IdleExpiresAt.Equal(want) {
		t.Fatalf("IdleExpiresAt %v, want %v", sess.IdleExpiresAt, want)
	}
}

type pwStep struct {
	Next string `json:"next"`
}

// enrollFromStage runs the two enrollment requests on a browser at the
// enrollment stage and returns the secret.
func enrollFromStage(t *testing.T, b *browser) string {
	t.Helper()
	rr := b.post("/api/auth/totp/enroll", `{}`)
	var start struct {
		Secret string `json:"secret"`
	}
	decodeBody(t, rr, &start)
	if rr.Code != 200 || start.Secret == "" {
		t.Fatalf("enroll start: %d %s", rr.Code, rr.Body)
	}
	if rr := b.post("/api/auth/totp/enroll", `{"code":"`+totpCode(t, start.Secret, b.h.clock.Now())+`"}`); rr.Code != 200 {
		t.Fatalf("enroll confirm: %d %s", rr.Code, rr.Body)
	}
	return start.Secret
}

func TestTemporaryPasswordMustBeChanged(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("bob", []string{"k9w:viewer"}, false)
	h.update("bob", func(u *store.User) { u.MustChangePassword = true })
	b := h.browser()

	rr := b.login("bob", testPassword)
	var st pwStep
	decodeBody(t, rr, &st)
	if rr.Code != 200 || st.Next != "change_password" {
		t.Fatalf("login: %d %s", rr.Code, rr.Body)
	}
	stage := b.cookie
	// The stage cookie authenticates nothing but the password change.
	rr, _ = b.me()
	expect(t, rr, 401, "password_change_required")
	expect(t, b.post("/api/auth/totp/enroll", `{}`), 401, "unauthenticated")
	expect(t, b.post("/api/auth/totp", `{"code":"123456"}`), 401, "unauthenticated")
	expect(t, b.post("/api/auth/logout-all", `{}`), 401, "password_change_required")

	const newPW = "a-brand-new-fake-password"
	expect(t, b.post("/api/auth/password", `{"current":"`+testPassword+`","new":"short"}`), 400, "weak_password")
	expect(t, b.post("/api/auth/password", `{"current":"`+testPassword+`","new":"`+testPassword+`"}`), 400, "same_password")
	expect(t, b.post("/api/auth/password", `{"current":"`+wrongPassword+`","new":"`+newPW+`"}`), 401, "invalid_credentials")
	// A cross-site POST is refused: the stage needs the exact Origin.
	b.origin = "https://evil.example"
	expect(t, b.post("/api/auth/password", `{"current":"`+testPassword+`","new":"`+newPW+`"}`), 403, "invalid_origin")
	b.origin = testOrigin
	if h.user("bob").MustChangePassword != true {
		t.Fatal("refused requests changed the account")
	}

	rr = b.post("/api/auth/password", `{"current":"`+testPassword+`","new":"`+newPW+`"}`)
	decodeBody(t, rr, &st)
	if rr.Code != 200 || st.Next != "enroll_totp" {
		t.Fatalf("change: %d %s", rr.Code, rr.Body)
	}
	if u := h.user("bob"); u.MustChangePassword {
		t.Fatal("flag not cleared")
	}
	// The earlier stage cookie ended with the epoch bump.
	b2 := h.browser()
	b2.cookie = stage
	expect(t, b2.post("/api/auth/password", `{"current":"`+testPassword+`","new":"`+newPW+`x"}`), 401, "invalid_credentials")

	// Next is TOTP enrollment, then the app.
	rr, _ = b.me()
	expect(t, rr, 401, "enroll_required")
	secret := enrollFromStage(t, b)
	if rr, _ := b.me(); rr.Code != 200 {
		t.Fatalf("me after enrollment: %d %s", rr.Code, rr.Body)
	}

	// The old password is gone; the new one leads to TOTP at once.
	h.clock.Advance(30 * time.Second)
	c := h.browser()
	expect(t, c.login("bob", testPassword), 401, "invalid_credentials")
	rr = c.login("bob", newPW)
	decodeBody(t, rr, &st)
	if st.Next != "totp" {
		t.Fatalf("second login: %s", rr.Body)
	}
	if rr := c.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`); rr.Code != 200 {
		t.Fatalf("totp: %d %s", rr.Code, rr.Body)
	}

	// With TOTP already enrolled the change leads to the TOTP step.
	h.addUser("carol", []string{"k9w:viewer"}, true)
	h.update("carol", func(u *store.User) { u.MustChangePassword = true })
	d := h.browser()
	d.login("carol", testPassword)
	rr = d.post("/api/auth/password", `{"current":"`+testPassword+`","new":"`+newPW+`"}`)
	decodeBody(t, rr, &st)
	if rr.Code != 200 || st.Next != "totp" {
		t.Fatalf("change with TOTP: %d %s", rr.Code, rr.Body)
	}
}

func TestTemporaryPasswordStageExpires(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("bob", []string{"k9w:viewer"}, false)
	h.update("bob", func(u *store.User) { u.MustChangePassword = true })
	b := h.browser()
	b.login("bob", testPassword)
	h.clock.Advance(pendingTTL + time.Second)
	expect(t, b.post("/api/auth/password", `{"current":"`+testPassword+`","new":"a-brand-new-fake-password"}`), 401, "unauthenticated")
}

func TestAdminTypedAndGeneratedPasswords(t *testing.T) {
	h, b, _ := adminSetup(t)

	// Typed: weak is refused, a good one is kept and not echoed.
	expect(t, b.post("/api/admin/users", `{"username":"dave","groups":["k9w:viewer"],"password":"short"}`), 400, "weak_password")
	rr := b.post("/api/admin/users", `{"username":"dave","groups":["k9w:viewer"],"password":"typed-by-the-admin-fake"}`)
	var out struct {
		User      AdminUser `json:"user"`
		Password  string    `json:"password"`
		Generated bool      `json:"generated"`
	}
	decodeBody(t, rr, &out)
	if rr.Code != 201 || out.Password != "" || out.Generated || !out.User.MustChangePassword {
		t.Fatalf("typed: %d %s", rr.Code, rr.Body)
	}
	u := h.user("dave")
	if !u.MustChangePassword || u.SessionEpoch == 0 {
		t.Fatalf("stored: %+v", u)
	}
	if rr := h.browser().login("dave", "typed-by-the-admin-fake"); !strings.Contains(rr.Body.String(), "change_password") {
		t.Fatalf("login: %s", rr.Body)
	}

	// Generated and shown once.
	rr = b.post("/api/admin/users", `{"username":"erin","groups":["k9w:viewer"]}`)
	decodeBody(t, rr, &out)
	if rr.Code != 201 || !out.Generated || len(out.Password) != 23 {
		t.Fatalf("generated: %d %s", rr.Code, rr.Body)
	}

	// Reset on an account that finished its first login: flagged again, and
	// its sessions end.
	h.update("erin", func(u *store.User) { u.MustChangePassword = false })
	epoch := h.user("erin").SessionEpoch
	rr = b.post("/api/admin/users/erin/reset-password", `{}`)
	decodeBody(t, rr, &out)
	if rr.Code != 200 || !out.Generated || out.Password == "" {
		t.Fatalf("reset: %d %s", rr.Code, rr.Body)
	}
	if u := h.user("erin"); !u.MustChangePassword || u.SessionEpoch != epoch+1 {
		t.Fatalf("after reset: %+v", u)
	}
	rr = b.post("/api/admin/users/erin/reset-password", `{"password":"typed-reset-fake-pw1"}`)
	out.Password = "" // decoding leaves fields the body lacks as they were
	decodeBody(t, rr, &out)
	if rr.Code != 200 || out.Password != "" || out.Generated {
		t.Fatalf("typed reset: %d %s", rr.Code, rr.Body)
	}
	expect(t, b.post("/api/admin/users/erin/reset-2fa", `{"password":"typed-reset-fake-pw1"}`), 400, "bad_request")
}

func TestCLITemporaryPassword(t *testing.T) {
	users := store.NewUserStore(store.NewMemoryBackend())
	deps := CLIDeps{Users: users, PasswordParams: testParams}
	ctx := t.Context()
	if r := runCLI(t, deps, testPassword+"\n", "add", "ann", "--group", "k9w:viewer"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if u, _ := users.Get(ctx, "ann"); u.MustChangePassword {
		t.Fatal("add without --temporary set the flag")
	}
	if r := runCLI(t, deps, testPassword+"\n", "add", "ben", "--group", "k9w:viewer", "--temporary"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if u, _ := users.Get(ctx, "ben"); !u.MustChangePassword {
		t.Fatal("add --temporary did not set the flag")
	}
	if r := runCLI(t, deps, "another-fake-password\n", "passwd", "ann", "--temporary"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if u, _ := users.Get(ctx, "ann"); !u.MustChangePassword {
		t.Fatal("passwd --temporary did not set the flag")
	}
	if r := runCLI(t, deps, "yet-another-fake-pw\n", "passwd", "ann"); r.code != 0 {
		t.Fatal(r.stderr)
	}
	if u, _ := users.Get(ctx, "ann"); u.MustChangePassword {
		t.Fatal("passwd without --temporary kept the flag")
	}
	if r := runCLI(t, deps, "", "disable", "ann", "--temporary"); r.code != 2 {
		t.Fatalf("--temporary on disable: %d", r.code)
	}
}

func TestOTPAuthLabelIsEncoded(t *testing.T) {
	for _, tt := range []struct{ issuer, account string }{
		{"k9w", "alice"},
		{"Acme Corp", "alice"},
		{"Acme & Co/EU #1", "bob.smith"},
		{"Ünï ?x=1%", "carol-d_e"},
	} {
		secret, raw, err := newTOTPKey(tt.issuer, tt.account)
		if err != nil {
			t.Fatal(err)
		}
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("%q: %v", raw, err)
		}
		if u.Scheme != "otpauth" || u.Host != "totp" || strings.ContainsAny(raw, " +") {
			t.Fatalf("%q", raw)
		}
		// The path holds exactly one label, issuer:account, once decoded.
		if want := "/" + tt.issuer + ":" + tt.account; u.Path != want {
			t.Fatalf("label %q, want %q (%s)", u.Path, want, raw)
		}
		if strings.Count(strings.TrimPrefix(u.EscapedPath(), "/"), "/") != 0 {
			t.Fatalf("unescaped slash: %s", raw)
		}
		q := u.Query()
		if q.Get("issuer") != tt.issuer || q.Get("secret") != secret || q.Get("digits") != "6" || q.Get("period") != "30" || q.Get("algorithm") != "SHA1" {
			t.Fatalf("query %v", q)
		}
	}
	if raw := otpauthURL("Acme Corp", "alice", "ABC"); !strings.HasPrefix(raw, "otpauth://totp/Acme%20Corp:alice?") || !strings.Contains(raw, "issuer=Acme%20Corp") {
		t.Fatalf("%s", raw)
	}
}

// The session end reaches the client through /api/me, so both fields are in
// the Session; here only their ordering is checked against the options.
func TestIdleNeverPastAbsolute(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.IdleTimeout = 11 * time.Hour; o.AbsoluteTimeout = 12 * time.Hour })
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	for range 3 {
		h.clock.Advance(5 * time.Hour)
		req := httptest.NewRequest(http.MethodGet, testOrigin+"/api/me", nil)
		name, _ := h.svc.Cookie()
		req.AddCookie(&http.Cookie{Name: name, Value: b.cookie})
		sess, err := h.svc.Authenticate(req)
		if err != nil {
			break
		}
		if sess.IdleExpiresAt.After(sess.ExpiresAt) {
			t.Fatalf("idle %v after absolute %v", sess.IdleExpiresAt, sess.ExpiresAt)
		}
		b.me()
	}
}
