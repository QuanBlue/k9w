package auth

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// c4BLog captures what a Service logs.
type c4BLog struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (l *c4BLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.Write(p)
}

func (l *c4BLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.buf.String()
}

func (l *c4BLog) logger() *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

var errC4BEntropy = errors.New("test: no entropy")

// c4BEntropyFails makes the n-th and later reads of entropyRead fail (n counts
// from 1) until the test ends.
// It returns the function that puts the real one back.
func c4BEntropyFails(t *testing.T, n int) (restore func()) {
	t.Helper()
	old := entropyRead
	calls := 0
	entropyRead = func(b []byte) (int, error) {
		calls++
		if calls >= n {
			return 0, errC4BEntropy
		}
		return old(b)
	}
	restore = func() { entropyRead = old }
	t.Cleanup(restore)
	return restore
}

func TestC4AuthB_AgentName(t *testing.T) {
	for _, c := range []struct{ ua, want string }{
		{"", ""},
		{"Mozilla/5.0 (Windows NT 10.0; Win64) AppleWebKit/537 Chrome/120.0 Safari/537", "Chrome on Windows"},
		{"Mozilla/5.0 (X11; Linux x86_64) Gecko Firefox/121.0", "Firefox on Linux"},
		{"Weird Safari/600", "Safari"},
		{"curl/8.4.0 (x86_64)", "curl"},
		{"wé\x01ird/1 more", "wird"},
		{strings.Repeat("a", 40) + "/1", strings.Repeat("a", 32)},
	} {
		if got := agentName(c.ua); got != c.want {
			t.Errorf("agentName(%q) = %q, want %q", c.ua, got, c.want)
		}
	}
}

func TestC4AuthB_SessionRegistryMakesRoom(t *testing.T) {
	g := newSessionRegistry(2)
	now := time.Unix(1000, 0)
	live := now.Add(time.Hour)
	g.note("a", seenSession{seen: now, expires: now.Add(-time.Second)}, now)
	g.note("b", seenSession{seen: now.Add(2 * time.Second), expires: live}, now)
	// Full: the expired entry makes room, the live ones stay.
	g.note("c", seenSession{seen: now.Add(time.Second), expires: live}, now)
	if _, ok := g.m["a"]; ok || len(g.m) != 2 {
		t.Fatalf("expired entry kept: %v", g.m)
	}
	// Full of live entries: the least recently seen goes.
	g.note("d", seenSession{seen: now.Add(3 * time.Second), expires: live}, now)
	if _, ok := g.m["c"]; ok || len(g.m) != 2 {
		t.Fatalf("least recently seen entry kept: %v", g.m)
	}
	if _, ok := g.m["b"]; !ok {
		t.Fatalf("more recent entry dropped: %v", g.m)
	}
}

func TestC4AuthB_IPLimiterEvicts(t *testing.T) {
	l := newIPLimiter(RateLimits{IPBurst: 2, IPEvery: time.Second, MaxEntries: 4}.withDefaults())
	now := time.Unix(10000, 0)
	for _, a := range []string{"2001:db8:1::1", "2001:db8:2::1"} {
		if _, ok := l.allow(netip.MustParseAddr(a), now); !ok {
			t.Fatalf("%s refused", a)
		}
	}
	if len(l.m) != 4 {
		t.Fatalf("%d buckets, want 4 (a /64 and a /48 each)", len(l.m))
	}
	// Full table of partly used buckets: the least recently used makes room
	// (the /48 buckets are judged with their own burst).
	if _, ok := l.allow(netip.MustParseAddr("2001:db8:3::1"), now.Add(time.Millisecond)); !ok {
		t.Fatal("third address refused")
	}
	if len(l.m) > 4 {
		t.Fatalf("%d buckets after eviction, max 4", len(l.m))
	}
	// An hour later every bucket is full again and is simply forgotten.
	if _, ok := l.allow(netip.MustParseAddr("2001:db8:4::1"), now.Add(time.Hour)); !ok {
		t.Fatal("fourth address refused")
	}
	if len(l.m) != 2 {
		t.Fatalf("%d buckets left, want only the two of the new address", len(l.m))
	}
}

func TestC4AuthB_UserKeyBoundsLongNames(t *testing.T) {
	if userKey("alice") != "alice" {
		t.Fatal("short name changed")
	}
	if userKey(strings.Repeat("x", maxKeyLen)) != strings.Repeat("x", maxKeyLen) {
		t.Fatal("name at the bound changed")
	}
	if userKey(strings.Repeat("x", maxKeyLen+1)) != "\x00long" || userKey(strings.Repeat("y", 500)) != "\x00long" {
		t.Fatal("long names do not share one key")
	}
}

func TestC4AuthB_MatchTOTPJustAfterTheEpoch(t *testing.T) {
	secret, _, err := newTOTPKey("k9w", "alice")
	if err != nil {
		t.Fatal(err)
	}
	at := time.Unix(10, 0) // step 0: the step before it does not exist
	step, ok := matchTOTP(secret, totpCode(t, secret, at), at, -1)
	if !ok || step != 0 {
		t.Fatalf("step %d ok %v", step, ok)
	}
	if _, ok := matchTOTP(secret, totpCode(t, secret, at), at, 0); ok {
		t.Fatal("a step already used was accepted again")
	}
}

