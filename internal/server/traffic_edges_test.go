package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/traffic"
)

// tmProxy passes requests to a, except those cut says to break (the connection
// drops, as with an API server that goes away) or forbid says to refuse.
type tmProxy struct {
	*tmAPI
	cut, forbid atomic.Value // func(path string) bool
}

func newTMProxy(t *testing.T) *tmProxy {
	t.Helper()
	p := &tmProxy{tmAPI: newTMAPI(t)}
	u, err := url.Parse(p.srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	rp := httputil.NewSingleHostReverseProxy(u)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if f, _ := p.cut.Load().(func(string) bool); f != nil && f(r.URL.Path) {
			panic(http.ErrAbortHandler)
		}
		if f, _ := p.forbid.Load().(func(string) bool); f != nil && f(r.URL.Path) {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusForbidden)
			_, _ = io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"forbidden"}`)
			return
		}
		rp.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	p.tmAPI = &tmAPI{srv: front}
	return p
}

var tmRoutes = []string{
	"/api/traffic",
	"/api/traffic/focus?kind=Deployment&namespace=shop&name=web",
	"/api/traffic/edge?from=Deployment/shop/web&to=Deployment/shop/checkout",
	"/api/traffic/callers?kind=Deployment&namespace=shop&name=checkout",
}

var tmAdmin = kube.Identity{Username: "alice", Groups: []string{"k9w:super-admin"}}

func tmOn(string) bool { return true }

func TestTrafficEveryRouteWithoutASource(t *testing.T) {
	e := tmEnv(t, newTMAPI(t), &tmSources{}, tmAdmin, tmOn, nil)
	for _, path := range tmRoutes {
		if w := e.do("GET", path, "", false); w.Code != 200 {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		} else if !strings.Contains(w.Body.String(), `"supported":false`) && !strings.Contains(path, "callers") {
			t.Errorf("%s claims support: %s", path, w.Body)
		}
	}
}

func TestTrafficAnswersARepeatFromTheMemoUntilDropped(t *testing.T) {
	src := &tmSources{on: map[string]bool{"default": true}}
	e := tmEnv(t, newTMAPI(t), src, tmAdmin, tmOn, nil)
	for _, path := range tmRoutes {
		first := e.do("GET", path, "", false)
		n := src.calls.Load()
		again := e.do("GET", path, "", false)
		if first.Code != 200 || again.Body.String() != first.Body.String() || src.calls.Load() != n {
			t.Errorf("%s: %d, %d more queries", path, again.Code, src.calls.Load()-n)
		}
	}
	e.s.DropTraffic()
	if len(e.s.trafficMemo) != 0 {
		t.Fatal("memo kept")
	}
}

func TestTrafficBadRequests(t *testing.T) {
	e := tmEnv(t, newTMAPI(t), &tmSources{}, tmAdmin, tmOn, nil)
	for path, want := range map[string]string{
		"/api/traffic/focus?kind=Deployment&kind=Service":                                  "given more than once",
		"/api/traffic/focus?kind=Deployment&namespace=shop&name=BAD/x":                     "invalid name",
		"/api/traffic/focus?kind=Deployment&namespace=shop&name=web&window=2y":             "window",
		"/api/traffic/edge?from=a&from=b":                                                  "given more than once",
		"/api/traffic/edge?from=Deployment/shop/web&to=Deployment/shop/checkout&window=2y": "window",
		"/api/traffic/callers?kind=Deployment&kind=Service":                                "given more than once",
		"/api/traffic/callers?kind=Deployment&namespace=BAD&name=web":                      "invalid namespace",
		"/api/traffic/callers?kind=Deployment&namespace=shop&name=":                        "invalid name",
	} {
		w := e.do("GET", path, "", false)
		if w.Code != 400 || errorCode(t, w) != "bad_request" || !strings.Contains(w.Body.String(), want) {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
	r := httptest.NewRequest("GET", "/api/traffic", nil)
	r.URL.RawQuery = "a=%zz"
	if _, err := parseUniqueQuery(r); err == nil || !strings.Contains(err.Error(), "malformed") {
		t.Errorf("malformed: %v", err)
	}
}

// An account the cluster client refuses to impersonate gets that answer on
// every route that lists with it.
func TestTrafficWithoutAUsableClient(t *testing.T) {
	src := &tmSources{on: map[string]bool{"default": true}}
	e := tmEnv(t, newTMAPI(t), src, kube.Identity{Username: "system:admin", Groups: []string{"k9w:super-admin"}}, tmOn, nil)
	for _, path := range tmRoutes {
		if w := e.do("GET", path, "", false); w.Code != 403 {
			t.Errorf("%s: %d %s", path, w.Code, w.Body)
		}
	}
}

// A cluster that stops answering while it is listed is an error, never a
// partial map.
func TestTrafficListingFailsAsAWhole(t *testing.T) {
	for name, cut := range map[string]func(string) bool{
		"the services":   func(p string) bool { return strings.HasSuffix(p, "/services") },
		"the namespaces": func(p string) bool { return p == "/api/v1/namespaces" },
	} {
		api := newTMProxy(t)
		api.cut.Store(cut)
		e := tmEnv(t, api.tmAPI, &tmSources{on: map[string]bool{"default": true}}, tmAdmin, tmOn, nil)
		for _, path := range tmRoutes {
			w := e.do("GET", path, "", false)
			if w.Code < 500 || strings.Contains(w.Body.String(), `"nodes"`) {
				t.Errorf("%s, %s: %d %s", name, path, w.Code, w.Body)
			}
		}
	}
}

func tmMap(t *testing.T, e *writeEnv, path string) (traffic.Map, string) {
	t.Helper()
	w := e.do("GET", path, "", false)
	var m traffic.Map
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &m) != nil {
		t.Fatalf("%s: %d %s", path, w.Code, w.Body)
	}
	return m, w.Body.String()
}

// Where RBAC refuses the cluster-wide list, only the asked namespace is listed;
// where the namespace list alone is refused, the asked namespace still counts.
func TestTrafficUnderPartialRBAC(t *testing.T) {
	src := func() *tmSources { return &tmSources{on: map[string]bool{"default": true}} }

	api := newTMProxy(t)
	api.forbid.Store(func(p string) bool { return p == "/api/v1/namespaces" })
	_, body := tmMap(t, tmEnv(t, api.tmAPI, src(), tmAdmin, tmOn, nil), "/api/traffic?namespace=shop")
	if !strings.Contains(body, "Deployment/shop/web") {
		t.Errorf("namespace list refused: %s", body)
	}

	api = newTMProxy(t)
	api.forbid.Store(func(p string) bool { return !strings.Contains(p, "/namespaces/shop/") })
	_, body = tmMap(t, tmEnv(t, api.tmAPI, src(), tmAdmin, tmOn, nil), "/api/traffic?namespace=shop")
	if !strings.Contains(body, "Deployment/shop/web") {
		t.Errorf("one namespace: %s", body)
	}
	// The asked namespace is refused too: nothing of it is shown.
	_, body = tmMap(t, tmEnv(t, api.tmAPI, src(), tmAdmin, tmOn, nil), "/api/traffic?namespace=payments")
	if strings.Contains(body, "Deployment/payments/billing") {
		t.Errorf("refused namespace shown: %s", body)
	}

	// The cluster-wide list is refused and the namespaced one breaks.
	api = newTMProxy(t)
	api.forbid.Store(func(p string) bool { return !strings.Contains(p, "/namespaces/") })
	api.cut.Store(func(p string) bool { return strings.Contains(p, "/namespaces/shop/") })
	w := tmEnv(t, api.tmAPI, src(), tmAdmin, tmOn, nil).do("GET", "/api/traffic?namespace=shop", "", false)
	if w.Code < 500 {
		t.Errorf("broken retry: %d %s", w.Code, w.Body)
	}
}

func TestTrafficListsOnlyUsableGrantedNamespaces(t *testing.T) {
	api := newTMProxy(t)
	e := tmEnv(t, api.tmAPI, &tmSources{}, kube.Identity{Username: "cadmin", Groups: []string{"k9w:cluster-admin"}}, tmOn, nil)
	id := kube.Identity{Username: "cadmin", Groups: []string{"k9w:cluster-admin"}}
	c, err := e.s.kube.For(kube.Identity{Username: "cadmin", Groups: []string{"k9w:viewer"}})
	if err != nil {
		t.Fatal(err)
	}
	// Empty, protected and hidden namespaces are not listed, and no more than
	// the bound of the rest.
	nss := []string{"", "k9w", "hidden", "shop"}
	for i := range maxTrafficNamespaces {
		nss = append(nss, fmt.Sprintf("n%03d", i))
	}
	hide := func(ns, _ string) bool { return ns == "hidden" }
	snap, err := e.s.trafficListNamespaces(context.Background(), c, id, nss, hide, "")
	if err != nil {
		t.Fatal(err)
	}
	v := snap.scope.Visible
	if !v["shop"] || v["k9w"] || v["hidden"] || v[""] || len(v) != maxTrafficNamespaces-3 || snap.scope.SeesAll {
		t.Fatalf("%d visible, seesAll %v", len(v), snap.scope.SeesAll)
	}
	api.cut.Store(func(p string) bool { return strings.Contains(p, "/namespaces/shop/") })
	if _, err := e.s.trafficListNamespaces(context.Background(), c, id, []string{"shop"}, nil, ""); err == nil {
		t.Fatal("a broken namespace list is no error")
	}
}

func TestTrafficBoundsTheObjectsOfOneKind(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		var out []string
		if strings.HasSuffix(r.URL.Path, "/services") {
			for i := range maxTrafficObjects + 1 {
				out = append(out, fmt.Sprintf(`{"metadata":{"namespace":"shop","name":"s%d"}}`, i))
			}
		}
		_, _ = io.WriteString(w, `{"items":[`+strings.Join(out, ",")+`]}`)
	}))
	t.Cleanup(srv.Close)
	e := tmEnv(t, &tmAPI{srv: srv}, &tmSources{}, tmAdmin, tmOn, nil)
	c, err := e.s.kube.For(tmAdmin)
	if err != nil {
		t.Fatal(err)
	}
	svcs, _, ok, _, err := e.s.listScopeObjects(context.Background(), c, tmAdmin, "")
	if err != nil || !ok || len(svcs) != maxTrafficObjects {
		t.Fatalf("%d services, ok %v, %v", len(svcs), ok, err)
	}
}

type tmRanged struct{ *tmSources }

func (s tmRanged) QueryRange(string) (traffic.RangeQuery, string) { return nil, "r" }

func TestTrafficSourceHelpers(t *testing.T) {
	s := &Server{}
	if q, rq, scope := s.trafficQueryFor("default"); q != nil || rq != nil || scope != "" {
		t.Error("a query without a source")
	}
	if _, err := s.DetectTraffic(context.Background(), ""); !errors.Is(err, traffic.ErrNoSource) {
		t.Errorf("detect: %v", err)
	}
	var asked string
	s.trafficSource = func(c string) string { asked = c; return "obi" }
	if m := s.trafficSourceFor(""); asked != "default" || m != traffic.NormalizeSourceMode("obi") {
		t.Errorf("%q %q", asked, m)
	}
	s.sizing = tmRanged{&tmSources{on: map[string]bool{"default": true}}}
	if q, _, scope := s.trafficQueryFor("default"); q == nil || scope != "tm-default" {
		t.Errorf("scope %q", scope)
	}
	for kind, want := range map[traffic.NodeKind]kube.GVR{
		traffic.NodeDeployment: deployGVR, traffic.NodeStatefulSet: stsGVR, traffic.NodeDaemonSet: dsGVR, traffic.NodeService: svcGVR,
	} {
		if got := gvrForNodeKind(kind); got != want {
			t.Errorf("%s: %v", kind, got)
		}
	}
}

// Protected namespaces, and objects without one, never become visible through
// what the cluster-wide lists answer.
func TestTrafficVisibilityOfAClusterAdmin(t *testing.T) {
	var refuseNS atomic.Bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		out := ""
		if r.URL.Path == "/api/v1/namespaces" {
			if refuseNS.Load() {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"forbidden"}`)
				return
			}
			out = `{"metadata":{"name":"k9w"}},{"metadata":{"name":"shop"}}`
		}
		if strings.HasSuffix(r.URL.Path, "/services") {
			out = `{"metadata":{"name":"cluster-wide"}},{"metadata":{"namespace":"k9w","name":"k9w"}},{"metadata":{"namespace":"hidden","name":"h"}},{"metadata":{"namespace":"shop","name":"web"}}`
		}
		_, _ = io.WriteString(w, `{"items":[`+out+`]}`)
	}))
	t.Cleanup(srv.Close)
	id := kube.Identity{Username: "cadmin", Groups: []string{"k9w:cluster-admin"}}
	e := tmEnv(t, &tmAPI{srv: srv}, &tmSources{}, id, tmOn, nil)
	c, err := e.s.kube.For(kube.Identity{Username: "cadmin", Groups: []string{"k9w:viewer"}})
	if err != nil {
		t.Fatal(err)
	}
	snap, err := e.s.trafficListClusterWide(context.Background(), c, id, func(ns, _ string) bool { return ns == "hidden" }, "")
	if err != nil {
		t.Fatal(err)
	}
	v := snap.scope.Visible
	if !v["shop"] || v["k9w"] || v["hidden"] || v[""] || snap.scope.SeesAll {
		t.Fatalf("%v seesAll %v", v, snap.scope.SeesAll)
	}
	refuseNS.Store(true)
	// A protected namespace asked for by name stays invisible even where the
	// namespace list is refused.
	named, err := e.s.trafficListClusterWide(context.Background(), c, id, nil, "k9w")
	if err != nil || named.scope.Visible["k9w"] {
		t.Fatalf("%v %v", named.scope.Visible, err)
	}
	whole, err := e.s.trafficSnapshot(context.Background(), httptest.NewRequest("GET", "/api/traffic", nil), c, id, "")
	if err != nil || whole.scope.HiddenObject == nil || whole.scope.HiddenObject(traffic.NodeDeployment, "shop", "web") {
		t.Fatalf("%v", err)
	}
}

// A namespace-scoped account gets an error, not a part, when its list breaks.
func TestTrafficOfANamespaceScopedAccountWhoseListBreaks(t *testing.T) {
	api := newTMProxy(t)
	api.cut.Store(func(p string) bool { return strings.Contains(p, "/namespaces/shop/") })
	e := tmEnv(t, api.tmAPI, &tmSources{on: map[string]bool{"default": true}}, kube.Identity{Username: "bob", Groups: []string{"k9w:viewer"}}, tmOn, nil)
	if _, err := e.s.clusters.SetAccess(context.Background(), "default", []clusters.AccessEntry{nsEntry("user", "bob", "viewer", "shop")}); err != nil {
		t.Fatal(err)
	}
	if w := e.do("GET", "/api/traffic", "", false); w.Code < 500 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
}
