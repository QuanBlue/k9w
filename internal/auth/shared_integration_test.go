//go:build integration

// Two services share their sign-in state through real Secrets, as two pods do.
// Run against a real cluster with a ServiceAccount that has only get/update on
// the Secrets k9w-users, k9w-keys, k9w-logins, k9w-activity and k9w-challenges,
// all pre-created empty (hack/replicas-it.sh sets this up in a kind cluster):
//
//	K9W_IT_HOST=https://127.0.0.1:6443 K9W_IT_TOKEN=... K9W_IT_CA=/path/ca.crt \
//	K9W_IT_NS=k9w-ha-test go test -tags integration -run Integration ./internal/auth/

package auth

import (
	"context"
	"errors"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/store"
)

// counting counts the writes the API server refused as conflicting.
type counting struct {
	store.Backend
	conflicts *atomic.Int64
}

func (c counting) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	err := c.Backend.Save(ctx, base, data)
	if errors.Is(err, store.ErrConflict) {
		c.conflicts.Add(1)
	}
	return err
}

// itReplica is one service with its own clients of the shared Secrets.
func itReplica(t *testing.T, cfg *rest.Config, ns string, conflicts *atomic.Int64) *harness {
	t.Helper()
	backend := func(name string) store.Backend {
		b, err := store.NewSecretBackend(cfg, ns, name)
		if err != nil {
			t.Fatal(err)
		}
		return counting{b, conflicts}
	}
	keysBackend := backend(store.KeysSecretName)
	keys, err := store.LoadOrCreateKeys(context.Background(), keysBackend)
	if err != nil {
		t.Fatal(err)
	}
	users := store.NewUserStore(backend(store.UsersSecretName))
	h := newHarness(t, func(o *Options) {
		o.Users, o.Keys, o.Now = users, keys, time.Now
		o.Revocations = store.NewRevocations(keysBackend)
		o.Shared = &Shared{Replicas: 2, Logins: backend(store.LoginsSecretName), Activity: backend(store.ActivitySecretName),
			Challenges: backend(store.ChallengesSecretName), LoginGap: -1}
		o.RateLimits = RateLimits{IPBurst: 1000}
		o.MaxConcurrentHashes = 8
	})
	h.users, h.keys = users, keys
	t.Cleanup(h.svc.Close)
	return h
}

// itSignIn signs in on h. The harness makes TOTP codes with its own clock,
// which is set to the real time first.
func itSignIn(h *harness, name, secret string) *browser {
	h.t.Helper()
	h.clock.mu.Lock()
	h.clock.t = time.Now()
	h.clock.mu.Unlock()
	br := h.browser()
	br.fullLogin(name, secret)
	return br
}

