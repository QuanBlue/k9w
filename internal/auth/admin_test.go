package auth

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

const testAdmin, testViewer = "root", "alice"

// adminSetup has an admin and a viewer, both enrolled, the admin signed in
// with a fresh TOTP (which counts as a step-up).
func adminSetup(t *testing.T) (*harness, *browser, map[string]string) {
	t.Helper()
	h := newHarness(t, nil)
	secrets := map[string]string{
		testAdmin:  h.addUser(testAdmin, []string{AdminGroup}, true),
		testViewer: h.addUser(testViewer, []string{"k9w:viewer"}, true),
	}
	b := h.browser()
	b.fullLogin(testAdmin, secrets[testAdmin])
	return h, b, secrets
}

func decodeBody(t *testing.T, rr *httptest.ResponseRecorder, v any) {
	t.Helper()
	if err := json.Unmarshal(rr.Body.Bytes(), v); err != nil {
		t.Fatalf("%v: %s", err, rr.Body)
	}
}

type listBody struct {
	Users  []AdminUser `json:"users"`
	Groups []string    `json:"groups"`
}

type userBody struct {
	User   AdminUser `json:"user"`
	Enroll struct {
		URL       string    `json:"url"`
		ExpiresAt time.Time `json:"expiresAt"`
	} `json:"enroll"`
}

func (b *browser) patch(path, body string) *httptest.ResponseRecorder {
	return b.do(http.MethodPatch, path, body, "Content-Type", "application/json")
}

func TestAdminListShowsAccountsWithoutSecrets(t *testing.T) {
	_, b, _ := adminSetup(t)
	rr := b.do(http.MethodGet, "/api/admin/users", "")
	if rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	for _, leak := range []string{"argon2", "passwordHash", "secretEnc", "recoveryCodeHashes", "sessionEpoch"} {
		if strings.Contains(rr.Body.String(), leak) {
			t.Fatalf("list leaks %q: %s", leak, rr.Body)
		}
	}
	var lb listBody
	decodeBody(t, rr, &lb)
	if len(lb.Users) != 2 || lb.Users[0].Username != testViewer || lb.Users[1].Username != testAdmin {
		t.Fatalf("users: %+v", lb.Users)
	}
	if !lb.Users[1].Self || lb.Users[0].Self || !lb.Users[0].TOTP || lb.Users[0].RecoveryCodes == 0 {
		t.Fatalf("flags: %+v", lb.Users)
	}
	if !slices.Equal(lb.Groups, []string{"k9w:admin", "k9w:app-admin", "k9w:editor", "k9w:viewer"}) {
		t.Fatalf("groups: %v", lb.Groups)
	}
}

func TestAdminNeedsTheAdminGroupASessionAndCSRF(t *testing.T) {
	h, _, secrets := adminSetup(t)
	expect(t, h.browser().do(http.MethodGet, "/api/admin/users", ""), http.StatusUnauthorized, "unauthenticated")

	v := h.browser()
	v.fullLogin(testViewer, secrets[testViewer])
	expect(t, v.do(http.MethodGet, "/api/admin/users", ""), http.StatusForbidden, "admin_required")
	expect(t, v.post("/api/admin/users", `{"username":"bob","groups":["k9w:viewer"]}`), http.StatusForbidden, "admin_required")
	ev := h.rec.Events()
	if last := ev[len(ev)-1]; last.Action != audit.FeatureDenied || last.User != testViewer {
		t.Fatalf("denied attempt not audited: %+v", last)
	}

	h.clock.Advance(30 * time.Second) // a TOTP code works once
	a := h.browser()
	a.fullLogin(testAdmin, secrets[testAdmin])
	a.csrf = ""
	expect(t, a.post("/api/admin/users", `{"username":"bob","groups":["k9w:viewer"]}`), http.StatusForbidden, "csrf_failed")
	a.me()
	a.origin = "https://evil.example"
	expect(t, a.post("/api/admin/users", `{"username":"bob","groups":["k9w:viewer"]}`), http.StatusForbidden, "invalid_origin")
	a.origin = testOrigin
	expect(t, a.post("/api/admin/users", `{"username":"bob","groups":["k9w:viewer"]}`, "Content-Type", "text/plain"), http.StatusUnsupportedMediaType, "unsupported_media_type")
	if _, err := h.users.Get(t.Context(), "bob"); err == nil {
		t.Fatal("a refused request created the user")
	}
}

func TestAdminChangesNeedARecentStepUp(t *testing.T) {
	h, b, secrets := adminSetup(t)
	h.clock.Advance(AdminStepUpWindow + time.Second)
	expect(t, b.post("/api/admin/users/"+testViewer+"/revoke-sessions", ""), http.StatusUnauthorized, "stepup_required")
	// Reading needs none.
	if rr := b.do(http.MethodGet, "/api/admin/users", ""); rr.Code != http.StatusOK {
		t.Fatalf("list: %d", rr.Code)
	}
	if rr := b.post("/api/auth/stepup", `{"code":"`+totpCode(t, secrets[testAdmin], h.clock.Now())+`"}`); rr.Code != http.StatusOK {
		t.Fatalf("stepup: %d %s", rr.Code, rr.Body)
	}
	b.me()
	epoch := h.user(testViewer).SessionEpoch
	if rr := b.post("/api/admin/users/"+testViewer+"/revoke-sessions", ""); rr.Code != http.StatusOK {
		t.Fatalf("after step-up: %d %s", rr.Code, rr.Body)
	}
	if h.user(testViewer).SessionEpoch != epoch+1 {
		t.Fatal("revoke-sessions did not bump the epoch")
	}
}

