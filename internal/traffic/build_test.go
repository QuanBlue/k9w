package traffic

import (
	"context"
	"encoding/json"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/promcache"
)

func TestWindowAndModeNames(t *testing.T) {
	for raw, want := range map[string]SourceMode{" OTel ": ModeOTel, "obi": ModeOBI, "": ModeAuto, "x": ModeAuto} {
		if got := NormalizeSourceMode(raw); got != want {
			t.Errorf("NormalizeSourceMode(%q) = %s", raw, got)
		}
	}
	if _, err := ParseNodeID("Unresolved/"); err == nil {
		t.Error("an empty unresolved name was accepted")
	}
	m := EmptyMap(Window1h, true, CodeNoTraffic, "nothing")
	if !m.Supported || m.Window != Window1h || m.Code != CodeNoTraffic || m.Message != "nothing" || !slices.Equal(m.Windows, AllWindows) {
		t.Errorf("%+v", m)
	}
}

func TestPodCountNumberTypes(t *testing.T) {
	cases := []struct {
		in   any
		want int
		ok   bool
	}{
		{3, 3, true}, {int64(4), 4, true}, {float64(5), 5, true}, {json.Number("6"), 6, true},
		{json.Number("x"), 0, false}, {"7", 0, false},
	}
	for _, c := range cases {
		if got, ok := intValue(c.in); got != c.want || ok != c.ok {
			t.Errorf("intValue(%#v) = %d %v", c.in, got, ok)
		}
	}
}

func TestParseServiceSkipsHeadlessAndBadAddresses(t *testing.T) {
	s := ParseService(kube.Object{"spec": map[string]any{
		"clusterIP":  "None",
		"clusterIPs": []any{"None", "", "nonsense", "10.0.0.1", "10.0.0.1", 5},
		"selector":   map[string]any{},
	}})
	if !slices.Equal(s.ClusterIPs, []string{"10.0.0.1"}) || s.Selector != nil {
		t.Fatalf("%+v", s)
	}
}

func TestClusterIndexSkipsIncompleteObjectsAndNil(t *testing.T) {
	idx := NewClusterIndex(
		[]WorkloadInfo{{Kind: NodeExternal, Namespace: "a", Name: "x"}, {Kind: NodeDeployment, Name: "x"}, {Kind: NodeDaemonSet, Namespace: "a", Name: "agent", PodLabels: map[string]string{"app": "agent", "z": "1"}}},
		[]ServiceInfo{{Name: "nons"}, {Namespace: "a", Name: "svc", Selector: map[string]string{"app": "other", "z": "1"}}, {Namespace: "a", Name: "agent", Selector: map[string]string{"app": "agent"}}},
		map[string]bool{"a": true},
	)
	if idx.HasWorkload(NodeDeployment, "", "x") {
		t.Error("a workload without a namespace was indexed")
	}
	if _, ok := idx.ResolveService("", "nons"); ok {
		t.Error("a Service without a namespace was indexed")
	}
	if n, _ := idx.ResolveService("a", "svc"); n.Kind != NodeService {
		t.Errorf("selector with another value matched: %+v", n)
	}
	var none *ClusterIndex
	if none.HasWorkload(NodeDeployment, "a", "x") {
		t.Error("nil index has a workload")
	}
	if _, ok := none.ResolveService("a", "svc"); ok {
		t.Error("nil index has a Service")
	}

	for _, c := range []struct {
		idx  *ClusterIndex
		kind NodeKind
		name string
		want []string
	}{
		{idx, NodeDeployment, "agent", []string{"Deployment/a/agent"}},
		{none, NodeService, "agent", []string{"Service/a/agent"}},
		{idx, NodeService, "agent", []string{"DaemonSet/a/agent", "Service/a/agent"}},
		{idx, NodeService, "svc", []string{"Service/a/svc"}},
	} {
		if got := c.idx.ResolveTarget(c.kind, "a", c.name); !slices.Equal(got, c.want) {
			t.Errorf("ResolveTarget(%s %s) = %v", c.kind, c.name, got)
		}
	}
}

