package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestSetGroupMembersProtectsLastSuperAdmin(t *testing.T) {
	h, users, _ := c4AHarness(t, nil)
	h.addUser("admin1", []string{AdminGroup}, true)
	h.addUser("admin2", []string{AdminGroup}, true)
	h.addUser("disabled-admin", []string{AdminGroup}, true)
	h.update("disabled-admin", func(u *store.User) { u.Disabled = true })

	sess := c4ASess("root", AdminGroup)
	r := c4AReq("POST", "", Scope{Super: true})

	// 1. Batch replacing the built-in role of ALL enabled super-admins must refuse before changing either.
	e1, e2 := h.user("admin1").SessionEpoch, h.user("admin2").SessionEpoch
	_, err := h.svc.SetGroupMembers(r, sess, "k9w:viewer", []string{"admin1", "admin2"}, nil)
	c4AErrIs(t, err, errLastAdmin)
	if !slices.Equal(h.user("admin1").Groups, []string{AdminGroup}) || h.user("admin1").SessionEpoch != e1 {
		t.Fatalf("admin1 changed on refused batch: %+v", h.user("admin1"))
	}
	if !slices.Equal(h.user("admin2").Groups, []string{AdminGroup}) || h.user("admin2").SessionEpoch != e2 {
		t.Fatalf("admin2 changed on refused batch: %+v", h.user("admin2"))
	}

	// 2. Store List failure during pre-check fails closed without modifying admin1.
	users.failList = errors.New("store list down")
	_, err = h.svc.SetGroupMembers(r, sess, "k9w:viewer", []string{"admin1"}, nil)
	c4AErrIs(t, err, ErrUnavailable)
	if !slices.Equal(h.user("admin1").Groups, []string{AdminGroup}) {
		t.Fatalf("admin1 changed when list failed: %+v", h.user("admin1"))
	}
	users.failList = nil

	// 3. Concurrent demotion of the other super-admin right before Update is caught inside Update.
	users.beforeUpdate = func() {
		users.beforeUpdate = nil
		h.update("admin2", func(u *store.User) { u.Groups = []string{"k9w:viewer"} })
	}
	_, err = h.svc.SetGroupMembers(r, sess, "k9w:viewer", []string{"admin1"}, nil)
	c4AErrIs(t, err, errLastAdmin)
	if !slices.Equal(h.user("admin1").Groups, []string{AdminGroup}) || h.user("admin1").SessionEpoch != e1 {
		t.Fatalf("admin1 demoted during concurrent race: %+v", h.user("admin1"))
	}

	// Restore admin2 so we can test list error inside Update.
	h.update("admin2", func(u *store.User) { u.Groups = []string{AdminGroup} })
	users.beforeUpdate = func() {
		users.beforeUpdate = nil
		users.failList = errors.New("list down during update")
	}
	_, err = h.svc.SetGroupMembers(r, sess, "k9w:viewer", []string{"admin1"}, nil)
	c4AErrIs(t, err, ErrUnavailable)
	users.failList = nil
	if !slices.Equal(h.user("admin1").Groups, []string{AdminGroup}) || h.user("admin1").SessionEpoch != e1 {
		t.Fatalf("admin1 demoted on inner list failure: %+v", h.user("admin1"))
	}

	// 4. With only one enabled super-admin left (disabled-admin does not count), both role replacement
	//    and direct removal from AdminGroup are refused and audited.
	h.update("admin2", func(u *store.User) { u.Groups = []string{"k9w:viewer"} })
	_, err = h.svc.SetGroupMembers(r, sess, "k9w:editor", []string{"admin1"}, nil)
	c4AErrIs(t, err, errLastAdmin)
	h.update("admin1", func(u *store.User) { u.Groups = []string{AdminGroup, "k9w:viewer"} })
	_, err = h.svc.SetGroupMembers(r, sess, AdminGroup, nil, []string{"admin1"})
	c4AErrIs(t, err, errLastAdmin)
	if !slices.Contains(h.user("admin1").Groups, AdminGroup) {
		t.Fatalf("last enabled super-admin lost AdminGroup: %+v", h.user("admin1"))
	}
}

