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

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/diag"
	"github.com/QuanBlue/k9w/internal/kube"
)

type diagAPI struct {
	srv         *httptest.Server
	mu          sync.Mutex
	paths       []string
	users       map[string]bool
	nodesDenied bool
}

func (a *diagAPI) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.paths)
}

func newDiagAPI(t *testing.T) *diagAPI {
	a := &diagAPI{users: map[string]bool{}}
	created := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
	crash := `{"phase":"Running","containerStatuses":[{"name":"c","restartCount":4,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}`
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.paths = append(a.paths, r.URL.Path+"?"+r.URL.RawQuery)
		a.users[r.Header.Get("Impersonate-User")] = true
		denied := a.nodesDenied
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/readyz":
			_, _ = w.Write([]byte("[+]ping ok\nreadyz check passed\n"))
		case "/api/v1/nodes":
			if denied {
				w.WriteHeader(403)
				_, _ = w.Write([]byte(`{"kind":"Status","code":403,"reason":"Forbidden","message":"nodes is forbidden: User k9w:alice cannot list"}`))
				return
			}
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"False","reason":"KubeletNotReady"}]}}]}`))
		case "/api/v1/pods":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"crashy","namespace":"app","creationTimestamp":"` + created + `"},"status":` + crash + `},{"metadata":{"name":"vault-0","namespace":"k9w","creationTimestamp":"` + created + `"},"status":` + crash + `}]}`))
		case "/api/v1/namespaces/app/pods":
			_, _ = w.Write([]byte(`{"items":[{"metadata":{"name":"crashy","namespace":"app","creationTimestamp":"` + created + `"},"status":` + crash + `}]}`))
		case "/api/v1/events", "/api/v1/namespaces/app/events":
			_, _ = w.Write([]byte(`{"items":[]}`))
		case "/apis/metrics.k8s.io/v1beta1/nodes":
			w.WriteHeader(503)
			_, _ = w.Write([]byte(`{"kind":"Status","code":503}`))
		default:
			w.WriteHeader(404)
			_, _ = w.Write([]byte(`{"kind":"Status","code":404,"reason":"NotFound"}`))
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func diagEnv(t *testing.T, groups ...string) (*writeEnv, *diagAPI) {
	t.Helper()
	api := newDiagAPI(t)
	id := kube.Identity{Username: "alice", Groups: groups}
	e := newEnvFor(t, api.srv.URL, false, &writeAuth{id: &id}, "--protected-namespaces=k9w")
	return e, api
}

func getDiag(t *testing.T, e *writeEnv, target string) (*httptest.ResponseRecorder, diag.Report) {
	t.Helper()
	w := e.do("GET", target, "", false)
	var rep diag.Report
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
	}
	return w, rep
}

func TestDiagEndpoint(t *testing.T) {
	e, api := diagEnv(t, "k9w:viewer")
	w, rep := getDiag(t, e, "/api/diag")
	if w.Code != 200 || w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v %s", w.Code, w.Header(), w.Body)
	}
	if rep.Severity != diag.SevCrit || rep.Nodes.Counts["notReady"] != 1 || rep.Pods.Counts[diag.KindCrashLoop] != 1 {
		t.Errorf("%+v", rep)
	}
	// The protected namespace is not in a non-admin's report.
	if strings.Contains(w.Body.String(), "vault-0") || rep.Pods.Counts["total"] != 1 {
		t.Errorf("a protected namespace leaked: %s", w.Body)
	}
	// Everything was read as the user.
	api.mu.Lock()
	users := api.users
	api.mu.Unlock()
	if len(users) != 1 || !users["k9w:alice"] {
		t.Errorf("reads were made as %v", users)
	}
	// A second ask inside the window costs the API server nothing.
	n := api.count()
	if w2, _ := getDiag(t, e, "/api/diag"); w2.Code != 200 || api.count() != n {
		t.Errorf("not shared: %d calls after, %d before", api.count(), n)
	}
}

