package kube

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// Fake values: the tests check they stay out of what is meant to be masked.
const (
	secretMarker = "s3cr3t-marker-value"
	valuesMarker = "values-marker-pw"
)

type relOpts struct {
	chart, chartVer, app string
	config, values       map[string]any
	manifest, notes      string
	desc                 string
	deps                 []map[string]any
}

// relJSON builds the JSON Helm stores for a release, including fields k9w
// does not read (they must survive a rollback).
func relJSON(ns, name string, ver int, status string, o relOpts) []byte {
	if o.chart == "" {
		o.chart, o.chartVer, o.app = "web", "1.0.0", "2.0"
	}
	chart := map[string]any{
		"metadata":  map[string]any{"name": o.chart, "version": o.chartVer, "appVersion": o.app},
		"values":    o.values,
		"templates": []any{map[string]any{"name": "templates/x.yaml", "data": "eA=="}},
	}
	if o.deps != nil {
		chart["dependencies"] = o.deps
	}
	j, _ := json.Marshal(map[string]any{
		"name": name, "namespace": ns, "version": ver, "manifest": o.manifest, "config": o.config, "chart": chart,
		"info": map[string]any{
			"first_deployed": "2026-11-01T10:00:00Z", "last_deployed": "2026-11-0" + strconv.Itoa(1+ver%9) + "T10:00:00.5Z",
			"status": status, "description": o.desc, "notes": o.notes,
		},
		"hooks": []any{}, "unknown_field": map[string]any{"keep": true},
	})
	return j
}

// relSecret is the Secret object the API server returns for a release.
func relSecret(ns, name string, ver int, status string, o relOpts) map[string]any {
	data := base64.StdEncoding.EncodeToString([]byte(encodeReleaseJSON(relJSON(ns, name, ver, status, o))))
	return map[string]any{
		"apiVersion": "v1", "kind": "Secret", "type": helmSecretType,
		"metadata": map[string]any{
			"name": releaseSecretName(name, ver), "namespace": ns, "resourceVersion": "10",
			"labels": map[string]any{"name": name, "owner": "helm", "status": status, "version": strconv.Itoa(ver)},
		},
		"data": map[string]any{"release": data},
	}
}

type fakeHelmAPI struct {
	t  *testing.T
	mu sync.Mutex
	// secrets by "ns/name".
	secrets map[string]map[string]any
	calls   []string
	bodies  map[string]string
	// status answers for "METHOD path" (e.g. 403 for a PATCH).
	fail  map[string]int
	watch chan string
}

func newFakeHelmAPI(t *testing.T) (*fakeHelmAPI, *Client) {
	a := &fakeHelmAPI{t: t, secrets: map[string]map[string]any{}, bodies: map[string]string{}, fail: map[string]int{}, watch: make(chan string, 16)}
	return a, testClient(t, a)
}

func (a *fakeHelmAPI) put(o map[string]any) {
	m := o["metadata"].(map[string]any)
	a.mu.Lock()
	a.secrets[m["namespace"].(string)+"/"+m["name"].(string)] = o
	a.mu.Unlock()
}

func (a *fakeHelmAPI) del(ns, name string) {
	a.mu.Lock()
	delete(a.secrets, ns+"/"+name)
	a.mu.Unlock()
}

func (a *fakeHelmAPI) secret(ns, name string) map[string]any {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.secrets[ns+"/"+name]
}

func (a *fakeHelmAPI) callList() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return slices.Clone(a.calls)
}

// writes are the calls that change something.
func (a *fakeHelmAPI) writes() []string {
	var out []string
	for _, c := range a.callList() {
		if !strings.HasPrefix(c, "GET ") {
			out = append(out, c)
		}
	}
	return out
}

func fakeStatus(w http.ResponseWriter, code int, reason, msg string) {
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"kind": "Status", "code": code, "reason": reason, "message": msg})
}

var reSecretPath = regexp.MustCompile(`^/api/v1(?:/namespaces/([^/]+))?/secrets(?:/([^/]+))?$`)

