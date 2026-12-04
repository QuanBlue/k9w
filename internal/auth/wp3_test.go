package auth

// Regression tests for assessment 1: passwords and the session lifecycle
// (auth-5, auth-6, auth-7) and the passkey findings r2web-2, r2web-3 and
// r2web-8.

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// linkToken is the token of an enrollment URL.
func linkToken(t *testing.T, url string) string {
	t.Helper()
	_, token, ok := strings.Cut(url, "/#enroll=")
	if !ok || token == "" {
		t.Fatalf("not an enrollment link: %q", url)
	}
	return token
}

func TestWeakPasswords(t *testing.T) {
	for _, tc := range []struct{ user, pw string }{
		// The ones the assessment got accepted.
		{"auth-weak1", "passwordpassword"},
		{"auth-weak2", "aaaaaaaaaaaa"},
		{"auth-weak3", "auth-weak3auth"},
		{"auth-weak3", "XX-AuthWeak3-yy"},
		{"administrator", "Administrator"},
		{"bob", "my-bob-is-here-7"},
		{"x", "Password1234!"},
		{"x", "Welcome-2024-!!"},
		{"x", "123456789012"},
		{"x", "qwertyuiop123"},
		{"x", "qwertyuiopas"},
		{"x", "abababababab"},
		{"x", "abcdefabcdef"},
		{"x", "zyxwvutsrqpo"},
		{"x", "letmeinletmein"},
		{"x", "iloveyou1234"},
	} {
		if err := CheckPasswordPolicy(tc.user, tc.pw); err == nil {
			t.Errorf("accepted %q for %q", tc.pw, tc.user)
		}
	}
	for _, tc := range []struct{ user, pw string }{
		{"alice", testPassword},
		{"alice", "correct-horse-battery"},
		{"al", "walnut-signal-ferry"}, // a two-letter name is no substring rule
		{"bob", "9fK2-qmZp-Rt7w-Xc4d"},
		{"carol", "e2e-8d1f3a9c7b5e2f40"},
		{"dave", "ünïcode phrase éàç"},
	} {
		if err := CheckPasswordPolicy(tc.user, tc.pw); err != nil {
			t.Errorf("refused %q for %q: %v", tc.pw, tc.user, err)
		}
	}
}

// A password an older release accepted still signs in.
func TestOldWeakPasswordStillSignsIn(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("olduser", []string{"k9w:viewer"}, false)
	hash, err := HashPassword("passwordpassword", testParams)
	if err != nil {
		t.Fatal(err)
	}
	h.update("olduser", func(u *store.User) { u.PasswordHash = hash; u.MustChangePassword = true })
	rr := h.browser().login("olduser", "passwordpassword")
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), "change_password") {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
}

