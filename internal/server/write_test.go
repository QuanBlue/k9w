package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/ws"
)

// Fake values: they must never show up in a log line.
const (
	fakeSecretB64 = "c3VwZXItc2VjcmV0LXZhbHVl" // "super-secret-value"
	fakeYAMLWord  = "yaml-content-marker"
)

// writeAPI is a fake API server for the write endpoints. It records every
// request that is not discovery.
type writeAPI struct {
	srv  *httptest.Server
	mu   sync.Mutex
	reqs []string
	body map[string]string
}

func (a *writeAPI) calls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.reqs)
}

func (a *writeAPI) bodyOf(call string) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.body[call]
}

func newWriteAPI(t *testing.T) *writeAPI {
	a := &writeAPI{body: map[string]string{}}
	status := func(w http.ResponseWriter, code int, reason, msg string, causes ...string) {
		w.WriteHeader(code)
		var cs []map[string]string
		for i := 0; i+1 < len(causes); i += 2 {
			cs = append(cs, map[string]string{"reason": causes[i], "field": causes[i+1], "message": "conflict with \"kubectl\""})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "code": code, "reason": reason, "message": msg, "details": map[string]any{"causes": cs}})
	}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[
				{"resource":"pods","responseKind":{"kind":"Pod"},"scope":"Namespaced","verbs":["list","delete"]},
				{"resource":"configmaps","responseKind":{"kind":"ConfigMap"},"scope":"Namespaced","verbs":["list","patch"]},
				{"resource":"secrets","responseKind":{"kind":"Secret"},"scope":"Namespaced","verbs":["list","patch"]},
				{"resource":"nodes","responseKind":{"kind":"Node"},"scope":"Cluster","verbs":["list"]}]}]}]}`)
			return
		case "/apis":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{"name":"apps"},"versions":[{"version":"v1","resources":[
				{"resource":"deployments","responseKind":{"kind":"Deployment"},"scope":"Namespaced","verbs":["list"],"subresources":[{"subresource":"scale"}]},
				{"resource":"daemonsets","responseKind":{"kind":"DaemonSet"},"scope":"Namespaced","verbs":["list"]}]}]},
				{"metadata":{"name":"stable.example.com"},"versions":[{"version":"v1","resources":[
				{"resource":"widgets","responseKind":{"kind":"Widget"},"scope":"Namespaced","verbs":["list"],"subresources":[{"subresource":"scale"}]},
				{"resource":"crontabs","responseKind":{"kind":"CronTab"},"scope":"Namespaced","verbs":["list"]}]}]}]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		call := r.Method + " " + r.URL.Path
		if q := r.URL.RawQuery; q != "" {
			call += "?" + q
		}
		call += " " + r.Header.Get("Content-Type")
		a.mu.Lock()
		a.reqs = append(a.reqs, call)
		a.body[call] = string(b)
		a.mu.Unlock()
		name := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
		switch {
		case name == "forbidden" || name == "scale" && strings.Contains(r.URL.Path, "/forbidden/"):
			status(w, 403, "Forbidden", `configmaps "forbidden" is forbidden: User "k9w:alice" cannot patch resource`)
		case name == "gone":
			status(w, 404, "NotFound", `pods "gone" not found`)
		case r.Method == http.MethodPut:
			var obj map[string]any
			_ = json.Unmarshal(b, &obj)
			meta, _ := obj["metadata"].(map[string]any)
			switch {
			case name == "cm" && meta["resourceVersion"] != "42":
				status(w, 409, "Conflict", `Operation cannot be fulfilled on configmaps "cm": the object has been modified; please apply your changes to the latest version and try again`)
			case strings.Contains(string(b), "webhook-says-no"):
				status(w, 409, "Conflict", "admission webhook denied the request: try later")
			case strings.Contains(string(b), "immutable-change"):
				status(w, 422, "Invalid", `ConfigMap "cm" is invalid: data: Forbidden: field is immutable`, "FieldValueForbidden", "data")
			default:
				meta["managedFields"] = []any{map[string]any{"manager": "k9w"}}
				_ = json.NewEncoder(w).Encode(obj)
			}
		case r.Method == http.MethodPatch && strings.HasSuffix(r.URL.Path, "/scale"):
			var p struct {
				Spec struct {
					Replicas int `json:"replicas"`
				} `json:"spec"`
			}
			_ = json.Unmarshal(b, &p)
			fmt.Fprintf(w, `{"kind":"Scale","spec":{"replicas":%d}}`, p.Spec.Replicas)
		case r.Method == http.MethodPatch && r.Header.Get("Content-Type") == "application/apply-patch+yaml":
			if strings.Contains(string(b), "owned-by-other") && r.URL.Query().Get("force") != "true" {
				status(w, 409, "Conflict", `Apply failed with 1 conflict: conflict with "kubectl-client-side-apply" using v1: .data.mode`, "FieldManagerConflict", ".data.mode")
				return
			}
			if strings.Contains(string(b), "stale-uid") {
				status(w, 409, "Conflict", "Precondition failed: UID in precondition")
				return
			}
			var obj map[string]any
			_ = json.Unmarshal(b, &obj)
			obj["metadata"].(map[string]any)["managedFields"] = []any{map[string]any{"manager": "k9w"}}
			_ = json.NewEncoder(w).Encode(obj)
		case r.Method == http.MethodPatch:
			io.WriteString(w, `{"kind":"Deployment"}`)
		case r.Method == http.MethodDelete:
			io.WriteString(w, `{"kind":"Status","status":"Success"}`)
		case r.Method == http.MethodGet && name == "db":
			io.WriteString(w, `{"apiVersion":"v1","kind":"Secret","metadata":{"name":"db","namespace":"default","managedFields":[{"manager":"x"}],"annotations":{"kubectl.kubernetes.io/last-applied-configuration":"{}"}},"data":{"pw":"`+fakeSecretB64+`"}}`)
		case r.Method == http.MethodGet && name == "cm":
			io.WriteString(w, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"cm","namespace":"default","resourceVersion":"42"}}`)
		case r.Method == http.MethodGet && name == "gen":
			io.WriteString(w, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"gen","namespace":"default","resourceVersion":"900","generation":5}}`)
		case r.Method == http.MethodGet && name == "n1":
			io.WriteString(w, `{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1","resourceVersion":"5"}}`)
		default:
			status(w, 404, "NotFound", "not found")
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

type writeAuth struct {
	stepUp bool
	noID   bool
	// id, when set, is who Identify answers with (default: alice, k9w:editor).
	id *kube.Identity
}

func (a *writeAuth) Identify(*http.Request) (kube.Identity, error) {
	if a.noID {
		return kube.Identity{}, &AuthError{Status: 401, Code: "unauthenticated"}
	}
	if a.id != nil {
		return *a.id, nil
	}
	return kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}, nil
}
func (a *writeAuth) CSRFToken(*http.Request) string { return "tok" }
func (a *writeAuth) CheckCSRF(r *http.Request) bool {
	return !a.noID && r.Header.Get("X-CSRF-Token") == "tok"
}
func (a *writeAuth) StepUp(*http.Request) (time.Time, bool) {
	if !a.stepUp {
		return time.Time{}, false
	}
	return time.Now().Add(10 * time.Minute), true
}

