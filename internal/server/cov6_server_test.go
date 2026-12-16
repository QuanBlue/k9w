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
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/rightsizing"
)

// cov6Proxy stands in front of the fake API server of the sizing tests. fault
// names what to do with a request path: "" passes it on, "drop" cuts the
// connection (an error that is not an answer of the API server), "bigpvc"
// answers a list of volumes longer than the report reads.
func cov6Proxy(t *testing.T, target string, fault func(path string) string) *szAPI {
	t.Helper()
	u, err := url.Parse(target)
	if err != nil {
		t.Fatal(err)
	}
	rp := httputil.NewSingleHostReverseProxy(u)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch fault(r.URL.Path) {
		case "drop":
			panic(http.ErrAbortHandler)
		case "bigpvc":
			w.Header().Set("Content-Type", "application/json")
			var b strings.Builder
			b.WriteString(`{"items":[`)
			for i := 0; i <= rightsizing.MaxPVCs+1; i++ {
				if i > 0 {
					b.WriteByte(',')
				}
				b.WriteString(szPVC("default", fmt.Sprintf("v%05d", i), "fast", "1Gi"))
			}
			b.WriteString(`]}`)
			io.WriteString(w, b.String())
		default:
			rp.ServeHTTP(w, r)
		}
	}))
	t.Cleanup(srv.Close)
	return &szAPI{srv: srv}
}

func cov6Env(t *testing.T, api *szAPI, src SizingSources, groups []string) *writeEnv {
	t.Helper()
	auth := &writeAuth{stepUp: true, id: &kube.Identity{Username: "alice", Groups: groups}}
	return newEnvWith(t, api.srv.URL, false, auth, func(o *Options) {
		o.RightSizing = rightsizing.New(rightsizing.Options{})
		o.Sizing = src
	}, "--rightsizing", "--protected-namespaces=k9w")
}

func cov6Drop(sub string) func(string) string {
	return func(p string) string {
		if strings.Contains(p, sub) {
			return "drop"
		}
		return ""
	}
}

// cov6Sources is szSources with a failing defaults read, or a metrics source whose
// usage queries fail.
type cov6Sources struct {
	*szSources
	paramsErr error
	failUsage bool
}

func (c *cov6Sources) Params(ctx context.Context) (rightsizing.Params, error) {
	return c.szSources.params, c.paramsErr
}

func (c *cov6Sources) Query(cluster string) (rightsizing.Query, string) {
	q, scope := c.szSources.Query(cluster)
	if q == nil || !c.failUsage {
		return q, scope
	}
	return func(ctx context.Context, expr string) ([]rightsizing.Sample, error) {
		if strings.Contains(expr, "kubelet_volume") || strings.Contains(expr, "node_") {
			return c.szSources.query(ctx, expr)
		}
		return nil, errors.New("the server is down")
	}, scope
}

func TestCov6Helpers(t *testing.T) {
	if got := clusterKey(kube.Identity{}); got != clusters.DefaultID {
		t.Errorf("%q", got)
	}
	if got := clusterKey(kube.Identity{Cluster: "prod"}); got != "prod" {
		t.Errorf("%q", got)
	}
	e := szEnv(t, newSzAPI(t), nil, []string{"k9w:viewer"})
	e.s.sizingStore("k", &sizingReport{})
	if e.s.sizingCached("k") == nil {
		t.Fatal("the report was not kept")
	}
	e.s.DropRightSizing()
	if e.s.sizingCached("k") != nil {
		t.Error("the report is still kept after DropRightSizing")
	}
}

func TestCov6DefaultsAndUsageErrors(t *testing.T) {
	api := newSzAPI(t)
	base := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}

	// The admin's defaults cannot be read: the built-in ones apply, and it is logged.
	e := cov6Env(t, api, &cov6Sources{szSources: base, paramsErr: errors.New("store down")}, []string{"k9w:viewer"})
	if w, rep := getReport(t, e, "?sections=pvcs"); w.Code != 200 || rep.PVCs == nil {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if !strings.Contains(e.logs.String(), "cannot be read") {
		t.Errorf("not logged: %s", e.logs.String())
	}

	// The source cannot answer for the workloads: said in the report, which is still given.
	e = cov6Env(t, api, &cov6Sources{szSources: base, failUsage: true}, []string{"k9w:viewer"})
	w, rep := getReport(t, e, "?sections=workloads")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	found := false
	for _, m := range rep.Errors {
		found = found || strings.HasPrefix(m, "usage: ")
	}
	if !found {
		t.Errorf("errors %q", rep.Errors)
	}
}

