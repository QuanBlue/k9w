package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/diag"
	"github.com/QuanBlue/k9w/internal/kube"
)

// c4SrvStatus answers like the API server refuses a request.
func c4SrvStatus(w http.ResponseWriter, code int, reason, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "code": code, "reason": reason, "message": msg})
}

// c4SrvAPI is a fake API server. h sees every request first and answers true
// when it served it; discovery then lists the common resources, and anything
// else is a 500 Status.
func c4SrvAPI(t *testing.T, h func(w http.ResponseWriter, r *http.Request) bool) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if h != nil && h(w, r) {
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[
				{"resource":"pods","responseKind":{"kind":"Pod"},"scope":"Namespaced","verbs":["list","delete"]},
				{"resource":"services","responseKind":{"kind":"Service"},"scope":"Namespaced","verbs":["list"]},
				{"resource":"configmaps","responseKind":{"kind":"ConfigMap"},"scope":"Namespaced","verbs":["list","patch"]},
				{"resource":"secrets","responseKind":{"kind":"Secret"},"scope":"Namespaced","verbs":["list","patch"]},
				{"resource":"persistentvolumes","responseKind":{"kind":"PersistentVolume"},"scope":"Cluster","verbs":["list"]},
				{"resource":"nodes","responseKind":{"kind":"Node"},"scope":"Cluster","verbs":["list"]}]}]}]}`)
		case "/apis":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{"name":"apps"},"versions":[{"version":"v1","resources":[
				{"resource":"deployments","responseKind":{"kind":"Deployment"},"scope":"Namespaced","verbs":["list"],"subresources":[{"subresource":"scale"},{"subresource":"status"}]},
				{"resource":"statefulsets","responseKind":{"kind":"StatefulSet"},"scope":"Namespaced","verbs":["list"]},
				{"resource":"daemonsets","responseKind":{"kind":"DaemonSet"},"scope":"Namespaced","verbs":["list"]}]}]},
				{"metadata":{"name":"batch"},"versions":[{"version":"v1","resources":[
				{"resource":"cronjobs","responseKind":{"kind":"CronJob"},"scope":"Namespaced","verbs":["list"]},
				{"resource":"jobs","responseKind":{"kind":"Job"},"scope":"Namespaced","verbs":["list"]}]}]}]}`)
		default:
			c4SrvStatus(w, 500, "InternalError", "the fake API server fails every other request")
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

// c4SrvEnv is a local-mode server (writes on) against a fake API server whose
// answers h decides; id nil is alice, k9w:editor.
func c4SrvEnv(t *testing.T, h func(w http.ResponseWriter, r *http.Request) bool, id *kube.Identity, change func(*Options), flags ...string) *writeEnv {
	t.Helper()
	return newEnvWith(t, c4SrvAPI(t, h).URL, false, &writeAuth{stepUp: true, id: id}, change, append([]string{"--read-only=false"}, flags...)...)
}

// c4SrvWhen answers a request whose "METHOD path" is key with the status.
func c4SrvWhen(answers map[string]func(w http.ResponseWriter, r *http.Request)) func(w http.ResponseWriter, r *http.Request) bool {
	return func(w http.ResponseWriter, r *http.Request) bool {
		for _, key := range []string{r.Method + " " + r.URL.Path, r.URL.Path} {
			if f, ok := answers[key]; ok {
				f(w, r)
				return true
			}
		}
		return false
	}
}

