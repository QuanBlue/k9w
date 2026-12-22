package traffic

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/promcache"
)

type fixtureSample struct {
	Labels map[string]string `json:"labels"`
	Value  float64           `json:"value"`
}

type otelFixture struct {
	RequestTotal       []fixtureSample `json:"request_total"`
	RequestFailedTotal []fixtureSample `json:"request_failed_total"`
}

type obiFixture struct {
	NetworkFlowBytesTotal []fixtureSample `json:"network_flow_bytes_total"`
}

func toPromSamples(in []fixtureSample) []promcache.Sample {
	out := make([]promcache.Sample, len(in))
	for i, s := range in {
		out[i] = promcache.Sample{Labels: s.Labels, Value: s.Value}
	}
	return out
}

func loadFixture[T any](t *testing.T, name string) T {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	var out T
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("unmarshal %s: %v", name, err)
	}
	return out
}

func p0ClusterIndex() *ClusterIndex {
	workloads := []WorkloadInfo{
		{Kind: NodeDeployment, Namespace: "shop", Name: "web", PodLabels: map[string]string{"app": "web"}},
		{Kind: NodeDeployment, Namespace: "shop", Name: "checkout", PodLabels: map[string]string{"app": "checkout"}},
		{Kind: NodeStatefulSet, Namespace: "shop", Name: "payment", PodLabels: map[string]string{"app": "payment"}},
		{Kind: NodeDeployment, Namespace: "shop", Name: "mailer", PodLabels: map[string]string{"app": "mailer"}},
		{Kind: NodeDeployment, Namespace: "shop", Name: "report", PodLabels: map[string]string{"app": "report"}},
		{Kind: NodeDeployment, Namespace: "shop", Name: "api", PodLabels: map[string]string{"app": "api"}},
		{Kind: NodeStatefulSet, Namespace: "shop", Name: "cache", PodLabels: map[string]string{"app": "cache"}},
		{Kind: NodeDeployment, Namespace: "platform", Name: "api", PodLabels: map[string]string{"app": "api"}},
	}
	services := []ServiceInfo{
		{Namespace: "shop", Name: "mailer", Type: "ClusterIP", ClusterIPs: []string{"10.96.0.10"}, Selector: map[string]string{"app": "mailer"}},
		{Namespace: "shop", Name: "payment", Type: "ClusterIP", Selector: map[string]string{"app": "payment"}},
	}
	return NewClusterIndex(workloads, services, map[string]bool{"shop": true, "platform": true})
}

func approxEqual(a, b, tol float64) bool {
	return math.Abs(a-b) <= tol
}

func TestOTelAdapterP0Fixture(t *testing.T) {
	fix := loadFixture[otelFixture](t, "otel_p0.json")
	idx := p0ClusterIndex()
	nodes, edges := ParseOTel(toPromSamples(fix.RequestTotal), toPromSamples(fix.RequestFailedTotal), idx)

	type wantEdge struct {
		from, to string
		kind     EdgeKind
		rps      float64
		fail     float64
	}
	want := []wantEdge{
		{"Deployment/shop/checkout", "Deployment/platform/api", EdgeRequest, 61.0, 0.0},
		{"Deployment/shop/checkout", "Deployment/shop/mailer", EdgeRequest, 62.0, 0.0},
		{"Deployment/shop/checkout", "External/MariaDB", EdgeDatabase, 15.0, 0.0},
		{"Deployment/shop/checkout", "StatefulSet/shop/payment", EdgeRequest, 61.0, 20.0 / 61.0},
		{"Deployment/shop/web", "Deployment/shop/checkout", EdgeRequest, 40.0, 0.0},
		{"UntracedCaller", "Deployment/shop/checkout", EdgeRequest, 21.0, 0.0},
	}
	if len(edges) != len(want) {
		t.Fatalf("got %d edges (%+v), want %d", len(edges), edges, len(want))
	}
	for i, w := range want {
		e := edges[i]
		if e.From != w.from || e.To != w.to || e.Kind != w.kind || e.Source != SourceOTel || !e.Directed {
			t.Errorf("edge[%d] = %+v, want %+v", i, e, w)
			continue
		}
		if e.RPS == nil || !approxEqual(*e.RPS, w.rps, 1e-6) {
			t.Errorf("edge[%d] rps = %v, want %v", i, e.RPS, w.rps)
		}
		if e.FailedRatio == nil || !approxEqual(*e.FailedRatio, w.fail, 1e-6) {
			t.Errorf("edge[%d] failedRatio = %v, want %v", i, e.FailedRatio, w.fail)
		}
		if e.BytesPerSec != nil {
			t.Errorf("edge[%d] unexpectedly has bytesPerSec", i)
		}
	}
	// mailer was resolved via virtual_node -> traced: false; web & checkout -> traced: true.
	if !nodes["Deployment/shop/web"].Traced || !nodes["Deployment/shop/checkout"].Traced {
		t.Errorf("expected web and checkout to be traced: %+v", nodes)
	}
	if nodes["Deployment/shop/mailer"].Traced {
		t.Errorf("expected mailer to be untraced: %+v", nodes["Deployment/shop/mailer"])
	}
	if n := nodes["External/MariaDB"]; n.Kind != NodeExternal || n.Name != "MariaDB" || n.Traced {
		t.Errorf("unexpected external node: %+v", n)
	}
}

