package server

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/overview"
)

// overviewAPI is an API server with pods in three namespaces (k9w is protected),
// a deployment short of replicas, a NotReady node and forbidden jobs.
type overviewAPI struct {
	srv   *httptest.Server
	mu    sync.Mutex
	paths []string
	users map[string]bool
}

func newOverviewAPI(t *testing.T) *overviewAPI {
	a := &overviewAPI{users: map[string]bool{}}
	created := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	crash := `{"phase":"Running","containerStatuses":[{"name":"c","restartCount":4,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}`
	pod := func(ns, name string) string {
		return `{"metadata":{"name":"` + name + `","namespace":"` + ns + `","creationTimestamp":"` + created + `"},"status":` + crash + `}`
	}
	pods := map[string]string{"app": pod("app", "app-crashy"), "other": pod("other", "other-crashy"), "k9w": pod("k9w", "vault-0")}
	items := func(xs ...string) string { return `{"items":[` + strings.Join(xs, ",") + `]}` }
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/version" { // public, read with k9w's own credentials and cached
			_, _ = w.Write([]byte(`{"gitVersion":"v1.31.0"}`))
			return
		}
		a.mu.Lock()
		a.paths = append(a.paths, r.URL.Path)
		// k9w's own cluster monitor reads the nodes and /readyz with its own credentials; everything else is the user's.
		if u := sentAs(r); u != "" {
			a.users[u] = true
		}
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch {
		case p == "/readyz":
			_, _ = w.Write([]byte("readyz check passed\n"))
		case p == "/api/v1/nodes":
			_, _ = w.Write([]byte(items(`{"metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"False","reason":"KubeletNotReady"}],"allocatable":{"cpu":"2","memory":"2Gi"}}}`)))
		case p == "/api/v1/namespaces":
			_, _ = w.Write([]byte(items(`{"metadata":{"name":"app"}}`, `{"metadata":{"name":"other"}}`, `{"metadata":{"name":"k9w"}}`)))
		case p == "/api/v1/pods":
			_, _ = w.Write([]byte(items(pods["app"], pods["other"], pods["k9w"])))
		case strings.HasPrefix(p, "/api/v1/namespaces/") && strings.HasSuffix(p, "/pods"):
			ns := strings.Split(p, "/")[4]
			_, _ = w.Write([]byte(items(pods[ns])))
		case p == "/apis/apps/v1/deployments" || p == "/apis/apps/v1/namespaces/other/deployments":
			_, _ = w.Write([]byte(items(`{"metadata":{"name":"other-api","namespace":"other"},"spec":{"replicas":2},"status":{"readyReplicas":1}}`)))
		case strings.HasSuffix(p, "/jobs"):
			w.WriteHeader(403)
			_, _ = w.Write([]byte(`{"kind":"Status","code":403,"reason":"Forbidden","message":"jobs.batch is forbidden: User k9w:alice cannot list resource jobs in namespace other"}`))
		case strings.Contains(p, "/metrics.k8s.io/"):
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"kind":"Status","code":503}`))
		default:
			// Lists the test does not fill are empty.
			_, _ = w.Write([]byte(items()))
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func getOverview(t *testing.T, e *writeEnv) (*httptest.ResponseRecorder, overview.Report) {
	t.Helper()
	w := e.do("GET", "/api/overview", "", false)
	var rep overview.Report
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
	}
	return w, rep
}

func TestOverviewEndpoint(t *testing.T) {
	api := newOverviewAPI(t)
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	e := newEnvFor(t, api.srv.URL, false, &writeAuth{id: &id}, "--protected-namespaces=k9w")
	w, rep := getOverview(t, e)
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	if strings.Contains(body, "vault-0") || strings.Contains(body, `"k9w"`) {
		t.Errorf("a protected namespace leaked: %s", body)
	}
	// Two crash loops, a deployment short of one replica, the NotReady node.
	if rep.Limited || len(rep.Attention) != 4 || len(rep.Namespaces) != 2 {
		t.Errorf("%s", body)
	}
	if rep.Cluster == nil || rep.Cluster.Version != "v1.31.0" || rep.Cluster.Nodes != 1 || rep.Cluster.Ready != 0 || rep.Cluster.Health == nil || rep.Cluster.Health.Severity != "crit" || rep.Cluster.MetricsNote == "" {
		t.Errorf("cluster: %+v", rep.Cluster)
	}
	// The charts: the pods of the namespaces shown (not the protected one) and the Warning timeline.
	if rep.Pods.Total != 2 || rep.Pods.CrashLoop != 2 || len(rep.WarningTimeline) != overview.Buckets {
		t.Errorf("pods %+v timeline %v", rep.Pods, rep.WarningTimeline)
	}
	if rep.Cluster == nil || rep.Cluster.Requests == nil || rep.Cluster.Allocatable == nil || rep.Cluster.Allocatable.CPU != 2000 {
		t.Errorf("requests: %+v", rep.Cluster)
	}
	// Forbidden jobs: a quiet note, without the API server's wording.
	if !strings.Contains(strings.Join(rep.Notes, "|"), "you may not list jobs") || strings.Contains(body, "cannot list resource") {
		t.Errorf("notes %q", rep.Notes)
	}
	api.mu.Lock()
	users, n := api.users, len(api.paths)
	api.mu.Unlock()
	if len(users) != 1 || !users["k9w:alice"] {
		t.Errorf("reads were made as %v", users)
	}
	// A second ask inside the window costs the API server nothing.
	if w2, _ := getOverview(t, e); w2.Code != 200 || len(api.paths) != n {
		t.Errorf("not shared: %d calls after, %d before", len(api.paths), n)
	}
	if w := e.do("POST", "/api/overview", "", true); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", w.Code)
	}
	e2 := newEnvFor(t, api.srv.URL, false, &writeAuth{noID: true})
	if w := e2.do("GET", "/api/overview", "", false); w.Code != 401 {
		t.Errorf("unauthenticated: %d", w.Code)
	}
}

// An account whose role covers one namespace sees that namespace only: the
// whole cluster is never listed for it and nothing of another namespace is in
// the answer, though this API server would list everything.
func TestOverviewNamespaceLimited(t *testing.T) {
	api := newOverviewAPI(t)
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	e := newEnvFor(t, api.srv.URL, false, &writeAuth{id: &id}, "--protected-namespaces=k9w")
	if _, err := e.s.clusters.SetAccess(context.Background(), "default", []clusters.AccessEntry{nsEntry("user", "alice", "viewer", "app", "k9w")}); err != nil {
		t.Fatal(err)
	}
	w, rep := getOverview(t, e)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	for _, leak := range []string{"other", "vault-0", `"k9w"`} {
		if strings.Contains(body, leak) {
			t.Errorf("%s leaked: %s", leak, body)
		}
	}
	if !rep.Limited || len(rep.Namespaces) != 1 || rep.Namespaces[0].Name != "app" || rep.Namespaces[0].Failing != 1 {
		t.Errorf("%s", body)
	}
	// The pods of app only, and no requests set against the whole cluster.
	if rep.Pods.Total != 1 || rep.Cluster == nil || rep.Cluster.Requests != nil {
		t.Errorf("pods %+v cluster %+v", rep.Pods, rep.Cluster)
	}
	if len(rep.Attention) != 2 || rep.Attention[0].Kind != "Node" && rep.Attention[1].Kind != "Node" {
		t.Errorf("the crash loop of app and the node: %+v", rep.Attention)
	}
	// The health is that of the nodes and the API server only: no pods counted across the cluster.
	if h := rep.Cluster.Health; h == nil || h.Failing != 0 || h.Sections["pods"] != "" || h.Sections["nodes"] != "crit" {
		t.Errorf("health %+v", h)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	for _, p := range api.paths {
		clusterWide := p == "/api/v1/pods" || p == "/api/v1/events" || p == "/api/v1/namespaces" || strings.HasPrefix(p, "/apis/apps/v1/deployments") || strings.HasPrefix(p, "/apis/batch/v1/jobs")
		if clusterWide || strings.Contains(p, "/namespaces/other/") || strings.Contains(p, "/namespaces/k9w/") {
			t.Errorf("read %s", p)
		}
	}
	if len(api.users) != 1 || !api.users["k9w:alice"] {
		t.Errorf("reads were made as %v", api.users)
	}
}
