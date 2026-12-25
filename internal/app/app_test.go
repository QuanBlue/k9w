package app

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/pquerna/otp"
	"github.com/pquerna/otp/hotp"
	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/auth"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/server"
	"github.com/QuanBlue/k9w/internal/store"
)

// Obviously fake test credentials.
const (
	testPassword  = "fake-password-for-tests"
	wrongPassword = "fake-wrong-password-x"
)

var cheap = auth.PasswordParams{Memory: 64, Time: 1, Threads: 1, SaltLen: 16, KeyLen: 32}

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

type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// fakeKube is a Kubernetes API that records who each request acts as.
// fakeClusterTest stands for the connection test: every server answers,
// except those named "unreachable".
func fakeClusterTest(_ context.Context, c clusters.Credentials) clusters.TestResult {
	if strings.Contains(c.Server, "unreachable") {
		return clusters.TestResult{Warnings: []string{}, Error: "cannot read /version: connection refused"}
	}
	return clusters.TestResult{OK: true, Version: "v1.34.0", CanImpersonate: true, Warnings: []string{}}
}

type fakeKube struct {
	srv *httptest.Server
	mu  sync.Mutex
	as  []string
}

func newFakeKube(t *testing.T) *fakeKube {
	f := &fakeKube{}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		f.as = append(f.as, r.URL.Path+" as "+sentAs(r)+" "+strings.Join(r.Header.Values("Impersonate-Group"), ","))
		f.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/version":
			io.WriteString(w, `{"gitVersion":"v1.34.0"}`)
		case "/api/v1/namespaces":
			io.WriteString(w, `{"metadata":{},"items":[{"metadata":{"name":"default"}}]}`)
		default:
			w.WriteHeader(http.StatusForbidden)
			io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":403,"reason":"Forbidden","message":"forbidden by the fake API"}`)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeKube) requests() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.as)
}

type env struct {
	t      *testing.T
	srv    *httptest.Server
	origin string
	app    *App
	clock  *fakeClock
	audit  *syncBuffer
	users  *store.UserStore
	kube   *fakeKube
	base   string
}

func newEnv(t *testing.T, extra ...string) *env { return newEnvBase(t, "", extra...) }

// envClusterLimit is the cluster rate limit of the test apps: high, because
// the tests call the clusters API far more than 10 times a minute. The test of
// the limit itself sets it back to 0 (the default) before it builds an app.
var envClusterLimit = 1000

// newEnvBase serves under a base path ("" or "/a/k9w").
func newEnvBase(t *testing.T, base string, extra ...string) *env {
	t.Helper()
	return newEnvDeps(t, base, nil, extra...)
}

// newEnvDeps is newEnvBase with a change to the dependencies before the app
// is built.
func newEnvDeps(t *testing.T, base string, change func(*Deps), extra ...string) *env {
	t.Helper()
	srv := httptest.NewUnstartedServer(nil)
	addr := srv.Listener.Addr().String()
	origin := "http://" + addr
	// The tests count minutes of idle time; the default is 12 h.
	args := append([]string{"--session-idle-timeout=30m", "--kubeconfig=/unused", "--users-file=/unused/users.json", "--external-url", origin + base, "--listen", addr}, extra...)
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	fk := newFakeKube(t)
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: fk.srv.URL}, "test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	ub := store.NewMemoryBackend()
	clk := &fakeClock{t: time.Now().Truncate(30 * time.Second).Add(time.Second)}
	ab := &syncBuffer{}
	deps := Deps{
		Factory: f, UsersBackend: ub, KeysBackend: store.NewMemoryBackend(), ClusterTest: fakeClusterTest,
		Audit: ab, Now: clk.Now, PasswordParams: cheap, RecheckInterval: 20 * time.Millisecond, Version: "v0.0.0-test",
		ClusterRateLimit: envClusterLimit,
	}
	if change != nil {
		change(&deps)
	}
	a, err := New(context.Background(), cfg, deps)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(a.Close)
	openPrimary(t, a, cfg.Groups)
	srv.Config.Handler = a.Server.Handler()
	srv.Start()
	t.Cleanup(srv.Close)
	return &env{t: t, srv: srv, origin: origin, app: a, clock: clk, audit: ab, users: signedUsers(t, a, ub), kube: fk, base: base}
}

func (e *env) addUser(name string, groups ...string) {
	e.t.Helper()
	h, err := auth.HashPassword(testPassword, cheap)
	if err != nil {
		e.t.Fatal(err)
	}
	if err := e.users.Create(context.Background(), store.User{Username: name, PasswordHash: h, Groups: groups}); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) update(name string, fn func(*store.User)) {
	e.t.Helper()
	if _, err := e.users.Update(context.Background(), name, func(u *store.User) error { fn(u); return nil }); err != nil {
		e.t.Fatal(err)
	}
}

// expire lets the auth service's 5 s user cache lapse, as for a change made
// by the CLI in another process.
func (e *env) expire() { e.clock.Advance(6 * time.Second) }

