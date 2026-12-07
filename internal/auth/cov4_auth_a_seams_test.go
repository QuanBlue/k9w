package auth

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/store"
)

// c4ASet replaces *p until the test ends.
func c4ASet[T any](t *testing.T, p *T, v T) {
	t.Helper()
	prev := *p
	*p = v
	t.Cleanup(func() { *p = prev })
}

func c4AFailCookie(t *testing.T) {
	t.Helper()
	c4ASet(t, &setCookieFn, func(*Service, http.ResponseWriter, payload, time.Time) error { return errC4ANoEntropy })
}

func TestC4ASignInAnswersACookieThatCannotBeMade(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	c4AFailCookie(t)
	expect(t, b.login("alice", testPassword), http.StatusInternalServerError, errInternal.Code)
	setCookieFn = (*Service).setCookie
	if rr := b.login("alice", testPassword); rr.Code != http.StatusOK {
		t.Fatalf("login: %d", rr.Code)
	}
	c4AFailCookie(t)
	expect(t, b.post("/api/auth/totp", `{"code":"`+totpCode(t, secret, h.clock.Now())+`"}`), http.StatusInternalServerError, errInternal.Code)
}

func TestC4AEnrollLinkAnswersACookieThatCannotBeMade(t *testing.T) {
	h := newHarness(t, nil)
	token := c4AEnrollLinkUser(t, h, "bob", []string{"k9w:viewer"})
	c4AFailCookie(t)
	expect(t, h.browser().post("/api/auth/enroll-link", `{"token":"`+token+`","password":"`+testPassword+`"}`), http.StatusInternalServerError, errInternal.Code)
}

func TestC4AEnrollLinkAnswersAPasswordThatCannotBeHashed(t *testing.T) {
	h := newHarness(t, nil)
	token := c4AEnrollLinkUser(t, h, "bob", []string{"k9w:viewer"})
	c4ASet(t, &hashPasswordFn, func(string, PasswordParams) (string, error) { return "", errC4ANoEntropy })
	expect(t, h.browser().post("/api/auth/enroll-link", `{"token":"`+token+`","password":"`+testPassword+`"}`), http.StatusInternalServerError, errInternal.Code)
	if h.user("bob").Enroll == nil {
		t.Fatal("the link was used")
	}
}

