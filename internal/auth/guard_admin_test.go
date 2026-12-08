package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// fakeRights stands for the access tables: pat is the cluster admin of lab,
// eve of prod; alice has viewer on lab, carol rights on lab and prod, dave on
// prod, wanda a wide right (admin) on lab, dormant a row on lab but no account.
// bob has a row on lab once bobRow is set (his account was made). A group
// gives nothing.
var bobRow atomic.Bool

func fakeRights(context.Context) func(string, []string) kube.Rights {
	return func(name string, groups []string) kube.Rights {
		if kube.IsSuperAdmin(groups) {
			return kube.Rights{Clusters: []string{"default", "lab", "prod"}, Wide: []string{"default", "lab", "prod"}}
		}
		switch name {
		case "pat":
			return kube.Rights{Clusters: []string{"lab"}, Admin: []string{"lab"}, Wide: []string{"lab"}}
		case "eve":
			return kube.Rights{Clusters: []string{"prod"}, Admin: []string{"prod"}, Wide: []string{"prod"}}
		case "bob":
			if bobRow.Load() {
				return kube.Rights{Clusters: []string{"lab"}}
			}
		case "alice", "dormant":
			return kube.Rights{Clusters: []string{"lab"}}
		case "carol":
			return kube.Rights{Clusters: []string{"lab", "prod"}}
		case "dave":
			return kube.Rights{Clusters: []string{"prod"}}
		case "wanda":
			return kube.Rights{Clusters: []string{"lab"}, Wide: []string{"lab"}}
		}
		return kube.Rights{}
	}
}

// scopedSetup has pat, the k9w cluster admin of lab (no group of its own),
// signed in with a fresh step-up, and root (super-admin), alice, carol, dave,
// eve and wanda.
func scopedSetup(t *testing.T) (*harness, *browser, map[string]string) {
	t.Helper()
	h := newHarness(t, nil)
	bobRow.Store(false)
	h.svc.SetRights(fakeRights)
	secrets := map[string]string{
		"pat":      h.addUser("pat", []string{}, true),
		testAdmin:  h.addUser(testAdmin, []string{AdminGroup}, true),
		testViewer: h.addUser(testViewer, []string{"k9w:viewer"}, true),
	}
	for _, n := range []string{"carol", "dave", "eve", "wanda"} {
		secrets[n] = h.addUser(n, []string{}, true)
	}
	b := h.browser()
	b.fullLogin("pat", secrets["pat"])
	return h, b, secrets
}

func (h *harness) denied(a audit.Action, name string) bool {
	return slices.ContainsFunc(h.rec.Events(), func(e audit.Event) bool {
		return e.Action == a && e.Name == name && e.User == "pat" && e.Outcome == audit.Denied && strings.HasPrefix(e.Detail, "reason=cluster_admin_required")
	})
}

// A cluster admin changes no account with rights outside its clusters, with
// rights it could not give, no super-admin, no other cluster admin, and no
// account's groups.
func TestClusterAdminCannotReachOtherAccounts(t *testing.T) {
	h, b, _ := scopedSetup(t)
	before := map[string]store.User{}
	for _, n := range []string{testAdmin, "carol", "dave", "eve", "wanda", testViewer} {
		before[n] = h.user(n)
	}
	type tc struct {
		what, method, path, body string
		action                   audit.Action
		name                     string
	}
	cases := []tc{
		{"create with a group", http.MethodPost, "/api/admin/users", `{"username":"zed","groups":["k9w:viewer"],"access":{"cluster":"lab","role":"viewer","namespaces":["team"]}}`, audit.UserAdd, "zed"},
		{"create with super-admin", http.MethodPost, "/api/admin/users", `{"username":"zed","groups":["k9w:super-admin"],"access":{"cluster":"lab","role":"viewer","namespaces":["team"]}}`, audit.UserAdd, "zed"},
		{"create on another cluster", http.MethodPost, "/api/admin/users", `{"username":"zed","groups":[],"access":{"cluster":"prod","role":"viewer","namespaces":["team"]}}`, audit.UserAdd, "zed"},
		{"create a name a table names", http.MethodPost, "/api/admin/users", `{"username":"dormant","groups":[],"access":{"cluster":"lab","role":"viewer","namespaces":["team"]}}`, audit.UserAdd, "dormant"},
		{"change groups of its own account holder", http.MethodPatch, "/api/admin/users/alice", `{"groups":["k9w:editor"]}`, audit.UserGroups, "alice"},
		{"give super-admin", http.MethodPatch, "/api/admin/users/alice", `{"groups":["k9w:viewer","k9w:super-admin"]}`, audit.UserGroups, "alice"},
	}
	for _, n := range []string{testAdmin, "carol", "dave", "eve", "wanda", "nobody"} {
		p := "/api/admin/users/" + n
		cases = append(cases,
			tc{"disable " + n, http.MethodPatch, p, `{"disabled":true}`, audit.UserDisable, n},
			tc{"delete " + n, http.MethodDelete, p, "", audit.UserDelete, n},
			tc{"reset password " + n, http.MethodPost, p + "/reset-password", `{}`, audit.UserPasswd, n},
			tc{"reset 2FA " + n, http.MethodPost, p + "/reset-2fa", `{}`, audit.UserReset2FA, n},
			tc{"revoke sessions " + n, http.MethodPost, p + "/revoke-sessions", `{}`, audit.UserRevoke, n},
			tc{"unlock " + n, http.MethodPost, p + "/unlock", `{}`, audit.UserUnlock, n},
		)
	}
	assigned := 0
	h.svc.SetAssign(func(*http.Request, Session, string, NewAccess) error { assigned++; return nil })
	for _, c := range cases {
		t.Run(c.what, func(t *testing.T) {
			rr := b.do(c.method, c.path, c.body, "Content-Type", "application/json")
			expect(t, rr, http.StatusForbidden, "cluster_admin_required")
			if !h.denied(c.action, c.name) {
				t.Fatalf("no audit line of the refusal: %v", h.actions())
			}
		})
	}
	for n, was := range before {
		now := h.user(n)
		if now.SessionEpoch != was.SessionEpoch || now.PasswordHash != was.PasswordHash || now.Disabled || now.Enroll != nil ||
			!now.TOTP.Enabled || !slices.Equal(now.Groups, was.Groups) {
			t.Fatalf("%s changed: %+v", n, now)
		}
	}
	for _, n := range []string{"zed", "dormant"} {
		if _, err := h.users.Get(context.Background(), n); err == nil {
			t.Fatalf("%s was created", n)
		}
	}
	if assigned != 0 {
		t.Fatalf("%d rows given", assigned)
	}
	// Without access, and its own account, as before.
	expect(t, b.post("/api/admin/users", `{"username":"zed","groups":[]}`), http.StatusBadRequest, "access_required")
	expect(t, b.patch("/api/admin/users/pat", `{"disabled":true}`), http.StatusConflict, "self_change")
	// Routes for super-admins only.
	expect(t, b.do(http.MethodGet, "/api/admin/signin", ""), http.StatusForbidden, "admin_required")
}

