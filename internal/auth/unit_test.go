package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func mustPrefixes(s ...string) []netip.Prefix {
	var out []netip.Prefix
	for _, p := range s {
		out = append(out, netip.MustParsePrefix(p))
	}
	return out
}

func TestHashPasswordDefaultFormat(t *testing.T) {
	h, err := HashPassword(testPassword, PasswordParams{})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=2$") {
		t.Fatalf("hash %s", h)
	}
	ok, p, err := verifyPassword(h, testPassword)
	if !ok || err != nil || p != DefaultPasswordParams {
		t.Fatalf("verify: %v %+v %v", ok, p, err)
	}
}

func TestVerifyPassword(t *testing.T) {
	h, _ := HashPassword(testPassword, testParams)
	h2, _ := HashPassword(testPassword, testParams)
	if h == h2 {
		t.Fatal("salt not random")
	}
	if ok, _, _ := verifyPassword(h, testPassword); !ok {
		t.Fatal("right password rejected")
	}
	for _, pw := range []string{wrongPassword, "", testPassword + " ", strings.ToUpper(testPassword)} {
		if ok, _, _ := verifyPassword(h, pw); ok {
			t.Fatalf("accepted %q", pw)
		}
	}
}

func TestParseHashRejectsMalformed(t *testing.T) {
	salt := base64.RawStdEncoding.EncodeToString(make([]byte, 16))
	key := base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	good := "$argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + key
	if _, _, _, err := parseHash(good); err != nil {
		t.Fatalf("good hash rejected: %v", err)
	}
	bad := []string{
		"",
		"plaintext",
		"$argon2i$v=19$m=64,t=1,p=1$" + salt + "$" + key,
		"$argon2id$v=16$m=64,t=1,p=1$" + salt + "$" + key,
		"$argon2id$v=19$t=1,m=64,p=1$" + salt + "$" + key,
		"$argon2id$v=19$m=64,t=1$" + salt + "$" + key,
		"$argon2id$v=19$m=0,t=1,p=1$" + salt + "$" + key,
		"$argon2id$v=19$m=999999999,t=1,p=1$" + salt + "$" + key, // memory bomb
		"$argon2id$v=19$m=64,t=100,p=1$" + salt + "$" + key,
		"$argon2id$v=19$m=64,t=1,p=255$" + salt + "$" + key,
		"$argon2id$v=19$m=64,t=1,p=x$" + salt + "$" + key,
		"$argon2id$v=19$m=64,t=1,p=1$" + "!!" + "$" + key,
		"$argon2id$v=19$m=64,t=1,p=1$" + base64.RawStdEncoding.EncodeToString([]byte("s")) + "$" + key,
		"$argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + base64.RawStdEncoding.EncodeToString([]byte("k")),
		"$argon2id$v=19$m=64,t=1,p=1$" + salt + "$" + key + "$extra",
	}
	for _, b := range bad {
		if _, _, _, err := parseHash(b); err == nil {
			t.Errorf("accepted %q", b)
		}
		if ok, _, err := verifyPassword(b, testPassword); ok || err == nil {
			t.Errorf("verify accepted %q", b)
		}
	}
}

func TestCheckPasswordPolicy(t *testing.T) {
	tests := []struct {
		pw string
		ok bool
	}{
		{"short-fake", false},
		{"twelve-chars", true},
		{strings.Repeat("é", 12), true},
		{strings.Repeat("a", MaxPasswordLen), true},
		{strings.Repeat("a", MaxPasswordLen+1), false},
		{"fake-password\n", false},
		{"fake-pass\x00word", false},
		{"fake-password-\xff", false},
	}
	for _, tt := range tests {
		if err := CheckPasswordPolicy(tt.pw); (err == nil) != tt.ok {
			t.Errorf("CheckPasswordPolicy(%q) = %v", tt.pw, err)
		}
	}
}