func TestOBIAdapterP6FixtureAndMerge(t *testing.T) {
	obiFix := loadFixture[obiFixture](t, "obi_p6.json")
	otelFix := loadFixture[otelFixture](t, "otel_p0.json")
	idx := p0ClusterIndex()

	obiNodes, obiEdges := ParseOBI(toPromSamples(obiFix.NetworkFlowBytesTotal), idx)

	// Expected OBI edges before OTel merge:
	// 1. Deployment/shop/api <-> StatefulSet/shop/cache (unknown -> directed:false, max(300,350)+700 = 1050)
	// 2. Deployment/shop/report -> Deployment/shop/api (directed:true, max(1000,1200)+max(4500,4800) = 6000; Service rows dropped!)
	// 3. Deployment/shop/web -> Deployment/shop/checkout (directed:true, 9999)
	type wantOBI struct {
		from, to string
		bps      float64
		directed bool
	}
	want := []wantOBI{
		{"Deployment/shop/api", "StatefulSet/shop/cache", 1050.0, false},
		{"Deployment/shop/report", "Deployment/shop/api", 6000.0, true},
		{"Deployment/shop/web", "Deployment/shop/checkout", 9999.0, true},
	}
	if len(obiEdges) != len(want) {
		t.Fatalf("got %d OBI edges (%+v), want %d", len(obiEdges), obiEdges, len(want))
	}
	for i, w := range want {
		e := obiEdges[i]
		if e.From != w.from || e.To != w.to || e.Kind != EdgeNetwork || e.Source != SourceOBI || e.Directed != w.directed {
			t.Errorf("obi edge[%d] = %+v, want %+v", i, e, w)
			continue
		}
		if e.BytesPerSec == nil || !approxEqual(*e.BytesPerSec, w.bps, 1e-6) {
			t.Errorf("obi edge[%d] bps = %v, want %v", i, e.BytesPerSec, w.bps)
		}
		if e.RPS != nil || e.FailedRatio != nil {
			t.Errorf("obi edge[%d] must not set rps/failedRatio: %+v", i, e)
		}
	}
	if obiNodes["Deployment/shop/report"].Traced {
		t.Errorf("OBI-only node must have traced=false")
	}

	// Merge with OTel: OTel has web->checkout, so OBI's web->checkout must be dropped (also test reverse direction!).
	otelNodes, otelEdges := ParseOTel(toPromSamples(otelFix.RequestTotal), toPromSamples(otelFix.RequestFailedTotal), idx)
	obiEdgesWithReverse := append(obiEdges, Edge{
		From: "Deployment/shop/checkout", To: "Deployment/shop/web",
		Kind: EdgeNetwork, BytesPerSec: floatPtr(500), Source: SourceOBI, Directed: true,
	})
	_, merged := MergeSources(otelNodes, otelEdges, obiNodes, obiEdgesWithReverse)
	// 6 OTel edges + 2 OBI edges (report->api and api<->cache); both web->checkout and checkout->web from OBI dropped.
	if len(merged) != 8 {
		t.Fatalf("merged len=%d, want 8: %+v", len(merged), merged)
	}
	for _, e := range merged {
		if (e.From == "Deployment/shop/web" && e.To == "Deployment/shop/checkout") ||
			(e.From == "Deployment/shop/checkout" && e.To == "Deployment/shop/web") {
			if e.Source != SourceOTel {
				t.Errorf("OBI edge survived for OTel pair: %+v", e)
			}
		}
	}
}

func TestUntrustedLabelsAndBadValues(t *testing.T) {
	idx := p0ClusterIndex()
	longName := strings.Repeat("a", 300)
	samples := []promcache.Sample{
		// NaN, +Inf, -Inf, negative, zero: all dropped.
		{Labels: map[string]string{"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web", "server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout"}, Value: math.NaN()},
		{Labels: map[string]string{"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web", "server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout"}, Value: math.Inf(1)},
		{Labels: map[string]string{"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web", "server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout"}, Value: math.Inf(-1)},
		{Labels: map[string]string{"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web", "server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout"}, Value: -5},
		{Labels: map[string]string{"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web", "server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout"}, Value: 0},
		// Control chars & oversized virtual node label: sanitized and length-capped.
		{Labels: map[string]string{
			"client_k8s_namespace_name":  "shop",
			"client_k8s_deployment_name": "web",
			"server":                     "evil\x00\n\r" + longName,
			"virtual_node":               "server",
		}, Value: 3.0},
	}
	nodes, edges := ParseOTel(samples, nil, idx)
	if len(edges) != 1 {
		t.Fatalf("got %d edges (%+v), want 1", len(edges), edges)
	}
	to := nodes[edges[0].To]
	if to.Kind != NodeUnresolved || len(to.Name) > MaxAddrLen || strings.ContainsAny(to.Name, "\x00\n\r") {
		t.Errorf("unsanitized node: %+v", to)
	}
}

