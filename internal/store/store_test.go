package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestValidateUsername(t *testing.T) {
	tests := []struct {
		name string
		ok   bool
	}{
		{"alice", true},
		{"a", true},
		{"bob.smith", true},
		{"ops_1-x", true},
		{"9lives", true},
		{strings.Repeat("a", MaxUsernameLen), true},
		{"", false},
		{strings.Repeat("a", MaxUsernameLen+1), false},
		{"Alice", false},
		{"w9s:alice", false},
		{"system:masters", false},
		{"al ice", false},
		{"-alice", false},
		{"alice-", false},
		{".alice", false},
		{"..", false},
		{"alice/x", false},
		{"alicé", false},
		{"alice\n", false},
		{"a@b", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidateUsername(tt.name)
			if (err == nil) != tt.ok {
				t.Fatalf("ValidateUsername(%q) = %v, want ok=%v", tt.name, err, tt.ok)
			}
			if err != nil && !errors.Is(err, ErrInvalidUsername) {
				t.Fatalf("error %v is not ErrInvalidUsername", err)
			}
		})
	}
}

func newUser(name string) User {
	return User{Username: name, PasswordHash: "$argon2id$fake", Groups: []string{"w9s:viewer"}}
}

func TestUserStoreCRUD(t *testing.T) {
	ctx := context.Background()
	s := NewUserStore(NewMemoryBackend())

	if _, err := s.Get(ctx, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get missing: %v", err)
	}
	if err := s.Create(ctx, newUser("alice")); err != nil {
		t.Fatal(err)
	}
	if err := s.Create(ctx, newUser("alice")); !errors.Is(err, ErrExists) {
		t.Fatalf("Create duplicate: %v", err)
	}
	if err := s.Create(ctx, newUser("Bad Name")); !errors.Is(err, ErrInvalidUsername) {
		t.Fatalf("Create invalid: %v", err)
	}
	if err := s.Create(ctx, User{Username: "bob"}); err != nil {
		t.Fatal(err)
	}

	u, err := s.Get(ctx, "alice")
	if err != nil || u.Username != "alice" || u.Groups[0] != "w9s:viewer" {
		t.Fatalf("Get = %+v, %v", u, err)
	}
	bob, _ := s.Get(ctx, "bob")
	if bob.Groups == nil || bob.RecoveryCodeHashes == nil {
		t.Fatalf("nil slices should be stored as empty arrays: %+v", bob)
	}

	got, err := s.Update(ctx, "alice", func(u *User) error {
		u.SessionEpoch++
		u.Disabled = true
		return nil
	})
	if err != nil || got.SessionEpoch != 1 || !got.Disabled {
		t.Fatalf("Update = %+v, %v", got, err)
	}
	if u, _ := s.Get(ctx, "alice"); u.SessionEpoch != 1 {
		t.Fatalf("update not persisted: %+v", u)
	}

	list, err := s.List(ctx)
	if err != nil || len(list) != 2 || list[0].Username != "alice" || list[1].Username != "bob" {
		t.Fatalf("List = %+v, %v", list, err)
	}

	if err := s.Delete(ctx, "alice"); err != nil {
		t.Fatal(err)
	}
	if err := s.Delete(ctx, "alice"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete missing: %v", err)
	}
	for _, bad := range []string{"", "BAD", "x:y"} {
		if _, err := s.Get(ctx, bad); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Get(%q) = %v", bad, err)
		}
		if _, err := s.Update(ctx, bad, func(*User) error { return nil }); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Update(%q) = %v", bad, err)
		}
		if err := s.Delete(ctx, bad); !errors.Is(err, ErrNotFound) {
			t.Fatalf("Delete(%q) = %v", bad, err)
		}
	}
	if _, err := s.Update(ctx, "nobody", func(*User) error { return nil }); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Update missing: %v", err)
	}
}

func TestUpdateErrorsDoNotWrite(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	s := NewUserStore(b)
	if err := s.Create(ctx, newUser("alice")); err != nil {
		t.Fatal(err)
	}
	before, _ := b.Load(ctx)
	sentinel := errors.New("nope")
	if _, err := s.Update(ctx, "alice", func(u *User) error { u.Disabled = true; return sentinel }); !errors.Is(err, sentinel) {
		t.Fatalf("got %v", err)
	}
	if _, err := s.Update(ctx, "alice", func(u *User) error { u.Username = "mallory"; return nil }); err == nil {
		t.Fatal("rename accepted")
	}
	after, _ := b.Load(ctx)
	if before.Version != after.Version {
		t.Fatal("failed update wrote")
	}
}

