package auth

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

var errC4ANoEntropy = errors.New("test: no entropy")

// c4ANoEntropy makes the secret of an enrollment link fail until the test ends.
func c4ANoEntropy(t *testing.T) {
	t.Helper()
	prev := enrollRandRead
	enrollRandRead = func([]byte) (int, error) { return 0, errC4ANoEntropy }
	t.Cleanup(func() { enrollRandRead = prev })
}

func c4AAdminCookies(req *http.Request, b *browser) {
	req.AddCookie(&http.Cookie{Name: CookieName, Value: b.cookie})
	req.Header.Set("Origin", b.origin)
	req.Header.Set("X-CSRF-Token", b.csrf)
}

func TestC4AAdminUserShowsNoNullGroups(t *testing.T) {
	a := adminUser(store.User{Username: "bob"}, "root")
	if a.Groups == nil || len(a.Groups) != 0 {
		t.Fatalf("groups = %#v", a.Groups)
	}
	raw, err := json.Marshal(a)
	if err != nil || !strings.Contains(string(raw), `"groups":[]`) {
		t.Fatalf("%s %v", raw, err)
	}
}

func TestC4AAdminUnknownRouteIsNotFound(t *testing.T) {
	_, b, _ := adminSetup(t)
	expect(t, b.do(http.MethodGet, "/api/admin/nope", ""), http.StatusNotFound, errNotFound.Code)
}

func TestC4AAdminUploadNeedsAMultipartBody(t *testing.T) {
	h, b, _ := adminSetup(t)
	called := false
	handler := h.svc.AdminUpload(1024, func(http.ResponseWriter, *http.Request, Session) error { called = true; return nil })
	req := httptest.NewRequest(http.MethodPost, "/api/admin/upload", strings.NewReader(`{}`))
	c4AAdminCookies(req, b)
	req.Header.Set("Content-Type", "application/json")
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	expect(t, rr, http.StatusUnsupportedMediaType, errMultipartType.Code)
	if called {
		t.Fatal("the handler ran for a body of the wrong type")
	}
}

func TestC4AAdminStepUpNeedsATOTPCheck(t *testing.T) {
	h := newHarness(t, nil)
	c4AErrIs(t, h.svc.checkAdminStepUp(Session{p: payload{SID: "s1"}}), ErrStepUpRequired)
}

func TestC4AAdminListFailsWhenTheStoreIsDown(t *testing.T) {
	h, users, lg := c4AHarness(t, nil)
	users.failList = errors.New("test: store down")
	err := h.svc.adminList(httptest.NewRecorder(), c4AReq("GET", "", Scope{Super: true}), c4ASess("root", AdminGroup))
	c4AErrIs(t, err, ErrUnavailable)
	if !strings.Contains(lg.String(), "admin: listing users") {
		t.Fatalf("log: %s", lg.String())
	}
}

func c4ACreateBody(extra string) string {
	return `{"username":"bob","groups":["k9w:viewer"]` + extra + `}`
}

func TestC4AAdminCreateRemovesTheAccountWhoseAccessFailed(t *testing.T) {
	for _, deleteFails := range []bool{false, true} {
		h, users, lg := c4AHarness(t, nil)
		boom := errors.New("test: access table down")
		h.svc.SetAssign(func(*http.Request, Session, string, NewAccess) error { return boom })
		if deleteFails {
			users.failDelete = errors.New("test: cannot delete")
		}
		body := c4ACreateBody(`,"access":{"cluster":"lab","role":"viewer"}`)
		err := h.svc.adminCreate(httptest.NewRecorder(), c4AReq("POST", body, Scope{Super: true}), c4ASess("root", AdminGroup))
		if !errors.Is(err, boom) {
			t.Fatalf("deleteFails=%v: got %v", deleteFails, err)
		}
		_, getErr := h.users.Get(context.Background(), "bob")
		if deleteFails {
			if getErr != nil || !strings.Contains(lg.String(), "removing an account whose access could not be given") {
				t.Fatalf("the account stays and the failure is logged: %v %s", getErr, lg.String())
			}
		} else if !errors.Is(getErr, store.ErrNotFound) {
			t.Fatalf("the account stays without its row: %v", getErr)
		}
	}
}