func TestResolverCases(t *testing.T) {
	workloads := []WorkloadInfo{
		// Same name "api" in two namespaces.
		{Kind: NodeDeployment, Namespace: "ns-a", Name: "api", PodLabels: map[string]string{"app": "api"}},
		{Kind: NodeDeployment, Namespace: "ns-b", Name: "api", PodLabels: map[string]string{"app": "api"}},
		// StatefulSet behind headless Service.
		{Kind: NodeStatefulSet, Namespace: "ns-a", Name: "db", PodLabels: map[string]string{"app": "db"}},
		// Ambiguous Service selecting two deployments.
		{Kind: NodeDeployment, Namespace: "ns-a", Name: "blue", PodLabels: map[string]string{"tier": "web"}},
		{Kind: NodeDeployment, Namespace: "ns-a", Name: "green", PodLabels: map[string]string{"tier": "web"}},
	}
	services := []ServiceInfo{
		{Namespace: "ns-a", Name: "api", Type: "ClusterIP", ClusterIPs: []string{"10.96.1.1"}, Selector: map[string]string{"app": "api"}},
		{Namespace: "ns-b", Name: "api", Type: "ClusterIP", ClusterIPs: []string{"10.96.2.2"}, Selector: map[string]string{"app": "api"}},
		{Namespace: "ns-a", Name: "db-headless", Type: "ClusterIP", ClusterIPs: nil, Selector: map[string]string{"app": "db"}},
		{Namespace: "ns-a", Name: "web-pool", Type: "ClusterIP", ClusterIPs: []string{"10.96.1.9"}, Selector: map[string]string{"tier": "web"}},
		{Namespace: "ns-a", Name: "manual-ep", Type: "ClusterIP", ClusterIPs: []string{"10.96.1.10"}},
		{Namespace: "ns-a", Name: "ext-db", Type: "ExternalName", ExternalName: "rds.secret.internal"},
	}
	// Caller sees ns-a and ns-b, NOT secret-ns.
	idx := NewClusterIndex(workloads, services, map[string]bool{"ns-a": true, "ns-b": true})

	// 1. Short name resolves ONLY in caller's namespace (never crosses ns-a <-> ns-b).
	if n := idx.ResolveAddress("api", "ns-a", EdgeRequest); n.ID != "Deployment/ns-a/api" {
		t.Errorf("short name in ns-a = %+v", n)
	}
	if n := idx.ResolveAddress("api", "ns-b", EdgeRequest); n.ID != "Deployment/ns-b/api" {
		t.Errorf("short name in ns-b = %+v", n)
	}
	// Short name without callerNS must NOT guess.
	if n := idx.ResolveAddress("api", "", EdgeRequest); n.Kind != NodeUnresolved {
		t.Errorf("short name without callerNS must be Unresolved, got %+v", n)
	}

	// 2. Deleted workload in visible namespace -> Unresolved.
	if n, ok := idx.ResolveWorkloadLabel("Deployment", "ns-a", "gone", true); !ok || n.Kind != NodeUnresolved {
		t.Errorf("deleted workload = %+v %v", n, ok)
	}

	// 3. Headless Service (short name, .svc FQDN, and pod FQDN) -> StatefulSet.
	for _, addr := range []string{"db-headless", "db-headless.ns-a.svc.cluster.local:5432", "db-0.db-headless.ns-a.svc.cluster.local"} {
		if n := idx.ResolveAddress(addr, "ns-a", EdgeRequest); n.ID != "StatefulSet/ns-a/db" {
			t.Errorf("headless %q = %+v", addr, n)
		}
	}

	// 4. ClusterIP -> Service -> workload.
	if n := idx.ResolveAddress("10.96.2.2:8080", "ns-a", EdgeRequest); n.ID != "Deployment/ns-b/api" {
		t.Errorf("ClusterIP = %+v", n)
	}

	// 5. Ambiguous selector & selector-less Service -> Service node itself.
	if n := idx.ResolveAddress("web-pool", "ns-a", EdgeRequest); n.ID != "Service/ns-a/web-pool" {
		t.Errorf("ambiguous selector = %+v", n)
	}
	if n := idx.ResolveAddress("manual-ep", "ns-a", EdgeRequest); n.ID != "Service/ns-a/manual-ep" {
		t.Errorf("selector-less = %+v", n)
	}

	// 6. ExternalName Service & external host/IP -> External with NO address leaked.
	for _, addr := range []string{"ext-db", "api.stripe.com:443", "192.0.2.50:5432"} {
		n := idx.ResolveAddress(addr, "ns-a", EdgeRequest)
		if n.Kind != NodeExternal || n.Name != "" || strings.Contains(n.ID, "stripe") || strings.Contains(n.ID, "secret") || strings.Contains(n.ID, "192.0.2") {
			t.Errorf("external %q = %+v", addr, n)
		}
	}

	// 7. Service DNS naming a hidden namespace -> keeps K8s node in hidden ns so FilterScope collapses to OtherNamespaces.
	n := idx.ResolveAddress("billing.secret-ns.svc.cluster.local", "ns-a", EdgeRequest)
	if n.Kind != NodeService || n.Namespace != "secret-ns" {
		t.Errorf("hidden .svc = %+v", n)
	}

	// 8. OBI ReplicaSet / Pod owner mapped to Deployment.
	if n, ok := idx.ResolveWorkloadLabel("ReplicaSet", "ns-a", "api-7d9c8b6f4", false); !ok || n.ID != "Deployment/ns-a/api" {
		t.Errorf("ReplicaSet resolve = %+v %v", n, ok)
	}
	if n, ok := idx.ResolveWorkloadLabel("Pod", "ns-a", "api-7d9c8b6f4-x2x4z", false); !ok || n.ID != "Deployment/ns-a/api" {
		t.Errorf("Pod resolve = %+v %v", n, ok)
	}
}

