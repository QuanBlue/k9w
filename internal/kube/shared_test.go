package kube

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/client-go/rest"
)

// sharedAPI is a fake API server that allows everything (the kubeconfig of a
// shared-identity cluster that may do all) and records what reached it.
type sharedAPI struct {
	srv    *httptest.Server
	mu     sync.Mutex
	seen   []string
	status int // answered to every request (0: 200)
}

func newSharedAPI(t *testing.T) *sharedAPI {
	a := &sharedAPI{}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		for k := range r.Header {
			if strings.HasPrefix(k, "Impersonate-") {
				t.Errorf("an impersonation header reached the cluster: %s", k)
			}
		}
		a.mu.Lock()
		a.seen = append(a.seen, r.Method+" "+r.URL.RequestURI())
		st := a.status
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		if st != 0 {
			w.WriteHeader(st)
			io.WriteString(w, `{"kind":"Status","apiVersion":"v1","status":"Failure","code":`+fmt.Sprint(st)+`}`)
			return
		}
		io.WriteString(w, `{"kind":"List","apiVersion":"v1","metadata":{},"items":[]}`)
	}))
	t.Cleanup(a.srv.Close)
	return a
}

func (a *sharedAPI) reset() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	out := a.seen
	a.seen = nil
	return out
}

func sharedFactory(t *testing.T, host string) *Factory {
	t.Helper()
	f, err := NewImpersonatingFactory(&rest.Config{Host: host, BearerToken: "kubeconfig-token"}, "test", DefaultGroups, 0)
	if err != nil {
		t.Fatal(err)
	}
	f.SetShared(true, nil)
	return f
}

// account is an identity the cluster registry resolved (Member set).
func account(name string, groups ...string) Identity {
	return Identity{Username: name, Groups: groups, Member: []string{}}
}

