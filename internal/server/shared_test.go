package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/ws"
)

// openAPI is the API server of a shared-identity cluster whose kubeconfig may
// do everything asked of it: whatever k9w lets through, it answers. It records
// what reached it, and fails the test on any impersonation header.
type openAPI struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen []string
}

func newOpenAPI(t *testing.T) *openAPI {
	a := &openAPI{}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k := range r.Header {
			if strings.HasPrefix(k, "Impersonate-") {
				t.Errorf("impersonation on a shared-identity cluster: %s %s", r.Method, r.URL.Path)
			}
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[
				{"resource":"pods","responseKind":{"kind":"Pod"},"scope":"Namespaced","verbs":["get","list","delete"]},
				{"resource":"configmaps","responseKind":{"kind":"ConfigMap"},"scope":"Namespaced","verbs":["get","list","patch"]},
				{"resource":"secrets","responseKind":{"kind":"Secret"},"scope":"Namespaced","verbs":["get","list","patch"]}]}]}]}`)
			return
		case "/apis":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{"name":"apps"},"versions":[{"version":"v1","resources":[
				{"resource":"deployments","responseKind":{"kind":"Deployment"},"scope":"Namespaced","verbs":["list"],"subresources":[{"subresource":"scale"}]}]}]}]}`)
			return
		}
		a.mu.Lock()
		a.seen = append(a.seen, r.Method+" "+r.URL.Path)
		a.mu.Unlock()
		switch {
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/scale"):
			io.WriteString(w, `{"kind":"Scale","spec":{"replicas":2}}`)
		case r.URL.Path == "/version":
			io.WriteString(w, `{"gitVersion":"v1.33.0"}`)
		case r.URL.Path == "/readyz":
			io.WriteString(w, "ok")
		case r.Method == http.MethodDelete:
			io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Success"}`)
		case strings.HasSuffix(r.URL.Path, "/pods/p1"), strings.HasSuffix(r.URL.Path, "/secrets/s1"), strings.HasSuffix(r.URL.Path, "/configmaps/c1"):
			parts := strings.Split(r.URL.Path, "/")
			ns, res := parts[4], parts[5]
			kind := map[string]string{"pods": "Pod", "secrets": "Secret", "configmaps": "ConfigMap"}[res]
			io.WriteString(w, `{"apiVersion":"v1","kind":"`+kind+`","metadata":{"name":"`+parts[6]+`","namespace":"`+ns+`","uid":"u1","resourceVersion":"1"}}`)
		default:
			io.WriteString(w, `{"kind":"List","apiVersion":"v1","metadata":{},"items":[]}`)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

// take returns the requests since the last call, without those of the cluster's
// health check: it runs in the background, so at any moment.
func (a *openAPI) take() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := slices.DeleteFunc(a.seen, func(q string) bool {
		return q == "GET /readyz" || q == "GET /version" || q == "GET /api/v1/nodes" || q == "GET /api/v1/namespaces/kube-system"
	})
	a.seen = nil
	return out
}

type sharedEnv struct {
	s    *Server
	reg  *clusters.Registry
	api  *openAPI
	auth *fakeAuth
}

// newSharedEnv serves one stored cluster, "low", in shared-identity mode: the
// kubeconfig can back editor in team-a, viewer in team-b, nothing in staging.
func newSharedEnv(t *testing.T) *sharedEnv {
	t.Helper()
	return newSharedEnvWith(t, true)
}

