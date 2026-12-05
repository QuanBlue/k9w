package server

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// c4SrvCall is a request as the handlers behind gate see it: its scope in the
// context, and the client of the identity. It is for the checks a handler makes
// that gate makes before it, which a request through the server never reaches.
func c4SrvCall(t *testing.T, e *writeEnv, id kube.Identity, method, target, body string) (*http.Request, *kube.Client) {
	t.Helper()
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r = r.WithContext(context.WithValue(r.Context(), scopeKey{}, scope{factory: e.s.kube, id: id}))
	c, err := e.s.kube.For(id)
	if err != nil {
		t.Fatal(err)
	}
	return r, c
}

var c4SrvEditor = kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}

// ---- request bodies ----

type c4SrvBrokenBody struct{}

func (c4SrvBrokenBody) Read([]byte) (int, error) { return 0, errors.New("connection reset") }

func TestC4Srv_DecodeBody(t *testing.T) {
	type v struct{ A int }
	req := func(body io.Reader, ct string) *http.Request {
		r := httptest.NewRequest("POST", "/x", body)
		if ct != "" {
			r.Header.Set("Content-Type", ct)
		}
		return r
	}
	refusalOf := func(err error) *refusal {
		var rf *refusal
		if !errors.As(err, &rf) {
			t.Fatalf("not a refusal: %v", err)
		}
		return rf
	}
	var out v
	if rf := refusalOf(decodeBody(req(c4SrvBrokenBody{}, ""), &out, true)); rf.status != 400 || rf.msg != "cannot read the request body" {
		t.Errorf("a body that breaks: %+v", rf)
	}
	r := req(strings.NewReader(strings.Repeat("a", 100)), "application/json")
	r.Body = http.MaxBytesReader(httptest.NewRecorder(), r.Body, 10)
	if rf := refusalOf(decodeBody(r, &out, true)); rf.status != 413 || rf.code != "body_too_large" {
		t.Errorf("a body over the limit: %+v", rf)
	}
	if rf := refusalOf(decodeBody(req(strings.NewReader(" "), ""), &out, false)); rf.status != 400 || rf.msg != "a JSON body is required" {
		t.Errorf("a required body: %+v", rf)
	}
	if err := decodeBody(req(strings.NewReader(""), ""), &out, true); err != nil {
		t.Errorf("an optional body: %v", err)
	}
	if rf := refusalOf(decodeBody(req(strings.NewReader(`{"A":1}`), "text/plain"), &out, true)); rf.status != 415 {
		t.Errorf("a wrong content type: %+v", rf)
	}
	if rf := refusalOf(decodeBody(req(strings.NewReader(`{"A":1}{"A":2}`), "application/json"), &out, true)); rf.msg != "invalid JSON body" {
		t.Errorf("two documents: %+v", rf)
	}
}

// Every action that reads a body refuses one it cannot read, before it asks the
// cluster anything but discovery.
func TestC4Srv_BadBodiesAreRefused(t *testing.T) {
	var mu sync.Mutex
	var asked []string
	e := c4SrvEnv(t, func(_ http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		defer mu.Unlock()
		asked = append(asked, r.Method+" "+r.URL.Path)
		return false
	}, nil, nil)
	const bad = `{"unknown":1}`
	for _, tt := range []struct{ method, target string }{
		{"POST", "/api/cordon/_/v1/nodes/_/n1"},
		{"POST", "/api/uncordon/_/v1/nodes/_/n1"},
		{"POST", "/api/drain/_/v1/nodes/_/n1"},
		{"POST", "/api/undo/apps/v1/deployments/default/web"},
		{"POST", "/api/image/apps/v1/deployments/default/web"},
		{"POST", "/api/trigger/batch/v1/cronjobs/default/nightly"},
		{"POST", "/api/suspend/batch/v1/cronjobs/default/nightly"},
		{"POST", "/api/resume/batch/v1/cronjobs/default/nightly"},
		{"POST", "/api/scale/apps/v1/deployments/default/web"},
		{"POST", "/api/restart/apps/v1/deployments/default/web"},
		{"DELETE", "/api/object/_/v1/pods/default/x"},
		{"POST", "/api/helm/default/web/rollback"},
		{"DELETE", "/api/helm/default/web"},
		{"PUT", "/api/object/_/v1/configmaps/default/cm"},
	} {
		w := e.do(tt.method, tt.target, bad, true)
		if w.Code != 400 || errorCode(t, w) != "bad_request" {
			t.Errorf("%s %s: %d %s", tt.method, tt.target, w.Code, w.Body)
		}
	}
	for _, a := range asked {
		if !strings.HasPrefix(a, "GET ") {
			t.Errorf("a write reached the cluster: %s", a)
		}
	}
}