// TestSharedIdentityEnforcesRoles is the table of what each k9w role may do on a
// shared-identity cluster, request by request (role x verb x namespace). The
// cluster allows everything, so only k9w stands between the account and it: a
// "no" must never reach the cluster, a "yes" must.
func TestSharedIdentityEnforcesRoles(t *testing.T) {
	api := newSharedAPI(t)
	f := sharedFactory(t, api.srv.URL)
	type req struct {
		method, path string
	}
	var (
		listPodsA      = req{"GET", "/api/v1/namespaces/team-a/pods"}
		listPodsB      = req{"GET", "/api/v1/namespaces/team-b/pods"}
		listPodsAll    = req{"GET", "/api/v1/pods"}
		watchPodsA     = req{"GET", "/api/v1/namespaces/team-a/pods?watch=true"}
		getPodA        = req{"GET", "/api/v1/namespaces/team-a/pods/p1"}
		logPodA        = req{"GET", "/api/v1/namespaces/team-a/pods/p1/log"}
		execPodA       = req{"POST", "/api/v1/namespaces/team-a/pods/p1/exec?command=sh"}
		execGetPodA    = req{"GET", "/api/v1/namespaces/team-a/pods/p1/exec?command=sh"}
		pfPodA         = req{"POST", "/api/v1/namespaces/team-a/pods/p1/portforward"}
		deletePodA     = req{"DELETE", "/api/v1/namespaces/team-a/pods/p1"}
		deletePodB     = req{"DELETE", "/api/v1/namespaces/team-b/pods/p1"}
		deletePodsA    = req{"DELETE", "/api/v1/namespaces/team-a/pods"}
		patchDeployA   = req{"PATCH", "/apis/apps/v1/namespaces/team-a/deployments/d1"}
		scaleDeployA   = req{"PATCH", "/apis/apps/v1/namespaces/team-a/deployments/d1/scale"}
		createDeployB  = req{"POST", "/apis/apps/v1/namespaces/team-b/deployments"}
		listSecretsA   = req{"GET", "/api/v1/namespaces/team-a/secrets"}
		getSecretA     = req{"GET", "/api/v1/namespaces/team-a/secrets/s1"}
		watchSecretsA  = req{"GET", "/api/v1/watch/namespaces/team-a/secrets"}
		listSecretsAll = req{"GET", "/api/v1/secrets"}
		createRBA      = req{"POST", "/apis/rbac.authorization.k8s.io/v1/namespaces/team-a/rolebindings"}
		listNS         = req{"GET", "/api/v1/namespaces"}
		getNSA         = req{"GET", "/api/v1/namespaces/team-a"}
		getNSB         = req{"GET", "/api/v1/namespaces/team-b"}
		deleteNSA      = req{"DELETE", "/api/v1/namespaces/team-a"}
		listNodes      = req{"GET", "/api/v1/nodes"}
		deleteNode     = req{"DELETE", "/api/v1/nodes/n1"}
		createCRB      = req{"POST", "/apis/rbac.authorization.k8s.io/v1/clusterrolebindings"}
		listCRDs       = req{"GET", "/apis/apiextensions.k8s.io/v1/customresourcedefinitions"}
		createSAToken  = req{"POST", "/api/v1/namespaces/team-a/serviceaccounts/default/token"}
		listCustomA    = req{"GET", "/apis/example.com/v1/namespaces/team-a/widgets"}
		discovery      = req{"GET", "/apis/apps/v1"}
		version        = req{"GET", "/version"}
		metricsURL     = req{"GET", "/metrics"}
		tokenReview    = req{"POST", "/apis/authentication.k8s.io/v1/tokenreviews"}
		sar            = req{"POST", "/apis/authorization.k8s.io/v1/subjectaccessreviews"}
		ssr            = req{"POST", "/apis/authentication.k8s.io/v1/selfsubjectreviews"}
	)
	all := []req{listPodsA, listPodsB, listPodsAll, watchPodsA, getPodA, logPodA, execPodA, execGetPodA, pfPodA, deletePodA, deletePodB, deletePodsA,
		patchDeployA, scaleDeployA, createDeployB, listSecretsA, getSecretA, watchSecretsA, listSecretsAll, createRBA, listNS, getNSA, getNSB, deleteNSA,
		listNodes, deleteNode, createCRB, listCRDs, createSAToken, listCustomA, discovery, version, metricsURL, tokenReview, sar, ssr}
	public := []req{discovery, version}
	tests := []struct {
		name  string
		id    Identity
		allow []req
	}{
		{"no role", account("nobody"), public},
		{"viewer on all namespaces", account("v", "k9w:viewer"),
			append([]req{listPodsA, listPodsB, listPodsAll, watchPodsA, getPodA, logPodA, listNS, getNSA, getNSB}, public...)},
		{"viewer in team-a", account("va", NSGroup("team-a", "viewer")),
			append([]req{listPodsA, watchPodsA, getPodA, logPodA, getNSA}, public...)},
		{"editor in team-a", account("ea", NSGroup("team-a", "editor")),
			append([]req{listPodsA, watchPodsA, getPodA, logPodA, getNSA, execPodA, execGetPodA, pfPodA, deletePodA, deletePodsA, patchDeployA, scaleDeployA}, public...)},
		{"editor on all namespaces", account("e", "k9w:editor"),
			append([]req{listPodsA, listPodsB, listPodsAll, watchPodsA, getPodA, logPodA, listNS, getNSA, getNSB, execPodA, execGetPodA, pfPodA, deletePodA, deletePodB, deletePodsA, patchDeployA, scaleDeployA, createDeployB}, public...)},
		{"viewer in team-a, editor in team-b", account("mix", NSGroup("team-a", "viewer"), NSGroup("team-b", "editor")),
			append([]req{listPodsA, watchPodsA, getPodA, logPodA, getNSA, getNSB, listPodsB, deletePodB, createDeployB}, public...)},
		{"admin in team-a", account("aa", NSGroup("team-a", "admin")),
			append([]req{listPodsA, watchPodsA, getPodA, logPodA, getNSA, execPodA, execGetPodA, pfPodA, deletePodA, deletePodsA, patchDeployA, scaleDeployA,
				listSecretsA, getSecretA, watchSecretsA, createRBA, createSAToken}, public...)},
		{"k9w cluster admin", account("ca", ClusterAdminGroup),
			append([]req{listPodsA, listPodsB, listPodsAll, watchPodsA, getPodA, logPodA, execPodA, execGetPodA, pfPodA, deletePodA, deletePodB, deletePodsA,
				patchDeployA, scaleDeployA, createDeployB, listSecretsA, getSecretA, watchSecretsA, listSecretsAll, createRBA, listNS, getNSA, getNSB,
				listNodes, listCRDs, createSAToken}, public...)},
		{"admin on all namespaces", account("root", "k9w:admin"), all},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := f.For(tt.id)
			if err != nil {
				t.Fatal(err)
			}
			for _, r := range all {
				api.reset()
				u, _ := url.Parse(api.srv.URL + r.path)
				hr, _ := http.NewRequest(r.method, u.String(), strings.NewReader("{}"))
				code := 0
				resp, err := c.hc.Do(hr)
				switch {
				case err == nil:
					resp.Body.Close()
					code = resp.StatusCode
				case errors.Is(err, ErrSharedDenied):
					code = http.StatusForbidden // a stream is refused with an error
				default:
					t.Fatalf("%s %s: %v", r.method, r.path, err)
				}
				reached := len(api.reset()) > 0
				want := false
				for _, a := range tt.allow {
					if a == r {
						want = true
					}
				}
				switch {
				case want && (!reached || code != 200):
					t.Errorf("%s %s: refused (%d), want allowed", r.method, r.path, code)
				case !want && reached:
					t.Errorf("%s %s: reached the cluster, want refused by k9w", r.method, r.path)
				case !want && code != http.StatusForbidden:
					t.Errorf("%s %s: status %d, want 403", r.method, r.path, code)
				}
			}
		})
	}
}