func TestAdminCreatesAUserWithAnEnrollmentLink(t *testing.T) {
	h, b, _ := adminSetup(t)
	rr := b.post("/api/admin/users", `{"username":"bob","groups":["k9w:editor"]}`)
	if rr.Code != http.StatusCreated {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	var ub userBody
	decodeBody(t, rr, &ub)
	token := linkToken(t, ub.Enroll.URL)
	if ub.User.Username != "bob" || ub.User.TOTP || ub.User.LinkExpiresAt == nil || !ub.Enroll.ExpiresAt.Equal(h.clock.Now().Add(EnrollLinkTTL).Truncate(time.Second)) {
		t.Fatalf("created: %+v %+v", ub.User, ub.Enroll)
	}
	if u := h.user("bob"); !slices.Equal(u.Groups, []string{"k9w:editor"}) || u.ID == "" || u.PasswordHash != "" || u.Enroll == nil || strings.Contains(u.Enroll.Hash, token) {
		t.Fatalf("stored: %+v", u)
	}
	expect(t, b.post("/api/admin/users", `{"username":"bob","groups":["k9w:viewer"]}`), http.StatusConflict, "user_exists")
	expect(t, b.post("/api/admin/users", `{"username":"Bob!","groups":["k9w:viewer"]}`), http.StatusBadRequest, "invalid_username")
	expect(t, b.post("/api/admin/users", `{"username":"carol","groups":["k9w:viewer","k9w:viewer"]}`), http.StatusBadRequest, "invalid_groups")
	expect(t, b.post("/api/admin/users", `{"username":"carol","groups":["system:masters"]}`), http.StatusBadRequest, "invalid_groups")
	expect(t, b.post("/api/admin/users", `{"username":"carol","groups":["k9w:viewer"],"admin":true}`), http.StatusBadRequest, "bad_request")
	expect(t, b.post("/api/admin/users", `{"username":"carol","groups":[]}`), http.StatusBadRequest, "invalid_groups")
	ev := h.rec.Events()
	if last := ev[len(ev)-1]; last.User != testAdmin || last.Action != audit.UserAdd || last.Outcome != audit.Failure || last.Name != "carol" {
		t.Fatalf("audit: %+v", last)
	}
}

func TestAdminChangesGroupsAndDisablesEndingSessions(t *testing.T) {
	h, b, secrets := adminSetup(t)
	v := h.browser()
	v.fullLogin(testViewer, secrets[testViewer])

	if rr := b.patch("/api/admin/users/"+testViewer, `{"groups":["k9w:editor"]}`); rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if rr, _ := v.me(); rr.Code != http.StatusUnauthorized {
		t.Fatalf("viewer session survived a group change: %d", rr.Code)
	}
	if u := h.user(testViewer); !slices.Equal(u.Groups, []string{"k9w:editor"}) {
		t.Fatalf("groups after change: %v", u.Groups)
	}

	h.clock.Advance(30 * time.Second)
	v.fullLogin(testViewer, secrets[testViewer])
	if rr := b.patch("/api/admin/users/"+testViewer, `{"disabled":true}`); rr.Code != http.StatusOK || !h.user(testViewer).Disabled {
		t.Fatalf("disable: %d %s", rr.Code, rr.Body)
	}
	if rr, _ := v.me(); rr.Code != http.StatusUnauthorized {
		t.Fatalf("disabled user kept the session: %d", rr.Code)
	}
	epoch := h.user(testViewer).SessionEpoch
	if rr := b.patch("/api/admin/users/"+testViewer, `{"disabled":false}`); rr.Code != http.StatusOK || h.user(testViewer).Disabled || h.user(testViewer).SessionEpoch != epoch {
		t.Fatalf("enable: %d %s", rr.Code, rr.Body)
	}
	expect(t, b.patch("/api/admin/users/"+testViewer, `{}`), http.StatusBadRequest, "bad_request")
	expect(t, b.patch("/api/admin/users/nobody", `{"disabled":true}`), http.StatusNotFound, "user_not_found")
	if a := h.actions(); !slices.Contains(a, "user_groups:success") || !slices.Contains(a, "user_disable:success") || !slices.Contains(a, "user_enable:success") {
		t.Fatalf("audit: %v", a)
	}
}

func TestAdminResetsPasswordAndTwoFactor(t *testing.T) {
	h, b, _ := adminSetup(t)
	rr := b.post("/api/admin/users/"+testViewer+"/reset-password", "")
	var ub userBody
	decodeBody(t, rr, &ub)
	if rr.Code != http.StatusOK || ub.Enroll.URL == "" {
		t.Fatalf("%d %+v", rr.Code, ub)
	}
	expect(t, h.browser().login(testViewer, testPassword), http.StatusUnauthorized, "invalid_credentials")
	// The account keeps its second factor: the link sets the password only.
	n := h.browser()
	rr = n.post("/api/auth/enroll-link", `{"token":"`+linkToken(t, ub.Enroll.URL)+`","password":"a-brand-new-password"}`)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), `"next":"totp"`) {
		t.Fatalf("link: %d %s", rr.Code, rr.Body)
	}
	if rr := h.browser().login(testViewer, "a-brand-new-password"); rr.Code != http.StatusOK {
		t.Fatalf("new password: %d %s", rr.Code, rr.Body)
	}

	rr = b.post("/api/admin/users/"+testViewer+"/reset-2fa", "{}")
	if rr.Code != http.StatusOK || strings.Contains(rr.Body.String(), "password") {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if u := h.user(testViewer); u.TOTP.Enabled || u.TOTP.SecretEnc != "" || len(u.RecoveryCodeHashes) != 0 {
		t.Fatalf("2FA left: %+v", u.TOTP)
	}
	expect(t, b.post("/api/admin/users/"+testViewer+"/explode", ""), http.StatusNotFound, "not_found")
	expect(t, b.post("/api/admin/users/nobody/reset-2fa", ""), http.StatusNotFound, "user_not_found")
}