// ---- gate and the target ----

func TestC4Srv_TargetErrors(t *testing.T) {
	for _, tt := range []struct{ group, version, res, ns, name, want string }{
		{"Apps", "v1", "deployments", "default", "x", "invalid group, version or resource"},
		{"_", "v1", "pods", "Not_Valid", "x", "invalid namespace"},
		{"_", "v1", "pods", "default", "a/b", "invalid name"},
	} {
		if _, _, _, err := pathTarget(tt.group, tt.version, tt.res, tt.ns, tt.name); err == nil || err.Error() != tt.want {
			t.Errorf("%+v: %v", tt, err)
		}
	}
	if _, ns, _, err := pathTarget("_", "v1", "pods", "_", "x"); err != nil || ns != "" {
		t.Errorf("an underscore is no namespace: %q %v", ns, err)
	}
	// The write actions that a CSRF refusal still audits, by their path.
	for _, tt := range []struct {
		method, path string
		want         audit.Action
	}{
		{"POST", "/api/scale/apps/v1/deployments/default/web", audit.ObjectScale},
		{"POST", "/api/restart/apps/v1/deployments/default/web", audit.ObjectRestart},
	} {
		got, rest, ok := writeAction(tt.method, tt.path)
		if !ok || got != tt.want || !strings.HasPrefix(rest, "apps/v1/") {
			t.Errorf("%s: %v %q %v", tt.path, got, rest, ok)
		}
		e := c4SrvEnv(t, nil, nil, nil)
		if w := e.do(tt.method, tt.path, `{"replicas":1}`, false); w.Code != 403 || errorCode(t, w) != "csrf_failed" {
			t.Fatalf("%s: %d %s", tt.path, w.Code, w.Body)
		}
		evs := e.rec.Events()
		if len(evs) != 1 || evs[0].Action != tt.want || evs[0].Outcome != audit.Denied || evs[0].Name != "web" {
			t.Errorf("%s audit: %+v", tt.path, evs)
		}
	}
}

func TestC4Srv_WriteTargetAnswers(t *testing.T) {
	// Discovery is down: no write can be placed.
	e := c4SrvEnv(t, func(w http.ResponseWriter, r *http.Request) bool {
		if r.URL.Path == "/api" || r.URL.Path == "/apis" {
			c4SrvStatus(w, 503, "ServiceUnavailable", "discovery is down")
			return true
		}
		return false
	}, nil, nil)
	if w := e.do("DELETE", "/api/object/_/v1/pods/default/x", "", true); w.Code != 503 {
		t.Errorf("discovery down: %d %s", w.Code, w.Body)
	}
	e = c4SrvEnv(t, nil, nil, nil)
	for _, tt := range []struct {
		name, method, target, body string
		status                     int
		code                       string
	}{
		{"namespaced resource without a namespace", "DELETE", "/api/object/_/v1/pods/_/x", "", 400, "bad_request"},
		{"a format that does not exist", "PUT", "/api/object/_/v1/configmaps/default/cm?format=xml", applyBody(cmYAML), 400, "bad_request"},
		{"force is not a boolean", "PUT", "/api/object/_/v1/configmaps/default/cm?force=maybe", applyBody(cmYAML), 400, "bad_request"},
		{"empty YAML", "PUT", "/api/object/_/v1/configmaps/default/cm", applyBody("  \n"), 400, "bad_request"},
		{"the YAML names no metadata", "PUT", "/api/object/_/v1/configmaps/default/cm", applyBody("apiVersion: v1\nkind: ConfigMap\n"), 400, "mismatch"},
		{"the grace period is out of range", "DELETE", "/api/object/_/v1/pods/default/x", `{"gracePeriodSeconds":86401}`, 400, "bad_request"},
		{"a force delete without a period", "DELETE", "/api/object/_/v1/pods/default/x", `{"force":true}`, 500, "internal_error"},
	} {
		w := e.do(tt.method, tt.target, tt.body, true)
		if w.Code != tt.status || errorCode(t, w) != tt.code {
			t.Errorf("%s: %d %s", tt.name, w.Code, w.Body)
		}
	}
}

