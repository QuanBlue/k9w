package auth

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// appAdminSetup has pat (k9w:app-admin) signed in with a fresh step-up, root
// (k9w:admin) and alice (viewer).
func appAdminSetup(t *testing.T) (*harness, *browser, map[string]string) {
	t.Helper()
	h := newHarness(t, nil)
	secrets := map[string]string{
		"pat":      h.addUser("pat", []string{AppAdminGroup}, true),
		testAdmin:  h.addUser(testAdmin, []string{AdminGroup}, true),
		testViewer: h.addUser(testViewer, []string{"k9w:viewer"}, true),
	}
	b := h.browser()
	b.fullLogin("pat", secrets["pat"])
	return h, b, secrets
}

func (h *harness) denied(a audit.Action, name string) bool {
	return slices.ContainsFunc(h.rec.Events(), func(e audit.Event) bool {
		return e.Action == a && e.Name == name && e.User == "pat" && e.Outcome == audit.Denied && e.Detail == "reason=cluster_admin_required"
	})
}

func TestAppAdminCannotReachClusterAdminAccounts(t *testing.T) {
	h, b, _ := appAdminSetup(t)
	before := h.user(testAdmin)
	viewer := h.user(testViewer)
	const root, alice = "/api/admin/users/root", "/api/admin/users/alice"
	for _, tc := range []struct {
		what, method, path, body string
		action                   audit.Action
		name                     string
	}{
		{"create with the group", http.MethodPost, "/api/admin/users", `{"username":"eve","groups":["k9w:admin"]}`, audit.UserAdd, "eve"},
		{"create with it among others", http.MethodPost, "/api/admin/users", `{"username":"eve","groups":["k9w:viewer","k9w:admin"]}`, audit.UserAdd, "eve"},
		{"grant it", http.MethodPatch, alice, `{"groups":["k9w:viewer","k9w:admin"]}`, audit.UserGroups, "alice"},
		{"remove it", http.MethodPatch, root, `{"groups":["k9w:viewer"]}`, audit.UserGroups, "root"},
		{"disable", http.MethodPatch, root, `{"disabled":true}`, audit.UserDisable, "root"},
		{"enable", http.MethodPatch, root, `{"disabled":false}`, audit.UserEnable, "root"},
		{"delete", http.MethodDelete, root, "", audit.UserDelete, "root"},
		{"reset password", http.MethodPost, root + "/reset-password", `{}`, audit.UserPasswd, "root"},
		{"reset 2FA", http.MethodPost, root + "/reset-2fa", `{}`, audit.UserReset2FA, "root"},
		{"revoke sessions", http.MethodPost, root + "/revoke-sessions", `{}`, audit.UserRevoke, "root"},
		{"unlock", http.MethodPost, root + "/unlock", `{}`, audit.UserUnlock, "root"},
	} {
		t.Run(tc.what, func(t *testing.T) {
			rr := b.do(tc.method, tc.path, tc.body, "Content-Type", "application/json")
			expect(t, rr, http.StatusForbidden, "cluster_admin_required")
			if !h.denied(tc.action, tc.name) {
				t.Fatalf("no audit line of the refusal: %v", h.actions())
			}
		})
	}
	for name, was := range map[string]store.User{testAdmin: before, testViewer: viewer} {
		now := h.user(name)
		if now.SessionEpoch != was.SessionEpoch || now.PasswordHash != was.PasswordHash || now.Disabled || now.Enroll != nil ||
			!now.TOTP.Enabled || !slices.Equal(now.Groups, was.Groups) {
			t.Fatalf("%s changed: %+v", name, now)
		}
	}
	if _, err := h.users.Get(context.Background(), "eve"); err == nil {
		t.Fatal("eve was created")
	}
	// Its own account stays off limits as before.
	expect(t, b.patch("/api/admin/users/pat", `{"groups":["k9w:admin"]}`), http.StatusConflict, "self_change")
}