func TestHashLimiter(t *testing.T) {
	l := newHashLimiter(1, 1, time.Hour)
	rel, err := l.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	// One waiter is allowed; it gives up when its context ends.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error)
	go func() {
		_, err := l.acquire(ctx)
		done <- err
	}()
	for l.waiting.Load() != 1 {
		time.Sleep(time.Millisecond) // waiting for the goroutine to queue, not for time to pass
	}
	// The queue is full: the next caller is refused at once.
	if _, err := l.acquire(context.Background()); !errors.Is(err, errHashBusy) {
		t.Fatalf("got %v", err)
	}
	cancel()
	if err := <-done; !errors.Is(err, errHashBusy) {
		t.Fatalf("waiter: %v", err)
	}
	rel()
	rel2, err := l.acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	rel2()
}

func TestMatchTOTPWindow(t *testing.T) {
	secret, _, _ := newTOTPKey("k9w", "alice")
	now := time.Unix(1_800_000_015, 0) // mid-step
	cur := now.Unix() / 30
	tests := []struct {
		name     string
		offset   time.Duration
		lastStep int64
		ok       bool
	}{
		{"current", 0, 0, true},
		{"previous step", -30 * time.Second, 0, true},
		{"next step", 30 * time.Second, 0, true},
		{"two steps back", -60 * time.Second, 0, false},
		{"two steps ahead", 60 * time.Second, 0, false},
		{"current already used", 0, cur, false},
		{"previous after current used", -30 * time.Second, cur, false},
		{"next after current used", 30 * time.Second, cur, true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			code := totpCode(t, secret, now.Add(tt.offset))
			step, ok := matchTOTP(secret, code, now, tt.lastStep)
			if ok != tt.ok {
				t.Fatalf("ok = %v", ok)
			}
			if ok && step != now.Add(tt.offset).Unix()/30 {
				t.Fatalf("step %d", step)
			}
		})
	}
	for _, bad := range []string{"", "12345", "1234567", "abcdef", "12 456"} {
		if _, ok := matchTOTP(secret, bad, now, 0); ok {
			t.Errorf("accepted %q", bad)
		}
	}
	if _, ok := matchTOTP("!!not-base32!!", "123456", now, 0); ok {
		t.Fatal("bad secret accepted")
	}
}