func TestParseWorkloadAndService(t *testing.T) {
	var wlObj kube.Object
	_ = json.Unmarshal([]byte(`{"metadata":{"namespace":"shop","name":"web"},"spec":{"template":{"metadata":{"labels":{"app":"web"}}}}}`), &wlObj)
	wl := ParseWorkload(NodeDeployment, wlObj)
	if wl.Namespace != "shop" || wl.Name != "web" || wl.PodLabels["app"] != "web" {
		t.Fatalf("ParseWorkload: %+v", wl)
	}

	var svcObj kube.Object
	_ = json.Unmarshal([]byte(`{"metadata":{"namespace":"shop","name":"web"},"spec":{"type":"ClusterIP","clusterIP":"10.96.0.1","clusterIPs":["10.96.0.1","fd00::1"],"selector":{"app":"web"}}}`), &svcObj)
	svc := ParseService(svcObj)
	if svc.Namespace != "shop" || svc.Name != "web" || len(svc.ClusterIPs) != 2 || svc.Selector["app"] != "web" {
		t.Fatalf("ParseService: %+v", svc)
	}
}

func TestScopeFilterSecurityAndMerging(t *testing.T) {
	nodes := map[string]Node{
		"Deployment/shop/api":        {ID: "Deployment/shop/api", Kind: NodeDeployment, Namespace: "shop", Name: "api", Traced: true},
		"Deployment/hidden-a/c1":     {ID: "Deployment/hidden-a/c1", Kind: NodeDeployment, Namespace: "hidden-a", Name: "c1", Traced: true},
		"Deployment/hidden-b/c2":     {ID: "Deployment/hidden-b/c2", Kind: NodeDeployment, Namespace: "hidden-b", Name: "c2", Traced: true},
		"Deployment/hidden-a/priv":   {ID: "Deployment/hidden-a/priv", Kind: NodeDeployment, Namespace: "hidden-a", Name: "priv", Traced: true},
		"Unresolved/secret-internal": {ID: "Unresolved/secret-internal", Kind: NodeUnresolved, Name: "secret-internal", Traced: false},
		"External":                   {ID: "External", Kind: NodeExternal, Traced: false},
	}
	edges := []Edge{
		// Two hidden callers of visible shop/api -> must merge to ONE OtherNamespaces edge with weighted failedRatio.
		{From: "Deployment/hidden-a/c1", To: "Deployment/shop/api", Kind: EdgeRequest, RPS: floatPtr(10), FailedRatio: floatPtr(0.1), Source: SourceOTel, Directed: true},
		{From: "Deployment/hidden-b/c2", To: "Deployment/shop/api", Kind: EdgeRequest, RPS: floatPtr(30), FailedRatio: floatPtr(0.0), Source: SourceOTel, Directed: true},
		// Hidden-to-hidden -> dropped completely.
		{From: "Deployment/hidden-a/c1", To: "Deployment/hidden-a/priv", Kind: EdgeRequest, RPS: floatPtr(99), FailedRatio: floatPtr(0.5), Source: SourceOTel, Directed: true},
		// Hidden-to-External -> dropped completely.
		{From: "Deployment/hidden-a/priv", To: "External", Kind: EdgeDatabase, RPS: floatPtr(50), FailedRatio: floatPtr(0), Source: SourceOTel, Directed: true},
		// Visible-to-Unresolved -> name stripped when !SeesAll, preserved when SeesAll.
		{From: "Deployment/shop/api", To: "Unresolved/secret-internal", Kind: EdgeRequest, RPS: floatPtr(5), FailedRatio: floatPtr(0), Source: SourceOTel, Directed: true},
	}

	// Restricted user: sees only "shop", SeesAll=false.
	fg := FilterScope(nodes, edges, Scope{Visible: map[string]bool{"shop": true}, SeesAll: false})
	raw, _ := json.Marshal(fg)
	body := string(raw)
	for _, forbidden := range []string{"hidden-a", "hidden-b", "priv", "secret-internal", "c1", "c2", "External"} {
		if strings.Contains(body, forbidden) {
			t.Fatalf("restricted JSON leaked %q: %s", forbidden, body)
		}
	}
	if len(fg.Edges) != 2 {
		t.Fatalf("got %d edges (%+v), want 2", len(fg.Edges), fg.Edges)
	}
	// Edge 0: Deployment/shop/api -> Unresolved (anonymous, name stripped).
	if e := fg.Edges[0]; e.From != "Deployment/shop/api" || e.To != "Unresolved" {
		t.Errorf("edge[0] = %+v", e)
	}
	// Edge 1: OtherNamespaces -> Deployment/shop/api, RPS=40, failedRatio=(10*0.1 + 30*0)/40 = 0.025.
	if e := fg.Edges[1]; e.From != "OtherNamespaces" || e.To != "Deployment/shop/api" || !approxEqual(*e.RPS, 40.0, 1e-6) || !approxEqual(*e.FailedRatio, 0.025, 1e-6) {
		t.Errorf("merged OtherNamespaces edge = %+v", e)
	}

	// SeesAll user: sees unresolved name.
	all := FilterScope(nodes, edges, Scope{Visible: map[string]bool{"shop": true, "hidden-a": true, "hidden-b": true}, SeesAll: true})
	allRaw, _ := json.Marshal(all)
	if !strings.Contains(string(allRaw), "secret-internal") {
		t.Errorf("SeesAll caller should see unresolved name: %s", allRaw)
	}
}