func TestSharedIdentityRefusesWhatCannotBeEnforced(t *testing.T) {
	api := newSharedAPI(t)
	f := sharedFactory(t, api.srv.URL)
	for _, id := range []Identity{
		account("x", "k9w:ops"),                    // a custom group: its rights are bindings
		account("x", "k9w:viewer", "team-a-users"), // the same, beside a role
		account("x", "system:masters"),
		account("sys:x", "k9w:viewer"),
	} {
		if _, err := f.For(id); err == nil || !IsIdentityError(err) {
			t.Errorf("For(%v) = %v, want an identity error", id.Groups, err)
		}
		if f.CheckIdentity(id) == nil {
			t.Errorf("CheckIdentity(%v) accepted", id.Groups)
		}
	}
	// A request that cannot be read is refused.
	c, _ := f.For(account("root", "k9w:admin"))
	for _, raw := range []string{"/api/v1/namespaces/team-a/pods/p1/log/extra/x", "/api/v1/namespaces/Bad_NS/pods", "/api/v1/watch"} {
		api.reset()
		_, err := c.hc.Get(api.srv.URL + raw)
		if !errors.Is(err, ErrSharedDenied) || len(api.reset()) > 0 {
			t.Errorf("%s: %v, or it reached the cluster", raw, err)
		}
	}
	// No impersonation header leaves, even one a caller sets.
	req, _ := http.NewRequest("GET", api.srv.URL+"/api/v1/namespaces/team-a/pods", nil)
	req.Header.Set("Impersonate-User", "system:admin")
	if _, err := c.hc.Do(req); !errors.Is(err, ErrImpersonationHeaders) {
		t.Fatalf("a request with Impersonate-User: %v", err)
	}
}

// TestSharedIdentityAnswersReviews: "can I" questions are about the account,
// answered by k9w, never by the cluster (which would speak of the kubeconfig).
func TestSharedIdentityAnswersReviews(t *testing.T) {
	api := newSharedAPI(t)
	f := sharedFactory(t, api.srv.URL)
	c, err := f.For(account("ea", NSGroup("team-a", "editor")))
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	for _, tt := range []struct {
		a    Access
		want bool
	}{
		{Access{Verb: "delete", Resource: "pods", Namespace: "team-a"}, true},
		{Access{Verb: "create", Resource: "pods", Subresource: "exec", Namespace: "team-a"}, true},
		{Access{Verb: "delete", Resource: "pods", Namespace: "team-b"}, false},
		{Access{Verb: "get", Resource: "secrets", Namespace: "team-a"}, false},
		{Access{Verb: "list", Resource: "pods"}, false},
		{Access{Verb: "impersonate", Resource: "users"}, false},
		{Access{Verb: "*", Resource: "pods", Namespace: "team-a"}, false},
	} {
		got, err := c.Can(ctx, tt.a)
		if err != nil || got != tt.want {
			t.Errorf("Can(%+v) = %v, %v; want %v", tt.a, got, err, tt.want)
		}
	}
	rules, err := c.Rules(ctx, "team-a")
	if err != nil {
		t.Fatal(err)
	}
	if !RulesAllow(rules.Resources, Attributes{Verb: "patch", Group: "apps", Resource: "deployments", Namespace: "team-a"}) ||
		RulesAllow(rules.Resources, Attributes{Verb: "get", Resource: "secrets", Namespace: "team-a"}) || rules.Incomplete {
		t.Fatalf("rules in team-a: %+v", rules)
	}
	if other, _ := c.Rules(ctx, "team-b"); len(other.Resources) != 0 {
		t.Fatalf("rules in team-b: %+v", other.Resources)
	}
	if seen := api.reset(); len(seen) != 0 {
		t.Fatalf("reviews reached the cluster: %v", seen)
	}
}

