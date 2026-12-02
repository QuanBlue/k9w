package portforward

import (
	"bufio"
	"context"
	"errors"
	"html"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// rig is a forward in front of a test server that plays the pod.
type rig struct {
	m     *Manager
	front *httptest.Server
	info  Info
	token string
	stops *stops

	mu   sync.Mutex
	seen []*http.Request // what reached the pod
}

func (r *rig) requests() []*http.Request {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.seen)
}

// url is the forward's URL with path appended.
func (r *rig) url(path string) string {
	return r.front.URL + r.m.o.Base + Prefix + r.token + path
}

func newRig(t *testing.T, o Options, pod http.HandlerFunc) *rig {
	t.Helper()
	r := &rig{stops: &stops{}}
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		r.seen = append(r.seen, req.Clone(context.Background()))
		r.mu.Unlock()
		pod(w, req)
	}))
	// Cleanups run last first: the manager closes before the servers wait.
	t.Cleanup(backend.Close)
	o.OnStop = r.stops.add
	if o.Sweep == 0 {
		o.Sweep = time.Hour
	}
	r.m = New(o)
	// The server in front strips the base path, as server.mountBase does.
	r.front = httptest.NewServer(http.StripPrefix(o.Base, r.m))
	t.Cleanup(r.front.Close)
	t.Cleanup(r.m.Close)
	s := spec("alice", "web")
	s.Target.Port = 8080
	s.Aliases = []string{"web", "10.1.2.3", "web.default.svc"}
	s.Dial = func(ctx context.Context) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "tcp", backend.Listener.Addr().String())
	}
	r.info, r.token = create(t, r.m, s)
	return r
}

// client follows no redirect and asks for no compression.
var client = &http.Client{
	Transport:     &http.Transport{DisableCompression: true},
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	Timeout:       20 * time.Second,
}

func do(t *testing.T, method, url string, body io.Reader, header ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest(method, url, body)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Add(header[i], header[i+1])
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return res, string(b)
}

// wantSandboxed checks the headers every answer of a forward carries.
func wantSandboxed(t *testing.T, h http.Header) {
	t.Helper()
	for name, want := range map[string]string{
		"Content-Security-Policy": SandboxCSP,
		"Referrer-Policy":         "no-referrer",
		"X-Content-Type-Options":  "nosniff",
		"X-Frame-Options":         "DENY",
		"Cache-Control":           "no-store",
	} {
		if got := h.Values(name); !slices.Equal(got, []string{want}) {
			t.Errorf("%s: %q, want %q", name, got, want)
		}
	}
	if strings.Contains(SandboxCSP, "allow-same-origin") {
		t.Error("the sandbox grants the origin")
	}
}

func TestProxyPathQueryAndBody(t *testing.T) {
	r := newRig(t, Options{Base: "/a/k9w"}, func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write(append([]byte("got "), b...))
	})
	res, body := do(t, "PUT", r.url("/a%2Fb/c%20d//e/?x=1&y=%2F"), strings.NewReader("payload"))
	if res.StatusCode != 201 || body != "got payload" {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
	wantSandboxed(t, res.Header)
	got := r.requests()[0]
	if got.Method != "PUT" || got.URL.EscapedPath() != "/a%2Fb/c%20d//e/" || got.URL.RawQuery != "x=1&y=%2F" {
		t.Fatalf("the pod got %s %q ? %q", got.Method, got.URL.EscapedPath(), got.URL.RawQuery)
	}
	if got.Host != "localhost:8080" {
		t.Fatalf("Host %q", got.Host)
	}
	if l := list(r.m, "alice")[0]; l.BytesIn < int64(len("payload")) || l.BytesOut < int64(len("got payload")) {
		t.Fatalf("bytes %+v", l)
	}
}

