package kube

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"k8s.io/client-go/rest"
	"k8s.io/streaming/pkg/httpstream"
)

type staticGroupSource []string

func (s staticGroupSource) Allowed() []string { return s }

func TestIdentityExtraCoverage(t *testing.T) {
	// Write a temporary valid kubeconfig.
	var verHits int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/readyz":
			w.WriteHeader(http.StatusOK)
			_, _ = io.WriteString(w, "ok")
		case "/version":
			verHits++
			if verHits == 1 {
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, `{"gitVersion":"v1.31.0"}`)
				return
			}
			_, _ = io.WriteString(w, `{bad-json`)
		default:
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	dir := t.TempDir()
	kcPath := filepath.Join(dir, "config")
	kc := fmt.Sprintf(`apiVersion: v1
kind: Config
current-context: test-ctx
clusters:
- name: c
  cluster:
    server: %s
users:
- name: u
  user:
    token: tok
contexts:
- name: test-ctx
  context:
    cluster: c
    user: u
`, srv.URL)
	if err := os.WriteFile(kcPath, []byte(kc), 0o600); err != nil {
		t.Fatal(err)
	}

	// NewDevFactory success + error
	if _, err := NewDevFactory(filepath.Join(dir, "missing"), "", "ua"); err == nil {
		t.Fatal("expected error for missing kubeconfig")
	}
	devF, err := NewDevFactory(kcPath, "", "k9w-test")
	if err != nil {
		t.Fatalf("NewDevFactory: %v", err)
	}
	if !devF.Dev() || devF.Cluster() != "test-ctx" || devF.Host() != srv.URL {
		t.Fatalf("devF props: dev=%v cluster=%q host=%q", devF.Dev(), devF.Cluster(), devF.Host())
	}
	if devF.RESTConfig().Host != srv.URL {
		t.Fatalf("RESTConfig host = %q", devF.RESTConfig().Host)
	}
	if err := devF.Ready(context.Background()); err != nil {
		t.Fatalf("devF.Ready: %v", err)
	}

	// NewKubeconfigFactory success + error
	if _, err := NewKubeconfigFactory(filepath.Join(dir, "missing"), "", "ua", DefaultGroups); err == nil {
		t.Fatal("expected error for missing kubeconfig")
	}
	impF, err := NewKubeconfigFactory(kcPath, "test-ctx", "k9w-test", DefaultGroups)
	if err != nil {
		t.Fatalf("NewKubeconfigFactory: %v", err)
	}
	if impF.Dev() {
		t.Fatal("impF should not be dev")
	}

	// UseAllowlist + CheckUsername + AccountGroups
	impF.UseAllowlist(staticGroupSource{"team-a"})
	if err := impF.CheckIdentity(Identity{Username: "alice", Groups: []string{"team-a"}}); err != nil {
		t.Fatalf("live allowlist check: %v", err)
	}
	if err := CheckUsername("alice"); err != nil {
		t.Fatalf("CheckUsername: %v", err)
	}
	if got := (Identity{Groups: []string{"g1"}}).AccountGroups(); len(got) != 1 || got[0] != "g1" {
		t.Fatalf("AccountGroups default = %v", got)
	}
	if got := (Identity{Groups: []string{"g1"}, Member: []string{"m1"}}).AccountGroups(); len(got) != 1 || got[0] != "m1" {
		t.Fatalf("AccountGroups member = %v", got)
	}

	// Ready + ServerVersion (fresh + cached + bad json + error)
	if err := impF.Ready(context.Background()); err != nil {
		t.Fatalf("impF.Ready: %v", err)
	}
	v1, err := impF.ServerVersion(context.Background())
	if err != nil || v1 != "v1.31.0" {
		t.Fatalf("ServerVersion = %q %v", v1, err)
	}
	v2, err := impF.ServerVersion(context.Background())
	if err != nil || v2 != "v1.31.0" || verHits != 1 {
		t.Fatalf("ServerVersion cached = %q %v hits=%d", v2, err, verHits)
	}
	// Expire cache to hit bad JSON decode error
	impF.verAt = time.Now().Add(-20 * time.Minute)
	if _, err := impF.ServerVersion(context.Background()); err == nil {
		t.Fatal("expected ServerVersion decode error")
	}

	// Factory with bad base config -> probeClient / Ready / ServerVersion / For error
	badCfg := &rest.Config{Host: "http://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("not-a-pem")}}
	badF, err := NewImpersonatingFactory(badCfg, "c", DefaultGroups, 2)
	if err != nil {
		t.Fatalf("NewImpersonatingFactory: %v", err)
	}
	if err := badF.Ready(context.Background()); err == nil {
		t.Fatal("expected badF.Ready error")
	}
	if _, err := badF.ServerVersion(context.Background()); err == nil {
		t.Fatal("expected badF.ServerVersion error")
	}
	if _, err := badF.For(Identity{Username: "alice", Groups: []string{"k9w:viewer"}}); err == nil {
		t.Fatal("expected badF.For error")
	}

	// NewInClusterFactory outside cluster returns error
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	if _, err := NewInClusterFactory("ua", DefaultGroups); err == nil {
		t.Fatal("expected NewInClusterFactory error outside cluster")
	}

	// impersonatedConfig with inner WrapTransport + impersonationGuard closing non-nil req.Body
	wrappedCalled := false
	cfgWithWrap := &rest.Config{
		Host: srv.URL,
		WrapTransport: func(rt http.RoundTripper) http.RoundTripper {
			wrappedCalled = true
			return rt
		},
	}
	wf, err := NewImpersonatingFactory(cfgWithWrap, "c", DefaultGroups, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := wf.For(Identity{Username: "alice", Groups: []string{"k9w:viewer"}}); err != nil {
		t.Fatalf("wf.For: %v", err)
	}
	if !wrappedCalled {
		t.Fatal("inner WrapTransport was not called")
	}
	guard := &impersonationGuard{next: http.DefaultTransport, user: "u", account: "a"}
	req, _ := http.NewRequest(http.MethodPost, srv.URL, io.NopCloser(strings.NewReader("body")))
	if _, err := guard.RoundTrip(req); !errors.Is(err, ErrImpersonationHeaders) {
		t.Fatalf("guard.RoundTrip err = %v", err)
	}

	// clientCache.add duplicate key returns existing client
	cc := newClientCache(2)
	c1, c2 := &Client{}, &Client{}
	if got := cc.add("k", c1); got != c1 {
		t.Fatal("first add should return c1")
	}
	if got := cc.add("k", c2); got != c1 {
		t.Fatal("second add with same key should return existing c1")
	}
}

func TestStreamAndPortForwardExtraCoverage(t *testing.T) {
	// Logs with all LogOptions
	var gotQuery string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.RawQuery
		switch {
		case strings.HasSuffix(r.URL.Path, "/log"):
			_, _ = io.WriteString(w, "line1\n")
		case strings.Contains(r.URL.Path, "/pods/badpod"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"missing"}`)
		case strings.Contains(r.URL.Path, "/services/nosvc"):
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"missing"}`)
		case strings.Contains(r.URL.Path, "/services/noports"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Service","metadata":{"name":"noports","namespace":"default"},"spec":{"ports":[{"name":"http","port":80}]}}`)
		case strings.Contains(r.URL.Path, "/endpointslices"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"items":[{"ports":[{"name":"http","port":8080}],"endpoints":[{"conditions":{"ready":false},"targetRef":{"kind":"Pod","name":"p1"}}]}]}`)
		default:
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"kind":"Status","code":403,"message":"denied"}`)
		}
	}))
	defer srv.Close()

	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	tail := int64(50)
	rc, err := c.Logs(context.Background(), "default", "p1", LogOptions{
		Container: "app", Follow: true, Previous: true, Timestamps: true, TailLines: &tail, SinceSeconds: 30,
	})
	if err != nil {
		t.Fatalf("Logs: %v", err)
	}
	body, _ := io.ReadAll(rc)
	_ = rc.Close()
	if string(body) != "line1\n" {
		t.Fatalf("Logs body = %q", body)
	}
	for _, want := range []string{"container=app", "follow=true", "previous=true", "timestamps=true", "tailLines=50", "sinceSeconds=30"} {
		if !strings.Contains(gotQuery, want) {
			t.Errorf("Logs query %q missing %q", gotQuery, want)
		}
	}

	// sizeQueue.Next
	called := 0
	sq := sizeQueue(func() (TerminalSize, bool) {
		called++
		if called == 1 {
			return TerminalSize{Cols: 80, Rows: 24}, true
		}
		return TerminalSize{}, false
	})
	if sz := sq.Next(); sz == nil || sz.Width != 80 || sz.Height != 24 {
		t.Fatalf("sizeQueue first = %+v", sz)
	}
	if sz := sq.Next(); sz != nil {
		t.Fatalf("sizeQueue second = %+v", sz)
	}

	// upgradeStatus nil
	if se := upgradeStatus(errors.New("plain")); se != nil {
		t.Fatalf("upgradeStatus plain = %+v", se)
	}
	if se := upgradeStatus(&httpstream.UpgradeFailureError{Cause: errors.New("not status")}); se != nil {
		t.Fatalf("upgradeStatus non-status = %+v", se)
	}

	// runExec with Resize + bad cfg error
	badCfg := &rest.Config{Host: srv.URL, TLSClientConfig: rest.TLSClientConfig{CAData: []byte("bad")}}
	u, _ := url.Parse(srv.URL + "/api/v1/namespaces/default/pods/p1/exec")
	if _, err := c.runExec(context.Background(), badCfg, u, ExecOptions{Resize: sq}); err == nil {
		t.Fatal("expected runExec error for bad cfg")
	}

	// portforward: CanPortForward error, PodForForward error, ServiceBackend errors, DialPod canceled ctx
	if err := c.CanPortForward(context.Background(), "default", "p1"); err == nil {
		t.Fatal("expected CanPortForward error on 403")
	}
	if _, err := c.PodForForward(context.Background(), "default", "badpod"); err == nil {
		t.Fatal("expected PodForForward error on 404")
	}
	if _, _, err := c.ServiceBackend(context.Background(), "default", "nosvc", 80); err == nil {
		t.Fatal("expected ServiceBackend error on 404")
	}
	if _, _, err := c.ServiceBackend(context.Background(), "default", "noports", 80); err == nil {
		t.Fatal("expected ServiceBackend NoReadyPod error")
	}
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := c.DialPod(canceled, "default", "p1", 80); !errors.Is(err, context.Canceled) {
		t.Fatalf("DialPod canceled = %v", err)
	}
	if _, err := dialStreams(badCfg, u); err == nil {
		t.Fatal("expected dialStreams error for bad cfg")
	}
}