func TestAppAdminManagesOtherAccounts(t *testing.T) {
	_, b, _ := appAdminSetup(t)
	const alice = "/api/admin/users/alice"
	ok := func(rr interface{ Result() *http.Response }, want int) {
		t.Helper()
		if got := rr.Result().StatusCode; got != want {
			t.Fatalf("status %d, want %d", got, want)
		}
	}
	ok(b.post("/api/admin/users", `{"username":"bob","groups":["k9w:viewer"]}`), 201)
	ok(b.post("/api/admin/users", `{"username":"amy","groups":["k9w:app-admin"]}`), 201)
	ok(b.patch(alice, `{"groups":["k9w:editor","k9w:app-admin"]}`), 200)
	ok(b.patch(alice, `{"disabled":true}`), 200)
	ok(b.patch(alice, `{"disabled":false}`), 200)
	for _, op := range []string{"reset-password", "reset-2fa", "revoke-sessions", "unlock"} {
		ok(b.post(alice+"/"+op, `{}`), 200)
	}
	ok(b.do(http.MethodDelete, alice, ""), 204)
	// Clearing the waits of its own account stays possible.
	ok(b.post("/api/admin/users/pat/unlock", `{}`), 200)
}

func TestClusterAdminKeepsFullPower(t *testing.T) {
	h, _, secrets := appAdminSetup(t)
	h.svc.SetClusterRights(func(context.Context) func(string, []string) bool {
		return func(string, []string) bool { return true }
	})
	h.addUser("other", []string{AdminGroup}, true)
	h.clock.Advance(31e9)
	b := h.browser()
	b.fullLogin(testAdmin, secrets[testAdmin])
	if rr := b.post("/api/admin/users", `{"username":"eve","groups":["k9w:admin"]}`); rr.Code != 201 {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	if rr := b.patch("/api/admin/users/alice", `{"groups":["k9w:admin"]}`); rr.Code != 200 {
		t.Fatalf("grant: %d %s", rr.Code, rr.Body)
	}
	for _, op := range []string{"reset-password", "reset-2fa", "revoke-sessions", "unlock"} {
		if rr := b.post("/api/admin/users/other/"+op, `{}`); rr.Code != 200 {
			t.Fatalf("%s: %d %s", op, rr.Code, rr.Body)
		}
	}
	if rr := b.do(http.MethodDelete, "/api/admin/users/other", ""); rr.Code != 204 {
		t.Fatalf("delete: %d %s", rr.Code, rr.Body)
	}
}

// What the tables give counts like the group itself, and the list says what
// the caller may not touch.
func TestClusterRightsFromTheTables(t *testing.T) {
	h, b, secrets := appAdminSetup(t)
	h.addUser("carl", []string{"k9w:editor"}, true)
	h.svc.SetClusterRights(func(context.Context) func(string, []string) bool {
		return func(name string, groups []string) bool {
			return name == "dormant" || slices.Contains(groups, "k9w:editor")
		}
	})
	expect(t, b.post("/api/admin/users", `{"username":"eve","groups":["k9w:editor"]}`), 403, "cluster_admin_required")
	// A table that already names the username.
	expect(t, b.post("/api/admin/users", `{"username":"dormant","groups":["k9w:viewer"]}`), 403, "cluster_admin_required")
	expect(t, b.patch("/api/admin/users/alice", `{"groups":["k9w:editor"]}`), 403, "cluster_admin_required")
	expect(t, b.post("/api/admin/users/carl/reset-password", `{}`), 403, "cluster_admin_required")

	var lb struct {
		Users        []AdminUser `json:"users"`
		LockedGroups []string    `json:"lockedGroups"`
	}
	decodeBody(t, b.do(http.MethodGet, "/api/admin/users", ""), &lb)
	var locked []string
	for _, u := range lb.Users {
		if u.Locked {
			locked = append(locked, u.Username)
		}
	}
	slices.Sort(locked)
	if !slices.Equal(locked, []string{"carl", "root"}) || !slices.Equal(lb.LockedGroups, []string{"k9w:admin", "k9w:editor"}) {
		t.Fatalf("locked %v, groups %v", locked, lb.LockedGroups)
	}
	h.clock.Advance(31e9)
	r := h.browser()
	r.fullLogin(testAdmin, secrets[testAdmin])
	lb.Users, lb.LockedGroups = nil, nil
	decodeBody(t, r.do(http.MethodGet, "/api/admin/users", ""), &lb)
	if len(lb.LockedGroups) != 0 || slices.ContainsFunc(lb.Users, func(u AdminUser) bool { return u.Locked }) {
		t.Fatalf("a k9w:admin has nothing locked: %+v", lb)
	}
}
