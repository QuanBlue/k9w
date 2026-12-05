package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

var errC4BBoom = errors.New("test: boom")

// c4BUsers lets a test see, fail or interfere with the calls a Service makes to
// its user store.
type c4BUsers struct {
	store.Users
	onGet    func(name string) error
	onList   func() error
	onUpdate func(name string) error
	// read changes what Get returns, afterUpdate runs once an Update went through
	// and may fail it.
	read        func(*store.User)
	afterUpdate func(name string) error
}

func (u *c4BUsers) Get(ctx context.Context, name string) (store.User, error) {
	if u.onGet != nil {
		if err := u.onGet(name); err != nil {
			return store.User{}, err
		}
	}
	got, err := u.Users.Get(ctx, name)
	if err == nil && u.read != nil {
		u.read(&got)
	}
	return got, err
}

func (u *c4BUsers) List(ctx context.Context) ([]store.User, error) {
	if u.onList != nil {
		if err := u.onList(); err != nil {
			return nil, err
		}
	}
	return u.Users.List(ctx)
}

func (u *c4BUsers) Update(ctx context.Context, name string, fn func(*store.User) error) (store.User, error) {
	if u.onUpdate != nil {
		if err := u.onUpdate(name); err != nil {
			return store.User{}, err
		}
	}
	got, err := u.Users.Update(ctx, name, fn)
	if err == nil && u.afterUpdate != nil {
		err = u.afterUpdate(name)
	}
	return got, err
}

// c4BWrap puts a c4BUsers between the Service and its user store.
func (h *harness) c4BWrap() *c4BUsers {
	w := &c4BUsers{Users: h.svc.users}
	h.svc.users = w
	return w
}

// c4BSingleSlot gives the Service one hash slot, and a queue that gives up
// after a millisecond.
func c4BSingleSlot(h *harness) {
	h.svc.hashes = newHashQueue(1, time.Millisecond, c4BDiscard())
}

// c4BStealSlot makes the slot that is given back next go to a waiter that never
// lets go of it: the next request for a slot finds none (and, with
// c4BSingleSlot, gives up).
func c4BStealSlot(q *hashQueue) {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.prio = append(q.prio, &hashWaiter{ch: make(chan struct{})})
	q.waiting++
}

// c4BSession is the session of a browser's cookie, as a handler gets it.
func c4BSession(t *testing.T, h *harness, b *browser) Session {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, testOrigin+"/api/me", nil)
	name, _ := h.svc.Cookie()
	req.AddCookie(&http.Cookie{Name: name, Value: b.cookie})
	sess, err := h.svc.Authenticate(req)
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

const (
	c4BNewPW   = "a-brand-new-fake-password"
	c4BPwPath  = "/api/auth/password"
	c4BPwBody  = `{"current":"` + testPassword + `","new":"` + c4BNewPW + `"}`
	c4BSessURL = "/api/auth/sessions"
)

// --- passwords -------------------------------------------------------------

