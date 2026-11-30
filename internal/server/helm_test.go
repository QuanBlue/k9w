package server

import (
	"bytes"
	"compress/gzip"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
)

// Fake values: they must never show up in a log line, an audit line or a masked view.
const (
	helmSecretMarker = "helm-manifest-secret-marker"
	helmValuesMarker = "helm-values-marker-pw"
)

const helmManifest = `---
# Source: web/templates/secret.yaml
apiVersion: v1
kind: Secret
metadata: {name: db}
stringData: {password: ` + helmSecretMarker + `}
---
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg}
data: {a: "1"}
`

// helmAPI is a fake API server holding release Secrets. A request that
// changes anything on a path containing "locked" is refused with 403.
type helmAPI struct {
	srv     *httptest.Server
	mu      sync.Mutex
	secrets map[string]map[string]any
	calls   []string
}

func (a *helmAPI) writes() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, c := range a.calls {
		if !strings.HasPrefix(c, "GET ") {
			out = append(out, c)
		}
	}
	return out
}

func helmRelease(ns, name string, ver int, status string) map[string]any {
	return helmReleaseWith(ns, name, ver, status, helmManifest)
}

// helmReleaseWith is a release revision Secret holding the given manifest.
func helmReleaseWith(ns, name string, ver int, status, manifest string) map[string]any {
	j, _ := json.Marshal(map[string]any{
		"name": name, "namespace": ns, "version": ver, "manifest": manifest,
		"config": map[string]any{"password": helmValuesMarker},
		"chart": map[string]any{
			"metadata": map[string]any{"name": "web", "version": "1.0.0", "appVersion": "2.0"},
			"values":   map[string]any{"replicas": 2, "password": "changeme"},
		},
		"info": map[string]any{"first_deployed": "2026-11-01T10:00:00Z", "last_deployed": "2026-11-02T10:00:00Z", "status": status, "description": "Install complete", "notes": "visit http://web.example\nlogin: admin / " + helmValuesMarker + " (default changeme)"},
	})
	var buf bytes.Buffer
	zw := gzip.NewWriter(&buf)
	_, _ = zw.Write(j)
	_ = zw.Close()
	inner := base64.StdEncoding.EncodeToString(buf.Bytes())
	return map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": "helm.sh/release.v1",
		"metadata": map[string]any{
			"name": "sh.helm.release.v1." + name + ".v" + string(rune('0'+ver)), "namespace": ns, "resourceVersion": "5",
			"labels": map[string]any{"name": name, "owner": "helm", "status": status, "version": string(rune('0' + ver))},
		},
		"data": map[string]any{"release": base64.StdEncoding.EncodeToString([]byte(inner))},
	}
}

var reHelmSecretPath = regexp.MustCompile(`^/api/v1(?:/namespaces/([^/]+))?/secrets(?:/([^/]+))?$`)

