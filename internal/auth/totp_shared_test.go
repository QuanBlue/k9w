package auth

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// twoProcesses are two replicas as two processes are: each has its own user
// store, signing as in a cluster, over the one Secret both read and write.
func twoProcesses(t *testing.T) *replicas {
	t.Helper()
	users := newFlaky()
	r := newReplicas(t, nil)
	signed := func() *store.UserStore {
		u, err := store.NewUserStoreWithKeys(users, r.a.keys, func(name string) { t.Errorf("integrity violation of %s", name) })
		if err != nil {
			t.Fatal(err)
		}
		return u
	}
	build := func() *harness {
		var own *store.UserStore
		h := newHarness(t, func(o *Options) {
			own = signed()
			o.Users, o.Keys, o.Now = own, r.a.keys, r.a.clock.Now
			o.Revocations = store.NewRevocations(r.keys)
			o.Shared = &Shared{Replicas: 2, Logins: r.logins, Activity: r.activity, Challenges: r.challenges, LoginGap: -1}
			// Many attempts of one account from one address.
			o.RateLimits = RateLimits{IPBurst: 1000}
		})
		h.users, h.keys, h.clock = own, r.a.keys, r.a.clock
		h.svc.guard.wall = r.a.clock.Now
		t.Cleanup(h.svc.Close)
		return h
	}
	return &replicas{a: build(), b: build(), keys: r.keys, logins: r.logins, activity: r.activity, challenges: r.challenges}
}

// together sends the requests at the same moment and counts the accepted.
func together(send ...func() *httptest.ResponseRecorder) (accepted int, statuses []int) {
	var wg sync.WaitGroup
	statuses = make([]int, len(send))
	start := make(chan struct{})
	for i, f := range send {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			statuses[i] = f().Code
		}()
	}
	close(start)
	wg.Wait()
	for _, s := range statuses {
		if s == http.StatusOK {
			accepted++
		}
	}
	return accepted, statuses
}

// A TOTP code is accepted by one replica only, whether it is offered to the
// other afterwards or at the same moment: the time step of the last accepted
// code is written with a compare-and-swap of the user record.
func TestTOTPCodeIsAcceptedOnceAcrossReplicas(t *testing.T) {
	r := twoProcesses(t)
	secret := r.a.addUser("alice", []string{"k9w:super-admin"}, true)
	if _, err := r.b.users.Get(context.Background(), "alice"); err != nil {
		t.Fatal(err)
	}
	body := func() string { return `{"code":"` + totpCode(t, secret, r.a.clock.Now()) + `"}` }
	pending := func(h *harness) *browser {
		br := h.browser()
		ok(t, br.login("alice", testPassword))
		return br
	}

	// One after the other.
	one, two := pending(r.a), pending(r.b)
	code := body()
	ok(t, one.post("/api/auth/totp", code))
	expect(t, two.post("/api/auth/totp", code), 401, "invalid_credentials")
	// Nor on a third try where it was accepted.
	expect(t, pending(r.a).post("/api/auth/totp", code), 401, "invalid_credentials")

	// At the same moment, a code for each round.
	for round := range 10 {
		r.a.clock.Advance(time.Minute)
		a, b := pending(r.a), pending(r.b)
		code := body()
		n, statuses := together(
			func() *httptest.ResponseRecorder { return a.post("/api/auth/totp", code) },
			func() *httptest.ResponseRecorder { return b.post("/api/auth/totp", code) },
		)
		if n != 1 {
			t.Fatalf("round %d: accepted %d times (%v)", round, n, statuses)
		}
	}

	// Step-up: two sessions, one on each, offer the same code.
	for round := range 5 {
		r.a.clock.Advance(time.Minute)
		a := r.a.browser()
		a.fullLogin("alice", secret)
		r.a.clock.Advance(time.Minute)
		b := r.b.browser()
		b.fullLogin("alice", secret)
		r.a.clock.Advance(time.Minute)
		code := body()
		n, statuses := together(
			func() *httptest.ResponseRecorder { return a.post("/api/auth/stepup", code) },
			func() *httptest.ResponseRecorder { return b.post("/api/auth/stepup", code) },
		)
		if n != 1 {
			t.Fatalf("step-up round %d: accepted %d times (%v)", round, n, statuses)
		}
		// And not for a later sign-in.
		expect(t, pending(r.b).post("/api/auth/totp", code), 401, "invalid_credentials")
	}
}
