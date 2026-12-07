package store

import (
	"context"
	"crypto/cipher"
	"errors"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/roles"
)

func c4StoreKey() []byte {
	k := make([]byte, KeySize)
	for i := range k {
		k[i] = byte(i + 7)
	}
	return k
}

func c4StoreFailSign(t *testing.T, err error) {
	t.Helper()
	old := integritySign
	integritySign = func([]byte, string, any) (string, error) { return "", err }
	t.Cleanup(func() { integritySign = old })
}

func c4StoreSigned(t *testing.T, b Backend, migrating bool) *UserStore {
	t.Helper()
	s, err := NewSignedUserStore(b, IntegrityOptions{Key: c4StoreKey(), Migrating: migrating})
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestC4Store_SealCipherAndRandFailures(t *testing.T) {
	boom := errors.New("boom")
	key := c4StoreKey()

	oldC := aesNewCipher
	aesNewCipher = func([]byte) (cipher.Block, error) { return nil, boom }
	if _, err := Seal(key, nil, []byte("x")); !errors.Is(err, boom) {
		t.Fatalf("Seal cipher err = %v", err)
	}
	if _, err := Open(key, nil, make([]byte, 64)); !errors.Is(err, boom) {
		t.Fatalf("Open cipher err = %v", err)
	}
	aesNewCipher = oldC

	oldR := randRead
	randRead = func([]byte) (int, error) { return 0, boom }
	t.Cleanup(func() { randRead = oldR })
	if _, err := Seal(key, nil, []byte("x")); !errors.Is(err, boom) {
		t.Fatalf("Seal rand err = %v", err)
	}
}

func TestC4Store_SigningFailureStopsEveryWriter(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("sign failed")

	// Create / Update on a signed store.
	b := NewMemoryBackend()
	s := c4StoreSigned(t, b, false)
	if err := s.Create(ctx, newUser("alice")); err != nil {
		t.Fatal(err)
	}
	legacy := newUser("carol")
	legacy.Groups = []string{roles.LegacyAdmin}
	if err := s.Create(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	// A record without a MAC, for the integrity migration.
	if err := NewUserStore(b).Create(ctx, newUser("dave")); err != nil {
		t.Fatal(err)
	}
	snapBefore, _ := b.Load(ctx)

	c4StoreFailSign(t, boom)
	if err := s.Create(ctx, newUser("bob")); !errors.Is(err, boom) {
		t.Fatalf("Create err = %v", err)
	}
	if _, err := s.Update(ctx, "alice", func(u *User) error { u.Disabled = true; return nil }); !errors.Is(err, boom) {
		t.Fatalf("Update err = %v", err)
	}
	if _, err := s.MigrateGroupNames(ctx); !errors.Is(err, boom) {
		t.Fatalf("MigrateGroupNames err = %v", err)
	}
	m := c4StoreSigned(t, b, true)
	if _, err := m.MigrateIntegrity(ctx); !errors.Is(err, boom) {
		t.Fatalf("MigrateIntegrity err = %v", err)
	}
	snapAfter, _ := b.Load(ctx)
	if snapAfter.Version != snapBefore.Version {
		t.Fatalf("a failed write changed the backend: %s -> %s", snapBefore.Version, snapAfter.Version)
	}

	// RestampUsers with a key signs each record.
	data := map[string][]byte{"alice": []byte(`{"username":"alice","id":"a1"}`)}
	if _, err := RestampUsers(data, nil, c4StoreKey()); !errors.Is(err, boom) {
		t.Fatalf("RestampUsers err = %v", err)
	}
}

func TestC4Store_RestampRandFailure(t *testing.T) {
	boom := errors.New("no entropy")
	old := randRead
	randRead = func([]byte) (int, error) { return 0, boom }
	t.Cleanup(func() { randRead = old })
	// The account is not stored now, so its epoch jumps by a random amount.
	data := map[string][]byte{"alice": []byte(`{"username":"alice","id":"a1"}`)}
	if _, err := RestampUsers(data, nil, nil); !errors.Is(err, boom) {
		t.Fatalf("err = %v", err)
	}
}

func TestC4Store_MigrateGroupNamesCorruptRecord(t *testing.T) {
	ctx := context.Background()
	b := NewMemoryBackend()
	s := NewUserStore(b)
	legacy := newUser("alice")
	legacy.Groups = []string{roles.LegacyAdmin}
	if err := s.Create(ctx, legacy); err != nil {
		t.Fatal(err)
	}
	// The scan skips what it cannot read; the write pass refuses it.
	snap, _ := b.Load(ctx)
	data := map[string][]byte{"bob": []byte("{bad")}
	for k, v := range snap.Data {
		data[k] = v
	}
	if err := b.Save(ctx, snap, data); err != nil {
		t.Fatal(err)
	}
	if _, err := s.MigrateGroupNames(ctx); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("err = %v, want ErrCorrupt", err)
	}
}

func TestC4Store_CheckUsersRefusals(t *testing.T) {
	_, err := CheckUsers(map[string][]byte{"alice": []byte(`{"username":"alice","schema":99}`)}, nil, false)
	if !errors.Is(err, ErrNewerSchema) {
		t.Fatalf("newer schema err = %v", err)
	}
	// Parses as a schema/MAC header but not as a user.
	_, err = CheckUsers(map[string][]byte{"alice": []byte(`{"username":"alice","id":5}`)}, nil, false)
	if !errors.Is(err, ErrCorrupt) {
		t.Fatalf("undecodable record err = %v", err)
	}
}

func TestC4Store_LoadOrCreateKeysEdges(t *testing.T) {
	ctx := context.Background()
	boom := errors.New("boom")

	// A backend that reports no data at all still gets a full key set.
	k, err := LoadOrCreateKeys(ctx, &covFailingBackend{})
	if err != nil || len(k.TOTP) != KeySize || len(k.Session) != 1 {
		t.Fatalf("keys = %+v, %v", k, err)
	}

	// A failing random source is reported, nothing is saved.
	old := randRead
	randRead = func([]byte) (int, error) { return 0, boom }
	_, err = LoadOrCreateKeys(ctx, &covFailingBackend{})
	randRead = old
	if !errors.Is(err, boom) {
		t.Fatalf("rand err = %v", err)
	}

	// A save error other than a conflict ends the call.
	if _, err := LoadOrCreateKeys(ctx, &covFailingBackend{saveErr: boom}); !errors.Is(err, boom) {
		t.Fatalf("save err = %v", err)
	}
}

func TestC4Store_RevocationEdges(t *testing.T) {
	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0)
	b := NewMemoryBackend()
	r := NewRevocations(b)
	late, early := now.Add(2*time.Hour), now.Add(time.Hour)
	if err := r.Revoke(ctx, "sess-1", Revocation{Expires: late, User: "alice"}, now); err != nil {
		t.Fatal(err)
	}
	// Revoking again with an earlier expiry keeps the later one.
	if err := r.Revoke(ctx, "sess-1", Revocation{Expires: early}, now); err != nil {
		t.Fatal(err)
	}
	m, err := r.Load(ctx, now)
	if err != nil {
		t.Fatal(err)
	}
	got := m[SessionRef("sess-1")]
	if !got.Expires.Equal(late) || got.User != "alice" {
		t.Fatalf("revocation = %+v, want expiry %v and user alice", got, late)
	}

	// An encoding failure is returned and nothing is stored.
	boom := errors.New("boom")
	old := jsonMarshal
	jsonMarshal = func(any) ([]byte, error) { return nil, boom }
	err = r.Revoke(ctx, "sess-2", Revocation{Expires: late}, now)
	jsonMarshal = old
	if !errors.Is(err, boom) {
		t.Fatalf("marshal err = %v", err)
	}

	// A backend that conflicts on every write ends in ErrConflict.
	always := &covFailingBackend{saveErr: ErrConflict}
	if err := NewRevocations(always).Revoke(ctx, "sess-3", Revocation{Expires: late}, now); !errors.Is(err, ErrConflict) {
		t.Fatalf("conflict err = %v", err)
	}
}

