package server

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/ws"
)

// recordingAPI is a fake API server that names itself in its answers and
// records who each request is made for.
type recordingAPI struct {
	srv  *httptest.Server
	mu   sync.Mutex
	seen []string
}

func newRecordingAPI(t *testing.T, ns string) *recordingAPI {
	a := &recordingAPI{}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.seen = append(a.seen, r.Method+" "+r.URL.Path+" as "+sentAs(r)+" "+strings.Join(r.Header.Values("Impersonate-Group"), ","))
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/apis/authorization.k8s.io/v1/selfsubjectaccessreviews":
			// The credential may impersonate: the cluster is served by impersonation.
			io.WriteString(w, `{"status":{"allowed":true}}`)
		case "/version":
			io.WriteString(w, `{"gitVersion":"v1.`+ns+`.0"}`)
		case "/readyz":
			io.WriteString(w, "ok")
		default:
			io.WriteString(w, `{"metadata":{},"items":[{"metadata":{"name":"`+ns+`"}}]}`)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

// requests are the calls made for a user. The health checks and the version
// probe use k9w's own credentials and are left out.
func (a *recordingAPI) requests() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, s := range a.seen {
		if strings.Contains(s, " as k9w:") {
			out = append(out, s)
		}
	}
	return out
}

type scopeEnv struct {
	s       *Server
	reg     *clusters.Registry
	primary *recordingAPI
	prod    *recordingAPI
	ops     *recordingAPI
	auth    *fakeAuth
}

// newScopeEnv serves a primary cluster and two stored ones: "prod" for
// everyone and "ops" for the group k9w:ops only.
func newScopeEnv(t *testing.T, id kube.Identity) *scopeEnv { return newScopeEnvWith(t, id, nil) }