func labelsMatch(sel string, labels map[string]any) bool {
	for _, kv := range strings.Split(sel, ",") {
		k, v, _ := strings.Cut(kv, "=")
		if labels[k] != v {
			return false
		}
	}
	return true
}

func (a *fakeHelmAPI) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	p := r.URL.Path
	switch p {
	case "/api":
		io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{},"versions":[{"version":"v1","resources":[
			{"resource":"configmaps","responseKind":{"kind":"ConfigMap"},"scope":"Namespaced","verbs":["list"]},
			{"resource":"secrets","responseKind":{"kind":"Secret"},"scope":"Namespaced","verbs":["list"]},
			{"resource":"services","responseKind":{"kind":"Service"},"scope":"Namespaced","verbs":["list"]}]}]}]}`)
		return
	case "/apis":
		io.WriteString(w, `{"kind":"APIGroupDiscoveryList","items":[{"metadata":{"name":"apps"},"versions":[{"version":"v1","resources":[
			{"resource":"deployments","responseKind":{"kind":"Deployment"},"scope":"Namespaced","verbs":["list"]}]}]}]}`)
		return
	}
	body, _ := io.ReadAll(r.Body)
	call := r.Method + " " + p
	a.mu.Lock()
	a.calls = append(a.calls, call)
	a.bodies[call] = string(body)
	code := a.fail[call]
	a.mu.Unlock()
	if code != 0 {
		fakeStatus(w, code, http.StatusText(code), fmt.Sprintf("%s refused for %s", http.StatusText(code), call))
		return
	}
	m := reSecretPath.FindStringSubmatch(p)
	if m == nil {
		// Any other resource: writes succeed, reads are not found.
		switch r.Method {
		case http.MethodGet:
			fakeStatus(w, 404, "NotFound", "not found")
		case http.MethodPost:
			w.WriteHeader(201)
			w.Write(body)
		default:
			io.WriteString(w, `{}`)
		}
		return
	}
	ns, name := m[1], m[2]
	if r.URL.Query().Get("watch") != "" {
		w.WriteHeader(200)
		w.(http.Flusher).Flush()
		for {
			select {
			case line, ok := <-a.watch:
				if !ok {
					return
				}
				io.WriteString(w, line+"\n")
				w.(http.Flusher).Flush()
			case <-r.Context().Done():
				return
			}
		}
	}
	switch {
	case name == "" && r.Method == http.MethodGet:
		sel := r.URL.Query().Get("labelSelector")
		meta := strings.Contains(r.Header.Get("Accept"), "PartialObjectMetadataList")
		var items []any
		a.mu.Lock()
		keys := make([]string, 0, len(a.secrets))
		for k := range a.secrets {
			keys = append(keys, k)
		}
		slices.Sort(keys)
		for _, k := range keys {
			o := a.secrets[k]
			md := o["metadata"].(map[string]any)
			if (ns != "" && md["namespace"] != ns) || !labelsMatch(sel, md["labels"].(map[string]any)) {
				continue
			}
			if meta {
				items = append(items, map[string]any{"metadata": md})
			} else {
				items = append(items, o)
			}
		}
		a.mu.Unlock()
		_ = json.NewEncoder(w).Encode(map[string]any{"metadata": map[string]any{"resourceVersion": "77"}, "items": items})
	case name == "" && r.Method == http.MethodPost:
		var o map[string]any
		_ = json.Unmarshal(body, &o)
		md := o["metadata"].(map[string]any)
		if a.secret(ns, md["name"].(string)) != nil {
			fakeStatus(w, 409, "AlreadyExists", "already exists")
			return
		}
		md["resourceVersion"] = "1"
		a.put(o)
		w.WriteHeader(201)
		_ = json.NewEncoder(w).Encode(o)
	case name != "" && r.Method == http.MethodGet:
		o := a.secret(ns, name)
		if o == nil {
			fakeStatus(w, 404, "NotFound", "secrets not found")
			return
		}
		_ = json.NewEncoder(w).Encode(o)
	case name != "" && r.Method == http.MethodPut:
		var o map[string]any
		_ = json.Unmarshal(body, &o)
		a.put(o)
		_ = json.NewEncoder(w).Encode(o)
	case name != "" && r.Method == http.MethodDelete:
		if a.secret(ns, name) == nil {
			fakeStatus(w, 404, "NotFound", "secrets not found")
			return
		}
		a.del(ns, name)
		io.WriteString(w, `{}`)
	default:
		fakeStatus(w, 405, "MethodNotAllowed", "no")
	}
}

func TestDecodeReleaseJSON(t *testing.T) {
	j := relJSON("default", "web", 1, "deployed", relOpts{})
	// Helm: base64(gzip); the API server adds its own base64 around it.
	data := base64.StdEncoding.EncodeToString([]byte(encodeReleaseJSON(j)))
	got, err := decodeReleaseJSON(data)
	if err != nil || string(got) != string(j) {
		t.Fatalf("round trip: %v %q", err, got)
	}
	// Helm accepts an uncompressed payload too.
	raw := base64.StdEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString(j)))
	if got, err := decodeReleaseJSON(raw); err != nil || string(got) != string(j) {
		t.Fatalf("raw JSON: %v", err)
	}
	for name, in := range map[string]string{
		"not base64":       "!!!",
		"inner not base64": base64.StdEncoding.EncodeToString([]byte("!!!")),
		"bad gzip":         base64.StdEncoding.EncodeToString([]byte(base64.StdEncoding.EncodeToString([]byte{0x1f, 0x8b, 0x08, 1, 2, 3, 4}))),
	} {
		if _, err := decodeReleaseJSON(in); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}

func TestHelmReleasesLatestPerRelease(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	// Lexicographic order of names is v1, v10, v2: the latest is v10.
	for _, v := range []int{1, 2, 10} {
		st := "superseded"
		if v == 10 {
			st = "deployed"
		}
		a.put(relSecret("default", "web", v, st, relOpts{chartVer: "1." + strconv.Itoa(v) + ".0", chart: "web", app: "2." + strconv.Itoa(v)}))
	}
	a.put(relSecret("default", "db", 1, "failed", relOpts{chart: "postgres", chartVer: "9.0.0", app: "16"}))
	a.put(relSecret("prod", "web", 3, "deployed", relOpts{}))
	// Not a release: wrong name prefix.
	other := relSecret("default", "x", 1, "deployed", relOpts{})
	other["metadata"].(map[string]any)["name"] = "something-else"
	a.put(other)

	rels, rv, err := c.HelmReleases(context.Background(), "")
	if err != nil || rv != "77" {
		t.Fatalf("%v rv=%q", err, rv)
	}
	var got []string
	for _, h := range rels {
		got = append(got, fmt.Sprintf("%s/%s r%d %s %s %s", h.Namespace, h.Name, h.Revision, h.Status, h.Chart, h.AppVersion))
	}
	slices.Sort(got)
	want := []string{
		"default/db r1 failed postgres-9.0.0 16",
		"default/web r10 deployed web-1.10.0 2.10",
		"prod/web r3 deployed web-1.0.0 2.0",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
	// Only the three latest revisions had their payload read.
	gets := 0
	for _, call := range a.callList() {
		if strings.Contains(call, "/secrets/sh.helm") {
			gets++
		}
	}
	if gets != 3 {
		t.Errorf("payload reads: %d, want 3", gets)
	}

	// One namespace.
	rels, _, err = c.HelmReleases(context.Background(), "prod")
	if err != nil || len(rels) != 1 || rels[0].Namespace != "prod" {
		t.Fatalf("prod: %v %v", err, rels)
	}
}

func TestHelmTable(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	a.put(relSecret("default", "web", 2, "deployed", relOpts{}))
	tb, err := c.HelmTable(context.Background(), "default")
	if err != nil || tb.Kind != "Table" || tb.Metadata.ResourceVersion != "77" || len(tb.Rows) != 1 {
		t.Fatalf("%v %+v", err, tb)
	}
	var cols []string
	for _, c := range tb.Columns {
		cols = append(cols, c.Name)
	}
	if strings.Join(cols, ",") != "Name,Revision,Status,Chart,App Version,Age" {
		t.Fatalf("columns %v", cols)
	}
	r := tb.Rows[0]
	var cells []string
	for _, c := range r.Cells {
		cells = append(cells, string(c))
	}
	// Last deployed 2026-11-03: the age is computed from it.
	if strings.Join(cells[:5], ",") != `"web",2,"deployed","web-1.0.0","2.0"` || !regexp.MustCompile(`^"\d+[a-z]`).MatchString(cells[5]) {
		t.Fatalf("cells %v", cells)
	}
	if m := r.Meta(); m.UID != "default/web" || m.Namespace != "default" || m.Name != "web" {
		t.Fatalf("meta %+v", m)
	}
}