func (e *env) code(secret string) string {
	e.t.Helper()
	c, err := hotp.GenerateCodeCustom(secret, uint64(e.clock.Now().Unix()/30), hotp.ValidateOpts{Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
	if err != nil {
		e.t.Fatal(err)
	}
	return c
}

// client keeps the session cookie the way a browser does.
type client struct {
	e      *env
	cookie string
	csrf   string
	// totp is the secret enroll made for this client.
	totp string
}

func (e *env) client() *client { return &client{e: e} }

type resp struct {
	status int
	body   []byte
	header http.Header
}

func (r resp) code() string {
	var b struct {
		Error struct{ Code string } `json:"error"`
	}
	_ = json.Unmarshal(r.body, &b)
	return b.Error.Code
}

func (r resp) json() map[string]any {
	var m map[string]any
	_ = json.Unmarshal(r.body, &m)
	return m
}

// do sends a request with Origin, cookie and CSRF token. hdr pairs override;
// an empty value removes the header.
func (c *client) do(method, path, body string, hdr ...string) resp {
	c.e.t.Helper()
	req, err := http.NewRequest(method, c.e.srv.URL+c.e.base+path, strings.NewReader(body))
	if err != nil {
		c.e.t.Fatal(err)
	}
	if method != http.MethodGet {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Origin", c.e.origin)
	}
	if c.cookie != "" {
		req.AddCookie(&http.Cookie{Name: c.e.cookieName(), Value: c.cookie})
	}
	if c.csrf != "" {
		req.Header.Set(auth.CSRFHeader, c.csrf)
	}
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i+1] == "" {
			req.Header.Del(hdr[i])
		} else {
			req.Header.Set(hdr[i], hdr[i+1])
		}
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		c.e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	for _, ck := range res.Cookies() {
		if ck.Name != c.e.cookieName() {
			continue
		}
		if !ck.Secure || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Path != c.e.cookiePath() || ck.Domain != "" {
			c.e.t.Fatalf("cookie attributes %+v", ck)
		}
		if ck.MaxAge < 0 {
			c.cookie = ""
		} else {
			c.cookie = ck.Value
		}
	}
	return resp{res.StatusCode, b, res.Header}
}

func (c *client) post(path, body string, hdr ...string) resp {
	return c.do(http.MethodPost, path, body, hdr...)
}

func (c *client) me() resp {
	r := c.do(http.MethodGet, "/api/me", "")
	if tok, ok := r.json()["csrfToken"].(string); ok {
		c.csrf = tok
	}
	return r
}

func expect(t *testing.T, r resp, status int, code string) {
	t.Helper()
	if r.status != status || r.code() != code {
		t.Fatalf("got %d %q (%s), want %d %q", r.status, r.code(), bytes.TrimSpace(r.body), status, code)
	}
}

func (c *client) login(name, pw string) resp {
	b, _ := json.Marshal(map[string]string{"username": name, "password": pw})
	return c.post("/api/auth/login", string(b))
}

// enroll runs the first login of a user without TOTP and returns the TOTP
// secret and the recovery codes.
func (c *client) enroll(name string) (string, []string) {
	t := c.e.t
	t.Helper()
	if r := c.login(name, testPassword); r.status != 200 || r.json()["next"] != "enroll_totp" {
		t.Fatalf("login: %d %s", r.status, r.body)
	}
	r := c.post("/api/auth/totp/enroll", `{}`)
	secret, _ := r.json()["secret"].(string)
	if r.status != 200 || secret == "" {
		t.Fatalf("enroll start: %d %s", r.status, r.body)
	}
	r = c.post("/api/auth/totp/enroll", `{"code":"`+c.e.code(secret)+`"}`)
	var conf struct {
		RecoveryCodes []string `json:"recoveryCodes"`
	}
	if err := json.Unmarshal(r.body, &conf); err != nil || r.status != 200 || len(conf.RecoveryCodes) != 10 {
		t.Fatalf("enroll confirm: %d %s", r.status, r.body)
	}
	if r := c.me(); r.status != 200 {
		t.Fatalf("me: %d %s", r.status, r.body)
	}
	c.totp = secret
	return secret, conf.RecoveryCodes
}

// dial opens /ws with the client's cookie.
func (c *client) dial() (*websocket.Conn, *http.Response, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	h := http.Header{}
	h.Set("Origin", c.e.origin)
	if c.cookie != "" {
		h.Set("Cookie", c.e.cookieName()+"="+c.cookie)
	}
	return websocket.Dial(ctx, "ws"+strings.TrimPrefix(c.e.srv.URL, "http")+c.e.base+"/ws", &websocket.DialOptions{HTTPHeader: h})
}

func (c *client) mustDial() *websocket.Conn {
	c.e.t.Helper()
	ws, _, err := c.dial()
	if err != nil {
		c.e.t.Fatal(err)
	}
	c.e.t.Cleanup(func() { ws.CloseNow() })
	return ws
}

func refused(t *testing.T, c *client, status int, code string) {
	t.Helper()
	ws, res, err := c.dial()
	if err == nil {
		ws.CloseNow()
		t.Fatal("upgrade accepted")
	}
	if res == nil || res.StatusCode != status {
		t.Fatalf("upgrade: %v %v", res, err)
	}
	b, _ := io.ReadAll(res.Body)
	if got := (resp{body: b}).code(); got != code {
		t.Fatalf("upgrade code %q, want %q", got, code)
	}
}

type frame struct {
	ID     string `json:"id"`
	T      string `json:"t"`
	Code   int    `json:"code"`
	Reason string `json:"reason"`
}

// send writes a JSON message and returns the next text frame for its id.
// sendOrClosed is send on a socket the server may close because its session
// ended: closed reports that it did (with the reason "session ended").
func sendOrClosed(t *testing.T, ws *websocket.Conn, msg string) (frame, bool) {
	t.Helper()
	var m struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(msg), &m)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	ended := func(err error) bool {
		return websocket.CloseStatus(err) == websocket.StatusPolicyViolation && strings.Contains(err.Error(), "session ended")
	}
	if err := ws.Write(ctx, websocket.MessageText, []byte(msg)); err != nil && !ended(err) {
		// A write on a socket that is closing: the read says why.
		if _, _, rerr := ws.Read(ctx); ended(rerr) {
			return frame{}, true
		}
		t.Fatal(err)
	}
	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			if ended(err) {
				return frame{}, true
			}
			t.Fatalf("read: %v", err)
		}
		if typ != websocket.MessageText {
			continue
		}
		var f frame
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if f.ID == m.ID {
			return f, false
		}
	}
}