func TestAdminCannotChangeOwnAccount(t *testing.T) {
	h, b, _ := adminSetup(t)
	for _, rr := range []*httptest.ResponseRecorder{
		b.patch("/api/admin/users/"+testAdmin, `{"disabled":true}`),
		b.patch("/api/admin/users/"+testAdmin, `{"groups":["k9w:viewer"]}`),
		b.do(http.MethodDelete, "/api/admin/users/"+testAdmin, ""),
		b.post("/api/admin/users/"+testAdmin+"/reset-password", ""),
		b.post("/api/admin/users/"+testAdmin+"/reset-2fa", ""),
		b.post("/api/admin/users/"+testAdmin+"/revoke-sessions", ""),
	} {
		expect(t, rr, http.StatusConflict, "self_change")
	}
	if u := h.user(testAdmin); u.Disabled || !slices.Equal(u.Groups, []string{AdminGroup}) || !u.TOTP.Enabled || u.SessionEpoch != 0 {
		t.Fatalf("own account changed: %+v", u)
	}
}

func TestAdminDeletesAUser(t *testing.T) {
	h, b, secrets := adminSetup(t)
	v := h.browser()
	v.fullLogin(testViewer, secrets[testViewer])
	if rr := b.do(http.MethodDelete, "/api/admin/users/"+testViewer, ""); rr.Code != http.StatusNoContent {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	if rr, _ := v.me(); rr.Code != http.StatusUnauthorized {
		t.Fatalf("deleted user kept the session: %d", rr.Code)
	}
	expect(t, b.do(http.MethodDelete, "/api/admin/users/"+testViewer, ""), http.StatusNotFound, "user_not_found")
	if !slices.Contains(h.actions(), "user_delete:success") {
		t.Fatalf("audit: %v", h.actions())
	}
}

func TestChangeOwnPassword(t *testing.T) {
	h, b, secrets := adminSetup(t)
	h.clock.Advance(30 * time.Second)
	other := h.browser()
	other.fullLogin(testAdmin, secrets[testAdmin])
	const newPW = "a-brand-new-password"

	expect(t, b.post("/api/auth/password", `{"current":"wrong-password-here","new":"`+newPW+`"}`), http.StatusUnauthorized, "invalid_credentials")
	expect(t, b.post("/api/auth/password", `{"current":"`+testPassword+`","new":"short"}`), http.StatusBadRequest, "weak_password")
	expect(t, b.post("/api/auth/password", `{"current":"`+testPassword+`","new":"`+testPassword+`"}`), http.StatusBadRequest, "same_password")
	b.csrf = ""
	expect(t, b.post("/api/auth/password", `{"current":"`+testPassword+`","new":"`+newPW+`"}`), http.StatusForbidden, "csrf_failed")
	b.me()
	rr := b.post("/api/auth/password", `{"current":"`+testPassword+`","new":"`+newPW+`"}`)
	if rr.Code != http.StatusOK || b.cookie != "" {
		t.Fatalf("change: %d %s (cookie kept: %v)", rr.Code, rr.Body, b.cookie != "")
	}
	if rr, _ := other.me(); rr.Code != http.StatusUnauthorized {
		t.Fatalf("other session survived: %d", rr.Code)
	}
	expect(t, h.browser().login(testAdmin, testPassword), http.StatusUnauthorized, "invalid_credentials")
	if rr := h.browser().login(testAdmin, newPW); rr.Code != http.StatusOK {
		t.Fatalf("new password: %d %s", rr.Code, rr.Body)
	}
	if a := h.actions(); !slices.Contains(a, "password_change:success") || !slices.Contains(a, "password_change:failure") {
		t.Fatalf("audit: %v", a)
	}
}