func TestC4AAdminCreateWithoutAssignRefusesAccess(t *testing.T) {
	h, _, _ := c4AHarness(t, nil)
	body := c4ACreateBody(`,"access":{"cluster":"lab","role":"viewer"}`)
	err := h.svc.adminCreate(httptest.NewRecorder(), c4AReq("POST", body, Scope{Super: true}), c4ASess("root", AdminGroup))
	c4AErrIs(t, err, errNoAssign)
	if _, err := h.users.Get(context.Background(), "bob"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an account was made: %v", err)
	}
}

func TestC4AAdminCreateFailsWhenTheLinkSecretCannotBeMade(t *testing.T) {
	h, _, _ := c4AHarness(t, nil)
	c4ANoEntropy(t)
	err := h.svc.adminCreate(httptest.NewRecorder(), c4AReq("POST", c4ACreateBody(""), Scope{Super: true}), c4ASess("root", AdminGroup))
	if !errors.Is(err, errC4ANoEntropy) {
		t.Fatalf("got %v", err)
	}
	if _, err := h.users.Get(context.Background(), "bob"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an account was made: %v", err)
	}
}

// A group deleted between the first check and the write must not be given.
func TestC4AAdminCreateChecksTheGroupsAgainUnderTheLock(t *testing.T) {
	h, _, _ := c4AHarness(t, nil)
	prev := enrollRandRead
	defer func() { enrollRandRead = prev }()
	enrollRandRead = func(b []byte) (int, error) {
		if err := h.svc.groups.Set([]string{"k9w:editor"}); err != nil {
			t.Error(err)
		}
		return rand.Read(b)
	}
	err := h.svc.adminCreate(httptest.NewRecorder(), c4AReq("POST", c4ACreateBody(""), Scope{Super: true}), c4ASess("root", AdminGroup))
	var e *Error
	if !errors.As(err, &e) || e.Code != "invalid_groups" {
		t.Fatalf("got %v", err)
	}
	if _, err := h.users.Get(context.Background(), "bob"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an account was made: %v", err)
	}
}

func TestC4AAdminCreateAnswersAStoreFailure(t *testing.T) {
	for _, tt := range []struct {
		err  error
		want *Error
	}{{errors.New("test: down"), ErrUnavailable}, {store.ErrFull, ErrStateFull}} {
		h, users, _ := c4AHarness(t, nil)
		users.failCreate = tt.err
		err := h.svc.adminCreate(httptest.NewRecorder(), c4AReq("POST", c4ACreateBody(""), Scope{Super: true}), c4ASess("root", AdminGroup))
		c4AErrIs(t, err, tt.want)
	}
}

func TestC4AAdminCreateLinkCarriesTheBasePath(t *testing.T) {
	h, _, _ := c4AHarness(t, func(o *Options) { o.BasePath = "/k9w" })
	rr := httptest.NewRecorder()
	if err := h.svc.adminCreate(rr, c4AReq("POST", c4ACreateBody(""), Scope{Super: true}), c4ASess("root", AdminGroup)); err != nil {
		t.Fatal(err)
	}
	var out userBody
	decodeBody(t, rr, &out)
	if !strings.HasPrefix(out.Enroll.URL, testOrigin+"/k9w/#enroll=bob.") {
		t.Fatalf("link %q", out.Enroll.URL)
	}
}

func TestC4AAdminPatchRefusesWhatItCannotUse(t *testing.T) {
	h, _, _ := c4AHarness(t, nil)
	h.addUser("bob", []string{"k9w:viewer"}, true)
	sess := c4ASess("root", AdminGroup)
	super := Scope{Super: true}
	err := h.svc.adminPatch(httptest.NewRecorder(), c4AReq("PATCH", "{", super, "name", "bob"), sess)
	c4AErrIs(t, err, errBadRequest)
	err = h.svc.adminPatch(httptest.NewRecorder(), c4AReq("PATCH", `{"groups":["k9w:ghost"]}`, super, "name", "bob"), sess)
	var e *Error
	if !errors.As(err, &e) || e.Code != "invalid_groups" {
		t.Fatalf("a group outside the allowlist: %v", err)
	}
	if got := h.user("bob").Groups; !slices.Equal(got, []string{"k9w:viewer"}) {
		t.Fatalf("groups %v", got)
	}
}