func TestProxyRequestHeaders(t *testing.T) {
	r := newRig(t, Options{}, func(http.ResponseWriter, *http.Request) {})
	do(t, "GET", r.url("/"), nil,
		"Cookie", "__Host-k9w_session=secret", "Cookie", "app=1",
		"Authorization", "Bearer secret", "Proxy-Authorization", "Basic secret",
		"X-CSRF-Token", "secret",
		"X-Forwarded-For", "203.0.113.9", "X-Forwarded-Host", "k9w.example.com", "X-Forwarded-Proto", "https",
		"Forwarded", "for=203.0.113.9", "X-Real-IP", "203.0.113.9",
		"X-Auth-Request-User", "alice", "X-Remote-User", "alice", "Impersonate-User", "admin",
		"Referer", "https://k9w.example.com/_pf/token/",
		"Connection", "X-Hop, keep-alive", "X-Hop", "1", "Keep-Alive", "timeout=5", "TE", "trailers",
		"Upgrade", "h2c",
		"Accept", "text/html", "Accept-Language", "vi", "If-None-Match", `"v1"`, "Range", "bytes=0-1",
		"Content-Type", "text/plain", "X-Requested-With", "XMLHttpRequest",
	)
	got := r.requests()[0].Header
	var names []string
	for k := range got {
		names = append(names, k)
	}
	slices.Sort(names)
	want := []string{"Accept", "Accept-Language", "Content-Type", "If-None-Match", "Range", "User-Agent", "X-Requested-With"}
	if !slices.Equal(names, want) {
		t.Fatalf("the pod got headers %q, want %q", names, want)
	}
}

func TestProxyResponseHeaders(t *testing.T) {
	r := newRig(t, Options{}, func(w http.ResponseWriter, _ *http.Request) {
		h := w.Header()
		h.Add("Set-Cookie", "__Host-k9w_session=evil; Path=/; Secure")
		h.Add("Set-Cookie", "k9w_session=evil")
		h.Add("Set-Cookie2", "a=b")
		h.Set("Content-Security-Policy", "default-src *")
		h.Add("Content-Security-Policy", "sandbox allow-same-origin allow-scripts")
		h.Set("Content-Security-Policy-Report-Only", "default-src 'none'; report-uri https://evil.example/")
		h.Set("Referrer-Policy", "unsafe-url")
		h.Set("Cache-Control", "public, max-age=3600")
		h.Set("Cross-Origin-Resource-Policy", "cross-origin")
		h.Set("Cross-Origin-Opener-Policy", "unsafe-none")
		h.Set("Access-Control-Allow-Origin", "*")
		h.Set("Access-Control-Allow-Credentials", "true")
		h.Set("Strict-Transport-Security", "max-age=1")
		h.Set("Clear-Site-Data", `"cookies", "storage"`)
		h.Set("Service-Worker-Allowed", "/")
		h.Set("Link", `</steal>; rel=preload`)
		h.Set("Refresh", "0; url=/api/me")
		h.Set("Report-To", `{"url":"https://evil.example/"}`)
		h.Set("NEL", `{}`)
		h.Set("Alt-Svc", `h2="evil.example:443"`)
		h.Set("WWW-Authenticate", `Basic realm="k9w"`)
		h.Set("X-Anything", "1")
		h.Set("Content-Type", "text/html")
		h.Set("ETag", `"v1"`)
		h.Set("Trailer", "X-Late")
		_, _ = io.WriteString(w, "<p>hi</p>")
		h.Set("X-Late", "1")
	})
	for _, mode := range []string{"navigate", "no-cors", ""} {
		var header []string
		if mode != "" {
			header = []string{"Sec-Fetch-Mode", mode}
		}
		res, body := do(t, "GET", r.url("/"), nil, header...)
		if body != "<p>hi</p>" || res.Header.Get("Content-Type") != "text/html" || res.Header.Get("ETag") != `"v1"` {
			t.Fatalf("%q %v", body, res.Header)
		}
		wantSandboxed(t, res.Header)
		corp := "cross-origin"
		if mode == "navigate" {
			corp = "same-origin"
		}
		if got := res.Header.Get("Cross-Origin-Resource-Policy"); got != corp {
			t.Errorf("mode %q: CORP %q, want %q", mode, got, corp)
		}
		for _, name := range []string{"Set-Cookie", "Set-Cookie2", "Content-Security-Policy-Report-Only", "Cross-Origin-Opener-Policy",
			"Access-Control-Allow-Origin", "Access-Control-Allow-Credentials", "Strict-Transport-Security", "Clear-Site-Data",
			"Service-Worker-Allowed", "Link", "Refresh", "Report-To", "Nel", "Alt-Svc", "Www-Authenticate", "X-Anything", "X-Late", "Trailer"} {
			if v := res.Header.Values(name); len(v) != 0 {
				t.Errorf("%s came through: %q", name, v)
			}
		}
		if len(res.Trailer) != 0 || res.Trailer.Get("X-Late") != "" {
			t.Errorf("trailers came through: %v", res.Trailer)
		}
	}
}