func TestDetectAndDetectCluster(t *testing.T) {
	if _, err := Detect(context.Background(), nil); !errors.Is(err, ErrNoSource) {
		t.Fatalf("nil query err = %v, want ErrNoSource", err)
	}
	if got := DetectCluster(context.Background(), nil); got != nil {
		t.Fatalf("DetectCluster(nil) = %+v, want nil", got)
	}

	q := func(_ context.Context, expr string) ([]promcache.Sample, error) {
		switch expr {
		case detectOTelExpr, detectOTelLabelsExpr:
			return []promcache.Sample{{Value: 12}}, nil
		case detectOBIExpr, detectOBILabelsExpr:
			return nil, nil
		default:
			return nil, fmt.Errorf("unexpected %s", expr)
		}
	}
	d, err := Detect(context.Background(), q)
	if err != nil || !d.OTel || d.OBI || !d.Labels {
		t.Fatalf("Detect = %+v, err=%v", d, err)
	}

	// Error recorded in DetectCluster.Error.
	failQ := func(context.Context, string) ([]promcache.Sample, error) {
		return nil, errors.New("connection refused")
	}
	dc := DetectCluster(context.Background(), failQ)
	if dc == nil || dc.Error == "" || dc.OTel || dc.OBI || dc.Labels {
		t.Fatalf("DetectCluster(fail) = %+v", dc)
	}
}

func TestEdgeDetailLatencyFallbackAndSeries(t *testing.T) {
	idx := p0ClusterIndex()
	_ = idx
	fix := loadFixture[otelFixture](t, "otel_p0.json")
	reqSamples := toPromSamples(fix.RequestTotal)
	failSamples := toPromSamples(fix.RequestFailedTotal)

	q := func(_ context.Context, expr string) ([]promcache.Sample, error) {
		switch {
		case expr == detectOTelExpr || expr == detectOTelLabelsExpr:
			return []promcache.Sample{{Value: 5}}, nil
		case expr == detectOBIExpr || expr == detectOBILabelsExpr:
			return nil, nil
		case strings.Contains(expr, "request_server_seconds_bucket"):
			// Server histogram returns empty for checkout->mailer (untraced server), forcing fallback to client histogram!
			return []promcache.Sample{
				{Labels: map[string]string{
					"client": "web", "server": "checkout",
					"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web",
					"server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout",
				}, Value: 0.025},
			}, nil
		case strings.Contains(expr, "request_client_seconds_bucket"):
			v := 0.04
			if strings.Contains(expr, "0.95") {
				v = 0.18
			}
			return []promcache.Sample{
				{Labels: map[string]string{
					"client": "checkout", "server": "mailer", "connection_type": "virtual_node", "virtual_node": "server",
					"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "checkout",
				}, Value: v},
			}, nil
		case strings.Contains(expr, "traces_service_graph_request_failed_total"):
			return failSamples, nil
		case strings.Contains(expr, "traces_service_graph_request_total"):
			return reqSamples, nil
		}
		return nil, nil
	}

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	in := BuildInput{
		Collector: &promcache.Collector{Now: func() time.Time { return now }},
		ScopeKey:  "default#1",
		Query:     q,
		Window:    Window15m,
		Workloads: []WorkloadInfo{
			{Kind: NodeDeployment, Namespace: "shop", Name: "web", PodLabels: map[string]string{"app": "web"}},
			{Kind: NodeDeployment, Namespace: "shop", Name: "checkout", PodLabels: map[string]string{"app": "checkout"}},
			{Kind: NodeDeployment, Namespace: "shop", Name: "mailer", PodLabels: map[string]string{"app": "mailer"}},
		},
		Services: []ServiceInfo{
			{Namespace: "shop", Name: "mailer", Type: "ClusterIP", Selector: map[string]string{"app": "mailer"}},
		},
		Scope: Scope{Visible: map[string]bool{"shop": true}, SeesAll: false},
		Now:   func() time.Time { return now },
	}

	// Client histogram fallback on untraced server (checkout -> mailer): p50=0.04s, p95=0.18s.
	det := BuildEdgeDetail(context.Background(), in, "Deployment/shop/checkout", "Deployment/shop/mailer")
	if !det.Supported || det.P50 == nil || det.P95 == nil || !approxEqual(*det.P50, 0.04, 1e-6) || !approxEqual(*det.P95, 0.18, 1e-6) {
		t.Fatalf("unexpected detail: %+v", det)
	}
	if len(det.Points) != 12 {
		t.Fatalf("points len=%d, want 12", len(det.Points))
	}

	// Hidden pair vs non-existent pair: exact same response!
	hidden := BuildEdgeDetail(context.Background(), in, "Deployment/shop/checkout", "Deployment/platform/api")
	missing := BuildEdgeDetail(context.Background(), in, "Deployment/shop/checkout", "Deployment/shop/nope")
	if hidden.Supported || missing.Supported || len(hidden.Points) != 0 || len(missing.Points) != 0 || hidden.P50 != nil || missing.P50 != nil {
		t.Fatalf("hidden=%+v missing=%+v", hidden, missing)
	}
}