// A name that is not a valid username (it has a colon) gets no client from the
// factory, whatever the access table says: every API answers 403 and a write
// is audited as denied.
func TestC4Srv_NoClientForIdentity(t *testing.T) {
	bad := &kube.Identity{Username: "bad:name", Groups: []string{"k9w:editor"}}
	e := c4SrvEnv(t, nil, bad, nil)
	for _, tt := range []struct{ method, target, body string }{
		{"GET", "/api/namespaces", ""},
		{"GET", "/api/resources", ""},
		{"GET", "/api/object/_/v1/pods/default/x", ""},
		{"GET", "/api/describe/_/v1/pods/default/x", ""},
		{"GET", "/api/xray/_/v1/pods/default", ""},
		{"GET", "/api/diag", ""},
		{"GET", "/api/overview", ""},
		{"GET", "/api/helm/default/web/history", ""},
		{"GET", "/api/helm/default/web/manifest", ""},
		{"GET", "/api/helm/default/web/notes", ""},
		{"GET", "/api/cani?namespace=default", ""},
		{"GET", "/api/cani?namespace=default&verb=get&resource=pods", ""},
		{"GET", "/api/rollout/apps/v1/deployments/default/web", ""},
		{"DELETE", "/api/object/_/v1/pods/default/x", ""},
		{"POST", "/api/cordon/_/v1/nodes/_/n1", ""},
	} {
		w := e.do(tt.method, tt.target, tt.body, true)
		if w.Code != 403 || errorCode(t, w) != "forbidden" {
			t.Errorf("%s %s: %d %s", tt.method, tt.target, w.Code, w.Body)
		}
	}
	if evs := e.rec.Events(); len(evs) != 2 || evs[0].Outcome != audit.Denied || evs[1].Outcome != audit.Denied {
		t.Errorf("audit %+v", evs)
	}
	if !strings.Contains(e.logs.String(), "no client for identity") {
		t.Errorf("log %s", e.logs)
	}
}

