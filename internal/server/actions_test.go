package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// actionsAPI is a fake API server with one node, its pods, a Deployment and a
// StatefulSet with two revisions each, and a CronJob.
type actionsAPI struct {
	srv *httptest.Server
	mu  sync.Mutex
	// writes holds "METHOD path content-type" of every state-changing call.
	writes []string
	bodies []string
	pods   map[string]string // uid -> pod JSON, on node n1
	// pdb[name] is how many evictions of that pod are refused first (-1: all).
	pdb map[string]int
	// afterCordon is added to the node when it is cordoned.
	afterCordon string
	cordoned    bool
	// refused, if set, is called on every refused eviction.
	refused func()
}

func (a *actionsAPI) calls() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.writes)
}

func (a *actionsAPI) body(i int) string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.bodies[i]
}

func podJSON(ns, name, ownerKind, extra string) string {
	owner := ""
	if ownerKind != "" {
		owner = fmt.Sprintf(`,"ownerReferences":[{"kind":%q,"name":"own","uid":"o1","controller":true}]`, ownerKind)
	}
	if extra != "" {
		extra = "," + extra
	}
	return fmt.Sprintf(`{"apiVersion":"v1","kind":"Pod","metadata":{"name":%q,"namespace":%q,"uid":"uid-%s"%s},"spec":{"nodeName":"n1"%s},"status":{"phase":"Running"}}`, name, ns, name, owner, extra)
}

func (a *actionsAPI) add(ns, name, ownerKind, extra string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.pods["uid-"+name] = podJSON(ns, name, ownerKind, extra)
}

const (
	tmplV1 = `{"metadata":{"labels":{"app":"web"}},"spec":{"containers":[{"name":"main","image":"img:1"}]}}`
	tmplV2 = `{"metadata":{"labels":{"app":"web"}},"spec":{"containers":[{"name":"main","image":"img:2"}]}}`
)

func rsJSON(name, rev, uid, tmpl, cause string) string {
	t := strings.Replace(tmpl, `"app":"web"`, `"app":"web","pod-template-hash":"`+name+`"`, 1)
	return fmt.Sprintf(`{"metadata":{"name":%q,"creationTimestamp":"2026-01-0%sT00:00:00Z","annotations":{"deployment.kubernetes.io/revision":%q,"kubernetes.io/change-cause":%q,"deployment.kubernetes.io/desired-replicas":"9"},"ownerReferences":[{"kind":"Deployment","uid":%q,"controller":true}]},"spec":{"template":%s}}`, name, rev, rev, cause, uid, t)
}

func crJSON(name string, rev int, tmpl string) string {
	t := strings.Replace(tmpl, `{`, `{"$patch":"replace",`, 1)
	return fmt.Sprintf(`{"metadata":{"name":%q,"ownerReferences":[{"kind":"StatefulSet","uid":"sts-uid","controller":true}]},"revision":%d,"data":{"spec":{"template":%s}}}`, name, rev, t)
}