// newLinkedUser creates an account through the admin API and returns its token.
func newLinkedUser(t *testing.T, admin *browser, name string) string {
	t.Helper()
	rr := admin.post("/api/admin/users", `{"username":"`+name+`","groups":["k9w:viewer"]}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	var ub userBody
	decodeBody(t, rr, &ub)
	return linkToken(t, ub.Enroll.URL)
}

func useLink(b *browser, token, pw string) *httptest.ResponseRecorder {
	return b.post("/api/auth/enroll-link", `{"token":"`+token+`","password":"`+pw+`"}`)
}

func TestEnrollmentLinkIsUsedOnce(t *testing.T) {
	h, admin, _ := adminSetup(t)
	token := newLinkedUser(t, admin, "new.user")
	// No password signs the account in before the link is used.
	expect(t, h.browser().login("new.user", testPassword), 401, "invalid_credentials")
	expect(t, h.browser().login("new.user", ""), 401, "invalid_credentials")

	b := h.browser()
	rr := b.post("/api/auth/enroll-link", `{"token":"`+token+`"}`)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"username":"new.user"`) {
		t.Fatalf("inspect: %d %s", rr.Code, rr.Body)
	}
	expect(t, useLink(b, token, "new.user-password"), 400, "weak_password")
	rr = useLink(b, token, "a-brand-new-password")
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"next":"enroll_totp"`) {
		t.Fatalf("use: %d %s", rr.Code, rr.Body)
	}
	// The cookie is the enrollment step, not a session.
	if rr, _ := b.me(); rr.Code != 401 {
		t.Fatalf("me: %d", rr.Code)
	}
	if rr := b.post("/api/auth/totp/enroll", `{}`); rr.Code != 200 {
		t.Fatalf("enroll start: %d %s", rr.Code, rr.Body)
	}
	if u := h.user("new.user"); u.Enroll != nil || u.PasswordHash == "" || u.MustChangePassword {
		t.Fatalf("stored: %+v", u)
	}
	// Used up, for everyone.
	expect(t, useLink(h.browser(), token, "another-new-password"), 403, "invalid_link")
	expect(t, h.browser().post("/api/auth/enroll-link", `{"token":"`+token+`"}`), 403, "invalid_link")
	if rr := h.browser().login("new.user", "a-brand-new-password"); rr.Code != 200 {
		t.Fatalf("login: %d %s", rr.Code, rr.Body)
	}
	a := h.actions()
	if !slices.Contains(a, audit.EnrollLink.String()+":success") || !slices.Contains(a, audit.EnrollLink.String()+":denied") {
		t.Fatalf("audit: %v", a)
	}
	for _, e := range h.rec.Events() {
		if strings.Contains(e.Detail+e.Name+e.Resource, token) {
			t.Fatal("the token is in the audit log")
		}
	}
}

func TestEnrollmentLinkExpiresAndIsReplaced(t *testing.T) {
	h, admin, _ := adminSetup(t)
	old := newLinkedUser(t, admin, "late")
	var ub userBody
	decodeBody(t, admin.post("/api/admin/users/late/reset-password", ""), &ub)
	fresh := linkToken(t, ub.Enroll.URL)
	expect(t, useLink(h.browser(), old, "a-brand-new-password"), 403, "invalid_link")

	// Disabled accounts cannot use their link.
	admin.patch("/api/admin/users/late", `{"disabled":true}`)
	expect(t, useLink(h.browser(), fresh, "a-brand-new-password"), 403, "invalid_link")
	admin.patch("/api/admin/users/late", `{"disabled":false}`)

	h.clock.Advance(EnrollLinkTTL)
	expect(t, useLink(h.browser(), fresh, "a-brand-new-password"), 403, "invalid_link")

	// Garbage, another account's secret, a wrong origin.
	for _, token := range []string{"", "late", "late.", ".x", "nobody.AAAA", testViewer + "." + strings.TrimPrefix(fresh, "late.")} {
		expect(t, h.browser().post("/api/auth/enroll-link", `{"token":"`+token+`"}`), 403, "invalid_link")
	}
	evil := h.browser()
	evil.origin = "https://evil.example"
	expect(t, useLink(evil, fresh, "a-brand-new-password"), 403, "invalid_origin")
}

func TestCLIEnrollmentLink(t *testing.T) {
	h := newHarness(t, nil)
	deps := CLIDeps{Users: h.users, Auditor: audit.Nop{}, PasswordParams: testParams, Now: h.clock.Now, ExternalURL: testOrigin}
	r := runCLI(t, deps, "", "add", "ann", "--group", "k9w:viewer")
	if r.code != 0 || !strings.Contains(r.stdout, testOrigin+"/#enroll=ann.") {
		t.Fatalf("%d %s %s", r.code, r.stdout, r.stderr)
	}
	_, token, _ := strings.Cut(r.stdout, "/#enroll=")
	token = strings.TrimSpace(token)
	if rr := useLink(h.browser(), token, "a-brand-new-password"); rr.Code != 200 {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	// A script that still pipes a password is told, not ignored.
	r = runCLI(t, deps, testPassword+"\n", "add", "bob", "--group", "k9w:viewer")
	if r.code == 0 || !strings.Contains(r.stderr, "--password") {
		t.Fatalf("%d %s", r.code, r.stderr)
	}
	r = runCLI(t, deps, "", "link", "ann", "--url", "https://k9w.example.org/a/k9w/")
	if r.code != 0 || !strings.Contains(r.stdout, "https://k9w.example.org/a/k9w/#enroll=ann.") {
		t.Fatalf("%d %s %s", r.code, r.stdout, r.stderr)
	}
	expect(t, h.browser().login("ann", "a-brand-new-password"), 401, "invalid_credentials")
	if r := runCLI(t, deps, "", "list"); !strings.Contains(r.stdout, "link pending") {
		t.Fatalf("%s", r.stdout)
	}
	h.clock.Advance(EnrollLinkTTL)
	if r := runCLI(t, deps, "", "list"); !strings.Contains(r.stdout, "link expired") {
		t.Fatalf("%s", r.stdout)
	}
	if r := runCLI(t, deps, "", "add", "carl", "--group", "k9w:viewer", "--password", "--url", testOrigin); r.code != 2 {
		t.Fatalf("%d %s", r.code, r.stderr)
	}
}

func TestDefaultSessionTimeouts(t *testing.T) {
	h := newHarness(t, nil)
	if h.svc.idle != 30*time.Minute || h.svc.absolute != 12*time.Hour {
		t.Fatalf("idle %s, absolute %s", h.svc.idle, h.svc.absolute)
	}
}

type sessionList struct {
	Sessions    []LoginInfo `json:"sessions"`
	IdleSeconds int         `json:"idleSeconds"`
}

func listSessions(t *testing.T, b *browser) sessionList {
	t.Helper()
	rr := b.do(http.MethodGet, "/api/auth/sessions", "")
	if rr.Code != 200 {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	var l sessionList
	decodeBody(t, rr, &l)
	return l
}

func TestSessionList(t *testing.T) {
	h, admin, secrets := adminSetup(t)
	one := h.browser()
	one.fullLogin(testViewer, secrets[testViewer])
	one.me()
	h.clock.Advance(time.Minute)
	two := h.browser()
	two.ip = "192.0.2.77:5000"
	two.fullLogin(testViewer, secrets[testViewer])
	two.me()

	l := listSessions(t, two)
	if len(l.Sessions) != 2 || !l.Sessions[0].Current || l.Sessions[1].Current || l.Sessions[0].Address != "192.0.2.77" || l.Sessions[1].Address != "192.0.2.10" || l.IdleSeconds != 1800 {
		t.Fatalf("%+v", l)
	}
	other := l.Sessions[1].ID

	// Only the caller's own logins can be ended, and not the current one.
	expect(t, two.post("/api/auth/sessions/revoke", `{"id":"`+l.Sessions[0].ID+`"}`), 409, "current_session")
	admin.me()
	expect(t, admin.post("/api/auth/sessions/revoke", `{"id":"`+other+`"}`), 404, "session_not_found")
	csrf := two.csrf
	two.csrf = ""
	expect(t, two.post("/api/auth/sessions/revoke", `{"id":"`+other+`"}`), 403, "csrf_failed")
	two.csrf = csrf

	cookie := one.cookie
	if rr := two.post("/api/auth/sessions/revoke", `{"id":"`+other+`"}`); rr.Code != 200 {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	one.cookie = cookie
	if rr, _ := one.me(); rr.Code != 401 {
		t.Fatalf("the ended session still works: %d", rr.Code)
	}
	if rr, _ := two.me(); rr.Code != 200 {
		t.Fatalf("the caller's session ended: %d", rr.Code)
	}
	if l := listSessions(t, two); len(l.Sessions) != 1 {
		t.Fatalf("%+v", l)
	}
	if !slices.Contains(h.actions(), "session_revoke:success") {
		t.Fatalf("audit: %v", h.actions())
	}

	// Idle sessions leave the list.
	h.clock.Advance(31 * time.Minute)
	three := h.browser()
	three.fullLogin(testViewer, secrets[testViewer])
	three.me()
	if l := listSessions(t, three); len(l.Sessions) != 1 || !l.Sessions[0].Current {
		t.Fatalf("%+v", l)
	}
}

// A step-up keeps the login: it is listed once, and ending it ends the new
// session too.
func TestSessionListFollowsStepUp(t *testing.T) {
	h, _, secrets := adminSetup(t)
	one, two := h.browser(), h.browser()
	one.fullLogin(testViewer, secrets[testViewer])
	one.me()
	h.clock.Advance(30 * time.Second)
	two.fullLogin(testViewer, secrets[testViewer])
	two.me()
	h.clock.Advance(30 * time.Second)
	if rr := one.post("/api/auth/stepup", `{"code":"`+totpCode(t, secrets[testViewer], h.clock.Now())+`"}`); rr.Code != 200 {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	one.me()
	l := listSessions(t, two)
	if len(l.Sessions) != 2 {
		t.Fatalf("%+v", l)
	}
	if rr := two.post("/api/auth/sessions/revoke", `{"id":"`+l.Sessions[1].ID+`"}`); rr.Code != 200 {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if rr, _ := one.me(); rr.Code != 401 {
		t.Fatalf("the stepped-up session survived: %d", rr.Code)
	}
}

// r2web-2: user verification.
func TestPasskeyUserVerification(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("ann", []string{"k9w:viewer"}, true)
	h.addUser("pat", []string{"k9w:viewer"}, false)

	// Registration without it is refused.
	k := newSoftKey(t)
	k.flags = flagUP
	b := h.browser()
	b.login("pat", testPassword)
	if rr := b.register(k, "no pin", ""); rr.Code == 200 {
		t.Fatalf("registered without user verification: %s", rr.Body)
	}

	// A passkey an older release registered without it still signs in, but
	// earns no step-up and cannot step up.
	legacy := newSoftKey(t)
	legacy.flags = flagUP
	h.addPasskey("ann", legacy, "old key")
	b = h.browser()
	b.login("ann", testPassword)
	if rr := b.passkeyLogin(legacy); rr.Code != 200 {
		t.Fatalf("legacy login: %d %s", rr.Code, rr.Body)
	}
	if _, me := b.me(); me["stepUpValidUntil"] != nil {
		t.Fatalf("an unverified sign-in carries a step-up: %+v", me)
	}
	o := parseOptions(t, b.post(pathStepUpBegin, `{}`))
	expect(t, b.post(pathStepUpFinish, assertionBody(legacy.assert(o))), 401, "passkey_unverified")

	// With a PIN set since, the same passkey steps up, and from then on
	// verification is required at sign-in too.
	h.clock.Advance(time.Minute)
	legacy.flags = flagUP | flagUV
	o = parseOptions(t, b.post(pathStepUpBegin, `{}`))
	if rr := b.post(pathStepUpFinish, assertionBody(legacy.assert(o))); rr.Code != 200 {
		t.Fatalf("verified step-up: %d %s", rr.Code, rr.Body)
	}
	legacy.flags = flagUP
	b = h.browser()
	b.login("ann", testPassword)
	if rr := b.passkeyLogin(legacy); rr.Code != 401 {
		t.Fatalf("unverified sign-in after a verified use: %d %s", rr.Code, rr.Body)
	}
}

// r2web-3: after a counter went backwards the passkey works for nobody.
func TestClonedPasskeyIsDisabled(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("ann", []string{"k9w:viewer"}, true)
	device := newSoftKey(t)
	device.counter = 10
	h.addPasskey("ann", device, "key")
	clone := *device
	clone.counter = 11

	login := func(k *softKey) (*browser, *httptest.ResponseRecorder) {
		b := h.browser()
		b.login("ann", testPassword)
		return b, b.passkeyLogin(k)
	}
	// The copy signs first.
	copySession, rr := login(&clone)
	if rr.Code != 200 {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	h.clock.Advance(time.Minute)
	// The device's counter did not move past the copy's: refused.
	device.counter = clone.counter - 1
	_, rr = login(device)
	expect(t, rr, 401, "passkey_cloned")
	// The copy is locked out too, with its live session.
	if rr, _ := copySession.me(); rr.Code != 401 {
		t.Fatalf("the copy's session survived: %d", rr.Code)
	}
	h.clock.Advance(time.Minute)
	b := h.browser()
	b.login("ann", testPassword)
	clone.counter += 100
	if rr := b.post(pathLoginBegin, `{}`); rr.Code == 200 {
		t.Fatalf("the suspect passkey is still offered: %s", rr.Body)
	}
	st, err := h.svc.PasskeyHostStats(t.Context())
	if err != nil || st.Here != 0 {
		t.Fatalf("%+v %v", st, err)
	}
	if n := h.svc.passkeyStats(h.user("ann")); n.suspect != 1 {
		t.Fatalf("%+v", n)
	}
}

// r2web-8: passkeys made for another host name are counted.
func TestOrphanedPasskeys(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("totp", []string{"k9w:viewer"}, true)
	h.addUser("only", []string{"k9w:viewer"}, false)
	h.addUser("here", []string{"k9w:viewer"}, false)
	for _, name := range []string{"totp", "only"} {
		k := newSoftKey(t)
		k.rpID = "old.example.test"
		h.addPasskey(name, k, "old host")
	}
	h.addPasskey("here", newSoftKey(t), "this host")
	st, err := h.svc.PasskeyHostStats(t.Context())
	if err != nil || st.Orphaned != 2 || !slices.Equal(st.Stranded, []string{"only"}) || st.Here != 1 || !slices.Equal(st.HereOnly, []string{"here"}) {
		t.Fatalf("%+v %v", st, err)
	}
	if !slices.ContainsFunc(h.svc.SignInWarnings(t.Context()), func(w Warning) bool { return w.Kind == "PasskeyHostName" }) {
		t.Fatal("no warning")
	}
}
