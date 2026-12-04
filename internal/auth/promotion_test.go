package auth

import (
	"context"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

type promotedBody struct {
	Promoted []PromotedLink `json:"promoted"`
}

// promoteSetup has root (k9w:super-admin) signed in; k9w:editor gives rights on
// the cluster prod, k9w:viewer none.
func promoteSetup(t *testing.T) (*harness, *browser) {
	t.Helper()
	h, b, _ := adminSetup(t)
	h.svc.SetRights(func(context.Context) func(string, []string) kube.Rights {
		return func(_ string, groups []string) kube.Rights {
			if slices.Contains(groups, "k9w:editor") {
				return kube.Rights{Clusters: []string{"prod"}}
			}
			return kube.Rights{}
		}
	})
	return h, b
}

// patchGroups sets the groups of name and answers the promotion links.
func patchGroups(t *testing.T, b *browser, name, groups string) []PromotedLink {
	t.Helper()
	rr := b.patch("/api/admin/users/"+name, `{"groups":[`+groups+`]}`)
	expect(t, rr, http.StatusOK, "")
	var body promotedBody
	decodeBody(t, rr, &body)
	return body.Promoted
}

func tokenOf(t *testing.T, url string) string {
	t.Helper()
	_, token, ok := strings.Cut(url, "#enroll=")
	if !ok {
		t.Fatalf("not a link: %q", url)
	}
	return token
}

func (h *harness) linkWorks(token string) bool {
	return h.browser().post("/api/auth/enroll-link", `{"token":"`+token+`"}`).Code == http.StatusOK
}

// newViewer makes an account the way the console does and answers its link.
func newViewer(t *testing.T, b *browser, name string) string {
	t.Helper()
	rr := b.post("/api/admin/users", `{"username":"`+name+`","groups":["k9w:viewer"]}`)
	expect(t, rr, http.StatusCreated, "")
	var body userBody
	decodeBody(t, rr, &body)
	return tokenOf(t, body.Enroll.URL)
}

func TestPromotionReplacesAPendingLink(t *testing.T) {
	for _, groups := range []string{`"k9w:viewer","k9w:super-admin"`, `"k9w:editor"`} {
		h, b := promoteSetup(t)
		old := newViewer(t, b, "eve")
		got := patchGroups(t, b, "eve", groups)
		if len(got) != 1 || got[0].Username != "eve" || got[0].ExpiresAt.IsZero() {
			t.Fatalf("%s: %+v", groups, got)
		}
		if h.linkWorks(old) || !h.linkWorks(tokenOf(t, got[0].URL)) {
			t.Fatalf("%s: the old link works, or the new one does not", groups)
		}
	}
}

// The password was already chosen with the link, but no second factor: whoever
// holds the link is still signed in half-way.
func TestPromotionEndsAHalfDoneEnrollment(t *testing.T) {
	h, b := promoteSetup(t)
	token := newViewer(t, b, "eve")
	half := h.browser()
	expect(t, half.post("/api/auth/enroll-link", `{"token":"`+token+`","password":"`+testPassword+`"}`), http.StatusOK, "")

	got := patchGroups(t, b, "eve", `"k9w:editor"`)
	if len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	if rr := half.post("/api/auth/totp/enroll", `{}`); rr.Code == http.StatusOK {
		t.Fatalf("the half-done sign-in goes on: %s", rr.Body)
	}
	if rr := h.browser().login("eve", testPassword); rr.Code == http.StatusOK {
		t.Fatal("the password still works")
	}
	if u := h.user("eve"); u.PasswordHash != "" || u.Enroll == nil {
		t.Fatalf("%+v", u)
	}
}

func TestPromotionDropsATemporaryPassword(t *testing.T) {
	h, b := promoteSetup(t)
	h.addUser("tmp", []string{"k9w:viewer"}, true)
	h.update("tmp", func(u *store.User) { u.MustChangePassword = true })
	if got := patchGroups(t, b, "tmp", `"k9w:editor"`); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	if u := h.user("tmp"); u.PasswordHash != "" || u.MustChangePassword || !u.TOTP.Enabled {
		t.Fatalf("%+v", u)
	}
}

// An enrolled account keeps its password and factor; its sessions end. One with
// a reset link pending gets a new link in its place.
func TestPromotionOfAnEnrolledAccount(t *testing.T) {
	h, b := promoteSetup(t)
	secret := h.addUser("amy", []string{"k9w:viewer"}, true)
	amy := h.browser()
	amy.fullLogin("amy", secret)
	before := h.user("amy")
	if got := patchGroups(t, b, "amy", `"k9w:viewer","k9w:super-admin"`); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	if rr, _ := amy.me(); rr.Code != http.StatusUnauthorized {
		t.Fatalf("the session lives: %d", rr.Code)
	}
	if u := h.user("amy"); u.PasswordHash != before.PasswordHash || u.Enroll != nil || u.SessionEpoch <= before.SessionEpoch {
		t.Fatalf("%+v", u)
	}

	h.addUser("bea", []string{"k9w:viewer"}, true)
	rr := b.post("/api/admin/users/bea/reset-password", `{}`)
	expect(t, rr, http.StatusOK, "")
	var body userBody
	decodeBody(t, rr, &body)
	got := patchGroups(t, b, "bea", `"k9w:editor"`)
	if len(got) != 1 || h.linkWorks(tokenOf(t, body.Enroll.URL)) || !h.linkWorks(tokenOf(t, got[0].URL)) {
		t.Fatalf("%+v", got)
	}
}

// A change that gives no new rights leaves the link alone.
func TestNoPromotionKeepsTheLink(t *testing.T) {
	h, b := promoteSetup(t)
	token := newViewer(t, b, "eve")
	if got := patchGroups(t, b, "eve", `"k9w:viewer"`); len(got) != 0 || !h.linkWorks(token) {
		t.Fatalf("%+v", got)
	}
	patchGroups(t, b, "eve", `"k9w:editor"`)
	link := h.user("eve").Enroll.Hash
	// Already holding rights: more of them is no new promotion; k9w:super-admin is.
	if got := patchGroups(t, b, "eve", `"k9w:editor","k9w:viewer"`); len(got) != 0 || h.user("eve").Enroll.Hash != link {
		t.Fatalf("%+v", got)
	}
	if got := patchGroups(t, b, "eve", `"k9w:editor","k9w:super-admin"`); len(got) != 1 || h.user("eve").Enroll.Hash == link {
		t.Fatalf("%+v", got)
	}
}