func TestC4AuthB_TOTPKeyNeedsIssuerAndAccount(t *testing.T) {
	if _, _, err := newTOTPKey("", "alice"); err == nil {
		t.Fatal("a key without an issuer was made")
	}
}

func TestC4AuthB_NoEntropyNoSecrets(t *testing.T) {
	h := newHarness(t, nil)
	c, _ := newTestCodec(t)
	c4BEntropyFails(t, 1)
	if _, _, err := newTOTPKey("k9w", "alice"); !errors.Is(err, errC4BEntropy) {
		t.Errorf("newTOTPKey: %v", err)
	}
	if _, _, err := newRecoveryCodes("alice"); !errors.Is(err, errC4BEntropy) {
		t.Errorf("newRecoveryCodes: %v", err)
	}
	if _, err := HashPassword("whatever-it-is", testParams); !errors.Is(err, errC4BEntropy) {
		t.Errorf("HashPassword: %v", err)
	}
	if _, err := newSessionID(); !errors.Is(err, errC4BEntropy) {
		t.Errorf("newSessionID: %v", err)
	}
	if _, err := c.seal(payload{V: payloadVersion, SID: "s", User: "u"}); !errors.Is(err, errC4BEntropy) {
		t.Errorf("codec.seal: %v", err)
	}
	if _, err := h.svc.SealShared([]byte("aad"), []byte("data")); !errors.Is(err, errC4BEntropy) {
		t.Errorf("SealShared: %v", err)
	}
}

func TestC4AuthB_SharedSessionRoundTrip(t *testing.T) {
	h := newHarness(t, nil)
	sess := Session{Username: "alice", p: payload{V: payloadVersion, SID: "sid", User: "alice", Stage: stageFull}}
	raw, err := h.svc.ExportSession(sess)
	if err != nil {
		t.Fatal(err)
	}
	got, err := h.svc.ImportSession(raw)
	if err != nil {
		t.Fatal(err)
	}
	// A session without groups comes back with an empty list, not nil.
	if got.Username != "alice" || got.Groups == nil || len(got.Groups) != 0 || got.p.SID != "sid" {
		t.Fatalf("%+v", got)
	}
	if _, err := h.svc.ImportSession([]byte(`{"p":{"v":1,"sid":"x","u":"bob","st":3},"u":"alice"}`)); !errors.Is(err, ErrUnauthenticated) {
		t.Fatalf("a session of another account was imported: %v", err)
	}
}

func TestC4AuthB_SealSharedNeedsAKey(t *testing.T) {
	h := newHarness(t, nil)
	k := *h.svc.keys
	k.Session = nil
	h.svc.keys = &k
	if _, err := h.svc.SealShared([]byte("a"), []byte("d")); err == nil {
		t.Fatal("sealed without a session key")
	}
	if _, err := h.svc.OpenShared([]byte("a"), []byte("whatever")); !errors.Is(err, errBadShared) {
		t.Fatalf("opened without a session key: %v", err)
	}
}

func TestC4AuthB_ZeroSessionHasNoIdentity(t *testing.T) {
	var s Session
	if s.ID() != "" || s.LoginID() != "" || !s.StepUpAt().IsZero() {
		t.Fatalf("%q %q %v", s.ID(), s.LoginID(), s.StepUpAt())
	}
	at := time.Unix(1_700_000_000, 0)
	s = Session{p: payload{SID: "x", StepUp: at.Unix()}}
	if !s.StepUpAt().Equal(at) {
		t.Fatalf("StepUpAt %v, want %v", s.StepUpAt(), at)
	}
}

func TestC4AuthB_PunctuationOnlyPasswordHasNoWords(t *testing.T) {
	// Five different characters, but no letters or digits to compare with the
	// word lists: nothing to refuse beyond the rules checked elsewhere.
	if commonPassword("~`<>?:;{}[]|") {
		t.Fatal("punctuation counted as a common password")
	}
}

func TestC4AuthB_NewRefusals(t *testing.T) {
	opts := func() Options {
		keys, err := store.LoadOrCreateKeys(context.Background(), store.NewMemoryBackend())
		if err != nil {
			t.Fatal(err)
		}
		return Options{Users: store.NewUserStore(store.NewMemoryBackend()), Keys: keys, ExternalOrigin: testOrigin, PasswordParams: testParams}
	}
	o := opts()
	o.BasePath = "/bad/"
	if _, err := New(o); err == nil || !strings.Contains(err.Error(), "base path") {
		t.Fatalf("base path: %v", err)
	}
	// The random bytes of the dummy hash, then of its salt.
	for n := 1; n <= 2; n++ {
		func() {
			defer c4BEntropyFails(t, n)()
			if _, err := New(opts()); !errors.Is(err, errC4BEntropy) {
				t.Errorf("entropy fails from read %d: %v", n, err)
			}
		}()
	}
	down := newFlaky()
	down.set(func(f *flaky) { f.down = true })
	o = opts()
	o.Revocations = store.NewRevocations(down)
	if _, err := New(o); err == nil || !errors.Is(err, errBackendDown) || !strings.Contains(err.Error(), "revoked sessions") {
		t.Fatalf("unreadable revocations: %v", err)
	}
}
