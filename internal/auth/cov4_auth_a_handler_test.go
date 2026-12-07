package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// c4AFailSessionID makes the session IDs of logins fail after ok calls.
func c4AFailSessionID(t *testing.T, ok int) {
	t.Helper()
	prev := handlerSessionID
	n := 0
	handlerSessionID = func() (string, error) {
		n++
		if n > ok {
			return "", errC4ANoEntropy
		}
		return prev()
	}
	t.Cleanup(func() { handlerSessionID = prev })
}

// c4APayload is the cookie of a login of the stored account name.
func c4APayload(h *harness, name string, st stage) payload {
	u := h.user(name)
	now := h.clock.Now()
	return payload{V: payloadVersion, SID: "sid-" + name, LID: "lid-" + name, User: name, UID: u.ID, Epoch: u.SessionEpoch, Stage: st, Issued: now.Unix(), Seen: now.Unix()}
}

// c4ACookieReq is a request carrying the cookie of p, from the external origin.
func c4ACookieReq(svc *Service, method, body string, p payload) *http.Request {
	r := httptest.NewRequest(method, testOrigin+"/api/auth/x", strings.NewReader(body))
	r.RemoteAddr = "192.0.2.10:40000"
	r.Header.Set("Origin", testOrigin)
	r.Header.Set("Content-Type", "application/json")
	if v, err := svc.codec.seal(p); err == nil {
		r.AddCookie(&http.Cookie{Name: svc.cookieName, Value: v})
	}
	r.Header.Set(CSRFHeader, csrfToken(svc.keys.CSRF, p.SID))
	return r
}

func TestC4ADecodeAnswersABodyThatCannotBeRead(t *testing.T) {
	r := httptest.NewRequest(http.MethodPost, "/x", iotest.ErrReader(errors.New("test: connection reset")))
	var v struct{}
	c4AErrIs(t, decode(r, &v, false), errBadRequest)
}

func TestC4ACheckOriginMayBeMissingWhenNotRequired(t *testing.T) {
	h := newHarness(t, nil)
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	if err := h.svc.checkOrigin(r, false); err != nil {
		t.Fatalf("missing, not required: %v", err)
	}
	c4AErrIs(t, h.svc.checkOrigin(r, true), ErrOrigin)
	r.Header.Set("Origin", "https://evil.example")
	c4AErrIs(t, h.svc.checkOrigin(r, false), ErrOrigin)
}

func TestC4ANewPayloadFailsWhenAnIDCannotBeMade(t *testing.T) {
	for _, ok := range []int{0, 1} {
		t.Run(strconv.Itoa(ok)+" IDs made", func(t *testing.T) {
			c4AFailSessionID(t, ok)
			if _, err := newPayload(store.User{Username: "alice"}, stageFull, time.Now()); !errors.Is(err, errC4ANoEntropy) {
				t.Fatalf("got %v", err)
			}
		})
	}
}

// --- login ------------------------------------------------------------------