func TestSetGroupMembersBlocksClusterAdminAndPreservesCustomRolesAndEndsSessions(t *testing.T) {
	h, _, _ := c4AHarness(t, func(o *Options) {
		o.AllowedGroups = []string{"k9w:viewer", "k9w:editor", AdminGroup, "team:ops", "k9w:ops"}
	})
	h.addUser("root", []string{AdminGroup}, true)
	h.addUser("admin2", []string{AdminGroup, "team:ops", "k9w:ops"}, true)
	h.addUser("lab-user", []string{"k9w:viewer", "team:ops"}, true)

	h.svc.SetRights(func(context.Context) func(string, []string) kube.Rights {
		return func(name string, _ []string) kube.Rights {
			if name == "ca" {
				return kube.Rights{Clusters: []string{"lab"}, Admin: []string{"lab"}}
			}
			return kube.Rights{Clusters: []string{"lab"}}
		}
	})

	// 1. Cluster admin cannot demote a super-admin OR change groups of a user in its own cluster.
	ca := c4ASess("ca", "k9w:editor")
	rCA := c4AReq("POST", "", Scope{Clusters: []string{"lab"}})
	_, err := h.svc.SetGroupMembers(rCA, ca, "k9w:viewer", []string{"admin2"}, nil)
	c4AErrIs(t, err, ErrClusterAdminRequired)
	_, err = h.svc.SetGroupMembers(rCA, ca, "k9w:editor", []string{"lab-user"}, nil)
	c4AErrIs(t, err, ErrClusterAdminRequired)
	if !slices.Contains(h.user("admin2").Groups, AdminGroup) {
		t.Fatalf("cluster admin changed super-admin: %v", h.user("admin2").Groups)
	}
	if got := h.actions(); !slices.Equal(got, []string{"user_groups:denied", "user_groups:denied"}) {
		t.Fatalf("cluster admin audit = %v", got)
	}

	// 2. Adding a custom group (outside built-in set) preserves existing built-in and custom groups.
	rootSess := c4ASess("root", AdminGroup)
	rSuper := c4AReq("POST", "", Scope{Super: true})
	if _, err := h.svc.SetGroupMembers(rSuper, rootSess, "k9w:ops", []string{"lab-user"}, nil); err != nil {
		t.Fatalf("add custom group: %v", err)
	}
	if got := h.user("lab-user").Groups; !slices.Equal(got, []string{"k9w:ops", "k9w:viewer", "team:ops"}) {
		t.Fatalf("custom group replaced built-in role: %v", got)
	}

	// 3. Replacing a built-in role (k9w:super-admin -> k9w:viewer) keeps custom groups (including
	//    k9w:ops), audits user_groups:success, and immediately ends the user's active session cookie.
	u2 := h.user("admin2")
	p2 := c4APayload(h, "admin2", stageFull)
	if _, err := h.svc.Authenticate(c4ACookieReq(h.svc, http.MethodGet, "", p2)); err != nil {
		t.Fatalf("expected active session before role replacement, got %v", err)
	}

	if _, err := h.svc.SetGroupMembers(rSuper, rootSess, "k9w:viewer", []string{"admin2"}, nil); err != nil {
		t.Fatalf("replace built-in role: %v", err)
	}
	after := h.user("admin2")
	if !slices.Equal(after.Groups, []string{"k9w:ops", "k9w:viewer", "team:ops"}) {
		t.Fatalf("admin2 groups = %v, want [k9w:ops k9w:viewer team:ops]", after.Groups)
	}
	if after.SessionEpoch != u2.SessionEpoch+1 {
		t.Fatalf("admin2 epoch = %d, want %d", after.SessionEpoch, u2.SessionEpoch+1)
	}
	if _, err := h.svc.Authenticate(c4ACookieReq(h.svc, http.MethodGet, "", p2)); err == nil {
		t.Fatal("active session survived built-in role replacement")
	}
	evs := h.rec.Events()
	lastEv := evs[len(evs)-1]
	if lastEv.Action != audit.UserGroups || lastEv.Name != "admin2" || lastEv.Outcome != audit.Success {
		t.Fatalf("unexpected audit event: %+v", lastEv)
	}
}