func send(t *testing.T, ws *websocket.Conn, msg string) frame {
	t.Helper()
	var m struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal([]byte(msg), &m)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(msg)); err != nil {
		t.Fatal(err)
	}
	for {
		typ, b, err := ws.Read(ctx)
		if err != nil {
			t.Fatalf("read: %v", err)
		}
		if typ != websocket.MessageText {
			continue
		}
		var f frame
		if err := json.Unmarshal(b, &f); err != nil {
			t.Fatal(err)
		}
		if f.ID == m.ID {
			return f
		}
	}
}

// waitClosed waits for the server to close the socket for a policy reason.
func waitClosed(t *testing.T, ws *websocket.Conn) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		_, _, err := ws.Read(ctx)
		if err == nil {
			continue
		}
		if websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
			t.Fatalf("socket ended with %v, want policy close", err)
		}
		return
	}
}

// open reports whether the socket still answers.
func open(t *testing.T, ws *websocket.Conn, id string) {
	t.Helper()
	if f := send(t, ws, `{"op":"nope","id":"`+id+`"}`); f.T != "err" || f.Code != 400 {
		t.Fatalf("frame %+v", f)
	}
}

func TestLoginFlow(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", "k9w:viewer")

	// No session.
	anon := e.client()
	expect(t, anon.me(), 401, "unauthenticated")
	expect(t, anon.do("GET", "/api/namespaces", ""), 401, "unauthenticated")
	refused(t, anon, 401, "unauthenticated")

	// Pre-session requests need the exact Origin; credentials are checked
	// with one answer for every mistake.
	c := e.client()
	body := `{"username":"alice","password":"` + testPassword + `"}`
	expect(t, c.post("/api/auth/login", body, "Origin", "http://evil.example.com"), 403, "invalid_origin")
	expect(t, c.post("/api/auth/login", body, "Origin", ""), 403, "invalid_origin")
	expect(t, c.login("alice", wrongPassword), 401, "invalid_credentials")
	expect(t, c.login("nobody", testPassword), 401, "invalid_credentials")

	// Password accepted, TOTP enrollment pending: that cookie reaches nothing.
	if r := c.login("alice", testPassword); r.status != 200 || r.json()["next"] != "enroll_totp" || c.cookie == "" {
		t.Fatalf("login: %d %s", r.status, r.body)
	}
	if r := c.do("GET", "/api/auth/login", ""); r.header.Get("Cache-Control") != "no-store" || r.header.Get("Content-Security-Policy") == "" || r.header.Get("X-Content-Type-Options") != "nosniff" {
		t.Fatalf("auth response headers %v", r.header)
	}
	expect(t, c.me(), 401, "enroll_required")
	expect(t, c.do("GET", "/api/namespaces", ""), 401, "enroll_required")
	refused(t, c, 401, "enroll_required")
	c.cookie = ""

	secret, recovery := c.enroll("alice")
	r := c.me()
	m := r.json()
	if r.status != 200 || m["username"] != "alice" || m["mode"] != "local" || m["csrfToken"] == "" || m["cluster"] != "test" {
		t.Fatalf("me: %s", r.body)
	}
	if g, _ := m["groups"].([]any); len(g) != 1 || g[0] != "k9w:viewer" {
		t.Fatalf("groups %v", m["groups"])
	}
	// Enrolling verified a TOTP code: that counts as a step-up.
	until, _ := m["stepUpValidUntil"].(string)
	if ts, err := time.Parse(time.RFC3339, until); err != nil || !ts.Equal(e.clock.Now().Add(auth.StepUpWindow).Truncate(time.Second)) {
		t.Fatalf("stepUpValidUntil %q", until)
	}
	if r.header.Get("Cache-Control") != "no-store" {
		t.Fatal("me is cacheable")
	}

	// Requests act as k9w:alice with her groups.
	if r := c.do("GET", "/api/namespaces", ""); r.status != 200 {
		t.Fatalf("namespaces: %d %s", r.status, r.body)
	}
	if got := e.kube.requests(); !slices.Contains(got, "/api/v1/namespaces as k9w:alice k9w:viewer") {
		t.Fatalf("kube requests %v", got)
	}
	// Kubernetes errors pass through with their status.
	expect(t, c.do("GET", "/api/object/_/v1/secrets/default/db", ""), 403, "forbidden")

	// CSRF on everything that is not a pre-session auth request.
	tok := c.csrf
	c.csrf = ""
	expect(t, c.post("/api/me", `{}`), 403, "csrf_failed")
	expect(t, c.post("/api/auth/logout", `{}`), 403, "csrf_failed")
	expect(t, c.post("/api/auth/stepup", `{"code":"000000"}`), 403, "csrf_failed")
	expect(t, c.post("/api/auth/logout-all", `{}`), 403, "csrf_failed")
	c.csrf = "x" + tok
	expect(t, c.post("/api/auth/logout", `{}`), 403, "csrf_failed")
	c.csrf = tok
	expect(t, c.post("/api/me", `{}`), 405, "method_not_allowed")

	// Second login: TOTP pending. Reusing the enrollment code fails.
	c2 := e.client()
	if r := c2.login("alice", testPassword); r.json()["next"] != "totp" {
		t.Fatalf("second login: %s", r.body)
	}
	expect(t, c2.me(), 401, "totp_required")
	expect(t, c2.do("GET", "/api/namespaces", ""), 401, "totp_required")
	refused(t, c2, 401, "totp_required")
	expect(t, c2.post("/api/auth/totp", `{"code":"`+e.code(secret)+`"}`), 401, "invalid_credentials")
	e.clock.Advance(30 * time.Second)
	if r := c2.post("/api/auth/totp", `{"code":"`+e.code(secret)+`"}`); r.status != 200 {
		t.Fatalf("totp: %d %s", r.status, r.body)
	}
	if r := c2.me(); r.status != 200 {
		t.Fatalf("me after totp: %d %s", r.status, r.body)
	}

	// A recovery code works once.
	c3, c4 := e.client(), e.client()
	c3.login("alice", testPassword)
	if r := c3.post("/api/auth/totp", `{"recoveryCode":"`+recovery[0]+`"}`); r.status != 200 {
		t.Fatalf("recovery: %d %s", r.status, r.body)
	}
	c4.login("alice", testPassword)
	expect(t, c4.post("/api/auth/totp", `{"recoveryCode":"`+recovery[0]+`"}`), 401, "invalid_credentials")

	// Logout ends this session only.
	old := c.cookie
	if r := c.post("/api/auth/logout", `{}`); r.status != 200 || c.cookie != "" {
		t.Fatalf("logout: %d %s", r.status, r.body)
	}
	c.cookie = old
	expect(t, c.me(), 401, "unauthenticated")
	if r := c2.me(); r.status != 200 {
		t.Fatalf("other session after logout: %d", r.status)
	}

	// Audit lines carry the spec's fields and no secret material.
	lines := e.audit.String()
	for _, want := range []string{`"action":"login"`, `"action":"totp_enroll"`, `"action":"totp_verify"`, `"action":"recovery_code"`, `"action":"logout"`} {
		if !strings.Contains(lines, want) {
			t.Errorf("audit lacks %s", want)
		}
	}
	for _, l := range strings.Split(strings.TrimSpace(lines), "\n") {
		var f map[string]any
		if err := json.Unmarshal([]byte(l), &f); err != nil {
			t.Fatalf("audit line %q", l)
		}
		wantFields := 8
		if (f["action"] == "totp_verify" || f["action"] == "recovery_code") && f["outcome"] == "success" {
			wantFields = 9
			if f["detail"] != "device=new" {
				t.Fatalf("audit line %q detail=%v, want device=new", l, f["detail"])
			}
		}
		if f["action"] == "object_read" {
			// The cluster refused a read: which view of which cluster.
			wantFields = 9
			if d, _ := f["detail"].(string); f["outcome"] != "denied" || !strings.HasPrefix(d, "cluster=default view=") {
				t.Fatalf("audit line %q", l)
			}
		}
		if f["action"] == "security_event" {
			// A refused request of the session ended above: its kind only.
			wantFields = 9
			if d, _ := f["detail"].(string); !strings.HasPrefix(d, "kind=") {
				t.Fatalf("audit line %q detail=%v, want kind=", l, f["detail"])
			}
		}
		if len(f) != wantFields {
			t.Fatalf("audit line %q has %d fields, want %d", l, len(f), wantFields)
		}
		for _, k := range []string{"time", "user", "sourceIP", "action", "resource", "namespace", "name", "outcome"} {
			if _, ok := f[k]; !ok {
				t.Fatalf("audit line %q lacks %s", l, k)
			}
		}
	}
	for _, secretish := range []string{testPassword, wrongPassword, secret, recovery[0], old, tok} {
		if strings.Contains(lines, secretish) {
			t.Fatalf("audit log contains secret material %q", secretish)
		}
	}
}