// newSharedEnvWith is newSharedEnv; without read, the cluster's mode cannot be
// read (it stays unknown, as just after a start when it did not answer).
func newSharedEnvWith(t *testing.T, read bool) *sharedEnv {
	t.Helper()
	readMode := clusters.FixedCeiling(kube.LevelNone, map[string]kube.Level{"team-a": kube.LevelEditor, "team-b": kube.LevelViewer, "staging": kube.LevelNone})
	if !read {
		readMode = clusters.FailedReading(errors.New("no answer in time"))
	}
	e := &sharedEnv{api: newOpenAPI(t)}
	primary := newRecordingAPI(t, "primary")
	cfg, err := config.Load([]string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080", "--read-only=false"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	groups := clusters.StaticGroups{"k9w:viewer", "k9w:editor", "k9w:super-admin"}
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: primary.srv.URL}, "primary-ctx", groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	st, err := clusters.NewStore(store.NewMemoryBackend(), make([]byte, store.KeySize), nil)
	if err != nil {
		t.Fatal(err)
	}
	e.reg = clusters.New(f, st, clusters.Options{Groups: groups, Net: &clusters.NetPolicy{AllowLoopback: true},
		Test:     func(context.Context, clusters.Credentials) clusters.TestResult { return clusters.TestResult{OK: true} },
		ReadMode: readMode})
	yes := true
	table := []clusters.AccessEntry{
		{Subject: "user", Name: "ed", Role: "editor", Namespaces: []string{"team-a"}},
		{Subject: "user", Name: "ed", Role: "viewer", Namespaces: []string{"team-b"}},
		{Subject: "user", Name: "vi", Role: "viewer", Namespaces: []string{"team-a"}},
	}
	if _, err := e.reg.Add(context.Background(), clusters.Spec{ID: "low", Server: e.api.srv.URL, Token: "t", Insecure: &yes, Access: &table}, false); err != nil {
		t.Fatal(err)
	}
	hub := ws.NewHub(ws.ClusterSource(e.reg.FactoryFor), ws.HubOptions{})
	t.Cleanup(hub.Close)
	e.auth = &fakeAuth{stepUp: time.Now()}
	e.s, err = New(Options{Config: cfg, Kube: f, Clusters: e.reg, Auth: e.auth, Hub: hub, Version: "v0.1.0", Audit: &audit.Recorder{},
		AuthMiddleware: func(h http.Handler) http.Handler { return h },
		AuthHandler:    http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })})
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *sharedEnv) as(user string, groups ...string) {
	e.auth.id = kube.Identity{Username: user, Groups: append([]string{}, groups...)}
}

// TestSharedIdentityServerPaths: on a shared-identity cluster every request path
// of the server enforces the k9w role itself (role x verb x namespace); a
// refused request never reaches the cluster, whose kubeconfig would allow it.
func TestSharedIdentityServerPaths(t *testing.T) {
	e := newSharedEnv(t)
	const (
		podA    = "/api/object/_/v1/pods/team-a/p1?cluster=low"
		podB    = "/api/object/_/v1/pods/team-b/p1?cluster=low"
		secretA = "/api/object/_/v1/secrets/team-a/s1?cluster=low"
		descA   = "/api/describe/_/v1/pods/team-a/p1?cluster=low"
	)
	type call struct {
		method, target string
	}
	getPodA, getPodB, getSecA, revealSecA := call{"GET", podA}, call{"GET", podB}, call{"GET", secretA}, call{"GET", secretA + "&reveal=true&format=yaml"}
	delPodA, delPodB := call{"DELETE", podA}, call{"DELETE", podB}
	descPodA := call{"GET", descA}
	scaleA := call{"POST", "/api/scale/apps/v1/deployments/team-a/web?cluster=low"}
	scaleB := call{"POST", "/api/scale/apps/v1/deployments/team-b/web?cluster=low"}
	all := []call{getPodA, getPodB, getSecA, revealSecA, delPodA, delPodB, descPodA, scaleA, scaleB}
	for _, tt := range []struct {
		user   string
		groups []string
		allow  []call
	}{
		{"ed", nil, []call{getPodA, getPodB, delPodA, descPodA, scaleA}},
		{"vi", nil, []call{getPodA, descPodA}},
		// The super-admin's implicit admin row is capped at the ceiling: editor
		// in team-a, viewer in team-b; never Secrets (the kubeconfig cannot back admin).
		{"root", []string{"k9w:super-admin"}, []call{getPodA, getPodB, delPodA, descPodA, scaleA}},
	} {
		t.Run(tt.user, func(t *testing.T) {
			e.as(tt.user, tt.groups...)
			for _, c := range all {
				e.api.take()
				body := ""
				if strings.Contains(c.target, "/scale/") {
					body = `{"replicas":2}`
				}
				r := httptest.NewRequest(c.method, c.target, strings.NewReader(body))
				r.Host = "127.0.0.1:8080"
				r.Header.Set("X-CSRF-Token", "tok")
				r.Header.Set("Origin", "http://127.0.0.1:8080")
				if body != "" {
					r.Header.Set("Content-Type", "application/json")
				}
				w := httptest.NewRecorder()
				e.s.Handler().ServeHTTP(w, r)
				sent := e.api.take()
				reached := len(sent) > 0
				want := false
				for _, a := range tt.allow {
					if a == c {
						want = true
					}
				}
				switch {
				case want && w.Code >= 400 && w.Code != http.StatusNotFound:
					t.Errorf("%s %s: %d %s, want allowed", c.method, c.target, w.Code, w.Body)
				case want && !reached:
					t.Errorf("%s %s: %d, never reached the cluster", c.method, c.target, w.Code)
				case !want && w.Code != http.StatusForbidden:
					t.Errorf("%s %s: %d %s, want 403", c.method, c.target, w.Code, w.Body)
				case !want && reached && c.method != "GET":
					t.Errorf("%s %s: the write reached the cluster: %+v", c.method, c.target, sent)
				}
			}
		})
	}
}

