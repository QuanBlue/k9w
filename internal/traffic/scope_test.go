package traffic

import (
	"slices"
	"testing"
)

func k8sNode(ns, name string) Node {
	return Node{ID: NodeID(NodeDeployment, ns, name), Kind: NodeDeployment, Namespace: ns, Name: name}
}

func nodeMap(ns ...Node) map[string]Node {
	out := map[string]Node{}
	for _, n := range ns {
		out[n.ID] = n
	}
	return out
}

func TestMapEdgeDrops(t *testing.T) {
	a, b := k8sNode("shop", "a"), k8sNode("shop", "b")
	other := k8sNode("pay", "p")
	ext := Node{ID: "External", Kind: NodeExternal}
	caller := Node{ID: "UntracedCaller", Kind: NodeUntracedCaller}
	nodes := nodeMap(a, b, other, ext, caller)
	visible := map[string]bool{"shop": true, "pay": true}
	synthetic := Edge{From: caller.ID, To: ext.ID, Directed: true}
	cases := []struct {
		name string
		sc   Scope
		e    Edge
		ok   bool
	}{
		{"unknown node", Scope{Visible: visible}, Edge{From: a.ID, To: "nope"}, false},
		{"synthetic ends, sees all", Scope{Visible: visible, SeesAll: true}, synthetic, true},
		{"synthetic ends, not all", Scope{Visible: visible}, synthetic, false},
		{"synthetic ends, one namespace", Scope{Visible: visible, SeesAll: true, FilterNamespace: "shop"}, synthetic, false},
		{"filter on a hidden namespace", Scope{Visible: visible, FilterNamespace: "secret"}, Edge{From: a.ID, To: b.ID}, false},
		{"filter keeps its namespace", Scope{Visible: visible, FilterNamespace: "shop"}, Edge{From: a.ID, To: other.ID}, true},
		{"filter drops others", Scope{Visible: visible, FilterNamespace: "pay"}, Edge{From: a.ID, To: b.ID}, false},
	}
	for _, c := range cases {
		if _, _, _, ok := c.sc.mapEdge(nodes, c.e); ok != c.ok {
			t.Errorf("%s: %v", c.name, ok)
		}
	}
	if (Scope{}).isVisibleK8s(ext) {
		t.Error("a node outside Kubernetes counts as a visible object")
	}
	hidden := Scope{Visible: visible, HiddenObject: func(_ NodeKind, _, name string) bool { return name == "b" }}
	if hidden.isVisibleK8s(b) || !hidden.isHiddenK8s(b) || !hidden.isVisibleK8s(a) {
		t.Error("a protected object is visible")
	}
	// An undirected edge gets one order.
	from, to, e, ok := (Scope{Visible: visible}).mapEdge(nodes, Edge{From: b.ID, To: a.ID})
	if !ok || e.From != a.ID || e.To != b.ID || from.ID != a.ID || to.ID != b.ID {
		t.Errorf("undirected: %+v", e)
	}
}

func TestFilterScopeFailureRatios(t *testing.T) {
	a, b, c := k8sNode("shop", "a"), k8sNode("shop", "b"), k8sNode("shop", "c")
	g := FilterScope(nodeMap(a, b, c), []Edge{
		{From: a.ID, To: b.ID, FailedRatio: floatPtr(0.5), Source: SourceOTel, Directed: true},
		{From: a.ID, To: c.ID, RPS: floatPtr(1), FailedRatio: floatPtr(3), Source: SourceOTel, Directed: true},
		{From: c.ID, To: a.ID, RPS: floatPtr(1), FailedRatio: floatPtr(-1), Source: SourceOTel, Directed: true},
		// The same pair from OBI is dropped: OTel covers it.
		{From: b.ID, To: a.ID, BytesPerSec: floatPtr(1), Source: SourceOBI, Directed: true},
	}, Scope{Visible: map[string]bool{"shop": true}})
	if len(g.Edges) != 3 || g.Edges[0].RPS != nil || *g.Edges[0].FailedRatio != 0 || *g.Edges[1].FailedRatio != 1 || *g.Edges[2].FailedRatio != 0 {
		t.Fatalf("%+v", g.Edges)
	}
}