func TestRateLimit(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", "k9w:viewer")
	c := e.client()
	var last resp
	for range 12 {
		if last = c.login("alice", wrongPassword); last.status == 429 {
			break
		}
		expect(t, last, 401, "invalid_credentials")
	}
	// The third failure from one address starts a wait for that address.
	expect(t, last, 429, "locked")
	if last.header.Get("Retry-After") == "" {
		t.Fatal("no Retry-After")
	}
}

func TestExecStepUp(t *testing.T) {
	e := newEnv(t, "--feature-exec")
	e.addUser("bob", "k9w:super-admin")
	secret, recovery := e.client().enroll("bob")

	// A recovery-code login has no step-up.
	c := e.client()
	c.login("bob", testPassword)
	if r := c.post("/api/auth/totp", `{"recoveryCode":"`+recovery[0]+`"}`); r.status != 200 {
		t.Fatalf("recovery login: %d %s", r.status, r.body)
	}
	if r := c.me(); r.status != 200 || r.json()["stepUpValidUntil"] != nil {
		t.Fatalf("me: %s", r.body)
	}
	ws := c.mustDial()
	exec := func(id string) frame {
		return send(t, ws, `{"op":"exec","id":"`+id+`","ns":"default","pod":"web-0","container":"c","command":["sh"]}`)
	}
	if f := exec("e1"); f.T != "err" || f.Code != 401 || f.Reason != "stepup_required" {
		t.Fatalf("exec without step-up: %+v", f)
	}

	// Step up over HTTP. It replaces the session: the socket opened with the
	// old cookie does not gain it, a new socket does.
	e.clock.Advance(30 * time.Second)
	r := c.post("/api/auth/stepup", `{"code":"`+e.code(secret)+`"}`)
	if r.status != 200 || r.json()["stepUpValidUntil"] == nil {
		t.Fatalf("stepup: %d %s", r.status, r.body)
	}
	// The step-up revoked the old session ID, so the socket's periodic
	// re-check (every 20 ms here) may close it before the exec is answered:
	// either way the old socket gained nothing.
	if f, closed := sendOrClosed(t, ws, `{"op":"exec","id":"e1b","ns":"default","pod":"web-0","container":"c","command":["sh"]}`); !closed && (f.T != "err" || f.Reason != "stepup_required") {
		t.Fatalf("exec on the old socket: %+v", f)
	}
	if r := c.me(); r.status != 200 {
		t.Fatalf("me after stepup: %d %s", r.status, r.body)
	}
	ws = c.mustDial()
	// Exec now passes the gate and reaches the API server, which refuses it.
	if f := exec("e2"); f.Reason == "stepup_required" || f.T != "err" {
		t.Fatalf("exec after step-up: %+v", f)
	}
	if got := e.kube.requests(); !slices.ContainsFunc(got, func(s string) bool {
		return strings.HasPrefix(s, "/api/v1/namespaces/default/pods/web-0/exec as k9w:bob k9w:admin")
	}) {
		t.Fatalf("exec not sent as bob: %v", got)
	}
	if r := c.me(); r.json()["stepUpValidUntil"] == nil {
		t.Fatalf("me after stepup: %s", r.body)
	}

	// 16 minutes later, with activity in between, the step-up has expired.
	e.clock.Advance(8 * time.Minute)
	c.me()
	e.clock.Advance(8 * time.Minute)
	if r := c.me(); r.status != 200 || r.json()["stepUpValidUntil"] != nil {
		t.Fatalf("me: %d %s", r.status, r.body)
	}
	if f := exec("e3"); f.Reason != "stepup_required" {
		t.Fatalf("exec with an old step-up: %+v", f)
	}

	// A wrong step-up code is refused and changes nothing.
	expect(t, c.post("/api/auth/stepup", `{"code":"000000"}`), 401, "invalid_credentials")
	if f := exec("e4"); f.Reason != "stepup_required" {
		t.Fatalf("exec after a failed step-up: %+v", f)
	}

	lines := e.audit.String()
	for _, want := range []string{
		`"user":"bob","sourceIP":"127.0.0.1","action":"exec_start","resource":"pods/exec","namespace":"default","name":"web-0","outcome":"denied"`,
		// The API server refused the exec: one record, no shell that "started".
		`"action":"exec_start","resource":"pods/exec","namespace":"default","name":"web-0","outcome":"denied","detail":"container=c cmd=sh session=`,
		`"action":"stepup","resource":"","namespace":"","name":"","outcome":"success"`,
		`"action":"stepup","resource":"","namespace":"","name":"","outcome":"failure"`,
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("audit lacks %s\n%s", want, lines)
		}
	}
	if strings.Contains(lines, `"action":"exec_end"`) {
		t.Fatalf("a refused exec has an end record: %s", lines)
	}
	if strings.Contains(lines, secret) || strings.Contains(lines, testPassword) || strings.Contains(lines, c.cookie) {
		t.Fatal("audit log contains secret material")
	}
}

