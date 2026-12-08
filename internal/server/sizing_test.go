package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/rightsizing"
)

const gi = int64(1) << 30

// szAPI is an API server with workloads, volumes, nodes and pods in four
// namespaces. With limited set it answers as RBAC does for an account that may
// read the namespace "app" only: everything else is forbidden.
type szAPI struct {
	srv *httptest.Server
	mu  sync.Mutex
	// paths are the requests made.
	paths     []string
	limited   bool
	denyNodes bool
}

func szPVC(ns, name, class, size string) string {
	return fmt.Sprintf(`{"metadata":{"namespace":%q,"name":%q},"spec":{"storageClassName":%q,"resources":{"requests":{"storage":%q}}},"status":{"phase":"Bound","capacity":{"storage":%q}}}`, ns, name, class, size, size)
}

func szPod(ns, name, node, cpu, mem string) string {
	return fmt.Sprintf(`{"metadata":{"namespace":%q,"name":%q},"spec":{"nodeName":%q,"containers":[{"name":"c","resources":{"requests":{"cpu":%q,"memory":%q}}}]},"status":{"phase":"Running"}}`, ns, name, node, cpu, mem)
}

func szDeploy(ns string) string {
	return strings.Replace(rsDeploy, "NS", ns, 1)
}

var szNodes = []string{
	`{"metadata":{"name":"w1","labels":{"node-role.kubernetes.io/worker":"","topology.kubernetes.io/zone":"z1","node.kubernetes.io/instance-type":"m5.xlarge"}},"status":{"conditions":[{"type":"Ready","status":"True"}],"addresses":[{"type":"InternalIP","address":"10.0.0.5"}],"capacity":{"cpu":"4","memory":"16Gi","ephemeral-storage":"100Gi"},"allocatable":{"cpu":"3920m","memory":"15Gi","ephemeral-storage":"90Gi"}}}`,
	`{"metadata":{"name":"cp1","labels":{"node-role.kubernetes.io/control-plane":""}},"status":{"conditions":[{"type":"Ready","status":"True"}],"addresses":[{"type":"InternalIP","address":"10.0.0.1"}],"capacity":{"cpu":"2","memory":"8Gi"},"allocatable":{"cpu":"2","memory":"7Gi"}}}`,
}

func newSzAPI(t *testing.T) *szAPI {
	a := &szAPI{}
	items := func(w http.ResponseWriter, objs ...string) {
		io.WriteString(w, `{"items":[`+strings.Join(objs, ",")+`]}`)
	}
	forbid := func(w http.ResponseWriter, what string) {
		w.WriteHeader(403)
		io.WriteString(w, `{"kind":"Status","code":403,"reason":"Forbidden","message":"`+what+` is forbidden"}`)
	}
	byNS := map[string]map[string][]string{
		"persistentvolumeclaims": {
			"default": {szPVC("default", "data", "fast", "100Gi")},
			"app":     {szPVC("app", "db", "slow", "50Gi")},
			"other":   {szPVC("other", "secret-data", "slow", "10Gi")},
			"k9w":     {szPVC("k9w", "internal", "slow", "5Gi")},
		},
		"deployments": {"default": {szDeploy("default")}, "app": {szDeploy("app")}, "other": {szDeploy("other")}, "k9w": {szDeploy("k9w")}},
		"pods": {
			"default": {szPod("default", "p1", "w1", "500m", "1Gi")},
			"other":   {szPod("other", "p2", "w1", "250m", "512Mi")},
			"k9w":     {szPod("k9w", "p3", "cp1", "100m", "100Mi")},
		},
	}
	order := []string{"default", "app", "other", "k9w"}
	a.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		a.mu.Lock()
		a.paths = append(a.paths, r.URL.Path)
		limited, denyNodes := a.limited, a.denyNodes
		a.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		p := r.URL.Path
		if p == "/api/v1/nodes" {
			if denyNodes || limited {
				forbid(w, "nodes")
				return
			}
			items(w, szNodes...)
			return
		}
		res := p[strings.LastIndex(p, "/")+1:]
		if res == "statefulsets" || res == "daemonsets" {
			items(w)
			return
		}
		table, ok := byNS[res]
		if !ok {
			w.WriteHeader(404)
			return
		}
		ns := ""
		if parts := strings.Split(p, "/"); len(parts) > 2 && parts[len(parts)-3] == "namespaces" {
			ns = parts[len(parts)-2]
		}
		if limited && ns != "app" {
			forbid(w, res)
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

func (a *szAPI) requested(sub string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, p := range a.paths {
		if strings.Contains(p, sub) {
			return true
		}
	}
	return false
}

func (a *szAPI) count() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.paths)
}