func TestXRayExtraCoverage(t *testing.T) {
	// Test XRay: GetObject error, list error, >maxXRayRoots, cross-ns owner, non-403 cannotList,
	// cronJobsGVR, daemonSetsGVR, jobsGVR, service no selector / pods list error / non-matching label,
	// reduceXRay missing replicas, xrayPodStatus terminating/waiting/reason, xrayContainers running not ready & waiting.
	var failPods bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1/namespaces/default/pods/missing":
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"nope"}`)
		case r.URL.Path == "/apis/apps/v1/namespaces/errns/deployments":
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"kind":"Status","code":500,"message":"boom"}`)
		case r.URL.Path == "/apis/batch/v1/namespaces/default/cronjobs/cj1":
			_, _ = io.WriteString(w, `{"apiVersion":"batch/v1","kind":"CronJob","metadata":{"name":"cj1","namespace":"default","uid":"cj-u"},"spec":{"schedule":"* * * * *","suspend":true}}`)
		case r.URL.Path == "/apis/batch/v1/namespaces/default/jobs":
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"j1","namespace":"default","uid":"j-u","ownerReferences":[{"uid":"cj-u"}]},"status":{"succeeded":1}},{"metadata":{"name":"j-other","namespace":"other","uid":"jo","ownerReferences":[{"uid":"cj-u"}]}}]}`)
		case r.URL.Path == "/apis/apps/v1/namespaces/default/daemonsets/ds1":
			_, _ = io.WriteString(w, `{"apiVersion":"apps/v1","kind":"DaemonSet","metadata":{"name":"ds1","namespace":"default","uid":"ds-u"},"status":{"numberReady":1,"desiredNumberScheduled":2}}`)
		case r.URL.Path == "/api/v1/namespaces/default/services/nosel":
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Service","metadata":{"name":"nosel","namespace":"default"},"spec":{"type":"ClusterIP"}}`)
		case r.URL.Path == "/api/v1/namespaces/default/services/s1":
			_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"Service","metadata":{"name":"s1","namespace":"default"},"spec":{"type":"ClusterIP","selector":{"app":"web"}}}`)
		case r.URL.Path == "/api/v1/namespaces/default/pods":
			if failPods {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","code":500,"message":"pods err"}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"other","namespace":"default","labels":{"app":"db"}},"status":{"phase":"Running"}}]}`)
		case r.URL.Path == "/api/v1/namespaces/many/pods":
			items := make([]map[string]any, maxXRayRoots+2)
			for i := range items {
				items[i] = map[string]any{"metadata": map[string]any{"name": fmt.Sprintf("p-%03d", i), "namespace": "many"}, "status": map[string]any{"phase": "Running"}}
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"items": items})
		default:
			_, _ = io.WriteString(w, `{"items":[]}`)
		}
	}))
	defer srv.Close()

	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.XRay(context.Background(), podsGVR, "default", "missing", nil); err == nil {
		t.Fatal("expected GetObject error")
	}
	if _, err := c.XRay(context.Background(), deploymentsGVR, "errns", "", nil); err == nil {
		t.Fatal("expected list error")
	}
	tree, err := c.XRay(context.Background(), cronJobsGVR, "default", "cj1", nil)
	if err != nil || len(tree.Nodes) != 1 || !strings.Contains(tree.Nodes[0].Status, "suspended") {
		t.Fatalf("cronJob XRay = %+v %v", tree, err)
	}
	tree, err = c.XRay(context.Background(), daemonSetsGVR, "default", "ds1", nil)
	if err != nil || len(tree.Nodes) != 1 || tree.Nodes[0].Status != "1/2 ready" {
		t.Fatalf("daemonSet XRay = %+v %v", tree, err)
	}
	tree, err = c.XRay(context.Background(), servicesGVR, "default", "nosel", nil)
	if err != nil || len(tree.Nodes) != 1 || len(tree.Nodes[0].Children) != 1 {
		t.Fatalf("nosel Service XRay = %+v %v", tree, err)
	}
	tree, err = c.XRay(context.Background(), servicesGVR, "default", "s1", nil)
	if err != nil || len(tree.Nodes) != 1 {
		t.Fatalf("s1 Service XRay = %+v %v", tree, err)
	}
	failPods = true
	tree, err = c.XRay(context.Background(), servicesGVR, "default", "s1", nil)
	if err != nil || len(tree.Nodes) != 1 || !strings.Contains(tree.Nodes[0].Children[0].Name, "cannot list pods") {
		t.Fatalf("s1 failPods XRay = %+v %v", tree, err)
	}
	failPods = false
	tree, err = c.XRay(context.Background(), podsGVR, "many", "", nil)
	if err != nil || !tree.Truncated || len(tree.Nodes) != maxXRayRoots {
		t.Fatalf("many pods XRay truncated=%v len=%d err=%v", tree.Truncated, len(tree.Nodes), err)
	}
	// Hidden root returns nil from node()
	tree, err = c.XRay(context.Background(), servicesGVR, "default", "nosel", func(ns, _ string) bool { return ns == "default" })
	if err != nil || len(tree.Nodes) != 0 {
		t.Fatalf("hidden XRay = %+v %v", tree, err)
	}

	// Unit checks for take(), reduceXRay, xrayPodStatus, xrayContainers
	b := &xrayBuilder{nodes: maxXRayNodes}
	if b.take() || !b.cut {
		t.Fatal("take should fail at maxXRayNodes")
	}
	if got := reduceXRay(deploymentsGVR, Object{"metadata": map[string]any{"name": "d"}}).status; got != "0/1 ready" {
		t.Fatalf("default replicas status = %q", got)
	}
	if got := xrayPodStatus(Object{"metadata": map[string]any{"deletionTimestamp": "2026-01-01T00:00:00Z"}}); got != "Terminating" {
		t.Fatalf("terminating status = %q", got)
	}
	if got := xrayPodStatus(Object{"status": map[string]any{"containerStatuses": []any{map[string]any{"state": map[string]any{"waiting": map[string]any{"reason": "CrashLoopBackOff"}}}}}}); got != "CrashLoopBackOff" {
		t.Fatalf("waiting status = %q", got)
	}
	if got := xrayPodStatus(Object{"status": map[string]any{"reason": "Evicted"}}); got != "Evicted" {
		t.Fatalf("reason status = %q", got)
	}
	cs := xrayContainers(Object{
		"spec": map[string]any{"containers": []any{map[string]any{"name": "a"}, map[string]any{"name": "b"}}},
		"status": map[string]any{"containerStatuses": []any{
			map[string]any{"name": "a", "ready": false, "state": map[string]any{"running": map[string]any{}}},
			map[string]any{"name": "b", "state": map[string]any{"waiting": map[string]any{"reason": "ImagePullBackOff"}}},
		}},
	})
	if len(cs) != 2 || cs[0].Status != "running, not ready" || cs[1].Status != "waiting: ImagePullBackOff" {
		t.Fatalf("xrayContainers = %+v", cs)
	}
}

