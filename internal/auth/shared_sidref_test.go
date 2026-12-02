package auth

import (
	"encoding/json"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// sessionIDOf is the session ID inside a cookie.
func sessionIDOf(t *testing.T, svc *Service, cookie string) string {
	t.Helper()
	p, err := svc.codec.open(cookie)
	if err != nil {
		t.Fatal(err)
	}
	return p.SID
}

// The shared Secrets keep a reference of a session, never its ID.
func TestRevokedSessionIsStoredAsReference(t *testing.T) {
	keysBackend := store.NewMemoryBackend()
	h := newHarness(t, func(o *Options) { o.Revocations = store.NewRevocations(keysBackend) })
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	sid := sessionIDOf(t, h.svc, b.cookie)
	if rr := b.post("/api/auth/logout", `{}`); rr.Code != 200 {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body)
	}
	snap, _ := keysBackend.Load(t.Context())
	raw := string(snap.Data["revoked-sessions"])
	if raw == "" || strings.Contains(raw, sid) || !strings.Contains(raw, store.SessionRef(sid)) {
		t.Fatalf("revoked sessions: %s", raw)
	}
	if err := authenticateWith(t, h.svc, b.cookie); err != ErrUnauthenticated {
		t.Fatalf("logged-out cookie: %v", err)
	}
}

// A list written by the release before (keyed by session ID) still ends the
// sessions in it after the upgrade, and the sessions that are not in it go on.
func TestUpgradeKeepsRevocationsAndSessions(t *testing.T) {
	keysBackend := store.NewMemoryBackend()
	h := newHarness(t, func(o *Options) { o.Revocations = store.NewRevocations(keysBackend) })
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	out, live := h.browser(), h.browser()
	out.fullLogin("alice", secret)
	h.clock.Advance(30 * time.Second)
	live.fullLogin("alice", secret)
	outSID := sessionIDOf(t, h.svc, out.cookie)
	if rr := out.post("/api/auth/logout", `{}`); rr.Code != 200 {
		t.Fatalf("logout: %d %s", rr.Code, rr.Body)
	}
	// Turn the list into what the old release wrote.
	snap, _ := keysBackend.Load(t.Context())
	var stored map[string]json.RawMessage
	if err := json.Unmarshal(snap.Data["revoked-sessions"], &stored); err != nil || len(stored) != 1 {
		t.Fatalf("%v %s", err, snap.Data["revoked-sessions"])
	}
	legacy := map[string]json.RawMessage{}
	for _, rec := range stored {
		legacy[outSID] = rec
	}
	raw, _ := json.Marshal(legacy)
	if err := keysBackend.Save(t.Context(), snap, map[string][]byte{"revoked-sessions": raw}); err != nil {
		t.Fatal(err)
	}
	svc2, err := New(Options{Users: h.users, Keys: h.keys, ExternalOrigin: testOrigin, Now: h.clock.Now, PasswordParams: testParams, IdleTimeout: 30 * time.Minute, Revocations: store.NewRevocations(keysBackend)})
	if err != nil {
		t.Fatal(err)
	}
	if err := authenticateWith(t, svc2, out.cookie); err != ErrUnauthenticated {
		t.Fatalf("a session of the old list after the upgrade: %v", err)
	}
	if err := authenticateWith(t, svc2, live.cookie); err != nil {
		t.Fatalf("a live session after the upgrade: %v", err)
	}
}

// The activity document keeps references too, and reads the old keys.
func TestActivityIsStoredAsReference(t *testing.T) {
	b := store.NewMemoryBackend()
	now := time.Unix(1_800_000_000, 0)
	clock := func() time.Time { return now }
	a := newActivitySync(b, 30*time.Minute, clock, slog.New(slog.DiscardHandler))
	const sid, legacy = "sidActive00000000000000", "sidFromOldRelease0000000"
	a.note(sid, now, now.Add(time.Hour))
	a.close()
	snap, _ := b.Load(t.Context())
	if doc := string(snap.Data[activityDataKey]); strings.Contains(doc, sid) || !strings.Contains(doc, store.SessionRef(sid)) {
		t.Fatalf("activity: %s", doc)
	}
	if _, ok := a.lookup(t.Context(), sid); !ok {
		t.Fatal("the session's activity is not found by its ID")
	}

	// A document of the old release.
	old, _ := json.Marshal(map[string]activityRecord{legacy: {Seen: now.Unix(), Expires: now.Add(time.Hour).Unix()}})
	snap, _ = b.Load(t.Context())
	if err := b.Save(t.Context(), snap, map[string][]byte{activityDataKey: old}); err != nil {
		t.Fatal(err)
	}
	if got, ok := a.lookup(t.Context(), legacy); !ok || got.Unix() != now.Unix() {
		t.Fatalf("old entry: %v %v", got, ok)
	}
	if ids := a.live(t.Context(), now, time.Hour); len(ids) != 1 || ids[0] != store.SessionRef(legacy) {
		t.Fatalf("live: %v", ids)
	}
	// The next write keeps only references.
	b2 := newActivitySync(b, 30*time.Minute, clock, slog.New(slog.DiscardHandler))
	b2.note(sid, now, now.Add(time.Hour))
	b2.close()
	snap, _ = b.Load(t.Context())
	if doc := string(snap.Data[activityDataKey]); strings.Contains(doc, legacy) || strings.Contains(doc, sid) {
		t.Fatalf("a session ID was written: %s", doc)
	}
}