// TestSharedIdentityTellsOfRefusedWrites: a write the cluster refuses (the
// kubeconfig lost rights) asks for a new reading of the ceiling; a read does not.
func TestSharedIdentityTellsOfRefusedWrites(t *testing.T) {
	api := newSharedAPI(t)
	api.status = http.StatusForbidden
	f := sharedFactory(t, api.srv.URL)
	var n atomic.Int32
	done := make(chan struct{}, 4)
	f.SetShared(true, func() { n.Add(1); done <- struct{}{} })
	c, _ := f.For(account("e", "k9w:editor"))
	ctx := context.Background()
	if _, err := c.ListTable(ctx, GVR{Version: "v1", Resource: "pods"}, "team-a", Selectors{}, ""); err == nil {
		t.Fatal("list: no error")
	}
	if err := c.Delete(ctx, GVR{Version: "v1", Resource: "pods"}, "team-a", "p1", nil, ""); err == nil {
		t.Fatal("delete: no error")
	}
	<-done
	if n.Load() != 1 {
		t.Fatalf("told %d times, want 1 (the write only)", n.Load())
	}
}

// TestSharedIdentityRefusesUpgrades: a refused exec gets an API 403, not a
// network error, and nothing reaches the cluster.
func TestSharedIdentityRefusesUpgrades(t *testing.T) {
	api := newSharedAPI(t)
	f := sharedFactory(t, api.srv.URL)
	c, _ := f.For(account("v", "k9w:viewer"))
	_, err := c.Exec(context.Background(), "team-a", "p1", ExecOptions{Command: []string{"sh"}, Stdin: strings.NewReader(""), Stdout: io.Discard})
	se, ok := AsStatus(err)
	if !ok || se.Code != http.StatusForbidden {
		var as apierrors.APIStatus
		if !errors.As(err, &as) || as.Status().Code != http.StatusForbidden {
			t.Fatalf("exec as a viewer: %v", err)
		}
	}
	if seen := api.reset(); len(seen) != 0 {
		t.Fatalf("the exec reached the cluster: %v", seen)
	}
}

func TestSharedModeSwitch(t *testing.T) {
	api := newSharedAPI(t)
	f := sharedFactory(t, api.srv.URL)
	id := account("v", "k9w:viewer")
	shared, _ := f.For(id)
	f.SetShared(false, nil)
	imp, err := f.For(id)
	if err != nil || imp == shared {
		t.Fatalf("back to impersonation: same client or %v", err)
	}
	if f.ImpersonatedUser() == "" {
		t.Fatal("no impersonated user in impersonation mode")
	}
	f.SetShared(true, nil)
	if f.ImpersonatedUser() != "" {
		t.Fatal("an impersonated user in shared mode")
	}
}

func TestRequestAttributes(t *testing.T) {
	for _, tt := range []struct {
		method, path string
		want         Attributes
		ok           bool
	}{
		{"GET", "/api/v1/pods", Attributes{Verb: "list", Resource: "pods"}, true},
		{"GET", "/api/v1/namespaces/a/pods/p/log?follow=true", Attributes{Verb: "get", Resource: "pods", Subresource: "log", Namespace: "a", Name: "p"}, true},
		{"GET", "/api/v1/namespaces/a/pods?watch=1", Attributes{Verb: "watch", Resource: "pods", Namespace: "a"}, true},
		{"GET", "/api/v1/watch/namespaces/a/pods/p", Attributes{Verb: "watch", Resource: "pods", Namespace: "a", Name: "p"}, true},
		{"GET", "/apis/apps/v1/namespaces/a/deployments/d/scale", Attributes{Verb: "get", Group: "apps", Resource: "deployments", Subresource: "scale", Namespace: "a", Name: "d"}, true},
		{"DELETE", "/apis/apps/v1/namespaces/a/deployments", Attributes{Verb: "deletecollection", Group: "apps", Resource: "deployments", Namespace: "a"}, true},
		{"GET", "/api/v1/namespaces/a", Attributes{Verb: "get", Resource: "namespaces", Namespace: "a", Name: "a"}, true},
		{"PUT", "/api/v1/namespaces/a/finalize", Attributes{Verb: "update", Resource: "namespaces", Subresource: "finalize", Namespace: "a", Name: "a"}, true},
		{"GET", "/api/v1/namespaces/a/pods/p/exec", Attributes{Verb: "create", Resource: "pods", Subresource: "exec", Namespace: "a", Name: "p"}, true},
		{"GET", "/api/v1/namespaces/a/services/s/proxy/x/y", Attributes{Verb: "get", Resource: "services", Subresource: "proxy", Namespace: "a", Name: "s"}, true},
		{"GET", "/version", Attributes{Verb: "get", NonResource: true, Path: "/version"}, true},
		{"GET", "/apis/apps/v1", Attributes{Verb: "get", NonResource: true, Path: "/apis/apps/v1"}, true},
		{"POST", "/api/v1/namespaces/a/pods?watch=true", Attributes{}, false},
		{"OPTIONS", "/api/v1/pods", Attributes{}, false},
		{"GET", "/api/v1//pods", Attributes{}, false},
		{"GET", "/api/v1/namespaces/a/../b/pods", Attributes{}, false},
		{"GET", "/api/v1/namespaces/a/pods/p/log/x", Attributes{}, false},
	} {
		u, err := url.Parse("https://h" + tt.path)
		if err != nil {
			t.Fatal(err)
		}
		got, ok := RequestAttributes(tt.method, u, "")
		if ok != tt.ok || ok && got != tt.want {
			t.Errorf("%s %s = %+v, %v; want %+v, %v", tt.method, tt.path, got, ok, tt.want, tt.ok)
		}
	}
	// Behind a proxy path, only that path is the API.
	u, _ := url.Parse("https://h/k8s/c1/api/v1/pods")
	if a, ok := RequestAttributes("GET", u, "/k8s/c1"); !ok || a.Resource != "pods" {
		t.Errorf("with a prefix: %+v %v", a, ok)
	}
	u, _ = url.Parse("https://h/other/api/v1/pods")
	if _, ok := RequestAttributes("GET", u, "/k8s/c1"); ok {
		t.Error("a path outside the prefix was read")
	}
}