func TestC4ALoginKeepsGoingWhenTheRehashLosesARace(t *testing.T) {
	h, users, lg := c4AHarness(t, nil)
	weak, err := HashPassword(testPassword, PasswordParams{Memory: 32, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.users.Create(context.Background(), store.User{Username: "alice", PasswordHash: weak, Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatal(err)
	}
	other, err := HashPassword("another-fake-password", testParams)
	if err != nil {
		t.Fatal(err)
	}
	users.beforeUpdate = func() {
		users.beforeUpdate = nil
		h.update("alice", func(u *store.User) { u.PasswordHash = other })
	}
	if rr := h.browser().login("alice", testPassword); rr.Code != http.StatusOK {
		t.Fatalf("login: %d %s", rr.Code, rr.Body)
	}
	if got := h.user("alice").PasswordHash; got != other {
		t.Fatal("the rehash overwrote a password changed meanwhile")
	}
	if !strings.Contains(lg.String(), "rehashing password") {
		t.Fatalf("log: %s", lg.String())
	}
}

func TestC4ALoginAnswersAnIDThatCannotBeMade(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("alice", []string{"k9w:viewer"}, true)
	c4AFailSessionID(t, 0)
	expect(t, h.browser().login("alice", testPassword), http.StatusInternalServerError, errInternal.Code)
}

// --- second factor ------------------------------------------------------------

func TestC4ATOTPCodeNeedsExactlyOneOfCodeAndRecoveryCode(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	if rr := b.login("alice", testPassword); rr.Code != http.StatusOK {
		t.Fatalf("login: %d", rr.Code)
	}
	expect(t, b.post("/api/auth/totp", `{"code":"123456","recoveryCode":"x"}`), http.StatusBadRequest, errBadRequest.Code)
	expect(t, b.post("/api/auth/totp", `{}`), http.StatusBadRequest, errBadRequest.Code)
	expect(t, b.post("/api/auth/totp", `{`), http.StatusBadRequest, errBadRequest.Code)
}

func TestC4ATOTPLoginRefusesAGroupRemovedFromTheAllowlistMeanwhile(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	if rr := b.login("alice", testPassword); rr.Code != http.StatusOK {
		t.Fatalf("login: %d", rr.Code)
	}
	if err := h.svc.groups.Set([]string{"k9w:editor"}); err != nil {
		t.Fatal(err)
	}
	expect(t, b.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`), http.StatusForbidden, ErrGroupNotAllowed.Code)
	if got := h.actions(); got[len(got)-1] != "totp_verify:denied" {
		t.Fatalf("audit: %v", got)
	}
}

func TestC4ATOTPLoginAnswersAnIDThatCannotBeMade(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	if rr := b.login("alice", testPassword); rr.Code != http.StatusOK {
		t.Fatalf("login: %d", rr.Code)
	}
	c4AFailSessionID(t, 0)
	expect(t, b.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`), http.StatusInternalServerError, errInternal.Code)
}

func TestC4AVerifyTOTPEndsALoginWhoseAccountChanged(t *testing.T) {
	h, _, lg := c4AHarness(t, nil)
	h.addUser("plain", []string{"k9w:viewer"}, false)
	h.addUser("bob", []string{"k9w:viewer"}, true)
	ctx, now := context.Background(), h.clock.Now()

	// No TOTP and no other factor: nothing to check a code against.
	if _, err := h.svc.verifyTOTP(ctx, c4APayload(h, "plain", stageTOTP), "123456", now); !errors.Is(err, errStale) {
		t.Fatalf("plain: %v", err)
	}
	// The account is gone.
	ghost := c4APayload(h, "bob", stageTOTP)
	ghost.User = "ghost"
	if _, err := h.svc.verifyTOTP(ctx, ghost, "123456", now); !errors.Is(err, errStale) {
		t.Fatalf("ghost: %v", err)
	}
	// The stored secret does not open (the TOTP key was replaced).
	h.update("bob", func(u *store.User) { u.TOTP.SecretEnc = "v1:bm90IGEgc2VjcmV0" })
	if _, err := h.svc.verifyTOTP(ctx, c4APayload(h, "bob", stageTOTP), "123456", now); !errors.Is(err, errWrongCode) {
		t.Fatalf("broken secret: %v", err)
	}
	if !strings.Contains(lg.String(), "cannot decrypt TOTP secret") {
		t.Fatalf("log: %s", lg.String())
	}
}

func TestC4AUseRecoveryCodeEndsALoginWhoseAccountChanged(t *testing.T) {
	h := newHarness(t, nil)
	h.addUser("plain", []string{"k9w:viewer"}, false)
	ctx := context.Background()
	if _, err := h.svc.useRecoveryCode(ctx, c4APayload(h, "plain", stageTOTP), "abcd-efgh"); !errors.Is(err, errStale) {
		t.Fatalf("plain: %v", err)
	}
	ghost := c4APayload(h, "plain", stageTOTP)
	ghost.User = "ghost"
	if _, err := h.svc.useRecoveryCode(ctx, ghost, "abcd-efgh"); !errors.Is(err, errStale) {
		t.Fatalf("ghost: %v", err)
	}
}

func TestC4ACodeErrorMapsWhatTheStoreAnswers(t *testing.T) {
	h, _, lg := c4AHarness(t, nil)
	ip := netip.MustParseAddr("192.0.2.10")
	try := h.svc.sessionAttempt(httptest.NewRecorder(), payload{SID: "s", LID: "l"}, ip)
	code := func(err error) error {
		return h.svc.codeError(httptest.NewRecorder(), try, err, "alice", ip, audit.TOTPEnroll, h.clock.Now())
	}
	if err := code(ErrAlreadyEnrolled); err != error(ErrAlreadyEnrolled) {
		t.Fatalf("already enrolled: %v", err)
	}
	c4AErrIs(t, code(errors.New("test: disk gone")), ErrUnavailable)
	c4AErrIs(t, code(store.ErrFull), ErrStateFull)
	if !strings.Contains(lg.String(), "auth: updating user record") {
		t.Fatalf("log: %s", lg.String())
	}
}

// --- enrollment from a session ------------------------------------------------

type c4AEnroll struct {
	h      *harness
	users  *c4AUsers
	p      payload
	secret string
}

func c4AEnrollFixture(t *testing.T, mod func(*Options)) *c4AEnroll {
	t.Helper()
	h, users, _ := c4AHarness(t, mod)
	h.addUser("alice", []string{"k9w:viewer"}, false)
	secret, _, err := newTOTPKey("k9w", "alice")
	if err != nil {
		t.Fatal(err)
	}
	p := c4APayload(h, "alice", stageFull)
	p.Pending = secret
	return &c4AEnroll{h: h, users: users, p: p, secret: secret}
}

func (f *c4AEnroll) confirm() error {
	body := `{"code":"` + totpCode(f.h.t, f.secret, f.h.clock.Now()) + `","password":"` + testPassword + `"}`
	return f.h.svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(f.h.svc, "POST", body, f.p))
}

func TestC4AEnrollRefusesBadRequestsAndCookies(t *testing.T) {
	f := c4AEnrollFixture(t, nil)
	svc := f.h.svc
	c4AErrIs(t, svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(svc, "POST", "{", f.p)), errBadRequest)

	r := c4ACookieReq(svc, "POST", "", f.p)
	r.Header.Del("Cookie")
	c4AErrIs(t, svc.handleEnroll(httptest.NewRecorder(), r), ErrUnauthenticated)

	old := f.p
	old.Issued = f.h.clock.Now().Add(-48 * time.Hour).Unix()
	c4AErrIs(t, svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(svc, "POST", "", old)), ErrUnauthenticated)

	// A login waiting for enrollment that was logged out meanwhile.
	pending := f.p
	pending.Stage = stageEnroll
	svc.table.revoke(pending.SID, f.h.clock.Now(), f.h.clock.Now().Add(time.Hour))
	c4AErrIs(t, svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(svc, "POST", "", pending)), ErrUnauthenticated)

	// A login that has not got to enrollment cannot enroll.
	totpStage := f.p
	totpStage.Stage = stageTOTP
	c4AErrIs(t, svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(svc, "POST", "", totpStage)), ErrUnauthenticated)
}

