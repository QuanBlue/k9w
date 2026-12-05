package server

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/coder/websocket"
	"k8s.io/client-go/rest"
	"k8s.io/streaming/pkg/httpstream"
	"k8s.io/streaming/pkg/httpstream/spdy"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/portforward"
)

const sandboxCSP = "sandbox allow-scripts allow-forms allow-popups allow-downloads allow-modals"

// pfCluster is a fake API server with the pod web-0 behind the Service web.
// Its port-forward subresource speaks SPDY and connects to app.
type pfCluster struct {
	srv, app *httptest.Server

	mu           sync.Mutex
	denyReview   bool
	denyStream   bool
	uid, phase   string
	gone         bool
	podError     string   // what the kubelet says on the error stream
	calls        []string // "METHOD path as user"
	reviews      []map[string]string
	ports        []string      // port header of each data stream
	appRequests  []http.Header // what reached the pod
	streamGroups []string      // Impersonate-Group of the port-forward upgrades
}

func (c *pfCluster) set(change func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	change()
}

func (c *pfCluster) apiCalls() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.calls)
}

func (c *pfCluster) streams() int {
	return len(slices.DeleteFunc(c.apiCalls(), func(s string) bool { return !strings.Contains(s, "/portforward") }))
}

func newPFCluster(t *testing.T) *pfCluster {
	c := &pfCluster{uid: "uid-1", phase: "Running"}
	c.app = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.set(func() { c.appRequests = append(c.appRequests, r.Header.Clone()) })
		switch r.URL.Path {
		case "/redirect":
			http.Redirect(w, r, "http://web.default.svc.cluster.local/there", http.StatusFound)
		case "/ws":
			conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{InsecureSkipVerify: true})
			if err != nil {
				return
			}
			defer conn.CloseNow()
			for {
				typ, b, err := conn.Read(context.Background())
				if err != nil {
					return
				}
				_ = conn.Write(context.Background(), typ, b)
			}
		default:
			w.Header().Set("Set-Cookie", "k9w_session=from-the-pod; Path=/")
			w.Header().Set("Content-Security-Policy", "default-src *")
			w.Header().Set("Content-Type", "text/html")
			_, _ = io.WriteString(w, "<h1>hello from the pod</h1>")
		}
	}))
	t.Cleanup(c.app.Close)
	const base = "/api/v1/namespaces/default/"
	c.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c.mu.Lock()
		c.calls = append(c.calls, r.Method+" "+r.URL.Path+" as "+sentAs(r))
		denyReview, denyStream, uid, phase, gone := c.denyReview, c.denyStream, c.uid, c.phase, c.gone
		c.mu.Unlock()
		reply := func(code int, v string) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(code)
			_, _ = io.WriteString(w, v)
		}
		status := func(code int, reason string) {
			reply(code, `{"kind":"Status","code":`+itoa(code)+`,"reason":"`+reason+`","message":"`+reason+` by the fake cluster"}`)
		}
		switch r.URL.Path {
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			var q struct {
				Spec struct {
					ResourceAttributes map[string]string `json:"resourceAttributes"`
				} `json:"spec"`
			}
			_ = json.NewDecoder(r.Body).Decode(&q)
			c.set(func() { c.reviews = append(c.reviews, q.Spec.ResourceAttributes) })
			allowed := "true"
			if denyReview {
				allowed = "false"
			}
			reply(201, `{"status":{"allowed":`+allowed+`}}`)
		case base + "pods/web-0":
			if gone {
				status(404, "NotFound")
				return
			}
			reply(200, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"web-0","namespace":"default","uid":"`+uid+`"},"status":{"phase":"`+phase+`","podIP":"10.1.2.3"}}`)
		case base + "services/web":
			reply(200, `{"apiVersion":"v1","kind":"Service","metadata":{"name":"web","namespace":"default"},"spec":{"type":"ClusterIP","ports":[{"name":"http","port":80,"protocol":"TCP"},{"name":"dns","port":53,"protocol":"UDP"}]}}`)
		case base + "services/outside":
			reply(200, `{"apiVersion":"v1","kind":"Service","metadata":{"name":"outside","namespace":"default"},"spec":{"type":"ExternalName","externalName":"example.com","ports":[{"port":80}]}}`)
		case base + "services/empty":
			reply(200, `{"apiVersion":"v1","kind":"Service","metadata":{"name":"empty","namespace":"default"},"spec":{"ports":[{"port":80}]}}`)
		case "/apis/discovery.k8s.io/v1/namespaces/default/endpointslices":
			if r.URL.Query().Get("labelSelector") != "kubernetes.io/service-name=web" {
				// Endpoints that must not be used: no pod, another namespace, not ready.
				reply(200, `{"items":[{"ports":[{"name":"","port":8080}],"endpoints":[
					{"addresses":["10.96.0.1"],"conditions":{"ready":true}},
					{"conditions":{"ready":true},"targetRef":{"kind":"Node","name":"n1"}},
					{"conditions":{"ready":true},"targetRef":{"kind":"Pod","namespace":"kube-system","name":"dns"}},
					{"conditions":{"ready":false},"targetRef":{"kind":"Pod","name":"web-0"}}]}]}`)
				return
			}
			reply(200, `{"items":[{"ports":[{"name":"dns","port":5353,"protocol":"UDP"},{"name":"http","port":8080,"protocol":"TCP"}],"endpoints":[
				{"conditions":{"ready":false},"targetRef":{"kind":"Pod","name":"aaa"}},
				{"conditions":{"ready":true},"targetRef":{"kind":"Pod","namespace":"other","name":"a-foreign"}},
				{"conditions":{"ready":true},"targetRef":{"kind":"Pod","namespace":"default","name":"web-1"}},
				{"conditions":{"ready":true},"targetRef":{"kind":"Pod","namespace":"default","name":"web-0"}}]}]}`)
		case base + "pods/web-0/portforward":
			switch {
			case strings.EqualFold(r.Header.Get("Upgrade"), "websocket"):
				// A role that grants only "create" refuses the WebSocket tunnel,
				// which is a GET: the SPDY upgrade follows.
				status(403, "Forbidden")
			case denyStream:
				status(403, "Forbidden")
			default:
				c.set(func() { c.streamGroups = r.Header.Values("Impersonate-Group") })
				c.serveSPDY(w, r)
			}
		default:
			status(404, "NotFound")
		}
	}))
	t.Cleanup(c.srv.Close)
	return c
}

func itoa(n int) string { b, _ := json.Marshal(n); return string(b) }

// serveSPDY is the kubelet's side of a port forward.
func (c *pfCluster) serveSPDY(w http.ResponseWriter, r *http.Request) {
	if _, err := httpstream.Handshake(r, w, []string{"portforward.k8s.io"}); err != nil {
		return
	}
	streams := make(chan httpstream.Stream, 4)
	conn := spdy.NewResponseUpgrader().UpgradeResponse(w, r, func(s httpstream.Stream, _ <-chan struct{}) error {
		streams <- s
		return nil
	})
	if conn == nil {
		return
	}
	defer conn.Close()
	var errs httpstream.Stream
	for {
		select {
		case s := <-streams:
			if s.Headers().Get("streamType") != "data" {
				errs = s
				continue
			}
			var podError string
			c.set(func() {
				c.ports = append(c.ports, s.Headers().Get("port"))
				podError = c.podError
			})
			if podError != "" && errs != nil {
				go func(errs httpstream.Stream) {
					// After the stream's reply has gone out.
					time.Sleep(20 * time.Millisecond)
					_, _ = io.WriteString(errs, podError)
					_ = errs.Close()
				}(errs)
				continue
			}
			go func() {
				pod, err := net.Dial("tcp", c.app.Listener.Addr().String())
				if err != nil {
					return
				}
				defer pod.Close()
				go func() { _, _ = io.Copy(pod, s); _ = pod.Close() }()
				_, _ = io.Copy(s, pod)
				_ = s.Close()
			}()
		case <-conn.CloseChan():
			return
		}
	}
}

// pfAuth is writeAuth with login sessions that can end.
type pfAuth struct {
	writeAuth
	mu      sync.Mutex
	session string
	ended   map[string]error
}

func (a *pfAuth) BindSession(*http.Request) (string, time.Time, func(context.Context) error, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	id := a.session
	return id, time.Now().Add(time.Hour), func(context.Context) error {
		a.mu.Lock()
		defer a.mu.Unlock()
		return a.ended[id]
	}, nil
}

func (a *pfAuth) end(session string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.ended[session] = err
}

func (a *pfAuth) login(session string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.session = session
}

type pfEnv struct {
	*writeEnv
	cluster *pfCluster
	auth    *pfAuth
	// web is the k9w server itself, for the proxied requests.
	web *httptest.Server
}

func newPFEnv(t *testing.T, dev bool, flags ...string) *pfEnv {
	t.Helper()
	c := newPFCluster(t)
	auth := &pfAuth{writeAuth: writeAuth{stepUp: true}, session: "s1", ended: map[string]error{}}
	e := newEnvFor(t, c.srv.URL, dev, auth, append([]string{"--feature-port-forward"}, flags...)...)
	t.Cleanup(e.s.Close)
	web := httptest.NewServer(e.s.Handler())
	t.Cleanup(web.Close)
	t.Cleanup(e.s.Close)
	return &pfEnv{writeEnv: e, cluster: c, auth: auth, web: web}
}

type created struct {
	forwardView
	// path is the URL without its origin.
	path string
}

func (e *pfEnv) start(t *testing.T, body string) created {
	t.Helper()
	w := e.do("POST", "/api/portforward", body, true)
	if w.Code != 201 {
		t.Fatalf("create: %d %s", w.Code, w.Body)
	}
	var v forwardView
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	i := strings.Index(v.URL, "/_pf/")
	if i < 0 {
		t.Fatalf("url %q", v.URL)
	}
	if j := strings.Index(v.URL, "://"); j > 0 {
		i = j + 3 + strings.Index(v.URL[j+3:], "/")
	}
	return created{forwardView: v, path: v.URL[i:]}
}

const webPod = `{"namespace":"default","pod":"web-0","port":8080}`

// get requests a path of the k9w server as a browser on host would.
func (e *pfEnv) get(t *testing.T, host, path string, header ...string) (*http.Response, string) {
	t.Helper()
	req, err := http.NewRequest("GET", e.web.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Host = host
	for i := 0; i+1 < len(header); i += 2 {
		req.Header.Add(header[i], header[i+1])
	}
	hc := &http.Client{Timeout: 20 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	res, err := hc.Do(req)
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

const appHost = "127.0.0.1:8080"

func pfAudit(rec *audit.Recorder) []string {
	var out []string
	for _, e := range rec.Events() {
		out = append(out, strings.TrimSpace(strings.Join([]string{e.User, e.Action.String(), e.Outcome.String(), e.Resource, e.Namespace, e.Name, e.Detail}, " ")))
	}
	return out
}

func lastAudit(t *testing.T, rec *audit.Recorder) string {
	t.Helper()
	l := pfAudit(rec)
	if len(l) == 0 {
		t.Fatal("no audit line")
	}
	return l[len(l)-1]
}

func TestPortForwardEndToEnd(t *testing.T) {
	e := newPFEnv(t, false)
	f := e.start(t, webPod)
	token := strings.Trim(strings.TrimPrefix(f.path, "/_pf/"), "/")
	if f.URL != "http://127.0.0.1:8080/_pf/"+token+"/" || len(token) != 43 {
		t.Fatalf("url %q", f.URL)
	}
	if f.Cluster != "default" || f.Pod != "web-0" || f.Port != 8080 || f.ID == "" || !f.ExpiresAt.After(time.Now()) {
		t.Fatalf("answer %+v", f)
	}
	// The access review is made as the user, before anything is opened.
	want := map[string]string{"verb": "create", "version": "v1", "resource": "pods", "subresource": "portforward", "namespace": "default", "name": "web-0"}
	e.cluster.set(func() {
		if len(e.cluster.reviews) != 1 {
			t.Fatalf("reviews %v", e.cluster.reviews)
		}
		for k, v := range want {
			if e.cluster.reviews[0][k] != v {
				t.Errorf("review %s = %q, want %q", k, e.cluster.reviews[0][k], v)
			}
		}
	})
	if e.cluster.streams() != 0 {
		t.Fatal("a stream was opened before any request")
	}
	if got := lastAudit(t, e.rec); got != "alice port_forward success v1/pods default web-0 op=start id="+f.ID+" port=8080"+" cluster=default" {
		t.Fatalf("audit %q", got)
	}

	// A request without a session, with everything a browser could add.
	res, body := e.get(t, appHost, f.path+"index.html?q=secret-query",
		"Cookie", "k9w_session=cookie-value", "Authorization", "Bearer abc", "X-CSRF-Token", "tok",
		"X-Forwarded-For", "203.0.113.1", "Impersonate-User", "admin", "Origin", "https://evil.example", "Sec-Fetch-Mode", "navigate")
	if res.StatusCode != 200 || body != "<h1>hello from the pod</h1>" {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
	for name, v := range map[string]string{
		"Content-Security-Policy": sandboxCSP, "Referrer-Policy": "no-referrer", "X-Content-Type-Options": "nosniff",
		"Cache-Control": "no-store", "Cross-Origin-Resource-Policy": "same-origin", "X-Frame-Options": "DENY",
	} {
		if got := res.Header.Values(name); !slices.Equal(got, []string{v}) {
			t.Errorf("%s = %q, want %q", name, got, v)
		}
	}
	for _, name := range []string{"Set-Cookie", "Cross-Origin-Opener-Policy", "Access-Control-Allow-Origin"} {
		if v := res.Header.Values(name); len(v) != 0 {
			t.Errorf("%s: %q", name, v)
		}
	}
	e.cluster.set(func() {
		sent := e.cluster.appRequests[0]
		for _, name := range []string{"Cookie", "Authorization", "X-Csrf-Token", "X-Forwarded-For", "Impersonate-User"} {
			if sent.Get(name) != "" {
				t.Errorf("the pod got %s", name)
			}
		}
		if !slices.Equal(e.cluster.ports, []string{"8080"}) {
			t.Errorf("ports %q", e.cluster.ports)
		}
		if len(e.cluster.streamGroups) == 0 {
			t.Error("the stream was opened without the user's groups")
		}
	})
	// Every call to the cluster, the stream among them, was made as the user.
	for _, call := range e.cluster.apiCalls() {
		if !strings.HasSuffix(call, " as k9w:alice") && !strings.HasSuffix(call, " as alice") {
			t.Errorf("call %q was not impersonated", call)
		}
	}
	if e.cluster.streams() == 0 {
		t.Fatal("no stream")
	}

	// The list never shows the token again.
	w := e.do("GET", "/api/portforward", "", false)
	if w.Code != 200 || strings.Contains(w.Body.String(), token) || strings.Contains(w.Body.String(), "_pf") {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	var list struct {
		Forwards                  []forwardView `json:"forwards"`
		Limit, IdleTimeoutSeconds int
	}
	if err := json.Unmarshal(w.Body.Bytes(), &list); err != nil {
		t.Fatal(err)
	}
	if len(list.Forwards) != 1 || list.Forwards[0].ID != f.ID || list.Forwards[0].BytesIn == 0 || list.Forwards[0].BytesOut == 0 ||
		list.Limit != 5 || list.IdleTimeoutSeconds != 900 {
		t.Fatalf("list %+v", list)
	}

	// Another user neither sees nor stops it.
	e.auth.id = &kube.Identity{Username: "bob", Groups: []string{"k9w:editor"}}
	if w := e.do("GET", "/api/portforward", "", false); !strings.Contains(w.Body.String(), `"forwards":[]`) {
		t.Fatalf("bob sees %s", w.Body)
	}
	if w := e.do("DELETE", "/api/portforward/"+f.ID, "", true); w.Code != 404 {
		t.Fatalf("bob stops: %d", w.Code)
	}
	e.auth.id = nil

	// Stopping needs the CSRF token, and no step-up.
	if w := e.do("DELETE", "/api/portforward/"+f.ID, "", false); w.Code != 403 || errorCode(t, w) != "csrf_failed" {
		t.Fatalf("without CSRF: %d %s", w.Code, w.Body)
	}
	if got := lastAudit(t, e.rec); !strings.Contains(got, "port_forward denied") {
		t.Fatalf("audit %q", got)
	}
	e.auth.stepUp = false
	if w := e.do("DELETE", "/api/portforward/"+f.ID, "", true); w.Code != 204 {
		t.Fatalf("stop: %d %s", w.Code, w.Body)
	}
	got := lastAudit(t, e.rec)
	if !strings.HasPrefix(got, "alice port_forward success v1/pods default web-0 op=stop id="+f.ID+" end=stopped in=") || !strings.Contains(got, " out=") || !strings.Contains(got, " seconds=") {
		t.Fatalf("audit %q", got)
	}
	res, _ = e.get(t, appHost, f.path)
	if res.StatusCode != 404 || res.Header.Get("Content-Security-Policy") != sandboxCSP {
		t.Fatalf("after stop: %d %v", res.StatusCode, res.Header)
	}
	if w := e.do("DELETE", "/api/portforward/"+f.ID, "", true); w.Code != 404 {
		t.Fatalf("stop again: %d", w.Code)
	}

	// Neither the token nor what went through is in a log or audit line.
	e.web.Close()
	for _, secret := range []string{token, "secret-query", "hello from the pod", "cookie-value"} {
		if strings.Contains(e.logs.String(), secret) {
			t.Errorf("the log holds %q", secret)
		}
		for _, line := range pfAudit(e.rec) {
			if strings.Contains(line, secret) {
				t.Errorf("audit holds %q: %s", secret, line)
			}
		}
	}
	if !strings.Contains(e.logs.String(), "/_pf/[redacted]") {
		t.Errorf("no redacted request line in %s", e.logs)
	}
}

func TestPortForwardService(t *testing.T) {
	e := newPFEnv(t, false, "--external-url=http://127.0.0.1:8080/a/k9w")
	w := e.do("POST", "/a/k9w/api/portforward", `{"namespace":"default","service":"web","port":80}`, true)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var v forwardView
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	// The first ready pod of this namespace, on the slice's target port.
	if v.Pod != "web-0" || v.Port != 8080 || v.Service != "web" || !strings.HasPrefix(v.URL, "http://127.0.0.1:8080/a/k9w/_pf/") {
		t.Fatalf("%+v", v)
	}
	if got := lastAudit(t, e.rec); got != "alice port_forward success v1/pods default web-0 op=start id="+v.ID+" port=8080 service=web"+" cluster=default" {
		t.Fatalf("audit %q", got)
	}
	path := strings.TrimPrefix(v.URL, "http://127.0.0.1:8080")
	res, _ := e.get(t, appHost, path+"redirect")
	if res.StatusCode != 302 || res.Header.Get("Location") != path+"there" {
		t.Fatalf("redirect: %d %q", res.StatusCode, res.Header.Get("Location"))
	}
	// Outside the base path there is nothing.
	if res, _ := e.get(t, appHost, strings.TrimPrefix(path, "/a/k9w")); res.StatusCode != 404 {
		t.Fatalf("without the base path: %d", res.StatusCode)
	}
	// Paths of the pod's application need not be clean.
	if res, body := e.get(t, appHost, path+"a//b"); res.StatusCode != 200 || !strings.Contains(body, "from the pod") {
		t.Fatalf("double slash: %d %q", res.StatusCode, body)
	}

	for body, want := range map[string]string{
		`{"namespace":"default","service":"web","port":53}`:     "400 BadRequest",
		`{"namespace":"default","service":"web","port":81}`:     "400 BadRequest",
		`{"namespace":"default","service":"outside","port":80}`: "400 BadRequest",
		`{"namespace":"default","service":"empty","port":80}`:   "409 NoReadyPod",
		`{"namespace":"default","service":"nope","port":80}`:    "404 NotFound",
	} {
		w := e.do("POST", "/a/k9w/api/portforward", body, true)
		if got := itoa(w.Code) + " " + errorCode(t, w); !strings.EqualFold(strings.ReplaceAll(got, "_", ""), want) {
			t.Errorf("%s: %s %s, want %s", body, got, w.Body, want)
		}
	}
}

func TestPortForwardGates(t *testing.T) {
	admin := kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}
	tests := []struct {
		name   string
		flags  []string
		setup  func(e *pfEnv)
		body   string
		noCSRF bool
		status int
		code   string
		// audit is the start of the last audit line.
		audit string
		// reaches says whether the cluster is asked anything.
		reaches bool
	}{
		{name: "csrf", noCSRF: true, status: 403, code: "csrf_failed", audit: "alice port_forward denied"},
		{name: "no step-up", setup: func(e *pfEnv) { e.auth.stepUp = false }, status: 401, code: "stepup_required",
			audit: "alice port_forward denied v1/pods default web-0"},
		{name: "not signed in", setup: func(e *pfEnv) { e.auth.noID = true }, status: 403, code: "csrf_failed", audit: "port_forward denied"},
		{name: "protected namespace", flags: []string{"--protected-namespaces=default"}, status: 403, code: "namespace_protected",
			audit: "alice protected_namespace_denied denied v1/pods default web-0"},
		{name: "protected namespace, a service", flags: []string{"--protected-namespaces=default"},
			body: `{"namespace":"default","service":"web","port":80}`, status: 403, code: "namespace_protected",
			audit: "alice protected_namespace_denied denied v1/services default web"},
		{name: "protected namespace, admin", flags: []string{"--protected-namespaces=default"}, setup: func(e *pfEnv) { e.auth.id = &admin },
			status: 201, audit: "root port_forward success v1/pods default web-0", reaches: true},
		{name: "RBAC refuses", setup: func(e *pfEnv) { e.cluster.denyReview = true }, status: 403, code: "forbidden",
			audit: "alice port_forward denied v1/pods default web-0", reaches: true},
		{name: "pod gone", setup: func(e *pfEnv) { e.cluster.gone = true }, status: 404, code: "not_found",
			audit: "alice port_forward failure v1/pods default web-0", reaches: true},
		{name: "pod pending", setup: func(e *pfEnv) { e.cluster.phase = "Pending" }, status: 409, code: "pod_not_running",
			audit: "alice port_forward failure v1/pods default web-0", reaches: true},
		{name: "pod and service", body: `{"namespace":"default","pod":"web-0","service":"web","port":80}`, status: 400, code: "bad_request"},
		{name: "neither", body: `{"namespace":"default","port":80}`, status: 400, code: "bad_request"},
		{name: "no namespace", body: `{"pod":"web-0","port":80}`, status: 400, code: "bad_request"},
		{name: "bad namespace", body: `{"namespace":"../x","pod":"web-0","port":80}`, status: 400, code: "bad_request"},
		{name: "bad pod", body: `{"namespace":"default","pod":"web-0/portforward","port":80}`, status: 400, code: "bad_request"},
		{name: "bad service", body: `{"namespace":"default","service":"..","port":80}`, status: 400, code: "bad_request"},
		{name: "port 0", body: `{"namespace":"default","pod":"web-0","port":0}`, status: 400, code: "bad_request"},
		{name: "port too big", body: `{"namespace":"default","pod":"web-0","port":65536}`, status: 400, code: "bad_request"},
		{name: "unknown field", body: `{"namespace":"default","pod":"web-0","port":80,"host":"169.254.169.254"}`, status: 400, code: "bad_request"},
		{name: "not JSON", body: `port=80`, status: 400, code: "bad_request"},
		{name: "unknown cluster", setup: func(e *pfEnv) {}, body: webPod, status: 404, code: "unknown_cluster", audit: "alice port_forward denied"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newPFEnv(t, false, tt.flags...)
			if tt.setup != nil {
				tt.setup(e)
			}
			body := tt.body
			if body == "" {
				body = webPod
			}
			target := "/api/portforward"
			if tt.name == "unknown cluster" {
				target += "?cluster=nowhere"
			}
			w := e.do("POST", target, body, !tt.noCSRF)
			if w.Code != tt.status || tt.code != "" && errorCode(t, w) != tt.code {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if tt.audit != "" {
				if got := lastAudit(t, e.rec); !strings.HasPrefix(got, tt.audit) {
					t.Fatalf("audit %q, want %q", got, tt.audit)
				}
			}
			if calls := e.cluster.apiCalls(); !tt.reaches && len(calls) != 0 {
				t.Fatalf("the cluster was asked: %q", calls)
			}
			if tt.status != 201 {
				e.auth.id, e.auth.noID = nil, false
				if w := e.do("GET", "/api/portforward", "", false); !strings.Contains(w.Body.String(), `"forwards":[]`) {
					t.Fatalf("a forward exists: %s", w.Body)
				}
			}
		})
	}
}

func TestPortForwardOff(t *testing.T) {
	e := newWriteEnv(t, false, &writeAuth{stepUp: true})
	w := e.do("POST", "/api/portforward", webPod, true)
	if w.Code != 403 || errorCode(t, w) != "feature_disabled" || len(e.api.calls()) != 0 {
		t.Fatalf("create: %d %s %q", w.Code, w.Body, e.api.calls())
	}
	if got := lastAudit(t, e.rec); got != "alice feature_denied denied v1/pods/portforward default web-0 op=start port=8080"+" cluster=default" {
		t.Fatalf("audit %q", got)
	}
	for _, c := range []struct{ method, path string }{{"GET", "/api/portforward"}, {"DELETE", "/api/portforward/abc"}} {
		if w := e.do(c.method, c.path, "", true); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
			t.Errorf("%s %s: %d %s", c.method, c.path, w.Code, w.Body)
		}
	}
	// The app's page is never served below /_pf/.
	for _, path := range []string{"/_pf/", "/_pf/anything/x", "/_pf"} {
		if w := e.do("GET", path, "", false); w.Code != 404 || errorCode(t, w) != "not_found" {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

func TestPortForwardUnknownToken(t *testing.T) {
	e := newPFEnv(t, false)
	for _, path := range []string{"/_pf", "/_pf/", "/_pf/" + strings.Repeat("a", 43) + "/", "/_pf/../api/me"} {
		res, body := e.get(t, appHost, path, "Cookie", "k9w_session=x")
		if res.StatusCode != 404 || strings.Contains(body, "<html") {
			t.Errorf("%s: %d %q", path, res.StatusCode, body)
		}
	}
	// A rebinding page's Host is refused here too.
	if res, _ := e.get(t, "evil.example", "/_pf/x/"); res.StatusCode != http.StatusMisdirectedRequest {
		t.Errorf("foreign host: %d", res.StatusCode)
	}
}

func TestPortForwardMethods(t *testing.T) {
	e := newPFEnv(t, false)
	for _, c := range []struct{ method, path string }{{"PUT", "/api/portforward"}, {"DELETE", "/api/portforward"}, {"GET", "/api/portforward/abc"}, {"POST", "/api/portforward/abc"}} {
		if w := e.do(c.method, c.path, "{}", true); w.Code != 405 {
			t.Errorf("%s %s: %d", c.method, c.path, w.Code)
		}
	}
}

func TestPortForwardDevModeNeedsNoStepUp(t *testing.T) {
	e := newPFEnv(t, true)
	f := e.start(t, webPod)
	res, body := e.get(t, appHost, f.path)
	if res.StatusCode != 200 || !strings.Contains(body, "from the pod") {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
}

func TestPortForwardWebSocketThroughServer(t *testing.T) {
	e := newPFEnv(t, false)
	f := e.start(t, webPod)
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	conn, res, err := websocket.Dial(ctx, e.web.URL+f.path+"ws", &websocket.DialOptions{
		Host: appHost, HTTPHeader: http.Header{"Origin": {"null"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if got := res.Header.Values("Content-Security-Policy"); !slices.Equal(got, []string{sandboxCSP}) {
		t.Fatalf("handshake policy %q", got)
	}
	if err := conn.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
		t.Fatal(err)
	}
	if _, b, err := conn.Read(ctx); err != nil || string(b) != "ping" {
		t.Fatalf("%q %v", b, err)
	}
	if w := e.do("DELETE", "/api/portforward/"+f.ID, "", true); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if _, _, err := conn.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("the WebSocket outlived its forward: %v", err)
	}
}

func TestPortForwardRefusedByAPIServer(t *testing.T) {
	e := newPFEnv(t, false)
	f := e.start(t, webPod)
	e.cluster.set(func() { e.cluster.denyStream = true })
	if res, _ := e.get(t, appHost, f.path); res.StatusCode != 404 {
		t.Fatalf("%d", res.StatusCode)
	}
	if got := lastAudit(t, e.rec); !strings.Contains(got, "op=stop id="+f.ID+" end=access-revoked") {
		t.Fatalf("audit %q", got)
	}
}

// Nothing listens on the port: the kubelet says so, the forward stays.
func TestPortForwardNothingListens(t *testing.T) {
	e := newPFEnv(t, false)
	f := e.start(t, webPod)
	const kubelet = "failed to connect to localhost:8080 inside namespace kubelet-detail"
	e.cluster.set(func() { e.cluster.podError = kubelet })
	res, body := e.get(t, appHost, f.path)
	if res.StatusCode != 502 || res.Header.Get("Content-Security-Policy") != sandboxCSP || strings.Contains(body, "kubelet-detail") {
		t.Fatalf("%d %q", res.StatusCode, body)
	}
	e.cluster.set(func() { e.cluster.podError = "" })
	if res, _ := e.get(t, appHost, f.path); res.StatusCode != 200 {
		t.Fatalf("after the port came up: %d", res.StatusCode)
	}
}

func TestPortForwardEndsWithSession(t *testing.T) {
	e := newPFEnv(t, false)
	f := e.start(t, webPod)
	// A check that cannot be made refuses the request and keeps the forward.
	e.auth.end("s1", &AuthError{Status: 503, Code: "unavailable"})
	if res, _ := e.get(t, appHost, f.path); res.StatusCode != 503 {
		t.Fatalf("check unavailable: %d", res.StatusCode)
	}
	e.auth.end("s1", nil)
	if res, _ := e.get(t, appHost, f.path); res.StatusCode != 200 {
		t.Fatalf("check back: %d", res.StatusCode)
	}
	// The connection to the pod is open now; the next request is checked all the same.
	e.auth.end("s1", &AuthError{Status: 401, Code: "unauthenticated"})
	reached := func() (n int) {
		e.cluster.set(func() { n = len(e.cluster.appRequests) })
		return n
	}
	before := reached()
	if res, _ := e.get(t, appHost, f.path); res.StatusCode != 404 {
		t.Fatalf("session over: %d", res.StatusCode)
	}
	if reached() != before {
		t.Fatal("the request reached the pod")
	}
	if got := lastAudit(t, e.rec); !strings.Contains(got, "op=stop id="+f.ID+" end=session-ended") {
		t.Fatalf("audit %q", got)
	}
}

// A session store that stays unreachable refuses the requests first, then ends
// the forward, so that streams already admitted do not outlive a revoked
// session; an answer in between starts the count again.
func TestPortForwardEndsWhenSessionStoreStaysDown(t *testing.T) {
	prev := forwardCheckDown
	forwardCheckDown = 300 * time.Millisecond
	t.Cleanup(func() { forwardCheckDown = prev })
	e := newPFEnv(t, false)
	f := e.start(t, webPod)
	down := &AuthError{Status: 503, Code: "unavailable"}
	e.auth.end("s1", down)
	if res, _ := e.get(t, appHost, f.path); res.StatusCode != 503 {
		t.Fatalf("first failure: %d", res.StatusCode)
	}
	time.Sleep(200 * time.Millisecond)
	e.auth.end("s1", nil)
	if res, _ := e.get(t, appHost, f.path); res.StatusCode != 200 {
		t.Fatalf("answer in between: %d", res.StatusCode)
	}
	e.auth.end("s1", down)
	if res, _ := e.get(t, appHost, f.path); res.StatusCode != 503 {
		t.Fatalf("count restarted: %d", res.StatusCode)
	}
	time.Sleep(400 * time.Millisecond)
	if res, _ := e.get(t, appHost, f.path); res.StatusCode != 404 {
		t.Fatalf("down for too long: %d", res.StatusCode)
	}
	if got := lastAudit(t, e.rec); !strings.Contains(got, "op=stop id="+f.ID+" end=session-ended") {
		t.Fatalf("audit %q", got)
	}
}

// listForwards lists alice's forwards of a server that does not share them,
// where listing cannot fail.
func listForwards(s *Server) []portforward.Info {
	l, _ := s.pf.List(context.Background(), "alice")
	return l
}

func TestPortForwardLogout(t *testing.T) {
	e := newPFEnv(t, false)
	first := e.start(t, webPod)
	e.auth.login("s2")
	second := e.start(t, webPod)
	third := e.start(t, webPod)
	logout := func(path string, status int) {
		h := e.s.dropOnLogout(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(status) }))
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", path, nil))
	}
	ids := func() []string {
		var out []string
		for _, i := range listForwards(e.s) {
			out = append(out, i.ID)
		}
		return out
	}
	e.auth.login("s1")
	logout("/api/auth/logout", 403)
	if len(ids()) != 3 {
		t.Fatal("a refused logout stopped forwards")
	}
	logout("/api/auth/logout", 204)
	if got := ids(); len(got) != 2 || slices.Contains(got, first.ID) {
		t.Fatalf("after logout: %q, stopped should be %q", got, first.ID)
	}
	if res, _ := e.get(t, appHost, first.path); res.StatusCode != 404 {
		t.Fatalf("%d", res.StatusCode)
	}
	if got := lastAudit(t, e.rec); !strings.Contains(got, "end=logout") {
		t.Fatalf("audit %q", got)
	}
	logout("/api/auth/logout-all", 204)
	if got := ids(); len(got) != 0 {
		t.Fatalf("after logout-all: %q", got)
	}
	for _, f := range []created{second, third} {
		if res, _ := e.get(t, appHost, f.path); res.StatusCode != 404 {
			t.Fatalf("%d", res.StatusCode)
		}
	}
}

func TestPortForwardLimit(t *testing.T) {
	e := newPFEnv(t, false)
	for range portforward.DefaultMaxPerUser {
		e.start(t, webPod)
	}
	before := len(e.cluster.apiCalls())
	w := e.do("POST", "/api/portforward", webPod, true)
	if w.Code != 429 || errorCode(t, w) != "too_many_port_forwards" || len(e.cluster.apiCalls()) != before {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := lastAudit(t, e.rec); !strings.HasPrefix(got, "alice port_forward denied v1/pods default web-0") {
		t.Fatalf("audit %q", got)
	}
}

func TestPortForwardClosed(t *testing.T) {
	e := newPFEnv(t, false)
	a, b := e.start(t, webPod), e.start(t, webPod)
	e.s.CloseCluster("edge") // another cluster: nothing to stop
	if len(listForwards(e.s)) != 2 {
		t.Fatal("stopped with another cluster")
	}
	e.s.Close()
	lines := strings.Join(pfAudit(e.rec), "\n")
	for _, f := range []created{a, b} {
		if !strings.Contains(lines, "op=stop id="+f.ID+" end=shutdown") {
			t.Fatalf("audit %s", lines)
		}
	}
	if w := e.do("POST", "/api/portforward", webPod, true); w.Code != 503 {
		t.Fatalf("create after close: %d %s", w.Code, w.Body)
	}
}

func TestPortForwardClusterRemoved(t *testing.T) {
	e := newPFEnv(t, false)
	f := e.start(t, webPod)
	e.s.RecheckCluster("default")
	if len(listForwards(e.s)) != 1 {
		t.Fatal("a recheck that passes stopped it")
	}
	e.s.CloseCluster("default")
	if got := lastAudit(t, e.rec); !strings.Contains(got, "op=stop id="+f.ID+" end=cluster-removed") {
		t.Fatalf("audit %q", got)
	}
}

func TestVerifyForward(t *testing.T) {
	c := newPFCluster(t)
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: c.srv.URL})
	client, err := f.For(kube.Identity{Username: "dev", Dev: true})
	if err != nil {
		t.Fatal(err)
	}
	verify := verifyForward(client, portforward.Target{Namespace: "default", Pod: "web-0", Port: 8080}, "uid-1")
	if err := verify(context.Background()); err != nil {
		t.Fatal(err)
	}
	for name, tt := range map[string]struct {
		change func()
		reason string
	}{
		"no longer allowed": {func() { c.denyReview = true }, portforward.ReasonAccess},
		"pod gone":          {func() { c.gone = true }, portforward.ReasonPodGone},
		"pod replaced":      {func() { c.uid = "uid-2" }, portforward.ReasonPodGone},
		"pod finished":      {func() { c.phase = "Succeeded" }, portforward.ReasonPodGone},
	} {
		c.set(func() { c.denyReview, c.gone, c.uid, c.phase = false, false, "uid-1", "Running"; tt.change() })
		var ended *portforward.Ended
		if err := verify(context.Background()); !errors.As(err, &ended) || ended.Reason != tt.reason {
			t.Errorf("%s: %v", name, err)
		}
	}
	// An API server that cannot answer ends nothing.
	c.srv.Close()
	var ended *portforward.Ended
	if err := verify(context.Background()); err == nil || errors.As(err, &ended) {
		t.Fatalf("unreachable: %v", err)
	}
}

func TestPortForwardOwnOrigin(t *testing.T) {
	e := newPFEnv(t, false, "--external-url=http://127.0.0.1:8080/a/k9w", "--port-forward-origin=https://pf.example.com")
	w := e.do("POST", "/a/k9w/api/portforward", webPod, true)
	if w.Code != 201 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var v forwardView
	_ = json.Unmarshal(w.Body.Bytes(), &v)
	path, ok := strings.CutPrefix(v.URL, "https://pf.example.com")
	if !ok || !strings.HasPrefix(path, "/a/k9w/_pf/") {
		t.Fatalf("url %q", v.URL)
	}
	for _, host := range []string{"pf.example.com", "PF.example.com:443"} {
		if res, body := e.get(t, host, path); res.StatusCode != 200 || !strings.Contains(body, "from the pod") {
			t.Fatalf("%s: %d %q", host, res.StatusCode, body)
		}
	}
	// The app's host serves no forward, and the forwards' host nothing else.
	if res, _ := e.get(t, appHost, path); res.StatusCode != 404 {
		t.Fatalf("on the app's host: %d", res.StatusCode)
	}
	for _, p := range []string{"/a/k9w/", "/a/k9w/api/me", "/a/k9w/api/portforward", "/a/k9w/ws", "/a/k9w/api/auth/login"} {
		res, body := e.get(t, "pf.example.com", p)
		if res.StatusCode != 404 || strings.Contains(body, "<html") {
			t.Errorf("%s: %d %q", p, res.StatusCode, body)
		}
	}
	if res, _ := e.get(t, "pf.example.com", "/healthz"); res.StatusCode != 200 {
		t.Errorf("healthz: %d", res.StatusCode)
	}
}

func TestPortForwardOriginIgnoredWhenOff(t *testing.T) {
	cfg := &config.Config{PortForwardOrigin: "https://pf.example.com"}
	if h := portForwardHosts(cfg); h != nil {
		t.Fatalf("hosts %v", h)
	}
}

func TestLoggedPath(t *testing.T) {
	for in, want := range map[string]string{
		"/api/portforward":    "/api/portforward",
		"/_pf/token/a/b":      "/_pf/[redacted]",
		"/a/k9w/_pf/token":    "/a/k9w/_pf/[redacted]",
		"/_pf/":               "/_pf/[redacted]",
		"/_pf/token/_pf/more": "/_pf/[redacted]",
	} {
		if got := loggedPath(in); got != want {
			t.Errorf("%q: %q", in, got)
		}
	}
}

// The whole token must not be in a log line when the request is refused early,
// for instance for its Host or an oversize header.
func TestPortForwardRefusedRequestsAreRedacted(t *testing.T) {
	e := newPFEnv(t, false)
	f := e.start(t, webPod)
	token := strings.Trim(strings.TrimPrefix(f.path, "/_pf/"), "/")
	conn, err := net.Dial("tcp", e.web.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_, _ = io.WriteString(conn, "GET "+f.path+" HTTP/1.1\r\nHost: evil.example\r\nConnection: close\r\n\r\n")
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.StatusCode != http.StatusMisdirectedRequest {
		t.Fatal(res.StatusCode)
	}
	e.get(t, appHost, "/a/b"+f.path)
	e.web.Close()
	if strings.Contains(e.logs.String(), token) {
		t.Fatalf("the log holds the token: %s", e.logs)
	}
}