func newActionsAPI(t *testing.T) *actionsAPI {
	a := &actionsAPI{pods: map[string]string{}, pdb: map[string]int{}}
	status := func(w http.ResponseWriter, code int, reason, msg string) {
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "code": code, "reason": reason, "message": msg})
	}
	deploy := func(name string, paused bool) string {
		return fmt.Sprintf(`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":%q,"namespace":"default","uid":"dep-uid","annotations":{"deployment.kubernetes.io/revision":"2","note":"new"}},"spec":{"paused":%t,"selector":{"matchLabels":{"app":"web"}},"template":%s}}`, name, paused, tmplV2)
	}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		switch p {
		case "/api":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[
				{"resource":"pods","responseKind":{"kind":"Pod"},"scope":"Namespaced","verbs":["list"]},
				{"resource":"configmaps","responseKind":{"kind":"ConfigMap"},"scope":"Namespaced","verbs":["list"]},
				{"resource":"nodes","responseKind":{"kind":"Node"},"scope":"Cluster","verbs":["list"]}]}]}]}`)
			return
		case "/apis":
			io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{"name":"apps"},"versions":[{"version":"v1","resources":[
				{"resource":"deployments","responseKind":{"kind":"Deployment"},"scope":"Namespaced","verbs":["list"]},
				{"resource":"statefulsets","responseKind":{"kind":"StatefulSet"},"scope":"Namespaced","verbs":["list"]},
				{"resource":"daemonsets","responseKind":{"kind":"DaemonSet"},"scope":"Namespaced","verbs":["list"]}]}]},
				{"metadata":{"name":"batch"},"versions":[{"version":"v1","resources":[
				{"resource":"cronjobs","responseKind":{"kind":"CronJob"},"scope":"Namespaced","verbs":["list"]},
				{"resource":"jobs","responseKind":{"kind":"Job"},"scope":"Namespaced","verbs":["list"]}]}]}]}`)
			return
		}
		b, _ := io.ReadAll(r.Body)
		a.mu.Lock()
		defer a.mu.Unlock()
		if r.Method != http.MethodGet {
			a.writes = append(a.writes, r.Method+" "+p+" "+r.Header.Get("Content-Type"))
			a.bodies = append(a.bodies, string(b))
		}
		if strings.Contains(p, "/forbidden") && r.Method != http.MethodGet {
			status(w, 403, "Forbidden", "forbidden by RBAC")
			return
		}
		switch {
		case r.Method == http.MethodPost && strings.HasSuffix(p, "/eviction"):
			parts := strings.Split(p, "/")
			name := parts[len(parts)-2]
			if n := a.pdb[name]; n != 0 {
				if n > 0 {
					a.pdb[name] = n - 1
				}
				if a.refused != nil {
					a.refused()
				}
				status(w, 429, "TooManyRequests", "Cannot evict pod as it would violate the pod's disruption budget.")
				return
			}
			if name == "denied" {
				status(w, 403, "Forbidden", "pods/eviction is forbidden")
				return
			}
			delete(a.pods, "uid-"+name)
			w.WriteHeader(201)
			io.WriteString(w, `{"kind":"Status","status":"Success"}`)
		case r.Method == http.MethodPatch && p == "/api/v1/nodes/n1":
			a.cordoned = strings.Contains(string(b), "true")
			if a.cordoned && a.afterCordon != "" {
				ns, name, _ := strings.Cut(a.afterCordon, "/")
				a.pods["uid-"+name] = podJSON(ns, name, "ReplicaSet", "")
			}
			io.WriteString(w, `{"kind":"Node"}`)
		case r.Method == http.MethodPatch || r.Method == http.MethodPost:
			io.WriteString(w, `{"kind":"Object"}`)
		case p == "/api/v1/nodes/n1" || p == "/api/v1/nodes/forbidden":
			fmt.Fprintf(w, `{"apiVersion":"v1","kind":"Node","metadata":{"name":%q},"spec":{"unschedulable":%t}}`, p[strings.LastIndex(p, "/")+1:], a.cordoned)
		case p == "/api/v1/pods":
			if r.URL.Query().Get("fieldSelector") == "" {
				status(w, 400, "BadRequest", "expected a field selector")
				return
			}
			items := []string{}
			for _, v := range a.pods {
				items = append(items, v)
			}
			fmt.Fprintf(w, `{"kind":"PodList","metadata":{},"items":[%s]}`, strings.Join(items, ","))
		case p == "/apis/apps/v1/namespaces/default/deployments/web":
			io.WriteString(w, deploy("web", false))
		case p == "/apis/apps/v1/namespaces/default/deployments/paused":
			io.WriteString(w, deploy("paused", true))
		case p == "/apis/apps/v1/namespaces/default/replicasets":
			if r.URL.Query().Get("labelSelector") != "app=web" {
				status(w, 400, "BadRequest", "selector "+r.URL.Query().Get("labelSelector"))
				return
			}
			fmt.Fprintf(w, `{"kind":"ReplicaSetList","metadata":{},"items":[%s,%s,%s]}`,
				rsJSON("web-1", "1", "dep-uid", tmplV1, "first"), rsJSON("web-2", "2", "dep-uid", tmplV2, ""), rsJSON("other", "7", "someone-else", tmplV1, ""))
		case p == "/apis/apps/v1/namespaces/default/statefulsets/db":
			fmt.Fprintf(w, `{"apiVersion":"apps/v1","kind":"StatefulSet","metadata":{"name":"db","namespace":"default","uid":"sts-uid"},"spec":{"selector":{"matchLabels":{"app":"web"}},"template":%s},"status":{"updateRevision":"db-b"}}`, tmplV2)
		case p == "/apis/apps/v1/namespaces/default/controllerrevisions":
			fmt.Fprintf(w, `{"kind":"ControllerRevisionList","metadata":{},"items":[%s,%s]}`, crJSON("db-a", 1, tmplV1), crJSON("db-b", 2, tmplV2))
		case p == "/api/v1/namespaces/default/pods/web-0":
			io.WriteString(w, `{"apiVersion":"v1","kind":"Pod","metadata":{"name":"web-0","namespace":"default"},"spec":{"initContainers":[{"name":"init","image":"i:1"}],"containers":[{"name":"main","image":"m:1"}]}}`)
		case strings.HasPrefix(p, "/apis/batch/v1/namespaces/") && strings.Contains(p, "/cronjobs/"):
			parts := strings.Split(p, "/")
			ns, name := parts[5], parts[7]
			fmt.Fprintf(w, `{"apiVersion":"batch/v1","kind":"CronJob","metadata":{"name":%q,"namespace":%q,"uid":"cj-uid"},"spec":{"schedule":"0 0 * * *","jobTemplate":{"metadata":{"labels":{"job":"x"},"annotations":{"a":"b"}},"spec":{"template":{"spec":{"restartPolicy":"Never","containers":[{"name":"main","image":"img:1"}]}}}}}}`, name, ns)
		default:
			status(w, 404, "NotFound", "not found: "+p)
		}
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func newActionsEnv(t *testing.T, wa *writeAuth, flags ...string) (*writeEnv, *actionsAPI) {
	t.Helper()
	api := newActionsAPI(t)
	e := newEnvFor(t, api.srv.URL, false, wa, append([]string{"--rightsizing"}, flags...)...)
	e.s.drainPoll, e.s.drainRetry = 5*time.Millisecond, 10*time.Millisecond
	return e, api
}

// actionAudit is "action outcome resource ns name [detail]" per event.
func actionAudit(e *writeEnv) []string {
	var out []string
	for _, ev := range ended(e.rec) {
		out = append(out, strings.TrimSpace(strings.Join([]string{ev.Action.String(), ev.Outcome.String(), ev.Resource, ev.Namespace, ev.Name, ev.Detail}, " ")))
	}
	return out
}

const (
	nodePath   = "_/v1/nodes/_/n1"
	deployPath = "apps/v1/deployments/default/web"
	cjPath     = "batch/v1/cronjobs/default/nightly"
	podPath    = "_/v1/pods/default/web-0"
)

var actionRequests = []struct {
	verb, path, body, action, resource, ns, name string
}{
	{"cordon", nodePath, "", "node_cordon", "v1/nodes", "", "n1"},
	{"uncordon", nodePath, "", "node_uncordon", "v1/nodes", "", "n1"},
	{"drain", nodePath, `{"dryRun":true}`, "node_drain", "v1/nodes", "", "n1"},
	{"undo", deployPath, `{}`, "rollout_undo", "apps/v1/deployments", "default", "web"},
	{"image", deployPath, `{"containers":[{"name":"main","image":"x:2"}]}`, "set_image", "apps/v1/deployments", "default", "web"},
	{"trigger", cjPath, "", "cronjob_trigger", "batch/v1/cronjobs", "default", "nightly"},
	{"suspend", cjPath, "", "cronjob_suspend", "batch/v1/cronjobs", "default", "nightly"},
	{"resume", cjPath, "", "cronjob_resume", "batch/v1/cronjobs", "default", "nightly"},
	{"rightsize", deployPath, `{"containers":[{"name":"main","requests":{"cpu":"1"}}]}`, "set_resources", "apps/v1/deployments", "default", "web"},
}