func TestC4AEnrollAnswersAStoreThatFailsAfterTheSessionCheck(t *testing.T) {
	f := c4AEnrollFixture(t, nil)
	f.h.svc.cache.ttl = 0 // every read reaches the store
	f.users.gets, f.users.failGetFrom = 0, 1
	c4AErrIs(t, f.h.svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(f.h.svc, "POST", "", f.p)), ErrUnavailable)
}

func TestC4AEnrollStartFromASessionIsLimitedPerAddress(t *testing.T) {
	f := c4AEnrollFixture(t, func(o *Options) { o.RateLimits = RateLimits{IPBurst: 1, IPEvery: time.Hour} })
	svc := f.h.svc
	if _, ok := svc.ipLim.allow(netip.MustParseAddr("192.0.2.10"), f.h.clock.Now()); !ok {
		t.Fatal("the first attempt was refused")
	}
	c4AErrIs(t, svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(svc, "POST", "", f.p)), ErrRateLimited)
	// So is the confirmation.
	c4AErrIs(t, f.confirm(), ErrRateLimited)
}

func TestC4AEnrollConfirmNeedsAStartAndThePassword(t *testing.T) {
	f := c4AEnrollFixture(t, nil)
	svc := f.h.svc
	noStart := f.p
	noStart.Pending = ""
	c4AErrIs(t, svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(svc, "POST", `{"code":"123456","password":"x"}`, noStart)), errBadRequest)
	c4AErrIs(t, svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(svc, "POST", `{"code":"123456"}`, f.p)), errBadRequest)
}

func TestC4AEnrollConfirmIsRefusedWhenTheHashQueueIsFull(t *testing.T) {
	f := c4AEnrollFixture(t, nil)
	f.h.svc.hashes = newHashQueue(0, time.Second, nil)
	c4AErrIs(t, f.confirm(), ErrBusy)
}