func newHelmAPI(t *testing.T) *helmAPI {
	a := &helmAPI{secrets: map[string]map[string]any{}}
	for _, name := range []string{"web", "locked"} {
		for ver, st := range map[int]string{1: "superseded", 2: "deployed"} {
			o := helmRelease("default", name, ver, st)
			a.secrets["default/"+o["metadata"].(map[string]any)["name"].(string)] = o
		}
	}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fail := func(code int, reason, msg string) {
			w.WriteHeader(code)
			_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "code": code, "reason": reason, "message": msg})
		}
		switch r.URL.Path {
		case "/api":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[
				{"resource":"configmaps","responseKind":{"kind":"ConfigMap"},"scope":"Namespaced","verbs":["list"]},
				{"resource":"namespaces","responseKind":{"kind":"Namespace"},"scope":"Cluster","verbs":["list"]},
				{"resource":"secrets","responseKind":{"kind":"Secret"},"scope":"Namespaced","verbs":["list"]}]}]}]}`)
			return
		case "/apis":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{"name":"rbac.authorization.k8s.io"},"versions":[{"version":"v1","resources":[
				{"resource":"roles","responseKind":{"kind":"Role"},"scope":"Namespaced","verbs":["list"]},
				{"resource":"clusterrolebindings","responseKind":{"kind":"ClusterRoleBinding"},"scope":"Cluster","verbs":["list"]}]}]}]}`)
			return
		}
		body, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		a.calls = append(a.calls, r.Method+" "+r.URL.Path)
		a.mu.Unlock()
		if r.Method != http.MethodGet && strings.Contains(r.URL.Path, "locked") {
			fail(403, "Forbidden", `secrets "locked" is forbidden: User "k9w:alice" cannot update resource`)
			return
		}
		if strings.Contains(r.URL.Path, "/nolist/") {
			fail(403, "Forbidden", `secrets is forbidden: User "k9w:alice" cannot list resource "secrets"`)
			return
		}
		m := reHelmSecretPath.FindStringSubmatch(r.URL.Path)
		if m == nil {
			if r.Method == http.MethodGet {
				fail(404, "NotFound", "not found")
				return
			}
			io.WriteString(w, `{}`)
			return
		}
		ns, name := m[1], m[2]
		a.mu.Lock()
		defer a.mu.Unlock()
		switch {
		case name == "" && r.Method == http.MethodGet:
			sel := r.URL.Query().Get("labelSelector")
			var items []any
			keys := make([]string, 0, len(a.secrets))
			for k := range a.secrets {
				keys = append(keys, k)
			}
			slices.Sort(keys)
			for _, k := range keys {
				md := a.secrets[k]["metadata"].(map[string]any)
				ok := ns == "" || md["namespace"] == ns
				for _, kv := range strings.Split(sel, ",") {
					k2, v, _ := strings.Cut(kv, "=")
					ok = ok && md["labels"].(map[string]any)[k2] == v
				}
				if !ok {
					continue
				}
				if strings.Contains(r.Header.Get("Accept"), "PartialObjectMetadataList") {
					items = append(items, map[string]any{"metadata": md})
				} else {
					items = append(items, a.secrets[k])
				}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"resourceVersion": "9"}, "items": items})
		case name == "" && r.Method == http.MethodPost:
			var o map[string]any
			_ = json.Unmarshal(body, &o)
			a.secrets[ns+"/"+o["metadata"].(map[string]any)["name"].(string)] = o
			w.WriteHeader(201)
			_ = json.NewEncoder(w).Encode(o)
		case r.Method == http.MethodGet:
			o := a.secrets[ns+"/"+name]
			if o == nil {
				fail(404, "NotFound", "secrets not found")
				return
			}
			_ = json.NewEncoder(w).Encode(o)
		case r.Method == http.MethodPut:
			var o map[string]any
			_ = json.Unmarshal(body, &o)
			a.secrets[ns+"/"+name] = o
			_ = json.NewEncoder(w).Encode(o)
		case r.Method == http.MethodDelete:
			delete(a.secrets, ns+"/"+name)
			io.WriteString(w, `{}`)
		default:
			io.WriteString(w, `{}`)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func newHelmEnv(t *testing.T, dev bool, wa *writeAuth, flags ...string) (*writeEnv, *helmAPI) {
	t.Helper()
	api := newHelmAPI(t)
	return newEnvFor(t, api.srv.URL, dev, wa, flags...), api
}

func auditLines(e *writeEnv) []string {
	var lines []string
	for _, ev := range e.rec.Events() {
		lines = append(lines, strings.Join([]string{ev.Action.String(), ev.Outcome.String(), ev.Resource, ev.Namespace, ev.Name}, " "))
	}
	return lines
}

// noLeak checks that neither the audit lines nor the server log hold a marker.
func noLeak(t *testing.T, e *writeEnv, markers ...string) {
	t.Helper()
	var buf bytes.Buffer
	l := audit.New(&buf)
	for _, ev := range e.rec.Events() {
		l.Record(ev)
	}
	for _, out := range []string{buf.String(), e.logs.String()} {
		for _, bad := range markers {
			if strings.Contains(out, bad) {
				t.Fatalf("log contains %q: %s", bad, out)
			}
		}
	}
}