func TestCorruptRecords(t *testing.T) {
	ctx := context.Background()
	for name, data := range map[string]map[string][]byte{
		"bad json":       {"alice": []byte("{")},
		"other username": {"alice": []byte(`{"username":"mallory"}`)},
	} {
		t.Run(name, func(t *testing.T) {
			b := NewMemoryBackend()
			snap, _ := b.Load(ctx)
			if err := b.Save(ctx, snap, data); err != nil {
				t.Fatal(err)
			}
			s := NewUserStore(b)
			if _, err := s.Get(ctx, "alice"); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("Get = %v", err)
			}
			if _, err := s.List(ctx); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("List = %v", err)
			}
			if _, err := s.Update(ctx, "alice", func(*User) error { return nil }); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("Update = %v", err)
			}
		})
	}
}

// racingBackend lets another writer slip in before the first n saves.
type racingBackend struct {
	*MemoryBackend
	mu     sync.Mutex
	races  int
	saves  int
	racing func()
}

func (r *racingBackend) Save(ctx context.Context, base Snapshot, data map[string][]byte) error {
	r.mu.Lock()
	r.saves++
	race := r.races > 0
	if race {
		r.races--
	}
	r.mu.Unlock()
	if race {
		r.racing()
	}
	return r.MemoryBackend.Save(ctx, base, data)
}