func TestValidationHelpers(t *testing.T) {
	for _, good := range []string{"", "15m", "1h", "24h", "7d"} {
		if _, err := ParseWindow(good); err != nil {
			t.Errorf("ParseWindow(%q): %v", good, err)
		}
	}
	for _, bad := range []string{"5m", "15M", "15m;drop", "30d", "1d"} {
		if _, err := ParseWindow(bad); err == nil {
			t.Errorf("ParseWindow(%q) accepted", bad)
		}
	}
	if Window15m.TTL() != 30*time.Second || Window1h.TTL() != 30*time.Second || Window24h.TTL() != 5*time.Minute || Window7d.TTL() != 5*time.Minute {
		t.Errorf("unexpected window TTLs")
	}
	for _, good := range []string{"Deployment/shop/web", "StatefulSet/shop/db", "OtherNamespaces", "UntracedCaller", "External", "External/MariaDB", "Unresolved", "Unresolved/foo"} {
		if _, err := ParseNodeID(good); err != nil {
			t.Errorf("ParseNodeID(%q): %v", good, err)
		}
	}
	for _, bad := range []string{"", "Pod/shop/p1", "Deployment/BAD/web", "Deployment/shop/a/b", "External/a/b", "Deployment/shop/web\n"} {
		if _, err := ParseNodeID(bad); err == nil {
			t.Errorf("ParseNodeID(%q) accepted", bad)
		}
	}
}

func TestScale500Workloads2000Edges(t *testing.T) {
	const (
		numWorkloads = 500
		numEdges     = 2200 // exceeds MaxEdges=2000 to also verify truncation
	)
	workloads := make([]WorkloadInfo, numWorkloads)
	visible := map[string]bool{}
	for i := range numWorkloads {
		ns := fmt.Sprintf("ns-%02d", i%10)
		visible[ns] = true
		workloads[i] = WorkloadInfo{
			Kind:      NodeDeployment,
			Namespace: ns,
			Name:      fmt.Sprintf("svc-%03d", i),
			PodLabels: map[string]string{"app": fmt.Sprintf("svc-%03d", i)},
		}
	}
	reqSamples := make([]promcache.Sample, 0, numEdges)
	for i := range numEdges {
		a := workloads[i%numWorkloads]
		b := workloads[(i+1+(i/numWorkloads))%numWorkloads]
		reqSamples = append(reqSamples, promcache.Sample{
			Labels: map[string]string{
				"client":                     a.Name,
				"server":                     b.Name,
				"client_k8s_namespace_name":  a.Namespace,
				"client_k8s_deployment_name": a.Name,
				"server_k8s_namespace_name":  b.Namespace,
				"server_k8s_deployment_name": b.Name,
			},
			Value: float64(1 + i%50),
		})
	}
	q := func(_ context.Context, expr string) ([]promcache.Sample, error) {
		switch expr {
		case detectOTelExpr, detectOTelLabelsExpr:
			return []promcache.Sample{{Value: float64(numEdges)}}, nil
		case detectOBIExpr, detectOBILabelsExpr:
			return nil, nil
		default:
			if strings.Contains(expr, "failed_total") {
				return nil, nil
			}
			return reqSamples, nil
		}
	}
	col := &promcache.Collector{}
	in := BuildInput{
		Collector: col,
		ScopeKey:  "scale#1",
		Query:     q,
		Window:    Window15m,
		Workloads: workloads,
		Scope:     Scope{Visible: visible, SeesAll: true},
	}

	start := time.Now()
	cold := BuildMap(context.Background(), in)
	coldDur := time.Since(start)
	if !cold.Supported || !cold.Truncated || len(cold.Edges) != MaxEdges {
		t.Fatalf("cold: supported=%v truncated=%v edges=%d", cold.Supported, cold.Truncated, len(cold.Edges))
	}
	if coldDur > 2*time.Second {
		t.Errorf("cold scale build took %v, want < 2s", coldDur)
	}

	start = time.Now()
	warm := BuildMap(context.Background(), in)
	warmDur := time.Since(start)
	if len(warm.Edges) != MaxEdges {
		t.Fatalf("warm edges=%d, want %d", len(warm.Edges), MaxEdges)
	}
	if warmDur > 500*time.Millisecond {
		t.Errorf("warm scale build took %v, want < 500ms", warmDur)
	}

	// Restricted user seeing only ns-00 must NOT see truncated:true even though
	// the cluster has >2000 edges overall.
	restrictedIn := in
	restrictedIn.Scope = Scope{Visible: map[string]bool{"ns-00": true}, SeesAll: false}
	restricted := BuildMap(context.Background(), restrictedIn)
	if restricted.Truncated {
		t.Errorf("restricted user saw truncated=true leaked from hidden namespaces (edges=%d)", len(restricted.Edges))
	}
}