func TestSharedAndRulesExtraCoverage(t *testing.T) {
	// Level.String, Covers, groupResource, resourceMatches, NeededRules
	for _, tc := range []struct {
		l    Level
		want string
	}{
		{LevelNone, "none"},
		{LevelViewer, "viewer"},
		{LevelEditor, "editor"},
		{LevelAdmin, "admin"},
		{LevelClusterAdmin, "cluster-admin"},
		{LevelFull, "admin-all"},
	} {
		if got := tc.l.String(); got != tc.want {
			t.Fatalf("Level(%d).String() = %q, want %q", tc.l, got, tc.want)
		}
	}
	r1 := ResourceRule{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list"}}
	r2 := ResourceRule{APIGroups: []string{"apps"}, Resources: []string{"deployments"}, Verbs: []string{"get"}}
	if !Covers([]ResourceRule{r1}, []ResourceRule{r1}) || Covers([]ResourceRule{r2}, []ResourceRule{r1}) {
		t.Fatal("Covers unexpected")
	}
	if groupResource("apps", "deployments") != "apps/deployments" {
		t.Fatalf("groupResource = %q", groupResource("apps", "deployments"))
	}
	if !resourceMatches(ResourceRule{Resources: []string{"pods/*"}}, "pods", "log") {
		t.Fatal("subresource wildcard resourceMatches should be true")
	}
	if len(NeededRules(LevelNone)) != 0 {
		t.Fatal("LevelNone should have no needed rules")
	}

	// Factory.Shared() & SetShared(false, nil) & levelOfRole("unknown")
	f, err := NewImpersonatingFactory(&rest.Config{Host: "http://127.0.0.1:1"}, "c", DefaultGroups, 2)
	if err != nil {
		t.Fatal(err)
	}
	if f.Shared() {
		t.Fatal("new factory should not be shared")
	}
	f.SetShared(true, nil)
	if !f.Shared() {
		t.Fatal("factory should be shared")
	}
	f.SetShared(false, nil)
	if levelOfRole("unknown") != LevelNone {
		t.Fatalf("levelOfRole(unknown) = %v", levelOfRole("unknown"))
	}
}

func TestHelmWriteExtraCoverage(t *testing.T) {
	// GuardError.Error, checkObjects, manifestObj.describe cluster-scoped, wrapOp, firstDeployed fallback
	if (&GuardError{Message: "blocked"}).Error() != "blocked" {
		t.Fatal("GuardError.Error unexpected")
	}
	if err := checkObjects([]manifestObj{{name: "x"}}, func(GVR, string, string) string { return "no" }); err == nil {
		t.Fatal("expected GuardError")
	}
	if got := (manifestObj{kind: "Node", name: "n1"}).describe(); got != "Node n1" {
		t.Fatalf("describe cluster-scoped = %q", got)
	}
	if err := wrapOp("op", ErrOutcomeUnknown); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("wrapOp ErrOutcomeUnknown = %v", err)
	}
	if err := wrapOp("op", errors.New("plain")); err == nil || !strings.Contains(err.Error(), "op: plain") {
		t.Fatalf("wrapOp plain = %v", err)
	}
	if ts := firstDeployed(&helmRev{raw: map[string]json.RawMessage{}}); ts == "" {
		t.Fatal("firstDeployed fallback empty")
	}
	// setInfo invalid JSON in info
	badRev := &helmRev{raw: map[string]json.RawMessage{"info": json.RawMessage(`"not-an-object"`)}}
	if err := badRev.setInfo(map[string]any{"status": "failed"}); err == nil {
		t.Fatal("expected setInfo error on invalid info")
	}
	// setInfo unmarshalable field
	okRev := &helmRev{raw: map[string]json.RawMessage{}}
	if err := okRev.setInfo(map[string]any{"bad": func() {}}); err == nil {
		t.Fatal("expected setInfo marshal error")
	}

	// Build httptest server for parseManifest, updateResource, deleteResource, loadRev, setStatus, RollbackAccess, HelmRollback, HelmUninstall edge cases.
	var discoveryErr bool
	var secretState = map[string]string{}
	makeRelease := func(ver int, status, manifest string) string {
		doc := map[string]any{
			"name":     "rel",
			"version":  ver,
			"manifest": manifest,
			"info":     map[string]any{"status": status},
		}
		j, _ := json.Marshal(doc)
		return base64.StdEncoding.EncodeToString([]byte(encodeReleaseJSON(j)))
	}
	secretState[releaseSecretName("rel", 1)] = makeRelease(1, "deployed", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm1\n---\n# comment only\n---\napiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: Node\n  metadata:\n    name: n1\n")

	var patch404, post409, delErr bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.URL.Path == "/api/v1":
			if discoveryErr {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","code":500,"message":"disc err"}`)
				return
			}
			_, _ = io.WriteString(w, `{"resources":[{"name":"configmaps","namespaced":true,"kind":"ConfigMap","verbs":["get","list","create","patch","delete"]},{"name":"nodes","namespaced":false,"kind":"Node","verbs":["get","list","create","patch","delete"]}]}`)
		case r.URL.Path == "/apis":
			if discoveryErr {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","code":500,"message":"disc err"}`)
				return
			}
			_, _ = io.WriteString(w, `{"groups":[]}`)
		case r.URL.Path == "/api/v1/namespaces/default/secrets" && r.Method == http.MethodGet:
			if strings.Contains(r.URL.RawQuery, "name=errlist") {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","code":500,"message":"list err"}`)
				return
			}
			if strings.Contains(r.URL.RawQuery, "name=busy") {
				_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"sh.helm.release.v1.busy.v1","namespace":"default","labels":{"owner":"helm","name":"busy","version":"1","status":"pending-upgrade"}}}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[{"metadata":{"name":"sh.helm.release.v1.rel.v1","namespace":"default","labels":{"owner":"helm","name":"rel","version":"1","status":"deployed"}}}]}`)
		case r.URL.Path == "/api/v1/namespaces/default/secrets" && r.Method == http.MethodPost:
			if post409 {
				w.WriteHeader(http.StatusConflict)
				_, _ = io.WriteString(w, `{"kind":"Status","code":409,"message":"exists"}`)
				return
			}
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"kind":"Status","code":403,"message":"denied"}`)
		case strings.HasPrefix(r.URL.Path, "/api/v1/namespaces/default/secrets/"):
			name := strings.TrimPrefix(r.URL.Path, "/api/v1/namespaces/default/secrets/")
			if r.Method == http.MethodPut {
				_, _ = io.WriteString(w, `{"metadata":{"name":"`+name+`"}}`)
				return
			}
			if r.Method == http.MethodDelete {
				if delErr {
					w.WriteHeader(http.StatusInternalServerError)
					_, _ = io.WriteString(w, `{"kind":"Status","code":500,"message":"del err"}`)
					return
				}
				_, _ = io.WriteString(w, `{}`)
				return
			}
			if name == "sh.helm.release.v1.rel.v99" {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"not found"}`)
				return
			}
			if name == "sh.helm.release.v1.rel.v98" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"kind":"Status","code":403,"message":"denied"}`)
				return
			}
			if name == "sh.helm.release.v1.rel.v97" {
				_, _ = io.WriteString(w, `{"metadata":{"name":"`+name+`"},"data":{"release":"!!!bad!!!"}}`)
				return
			}
			if name == "sh.helm.release.v1.rel.v96" {
				bad := base64.StdEncoding.EncodeToString([]byte(encodeReleaseJSON([]byte(`not-json`))))
				_, _ = io.WriteString(w, `{"metadata":{"name":"`+name+`"},"data":{"release":"`+bad+`"}}`)
				return
			}
			if data, ok := secretState[name]; ok {
				_, _ = io.WriteString(w, `{"metadata":{"name":"`+name+`","namespace":"default"},"data":{"release":"`+data+`"}}`)
				return
			}
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"not found"}`)
		case strings.HasPrefix(r.URL.Path, "/api/v1/namespaces/default/configmaps"):
			if r.Method == http.MethodPatch && patch404 {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"gone"}`)
				return
			}
			if r.Method == http.MethodDelete {
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"gone"}`)
				return
			}
			_, _ = io.WriteString(w, `{"metadata":{"name":"cm1"}}`)
		default:
			_, _ = io.WriteString(w, `{}`)
		}
	}))
	defer srv.Close()

	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}

	// parseManifest: discovery error
	discoveryErr = true
	if _, err := c.parseManifest(context.Background(), "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: a", "default"); err == nil {
		t.Fatal("expected discovery error")
	}
	discoveryErr = false

	// parseManifest: valid List + cluster-scoped Node + comment-only doc
	objs, err := c.parseManifest(context.Background(), "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm1\n---\n# only comment\n---\n\n---\napiVersion: v1\nkind: List\nitems:\n- apiVersion: v1\n  kind: Node\n  metadata:\n    name: n1\n    namespace: ignored\n", "default")
	if err != nil || len(objs) != 2 || objs[1].ns != "" {
		t.Fatalf("parseManifest List = %+v err=%v", objs, err)
	}
	// parseManifest invalid cases
	for _, bad := range []string{
		"apiVersion: v1\nmetadata:\n  name: a\n",
		"apiVersion: v1\nkind: List\nitems:\n- 123\n",
		"apiVersion: v1\nkind: List\nitems:\n- kind: ConfigMap\n",
		"apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: BAD NAME!\n",
		"apiVersion: BAD/GROUP/v1\nkind: ConfigMap\nmetadata:\n  name: a\n",
		":::invalid yaml:::\n\t[",
	} {
		if _, err := c.parseManifest(context.Background(), bad, "default"); err == nil {
			t.Errorf("expected parseManifest error for %q", bad)
		}
	}

	// checkManifests with guard error & parse error
	if err := c.checkManifests(context.Background(), "default", func(GVR, string, string) string { return "nope" }, "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm1\n"); err == nil {
		t.Fatal("expected checkManifests guard error")
	}
	if err := c.checkManifests(context.Background(), "default", func(GVR, string, string) string { return "" }, "kind: ConfigMap\n"); err == nil {
		t.Fatal("expected checkManifests parse error")
	}

	// sendJSON marshal error
	if _, err := c.sendJSON(context.Background(), http.MethodPost, []string{"api"}, nil, "application/json", func() {}); err == nil {
		t.Fatal("expected sendJSON marshal error")
	}

	// updateResource unknown kind + patch 404 -> create
	if err := c.updateResource(context.Background(), manifestObj{kind: "Widget", obj: Object{"apiVersion": "x/v1"}}, nil); err == nil {
		t.Fatal("expected unknown kind error")
	}
	patch404 = true
	cmObj := manifestObj{kind: "ConfigMap", name: "cm1", ns: "default", gvr: GVR{Version: "v1", Resource: "configmaps"}, namespaced: true, known: true, obj: Object{"apiVersion": "v1", "kind": "ConfigMap"}}
	if err := c.updateResource(context.Background(), cmObj, &cmObj); err != nil {
		t.Fatalf("updateResource 404->create: %v", err)
	}
	patch404 = false

	// deleteResource 404 returns nil
	if err := c.deleteResource(context.Background(), cmObj); err != nil {
		t.Fatalf("deleteResource 404: %v", err)
	}

	// loadRev error cases (404, 403, bad base64, invalid JSON)
	for _, ver := range []int{99, 98, 97, 96} {
		if _, err := c.loadRev(context.Background(), "default", "rel", ver); err == nil {
			t.Errorf("expected loadRev error for ver %d", ver)
		}
	}
	// setStatus on secret with nil labels
	if err := c.setStatus(context.Background(), "default", "rel", 1, "superseded", "desc", false); err != nil {
		t.Fatalf("setStatus nil labels: %v", err)
	}
	if err := c.setStatus(context.Background(), "default", "rel", 99, "failed", "", false); err == nil {
		t.Fatal("expected setStatus loadRev error")
	}

	// RollbackAccess: parse errors & patch path
	if _, err := c.RollbackAccess(context.Background(), "default", "kind: ConfigMap\n", ""); err == nil {
		t.Fatal("expected RollbackAccess cur parse error")
	}
	if _, err := c.RollbackAccess(context.Background(), "default", "", "kind: ConfigMap\n"); err == nil {
		t.Fatal("expected RollbackAccess tgt parse error")
	}
	acc, err := c.RollbackAccess(context.Background(), "default", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm1\n", "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm1\n")
	if err != nil || len(acc) != 1 || acc[0].Verb != "patch" {
		t.Fatalf("RollbackAccess patch = %+v %v", acc, err)
	}

	// HelmRollback error paths: list error, target < 1, target not found, guard refused, POST 409, POST 403
	if _, err := c.HelmRollback(context.Background(), "default", "errlist", 1, nil); err == nil {
		t.Fatal("expected list error")
	}
	if _, err := c.HelmRollback(context.Background(), "default", "rel", 0, nil); err == nil {
		t.Fatal("expected target < 1 error")
	}
	if _, err := c.HelmRollback(context.Background(), "default", "rel", 99, nil); err == nil {
		t.Fatal("expected target 99 error")
	}
	if _, err := c.HelmRollback(context.Background(), "default", "rel", 1, func(GVR, string, string) string { return "refused" }); err == nil {
		t.Fatal("expected guard error")
	}
	post409 = true
	if _, err := c.HelmRollback(context.Background(), "default", "rel", 1, nil); err == nil {
		t.Fatal("expected 409 ReleaseBusy")
	}
	post409 = false
	if _, err := c.HelmRollback(context.Background(), "default", "rel", 1, nil); err == nil {
		t.Fatal("expected 403 on POST")
	}

	// HelmUninstall error paths: list error, busy, guard refused, delete revision error
	if err := c.HelmUninstall(context.Background(), "default", "errlist", nil); err == nil {
		t.Fatal("expected uninstall list error")
	}
	if err := c.HelmUninstall(context.Background(), "default", "busy", nil); err == nil {
		t.Fatal("expected uninstall busy error")
	}
	if err := c.HelmUninstall(context.Background(), "default", "rel", func(GVR, string, string) string { return "nope" }); err == nil {
		t.Fatal("expected uninstall guard error")
	}
	delErr = true
	if err := c.HelmUninstall(context.Background(), "default", "rel", nil); err == nil {
		t.Fatal("expected uninstall delete revision error")
	}
}

func TestSmallFilesExtraCoverage(t *testing.T) {
	// describe_core.go:217 (formatEndpointSlices with <=3 endpoints) & 567-568 (Node lease with unset fields)
	s1 := Object{"endpoints": []any{map[string]any{"addresses": []any{"10.0.0.1"}}}}
	if got := formatEndpointSlices([]Object{s1}, "", false); got != "10.0.0.1" {
		t.Fatalf("formatEndpointSlices single = %q", got)
	}
	leaseSrc := &mapDescribeSource{
		gets: map[string]Object{"leases/kube-node-lease/n1": {"spec": map[string]any{}}},
	}
	nodeOut := renderDescribe(Object{"apiVersion": "v1", "kind": "Node", "metadata": map[string]any{"name": "n1"}}, describeOptions{now: time.Now(), loc: time.UTC, src: leaseSrc})
	if !strings.Contains(nodeOut, "HolderIdentity:") || !strings.Contains(nodeOut, "<unset>") {
		t.Fatalf("Node lease unset = %s", nodeOut)
	}
	// describe_workloads.go:446-447 (qtyPtr(nil)) & 469 (HPA cur out-of-range)
	if qtyPtr(nil) != "<nil>" {
		t.Fatal("qtyPtr(nil) unexpected")
	}
	hpaShort := Object{
		"apiVersion": "autoscaling/v2", "kind": "HorizontalPodAutoscaler",
		"metadata": map[string]any{"name": "h", "namespace": "default"},
		"spec": map[string]any{
			"scaleTargetRef": map[string]any{"kind": "Deployment", "name": "d"},
			"metrics":        []any{map[string]any{"type": "Pods", "pods": map[string]any{"metric": map[string]any{"name": "m"}, "target": map[string]any{"averageValue": "1"}}}},
		},
	}
	if got := renderDescribe(hpaShort, describeOptions{now: time.Now(), loc: time.UTC}); !strings.Contains(got, "<unknown>") {
		t.Fatalf("HPA short currentMetrics = %s", got)
	}

	// client.go: ValidName invalid, newClient bad cfg, getJSON error
	if ValidName("") || ValidName("a/b") {
		t.Fatal("ValidName should reject empty and slash")
	}
	if _, err := newClient(&rest.Config{Host: "://bad"}); err == nil {
		t.Fatal("expected newClient bad URL error")
	}
	if _, err := HTTPClientFor(&rest.Config{TLSClientConfig: rest.TLSClientConfig{CAData: []byte("bad")}}); err == nil {
		t.Fatal("expected HTTPClientFor error")
	}
	if _, err := NewClientset(&rest.Config{TLSClientConfig: rest.TLSClientConfig{CAData: []byte("bad")}}); err == nil {
		t.Fatal("expected NewClientset error")
	}

	// write.go: unknownOutcome + Update
	if !errors.Is(unknownOutcome(errors.New("io")), ErrOutcomeUnknown) {
		t.Fatal("unknownOutcome should wrap ErrOutcomeUnknown")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"apiVersion":"v1","kind":"ConfigMap","metadata":{"name":"cm1","namespace":"default"}}`)
	}))
	defer srv.Close()
	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Update(context.Background(), GVR{Version: "v1", Resource: "configmaps"}, "default", "cm1", []byte(`{"apiVersion":"v1"}`)); err != nil {
		t.Fatalf("Update: %v", err)
	}
	// object.go: ToYAML
	if _, err := ToYAML(Object{"a": 1}); err != nil {
		t.Fatalf("ToYAML: %v", err)
	}
	// ClientsetFor errors
	f, _ := NewImpersonatingFactory(&rest.Config{Host: srv.URL}, "c", DefaultGroups, 2)
	if _, err := f.ClientsetFor(Identity{Username: ""}); err == nil {
		t.Fatal("expected ClientsetFor invalid identity error")
	}
	devF := NewDevFactoryForConfig(&rest.Config{Host: srv.URL})
	if _, err := devF.ClientsetFor(DevIdentity()); !errors.Is(err, ErrNoImpersonation) {
		t.Fatalf("devF.ClientsetFor err = %v, want ErrNoImpersonation", err)
	}
	// Own() error on bad config
	badDevF := NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1", TLSClientConfig: rest.TLSClientConfig{CAData: []byte("bad")}})
	if _, err := badDevF.Own(); err == nil {
		t.Fatal("expected Own() error")
	}
}