// Every new action passes the same gates as the older writes, in the same order,
// and each refusal is one audit line with no call to the cluster.
func TestActionGates(t *testing.T) {
	if len(actionRequests) != len(actionOps) {
		t.Fatalf("%d actions, %d cases", len(actionOps), len(actionRequests))
	}
	for _, a := range actionRequests {
		path := "/api/" + a.verb + "/" + a.path
		target := a.resource + " " + a.ns + " " + a.name
		cases := []struct {
			name   string
			auth   writeAuth
			flags  []string
			csrf   bool
			header string
			status int
			code   string
			audit  string
		}{
			{"csrf", writeAuth{stepUp: true}, []string{"--read-only=false"}, false, "", 403, "csrf_failed", a.action + " denied " + target},
			{"unauthenticated", writeAuth{noID: true}, []string{"--read-only=false"}, true, "", 403, "csrf_failed", a.action + " denied " + target},
			{"read-only", writeAuth{stepUp: true}, nil, true, "", 403, "feature_disabled", "feature_denied denied " + a.resource + "/" + a.verb + " " + a.ns + " " + a.name},
			{"no step-up", writeAuth{}, []string{"--read-only=false"}, true, "", 401, "stepup_required", a.action + " denied " + target},
			// An assistant proposal cannot name any of these.
			{"proposal header", writeAuth{stepUp: true}, []string{"--read-only=false"}, true, "abc123", 400, "bad_request", a.action + " failure " + target},
		}
		for _, c := range cases {
			t.Run(a.verb+": "+c.name, func(t *testing.T) {
				e, api := newActionsEnv(t, &c.auth, c.flags...)
				r := httptest.NewRequest("POST", path, strings.NewReader(a.body))
				r.Host, r.RemoteAddr = "127.0.0.1:8080", "192.0.2.7:5555"
				if a.body != "" {
					r.Header.Set("Content-Type", "application/json")
				}
				if c.csrf {
					r.Header.Set("X-CSRF-Token", "tok")
				}
				if c.header != "" {
					r.Header.Set(proposalHeader, c.header)
				}
				w := httptest.NewRecorder()
				e.s.Handler().ServeHTTP(w, r)
				if w.Code != c.status || errorCode(t, w) != c.code {
					t.Fatalf("got %d %s, want %d %s", w.Code, w.Body, c.status, c.code)
				}
				if got := api.calls(); len(got) != 0 {
					t.Fatalf("API writes %q", got)
				}
				// Refusals before the session is known name no cluster.
				tag := " cluster=default"
				if c.name == "csrf" || c.name == "unauthenticated" {
					tag = ""
				}
				want := strings.Join(strings.Fields(c.audit+tag), " ")
				lines := actionAudit(e)
				if len(lines) != 1 || strings.Join(strings.Fields(lines[0]), " ") != want {
					t.Fatalf("audit %q, want %q", lines, want)
				}
			})
		}
		t.Run(a.verb+": GET", func(t *testing.T) {
			e, _ := newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false")
			if w := e.do("GET", path, "", true); w.Code != 405 {
				t.Fatalf("%d", w.Code)
			}
		})
	}
}

