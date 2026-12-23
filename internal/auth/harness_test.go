package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/pquerna/otp"
	"github.com/pquerna/otp/hotp"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

const (
	testOrigin = "https://k9w.example.test"
	// Obviously fake test passwords.
	testPassword  = "fake-password-for-tests"
	wrongPassword = "fake-wrong-password-x"
)

// Cheap argon2 parameters so tests run fast. The production defaults are
// tested separately.
var testParams = PasswordParams{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type harness struct {
	t       *testing.T
	svc     *Service
	backend *store.MemoryBackend
	users   *store.UserStore
	keys    *store.Keys
	clock   *fakeClock
	rec     *audit.Recorder
	h       http.Handler
	codes   map[string][]string // recovery codes per user
}

func newHarness(t *testing.T, mod func(*Options)) *harness {
	t.Helper()
	ctx := context.Background()
	backend := store.NewMemoryBackend()
	users := store.NewUserStore(backend)
	keys, err := store.LoadOrCreateKeys(ctx, store.NewMemoryBackend())
	if err != nil {
		t.Fatal(err)
	}
	clk := &fakeClock{t: time.Date(2026, 3, 4, 10, 0, 7, 0, time.UTC)}
	rec := &audit.Recorder{}
	o := Options{
		Users: users, Keys: keys, ExternalOrigin: testOrigin,
		Auditor: rec, Now: clk.Now, PasswordParams: testParams,
		// The tests exercise the idle timeout with minutes; the default
		// (12 h) is checked in TestNewDefaults.
		IdleTimeout: 30 * time.Minute,
	}
	if mod != nil {
		mod(&o)
	}
	svc, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	// A write of the sign-in limits that still waits for its timer reads bounds
	// that other tests change. With nothing pending the timer does nothing.
	t.Cleanup(svc.Close)
	h := &harness{t: t, svc: svc, backend: backend, users: users, keys: keys, clock: clk, rec: rec, codes: map[string][]string{}}

	mux := http.NewServeMux()
	mux.Handle("/api/auth/", svc.Handler())
	mux.Handle("/api/admin/", svc.AdminHandler())
	mux.HandleFunc("/api/me", func(w http.ResponseWriter, r *http.Request) {
		sess, err := svc.Authenticate(r)
		if err != nil {
			WriteError(w, err)
			return
		}
		out := map[string]any{"username": sess.Username, "groups": sess.Groups, "csrfToken": sess.CSRFToken}
		if !sess.StepUpValidUntil.IsZero() {
			out["stepUpValidUntil"] = sess.StepUpValidUntil.Format(time.RFC3339)
		}
		writeJSON(w, http.StatusOK, out)
	})
	mux.HandleFunc("/api/write", func(w http.ResponseWriter, r *http.Request) {
		if err := svc.CheckCSRF(r); err != nil {
			WriteError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct{}{})
	})
	mux.HandleFunc("/api/exec", func(w http.ResponseWriter, r *http.Request) {
		if err := svc.CheckCSRF(r); err != nil {
			WriteError(w, err)
			return
		}
		if err := svc.RequireStepUp(r); err != nil {
			WriteError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, struct{}{})
	})
	h.h = svc.Middleware(mux)
	return h
}

// newOptionalHarness is newHarness with TOTP enrollment switched off, to test
// the paths of a session that has no second factor. The service itself
// always requires TOTP.
func newOptionalHarness(t *testing.T, mod func(*Options)) *harness {
	t.Helper()
	h := newHarness(t, mod)
	h.svc.require2FA = false
	return h
}

// addUser creates a user with testPassword. With totp it enrolls a secret
// and recovery codes, and returns the secret.
func (h *harness) addUser(name string, groups []string, totp bool) string {
	h.t.Helper()
	hash, err := HashPassword(testPassword, testParams)
	if err != nil {
		h.t.Fatal(err)
	}
	u := store.User{Username: name, PasswordHash: hash, Groups: groups}
	var secret string
	if totp {
		secret, _, err = newTOTPKey("k9w", name)
		if err != nil {
			h.t.Fatal(err)
		}
		enc, err := sealTOTPSecret(h.keys.TOTP, name, secret)
		if err != nil {
			h.t.Fatal(err)
		}
		codes, hashes, err := newRecoveryCodes(name)
		if err != nil {
			h.t.Fatal(err)
		}
		h.codes[name] = codes
		u.TOTP = store.TOTP{Enabled: true, SecretEnc: enc}
		u.RecoveryCodeHashes = hashes
	}
	if err := h.users.Create(context.Background(), u); err != nil {
		h.t.Fatal(err)
	}
	return secret
}

func (h *harness) user(name string) store.User {
	h.t.Helper()
	u, err := h.users.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return u
}

func (h *harness) update(name string, fn func(*store.User)) {
	h.t.Helper()
	if _, err := h.users.Update(context.Background(), name, func(u *store.User) error { fn(u); return nil }); err != nil {
		h.t.Fatal(err)
	}
}

func totpCode(t *testing.T, secret string, at time.Time) string {
	t.Helper()
	c, err := hotp.GenerateCodeCustom(secret, uint64(at.Unix()/30), hotp.ValidateOpts{Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// browser keeps the session cookie the way a browser would.
type browser struct {
	h      *harness
	cookie string
	// device is the known-device cookie, kept like a browser would.
	device string
	csrf   string
	origin string
	ip     string
}

func (h *harness) browser() *browser {
	return &browser{h: h, origin: testOrigin, ip: "192.0.2.10:40000"}
}

// do sends a request. hdr is name/value pairs; an empty value deletes.
func (b *browser) do(method, path, body string, hdr ...string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, testOrigin+path, strings.NewReader(body))
	req.RemoteAddr = b.ip
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
	}
	if b.origin != "" {
		req.Header.Set("Origin", b.origin)
	}
	if b.cookie != "" {
		name, _ := b.h.svc.Cookie()
		req.AddCookie(&http.Cookie{Name: name, Value: b.cookie})
	}
	if b.device != "" {
		req.AddCookie(&http.Cookie{Name: b.h.svc.deviceCookieName(), Value: b.device})
	}
	if b.csrf != "" {
		req.Header.Set(CSRFHeader, b.csrf)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i+1] == "" {
			req.Header.Del(hdr[i])
		} else {
			req.Header.Set(hdr[i], hdr[i+1])
		}
	}
	rr := httptest.NewRecorder()
	b.h.h.ServeHTTP(rr, req)
	for _, c := range rr.Result().Cookies() {
		if c.Name == b.h.svc.deviceCookieName() {
			b.device = c.Value
		}
		if name, _ := b.h.svc.Cookie(); c.Name == name {
			if c.MaxAge < 0 {
				b.cookie = ""
			} else {
				b.cookie = c.Value
			}
		}
	}
	return rr
}

func (b *browser) post(path, body string, hdr ...string) *httptest.ResponseRecorder {
	return b.do(http.MethodPost, path, body, hdr...)
}

func (b *browser) login(name, pw string) *httptest.ResponseRecorder {
	body, _ := json.Marshal(loginRequest{Username: name, Password: pw})
	return b.post("/api/auth/login", string(body))
}

// me calls /api/me and remembers the CSRF token.
func (b *browser) me() (*httptest.ResponseRecorder, map[string]any) {
	rr := b.do(http.MethodGet, "/api/me", "")
	var m map[string]any
	_ = json.Unmarshal(rr.Body.Bytes(), &m)
	if tok, ok := m["csrfToken"].(string); ok {
		b.csrf = tok
	}
	return rr, m
}

// fullLogin logs in with password and TOTP and fetches the CSRF token.
func (b *browser) fullLogin(name, secret string) {
	b.h.t.Helper()
	if rr := b.login(name, testPassword); rr.Code != http.StatusOK {
		b.h.t.Fatalf("login: %d %s", rr.Code, rr.Body)
	}
	if secret != "" {
		rr := b.post("/api/auth/totp", `{"code":"`+totpCode(b.h.t, secret, b.h.clock.Now())+`"}`)
		if rr.Code != http.StatusOK {
			b.h.t.Fatalf("totp: %d %s", rr.Code, rr.Body)
		}
	}
	if rr, _ := b.me(); rr.Code != http.StatusOK {
		b.h.t.Fatalf("me: %d %s", rr.Code, rr.Body)
	}
}

func errCode(rr *httptest.ResponseRecorder) string {
	var e struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &e)
	return e.Error.Code
}

func expect(t *testing.T, rr *httptest.ResponseRecorder, status int, code string) {
	t.Helper()
	if rr.Code != status || errCode(rr) != code {
		t.Fatalf("got %d %q (%s), want %d %q", rr.Code, errCode(rr), strings.TrimSpace(rr.Body.String()), status, code)
	}
}

func (h *harness) actions() []string {
	var out []string
	for _, e := range h.rec.Events() {
		out = append(out, e.Action.String()+":"+e.Outcome.String())
	}
	return out
}
