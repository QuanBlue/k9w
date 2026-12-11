package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestAccountStateAndRefusals(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, nil)
	h.addUser("alice", []string{"k9w:viewer"}, true)
	h.addUser("passkeyonly", nil, false)

	acct, err := h.svc.Account(ctx, "alice")
	if err != nil {
		t.Fatalf("Account(alice): %v", err)
	}
	if acct.Username != "alice" || acct.ID == "" || !acct.TOTPEnabled || acct.TOTPFingerprint == "" {
		t.Fatalf("unexpected AccountState: %+v", acct)
	}
	id := acct.Identity()
	if id.Username != "alice" || !slices.Equal(id.Groups, []string{"k9w:viewer"}) {
		t.Fatalf("unexpected Identity: %+v", id)
	}
	// Mutating Identity().Groups must not mutate AccountState.Groups.
	id.Groups[0] = "changed"
	if acct.Groups[0] != "k9w:viewer" {
		t.Fatal("Identity mutated AccountState.Groups")
	}

	// Account without TOTP or groups still succeeds in Account() with empty groups and no fingerprint.
	if _, err := h.users.Update(ctx, "passkeyonly", func(u *store.User) error {
		u.Groups = nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	pk, err := h.svc.Account(ctx, "passkeyonly")
	if err != nil {
		t.Fatalf("Account(passkeyonly): %v", err)
	}
	if pk.TOTPEnabled || pk.TOTPFingerprint != "" || pk.Groups == nil || len(pk.Groups) != 0 {
		t.Fatalf("unexpected passkeyonly state: %+v", pk)
	}

	// Missing account.
	if _, err := h.svc.Account(ctx, "nobody"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("Account(nobody): %v", err)
	}

	// Disabled account refused immediately (no cache lag).
	if _, err := h.users.Update(ctx, "alice", func(u *store.User) error {
		u.Disabled = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Account(ctx, "alice"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("disabled account: %v", err)
	}

	// MustChangePassword refused.
	if _, err := h.users.Update(ctx, "alice", func(u *store.User) error {
		u.Disabled = false
		u.MustChangePassword = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Account(ctx, "alice"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("MustChangePassword account: %v", err)
	}

	// Waiting for enrollment link (empty PasswordHash) refused.
	if _, err := h.users.Update(ctx, "alice", func(u *store.User) error {
		u.MustChangePassword = false
		u.PasswordHash = ""
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Account(ctx, "alice"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("empty PasswordHash account: %v", err)
	}

	// Group outside allowlist refused.
	hash, _ := HashPassword(testPassword, testParams)
	if _, err := h.users.Update(ctx, "alice", func(u *store.User) error {
		u.PasswordHash = hash
		u.Groups = []string{"not-allowed"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.Account(ctx, "alice"); !errors.Is(err, ErrGroupNotAllowed) {
		t.Fatalf("disallowed group: %v", err)
	}

	// Backend read error -> ErrUnavailable.
	badStore := &errUsers{err: errors.New("boom")}
	hErr := newHarness(t, func(o *Options) { o.Users = badStore })
	if _, err := hErr.svc.Account(ctx, "alice"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("store error: %v", err)
	}
}

func TestVerifyTOTPForUserSharedReplayAndNoSignInLock(t *testing.T) {
	ctx := t.Context()
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	h.addUser("nototp", []string{"k9w:viewer"}, false)

	// Valid TOTP succeeds and updates LastStep.
	code := totpCode(t, secret, h.clock.Now())
	acct, err := h.svc.VerifyTOTPForUser(ctx, "alice", code)
	if err != nil {
		t.Fatalf("VerifyTOTPForUser valid: %v", err)
	}
	if acct.Username != "alice" || !acct.TOTPEnabled || acct.TOTPFingerprint == "" {
		t.Fatalf("unexpected acct: %+v", acct)
	}

	// Replaying the same code fails both via VerifyTOTPForUser AND via web /api/auth/totp.
	if _, err := h.svc.VerifyTOTPForUser(ctx, "alice", code); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("replay VerifyTOTPForUser: %v", err)
	}
	br := h.browser()
	ok(t, br.login("alice", testPassword))
	expect(t, br.post("/api/auth/totp", `{"code":"`+code+`"}`), http.StatusUnauthorized, "invalid_credentials")

	// Conversely, a code used for web login cannot be replayed in VerifyTOTPForUser.
	h.clock.Advance(time.Minute)
	webCode := totpCode(t, secret, h.clock.Now())
	ok(t, br.post("/api/auth/totp", `{"code":"`+webCode+`"}`))
	if _, err := h.svc.VerifyTOTPForUser(ctx, "alice", webCode); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("replay web code in VerifyTOTPForUser: %v", err)
	}

	// Concurrent VerifyTOTPForUser calls with the same code: exactly one succeeds.
	h.clock.Advance(time.Minute)
	concCode := totpCode(t, secret, h.clock.Now())
	var wins atomic.Int32
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if _, err := h.svc.VerifyTOTPForUser(ctx, "alice", concCode); err == nil {
				wins.Add(1)
			}
		}()
	}
	close(start)
	wg.Wait()
	if wins.Load() != 1 {
		t.Fatalf("concurrent wins = %d, want 1", wins.Load())
	}

	// Many wrong codes in VerifyTOTPForUser MUST NOT lock web sign-in.
	for range 25 {
		if _, err := h.svc.VerifyTOTPForUser(ctx, "alice", "000000"); !errors.Is(err, ErrInvalidCredentials) {
			t.Fatalf("wrong code err: %v", err)
		}
	}
	h.clock.Advance(time.Minute)
	freshBr := h.browser()
	freshBr.fullLogin("alice", secret)

	// Missing user, no TOTP, corrupt TOTP secret, disabled, MustChangePassword, disallowed group, store error.
	if _, err := h.svc.VerifyTOTPForUser(ctx, "nobody", "123456"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("missing user: %v", err)
	}
	if _, err := h.svc.VerifyTOTPForUser(ctx, "nototp", "123456"); !errors.Is(err, ErrTOTPNotEnrolled) {
		t.Fatalf("nototp: %v", err)
	}
	if _, err := h.users.Update(ctx, "alice", func(u *store.User) error {
		u.TOTP.SecretEnc = "v1:not-valid-base64!!!"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.VerifyTOTPForUser(ctx, "alice", "123456"); !errors.Is(err, ErrInvalidCredentials) {
		t.Fatalf("corrupt TOTP secret: %v", err)
	}
	if _, err := h.users.Update(ctx, "alice", func(u *store.User) error {
		u.Disabled = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.VerifyTOTPForUser(ctx, "alice", "123456"); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("disabled: %v", err)
	}
	if _, err := h.users.Update(ctx, "alice", func(u *store.User) error {
		u.Disabled = false
		u.Groups = []string{"bad-group"}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := h.svc.VerifyTOTPForUser(ctx, "alice", "123456"); !errors.Is(err, ErrGroupNotAllowed) {
		t.Fatalf("bad group: %v", err)
	}

	// Store update error maps via storeError.
	hErr := newHarness(t, func(o *Options) { o.Users = &errUsers{err: errors.New("write failed")} })
	if _, err := hErr.svc.VerifyTOTPForUser(ctx, "alice", "123456"); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("store update err: %v", err)
	}
}

func TestCheckRequestOrigin(t *testing.T) {
	h := newHarness(t, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/auth/telegram-secret", nil)
	if err := h.svc.CheckRequestOrigin(req); !errors.Is(err, ErrOrigin) {
		t.Fatalf("missing origin: %v", err)
	}
	req.Header.Set("Origin", "https://evil.example")
	if err := h.svc.CheckRequestOrigin(req); !errors.Is(err, ErrOrigin) {
		t.Fatalf("wrong origin: %v", err)
	}
	req.Header.Set("Origin", testOrigin)
	if err := h.svc.CheckRequestOrigin(req); err != nil {
		t.Fatalf("matching origin: %v", err)
	}
}

type errUsers struct {
	store.Users
	err error
}

func (e *errUsers) Get(context.Context, string) (store.User, error) {
	return store.User{}, e.err
}

func (e *errUsers) Update(context.Context, string, func(*store.User) error) (store.User, error) {
	return store.User{}, e.err
}