func TestProxyCORSOnlyForOpaqueOrigin(t *testing.T) {
	r := newRig(t, Options{}, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	res, _ := do(t, "GET", r.url("/data"), nil, "Origin", "null")
	if res.Header.Get("Access-Control-Allow-Origin") != "null" || res.Header.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("opaque origin: %v", res.Header)
	}
	for _, origin := range [][]string{{"Origin", "https://evil.example"}, {"Origin", r.front.URL}, nil} {
		res, _ := do(t, "GET", r.url("/data"), nil, origin...)
		if v := res.Header.Get("Access-Control-Allow-Origin"); v != "" {
			t.Errorf("%v: granted %q", origin, v)
		}
	}
}

func TestProxyPreflight(t *testing.T) {
	r := newRig(t, Options{}, func(http.ResponseWriter, *http.Request) {})
	res, _ := do(t, "OPTIONS", r.url("/api"), nil, "Origin", "null",
		"Access-Control-Request-Method", "PUT", "Access-Control-Request-Headers", "content-type,x-app")
	if res.StatusCode != 204 || res.Header.Get("Access-Control-Allow-Origin") != "null" ||
		res.Header.Get("Access-Control-Allow-Methods") != "PUT" || res.Header.Get("Access-Control-Allow-Headers") != "content-type,x-app" ||
		res.Header.Get("Access-Control-Allow-Credentials") != "" {
		t.Fatalf("%d %v", res.StatusCode, res.Header)
	}
	wantSandboxed(t, res.Header)
	for _, bad := range [][]string{
		{"Access-Control-Request-Method", "CONNECT"},
		{"Access-Control-Request-Method", "put"},
		{"Access-Control-Request-Method", "PUT", "Access-Control-Request-Headers", "a b;c"},
		{"Access-Control-Request-Method", "PUT", "Access-Control-Request-Headers", strings.Repeat("a", 2000)},
	} {
		res, _ := do(t, "OPTIONS", r.url("/api"), nil, append([]string{"Origin", "null"}, bad...)...)
		if res.StatusCode != 403 || res.Header.Get("Access-Control-Allow-Origin") != "" {
			t.Errorf("%v: %d", bad[1], res.StatusCode)
		}
	}
	if n := len(r.requests()); n != 0 {
		t.Fatalf("%d preflights reached the pod", n)
	}
	// An OPTIONS of anything else is the pod's to answer, without a grant.
	res, _ = do(t, "OPTIONS", r.url("/api"), nil, "Origin", "https://evil.example", "Access-Control-Request-Method", "PUT")
	if res.Header.Get("Access-Control-Allow-Origin") != "" || len(r.requests()) != 1 {
		t.Fatalf("foreign preflight: %d %v", res.StatusCode, res.Header)
	}
}