// szSources is a fake of the metrics sources: one Prometheus for every cluster
// named in clusters.
type szSources struct {
	mu     sync.Mutex
	asked  []string
	params rightsizing.Params
	on     map[string]bool
}

func (f *szSources) Params(context.Context) (rightsizing.Params, error) { return f.params, nil }

func (f *szSources) Query(cluster string) (rightsizing.Query, string) {
	if !f.on[cluster] {
		return nil, ""
	}
	return f.query, "scope-" + cluster
}

func (f *szSources) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.asked)
}

func vol(ns, name string, v float64) rightsizing.Sample {
	return rightsizing.Sample{Labels: map[string]string{"namespace": ns, "persistentvolumeclaim": name}, Value: v}
}

func (f *szSources) query(_ context.Context, expr string) ([]rightsizing.Sample, error) {
	f.mu.Lock()
	f.asked = append(f.asked, expr)
	f.mu.Unlock()
	g := float64(gi)
	switch {
	case strings.Contains(expr, "kubelet_volume_stats_used_bytes"):
		// The volume "default/ghost" is not listed by the caller: it must not appear.
		v := func(x float64) []rightsizing.Sample {
			return []rightsizing.Sample{vol("default", "data", x*g), vol("app", "db", x*g/4), vol("other", "secret-data", x*g/40), vol("k9w", "internal", g), vol("default", "ghost", 99*g)}
		}
		switch {
		case strings.HasPrefix(expr, "deriv"):
			return []rightsizing.Sample{vol("default", "data", g)}, nil // 1 GiB a day
		case strings.Contains(expr, "offset"):
			return []rightsizing.Sample{vol("default", "data", 10*g)}, nil
		}
		return v(40), nil
	case strings.Contains(expr, "node_cpu_seconds_total"):
		return []rightsizing.Sample{{Labels: map[string]string{"instance": "10.0.0.5:9100"}, Value: 1500}}, nil
	case strings.Contains(expr, "node_memory_MemTotal_bytes"):
		return []rightsizing.Sample{{Labels: map[string]string{"instance": "10.0.0.5:9100"}, Value: 8 * g}}, nil
	}
	// The workloads: 100m and 100Mi, 48 hours of data.
	v := 100.0 * (1 << 20)
	switch {
	case strings.HasPrefix(expr, "count_over_time"):
		v = 12 * 48
	case strings.Contains(expr, "cpu_usage"):
		v = 0.1
	}
	var out []rightsizing.Sample
	for _, ns := range []string{"default", "app", "other", "k9w"} {
		out = append(out, rightsizing.Sample{Labels: map[string]string{"namespace": ns, "workload": "web", "container": "app"}, Value: v})
	}
	return out, nil
}

func szEnv(t *testing.T, api *szAPI, src *szSources, groups []string, flags ...string) *writeEnv {
	auth := &writeAuth{stepUp: true, id: &kube.Identity{Username: "alice", Groups: groups}}
	return newEnvWith(t, api.srv.URL, false, auth, func(o *Options) {
		o.RightSizing = rightsizing.New(rightsizing.Options{})
		if src != nil {
			o.Sizing = src
		}
	}, append([]string{"--rightsizing", "--protected-namespaces=k9w"}, flags...)...)
}

func getReport(t *testing.T, e *writeEnv, query string) (*httptest.ResponseRecorder, sizingReport) {
	t.Helper()
	w := e.do("GET", "/api/rightsizing/report"+query, "", false)
	var rep sizingReport
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &rep); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
	}
	return w, rep
}

func pvcRow(rep sizingReport, ns, name string) (rightsizing.PVCRow, bool) {
	if rep.PVCs == nil {
		return rightsizing.PVCRow{}, false
	}
	for _, r := range rep.PVCs.Rows {
		if r.Namespace == ns && r.Name == name {
			return r, true
		}
	}
	return rightsizing.PVCRow{}, false
}