func TestHelmListNeedsSecretAccess(t *testing.T) {
	c2 := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fakeStatus(w, 403, "Forbidden", `secrets is forbidden: User "u" cannot list resource "secrets"`)
	}))
	_, err := c2.HelmTable(context.Background(), "default")
	se, ok := AsStatus(err)
	if !ok || se.Code != 403 || !strings.Contains(se.Message, "stored in Secrets") || !strings.Contains(se.Message, `cannot list resource "secrets"`) {
		t.Fatalf("got %v", err)
	}
}

func TestHelmHistory(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	a.put(relSecret("default", "web", 2, "deployed", relOpts{desc: "Upgrade complete"}))
	a.put(relSecret("default", "web", 1, "superseded", relOpts{desc: "Install complete", chartVer: "0.9.0", chart: "web", app: "1.9"}))
	a.put(relSecret("default", "other", 1, "deployed", relOpts{}))
	hist, err := c.HelmHistory(context.Background(), "default", "web")
	if err != nil || len(hist) != 2 {
		t.Fatalf("%v %v", err, hist)
	}
	if hist[0].Revision != 1 || hist[0].Status != "superseded" || hist[0].Chart != "web-0.9.0" || hist[0].AppVersion != "1.9" || hist[0].Description != "Install complete" {
		t.Errorf("first %+v", hist[0])
	}
	if hist[1].Revision != 2 || hist[1].Description != "Upgrade complete" || hist[1].Updated.IsZero() {
		t.Errorf("second %+v", hist[1])
	}
	_, err = c.HelmHistory(context.Background(), "default", "nope")
	if se, ok := AsStatus(err); !ok || se.Code != 404 {
		t.Fatalf("missing release: %v", err)
	}
}