func TestUpdateRetriesOnConflict(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryBackend()
	base := NewUserStore(mem)
	if err := base.Create(ctx, newUser("alice")); err != nil {
		t.Fatal(err)
	}
	rb := &racingBackend{MemoryBackend: mem, races: 3}
	rb.racing = func() {
		// A concurrent writer (another process) bumps the epoch.
		if _, err := base.Update(ctx, "alice", func(u *User) error { u.SessionEpoch++; return nil }); err != nil {
			t.Error(err)
		}
	}
	s := NewUserStore(rb)
	calls := 0
	u, err := s.Update(ctx, "alice", func(u *User) error {
		calls++
		u.Disabled = true
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if calls != 4 || rb.saves != 4 {
		t.Fatalf("fn ran %d times, %d saves; want 4", calls, rb.saves)
	}
	// Both writers' changes survive.
	if !u.Disabled || u.SessionEpoch != 3 {
		t.Fatalf("got %+v", u)
	}
	if got, _ := base.Get(ctx, "alice"); !got.Disabled || got.SessionEpoch != 3 {
		t.Fatalf("stored %+v", got)
	}
}

func TestUpdateGivesUpAfterMaxRetries(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryBackend()
	base := NewUserStore(mem)
	if err := base.Create(ctx, newUser("alice")); err != nil {
		t.Fatal(err)
	}
	rb := &racingBackend{MemoryBackend: mem, races: 1000}
	rb.racing = func() { _ = base.Create(ctx, newUser(fmt.Sprintf("u%d", rb.saves))) }
	s := NewUserStore(rb)
	if _, err := s.Update(ctx, "alice", func(*User) error { return nil }); !errors.Is(err, ErrConflict) {
		t.Fatalf("got %v", err)
	}
	if rb.saves != maxRetries {
		t.Fatalf("saves = %d", rb.saves)
	}
}

func TestConcurrentUpdatesAllApply(t *testing.T) {
	ctx := context.Background()
	s := NewUserStore(NewMemoryBackend())
	if err := s.Create(ctx, newUser("alice")); err != nil {
		t.Fatal(err)
	}
	// Few enough writers that the retry budget is not exhausted.
	const n = 5
	var wg sync.WaitGroup
	for range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.Update(ctx, "alice", func(u *User) error { u.SessionEpoch++; return nil }); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if u, _ := s.Get(ctx, "alice"); u.SessionEpoch != n {
		t.Fatalf("epoch = %d, want %d", u.SessionEpoch, n)
	}
}

type failingBackend struct{ err error }

func (f failingBackend) Load(context.Context) (Snapshot, error) { return Snapshot{}, f.err }
func (f failingBackend) Save(context.Context, Snapshot, map[string][]byte) error {
	return f.err
}

func TestBackendErrorsPropagate(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")
	s := NewUserStore(failingBackend{boom})
	if _, err := s.Get(ctx, "alice"); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := s.List(ctx); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if err := s.Create(ctx, newUser("alice")); !errors.Is(err, boom) {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateKeys(ctx, failingBackend{boom}); !errors.Is(err, boom) {
		t.Fatal(err)
	}
}

func TestUserClone(t *testing.T) {
	u := User{Groups: []string{"a"}, RecoveryCodeHashes: []string{"h"}}
	c := u.Clone()
	c.Groups[0], c.RecoveryCodeHashes[0] = "x", "y"
	if u.Groups[0] != "a" || u.RecoveryCodeHashes[0] != "h" {
		t.Fatal("Clone shares slices")
	}
}

func TestLoadOrCreateKeys(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	k1, err := LoadOrCreateKeys(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(k1.TOTP) != KeySize || len(k1.CSRF) != KeySize || len(k1.Session) != 1 || len(k1.Session[0]) != KeySize {
		t.Fatalf("bad keys: %d %d %d", len(k1.TOTP), len(k1.CSRF), len(k1.Session))
	}
	if bytes.Equal(k1.TOTP, k1.CSRF) || bytes.Equal(k1.TOTP, k1.Session[0]) {
		t.Fatal("keys are not independent")
	}
	snap1, _ := b.Load(ctx)
	k2, err := LoadOrCreateKeys(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	snap2, _ := b.Load(ctx)
	if !bytes.Equal(k1.TOTP, k2.TOTP) || !bytes.Equal(k1.Session[0], k2.Session[0]) || snap1.Version != snap2.Version {
		t.Fatal("second start changed keys or wrote")
	}

	// Rotation: the old session key moves to session-key-previous.
	data := map[string][]byte{keyTOTP: k1.TOTP, keyCSRF: k1.CSRF, keySessionPrevious: k1.Session[0]}
	if err := b.Save(ctx, snap2, data); err != nil {
		t.Fatal(err)
	}
	k3, err := LoadOrCreateKeys(ctx, b)
	if err != nil {
		t.Fatal(err)
	}
	if len(k3.Session) != 2 || !bytes.Equal(k3.Session[1], k1.Session[0]) || bytes.Equal(k3.Session[0], k1.Session[0]) {
		t.Fatal("rotation did not keep the previous key")
	}
	if !bytes.Equal(k3.TOTP, k1.TOTP) {
		t.Fatal("TOTP key replaced")
	}
}

func TestLoadOrCreateKeysRefusesBadKeys(t *testing.T) {
	ctx := context.Background()
	for _, k := range []string{keyTOTP, keySession, keyCSRF, keySessionPrevious} {
		t.Run(k, func(t *testing.T) {
			b := NewMemoryBackend()
			snap, _ := b.Load(ctx)
			_ = b.Save(ctx, snap, map[string][]byte{k: []byte("short")})
			if _, err := LoadOrCreateKeys(ctx, b); !errors.Is(err, ErrCorrupt) {
				t.Fatalf("got %v", err)
			}
			// The bad key is still there: nothing was overwritten.
			snap, _ = b.Load(ctx)
			if string(snap.Data[k]) != "short" {
				t.Fatal("key overwritten")
			}
		})
	}
}

func TestLoadOrCreateKeysRace(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	const n = 8
	keys := make([]*Keys, n)
	var wg sync.WaitGroup
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			k, err := LoadOrCreateKeys(ctx, b)
			if err != nil {
				t.Error(err)
				return
			}
			keys[i] = k
		}()
	}
	wg.Wait()
	for i := 1; i < n; i++ {
		if keys[i] == nil || !bytes.Equal(keys[i].TOTP, keys[0].TOTP) || !bytes.Equal(keys[i].Session[0], keys[0].Session[0]) {
			t.Fatal("racing starts ended with different keys")
		}
	}
}

func TestLoadOrCreateKeysLosesRace(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryBackend()
	var winner *Keys
	rb := &racingBackend{MemoryBackend: mem, races: 1}
	rb.racing = func() {
		var err error
		if winner, err = LoadOrCreateKeys(ctx, mem); err != nil {
			t.Error(err)
		}
	}
	k, err := LoadOrCreateKeys(ctx, rb)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(k.TOTP, winner.TOTP) || !bytes.Equal(k.CSRF, winner.CSRF) {
		t.Fatal("loser did not adopt the winner's keys")
	}
}

func TestLoadOrCreateKeysConflictForever(t *testing.T) {
	ctx := context.Background()
	mem := NewMemoryBackend()
	rb := &racingBackend{MemoryBackend: mem, races: 1000}
	rb.racing = func() {
		snap, _ := mem.Load(ctx)
		_ = mem.Save(ctx, snap, map[string][]byte{})
	}
	if _, err := LoadOrCreateKeys(ctx, rb); !errors.Is(err, ErrConflict) {
		t.Fatalf("got %v", err)
	}
}