// What a cluster admin may do: the accounts whose rights are all ones it
// could give on its clusters, and new accounts with a row there.
func TestClusterAdminManagesItsAccounts(t *testing.T) {
	h, b, _ := scopedSetup(t)
	var got []NewAccess
	h.svc.SetAssign(func(_ *http.Request, sess Session, name string, a NewAccess) error {
		if sess.Username != "pat" || name != "bob" {
			t.Errorf("assign %s %s", sess.Username, name)
		}
		got = append(got, a)
		bobRow.Store(true)
		return nil
	})
	ok := func(rr interface{ Result() *http.Response }, want int) {
		t.Helper()
		if s := rr.Result().StatusCode; s != want {
			t.Fatalf("status %d, want %d", s, want)
		}
	}
	rr := b.post("/api/admin/users", `{"username":"bob","access":{"cluster":"lab","role":"editor","namespaces":["team"]}}`)
	ok(rr, http.StatusCreated)
	var body userBody
	decodeBody(t, rr, &body)
	if body.Enroll.URL == "" || len(got) != 1 || got[0].Cluster != "lab" || got[0].Role != "editor" || !slices.Equal(got[0].Namespaces, []string{"team"}) {
		t.Fatalf("%+v %+v", body, got)
	}
	if u := h.user("bob"); len(u.Groups) != 0 {
		t.Fatalf("bob got groups %v", u.Groups)
	}
	if !slices.ContainsFunc(h.rec.Events(), func(e audit.Event) bool {
		return e.Action == audit.UserAdd && e.Name == "bob" && e.Outcome == audit.Success && e.Detail == "cluster=lab"
	}) {
		t.Fatalf("no audit line naming the cluster: %v", h.actions())
	}
	const alice = "/api/admin/users/alice"
	ok(b.patch(alice, `{"disabled":true}`), 200)
	ok(b.patch(alice, `{"disabled":false}`), 200)
	for _, op := range []string{"reset-password", "reset-2fa", "revoke-sessions", "unlock"} {
		ok(b.post(alice+"/"+op, `{}`), 200)
	}
	ok(b.do(http.MethodDelete, alice, ""), 204)
	ok(b.post("/api/admin/users/pat/unlock", `{}`), 200)

	// The list: accounts with rights on lab, no super-admin, no group to give;
	// those it may not change are marked.
	var lb struct {
		Users  []AdminUser `json:"users"`
		Groups []string    `json:"groups"`
		Scope  Scope       `json:"scope"`
	}
	decodeBody(t, b.do(http.MethodGet, "/api/admin/users", ""), &lb)
	var names, locked []string
	for _, u := range lb.Users {
		names = append(names, u.Username)
		if u.Locked {
			locked = append(locked, u.Username)
		}
	}
	if !slices.Equal(names, []string{"bob", "carol", "pat", "wanda"}) || !slices.Equal(locked, []string{"carol", "pat", "wanda"}) ||
		len(lb.Groups) != 0 || lb.Scope.Super || !slices.Equal(lb.Scope.Clusters, []string{"lab"}) {
		t.Fatalf("names %v locked %v groups %v scope %+v", names, locked, lb.Groups, lb.Scope)
	}
}

