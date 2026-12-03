package auth

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// sessionOf is the session of the browser's current cookie, as a WebSocket
// keeps it.
func sessionOf(t *testing.T, b *browser) Session {
	t.Helper()
	r, _ := http.NewRequest(http.MethodGet, testOrigin+"/", nil)
	name, _ := b.h.svc.Cookie()
	r.AddCookie(&http.Cookie{Name: name, Value: b.cookie})
	sess, err := b.h.svc.Authenticate(r)
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

// stepUpAgain steps up with a fresh code and takes the new CSRF token.
func stepUpAgain(t *testing.T, b *browser, secret string) {
	t.Helper()
	b.h.clock.Advance(time.Minute)
	if rr := b.post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, b.h.clock.Now())+`"}`); rr.Code != http.StatusOK {
		t.Fatalf("step-up: %d %s", rr.Code, rr.Body)
	}
	b.me()
}

func TestCheckOpenSurvivesStepUp(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	ctx := context.Background()
	b := h.browser()
	b.fullLogin("alice", secret)
	first := sessionOf(t, b)
	stepUpAgain(t, b, secret)
	second := sessionOf(t, b)
	stepUpAgain(t, b, secret)

	for name, s := range map[string]Session{"first": first, "second": second} {
		if _, err := h.svc.Revalidate(ctx, s); err != ErrUnauthenticated {
			t.Fatalf("%s: a replaced session must not start anything: %v", name, err)
		}
		if err := h.svc.CheckStepUp(s); err != ErrUnauthenticated {
			t.Fatalf("%s: step-up of a replaced session: %v", name, err)
		}
		if err := h.svc.CheckOpen(ctx, s); err != nil {
			t.Fatalf("%s: what is open must survive: %v", name, err)
		}
	}
	if n := h.svc.ActiveSessions(); n != 1 {
		t.Fatalf("active sessions %d, want 1: the login entry is not a session", n)
	}
	// It follows the activity of the login, past the idle timeout and past the
	// time the replaced IDs are remembered.
	for range 3 {
		h.clock.Advance(20 * time.Minute)
		if rr, _ := b.me(); rr.Code != http.StatusOK {
			t.Fatal("me failed")
		}
		if err := h.svc.CheckOpen(ctx, first); err != nil {
			t.Fatalf("after activity: %v", err)
		}
	}
	h.clock.Advance(31 * time.Minute)
	if err := h.svc.CheckOpen(ctx, first); err == nil {
		t.Fatal("an idle login must end what is open")
	}
}

func TestCheckOpenEnds(t *testing.T) {
	ctx := context.Background()
	for name, end := range map[string]func(t *testing.T, h *harness, b *browser){
		"logout of the session that replaced it": func(t *testing.T, h *harness, b *browser) {
			if rr := b.post("/api/auth/logout", "{}"); rr.Code != http.StatusOK {
				t.Fatalf("logout: %d %s", rr.Code, rr.Body)
			}
		},
		"logout everywhere": func(t *testing.T, h *harness, b *browser) {
			if rr := b.post("/api/auth/logout-all", "{}"); rr.Code != http.StatusOK {
				t.Fatalf("logout-all: %d %s", rr.Code, rr.Body)
			}
		},
		"disabled account": func(t *testing.T, h *harness, b *browser) {
			if _, err := h.users.Update(ctx, "alice", func(u *store.User) error { u.Disabled = true; return nil }); err != nil {
				t.Fatal(err)
			}
			h.clock.Advance(time.Minute)
		},
		"absolute timeout": func(t *testing.T, h *harness, b *browser) { h.clock.Advance(13 * time.Hour) },
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, nil)
			secret := h.addUser("alice", []string{"k9w:viewer"}, true)
			b := h.browser()
			b.fullLogin("alice", secret)
			old := sessionOf(t, b)
			stepUpAgain(t, b, secret)
			if err := h.svc.CheckOpen(ctx, old); err != nil {
				t.Fatal(err)
			}
			end(t, h, b)
			if err := h.svc.CheckOpen(ctx, old); err == nil {
				t.Fatal("still open")
			}
		})
	}

	// Without a step-up, CheckOpen is Revalidate.
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	sess := sessionOf(t, b)
	if err := h.svc.CheckOpen(ctx, sess); err != nil {
		t.Fatal(err)
	}
	b.post("/api/auth/logout", "{}")
	if err := h.svc.CheckOpen(ctx, sess); err != ErrUnauthenticated {
		t.Fatalf("after logout: %v", err)
	}
	if err := h.svc.CheckOpen(ctx, Session{}); err != ErrUnauthenticated {
		t.Fatalf("zero session: %v", err)
	}
}

func TestSharedCheckOpen(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	ctx := context.Background()
	b := r.a.browser()
	b.fullLogin("alice", secret)
	old := sessionOf(t, b.on(r.b))
	stepUpAgain(t, b.on(r.a), secret)
	r.a.clock.Advance(revocationFresh)
	if _, err := r.b.svc.Revalidate(ctx, old); err == nil {
		t.Fatal("the other replica accepts the replaced session for something new")
	}
	if err := r.b.svc.CheckOpen(ctx, old); err != nil {
		t.Fatalf("open on the other replica after the step-up: %v", err)
	}
	if rr := b.on(r.a).post("/api/auth/logout", "{}"); rr.Code != http.StatusOK {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body)
	}
	r.a.clock.Advance(revocationFresh)
	if err := r.b.svc.CheckOpen(ctx, old); err == nil {
		t.Fatal("still open on the other replica after the logout")
	}
}

func TestLoginRefIsAReference(t *testing.T) {
	ref := loginRef(payload{SID: "s", LID: "l"})
	if !strings.HasPrefix(ref, loginRefPrefix) || store.SessionRef(ref) != ref {
		t.Fatalf("login reference %q must be kept as it is", ref)
	}
}