func TestCov6ApiServerDown(t *testing.T) {
	good := newSzAPI(t)
	src := func() *szSources {
		return &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	}

	// The workloads cannot be listed at all: the report fails as a whole.
	e := szEnv(t, cov6Proxy(t, good.srv.URL, cov6Drop("deployments")), src(), []string{"k9w:viewer"})
	if w, _ := getReport(t, e, "?sections=workloads"); w.Code != http.StatusServiceUnavailable {
		t.Errorf("report: %d %s", w.Code, w.Body)
	}
	// So does the projection that reads the cluster.
	body := `{"users":{"current":10,"targets":[{"label":"x2","users":20}]}}`
	if w, _ := post(t, e, body); w.Code != http.StatusServiceUnavailable {
		t.Errorf("projection: %d %s", w.Code, w.Body)
	}

	// Volumes and nodes that cannot be listed are a line of the report.
	e = szEnv(t, cov6Proxy(t, good.srv.URL, cov6Drop("persistentvolumeclaims")), src(), []string{"k9w:viewer"})
	w, rep := getReport(t, e, "?sections=pvcs")
	if w.Code != 200 || len(rep.Errors) == 0 || !strings.Contains(rep.Errors[0], "persistentvolumeclaims") {
		t.Errorf("pvcs: %d %s", w.Code, w.Body)
	}
	e = szEnv(t, cov6Proxy(t, good.srv.URL, cov6Drop("/nodes")), src(), []string{"k9w:viewer"})
	w, rep = getReport(t, e, "?sections=nodes")
	if w.Code != 200 || rep.Nodes == nil || rep.Nodes.Message == "" || len(rep.Errors) == 0 {
		t.Errorf("nodes: %d %s", w.Code, w.Body)
	}
	// The pods cannot be listed: the nodes are shown without what the pods ask for.
	e = szEnv(t, cov6Proxy(t, good.srv.URL, cov6Drop("/pods")), src(), []string{"k9w:viewer"})
	w, rep = getReport(t, e, "?sections=nodes")
	if w.Code != 200 || rep.Nodes == nil || rep.Nodes.PodsKnown || len(rep.Nodes.Rows) != 2 {
		t.Errorf("pods: %d %s", w.Code, w.Body)
	}
}

func TestCov6VolumeListIsCut(t *testing.T) {
	good := newSzAPI(t)
	api := cov6Proxy(t, good.srv.URL, func(p string) string {
		if strings.HasSuffix(p, "/persistentvolumeclaims") {
			return "bigpvc"
		}
		return ""
	})
	e := szEnv(t, api, &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}, []string{"k9w:viewer"})
	w, rep := getReport(t, e, "?sections=pvcs")
	if w.Code != 200 || rep.PVCs == nil || !rep.PVCs.Truncated || len(rep.PVCs.Rows) != rightsizing.MaxPVCs {
		t.Fatalf("%d truncated=%v", w.Code, rep.PVCs != nil && rep.PVCs.Truncated)
	}
}

type cov6PostAuth struct{ writeAuth }

func (cov6PostAuth) CheckCSRF(*http.Request) bool { return true }

