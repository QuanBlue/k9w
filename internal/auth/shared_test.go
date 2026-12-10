package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/store"
)

var errBackendDown = errors.New("test: backend down")

// flaky is a Backend that can be made to fail or to report write conflicts.
type flaky struct {
	store.Backend
	mu        sync.Mutex
	down      bool
	conflicts int
	// failSave, if set, decides whether the n-th Save (from 1) fails.
	failSave func(n int) bool
	saves    int
}

func newFlaky() *flaky { return &flaky{Backend: store.NewMemoryBackend()} }

func (f *flaky) set(fn func(*flaky)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn(f)
}

func (f *flaky) Load(ctx context.Context) (store.Snapshot, error) {
	f.mu.Lock()
	down := f.down
	f.mu.Unlock()
	if down {
		return store.Snapshot{}, errBackendDown
	}
	return f.Backend.Load(ctx)
}

func (f *flaky) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	f.mu.Lock()
	f.saves++
	switch {
	case f.down || (f.failSave != nil && f.failSave(f.saves)):
		f.mu.Unlock()
		return errBackendDown
	case f.conflicts > 0:
		f.conflicts--
		f.mu.Unlock()
		return store.ErrConflict
	}
	f.mu.Unlock()
	return f.Backend.Save(ctx, base, data)
}

// replicas are two services that share users, keys and the shared state, as two
// pods behind one Service do.
type replicas struct {
	a, b                               *harness
	keys, logins, activity, challenges *flaky
}

func newReplicas(t *testing.T, mod func(*Options)) *replicas {
	t.Helper()
	r := &replicas{keys: newFlaky(), logins: newFlaky(), activity: newFlaky(), challenges: newFlaky()}
	shared := func(o *Options) {
		o.Revocations = store.NewRevocations(r.keys)
		o.Shared = &Shared{Replicas: 2, Logins: r.logins, Activity: r.activity, Challenges: r.challenges, LoginGap: -1}
		// Tests send many attempts from one address.
		o.RateLimits = RateLimits{IPBurst: 1000}
		if mod != nil {
			mod(o)
		}
	}
	r.a = newHarness(t, shared)
	r.b = newHarness(t, func(o *Options) {
		shared(o)
		o.Users, o.Keys, o.Now = r.a.users, r.a.keys, r.a.clock.Now
	})
	r.b.users, r.b.keys, r.b.clock, r.b.backend = r.a.users, r.a.keys, r.a.clock, r.a.backend
	// The age of each replica's copy of the sign-in limits follows the test clock.
	r.a.svc.guard.wall, r.b.svc.guard.wall = r.a.clock.Now, r.a.clock.Now
	t.Cleanup(r.a.svc.Close)
	t.Cleanup(r.b.svc.Close)
	return r
}

// on points a browser at a replica, keeping its cookie.
func (b *browser) on(h *harness) *browser {
	b.h = h
	return b
}

func (b *browser) status(t *testing.T, h *harness) int {
	t.Helper()
	rr, _ := b.on(h).me()
	return rr.Code
}