type writeEnv struct {
	s    *Server
	api  *writeAPI
	rec  *audit.Recorder
	logs *logBuffer
}

// logBuffer holds the server's log. A hijacked connection (a WebSocket) can
// still log while the test reads: httptest.Server.Close does not wait for it.
type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// newWriteEnv starts a local-mode server (or dev mode) with the given flags.
func newWriteEnv(t *testing.T, dev bool, wa *writeAuth, flags ...string) *writeEnv {
	t.Helper()
	api := newWriteAPI(t)
	e := newEnvFor(t, api.srv.URL, dev, wa, flags...)
	e.api = api
	return e
}

// newEnvFor is newWriteEnv against any fake API server.
func newEnvFor(t *testing.T, apiURL string, dev bool, wa Authenticator, flags ...string) *writeEnv {
	t.Helper()
	return newEnvWith(t, apiURL, dev, wa, nil, flags...)
}

// newEnvWith is newEnvFor with a last word on the server options.
func newEnvWith(t *testing.T, apiURL string, dev bool, wa Authenticator, change func(*Options), flags ...string) *writeEnv {
	t.Helper()
	args := []string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"}
	if dev {
		args = []string{"--dev-kubeconfig", "--listen", "127.0.0.1:8080"}
	}
	cfg, err := config.Load(append(args, flags...), func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	var f *kube.Factory
	var a Authenticator = wa
	o := Options{Config: cfg}
	if dev {
		f = kube.NewDevFactoryForConfig(&rest.Config{Host: apiURL})
		da, _ := NewDevAuth()
		da.csrf = "tok"
		a = da
	} else {
		f, err = kube.NewImpersonatingFactory(&rest.Config{Host: apiURL}, "kind-test", cfg.Groups, 0)
		if err != nil {
			t.Fatal(err)
		}
		o.AuthMiddleware = func(h http.Handler) http.Handler { return h }
		o.AuthHandler = http.NotFoundHandler()
	}
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	t.Cleanup(hub.Close)
	rec := &audit.Recorder{}
	logs := &logBuffer{}
	o.Kube, o.Auth, o.Hub, o.Audit = f, a, hub, rec
	o.Logger = slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	if change != nil {
		change(&o)
	}
	s, err := New(o)
	if err != nil {
		t.Fatal(err)
	}
	return &writeEnv{s: s, rec: rec, logs: logs}
}

func (e *writeEnv) do(method, target, body string, csrf bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = "127.0.0.1:8080"
	r.RemoteAddr = "192.0.2.7:5555"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	if csrf {
		r.Header.Set("X-CSRF-Token", "tok")
	}
	w := httptest.NewRecorder()
	e.s.Handler().ServeHTTP(w, r)
	return w
}

// putQuery follows the path of the editor's write in the recorded calls.
const putQuery = "?fieldManager=k9w&fieldValidation=Strict application/json"

func applyBody(y string) string {
	b, _ := json.Marshal(map[string]string{"yaml": y})
	return string(b)
}

const cmYAML = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: default\n  resourceVersion: \"42\"\n  managedFields: [{manager: x}]\ndata:\n  note: " + fakeYAMLWord + "\n"

func TestWriteEndpoints(t *testing.T) {
	const (
		cm     = "/api/object/_/v1/configmaps/default/cm"
		sec    = "/api/object/_/v1/secrets/default/db"
		pod    = "/api/object/_/v1/pods/default/web-0"
		deploy = "/api/scale/apps/v1/deployments/default/web"
		rst    = "/api/restart/apps/v1/deployments/default/web"
		apiCM  = "/api/v1/namespaces/default/configmaps/cm"
		apiPod = "/api/v1/namespaces/default/pods/web-0"
	)
	rw := []string{"--read-only=false"}
	all := []string{"--read-only=false", "--feature-secret-reveal"}
	secretYAML := func(v string) string {
		return "apiVersion: v1\nkind: Secret\nmetadata: {name: db, namespace: default}\ndata: {pw: \"" + v + "\"}\n"
	}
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
		// calls are the non-discovery requests to the API server.
		calls []string
		// audit is "action outcome resource ns name"; "" means no line.
		audit string
		check func(t *testing.T, e *writeEnv, w *httptest.ResponseRecorder)
	}{
		// Gates.
		{name: "csrf missing", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(cmYAML), noCSRF: true,
			status: 403, code: "csrf_failed", audit: "apply denied v1/configmaps default cm"},
		{name: "unauthenticated", auth: writeAuth{noID: true}, flags: rw, method: "DELETE", path: pod, noCSRF: true,
			status: 403, code: "csrf_failed", audit: "delete denied v1/pods default web-0"},
		{name: "flag off: apply", auth: writeAuth{stepUp: true}, method: "PUT", path: cm, body: applyBody(cmYAML),
			status: 403, code: "feature_disabled", audit: "feature_denied denied v1/configmaps/apply default cm"},
		{name: "flag off: delete", auth: writeAuth{stepUp: true}, method: "DELETE", path: pod,
			status: 403, code: "feature_disabled", audit: "feature_denied denied v1/pods/delete default web-0"},
		{name: "flag off: scale", auth: writeAuth{stepUp: true}, method: "POST", path: deploy, body: `{"replicas":3}`,
			status: 403, code: "feature_disabled", audit: "feature_denied denied apps/v1/deployments/scale default web"},
		{name: "flag off: restart", auth: writeAuth{stepUp: true}, method: "POST", path: rst,
			status: 403, code: "feature_disabled", audit: "feature_denied denied apps/v1/deployments/restart default web"},
		{name: "flag off: reveal (write on)", auth: writeAuth{stepUp: true}, flags: rw, method: "GET", path: sec + "?format=yaml&reveal=true",
			status: 403, code: "feature_disabled", audit: "feature_denied denied v1/secrets/reveal default db"},
		{name: "flag off in dev mode", dev: true, method: "PUT", path: cm, body: applyBody(cmYAML),
			status: 403, code: "feature_disabled", audit: "feature_denied denied v1/configmaps/apply default cm"},
		{name: "no step-up", flags: rw, method: "PUT", path: cm, body: applyBody(cmYAML),
			status: 401, code: "stepup_required", audit: "apply denied v1/configmaps default cm"},
		{name: "no step-up: reveal", flags: all, method: "GET", path: sec + "?reveal=true",
			status: 401, code: "stepup_required", audit: "secret_reveal denied v1/secrets default db"},
		{name: "no step-up: scale", flags: rw, method: "POST", path: deploy, body: `{"replicas":1}`,
			status: 401, code: "stepup_required", audit: "scale denied apps/v1/deployments default web"},
		{name: "wrong method", auth: writeAuth{stepUp: true}, flags: rw, method: "GET", path: deploy,
			status: 405, code: "method_not_allowed"},
		{name: "wrong method on object", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: cm, body: "{}",
			status: 405, code: "method_not_allowed"},

		// Apply (the editor): a replace with the version the object was read with.
		{name: "apply", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm + "?format=yaml", body: applyBody(cmYAML),
			status: 200, calls: []string{"PUT " + apiCM + putQuery}, audit: "apply success v1/configmaps default cm",
			check: func(t *testing.T, e *writeEnv, w *httptest.ResponseRecorder) {
				sent := e.api.bodyOf("PUT " + apiCM + putQuery)
				if strings.Contains(sent, "managedFields") || !strings.Contains(sent, `"resourceVersion":"42"`) || !strings.Contains(sent, fakeYAMLWord) {
					t.Fatalf("sent %s", sent)
				}
				var r struct {
					YAML   string `json:"yaml"`
					Masked bool   `json:"masked"`
				}
				_ = json.Unmarshal(w.Body.Bytes(), &r)
				if !strings.Contains(r.YAML, "note: "+fakeYAMLWord) || strings.Contains(r.YAML, "managedFields") || r.Masked {
					t.Fatalf("result %s", w.Body)
				}
			}},
		{name: "apply in dev mode needs no step-up", dev: true, flags: rw, method: "PUT", path: cm, body: applyBody(cmYAML),
			status: 200, calls: []string{"PUT " + apiCM + putQuery}, audit: "apply success v1/configmaps default cm"},
		{name: "apply: changed meanwhile", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(strings.Replace(cmYAML, `"42"`, `"41"`, 1)),
			status: 409, code: "edit_conflict", calls: []string{"PUT " + apiCM + putQuery, "GET " + apiCM + " "}, audit: "apply failure v1/configmaps default cm"},
		{name: "apply: no resourceVersion is never an unconditional overwrite", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(strings.Replace(cmYAML, "  resourceVersion: \"42\"\n", "", 1)),
			status: 400, code: "missing_resource_version", calls: []string{"GET " + apiCM + " "}, audit: "apply failure v1/configmaps default cm"},
		{name: "apply: a webhook's own 409 is passed on", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(cmYAML + "  x: webhook-says-no\n"),
			status: 409, code: "conflict", calls: []string{"PUT " + apiCM + putQuery, "GET " + apiCM + " "}, audit: "apply failure v1/configmaps default cm"},
		{name: "apply: immutable field", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(cmYAML + "  x: immutable-change\n"),
			status: 422, code: "invalid", calls: []string{"PUT " + apiCM + putQuery}, audit: "apply failure v1/configmaps default cm"},
		{name: "apply: deleted meanwhile", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: "/api/object/_/v1/configmaps/default/gone",
			body:   applyBody(strings.Replace(cmYAML, "name: cm", "name: gone", 1)),
			status: 404, code: "object_deleted", calls: []string{"PUT /api/v1/namespaces/default/configmaps/gone" + putQuery, "GET /api/v1/namespaces/default/configmaps/gone "}, audit: "apply failure v1/configmaps default gone"},
		{name: "apply: force is for assistant proposals only", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm + "?force=true", body: applyBody(cmYAML),
			status: 400, code: "bad_request", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: bad force value", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm + "?force=yes", body: applyBody(cmYAML),
			status: 400, code: "bad_request", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: name mismatch", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(strings.Replace(cmYAML, "name: cm", "name: other", 1)),
			status: 400, code: "mismatch", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: namespace mismatch", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(strings.Replace(cmYAML, "namespace: default", "namespace: kube-system", 1)),
			status: 400, code: "mismatch", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: namespace missing", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(strings.Replace(cmYAML, "  namespace: default\n", "", 1)),
			status: 400, code: "mismatch", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: kind mismatch", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(strings.Replace(cmYAML, "kind: ConfigMap", "kind: Secret", 1)),
			status: 400, code: "mismatch", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: apiVersion mismatch", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(strings.Replace(cmYAML, "apiVersion: v1", "apiVersion: apps/v1", 1)),
			status: 400, code: "mismatch", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: two documents", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody(cmYAML + "---\n" + cmYAML),
			status: 400, code: "bad_request", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: not a mapping", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody("- a\n- b\n"),
			status: 400, code: "bad_request", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: invalid YAML", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: applyBody("a: [\n"),
			status: 400, code: "bad_request", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: unknown body field", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: `{"yaml":"x: 1","extra":1}`,
			status: 400, code: "bad_request", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: body not JSON", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: cm, body: "yaml=1",
			status: 400, code: "bad_request", audit: "apply failure v1/configmaps default cm"},
		{name: "apply: RBAC 403 passes through", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: "/api/object/_/v1/configmaps/default/forbidden",
			body:   applyBody(strings.Replace(cmYAML, "name: cm", "name: forbidden", 1)),
			status: 403, code: "forbidden", calls: []string{"PUT /api/v1/namespaces/default/configmaps/forbidden" + putQuery},
			audit: "apply denied v1/configmaps default forbidden",
			check: func(t *testing.T, _ *writeEnv, w *httptest.ResponseRecorder) {
				if !strings.Contains(w.Body.String(), "cannot patch resource") {
					t.Fatalf("RBAC message lost: %s", w.Body)
				}
			}},
		{name: "apply: masked Secret refused", auth: writeAuth{stepUp: true}, flags: all, method: "PUT", path: sec, body: applyBody(secretYAML(kube.MaskedValue)),
			status: 400, code: "masked_values", audit: "apply failure v1/secrets default db"},
		{name: "apply: masked stringData refused", auth: writeAuth{stepUp: true}, flags: all, method: "PUT", path: sec,
			body:   applyBody("apiVersion: v1\nkind: Secret\nmetadata: {name: db, namespace: default}\nstringData: {pw: \"********\"}\n"),
			status: 400, code: "masked_values", audit: "apply failure v1/secrets default db"},
		{name: "apply: real Secret values, result masked", auth: writeAuth{stepUp: true}, flags: all, method: "PUT", path: sec + "?format=yaml", body: applyBody(secretYAML(fakeSecretB64)),
			status: 200, calls: []string{"GET /api/v1/namespaces/default/secrets/db ", "PUT /api/v1/namespaces/default/secrets/db" + putQuery}, audit: "apply success v1/secrets default db",
			check: func(t *testing.T, _ *writeEnv, w *httptest.ResponseRecorder) {
				if strings.Contains(w.Body.String(), fakeSecretB64) || !strings.Contains(w.Body.String(), `"masked":true`) {
					t.Fatalf("result not masked: %s", w.Body)
				}
			}},
		{name: "apply: cluster-scoped with a namespace", auth: writeAuth{stepUp: true}, flags: rw, method: "PUT", path: "/api/object/_/v1/nodes/_/n1",
			body:   applyBody("apiVersion: v1\nkind: Node\nmetadata: {name: n1, namespace: default}\n"),
			status: 400, code: "mismatch", audit: "apply failure v1/nodes  n1"},

		// Delete and kill.
		{name: "delete", auth: writeAuth{stepUp: true}, flags: rw, method: "DELETE", path: pod,
			status: 200, calls: []string{"DELETE " + apiPod + " application/json"}, audit: "delete success v1/pods default web-0",
			check: func(t *testing.T, e *writeEnv, _ *httptest.ResponseRecorder) {
				if got := e.api.bodyOf("DELETE " + apiPod + " application/json"); got != `{"apiVersion":"v1","kind":"DeleteOptions","propagationPolicy":"Background"}` {
					t.Fatalf("delete options %s", got)
				}
			}},
		{name: "kill", auth: writeAuth{stepUp: true}, flags: rw, method: "DELETE", path: pod, body: `{"gracePeriodSeconds":0,"force":true}`,
			status: 200, calls: []string{"DELETE " + apiPod + " application/json"}, audit: "delete success v1/pods default web-0",
			check: func(t *testing.T, e *writeEnv, _ *httptest.ResponseRecorder) {
				if got := e.api.bodyOf("DELETE " + apiPod + " application/json"); !strings.Contains(got, `"gracePeriodSeconds":0`) {
					t.Fatalf("delete options %s", got)
				}
			}},
		{name: "delete: grace 0 without force", auth: writeAuth{stepUp: true}, flags: rw, method: "DELETE", path: pod, body: `{"gracePeriodSeconds":0}`,
			status: 400, code: "bad_request", audit: "delete failure v1/pods default web-0"},
		{name: "delete: force with grace", auth: writeAuth{stepUp: true}, flags: rw, method: "DELETE", path: pod, body: `{"gracePeriodSeconds":5,"force":true}`,
			status: 400, code: "bad_request", audit: "delete failure v1/pods default web-0"},
		{name: "delete: RBAC 403", auth: writeAuth{stepUp: true}, flags: rw, method: "DELETE", path: "/api/object/_/v1/pods/default/forbidden",
			status: 403, code: "forbidden", calls: []string{"DELETE /api/v1/namespaces/default/pods/forbidden application/json"}, audit: "delete denied v1/pods default forbidden"},
		{name: "delete: not found", auth: writeAuth{stepUp: true}, flags: rw, method: "DELETE", path: "/api/object/_/v1/pods/default/gone",
			status: 404, code: "not_found", calls: []string{"DELETE /api/v1/namespaces/default/pods/gone application/json"}, audit: "delete failure v1/pods default gone"},

		// Scale.
		{name: "scale", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: deploy, body: `{"replicas":3}`,
			status: 200, calls: []string{"PATCH /apis/apps/v1/namespaces/default/deployments/web/scale?fieldManager=k9w application/merge-patch+json"},
			audit: "scale success apps/v1/deployments default web",
			check: func(t *testing.T, _ *writeEnv, w *httptest.ResponseRecorder) {
				if strings.TrimSpace(w.Body.String()) != `{"replicas":3}` {
					t.Fatalf("body %s", w.Body)
				}
			}},
		{name: "scale a CRD with a scale subresource", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: "/api/scale/stable.example.com/v1/widgets/default/w1", body: `{"replicas":0}`,
			status: 200, calls: []string{"PATCH /apis/stable.example.com/v1/namespaces/default/widgets/w1/scale?fieldManager=k9w application/merge-patch+json"},
			audit: "scale success stable.example.com/v1/widgets default w1"},
		{name: "scale: not scalable", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: "/api/scale/apps/v1/daemonsets/default/ds", body: `{"replicas":1}`,
			status: 400, code: "not_scalable", audit: "scale failure apps/v1/daemonsets default ds"},
		{name: "scale: CRD without scale", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: "/api/scale/stable.example.com/v1/crontabs/default/c", body: `{"replicas":1}`,
			status: 400, code: "not_scalable", audit: "scale failure stable.example.com/v1/crontabs default c"},
		{name: "scale: negative", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: deploy, body: `{"replicas":-1}`,
			status: 400, code: "bad_request", audit: "scale failure apps/v1/deployments default web"},
		{name: "scale: missing replicas", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: deploy, body: `{}`,
			status: 400, code: "bad_request", audit: "scale failure apps/v1/deployments default web"},
		{name: "scale: RBAC 403", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: "/api/scale/apps/v1/deployments/default/forbidden", body: `{"replicas":1}`,
			status: 403, code: "forbidden", calls: []string{"PATCH /apis/apps/v1/namespaces/default/deployments/forbidden/scale?fieldManager=k9w application/merge-patch+json"},
			audit: "scale denied apps/v1/deployments default forbidden"},

		// Restart.
		{name: "restart", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: rst,
			status: 200, calls: []string{"PATCH /apis/apps/v1/namespaces/default/deployments/web?fieldManager=k9w application/strategic-merge-patch+json"},
			audit: "restart success apps/v1/deployments default web",
			check: func(t *testing.T, e *writeEnv, w *httptest.ResponseRecorder) {
				got := e.api.bodyOf("PATCH /apis/apps/v1/namespaces/default/deployments/web?fieldManager=k9w application/strategic-merge-patch+json")
				var p struct {
					Spec struct {
						Template struct {
							Metadata struct {
								Annotations map[string]string `json:"annotations"`
							} `json:"metadata"`
						} `json:"template"`
					} `json:"spec"`
				}
				if err := json.Unmarshal([]byte(got), &p); err != nil {
					t.Fatal(err)
				}
				at, err := time.Parse(time.RFC3339, p.Spec.Template.Metadata.Annotations[kube.RestartedAt])
				if err != nil || time.Since(at) > time.Minute || !strings.Contains(w.Body.String(), "restartedAt") {
					t.Fatalf("patch %s, response %s", got, w.Body)
				}
			}},
		{name: "restart a daemonset", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: "/api/restart/apps/v1/daemonsets/default/ds",
			status: 200, calls: []string{"PATCH /apis/apps/v1/namespaces/default/daemonsets/ds?fieldManager=k9w application/strategic-merge-patch+json"},
			audit: "restart success apps/v1/daemonsets default ds"},
		{name: "restart: not restartable", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: "/api/restart/_/v1/configmaps/default/cm",
			status: 400, code: "not_restartable", audit: "restart failure v1/configmaps default cm"},
		{name: "restart: RBAC 403", auth: writeAuth{stepUp: true}, flags: rw, method: "POST", path: "/api/restart/apps/v1/deployments/default/forbidden",
			status: 403, code: "forbidden", calls: []string{"PATCH /apis/apps/v1/namespaces/default/deployments/forbidden?fieldManager=k9w application/strategic-merge-patch+json"},
			audit: "restart denied apps/v1/deployments default forbidden"},

		// Reveal.
		{name: "reveal", auth: writeAuth{stepUp: true}, flags: []string{"--feature-secret-reveal"}, method: "GET", path: sec + "?format=yaml&reveal=true",
			status: 200, calls: []string{"GET /api/v1/namespaces/default/secrets/db "}, audit: "secret_reveal success v1/secrets default db",
			check: func(t *testing.T, _ *writeEnv, w *httptest.ResponseRecorder) {
				var r struct {
					YAML   string `json:"yaml"`
					Masked bool   `json:"masked"`
				}
				_ = json.Unmarshal(w.Body.Bytes(), &r)
				if !strings.Contains(r.YAML, "pw: "+fakeSecretB64) || r.Masked || strings.Contains(r.YAML, "managedFields") || strings.Contains(r.YAML, "last-applied") {
					t.Fatalf("reveal %s", w.Body)
				}
				if w.Header().Get("Cache-Control") != "no-store" {
					t.Fatalf("Cache-Control %q", w.Header().Get("Cache-Control"))
				}
			}},
		{name: "reveal: not a Secret", auth: writeAuth{stepUp: true}, flags: all, method: "GET", path: cm + "?reveal=true",
			status: 400, code: "bad_request", audit: "secret_reveal failure v1/configmaps default cm"},
		{name: "reveal: bad value", auth: writeAuth{stepUp: true}, flags: all, method: "GET", path: sec + "?reveal=1",
			status: 400, code: "bad_request", audit: "secret_reveal failure v1/secrets default db"},
		{name: "reveal: RBAC 403", auth: writeAuth{stepUp: true}, flags: all, method: "GET", path: "/api/object/_/v1/secrets/default/forbidden?reveal=true",
			status: 403, code: "forbidden", calls: []string{"GET /api/v1/namespaces/default/secrets/forbidden "}, audit: "secret_reveal denied v1/secrets default forbidden"},
		{name: "masked read is not audited", auth: writeAuth{stepUp: true}, flags: all, method: "GET", path: sec + "?format=yaml",
			status: 200, calls: []string{"GET /api/v1/namespaces/default/secrets/db "},
			check: func(t *testing.T, _ *writeEnv, w *httptest.ResponseRecorder) {
				if strings.Contains(w.Body.String(), fakeSecretB64) {
					t.Fatalf("masked read leaks: %s", w.Body)
				}
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			wa := tt.auth
			e := newWriteEnv(t, tt.dev, &wa, tt.flags...)
			w := e.do(tt.method, tt.path, tt.body, !tt.noCSRF)
			if w.Code != tt.status || (tt.code != "" && errorCode(t, w) != tt.code) {
				t.Fatalf("got %d %s, want %d %s", w.Code, w.Body, tt.status, tt.code)
			}
			if got := e.api.calls(); !slices.Equal(got, tt.calls) {
				t.Fatalf("API calls %q, want %q", got, tt.calls)
			}
			var lines []string
			for _, ev := range ended(e.rec) {
				lines = append(lines, strings.Join([]string{ev.Action.String(), ev.Outcome.String(), ev.Resource, ev.Namespace, ev.Name}, " "))
			}
			var want []string
			if tt.audit != "" {
				want = []string{tt.audit}
			}
			if !slices.Equal(lines, want) {
				t.Fatalf("audit %q, want %q", lines, want)
			}
			for _, ev := range ended(e.rec) {
				if ev.SourceIP.String() != "192.0.2.7" || (ev.User != "alice" && ev.User != "dev" && !wa.noID) {
					t.Fatalf("audit event %+v", ev)
				}
			}
			// Nothing of the YAML or the Secret reaches the audit or server logs.
			var buf bytes.Buffer
			l := audit.New(&buf)
			for _, ev := range ended(e.rec) {
				l.Record(ev)
			}
			for _, out := range []string{buf.String(), e.logs.String()} {
				for _, bad := range []string{fakeSecretB64, fakeYAMLWord, "owned-by-other", "super-secret"} {
					if strings.Contains(out, bad) {
						t.Fatalf("log contains %q: %s", bad, out)
					}
				}
			}
			if tt.check != nil {
				tt.check(t, e, w)
			}
		})
	}
}

func TestWriteBodyLimit(t *testing.T) {
	e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
	big := applyBody(cmYAML + "  big: " + strings.Repeat("x", maxBodyBytes) + "\n")
	w := e.do("PUT", "/api/object/_/v1/configmaps/default/cm", big, true)
	if w.Code != http.StatusRequestEntityTooLarge || errorCode(t, w) != "body_too_large" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(e.api.calls()) != 0 {
		t.Fatalf("calls %v", e.api.calls())
	}
}

func TestWriteNeedsAuditor(t *testing.T) {
	cfg, err := config.Load([]string{"--dev-kubeconfig", "--read-only=false"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	defer hub.Close()
	da, _ := NewDevAuth()
	if _, err := New(Options{Config: cfg, Kube: f, Auth: da, Hub: hub}); err == nil {
		t.Fatal("write features accepted without an audit log")
	}
}

func TestMeShowsWriteFeatures(t *testing.T) {
	e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false", "--feature-secret-reveal")
	w := e.do("GET", "/api/me", "", false)
	if !strings.Contains(w.Body.String(), `"features":{"readOnly":false,"exec":false,"secretReveal":true,"portForward":false,"ai":false,"history":true,"rightsizing":false,"trafficmap":false,"security":false,"debug":{"enabled":false,"node":false,"images":[{"image":"busybox:1.36","description":"basic shell tools"},{"image":"nicolaka/netshoot:v0.13","description":"network troubleshooting"},{"image":"alpine:3.21","description":"apk package manager"}],"profiles":["general","baseline","restricted","netadmin"]}}`) {
		t.Fatalf("me %s", w.Body)
	}
}

// ended are the events of rec without the write_start lines and the op that
// pairs them, which TestWriteStart checks for every write.
func ended(rec *audit.Recorder) []audit.Event {
	var out []audit.Event
	for _, ev := range rec.Events() {
		if ev.Action == audit.WriteStart {
			continue
		}
		ev.Detail = strings.Join(slices.DeleteFunc(strings.Fields(ev.Detail), func(w string) bool {
			return strings.HasPrefix(w, "op=") && len(w) == 15
		}), " ")
		out = append(out, ev)
	}
	return out
}
