package auth

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"testing"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestSharedSessionTravels(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	sess := wsSession(t, r.a, br)
	data, err := r.a.svc.ExportSession(sess)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	got, err := r.b.svc.ImportSession(data)
	if err != nil || got.ID() != sess.ID() || got.Username != "alice" || !got.ExpiresAt.Equal(sess.ExpiresAt) {
		t.Fatalf("%+v %v", got, err)
	}
	if got, err = r.b.svc.RevalidateShared(ctx, got); err != nil {
		t.Fatalf("the other replica refuses it: %v", err)
	}
	// A logout on one ends it on the other.
	if rr := br.on(r.a).post("/api/auth/logout", "{}"); rr.Code >= 300 {
		t.Fatalf("logout: %d", rr.Code)
	}
	r.a.clock.Advance(revocationFresh)
	if _, err := r.b.svc.RevalidateShared(ctx, got); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("after logout: %v", err)
	}
}

// A replica that last read an older state of the account does not refuse a
// session that is newer than that.
func TestSharedSessionNewerThanCache(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	ctx := context.Background()
	if _, err := r.b.svc.cachedUser(ctx, "alice", r.b.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.users.Update(ctx, "alice", func(u *store.User) error { u.SessionEpoch++; return nil }); err != nil {
		t.Fatal(err)
	}
	r.a.svc.invalidate("alice")
	br := r.a.browser()
	br.fullLogin("alice", secret)
	data, err := r.a.svc.ExportSession(wsSession(t, r.a, br))
	if err != nil {
		t.Fatal(err)
	}
	sess, err := r.b.svc.ImportSession(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.b.svc.RevalidateShared(ctx, sess); err != nil {
		t.Fatalf("refused on a stale read: %v", err)
	}
	// And ends it when the account really changed.
	if _, err := r.a.users.Update(ctx, "alice", func(u *store.User) error { u.Disabled = true; return nil }); err != nil {
		t.Fatal(err)
	}
	r.a.clock.Advance(sharedUserCacheTTL)
	if _, err := r.b.svc.RevalidateShared(ctx, sess); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("a disabled account: %v", err)
	}
}

func TestSharedImportRefuses(t *testing.T) {
	r := newReplicas(t, nil)
	secret := r.a.addUser("alice", []string{"k9w:viewer"}, true)
	br := r.a.browser()
	br.fullLogin("alice", secret)
	sess := wsSession(t, r.a, br)
	if _, err := r.a.svc.ExportSession(Session{}); err == nil {
		t.Error("exported no session")
	}
	alter := func(f func(*sharedSession)) []byte {
		s := sharedSession{P: sess.p, Username: sess.Username, Groups: sess.Groups}
		f(&s)
		b, _ := json.Marshal(s)
		return b
	}
	for name, data := range map[string][]byte{
		"nothing":       nil,
		"not JSON":      []byte("x"),
		"pending":       alter(func(s *sharedSession) { s.P.Stage = stageTOTP }),
		"no session id": alter(func(s *sharedSession) { s.P.SID = "" }),
		"another name":  alter(func(s *sharedSession) { s.Username = "root" }),
		"old version":   alter(func(s *sharedSession) { s.P.V = 0 }),
	} {
		if _, err := r.b.svc.ImportSession(data); !errors.Is(err, ErrUnauthenticated) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Other groups than the account has are not taken on trust.
	got, err := r.b.svc.ImportSession(alter(func(s *sharedSession) { s.Groups = []string{"k9w:super-admin"} }))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.b.svc.RevalidateShared(context.Background(), got); !errors.Is(err, ErrUnauthenticated) {
		t.Errorf("altered groups: %v", err)
	}
}

func TestSealShared(t *testing.T) {
	r := newReplicas(t, nil)
	aad, data := []byte("record 1"), []byte("what the replicas share")
	sealed, err := r.a.svc.SealShared(aad, data)
	if err != nil || bytes.Contains(sealed, data) {
		t.Fatalf("%q %v", sealed, err)
	}
	if got, err := r.b.svc.OpenShared(aad, sealed); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("%q %v", got, err)
	}
	altered := bytes.Clone(sealed)
	altered[len(altered)-1] ^= 1
	for name, tt := range map[string][2][]byte{
		"another aad": {[]byte("record 2"), sealed},
		"altered":     {aad, altered},
		"cut":         {aad, sealed[:10]},
		"empty":       {aad, nil},
	} {
		if _, err := r.b.svc.OpenShared(tt[0], tt[1]); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	// A record is not a cookie.
	if _, err := r.a.svc.codec.open(base64.RawURLEncoding.EncodeToString(append([]byte{cookieVersion}, sealed...))); err == nil {
		t.Error("a sealed record opens as a cookie")
	}
	// Old keys still open after a new one was added in front.
	newKey, oldKey := bytes.Repeat([]byte{7}, 32), r.a.svc.keys.Session[0]
	rotated := &Service{keys: &store.Keys{Session: [][]byte{newKey, oldKey}}}
	if got, err := rotated.OpenShared(aad, sealed); err != nil || !bytes.Equal(got, data) {
		t.Fatalf("after a rotation: %v", err)
	}
	fresh, err := rotated.SealShared(aad, data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.a.svc.OpenShared(aad, fresh); err == nil {
		t.Error("a replica without the new key opened its data")
	}
}