// A new account whose row cannot be given goes again.
func TestClusterAdminCreateRollsBack(t *testing.T) {
	h, b, _ := scopedSetup(t)
	h.svc.SetAssign(func(*http.Request, Session, string, NewAccess) error {
		return &Error{Status: http.StatusForbidden, Code: "cluster_admin_required", Message: "no"}
	})
	expect(t, b.post("/api/admin/users", `{"username":"bob","access":{"cluster":"lab","role":"editor","namespaces":["kube-system"]}}`), http.StatusForbidden, "cluster_admin_required")
	if _, err := h.users.Get(context.Background(), "bob"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("bob stays: %v", err)
	}
}

// An account that administers nothing gets no admin route; a super-admin keeps
// every power.
func TestAdminRoutesNeedAScope(t *testing.T) {
	h, _, secrets := scopedSetup(t)
	h.clock.Advance(31e9)
	v := h.browser()
	v.fullLogin(testViewer, secrets[testViewer])
	expect(t, v.do(http.MethodGet, "/api/admin/users", ""), http.StatusForbidden, "admin_required")
	expect(t, v.post("/api/admin/users", `{"username":"zed","access":{"cluster":"lab","role":"viewer","namespaces":["a"]}}`), http.StatusForbidden, "admin_required")

	h.clock.Advance(31e9)
	r := h.browser()
	r.fullLogin(testAdmin, secrets[testAdmin])
	if rr := r.post("/api/admin/users", `{"username":"zed","groups":["k9w:super-admin"]}`); rr.Code != 201 {
		t.Fatalf("create: %d %s", rr.Code, rr.Body)
	}
	if rr := r.patch("/api/admin/users/carol", `{"groups":["k9w:editor"]}`); rr.Code != 200 {
		t.Fatalf("groups: %d %s", rr.Code, rr.Body)
	}
	for _, op := range []string{"reset-password", "reset-2fa", "revoke-sessions", "unlock"} {
		if rr := r.post("/api/admin/users/eve/"+op, `{}`); rr.Code != 200 {
			t.Fatalf("%s: %d %s", op, rr.Code, rr.Body)
		}
	}
	if rr := r.do(http.MethodDelete, "/api/admin/users/eve", ""); rr.Code != 204 {
		t.Fatalf("delete: %d %s", rr.Code, rr.Body)
	}
	var lb listBody
	decodeBody(t, r.do(http.MethodGet, "/api/admin/users", ""), &lb)
	if slices.ContainsFunc(lb.Users, func(u AdminUser) bool { return u.Locked }) || !slices.Contains(lb.Groups, AdminGroup) {
		t.Fatalf("%+v", lb)
	}
	// The old names are refused as new groups.
	expect(t, r.post("/api/admin/users", `{"username":"old","groups":["k9w:admin"]}`), http.StatusBadRequest, "invalid_groups")
	expect(t, r.post("/api/admin/users", `{"username":"old","groups":["k9w:cluster-admin"]}`), http.StatusBadRequest, "invalid_groups")
}

// When the tables cannot be read, a cluster admin administers nothing.
func TestUnreadTablesScopeNothing(t *testing.T) {
	h, b, _ := scopedSetup(t)
	h.svc.SetRights(func(context.Context) func(string, []string) kube.Rights {
		return func(string, []string) kube.Rights { return kube.Rights{Unknown: true} }
	})
	expect(t, b.do(http.MethodGet, "/api/admin/users", ""), http.StatusForbidden, "admin_required")
}

// ScopedAction requires a scoped admin session and CSRF, without step-up.
func TestScopedAction(t *testing.T) {
	h, b, secrets := scopedSetup(t)
	var called int
	handler := h.svc.ScopedAction(func(w http.ResponseWriter, r *http.Request, sess Session) error {
		called++
		w.WriteHeader(http.StatusNoContent)
		return nil
	})
	send := func(br *browser, withCSRF bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, testOrigin+"/api/admin/clusters/lab/alerts/test", nil)
		req.RemoteAddr = br.ip
		req.Header.Set("Origin", br.origin)
		cname, _ := h.svc.Cookie()
		req.AddCookie(&http.Cookie{Name: cname, Value: br.cookie})
		if withCSRF {
			req.Header.Set(CSRFHeader, br.csrf)
		}
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}
	// Expire step-up window; ScopedAction must still succeed with CSRF.
	h.clock.Advance(10 * time.Minute)
	if rr := send(b, true); rr.Code != http.StatusNoContent || called != 1 {
		t.Fatalf("ScopedAction cluster-admin: %d called=%d body=%s", rr.Code, called, rr.Body)
	}
	// Missing CSRF is rejected.
	if rr := send(b, false); rr.Code != http.StatusForbidden {
		t.Fatalf("ScopedAction no csrf: %d", rr.Code)
	}
	// Viewer without admin scope is rejected with 403.
	h.clock.Advance(31e9)
	v := h.browser()
	v.fullLogin(testViewer, secrets[testViewer])
	if rr := send(v, true); rr.Code != http.StatusForbidden {
		t.Fatalf("ScopedAction viewer: %d", rr.Code)
	}
}