func TestEdgeDetailWithRangeQuery(t *testing.T) {
	fix := loadFixture[otelFixture](t, "otel_p0.json")
	obiFix := loadFixture[obiFixture](t, "obi_p6.json")
	reqSamples := toPromSamples(fix.RequestTotal)
	failSamples := toPromSamples(fix.RequestFailedTotal)
	obiSamples := toPromSamples(obiFix.NetworkFlowBytesTotal)

	q := func(_ context.Context, expr string) ([]promcache.Sample, error) {
		switch {
		case strings.HasPrefix(expr, "count("):
			return []promcache.Sample{{Value: 5}}, nil
		case strings.Contains(expr, "traces_service_graph_request_failed_total"):
			return failSamples, nil
		case strings.Contains(expr, "traces_service_graph_request_total"):
			return reqSamples, nil
		case strings.Contains(expr, "obi_network_flow_bytes_total"):
			return obiSamples, nil
		default:
			return nil, nil
		}
	}
	rq := func(_ context.Context, expr string, start, end time.Time, step time.Duration) ([]RangeSeries, error) {
		pts := make([]RangePoint, 60)
		for i := range 60 {
			pts[i] = RangePoint{T: start.Unix() + int64(i)*int64(step/time.Second), V: float64(10 + i)}
		}
		if strings.Contains(expr, "obi_network_flow_bytes_total") {
			return []RangeSeries{{
				Labels: map[string]string{
					"direction": "unknown", "instance": "n1:9400",
					"k8s_src_namespace": "shop", "k8s_src_owner_name": "api", "k8s_src_owner_type": "Deployment",
					"k8s_dst_namespace": "shop", "k8s_dst_owner_name": "cache", "k8s_dst_owner_type": "StatefulSet",
				},
				Points: pts,
			}}, nil
		}
		if strings.Contains(expr, "failed_total") {
			fpts := make([]RangePoint, 60)
			for i := range 60 {
				fpts[i] = RangePoint{T: pts[i].T, V: 1}
			}
			return []RangeSeries{{
				Labels: map[string]string{
					"client": "web", "server": "checkout",
					"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web",
					"server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout",
				},
				Points: fpts,
			}}, nil
		}
		return []RangeSeries{{
			Labels: map[string]string{
				"client": "web", "server": "checkout",
				"client_k8s_namespace_name": "shop", "client_k8s_deployment_name": "web",
				"server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "checkout",
			},
			Points: pts,
		}}, nil
	}

	now := time.Date(2026, 12, 22, 12, 0, 0, 0, time.UTC)
	in := BuildInput{
		Collector:  &promcache.Collector{Now: func() time.Time { return now }},
		ScopeKey:   "rq#1",
		Query:      q,
		RangeQuery: rq,
		Window:     Window1h,
		Workloads: []WorkloadInfo{
			{Kind: NodeDeployment, Namespace: "shop", Name: "web"},
			{Kind: NodeDeployment, Namespace: "shop", Name: "checkout"},
			{Kind: NodeDeployment, Namespace: "shop", Name: "api"},
			{Kind: NodeStatefulSet, Namespace: "shop", Name: "cache"},
		},
		Scope: Scope{Visible: map[string]bool{"shop": true}, SeesAll: true},
		Now:   func() time.Time { return now },
	}
	otelDet := BuildEdgeDetail(context.Background(), in, "Deployment/shop/web", "Deployment/shop/checkout")
	if !otelDet.Supported || len(otelDet.Points) != 60 || otelDet.Points[0].RPS == nil || *otelDet.Points[0].RPS != 10 || otelDet.Points[0].FailedRatio == nil || !approxEqual(*otelDet.Points[0].FailedRatio, 0.1, 1e-6) {
		t.Fatalf("otel range detail: supported=%v len=%d pt0=%+v", otelDet.Supported, len(otelDet.Points), otelDet.Points)
	}
	obiDet := BuildEdgeDetail(context.Background(), in, "Deployment/shop/api", "StatefulSet/shop/cache")
	if !obiDet.Supported || obiDet.P50 != nil || obiDet.P95 != nil || len(obiDet.Points) != 60 || obiDet.Points[0].BytesPerSec == nil || *obiDet.Points[0].BytesPerSec != 10 {
		t.Fatalf("obi range detail: supported=%v p50=%v len=%d", obiDet.Supported, obiDet.P50, len(obiDet.Points))
	}
}