func TestActions(t *testing.T) {
	const merge, patch = "application/merge-patch+json", "application/json-patch+json"
	tests := []struct {
		name, verb, path, body string
		status                 int
		code                   string
		writes                 []string
		// sent must all occur in the body of the first write.
		sent  []string
		audit string
	}{
		{name: "cordon", verb: "cordon", path: nodePath, status: 200, writes: []string{"PATCH /api/v1/nodes/n1 " + merge},
			sent: []string{`{"spec":{"unschedulable":true}}`}, audit: "node_cordon success v1/nodes  n1"},
		{name: "uncordon", verb: "uncordon", path: nodePath, status: 200, writes: []string{"PATCH /api/v1/nodes/n1 " + merge},
			sent: []string{`{"spec":{"unschedulable":false}}`}, audit: "node_uncordon success v1/nodes  n1"},
		{name: "cordon: RBAC", verb: "cordon", path: "_/v1/nodes/_/forbidden", status: 403, code: "forbidden",
			writes: []string{"PATCH /api/v1/nodes/forbidden " + merge}, audit: "node_cordon denied v1/nodes  forbidden"},
		{name: "cordon: not a node", verb: "cordon", path: podPath, status: 400, code: "not_a_node", audit: "node_cordon failure v1/pods default web-0"},
		{name: "drain: not a node", verb: "drain", path: podPath, status: 400, code: "not_a_node", audit: "node_drain failure v1/pods default web-0"},
		{name: "drain: grace 0", verb: "drain", path: nodePath, body: `{"gracePeriodSeconds":0}`, status: 400, code: "bad_request", audit: "node_drain failure v1/nodes  n1"},
		{name: "drain: timeout too long", verb: "drain", path: nodePath, body: `{"timeoutSeconds":601}`, status: 400, code: "bad_request", audit: "node_drain failure v1/nodes  n1"},
		{name: "drain: unknown field", verb: "drain", path: nodePath, body: `{"disableEviction":true}`, status: 400, code: "bad_request", audit: "node_drain failure v1/nodes  n1"},

		{name: "undo to the previous revision", verb: "undo", path: deployPath, status: 200,
			writes: []string{"PATCH /apis/apps/v1/namespaces/default/deployments/web " + patch},
			// The template of revision 1 without its hash; the Deployment keeps its own
			// revision annotation and takes the change cause of the revision.
			sent:  []string{`"path":"/metadata/uid","value":"dep-uid"`, `"image":"img:1"`, `"labels":{"app":"web"}`, `"kubernetes.io/change-cause":"first"`, `"deployment.kubernetes.io/revision":"2"`},
			audit: "rollout_undo success apps/v1/deployments default web revision=1"},
		{name: "undo to the current template", verb: "undo", path: deployPath, body: `{"revision":2}`, status: 409, code: "no_change", audit: "rollout_undo failure apps/v1/deployments default web"},
		{name: "undo to a missing revision", verb: "undo", path: deployPath, body: `{"revision":7}`, status: 404, code: "no_revision", audit: "rollout_undo failure apps/v1/deployments default web"},
		{name: "undo: negative", verb: "undo", path: deployPath, body: `{"revision":-1}`, status: 400, code: "bad_request", audit: "rollout_undo failure apps/v1/deployments default web"},
		{name: "undo: paused", verb: "undo", path: "apps/v1/deployments/default/paused", status: 409, code: "paused", audit: "rollout_undo failure apps/v1/deployments default paused"},
		{name: "undo a statefulset", verb: "undo", path: "apps/v1/statefulsets/default/db", body: `{"revision":1}`, status: 200,
			writes: []string{"PATCH /apis/apps/v1/namespaces/default/statefulsets/db application/strategic-merge-patch+json"},
			sent:   []string{`"$patch":"replace"`, `"image":"img:1"`}, audit: "rollout_undo success apps/v1/statefulsets default db revision=1"},
		{name: "undo a cronjob", verb: "undo", path: cjPath, status: 400, code: "not_rollable", audit: "rollout_undo failure batch/v1/cronjobs default nightly"},

		{name: "set image", verb: "image", path: podPath, body: `{"containers":[{"name":"main","image":"m:2"},{"name":"init","image":"i:2","init":true}]}`, status: 200,
			writes: []string{"PATCH /api/v1/namespaces/default/pods/web-0 " + patch},
			sent: []string{`{"op":"test","path":"/spec/containers/0/name","value":"main"}`, `{"op":"replace","path":"/spec/containers/0/image","value":"m:2"}`,
				`{"op":"replace","path":"/spec/initContainers/0/image","value":"i:2"}`},
			audit: "set_image success v1/pods default web-0 containers=2"},
		{name: "set image of a cronjob", verb: "image", path: cjPath, body: `{"containers":[{"name":"main","image":"img:2"}]}`, status: 200,
			writes: []string{"PATCH /apis/batch/v1/namespaces/default/cronjobs/nightly " + patch},
			sent:   []string{`"path":"/spec/jobTemplate/spec/template/spec/containers/0/image"`}, audit: "set_image success batch/v1/cronjobs default nightly containers=1"},
		{name: "set image: unknown container", verb: "image", path: podPath, body: `{"containers":[{"name":"nope","image":"x"}]}`, status: 400, code: "unknown_container", audit: "set_image failure v1/pods default web-0"},
		{name: "set image: init flag matters", verb: "image", path: podPath, body: `{"containers":[{"name":"init","image":"x"}]}`, status: 400, code: "unknown_container", audit: "set_image failure v1/pods default web-0"},
		{name: "set image: space", verb: "image", path: podPath, body: `{"containers":[{"name":"main","image":"a b"}]}`, status: 400, code: "bad_image", audit: "set_image failure v1/pods default web-0"},
		{name: "set image: empty", verb: "image", path: podPath, body: `{"containers":[{"name":"main","image":""}]}`, status: 400, code: "bad_image", audit: "set_image failure v1/pods default web-0"},
		{name: "set image: too long", verb: "image", path: podPath, body: `{"containers":[{"name":"main","image":"` + strings.Repeat("a", 513) + `"}]}`, status: 400, code: "bad_image", audit: "set_image failure v1/pods default web-0"},
		{name: "set image: twice", verb: "image", path: podPath, body: `{"containers":[{"name":"main","image":"a"},{"name":"main","image":"b"}]}`, status: 400, code: "bad_request", audit: "set_image failure v1/pods default web-0"},
		{name: "set image: none", verb: "image", path: podPath, body: `{"containers":[]}`, status: 400, code: "bad_request", audit: "set_image failure v1/pods default web-0"},
		{name: "set image of a job", verb: "image", path: "batch/v1/jobs/default/j", body: `{"containers":[{"name":"main","image":"a"}]}`, status: 400, code: "not_supported", audit: "set_image failure batch/v1/jobs default j"},

		{name: "suspend", verb: "suspend", path: cjPath, status: 200, writes: []string{"PATCH /apis/batch/v1/namespaces/default/cronjobs/nightly " + merge},
			sent: []string{`{"spec":{"suspend":true}}`}, audit: "cronjob_suspend success batch/v1/cronjobs default nightly"},
		{name: "resume", verb: "resume", path: cjPath, status: 200, writes: []string{"PATCH /apis/batch/v1/namespaces/default/cronjobs/nightly " + merge},
			sent: []string{`{"spec":{"suspend":false}}`}, audit: "cronjob_resume success batch/v1/cronjobs default nightly"},
		{name: "suspend a deployment", verb: "suspend", path: deployPath, status: 400, code: "not_a_cronjob", audit: "cronjob_suspend failure apps/v1/deployments default web"},
		{name: "trigger a deployment", verb: "trigger", path: deployPath, status: 400, code: "not_a_cronjob", audit: "cronjob_trigger failure apps/v1/deployments default web"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e, api := newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false")
			w := e.do("POST", "/api/"+tt.verb+"/"+tt.path, tt.body, true)
			if w.Code != tt.status || (tt.code != "" && errorCode(t, w) != tt.code) {
				t.Fatalf("got %d %s, want %d %s", w.Code, w.Body, tt.status, tt.code)
			}
			if got := api.calls(); !slices.Equal(got, tt.writes) {
				t.Fatalf("writes %q, want %q", got, tt.writes)
			}
			for _, s := range tt.sent {
				if !strings.Contains(api.body(0), s) {
					t.Fatalf("sent %s, lacks %s", api.body(0), s)
				}
			}
			// Nothing of the current template's ReplicaSet bookkeeping comes back.
			if tt.name == "undo to the previous revision" {
				for _, bad := range []string{"pod-template-hash", `"note"`, "desired-replicas"} {
					if strings.Contains(api.body(0), bad) {
						t.Fatalf("sent %s, has %s", api.body(0), bad)
					}
				}
			}
			want := strings.Join(strings.Fields(tt.audit+" cluster=default"), " ")
			lines := actionAudit(e)
			if len(lines) != 1 || strings.Join(strings.Fields(lines[0]), " ") != want {
				t.Fatalf("audit %q, want %q", lines, want)
			}
		})
	}
}