func TestTOTPSecretEncryption(t *testing.T) {
	key := make([]byte, 32)
	_, _ = rand.Read(key)
	enc, err := sealTOTPSecret(key, "alice", "JBSWY3DPEHPK3PXP")
	if err != nil {
		t.Fatal(err)
	}
	enc2, _ := sealTOTPSecret(key, "alice", "JBSWY3DPEHPK3PXP")
	if enc == enc2 || strings.Contains(enc, "JBSWY3DPEHPK3PXP") {
		t.Fatal("nonce reused or plaintext visible")
	}
	if s, err := openTOTPSecret(key, "alice", enc); err != nil || s != "JBSWY3DPEHPK3PXP" {
		t.Fatalf("open: %q %v", s, err)
	}
	other := make([]byte, 32)
	_, _ = rand.Read(other)
	raw := []byte(enc)
	raw[len(raw)-2] ^= 1
	for name, f := range map[string]func() (string, error){
		"moved to another user": func() (string, error) { return openTOTPSecret(key, "mallory", enc) },
		"wrong key":             func() (string, error) { return openTOTPSecret(other, "alice", enc) },
		"tampered":              func() (string, error) { return openTOTPSecret(key, "alice", string(raw)) },
		"no prefix":             func() (string, error) { return openTOTPSecret(key, "alice", enc[3:]) },
		"truncated":             func() (string, error) { return openTOTPSecret(key, "alice", enc[:10]) },
		"bad base64":            func() (string, error) { return openTOTPSecret(key, "alice", "v1:!!!") },
		"short key":             func() (string, error) { return openTOTPSecret(key[:16], "alice", enc) },
	} {
		if _, err := f(); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	if _, err := sealTOTPSecret(key[:5], "alice", "x"); err == nil {
		t.Fatal("short key accepted")
	}
}

func TestRecoveryCodes(t *testing.T) {
	codes, hashes, err := newRecoveryCodes("alice")
	if err != nil {
		t.Fatal(err)
	}
	if len(codes) != 10 || len(hashes) != 10 {
		t.Fatal("not 10 codes")
	}
	seen := map[string]bool{}
	for _, c := range codes {
		if len(c) != 23 || strings.Count(c, "-") != 3 || seen[c] {
			t.Fatalf("code %q", c)
		}
		seen[c] = true
		for _, h := range hashes {
			if strings.Contains(h, strings.ReplaceAll(c, "-", "")) {
				t.Fatal("code stored in clear")
			}
		}
	}
	rest, ok := consumeRecoveryCode(hashes, "alice", codes[4])
	if !ok || len(rest) != 9 {
		t.Fatal("consume failed")
	}
	if _, ok := consumeRecoveryCode(rest, "alice", codes[4]); ok {
		t.Fatal("code used twice")
	}
	if _, ok := consumeRecoveryCode(hashes, "bob", codes[0]); ok {
		t.Fatal("code valid for another user")
	}
	for _, bad := range []string{"", "short", strings.Repeat("a", 100), strings.Repeat("1", 20), codes[0] + "a"} {
		if _, ok := consumeRecoveryCode(hashes, "alice", bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
	if len(hashes) != 10 {
		t.Fatal("input modified")
	}
}

func newTestCodec(t *testing.T) (*codec, []byte) {
	k := make([]byte, 32)
	_, _ = rand.Read(k)
	c, err := newCodec([][]byte{k})
	if err != nil {
		t.Fatal(err)
	}
	return c, k
}

func TestCookieCodec(t *testing.T) {
	c, k := newTestCodec(t)
	p := payload{V: payloadVersion, SID: "sid1", User: "alice", Epoch: 3, Stage: stageFull, Issued: 100, Seen: 200, StepUp: 150}
	s, err := c.seal(p)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s, "alice") {
		t.Fatal("payload readable")
	}
	got, err := c.open(s)
	if err != nil || got != p {
		t.Fatalf("open: %+v %v", got, err)
	}

	raw, _ := base64.RawURLEncoding.DecodeString(s)
	other, _ := newTestCodec(t)
	k2 := make([]byte, 32)
	_, _ = rand.Read(k2)
	rotated, _ := newCodec([][]byte{k2, k})
	if _, err := rotated.open(s); err != nil {
		t.Fatal("previous key does not open")
	}
	tests := map[string]string{
		"empty":       "",
		"garbage":     "not-a-cookie",
		"too long":    strings.Repeat("A", maxCookieLength+1),
		"truncated":   s[:len(s)-4],
		"header only": base64.RawURLEncoding.EncodeToString(raw[:10]),
		"bad version": base64.RawURLEncoding.EncodeToString(append([]byte{2}, raw[1:]...)),
	}
	for i := range raw {
		tampered := append([]byte(nil), raw...)
		tampered[i] ^= 0x01
		tests["flip byte "+itoa(i)] = base64.RawURLEncoding.EncodeToString(tampered)
	}
	for name, v := range tests {
		if _, err := c.open(v); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	if _, err := other.open(s); err == nil {
		t.Fatal("wrong key opened the cookie")
	}

	// Sealed with a valid key but semantically invalid payloads.
	for name, bad := range map[string]payload{
		"old version": {V: 0, SID: "x", User: "alice"},
		"no sid":      {V: payloadVersion, User: "alice"},
		"no user":     {V: payloadVersion, SID: "x"},
	} {
		s, _ := c.seal(bad)
		if _, err := c.open(s); err == nil {
			t.Errorf("%s: opened", name)
		}
	}
	if _, err := newCodec(nil); err == nil {
		t.Fatal("no keys accepted")
	}
	if _, err := newCodec([][]byte{make([]byte, 5)}); err == nil {
		t.Fatal("short key accepted")
	}
}

// A cookie sealed with valid keys must still respect stage, times and epoch.
func TestForgedPayloadsRejected(t *testing.T) {
	h := newHarness(t, nil)
	secret := h.addUser("alice", []string{"k9w:viewer"}, true)
	b := h.browser()
	b.fullLogin("alice", secret)
	good, _ := h.svc.codec.open(b.cookie)
	now := h.clock.Now()

	tests := []struct {
		name string
		mod  func(*payload)
		code string
	}{
		{"pre-totp stage", func(p *payload) { p.Stage = stageTOTP }, "totp_required"},
		{"pre-enroll stage", func(p *payload) { p.Stage = stageEnroll }, "enroll_required"},
		{"unknown stage", func(p *payload) { p.Stage = 9 }, "unauthenticated"},
		{"none stage", func(p *payload) { p.Stage = stageNone }, "unauthenticated"},
		{"old epoch", func(p *payload) { p.Epoch = 99 }, "unauthenticated"},
		{"future issued", func(p *payload) { p.Issued = now.Add(time.Hour).Unix(); p.Seen = p.Issued }, "unauthenticated"},
		{"seen before issued", func(p *payload) { p.Seen = p.Issued - 10 }, "unauthenticated"},
		{"idle expired", func(p *payload) { p.Seen = now.Add(-DefaultIdleTimeout).Unix(); p.Issued = p.Seen }, "unauthenticated"},
		{"absolute expired", func(p *payload) { p.Issued = now.Add(-DefaultAbsoluteTimeout).Unix() }, "unauthenticated"},
		{"other user", func(p *payload) { p.User = "nobody" }, "unauthenticated"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			p := good
			p.SID = "forged-" + tt.name
			tt.mod(&p)
			v, _ := h.svc.codec.seal(p)
			fb := &browser{h: h, cookie: v, origin: testOrigin, ip: b.ip}
			rr, _ := fb.me()
			if rr.Code != 401 || errCode(rr) != tt.code {
				t.Fatalf("got %d %s", rr.Code, errCode(rr))
			}
		})
	}
}

func TestClientIP(t *testing.T) {
	proxies := mustPrefixes("10.0.0.0/8", "fd00::/8")
	tests := []struct {
		name   string
		remote string
		xff    []string
		want   string
	}{
		{"direct, no header", "198.51.100.7:1234", nil, "198.51.100.7"},
		{"untrusted peer ignores header", "198.51.100.7:1234", []string{"203.0.113.1"}, "198.51.100.7"},
		{"trusted peer, one hop", "10.0.0.5:1234", []string{"203.0.113.1"}, "203.0.113.1"},
		{"spoofed left entries ignored", "10.0.0.5:1234", []string{"1.2.3.4, 203.0.113.1"}, "203.0.113.1"},
		{"chain of trusted proxies", "10.0.0.5:1234", []string{"203.0.113.1, 10.0.0.9, 10.0.0.8"}, "203.0.113.1"},
		{"multiple header lines", "10.0.0.5:1234", []string{"1.2.3.4", "203.0.113.1, 10.0.0.9"}, "203.0.113.1"},
		{"all trusted", "10.0.0.5:1234", []string{"10.0.0.1, 10.0.0.2"}, "10.0.0.1"},
		{"trusted peer, no header", "10.0.0.5:1234", nil, "10.0.0.5"},
		{"malformed entry stops walk", "10.0.0.5:1234", []string{"203.0.113.1, garbage, 10.0.0.9"}, "10.0.0.9"},
		{"malformed only", "10.0.0.5:1234", []string{"garbage"}, "10.0.0.5"},
		{"entry with port", "10.0.0.5:1234", []string{"203.0.113.1:999"}, "203.0.113.1"},
		{"ipv6 entry", "[fd00::1]:443", []string{"2001:db8::5"}, "2001:db8::5"},
		{"mapped ipv4 peer", "[::ffff:10.0.0.5]:1", []string{"203.0.113.1"}, "203.0.113.1"},
		{"zone stripped", "[fe80::1%eth0]:1", nil, "fe80::1"},
		{"unparseable peer", "pipe", nil, "invalid IP"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.RemoteAddr = tt.remote
			for _, v := range tt.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if got := ClientIP(r, proxies).String(); got != tt.want {
				t.Fatalf("got %s, want %s", got, tt.want)
			}
		})
	}
	// Without trusted proxies the header is never used.
	r := httptest.NewRequest(http.MethodGet, "/", nil)
	r.RemoteAddr = "10.0.0.5:1"
	r.Header.Set("X-Forwarded-For", "203.0.113.1")
	if got := ClientIP(r, nil).String(); got != "10.0.0.5" {
		t.Fatalf("got %s", got)
	}
	// Very long chains are bounded.
	r.Header.Set("X-Forwarded-For", "203.0.113.1,"+strings.Repeat("10.0.0.1,", 100)+"10.0.0.1")
	if got := ClientIP(r, proxies).String(); got != "10.0.0.1" {
		t.Fatalf("long chain: %s", got)
	}
}

func TestGroupPolicy(t *testing.T) {
	p, err := NewGroupPolicy(nil)
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name   string
		groups []string
		ok     bool
	}{
		{"viewer", []string{"k9w:viewer"}, true},
		{"all defaults", []string{"k9w:viewer", "k9w:editor", "k9w:admin"}, true},
		{"none", nil, true},
		{"system:masters", []string{"system:masters"}, false},
		{"system:authenticated", []string{"system:authenticated"}, false},
		{"system:serviceaccounts", []string{"system:serviceaccounts"}, false},
		{"serviceaccount user as group", []string{"system:serviceaccount:kube-system:default"}, false},
		{"system: mixed case", []string{"SYSTEM:masters"}, false},
		{"system: alongside a valid one", []string{"k9w:admin", "system:masters"}, false},
		{"unlisted", []string{"k9w:superuser"}, false},
		{"cluster-admin", []string{"cluster-admin"}, false},
		{"duplicate", []string{"k9w:viewer", "k9w:viewer"}, false},
		{"empty name", []string{""}, false},
		{"whitespace", []string{"k9w:viewer "}, false},
		{"comma", []string{"k9w:viewer,system:masters"}, false},
		{"newline", []string{"k9w:viewer\nsystem:masters"}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if err := p.Validate(tt.groups); (err == nil) != tt.ok {
				t.Fatalf("Validate(%q) = %v", tt.groups, err)
			}
		})
	}
}