func TestSharedOptions(t *testing.T) {
	base := func(mod func(*Options)) error {
		keys, err := store.LoadOrCreateKeys(context.Background(), store.NewMemoryBackend())
		if err != nil {
			t.Fatal(err)
		}
		o := Options{Users: store.NewUserStore(store.NewMemoryBackend()), Keys: keys, ExternalOrigin: testOrigin, PasswordParams: testParams,
			Revocations: store.NewRevocations(store.NewMemoryBackend()),
			Shared: &Shared{Replicas: 3, Logins: store.NewMemoryBackend(), Activity: store.NewMemoryBackend(),
				Challenges: store.NewMemoryBackend()}}
		mod(&o)
		svc, err := New(o)
		if err == nil {
			svc.Close()
		}
		return err
	}
	if err := base(func(*Options) {}); err != nil {
		t.Fatal(err)
	}
	for name, mod := range map[string]func(*Options){
		"no replicas":    func(o *Options) { o.Shared.Replicas = 0 },
		"no revocations": func(o *Options) { o.Revocations = nil },
		"no logins":      func(o *Options) { o.Shared.Logins = nil },
		"no activity":    func(o *Options) { o.Shared.Activity = nil },
		"no challenges":  func(o *Options) { o.Shared.Challenges = nil },
	} {
		if err := base(mod); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	for n, want := range map[int]RateLimits{
		2:  {IPBurst: 10, IPEvery: 6 * time.Second},
		3:  {IPBurst: 7, IPEvery: 9 * time.Second},
		10: {IPBurst: 4, IPEvery: 30 * time.Second},
	} {
		got := RateLimits{}.withDefaults().perReplica(n)
		if got.IPBurst != want.IPBurst || got.IPEvery != want.IPEvery {
			t.Errorf("%d replicas: %d every %s", n, got.IPBurst, got.IPEvery)
		}
	}
}

func TestSharedLogoutReachesOtherReplica(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	if code := br.status(t, r.b); code != http.StatusOK {
		t.Fatalf("the other replica must accept the session: %d", code)
	}
	stolen := *br
	if rr := br.on(r.a).post("/api/auth/logout", "{}"); rr.Code != http.StatusOK {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body)
	}
	c := stolen
	if code := c.status(t, r.a); code != http.StatusUnauthorized {
		t.Fatalf("the replica that logged out accepts the cookie: %d", code)
	}
	// Within the bound the other replica notices.
	r.a.clock.Advance(revocationFresh)
	c = stolen
	if code := c.status(t, r.b); code != http.StatusUnauthorized {
		t.Fatalf("the other replica accepts a logged-out cookie: %d", code)
	}
	if c.cookie != "" {
		t.Error("the dead cookie was not cleared")
	}
	// A replica started later refuses it too.
	late := newHarness(t, func(o *Options) {
		o.Revocations = store.NewRevocations(r.keys)
		o.Shared = &Shared{Replicas: 2, Logins: r.logins, Activity: r.activity, Challenges: r.challenges}
		o.Users, o.Keys, o.Now = r.a.users, r.a.keys, r.a.clock.Now
	})
	c = stolen
	if code := c.status(t, late); code != http.StatusUnauthorized {
		t.Fatalf("a new replica accepts a logged-out cookie: %d", code)
	}
}

func TestSharedStepUp(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:super-admin"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	old := *br

	r.a.clock.Advance(20 * time.Minute)
	if rr := br.on(r.b).post("/api/exec", "{}"); errCode(rr) != "stepup_required" {
		t.Fatalf("exec without a step-up: %d %s", rr.Code, rr.Body)
	}
	rr := br.on(r.a).post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, r.a.clock.Now())+`"}`)
	if rr.Code != http.StatusOK {
		t.Fatalf("step-up: %d %s", rr.Code, rr.Body)
	}
	br.on(r.b).me() // new CSRF token
	// The step-up is in the cookie: the other replica honours it.
	if rr := br.on(r.b).post("/api/exec", "{}"); rr.Code != http.StatusOK {
		t.Fatalf("exec on the other replica after the step-up: %d %s", rr.Code, rr.Body)
	}
	// The replaced cookie is dead there too, and answering it does not clear
	// the browser's new cookie.
	r.a.clock.Advance(revocationFresh)
	c := old
	req := c.on(r.b).do(http.MethodGet, "/api/me", "")
	if req.Code != http.StatusUnauthorized {
		t.Fatalf("replaced cookie: %d", req.Code)
	}
	if len(req.Result().Cookies()) != 0 {
		t.Errorf("a replaced cookie must not clear the new one: %v", req.Result().Cookies())
	}
}

// Two step-ups from one session on two replicas: only one may get a session,
// even before the replicas have seen each other's revocation.
func TestSharedStepUpOneWinner(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:super-admin"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	r.a.clock.Advance(time.Minute)
	br.status(t, r.b) // both replicas have a fresh copy of the list
	first, second := *br, *br
	if rr := first.on(r.a).post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, r.a.clock.Now())+`"}`); rr.Code != http.StatusOK {
		t.Fatalf("first: %d %s", rr.Code, rr.Body)
	}
	rr := second.on(r.b).post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, r.a.clock.Now().Add(30*time.Second))+`"}`)
	expect(t, rr, http.StatusUnauthorized, "unauthenticated")
	if code := first.status(t, r.b); code != http.StatusOK {
		t.Fatalf("the winner's session: %d", code)
	}
}

// A logout on one replica wins over a step-up on another that has not seen it.
func TestSharedLogoutBeatsStepUp(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:super-admin"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	r.a.clock.Advance(time.Minute)
	br.status(t, r.b)
	thief := *br
	if rr := br.on(r.a).post("/api/auth/logout", "{}"); rr.Code != http.StatusOK {
		t.Fatalf("logout: %d", rr.Code)
	}
	rr := thief.on(r.b).post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, r.a.clock.Now())+`"}`)
	expect(t, rr, http.StatusUnauthorized, "unauthenticated")
}