func TestSizingReportFull(t *testing.T) {
	api := newSzAPI(t)
	src := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	e := szEnv(t, api, src, []string{"k9w:viewer"})
	w, rep := getReport(t, e, "?period=30d&vcpu=4&ramGiB=16")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	// The protected namespace is not shown, nor a series of a volume nobody listed.
	for _, leak := range []string{`"k9w"`, "internal", "ghost"} {
		if strings.Contains(body, leak) {
			t.Errorf("%s is in the answer: %s", leak, body)
		}
	}
	if rep.Cluster != "default" || rep.Source != "prometheus" || rep.Period != "30d" || len(rep.Sections) != 3 || len(rep.Periods) != 5 {
		t.Fatalf("%+v", rep)
	}
	if rep.Params.HeadroomPercent != 20 || rep.Params.HorizonDays != 90 || rep.Params.PVCStepGiB != 5 || rep.Params.TargetUtilisationPercent != 70 {
		t.Errorf("%+v", rep.Params)
	}
	// Workloads: 100m and 100Mi used, 1 CPU and 1Gi requested, two replicas; the headroom is 20%.
	wl := rep.Workloads
	if wl == nil || !wl.Available || len(wl.Rows) != 3 || len(wl.ByNamespace) != 3 {
		t.Fatalf("%+v", wl)
	}
	if r := wl.Rows[0]; r.Namespace != "app" || r.Status != "over" || r.Suggested.CPUReq != 120 || r.Suggested.MemReq != 120*rightsizing.MiB {
		t.Errorf("%+v", r)
	}
	if got := wl.Total; got.CPURequest != 6000 || got.CPUSuggested != 720 || got.CPUP95 != 600 || got.MemRequest != 6*gi {
		t.Errorf("%+v", got)
	}
	// Volumes: 40 GiB now and 10 at the start of 30 days is 1 GiB a day; (40 + 90) x 1.2 = 156 -> 160.
	d, ok := pvcRow(rep, "default", "data")
	if !ok || d.CapacityBytes != 100*gi || d.SuggestedBytes != 160*gi || d.Status != "under" || d.Usage == nil || d.Usage.UsedNow != 40*gi || d.GrowthSource != "period" {
		t.Errorf("%+v", d)
	}
	// 10 GiB used, no start known: 12 GiB -> 15 on a 50 GiB volume: over.
	if db, _ := pvcRow(rep, "app", "db"); db.SuggestedBytes != 15*gi || db.Status != "over" || db.GrowthSource != "none" {
		t.Errorf("%+v", db)
	}
	if len(rep.PVCs.Rows) != 3 || rep.PVCs.Total.Count != 3 || rep.PVCs.Total.BeforeBytes != 160*gi || len(rep.PVCs.ByClass) != 2 {
		t.Errorf("%+v", rep.PVCs.Total)
	}
	// Nodes: the pods on w1 ask for 750m (the pod of k9w is on cp1 and is hidden, so the
	// requests of the nodes are not claimed).
	n := rep.Nodes
	if n == nil || !n.Available || len(n.Rows) != 2 || !n.UsageAvailable || n.UsageSource != "node-exporter" {
		t.Fatalf("%+v", n)
	}
	if n.PodsKnown || n.Rows[1].Requests != nil || n.PodsMessage == "" {
		t.Errorf("a hidden pod makes the requests of the nodes unknown: %+v", n)
	}
	if w1 := n.Rows[1]; w1.Name != "w1" || w1.Usage == nil || w1.Usage.CPUP95 != 1500 || w1.Capacity.CPUMilli != 4000 || w1.Zone != "z1" || w1.InstanceType != "m5.xlarge" {
		t.Errorf("%+v", w1)
	}
	// Machines of 4 vCPU and 16 GiB at 70%: 720m of suggested CPU and 720Mi... fit on one.
	if rep.Workers == nil || rep.Workers.BySuggestedRequests.Nodes != 1 || rep.Workers.ByCurrentRequests.Nodes != 3 || rep.Workers.ByCurrentRequests.Limit != "cpu" {
		// 6 CPUs asked over 2.8 is 3 machines, 6 GiB over 11.2 is 1; what is suggested fits on one.
		t.Errorf("%+v", rep.Workers)
	}
	// Only the sections asked for.
	_, rep = getReport(t, e, "?sections=pvcs")
	if rep.Workloads != nil || rep.Nodes != nil || rep.PVCs == nil || len(rep.Sections) != 1 {
		t.Errorf("%+v", rep)
	}
}