func TestC4AAdminPatchAnswersAFailedLinkWithUnavailable(t *testing.T) {
	h, _, lg := c4AHarness(t, nil)
	h.addUser("bob", []string{"k9w:viewer"}, false)
	c4ANoEntropy(t)
	err := h.svc.adminPatch(httptest.NewRecorder(), c4AReq("PATCH", `{"groups":["`+AdminGroup+`"]}`, Scope{Super: true}, "name", "bob"), c4ASess("root", AdminGroup))
	c4AErrIs(t, err, ErrUnavailable)
	if !strings.Contains(lg.String(), "admin: making an enrollment link") {
		t.Fatalf("log: %s", lg.String())
	}
}

func TestC4AAdminDeleteAnswersAStoreFailure(t *testing.T) {
	h, users, lg := c4AHarness(t, nil)
	h.addUser("bob", []string{"k9w:viewer"}, false)
	users.failDelete = errors.New("test: down")
	err := h.svc.delete(c4AReq("DELETE", "", Scope{Super: true}), c4ASess("root", AdminGroup), "bob")
	c4AErrIs(t, err, ErrUnavailable)
	if !strings.Contains(lg.String(), "admin: deleting user") {
		t.Fatalf("log: %s", lg.String())
	}
	users.failDelete = nil
	c4AErrIs(t, h.svc.delete(c4AReq("DELETE", "", Scope{Super: true}), c4ASess("root", AdminGroup), "ghost"), errUserNotFound)
}

func TestC4AAdminOpRefusesWhatItCannotUse(t *testing.T) {
	h, _, _ := c4AHarness(t, nil)
	h.addUser("bob", []string{"k9w:viewer"}, true)
	sess := c4ASess("root", AdminGroup)
	op := func(name, op, body string) error {
		return h.svc.adminOp(httptest.NewRecorder(), c4AReq("POST", body, Scope{Super: true}, "name", name, "op", op), sess)
	}
	c4AErrIs(t, op("bob", "revoke-sessions", "{"), errBadRequest)
	c4AErrIs(t, op("bob", "reset-2fa", `{"password":"x"}`), errBadRequest)
	c4AErrIs(t, op("bob", "reset-password", `{"password":"x"}`), errNoInitialPassword)
	// Waits are cleared for an account that is gone too, but the answer is not found.
	c4AErrIs(t, op("ghost", "unlock", ""), errUserNotFound)
	c4ANoEntropy(t)
	if err := op("bob", "reset-password", ""); !errors.Is(err, errC4ANoEntropy) {
		t.Fatalf("reset-password: %v", err)
	}
}

func TestC4AAdminUnlockFailsWhenTheLimitsCannotBeWritten(t *testing.T) {
	logins := newFlaky()
	h, _, lg := c4AHarness(t, func(o *Options) { o.Logins = logins })
	t.Cleanup(func() {
		h.svc.guard.mu.Lock()
		h.svc.guard.pending = nil
		h.svc.guard.mu.Unlock()
	})
	h.addUser("bob", []string{"k9w:viewer"}, true)
	logins.set(func(f *flaky) { f.down = true })
	err := h.svc.adminOp(httptest.NewRecorder(), c4AReq("POST", "", Scope{Super: true}, "name", "bob", "op", "unlock"), c4ASess("root", AdminGroup))
	c4AErrIs(t, err, ErrUnavailable)
	if !strings.Contains(lg.String(), "admin: clearing sign-in waits") {
		t.Fatalf("log: %s", lg.String())
	}
}

