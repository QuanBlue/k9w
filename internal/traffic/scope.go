package traffic

import (
	"slices"
	"strings"
)

// Scope is the authorization boundary applied to every pre-filter traffic graph
// before anything leaves the server.
type Scope struct {
	// Visible is the set of namespaces the caller's own identity can list
	// Services and workloads in, minus protected/hidden namespaces.
	Visible map[string]bool
	// SeesAll is true only when the caller can read every namespace in the
	// cluster (all-namespace grant, no RBAC refusal, and no protected/system
	// namespaces hidden from this identity). Only SeesAll callers see raw
	// Unresolved names.
	SeesAll bool
	// FilterNamespace, when non-empty, restricts the view to edges that have at
	// least one visible Kubernetes object in that namespace.
	FilterNamespace string
	// HiddenObject, when non-nil, reports whether a specific object inside a
	// visible namespace is hidden from the caller (protect.ReleaseObjects mode).
	HiddenObject func(kind NodeKind, ns, name string) bool
	// Uncapped skips the MaxEdges cut. Views of one workload (focus, callers, edge
	// detail) set it: a cut made before the workload is picked out would drop its
	// quiet callers, and "nobody calls it" would be wrong.
	Uncapped bool
}

// FilteredGraph is the post-scope traffic graph ready for a single caller.
type FilteredGraph struct {
	Nodes     []Node
	Edges     []Edge
	Truncated bool
}

func otherNamespacesNode() Node {
	return Node{
		ID:     NodeID(NodeOtherNamespaces, "", ""),
		Kind:   NodeOtherNamespaces,
		Traced: true,
	}
}

func anonymousUnresolvedNode() Node {
	return Node{
		ID:     NodeID(NodeUnresolved, "", ""),
		Kind:   NodeUnresolved,
		Traced: false,
	}
}

func (sc Scope) isVisibleK8s(n Node) bool {
	if !n.Kind.IsK8s() {
		return false
	}
	if !sc.Visible[n.Namespace] {
		return false
	}
	if sc.HiddenObject != nil && sc.HiddenObject(n.Kind, n.Namespace, n.Name) {
		return false
	}
	return true
}

func (sc Scope) isHiddenK8s(n Node) bool {
	return n.Kind.IsK8s() && !sc.isVisibleK8s(n)
}

func (sc Scope) sanitizeSynthetic(n Node) Node {
	if n.Kind == NodeUnresolved && !sc.SeesAll {
		return anonymousUnresolvedNode()
	}
	return n
}

// mapEdgeToScope applies sc to one pre-filter edge. ok is false when the edge
// must be dropped completely.
func (sc Scope) mapEdge(nodes map[string]Node, e Edge) (from, to Node, out Edge, ok bool) {
	fn, fOK := nodes[e.From]
	tn, tOK := nodes[e.To]
	if !fOK || !tOK {
		return Node{}, Node{}, Edge{}, false
	}
	fVis, tVis := sc.isVisibleK8s(fn), sc.isVisibleK8s(tn)
	fHid, tHid := sc.isHiddenK8s(fn), sc.isHiddenK8s(tn)

	switch {
	case fVis && tVis:
		from, to = fn, tn
	case fVis && tHid:
		from, to = fn, otherNamespacesNode()
	case fHid && tVis:
		from, to = otherNamespacesNode(), tn
	case fVis && !tHid:
		from, to = fn, sc.sanitizeSynthetic(tn)
	case !fHid && tVis:
		from, to = sc.sanitizeSynthetic(fn), tn
	case !fHid && !tHid:
		// Both ends are synthetic (e.g. UntracedCaller -> External): only visible to SeesAll without a namespace filter.
		if !sc.SeesAll || sc.FilterNamespace != "" {
			return Node{}, Node{}, Edge{}, false
		}
		from, to = sc.sanitizeSynthetic(fn), sc.sanitizeSynthetic(tn)
	default:
		// Both ends hidden, or one hidden + one synthetic: drop completely.
		return Node{}, Node{}, Edge{}, false
	}

	if sc.FilterNamespace != "" {
		if !sc.Visible[sc.FilterNamespace] {
			return Node{}, Node{}, Edge{}, false
		}
		fIn := from.Kind.IsK8s() && from.Namespace == sc.FilterNamespace
		tIn := to.Kind.IsK8s() && to.Namespace == sc.FilterNamespace
		if !fIn && !tIn {
			return Node{}, Node{}, Edge{}, false
		}
	}

	out = e
	out.From, out.To = from.ID, to.ID
	if !out.Directed && out.From > out.To {
		out.From, out.To = out.To, out.From
		from, to = to, from
	}
	return from, to, out, true
}

type mergeKey struct {
	from     string
	to       string
	kind     EdgeKind
	source   Source
	directed bool
}

type mergeAcc struct {
	edge      Edge
	hasRPS    bool
	rpsSum    float64
	hasFailed bool
	failedSum float64 // sum(rps_i * failedRatio_i)
	hasBytes  bool
	bytesSum  float64
}