func TestC4AEnrollFailsWhereRandomnessFails(t *testing.T) {
	t.Run("the secret of the start", func(t *testing.T) {
		f := c4AEnrollFixture(t, nil)
		f.p.Pending = ""
		c4ASet(t, &newTOTPKeyFn, func(string, string) (string, string, error) { return "", "", errC4ANoEntropy })
		if err := f.h.svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(f.h.svc, "POST", "", f.p)); !errors.Is(err, errC4ANoEntropy) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("the cookie of the start", func(t *testing.T) {
		f := c4AEnrollFixture(t, nil)
		c4AFailCookie(t)
		if err := f.h.svc.handleEnroll(httptest.NewRecorder(), c4ACookieReq(f.h.svc, "POST", "", f.p)); !errors.Is(err, errC4ANoEntropy) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("the recovery codes", func(t *testing.T) {
		f := c4AEnrollFixture(t, nil)
		c4ASet(t, &newRecoveryCodesFn, func(string) ([]string, []string, error) { return nil, nil, errC4ANoEntropy })
		if err := f.confirm(); !errors.Is(err, errC4ANoEntropy) {
			t.Fatalf("got %v", err)
		}
		if f.h.user("alice").TOTP.Enabled {
			t.Fatal("TOTP was enabled without recovery codes")
		}
	})
	t.Run("the cookie of the confirmation", func(t *testing.T) {
		f := c4AEnrollFixture(t, nil)
		c4AFailCookie(t)
		if err := f.confirm(); !errors.Is(err, errC4ANoEntropy) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestC4AStepUpFailsWhenTheNewCookieCannotBeMade(t *testing.T) {
	h, _, p := c4AFullSession(t, nil)
	svc := h.svc
	c4AFailCookie(t)
	ip := netip.MustParseAddr("192.0.2.10")
	rr := httptest.NewRecorder()
	err := svc.completeStepUp(rr, c4ACookieReq(svc, "POST", "{}", p), svc.sessionAttempt(rr, p, ip), Session{Username: "bob", p: p}, ip, h.clock.Now(), "")
	if !errors.Is(err, errC4ANoEntropy) {
		t.Fatalf("got %v", err)
	}
}

func TestC4ACLIPasswordsThatCannotBeHashed(t *testing.T) {
	_, base, deps := c4ACLIUsers(t)
	c4ACLIAddUser(t, base, store.User{Username: "bob", Groups: []string{"k9w:viewer"}})
	c4ASet(t, &hashPasswordFn, func(string, PasswordParams) (string, error) { return "", errC4ANoEntropy })
	if r := runCLI(t, deps, testPassword+"\n", "passwd", "bob"); r.code != 1 || !strings.Contains(r.stderr, errC4ANoEntropy.Error()) {
		t.Fatalf("passwd: %d %q", r.code, r.stderr)
	}
	if r := runCLI(t, deps, testPassword+"\n", "add", "ann", "--group", "k9w:viewer", "--password"); r.code != 1 || !strings.Contains(r.stderr, errC4ANoEntropy.Error()) {
		t.Fatalf("add: %d %q", r.code, r.stderr)
	}
	if _, err := base.Get(context.Background(), "ann"); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("an account without a password was made: %v", err)
	}
}

// --- the Secrets of a pod -------------------------------------------------------

var c4ADefaultCLIBackends = cliBackends

func c4ASecret(t *testing.T, name string) *store.SecretBackend {
	t.Helper()
	b, err := store.NewSecretBackend(&rest.Config{Host: "http://127.0.0.1:1"}, "k9w", name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestC4ACLIBackendsInAPodAreTheSecretsOfItsNamespace(t *testing.T) {
	users, keys, logins := c4ASecret(t, store.UsersSecretName), c4ASecret(t, store.KeysSecretName), c4ASecret(t, store.LoginsSecretName)
	c4ASet(t, &inClusterBackends, func(ns string) (*store.SecretBackend, *store.SecretBackend, error) {
		if ns != "" {
			t.Errorf("namespace %q", ns)
		}
		return users, keys, nil
	})
	c4ASet(t, &inClusterSecretBackend, func(ns, name string) (*store.SecretBackend, error) {
		if ns != "" || name != store.LoginsSecretName {
			t.Errorf("namespace %q secret %q", ns, name)
		}
		return logins, nil
	})
	ub, kb, lb, err := c4ADefaultCLIBackends("")
	if err != nil || ub != store.Backend(users) || kb != store.Backend(keys) || lb != store.Backend(logins) {
		t.Fatalf("%v %v %v %v", ub, kb, lb, err)
	}

	boom := errors.New("test: no access to the Secret")
	c4ASet(t, &inClusterSecretBackend, func(string, string) (*store.SecretBackend, error) { return nil, boom })
	if _, _, _, err := c4ADefaultCLIBackends(""); !errors.Is(err, boom) {
		t.Fatalf("logins Secret: %v", err)
	}

	c4ASet(t, &inClusterBackends, func(string) (*store.SecretBackend, *store.SecretBackend, error) { return nil, nil, boom })
	if _, _, _, err := c4ADefaultCLIBackends(""); !errors.Is(err, boom) || !strings.Contains(err.Error(), "not in a cluster") {
		t.Fatalf("no cluster: %v", err)
	}
}

func TestC4ACLIBackendsOfAFileAreFilesNextToIt(t *testing.T) {
	ub, kb, lb, err := c4ADefaultCLIBackends(t.TempDir() + "/users.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range []store.Backend{ub, kb, lb} {
		if _, ok := b.(*store.FileBackend); !ok {
			t.Fatalf("%T", b)
		}
	}
}

func TestC4ARememberDeviceSetsNoCookieForAnEntryThatCannotBeEncoded(t *testing.T) {
	h := newHarness(t, nil)
	c4ASet(t, &deviceMarshal, func(any) ([]byte, error) { return nil, errC4ANoEntropy })
	w := httptest.NewRecorder()
	h.svc.rememberDevice(w, httptest.NewRequest(http.MethodPost, "/x", nil), store.User{Username: "alice", ID: "id", SessionEpoch: 1}, h.clock.Now())
	if len(w.Result().Cookies()) != 0 {
		t.Fatalf("cookies %v", w.Result().Cookies())
	}
}

func TestC4AOpenUsersReportsAStoreThatCannotBeMade(t *testing.T) {
	c4ACLIBackends(t, store.NewMemoryBackend(), store.NewMemoryBackend(), store.NewMemoryBackend(), nil)
	c4ASet(t, &newCLIUserStore, func(store.Backend, *store.Keys, func(string)) (*store.UserStore, error) { return nil, errC4ANoEntropy })
	if _, err := openUsers(""); !errors.Is(err, errC4ANoEntropy) {
		t.Fatalf("got %v", err)
	}
}
