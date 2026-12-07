package server

import (
	"context"
	"crypto/tls"
	"errors"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/portforward"
	"github.com/QuanBlue/k9w/internal/store"
)

// c4SrvBase returns the options of a working local-mode server, for a test that
// changes one of them and calls New again.
func c4SrvBase(t *testing.T) Options {
	t.Helper()
	var got Options
	newEnvWith(t, fakeAPI(t).URL, false, &writeAuth{stepUp: true}, func(o *Options) { got = *o })
	return got
}

func c4SrvURL(t *testing.T, raw string) *url.URL {
	t.Helper()
	u, err := url.Parse(raw)
	if err != nil {
		t.Fatal(err)
	}
	return u
}

func TestC4Srv_AuditEventWithoutEvent(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	ev := auditEvent(r)
	if ev == nil || ev.Detail != "" {
		t.Fatalf("event %+v", ev)
	}
	// A note on a request outside gate goes to a throw-away event: nothing fails.
	auditNote(r, "k=v")
}

func TestC4Srv_SecurityHeadersHSTS(t *testing.T) {
	next := http.HandlerFunc(func(http.ResponseWriter, *http.Request) {})
	cfg := &config.Config{ExternalURL: c4SrvURL(t, "https://k9w.example.com")}
	s := &Server{cfg: cfg, csp: "default-src 'self'"}
	w := httptest.NewRecorder()
	s.securityHeaders(next).ServeHTTP(w, httptest.NewRequest("GET", "/", nil))
	if got := w.Header().Get("Strict-Transport-Security"); got != "max-age=63072000; includeSubDomains" {
		t.Fatalf("https external URL: HSTS %q", got)
	}
	// Plain http externally, but the request arrived over TLS (a proxy in front).
	s.cfg = &config.Config{ExternalURL: c4SrvURL(t, "http://k9w.example.com")}
	r := httptest.NewRequest("GET", "/", nil)
	w = httptest.NewRecorder()
	s.securityHeaders(next).ServeHTTP(w, r)
	if got := w.Header().Get("Strict-Transport-Security"); got != "" {
		t.Fatalf("plain http: HSTS %q", got)
	}
	r.TLS = &tls.ConnectionState{}
	w = httptest.NewRecorder()
	s.securityHeaders(next).ServeHTTP(w, r)
	if got := w.Header().Get("Strict-Transport-Security"); got == "" {
		t.Fatal("a TLS request got no HSTS")
	}
}

func TestC4Srv_LoopbackAlias(t *testing.T) {
	for _, tt := range []struct {
		ext, host string
		want      bool
	}{
		{"http://k9w.example.com:8080", "localhost:8080", false}, // not a loopback external URL
		{"http://127.0.0.1", "localhost", true},                  // no port on either: 80
		{"http://127.0.0.1", "localhost:80", true},
		{"https://localhost", "127.0.0.1", true},     // both default to 443
		{"http://127.0.0.1", "localhost:443", false}, // another port
		{"https://localhost", "127.0.0.1:443", true},
		{"http://127.0.0.1:8080", "[::1]:8080", true},
		{"http://127.0.0.1:8080", "localhost:9", false},
		{"http://127.0.0.1:8080", "evil.example.com:8080", false},
	} {
		s := &Server{cfg: &config.Config{ExternalURL: c4SrvURL(t, tt.ext)}}
		if got := s.loopbackAlias(tt.host); got != tt.want {
			t.Errorf("%s vs %s: %v, want %v", tt.ext, tt.host, got, tt.want)
		}
	}
	if (&Server{cfg: &config.Config{}}).loopbackAlias("localhost") {
		t.Error("no external URL: an alias")
	}
}

func TestC4Srv_RecoverPanics(t *testing.T) {
	var logs logBuffer
	s := &Server{log: slog.New(slog.NewTextHandler(&logs, nil))}
	h := s.recoverPanics(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("boom") }))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, httptest.NewRequest("GET", "/x", nil))
	if w.Code != 500 || errorCode(t, w) != "internal" || !strings.Contains(logs.String(), "panic in handler") {
		t.Fatalf("%d %s %s", w.Code, w.Body, logs.String())
	}
	if strings.Contains(w.Body.String(), "boom") {
		t.Fatalf("the panic value reached the client: %s", w.Body)
	}
	// http.ErrAbortHandler is the server's way to cut a connection: it passes through.
	h = s.recoverPanics(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic(http.ErrAbortHandler) }))
	defer func() {
		if v := recover(); v != http.ErrAbortHandler {
			t.Fatalf("recovered %v, want ErrAbortHandler", v)
		}
	}()
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/x", nil))
	t.Fatal("no panic")
}