func TestSharedLogoutAllAndDisable(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	one := r.a.browser()
	one.fullLogin("alice", secret)
	r.a.clock.Advance(30 * time.Second)
	two := r.b.browser()
	two.fullLogin("alice", secret)
	if rr := one.on(r.a).post("/api/auth/logout-all", "{}"); rr.Code != http.StatusOK {
		t.Fatalf("logout-all: %d %s", rr.Code, rr.Body)
	}
	// The other replica may use its copy of the record a moment longer, never
	// as long as sharedUserCacheTTL.
	r.a.clock.Advance(sharedUserCacheTTL)
	if code := two.status(t, r.b); code != http.StatusUnauthorized {
		t.Fatalf("logout-all on the other replica: %d", code)
	}
}

func TestSharedRevocationsUnreadable(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:super-admin"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	br.status(t, r.b)
	sess := wsSession(t, r.b, br)

	r.keys.set(func(f *flaky) { f.down = true })
	// Within the grace period the last copy is used.
	r.a.clock.Advance(revocationGrace - time.Second)
	if code := br.status(t, r.b); code != http.StatusOK {
		t.Fatalf("within the grace period: %d", code)
	}
	// After it, nothing signed in is accepted, and the cookie is kept.
	r.a.clock.Advance(2 * time.Second)
	rr, _ := br.on(r.b).me()
	expect(t, rr, http.StatusServiceUnavailable, "auth_unavailable")
	if br.cookie == "" {
		t.Fatal("an outage must not clear the cookie")
	}
	if err := r.b.svc.CheckStepUp(sess); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("step-up check during the outage: %v", err)
	}
	if _, err := r.b.svc.Revalidate(context.Background(), sess); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("revalidate during the outage: %v", err)
	}
	r.keys.set(func(f *flaky) { f.down = false })
	r.a.clock.Advance(revocationRetry)
	if code := br.status(t, r.b); code != http.StatusOK {
		t.Fatalf("after the outage: %d", code)
	}
}

// Many requests that find the copy old share one read.
func TestSharedRevocationReadsAreShared(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	count := &countingBackend{Backend: r.keys.Backend}
	r.keys.set(func(f *flaky) { f.Backend = count })
	r.a.clock.Advance(revocationFresh)
	var wg sync.WaitGroup
	for range 50 {
		wg.Go(func() {
			c := *br
			if code := c.status(t, r.b); code != http.StatusOK {
				t.Errorf("status %d", code)
			}
		})
	}
	wg.Wait()
	if n := count.n(); n != 1 {
		t.Fatalf("%d reads for 50 requests", n)
	}
}

type countingBackend struct {
	store.Backend
	mu    sync.Mutex
	loads int
}

func (c *countingBackend) Load(ctx context.Context) (store.Snapshot, error) {
	c.mu.Lock()
	c.loads++
	c.mu.Unlock()
	return c.Backend.Load(ctx)
}

func (c *countingBackend) n() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.loads
}

func TestSharedLockout(t *testing.T) {
	r := newReplicas(t, nil)
	r.a.addUser("alice", []string{"k9w:viewer"}, true)
	br := r.a.browser()
	for i := range 3 {
		h := []*harness{r.a, r.b}[i%2]
		expect(t, br.on(h).login("alice", wrongPassword), http.StatusUnauthorized, "invalid_credentials")
	}
	// The third failure starts a wait of a minute on both replicas, also for
	// the right password.
	for _, h := range []*harness{r.a, r.b} {
		rr := br.on(h).login("alice", testPassword)
		expect(t, rr, http.StatusTooManyRequests, "locked")
		if rr.Header().Get("Retry-After") == "" {
			t.Fatal("no Retry-After")
		}
	}
	locks := 0
	for _, h := range []*harness{r.a, r.b} {
		for _, e := range h.rec.Events() {
			if e.Action == audit.Lockout {
				locks++
			}
		}
	}
	if locks != 1 {
		t.Errorf("%d lockout events", locks)
	}
	snap, _ := r.logins.Load(context.Background())
	if doc := string(snap.Data[loginsDataKey]); doc == "" || strings.Contains(doc, "alice") {
		t.Fatalf("the stored document must exist and name nobody: %s", doc)
	}
	r.a.clock.Advance(2 * time.Minute)
	if rr := br.on(r.b).login("alice", testPassword); rr.Code != http.StatusOK {
		t.Fatalf("after the wait: %d %s", rr.Code, rr.Body)
	}
}

