//go:build integration

// Run against a real cluster with a ServiceAccount that has only get/update
// on the Secrets k9w-users and k9w-keys, both pre-created empty:
//
//	K9W_IT_HOST=https://127.0.0.1:6443 K9W_IT_TOKEN=... K9W_IT_CA=/path/ca.crt \
//	K9W_IT_NS=k9w-c-test go test -tags integration -run Integration ./internal/store/
package store

import (
	"bytes"
	"context"
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/rest"
)

func itConfig(t *testing.T) (*rest.Config, string) {
	host, tok, ca, ns := os.Getenv("K9W_IT_HOST"), os.Getenv("K9W_IT_TOKEN"), os.Getenv("K9W_IT_CA"), os.Getenv("K9W_IT_NS")
	if host == "" || tok == "" || ns == "" {
		t.Skip("K9W_IT_* not set")
	}
	return &rest.Config{Host: host, BearerToken: tok, TLSClientConfig: rest.TLSClientConfig{CAFile: ca}}, ns
}

func TestIntegrationSecretStore(t *testing.T) {
	ctx := context.Background()
	cfg, ns := itConfig(t)

	kb, err := NewSecretBackend(cfg, ns, KeysSecretName)
	if err != nil {
		t.Fatal(err)
	}
	k1, err := LoadOrCreateKeys(ctx, kb)
	if err != nil {
		t.Fatalf("first start: %v", err)
	}
	k2, err := LoadOrCreateKeys(ctx, kb)
	if err != nil || !bytes.Equal(k1.TOTP, k2.TOTP) || !bytes.Equal(k1.Session[0], k2.Session[0]) || !bytes.Equal(k1.CSRF, k2.CSRF) {
		t.Fatalf("second start changed keys: %v", err)
	}
	t.Log("keys generated on first start and reused on second")

	ub, err := NewSecretBackend(cfg, ns, UsersSecretName)
	if err != nil {
		t.Fatal(err)
	}
	s := NewUserStore(ub)
	_ = s.Delete(ctx, "it-alice")
	if err := s.Create(ctx, User{Username: "it-alice", PasswordHash: "$argon2id$fake", Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatalf("create: %v", err)
	}
	if err := s.Create(ctx, User{Username: "it-alice"}); !errors.Is(err, ErrExists) {
		t.Fatalf("duplicate: %v", err)
	}

	stale, err := ub.Load(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Update(ctx, "it-alice", func(u *User) error { u.Disabled = true; return nil }); err != nil {
		t.Fatalf("update: %v", err)
	}
	if err := ub.Save(ctx, stale, map[string][]byte{}); !errors.Is(err, ErrConflict) {
		t.Fatalf("stale PUT: %v", err)
	}
	t.Log("stale resourceVersion rejected with 409 -> ErrConflict")

	// Concurrent writers: each Update retries until it lands.
	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Update(ctx, "it-alice", func(u *User) error { u.SessionEpoch++; return nil }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	u, err := s.Get(ctx, "it-alice")
	if err != nil || u.SessionEpoch != 4 || !u.Disabled {
		t.Fatalf("after concurrent updates: %+v %v", u, err)
	}
	t.Log("4 concurrent updates all applied via retry")
	if err := s.Delete(ctx, "it-alice"); err != nil {
		t.Fatal(err)
	}

	// RBAC: any other Secret is forbidden, so is creating one.
	other, _ := NewSecretBackend(cfg, ns, "some-other-secret")
	_, err = other.Load(ctx)
	if err == nil || !strings.Contains(err.Error(), "403") {
		t.Fatalf("other secret: %v", err)
	}
	t.Logf("other secret: %v", err)
}

// With the keys Secret absent, the SA (get by name allowed) sees 404 and the
// store reports that the chart must create it; it does not try to create.
func TestIntegrationMissingSecret(t *testing.T) {
	if os.Getenv("K9W_IT_EXPECT_MISSING") == "" {
		t.Skip("K9W_IT_EXPECT_MISSING not set")
	}
	cfg, ns := itConfig(t)
	kb, _ := NewSecretBackend(cfg, ns, KeysSecretName)
	_, err := LoadOrCreateKeys(context.Background(), kb)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("got %v", err)
	}
	t.Logf("missing secret: %v", err)
}

// Several processes starting at once on an empty keys Secret agree on keys.
func TestIntegrationKeysRace(t *testing.T) {
	if os.Getenv("K9W_IT_RACE") == "" {
		t.Skip("K9W_IT_RACE not set")
	}
	cfg, ns := itConfig(t)
	const n = 4
	keys := make([]*Keys, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			kb, _ := NewSecretBackend(cfg, ns, KeysSecretName)
			k, err := LoadOrCreateKeys(context.Background(), kb)
			if err != nil {
				t.Error(err)
				return
			}
			keys[i] = k
		}()
	}
	wg.Wait()
	for i := 1; i < n; i++ {
		if keys[i] == nil || !bytes.Equal(keys[i].TOTP, keys[0].TOTP) {
			t.Fatal("racing starts disagree on keys")
		}
	}
	t.Log("4 racing first starts converged on one key set")
}