func TestC4Srv_WriterWrappersWithoutHijackOrFlush(t *testing.T) {
	// A recorder cannot be hijacked.
	sw := &statusWriter{ResponseWriter: httptest.NewRecorder(), status: 200}
	if _, _, err := sw.Hijack(); err == nil {
		t.Fatal("statusWriter hijacked a recorder")
	}
	// A writer that is not a Flusher: Flush is a no-op.
	sw = &statusWriter{ResponseWriter: c4SrvPlain{httptest.NewRecorder()}}
	sw.Flush()
	// A Flusher is flushed, through both wrappers.
	rec := httptest.NewRecorder()
	(&statusWriter{ResponseWriter: rec}).Flush()
	if !rec.Flushed {
		t.Fatal("statusWriter did not flush")
	}
	rec = httptest.NewRecorder()
	bw := &baseWriter{ResponseWriter: rec, base: "/b"}
	bw.Flush()
	if !rec.Flushed {
		t.Fatal("baseWriter did not flush")
	}
	bw = &baseWriter{ResponseWriter: c4SrvPlain{httptest.NewRecorder()}}
	bw.Flush()
	if _, _, err := bw.Hijack(); err == nil {
		t.Fatal("baseWriter hijacked a plain writer")
	}
}

// c4SrvPlain hides the optional interfaces (Flusher, Hijacker) of a recorder.
type c4SrvPlain struct{ w *httptest.ResponseRecorder }

func (p c4SrvPlain) Header() http.Header         { return p.w.Header() }
func (p c4SrvPlain) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p c4SrvPlain) WriteHeader(code int)        { p.w.WriteHeader(code) }

func TestC4Srv_ParseIP(t *testing.T) {
	if got := parseIP("not an ip"); got.IsValid() {
		t.Fatalf("%v", got)
	}
	if got := parseIP("::ffff:192.0.2.1"); got != netip.MustParseAddr("192.0.2.1") {
		t.Fatalf("%v", got)
	}
	s := &Server{cfg: &config.Config{}}
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "garbage"
	if got := s.sourceIP(r); got.IsValid() {
		t.Fatalf("sourceIP %v", got)
	}
}

func TestC4Srv_WsProtectAndHiddenObject(t *testing.T) {
	e := protectedEnv(t, "k9w:editor")
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	if msg := e.s.wsProtect(id, "192.0.2.1", "logs", "default", "web-1"); msg != "" {
		t.Fatalf("an open namespace: %q", msg)
	}
	for op, res := range map[string]string{"logs": "pods/log", "exec": "pods/exec", "watch": "v1/pods"} {
		if msg := e.s.wsProtect(id, "192.0.2.1", op, "k9w", "web-1"); msg == "" {
			t.Fatalf("%s in a protected namespace was allowed", op)
		}
		found := false
		for _, ev := range e.rec.Events() {
			found = found || (ev.Resource == res && ev.Namespace == "k9w" && ev.Action == audit.ProtectedNamespaceDenied && ev.Outcome == audit.Denied)
		}
		if !found {
			t.Errorf("%s: no audit line for %s: %+v", op, res, e.rec.Events())
		}
	}
	// An object outside a protected namespace that belongs to one: 404, audited.
	w := httptest.NewRecorder()
	r := httptest.NewRequest("GET", "/api/object/_/v1/persistentvolumes/_/pv1", nil)
	e.s.hiddenObject(w, id, r, kube.GVR{Version: "v1", Resource: "persistentvolumes"}, "pv1")
	if w.Code != 404 || errorCode(t, w) != "not_found" || strings.Contains(w.Body.String(), "k9w") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	found := false
	for _, ev := range e.rec.Events() {
		found = found || (ev.Resource == "v1/persistentvolumes" && ev.Name == "pv1" && ev.Action == audit.ProtectedNamespaceDenied)
	}
	if !found {
		t.Fatalf("no audit line: %+v", e.rec.Events())
	}
}