// TestSharedIdentityCanI: can-i answers for the account, from k9w, not from the
// kubeconfig.
func TestSharedIdentityCanI(t *testing.T) {
	e := newSharedEnv(t)
	e.as("vi")
	for _, tt := range []struct {
		q    string
		want bool
	}{
		{"namespace=team-a&verb=list&resource=pods", true},
		{"namespace=team-a&verb=delete&resource=pods", false},
		{"namespace=team-a&verb=get&resource=secrets", false},
		{"namespace=team-b&verb=list&resource=pods", false},
	} {
		e.api.take()
		w := do(e.s, "GET", "/api/cani?cluster=low&"+tt.q, "127.0.0.1:8080")
		var got struct{ Allowed bool }
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Allowed != tt.want {
			t.Errorf("%s: %d %s, want allowed=%v", tt.q, w.Code, w.Body, tt.want)
		}
		for _, s := range e.api.take() {
			if strings.Contains(s, "authorization.k8s.io") {
				t.Errorf("the review reached the cluster: %s", s)
			}
		}
	}
	// The rules list: viewer rules in team-a, nothing in team-b.
	w := do(e.s, "GET", "/api/cani?cluster=low&namespace=team-a", "127.0.0.1:8080")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"pods"`) || strings.Contains(w.Body.String(), `"secrets"`) {
		t.Fatalf("rules in team-a: %d %s", w.Code, w.Body)
	}
}

// TestSharedIdentityNamespacesAndInfo: namespace-scoped accounts see their
// namespaces; the cluster says it is shared; a hidden namespace is never offered.
func TestSharedIdentityNamespacesAndInfo(t *testing.T) {
	e := newSharedEnv(t)
	e.as("ed")
	w := do(e.s, "GET", "/api/namespaces?cluster=low", "127.0.0.1:8080")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"namespaces":["team-a","team-b"]}` {
		t.Fatalf("namespaces: %d %s", w.Code, w.Body)
	}
	w = do(e.s, "GET", "/api/clusters", "127.0.0.1:8080")
	if !strings.Contains(w.Body.String(), `"id":"low"`) || !strings.Contains(w.Body.String(), `"sharedIdentity":true`) {
		t.Fatalf("clusters: %s", w.Body)
	}
	// A row in staging (hidden) gives nothing: an account with only that has no access.
	if _, err := e.reg.AddRow(context.Background(), "low", clusters.AccessEntry{Subject: "user", Name: "st", Role: "viewer", Namespaces: []string{"staging"}}, false); err == nil {
		t.Fatal("a row in a namespace the kubeconfig cannot read was saved")
	}
}