func TestGroupAllowlistCannotContainSystem(t *testing.T) {
	for _, g := range []string{"system:masters", "system:authenticated", "system:serviceaccounts", "System:Nodes", "", "a b", strings.Repeat("g", 200)} {
		if _, err := NewGroupPolicy([]string{"k9w:viewer", g}); err == nil {
			t.Errorf("allowlist accepted %q", g)
		}
	}
	// Even if a system: group got into the map, Validate refuses it.
	p := &GroupPolicy{}
	m := map[string]bool{"system:masters": true, "system:serviceaccount:ns:name": true}
	p.allowed.Store(&m)
	for _, g := range []string{"system:masters", "system:serviceaccount:ns:name"} {
		if err := p.Validate([]string{g}); err == nil {
			t.Errorf("Validate accepted %q", g)
		}
	}
	p, err := NewGroupPolicy([]string{"team:ops"})
	if err != nil || p.Validate([]string{"team:ops"}) != nil || p.Validate([]string{"k9w:viewer"}) == nil {
		t.Fatal("custom allowlist")
	}
}

func TestIPLimiterBounded(t *testing.T) {
	cfg := RateLimits{MaxEntries: 5, IPBurst: 2, IPEvery: time.Minute}.withDefaults()
	l := newIPLimiter(cfg)
	now := time.Unix(1000, 0)
	for i := range 100 {
		a := netip.AddrFrom4([4]byte{198, 51, 100, byte(i)})
		l.allow(a, now)
		l.allow(a, now) // drain so entries are not "full"
		now = now.Add(time.Millisecond)
		if len(l.m) > cfg.MaxEntries {
			t.Fatalf("%d entries", len(l.m))
		}
	}
	// IPv6 /64 grouping keeps the map small for one network.
	l = newIPLimiter(cfg)
	for i := range 50 {
		a := netip.AddrFrom16([16]byte{0x20, 0x01, 0x0d, 0xb8, 15: byte(i)})
		l.allow(a, now)
	}
	if len(l.m) != 1 {
		t.Fatalf("v6 entries %d", len(l.m))
	}
}