func TestC4Srv_HostNames(t *testing.T) {
	for _, tt := range []struct {
		raw  string
		want []string
	}{
		{"http://[::1]:8080", []string{"[::1]:8080"}},
		{"https://[::1]", []string{"[::1]", "[::1]:443"}},
		{"http://example.com:80", []string{"example.com:80", "example.com"}},
		{"https://Example.com:443", []string{"example.com:443", "example.com"}},
	} {
		got := hostNames(c4SrvURL(t, tt.raw))
		for _, w := range tt.want {
			if !got[w] {
				t.Errorf("%s: %q missing from %v", tt.raw, w, got)
			}
		}
	}
}

func TestC4Srv_NewRefusals(t *testing.T) {
	tests := []struct {
		name   string
		change func(o *Options)
		want   string
	}{
		{"no external URL", func(o *Options) { o.Config.ExternalURL = nil }, "external URL is required"},
		{"port forwarding without an audit log", func(o *Options) { o.Config.Features.PortForward = true; o.Audit = nil }, "port forwarding needs an audit log"},
		{"port forwarding without session binding", func(o *Options) { o.Config.Features.PortForward = true }, "binds sessions"},
		{"shared forwards without a session sharer", func(o *Options) {
			o.Config.Features.PortForward = true
			o.Auth = &pfAuth{}
			o.PortForwards = portforward.NewRecords(store.NewMemoryBackend(), nil)
		}, "shares sessions"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			o := c4SrvBase(t)
			tt.change(&o)
			s, err := New(o)
			if err == nil || !strings.Contains(err.Error(), tt.want) || s != nil {
				t.Fatalf("New: %v, %v", s, err)
			}
		})
	}
}

func TestC4Srv_NewDevAuthRandomFailure(t *testing.T) {
	old := randRead
	t.Cleanup(func() { randRead = old })
	boom := errors.New("no entropy")
	randRead = func([]byte) (int, error) { return 0, boom }
	if a, err := NewDevAuth(); !errors.Is(err, boom) || a != nil {
		t.Fatalf("NewDevAuth: %v, %v", a, err)
	}
}

func TestC4Srv_PauseForRestoreAndHTTPServer(t *testing.T) {
	// Without port forwarding only the sockets are closed.
	e := newWriteEnv(t, false, &writeAuth{stepUp: true})
	e.s.PauseForRestore()
	// With it, the forwards are cut too: every open one ends as "restore".
	pf := newPFEnv(t, false)
	pf.s.PauseForRestore()
	if got := len(listForwards(pf.s)); got != 0 {
		t.Fatalf("%d forwards after the pause", got)
	}
	type key struct{}
	base := context.WithValue(context.Background(), key{}, "v")
	hs := e.s.HTTPServer(base)
	if hs.Handler == nil || hs.ReadHeaderTimeout == 0 || hs.BaseContext(nil).Value(key{}) != "v" {
		t.Fatalf("server %+v", hs)
	}
}

// The checks of an open socket: each closure of New, called as the ws package does.
func TestC4Srv_SocketChecks(t *testing.T) {
	boom := errors.New("base check failed")
	openBoom := errors.New("open check failed")
	req := func() *http.Request {
		r := httptest.NewRequest("GET", "/ws", nil)
		r.Host = "127.0.0.1:8080"
		return r
	}
	t.Run("the base check comes first", func(t *testing.T) {
		e := newEnvWith(t, fakeAPI(t).URL, false, &writeAuth{stepUp: true}, func(o *Options) {
			o.WSRecheck = func(*http.Request) error { return boom }
			o.WSRecheckOpen = func(*http.Request) error { return openBoom }
		})
		if err := e.s.ws.Recheck(req()); !errors.Is(err, boom) {
			t.Fatalf("Recheck: %v", err)
		}
		if err := e.s.ws.RecheckOpen(req()); !errors.Is(err, openBoom) {
			t.Fatalf("RecheckOpen: %v", err)
		}
	})
	t.Run("the identity of the socket must still resolve", func(t *testing.T) {
		e := newEnvWith(t, fakeAPI(t).URL, false, &writeAuth{noID: true}, nil)
		var ae *AuthError
		if err := e.s.ws.Recheck(req()); !errors.As(err, &ae) || ae.Code != "unauthenticated" {
			t.Fatalf("Recheck: %v", err)
		}
	})
	t.Run("step-up", func(t *testing.T) {
		for _, ok := range []bool{true, false} {
			e := newEnvWith(t, fakeAPI(t).URL, false, &writeAuth{stepUp: ok}, nil)
			err := e.s.ws.StepUp(req())
			if ok && err != nil || !ok && (err == nil || !strings.Contains(err.Error(), "step-up required")) {
				t.Fatalf("stepUp=%v: %v", ok, err)
			}
		}
	})
}