func TestC4Srv_ApplyBodyTooLargeYAML(t *testing.T) {
	e := c4SrvEnv(t, nil, nil, nil)
	r, c := c4SrvCall(t, e, c4SrvEditor, "PUT", "/x", `{"yaml":"`+strings.Repeat("a", maxApplyBytes+1)+`"}`)
	err := e.s.applyObject(httptest.NewRecorder(), r, c, target{})
	var rf *refusal
	if !errors.As(err, &rf) || rf.status != http.StatusRequestEntityTooLarge || rf.msg != "the YAML is too large" {
		t.Fatalf("%v", err)
	}
}

func TestC4Srv_MatchTarget(t *testing.T) {
	tg := target{gvr: kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"}, ns: "default", name: "web", res: kube.APIResource{Kind: "Deployment"}}
	ok := kube.Object{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{"name": "web", "namespace": "default"}}
	if err := matchTarget(ok, tg); err != nil {
		t.Fatalf("the right object: %v", err)
	}
	wrongNS := kube.Object{"apiVersion": "apps/v1", "kind": "Deployment", "metadata": map[string]any{"name": "web", "namespace": 7}}
	if err := matchTarget(wrongNS, tg); err == nil || !strings.Contains(err.Error(), "namespace is not a string") {
		t.Errorf("a namespace that is a number: %v", err)
	}
	if err := matchTarget(kube.Object{"apiVersion": "v1"}, tg); err == nil || !strings.Contains(err.Error(), "no metadata") {
		t.Errorf("no metadata: %v", err)
	}
	// The core group's apiVersion has no group.
	core := target{gvr: kube.GVR{Version: "v1", Resource: "pods"}, name: "p", res: kube.APIResource{Kind: "Pod"}}
	if err := matchTarget(kube.Object{"apiVersion": "v1", "kind": "Pod", "metadata": map[string]any{"name": "p"}}, core); err != nil {
		t.Errorf("core: %v", err)
	}
}

func TestC4Srv_EditObjectCannotEncode(t *testing.T) {
	e := c4SrvEnv(t, nil, nil, nil)
	r, c := c4SrvCall(t, e, c4SrvEditor, "PUT", "/x", "")
	tg := target{gvr: kube.GVR{Version: "v1", Resource: "configmaps"}, ns: "default", name: "cm", res: kube.APIResource{Kind: "ConfigMap", Namespaced: true}}
	obj := kube.Object{"metadata": map[string]any{"name": "cm", "resourceVersion": "1", "bad": make(chan int)}}
	err := e.s.editObject(httptest.NewRecorder(), r, c, tg, "", obj)
	var rf *refusal
	if !errors.As(err, &rf) || rf.msg != "cannot encode the object" {
		t.Fatalf("%v", err)
	}
}

func TestC4Srv_ExplainHelpers(t *testing.T) {
	if got := objectName(target{res: kube.APIResource{Kind: "Node"}, name: "n1"}); got != "Node n1" {
		t.Errorf("%q", got)
	}
	long := strings.Repeat("é", 200) // 400 bytes
	if got := causeLine(kube.StatusCause{Message: long}); !strings.HasSuffix(got, "...") || len(got) > maxCauseLen+3 {
		t.Errorf("a long cause: %d bytes", len(got))
	}
	err := explainWrite(&kube.StatusError{Code: 400, Message: "json: cannot unmarshal number into Go value of type string"})
	var rf *refusal
	if !errors.As(err, &rf) || rf.msg != "invalid value: a value must be of type string, not a number" {
		t.Errorf("%v", err)
	}
}

func TestC4Srv_EditAnswers(t *testing.T) {
	const cm = "/api/object/_/v1/configmaps/default/cm"
	yamlWith := func(extra string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: default\n" + extra + "data:\n  a: b\n"
	}
	type answer = func(w http.ResponseWriter, r *http.Request)
	run := func(t *testing.T, put, get answer, body string) *httptest.ResponseRecorder {
		t.Helper()
		e := c4SrvEnv(t, c4SrvWhen(map[string]answer{"PUT /api/v1/namespaces/default/configmaps/cm": put, "GET /api/v1/namespaces/default/configmaps/cm": get}), nil, nil)
		return e.do("PUT", cm, applyBody(body), true)
	}
	conflict := func(w http.ResponseWriter, _ *http.Request) {
		c4SrvStatus(w, 409, "Conflict", "the object has been modified")
	}
	live := func(uid, rv string) answer {
		return func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"cm","namespace":"default","uid":%q,"resourceVersion":%q}}`, uid, rv)
		}
	}
	notFound := func(w http.ResponseWriter, _ *http.Request) { c4SrvStatus(w, 404, "NotFound", "gone") }
	boom := func(w http.ResponseWriter, _ *http.Request) { c4SrvStatus(w, 500, "InternalError", "boom") }

	t.Run("a resourceVersion that is not a string", func(t *testing.T) {
		w := run(t, nil, nil, yamlWith("  resourceVersion: 42\n"))
		if w.Code != 400 || !strings.Contains(w.Body.String(), "resourceVersion is not a string") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("no resourceVersion and the object is gone", func(t *testing.T) {
		w := run(t, nil, notFound, yamlWith(""))
		if w.Code != 404 || errorCode(t, w) != "object_deleted" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("no resourceVersion and the object cannot be read", func(t *testing.T) {
		w := run(t, nil, boom, yamlWith(""))
		if w.Code != 500 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("a conflict and the live object cannot be read: the refusal stands", func(t *testing.T) {
		w := run(t, conflict, boom, yamlWith("  resourceVersion: \"1\"\n"))
		if w.Code != 409 || errorCode(t, w) != "conflict" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("a conflict and the live object is another one", func(t *testing.T) {
		w := run(t, conflict, live("uid-b", "9"), yamlWith("  resourceVersion: \"1\"\n  uid: uid-a\n"))
		if w.Code != 409 || errorCode(t, w) != "object_deleted" || !strings.Contains(w.Body.String(), "deleted and created again") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
	t.Run("a number where a string belongs", func(t *testing.T) {
		w := run(t, func(w http.ResponseWriter, _ *http.Request) {
			c4SrvStatus(w, 400, "BadRequest", "json: cannot unmarshal number into Go value of type string")
		}, nil, yamlWith("  resourceVersion: \"1\"\n"))
		if w.Code != 400 || !strings.Contains(w.Body.String(), "a value must be of type string, not a number") {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
	})
}

func TestC4Srv_EditDropsStatusOfResourcesThatHaveOne(t *testing.T) {
	var mu sync.Mutex
	var sent string
	e := c4SrvEnv(t, c4SrvWhen(map[string]func(http.ResponseWriter, *http.Request){
		"PUT /apis/apps/v1/namespaces/default/deployments/web": func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			sent = string(b)
			mu.Unlock()
			_, _ = w.Write(b)
		},
	}), nil, nil)
	y := "apiVersion: apps/v1\nkind: Deployment\nmetadata:\n  name: web\n  namespace: default\n  resourceVersion: \"5\"\nspec:\n  replicas: 2\nstatus:\n  replicas: 7\n"
	w := e.do("PUT", "/api/object/apps/v1/deployments/default/web", applyBody(y), true)
	mu.Lock()
	defer mu.Unlock()
	if w.Code != 200 || sent == "" || strings.Contains(sent, `"status"`) || !strings.Contains(sent, `"replicas":2`) {
		t.Fatalf("%d %s sent %s", w.Code, w.Body, sent)
	}
}

func TestC4Srv_DeleteAndRevealAnswers(t *testing.T) {
	var mu sync.Mutex
	var deleted []string
	e := c4SrvEnv(t, c4SrvWhen(map[string]func(http.ResponseWriter, *http.Request){
		"DELETE /api/v1/namespaces/default/pods/x": func(w http.ResponseWriter, r *http.Request) {
			b, _ := io.ReadAll(r.Body)
			mu.Lock()
			deleted = append(deleted, string(b))
			mu.Unlock()
			io.WriteString(w, `{"kind":"Status","status":"Success"}`)
		},
	}), nil, nil, "--feature-secret-reveal")
	if w := e.do("DELETE", "/api/object/_/v1/pods/default/x", `{"force":true}`, true); w.Code != 200 {
		t.Fatalf("force delete: %d %s", w.Code, w.Body)
	}
	mu.Lock()
	if len(deleted) != 1 || !strings.Contains(deleted[0], `"gracePeriodSeconds":0`) {
		t.Errorf("delete bodies %q", deleted)
	}
	mu.Unlock()
	for _, target := range []string{
		"/api/object/_/v1/secrets/default/odd?reveal=true&format=xml",
	} {
		w := e.do("GET", target, "", false)
		if w.Code != 400 || errorCode(t, w) != "bad_request" {
			t.Errorf("%s: %d %s", target, w.Code, w.Body)
		}
	}
}

// ---- the actions that need the cluster to fail ----

func c4SrvDeployJSON(paused bool) string {
	return fmt.Sprintf(`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web","namespace":"default","uid":"dep-uid","annotations":{"deployment.kubernetes.io/revision":"2"}},"spec":{"paused":%t,"selector":{"matchLabels":{"app":"web"}},"template":%s}}`, paused, tmplV2)
}