// attempt makes one admitted, failing attempt and reports whether it was
// admitted.
func attempt(l *userLimiter, name string, exists bool, now time.Time) bool {
	release, _, ok := l.check(name, now)
	if ok {
		l.fail(name, exists, now)
		release(exists)
	}
	return ok
}

func TestUserLimiterBounded(t *testing.T) {
	cfg := RateLimits{MaxEntries: 4, UserBurst: 100}.withDefaults()
	l := newUserLimiter(cfg)
	now := time.Unix(1000, 0)
	// An existing account is locked out.
	for range cfg.LockoutAfter {
		attempt(l, "alice", true, now)
	}
	// An attacker sprays names with one failure each: the map stays bounded.
	for i := range 100 {
		if !attempt(l, "spray"+itoa(i), false, now) {
			t.Fatalf("spray %d refused", i)
		}
		if len(l.m) > cfg.MaxEntries {
			t.Fatalf("%d entries", len(l.m))
		}
	}
	// Even a table full of locked-out names refuses no new name, and none of
	// them displaces the account.
	for i := range 3 * cfg.MaxEntries {
		for range cfg.LockoutAfter {
			if !attempt(l, "locked"+itoa(i), false, now) {
				t.Fatalf("locked%d refused", i)
			}
		}
		if len(l.m) > cfg.MaxEntries {
			t.Fatalf("%d entries", len(l.m))
		}
	}
	if _, _, ok := l.check("alice", now); ok {
		t.Fatal("lockout dropped")
	}
	if len(l.known) != 1 {
		t.Fatalf("known entries %d", len(l.known))
	}
	// Very long names share one key.
	if userKey(strings.Repeat("x", 500)) != userKey(strings.Repeat("y", 500)) {
		t.Fatal("long names not collapsed")
	}
}