func TestC4Srv_AdminRoutesRecheckSockets(t *testing.T) {
	var seen atomic.Int32
	status := atomic.Int32{}
	status.Store(204)
	admin := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seen.Add(1)
		w.WriteHeader(int(status.Load()))
	})
	e := newEnvWith(t, fakeAPI(t).URL, false, &writeAuth{stepUp: true}, func(o *Options) { o.AdminHandler = admin })
	for _, tt := range []struct {
		method, path string
		status       int32
		want         int
	}{
		{"POST", "/api/admin/users", 204, 204},       // an account change: sockets are re-checked
		{"GET", "/api/admin/users", 204, 204},        // a read: not
		{"DELETE", "/api/admin/groups/g1", 500, 500}, // a failed change: not
		{"POST", "/api/admin/clusters", 204, 204},    // not an account route: straight through
	} {
		status.Store(tt.status)
		before := seen.Load()
		w := e.do(tt.method, tt.path, "", true)
		if w.Code != tt.want || seen.Load() != before+1 {
			t.Errorf("%s %s: %d (handler runs %d)", tt.method, tt.path, w.Code, seen.Load()-before)
		}
	}
}

func TestC4Srv_AuthRoutesRecheckOwnSockets(t *testing.T) {
	e := newEnvWith(t, fakeAPI(t).URL, false, &writeAuth{stepUp: true}, func(o *Options) {
		o.AuthHandler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(202) })
	})
	// A read goes straight to the handler; a change is followed by a re-check of
	// the caller's own sockets.
	if w := e.do("GET", "/api/auth/state", "", false); w.Code != 202 {
		t.Fatalf("GET: %d", w.Code)
	}
	if w := e.do("POST", "/api/auth/logout", "", false); w.Code != 202 {
		t.Fatalf("POST: %d", w.Code)
	}
}

// ---- static files ----

// c4SrvNoSeek hides the Seek of a file.
type c4SrvNoSeek struct{ fs.FS }

type c4SrvNoSeekFile struct{ fs.File }

func (f c4SrvNoSeek) Open(name string) (fs.File, error) {
	file, err := f.FS.Open(name)
	if err != nil {
		return nil, err
	}
	return c4SrvNoSeekFile{file}, nil
}

// c4SrvBrokenRead is a file that cannot be read.
type c4SrvBrokenRead struct{ fs.FS }

type c4SrvBrokenFile struct{ fs.File }

func (c4SrvBrokenFile) Read([]byte) (int, error) { return 0, errors.New("disk error") }

func (f c4SrvBrokenRead) Open(name string) (fs.File, error) {
	file, err := f.FS.Open(name)
	if err != nil || name != "assets/broken.js" {
		return file, err
	}
	return c4SrvBrokenFile{file}, nil
}

func TestC4Srv_WithBaseWithoutHead(t *testing.T) {
	got := string(withBase([]byte("<p>no head, no doctype</p>"), "/a"))
	if got != `<base href="/a/" /><p>no head, no doctype</p>` {
		t.Fatalf("%q", got)
	}
}