func TestTriggerCronJob(t *testing.T) {
	e, api := newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false")
	long := strings.Repeat("a", 60)
	w := e.do("POST", "/api/trigger/batch/v1/cronjobs/default/"+long, "", true)
	var res struct{ Job string }
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if w.Code != 200 || len(res.Job) != 63 || !strings.HasPrefix(res.Job, strings.Repeat("a", 50)+"-manual-") {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if got := api.calls(); !slices.Equal(got, []string{"POST /apis/batch/v1/namespaces/default/jobs application/json"}) {
		t.Fatalf("writes %q", got)
	}
	var job struct {
		Metadata struct {
			Name, Namespace string
			Labels          map[string]string
			Annotations     map[string]string
			OwnerReferences []struct {
				Kind, Name, UID string
				Controller      bool
			} `json:"ownerReferences"`
		}
		Spec map[string]any
	}
	if err := json.Unmarshal([]byte(api.body(0)), &job); err != nil {
		t.Fatal(err)
	}
	m := job.Metadata
	if m.Name != res.Job || m.Namespace != "default" || m.Labels["job"] != "x" || m.Annotations["a"] != "b" ||
		m.Annotations["cronjob.kubernetes.io/instantiate"] != "manual" || len(m.OwnerReferences) != 1 ||
		m.OwnerReferences[0].Kind != "CronJob" || m.OwnerReferences[0].UID != "cj-uid" || !m.OwnerReferences[0].Controller || job.Spec["template"] == nil {
		t.Fatalf("job %s", api.body(0))
	}
	if lines := actionAudit(e); len(lines) != 1 || !strings.HasSuffix(lines[0], "job="+res.Job+" cluster=default") {
		t.Fatalf("audit %q", lines)
	}
}

func TestRolloutHistory(t *testing.T) {
	// A read: works on a read-only server, without a step-up.
	e, api := newActionsEnv(t, &writeAuth{})
	w := e.do("GET", "/api/rollout/"+deployPath, "", false)
	var res rolloutAnswer
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if w.Code != 200 || len(res.Revisions) != 2 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	cur, old := res.Revisions[0], res.Revisions[1]
	if cur.Revision != 2 || !cur.Current || old.Revision != 1 || old.Current || old.ChangeCause != "first" || old.Name != "web-1" ||
		old.Created != "2026-01-01T00:00:00Z" || len(old.Images) != 1 || old.Images[0] != (kube.RevisionImage{Name: "main", Image: "img:1"}) {
		t.Fatalf("history %s", w.Body)
	}
	w = e.do("GET", "/api/rollout/apps/v1/statefulsets/default/db", "", false)
	_ = json.Unmarshal(w.Body.Bytes(), &res)
	if w.Code != 200 || len(res.Revisions) != 2 || !res.Revisions[0].Current || res.Revisions[1].Images[0].Image != "img:1" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	for path, code := range map[string]string{
		"/api/rollout/" + cjPath:                     "not_rollable",
		"/api/rollout/apps/v1/deployments/_/web":     "bad_request",
		"/api/rollout/apps/v1/deployments/default/x": "not_found",
	} {
		if w := e.do("GET", path, "", false); errorCode(t, w) != code {
			t.Fatalf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	if w := e.do("POST", "/api/rollout/"+deployPath, "", true); w.Code != 405 {
		t.Fatalf("POST %d", w.Code)
	}
	if len(api.calls()) != 0 || len(ended(e.rec)) != 0 {
		t.Fatalf("a read wrote %q %q", api.calls(), actionAudit(e))
	}
}

type drainAnswer struct {
	lines []drainLine
	done  drainLine
}

func readDrain(t *testing.T, w *httptest.ResponseRecorder) drainAnswer {
	t.Helper()
	if w.Code != 200 || w.Header().Get("Content-Type") != "application/x-ndjson" {
		t.Fatalf("%d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	var a drainAnswer
	dec := json.NewDecoder(w.Body)
	for dec.More() {
		var l drainLine
		if err := dec.Decode(&l); err != nil {
			t.Fatal(err)
		}
		a.lines = append(a.lines, l)
	}
	if len(a.lines) < 2 || a.lines[0].Type != "start" || a.lines[len(a.lines)-1].Type != "done" {
		t.Fatalf("stream %+v", a.lines)
	}
	a.done = a.lines[len(a.lines)-1]
	return a
}

func drainFixture(api *actionsAPI) {
	api.add("default", "web-1", "ReplicaSet", "")
	api.add("default", "web-2", "ReplicaSet", "")
	api.add("kube-system", "proxy", "DaemonSet", "")
	api.mu.Lock()
	api.pods["uid-static"] = strings.Replace(podJSON("kube-system", "static", "Node", ""), `"uid":"uid-static"`, `"uid":"uid-static","annotations":{"kubernetes.io/config.mirror":"x"}`, 1)
	api.mu.Unlock()
}

func TestDrain(t *testing.T) {
	const drain = "/api/drain/" + nodePath
	rw := "--read-only=false"
	cordon := "PATCH /api/v1/nodes/n1 application/merge-patch+json"
	evict := func(ns, name string) string {
		return "POST /api/v1/namespaces/" + ns + "/pods/" + name + "/eviction application/json"
	}

	t.Run("dry run changes nothing", func(t *testing.T) {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		drainFixture(api)
		api.add("default", "lonely", "", `"volumes":[{"name":"v","emptyDir":{}}]`)
		w := e.do("POST", drain, `{"dryRun":true}`, true)
		var res struct{ Pods []kube.PlanPod }
		_ = json.Unmarshal(w.Body.Bytes(), &res)
		got := map[string]string{}
		for _, p := range res.Pods {
			got[p.Name] = p.Action
		}
		want := map[string]string{"web-1": "evict", "web-2": "evict", "proxy": "skip", "static": "skip", "lonely": "refuse"}
		if w.Code != 200 || fmt.Sprint(got) != fmt.Sprint(want) {
			t.Fatalf("%d %v", w.Code, got)
		}
		if len(api.calls()) != 0 {
			t.Fatalf("writes %q", api.calls())
		}
		if lines := actionAudit(e); !slices.Equal(lines, []string{"node_drain success v1/nodes  n1 dryrun cluster=default"}) {
			t.Fatalf("audit %q", lines)
		}
	})

	t.Run("refused before the cordon", func(t *testing.T) {
		for body, why := range map[string]string{
			"":                           "needs force",
			`{"force":true}`:             "emptyDir",
			`{"ignoreDaemonSets":false}`: "ignore DaemonSets",
		} {
			e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
			drainFixture(api)
			api.add("default", "lonely", "", `"volumes":[{"name":"v","emptyDir":{}}]`)
			w := e.do("POST", drain, body, true)
			if w.Code != 409 || errorCode(t, w) != "drain_blocked" || !strings.Contains(w.Body.String(), why) || !strings.Contains(w.Body.String(), "nothing was changed") {
				t.Fatalf("%s: %d %s", body, w.Code, w.Body)
			}
			if len(api.calls()) != 0 {
				t.Fatalf("writes %q", api.calls())
			}
			if lines := actionAudit(e); len(lines) != 1 || !strings.HasPrefix(lines[0], "node_drain failure v1/nodes  n1 blocked=default/") {
				t.Fatalf("audit %q", lines)
			}
		}
	})

	t.Run("evicts the pods, retrying a disruption budget", func(t *testing.T) {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		drainFixture(api)
		api.pdb["web-2"] = 2
		w := e.do("POST", drain, `{"gracePeriodSeconds":7}`, true)
		a := readDrain(t, w)
		if a.done.OK == nil || !*a.done.OK || a.done.Results == nil || len(*a.done.Results) != 2 {
			t.Fatalf("done %+v", a.done)
		}
		blocked := slices.ContainsFunc(a.lines, func(l drainLine) bool {
			return l.Pod != nil && l.Pod.Name == "web-2" && l.Pod.Status == "blocked" && strings.Contains(l.Pod.Message, "disruption budget")
		})
		if !blocked {
			t.Fatalf("the refusal was not reported: %+v", a.lines)
		}
		// Each retry is reported, with its number.
		again := slices.ContainsFunc(a.lines, func(l drainLine) bool {
			return l.Pod != nil && l.Pod.Name == "web-2" && l.Pod.Attempt == 2 && strings.Contains(l.Pod.Message, "attempt 2, next in")
		})
		if !again {
			t.Fatalf("the retry was not reported: %+v", a.lines)
		}
		calls := api.calls()
		if calls[0] != cordon || calls[1] != evict("default", "web-1") || len(calls) != 5 {
			t.Fatalf("writes %q", calls)
		}
		for _, s := range []string{`"apiVersion":"policy/v1"`, `"kind":"Eviction"`, `"gracePeriodSeconds":7`, `"uid":"uid-web-1"`} {
			if !strings.Contains(api.body(1), s) {
				t.Fatalf("eviction %s lacks %s", api.body(1), s)
			}
		}
		if lines := actionAudit(e); !slices.Equal(lines, []string{"node_drain unknown v1/nodes  n1 start pods=4 cluster=default", "node_drain success v1/nodes  n1 evicted=2 of=2 skipped=2 cluster=default"}) {
			t.Fatalf("audit %q", lines)
		}
	})

	t.Run("times out on a disruption budget", func(t *testing.T) {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		drainFixture(api)
		api.pdb["web-2"] = -1
		a := readDrain(t, e.do("POST", drain, `{"timeoutSeconds":1}`, true))
		if *a.done.OK || !strings.Contains(a.done.Message, "timed out after 1s") || !strings.Contains(a.done.Message, "stays cordoned") {
			t.Fatalf("done %+v", a.done)
		}
		got := map[string]string{}
		for _, r := range *a.done.Results {
			got[r.Name] = r.Status
		}
		if got["web-1"] != "evicted" || got["web-2"] != "blocked" {
			t.Fatalf("results %v", got)
		}
		if lines := actionAudit(e); !slices.Equal(lines, []string{"node_drain unknown v1/nodes  n1 start pods=4 cluster=default", "node_drain failure v1/nodes  n1 evicted=1 of=2 skipped=2 reason=timeout left=default/web-2 cluster=default"}) {
			t.Fatalf("audit %q", lines)
		}
	})

	t.Run("a cancelled request stops evicting", func(t *testing.T) {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		api.add("default", "web-1", "ReplicaSet", "")
		api.pdb["web-1"] = -1
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		// Cancelled once the drain is evicting: a fixed delay can end it before it
		// starts on a loaded machine, and then the request fails another way.
		api.refused = cancel
		r := httptest.NewRequestWithContext(ctx, "POST", drain, nil)
		r.Host, r.RemoteAddr = "127.0.0.1:8080", "192.0.2.7:5555"
		r.Header.Set("X-CSRF-Token", "tok")
		w := httptest.NewRecorder()
		start := time.Now()
		e.s.Handler().ServeHTTP(w, r)
		if time.Since(start) > 10*time.Second {
			t.Fatal("the drain did not stop")
		}
		a := readDrain(t, w)
		if *a.done.OK || !strings.Contains(a.done.Message, "cancelled") {
			t.Fatalf("done %+v", a.done)
		}
		if lines := actionAudit(e); len(lines) != 2 || !strings.HasPrefix(lines[1], "node_drain failure") || !strings.Contains(lines[1], "reason=cancelled") {
			t.Fatalf("audit %q", lines)
		}
	})

	t.Run("shutdown stops it", func(t *testing.T) {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		api.add("default", "web-1", "ReplicaSet", "")
		api.pdb["web-1"] = -1
		time.AfterFunc(100*time.Millisecond, e.s.stop)
		a := readDrain(t, e.do("POST", drain, "", true))
		if *a.done.OK || !strings.Contains(a.done.Message, "shutting down") {
			t.Fatalf("done %+v", a.done)
		}
	})

	t.Run("progress arrives while it runs, and a client that leaves ends it", func(t *testing.T) {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		api.add("default", "web-1", "ReplicaSet", "")
		api.add("default", "web-2", "ReplicaSet", "")
		api.pdb["web-1"], api.pdb["web-2"] = -1, -1
		// A real server: the lines must be flushed through every middleware, and
		// the drain must outlast the server's read and write timeouts.
		const short = 300 * time.Millisecond
		srv := httptest.NewUnstartedServer(e.s.Handler())
		srv.Config.ReadTimeout, srv.Config.WriteTimeout = short, short
		srv.Start()
		defer srv.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		r, err := http.NewRequestWithContext(ctx, "POST", srv.URL+drain, strings.NewReader(`{"timeoutSeconds":60}`))
		if err != nil {
			t.Fatal(err)
		}
		r.Host = "127.0.0.1:8080"
		r.Header.Set("X-CSRF-Token", "tok")
		r.Header.Set("Content-Type", "application/json")
		res, err := srv.Client().Do(r)
		if err != nil {
			t.Fatal(err)
		}
		defer res.Body.Close()
		dec := json.NewDecoder(res.Body)
		for _, want := range []string{"start", "pod"} {
			var l drainLine
			if err := dec.Decode(&l); err != nil || l.Type != want {
				t.Fatalf("want a %s line, got %+v %v", want, l, err)
			}
		}
		time.Sleep(2 * short)
		// Only the start line is there: the drain is still running.
		if lines := actionAudit(e); len(lines) != 1 || !strings.Contains(lines[0], "start pods=2") {
			t.Fatalf("the drain ended already: %q", lines)
		}
		// A second drain of the node is refused while this one runs.
		if w := e.do("POST", drain, "", true); w.Code != 409 || errorCode(t, w) != "drain_running" {
			t.Fatalf("second drain %d %s", w.Code, w.Body)
		}
		api.mu.Lock()
		api.pdb["web-1"] = 0
		api.mu.Unlock()
		for {
			var l drainLine
			if err := dec.Decode(&l); err != nil {
				t.Fatalf("no line after the server's write timeout: %v", err)
			}
			if l.Pod != nil && l.Pod.Name == "web-1" && l.Pod.Status == kube.DrainEvicted {
				break
			}
		}
		_ = res.Body.Close()
		ended := func() string {
			for _, l := range actionAudit(e) {
				if strings.Contains(l, "evicted=") {
					return l
				}
			}
			return ""
		}
		for deadline := time.Now().Add(10 * time.Second); ended() == ""; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatal("the drain did not end when the client left")
			}
		}
		if l := ended(); !strings.HasPrefix(l, "node_drain failure") {
			t.Fatalf("audit %q", l)
		}
	})

	t.Run("an uncordon by someone else stops it", func(t *testing.T) {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		api.add("default", "web-1", "ReplicaSet", "")
		api.pdb["web-1"] = -1
		time.AfterFunc(100*time.Millisecond, func() {
			api.mu.Lock()
			api.cordoned = false
			api.mu.Unlock()
		})
		a := readDrain(t, e.do("POST", drain, `{"timeoutSeconds":30}`, true))
		if *a.done.OK || !strings.Contains(a.done.Message, "uncordoned by someone else") || !strings.Contains(a.done.Message, "no longer cordoned") {
			t.Fatalf("done %+v", a.done)
		}
		if lines := actionAudit(e); len(lines) != 2 || !strings.Contains(lines[1], "reason=uncordoned left=default/web-1") {
			t.Fatalf("audit %q", lines)
		}
	})

	t.Run("a refused eviction is a failure", func(t *testing.T) {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		api.add("default", "denied", "ReplicaSet", "")
		a := readDrain(t, e.do("POST", drain, "", true))
		if *a.done.OK || (*a.done.Results)[0].Status != "failed" || !strings.Contains((*a.done.Results)[0].Message, "forbidden") {
			t.Fatalf("done %+v", a.done)
		}
	})

	t.Run("RBAC refuses the cordon", func(t *testing.T) {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		w := e.do("POST", "/api/drain/_/v1/nodes/_/forbidden", "", true)
		if w.Code != 403 || errorCode(t, w) != "forbidden" || len(api.calls()) != 1 {
			t.Fatalf("%d %s %q", w.Code, w.Body, api.calls())
		}
		if lines := actionAudit(e); !slices.Equal(lines, []string{"node_drain denied v1/nodes  forbidden cluster=default"}) {
			t.Fatalf("audit %q", lines)
		}
	})

	t.Run("protected namespace", func(t *testing.T) {
		admin := kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}
		for _, dry := range []string{`{"dryRun":true}`, `{}`} {
			// Even a pod the drain would leave in place counts.
			e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw, "--protected-namespaces=vault")
			api.add("default", "web-1", "ReplicaSet", "")
			api.add("vault", "secret-agent", "DaemonSet", "")
			w := e.do("POST", drain, dry, true)
			if w.Code != 403 || errorCode(t, w) != "namespace_protected" || strings.Contains(w.Body.String(), "secret-agent") || strings.Contains(w.Body.String(), "vault") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if len(api.calls()) != 0 {
				t.Fatalf("writes %q", api.calls())
			}
			if lines := actionAudit(e); len(lines) != 1 || !strings.HasPrefix(lines[0], "protected_namespace_denied denied v1/nodes  n1") {
				t.Fatalf("audit %q", lines)
			}
		}
		e, api := newActionsEnv(t, &writeAuth{stepUp: true, id: &admin}, rw, "--protected-namespaces=vault")
		api.add("vault", "app", "ReplicaSet", "")
		if a := readDrain(t, e.do("POST", drain, "", true)); !*a.done.OK {
			t.Fatalf("admin: %+v", a.done)
		}
	})

	t.Run("system namespaces: kept pods pass, an eviction is refused", func(t *testing.T) {
		// drainFixture's kube-system DaemonSet and static pods stay: allowed.
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		drainFixture(api)
		if w := e.do("POST", drain, `{"dryRun":true}`, true); w.Code != 200 {
			t.Fatalf("kept kube-system pods refused the drain: %d %s", w.Code, w.Body)
		}
		// A kube-system pod the drain would evict (coredns): the plan refuses
		// it, and only a super-admin may drain.
		e, api = newActionsEnv(t, &writeAuth{stepUp: true}, rw)
		api.add("default", "web-1", "ReplicaSet", "")
		api.add("kube-system", "coredns-1", "ReplicaSet", "")
		w := e.do("POST", drain, `{"dryRun":true}`, true)
		if w.Code != 200 || !strings.Contains(w.Body.String(), `"name":"coredns-1","owner":"ReplicaSet/coredns-1","action":"refuse"`) && !strings.Contains(w.Body.String(), "only k9w:super-admin may evict pods of kube-system") {
			t.Fatalf("plan: %d %s", w.Code, w.Body)
		}
		w = e.do("POST", drain, `{}`, true)
		if w.Code != 409 || len(api.calls()) != 0 {
			t.Fatalf("%d %s %q", w.Code, w.Body, api.calls())
		}
	})

	t.Run("a protected pod that arrives during the cordon stops the drain", func(t *testing.T) {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, rw, "--protected-namespaces=vault")
		api.add("default", "web-1", "ReplicaSet", "")
		api.afterCordon = "vault/late"
		w := e.do("POST", drain, "", true)
		if w.Code != 403 || !strings.Contains(w.Body.String(), "stays cordoned") || !slices.Equal(api.calls(), []string{cordon}) {
			t.Fatalf("%d %s %q", w.Code, w.Body, api.calls())
		}
		if lines := actionAudit(e); len(lines) != 1 || !strings.HasPrefix(lines[0], "protected_namespace_denied denied") {
			t.Fatalf("audit %q", lines)
		}
	})
}