func TestC4AGuardedUpdateRefusesAChangeThatLeavesTheScope(t *testing.T) {
	h, users, lg := c4AHarness(t, nil)
	h.addUser("bob", []string{"k9w:viewer"}, true)
	h.svc.SetRights(func(context.Context) func(string, []string) kube.Rights {
		return func(name string, groups []string) kube.Rights {
			if name == "ca" {
				return kube.Rights{Clusters: []string{"lab"}, Admin: []string{"lab"}}
			}
			return kube.Rights{Clusters: []string{"lab"}}
		}
	})
	ca := c4ASess("ca", "k9w:editor")
	r := c4AReq("PATCH", "", Scope{Clusters: []string{"lab"}})
	promote := func(u *store.User) { u.Groups = append(u.Groups, AdminGroup) }
	c4AErrIs(t, func() error { _, err := h.svc.guardedUpdate(r, ca, "bob", promote); return err }(), ErrClusterAdminRequired)
	if got := h.user("bob").Groups; !slices.Equal(got, []string{"k9w:viewer"}) {
		t.Fatalf("a refused change was written: %v", got)
	}
	// A change that stays inside the scope goes through.
	if _, err := h.svc.guardedUpdate(r, ca, "bob", func(u *store.User) { u.SessionEpoch++ }); err != nil {
		t.Fatal(err)
	}
	users.failUpdate = errors.New("test: down")
	_, err := h.svc.guardedUpdate(r, ca, "bob", func(*store.User) {})
	c4AErrIs(t, err, ErrUnavailable)
	if !strings.Contains(lg.String(), "admin: updating user") {
		t.Fatalf("log: %s", lg.String())
	}
}

func TestC4AGuardExistingAnswersAStoreFailureForAClusterAdmin(t *testing.T) {
	h, users, _ := c4AHarness(t, nil)
	users.failGet = errors.New("test: down")
	c4AErrIs(t, h.svc.guardExisting(context.Background(), c4ASess("ca", "k9w:editor"), "bob"), ErrUnavailable)
	// A super-admin needs no look at the record.
	if err := h.svc.guardExisting(context.Background(), c4ASess("root", AdminGroup), "bob"); err != nil {
		t.Fatal(err)
	}
}

// --- groups.go, groups_admin.go ----------------------------------------------

func TestC4AGroupPolicyRefusesAnEmptyAllowlist(t *testing.T) {
	p, err := NewGroupPolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	before := p.Allowed()
	if err := p.Set([]string{}); err == nil || !strings.Contains(err.Error(), "empty") {
		t.Fatalf("got %v", err)
	}
	if !slices.Equal(p.Allowed(), before) {
		t.Fatal("a refused list changed the allowlist")
	}
}

func c4AMembersHarness(t *testing.T) (*harness, *c4AUsers, Session, *http.Request) {
	t.Helper()
	h, users, _ := c4AHarness(t, nil)
	h.addUser("alice", []string{"k9w:viewer"}, true)
	h.addUser("bob", []string{"k9w:viewer", "k9w:editor"}, true)
	return h, users, c4ASess("root", AdminGroup), c4AReq("PATCH", "", Scope{Super: true})
}