// TestUnknownModeAnswers503: while a stored cluster's mode is not known (just
// after a start, before its credentials answered), a granted account gets 503
// cluster_checking on REST and on the WebSocket upgrade, nothing reaches the
// cluster (no impersonation is tried), and an account without a row still gets
// the 404 of a cluster it cannot see.
func TestUnknownModeAnswers503(t *testing.T) {
	e := newSharedEnvWith(t, false)
	if mode, _ := e.reg.Mode("low"); mode != "" {
		t.Fatalf("mode %q", mode)
	}
	do := func(target string, upgrade bool) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", target, nil)
		r.Host = "127.0.0.1:8080"
		r.Header.Set("Origin", "http://127.0.0.1:8080")
		if upgrade {
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
			r.Header.Set("Sec-WebSocket-Version", "13")
			r.Header.Set("Sec-WebSocket-Key", "dGhlIHNhbXBsZSBub25jZQ==")
		}
		w := httptest.NewRecorder()
		e.s.Handler().ServeHTTP(w, r)
		return w
	}
	e.as("ed")
	e.api.take()
	w := do("/api/object/_/v1/pods/team-a/p1?cluster=low", false)
	if w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"cluster_checking"`) ||
		!strings.Contains(w.Body.String(), "checking this cluster's credentials, try again in a moment") || w.Header().Get("Retry-After") == "" {
		t.Fatalf("REST: %d %s %v", w.Code, w.Body, w.Header())
	}
	if w := do("/ws?cluster=low", true); w.Code != http.StatusServiceUnavailable || !strings.Contains(w.Body.String(), `"cluster_checking"`) {
		t.Fatalf("WebSocket: %d %s", w.Code, w.Body)
	}
	// The health checks of the cluster (its own credential) run beside; no user
	// request may reach it (and openAPI fails the test on any impersonation).
	for _, p := range e.api.take() {
		if !strings.HasSuffix(p, "/readyz") && !strings.HasSuffix(p, "/version") && !strings.HasSuffix(p, "/nodes") && !strings.HasSuffix(p, "/namespaces/kube-system") {
			t.Fatalf("a request reached the cluster: %s", p)
		}
	}
	e.as("nobody")
	if w := do("/api/object/_/v1/pods/team-a/p1?cluster=low", false); w.Code != http.StatusNotFound {
		t.Fatalf("an account without a row: %d %s", w.Code, w.Body)
	}
}

// TestXRayAllNamespacesFansOut: an all-namespace xray for an account limited to
// namespaces reads each of them, never a cluster-wide list (which its role does
// not give), and nothing of another namespace reaches the cluster (D5).
func TestXRayAllNamespacesFansOut(t *testing.T) {
	e := newSharedEnv(t)
	// The pod lists only: health checks of the cluster run beside.
	pods := func() (out []string) {
		for _, p := range e.api.take() {
			if strings.HasSuffix(p, "/pods") {
				out = append(out, p)
			}
		}
		return out
	}
	e.as("ed")
	e.api.take()
	w := do(e.s, "GET", "/api/xray/_/v1/pods/_all?cluster=low", "127.0.0.1:8080")
	if w.Code != 200 {
		t.Fatalf("xray: %d %s", w.Code, w.Body)
	}
	seen := pods()
	want := map[string]bool{"GET /api/v1/namespaces/team-a/pods": true, "GET /api/v1/namespaces/team-b/pods": true}
	for _, p := range seen {
		if !want[p] {
			t.Errorf("unexpected request: %s", p)
		}
		delete(want, p)
	}
	if len(want) > 0 {
		t.Fatalf("not read: %v (seen %v)", want, seen)
	}
	// One namespace only: vi has team-a.
	e.as("vi")
	if w := do(e.s, "GET", "/api/xray/_/v1/pods/_all?cluster=low", "127.0.0.1:8080"); w.Code != 200 {
		t.Fatalf("xray: %d %s", w.Code, w.Body)
	}
	if seen := pods(); len(seen) != 1 || seen[0] != "GET /api/v1/namespaces/team-a/pods" {
		t.Fatalf("requests: %v", seen)
	}
}