func TestSizingHeadroomAndDefaults(t *testing.T) {
	api := newSzAPI(t)
	p := rightsizing.DefaultParams()
	p.Headroom, p.HorizonDays = 0.5, 30
	src := &szSources{params: p, on: map[string]bool{"default": true}}
	auth := &writeAuth{id: &kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}}
	e := newEnvWith(t, api.srv.URL, false, auth, func(o *Options) { o.RightSizing, o.Sizing = rsEngine(), src }, "--rightsizing", "--protected-namespaces=k9w")
	// The admin's defaults apply with nothing asked...
	_, rep := getReport(t, e, "?sections=workloads,pvcs&namespace=default")
	if rep.Params.HeadroomPercent != 50 || rep.Params.HorizonDays != 30 {
		t.Fatalf("%+v", rep.Params)
	}
	if r := rep.Workloads.Rows[0]; r.Suggested.CPUReq != 150 {
		t.Errorf("%+v", r.Suggested)
	}
	// ... and a request overrides them, down to 0.
	_, rep = getReport(t, e, "?sections=workloads&namespace=default&headroom=0&horizon=10")
	if rep.Params.HeadroomPercent != 0 || rep.Workloads.Rows[0].Suggested.CPUReq != 100 {
		t.Errorf("%+v %+v", rep.Params, rep.Workloads.Rows[0].Suggested)
	}
	// The legacy view takes the headroom as well.
	w := e.do("GET", "/api/rightsizing?namespace=default&headroom=100", "", false)
	var old rightSizingReport
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &old) != nil || old.Rows[0].Suggested.CPUReq != 200 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := e.do("GET", "/api/rightsizing?headroom=300", "", false); w.Code != 400 {
		t.Errorf("%d", w.Code)
	}
}

func TestSizingValidation(t *testing.T) {
	api := newSzAPI(t)
	src := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	e := szEnv(t, api, src, []string{"k9w:viewer"})
	for _, q := range []string{
		"headroom=201", "headroom=-1", "headroom=abc", "headroom=NaN", "headroom=1e999",
		"horizon=0", "horizon=1096", "horizon=1.5", "horizon=x",
		"pvcStep=0", "pvcStep=2000", "pvcStepLarge=-1", "pvcStepAbove=0",
		"target=0", "target=101", "target=x",
		"sections=foo", "sections=workloads,,pvcs", "sections=nodes;pvcs",
		"namespace=No_t", "namespace=" + strings.Repeat("a", 64),
		"period=2d", "period=7",
		"vcpu=4", "ramGiB=16", "vcpu=0&ramGiB=16", "vcpu=4&ramGiB=0", "vcpu=x&ramGiB=16", "vcpu=4abc&ramGiB=16", "vcpu=99999&ramGiB=16", "vcpu=4&ramGiB=NaN",
	} {
		if w := e.do("GET", "/api/rightsizing/report?"+q, "", false); w.Code != 400 || errorCode(t, w) != "bad_request" {
			t.Errorf("%s: %d %s", q, w.Code, w.Body)
		}
	}
	if w := e.do("GET", "/api/rightsizing/report?namespace=k9w", "", false); w.Code != 403 || errorCode(t, w) != "namespace_protected" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	if w := e.do("POST", "/api/rightsizing/report", "", true); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("%d", w.Code)
	}
	off, _ := rsEnv(t, []string{"k9w:viewer"}, "--rightsizing=false")
	for _, p := range []string{"/api/rightsizing/report"} {
		if w := off.do("GET", p, "", false); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
			t.Errorf("%s: %d %s", p, w.Code, w.Body)
		}
	}
	// The checks happen before anything is read from the cluster.
	if api.count() != 0 {
		t.Errorf("%d reads for refused requests: %v", api.count(), api.paths)
	}
}