// Cordon and uncordon of a node that runs a pod of a protected namespace follow
// the rule of the drain: only k9w:super-admin, with the same refusal and audit line.
func TestCordonProtectedPods(t *testing.T) {
	admin := kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}
	for _, verb := range []string{"cordon", "uncordon"} {
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false", "--protected-namespaces=vault")
		api.add("default", "web-1", "ReplicaSet", "")
		api.add("vault", "secret-agent", "DaemonSet", "")
		w := e.do("POST", "/api/"+verb+"/"+nodePath, "", true)
		if w.Code != 403 || errorCode(t, w) != "namespace_protected" || strings.Contains(w.Body.String(), "secret-agent") || strings.Contains(w.Body.String(), "vault") {
			t.Fatalf("%s: %d %s", verb, w.Code, w.Body)
		}
		if len(api.calls()) != 0 {
			t.Fatalf("%s: writes %q", verb, api.calls())
		}
		if lines := actionAudit(e); len(lines) != 1 || !strings.HasPrefix(lines[0], "protected_namespace_denied denied v1/nodes  n1") {
			t.Fatalf("%s: audit %q", verb, lines)
		}

		// A node without protected pods, and k9w:super-admin, are not affected.
		e, api = newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false", "--protected-namespaces=vault")
		api.add("default", "web-1", "ReplicaSet", "")
		if w := e.do("POST", "/api/"+verb+"/"+nodePath, "", true); w.Code != 200 || len(api.calls()) != 1 {
			t.Fatalf("%s, no protected pod: %d %s", verb, w.Code, w.Body)
		}
		e, api = newActionsEnv(t, &writeAuth{stepUp: true, id: &admin}, "--read-only=false", "--protected-namespaces=vault")
		api.add("vault", "app", "ReplicaSet", "")
		if w := e.do("POST", "/api/"+verb+"/"+nodePath, "", true); w.Code != 200 || len(api.calls()) != 1 {
			t.Fatalf("%s, admin: %d %s", verb, w.Code, w.Body)
		}
	}
}