func TestExecFeatureDisabled(t *testing.T) {
	e := newEnv(t)
	e.addUser("bob", "k9w:super-admin")
	c := e.client()
	c.enroll("bob")
	ws := c.mustDial()
	f := send(t, ws, `{"op":"exec","id":"e1","ns":"default","pod":"web-0","command":["sh"]}`)
	if f.Code != 403 || f.Reason != "feature_disabled" {
		t.Fatalf("frame %+v", f)
	}
	if !strings.Contains(e.audit.String(), `"user":"bob","sourceIP":"127.0.0.1","action":"feature_denied","resource":"pods/exec","namespace":"default","name":"web-0","outcome":"denied"`) {
		t.Fatalf("audit %s", e.audit.String())
	}
}

func TestSocketEndsWithSession(t *testing.T) {
	e := newEnv(t)
	for _, n := range []string{"alice", "carol", "dave", "erin"} {
		e.addUser(n, "k9w:viewer")
	}

	t.Run("disable", func(t *testing.T) {
		c := e.client()
		c.enroll("alice")
		ws := c.mustDial()
		open(t, ws, "x")
		// What `k9w user disable` does, from another process.
		e.update("alice", func(u *store.User) { u.Disabled = true; u.SessionEpoch++ })
		e.expire()
		waitClosed(t, ws)
		expect(t, c.me(), 401, "unauthenticated")
	})

	t.Run("logout-all", func(t *testing.T) {
		c, other := e.client(), e.client()
		secret, _ := c.enroll("carol")
		e.clock.Advance(30 * time.Second)
		other.login("carol", testPassword)
		other.post("/api/auth/totp", `{"code":"`+e.code(secret)+`"}`)
		ws := other.mustDial()
		open(t, ws, "x")
		if r := c.post("/api/auth/logout-all", `{}`); r.status != 200 {
			t.Fatalf("logout-all: %d %s", r.status, r.body)
		}
		waitClosed(t, ws)
		expect(t, other.me(), 401, "unauthenticated")
	})

	t.Run("logout", func(t *testing.T) {
		c := e.client()
		c.enroll("dave")
		ws := c.mustDial()
		open(t, ws, "x")
		cookie := c.cookie
		c.post("/api/auth/logout", `{}`)
		waitClosed(t, ws)
		c.cookie = cookie
		refused(t, c, 401, "unauthenticated")
	})

	t.Run("idle", func(t *testing.T) {
		c := e.client()
		c.enroll("erin")
		ws := c.mustDial()
		// An active tab: HTTP activity every 20 minutes keeps the socket.
		for i := range 3 {
			e.clock.Advance(20 * time.Minute)
			if r := c.me(); r.status != 200 {
				t.Fatalf("me %d: %d", i, r.status)
			}
			time.Sleep(100 * time.Millisecond) // several re-checks
			open(t, ws, "x")
		}
		// Socket traffic alone is not activity: abandoned, it is closed
		// once the idle timeout has passed.
		e.clock.Advance(29 * time.Minute)
		time.Sleep(100 * time.Millisecond)
		open(t, ws, "y")
		e.clock.Advance(time.Minute)
		waitClosed(t, ws)
		expect(t, c.me(), 401, "unauthenticated")
	})
}