func TestMatchesSelector(t *testing.T) {
	labels := map[string]string{"app": "a"}
	if !matchesSelector(labels, map[string]string{"app": "a", "x": "1"}) {
		t.Error("extra pod labels must not matter")
	}
	if matchesSelector(nil, labels) || matchesSelector(map[string]string{"app": "a", "x": "1"}, labels) {
		t.Error("an empty selector, or one with more keys than the pod has, matched")
	}
}

func TestResolveWorkloadLabel(t *testing.T) {
	idx := NewClusterIndex([]WorkloadInfo{{Kind: NodeDaemonSet, Namespace: "a", Name: "agent"}}, nil, map[string]bool{"a": true})
	var none *ClusterIndex
	cases := []struct {
		name          string
		idx           *ClusterIndex
		kind, ns, obj string
		want          string
		ok            bool
	}{
		{"invalid name", idx, "Deployment", "a", "Bad Name", "", false},
		{"no index, unknown kind", none, "Job", "a", "x", "", false},
		{"no index", none, "StatefulSet", "a", "x", "StatefulSet/a/x", true},
		{"hidden namespace, unknown kind", idx, "Job", "b", "x", "Deployment/b/x", true},
		{"daemonset", idx, "DaemonSet", "a", "agent", "DaemonSet/a/agent", true},
		{"unknown kind", idx, "Job", "a", "backup", "Unresolved/a/backup", true},
	}
	for _, c := range cases {
		n, ok := c.idx.ResolveWorkloadLabel(c.kind, c.ns, c.obj, false)
		if ok != c.ok || n.ID != c.want {
			t.Errorf("%s: %q %v", c.name, n.ID, ok)
		}
	}
}

func TestResolveAddressForms(t *testing.T) {
	idx := NewClusterIndex(nil, []ServiceInfo{{Namespace: "a", Name: "api"}}, map[string]bool{"a": true})
	var none *ClusterIndex
	cases := []struct {
		idx  *ClusterIndex
		addr string
		want string
	}{
		{idx, "  ", "Unresolved"},
		{idx, "api.a", "Service/a/api"},
		{idx, "example.com", "External"},
		{none, "api.a", "External"},
		{idx, "http://api.a.svc:80/path", "Service/a/api"},
		{idx, "gone.a.svc", "Unresolved/a/gone"},
		{none, "api.a.svc", "Unresolved/a/api"},
	}
	for _, c := range cases {
		if got := c.idx.ResolveAddress(c.addr, "a", EdgeRequest); got.ID != c.want {
			t.Errorf("%q = %q, want %q", c.addr, got.ID, c.want)
		}
	}
}

func TestOTelKindsAndPeersWithoutWorkloadLabels(t *testing.T) {
	for raw, want := range map[string]EdgeKind{"database": EdgeDatabase, "Messaging_System": EdgeMessaging, "": EdgeRequest} {
		if got := otelEdgeKind(raw); got != want {
			t.Errorf("otelEdgeKind(%q) = %s", raw, got)
		}
	}
	idx := NewClusterIndex(shopWorkloads("api"), []ServiceInfo{{Namespace: "shop", Name: "front"}}, map[string]bool{"shop": true})
	// The client is named only by address: it is looked up in the server's namespace.
	from, to, _, ok := resolveOTelSample(map[string]string{"client": "front", "server": "api", "server_k8s_namespace_name": "shop", "server_k8s_deployment_name": "api"}, idx)
	if !ok || from.ID != "Service/shop/front" || to.ID != api {
		t.Errorf("client by address: %q %q %v", from.ID, to.ID, ok)
	}
	// Likewise for a namespace without a workload name.
	from, _, _, ok = resolveOTelSample(map[string]string{"client": "front", "server": "api", "client_k8s_namespace_name": "shop", "server_k8s_namespace_name": "shop"}, idx)
	if !ok || from.ID != "Service/shop/front" {
		t.Errorf("namespace only: %q %v", from.ID, ok)
	}
	if _, _, _, ok := resolveOTelSample(map[string]string{"server": "api"}, idx); ok {
		t.Error("a series without a client resolved")
	}
}