func TestIntegrationReplicas(t *testing.T) {
	host, token, ca, ns := os.Getenv("K9W_IT_HOST"), os.Getenv("K9W_IT_TOKEN"), os.Getenv("K9W_IT_CA"), os.Getenv("K9W_IT_NS")
	if host == "" || token == "" || ns == "" {
		t.Skip("K9W_IT_* not set")
	}
	cfg := &rest.Config{Host: host, BearerToken: token, TLSClientConfig: rest.TLSClientConfig{CAFile: ca}}
	ctx := context.Background()
	var conflicts atomic.Int64
	a := itReplica(t, cfg, ns, &conflicts)
	b := itReplica(t, cfg, ns, &conflicts)
	both := []*harness{a, b}

	suffix := strconv.FormatInt(time.Now().UnixNano(), 36)
	user := func(prefix string) (string, string) {
		name := "it-" + prefix + "-" + suffix
		secret := a.addUser(name, []string{"k9w:viewer"}, true)
		t.Cleanup(func() { _ = a.users.Delete(context.Background(), name) })
		return name, secret
	}
	// within waits until ok, at most for the bound docs/security.md states.
	within := func(t *testing.T, what string, ok func() bool) {
		t.Helper()
		const bound = 5 * time.Second
		start := time.Now()
		for !ok() {
			if time.Since(start) > bound {
				t.Fatalf("%s: not within %s", what, bound)
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Logf("%s after %s", what, time.Since(start).Round(time.Millisecond))
	}

	t.Run("logout", func(t *testing.T) {
		a.t, b.t = t, t
		name, secret := user("out")
		br := itSignIn(a, name, secret)
		if code := br.status(t, b); code != http.StatusOK {
			t.Fatalf("the other replica refuses the session: %d", code)
		}
		stolen := *br
		if rr := br.on(a).post("/api/auth/logout", "{}"); rr.Code != http.StatusOK {
			t.Fatalf("logout: %d %s", rr.Code, rr.Body)
		}
		within(t, "logout seen by the other replica", func() bool {
			c := stolen
			return c.status(t, b) == http.StatusUnauthorized
		})
	})

	t.Run("logout everywhere", func(t *testing.T) {
		a.t, b.t = t, t
		name, secret := user("all")
		br := itSignIn(a, name, secret)
		if code := br.status(t, b); code != http.StatusOK {
			t.Fatalf("the other replica refuses the session: %d", code)
		}
		stolen := *br
		if rr := br.on(a).post("/api/auth/logout-all", "{}"); rr.Code != http.StatusOK {
			t.Fatalf("logout-all: %d %s", rr.Code, rr.Body)
		}
		within(t, "logout-all seen by the other replica", func() bool {
			c := stolen
			return c.status(t, b) == http.StatusUnauthorized
		})
	})

	t.Run("concurrent logouts", func(t *testing.T) {
		a.t, b.t = t, t
		var sessions []browser
		for i := range 8 {
			name, secret := user("many" + strconv.Itoa(i))
			sessions = append(sessions, *itSignIn(both[i%2], name, secret))
		}
		var wg sync.WaitGroup
		for i := range sessions {
			br := sessions[i]
			wg.Go(func() {
				if rr := br.on(both[i%2]).post("/api/auth/logout", "{}"); rr.Code != http.StatusOK {
					t.Errorf("logout: %d %s", rr.Code, rr.Body)
				}
			})
		}
		wg.Wait()
		for i := range sessions {
			for _, h := range both {
				within(t, "session "+strconv.Itoa(i)+" revoked", func() bool {
					c := sessions[i]
					return c.status(t, h) == http.StatusUnauthorized
				})
			}
		}
	})

	t.Run("lockout", func(t *testing.T) {
		a.t, b.t = t, t
		name, _ := user("lock")
		for i := range 3 {
			expect(t, both[i%2].browser().login(name, wrongPassword), http.StatusUnauthorized, "invalid_credentials")
		}
		for _, h := range both {
			expect(t, h.browser().login(name, testPassword), http.StatusTooManyRequests, "locked")
		}
	})

	t.Run("parallel guesses", func(t *testing.T) {
		a.t, b.t = t, t
		name, _ := user("burst")
		var wg sync.WaitGroup
		var tried atomic.Int64
		for i := range 24 {
			wg.Go(func() {
				rr := both[i%2].browser().login(name, wrongPassword)
				switch errCode(rr) {
				case "invalid_credentials":
					tried.Add(1)
				case "locked", "busy":
				default:
					t.Errorf("%d %s", rr.Code, rr.Body)
				}
			})
		}
		wg.Wait()
		if n, limit := tried.Load(), int64(2*(RateLimits{}.withDefaults().freeFailures()+1)); n == 0 || n > limit {
			t.Fatalf("%d passwords were checked; at most %d may be", n, limit)
		}
	})

	t.Run("passkey across replicas", func(t *testing.T) {
		a.t, b.t = t, t
		name, secret := user("key")
		br := itSignIn(a, name, secret)
		k := newSoftKey(t)
		o := parseOptions(t, br.on(a).post(pathRegisterBegin, `{}`))
		ok(t, br.on(b).post(pathRegisterFinish, registerBody("it", k.attest(o), "")))
		pending := a.browser()
		ok(t, pending.login(name, testPassword))
		// A replica may know the user as before the registration for a moment.
		within(t, "the new passkey offered by the other replica", func() bool {
			rr := pending.on(a).post(pathLoginBegin, `{}`)
			if rr.Code != http.StatusOK {
				return false
			}
			o = parseOptions(t, rr)
			return true
		})
		cred, cookie := k.assert(o), pending.cookie
		ok(t, pending.on(b).post(pathLoginFinish, assertionBody(cred)))
		replay := a.browser()
		replay.cookie = cookie
		expect(t, replay.post(pathLoginFinish, assertionBody(cred)), http.StatusUnauthorized, "challenge_expired")
	})

	t.Run("activity and names", func(t *testing.T) {
		// Closing writes what is pending.
		a.svc.Close()
		b.svc.Close()
		for secret, key := range map[string]string{store.ActivitySecretName: activityDataKey, store.LoginsSecretName: loginsDataKey} {
			be, err := store.NewSecretBackend(cfg, ns, secret)
			if err != nil {
				t.Fatal(err)
			}
			snap, err := be.Load(ctx)
			if err != nil {
				t.Fatal(err)
			}
			if len(snap.Data[key]) == 0 {
				t.Errorf("%s holds nothing", secret)
			}
			if strings.Contains(string(snap.Data[key]), suffix) {
				t.Errorf("%s names a user", secret)
			}
		}
	})

	t.Run("other secrets are refused", func(t *testing.T) {
		other, err := store.NewSecretBackend(cfg, ns, "some-other-secret")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := other.Load(ctx); err == nil || !strings.Contains(err.Error(), "403") {
			t.Fatalf("other secret: %v", err)
		}
	})

	t.Logf("%d writes were answered 409 and retried", conflicts.Load())
}