// A trigger in a protected namespace is refused at the gate like every write.
func TestActionsProtectedNamespace(t *testing.T) {
	for _, a := range actionRequests {
		if a.ns == "" {
			continue
		}
		e, api := newActionsEnv(t, &writeAuth{stepUp: true}, "--read-only=false", "--protected-namespaces=default")
		w := e.do("POST", "/api/"+a.verb+"/"+a.path, a.body, true)
		if w.Code != 403 || errorCode(t, w) != "namespace_protected" || len(api.calls()) != 0 {
			t.Fatalf("%s: %d %s %q", a.verb, w.Code, w.Body, api.calls())
		}
	}
	e, _ := newActionsEnv(t, &writeAuth{}, "--protected-namespaces=default")
	if w := e.do("GET", "/api/rollout/"+deployPath, "", false); errorCode(t, w) != "namespace_protected" {
		t.Fatalf("history: %d %s", w.Code, w.Body)
	}
}

func TestActionAuditNamesAreListed(t *testing.T) {
	for _, op := range actionOps {
		if !slices.Contains(audit.Actions(), op.action.String()) {
			t.Errorf("%s is not in audit.Actions()", op.action)
		}
	}
}

// A long list of pods is cut to fit the audit detail, with what was left out.
func TestFitPods(t *testing.T) {
	pods := []string{"default/" + strings.Repeat("a", 60), "default/" + strings.Repeat("b", 60), "default/" + strings.Repeat("c", 60)}
	got := podList(httptest.NewRequest(http.MethodGet, "/", nil), "blocked=", pods)
	if len(got) > maxDetail || !strings.HasSuffix(got, "more=1") {
		t.Fatalf("%d %q", len(got), got)
	}
	if got := fitPods(" left=", pods, 10); got != "" {
		t.Fatalf("%q", got)
	}
}