func TestSizingWithoutSource(t *testing.T) {
	api := newSzAPI(t)
	e := szEnv(t, api, nil, []string{"k9w:viewer"})
	w, rep := getReport(t, e, "")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	// k9w's own samples answer for the workloads (none yet); what needs a Prometheus says so.
	if rep.Source != "metrics-server" || len(rep.Periods) != 3 || rep.Workloads == nil || !rep.Workloads.Available || rep.Workloads.Rows[0].Status != "collecting" {
		t.Errorf("%+v", rep)
	}
	if rep.PVCs.Available || rep.PVCs.Message != rightsizing.NeedsPrometheus || len(rep.PVCs.Rows) != 3 || rep.PVCs.Rows[0].Status != "no-data" || rep.PVCs.Rows[0].SuggestedBytes != rep.PVCs.Rows[0].CapacityBytes {
		t.Errorf("%+v", rep.PVCs)
	}
	if rep.Nodes.UsageAvailable || rep.Nodes.UsageMessage != rightsizing.NeedsPrometheus || len(rep.Nodes.Rows) != 2 {
		t.Errorf("%+v", rep.Nodes)
	}
	// A period only a Prometheus keeps is refused.
	if w, _ := getReport(t, e, "?period=90d"); w.Code != 400 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	// A remote cluster without a source: nothing to say about use, and no failure.
	src := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	e2 := szEnv(t, api, src, []string{"k9w:viewer"})
	w = e2.do("GET", "/api/rightsizing/report?cluster=nope", "", false)
	if w.Code != 404 {
		t.Errorf("an unknown cluster: %d %s", w.Code, w.Body)
	}
}