func TestGroupsOutsideAllowlist(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", "k9w:viewer")
	c := e.client()
	c.enroll("alice")
	ws := c.mustDial()
	open(t, ws, "x")

	// The record is edited behind k9w's back.
	e.update("alice", func(u *store.User) { u.Groups = []string{"k9w:viewer", "system:masters"} })
	e.expire()
	waitClosed(t, ws)
	expect(t, c.me(), 403, "forbidden")
	expect(t, c.do("GET", "/api/namespaces", ""), 403, "forbidden")
	refused(t, c, 403, "forbidden")
	expect(t, e.client().login("alice", testPassword), 403, "forbidden")

	for _, g := range []string{"team:ops", "system:authenticated", "k9w:Admin"} {
		e.update("alice", func(u *store.User) { u.Groups = []string{g} })
		e.expire()
		expect(t, e.client().login("alice", testPassword), 403, "forbidden")
	}
	for _, r := range e.kube.requests() {
		if strings.Contains(r, "system:") {
			t.Fatalf("reserved group sent: %s", r)
		}
	}
}

// The adapter refuses identities the kube factory would refuse, even when
// the auth service's allowlist is wider.
func TestIdentityCheckedTwice(t *testing.T) {
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "x", []string{"k9w:viewer"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	a := NewAuth(nil, f, nil)
	if _, err := a.identity(auth.Session{Username: "alice", Groups: []string{"k9w:super-admin"}}); err == nil {
		t.Fatal("group outside the factory allowlist accepted")
	}
	if _, err := a.identity(auth.Session{Username: "system:admin"}); err == nil {
		t.Fatal("reserved username accepted")
	}
	id, err := a.identity(auth.Session{Username: "alice", Groups: []string{"k9w:viewer"}})
	if err != nil || id.Username != "alice" || id.Dev {
		t.Fatalf("%+v %v", id, err)
	}
	// Without the middleware there is no session.
	r := httptest.NewRequest("GET", "/api/me", nil)
	if _, err := a.Identify(r); err == nil || a.CheckCSRF(r) || a.CSRFToken(r) != "" {
		t.Fatal("request without middleware authenticated")
	}
	if _, ok := a.StepUp(r); ok {
		t.Fatal("step-up without session")
	}
	if a.Recheck(r) == nil {
		t.Fatal("recheck without session passed")
	}
}

func TestLocalModeFiles(t *testing.T) {
	dir := t.TempDir()
	usersFile := filepath.Join(dir, "users.json")
	cfg, err := config.Load([]string{"--kubeconfig=/unused", "--users-file=" + usersFile, "--external-url", "http://127.0.0.1:8080"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "x", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	a, err := New(context.Background(), cfg, Deps{Factory: f, PasswordParams: cheap, Audit: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	a.Close()
	if a.Auth == nil || !a.NoUsers || a.UsersFile != usersFile || a.KeysFile != filepath.Join(dir, "users.keys.json") {
		t.Fatalf("%+v", a)
	}
	st, err := os.Stat(a.KeysFile)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("keys file %v %v", st, err)
	}
	// Restarting reuses the keys.
	before, _ := os.ReadFile(a.KeysFile)
	a2, err := New(context.Background(), cfg, Deps{Factory: f, PasswordParams: cheap, Audit: io.Discard})
	if err != nil {
		t.Fatal(err)
	}
	a2.Close()
	if after, _ := os.ReadFile(a.KeysFile); !bytes.Equal(before, after) {
		t.Fatal("keys regenerated")
	}
	// A keys file readable by others stops the start.
	if err := os.Chmod(a.KeysFile, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := New(context.Background(), cfg, Deps{Factory: f, PasswordParams: cheap, Audit: io.Discard}); err == nil || !strings.Contains(err.Error(), "chmod 600") {
		t.Fatalf("loose keys file: %v", err)
	}
}

func TestInClusterMissingSecrets(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusNotFound)
		io.WriteString(w, `{"kind":"Status","code":404,"reason":"NotFound","message":"secrets not found"}`)
	}))
	defer api.Close()
	getenv := func(k string) string {
		return map[string]string{"KUBERNETES_SERVICE_HOST": "10.96.0.1", "KUBERNETES_SERVICE_PORT": "443"}[k]
	}
	cfg, err := config.Load([]string{"--external-url", "https://k9w.example.test", "--listen", "0.0.0.0:8080"}, getenv, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	rc := &rest.Config{Host: api.URL}
	f, err := kube.NewImpersonatingFactory(rc, "in-cluster", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	ub, _ := store.NewSecretBackend(rc, "k9w", store.UsersSecretName)
	kb, _ := store.NewSecretBackend(rc, "k9w", store.KeysSecretName)
	_, err = New(context.Background(), cfg, Deps{Factory: f, UsersBackend: ub, KeysBackend: kb, Audit: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "k9w/k9w-users does not exist") || !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	// Outside a pod the Secret store cannot be reached at all.
	_, err = New(context.Background(), cfg, Deps{Factory: f, Audit: io.Discard})
	if err == nil || !strings.Contains(err.Error(), "unable to load in-cluster configuration") {
		t.Fatalf("err = %v", err)
	}
}

func (e *env) cookieName() string { n, _ := e.app.Auth.Cookie(); return n }
func (e *env) cookiePath() string { _, p := e.app.Auth.Cookie(); return p }

func TestBasePathLogin(t *testing.T) {
	e := newEnvBase(t, "/a/k9w")
	if e.cookieName() != "__Secure-k9w" || e.cookiePath() != "/a/k9w" {
		t.Fatalf("cookie %s %s", e.cookieName(), e.cookiePath())
	}
	e.addUser("alice", "k9w:viewer")
	c := e.client()
	c.enroll("alice")
	if c.cookie == "" {
		t.Fatal("no cookie after enrollment")
	}
	r := c.me()
	if r.status != 200 || r.json()["basePath"] != "/a/k9w" {
		t.Fatalf("me: %d %s", r.status, r.body)
	}
	ws := c.mustDial()
	open(t, ws, "s1")

	// The root cookie name is not accepted under a base path.
	res, err := http.Get(e.srv.URL + "/api/me")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 404 {
		t.Fatalf("outside the base path: %d", res.StatusCode)
	}
	req, _ := http.NewRequest("GET", e.srv.URL+"/a/k9w/api/me", nil)
	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: c.cookie})
	res, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 401 {
		t.Fatalf("root cookie name accepted: %d", res.StatusCode)
	}

	if r := c.post("/api/auth/logout", "{}"); r.status/100 != 2 || c.cookie != "" {
		t.Fatalf("logout: %d %s cookie %q", r.status, r.body, c.cookie)
	}
	expect(t, c.me(), 401, "unauthenticated")
}

// TestWriteStepUp runs the write gates with the real authenticator: a TOTP
// at enrollment counts as a step-up, it expires after 15 minutes, a
// recovery-code login is none, and RBAC errors pass through.
func TestWriteStepUp(t *testing.T) {
	e := newEnv(t, "--read-only=false", "--feature-secret-reveal")
	e.addUser("bob", "k9w:super-admin")
	c := e.client()
	secret, recovery := c.enroll("bob")
	put := func() resp {
		return c.do(http.MethodPut, "/api/object/_/v1/configmaps/default/cm",
			`{"yaml":"apiVersion: v1\nkind: ConfigMap\nmetadata: {name: cm, namespace: default}\ndata: {k: fake-value-in-yaml}\n"}`)
	}
	// Fresh step-up: the request reaches the API server as bob, which refuses it.
	expect(t, put(), 403, "forbidden")
	if got := e.kube.requests(); !slices.ContainsFunc(got, func(s string) bool {
		return strings.HasSuffix(s, " as k9w:bob k9w:admin") && strings.HasPrefix(s, "/api")
	}) {
		t.Fatalf("not sent as bob: %v", got)
	}
	expect(t, c.do(http.MethodPut, "/api/object/_/v1/configmaps/default/cm", `{"yaml":"x: 1"}`, auth.CSRFHeader, ""), 403, "csrf_failed")

	// 16 minutes later the step-up has expired.
	e.clock.Advance(8 * time.Minute)
	c.me()
	e.clock.Advance(8 * time.Minute)
	c.me()
	n := len(e.kube.requests())
	expect(t, put(), 401, "stepup_required")
	expect(t, c.do(http.MethodGet, "/api/object/_/v1/secrets/default/db?reveal=true", ""), 401, "stepup_required")
	if len(e.kube.requests()) != n {
		t.Fatalf("the API server was called without a step-up: %v", e.kube.requests()[n:])
	}
	if r := c.post("/api/auth/stepup", `{"code":"`+e.code(secret)+`"}`); r.status != 200 {
		t.Fatalf("stepup: %d %s", r.status, r.body)
	}
	c.me() // the new session has a new CSRF token
	expect(t, put(), 403, "forbidden")

	// A recovery-code login is no step-up.
	c2 := e.client()
	c2.login("bob", testPassword)
	if r := c2.post("/api/auth/totp", `{"recoveryCode":"`+recovery[0]+`"}`); r.status != 200 {
		t.Fatalf("recovery login: %d %s", r.status, r.body)
	}
	c2.me()
	expect(t, c2.do(http.MethodDelete, "/api/object/_/v1/pods/default/web-0", ""), 401, "stepup_required")

	lines := e.audit.String()
	for _, want := range []string{
		`"user":"bob","sourceIP":"127.0.0.1","action":"apply","resource":"v1/configmaps","namespace":"default","name":"cm","outcome":"denied"`,
		`"user":"bob","sourceIP":"127.0.0.1","action":"secret_reveal","resource":"v1/secrets","namespace":"default","name":"db","outcome":"denied"`,
		`"user":"bob","sourceIP":"127.0.0.1","action":"delete","resource":"v1/pods","namespace":"default","name":"web-0","outcome":"denied"`,
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("audit lacks %s\n%s", want, lines)
		}
	}
	if got := strings.Count(lines, `"action":"apply"`); got != 4 {
		t.Errorf("%d apply lines, want 4 (RBAC, CSRF, step-up, RBAC)\n%s", got, lines)
	}
	if strings.Contains(lines, "fake-value-in-yaml") || strings.Contains(lines, secret) {
		t.Fatal("audit log holds request content")
	}
}

func TestWriteFeatureDisabledLocal(t *testing.T) {
	e := newEnv(t)
	e.addUser("bob", "k9w:super-admin")
	c := e.client()
	c.enroll("bob")
	n := len(e.kube.requests())
	expect(t, c.post("/api/scale/apps/v1/deployments/default/web", `{"replicas":2}`), 403, "feature_disabled")
	expect(t, c.do(http.MethodGet, "/api/object/_/v1/secrets/default/db?format=yaml&reveal=true", ""), 403, "feature_disabled")
	if len(e.kube.requests()) != n {
		t.Fatalf("the API server was called: %v", e.kube.requests()[n:])
	}
	lines := e.audit.String()
	for _, want := range []string{
		`"user":"bob","sourceIP":"127.0.0.1","action":"feature_denied","resource":"apps/v1/deployments/scale","namespace":"default","name":"web","outcome":"denied"`,
		`"user":"bob","sourceIP":"127.0.0.1","action":"feature_denied","resource":"v1/secrets/reveal","namespace":"default","name":"db","outcome":"denied"`,
	} {
		if !strings.Contains(lines, want) {
			t.Errorf("audit lacks %s\n%s", want, lines)
		}
	}
}

// signedUsers is a user store like the CLI's: it signs what it writes with the
// integrity key of the running app.
func signedUsers(t *testing.T, a *App, b store.Backend) *store.UserStore {
	t.Helper()
	k := *a.keys
	k.IntegrityPending = false
	u, err := store.NewUserStoreWithKeys(b, &k, nil)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

// /api/me tells the page when the login ends.
func TestMeReportsSessionEnd(t *testing.T) {
	e := newEnv(t)
	e.addUser("alice", "k9w:viewer")
	c := e.client()
	c.enroll("alice")
	login := e.clock.Now()
	r := c.me()
	if r.status != 200 {
		t.Fatalf("me: %d %s", r.status, r.body)
	}
	exp, err1 := time.Parse(time.RFC3339, r.json()["expiresAt"].(string))
	idle, err2 := time.Parse(time.RFC3339, r.json()["idleExpiresAt"].(string))
	if err1 != nil || err2 != nil {
		t.Fatalf("times: %v %v in %s", err1, err2, r.body)
	}
	if d := exp.Sub(login); d < 12*time.Hour-2*time.Second || d > 12*time.Hour {
		t.Fatalf("expiresAt %v is %v after login", exp, d)
	}
	if d := idle.Sub(login); d < 30*time.Minute-2*time.Second || d > 30*time.Minute {
		t.Fatalf("idleExpiresAt %v is %v after login", idle, d)
	}
}

// A port forward is tied to the login that made it (server.SessionBinder): the
// check it gets fails once that session is over, whatever ended it.
func TestBindSession(t *testing.T) {
	e := newEnv(t, "--feature-port-forward")
	e.addUser("alice", "k9w:editor")
	secret, _ := e.client().enroll("alice")
	login := func() *client {
		e.clock.Advance(30 * time.Second) // a TOTP code works once
		c := e.client()
		c.login("alice", testPassword)
		if r := c.post("/api/auth/totp", `{"code":"`+e.code(secret)+`"}`); r.status != 200 {
			t.Fatalf("totp: %d %s", r.status, r.body)
		}
		c.me()
		return c
	}
	type binding struct {
		id      string
		expires time.Time
		check   func(context.Context) error
		err     error
	}
	factory, err := kube.NewImpersonatingFactory(&rest.Config{Host: e.kube.srv.URL}, "test", []string{"k9w:viewer", "k9w:editor"}, 0)
	if err != nil {
		t.Fatal(err)
	}
	adapter := NewAuth(e.app.Auth, factory, nil)
	bind := func(c *client) (b binding) {
		r := httptest.NewRequest("POST", "/api/portforward", nil)
		if c.cookie != "" {
			r.AddCookie(&http.Cookie{Name: e.cookieName(), Value: c.cookie})
		}
		adapter.Middleware(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			b.id, b.expires, b.check, b.err = adapter.BindSession(r)
		})).ServeHTTP(httptest.NewRecorder(), r)
		return b
	}
	bound := func(c *client) binding {
		t.Helper()
		b := bind(c)
		if b.err != nil {
			t.Fatal(b.err)
		}
		if err := b.check(context.Background()); err != nil {
			t.Fatalf("check of a new binding: %v", err)
		}
		return b
	}
	over := func(why string, b binding) {
		t.Helper()
		var coded server.CodedError
		if err := b.check(context.Background()); !errors.As(err, &coded) || coded.HTTPStatus() >= 500 {
			t.Errorf("%s: check answered %v", why, err)
		}
	}

	if b := bind(e.client()); b.err == nil || b.check != nil || b.id != "" {
		t.Fatalf("bound without a session: %+v", b)
	}

	a, other := login(), login()
	first, second := bound(a), bound(other)
	if first.id == "" || first.id == second.id || strings.Contains(a.cookie, first.id) {
		t.Fatalf("session ids %q and %q", first.id, second.id)
	}
	if again := bound(a); again.id != first.id {
		t.Fatalf("the id of one session changed: %q, %q", first.id, again.id)
	}
	if left := first.expires.Sub(e.clock.Now()); left <= 0 || left > 12*time.Hour {
		t.Fatalf("expires in %v", left)
	}

	a.post("/api/auth/logout", `{}`)
	over("logout", first)
	if err := second.check(context.Background()); err != nil {
		t.Fatalf("another session went with it: %v", err)
	}

	// A step-up replaces the session.
	e.clock.Advance(30 * time.Second)
	if r := other.post("/api/auth/stepup", `{"code":"`+e.code(secret)+`"}`); r.status != 200 {
		t.Fatalf("stepup: %d %s", r.status, r.body)
	}
	over("step-up", second)
	if third := bound(other); third.id == second.id {
		t.Fatal("the id survived a step-up")
	}

	c, d := login(), login()
	third, fourth := bound(c), bound(d)
	d.post("/api/auth/logout-all", `{}`)
	over("logout-all", third)
	over("logout-all, own session", fourth)

	b := bound(login())
	e.update("alice", func(u *store.User) { u.Groups = []string{"k9w:viewer"} })
	e.expire()
	over("group change", b)

	b = bound(login())
	e.update("alice", func(u *store.User) { u.Disabled = true })
	e.expire()
	over("disabled account", b)
	e.update("alice", func(u *store.User) { u.Disabled = false })
	e.expire()

	b = bound(login())
	e.clock.Advance(31 * time.Minute)
	over("idle timeout", b)
}