func TestC4Srv_ActionsWhenTheClusterFails(t *testing.T) {
	type answer = func(w http.ResponseWriter, r *http.Request)
	deploy := func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, c4SrvDeployJSON(false)) }
	replicaSets := func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"kind":"ReplicaSetList","metadata":{},"items":[%s,%s]}`, rsJSON("web-1", "1", "dep-uid", tmplV1, ""), rsJSON("web-2", "2", "dep-uid", tmplV2, ""))
	}
	cronJob := func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"apiVersion":"batch/v1","kind":"CronJob","metadata":{"name":"nightly","namespace":"default","uid":"cj"},"spec":{"schedule":"* * * * *","jobTemplate":{"spec":{"template":{"spec":{"containers":[{"name":"main","image":"i"}]}}}}}}`)
	}
	noTemplate := func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"apiVersion":"batch/v1","kind":"CronJob","metadata":{"name":"nightly","namespace":"default","uid":"cj"},"spec":{"schedule":"* * * * *"}}`)
	}
	const (
		depPath = "/apis/apps/v1/namespaces/default/deployments/web"
		rsPath  = "/apis/apps/v1/namespaces/default/replicasets"
		cjPath  = "/apis/batch/v1/namespaces/default/cronjobs/nightly"
	)
	for _, tt := range []struct {
		name    string
		answers map[string]answer
		target  string
		body    string
		status  int
		code    string
	}{
		{"cordon fails", nil, "/api/cordon/_/v1/nodes/_/n1", "", 500, "internal_error"},
		{"drain of a node that cannot be read", nil, "/api/drain/_/v1/nodes/_/n1", "", 500, "internal_error"},
		{"undo cannot read the history", nil, "/api/undo/apps/v1/deployments/default/web", "", 500, "internal_error"},
		{"undo cannot write", map[string]answer{"GET " + depPath: deploy, "GET " + rsPath: replicaSets}, "/api/undo/apps/v1/deployments/default/web", "", 500, "internal_error"},
		{"rollout of nothing is an empty list", map[string]answer{"GET " + depPath: func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, c4SrvDeployJSON(false)) },
			"GET " + rsPath: func(w http.ResponseWriter, _ *http.Request) {
				io.WriteString(w, `{"kind":"ReplicaSetList","metadata":{},"items":[]}`)
			}}, "/api/rollout/apps/v1/deployments/default/web", "", 200, ""},
		{"rollout with a bad path", nil, "/api/rollout/Apps/v1/deployments/default/web", "", 400, "bad_request"},
		{"image with an empty container name", nil, "/api/image/apps/v1/deployments/default/web", `{"containers":[{"name":"","image":"x"}]}`, 400, "bad_request"},
		{"image cannot read the object", nil, "/api/image/apps/v1/deployments/default/web", `{"containers":[{"name":"main","image":"x"}]}`, 500, "internal_error"},
		{"image cannot write", map[string]answer{"GET " + depPath: deploy}, "/api/image/apps/v1/deployments/default/web", `{"containers":[{"name":"main","image":"x:2"}]}`, 500, "internal_error"},
		{"trigger cannot read the CronJob", nil, "/api/trigger/batch/v1/cronjobs/default/nightly", "", 500, "internal_error"},
		{"trigger of a CronJob without a template", map[string]answer{"GET " + cjPath: noTemplate}, "/api/trigger/batch/v1/cronjobs/default/nightly", "", 409, "no_template"},
		{"trigger cannot create the Job", map[string]answer{"GET " + cjPath: cronJob}, "/api/trigger/batch/v1/cronjobs/default/nightly", "", 500, "internal_error"},
		{"suspend fails", nil, "/api/suspend/batch/v1/cronjobs/default/nightly", "", 500, "internal_error"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			answers := map[string]func(http.ResponseWriter, *http.Request){}
			for k, v := range tt.answers {
				answers[k] = v
			}
			e := c4SrvEnv(t, c4SrvWhen(answers), nil, nil)
			method := "POST"
			if strings.HasPrefix(tt.target, "/api/rollout/") {
				method = "GET"
			}
			w := e.do(method, tt.target, tt.body, true)
			if w.Code != tt.status || (tt.code != "" && errorCode(t, w) != tt.code) {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if tt.name == "rollout of nothing is an empty list" && strings.TrimSpace(w.Body.String()) != `{"revisions":[]}` {
				t.Fatalf("body %s", w.Body)
			}
		})
	}
}

func TestC4Srv_UndoWithoutAPreviousRevision(t *testing.T) {
	e := c4SrvEnv(t, c4SrvWhen(map[string]func(http.ResponseWriter, *http.Request){
		"GET /apis/apps/v1/namespaces/default/statefulsets/db": func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"apiVersion":"apps/v1","kind":"StatefulSet","metadata":{"name":"db","namespace":"default","uid":"sts-uid"},"spec":{"selector":{"matchLabels":{"app":"web"}},"template":%s},"status":{"updateRevision":"db-a"}}`, tmplV1)
		},
		"GET /apis/apps/v1/namespaces/default/controllerrevisions": func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprintf(w, `{"kind":"ControllerRevisionList","metadata":{},"items":[%s]}`, crJSON("db-a", 1, tmplV1))
		},
	}), nil, nil)
	w := e.do("POST", "/api/undo/apps/v1/statefulsets/default/db", "", true)
	if w.Code != 409 || errorCode(t, w) != "no_revision" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}

