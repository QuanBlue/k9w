package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// c4AEnrollLinkUser makes an account that waits for its enrollment link and
// returns the token of the link.
func c4AEnrollLinkUser(t *testing.T, h *harness, name string, groups []string) string {
	t.Helper()
	token, link, err := NewEnrollLink(name, h.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if err := h.users.Create(context.Background(), store.User{Username: name, Groups: groups, Enroll: link, SessionEpoch: 1}); err != nil {
		t.Fatal(err)
	}
	return token
}

func TestC4AEnrollLinkFailsWhenItsSecretCannotBeMade(t *testing.T) {
	c4ANoEntropy(t)
	if _, link, err := NewEnrollLink("bob", time.Now()); !errors.Is(err, errC4ANoEntropy) || link != nil {
		t.Fatalf("got %v %v", link, err)
	}
}

func TestC4AEnrollLinkRefusesWhatItCannotUse(t *testing.T) {
	h, users, _ := c4AHarness(t, nil)
	b := h.browser()
	token := c4AEnrollLinkUser(t, h, "bob", []string{"k9w:viewer"})
	expect(t, b.post("/api/auth/enroll-link", `{`), http.StatusBadRequest, errBadRequest.Code)

	users.failGet = errors.New("test: store down")
	expect(t, b.post("/api/auth/enroll-link", `{"token":"`+token+`"}`), http.StatusServiceUnavailable, ErrUnavailable.Code)
	users.failGet = nil

	h.svc.hashes = newHashQueue(0, time.Second, nil)
	expect(t, b.post("/api/auth/enroll-link", `{"token":"`+token+`","password":"`+testPassword+`"}`), http.StatusServiceUnavailable, ErrBusy.Code)
	if h.user("bob").Enroll == nil {
		t.Fatal("the link was used")
	}
}

func TestC4AEnrollLinkIsLimitedPerAddress(t *testing.T) {
	h := newHarness(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 1, IPEvery: time.Hour} })
	b := h.browser()
	expect(t, b.post("/api/auth/enroll-link", `{"token":"nobody.x"}`), http.StatusForbidden, errInvalidLink.Code)
	expect(t, b.post("/api/auth/enroll-link", `{"token":"nobody.x"}`), http.StatusTooManyRequests, ErrRateLimited.Code)
	if got := h.actions(); len(got) == 0 || got[len(got)-1] != "login_refused:denied" {
		t.Fatalf("audit: %v", got)
	}
}

func TestC4AEnrollLinkUsedWhileAnotherRequestUsesItIsRefused(t *testing.T) {
	for name, tt := range map[string]func(*harness){
		"used":    func(h *harness) { h.update("bob", func(u *store.User) { u.Enroll = nil }) },
		"deleted": func(h *harness) { _ = h.users.Delete(context.Background(), "bob") },
	} {
		h, users, _ := c4AHarness(t, nil)
		token := c4AEnrollLinkUser(t, h, "bob", []string{"k9w:viewer"})
		users.beforeUpdate = func() {
			users.beforeUpdate = nil
			tt(h)
		}
		rr := h.browser().post("/api/auth/enroll-link", `{"token":"`+token+`","password":"`+testPassword+`"}`)
		if rr.Code != http.StatusForbidden || errCode(rr) != errInvalidLink.Code {
			t.Fatalf("%s: %d %s", name, rr.Code, rr.Body)
		}
		if got := h.actions(); got[len(got)-1] != "enroll_link:denied" {
			t.Fatalf("%s: audit %v", name, got)
		}
	}
}

func TestC4AEnrollLinkAnswersAStoreThatFailsTheWrite(t *testing.T) {
	h, users, lg := c4AHarness(t, nil)
	token := c4AEnrollLinkUser(t, h, "bob", []string{"k9w:viewer"})
	users.failUpdate = errors.New("test: store down")
	rr := h.browser().post("/api/auth/enroll-link", `{"token":"`+token+`","password":"`+testPassword+`"}`)
	expect(t, rr, http.StatusServiceUnavailable, ErrUnavailable.Code)
	if got := h.actions(); got[len(got)-1] != "enroll_link:failure" || !strings.Contains(lg.String(), "using an enrollment link") {
		t.Fatalf("audit %v log %s", got, lg.String())
	}
}

func TestC4AEnrollLinkRefusesAGroupOutsideTheAllowlist(t *testing.T) {
	h := newHarness(t, nil)
	token := c4AEnrollLinkUser(t, h, "bob", []string{"k9w:ghost"})
	rr := h.browser().post("/api/auth/enroll-link", `{"token":"`+token+`","password":"`+testPassword+`"}`)
	expect(t, rr, http.StatusForbidden, ErrGroupNotAllowed.Code)
	if got := h.actions(); got[len(got)-1] != "enroll_link:denied" {
		t.Fatalf("audit %v", got)
	}
	// The password was set; only the sign-in stops.
	if u := h.user("bob"); u.Enroll != nil || u.PasswordHash == "" {
		t.Fatalf("bob: %+v", u)
	}
}

func TestC4AEnrollLinkGoesOnToEnrollmentWhenNoFactorIsRequired(t *testing.T) {
	h := newOptionalHarness(t, nil)
	token := c4AEnrollLinkUser(t, h, "bob", []string{"k9w:viewer"})
	rr := h.browser().post("/api/auth/enroll-link", `{"token":"`+token+`","password":"`+testPassword+`"}`)
	var out struct {
		Next string `json:"next"`
	}
	decodeBody(t, rr, &out)
	if rr.Code != http.StatusOK || out.Next != "enroll_totp" {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
}

func TestC4AEnrollLinkAnswersAnIDThatCannotBeMade(t *testing.T) {
	h := newHarness(t, nil)
	token := c4AEnrollLinkUser(t, h, "bob", []string{"k9w:viewer"})
	c4AFailSessionID(t, 0)
	expect(t, h.browser().post("/api/auth/enroll-link", `{"token":"`+token+`","password":"`+testPassword+`"}`), http.StatusInternalServerError, errInternal.Code)
}

func TestC4AGuardReadOfAFreshCopyDoesNotReadTheStore(t *testing.T) {
	b := &c4ACountingBackend{Backend: store.NewMemoryBackend()}
	g := c4AGuard(b, 0, &c4ALog{})
	if err := g.sync(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if err := g.sync(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if b.loads != 1 {
		t.Fatalf("%d reads, want 1", b.loads)
	}
}

type c4ACountingBackend struct {
	store.Backend
	loads int
}

func (b *c4ACountingBackend) Load(ctx context.Context) (store.Snapshot, error) {
	b.loads++
	return b.Backend.Load(ctx)
}