func TestMergeNodeKeepsTraced(t *testing.T) {
	nodes := map[string]Node{}
	mergeNode(nodes, Node{ID: "a"})
	mergeNode(nodes, Node{ID: "a", Traced: true})
	mergeNode(nodes, Node{ID: "a"})
	if !nodes["a"].Traced {
		t.Fatal("traced was lost")
	}
}

func TestParseOTelIgnoresUnusableFailureSeries(t *testing.T) {
	idx := NewClusterIndex(shopWorkloads("web", "api"), nil, map[string]bool{"shop": true})
	_, edges := ParseOTel(
		[]promcache.Sample{otelSample("web", "api", 1), {Value: 1}},
		[]promcache.Sample{otelSample("web", "api", 0), {Value: 1}, otelSample("api", "web", 1), otelSample("web", "api", 5)},
		idx)
	if len(edges) != 1 || *edges[0].RPS != 1 || *edges[0].FailedRatio != 1 {
		t.Fatalf("%+v", edges)
	}
}

func TestSortEdgesIsTotal(t *testing.T) {
	want := []Edge{
		{From: "a", To: "b", Kind: EdgeDatabase, Source: SourceOTel, Directed: true},
		{From: "a", To: "b", Kind: EdgeRequest, Source: SourceOBI, Directed: true},
		{From: "a", To: "b", Kind: EdgeRequest, Source: SourceOTel, Directed: true},
		{From: "a", To: "b", Kind: EdgeRequest, Source: SourceOTel},
		{From: "a", To: "c"},
		{From: "b", To: "a"},
	}
	got := slices.Clone(want)
	slices.Reverse(got)
	sortEdges(got)
	if !slices.Equal(got, want) {
		t.Fatalf("%+v", got)
	}
	two := []Edge{{From: "a", Directed: true}, {From: "a"}, {From: "a", Directed: true}}
	sortEdges(two)
	if !two[0].Directed || !two[1].Directed || two[2].Directed {
		t.Fatalf("directed first: %+v", two)
	}
}

func TestOBIFlowsThatAreLeftOut(t *testing.T) {
	idx := NewClusterIndex(shopWorkloads("web", "api"), nil, map[string]bool{"shop": true})
	if _, ok := resolveOBIEnd(map[string]string{"k8s_src_owner_type": "service"}, "src", idx); ok {
		t.Error("a Service end resolved")
	}
	badName := obiSample("request", "web", "Bad Name", 1)
	outside := promcache.Sample{Value: 1, Labels: map[string]string{"direction": "request"}}
	_, edges := ParseOBI([]promcache.Sample{badName, outside, obiSample("request", "web", "api", 0)}, idx)
	if len(edges) != 0 {
		t.Fatalf("%+v", edges)
	}
}

func TestOBIUnknownDirectionJoinsTheDirectedEdge(t *testing.T) {
	idx := NewClusterIndex(shopWorkloads("api", "web"), nil, map[string]bool{"shop": true})
	for _, c := range [][2]string{{"api", "web"}, {"web", "api"}} {
		_, edges := ParseOBI([]promcache.Sample{obiSample("request", c[0], c[1], 5), obiSample("unknown", "api", "web", 2)}, idx)
		if len(edges) != 1 || !edges[0].Directed || edges[0].From != "Deployment/shop/"+c[0] || *edges[0].BytesPerSec != 7 {
			t.Errorf("%v: %+v", c, edges)
		}
	}
}

func TestFetchOBIRawWithoutCollector(t *testing.T) {
	var expr string
	got, at, err := fetchOBIRaw(context.Background(), nil, "", func(_ context.Context, e string) ([]promcache.Sample, error) {
		expr = e
		return []promcache.Sample{{Value: 1}}, nil
	}, Window1h)
	if err != nil || len(got) != 1 || at.IsZero() || expr != obiBytesQuery(Window1h) {
		t.Fatalf("%v %v %q %v", got, at, expr, err)
	}
}