// Keep bytes import used if needed
var _ = bytes.NewReader

func TestHelmAndTableAndRulesExtraCoverage(t *testing.T) {
	// helm.go: decodeReleaseJSON bad gzip, labelVersion invalid, parseHelmTime invalid, summarize bad payload/json
	badGzip := base64.StdEncoding.EncodeToString([]byte{0x1f, 0x8b, 0x08, 0x00, 0x00, 0x00, 0x00, 0x00, 0x00, 0xff, 0x01})
	if _, err := decodeReleaseJSON(base64.StdEncoding.EncodeToString([]byte(badGzip))); err == nil {
		t.Fatal("expected bad gzip error")
	}
	if labelVersion(map[string]string{"version": "0"}) != 0 || labelVersion(map[string]string{"version": "abc"}) != 0 {
		t.Fatal("labelVersion invalid should be 0")
	}
	if !parseHelmTime("not-a-time").IsZero() {
		t.Fatal("parseHelmTime invalid should be zero")
	}
	hBadB64 := summarize("default", &helmSecret{Data: map[string]string{"release": "!!!bad!!!"}})
	if !strings.Contains(hBadB64.Description, "cannot decode") {
		t.Fatalf("summarize bad b64 = %+v", hBadB64)
	}
	badJSON := base64.StdEncoding.EncodeToString([]byte(encodeReleaseJSON([]byte("{bad"))))
	hBadJSON := summarize("default", &helmSecret{Data: map[string]string{"release": badJSON}})
	if !strings.Contains(hBadJSON.Description, "cannot decode") {
		t.Fatalf("summarize bad json = %+v", hBadJSON)
	}

	// helm.go: ValuesYAML nil config + error, coalesce empty dep name + non-map override, deepCopy []any, MaskedNotes empty + collectSensitive slice/json.Number/float64
	hr := &HelmRelease{
		Notes:  "pass=secret1234 num=98765 flt=12345.5 arr=mysecretval",
		config: map[string]any{"password": "secret1234", "api_key": json.Number("98765"), "token": float64(12345.5), "auth": []any{"mysecretval"}, "sub": "not-a-map"},
		chart: chartDoc{
			Values: map[string]any{"list": []any{"a", "b"}},
			Dependencies: []chartDoc{
				{Metadata: struct {
					Name       string `json:"name"`
					Version    string `json:"version"`
					AppVersion string `json:"appVersion"`
				}{Name: ""}},
				{Metadata: struct {
					Name       string `json:"name"`
					Version    string `json:"version"`
					AppVersion string `json:"appVersion"`
				}{Name: "sub"}},
			},
		},
	}
	if got := hr.MaskedNotes(); strings.Contains(got, "secret1234") || strings.Contains(got, "98765") || strings.Contains(got, "12345.5") || strings.Contains(got, "mysecretval") {
		t.Fatalf("MaskedNotes leaked secret: %q", got)
	}
	if got := (&HelmRelease{}).MaskedNotes(); got != "" {
		t.Fatalf("empty MaskedNotes = %q", got)
	}
	if y, err := (&HelmRelease{}).ValuesYAML(false); err != nil || strings.TrimSpace(y) != "{}" {
		t.Fatalf("empty ValuesYAML = %q %v", y, err)
	}
	if y, err := hr.ValuesYAML(true); err != nil || !strings.Contains(y, "list:") {
		t.Fatalf("all ValuesYAML = %q %v", y, err)
	}
	if _, err := (&HelmRelease{config: map[string]any{"bad": func() {}}}).ValuesYAML(false); err == nil {
		t.Fatal("expected ValuesYAML marshal error")
	}

	// helm.go: listRevisionMeta pagination + missing ns fallback, HelmReleases 404/500, WatchHelm error + Next error/bookmark/invalid/resync 404/500, HelmHistory error/404/500, HelmGet error/404/500/decodeRelease error
	var listPage int
	var secretMode string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.URL.Query().Get("watch") == "1" {
			if secretMode == "watch-err" {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"kind":"Status","code":403,"message":"denied"}`)
				return
			}
			_, _ = io.WriteString(w, `{"type":"BOOKMARK","object":{}}`+"\n")
			_, _ = io.WriteString(w, `{"type":"ADDED","object":{"metadata":{"name":"not-helm","namespace":"default"}}}`+"\n")
			_, _ = io.WriteString(w, `{"type":"ERROR","object":{"reason":"Expired","message":"gone"}}`+"\n")
			return
		}
		if strings.HasSuffix(r.URL.Path, "/secrets") {
			if secretMode == "list-err" {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","code":500,"message":"list fail"}`)
				return
			}
			if secretMode == "empty" {
				_, _ = io.WriteString(w, `{"items":[]}`)
				return
			}
			listPage++
			if listPage == 1 && secretMode == "paged" {
				_, _ = io.WriteString(w, `{"metadata":{"continue":"c1","resourceVersion":"1"},"items":[{"metadata":{"name":"sh.helm.release.v1.r1.v1","labels":{"owner":"helm","name":"r1","version":"1","status":"deployed"}}}]}`)
				return
			}
			_, _ = io.WriteString(w, `{"metadata":{"resourceVersion":"2"},"items":[{"metadata":{"name":"sh.helm.release.v1.r2.v1","namespace":"default","labels":{"owner":"helm","name":"r2","version":"1","status":"deployed"}}}]}`)
			return
		}
		if strings.Contains(r.URL.Path, "/secrets/") {
			switch secretMode {
			case "get-404":
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"gone"}`)
			case "get-500":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","code":500,"message":"boom"}`)
			case "get-bad":
				_, _ = io.WriteString(w, `{"metadata":{"name":"sh.helm.release.v1.r2.v1"},"data":{"release":"!!!bad!!!"}}`)
			case "get-badjson":
				_, _ = io.WriteString(w, `{"metadata":{"name":"sh.helm.release.v1.r2.v1"},"data":{"release":"`+badJSON+`"}}`)
			default:
				w.WriteHeader(http.StatusNotFound)
				_, _ = io.WriteString(w, `{"kind":"Status","code":404,"message":"gone"}`)
			}
			return
		}
		if strings.HasSuffix(r.URL.Path, "/selfsubjectrulesreviews") || strings.HasSuffix(r.URL.Path, "/selfsubjectaccessreviews") {
			switch secretMode {
			case "status-500":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = io.WriteString(w, `{"kind":"Status","code":500,"message":"err"}`)
			case "bad-json":
				_, _ = io.WriteString(w, `{not-json`)
			}
			return
		}
	}))
	defer srv.Close()

	c, err := newClient(&rest.Config{Host: srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	secretMode = "paged"
	if rels, _, err := c.HelmReleases(context.Background(), "default"); err != nil || len(rels) != 0 {
		t.Fatalf("HelmReleases paged+404 = %+v %v", rels, err)
	}
	secretMode = "get-500"
	if _, _, err := c.HelmReleases(context.Background(), "default"); err == nil {
		t.Fatal("expected HelmReleases 500 error")
	}
	secretMode = "watch-err"
	if _, err := c.WatchHelm(context.Background(), "default", "1"); err == nil {
		t.Fatal("expected WatchHelm 403 error")
	}
	secretMode = ""
	hw, err := c.WatchHelm(context.Background(), "default", "1")
	if err != nil {
		t.Fatalf("WatchHelm: %v", err)
	}
	if _, err := hw.Next(); err == nil {
		t.Fatal("expected WatchHelm ERROR event")
	}
	_ = hw.Close()

	// HelmHistory error paths
	secretMode = "list-err"
	if _, err := c.HelmHistory(context.Background(), "default", "r2"); err == nil {
		t.Fatal("expected HelmHistory list error")
	}
	secretMode = "get-404"
	if _, err := c.HelmHistory(context.Background(), "default", "r2"); err == nil {
		t.Fatal("expected HelmHistory 404")
	}
	secretMode = "get-500"
	if _, err := c.HelmHistory(context.Background(), "default", "r2"); err == nil {
		t.Fatal("expected HelmHistory 500")
	}

	// HelmGet error paths
	secretMode = "list-err"
	if _, err := c.HelmGet(context.Background(), "default", "r2", 0); err == nil {
		t.Fatal("expected HelmGet list error")
	}
	secretMode = "empty"
	if _, err := c.HelmGet(context.Background(), "default", "r2", 0); err == nil {
		t.Fatal("expected HelmGet not found")
	}
	secretMode = "get-404"
	if _, err := c.HelmGet(context.Background(), "default", "r2", 0); err == nil {
		t.Fatal("expected HelmGet latest 404")
	}
	secretMode = "get-500"
	if _, err := c.HelmGet(context.Background(), "default", "r2", 1); err == nil {
		t.Fatal("expected HelmGet 500")
	}
	secretMode = "get-bad"
	if _, err := c.HelmGet(context.Background(), "default", "r2", 1); err == nil {
		t.Fatal("expected HelmGet decode b64 error")
	}
	secretMode = "get-badjson"
	if _, err := c.HelmGet(context.Background(), "default", "r2", 1); err == nil {
		t.Fatal("expected HelmGet decode json error")
	}

	// rules.go & access.go: readOnly, 500, bad JSON, transport error
	ro := c.ReadOnly()
	if _, err := ro.Rules(context.Background(), "default"); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("ro.Rules = %v", err)
	}
	if _, err := ro.Can(context.Background(), Access{Verb: "get", Resource: "pods"}); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("ro.Can = %v", err)
	}
	secretMode = "status-500"
	if _, err := c.Rules(context.Background(), "default"); err == nil {
		t.Fatal("expected Rules 500")
	}
	if _, err := c.Can(context.Background(), Access{Verb: "get", Resource: "pods"}); err == nil {
		t.Fatal("expected Can 500")
	}
	secretMode = "bad-json"
	if _, err := c.Rules(context.Background(), "default"); err == nil {
		t.Fatal("expected Rules bad JSON")
	}
	if _, err := c.Can(context.Background(), Access{Verb: "get", Resource: "pods"}); err == nil {
		t.Fatal("expected Can bad JSON")
	}

	// table.go: decodeTable error for all 5 GVR switches, Watcher.decode for nodes/PVs/jobs, Watcher.Next unexpected EOF / non-Table / ERROR with code 0
	for _, gvr := range []GVR{podsGVR, nodesGVR, PVsGVR, jobsGVR, {Version: "v1", Resource: "configmaps"}} {
		if _, err := decodeTable(json.NewDecoder(strings.NewReader("{bad")), gvr); err == nil {
			t.Errorf("expected decodeTable error for %v", gvr)
		}
	}
	for _, gvr := range []GVR{nodesGVR, PVsGVR, jobsGVR} {
		w := &Watcher{gvr: gvr, dec: json.NewDecoder(strings.NewReader(`{"type":"ADDED","object":{"kind":"Table","rows":[]}}`))}
		if _, err := w.Next(); err != nil {
			t.Errorf("Watcher.Next %v: %v", gvr, err)
		}
	}
	wCut := &Watcher{dec: json.NewDecoder(strings.NewReader(`{"type":`))}
	if _, err := wCut.Next(); err == nil || !strings.Contains(err.Error(), "watch stream cut") {
		t.Fatalf("wCut.Next = %v", err)
	}
	wNotTable := &Watcher{dec: json.NewDecoder(strings.NewReader(`{"type":"ADDED","object":{"kind":"List"}}`))}
	if _, err := wNotTable.Next(); !errors.Is(err, errNoTable) {
		t.Fatalf("wNotTable.Next = %v", err)
	}
	wErrZero := &Watcher{dec: json.NewDecoder(strings.NewReader(`{"type":"ERROR","object":{"message":"oops"}}`))}
	if _, err := wErrZero.Next(); err == nil {
		t.Fatalf("wErrZero.Next expected error")
	}
}