// newScopeEnvWith is newScopeEnv with the assistant on (nil: off).
func newScopeEnvWith(t *testing.T, id kube.Identity, svc *ai.Service, opts ...func(*Options)) *scopeEnv {
	t.Helper()
	e := &scopeEnv{primary: newRecordingAPI(t, "primary"), prod: newRecordingAPI(t, "prod"), ops: newRecordingAPI(t, "ops")}
	cfg, err := config.Load([]string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	groups := clusters.StaticGroups{"k9w:viewer", "k9w:editor", "k9w:super-admin", "k9w:ops"}
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: e.primary.srv.URL}, "primary-ctx", groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	st, err := clusters.NewStore(store.NewMemoryBackend(), make([]byte, store.KeySize), nil)
	if err != nil {
		t.Fatal(err)
	}
	e.reg = clusters.New(f, st, clusters.Options{Groups: groups, Net: &clusters.NetPolicy{AllowLoopback: true}, Test: func(context.Context, clusters.Credentials) clusters.TestResult { return clusters.TestResult{OK: true} }})
	yes := true
	opsOnly := []string{"k9w:ops"}
	everyone := []string{"k9w:viewer", "k9w:editor", "k9w:super-admin", "k9w:ops"}
	for _, c := range []struct {
		id     string
		api    *recordingAPI
		groups *[]string
	}{{"prod", e.prod, &everyone}, {"ops", e.ops, &opsOnly}} {
		if _, err := e.reg.Add(context.Background(), clusters.Spec{ID: c.id, DisplayName: strings.ToUpper(c.id), Server: c.api.srv.URL, Token: "t", Insecure: &yes, Access: allNamespaces(*c.groups)}, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := e.reg.SetAccess(context.Background(), clusters.DefaultID, *allNamespaces(everyone)); err != nil {
		t.Fatal(err)
	}
	hub := ws.NewHub(ws.ClusterSource(e.reg.FactoryFor), ws.HubOptions{})
	t.Cleanup(hub.Close)
	e.auth = &fakeAuth{id: id}
	o := Options{Config: cfg, Kube: f, Clusters: e.reg, Auth: e.auth, Hub: hub, Version: "v0.1.0", AI: svc, Audit: &audit.Recorder{},
		AuthMiddleware: func(h http.Handler) http.Handler { return h },
		AuthHandler:    http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(204) })}
	for _, opt := range opts {
		opt(&o)
	}
	e.s, err = New(o)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

func (e *scopeEnv) get(target string, hdr ...string) *httptest.ResponseRecorder {
	return do(e.s, "GET", target, "127.0.0.1:8080", hdr...)
}

func TestClusterScoping(t *testing.T) {
	e := newScopeEnv(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
	for _, tt := range []struct {
		name   string
		target string
		hdr    []string
		status int
		want   string // substring of the body
	}{
		{"no selector is the primary cluster", "/api/namespaces", nil, 200, `"primary"`},
		{"default is the primary cluster", "/api/namespaces?cluster=default", nil, 200, `"primary"`},
		{"query", "/api/namespaces?cluster=prod", nil, 200, `"prod"`},
		{"header", "/api/namespaces", []string{ClusterHeader, "prod"}, 200, `"prod"`},
		{"query and the same header", "/api/namespaces?cluster=prod", []string{ClusterHeader, "prod"}, 200, `"prod"`},
		{"query and another header", "/api/namespaces?cluster=prod", []string{ClusterHeader, "default"}, 400, "bad_request"},
		// Repeated values are refused, even the same twice: one reader taking the
		// first and another the last would act on two clusters.
		{"the query twice", "/api/namespaces?cluster=default&cluster=prod", nil, 400, "bad_request"},
		{"the same query twice", "/api/namespaces?cluster=prod&cluster=prod", nil, 400, "bad_request"},
		{"unknown cluster", "/api/namespaces?cluster=nope", nil, 404, `"unknown cluster"`},
		{"unknown cluster in the header", "/api/resources", []string{ClusterHeader, "nope"}, 404, `"unknown cluster"`},
		// A stored cluster the groups may not see answers as one that does
		// not exist, so its id cannot be found by guessing.
		{"a cluster the groups may not see", "/api/namespaces?cluster=ops", nil, 404, `"unknown cluster"`},
		{"describe on a hidden cluster", "/api/describe/_/v1/nodes/_/n1?cluster=ops", nil, 404, `"unknown cluster"`},
		{"object on a hidden cluster", "/api/object/_/v1/nodes/_/n1?cluster=ops", nil, 404, `"unknown cluster"`},
		{"helm on a hidden cluster", "/api/helm/default/web/history?cluster=ops", nil, 404, `"unknown cluster"`},
		{"me on a hidden cluster", "/api/me?cluster=ops", nil, 404, `"unknown cluster"`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			w := e.get(tt.target, tt.hdr...)
			if w.Code != tt.status || !strings.Contains(w.Body.String(), tt.want) {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if tt.status == 404 {
				if code := errorCode(t, w); code != "unknown_cluster" {
					t.Fatalf("code %q", code)
				}
			}
			if tt.status == 403 {
				if code := errorCode(t, w); code != "cluster_forbidden" {
					t.Fatalf("code %q", code)
				}
			}
		})
	}
	// Hidden and missing give the same bytes.
	if hidden, missing := e.get("/api/namespaces?cluster=ops"), e.get("/api/namespaces?cluster=nope"); hidden.Code != missing.Code || hidden.Body.String() != missing.Body.String() {
		t.Fatalf("hidden %d %s, missing %d %s", hidden.Code, hidden.Body, missing.Code, missing.Body)
	}
	// Nothing reached the hidden cluster, and the others saw the user, not k9w's credentials.
	if got := e.ops.requests(); len(got) != 0 {
		t.Fatalf("the hidden cluster was called: %v", got)
	}
	for _, r := range e.prod.requests() {
		if !strings.HasSuffix(r, " as k9w:alice k9w:viewer") {
			t.Fatalf("a request on prod was not made as the user: %s", r)
		}
	}
	if len(e.prod.requests()) == 0 || len(e.primary.requests()) == 0 {
		t.Fatal("the clusters were not called")
	}
}

func TestClusterScopingByGroup(t *testing.T) {
	e := newScopeEnv(t, kube.Identity{Username: "olga", Groups: []string{"k9w:viewer", "k9w:ops"}})
	w := e.get("/api/namespaces?cluster=ops")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"ops"`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := e.ops.requests(); len(got) != 1 || got[0] != "GET /api/v1/namespaces as k9w:olga k9w:ops" {
		t.Fatalf("%v", got)
	}
}

func TestMeNamesTheCluster(t *testing.T) {
	e := newScopeEnv(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
	for target, want := range map[string][]string{
		"/api/me":              {`"cluster":"primary-ctx"`, `"clusterId":"default"`, `"k8sVersion":"v1.primary.0"`},
		"/api/me?cluster=prod": {`"cluster":"PROD"`, `"clusterId":"prod"`, `"k8sVersion":"v1.prod.0"`},
	} {
		w := e.get(target)
		for _, s := range want {
			if w.Code != 200 || !strings.Contains(w.Body.String(), s) {
				t.Fatalf("%s: %d %s, want %s", target, w.Code, w.Body, s)
			}
		}
	}
}

func TestClustersList(t *testing.T) {
	e := newScopeEnv(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
	w := e.get("/api/clusters")
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `"id":"default"`) || !strings.Contains(body, `"primary":true`) || !strings.Contains(body, `"id":"prod"`) ||
		!strings.Contains(body, `"displayName":"PROD"`) || !strings.Contains(body, `"status":`) {
		t.Fatalf("%d %s", w.Code, body)
	}
	if strings.Contains(body, e.prod.srv.URL) || strings.Contains(body, e.primary.srv.URL) || strings.Contains(body, `"server"`) {
		t.Fatalf("a user who is not an admin sees the API server URLs: %s", body)
	}
	if strings.Contains(body, `"id":"ops"`) || strings.Contains(body, e.ops.srv.URL) {
		t.Fatalf("a hidden cluster is listed: %s", body)
	}
	if strings.Contains(body, "token") || strings.Contains(body, "allowedGroups") {
		t.Fatalf("admin details in the user list: %s", body)
	}
	e.auth.id = kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}
	if body := e.get("/api/clusters").Body.String(); !strings.Contains(body, `"id":"ops"`) || !strings.Contains(body, `"server":"`+e.prod.srv.URL+`"`) {
		t.Fatalf("admin does not see every cluster with its server: %s", body)
	}
	e.auth.id = kube.Identity{}
	e.auth.err = &AuthError{Status: 401, Code: "unauthenticated"}
	if w := e.get("/api/clusters"); w.Code != 401 {
		t.Fatalf("anonymous: %d", w.Code)
	}
	if w := do(e.s, "POST", "/api/clusters", "127.0.0.1:8080", "X-CSRF-Token", "tok"); w.Code != 405 {
		t.Fatalf("POST: %d", w.Code)
	}
}

// The primary cluster, which everyone knows, still says why it is refused,
// and /api/me still answers with noAccess.
func TestPrimaryClusterForbiddenSaysSo(t *testing.T) {
	e := newScopeEnv(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
	if _, err := e.reg.SetAccess(context.Background(), "default", []clusters.AccessEntry{nsEntry("user", "bob", "viewer")}); err != nil {
		t.Fatal(err)
	}
	if w := e.get("/api/namespaces"); w.Code != 403 || errorCode(t, w) != "cluster_forbidden" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := e.get("/api/me"); w.Code != 200 || !strings.Contains(w.Body.String(), `"noAccess":true`) {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

func TestClusterScopingOfWrites(t *testing.T) {
	e := newScopeEnv(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
	for _, p := range []string{
		"/api/restart/apps/v1/deployments/default/web",
		"/api/scale/apps/v1/deployments/default/web",
		"/api/helm/default/web/rollback",
	} {
		w := do(e.s, "POST", p+"?cluster=ops", "127.0.0.1:8080", "X-CSRF-Token", "tok")
		if w.Code != 404 || errorCode(t, w) != "unknown_cluster" {
			t.Fatalf("POST %s on a hidden cluster: %d %s", p, w.Code, w.Body)
		}
		w = do(e.s, "POST", p, "127.0.0.1:8080", "X-CSRF-Token", "tok", ClusterHeader, "nope")
		if w.Code != 404 {
			t.Fatalf("POST %s on an unknown cluster: %d %s", p, w.Code, w.Body)
		}
	}
	w := do(e.s, "PUT", "/api/object/apps/v1/deployments/default/web?cluster=ops", "127.0.0.1:8080", "X-CSRF-Token", "tok")
	if w.Code != 404 {
		t.Fatalf("PUT on a hidden cluster: %d %s", w.Code, w.Body)
	}
	if w := do(e.s, "DELETE", "/api/object/apps/v1/deployments/default/web", "127.0.0.1:8080", "X-CSRF-Token", "tok", ClusterHeader, "ops"); w.Code != 404 {
		t.Fatalf("DELETE on a hidden cluster: %d %s", w.Code, w.Body)
	}
	// On a visible cluster the read-only gate still applies, per request.
	w = do(e.s, "POST", "/api/restart/apps/v1/deployments/default/web?cluster=prod", "127.0.0.1:8080", "X-CSRF-Token", "tok")
	if w.Code != 403 || errorCode(t, w) != "feature_disabled" {
		t.Fatalf("read-only on prod: %d %s", w.Code, w.Body)
	}
	if got := e.ops.requests(); len(got) != 0 {
		t.Fatalf("the hidden cluster was called: %v", got)
	}
}

func TestWebSocketClusterSelector(t *testing.T) {
	e := newScopeEnv(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
	for _, target := range []string{"/ws?cluster=ops", "/ws?cluster=nope"} {
		w := e.get(target, "Origin", "http://127.0.0.1:8080")
		if w.Code != 404 || errorCode(t, w) != "unknown_cluster" {
			t.Fatalf("%s: %d %s", target, w.Code, w.Body)
		}
	}
	// The upgrade refuses a cluster named twice, like the APIs (it used to drop
	// the error and serve the primary cluster).
	for _, tt := range []struct {
		target string
		hdr    []string
	}{
		{"/ws?cluster=default&cluster=prod", nil},
		{"/ws?cluster=prod", []string{ClusterHeader, "default"}},
	} {
		w := e.get(tt.target, append([]string{"Origin", "http://127.0.0.1:8080"}, tt.hdr...)...)
		if w.Code != 400 || errorCode(t, w) != "bad_request" {
			t.Fatalf("%s %v: %d %s", tt.target, tt.hdr, w.Code, w.Body)
		}
	}
	// A visible cluster passes the check (this plain request is then refused
	// as a failed upgrade, not as an unknown cluster).
	if w := e.get("/ws?cluster=prod", "Origin", "http://127.0.0.1:8080"); w.Code == 404 {
		t.Fatalf("prod: %d %s", w.Code, w.Body)
	}
}

// The conversations of the assistant belong to the cluster they were started on:
// the HTTP routes take the same selector as every other API.
func TestAIConversationsFollowTheClusterSelector(t *testing.T) {
	svc := newTestService(t, testAIConfig(t, ""), &audit.Recorder{})
	alice := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	e := newScopeEnvWith(t, alice, svc)
	onProd := alice
	onProd.Cluster = "prod"
	conv := startConversation(t, svc, onProd)

	list := func(hdr ...string) (int, []string) {
		w := e.get("/api/ai/conversations", hdr...)
		var out struct{ Conversations []ai.Summary }
		_ = json.Unmarshal(w.Body.Bytes(), &out)
		var ids []string
		for _, c := range out.Conversations {
			ids = append(ids, c.ID)
		}
		return w.Code, ids
	}
	if code, ids := list(); code != 200 || len(ids) != 0 {
		t.Fatalf("the primary cluster shows a conversation of prod: %d %v", code, ids)
	}
	if code, ids := list(ClusterHeader, "prod"); code != 200 || len(ids) != 1 || ids[0] != conv {
		t.Fatalf("header: %d %v", code, ids)
	}
	w := e.get("/api/ai/conversations?cluster=prod")
	if w.Code != 200 || !strings.Contains(w.Body.String(), conv) {
		t.Fatalf("query: %d %s", w.Code, w.Body)
	}
	if w := e.get("/api/ai/conversations/" + conv); w.Code != 404 {
		t.Fatalf("a conversation of prod is readable on the primary cluster: %d", w.Code)
	}
	if w := e.get("/api/ai/conversations/"+conv, ClusterHeader, "prod"); w.Code != 200 {
		t.Fatalf("the conversation on its cluster: %d %s", w.Code, w.Body)
	}
	if w := e.get("/api/ai/conversations", ClusterHeader, "nope"); w.Code != 404 || errorCode(t, w) != "unknown_cluster" {
		t.Fatalf("unknown cluster: %d %s", w.Code, w.Body)
	}
	if w := e.get("/api/ai/conversations?cluster=prod", ClusterHeader, "default"); w.Code != 400 {
		t.Fatalf("a selector named twice: %d", w.Code)
	}
	del := func(hdr ...string) int {
		return do(e.s, "DELETE", "/api/ai/conversations/"+conv, "127.0.0.1:8080", append([]string{"X-CSRF-Token", "tok"}, hdr...)...).Code
	}
	if code := del(); code != 404 {
		t.Fatalf("delete on the wrong cluster: %d", code)
	}
	if code := del(ClusterHeader, "prod"); code != 204 {
		t.Fatalf("delete on its cluster: %d", code)
	}
	if _, ids := list(ClusterHeader, "prod"); len(ids) != 0 {
		t.Fatalf("the conversation survived its deletion: %v", ids)
	}
	// /api/ai/config is scoped to the selected cluster's access and model policy.
	if w := e.get("/api/ai/config", ClusterHeader, "nope"); w.Code != 404 || errorCode(t, w) != "unknown_cluster" {
		t.Fatalf("config unknown cluster: %d %s", w.Code, w.Body)
	}
	if w := e.get("/api/ai/config", ClusterHeader, "prod"); w.Code != 200 {
		t.Fatalf("config prod: %d %s", w.Code, w.Body)
	}
}

func nsEntry(subject, name, role string, ns ...string) clusters.AccessEntry {
	if ns == nil {
		ns = []string{}
	}
	return clusters.AccessEntry{Subject: subject, Name: name, Role: role, Namespaces: ns}
}

// A namespace-scoped account is impersonated with the namespace groups of the
// table and nothing else; it is offered only its namespaces; /api/me tells its
// role; a change of the table takes effect on the next request.
func TestNamespaceScopedAccess(t *testing.T) {
	e := newScopeEnv(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer", "k9w:ops"}})
	table := []clusters.AccessEntry{nsEntry("user", "alice", "viewer", "team-b", "team-a")}
	if _, err := e.reg.SetAccess(context.Background(), "prod", table); err != nil {
		t.Fatal(err)
	}
	w := e.get("/api/namespaces?cluster=prod")
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"namespaces":["team-a","team-b"]}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := e.prod.requests(); len(got) != 0 {
		t.Fatalf("the cluster was asked for its namespaces: %v", got)
	}
	w = e.get("/api/me?cluster=prod")
	for _, want := range []string{`"groups":["k9w:viewer","k9w:ops"]`, `"access":{"role":"viewer","all":false,"namespaces":["team-a","team-b"],"nsRoles":{"team-a":"viewer","team-b":"viewer"}}`} {
		if w.Code != 200 || !strings.Contains(w.Body.String(), want) {
			t.Fatalf("%d %s, want %s", w.Code, w.Body, want)
		}
	}
	// The cluster sees the namespace groups, not the groups of the account.
	if w := e.get("/api/resources?cluster=prod"); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := e.prod.requests(); len(got) == 0 || got[len(got)-1] != "GET /api/v1 as k9w:alice k9w:ns:team-a:viewer,k9w:ns:team-b:viewer" && !strings.HasSuffix(got[len(got)-1], " as k9w:alice k9w:ns:team-a:viewer,k9w:ns:team-b:viewer") {
		t.Fatalf("%v", got)
	}
	// Another table: the next request is impersonated with the new groups.
	if _, err := e.reg.SetAccess(context.Background(), "prod", []clusters.AccessEntry{nsEntry("user", "alice", "editor", "team-a")}); err != nil {
		t.Fatal(err)
	}
	e.get("/api/resources?cluster=prod")
	got := e.prod.requests()
	if last := got[len(got)-1]; !strings.HasSuffix(last, " as k9w:alice k9w:ns:team-a:editor") {
		t.Fatalf("%v", got)
	}
	// Removed from the table: refused, as if the cluster did not exist.
	if _, err := e.reg.SetAccess(context.Background(), "prod", nil); err != nil {
		t.Fatal(err)
	}
	if w := e.get("/api/resources?cluster=prod"); w.Code != 404 || errorCode(t, w) != "unknown_cluster" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if w := e.get("/api/clusters"); strings.Contains(w.Body.String(), `"id":"prod"`) {
		t.Fatalf("the cluster is still listed: %s", w.Body)
	}
}

// allNamespaces is the table that gives the groups their role on all namespaces
// (the migration leaves viewers and editors without namespaces, assess-1 D3).
func allNamespaces(groups []string) *[]clusters.AccessEntry {
	t := clusters.MigrateAccess(groups)
	for i := range t {
		t[i].None = false
	}
	return &t
}