func TestCov6NoClientForTheIdentity(t *testing.T) {
	// s.scoped denies an identity with no allowed group.
	e := szEnv(t, newSzAPI(t), nil, []string{"not-an-allowed-group"})
	if w, _ := getReport(t, e, ""); w.Code != http.StatusForbidden {
		t.Errorf("report: %d %s", w.Code, w.Body)
	}
	if w, _ := post(t, e, `{"users":{"current":10,"targets":[{"label":"x2","users":20}]}}`); w.Code != http.StatusForbidden {
		t.Errorf("projection: %d %s", w.Code, w.Body)
	}
	// s.scoped succeeds, then s.client fails (Dev identity on a non-dev factory).
	api := newSzAPI(t)
	badCliAuth := &writeAuth{stepUp: true, id: &kube.Identity{Dev: true, Username: "alice", Groups: []string{"k9w:viewer"}}}
	eBadCli := newEnvWith(t, api.srv.URL, false, badCliAuth, func(o *Options) {
		o.RightSizing = rightsizing.New(rightsizing.Options{})
	}, "--rightsizing")
	if w, _ := getReport(t, eBadCli, ""); w.Code != http.StatusForbidden {
		t.Errorf("report no client: %d %s", w.Code, w.Body)
	}
	if w, _ := post(t, eBadCli, `{"users":{"current":10,"targets":[{"label":"x2","users":20}]}}`); w.Code != http.StatusForbidden {
		t.Errorf("projection no client: %d %s", w.Code, w.Body)
	}
	// apiPost rejects an unauthenticated caller after CSRF passes.
	noIDAuth := &cov6PostAuth{writeAuth: writeAuth{noID: true}}
	eNoID := newEnvWith(t, api.srv.URL, false, noIDAuth, func(o *Options) {
		o.RightSizing = rightsizing.New(rightsizing.Options{})
	}, "--rightsizing")
	if w, _ := post(t, eNoID, `{"users":{"current":10,"targets":[{"label":"x2","users":20}]}}`); w.Code != http.StatusUnauthorized {
		t.Errorf("projection unauthenticated: %d %s", w.Code, w.Body)
	}
}

func TestCov6RemoteClusterWithoutSource(t *testing.T) {
	e := newScopeEnvWith(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}, nil, func(o *Options) {
		o.RightSizing = rightsizing.New(rightsizing.Options{})
		o.RightSizingOn = func() bool { return true }
		o.Sizing = &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{}}
	})
	w := e.get("/api/rightsizing/report?cluster=prod&sections=workloads")
	var rep sizingReport
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
		t.Fatal(err)
	}
	if rep.Cluster != "prod" || rep.Workloads == nil || rep.Workloads.Available || rep.Workloads.Message != rightsizing.NeedsPrometheus || len(rep.Periods) != 3 {
		t.Errorf("%+v", rep)
	}
}

func TestCov6ProjectionNumbers(t *testing.T) {
	e := szEnv(t, newSzAPI(t), nil, []string{"k9w:viewer"})
	// Every number given and valid.
	body := `{"headroom":20,"horizon":30,"pvcStep":5,"pvcStepLarge":10,"targetUtilisation":70,
		"users":{"current":10,"targets":[{"label":"x2","users":20}]},"base":[{"namespace":"a","cpuRequest":1000,"cpuP95":500,"memRequest":1048576}]}`
	w, out := post(t, e, body)
	if w.Code != 200 || len(out.Rows) != 1 || out.Params.HorizonDays != 30 || out.Params.PVCStepGiB != 5 || out.Params.TargetUtilisationPercent != 70 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// A namespace with nothing in it: no totals to scale, still an answer.
	w, out = post(t, e, `{"namespace":"empty","users":{"current":10,"targets":[{"label":"x2","users":20}]}}`)
	if w.Code != 200 || out.Base == nil || len(out.Base) != 0 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestCov6DynamicFeaturesTimezoneAndDeniedMe(t *testing.T) {
	execOn := true
	tz := "Asia/Ho_Chi_Minh"
	e := newScopeEnvWith(t, kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}, nil, func(o *Options) {
		o.FeaturesFn = func() config.Features { return config.Features{Exec: execOn} }
		o.TimezoneFn = func() string { return tz }
	})
	if !e.s.ws.ExecEnabledFn() {
		t.Fatal("ws.ExecEnabledFn = false, want true")
	}
	execOn = false
	if e.s.ws.ExecEnabledFn() {
		t.Fatal("ws.ExecEnabledFn = true, want false")
	}
	// Denied user /api/me includes dynamic timezone.
	e.auth.id.Groups = nil
	if _, err := e.reg.SetAccess(context.Background(), "default", []clusters.AccessEntry{nsEntry("user", "bob", "viewer")}); err != nil {
		t.Fatal(err)
	}
	w := e.get("/api/me")
	if w.Code != 200 || !strings.Contains(w.Body.String(), `"noAccess":true`) || !strings.Contains(w.Body.String(), `"timezone":"Asia/Ho_Chi_Minh"`) {
		t.Fatalf("denied /api/me: %d %s", w.Code, w.Body)
	}
}