// TestLevels: the ceiling of each role's own rules is that role, and one role
// short is the role below.
func TestLevels(t *testing.T) {
	for _, l := range []Level{LevelViewer, LevelEditor, LevelAdmin} {
		if got, _ := NamespaceLevel(RoleRules(l)); got != l {
			t.Errorf("namespace level of %v's rules = %v", l, got)
		}
	}
	for _, l := range []Level{LevelViewer, LevelEditor, LevelClusterAdmin, LevelFull} {
		if got, _ := WideLevel(RoleRules(l)); got != l {
			t.Errorf("wide level of %v's rules = %v", l, got)
		}
	}
	// The built-in "edit" without Secrets: an editor, not an admin; the reason names Secrets.
	if got, why := NamespaceLevel(RoleRules(LevelEditor)); got != LevelEditor || len(why) == 0 || !strings.Contains(why[0], "secrets") {
		t.Errorf("editor rules: %v %v", got, why)
	}
	// Read access to some objects only (resourceNames) is no role.
	named := []ResourceRule{{Verbs: []string{"*"}, APIGroups: []string{"*"}, Resources: []string{"*"}, ResourceNames: []string{"x"}}}
	if got, _ := NamespaceLevel(named); got != LevelNone {
		t.Errorf("rules with resource names: %v", got)
	}
	if got, _ := NamespaceLevel(nil); got != LevelNone {
		t.Errorf("no rules: %v", got)
	}
	// Wildcards count.
	star := []ResourceRule{{Verbs: []string{"get", "list", "watch"}, APIGroups: []string{"*"}, Resources: []string{"*"}}}
	if got, _ := NamespaceLevel(star); got != LevelViewer {
		t.Errorf("read of everything: %v", got)
	}
	if got, _ := WideLevel(star); got != LevelViewer {
		t.Errorf("read of everything, cluster-wide: %v", got)
	}
}

// TestSharedIdentityReadOnlyClient: the assistant's read-only client keeps the
// role check underneath (a viewer reads no Secrets through it either).
func TestSharedIdentityReadOnlyClient(t *testing.T) {
	api := newSharedAPI(t)
	f := sharedFactory(t, api.srv.URL)
	c, _ := f.For(account("v", "k9w:viewer"))
	ro := c.ReadOnly()
	ctx := context.Background()
	if _, err := ro.ListTable(ctx, GVR{Version: "v1", Resource: "secrets"}, "team-a", Selectors{}, ""); err == nil {
		t.Fatal("a viewer listed Secrets through the read-only client")
	}
	// The fake answers no Table: any answer but a 403 means the list was let through.
	if _, err := ro.ListTable(ctx, GVR{Version: "v1", Resource: "pods"}, "team-a", Selectors{}, ""); err != nil {
		if se, ok := AsStatus(err); !ok || se.Code == http.StatusForbidden {
			t.Fatalf("a viewer could not list pods: %v", err)
		}
	}
	for _, s := range api.reset() {
		if strings.Contains(s, "secrets") {
			t.Fatalf("the Secrets list reached the cluster: %s", s)
		}
	}
}