// A protected namespace is refused at gate before any action runs, so the
// action's own check of the Job it creates is a second line: call it directly.
func TestC4Srv_TriggerRefusesAProtectedNamespaceItself(t *testing.T) {
	e := c4SrvEnv(t, c4SrvWhen(map[string]func(http.ResponseWriter, *http.Request){
		"GET /apis/batch/v1/namespaces/vault/cronjobs/nightly": func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"apiVersion":"batch/v1","kind":"CronJob","metadata":{"name":"nightly","namespace":"vault","uid":"cj"},"spec":{"jobTemplate":{"spec":{"template":{"spec":{"containers":[{"name":"main","image":"i"}]}}}}}}`)
		},
	}), nil, nil, "--protected-namespaces=vault")
	r, c := c4SrvCall(t, e, c4SrvEditor, "POST", "/x", "")
	ev := &audit.Event{}
	r = r.WithContext(context.WithValue(r.Context(), eventKey{}, ev))
	tg := target{gvr: kube.GVR{Group: "batch", Version: "v1", Resource: "cronjobs"}, ns: "vault", name: "nightly"}
	err := e.s.triggerCronJob(httptest.NewRecorder(), r, c, tg)
	var rf *refusal
	if !errors.As(err, &rf) || rf.status != 403 || rf.code != "namespace_protected" || ev.Action != audit.ProtectedNamespaceDenied {
		t.Fatalf("%v, audit action %v", err, ev.Action)
	}
}

// ---- drain ----

func TestC4Srv_DrainBlockersMore(t *testing.T) {
	var plan []kube.PlanPod
	for i := range 7 {
		plan = append(plan, kube.PlanPod{Namespace: "default", Name: fmt.Sprintf("p%d", i), Action: kube.PlanRefuse, Reason: "needs force"})
	}
	plan = append(plan, kube.PlanPod{Namespace: "default", Name: "fine", Action: kube.PlanEvict})
	err := drainBlockers(plan, "nothing was changed. ")
	var rf *refusal
	if !errors.As(err, &rf) || rf.status != 409 || !strings.Contains(rf.msg, "default/p4: needs force. and 2 more") || strings.Contains(rf.msg, "p5") {
		t.Fatalf("%v", err)
	}
	if got := drainBlockers(plan[7:], ""); got != nil {
		t.Fatalf("nothing refused: %v", got)
	}
}

func TestC4Srv_DrainOfAProtectedNodeNeedsItsPods(t *testing.T) {
	// The pods of the node cannot be listed: a drain, a dry run and a cordon (which
	// is the first step of a drain when namespaces are protected) all fail the same.
	e := c4SrvEnv(t, c4SrvWhen(map[string]func(http.ResponseWriter, *http.Request){
		"GET /api/v1/nodes/n1": func(w http.ResponseWriter, _ *http.Request) {
			io.WriteString(w, `{"apiVersion":"v1","kind":"Node","metadata":{"name":"n1"},"spec":{}}`)
		},
	}), nil, nil, "--protected-namespaces=vault")
	for _, tt := range []struct{ target, body string }{
		{"/api/drain/_/v1/nodes/_/n1", `{"dryRun":true}`},
		{"/api/cordon/_/v1/nodes/_/n1", ""},
	} {
		if w := e.do("POST", tt.target, tt.body, true); w.Code != 500 {
			t.Errorf("%s: %d %s", tt.target, w.Code, w.Body)
		}
	}
}

// A pod that cannot be evicted by the drain's options arrives while the node is
// being cordoned: the drain stops with the node cordoned.
func TestC4Srv_DrainStopsWhenABlockingPodArrivesDuringTheCordon(t *testing.T) {
	e, api := newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false")
	api.add("default", "web-1", "ReplicaSet", "")
	inner := api.srv.Config.Handler
	api.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner.ServeHTTP(w, r)
		if r.Method == http.MethodPatch && r.URL.Path == "/api/v1/nodes/n1" {
			api.add("default", "bare", "", "")
		}
	})
	w := e.do("POST", "/api/drain/"+nodePath, "", true)
	if w.Code != 409 || errorCode(t, w) != "drain_blocked" || !strings.Contains(w.Body.String(), "the node is cordoned and no pod was evicted") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	lines := actionAudit(e)
	if len(lines) != 1 || !strings.Contains(lines[0], "node_drain failure") || !strings.Contains(lines[0], "blocked=default/bare") {
		t.Fatalf("audit %q", lines)
	}
}

func c4SrvShortDrainTimers(t *testing.T) {
	t.Helper()
	oldR, oldH := drainRecheck, drainHeartbeat
	t.Cleanup(func() { drainRecheck, drainHeartbeat = oldR, oldH })
	drainRecheck, drainHeartbeat = 0, 0
}

func TestC4Srv_DrainChecksTheSessionAndSendsHeartbeats(t *testing.T) {
	const drain = "/api/drain/" + nodePath
	t.Run("a session that ended stops the drain", func(t *testing.T) {
		c4SrvShortDrainTimers(t)
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false")
		api.add("default", "web-1", "ReplicaSet", "")
		api.pdb["web-1"] = -1
		e.s.recheck = func(*http.Request) error { return errors.New("the login was revoked") }
		a := readDrain(t, e.do("POST", drain, `{"timeoutSeconds":30}`, true))
		if *a.done.OK || !strings.Contains(a.done.Message, "the session ended") {
			t.Fatalf("done %+v", a.done)
		}
		if lines := actionAudit(e); len(lines) != 2 || !strings.Contains(lines[1], "reason=session_end") {
			t.Fatalf("audit %q", lines)
		}
	})
	t.Run("a quiet drain says it is alive and keeps checking a good session", func(t *testing.T) {
		c4SrvShortDrainTimers(t)
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false")
		api.add("default", "web-1", "ReplicaSet", "")
		api.pdb["web-1"] = -1
		var checks int
		var mu sync.Mutex
		e.s.recheck = func(*http.Request) error { mu.Lock(); checks++; mu.Unlock(); return nil }
		a := readDrain(t, e.do("POST", drain, `{"timeoutSeconds":1}`, true))
		alive := 0
		for _, l := range a.lines {
			if l.Type == "alive" {
				alive++
			}
		}
		mu.Lock()
		defer mu.Unlock()
		if alive == 0 || checks == 0 || *a.done.OK || !strings.Contains(a.done.Message, "timed out after 1s") {
			t.Fatalf("alive %d, checks %d, done %+v", alive, checks, a.done)
		}
	})
}

func TestC4Srv_DrainWhoseEvictionHasNoClearAnswerIsUnknown(t *testing.T) {
	e, api := newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false")
	api.add("default", "flaky", "ReplicaSet", "")
	inner := api.srv.Config.Handler
	api.srv.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/flaky/eviction") {
			// The connection breaks after the request arrived.
			conn, _, err := http.NewResponseController(w).Hijack()
			if err == nil {
				_ = conn.Close()
			}
			return
		}
		inner.ServeHTTP(w, r)
	})
	a := readDrain(t, e.do("POST", "/api/drain/"+nodePath, `{"timeoutSeconds":1}`, true))
	if *a.done.OK {
		t.Fatalf("done %+v", a.done)
	}
	var got string
	for _, r := range *a.done.Results {
		got = r.Status
	}
	lines := actionAudit(e)
	if got != kube.DrainUnknown || len(lines) != 2 || !strings.HasPrefix(lines[1], "node_drain unknown") {
		t.Fatalf("status %q, audit %q", got, lines)
	}
}