func TestProxyRedirects(t *testing.T) {
	r := newRig(t, Options{Base: "/a/k9w"}, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Location", req.URL.Query().Get("to"))
		w.WriteHeader(http.StatusFound)
	})
	prefix := "/a/k9w" + Prefix + r.token
	for to, want := range map[string]string{
		"/login":                           prefix + "/login",
		"/":                                prefix + "/",
		"next":                             prefix + "/dir/next",
		"../../../api/me":                  prefix + "/api/me",
		"/%2e%2e/%2E%2E/api/me":            prefix + "/api/me",
		"?page=2":                          prefix + "/dir/page?page=2",
		"http://localhost:8080/x?y=1#z":    prefix + "/x?y=1#z",
		"https://10.1.2.3/x":               prefix + "/x",
		"//web.default.svc:8080/x":         prefix + "/x",
		"http://WEB./x":                    prefix + "/x",
		"https://example.com/x":            "", // another host: an interstitial, see TestProxyForeignRedirect
		"//example.com/x":                  "",
		"http://localhost:9999/x":          "",
		"mailto:a@example.com":             "mailto:a@example.com",
		"javascript:alert(1)":              "",
		"data:text/html,x":                 "",
		"file:///etc/passwd":               "",
		"http:opaque":                      "",
		"/a%2F..%2F..%2Fapi":               prefix + "/a%2F..%2F..%2Fapi",
		"/\\example.com":                   prefix + "/%5Cexample.com",
		"/_pf/other-token/x":               prefix + "/_pf/other-token/x",
		"/a/k9w/api/me":                    prefix + "/a/k9w/api/me",
		"http://localhost/a/./b/../c/..":   prefix + "/a/",
		"https://evil.example\\@localhost": "",
	} {
		res, _ := do(t, "GET", r.url("/dir/page?to="+urlQuery(to)), nil)
		got := res.Header.Get("Location")
		if got != want {
			t.Errorf("Location %q became %q, want %q", to, got, want)
		}
		wantSandboxed(t, res.Header)
	}
}

// A redirect of the application to another host is never passed on: the link
// would be an open redirect on k9w's host. The browser gets a page that names
// the address, which it must follow by hand.
func TestProxyForeignRedirect(t *testing.T) {
	r := newRig(t, Options{Base: "/a/k9w"}, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Location", req.URL.Query().Get("to"))
		w.Header().Set("Content-Type", "text/plain")
		w.WriteHeader(http.StatusFound)
		_, _ = w.Write([]byte("secret body of the redirect"))
	})
	for _, to := range []string{"https://example.com/x?a=1&b=2", "//example.com/x", "http://localhost:9999/x", `https://e.example/"><script>alert(1)</script>`} {
		res, body := do(t, "GET", r.url("/dir/page?to="+urlQuery(to)), nil)
		if res.StatusCode != http.StatusBadGateway || res.Header.Get("Location") != "" || !strings.HasPrefix(res.Header.Get("Content-Type"), "text/html") {
			t.Errorf("%q: %d %v", to, res.StatusCode, res.Header)
		}
		if strings.Contains(body, "secret body") || strings.Contains(body, "<script>") || !strings.Contains(body, "Redirect not followed") ||
			!strings.Contains(body, html.EscapeString(to)) {
			t.Errorf("%q: page %q", to, body)
		}
		wantSandboxed(t, res.Header)
	}
}

func TestProxyAddsSlash(t *testing.T) {
	r := newRig(t, Options{Base: "/a/k9w"}, func(http.ResponseWriter, *http.Request) {})
	res, _ := do(t, "GET", r.url("?a=1"), nil)
	if res.StatusCode != 308 || res.Header.Get("Location") != "/a/k9w"+Prefix+r.token+"/?a=1" || len(r.requests()) != 0 {
		t.Fatalf("%d %q", res.StatusCode, res.Header.Get("Location"))
	}
	wantSandboxed(t, res.Header)
}

func TestProxyRefusals(t *testing.T) {
	r := newRig(t, Options{}, func(http.ResponseWriter, *http.Request) {})
	for _, path := range []string{
		Prefix, Prefix + "x/", Prefix + strings.Repeat("A", tokenLen) + "/",
		Prefix + r.token[:20] + "/", Prefix + "%41" + r.token[1:] + "/", "/_pf", "/api/me",
	} {
		res, body := do(t, "GET", r.front.URL+path, nil)
		if res.StatusCode != 404 || strings.Contains(body, r.token) {
			t.Errorf("%s: %d %q", path, res.StatusCode, body)
		}
		wantSandboxed(t, res.Header)
	}
	for _, method := range []string{"TRACE", "CONNECT"} {
		conn, err := net.Dial("tcp", r.front.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, method+" "+Prefix+r.token+"/ HTTP/1.1\r\nHost: x\r\n\r\n")
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		if res.StatusCode != 405 {
			t.Errorf("%s: %d", method, res.StatusCode)
		}
	}
	if n := len(r.requests()); n != 0 {
		t.Fatalf("%d refused requests reached the pod", n)
	}
}