// A full sign-in ends the waits of its address on every replica.
func TestSharedSuccessResets(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	br := r.a.browser()
	for range 2 {
		expect(t, br.on(r.a).login("alice", wrongPassword), http.StatusUnauthorized, "invalid_credentials")
	}
	br.on(r.b).fullLogin("alice", secret)
	// Without the reset the next failure would be the third and start a wait.
	for range 2 {
		expect(t, r.a.browser().login("alice", wrongPassword), http.StatusUnauthorized, "invalid_credentials")
	}
	if rr := r.a.browser().login("alice", testPassword); rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
}

// Parallel guesses spread over the replicas get at most the free failures
// and one more per replica before the waits start.
func TestSharedParallelAttempts(t *testing.T) {
	r := newReplicas(t, func(o *Options) { o.MaxConcurrentHashes = 8 })
	r.a.addUser("alice", []string{"k9w:viewer"}, true)
	var wg sync.WaitGroup
	var mu sync.Mutex
	tried := 0
	for i := range 24 {
		h := []*harness{r.a, r.b}[i%2]
		wg.Go(func() {
			rr := h.browser().login("alice", wrongPassword)
			switch errCode(rr) {
			case "invalid_credentials":
				mu.Lock()
				tried++
				mu.Unlock()
			case "locked", "busy":
			default:
				t.Errorf("%d %s", rr.Code, rr.Body)
			}
		})
	}
	wg.Wait()
	limit := 2 * (RateLimits{}.withDefaults().freeFailures() + 1)
	if tried == 0 || tried > limit {
		t.Fatalf("%d passwords were checked; at most %d may be", tried, limit)
	}
}

func TestSharedLoginConflictsAndOutage(t *testing.T) {
	r := newReplicas(t, nil)
	r.a.addUser("alice", []string{"k9w:viewer"}, true)
	r.logins.set(func(f *flaky) { f.conflicts = 4 })
	if rr := r.a.browser().login("alice", testPassword); rr.Code != http.StatusOK {
		t.Fatalf("conflicts must be retried: %d %s", rr.Code, rr.Body)
	}
	// A short outage of the store does not stop sign-ins: the replica's copy
	// of the limits is used.
	r.logins.set(func(f *flaky) { f.down = true })
	if rr := r.a.browser().login("alice", testPassword); rr.Code != http.StatusOK {
		t.Fatalf("during a short outage: %d %s", rr.Code, rr.Body)
	}
	// Once the copy is too old no password is checked.
	r.a.clock.Advance(loginViewStale + time.Second)
	br := r.a.browser()
	expect(t, br.login("alice", testPassword), http.StatusServiceUnavailable, "auth_unavailable")
	if br.cookie != "" {
		t.Fatal("a cookie was issued")
	}
}

// Failures that cannot be written apply on their replica at once and are
// written once the store is back.
func TestSharedUnwrittenFailuresAreKept(t *testing.T) {
	r := newReplicas(t, nil)
	r.a.addUser("alice", []string{"k9w:viewer"}, true)
	r.logins.set(func(f *flaky) { f.failSave = func(int) bool { return true } })
	for range 3 {
		expect(t, r.a.browser().login("alice", wrongPassword), http.StatusUnauthorized, "invalid_credentials")
	}
	expect(t, r.a.browser().login("alice", testPassword), http.StatusTooManyRequests, "locked")
	r.logins.set(func(f *flaky) { f.failSave = nil })
	if err := r.a.svc.guard.flushNow(context.Background()); err != nil {
		t.Fatal(err)
	}
	expect(t, r.b.browser().login("alice", testPassword), http.StatusTooManyRequests, "locked")
}

func TestSharedDamagedLogins(t *testing.T) {
	r := newReplicas(t, nil)
	r.a.addUser("alice", []string{"k9w:viewer"}, true)
	snap, _ := r.logins.Load(context.Background())
	if err := r.logins.Save(context.Background(), snap, map[string][]byte{loginsDataKey: []byte("{broken")}); err != nil {
		t.Fatal(err)
	}
	// The next write replaces the damaged document.
	expect(t, r.a.browser().login("alice", wrongPassword), http.StatusUnauthorized, "invalid_credentials")
	if rr := r.a.browser().login("alice", testPassword); rr.Code != http.StatusOK {
		t.Fatalf("%d %s", rr.Code, rr.Body)
	}
	found := false
	for _, e := range r.a.rec.Events() {
		found = found || (e.Action == audit.IntegrityViolation && e.Resource == "logins")
	}
	if !found {
		t.Fatal("no integrity event for the reset")
	}
}