// FilterScope is the pure security boundary: it drops hidden edges, collapses
// hidden peers of visible ends into one OtherNamespaces node with summed RPS
// (and RPS-weighted failedRatio) or summed BytesPerSec, strips Unresolved names
// unless sc.SeesAll is true, and caps the caller's own filtered edges at MaxEdges.
func FilterScope(nodes map[string]Node, edges []Edge, sc Scope) FilteredGraph {
	keptNodes := map[string]Node{}
	merged := map[mergeKey]*mergeAcc{}

	for _, e := range edges {
		fn, tn, mapped, ok := sc.mapEdge(nodes, e)
		if !ok {
			continue
		}
		mergeNode(keptNodes, fn)
		mergeNode(keptNodes, tn)

		k := mergeKey{mapped.From, mapped.To, mapped.Kind, mapped.Source, mapped.Directed}
		acc := merged[k]
		if acc == nil {
			acc = &mergeAcc{edge: mapped}
			merged[k] = acc
		}
		if mapped.RPS != nil {
			acc.hasRPS = true
			acc.rpsSum += *mapped.RPS
			if mapped.FailedRatio != nil {
				acc.hasFailed = true
				acc.failedSum += (*mapped.RPS) * (*mapped.FailedRatio)
			}
		} else if mapped.FailedRatio != nil {
			acc.hasFailed = true
		}
		if mapped.BytesPerSec != nil {
			acc.hasBytes = true
			acc.bytesSum += *mapped.BytesPerSec
		}
	}

	// Build merged edges, ensuring OTel still wins over OBI if two hidden peers
	// (one traced, one OBI-only) collapsed onto the same OtherNamespaces pair.
	otelPairs := map[nodePair]bool{}
	var otelOut, obiOut []Edge
	for _, acc := range merged {
		e := acc.edge
		e.RPS, e.FailedRatio, e.BytesPerSec = nil, nil, nil
		if acc.hasRPS {
			e.RPS = floatPtr(acc.rpsSum)
		}
		if acc.hasFailed {
			ratio := 0.0
			if acc.rpsSum > 0 {
				ratio = acc.failedSum / acc.rpsSum
			}
			if ratio < 0 {
				ratio = 0
			} else if ratio > 1 {
				ratio = 1
			}
			e.FailedRatio = floatPtr(ratio)
		}
		if acc.hasBytes {
			e.BytesPerSec = floatPtr(acc.bytesSum)
		}
		if e.Source == SourceOTel {
			a, b := canonicalPair(e.From, e.To)
			otelPairs[nodePair{a, b}] = true
			otelOut = append(otelOut, e)
		} else {
			obiOut = append(obiOut, e)
		}
	}

	outEdges := make([]Edge, 0, len(otelOut)+len(obiOut))
	outEdges = append(outEdges, otelOut...)
	for _, e := range obiOut {
		a, b := canonicalPair(e.From, e.To)
		if otelPairs[nodePair{a, b}] {
			continue
		}
		outEdges = append(outEdges, e)
	}
	sortEdges(outEdges)

	truncated := false
	if !sc.Uncapped && len(outEdges) > MaxEdges {
		outEdges = outEdges[:MaxEdges]
		truncated = true
	}

	// Only include nodes referenced by the surviving edges.
	usedIDs := make(map[string]bool, len(outEdges)*2)
	for _, e := range outEdges {
		usedIDs[e.From] = true
		usedIDs[e.To] = true
	}
	outNodes := make([]Node, 0, len(usedIDs))
	for id := range usedIDs {
		if n, ok := keptNodes[id]; ok {
			outNodes = append(outNodes, n)
		}
	}
	sortNodes(outNodes)
	return FilteredGraph{
		Nodes:     outNodes,
		Edges:     outEdges,
		Truncated: truncated,
	}
}

func sortNodes(nodes []Node) {
	slices.SortFunc(nodes, func(a, b Node) int {
		return strings.Compare(a.ID, b.ID)
	})
}