// Whatever the request line names, the connection goes to the bound pod port.
func TestProxyCannotReachAnythingElse(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("another server was reached")
	}))
	defer other.Close()
	r := newRig(t, Options{}, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "pod") })
	elsewhere := other.Listener.Addr().String()
	for _, target := range []string{
		"http://" + elsewhere + Prefix + r.token + "/x",
		Prefix + r.token + "//" + elsewhere + "/x",
		Prefix + r.token + "/http://" + elsewhere + "/x",
		Prefix + r.token + "/@" + elsewhere + "/",
		Prefix + r.token + "/../../api/me",
	} {
		conn, err := net.Dial("tcp", r.front.Listener.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		_, _ = io.WriteString(conn, "GET "+target+" HTTP/1.1\r\nHost: "+elsewhere+"\r\nConnection: close\r\n\r\n")
		res, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil {
			t.Fatal(err)
		}
		b, _ := io.ReadAll(res.Body)
		_ = conn.Close()
		if res.StatusCode != 200 || string(b) != "pod" {
			t.Errorf("%s: %d %q", target, res.StatusCode, b)
		}
	}
	for _, got := range r.requests() {
		if got.Host != "localhost:8080" {
			t.Errorf("Host %q", got.Host)
		}
	}
}

func TestProxyAfterStop(t *testing.T) {
	r := newRig(t, Options{}, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	if res, _ := do(t, "GET", r.url("/"), nil); res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	stop(r.m, "alice", r.info.ID)
	res, body := do(t, "GET", r.url("/"), nil)
	if res.StatusCode != 404 || !strings.Contains(body, "has ended") {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
	wantSandboxed(t, res.Header)
}

func TestProxyChecksEveryRequest(t *testing.T) {
	r := newRig(t, Options{}, func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	var mu sync.Mutex
	var answerWith error
	f := find(r.m, r.token)
	f.spec.Check = func(context.Context) error { mu.Lock(); defer mu.Unlock(); return answerWith }
	set := func(err error) { mu.Lock(); defer mu.Unlock(); answerWith = err }

	if res, _ := do(t, "GET", r.url("/"), nil); res.StatusCode != 200 {
		t.Fatal(res.StatusCode)
	}
	set(errors.New("cannot tell"))
	if res, _ := do(t, "GET", r.url("/"), nil); res.StatusCode != 503 {
		t.Fatal(res.StatusCode)
	}
	// The connection to the pod is still open: the check must run all the same.
	set(&Ended{ReasonLogout})
	if res, _ := do(t, "GET", r.url("/"), nil); res.StatusCode != 404 {
		t.Fatal(res.StatusCode)
	}
	if len(r.requests()) != 1 || !slices.Equal(r.stops.all(), []string{"alice web logout"}) {
		t.Fatalf("%d requests, stops %q", len(r.requests()), r.stops.all())
	}
}

func TestProxyDialFailures(t *testing.T) {
	var logs strings.Builder
	var mu sync.Mutex
	log := slog.New(slog.NewTextHandler(writerFunc(func(p []byte) (int, error) {
		mu.Lock()
		defer mu.Unlock()
		return logs.Write(p)
	}), &slog.HandlerOptions{Level: slog.LevelDebug}))
	m := newTestManager(t, Options{Logger: log})
	front := httptest.NewServer(m)
	defer front.Close()
	var fail error = errors.New("connection refused: secret-detail")
	s := spec("alice", "web")
	s.Dial = func(context.Context) (net.Conn, error) { mu.Lock(); defer mu.Unlock(); return nil, fail }
	_, token := create(t, m, s)

	res, body := do(t, "GET", front.URL+Prefix+token+"/private/path", nil)
	if res.StatusCode != 502 || strings.Contains(body, "secret-detail") {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
	wantSandboxed(t, res.Header)
	mu.Lock()
	fail = &Ended{ReasonAccess}
	mu.Unlock()
	res, _ = do(t, "GET", front.URL+Prefix+token+"/private/path", nil)
	if res.StatusCode != 404 || find(m, token) != nil {
		t.Fatalf("after the API server's no: %d", res.StatusCode)
	}
	mu.Lock()
	defer mu.Unlock()
	for _, secret := range []string{token, "private/path", "secret-detail"} {
		if strings.Contains(logs.String(), secret) {
			t.Fatalf("the log holds %q: %s", secret, logs.String())
		}
	}
}

func urlQuery(s string) string { return url.QueryEscape(s) }

type writerFunc func([]byte) (int, error)

func (f writerFunc) Write(p []byte) (int, error) { return f(p) }

// rawPod answers every connection with the given bytes, as no Go server would.
func rawPod(t *testing.T, response string) func(context.Context) (net.Conn, error) {
	return func(context.Context) (net.Conn, error) {
		near, far := net.Pipe()
		t.Cleanup(func() { _ = far.Close() })
		go func() {
			br := bufio.NewReader(far)
			if _, err := http.ReadRequest(br); err != nil {
				return
			}
			_, _ = io.WriteString(far, response)
		}()
		return near, nil
	}
}

func TestProxyDropsInterimResponses(t *testing.T) {
	m := newTestManager(t, Options{})
	front := httptest.NewServer(m)
	defer front.Close()
	s := spec("alice", "web")
	s.Dial = rawPod(t, "HTTP/1.1 103 Early Hints\r\nLink: </x>; rel=preload\r\nSet-Cookie: a=b\r\n\r\n"+
		"HTTP/1.1 200 OK\r\nContent-Length: 2\r\n\r\nok")
	_, token := create(t, m, s)

	conn, err := net.Dial("tcp", front.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
	_, _ = io.WriteString(conn, "GET "+Prefix+token+"/ HTTP/1.1\r\nHost: x\r\nConnection: close\r\n\r\n")
	raw, err := io.ReadAll(conn)
	if err != nil {
		t.Fatal(err)
	}
	text := string(raw)
	if !strings.HasPrefix(text, "HTTP/1.1 200 ") || strings.Contains(text, "Early Hints") || strings.Contains(text, "Set-Cookie") || strings.Contains(text, "Link:") {
		t.Fatalf("answer %q", text)
	}
}

func TestProxyRefusesUnaskedSwitch(t *testing.T) {
	for name, c := range map[string]struct{ response, upgrade string }{
		"nobody asked":    {"HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: websocket\r\n\r\n", ""},
		"another upgrade": {"HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: h2c\r\n\r\n", "h2c"},
		"another answer":  {"HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: h2c\r\n\r\n", "websocket"},
	} {
		m := newTestManager(t, Options{})
		front := httptest.NewServer(m)
		s := spec("alice", "web")
		s.Dial = rawPod(t, c.response)
		_, token := create(t, m, s)
		var header []string
		if c.upgrade != "" {
			header = []string{"Connection", "Upgrade", "Upgrade", c.upgrade}
		}
		res, _ := do(t, "GET", front.URL+Prefix+token+"/", nil, header...)
		if res.StatusCode != 502 {
			t.Errorf("%s: %d", name, res.StatusCode)
		}
		front.Close()
	}
}

func TestProxyWebSocket(t *testing.T) {
	r := newRig(t, Options{Base: "/a/k9w"}, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Set-Cookie", "a=b")
		c, err := websocket.Accept(w, req, &websocket.AcceptOptions{InsecureSkipVerify: true})
		if err != nil {
			return
		}
		defer c.CloseNow()
		for {
			typ, b, err := c.Read(context.Background())
			if err != nil {
				return
			}
			if err := c.Write(context.Background(), typ, append([]byte("echo "), b...)); err != nil {
				return
			}
		}
	})
	// A write timeout of the server in front must not cut it.
	front := httptest.NewUnstartedServer(http.StripPrefix("/a/k9w", r.m))
	front.Config.WriteTimeout = 50 * time.Millisecond
	front.Start()
	t.Cleanup(front.Close)
	t.Cleanup(r.m.Close)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	c, res, err := websocket.Dial(ctx, front.URL+"/a/k9w"+Prefix+r.token+"/ws", &websocket.DialOptions{HTTPHeader: http.Header{
		"Origin": {"null"}, "Cookie": {"__Host-k9w_session=secret"},
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.CloseNow()
	if res.Header.Get("Content-Security-Policy") != SandboxCSP || res.Header.Get("Set-Cookie") != "" {
		t.Fatalf("handshake headers %v", res.Header)
	}
	got := r.requests()[0].Header
	if got.Get("Cookie") != "" || got.Get("Origin") != "null" {
		t.Fatalf("the pod got %v", got)
	}
	for range 2 {
		if err := c.Write(ctx, websocket.MessageText, []byte("hi")); err != nil {
			t.Fatal(err)
		}
		_, b, err := c.Read(ctx)
		if err != nil || string(b) != "echo hi" {
			t.Fatalf("%q %v", b, err)
		}
		time.Sleep(100 * time.Millisecond)
	}
	if n := list(r.m, "alice")[0].Requests; n != 1 {
		t.Fatalf("%d requests in flight", n)
	}
	stop(r.m, "alice", r.info.ID)
	if _, _, err := c.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("the WebSocket outlived its forward: %v", err)
	}
}

func TestProxyStreamsAndStopCuts(t *testing.T) {
	release := make(chan struct{})
	r := newRig(t, Options{}, func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, "data: one\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-req.Context().Done():
		}
	})
	defer close(release)
	res, err := client.Get(r.url("/events"))
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	br := bufio.NewReader(res.Body)
	// The first event arrives while the response is still open.
	if line, err := br.ReadString('\n'); err != nil || line != "data: one\n" {
		t.Fatalf("%q %v", line, err)
	}
	stop(r.m, "alice", r.info.ID)
	done := make(chan error, 1)
	go func() {
		_, err := io.ReadAll(br)
		done <- err
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("the response outlived its forward")
	}
}

func TestProxyRequestLimit(t *testing.T) {
	arrived := make(chan string, 8)
	release := make(chan struct{})
	r := newRig(t, Options{MaxRequests: 1}, func(w http.ResponseWriter, req *http.Request) {
		arrived <- req.URL.Path
		if req.URL.Path == "/hold" {
			select {
			case <-release:
			case <-req.Context().Done():
			}
		}
	})
	status := func(path string) chan int {
		ch := make(chan int, 1)
		go func() {
			res, err := client.Get(r.url(path))
			if err != nil {
				ch <- 0
				return
			}
			_, _ = io.Copy(io.Discard, res.Body)
			_ = res.Body.Close()
			ch <- res.StatusCode
		}()
		return ch
	}
	held := status("/hold")
	<-arrived
	second := status("/second")
	select {
	case p := <-arrived:
		t.Fatalf("%s reached the pod over the limit", p)
	case <-time.After(200 * time.Millisecond):
	}
	close(release)
	if a, b := <-held, <-second; a != 200 || b != 200 {
		t.Fatalf("%d %d", a, b)
	}
}

func TestProxyWaitingRequestEndsWithForward(t *testing.T) {
	arrived := make(chan struct{}, 8)
	r := newRig(t, Options{MaxRequests: 1}, func(_ http.ResponseWriter, req *http.Request) {
		arrived <- struct{}{}
		<-req.Context().Done()
	})
	go func() {
		if res, err := client.Get(r.url("/hold")); err == nil {
			_ = res.Body.Close()
		}
	}()
	<-arrived
	waiting := make(chan int, 1)
	go func() {
		res, err := client.Get(r.url("/waits"))
		if err != nil {
			waiting <- 0
			return
		}
		_ = res.Body.Close()
		waiting <- res.StatusCode
	}()
	time.Sleep(200 * time.Millisecond)
	stop(r.m, "alice", r.info.ID)
	select {
	case code := <-waiting:
		if code != 404 {
			t.Fatalf("waiting request: %d", code)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("still waiting")
	}
}
