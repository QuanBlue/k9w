package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/promcache"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/store"
	"github.com/QuanBlue/k9w/internal/traffic"
	"github.com/QuanBlue/k9w/internal/ws"
)

// tmAPI is a fake Kubernetes API server with workloads and Services in four
// namespaces: shop, payments, secret-ns, and k9w (protected).
// RBAC is simulated via allowNS (nil = cluster-wide allowed; empty = nothing
// allowed; non-empty = only those namespaces allowed).
type tmAPI struct {
	srv     *httptest.Server
	mu      sync.Mutex
	allowNS map[string]bool // nil = cluster-wide allowed
	paths   []string
}

func tmDeployJSON(ns, name, app string) string {
	return fmt.Sprintf(`{"apiVersion":"apps/v1","kind":"Deployment","metadata":{"namespace":%q,"name":%q},"spec":{"template":{"metadata":{"labels":{"app":%q}}}}}`, ns, name, app)
}

func tmSTSJSON(ns, name, app string) string {
	return fmt.Sprintf(`{"apiVersion":"apps/v1","kind":"StatefulSet","metadata":{"namespace":%q,"name":%q},"spec":{"template":{"metadata":{"labels":{"app":%q}}}}}`, ns, name, app)
}

func tmSvcJSON(ns, name, ip, app string) string {
	return fmt.Sprintf(`{"apiVersion":"v1","kind":"Service","metadata":{"namespace":%q,"name":%q},"spec":{"type":"ClusterIP","clusterIP":%q,"selector":{"app":%q}}}`, ns, name, ip, app)
}