func TestSharedNamesBounded(t *testing.T) {
	smallLoginBounds(t, 3)
	cfg := RateLimits{}.withDefaults()
	s, err := decodeLogins(nil, cfg)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Unix(5000, 0)
	s.fail(failure{nk: "account", pk: "account/1", exists: true, at: now})
	for i := range 50 {
		k := "name" + itoa(i)
		s.fail(failure{nk: k, pk: k + "/x", at: now})
	}
	s.prune(now)
	raw, err := s.encode()
	if err != nil {
		t.Fatal(err)
	}
	back, err := decodeLogins(raw, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.names) > 4 || back.names["account"] == nil || back.names["account"].Since != 1 {
		t.Fatalf("names %d: %s", len(back.names), raw)
	}
	if len(back.pairs) > 3 || back.pairs["account/1"] == nil {
		t.Fatalf("pairs %d: %s", len(back.pairs), raw)
	}
	// Nothing to remember: nothing stored.
	back.prune(now.Add(48 * time.Hour))
	if len(back.names)+len(back.pairs)+len(back.devices) != 0 {
		t.Fatalf("kept after two days: %+v", back)
	}
}

// wsSession is the session a WebSocket of br's cookie holds on h.
func wsSession(t *testing.T, h *harness, br *browser) Session {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, testOrigin+"/ws", nil)
	name, _ := h.svc.Cookie()
	req.AddCookie(&http.Cookie{Name: name, Value: br.cookie})
	sess, err := h.svc.Authenticate(req)
	if err != nil {
		t.Fatal(err)
	}
	return sess
}

func TestSharedActivity(t *testing.T) {
	r := newReplicas(t, func(o *Options) { o.IdleTimeout = 10 * time.Minute })
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	// The WebSocket is on B, the requests go to A.
	ws := wsSession(t, r.b, br)
	for range 4 {
		r.a.clock.Advance(4 * time.Minute)
		if code := br.status(t, r.a); code != http.StatusOK {
			t.Fatalf("activity on A: %d", code)
		}
		r.a.svc.activity.flush()
		var err error
		if ws, err = r.b.svc.Revalidate(context.Background(), ws); err != nil {
			t.Fatalf("B ended a session that is active on A: %v", err)
		}
	}
	// With no activity anywhere it ends.
	r.a.clock.Advance(10 * time.Minute)
	if _, err := r.b.svc.Revalidate(context.Background(), ws); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("idle session: %v", err)
	}
}

// If the shared activity cannot be read, a session ends as idle: never late.
func TestSharedActivityUnreadable(t *testing.T) {
	r := newReplicas(t, func(o *Options) { o.IdleTimeout = 10 * time.Minute })
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	ws := wsSession(t, r.b, br)
	r.a.clock.Advance(8 * time.Minute)
	br.status(t, r.a)
	r.a.svc.activity.flush()
	r.activity.set(func(f *flaky) { f.down = true })
	r.a.clock.Advance(3 * time.Minute)
	if _, err := r.b.svc.Revalidate(context.Background(), ws); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("%v", err)
	}
}

func TestSharedActivityKeptWhenWritesFail(t *testing.T) {
	r := newReplicas(t, func(o *Options) { o.IdleTimeout = 10 * time.Minute })
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	r.activity.set(func(f *flaky) { f.down = true })
	br := r.a.browser()
	br.fullLogin("alice", secret)
	r.a.svc.activity.flush()
	r.activity.set(func(f *flaky) { f.down = false; f.conflicts = 2 })
	r.a.svc.Close() // writes what is pending
	snap, _ := r.activity.Load(context.Background())
	if n := len(decodeActivity(snap.Data[activityDataKey])); n != 1 {
		t.Fatalf("%d sessions written", n)
	}
}