func TestC4Srv_ReadFailuresOfTheCluster(t *testing.T) {
	// Discovery fails: nothing that needs a scope or the resource list can be answered.
	e := c4SrvEnv(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api" || r.URL.Path == "/apis" {
			c4SrvStatus(w, 503, "ServiceUnavailable", "discovery is down")
			return true
		}
		return false
	}, nil, nil)
	for _, target := range []string{"/api/object/_/v1/pods/default/x", "/api/describe/_/v1/pods/default/x", "/api/resources"} {
		if w := e.do("GET", target, "", false); w.Code != 503 || errorCode(t, w) != "service_unavailable" {
			t.Errorf("%s: %d %s", target, w.Code, w.Body)
		}
	}
	// The object of a describe is not there.
	e = c4SrvEnv(t, c4SrvWhen(map[string]func(http.ResponseWriter, *http.Request){
		"/api/v1/namespaces/default/pods/x": func(w http.ResponseWriter, _ *http.Request) { c4SrvStatus(w, 404, "NotFound", `pods "x" not found`) },
	}), nil, nil)
	if w := e.do("GET", "/api/describe/_/v1/pods/default/x", "", false); w.Code != 404 || errorCode(t, w) != "not_found" {
		t.Errorf("describe: %d %s", w.Code, w.Body)
	}
	// No namespace at all: an empty list, not null.
	e = c4SrvEnv(t, c4SrvWhen(map[string]func(http.ResponseWriter, *http.Request){
		"/api/v1/namespaces": func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"metadata":{},"items":[]}`) },
	}), nil, nil)
	if w := e.do("GET", "/api/namespaces", "", false); w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"namespaces":[]}` {
		t.Errorf("namespaces: %d %s", w.Code, w.Body)
	}
}

func TestC4Srv_PersistentVolumeOfAProtectedNamespace(t *testing.T) {
	pv := func(claimNS string) func(http.ResponseWriter, *http.Request) {
		return func(w http.ResponseWriter, r *http.Request) {
			io.WriteString(w, `{"apiVersion":"v1","kind":"PersistentVolume","metadata":{"name":"`+r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]+`"},"spec":{"claimRef":{"namespace":"`+claimNS+`","name":"data"}}}`)
		}
	}
	e := c4SrvEnv(t, c4SrvWhen(map[string]func(http.ResponseWriter, *http.Request){
		"/api/v1/persistentvolumes/pv1":  pv("k9w"),
		"/api/v1/persistentvolumes/pv2":  pv("apps"),
		"/api/v1/persistentvolumes/gone": func(w http.ResponseWriter, _ *http.Request) { c4SrvStatus(w, 404, "NotFound", "gone") },
	}), nil, nil, "--protected-namespaces=k9w")
	for _, target := range []string{"/api/describe/_/v1/persistentvolumes/_/pv1", "/api/object/_/v1/persistentvolumes/_/pv1"} {
		w := e.do("GET", target, "", false)
		if w.Code != 404 || errorCode(t, w) != "not_found" || strings.Contains(w.Body.String(), "k9w") {
			t.Errorf("%s: %d %s", target, w.Code, w.Body)
		}
	}
	if w := e.do("GET", "/api/describe/_/v1/persistentvolumes/_/gone", "", false); w.Code != 404 {
		t.Errorf("gone: %d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/api/object/_/v1/persistentvolumes/_/pv2", "", false); w.Code != 200 {
		t.Errorf("a volume of another namespace: %d %s", w.Code, w.Body)
	}
	hidden := 0
	for _, ev := range e.rec.Events() {
		if ev.Action == audit.ProtectedNamespaceDenied && ev.Name == "pv1" {
			hidden++
		}
	}
	if hidden != 2 {
		t.Errorf("%d audit lines for the hidden volume: %+v", hidden, e.rec.Events())
	}
}

func TestC4Srv_YAMLRenderingFails(t *testing.T) {
	old := toYAML
	t.Cleanup(func() { toYAML = old })
	toYAML = func(kube.Object) (string, error) { return "", errors.New("cannot marshal") }
	e := c4SrvEnv(t, c4SrvWhen(map[string]func(http.ResponseWriter, *http.Request){
		"/api/v1/namespaces/default/pods/p": func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"p","namespace":"default"}}`)
		},
	}), nil, nil)
	w := e.do("GET", "/api/object/_/v1/pods/default/p?format=yaml", "", false)
	if w.Code != 500 || errorCode(t, w) != "internal" || !strings.Contains(w.Body.String(), "cannot render YAML") || strings.Contains(w.Body.String(), "cannot marshal") {
		t.Errorf("object: %d %s", w.Code, w.Body)
	}
	if !strings.Contains(e.logs.String(), "yaml encoding failed") {
		t.Errorf("log %s", e.logs)
	}
	// The same refusal from the writers' answer.
	err := e.s.writeObject(httptest.NewRecorder(), "yaml", kube.Object{"a": 1}, false)
	var rf *refusal
	if !errors.As(err, &rf) || rf.status != 500 || rf.code != "internal" {
		t.Errorf("writeObject: %v", err)
	}
}

func TestC4Srv_SmallHelpers(t *testing.T) {
	if got := snake(""); got != "error" {
		t.Errorf("snake: %q", got)
	}
	if got := snake("TooManyRequests"); got != "too_many_requests" {
		t.Errorf("snake: %q", got)
	}
	if got := updated(time.Time{}); got != "" {
		t.Errorf("updated: %q", got)
	}
	h := healthOf(&diag.Report{
		Severity:  "warning",
		Nodes:     diag.Section{Status: diag.StatusOK, Severity: "ok"},
		Pods:      diag.Section{Status: diag.StatusOK, Severity: "warning", Counts: map[string]int{"failing": 3}},
		APIServer: diag.Section{Status: diag.StatusSkipped},
		Events:    diag.Section{Status: diag.StatusError},
	})
	want := map[string]string{"nodes": "ok", "pods": "warning", "events": "error"}
	if len(h.Sections) != len(want) || h.Failing != 3 || h.Severity != "warning" {
		t.Fatalf("health %+v", h)
	}
	for k, v := range want {
		if h.Sections[k] != v {
			t.Errorf("section %s: %q, want %q", k, h.Sections[k], v)
		}
	}
}

// ---- /api/me ----

// c4SrvTimed is an authenticator whose sessions end.
type c4SrvTimed struct {
	*fakeAuth
	ok        bool
	exp, idle time.Time
}

func (a *c4SrvTimed) SessionTimes(*http.Request) (time.Time, time.Time, bool) {
	return a.exp, a.idle, a.ok
}

func TestC4Srv_MeShowsTheEndOfTheSession(t *testing.T) {
	exp := time.Date(2026, 12, 7, 10, 0, 0, 0, time.UTC)
	idle := time.Date(2026, 12, 6, 10, 30, 0, 0, time.UTC)
	for _, tt := range []struct {
		name  string
		deny  bool
		ok    bool
		wants []string
	}{
		{"granted, with times", false, true, []string{`"expiresAt":"2026-12-07T10:00:00Z"`, `"idleExpiresAt":"2026-12-06T10:30:00Z"`}},
		{"granted, no times", false, false, nil},
		{"denied, with times", true, true, []string{`"noAccess":true`, `"expiresAt":"2026-12-07T10:00:00Z"`, `"idleExpiresAt":"2026-12-06T10:30:00Z"`, `"groups":[]`}},
		{"denied, no times", true, false, []string{`"noAccess":true`, `"expiresAt":""`}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			// An account without groups: the table gives it nothing once the default is replaced.
			e := newScopeEnv(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}})
			if tt.deny {
				e.auth.id.Groups = nil
				if _, err := e.reg.SetAccess(context.Background(), "default", []clusters.AccessEntry{nsEntry("user", "bob", "viewer")}); err != nil {
					t.Fatal(err)
				}
			}
			e.s.auth = &c4SrvTimed{fakeAuth: e.auth, ok: tt.ok, exp: exp, idle: idle}
			w := e.get("/api/me")
			if w.Code != 200 {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			for _, want := range tt.wants {
				if !strings.Contains(w.Body.String(), want) {
					t.Errorf("%s lacks %s", w.Body, want)
				}
			}
			if !tt.ok && tt.deny == false && strings.Contains(w.Body.String(), "expiresAt") {
				t.Errorf("times without a session end: %s", w.Body)
			}
		})
	}
}

func TestC4Srv_MeDeniedInDevMode(t *testing.T) {
	s := newTestServer(t, nil, fakeAPI(t).URL)
	w := httptest.NewRecorder()
	s.handleMeDenied(w, httptest.NewRequest("GET", "/api/me", nil), kube.Identity{Username: "dev"})
	var got struct {
		Mode   string
		Groups []string
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got.Mode != "dev" || got.Groups == nil {
		t.Fatalf("%v %s", err, w.Body)
	}
}

// ---- diag and overview ----

func TestC4Srv_DiagScopesAndAdminWarnings(t *testing.T) {
	api := newDiagAPI(t)
	id := kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}
	e := newEnvWith(t, api.srv.URL, false, &writeAuth{id: &id}, func(o *Options) {
		o.AdminWarnings = func() []diag.Finding { return []diag.Finding{{Message: "the scheduled backup failed"}} }
	})
	// "_all" and "_" are the whole cluster.
	for _, ns := range []string{"_all", "_"} {
		w, rep := getDiag(t, e, "/api/diag?ns="+ns)
		if w.Code != 200 {
			t.Fatalf("%s: %d %s", ns, w.Code, w.Body)
		}
		if !strings.Contains(w.Body.String(), "the scheduled backup failed") {
			t.Errorf("%s: no k9w warning for a super-admin: %s", ns, w.Body)
		}
		_ = rep
	}
	// Somebody else does not see them.
	other := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	e = newEnvWith(t, api.srv.URL, false, &writeAuth{id: &other}, func(o *Options) {
		o.AdminWarnings = func() []diag.Finding { return []diag.Finding{{Message: "the scheduled backup failed"}} }
	})
	if w := e.do("GET", "/api/diag", "", false); w.Code != 200 || strings.Contains(w.Body.String(), "scheduled backup") {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

// blockedAPI never answers until released: a report is still being computed when
// the caller gives up.
func c4SrvBlocked(t *testing.T) *httptest.Server {
	t.Helper()
	release := make(chan struct{})
	srv := c4SrvAPI(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api" || r.URL.Path == "/apis" {
			return false
		}
		<-release
		return false
	})
	t.Cleanup(func() { close(release) })
	return srv
}

func TestC4Srv_ReportsNotReadyWhenTheCallerLeaves(t *testing.T) {
	srv := c4SrvBlocked(t)
	e := newEnvFor(t, srv.URL, false, &writeAuth{stepUp: true})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	for _, tt := range []struct{ target, msg string }{
		{"/api/diag", "the diagnostic is not ready"},
		{"/api/overview", "the overview is not ready"},
	} {
		w := e.doCtx(ctx, "GET", tt.target, "")
		if w.Code != http.StatusGatewayTimeout || errorCode(t, w) != "timeout" || !strings.Contains(w.Body.String(), tt.msg) {
			t.Errorf("%s: %d %s", tt.target, w.Code, w.Body)
		}
	}
}

func TestC4Srv_OverviewNamespacesNeverNull(t *testing.T) {
	e := protectedEnv(t, "k9w:editor")
	// An account whose only namespace is protected from it sees none.
	r := httptest.NewRequest("GET", "/api/overview", nil)
	r = r.WithContext(context.WithValue(r.Context(), scopeKey{}, scope{grant: clusters.Grant{Namespaces: []string{"k9w"}}}))
	got := e.s.overviewNamespaces(r, kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}})
	if got == nil || len(got) != 0 {
		t.Fatalf("%#v", got)
	}
}