func newTMAPI(t *testing.T) *tmAPI {
	t.Helper()
	a := &tmAPI{}
	items := func(w http.ResponseWriter, objs ...string) {
		io.WriteString(w, `{"items":[`+strings.Join(objs, ",")+`]}`)
	}
	forbid := func(w http.ResponseWriter, what string) {
		w.WriteHeader(403)
		io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"`+what+` is forbidden"}`)
	}

	deploys := map[string][]string{
		"shop":      {tmDeployJSON("shop", "web", "web"), tmDeployJSON("shop", "checkout", "checkout"), tmDeployJSON("shop", "quiet-worker", "quiet-worker")},
		"payments":  {tmDeployJSON("payments", "billing", "billing")},
		"secret-ns": {tmDeployJSON("secret-ns", "vault-proxy", "vault-proxy"), tmDeployJSON("secret-ns", "shadow-db", "shadow-db")},
		"k9w":       {tmDeployJSON("k9w", "k9w-server", "k9w-server")},
	}
	stss := map[string][]string{
		"shop": {tmSTSJSON("shop", "cache", "cache")},
	}
	svcs := map[string][]string{
		"shop":      {tmSvcJSON("shop", "web", "10.96.1.1", "web"), tmSvcJSON("shop", "checkout", "10.96.1.2", "checkout")},
		"payments":  {tmSvcJSON("payments", "billing", "10.96.2.1", "billing")},
		"secret-ns": {tmSvcJSON("secret-ns", "vault-proxy", "10.96.3.1", "vault-proxy")},
		"k9w":       {tmSvcJSON("k9w", "k9w-server", "10.96.4.1", "k9w-server")},
	}
	order := []string{"shop", "payments", "secret-ns", "k9w"}

	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.paths = append(a.paths, r.URL.Path)
		allow := a.allowNS
		a.mu.Unlock()

		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		if p == "/api/v1/namespaces" {
			if allow != nil {
				forbid(w, "namespaces")
				return
			}
			var nsObjs []string
			for _, n := range order {
				nsObjs = append(nsObjs, fmt.Sprintf(`{"metadata":{"name":%q}}`, n))
			}
			items(w, nsObjs...)
			return
		}
		ns := ""
		if parts := strings.Split(p, "/"); len(parts) > 2 && parts[len(parts)-3] == "namespaces" {
			ns = parts[len(parts)-2]
		}
		res := p[strings.LastIndex(p, "/")+1:]
		if allow != nil {
			if ns == "" || !allow[ns] {
				forbid(w, res)
				return
			}
		}
		var table map[string][]string
		switch res {
		case "deployments":
			table = deploys
		case "statefulsets":
			table = stss
		case "daemonsets":
			items(w)
			return
		case "services":
			table = svcs
		default:
			w.WriteHeader(404)
			return
		}
		var out []string
		for _, n := range order {
			if ns == "" || ns == n {
				out = append(out, table[n]...)
			}
		}
		items(w, out...)
	}))
	t.Cleanup(a.srv.Close)
	return a
}

// tmSources is a fake SizingSources serving OTel + OBI traffic metrics for tests.
type tmSources struct {
	mu      sync.Mutex
	on      map[string]bool
	mode    string // "normal", "no_series", "no_labels", "unreachable", "empty_traffic"
	calls   atomic.Int32
	asked   []string
	scopeID string
}

func (f *tmSources) Params(context.Context) (rightsizing.Params, error) {
	return rightsizing.DefaultParams(), nil
}

func (f *tmSources) Query(cluster string) (rightsizing.Query, string) {
	f.mu.Lock()
	ok := f.on[cluster]
	sid := f.scopeID
	f.mu.Unlock()
	if !ok {
		return nil, ""
	}
	if sid == "" {
		sid = "tm-" + cluster
	}
	return f.query, sid
}

func (f *tmSources) query(_ context.Context, expr string) ([]promcache.Sample, error) {
	f.calls.Add(1)
	f.mu.Lock()
	f.asked = append(f.asked, expr)
	mode := f.mode
	f.mu.Unlock()

	if mode == "unreachable" {
		return nil, errors.New("connection refused")
	}
	if mode == "no_series" {
		return nil, nil
	}
	if mode == "no_labels" {
		if expr == `count(traces_service_graph_request_total)` {
			return []promcache.Sample{{Value: 5}}, nil
		}
		return nil, nil
	}

	// Normal or empty_traffic detection answers.
	if strings.HasPrefix(expr, "count(") {
		return []promcache.Sample{{Value: 10}}, nil
	}
	if mode == "empty_traffic" {
		return nil, nil
	}

	// Latency histograms (seconds).
	if strings.Contains(expr, "request_server_seconds_bucket") {
		v := 0.015
		if strings.Contains(expr, "0.95") {
			v = 0.085
		}
		return []promcache.Sample{
			{Labels: map[string]string{
				"client": "web", "server": "checkout",
				"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web",
				"server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout",
			}, Value: v},
			{Labels: map[string]string{
				"client": "vault-proxy", "server": "shadow-db",
				"client_k8s_namespace_name": "secret-ns", "client_k8s_deployment_name": "vault-proxy",
				"server_k8s_namespace_name": "secret-ns", "server_k8s_deployment_name": "shadow-db",
			}, Value: 0.99},
		}, nil
	}

	// OTel failed total.
	if strings.Contains(expr, "traces_service_graph_request_failed_total") {
		return []promcache.Sample{
			{Labels: map[string]string{
				"client": "web", "server": "checkout",
				"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web",
				"server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout",
			}, Value: 2.0},
		}, nil
	}

	// OTel request total:
	// - shop/web -> shop/checkout (20 rps, 2 failed = 10%)
	// - shop/checkout -> payments/billing (12 rps)
	// - secret-ns/vault-proxy -> shop/checkout (5 rps)
	// - k9w/k9w-server -> shop/checkout (3 rps)
	// - secret-ns/vault-proxy -> secret-ns/shadow-db (99 rps, hidden-to-hidden)
	// - user -> shop/web (30 rps, UntracedCaller)
	// - shop/checkout -> mystery-internal-host (virtual unresolved)
	if strings.Contains(expr, "traces_service_graph_request_total") {
		return []promcache.Sample{
			{Labels: map[string]string{
				"client": "web", "server": "checkout",
				"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web",
				"server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout",
			}, Value: 20.0},
			{Labels: map[string]string{
				"client": "checkout", "server": "billing",
				"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "checkout",
				"server_k8s_namespace_name": "payments", "server_k8s_deployment_name": "billing",
			}, Value: 12.0},
			{Labels: map[string]string{
				"client": "vault-proxy", "server": "checkout",
				"client_k8s_namespace_name": "secret-ns", "client_k8s_deployment_name": "vault-proxy",
				"server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout",
			}, Value: 5.0},
			{Labels: map[string]string{
				"client": "k9w-server", "server": "checkout",
				"client_k8s_namespace_name": "k9w", "client_k8s_deployment_name": "k9w-server",
				"server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout",
			}, Value: 3.0},
			{Labels: map[string]string{
				"client": "vault-proxy", "server": "shadow-db",
				"client_k8s_namespace_name": "secret-ns", "client_k8s_deployment_name": "vault-proxy",
				"server_k8s_namespace_name": "secret-ns", "server_k8s_deployment_name": "shadow-db",
			}, Value: 99.0},
			{Labels: map[string]string{
				"client": "user", "server": "web", "connection_type": "virtual_node", "virtual_node": "client",
				"server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "web",
			}, Value: 30.0},
			{Labels: map[string]string{
				"client": "checkout", "server": "mystery-internal-host", "connection_type": "virtual_node", "virtual_node": "server",
				"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "checkout",
			}, Value: 4.0},
		}, nil
	}

	// OBI network flows:
	// - shop/checkout <-> shop/cache (unknown direction -> undirected 1500 B/s)
	// - secret-ns/vault-proxy -> secret-ns/shadow-db (hidden-to-hidden)
	if strings.Contains(expr, "obi_network_flow_bytes_total") {
		return []promcache.Sample{
			{Labels: map[string]string{
				"direction": "unknown", "instance": "n1:9400",
				"k8s_src_namespace": "shop", "k8s_src_owner_name": "checkout", "k8s_src_owner_type": "Deployment",
				"k8s_dst_namespace": "shop", "k8s_dst_owner_name": "cache", "k8s_dst_owner_type": "StatefulSet",
			}, Value: 1500.0},
			{Labels: map[string]string{
				"direction": "request", "instance": "n1:9400",
				"k8s_src_namespace": "secret-ns", "k8s_src_owner_name": "vault-proxy", "k8s_src_owner_type": "Deployment",
				"k8s_dst_namespace": "secret-ns", "k8s_dst_owner_name": "shadow-db", "k8s_dst_owner_type": "Deployment",
			}, Value: 8888.0},
		}, nil
	}
	return nil, nil
}

func tmEnv(t *testing.T, api *tmAPI, src *tmSources, id kube.Identity, trafficOn func(string) bool, trafficSource func(string) string) *writeEnv {
	t.Helper()
	auth := &writeAuth{stepUp: true, id: &id}
	return newEnvWith(t, api.srv.URL, false, auth, func(o *Options) {
		o.Sizing = src
		o.TrafficOn = trafficOn
		o.TrafficSource = trafficSource
	}, "--protected-namespaces=k9w")
}

func TestTrafficFeatureOffAndMeFlag(t *testing.T) {
	api := newTMAPI(t)
	src := &tmSources{on: map[string]bool{"default": true}}
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}

	// nil TrafficOn => off.
	off := tmEnv(t, api, src, id, nil, nil)
	for _, path := range []string{
		"/api/traffic",
		"/api/traffic/focus?kind=Deployment&namespace=shop&name=web",
		"/api/traffic/edge?from=Deployment/shop/web&to=Deployment/shop/checkout",
		"/api/traffic/callers?kind=Deployment&namespace=shop&name=checkout",
	} {
		w := off.do("GET", path, "", false)
		if w.Code != 403 || errorCode(t, w) != "feature_disabled" {
			t.Errorf("%s off: %d %s", path, w.Code, w.Body)
		}
	}
	if me := off.do("GET", "/api/me", "", false).Body.String(); !strings.Contains(me, `"trafficmap":false`) {
		t.Errorf("/api/me off: %s", me)
	}

	// Dynamic per-cluster toggle.
	var enabled atomic.Bool
	enabled.Store(true)
	on := tmEnv(t, api, src, id, func(string) bool { return enabled.Load() }, nil)
	if me := on.do("GET", "/api/me", "", false).Body.String(); !strings.Contains(me, `"trafficmap":true`) {
		t.Errorf("/api/me on: %s", me)
	}
	if w := on.do("GET", "/api/traffic", "", false); w.Code != 200 {
		t.Fatalf("on: %d %s", w.Code, w.Body)
	}
	enabled.Store(false)
	if me := on.do("GET", "/api/me", "", false).Body.String(); !strings.Contains(me, `"trafficmap":false`) {
		t.Errorf("/api/me toggled off: %s", me)
	}
	if w := on.do("GET", "/api/traffic", "", false); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
		t.Errorf("toggled off: %d %s", w.Code, w.Body)
	}
}

func TestTrafficEmptyStatesAndValidation(t *testing.T) {
	api := newTMAPI(t)
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:super-admin"}}

	// 1. no_source (cluster has no Prometheus).
	noSrc := &tmSources{on: map[string]bool{}}
	e := tmEnv(t, api, noSrc, id, func(string) bool { return true }, nil)
	w := e.do("GET", "/api/traffic", "", false)
	var m traffic.Map
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &m) != nil || m.Supported || m.Code != traffic.CodeNoSource || m.Message == "" {
		t.Fatalf("no_source: %d %s", w.Code, w.Body)
	}

	// 2. no_series, no_labels, unreachable, empty_traffic.
	for _, tc := range []struct {
		mode          string
		wantSupported bool
		wantCode      traffic.Code
	}{
		{"no_series", false, traffic.CodeNoSeries},
		{"no_labels", false, traffic.CodeNoLabels},
		{"unreachable", false, traffic.CodeUnreachable},
		{"empty_traffic", true, traffic.CodeNoTraffic},
	} {
		src := &tmSources{on: map[string]bool{"default": true}, mode: tc.mode, scopeID: "sc-" + tc.mode}
		env := tmEnv(t, api, src, id, func(string) bool { return true }, nil)
		w := env.do("GET", "/api/traffic", "", false)
		var out traffic.Map
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &out) != nil {
			t.Fatalf("%s: %d %s", tc.mode, w.Code, w.Body)
		}
		if out.Supported != tc.wantSupported || out.Code != tc.wantCode || out.Message == "" {
			t.Errorf("%s: got supported=%v code=%q msg=%q", tc.mode, out.Supported, out.Code, out.Message)
		}
	}

	// 3. Bad request validation across routes.
	src := &tmSources{on: map[string]bool{"default": true}}
	env := tmEnv(t, api, src, id, func(string) bool { return true }, nil)
	for _, bad := range []string{
		"/api/traffic?window=5m",
		"/api/traffic?namespace=BAD_NS",
		"/api/traffic?window=15m&window=1h",
		"/api/traffic/focus?kind=Pod&namespace=shop&name=web",
		"/api/traffic/focus?kind=Deployment&namespace=shop&name=web&hops=3",
		"/api/traffic/focus?kind=Deployment&namespace=BAD&name=web",
		"/api/traffic/edge?from=bad&to=Deployment/shop/web",
		"/api/traffic/edge?from=Deployment/shop/web&to=bad",
		"/api/traffic/callers?kind=ConfigMap&namespace=shop&name=x",
	} {
		if w := env.do("GET", bad, "", false); w.Code != 400 || errorCode(t, w) != "bad_request" {
			t.Errorf("%s: %d %s", bad, w.Code, w.Body)
		}
	}
}

func TestTrafficRightsMatrixEveryRoute(t *testing.T) {
	allRoutes := func(ns, target string) []string {
		return []string{
			"/api/traffic",
			"/api/traffic?namespace=" + ns,
			"/api/traffic/focus?kind=Deployment&namespace=" + ns + "&name=" + target + "&hops=2",
			"/api/traffic/callers?kind=Deployment&namespace=" + ns + "&name=" + target,
		}
	}

	t.Run("super-admin sees all including protected and unresolved names", func(t *testing.T) {
		api := newTMAPI(t)
		src := &tmSources{on: map[string]bool{"default": true}}
		e := tmEnv(t, api, src, kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}, func(string) bool { return true }, nil)

		w := e.do("GET", "/api/traffic", "", false)
		if w.Code != 200 {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		body := w.Body.String()
		for _, want := range []string{"k9w-server", "vault-proxy", "shadow-db", "mystery-internal-host", "quiet-worker", "otel+obi"} {
			if !strings.Contains(body, want) {
				t.Errorf("super-admin missing %q in %s", want, body)
			}
		}
		// Super-admin can query protected namespace k9w directly.
		if w := e.do("GET", "/api/traffic?namespace=k9w", "", false); w.Code != 200 {
			t.Errorf("super-admin k9w: %d %s", w.Code, w.Body)
		}
		// Edge detail returns p50/p95 in seconds and points.
		ew := e.do("GET", "/api/traffic/edge?from=Deployment/shop/web&to=Deployment/shop/checkout&window=15m", "", false)
		var det traffic.EdgeDetail
		if ew.Code != 200 || json.Unmarshal(ew.Body.Bytes(), &det) != nil || !det.Supported || det.P50 == nil || *det.P50 != 0.015 || det.P95 == nil || *det.P95 != 0.085 || len(det.Points) == 0 {
			t.Fatalf("edge detail: %d %s", ew.Code, ew.Body)
		}
		// DetectTraffic helper works.
		d, err := e.s.DetectTraffic(context.Background(), "default")
		if err != nil || !d.OTel || !d.OBI || !d.Labels {
			t.Fatalf("DetectTraffic = %+v err=%v", d, err)
		}
	})

	t.Run("all-namespace viewer cannot see protected namespace or unresolved names", func(t *testing.T) {
		api := newTMAPI(t)
		src := &tmSources{on: map[string]bool{"default": true}}
		e := tmEnv(t, api, src, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}, func(string) bool { return true }, nil)

		for _, path := range allRoutes("shop", "checkout") {
			w := e.do("GET", path, "", false)
			if w.Code != 200 {
				t.Fatalf("%s: %d %s", path, w.Code, w.Body)
			}
			body := w.Body.String()
			for _, forbidden := range []string{`"k9w"`, "k9w-server", "mystery-internal-host"} {
				if strings.Contains(body, forbidden) {
					t.Errorf("%s leaked %q: %s", path, forbidden, body)
				}
			}
		}
		// Protected namespace asked by name on EVERY route -> 403 namespace_protected + audit.
		protectedPaths := []string{
			"/api/traffic?namespace=k9w",
			"/api/traffic/focus?kind=Deployment&namespace=k9w&name=k9w-server",
			"/api/traffic/edge?from=Deployment/k9w/k9w-server&to=Deployment/shop/checkout",
			"/api/traffic/edge?from=Deployment/shop/checkout&to=Deployment/k9w/k9w-server",
			"/api/traffic/callers?kind=Deployment&namespace=k9w&name=k9w-server",
		}
		for _, p := range protectedPaths {
			w := e.do("GET", p, "", false)
			if w.Code != 403 || errorCode(t, w) != "namespace_protected" {
				t.Errorf("%s: got %d %s, want 403 namespace_protected", p, w.Code, w.Body)
			}
		}
		if got := actionAudit(e); len(got) < len(protectedPaths) {
			t.Errorf("expected protected_namespace_denied audit events, got %v", got)
		}
	})

	for _, role := range []string{"viewer", "editor"} {
		t.Run("one-namespace "+role+" sees only shop and OtherNamespaces", func(t *testing.T) {
			api := newTMAPI(t)
			api.allowNS = map[string]bool{"shop": true}
			src := &tmSources{on: map[string]bool{"default": true}}
			id := kube.Identity{Username: "bob-" + role, Groups: []string{"k9w:" + role}}
			e := tmEnv(t, api, src, id, func(string) bool { return true }, nil)
			if _, err := e.s.clusters.SetAccess(context.Background(), "default", []clusters.AccessEntry{nsEntry("user", id.Username, role, "shop")}); err != nil {
				t.Fatal(err)
			}

			for _, path := range allRoutes("shop", "checkout") {
				w := e.do("GET", path, "", false)
				if w.Code != 200 {
					t.Fatalf("%s: %d %s", path, w.Code, w.Body)
				}
				body := w.Body.String()
				for _, forbidden := range []string{"payments", "billing", "secret-ns", "vault-proxy", "shadow-db", `"k9w"`, "k9w-server", "mystery-internal-host"} {
					if strings.Contains(body, forbidden) {
						t.Errorf("%s (%s) leaked %q: %s", path, role, forbidden, body)
					}
				}
			}

			// Verify hidden callers of shop/checkout merged into ONE OtherNamespaces edge (5 + 3 = 8 rps).
			w := e.do("GET", "/api/traffic", "", false)
			var m traffic.Map
			if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
				t.Fatal(err)
			}
			foundOtherIn, foundOtherOut := false, false
			for _, ed := range m.Edges {
				if ed.From == "OtherNamespaces" && ed.To == "Deployment/shop/checkout" {
					foundOtherIn = true
					if ed.RPS == nil || *ed.RPS != 8.0 {
						t.Errorf("OtherNamespaces -> checkout rps = %v, want 8", ed.RPS)
					}
				}
				if ed.From == "Deployment/shop/checkout" && ed.To == "OtherNamespaces" {
					foundOtherOut = true
					if ed.RPS == nil || *ed.RPS != 12.0 {
						t.Errorf("checkout -> OtherNamespaces rps = %v, want 12", ed.RPS)
					}
				}
			}
			if !foundOtherIn || !foundOtherOut {
				t.Errorf("missing OtherNamespaces edges: in=%v out=%v edges=%+v", foundOtherIn, foundOtherOut, m.Edges)
			}

			// Callers of shop/checkout: web (named), otherNamespaces=true, plus undirected cache (OBI).
			cw := e.do("GET", "/api/traffic/callers?kind=Deployment&namespace=shop&name=checkout", "", false)
			var callers traffic.Callers
			if cw.Code != 200 || json.Unmarshal(cw.Body.Bytes(), &callers) != nil {
				t.Fatalf("callers: %d %s", cw.Code, cw.Body)
			}
			if !callers.OtherNamespaces || callers.Window != traffic.Window24h {
				t.Errorf("callers: %+v", callers)
			}

			// /edge MUST return the EXACT SAME answer for a hidden pair as for a non-existent pair!
			hiddenEdge := e.do("GET", "/api/traffic/edge?from=Deployment/secret-ns/vault-proxy&to=Deployment/secret-ns/shadow-db&window=15m", "", false)
			missingEdge := e.do("GET", "/api/traffic/edge?from=Deployment/secret-ns/vault-proxy&to=Deployment/secret-ns/shadow-db&window=15m", "", false)
			nonExistent := e.do("GET", "/api/traffic/edge?from=Deployment/shop/web&to=Deployment/shop/nope&window=15m", "", false)
			if hiddenEdge.Code != 200 || nonExistent.Code != 200 {
				t.Fatalf("edge status: hidden=%d missing=%d", hiddenEdge.Code, nonExistent.Code)
			}
			var hd, nd traffic.EdgeDetail
			_ = json.Unmarshal(hiddenEdge.Body.Bytes(), &hd)
			_ = json.Unmarshal(nonExistent.Body.Bytes(), &nd)
			if hd.Supported || nd.Supported || hd.P50 != nil || nd.P50 != nil || len(hd.Points) != 0 || len(nd.Points) != 0 {
				t.Fatalf("hidden=%+v nonexistent=%+v", hd, nd)
			}
			// Compare normalized JSON (excluding echoed from/to params).
			hd.From, hd.To = "", ""
			nd.From, nd.To = "", ""
			hb, _ := json.Marshal(hd)
			nb, _ := json.Marshal(nd)
			if string(hb) != string(nb) || hiddenEdge.Body.String() != missingEdge.Body.String() {
				t.Errorf("hidden edge answer differs from non-existent: %s vs %s", hb, nb)
			}

			// Protected namespace still 403 namespace_protected.
			if pw := e.do("GET", "/api/traffic?namespace=k9w", "", false); pw.Code != 403 || errorCode(t, pw) != "namespace_protected" {
				t.Errorf("protected: %d %s", pw.Code, pw.Body)
			}
		})
	}

	t.Run("cluster-admin (ScopedAdmin) cannot see protected namespace or unresolved names", func(t *testing.T) {
		api := newTMAPI(t)
		src := &tmSources{on: map[string]bool{"default": true}}
		e := tmEnv(t, api, src, kube.Identity{Username: "cadmin", Groups: []string{"k9w:cluster-admin"}}, func(string) bool { return true }, nil)
		if _, err := e.s.clusters.SetAccess(context.Background(), "default", []clusters.AccessEntry{{Subject: "user", Name: "cadmin", Role: "admin"}}); err != nil {
			t.Fatal(err)
		}
		for _, path := range allRoutes("shop", "checkout") {
			w := e.do("GET", path, "", false)
			if w.Code != 200 {
				t.Fatalf("%s: %d %s", path, w.Code, w.Body)
			}
			body := w.Body.String()
			for _, forbidden := range []string{`"k9w"`, "k9w-server", "mystery-internal-host"} {
				if strings.Contains(body, forbidden) {
					t.Errorf("cluster-admin %s leaked %q: %s", path, forbidden, body)
				}
			}
		}
		if w := e.do("GET", "/api/traffic?namespace=k9w", "", false); w.Code != 403 || errorCode(t, w) != "namespace_protected" {
			t.Errorf("cluster-admin k9w: %d %s", w.Code, w.Body)
		}
	})

	t.Run("no grant gets 403 cluster_forbidden on all traffic routes", func(t *testing.T) {
		api := newTMAPI(t)
		src := &tmSources{on: map[string]bool{"default": true}}
		e := tmEnv(t, api, src, kube.Identity{Username: "nobody", Groups: []string{"k9w:viewer"}}, func(string) bool { return true }, nil)
		// Replace default cluster access so "nobody" has no grant.
		if _, err := e.s.clusters.SetAccess(context.Background(), "default", []clusters.AccessEntry{nsEntry("user", "someone-else", "viewer", "shop")}); err != nil {
			t.Fatal(err)
		}
		for _, path := range allRoutes("shop", "checkout") {
			if w := e.do("GET", path, "", false); w.Code != 403 || errorCode(t, w) != "cluster_forbidden" {
				t.Errorf("no-grant %s: %d %s", path, w.Code, w.Body)
			}
		}
	})
}

func TestTrafficSharedIdentityCluster(t *testing.T) {
	// Shared-identity remote cluster where the kubeconfig itself can read every
	// namespace, so k9w's per-namespace grant MUST enforce visibility!
	api := newTMAPI(t) // allowNS == nil -> kubeconfig sees everything!
	primary := newTMAPI(t)
	src := &tmSources{on: map[string]bool{"default": true, "shared": true}}

	cfg, err := config.Load([]string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080", "--protected-namespaces=k9w"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	groups := clusters.StaticGroups{"k9w:viewer", "k9w:editor", "k9w:super-admin"}
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: primary.srv.URL}, "primary-ctx", groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	st, err := clusters.NewStore(store.NewMemoryBackend(), make([]byte, store.KeySize), nil)
	if err != nil {
		t.Fatal(err)
	}
	reg := clusters.New(f, st, clusters.Options{
		Groups:   groups,
		Net:      &clusters.NetPolicy{AllowLoopback: true},
		Test:     func(context.Context, clusters.Credentials) clusters.TestResult { return clusters.TestResult{OK: true} },
		ReadMode: clusters.FixedCeiling(kube.LevelNone, map[string]kube.Level{"shop": kube.LevelViewer, "payments": kube.LevelViewer, "secret-ns": kube.LevelViewer}),
	})
	yes := true
	table := []clusters.AccessEntry{nsEntry("user", "carol", "viewer", "shop")}
	if _, err := reg.Add(context.Background(), clusters.Spec{
		ID:       "shared",
		Server:   api.srv.URL,
		Token:    "t",
		Insecure: &yes,
		Access:   &table,
	}, false); err != nil {
		t.Fatal(err)
	}

	auth := &writeAuth{id: &kube.Identity{Username: "carol", Groups: []string{"k9w:viewer"}}}
	hub := ws.NewHub(ws.ClusterSource(reg.FactoryFor), ws.HubOptions{})
	defer hub.Close()
	s, err := New(Options{
		Config:         cfg,
		Kube:           f,
		Clusters:       reg,
		Auth:           auth,
		Hub:            hub,
		AuthHandler:    http.NotFoundHandler(),
		AuthMiddleware: func(h http.Handler) http.Handler { return h },
		Audit:          audit.Nop{},
		Sizing:         src,
		TrafficOn:      func(string) bool { return true },
	})
	if err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest("GET", "/api/traffic?cluster=shared", nil)
	req.Host = "127.0.0.1:8080"
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	if w.Code != 200 {
		t.Fatalf("shared cluster: %d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	// Carol only has a grant in "shop" on the shared-identity cluster: payments & secret-ns MUST NOT leak!
	for _, forbidden := range []string{"payments", "billing", "secret-ns", "vault-proxy", "shadow-db", "mystery-internal-host"} {
		if strings.Contains(body, forbidden) {
			t.Errorf("shared-identity cluster leaked %q: %s", forbidden, body)
		}
	}
	if !strings.Contains(body, "Deployment/shop/checkout") || !strings.Contains(body, "OtherNamespaces") {
		t.Errorf("expected shop + OtherNamespaces in %s", body)
	}
}

func TestTrafficTwoUsersConcurrentDifferentMaps(t *testing.T) {
	api := newTMAPI(t)
	src := &tmSources{on: map[string]bool{"default": true}}

	// Switchable authenticator by X-Test-User header so two users hit the same
	// Server and shared promcache concurrently!
	auth := &headerAuth{ids: map[string]kube.Identity{
		"admin": {Username: "admin", Groups: []string{"k9w:super-admin"}},
		"shop":  {Username: "shop-user", Groups: []string{"k9w:viewer"}},
	}}
	e := newEnvWith(t, api.srv.URL, false, auth, func(o *Options) {
		o.Sizing = src
		o.TrafficOn = func(string) bool { return true }
	}, "--protected-namespaces=k9w")

	if _, err := e.s.clusters.SetAccess(context.Background(), "default", []clusters.AccessEntry{
		{Subject: "user", Name: "admin", Role: "admin"},
		nsEntry("user", "shop-user", "viewer", "shop"),
	}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	adminBodies := make([]string, 4)
	shopBodies := make([]string, 4)
	for i := range 4 {
		wg.Add(2)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest("GET", "/api/traffic", nil)
			req.Host = "127.0.0.1:8080"
			req.Header.Set("X-Test-User", "admin")
			w := httptest.NewRecorder()
			e.s.Handler().ServeHTTP(w, req)
			if w.Code != 200 {
				t.Errorf("admin[%d]: %d %s", idx, w.Code, w.Body)
				return
			}
			adminBodies[idx] = w.Body.String()
		}(i)
		go func(idx int) {
			defer wg.Done()
			req := httptest.NewRequest("GET", "/api/traffic", nil)
			req.Host = "127.0.0.1:8080"
			req.Header.Set("X-Test-User", "shop")
			w := httptest.NewRecorder()
			e.s.Handler().ServeHTTP(w, req)
			if w.Code != 200 {
				t.Errorf("shop[%d]: %d %s", idx, w.Code, w.Body)
				return
			}
			shopBodies[idx] = w.Body.String()
		}(i)
	}
	wg.Wait()

	for i, b := range adminBodies {
		if !strings.Contains(b, "vault-proxy") || !strings.Contains(b, "k9w-server") || !strings.Contains(b, "mystery-internal-host") {
			t.Errorf("admin[%d] missing full data: %s", i, b)
		}
	}
	for i, b := range shopBodies {
		for _, forbidden := range []string{"vault-proxy", "shadow-db", "payments", "billing", "k9w-server", "mystery-internal-host"} {
			if strings.Contains(b, forbidden) {
				t.Errorf("shop[%d] leaked %q from concurrent admin: %s", i, forbidden, b)
			}
		}
		if !strings.Contains(b, "OtherNamespaces") || !strings.Contains(b, "Deployment/shop/checkout") {
			t.Errorf("shop[%d] missing own data: %s", i, b)
		}
	}
	// Shared pre-filter promcache deduplicates Prometheus calls across all 8 concurrent requests:
	// 4 detect queries + 2 otel queries + 1 obi query = 7 queries total (or at most a couple extra before cache settles).
	if calls := src.calls.Load(); calls > 14 {
		t.Errorf("expected shared promcache to deduplicate queries across users, got %d calls", calls)
	}
}

type headerAuth struct {
	ids map[string]kube.Identity
}

func (a *headerAuth) Identify(r *http.Request) (kube.Identity, error) {
	if id, ok := a.ids[r.Header.Get("X-Test-User")]; ok {
		return id, nil
	}
	return kube.Identity{}, &AuthError{Status: 401, Code: "unauthenticated", Message: "no user"}
}
func (*headerAuth) CSRFToken(*http.Request) string { return "tok" }
func (*headerAuth) CheckCSRF(*http.Request) bool   { return true }
func (*headerAuth) StepUp(*http.Request) (time.Time, bool) {
	return time.Time{}, false
}

func TestTrafficSourceSelection(t *testing.T) {
	api := newTMAPI(t)
	src := &tmSources{on: map[string]bool{"default": true}}
	id := kube.Identity{Username: "root", Groups: []string{"k9w:super-admin"}}

	for _, tc := range []struct {
		cfgSource  string
		wantSource traffic.Source
	}{
		{"otel", traffic.SourceOTel},
		{"obi", traffic.SourceOBI},
		{"auto", traffic.SourceOTelOBI},
	} {
		e := tmEnv(t, api, src, id, func(string) bool { return true }, func(string) string { return tc.cfgSource })
		w := e.do("GET", "/api/traffic", "", false)
		var m traffic.Map
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &m) != nil || !m.Supported || m.Source != tc.wantSource {
			t.Errorf("source=%s: %d %s", tc.cfgSource, w.Code, w.Body)
		}
	}
}

func TestTrafficServiceResolutionAndOBIDetail(t *testing.T) {
	api := newTMAPI(t)
	// Extra samples exercising hidden-namespace .svc FQDN and hidden ClusterIP resolution.
	base := &tmSources{on: map[string]bool{"default": true}}
	src := &tmCustomSources{fn: func(ctx context.Context, expr string) ([]promcache.Sample, error) {
		s, err := base.query(ctx, expr)
		if err != nil {
			return nil, err
		}
		if strings.Contains(expr, "traces_service_graph_request_total") && !strings.HasPrefix(expr, "count(") {
			s = append(s,
				promcache.Sample{Labels: map[string]string{
					"client": "web", "server": "vault-proxy.secret-ns.svc.cluster.local",
					"connection_type": "virtual_node", "virtual_node": "server",
					"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web",
				}, Value: 7.0},
				promcache.Sample{Labels: map[string]string{
					"client": "web", "server": "10.96.3.1:8080",
					"connection_type": "virtual_node", "virtual_node": "server",
					"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web",
				}, Value: 3.0},
			)
		}
		return s, nil
	}}

	// 1. Restricted shop viewer: neither hidden .svc nor hidden ClusterIP leaks secret-ns/vault-proxy.
	api.allowNS = map[string]bool{"shop": true}
	shopID := kube.Identity{Username: "shop-v", Groups: []string{"k9w:viewer"}}
	shopEnv := newEnvWith(t, api.srv.URL, false, &writeAuth{id: &shopID}, func(o *Options) {
		o.Sizing = src
		o.TrafficOn = func(string) bool { return true }
	}, "--protected-namespaces=k9w")
	if _, err := shopEnv.s.clusters.SetAccess(context.Background(), "default", []clusters.AccessEntry{nsEntry("user", "shop-v", "viewer", "shop")}); err != nil {
		t.Fatal(err)
	}
	w := shopEnv.do("GET", "/api/traffic", "", false)
	if w.Code != 200 {
		t.Fatalf("shop map: %d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	for _, leak := range []string{"secret-ns", "vault-proxy", "10.96.3.1"} {
		if strings.Contains(body, leak) {
			t.Errorf("service address resolution leaked %q: %s", leak, body)
		}
	}

	// 2. Focus and Callers on kind=Service resolve through the Service selector to Deployment/shop/checkout.
	fw := shopEnv.do("GET", "/api/traffic/focus?kind=Service&namespace=shop&name=checkout&hops=1", "", false)
	var fm traffic.Map
	if fw.Code != 200 || json.Unmarshal(fw.Body.Bytes(), &fm) != nil || fm.Focus != "Deployment/shop/checkout" || len(fm.Edges) == 0 {
		t.Fatalf("focus Service: %d %s", fw.Code, fw.Body)
	}
	cw := shopEnv.do("GET", "/api/traffic/callers?kind=Service&namespace=shop&name=checkout", "", false)
	var cm traffic.Callers
	if cw.Code != 200 || json.Unmarshal(cw.Body.Bytes(), &cm) != nil || !cm.Supported || !cm.OtherNamespaces || len(cm.Callers) == 0 {
		t.Fatalf("callers Service: %d %s", cw.Code, cw.Body)
	}

	// 3. Edge detail on an OBI undirected edge: no p50/p95, bytesPerSec points present.
	ow := shopEnv.do("GET", "/api/traffic/edge?from=Deployment/shop/checkout&to=StatefulSet/shop/cache&window=15m", "", false)
	var od traffic.EdgeDetail
	if ow.Code != 200 || json.Unmarshal(ow.Body.Bytes(), &od) != nil || !od.Supported || od.P50 != nil || od.P95 != nil || len(od.Points) == 0 || od.Points[0].BytesPerSec == nil {
		t.Fatalf("OBI edge detail: %d %s", ow.Code, ow.Body)
	}

	// 4. Edge detail on OtherNamespaces -> shop/checkout succeeds without leaking hidden peer names.
	onw := shopEnv.do("GET", "/api/traffic/edge?from=OtherNamespaces&to=Deployment/shop/checkout&window=15m", "", false)
	if onw.Code != 200 || !strings.Contains(onw.Body.String(), `"supported":true`) {
		t.Fatalf("OtherNamespaces edge detail: %d %s", onw.Code, onw.Body)
	}
	for _, leak := range []string{"secret-ns", "vault-proxy", `"k9w"`, "k9w-server"} {
		if strings.Contains(onw.Body.String(), leak) {
			t.Errorf("OtherNamespaces edge detail leaked %q: %s", leak, onw.Body.String())
		}
	}
}

type tmCustomSources struct {
	fn promcache.Query
}

func (*tmCustomSources) Params(context.Context) (rightsizing.Params, error) {
	return rightsizing.DefaultParams(), nil
}
func (s *tmCustomSources) Query(cluster string) (rightsizing.Query, string) {
	return s.fn, "custom-" + cluster
}