type c4StoreListOnly struct{ Users }

func (c4StoreListOnly) List(context.Context) ([]User, error) {
	// Years above 9999 cannot be encoded as JSON.
	return []User{{Username: "a", Enroll: &EnrollLink{Expires: time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)}}}, nil
}

func TestC4Store_UsersSizeEncodeFailure(t *testing.T) {
	if _, err := UsersSize(context.Background(), c4StoreListOnly{}); err == nil {
		t.Fatal("expected an encoding error")
	}
}

func TestC4Store_ListSortsAscendingAndDescending(t *testing.T) {
	ctx := context.Background()
	s := NewUserStore(NewMemoryBackend())
	for _, n := range []string{"amy", "bob", "cy"} {
		if err := s.Create(ctx, newUser(n)); err != nil {
			t.Fatal(err)
		}
	}
	// Map order is random, so the comparator sees both orders over many runs.
	for range 64 {
		list, err := s.List(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if len(list) != 3 || list[0].Username != "amy" || list[1].Username != "bob" || list[2].Username != "cy" {
			t.Fatalf("list = %+v", list)
		}
	}
}

func TestC4Store_DecodeRevocationsMergeKeepsUser(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	ref := SessionRef("sess-x")
	raw := []byte(`{"sess-x":{"e":1700003600},"` + ref + `":{"e":1700003600,"u":"alice"}}`)
	// The two keys name the same session; map order is random, so repeat until
	// both orders have been through the merge.
	for range 64 {
		m, err := decodeRevocations(raw, now)
		if err != nil {
			t.Fatal(err)
		}
		if len(m) != 1 || m[ref].User != "alice" {
			t.Fatalf("merged = %+v", m)
		}
	}
}