func TestHelmReadEndpoints(t *testing.T) {
	e, _ := newHelmEnv(t, false, &writeAuth{})
	const base = "/api/helm/default/web"

	w := e.do("GET", base+"/history", "", false)
	var hist struct {
		Revisions []struct {
			Revision    int    `json:"revision"`
			Updated     string `json:"updated"`
			Status      string `json:"status"`
			Chart       string `json:"chart"`
			AppVersion  string `json:"appVersion"`
			Description string `json:"description"`
		} `json:"revisions"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &hist); err != nil || w.Code != 200 || len(hist.Revisions) != 2 {
		t.Fatalf("history %d %s", w.Code, w.Body)
	}
	if r := hist.Revisions[1]; r.Revision != 2 || r.Status != "deployed" || r.Chart != "web-1.0.0" || r.AppVersion != "2.0" || r.Description != "Install complete" || r.Updated != "2026-11-02T10:00:00Z" {
		t.Errorf("revision %+v", r)
	}
	if strings.Contains(w.Body.String(), helmValuesMarker) {
		t.Errorf("history carries values: %s", w.Body)
	}

	w = e.do("GET", base+"/manifest", "", false)
	if w.Code != 200 || strings.Contains(w.Body.String(), helmSecretMarker) || !strings.Contains(w.Body.String(), `"masked":true`) ||
		!strings.Contains(w.Body.String(), "********") || !strings.Contains(w.Body.String(), "name: cfg") || !strings.Contains(w.Body.String(), "# Source: web/templates/secret.yaml") {
		t.Fatalf("manifest %d %s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q", w.Header().Get("Cache-Control"))
	}

	w = e.do("GET", base+"/notes?revision=2", "", false)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "visit http://web.example") || strings.Contains(w.Body.String(), helmValuesMarker) ||
		!strings.Contains(w.Body.String(), "login: admin / ********") {
		t.Fatalf("notes %d %s", w.Code, w.Body)
	}

	// Neither the Secret payload nor the values come out of the read endpoints.
	for _, p := range []string{"/history", "/manifest", "/notes"} {
		if b := e.do("GET", base+p, "", false).Body.String(); strings.Contains(b, helmValuesMarker) || strings.Contains(b, "release.v1") {
			t.Errorf("%s leaks: %s", p, b)
		}
	}

	for _, tt := range []struct {
		method, path string
		status       int
		code         string
	}{
		{"GET", "/api/helm/default/missing/history", 404, "not_found"},
		{"GET", "/api/helm/default/web/manifest?revision=9", 404, "not_found"},
		{"GET", "/api/helm/default/web/notes?revision=0", 400, "bad_request"},
		{"GET", "/api/helm/default/web/notes?revision=x", 400, "bad_request"},
		{"GET", "/api/helm/default/Bad_Name/history", 400, "bad_request"},
		{"GET", "/api/helm/_all/web/history", 400, "bad_request"},
		{"GET", "/api/helm/nolist/web/history", 403, "forbidden"},
		{"POST", "/api/helm/default/web/history", 405, "method_not_allowed"},
		{"GET", "/api/helm/default/web/rollback", 405, "method_not_allowed"},
		{"GET", "/api/helm/default/web", 405, "method_not_allowed"},
	} {
		w := e.do(tt.method, tt.path, "", true)
		if w.Code != tt.status || errorCode(t, w) != tt.code {
			t.Errorf("%s %s: %d %s, want %d %s", tt.method, tt.path, w.Code, w.Body, tt.status, tt.code)
		}
	}
	if w := e.do("GET", "/api/helm/nolist/web/history", "", false); !strings.Contains(w.Body.String(), "cannot list resource") {
		t.Errorf("RBAC message lost: %s", w.Body)
	}

	// Reads are not audited; they need a session.
	if l := auditLines(e); len(l) != 0 {
		t.Errorf("audit %q", l)
	}
	e2, _ := newHelmEnv(t, false, &writeAuth{noID: true})
	if w := e2.do("GET", base+"/history", "", false); w.Code != 401 {
		t.Errorf("unauthenticated: %d", w.Code)
	}
	noLeak(t, e, helmSecretMarker, helmValuesMarker)
}

func TestHelmValuesGates(t *testing.T) {
	const path = "/api/helm/default/web/values"
	all := []string{"--feature-secret-reveal"}
	tests := []struct {
		name   string
		dev    bool
		auth   writeAuth
		flags  []string
		path   string
		status int
		code   string
		audit  string
		check  func(t *testing.T, w *httptest.ResponseRecorder)
	}{
		{name: "flag off", auth: writeAuth{stepUp: true}, path: path, status: 403, code: "feature_disabled", audit: "feature_denied denied helm.k9w.io/v1/helm/values default web"},
		{name: "flag off even with write on", auth: writeAuth{stepUp: true}, flags: []string{"--read-only=false"}, path: path, status: 403, code: "feature_disabled", audit: "feature_denied denied helm.k9w.io/v1/helm/values default web"},
		{name: "flag off in dev mode", dev: true, path: path, status: 403, code: "feature_disabled", audit: "feature_denied denied helm.k9w.io/v1/helm/values default web"},
		{name: "no step-up", flags: all, path: path, status: 401, code: "stepup_required", audit: "helm_values denied helm.k9w.io/v1/helm default web"},
		{name: "unauthenticated", auth: writeAuth{noID: true}, flags: all, path: path, status: 401, code: "unauthenticated", audit: "helm_values denied helm.k9w.io/v1/helm default web"},
		{name: "user-supplied values", auth: writeAuth{stepUp: true}, flags: all, path: path, status: 200, audit: "helm_values success helm.k9w.io/v1/helm default web",
			check: func(t *testing.T, w *httptest.ResponseRecorder) {
				var r struct {
					YAML     string `json:"yaml"`
					Revision int    `json:"revision"`
				}
				_ = json.Unmarshal(w.Body.Bytes(), &r)
				if r.YAML != "password: "+helmValuesMarker+"\n" || r.Revision != 2 {
					t.Fatalf("values %s", w.Body)
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("Cache-Control %q", w.Header().Get("Cache-Control"))
				}
			}},
		{name: "all values", auth: writeAuth{stepUp: true}, flags: all, path: path + "?all=true&revision=1", status: 200, audit: "helm_values success helm.k9w.io/v1/helm default web",
			check: func(t *testing.T, w *httptest.ResponseRecorder) {
				if !strings.Contains(w.Body.String(), `password: `+helmValuesMarker+`\nreplicas: 2\n`) || !strings.Contains(w.Body.String(), `"revision":1`) {
					t.Fatalf("all values %s", w.Body)
				}
			}},
		{name: "dev mode needs no step-up", dev: true, flags: all, path: path, status: 200, audit: "helm_values success helm.k9w.io/v1/helm default web"},
		{name: "bad all", auth: writeAuth{stepUp: true}, flags: all, path: path + "?all=maybe", status: 400, code: "bad_request", audit: "helm_values failure helm.k9w.io/v1/helm default web"},
		{name: "bad revision", auth: writeAuth{stepUp: true}, flags: all, path: path + "?revision=0", status: 400, code: "bad_request", audit: "helm_values failure helm.k9w.io/v1/helm default web"},
		{name: "unknown revision", auth: writeAuth{stepUp: true}, flags: all, path: path + "?revision=9", status: 404, code: "not_found", audit: "helm_values failure helm.k9w.io/v1/helm default web"},
		{name: "unknown release", auth: writeAuth{stepUp: true}, flags: all, path: "/api/helm/default/nope/values", status: 404, code: "not_found", audit: "helm_values failure helm.k9w.io/v1/helm default nope"},
		{name: "RBAC 403", auth: writeAuth{stepUp: true}, flags: all, path: "/api/helm/nolist/web/values", status: 403, code: "forbidden", audit: "helm_values denied helm.k9w.io/v1/helm nolist web"},
		{name: "invalid name", auth: writeAuth{stepUp: true}, flags: all, path: "/api/helm/default/Bad_Name/values", status: 400, code: "bad_request", audit: "helm_values failure   "},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wa := tt.auth
			e, _ := newHelmEnv(t, tt.dev, &wa, tt.flags...)
			w := e.do("GET", tt.path, "", false)
			if w.Code != tt.status || (tt.code != "" && errorCode(t, w) != tt.code) {
				t.Fatalf("got %d %s, want %d %s", w.Code, w.Body, tt.status, tt.code)
			}
			if got := auditLines(e); !slices.Equal(got, []string{tt.audit}) {
				t.Fatalf("audit %q, want %q", got, tt.audit)
			}
			// The audit line names the release only: the values are in no log.
			noLeak(t, e, helmValuesMarker, helmSecretMarker, "changeme")
			if tt.check != nil {
				tt.check(t, w)
			}
		})
	}
}

func TestHelmWriteGates(t *testing.T) {
	rw := []string{"--read-only=false"}
	const (
		roll = "/api/helm/default/web/rollback"
		del  = "/api/helm/default/web"
	)
	cmPath := "DELETE /api/v1/namespaces/default/configmaps/cfg"
	tests := []struct {
		name       string
		dev        bool
		auth       writeAuth
		flags      []string
		method     string
		path, body string
		noCSRF     bool
		status     int
		code       string
		// writes are the API calls that change something.
		writes []string
		audit  string
	}{
		{name: "rollback: csrf missing", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: roll, body: `{"revision":1}`, noCSRF: true,
			status: 403, code: "csrf_failed", audit: "helm_rollback denied helm.k9w.io/v1/helm default web"},
		{name: "uninstall: csrf missing", auth: writeAuth{stepUp: true}, flags: rw, method: "DELETE", path: del, noCSRF: true,
			status: 403, code: "csrf_failed", audit: "helm_uninstall denied helm.k9w.io/v1/helm default web"},
		{name: "rollback: read-only", auth: writeAuth{stepUp: true}, method: "POST", path: roll, body: `{"revision":1}`,
			status: 403, code: "feature_disabled", audit: "feature_denied denied helm.k9w.io/v1/helm/rollback default web"},
		{name: "uninstall: read-only", auth: writeAuth{stepUp: true}, method: "DELETE", path: del,
			status: 403, code: "feature_disabled", audit: "feature_denied denied helm.k9w.io/v1/helm/uninstall default web"},
		{name: "uninstall: read-only in dev mode", dev: true, method: "DELETE", path: del,
			status: 403, code: "feature_disabled", audit: "feature_denied denied helm.k9w.io/v1/helm/uninstall default web"},
		{name: "rollback: secret-reveal alone does not allow it", auth: writeAuth{stepUp: true}, flags: []string{"--feature-secret-reveal"}, method: "POST", path: roll, body: `{"revision":1}`,
			status: 403, code: "feature_disabled", audit: "feature_denied denied helm.k9w.io/v1/helm/rollback default web"},
		{name: "rollback: no step-up", flags: rw, method: "POST", path: roll, body: `{"revision":1}`,
			status: 401, code: "stepup_required", audit: "helm_rollback denied helm.k9w.io/v1/helm default web"},
		{name: "uninstall: no step-up", flags: rw, method: "DELETE", path: del,
			status: 401, code: "stepup_required", audit: "helm_uninstall denied helm.k9w.io/v1/helm default web"},
		{name: "rollback: wrong method", auth: writeAuth{stepUp: true}, flags: rw, method: "GET", path: roll, status: 405, code: "method_not_allowed"},
		{name: "uninstall: wrong method", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: del, body: "{}", status: 405, code: "method_not_allowed"},

		{name: "rollback", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: roll, body: `{"revision":1}`,
			status: 200, audit: "helm_rollback success helm.k9w.io/v1/helm default web",
			writes: []string{
				"POST /api/v1/namespaces/default/secrets",
				"PATCH /api/v1/namespaces/default/secrets/db",
				"PATCH /api/v1/namespaces/default/configmaps/cfg",
				"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2",
				"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v3",
			}},
		{name: "rollback in dev mode needs no step-up", dev: true, flags: rw, method: "POST", path: roll, body: `{"revision":1}`,
			status: 200, audit: "helm_rollback success helm.k9w.io/v1/helm default web",
			writes: []string{
				"POST /api/v1/namespaces/default/secrets",
				"PATCH /api/v1/namespaces/default/secrets/db",
				"PATCH /api/v1/namespaces/default/configmaps/cfg",
				"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2",
				"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v3",
			}},
		{name: "rollback: no revision", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: roll, body: `{}`,
			status: 400, code: "bad_request", audit: "helm_rollback failure helm.k9w.io/v1/helm default web"},
		{name: "rollback: bad revision", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: roll, body: `{"revision":0}`,
			status: 400, code: "bad_request", audit: "helm_rollback failure helm.k9w.io/v1/helm default web"},
		{name: "rollback: unknown field", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: roll, body: `{"revision":1,"force":true}`,
			status: 400, code: "bad_request", audit: "helm_rollback failure helm.k9w.io/v1/helm default web"},
		{name: "rollback: unknown revision", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: roll, body: `{"revision":8}`,
			status: 404, code: "not_found", audit: "helm_rollback failure helm.k9w.io/v1/helm default web"},
		{name: "rollback: unknown release", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: "/api/helm/default/nope/rollback", body: `{"revision":1}`,
			status: 404, code: "not_found", audit: "helm_rollback failure helm.k9w.io/v1/helm default nope"},
		{name: "rollback: RBAC 403 passes through", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: "/api/helm/default/locked/rollback", body: `{"revision":1}`,
			status: 403, code: "forbidden", audit: "helm_rollback denied helm.k9w.io/v1/helm default locked", writes: []string{
				"POST /api/v1/namespaces/default/secrets",
				"PATCH /api/v1/namespaces/default/secrets/db",
				"PATCH /api/v1/namespaces/default/configmaps/cfg",
				"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.locked.v2",
			}},
		{name: "rollback: invalid name", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: "/api/helm/default/Bad_Name/rollback", body: `{"revision":1}`,
			status: 400, code: "bad_request", audit: "helm_rollback failure   "},

		{name: "uninstall", auth: writeAuth{stepUp: true}, flags: rw, method: "DELETE", path: del,
			status: 200, audit: "helm_uninstall success helm.k9w.io/v1/helm default web",
			writes: []string{
				"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2",
				cmPath, // the Secret of the manifest is not found and skipped without a trace of its value
				"DELETE /api/v1/namespaces/default/secrets/db",
				"DELETE /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v1",
				"DELETE /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2",
			}},
		{name: "uninstall: unknown release", auth: writeAuth{stepUp: true}, flags: rw, method: "DELETE", path: "/api/helm/default/nope",
			status: 404, code: "not_found", audit: "helm_uninstall failure helm.k9w.io/v1/helm default nope"},
		{name: "uninstall: RBAC 403 passes through", auth: writeAuth{stepUp: true}, flags: rw, method: "DELETE", path: "/api/helm/default/locked",
			status: 403, code: "forbidden", audit: "helm_uninstall denied helm.k9w.io/v1/helm default locked", writes: []string{"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.locked.v2"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wa := tt.auth
			e, api := newHelmEnv(t, tt.dev, &wa, tt.flags...)
			w := e.do(tt.method, tt.path, tt.body, !tt.noCSRF)
			if w.Code != tt.status || (tt.code != "" && errorCode(t, w) != tt.code) {
				t.Fatalf("got %d %s, want %d %s", w.Code, w.Body, tt.status, tt.code)
			}
			if got := api.writes(); !slices.Equal(got, tt.writes) {
				t.Fatalf("API writes\n%q\nwant\n%q", got, tt.writes)
			}
			var want []string
			if tt.audit != "" {
				want = []string{tt.audit}
			}
			if got := auditLines(e); !slices.Equal(got, want) {
				t.Fatalf("audit %q, want %q", got, want)
			}
			for _, ev := range e.rec.Events() {
				if ev.SourceIP.String() != "192.0.2.7" || (ev.User != "alice" && ev.User != "dev" && !wa.noID) {
					t.Fatalf("audit event %+v", ev)
				}
			}
			noLeak(t, e, helmValuesMarker, helmSecretMarker)
		})
	}
}

// A rollback copies the target revision, values included, without ever
// handing them out.
func TestHelmRollbackResponseHasNoValues(t *testing.T) {
	e, api := newHelmEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
	w := e.do("POST", "/api/helm/default/web/rollback", `{"revision":1}`, true)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"revision":3}` {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	api.mu.Lock()
	defer api.mu.Unlock()
	if api.secrets["default/sh.helm.release.v1.web.v3"] == nil {
		t.Fatal("no revision 3")
	}
}