func TestC4ASetGroupMembersRefusesBadRequests(t *testing.T) {
	h, users, sess, r := c4AMembersHarness(t)
	for _, tt := range []struct {
		name          string
		group         string
		add, remove   []string
		want          *Error
		wantErrCode   string
		breakGetFirst bool
	}{
		{name: "unknown group", group: "k9w:ghost", add: []string{"alice"}, want: errGroupNotFound},
		{name: "nothing to do", group: "k9w:editor", want: errNothingToChange},
		{name: "the caller", group: "k9w:editor", add: []string{"root"}, want: errSelfChange},
		{name: "added and removed", group: "k9w:editor", add: []string{"alice"}, remove: []string{"alice"}, wantErrCode: "bad_request"},
		{name: "invalid name", group: "k9w:editor", add: []string{"Not A Name"}, want: errUserNotFound},
		{name: "no such account", group: "k9w:editor", add: []string{"ghost"}, want: errUserNotFound},
		{name: "last group", group: "k9w:viewer", remove: []string{"alice"}, want: errLastGroup},
		{name: "store down", group: "k9w:editor", add: []string{"alice"}, want: ErrUnavailable, breakGetFirst: true},
	} {
		users.failGet = nil
		if tt.breakGetFirst {
			users.failGet = errors.New("test: down")
		}
		_, err := h.svc.SetGroupMembers(r, sess, tt.group, tt.add, tt.remove)
		if tt.want != nil {
			if err != error(tt.want) {
				t.Errorf("%s: got %v, want %v", tt.name, err, tt.want)
			}
			continue
		}
		var e *Error
		if !errors.As(err, &e) || e.Code != tt.wantErrCode {
			t.Errorf("%s: got %v", tt.name, err)
		}
	}
	users.failGet = nil
	if got := h.user("alice").Groups; !slices.Equal(got, []string{"k9w:viewer"}) {
		t.Fatalf("a refused request changed alice: %v", got)
	}
}

func TestC4ASetGroupMembersChangesGroupsAndEndsSessions(t *testing.T) {
	h, _, sess, r := c4AMembersHarness(t)
	e0 := h.user("alice").SessionEpoch
	promoted, err := h.svc.SetGroupMembers(r, sess, "k9w:editor", []string{"alice"}, []string{"bob"})
	if err != nil || len(promoted) != 0 {
		t.Fatalf("%v %v", err, promoted)
	}
	alice, bob := h.user("alice"), h.user("bob")
	if !slices.Equal(alice.Groups, []string{"k9w:editor"}) || alice.SessionEpoch != e0+2 { // built-in role replaces viewer; then securing the account
		t.Fatalf("alice %+v", alice)
	}
	if !slices.Equal(bob.Groups, []string{"k9w:viewer"}) || bob.SessionEpoch != e0+1 {
		t.Fatalf("bob %+v", bob)
	}
	// Nothing to change for an account that already has the group: no event, no new epoch.
	n := len(h.rec.Events())
	if _, err := h.svc.SetGroupMembers(r, sess, "k9w:editor", []string{"alice"}, nil); err != nil {
		t.Fatal(err)
	}
	if h.user("alice").SessionEpoch != e0+2 || len(h.rec.Events()) != n {
		t.Fatal("a no-op changed something")
	}
	if got := h.actions(); !slices.Equal(got, []string{"user_groups:success", "user_revoke_sessions:success", "user_groups:success"}) {
		t.Fatalf("audit: %v", got)
	}
	// Adding to a built-in role keeps custom groups while replacing the previous built-in role.
	h.addUser("dan", []string{"k9w:viewer", "team:dev"}, true)
	if _, err := h.svc.SetGroupMembers(r, sess, "k9w:editor", []string{"dan"}, nil); err != nil {
		t.Fatal(err)
	}
	if got := h.user("dan").Groups; !slices.Equal(got, []string{"k9w:editor", "team:dev"}) {
		t.Fatalf("dan %v, want [k9w:editor team:dev]", got)
	}
}