func TestUserLimiterEvictionOrder(t *testing.T) {
	cfg := RateLimits{MaxEntries: 3, UserBurst: 100}.withDefaults()
	l := newUserLimiter(cfg)
	now := time.Unix(1000, 0)
	for range cfg.LockoutAfter {
		attempt(l, "locked", false, now)
	}
	for range 3 {
		attempt(l, "three", false, now)
	}
	attempt(l, "one", false, now.Add(time.Second))
	attempt(l, "new", false, now.Add(2*time.Second))
	if l.m["one"] != nil || l.m["three"] == nil || l.m["locked"] == nil {
		t.Fatal("did not evict the unlocked entry with the fewest failures")
	}
}

func TestUserLimiterInFlight(t *testing.T) {
	cfg := RateLimits{MaxEntries: 1, UserBurst: 100}.withDefaults()
	l := newUserLimiter(cfg)
	now := time.Unix(1000, 0)
	var releases []func(bool)
	for i := range cfg.LockoutAfter {
		release, _, ok := l.check("a", now)
		if !ok {
			t.Fatalf("attempt %d refused", i)
		}
		releases = append(releases, release)
	}
	if _, _, ok := l.check("a", now); ok {
		t.Fatal("more attempts in flight than the lockout allows")
	}
	// An entry in flight is not evicted.
	if _, _, ok := l.check("b", now); ok {
		t.Fatal("entry in flight evicted")
	}
	// Attempts that end without a failure free their reservation.
	for _, release := range releases {
		release(false)
		release(false) // a second call changes nothing
	}
	if l.m["a"].inflight != 0 {
		t.Fatalf("in flight %d", l.m["a"].inflight)
	}
	// After the lockout, one attempt at a time.
	for range cfg.LockoutAfter {
		l.fail("a", false, now)
	}
	now = now.Add(cfg.LockoutBase)
	release, _, ok := l.check("a", now)
	if !ok {
		t.Fatal("refused after the lockout")
	}
	if _, _, ok := l.check("a", now); ok {
		t.Fatal("two attempts after the lockout")
	}
	// A success while in flight keeps the entry until the release.
	l.success("a")
	if l.m["a"] == nil {
		t.Fatal("entry dropped while in flight")
	}
	release(false)
	if len(l.m) != 0 {
		t.Fatal("clean entry kept")
	}
}