func TestHelmGetRevisions(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	a.put(relSecret("default", "web", 1, "superseded", relOpts{manifest: "kind: A", notes: "old notes"}))
	a.put(relSecret("default", "web", 2, "deployed", relOpts{manifest: "kind: B", notes: "new notes"}))
	rel, err := c.HelmGet(context.Background(), "default", "web", 0)
	if err != nil || rel.Revision != 2 || rel.Notes != "new notes" || rel.Manifest != "kind: B" {
		t.Fatalf("latest: %v %+v", err, rel)
	}
	rel, err = c.HelmGet(context.Background(), "default", "web", 1)
	if err != nil || rel.Revision != 1 || rel.Notes != "old notes" {
		t.Fatalf("rev 1: %v", err)
	}
	if _, err = c.HelmGet(context.Background(), "default", "web", 7); err == nil || !strings.Contains(err.Error(), "revision 7") {
		t.Fatalf("rev 7: %v", err)
	}
}

func TestValuesYAML(t *testing.T) {
	rel := &HelmRelease{
		config: map[string]any{"a": 1, "b": map[string]any{"c": 2}, "z": nil, "pw": valuesMarker, "sub": map[string]any{"x": nil}},
		chart: chartDoc{
			Values: map[string]any{"a": 0, "b": map[string]any{"c": 1, "d": 3}, "e": 5, "z": 9},
			Dependencies: []chartDoc{{
				Metadata: chartDoc{}.Metadata,
				Values:   map[string]any{"x": 1, "y": 2},
			}},
		},
	}
	rel.chart.Dependencies[0].Metadata.Name = "sub"
	user, err := rel.ValuesYAML(false)
	if err != nil || !strings.Contains(user, "pw: "+valuesMarker) || strings.Contains(user, "e: 5") {
		t.Fatalf("user values: %v\n%s", err, user)
	}
	all, err := rel.ValuesYAML(true)
	if err != nil {
		t.Fatal(err)
	}
	want := "a: 1\nb:\n  c: 2\n  d: 3\ne: 5\npw: " + valuesMarker + "\nsub:\n  \"y\": 2\n"
	if all != want {
		t.Fatalf("all values:\n%s\nwant:\n%s", all, want)
	}
	empty := &HelmRelease{}
	if y, _ := empty.ValuesYAML(false); y != "{}\n" {
		t.Errorf("empty values: %q", y)
	}
}