// A login that must change its temporary password stops at each of these.
func TestC4AuthB_TemporaryPasswordStopsOnTheWay(t *testing.T) {
	start := func(t *testing.T, optional bool, mod func(*Options)) (*harness, *browser) {
		t.Helper()
		var h *harness
		if optional {
			h = newOptionalHarness(t, mod)
		} else {
			h = newHarness(t, mod)
		}
		h.addUser("bob", viewer, false)
		h.update("bob", func(u *store.User) { u.MustChangePassword = true })
		b := h.browser()
		if n := nextOf(t, b.login("bob", testPassword)); n.Next != "change_password" {
			t.Fatalf("next %q", n.Next)
		}
		return h, b
	}
	unchanged := func(t *testing.T, h *harness) {
		t.Helper()
		if u := h.user("bob"); !u.MustChangePassword {
			t.Fatal("the failed change went through")
		}
	}

	t.Run("without an Origin header", func(t *testing.T) {
		h, b := start(t, false, nil)
		b.origin = ""
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusForbidden, "invalid_origin")
		unchanged(t, h)
	})
	t.Run("from an address over its limit", func(t *testing.T) {
		h, b := start(t, false, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 1} })
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusTooManyRequests, "rate_limited")
		unchanged(t, h)
	})
	t.Run("with the accounts unreadable", func(t *testing.T) {
		h, b := start(t, false, nil)
		h.c4BWrap().onGet = func(string) error { return errC4BBoom }
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusServiceUnavailable, "auth_unavailable")
		unchanged(t, h)
	})
	t.Run("with no slot left to hash the new password", func(t *testing.T) {
		h, b := start(t, false, nil)
		c4BSingleSlot(h)
		h.c4BWrap().onGet = func(string) error { c4BStealSlot(h.svc.hashes); return nil }
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusServiceUnavailable, "busy")
		unchanged(t, h)
	})
	t.Run("with no entropy to hash it", func(t *testing.T) {
		h, b := start(t, false, nil)
		c4BEntropyFails(t, 1)
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusInternalServerError, "internal")
		unchanged(t, h)
	})
	t.Run("when the account is gone", func(t *testing.T) {
		h, b := start(t, false, nil)
		h.c4BWrap().onUpdate = func(string) error { return store.ErrNotFound }
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusUnauthorized, "unauthenticated")
		unchanged(t, h)
	})
	t.Run("when the account no longer needs the change", func(t *testing.T) {
		h, b := start(t, false, nil)
		h.c4BWrap().onUpdate = func(name string) error {
			h.update(name, func(u *store.User) { u.MustChangePassword = false })
			return nil
		}
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusUnauthorized, "unauthenticated")
		if u := h.user("bob"); u.PasswordHash == "" || verifyOK(t, u.PasswordHash, c4BNewPW) {
			t.Fatal("the new password was stored on an account that did not need it")
		}
	})
	t.Run("when the store fails", func(t *testing.T) {
		h, b := start(t, false, nil)
		h.c4BWrap().onUpdate = func(string) error { return errC4BBoom }
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusServiceUnavailable, "auth_unavailable")
		unchanged(t, h)
	})
	t.Run("when the account's groups are no longer allowed", func(t *testing.T) {
		h, b := start(t, false, nil)
		gp, err := NewGroupPolicy([]string{"k9w:editor"})
		if err != nil {
			t.Fatal(err)
		}
		h.svc.groups = gp
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusForbidden, "forbidden")
		if !slices.Contains(h.actions(), "password_change:denied") {
			t.Fatalf("audit: %v", h.actions())
		}
	})
	t.Run("on a server that does not require a second factor it still enrolls", func(t *testing.T) {
		_, b := start(t, true, nil)
		if n := nextOf(t, b.post(c4BPwPath, c4BPwBody)); n.Next != "enroll_totp" {
			t.Fatalf("next %q", n.Next)
		}
	})
	t.Run("with no entropy for the new session", func(t *testing.T) {
		// Reads: the salt of the new hash, the two IDs of the session, the
		// nonce of its cookie.
		for n, name := range map[int]string{2: "session", 4: "cookie"} {
			_, b := start(t, false, nil)
			restore := c4BEntropyFails(t, n)
			rr := b.post(c4BPwPath, c4BPwBody)
			restore()
			if rr.Code != http.StatusInternalServerError {
				t.Errorf("no entropy for the %s: %d %s", name, rr.Code, rr.Body)
			}
		}
	})
}

func verifyOK(t *testing.T, hash, pw string) bool {
	t.Helper()
	ok, _, err := verifyPassword(hash, pw)
	if err != nil {
		t.Fatal(err)
	}
	return ok
}