// The sessions in use are counted across the replicas and over a restart, each
// once, and an ended one is not.
func TestSharedActiveSessions(t *testing.T) {
	r := newReplicas(t, nil)
	one := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	two := r.a.addUser("bob", []string{"k9w:viewer"}, true)
	a, b := r.a.browser(), r.b.browser()
	a.fullLogin("alice", one)
	b.fullLogin("bob", two)
	a.status(t, r.a)
	a.status(t, r.b) // used on both replicas: still one session
	b.status(t, r.b)
	r.a.svc.activity.flush()
	r.b.svc.activity.flush()
	if x, y := r.a.svc.ActiveSessions(), r.b.svc.ActiveSessions(); x != 2 || y != 2 {
		t.Fatalf("active %d and %d", x, y)
	}
	// A replica that starts now knows them too.
	c := newHarness(t, func(o *Options) {
		o.Revocations = store.NewRevocations(r.keys)
		o.Shared = &Shared{Replicas: 1, Logins: r.logins, Activity: r.activity, Challenges: r.challenges, LoginGap: -1}
		o.Users, o.Keys, o.Now = r.a.users, r.a.keys, r.a.clock.Now
	})
	t.Cleanup(c.svc.Close)
	if n := c.svc.ActiveSessions(); n != 2 {
		t.Fatalf("after a restart: %d", n)
	}
	if rr := b.on(r.b).post("/api/auth/logout", "{}"); rr.Code >= 300 {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body)
	}
	r.a.clock.Advance(revocationFresh)
	if x := r.a.svc.ActiveSessions(); x != 1 {
		t.Fatalf("after a sign-out on the other replica: %d", x)
	}
	r.a.clock.Advance(r.a.svc.idle)
	if x := r.a.svc.ActiveSessions(); x != 0 {
		t.Fatalf("idle sessions count: %d", x)
	}
}

// A new session is counted by the other replica soon and without being asked
// for, and one that ended there is no longer counted here, although this
// replica served it itself.
func TestSharedActiveSessionsAgree(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	br.status(t, r.a)
	agree := func(want int, why string) {
		t.Helper()
		deadline := time.Now().Add(5 * newSessionEvery)
		for {
			x, y := r.a.svc.ActiveSessions(), r.b.svc.ActiveSessions()
			if x == want && y == want {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("%s: active %d and %d, want %d", why, x, y, want)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	agree(1, "a new session")
	br.status(t, r.b)
	// A step-up replaces the session: still one.
	r.a.clock.Advance(time.Minute)
	br.status(t, r.a)
	ok(t, br.on(r.b).post("/api/auth/stepup", `{"code":"`+totpCode(t, secret, r.a.clock.Now())+`"}`))
	br.status(t, r.b)
	r.a.clock.Advance(revocationFresh)
	br.status(t, r.a)
	agree(1, "after a step-up on the other replica")
	if rr := br.on(r.b).post("/api/auth/logout", "{}"); rr.Code >= 300 {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body)
	}
	r.a.clock.Advance(revocationFresh)
	agree(0, "after a sign-out on the other replica")
}

func TestServiceSetTimeoutsAndFallbacks(t *testing.T) {
	// Zero atomic fields fall back to static durations.
	zeroSvc := &Service{idle: 5 * time.Minute, absolute: 2 * time.Hour, refresh: 45 * time.Second}
	if zeroSvc.idleTimeout() != 5*time.Minute || zeroSvc.absoluteTimeout() != 2*time.Hour || zeroSvc.refreshInterval() != 45*time.Second {
		t.Fatalf("fallbacks: idle=%v abs=%v refresh=%v", zeroSvc.idleTimeout(), zeroSvc.absoluteTimeout(), zeroSvc.refreshInterval())
	}

	r := newReplicas(t, nil)
	if err := r.a.svc.SetTimeouts(10*time.Second, time.Hour); err == nil {
		t.Fatal("expected error for idle < MinIdleTimeout")
	}
	if err := r.a.svc.SetTimeouts(2*time.Hour, time.Hour); err == nil {
		t.Fatal("expected error for idle > absolute")
	}
	if err := r.a.svc.SetTimeouts(10*time.Minute, config.MaxSessionAbsolute+time.Minute); err == nil {
		t.Fatal("expected error for absolute > MaxAbsoluteTimeout")
	}
	if err := r.a.svc.SetTimeouts(2*time.Minute, 2*time.Hour); err != nil {
		t.Fatalf("SetTimeouts: %v", err)
	}
	if r.a.svc.idleTimeout() != 2*time.Minute || r.a.svc.absoluteTimeout() != 2*time.Hour || r.a.svc.refreshInterval() != refreshAfter {
		t.Fatalf("updated: idle=%v abs=%v refresh=%v", r.a.svc.idleTimeout(), r.a.svc.absoluteTimeout(), r.a.svc.refreshInterval())
	}
	if r.a.svc.activity.step != 30*time.Second || r.a.svc.activity.every != 15*time.Second {
		t.Fatalf("activity sync idle not updated: step=%v every=%v", r.a.svc.activity.step, r.a.svc.activity.every)
	}
}