func TestMaskManifest(t *testing.T) {
	in := `---
# Source: web/templates/secret.yaml
apiVersion: v1
kind: Secret
metadata:
  name: db
  annotations:
    kubectl.kubernetes.io/last-applied-configuration: '{"data":{"pw":"` + secretMarker + `"}}'
type: Opaque
data:
  password: ` + secretMarker + `
stringData:
  token: ` + secretMarker + `
---
# Source: web/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata:
  name: cfg
data:
  note: mentions Secret in a comment-free value
---
apiVersion: v1
kind: List
items:
- apiVersion: v1
  kind: Secret
  metadata: {name: in-list}
  data: {k: ` + secretMarker + `}
---
kind: Secret
apiVersion: v1
metadata: {name: broken
data: {k: ` + secretMarker + `}
`
	out, masked := MaskManifest(in)
	if !masked {
		t.Fatal("masked = false")
	}
	if strings.Contains(out, secretMarker) {
		t.Fatalf("a Secret value is still there:\n%s", out)
	}
	for _, want := range []string{"# Source: web/templates/secret.yaml", "password: '********'", "token: '********'", "name: cfg", "mentions Secret in a comment-free value", "k: '********'", "# Source: web/templates/cm.yaml"} {
		if !strings.Contains(out, want) && !strings.Contains(out, strings.ReplaceAll(want, "'", "")) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
	if strings.Contains(out, "last-applied") {
		t.Errorf("last-applied annotation kept")
	}
	if !strings.Contains(out, "could not be parsed") {
		t.Errorf("unparseable Secret not replaced by a note:\n%s", out)
	}
	// Nothing to hide: the text comes back unchanged.
	plain := "---\napiVersion: v1\nkind: ConfigMap\nmetadata: {name: a}\n"
	if got, masked := MaskManifest(plain); masked || got != plain {
		t.Errorf("plain manifest changed: %q", got)
	}
}

func TestWithDeletes(t *testing.T) {
	old := map[string]any{"a": "1", "m": map[string]any{"x": "1", "y": "2"}, "gone": map[string]any{"k": "v"}, "l": []any{"a", "b"}}
	cur := map[string]any{"a": "2", "m": map[string]any{"x": "1"}, "l": []any{"c"}, "new": "n"}
	j, _ := json.Marshal(withDeletes(old, cur))
	want := `{"a":"2","gone":null,"l":["c"],"m":{"x":"1","y":null},"new":"n"}`
	if string(j) != want {
		t.Fatalf("got %s\nwant %s", j, want)
	}
}

const (
	manifestV1 = `---
# Source: web/templates/cm.yaml
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg, namespace: default}
data: {a: "1"}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec: {replicas: 1}
`
	manifestV2 = `---
apiVersion: v1
kind: ConfigMap
metadata: {name: cfg, namespace: default}
data: {a: "2", b: "3"}
---
apiVersion: apps/v1
kind: Deployment
metadata: {name: web}
spec: {replicas: 3}
---
apiVersion: v1
kind: Service
metadata: {name: web}
spec: {ports: [{port: 80}]}
`
)

const (
	apiCM  = "/api/v1/namespaces/default/configmaps/cfg"
	apiDep = "/apis/apps/v1/namespaces/default/deployments/web"
	apiSvc = "/api/v1/namespaces/default/services/web"
)

func releasePayload(t *testing.T, o map[string]any) map[string]any {
	t.Helper()
	data := o["data"].(map[string]any)["release"].(string)
	j, err := decodeReleaseJSON(data)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(j, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestHelmRollback(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	cfg := map[string]any{"pw": valuesMarker}
	a.put(relSecret("default", "web", 1, "superseded", relOpts{manifest: manifestV1, config: cfg, notes: "n1"}))
	a.put(relSecret("default", "web", 2, "deployed", relOpts{manifest: manifestV2, config: map[string]any{"x": 1}}))

	n, err := c.HelmRollback(context.Background(), "default", "web", 1, nil)
	if err != nil || n != 3 {
		t.Fatalf("rollback: %d %v", n, err)
	}
	writes := a.writes()
	want := []string{
		"POST /api/v1/namespaces/default/secrets", // the new revision first
		"PATCH " + apiCM, "PATCH " + apiDep, // resources of the target, in install order
		"DELETE " + apiSvc, // only in the current manifest
		"GET /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2", // not a write; filtered below
		"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2",
		"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v3",
	}
	want = slices.DeleteFunc(want, func(s string) bool { return strings.HasPrefix(s, "GET ") })
	if !slices.Equal(writes, want) {
		t.Fatalf("writes:\n%q\nwant\n%q", writes, want)
	}

	// The config map patch resets what the target sets and removes what only the current one had.
	cm := a.bodies["PATCH "+apiCM]
	if !strings.Contains(cm, `"a":"1"`) || !strings.Contains(cm, `"b":null`) {
		t.Errorf("configmap patch %s", cm)
	}

	v3 := a.secret("default", "sh.helm.release.v1.web.v3")
	labels := v3["metadata"].(map[string]any)["labels"].(map[string]any)
	if labels["status"] != "deployed" || labels["version"] != "3" || labels["owner"] != "helm" || labels["name"] != "web" || v3["type"] != helmSecretType {
		t.Errorf("v3 labels/type %v %v", labels, v3["type"])
	}
	p := releasePayload(t, v3)
	info := p["info"].(map[string]any)
	if p["version"] != float64(3) || p["manifest"] != manifestV1 || info["status"] != "deployed" || info["description"] != "Rollback to 1" ||
		info["first_deployed"] != "2026-11-01T10:00:00Z" || info["notes"] != "n1" {
		t.Errorf("v3 payload %v", p)
	}
	// The target's values come with it, and fields k9w does not read survive.
	if p["config"].(map[string]any)["pw"] != valuesMarker || p["unknown_field"] == nil || p["hooks"] == nil || p["chart"].(map[string]any)["templates"] == nil {
		t.Errorf("v3 lost fields: %v", p)
	}
	v2 := a.secret("default", "sh.helm.release.v1.web.v2")
	if v2["metadata"].(map[string]any)["labels"].(map[string]any)["status"] != "superseded" ||
		releasePayload(t, v2)["info"].(map[string]any)["status"] != "superseded" {
		t.Errorf("v2 not superseded: %v", v2["metadata"])
	}
}

func TestHelmRollbackFailureAndBusy(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	a.put(relSecret("default", "web", 1, "superseded", relOpts{manifest: manifestV1}))
	a.put(relSecret("default", "web", 2, "deployed", relOpts{manifest: manifestV2}))
	a.fail["PATCH "+apiDep] = 403
	_, err := c.HelmRollback(context.Background(), "default", "web", 1, nil)
	if se, ok := AsStatus(err); !ok || se.Code != 403 || !strings.Contains(se.Message, "Deployment default/web") {
		t.Fatalf("got %v", err)
	}
	v3 := a.secret("default", "sh.helm.release.v1.web.v3")
	info := releasePayload(t, v3)["info"].(map[string]any)
	if info["status"] != "failed" || !strings.Contains(info["description"].(string), "Rollback") || v3["metadata"].(map[string]any)["labels"].(map[string]any)["status"] != "failed" {
		t.Errorf("failed revision %v", info)
	}
	// v2 stays deployed: nothing took over.
	if a.secret("default", "sh.helm.release.v1.web.v2")["metadata"].(map[string]any)["labels"].(map[string]any)["status"] != "deployed" {
		t.Error("v2 changed")
	}

	// A pending operation blocks a new one, with no write at all.
	b, c2 := newFakeHelmAPI(t)
	b.put(relSecret("default", "web", 1, "superseded", relOpts{manifest: manifestV1}))
	b.put(relSecret("default", "web", 2, "pending-upgrade", relOpts{manifest: manifestV2}))
	_, err = c2.HelmRollback(context.Background(), "default", "web", 1, nil)
	if se, ok := AsStatus(err); !ok || se.Code != 409 || se.Reason != "ReleaseBusy" || len(b.writes()) != 0 {
		t.Fatalf("busy: %v %v", err, b.writes())
	}
	// Unknown revision.
	_, err = c2.HelmRollback(context.Background(), "default", "nope", 1, nil)
	if se, ok := AsStatus(err); !ok || se.Code != 404 {
		t.Fatalf("unknown release: %v", err)
	}
}

func TestHelmUninstall(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	kept := `---
apiVersion: v1
kind: ConfigMap
metadata:
  name: precious
  annotations: {helm.sh/resource-policy: keep}
---
apiVersion: example.com/v1
kind: Gone
metadata: {name: x}
`
	a.put(relSecret("default", "web", 1, "superseded", relOpts{manifest: manifestV1}))
	a.put(relSecret("default", "web", 2, "deployed", relOpts{manifest: manifestV2 + kept}))
	if err := c.HelmUninstall(context.Background(), "default", "web", nil); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"PUT /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2", // uninstalling
		"DELETE " + apiDep, "DELETE " + apiSvc, "DELETE " + apiCM, // reverse of the install order; keep and unknown kinds skipped
		"DELETE /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v1",
		"DELETE /api/v1/namespaces/default/secrets/sh.helm.release.v1.web.v2",
	}
	if got := a.writes(); !slices.Equal(got, want) {
		t.Fatalf("writes:\n%q\nwant\n%q", got, want)
	}
	if a.secret("default", "sh.helm.release.v1.web.v1") != nil || a.secret("default", "sh.helm.release.v1.web.v2") != nil {
		t.Error("revision Secrets remain")
	}
	if _, err := c.HelmHistory(context.Background(), "default", "web"); err == nil {
		t.Error("history still there")
	}
}

func TestHelmUninstallFailureKeepsHistory(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	a.put(relSecret("default", "web", 1, "deployed", relOpts{manifest: manifestV2}))
	a.fail["DELETE "+apiSvc] = 403
	err := c.HelmUninstall(context.Background(), "default", "web", nil)
	if se, ok := AsStatus(err); !ok || se.Code != 403 || !strings.Contains(se.Message, "Service default/web") {
		t.Fatalf("got %v", err)
	}
	s := a.secret("default", "sh.helm.release.v1.web.v1")
	if s == nil {
		t.Fatal("history deleted despite the failure")
	}
	if st := s["metadata"].(map[string]any)["labels"].(map[string]any)["status"]; st != "failed" {
		t.Errorf("status %v", st)
	}
	// The other resources were still deleted.
	if !slices.Contains(a.writes(), "DELETE "+apiDep) || !slices.Contains(a.writes(), "DELETE "+apiCM) {
		t.Errorf("writes %q", a.writes())
	}
	// Uninstalling an unknown release.
	if err := c.HelmUninstall(context.Background(), "default", "nope", nil); err == nil {
		t.Error("no error for an unknown release")
	}
}

func TestHelmWatcher(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	a.put(relSecret("default", "web", 1, "deployed", relOpts{}))
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	w, err := c.WatchHelm(ctx, "", "77")
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	send := func(typ string, o map[string]any) {
		b, _ := json.Marshal(map[string]any{"type": typ, "object": o})
		a.watch <- string(b)
	}
	next := func() Event {
		t.Helper()
		type res struct {
			ev  Event
			err error
		}
		ch := make(chan res, 1)
		go func() { ev, err := w.Next(); ch <- res{ev, err} }()
		select {
		case r := <-ch:
			if r.err != nil {
				t.Fatal(r.err)
			}
			return r.ev
		case <-time.After(5 * time.Second):
			t.Fatal("no event")
		}
		return Event{}
	}
	rev := func(ev Event) string {
		m := ev.Rows[0].Meta()
		cell := ""
		if len(ev.Rows[0].Cells) > 1 {
			cell = string(ev.Rows[0].Cells[1]) + "/" + string(ev.Rows[0].Cells[2])
		}
		return fmt.Sprintf("%s %s %s", ev.Type, m.UID, cell)
	}

	// An upgrade: a new revision appears (pending, then deployed).
	v2 := relSecret("default", "web", 2, "pending-upgrade", relOpts{})
	a.put(v2)
	send("ADDED", v2)
	if got := rev(next()); got != `ADDED default/web 2/"pending-upgrade"` {
		t.Fatalf("got %s", got)
	}
	v2 = relSecret("default", "web", 2, "deployed", relOpts{})
	a.put(v2)
	send("MODIFIED", v2)
	if got := rev(next()); got != `MODIFIED default/web 2/"deployed"` {
		t.Fatalf("got %s", got)
	}
	// The old revision changing does not change the row: no event, the next one is a new release.
	v1 := relSecret("default", "web", 1, "superseded", relOpts{})
	a.put(v1)
	send("MODIFIED", v1)
	db := relSecret("default", "db", 1, "deployed", relOpts{chart: "pg", chartVer: "1", app: "1"})
	a.put(db)
	send("ADDED", db)
	if got := rev(next()); got != `ADDED default/db 1/"deployed"` {
		t.Fatalf("got %s", got)
	}
	// The latest revision is deleted (history pruned or rollback undone): the row falls back to revision 1.
	a.del("default", "sh.helm.release.v1.web.v2")
	send("DELETED", v2)
	if got := rev(next()); got != `MODIFIED default/web 1/"superseded"` {
		t.Fatalf("got %s", got)
	}
	// The last revision goes: the release is gone.
	a.del("default", "sh.helm.release.v1.web.v1")
	send("DELETED", v1)
	ev := next()
	if ev.Type != Deleted || ev.Rows[0].Meta().UID != "default/web" {
		t.Fatalf("got %+v", ev)
	}
	// A watch error ends the stream with its status (410 makes the hub re-list).
	a.watch <- `{"type":"ERROR","object":{"kind":"Status","code":410,"reason":"Expired","message":"too old"}}`
	_, err = w.Next()
	if se, ok := AsStatus(err); !ok || se.Code != 410 {
		t.Fatalf("got %v", err)
	}
	if errors.Is(err, io.EOF) {
		t.Fatal("EOF")
	}
}

// What the assistant's card checks before it offers a rollback: the writes
// HelmRollback makes to the objects of the two manifests.
func TestRollbackAccess(t *testing.T) {
	a, c := newFakeHelmAPI(t)
	ask := func(cur, tgt string) []string {
		t.Helper()
		got, err := c.RollbackAccess(context.Background(), "default", cur, tgt)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, x := range got {
			out = append(out, x.Verb+" "+x.Resource+" "+x.Namespace+" "+x.Name)
		}
		return out
	}
	// The objects of both are gone from the cluster here: they are created.
	if got, want := ask(manifestV2, manifestV1), []string{"create configmaps default ", "create deployments default ", "delete services default web"}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, want := ask(manifestV1, manifestV2), []string{"create configmaps default ", "create deployments default ", "create services default "}; !slices.Equal(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if _, err := c.RollbackAccess(context.Background(), "default", manifestV1, "apiVersion: x.io/v1\nkind: Widget\nmetadata: {name: w}\n"); err == nil {
		t.Fatal("a kind the cluster does not serve")
	}
	if w := a.writes(); len(w) != 0 {
		t.Fatalf("wrote %q", w)
	}
}