func TestC4Srv_Static(t *testing.T) {
	get := func(h http.Handler, path string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", path, nil))
		return w
	}
	t.Run("no index.html", func(t *testing.T) {
		h := newStatic(fstest.MapFS{"assets/app.js": {Data: []byte("x")}}, true, "")
		if w := get(h, "/ns/default/pods"); w.Code != 500 || !strings.Contains(w.Body.String(), "index.html missing") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		if w := get(h, "/"); w.Code != 500 {
			t.Fatalf("/: %d", w.Code)
		}
	})
	t.Run("a directory is not a file", func(t *testing.T) {
		fsys := fstest.MapFS{"index.html": {Data: []byte("<html><head></head></html>")}, "assets/app.js": {Data: []byte("x")}}
		h := newStatic(fsys, true, "")
		// "assets" is a directory: the app's 404 page, not a listing.
		w := get(h, "/assets")
		if w.Code != 404 || !strings.Contains(w.Body.String(), "<base href") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("a file system whose files cannot seek", func(t *testing.T) {
		fsys := c4SrvNoSeek{fstest.MapFS{"index.html": {Data: []byte("<html><head></head></html>")}, "assets/app.js": {Data: []byte("console.log(1)")}}}
		w := get(newStatic(fsys, true, ""), "/assets/app.js")
		if w.Code != 200 || w.Body.String() != "console.log(1)" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("a file that cannot be read", func(t *testing.T) {
		fsys := c4SrvBrokenRead{c4SrvNoSeek{fstest.MapFS{"index.html": {Data: []byte("<html><head></head></html>")}, "assets/broken.js": {Data: []byte("x")}}}}
		// The seek-less wrapper is below the broken one: ReadAll fails.
		w := get(newStatic(fsys, true, ""), "/assets/broken.js")
		if w.Code != 404 || strings.Contains(w.Body.String(), "disk error") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
}

// c4SrvClock is the clock of a registry that serves a shared store: after the
// armed number of reads it jumps past MaxStale, which makes the registry refuse
// every account that is not a super-admin (the access table may be out of date).
type c4SrvClock struct {
	reads atomic.Int32
	limit atomic.Int32
}

func (c *c4SrvClock) Now() time.Time {
	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if l := c.limit.Load(); l > 0 && c.reads.Add(1) > l {
		return base.Add(24 * time.Hour)
	}
	return base
}

func TestC4Srv_SocketCheckClusterGone(t *testing.T) {
	clock := &c4SrvClock{}
	ed := kube.Identity{Username: "ed", Groups: []string{}}
	api := newOpenAPI(t)
	var reg *clusters.Registry
	e := newEnvWith(t, fakeAPI(t).URL, false, &writeAuth{stepUp: true, id: &ed}, func(o *Options) {
		st, err := clusters.NewStore(store.NewMemoryBackend(), make([]byte, store.KeySize), nil)
		if err != nil {
			t.Fatal(err)
		}
		groups := clusters.StaticGroups{"k9w:viewer", "k9w:editor", "k9w:super-admin"}
		reg = clusters.New(o.Kube, st, clusters.Options{Now: clock.Now, MaxStale: time.Hour, Groups: groups, Net: &clusters.NetPolicy{AllowLoopback: true},
			Test:     func(context.Context, clusters.Credentials) clusters.TestResult { return clusters.TestResult{OK: true} },
			ReadMode: clusters.FixedCeiling(kube.LevelNone, map[string]kube.Level{"team-a": kube.LevelEditor})})
		yes := true
		table := []clusters.AccessEntry{{Subject: "user", Name: "ed", Role: "editor", Namespaces: []string{"team-a"}}}
		if _, err := reg.Add(context.Background(), clusters.Spec{ID: "low", Server: api.srv.URL, Token: "t", Insecure: &yes, Access: &table}, false); err != nil {
			t.Fatal(err)
		}
		if err := reg.Load(context.Background()); err != nil {
			t.Fatal(err)
		}
		o.Clusters = reg
	})
	r := httptest.NewRequest("GET", "/ws?cluster=low", nil)
	r.Host = "127.0.0.1:8080"
	// The identity the upgrade stored, and how many clock reads one lookup takes.
	clock.limit.Store(1 << 20)
	scoped, err := e.s.identifyScoped(r)
	if err != nil {
		t.Fatal(err)
	}
	perLookup := clock.reads.Load()
	r = r.WithContext(context.WithValue(r.Context(), identityKey{}, scoped.Key()))
	if err := e.s.ws.Recheck(r); err != nil {
		t.Fatalf("Recheck while the cluster is available: %v", err)
	}
	// The next check passes its own lookup and fails the one of the factory.
	clock.limit.Store(clock.reads.Load() + perLookup)
	err = e.s.ws.Recheck(r)
	if err == nil || !strings.Contains(err.Error(), "cluster no longer available") {
		t.Fatalf("Recheck: %v", err)
	}
}