func TestUserBucket(t *testing.T) {
	cfg := RateLimits{UserBurst: 2, UserEvery: 10 * time.Second}.withDefaults()
	l := newUserLimiter(cfg)
	now := time.Unix(1000, 0)
	l.check("a", now)
	l.check("a", now)
	if _, d, ok := l.check("a", now); ok || d != 10*time.Second {
		t.Fatalf("third attempt: %v %v", d, ok)
	}
	if _, _, ok := l.check("a", now.Add(10*time.Second)); !ok {
		t.Fatal("not refilled")
	}
	// Failures are forgotten after ForgetAfter.
	for range 4 {
		l.fail("b", false, now)
	}
	if d := l.fail("b", false, now.Add(cfg.ForgetAfter+time.Second)); d != 0 {
		t.Fatal("old failures counted")
	}
}

func TestSessionTableBounded(t *testing.T) {
	tb := newSessionTable(3)
	now := time.Unix(1000, 0)
	exp := now.Add(time.Hour)
	for i := range 10 {
		tb.touch("s"+itoa(i), now.Add(time.Duration(i)*time.Second), exp)
		if len(tb.m) > 3 {
			t.Fatal("unbounded")
		}
	}
	// The oldest were evicted.
	if seen, _ := tb.get("s0"); !seen.IsZero() {
		t.Fatal("oldest kept")
	}
	if seen, _ := tb.get("s9"); seen.IsZero() {
		t.Fatal("newest evicted")
	}
	// Expired entries are pruned first.
	tb.revoke("r1", now, now.Add(time.Second))
	later := now.Add(time.Minute)
	tb.touch("fresh", later, later.Add(time.Hour))
	if _, rev := tb.get("r1"); rev {
		t.Fatal("expired revocation kept")
	}
}

func TestErrorMapping(t *testing.T) {
	tests := []struct {
		err    error
		status int
		code   string
	}{
		{ErrUnauthenticated, 401, "unauthenticated"},
		{ErrTOTPRequired, 401, "totp_required"},
		{ErrEnrollRequired, 401, "enroll_required"},
		{ErrStepUpRequired, 401, "stepup_required"},
		{ErrInvalidCredentials, 401, "invalid_credentials"},
		{ErrCSRF, 403, "csrf_failed"},
		{rateLimited(1500 * time.Millisecond), 429, "rate_limited"},
		{errors.New("raw failure with detail"), 500, "internal"},
	}
	for _, tt := range tests {
		st, code := HTTPStatus(tt.err)
		if st != tt.status || code != tt.code {
			t.Errorf("%v: %d %s", tt.err, st, code)
		}
		rr := httptest.NewRecorder()
		WriteError(rr, tt.err)
		if rr.Code != tt.status || errCode(rr) != tt.code || strings.Contains(rr.Body.String(), "detail") {
			t.Errorf("WriteError(%v) = %d %s", tt.err, rr.Code, rr.Body)
		}
		if tt.code == "rate_limited" && rr.Header().Get("Retry-After") != "2" {
			t.Errorf("Retry-After %q", rr.Header().Get("Retry-After"))
		}
	}
	if !errors.Is(rateLimited(time.Second), ErrRateLimited) || errors.Is(ErrCSRF, ErrOrigin) {
		t.Fatal("Is by code")
	}
	if !strings.Contains(ErrCSRF.Error(), "csrf_failed") {
		t.Fatal("Error()")
	}
}