func TestC4AuthB_ChangePasswordOfASession(t *testing.T) {
	start := func(t *testing.T) (*harness, *browser) {
		t.Helper()
		h := newHarness(t, nil)
		secret := h.addUser("alice", viewer, true)
		b := h.browser()
		b.fullLogin("alice", secret)
		return h, b
	}
	unchanged := func(t *testing.T, h *harness) {
		t.Helper()
		if u := h.user("alice"); !verifyOK(t, u.PasswordHash, testPassword) {
			t.Fatal("the password changed")
		}
	}
	t.Run("with a body that is not JSON", func(t *testing.T) {
		_, b := start(t)
		expect(t, b.post(c4BPwPath, "{nope"), http.StatusBadRequest, "bad_request")
	})
	t.Run("without a session", func(t *testing.T) {
		h, _ := start(t)
		expect(t, h.browser().post(c4BPwPath, c4BPwBody), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("with the accounts unreadable", func(t *testing.T) {
		h, b := start(t)
		h.c4BWrap().onGet = func(string) error { return errC4BBoom }
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusServiceUnavailable, "auth_unavailable")
		unchanged(t, h)
	})
	t.Run("with no slot left to hash the new password", func(t *testing.T) {
		h, b := start(t)
		c4BSingleSlot(h)
		h.c4BWrap().onGet = func(string) error { c4BStealSlot(h.svc.hashes); return nil }
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusServiceUnavailable, "busy")
		unchanged(t, h)
	})
	t.Run("with no entropy to hash it", func(t *testing.T) {
		h, b := start(t)
		c4BEntropyFails(t, 1)
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusInternalServerError, "internal")
		unchanged(t, h)
	})
	t.Run("when its sessions ended meanwhile", func(t *testing.T) {
		h, b := start(t)
		h.c4BWrap().onUpdate = func(name string) error {
			h.update(name, func(u *store.User) { u.SessionEpoch++ })
			return nil
		}
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusUnauthorized, "unauthenticated")
		unchanged(t, h)
		if !slices.Contains(h.actions(), "password_change:denied") {
			t.Fatalf("audit: %v", h.actions())
		}
	})
	t.Run("when the store fails", func(t *testing.T) {
		h, b := start(t)
		h.c4BWrap().onUpdate = func(string) error { return errC4BBoom }
		expect(t, b.post(c4BPwPath, c4BPwBody), http.StatusServiceUnavailable, "auth_unavailable")
		unchanged(t, h)
		if !slices.Contains(h.actions(), "password_change:failure") {
			t.Fatalf("audit: %v", h.actions())
		}
	})
}

// --- the service -----------------------------------------------------------

func TestC4AuthB_GroupsMuIsOneLock(t *testing.T) {
	h := newHarness(t, nil)
	mu := h.svc.GroupsMu()
	if mu != h.svc.GroupsMu() {
		t.Fatal("not one lock")
	}
	if !mu.TryLock() {
		t.Fatal("the lock is taken")
	}
	if h.svc.GroupsMu().TryLock() {
		t.Fatal("a second holder got the lock")
	}
	mu.Unlock()
}