func TestFocusHopsAreOneOrTwo(t *testing.T) {
	ns := []Node{k8sNode("s", "a"), k8sNode("s", "b"), k8sNode("s", "c"), k8sNode("s", "d")}
	g := FilteredGraph{Nodes: ns, Edges: []Edge{{From: ns[0].ID, To: ns[1].ID}, {From: ns[1].ID, To: ns[2].ID}, {From: ns[2].ID, To: ns[3].ID}}}
	for hops, want := range map[int]int{0: 1, 1: 1, 2: 2, 9: 2} {
		_, edges, _ := Focus(g, []string{ns[0].ID}, hops)
		if len(edges) != want {
			t.Errorf("hops %d: %d edges, want %d", hops, len(edges), want)
		}
	}
	// The first target that is in the graph is the focus.
	if _, _, id := Focus(g, []string{"Service/s/x", ns[1].ID}, 1); id != ns[1].ID {
		t.Errorf("focus %q", id)
	}
}

func TestExtractCallers(t *testing.T) {
	target := k8sNode("s", "t")
	nodes := []Node{target, k8sNode("s", "a"), k8sNode("s", "b"), k8sNode("s", "c"), k8sNode("s", "d"), k8sNode("s", "e"), k8sNode("s", "f"),
		{ID: "UntracedCaller", Kind: NodeUntracedCaller}, {ID: "External", Kind: NodeExternal}, {ID: "OtherNamespaces", Kind: NodeOtherNamespaces}}
	in := func(name string, rps, bytes *float64) Edge {
		return Edge{From: NodeID(NodeDeployment, "s", name), To: target.ID, RPS: rps, BytesPerSec: bytes, Directed: true}
	}
	g := FilteredGraph{Nodes: nodes, Edges: []Edge{
		in("f", nil, nil), in("e", nil, nil), in("d", nil, floatPtr(1)), in("c", nil, floatPtr(9)),
		in("b", floatPtr(1), nil), in("a", floatPtr(5), nil),
		in("gone", floatPtr(7), nil),
		{From: "UntracedCaller", To: target.ID, Directed: true},
		{From: "External", To: target.ID, Source: SourceOBI, Directed: true},
		{From: "OtherNamespaces", To: target.ID, Directed: true},
		{From: target.ID, To: NodeID(NodeDeployment, "s", "a"), Directed: true},
	}}
	// By requests, then bytes, then ID, however the callers are collected.
	var callers []Caller
	for range 20 {
		var other, untraced bool
		callers, other, untraced = ExtractCallers(g, []string{target.ID})
		var got []string
		for _, c := range callers {
			got = append(got, c.Node.Name)
		}
		if !slices.Equal(got, []string{"a", "b", "c", "d", "e", "f"}) || !other || !untraced {
			t.Fatalf("%v %v %v", got, other, untraced)
		}
	}
	if *callers[2].BytesPerSec != 9 || callers[4].RPS != nil {
		t.Fatalf("%+v", callers)
	}
}

func TestQuietWorkloadsSkipsFilteredAndDuplicates(t *testing.T) {
	ws := []WorkloadInfo{
		{Kind: NodeExternal, Namespace: "shop", Name: "x"},
		{Kind: NodeDeployment, Namespace: "pay", Name: "p"},
		{Kind: NodeDeployment, Namespace: "shop", Name: "b"},
		{Kind: NodeDeployment, Namespace: "shop", Name: "b"},
		{Kind: NodeDeployment, Namespace: "shop", Name: "busy"},
	}
	got := QuietWorkloads(ws, []Edge{{From: "Deployment/shop/busy"}}, Scope{Visible: map[string]bool{"shop": true, "pay": true}, FilterNamespace: "shop"})
	if len(got) != 1 || got[0].ID != "Deployment/shop/b" {
		t.Fatalf("%+v", got)
	}
}