func TestCheckOrigin(t *testing.T) {
	tests := []struct {
		in, want string
	}{
		{"https://k9w.example.com", "https://k9w.example.com"},
		{"HTTPS://K9W.Example.com:443", "https://k9w.example.com"},
		{"https://k9w.example.com:8443", "https://k9w.example.com:8443"},
		{"https://k9w.example.com/", "https://k9w.example.com"},
		{"http://127.0.0.1:8080", "http://127.0.0.1:8080"},
		{"http://localhost", "http://localhost"},
		{"http://[::1]:8080", "http://[::1]:8080"},
		{"http://k9w.example.com", ""},
		{"http://10.0.0.1", ""},
		{"https://k9w.example.com/k9w", ""},
		{"https://user@k9w.example.com", ""},
		{"https://k9w.example.com?x=1", ""},
		{"ftp://k9w.example.com", ""},
		{"k9w.example.com", ""},
		{"", ""},
	}
	for _, tt := range tests {
		got, err := CheckOrigin(tt.in)
		if tt.want == "" {
			if err == nil {
				t.Errorf("CheckOrigin(%q) accepted: %s", tt.in, got)
			}
			continue
		}
		if err != nil || got != tt.want {
			t.Errorf("CheckOrigin(%q) = %q, %v", tt.in, got, err)
		}
	}
}

func TestNewValidation(t *testing.T) {
	ctx := context.Background()
	keys, _ := store.LoadOrCreateKeys(ctx, store.NewMemoryBackend())
	users := store.NewUserStore(store.NewMemoryBackend())
	base := Options{Users: users, Keys: keys, ExternalOrigin: testOrigin, PasswordParams: testParams}
	tests := []struct {
		name string
		mod  func(*Options)
	}{
		{"no users", func(o *Options) { o.Users = nil }},
		{"no keys", func(o *Options) { o.Keys = nil }},
		{"short totp key", func(o *Options) { o.Keys = &store.Keys{TOTP: []byte("x"), CSRF: keys.CSRF, Session: keys.Session} }},
		{"no session key", func(o *Options) { o.Keys = &store.Keys{TOTP: keys.TOTP, CSRF: keys.CSRF} }},
		{"bad session key", func(o *Options) {
			o.Keys = &store.Keys{TOTP: keys.TOTP, CSRF: keys.CSRF, Session: [][]byte{[]byte("x")}}
		}},
		{"bad origin", func(o *Options) { o.ExternalOrigin = "http://k9w.example.com" }},
		{"idle too short", func(o *Options) { o.IdleTimeout = time.Minute }},
		{"absolute < idle", func(o *Options) { o.IdleTimeout = time.Hour; o.AbsoluteTimeout = 30 * time.Minute }},
		{"system group", func(o *Options) { o.AllowedGroups = []string{"system:masters"} }},
		{"bad proxy", func(o *Options) { o.TrustedProxies = []netip.Prefix{{}} }},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := base
			tt.mod(&o)
			if _, err := New(o); err == nil {
				t.Fatal("accepted")
			}
		})
	}
	s, err := New(base)
	if err != nil {
		t.Fatal(err)
	}
	if s.idle != 12*time.Hour || s.absolute != 12*time.Hour || !s.require2FA || s.issuer != "k9w" {
		t.Fatal("defaults")
	}
}

func TestNamespaceGroupPrefixIsReserved(t *testing.T) {
	if _, err := NewGroupPolicy([]string{"k9w:viewer", "k9w:ns:a:admin"}); err == nil {
		t.Fatal("a group in the namespace role prefix was allowlisted")
	}
	p, _ := NewGroupPolicy(nil)
	if err := p.Validate([]string{"k9w:ns:a:admin"}); err == nil {
		t.Fatal("a user was given a namespace role group")
	}
}