func TestC4ASetGroupMembersSecuresAnAccountThatGainsAdmin(t *testing.T) {
	h, _, sess, r := c4AMembersHarness(t)
	h.addUser("carol", []string{"k9w:viewer"}, false) // no second factor yet
	e0 := h.user("alice").SessionEpoch
	promoted, err := h.svc.SetGroupMembers(r, sess, AdminGroup, []string{"carol", "alice"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(promoted) != 1 || promoted[0].Username != "carol" || !strings.HasPrefix(promoted[0].URL, testOrigin+"/#enroll=carol.") {
		t.Fatalf("promoted: %+v", promoted)
	}
	if u := h.user("carol"); u.Enroll == nil || u.PasswordHash != "" {
		t.Fatalf("carol keeps her password: %+v", u)
	}
	// alice finished enrolling: her sessions end, nothing is replaced.
	if u := h.user("alice"); u.Enroll != nil || u.PasswordHash == "" || u.SessionEpoch != e0+2 {
		t.Fatalf("alice: %+v", u)
	}
}

func TestC4ASetGroupMembersAnswersAFailedLinkWithUnavailable(t *testing.T) {
	h, _, sess, r := c4AMembersHarness(t)
	h.addUser("carol", []string{"k9w:viewer"}, false)
	c4ANoEntropy(t)
	_, err := h.svc.SetGroupMembers(r, sess, AdminGroup, []string{"carol"}, nil)
	c4AErrIs(t, err, ErrUnavailable)
}

func TestC4ASetGroupMembersStopsAtTheFirstFailedWrite(t *testing.T) {
	h, users, sess, r := c4AMembersHarness(t)
	users.failUpdate = errors.New("test: down")
	if _, err := h.svc.SetGroupMembers(r, sess, "k9w:editor", []string{"alice"}, nil); err != error(ErrUnavailable) {
		t.Fatalf("add: %v", err)
	}
	if _, err := h.svc.SetGroupMembers(r, sess, "k9w:editor", nil, []string{"bob"}); err != error(ErrUnavailable) {
		t.Fatalf("remove: %v", err)
	}
	if got := h.actions(); len(got) != 2 || got[0] != "user_groups:failure" {
		t.Fatalf("audit: %v", got)
	}
}

// bob has two groups when checked, but only the one when it is written: the
// last group is never removed.
func TestC4ASetGroupMembersKeepsTheLastGroupOfAnAccountThatChangedMeanwhile(t *testing.T) {
	h, users, sess, r := c4AMembersHarness(t)
	users.beforeUpdate = func() {
		users.beforeUpdate = nil
		h.update("bob", func(u *store.User) { u.Groups = []string{"k9w:viewer"} })
	}
	_, err := h.svc.SetGroupMembers(r, sess, "k9w:viewer", nil, []string{"bob"})
	if err != error(errLastGroup) {
		t.Fatalf("got %v", err)
	}
	if got := h.user("bob").Groups; !slices.Equal(got, []string{"k9w:viewer"}) {
		t.Fatalf("bob: %v", got)
	}
}

func TestC4ASetGroupMembersRefusesAClusterAdminAccountsOutsideItsClusters(t *testing.T) {
	h, _, _, r := c4AMembersHarness(t)
	h.svc.SetRights(func(context.Context) func(string, []string) kube.Rights {
		return func(name string, groups []string) kube.Rights {
			if name == "ca" {
				return kube.Rights{Clusters: []string{"lab"}, Admin: []string{"lab"}}
			}
			return kube.Rights{Clusters: []string{"prod"}}
		}
	})
	ca := c4ASess("ca", "k9w:editor")
	_, err := h.svc.SetGroupMembers(r, ca, "k9w:editor", []string{"alice"}, nil)
	c4AErrIs(t, err, ErrClusterAdminRequired)
	if got := h.actions(); len(got) != 1 || got[0] != "user_groups:denied" {
		t.Fatalf("audit: %v", got)
	}
}

func TestC4ARecordGroupWritesAGroupEventWithoutControlCharacters(t *testing.T) {
	h := newHarness(t, nil)
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	r.RemoteAddr = "192.0.2.10:1"
	h.svc.RecordGroup(r, c4ASess("root", AdminGroup), audit.GroupCreate, "k9w:te\nam\x7f\t-a", nil)
	h.svc.RecordGroup(r, c4ASess("root", AdminGroup), audit.GroupDelete, "k9w:team-a", ErrClusterAdminRequired)
	ev := h.rec.Events()
	if len(ev) != 2 {
		t.Fatalf("%d events", len(ev))
	}
	if ev[0].Action != audit.GroupCreate || ev[0].Name != "k9w:team-a" || ev[0].Outcome != audit.Success || ev[0].User != "root" || ev[0].Resource != "groups" {
		t.Fatalf("event: %+v", ev[0])
	}
	if ev[1].Action != audit.GroupDelete || ev[1].Outcome != audit.Denied {
		t.Fatalf("event: %+v", ev[1])
	}
}