func TestC4AEnrollConfirmFailsWithoutAUsableTOTPKey(t *testing.T) {
	f := c4AEnrollFixture(t, nil)
	keys := *f.h.svc.keys
	keys.TOTP = []byte("short")
	f.h.svc.keys = &keys
	if err := f.confirm(); err == nil || !strings.Contains(err.Error(), "32 bytes") {
		t.Fatalf("got %v", err)
	}
	if f.h.user("alice").TOTP.Enabled {
		t.Fatal("TOTP was enabled")
	}
}

func TestC4AEnrollConfirmEndsWhenTheAccountChangesMeanwhile(t *testing.T) {
	for name, tt := range map[string]struct {
		change func(*c4AEnroll)
		want   *Error
	}{
		"another factor was enrolled": {func(f *c4AEnroll) {
			f.h.update("alice", func(u *store.User) { u.TOTP = store.TOTP{Enabled: true, SecretEnc: "x"} })
		}, ErrAlreadyEnrolled},
		"the sessions ended": {func(f *c4AEnroll) {
			f.h.update("alice", func(u *store.User) { u.SessionEpoch += 3 })
		}, ErrUnauthenticated},
		"the account was deleted": {func(f *c4AEnroll) {
			if err := f.h.users.Delete(context.Background(), "alice"); err != nil {
				f.h.t.Error(err)
			}
		}, ErrUnauthenticated},
	} {
		f := c4AEnrollFixture(t, nil)
		f.users.beforeUpdate = func() {
			f.users.beforeUpdate = nil
			tt.change(f)
		}
		err := f.confirm()
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		c4AErrIs(t, err, tt.want)
	}
}

func TestC4AEnrollConfirmRefusesAGroupRemovedFromTheAllowlistMeanwhile(t *testing.T) {
	f := c4AEnrollFixture(t, nil)
	f.users.beforeUpdate = func() {
		f.users.beforeUpdate = nil
		if err := f.h.svc.groups.Set([]string{"k9w:editor"}); err != nil {
			t.Error(err)
		}
	}
	c4AErrIs(t, f.confirm(), ErrGroupNotAllowed)
	if got := f.h.actions(); got[len(got)-1] != "totp_enroll:denied" {
		t.Fatalf("audit: %v", got)
	}
}

func TestC4AEnrollConfirmFailsWhenTheNewSessionHasNoID(t *testing.T) {
	f := c4AEnrollFixture(t, nil)
	c4AFailSessionID(t, 0)
	if err := f.confirm(); !errors.Is(err, errC4ANoEntropy) {
		t.Fatalf("got %v", err)
	}
}

// --- step-up ----------------------------------------------------------------

func c4AFullSession(t *testing.T, mod func(*Options)) (*harness, *c4AUsers, payload) {
	t.Helper()
	h, users, _ := c4AHarness(t, mod)
	h.addUser("bob", []string{"k9w:viewer"}, true)
	return h, users, c4APayload(h, "bob", stageFull)
}

func TestC4AStepUpRefusesWhatItCannotUse(t *testing.T) {
	h, users, p := c4AFullSession(t, nil)
	svc := h.svc
	c4AErrIs(t, svc.handleStepUp(httptest.NewRecorder(), c4ACookieReq(svc, "POST", "{", p)), errBadRequest)

	r := c4ACookieReq(svc, "POST", `{"code":"123456"}`, p)
	r.Header.Del("Cookie")
	c4AErrIs(t, svc.handleStepUp(httptest.NewRecorder(), r), ErrUnauthenticated)

	// The store fails after the session was accepted.
	svc.cache.ttl = 0
	users.gets, users.failGetFrom = 0, 1
	c4AErrIs(t, svc.handleStepUp(httptest.NewRecorder(), c4ACookieReq(svc, "POST", `{"code":"123456"}`, p)), ErrUnavailable)
}

func TestC4ACompleteStepUpEndsASessionThatCannotBeReplaced(t *testing.T) {
	h, _, p := c4AFullSession(t, nil)
	svc := h.svc
	svc.table = newSessionTable(0) // full: a step-up ends the account's sessions by epoch
	p.Epoch += 7                   // this cookie is of an earlier state of the account
	ip := netip.MustParseAddr("192.0.2.10")
	rr := httptest.NewRecorder()
	err := svc.completeStepUp(rr, c4ACookieReq(svc, "POST", "{}", p), svc.sessionAttempt(rr, p, ip), Session{Username: "bob", p: p}, ip, h.clock.Now(), "")
	c4AErrIs(t, err, ErrUnauthenticated)
	cs := rr.Result().Cookies()
	if len(cs) != 1 || cs[0].MaxAge >= 0 {
		t.Fatalf("the cookie was not cleared: %v", cs)
	}
}