// Focus returns the subgraph within hops (1 or 2) around targetIDs from an
// already scope-filtered graph. Only Kubernetes nodes are walked through: the
// shared nodes (OtherNamespaces, External, Unresolved, UntracedCaller) stand for
// many peers, so walking through one would join workloads that never talk.
func Focus(g FilteredGraph, targetIDs []string, hops int) (nodes []Node, edges []Edge, focusID string) {
	if hops < 1 {
		hops = 1
	} else if hops > 2 {
		hops = 2
	}
	nodeByID := make(map[string]Node, len(g.Nodes))
	for _, n := range g.Nodes {
		nodeByID[n.ID] = n
	}
	// Pick the first targetID present in the graph, else the first targetID.
	if len(targetIDs) > 0 {
		focusID = targetIDs[0]
		for _, id := range targetIDs {
			if _, ok := nodeByID[id]; ok {
				focusID = id
				break
			}
		}
	}
	keep := make(map[string]bool, len(targetIDs))
	for _, id := range targetIDs {
		keep[id] = true
	}
	walk := func(id string) bool { return keep[id] && nodeByID[id].Kind.IsK8s() }
	for range hops {
		next := make([]string, 0)
		for _, e := range g.Edges {
			if walk(e.From) && !keep[e.To] {
				next = append(next, e.To)
			}
			if walk(e.To) && !keep[e.From] {
				next = append(next, e.From)
			}
		}
		for _, id := range next {
			keep[id] = true
		}
	}
	edges = []Edge{}
	used := map[string]bool{}
	for _, e := range g.Edges {
		if keep[e.From] && keep[e.To] {
			edges = append(edges, e)
			used[e.From] = true
			used[e.To] = true
		}
	}
	nodes = []Node{}
	for _, n := range g.Nodes {
		if used[n.ID] {
			nodes = append(nodes, n)
		}
	}
	return nodes, edges, focusID
}

// ExtractCallers extracts incoming callers of targetIDs from a scope-filtered graph.
func ExtractCallers(g FilteredGraph, targetIDs []string) (callers []Caller, otherNamespaces, untracedCaller bool) {
	targets := make(map[string]bool, len(targetIDs))
	for _, id := range targetIDs {
		targets[id] = true
	}
	nodeByID := make(map[string]Node, len(g.Nodes))
	for _, n := range g.Nodes {
		nodeByID[n.ID] = n
	}
	type callerAcc struct {
		node     Node
		hasRPS   bool
		rps      float64
		hasBytes bool
		bytes    float64
	}
	byID := map[string]*callerAcc{}
	for _, e := range g.Edges {
		var peerID string
		switch {
		case targets[e.To] && !targets[e.From]:
			peerID = e.From
		case !e.Directed && targets[e.From] && !targets[e.To]:
			peerID = e.To
		default:
			continue
		}
		peer, ok := nodeByID[peerID]
		if !ok {
			continue
		}
		// Bytes from outside the pods are mostly kubelet probes, which every probed
		// workload gets: a warning on all of them would say nothing.
		if peer.Kind == NodeExternal && e.Source == SourceOBI {
			continue
		}
		if peer.Kind == NodeOtherNamespaces {
			otherNamespaces = true
			continue
		}
		if peer.Kind == NodeUntracedCaller {
			untracedCaller = true
			continue
		}
		acc := byID[peer.ID]
		if acc == nil {
			acc = &callerAcc{node: peer}
			byID[peer.ID] = acc
		}
		if e.RPS != nil {
			acc.hasRPS = true
			acc.rps += *e.RPS
		}
		if e.BytesPerSec != nil {
			acc.hasBytes = true
			acc.bytes += *e.BytesPerSec
		}
	}
	callers = make([]Caller, 0, len(byID))
	for _, acc := range byID {
		c := Caller{Node: acc.node}
		if acc.hasRPS {
			c.RPS = floatPtr(acc.rps)
		}
		if acc.hasBytes {
			c.BytesPerSec = floatPtr(acc.bytes)
		}
		callers = append(callers, c)
	}
	slices.SortFunc(callers, func(a, b Caller) int {
		ar, br := -1.0, -1.0
		if a.RPS != nil {
			ar = *a.RPS
		}
		if b.RPS != nil {
			br = *b.RPS
		}
		if ar != br {
			if ar > br {
				return -1
			}
			return 1
		}
		ab, bb := -1.0, -1.0
		if a.BytesPerSec != nil {
			ab = *a.BytesPerSec
		}
		if b.BytesPerSec != nil {
			bb = *b.BytesPerSec
		}
		if ab != bb {
			if ab > bb {
				return -1
			}
			return 1
		}
		return strings.Compare(a.Node.ID, b.Node.ID)
	})
	return callers, otherNamespaces, untracedCaller
}

// QuietWorkloads lists visible workloads that have no edge in edges.
func QuietWorkloads(workloads []WorkloadInfo, edges []Edge, sc Scope) []Node {
	active := make(map[string]bool, len(edges)*2)
	for _, e := range edges {
		active[e.From] = true
		active[e.To] = true
	}
	seen := map[string]bool{}
	quiet := []Node{}
	for _, w := range workloads {
		if !w.Kind.IsK8s() || w.Namespace == "" || w.Name == "" {
			continue
		}
		if sc.FilterNamespace != "" && w.Namespace != sc.FilterNamespace {
			continue
		}
		n := Node{
			ID:        NodeID(w.Kind, w.Namespace, w.Name),
			Kind:      w.Kind,
			Namespace: w.Namespace,
			Name:      w.Name,
			Traced:    false,
		}
		if !sc.isVisibleK8s(n) || active[n.ID] || seen[n.ID] {
			continue
		}
		seen[n.ID] = true
		quiet = append(quiet, n)
	}
	sortNodes(quiet)
	return quiet
}