func TestC4AuthB_UserCache(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", viewer, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	gets := 0
	h.c4BWrap().onGet = func(string) error { gets++; return nil }
	saved := b.cookie

	// An account that is gone is remembered as gone for the cache's time.
	if err := h.users.Delete(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	h.clock.Advance(DefaultUserCacheTTL)
	for range 2 {
		b.cookie = saved
		rr, _ := b.me()
		expect(t, rr, http.StatusUnauthorized, "unauthenticated")
	}
	if gets != 1 {
		t.Fatalf("%d reads of an account that is gone, want 1", gets)
	}

	// A full cache drops the entries that are old.
	c := h.svc.cache
	old := h.clock.Now().Add(-time.Hour)
	c.mu.Lock()
	for i := range 1024 {
		c.m["old"+itoa(i)] = cacheEntry{at: old}
	}
	c.mu.Unlock()
	h.addUser("bob", viewer, true)
	if _, err := h.svc.cachedUser(context.Background(), "bob", h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	c.mu.Lock()
	n := len(c.m)
	c.mu.Unlock()
	if n > 2 {
		t.Fatalf("%d entries kept, the old ones should be gone", n)
	}
}

// The store gives every account a list of groups; a session still does if one
// came without.
func TestC4AuthB_AccountWithoutGroups(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("nog", nil, true)
	b := h.browser()
	b.fullLogin("nog", secret)
	h.c4BWrap().read = func(u *store.User) { u.Groups = nil }
	h.clock.Advance(DefaultUserCacheTTL)
	rr, me := b.me()
	if rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	groups, ok := me["groups"].([]any)
	if !ok || len(groups) != 0 {
		t.Fatalf("groups %#v, want an empty list", me["groups"])
	}
}

func TestC4AuthB_PersistRevokedLogsStoreFailures(t *testing.T) {
	f := newFlaky()
	var logs c4BLog
	h := newHarness(t, func(o *Options) {
		o.Revocations = store.NewRevocations(f)
		o.Logger = logs.logger()
	})
	f.set(func(f *flaky) { f.down = true })
	exp := h.clock.Now().Add(time.Hour)
	err := h.svc.persistRevoked(context.Background(), "alice", "sid", exp, false, h.clock.Now())
	if !errors.Is(err, errBackendDown) || !strings.Contains(logs.String(), "persisting a revoked session") {
		t.Fatalf("%v %q", err, logs.String())
	}
}

func TestC4AuthB_DropSetCookieKeepsOthers(t *testing.T) {
	rec := httptest.NewRecorder()
	rec.Header().Add("Set-Cookie", "theme=dark; Path=/")
	rec.Header().Add("Set-Cookie", CookieName+"=old; Path=/")
	dropSetCookie(rec, CookieName)
	if got := rec.Header().Values("Set-Cookie"); len(got) != 1 || got[0] != "theme=dark; Path=/" {
		t.Fatalf("%q", got)
	}
}

func TestC4AuthB_CookieNeedsEntropy(t *testing.T) {
	h := newHarness(t, nil)
	c4BEntropyFails(t, 1)
	rec := httptest.NewRecorder()
	p := payload{V: payloadVersion, SID: "s", User: "u", Stage: stageFull}
	if err := h.svc.setCookie(rec, p, h.clock.Now()); !errors.Is(err, errC4BEntropy) {
		t.Fatalf("%v", err)
	}
	if len(rec.Header().Values("Set-Cookie")) != 0 {
		t.Fatal("a cookie was set")
	}
}

func TestC4AuthB_OnlyAFullSessionCanBeChecked(t *testing.T) {
	h := newHarness(t, nil)
	p := payload{V: payloadVersion, SID: "s", User: "u", Stage: stageTOTP}
	if _, err := h.svc.sessionFor(context.Background(), p, h.clock.Now(), false); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("%v", err)
	}
}

// A cookie of a session that was logged out stays refused where nothing is
// recorded of its activity.
func TestC4AuthB_LoggedOutSessionIsRefusedByMethods(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", viewer, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	saved := b.cookie
	ok(t, b.post("/api/auth/logout", "{}"))
	b.cookie = saved
	rr := b.do(http.MethodGet, "/api/auth/methods", "")
	expect(t, rr, http.StatusUnauthorized, "unauthenticated")
}

func TestC4AuthB_MethodsRefusals(t *testing.T) {
	t.Run("an old pending login", func(t *testing.T) {
		h := newHarness(t, nil)
		h.addUser("alice", viewer, true)
		b := h.browser()
		ok(t, b.login("alice", testPassword))
		h.clock.Advance(pendingTTL + time.Second)
		expect(t, b.do(http.MethodGet, "/api/auth/methods", ""), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("a login that must change its password", func(t *testing.T) {
		h := newHarness(t, nil)
		h.addUser("alice", viewer, true)
		h.update("alice", func(u *store.User) { u.MustChangePassword = true })
		b := h.browser()
		ok(t, b.login("alice", testPassword))
		expect(t, b.do(http.MethodGet, "/api/auth/methods", ""), http.StatusUnauthorized, "unauthenticated")
	})
	t.Run("an account that was disabled", func(t *testing.T) {
		h := newHarness(t, nil)
		h.addUser("alice", viewer, true)
		b := h.browser()
		ok(t, b.login("alice", testPassword))
		h.update("alice", func(u *store.User) { u.Disabled = true })
		expect(t, b.do(http.MethodGet, "/api/auth/methods", ""), http.StatusUnauthorized, "unauthenticated")
		if b.cookie != "" {
			t.Fatal("the cookie of a disabled account was kept")
		}
	})
	t.Run("accounts that cannot be read", func(t *testing.T) {
		h := newHarness(t, nil)
		h.addUser("alice", viewer, true)
		b := h.browser()
		ok(t, b.login("alice", testPassword))
		h.c4BWrap().onGet = func(string) error { return errC4BBoom }
		expect(t, b.do(http.MethodGet, "/api/auth/methods", ""), http.StatusServiceUnavailable, "auth_unavailable")
		if b.cookie == "" {
			t.Fatal("the cookie was cleared for a store error")
		}
	})
}

func TestC4AuthB_RefreshOfTheCookieNeedsEntropy(t *testing.T) {
	var logs c4BLog
	h := newHarness(t, func(o *Options) { o.Logger = logs.logger() })
	secret := h.addUser("alice", viewer, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	h.clock.Advance(2 * time.Minute)
	restore := c4BEntropyFails(t, 1)
	rr, _ := b.me()
	restore()
	if rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	name, _ := h.svc.Cookie()
	for _, c := range rr.Result().Cookies() {
		if c.Name == name {
			t.Fatal("a cookie was set without entropy")
		}
	}
	if !strings.Contains(logs.String(), "refreshing session cookie") {
		t.Fatalf("log %q", logs.String())
	}
}

func TestC4AuthB_RefreshWriterUnwraps(t *testing.T) {
	rec := httptest.NewRecorder()
	if (&refreshWriter{ResponseWriter: rec}).Unwrap() != rec {
		t.Fatal("not the writer underneath")
	}
}

func TestC4AuthB_StepUpNeedsASession(t *testing.T) {
	h := newHarness(t, nil)
	req := httptest.NewRequest(http.MethodPost, testOrigin+"/api/exec", nil)
	if err := h.svc.RequireStepUp(req); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("%v", err)
	}
}

func TestC4AuthB_AccountEndedRunsToTheEnd(t *testing.T) {
	var gotName string
	var gotErr error
	var hadDeadline bool
	h := newHarness(t, func(o *Options) {
		o.AccountEnded = func(ctx context.Context, name string) {
			gotName, gotErr = name, ctx.Err()
			_, hadDeadline = ctx.Deadline()
		}
	})
	// The request went away: the cleanup still runs, with a time limit of its own.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	h.svc.accountEnded(ctx, "alice")
	if gotName != "alice" || gotErr != nil || !hadDeadline {
		t.Fatalf("name %q, err %v, deadline %v", gotName, gotErr, hadDeadline)
	}
	// Without a hook there is nothing to do.
	newHarness(t, nil).svc.accountEnded(context.Background(), "alice")
}

// --- replicas --------------------------------------------------------------

// A slow answer that carries a refreshed cookie is checked against the shared
// list once more: when the list cannot be read the refresh is withdrawn.
func TestC4AuthB_SlowAnswerWithdrawsTheRefresh(t *testing.T) {
	for _, down := range []bool{false, true} {
		r := newReplicas(t, nil)
		secret := r.a.addUser("alice", viewer, true)
		br := r.a.browser()
		br.fullLogin("alice", secret)
		mux := http.NewServeMux()
		mux.HandleFunc("/api/slow", func(w http.ResponseWriter, _ *http.Request) {
			// Longer than the old copy of the list may serve while it is unreadable.
			r.a.clock.Advance(revocationGrace + slowRequest)
			if down {
				r.keys.set(func(f *flaky) { f.down = true })
			}
			writeJSON(w, http.StatusOK, struct{}{})
		})
		r.a.h = r.a.svc.Middleware(mux)
		r.a.clock.Advance(90 * time.Second) // the cookie is due for a refresh
		rr := br.do(http.MethodGet, "/api/slow", "")
		if rr.Code != http.StatusOK {
			t.Fatalf("down=%v: %d %s", down, rr.Code, rr.Body)
		}
		name, _ := r.a.svc.Cookie()
		refreshed := slices.ContainsFunc(rr.Result().Cookies(), func(c *http.Cookie) bool { return c.Name == name })
		if refreshed == down {
			t.Errorf("list unreadable = %v, but the refreshed cookie was sent = %v", down, refreshed)
		}
	}
}

// Ending a login from the session list writes the login first, then each of
// its sessions. When the list gives out half-way, the other replica still
// refuses the login's cookie, by the login.
func TestC4AuthB_HalfEndedLoginIsRefusedOnTheOtherReplica(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", viewer, true)
	one := r.a.browser()
	one.fullLogin("alice", secret)
	one.me()
	stolen := &browser{h: r.b, cookie: one.cookie, ip: one.ip, origin: testOrigin}
	if rr, _ := stolen.me(); rr.Code != http.StatusOK {
		t.Fatalf("before: %d %s", rr.Code, rr.Body)
	}
	r.a.clock.Advance(31 * time.Second)
	two := r.a.browser()
	two.fullLogin("alice", secret)
	var target string
	for _, l := range listSessions(t, two).Sessions {
		if !l.Current {
			target = l.ID
		}
	}
	if target == "" {
		t.Fatal("the other login is not listed")
	}
	// The first write (the login) goes through, the next (its session) fails.
	r.keys.set(func(f *flaky) {
		base := f.saves
		f.failSave = func(n int) bool { return n > base+1 }
	})
	expect(t, two.post(c4BSessURL+"/revoke", `{"id":"`+target+`"}`), http.StatusServiceUnavailable, "session_not_ended")
	r.keys.set(func(f *flaky) { f.failSave = nil })

	r.a.clock.Advance(revocationFresh)
	rr, _ := stolen.me()
	expect(t, rr, http.StatusUnauthorized, "unauthenticated")
}

// What was open on a session that a step-up replaced stays checkable by the
// login, but not when the shared list cannot be read.
func TestC4AuthB_CheckOpenReportsAnUnreadableList(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", viewer, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	old := c4BSession(t, r.a, br)
	r.a.clock.Advance(31 * time.Second)
	if rr := br.post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, r.a.clock.Now())+`"}`); rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	ctx := context.Background()
	if err := r.a.svc.CheckOpen(ctx, old); err != nil {
		t.Fatalf("the replaced session's login is still open: %v", err)
	}
	r.keys.set(func(f *flaky) { f.down = true })
	r.a.clock.Advance(time.Minute)
	if err := r.a.svc.CheckOpen(ctx, old); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("%v", err)
	}
}

// --- the list of sessions --------------------------------------------------

func TestC4AuthB_SessionListRefusals(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", viewer, true)
	b := h.browser()
	b.fullLogin("alice", secret)

	expect(t, h.browser().do(http.MethodGet, c4BSessURL, ""), http.StatusUnauthorized, "unauthenticated")
	expect(t, h.browser().post(c4BSessURL+"/revoke", `{"id":"x"}`), http.StatusUnauthorized, "unauthenticated")
	expect(t, b.post(c4BSessURL+"/revoke", "{nope"), http.StatusBadRequest, "bad_request")
	b.origin = "https://evil.example"
	expect(t, b.post(c4BSessURL+"/revoke", `{"id":"x"}`), http.StatusForbidden, "invalid_origin")
}

func TestC4AuthB_SessionListOrdersTheOthersByUse(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", viewer, true)
	var all []*browser
	for i := range 3 {
		b := h.browser()
		b.ip = "192.0.2." + itoa(20+i) + ":4000"
		b.fullLogin("alice", secret)
		b.me()
		h.clock.Advance(31 * time.Second)
		all = append(all, b)
	}
	l := listSessions(t, all[2]).Sessions
	if len(l) != 3 || !l[0].Current || l[1].Address != "192.0.2.21" || l[2].Address != "192.0.2.20" {
		t.Fatalf("%+v", l)
	}
	// Seen at the same second, they are told apart by ID, always in one order.
	h.clock.Advance(time.Second)
	again := listSessions(t, all[2]).Sessions
	if len(again) != 3 || again[1].ID == again[2].ID {
		t.Fatalf("%+v", again)
	}
}

func TestC4AuthB_SessionListSeesTheTableOfThisProcess(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", viewer, true)
	one, two := h.browser(), h.browser()
	one.fullLogin("alice", secret)
	one.me()
	h.clock.Advance(31 * time.Second)
	two.fullLogin("alice", secret)
	two.me()
	p, err := h.svc.codec.open(one.cookie)
	if err != nil {
		t.Fatal(err)
	}
	// Activity that the list itself did not record, such as a socket's.
	later := h.clock.Now().Add(10 * time.Second)
	h.svc.table.touch(p.SID, later, h.svc.expiry(p))
	h.clock.Advance(10 * time.Second)
	for _, l := range listSessions(t, two).Sessions {
		if !l.Current && !l.LastSeenAt.Equal(later.Truncate(time.Second)) {
			t.Fatalf("last seen %v, want %v", l.LastSeenAt, later)
		}
	}
}

func TestC4AuthB_SessionCannotBeEnded(t *testing.T) {
	setup := func(t *testing.T, mod func(*Options)) (*harness, *browser, string) {
		t.Helper()
		h := newHarness(t, mod)
		secret := h.addUser("alice", viewer, true)
		one, two := h.browser(), h.browser()
		one.fullLogin("alice", secret)
		one.me()
		h.clock.Advance(31 * time.Second)
		two.fullLogin("alice", secret)
		two.me()
		var target string
		for _, l := range listSessions(t, two).Sessions {
			if !l.Current {
				target = l.ID
			}
		}
		if target == "" {
			t.Fatal("no other login")
		}
		return h, two, target
	}
	t.Run("the table of revoked sessions is full", func(t *testing.T) {
		h, two, target := setup(t, nil)
		h.svc.table = newSessionTable(0)
		expect(t, two.post(c4BSessURL+"/revoke", `{"id":"`+target+`"}`), http.StatusServiceUnavailable, "session_not_ended")
		if !slices.Contains(h.actions(), "session_revoke:failure") {
			t.Fatalf("audit: %v", h.actions())
		}
	})
	t.Run("the list cannot be written", func(t *testing.T) {
		f := newFlaky()
		_, two, target := setup(t, func(o *Options) { o.Revocations = store.NewRevocations(f) })
		f.set(func(f *flaky) { f.down = true })
		expect(t, two.post(c4BSessURL+"/revoke", `{"id":"`+target+`"}`), http.StatusServiceUnavailable, "session_not_ended")
	})
}

// With several replicas the list holds the logins of all of them, and one
// replica's copy of the other's sign-outs applies.
func TestC4AuthB_SessionListAcrossReplicas(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", viewer, true)
	one := r.a.browser()
	one.fullLogin("alice", secret)
	one.me()
	r.a.clock.Advance(31 * time.Second)
	two := r.b.browser()
	two.ip = "192.0.2.99:4000"
	two.fullLogin("alice", secret)
	two.me()
	r.a.svc.activity.flush()
	r.b.svc.activity.flush()

	// A's list names B's login, from the shared activity.
	l := listSessions(t, one.on(r.a)).Sessions
	if len(l) != 2 || !l[0].Current || l[1].Address != "192.0.2.99" {
		t.Fatalf("%+v", l)
	}
	// The same login, used on B after A last saw it, shows B's time.
	r.a.clock.Advance(2 * time.Minute)
	one.on(r.b).me()
	r.b.svc.activity.flush()
	l = listSessions(t, two.on(r.a)).Sessions
	if len(l) != 2 {
		t.Fatalf("%+v", l)
	}
	for _, s := range l {
		if !s.Current && !s.LastSeenAt.Equal(r.a.clock.Now().Truncate(time.Second)) {
			t.Fatalf("last seen %v, want the time of the use on the other replica", s.LastSeenAt)
		}
	}
	// A login that B ended is not listed on A once A has read the list.
	if rr := two.on(r.b).post(c4BSessURL+"/revoke", `{"id":"`+l[1].ID+`"}`); rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	r.a.clock.Advance(revocationFresh)
	if l = listSessions(t, two.on(r.a)).Sessions; len(l) != 1 || !l[0].Current {
		t.Fatalf("%+v", l)
	}
}