func TestC4ARotateKeepsTheAbsoluteTimeoutOfTheLogin(t *testing.T) {
	h, _, p := c4AFullSession(t, nil)
	svc := h.svc
	p.Issued = h.clock.Now().Add(-svc.absolute + 5*time.Minute).Unix()
	if _, err := svc.rotate(context.Background(), p, h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	svc.table.mu.Lock()
	e := svc.table.m[store.SessionRef(p.SID)]
	got := e.expires
	svc.table.mu.Unlock()
	if want := svc.expiry(p); !got.Equal(want) || !got.Before(h.clock.Now().Add(svc.idle)) {
		t.Fatalf("the replaced session is remembered until %v, want the end of the login %v", got, want)
	}
}

func TestC4ARotateEndsAllSessionsWhenTheRevocationListCannotBeWritten(t *testing.T) {
	list := newFlaky()
	h, _, p := c4AFullSession(t, func(o *Options) { o.Revocations = store.NewRevocations(list) })
	list.set(func(f *flaky) { f.down = true })
	got, err := h.svc.rotate(context.Background(), p, h.clock.Now())
	if err != nil {
		t.Fatal(err)
	}
	if want := p.Epoch + 1; got.Epoch != want || h.user("bob").SessionEpoch != want {
		t.Fatalf("epoch of the new session %d, stored %d, want %d", got.Epoch, h.user("bob").SessionEpoch, want)
	}
}

func TestC4ARotateWithAFullTableRefusesAChangedAccount(t *testing.T) {
	h, _, p := c4AFullSession(t, nil)
	h.svc.table = newSessionTable(0)
	changed := p
	changed.Epoch += 7
	if _, err := h.svc.rotate(context.Background(), changed, h.clock.Now()); !errors.Is(err, errStale) {
		t.Fatalf("changed: %v", err)
	}
	gone := p
	gone.User = "ghost"
	if _, err := h.svc.rotate(context.Background(), gone, h.clock.Now()); !errors.Is(err, errStale) {
		t.Fatalf("gone: %v", err)
	}
	c4AFailSessionID(t, 0)
	if _, err := h.svc.rotate(context.Background(), p, h.clock.Now()); !errors.Is(err, errC4ANoEntropy) {
		t.Fatalf("no ID: %v", err)
	}
}

// --- logout -----------------------------------------------------------------

func TestC4ALogoutRefusesABadBody(t *testing.T) {
	h, _, p := c4AFullSession(t, nil)
	c4AErrIs(t, h.svc.handleLogout(httptest.NewRecorder(), c4ACookieReq(h.svc, "POST", "{", p)), errBadRequest)
}

func TestC4ALogoutWithAFullTableLeavesAChangedAccountAlone(t *testing.T) {
	h, users, p := c4AFullSession(t, nil)
	h.svc.table = newSessionTable(0)
	stale := p
	stale.Epoch += 7
	rr := httptest.NewRecorder()
	if err := h.svc.handleLogout(rr, c4ACookieReq(h.svc, "POST", "", stale)); err != nil || rr.Code != http.StatusOK {
		t.Fatalf("stale cookie: %v %d", err, rr.Code)
	}
	if h.user("bob").SessionEpoch != p.Epoch {
		t.Fatal("a cookie of an earlier state ended the sessions of the account now")
	}
	users.failUpdate = errors.New("test: store down")
	c4AErrIs(t, h.svc.handleLogout(httptest.NewRecorder(), c4ACookieReq(h.svc, "POST", "", p)), ErrUnavailable)
}

func TestC4ALogoutAllRefusesWhatItCannotUse(t *testing.T) {
	h, users, p := c4AFullSession(t, nil)
	svc := h.svc
	r := c4ACookieReq(svc, "POST", "", p)
	r.Header.Set("Origin", "https://evil.example")
	c4AErrIs(t, svc.handleLogoutAll(httptest.NewRecorder(), r), ErrOrigin)
	c4AErrIs(t, svc.handleLogoutAll(httptest.NewRecorder(), c4ACookieReq(svc, "POST", "{", p)), errBadRequest)
	users.failUpdate = errors.New("test: store down")
	c4AErrIs(t, svc.handleLogoutAll(httptest.NewRecorder(), c4ACookieReq(svc, "POST", "", p)), ErrUnavailable)
	if h.user("bob").SessionEpoch != p.Epoch {
		t.Fatal("the epoch changed although the write failed")
	}
}
