package auth

import (
	"context"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// revokeAllSessions logs every known session out, as a sign-out elsewhere does.
func revokeAllSessions(h *harness) {
	t := h.svc.table
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, e := range t.m {
		e.revoked = true
	}
}

// steppedUp is ann signed in with a fresh step-up, with a TOTP secret and,
// with passkey, a passkey that would remain after TOTP is removed.
func steppedUp(t *testing.T, passkey bool) (*harness, *browser, *c4BUsers, string) {
	t.Helper()
	h := newHarness(t, nil)
	secret := h.addUser("ann", viewer, true)
	if passkey {
		h.addPasskey("ann", newSoftKey(t), "key")
	}
	b := h.browser()
	b.fullLogin("ann", secret)
	return h, b, h.c4BWrap(), secret
}

// onceUpdate runs fn before the first Update of ann only.
func onceUpdate(u *c4BUsers, fn func() error) {
	done := false
	u.onUpdate = func(string) error {
		if done {
			return nil
		}
		done = true
		return fn()
	}
}

func lastAudit(t *testing.T, h *harness, a audit.Action, o audit.Outcome) audit.Event {
	t.Helper()
	ev := h.rec.Events()
	for i := len(ev) - 1; i >= 0; i-- {
		if ev[i].Action == a {
			if ev[i].Outcome != o {
				t.Fatalf("audit %s: %s %q, want %s", a, ev[i].Outcome, ev[i].Detail, o)
			}
			return ev[i]
		}
	}
	t.Fatalf("no audit of %s", a)
	return audit.Event{}
}

func TestPendingTOTPRefusesBadInput(t *testing.T) {
	key := make([]byte, store.KeySize)
	if _, err := sealPendingTOTP(key[:8], totpPending{}); err == nil {
		t.Fatal("sealed with a short key")
	}
	good := totpPending{V: totpPendingVersion, Secret: "S", User: "u", LoginRef: "r"}
	sealed, err := sealPendingTOTP(key, good)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := openPendingTOTP(key, sealed); err != nil || got != good {
		t.Fatalf("round trip: %+v %v", got, err)
	}
	noSecret, err := sealPendingTOTP(key, totpPending{V: totpPendingVersion, User: "u", LoginRef: "r"})
	if err != nil {
		t.Fatal(err)
	}
	for name, tok := range map[string]string{
		"empty": "", "no version prefix": "xx", "not base64": totpPendingPrefix + "!!",
		"not sealed": totpPendingPrefix + "AAAA", "incomplete": noSecret,
	} {
		if _, err := openPendingTOTP(key, tok); !errors.Is(err, errBadPending) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := openPendingTOTP(key[:8], sealed); !errors.Is(err, errBadPending) {
		t.Errorf("short key: %v", err)
	}
	if got := factorDetail("step=added", ""); got != "step=added" {
		t.Errorf("factorDetail = %q", got)
	}
}

func TestTOTPChangeBeginFaults(t *testing.T) {
	t.Run("the account cannot be read", func(t *testing.T) {
		_, b, u, _ := steppedUp(t, false)
		n := 0
		u.onGet = func(string) error {
			if n++; n > 0 {
				return errors.New("store down")
			}
			return nil
		}
		if rr := b.post(pathTOTPChangeBegin, `{}`); rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
	})
	t.Run("an account whose factors are gone must enroll", func(t *testing.T) {
		_, b, u, _ := steppedUp(t, false)
		u.read = func(x *store.User) { x.TOTP = store.TOTP{} }
		expect(t, b.post(pathTOTPChangeBegin, `{}`), ErrEnrollRequired.Status, ErrEnrollRequired.Code)
	})
	t.Run("no randomness for the secret", func(t *testing.T) {
		_, b, _, _ := steppedUp(t, false)
		c4ASet(t, &newTOTPKeyFn, func(string, string) (string, string, error) { return "", "", errC4ANoEntropy })
		expect(t, b.post(pathTOTPChangeBegin, `{}`), http.StatusInternalServerError, errInternal.Code)
	})
	t.Run("the key cannot seal", func(t *testing.T) {
		h, b, _, _ := steppedUp(t, false)
		h.svc.keys.TOTP = h.svc.keys.TOTP[:8]
		expect(t, b.post(pathTOTPChangeBegin, `{}`), http.StatusInternalServerError, errInternal.Code)
	})
}

func TestTOTPChangeFinishFaults(t *testing.T) {
	// begin gives the body that would replace ann's TOTP.
	begin := func(t *testing.T) (*harness, *browser, *c4BUsers, string) {
		t.Helper()
		h, b, u, _ := steppedUp(t, false)
		out := beginTOTPChange(t, b)
		return h, b, u, finishBody(out.Pending, totpCode(t, out.Secret, h.clock.Now()))
	}
	t.Run("no pending token", func(t *testing.T) {
		_, b, _, _ := steppedUp(t, false)
		expect(t, b.post(pathTOTPChangeFinish, `{"pending":"","code":"123456"}`), 400, "bad_request")
	})
	t.Run("no session ID to rotate to", func(t *testing.T) {
		_, b, _, body := begin(t)
		c4ASet(t, &handlerSessionID, func() (string, error) { return "", errC4ANoEntropy })
		expect(t, b.post(pathTOTPChangeFinish, body), 500, errInternal.Code)
	})
	t.Run("the account was disabled meanwhile", func(t *testing.T) {
		h, b, u, body := begin(t)
		onceUpdate(u, func() error { h.update("ann", func(x *store.User) { x.Disabled = true }); return nil })
		expect(t, b.post(pathTOTPChangeFinish, body), 401, "unauthenticated")
		if b.cookie != "" {
			t.Fatal("the cookie was kept")
		}
		if e := lastAudit(t, h, audit.TOTPEnroll, audit.Denied); e.Detail != "step=replaced reason=account_changed" {
			t.Fatalf("detail %q", e.Detail)
		}
	})
	t.Run("the second factor was reset meanwhile", func(t *testing.T) {
		h, b, u, body := begin(t)
		onceUpdate(u, func() error { h.update("ann", func(x *store.User) { x.TOTP = store.TOTP{} }); return nil })
		expect(t, b.post(pathTOTPChangeFinish, body), ErrEnrollRequired.Status, ErrEnrollRequired.Code)
	})
	t.Run("the secret cannot be sealed", func(t *testing.T) {
		h, b, u, body := begin(t)
		old := h.user("ann").TOTP
		onceUpdate(u, func() error { h.svc.keys.TOTP = h.svc.keys.TOTP[:8]; return nil })
		if rr := b.post(pathTOTPChangeFinish, body); rr.Code < 500 {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
		if h.user("ann").TOTP != old {
			t.Fatal("TOTP changed")
		}
		lastAudit(t, h, audit.TOTPEnroll, audit.Failure)
	})
	t.Run("signed out meanwhile", func(t *testing.T) {
		h, b, u, body := begin(t)
		onceUpdate(u, func() error { revokeAllSessions(h); return nil })
		expect(t, b.post(pathTOTPChangeFinish, body), 401, "unauthenticated")
		if e := lastAudit(t, h, audit.TOTPEnroll, audit.Denied); e.Detail != "step=replaced reason=session_replaced" {
			t.Fatalf("detail %q", e.Detail)
		}
	})
	t.Run("the write fails after the session was spent", func(t *testing.T) {
		h, b, u, body := begin(t)
		u.afterUpdate = func(string) error { return errors.New("store down") }
		old := b.cookie
		if rr := b.post(pathTOTPChangeFinish, body); rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
		if b.cookie == "" || b.cookie == old {
			t.Fatal("no new cookie for the spent session")
		}
		lastAudit(t, h, audit.TOTPEnroll, audit.Failure)
	})
	t.Run("the write and the new cookie fail", func(t *testing.T) {
		_, b, u, body := begin(t)
		u.afterUpdate = func(string) error { return errors.New("store down") }
		c4AFailCookie(t)
		expect(t, b.post(pathTOTPChangeFinish, body), 500, errInternal.Code)
	})
	t.Run("the cookie fails after the change", func(t *testing.T) {
		_, b, _, body := begin(t)
		c4AFailCookie(t)
		expect(t, b.post(pathTOTPChangeFinish, body), 500, errInternal.Code)
	})
}

func TestTOTPRemoveFaults(t *testing.T) {
	t.Run("no session ID to rotate to", func(t *testing.T) {
		_, b, _, _ := steppedUp(t, true)
		c4ASet(t, &handlerSessionID, func() (string, error) { return "", errC4ANoEntropy })
		expect(t, b.post(pathTOTPRemove, `{}`), 500, errInternal.Code)
	})
	t.Run("the account was disabled meanwhile", func(t *testing.T) {
		h, b, u, _ := steppedUp(t, true)
		onceUpdate(u, func() error { h.update("ann", func(x *store.User) { x.Disabled = true }); return nil })
		expect(t, b.post(pathTOTPRemove, `{}`), 401, "unauthenticated")
		if e := lastAudit(t, h, audit.TOTPEnroll, audit.Denied); e.Detail != "step=removed reason=account_changed" {
			t.Fatalf("detail %q", e.Detail)
		}
	})
	t.Run("signed out meanwhile", func(t *testing.T) {
		h, b, u, _ := steppedUp(t, true)
		onceUpdate(u, func() error { revokeAllSessions(h); return nil })
		expect(t, b.post(pathTOTPRemove, `{}`), 401, "unauthenticated")
		if !h.user("ann").TOTP.Enabled {
			t.Fatal("TOTP was removed")
		}
	})
	t.Run("the write fails after the session was spent", func(t *testing.T) {
		_, b, u, _ := steppedUp(t, true)
		u.afterUpdate = func(string) error { return errors.New("store down") }
		old := b.cookie
		if rr := b.post(pathTOTPRemove, `{}`); rr.Code != http.StatusServiceUnavailable {
			t.Fatalf("got %d %s", rr.Code, rr.Body)
		}
		if b.cookie == "" || b.cookie == old {
			t.Fatal("no new cookie for the spent session")
		}
	})
	t.Run("the write and the new cookie fail", func(t *testing.T) {
		_, b, u, _ := steppedUp(t, true)
		u.afterUpdate = func(string) error { return errors.New("store down") }
		c4AFailCookie(t)
		expect(t, b.post(pathTOTPRemove, `{}`), 500, errInternal.Code)
	})
	t.Run("the cookie fails after the removal", func(t *testing.T) {
		_, b, _, _ := steppedUp(t, true)
		c4AFailCookie(t)
		expect(t, b.post(pathTOTPRemove, `{}`), 500, errInternal.Code)
	})
}

func TestRecoveryCodeRenewalFaults(t *testing.T) {
	t.Run("no randomness", func(t *testing.T) {
		_, b, _, _ := steppedUp(t, false)
		c4ASet(t, &newRecoveryCodesFn, func(string) ([]string, []string, error) { return nil, nil, errC4ANoEntropy })
		expect(t, b.post(pathRecoveryCodes, `{}`), 500, errInternal.Code)
	})
	t.Run("the account was disabled meanwhile", func(t *testing.T) {
		h, b, u, _ := steppedUp(t, false)
		onceUpdate(u, func() error { h.update("ann", func(x *store.User) { x.Disabled = true }); return nil })
		expect(t, b.post(pathRecoveryCodes, `{}`), 401, "unauthenticated")
		lastAudit(t, h, audit.RecoveryCodesRenew, audit.Denied)
	})
}

func TestAccountIDAndCreationTime(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, nil)
	h.addUser("ann", viewer, false)
	h.update("ann", func(u *store.User) { u.Disabled = true })
	// A disabled account still resolves: security notices need its ID.
	if id, err := h.svc.AccountID(ctx, "ann"); err != nil || id != h.user("ann").ID {
		t.Fatalf("AccountID: %q %v", id, err)
	}
	if at, err := h.svc.AccountCreated(ctx, "ann"); err != nil || !at.Equal(h.user("ann").CreatedAbout()) {
		t.Fatalf("AccountCreated: %v %v", at, err)
	}
	if _, err := h.svc.AccountID(ctx, "nobody"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("AccountID(nobody): %v", err)
	}
	if at, err := h.svc.AccountCreated(ctx, "nobody"); !errors.Is(err, ErrUnauthenticated) || !at.IsZero() {
		t.Fatalf("AccountCreated(nobody): %v %v", at, err)
	}
	h.svc.users = &errUsers{Users: h.svc.users, err: errors.New("store down")}
	if _, err := h.svc.AccountID(ctx, "ann"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("AccountID on a broken store: %v", err)
	}
	h.clock.Advance(time.Hour) // past the cache of the account read above
	var api *Error
	if _, err := h.svc.AccountCreated(ctx, "ann"); !errors.As(err, &api) || api.Status != http.StatusServiceUnavailable {
		t.Fatalf("AccountCreated on a broken store: %v", err)
	}
}

func TestSmallDefaults(t *testing.T) {
	g := newLoginGuard(store.NewMemoryBackend(), RateLimits{}, make([]byte, 32), 0, time.Now, nil)
	if g.gap != defaultLoginGap {
		t.Fatalf("gap %v", g.gap)
	}
	const ua = "Mozilla/5.0 (X11; Linux x86_64) Gecko/20100101 Firefox/128.0"
	if got := AgentName(ua); got != agentName(ua) || got != "Firefox on Linux" {
		t.Fatalf("AgentName = %q", got)
	}
	a, err := parseUserArgs([]string{"add", "ann", "--temporary=false"})
	if err != nil || a.temporary {
		t.Fatalf("--temporary=false: %+v %v", a, err)
	}
}

func TestAccountReadEndsWithItsRequest(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("ann", viewer, false)
	release := make(chan struct{})
	defer close(release)
	u := h.c4BWrap()
	u.onGet = func(string) error { <-release; return nil }
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := h.svc.cachedUser(ctx, "ann", h.clock.Now()); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}