func TestDiagScopedAndAdmin(t *testing.T) {
	e, api := diagEnv(t, "k9w:viewer")
	if _, rep := getDiag(t, e, "/api/diag?ns=app"); rep.Namespace != "app" || rep.Pods.Counts["total"] != 1 {
		t.Errorf("%+v", rep)
	}
	found := false
	for _, p := range api.paths {
		found = found || strings.HasPrefix(p, "/api/v1/namespaces/app/events?fieldSelector=type%3DWarning")
	}
	if !found {
		t.Errorf("events are read with a field selector, in the namespace: %v", api.paths)
	}
	// An administrator sees the protected namespace.
	ea, _ := diagEnv(t, "k9w:admin")
	if w, rep := getDiag(t, ea, "/api/diag"); !strings.Contains(w.Body.String(), "vault-0") || rep.Pods.Counts["total"] != 2 {
		t.Errorf("admin: %s", w.Body)
	}
}

// A report is not shared between identities with the same key but another
// protect decision: a user who lost k9w:admin but keeps an all-namespaces
// admin entry in the access table is impersonated with the same groups.
func TestDiagReportNotSharedAcrossProtectDecisions(t *testing.T) {
	api := newDiagAPI(t)
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:admin"}}
	e := newEnvFor(t, api.srv.URL, false, &writeAuth{id: &id}, "--protected-namespaces=k9w")
	table := []clusters.AccessEntry{{Subject: "user", Name: "alice", Role: "admin", Namespaces: []string{}}}
	if _, err := e.s.clusters.SetAccess(context.Background(), "default", table); err != nil {
		t.Fatal(err)
	}
	if w, _ := getDiag(t, e, "/api/diag"); !strings.Contains(w.Body.String(), "vault-0") {
		t.Fatalf("admin: %s", w.Body)
	}
	id = kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	if w, rep := getDiag(t, e, "/api/diag"); strings.Contains(w.Body.String(), "vault-0") || rep.Pods.Counts["total"] != 1 {
		t.Errorf("a protected namespace leaked from the admin's report: %s", w.Body)
	}
}

func TestDiagProtectedAndInvalidScope(t *testing.T) {
	e, api := diagEnv(t, "k9w:viewer")
	w, _ := getDiag(t, e, "/api/diag?ns=k9w")
	if w.Code != 403 || errorCode(t, w) != "namespace_protected" || api.count() != 0 {
		t.Fatalf("%d %s, %d reads", w.Code, w.Body, api.count())
	}
	found := false
	for _, ev := range e.rec.Events() {
		found = found || ev.Action == audit.ProtectedNamespaceDenied
	}
	if !found {
		t.Error("the refusal is not audited")
	}
	for _, ns := range []string{"Bad_NS", "a/b", strings.Repeat("a", 64)} {
		if w, _ := getDiag(t, e, "/api/diag?ns="+ns); w.Code != 400 {
			t.Errorf("ns %q: %d", ns, w.Code)
		}
	}
	if w := e.do("POST", "/api/diag", "", true); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("POST: %d", w.Code)
	}
}

func TestDiagNoAccessAndUnauthenticated(t *testing.T) {
	e, api := diagEnv(t, "k9w:viewer")
	api.nodesDenied = true
	w, rep := getDiag(t, e, "/api/diag")
	if w.Code != 200 || rep.Nodes.Status != diag.StatusNoAccess || rep.Pods.Status != diag.StatusOK {
		t.Fatalf("%d %+v", w.Code, rep.Nodes)
	}
	if strings.Contains(w.Body.String(), "cannot list") {
		t.Errorf("the API server's message leaked: %s", w.Body)
	}
	e2 := newEnvFor(t, api.srv.URL, false, &writeAuth{noID: true})
	if w := e2.do("GET", "/api/diag", "", false); w.Code != 401 {
		t.Errorf("unauthenticated: %d", w.Code)
	}
}