func TestSizingAuthz(t *testing.T) {
	// An account that reads the namespace "app" only: its volumes, its workloads,
	// and nothing about other namespaces, nodes or the metrics of others.
	api := newSzAPI(t)
	api.limited = true
	src := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	id := kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	e := newEnvWith(t, api.srv.URL, false, &writeAuth{id: &id}, func(o *Options) {
		o.RightSizing = rightsizing.New(rightsizing.Options{})
		o.Sizing = src
	}, "--rightsizing", "--protected-namespaces=k9w")
	if _, err := e.s.clusters.SetAccess(context.Background(), "default", []clusters.AccessEntry{nsEntry("user", "alice", "viewer", "app", "k9w")}); err != nil {
		t.Fatal(err)
	}
	w, rep := getReport(t, e, "")
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	body := w.Body.String()
	for _, leak := range []string{"other", "secret-data", "ghost", "internal", `"k9w"`, "w1", "cp1"} {
		if strings.Contains(body, leak) {
			t.Errorf("%q is in the answer: %s", leak, body)
		}
	}
	if len(rep.PVCs.Rows) != 1 || rep.PVCs.Rows[0].Namespace != "app" || len(rep.Workloads.Rows) != 1 || rep.Workloads.Rows[0].Namespace != "app" {
		t.Errorf("%+v %+v", rep.PVCs, rep.Workloads)
	}
	// Nodes: the account may not list them, so there are none, and no use of them.
	if rep.Nodes == nil || rep.Nodes.Available || len(rep.Nodes.Rows) != 0 || !strings.Contains(rep.Nodes.Message, "may not list nodes") || rep.Nodes.UsageAvailable {
		t.Errorf("%+v", rep.Nodes)
	}
	// The cluster was never read across: no cluster-wide list of volumes, pods or deployments.
	api.mu.Lock()
	paths := append([]string(nil), api.paths...)
	api.mu.Unlock()
	for _, p := range paths {
		if p == "/api/v1/persistentvolumeclaims" || p == "/api/v1/pods" || p == "/apis/apps/v1/deployments" {
			t.Errorf("a cluster-wide read: %s", p)
		}
	}
	// Another namespace the account may not read is the API server's refusal, not data.
	w, rep = getReport(t, e, "?namespace=other&sections=pvcs,workloads")
	if w.Code != 200 || rep.PVCs.ListError == "" || len(rep.PVCs.Rows) != 0 || len(rep.Workloads.Rows) != 0 || len(rep.Errors) == 0 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestSizingNodesNeedTheRightToList(t *testing.T) {
	api := newSzAPI(t)
	api.denyNodes = true
	src := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	e := szEnv(t, api, src, []string{"k9w:viewer"})
	w, rep := getReport(t, e, "")
	if w.Code != 200 || rep.Nodes.Available || len(rep.Nodes.Rows) != 0 || rep.Nodes.UsageAvailable {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if api.requested("/pods") {
		t.Error("the pods were read for nodes the account may not list")
	}
	for _, expr := range src.asked {
		if strings.Contains(expr, "node_") {
			t.Errorf("node metrics were asked for: %s", expr)
		}
	}
}

func TestSizingNodeRequests(t *testing.T) {
	// With nothing hidden, the requests of the pods are summed on their node.
	api := newSzAPI(t)
	src := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	e := szEnv(t, api, src, []string{"k9w:viewer"}, "--protected-namespaces=")
	_, rep := getReport(t, e, "?sections=nodes")
	n := rep.Nodes
	if n == nil || !n.PodsKnown || n.Rows[1].Requests == nil || n.Rows[1].Requests.CPUMilli != 750 || n.Rows[1].Requests.MemBytes != gi+512*rightsizing.MiB || *n.Rows[1].Pods != 2 {
		t.Fatalf("%+v", n)
	}
	if n.Total.Workers != 1 || n.Total.Requests.CPUMilli != 850 || n.Total.Capacity.CPUMilli != 6000 {
		t.Errorf("%+v", n.Total)
	}
}

func TestSizingCache(t *testing.T) {
	api := newSzAPI(t)
	src := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	e := szEnv(t, api, src, []string{"k9w:viewer"})
	getReport(t, e, "?sections=pvcs")
	n, reads := src.calls(), api.count()
	getReport(t, e, "?sections=pvcs")
	if src.calls() != n || api.count() != reads {
		t.Errorf("not reused: %d/%d calls, %d/%d reads", src.calls(), n, api.count(), reads)
	}
	// Other parameters make another report, but the answers of the metrics source for the
	// same window are reused.
	getReport(t, e, "?sections=pvcs&headroom=50")
	if src.calls() != n {
		t.Errorf("the queries were repeated: %d, want %d", src.calls(), n)
	}
}

func post(t *testing.T, e *writeEnv, body string) (*httptest.ResponseRecorder, projectionResponse) {
	t.Helper()
	w := e.do("POST", "/api/rightsizing/projection", body, true)
	var out projectionResponse
	if w.Code == 200 {
		if err := json.Unmarshal(w.Body.Bytes(), &out); err != nil {
			t.Fatalf("%v: %s", err, w.Body)
		}
	}
	return w, out
}

func TestProjection(t *testing.T) {
	api := newSzAPI(t)
	src := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	e := szEnv(t, api, src, []string{"k9w:viewer"})
	// From the cluster: 1000 users now, 2000 and 3000 later.
	w, out := post(t, e, `{"period":"30d","users":{"current":1000,"targets":[{"label":"2027 Q1","users":2000},{"label":"2027 Q2","users":3000}]},"vm":{"vcpu":4,"ramGiB":16},"targetUtilisation":50}`)
	if w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(out.Base) != 3 || len(out.Rows) != 2 || out.Cluster != "default" || out.Params.TargetUtilisationPercent != 50 {
		t.Fatalf("%+v", out)
	}
	// Per namespace 2 x 1 CPU... suggested 240m (two replicas of 120m): x2 and x3.
	if out.Total.CPUSuggested != 720 || out.Rows[0].Totals.CPUSuggested != 1440 || out.Rows[1].Totals.CPUSuggested != 2160 {
		t.Errorf("%+v %+v", out.Total, out.Rows)
	}
	// Volumes after: 160 + 15 + 15... of the three namespaces, scaled with the users.
	if out.Total.PVCBefore != 160*gi || out.Rows[0].Totals.PVCBefore != 320*gi || out.Rows[0].PerUser.PVCGiB <= 0 {
		t.Errorf("%+v", out)
	}
	if out.Rows[1].WorkersP95 == nil || out.Rows[1].WorkersSuggested == nil {
		t.Errorf("%+v", out.Rows[1])
	}
	for _, leak := range []string{`"k9w"`, "internal"} {
		if strings.Contains(w.Body.String(), leak) {
			t.Errorf("%s is in the answer", leak)
		}
	}
	// With the totals given, nothing is read from the cluster.
	reads := api.count()
	w, out = post(t, e, `{"users":{"current":100,"targets":[{"label":"x2","users":200}]},"base":[{"namespace":"a","cpuP95":1000,"cpuSuggested":1200,"memP95":1073741824,"memSuggested":2147483648,"pvcBefore":10737418240,"pvcAfter":5368709120}],"perNamespace":[]}`)
	if w.Code != 200 || api.count() != reads || out.Rows[0].Totals.CPUSuggested != 2400 || out.Rows[0].Totals.PVCAfter != 10*gi {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	// Per namespace users.
	w, out = post(t, e, `{"users":{"current":100,"targets":[{"label":"x2","users":200}]},"base":[{"namespace":"a","cpuP95":1000},{"namespace":"b","cpuP95":1000}],"perNamespace":[{"namespace":"b","current":10,"targets":[{"label":"x2","users":50}]}]}`)
	if w.Code != 200 || out.Rows[0].Totals.CPUP95 != 7000 {
		t.Errorf("%d %s", w.Code, w.Body)
	}
}

func TestProjectionValidation(t *testing.T) {
	api := newSzAPI(t)
	src := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	e := szEnv(t, api, src, []string{"k9w:viewer"})
	ok := `"users":{"current":10,"targets":[{"label":"a","users":20}]}`
	for name, body := range map[string]string{
		"empty":             ``,
		"not json":          `nope`,
		"unknown field":     `{` + ok + `,"extra":1}`,
		"two documents":     `{` + ok + `}{}`,
		"no users":          `{"users":{"current":0,"targets":[{"label":"a","users":2}]}}`,
		"no targets":        `{"users":{"current":10,"targets":[]}}`,
		"empty label":       `{"users":{"current":10,"targets":[{"label":"","users":2}]}}`,
		"negative users":    `{"users":{"current":10,"targets":[{"label":"a","users":-2}]}}`,
		"float users":       `{"users":{"current":10,"targets":[{"label":"a","users":2.5}]}}`,
		"huge users":        `{"users":{"current":10,"targets":[{"label":"a","users":99999999999}]}}`,
		"label twice":       `{"users":{"current":10,"targets":[{"label":"a","users":2},{"label":"a","users":3}]}}`,
		"bad headroom":      `{` + ok + `,"headroom":201}`,
		"negative headroom": `{` + ok + `,"headroom":-1}`,
		"bad horizon":       `{` + ok + `,"horizon":0}`,
		"bad step":          `{` + ok + `,"pvcStep":0}`,
		"bad target":        `{` + ok + `,"targetUtilisation":0}`,
		"bad vm":            `{` + ok + `,"vm":{"vcpu":0,"ramGiB":8}}`,
		"bad period":        `{` + ok + `,"period":"2d"}`,
		"bad namespace":     `{` + ok + `,"namespace":"No_t"}`,
		"ns twice":          `{` + ok + `,"perNamespace":[{"namespace":"a","current":1,"targets":[]},{"namespace":"a","current":1,"targets":[]}]}`,
		"ns no users":       `{` + ok + `,"perNamespace":[{"namespace":"a","current":0,"targets":[]}]}`,
	} {
		if w := e.do("POST", "/api/rightsizing/projection", body, true); w.Code != 400 || errorCode(t, w) != "bad_request" {
			t.Errorf("%s: %d %s", name, w.Code, w.Body)
		}
	}
	if w := e.do("POST", "/api/rightsizing/projection", `{`+ok+`}`, false); w.Code != 403 {
		t.Errorf("without the CSRF token: %d", w.Code)
	}
	if w := e.do("GET", "/api/rightsizing/projection", "", false); w.Code != http.StatusMethodNotAllowed {
		t.Errorf("GET: %d", w.Code)
	}
	if w := e.do("POST", "/api/rightsizing/projection", `{`+ok+`,"namespace":"k9w"}`, true); w.Code != 403 || errorCode(t, w) != "namespace_protected" {
		t.Errorf("%d %s", w.Code, w.Body)
	}
	big := `{` + ok + `,"base":[` + strings.Repeat(`{"namespace":"a"},`, 3000) + `{"namespace":"b"}]}`
	if w := e.do("POST", "/api/rightsizing/projection", big, true); w.Code != 400 && w.Code != 413 {
		t.Errorf("a huge body: %d", w.Code)
	}
	if api.count() != 0 {
		t.Errorf("%d reads for refused requests", api.count())
	}
}

func TestSizingQueryStrings(t *testing.T) {
	api := newSzAPI(t)
	src := &szSources{params: rightsizing.DefaultParams(), on: map[string]bool{"default": true}}
	e := szEnv(t, api, src, []string{"k9w:viewer"})
	for _, q := range []string{"headroom=10&headroom=20", "sections=pvcs&sections=nodes", "namespace=a;b", "x=%zz"} {
		if w := e.do("GET", "/api/rightsizing/report?"+q, "", false); w.Code != 400 {
			t.Errorf("%s: %d", q, w.Code)
		}
	}
}