// One workload's callers must survive the MaxEdges cut of the whole map, and a
// two-hop view must not walk through a shared node such as OtherNamespaces.
func TestQuietCallerSurvivesCapAndFocusStopsAtSharedNodes(t *testing.T) {
	dep := func(ns, name string) Node {
		return Node{ID: NodeID(NodeDeployment, ns, name), Kind: NodeDeployment, Namespace: ns, Name: name, Traced: true}
	}
	nodes := map[string]Node{}
	add := func(n Node) string { nodes[n.ID] = n; return n.ID }
	api, quiet, far, hidden := add(dep("shop", "api")), add(dep("shop", "quiet")), add(dep("shop", "far")), add(dep("secret", "x"))
	edges := []Edge{
		{From: quiet, To: api, Kind: EdgeRequest, RPS: floatPtr(0.0001), Source: SourceOTel, Directed: true},
		{From: hidden, To: api, Kind: EdgeRequest, RPS: floatPtr(1), Source: SourceOTel, Directed: true},
		{From: hidden, To: far, Kind: EdgeRequest, RPS: floatPtr(1), Source: SourceOTel, Directed: true},
	}
	for i := range MaxEdges + 10 {
		a, b := add(dep("shop", fmt.Sprintf("a%d", i))), add(dep("shop", fmt.Sprintf("b%d", i)))
		edges = append(edges, Edge{From: a, To: b, Kind: EdgeRequest, RPS: floatPtr(100), Source: SourceOTel, Directed: true})
	}
	sc := Scope{Visible: map[string]bool{"shop": true}}
	if g := FilterScope(nodes, edges, sc); !g.Truncated || len(g.Edges) != MaxEdges {
		t.Fatalf("whole map: truncated=%v edges=%d", g.Truncated, len(g.Edges))
	}
	sc.Uncapped = true
	g := FilterScope(nodes, edges, sc)
	callers, other, _ := ExtractCallers(g, []string{api})
	if len(callers) != 1 || callers[0].Node.ID != quiet || !other {
		t.Fatalf("callers = %+v other=%v", callers, other)
	}
	got, _, _ := Focus(g, []string{api}, 2)
	for _, n := range got {
		if n.ID == far {
			t.Fatalf("two hops walked through OtherNamespaces to %s", far)
		}
	}
	if len(got) != 3 {
		t.Fatalf("focus nodes = %+v", got)
	}
}

// Seen on a live cluster: DNS lookups have no direction, and node traffic has an
// owner name but no namespace.
func TestOBIDNSAndNodeTraffic(t *testing.T) {
	flow := func(srcNS, src, dstNS, dst, dstType string) promcache.Sample {
		return promcache.Sample{Value: 10, Labels: map[string]string{
			"direction": "unknown", "k8s_src_namespace": srcNS, "k8s_src_owner_name": src, "k8s_src_owner_type": "Deployment",
			"k8s_dst_namespace": dstNS, "k8s_dst_owner_name": dst, "k8s_dst_owner_type": dstType,
		}}
	}
	visible := map[string]bool{"shop": true, "kube-system": true}
	idx := NewClusterIndex([]WorkloadInfo{
		{Kind: NodeDeployment, Namespace: "shop", Name: "api"},
		{Kind: NodeDeployment, Namespace: "kube-system", Name: "coredns"},
	}, nil, visible)
	nodes, edges := ParseOBI([]promcache.Sample{
		flow("kube-system", "coredns", "shop", "api", "Deployment"),
		flow("shop", "api", "kube-system", "coredns", "Deployment"),
		flow("shop", "api", "", "node-1", "Node"),
	}, idx)
	g := FilterScope(nodes, edges, Scope{Visible: visible, SeesAll: true})
	api := "Deployment/shop/api"
	if len(g.Edges) != 2 {
		t.Fatalf("edges = %+v", g.Edges)
	}
	for _, e := range g.Edges {
		switch {
		case e.From == api && e.To == "Deployment/kube-system/coredns" && e.Directed && *e.BytesPerSec == 20:
		case !e.Directed && (e.From == "External" || e.To == "External"):
		default:
			t.Errorf("unexpected edge %+v", e)
		}
	}
	if callers, other, untraced := ExtractCallers(g, []string{api}); len(callers) != 0 || other || untraced {
		t.Errorf("DNS or a node passes for a caller: %+v %v %v", callers, other, untraced)
	}
	if left := dropDNS(nodes, edges); len(left) != 1 {
		t.Errorf("dropDNS kept %+v", left)
	}
}
