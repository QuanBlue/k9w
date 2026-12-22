package traffic

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/promcache"
)

const obiGroupBy = `direction, k8s_src_namespace, k8s_src_owner_name, k8s_src_owner_type, ` +
	`k8s_dst_namespace, k8s_dst_owner_name, k8s_dst_owner_type`

// Fixed PromQL templates for OBI network flow metrics.
// Service rows are excluded in PromQL and again in ParseOBI; max over instance
// avoids double-counting cross-node flows reported by both node agents.
func obiBytesQuery(win Window) string {
	return fmt.Sprintf(
		`max by (%s) (rate(obi_network_flow_bytes_total{k8s_src_owner_type!="Service",k8s_dst_owner_type!="Service"}[%s]))`,
		obiGroupBy, string(win),
	)
}

func obiOffsetQuery(rateWin, offset string) string {
	if offset == "" {
		return fmt.Sprintf(
			`max by (%s) (rate(obi_network_flow_bytes_total{k8s_src_owner_type!="Service",k8s_dst_owner_type!="Service"}[%s]))`,
			obiGroupBy, rateWin,
		)
	}
	return fmt.Sprintf(
		`max by (%s) (rate(obi_network_flow_bytes_total{k8s_src_owner_type!="Service",k8s_dst_owner_type!="Service"}[%s] offset %s))`,
		obiGroupBy, rateWin, offset,
	)
}

func resolveOBIEnd(labels map[string]string, side string, idx *ClusterIndex) (Node, bool) {
	ownerType := cleanLabel(labels["k8s_"+side+"_owner_type"], MaxLabelLen)
	if strings.EqualFold(ownerType, "Service") {
		return Node{}, false
	}
	ns := cleanLabel(labels["k8s_"+side+"_namespace"], MaxLabelLen)
	name := cleanLabel(labels["k8s_"+side+"_owner_name"], MaxLabelLen)
	// No namespace: an address outside the cluster, or a node (kubelet probes, hostNetwork pods).
	if ns == "" {
		return Node{ID: NodeID(NodeExternal, "", ""), Kind: NodeExternal, Traced: false}, true
	}
	return idx.ResolveWorkloadLabel(ownerType, ns, name, false)
}

func normalizeOBIDirection(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "request":
		return "request"
	case "response":
		return "response"
	default:
		return "unknown"
	}
}

// isDNSServer reports whether n is the cluster's DNS server. Every workload talks
// to it over UDP, so without this rule it would pass for a caller of all of them.
func isDNSServer(n Node) bool {
	return n.Kind.IsK8s() && n.Namespace == "kube-system" &&
		(strings.Contains(n.Name, "coredns") || strings.HasPrefix(n.Name, "kube-dns") || strings.HasPrefix(n.Name, "node-local-dns"))
}

// dropDNS removes the lookups seen by OBI: they join every workload to one node.
func dropDNS(nodes map[string]Node, edges []Edge) []Edge {
	out := make([]Edge, 0, len(edges))
	for _, e := range edges {
		if e.Source == SourceOBI && isDNSServer(nodes[e.To]) {
			continue
		}
		out = append(out, e)
	}
	return out
}

type obiFlowKey struct {
	src string
	dst string
	dir string
}

type nodePair struct {
	a string
	b string
}

// ParseOBI builds resolved nodes and edges from OBI network flow byte-rate samples.
//
// Rules (ADR 0030, plan P6):
//   - Drop rows where either owner type is Service (avoids Service + workload double count).
//   - Take the maximum across agents (`instance`) for each (src, dst, direction), never the sum.
//   - Swap direction="response" onto the request pair (dst -> src) and add request + response bytes.
//   - direction="unknown" merges into a unique directed edge if one exists for the pair, else
//     emits an undirected edge (directed: false) with bytes in both directions summed.
//   - direction="unknown" with the cluster's DNS server on one end is a lookup: workload -> DNS.
func ParseOBI(samples []promcache.Sample, idx *ClusterIndex) (map[string]Node, []Edge) {
	nodes := map[string]Node{}
	// Step 1: max over instance for each (src, dst, dir).
	maxByFlow := map[obiFlowKey]float64{}
	for _, s := range samples {
		if !validRate(s.Value) || s.Value == 0 {
			continue
		}
		if strings.EqualFold(cleanLabel(s.Labels["k8s_src_owner_type"], MaxLabelLen), "Service") ||
			strings.EqualFold(cleanLabel(s.Labels["k8s_dst_owner_type"], MaxLabelLen), "Service") {
			continue
		}
		src, ok1 := resolveOBIEnd(s.Labels, "src", idx)
		dst, ok2 := resolveOBIEnd(s.Labels, "dst", idx)
		if !ok1 || !ok2 {
			continue
		}
		if src.Kind == NodeExternal && dst.Kind == NodeExternal {
			continue
		}
		mergeNode(nodes, src)
		mergeNode(nodes, dst)
		dir := normalizeOBIDirection(s.Labels["direction"])
		k := obiFlowKey{src: src.ID, dst: dst.ID, dir: dir}
		if prev, ok := maxByFlow[k]; !ok || s.Value > prev {
			maxByFlow[k] = s.Value
		}
	}

	// Step 2: combine request + swapped response onto directed edges, collect unknown.
	directed := map[nodePair]float64{}
	unknown := map[nodePair]float64{}
	for k, bps := range maxByFlow {
		switch k.dir {
		case "request":
			directed[nodePair{k.src, k.dst}] += bps
		case "response":
			directed[nodePair{k.dst, k.src}] += bps
		default:
			switch srcDNS, dstDNS := isDNSServer(nodes[k.src]), isDNSServer(nodes[k.dst]); {
			case dstDNS && !srcDNS && nodes[k.src].Kind.IsK8s():
				directed[nodePair{k.src, k.dst}] += bps
			case srcDNS && !dstDNS && nodes[k.dst].Kind.IsK8s():
				directed[nodePair{k.dst, k.src}] += bps
			default:
				a, b := canonicalPair(k.src, k.dst)
				unknown[nodePair{a, b}] += bps
			}
		}
	}

	// Step 3: attach unknown flows to a unique directed edge if present, else undirected.
	undirected := map[nodePair]float64{}
	for p, bps := range unknown {
		_, fwd := directed[nodePair{p.a, p.b}]
		_, rev := directed[nodePair{p.b, p.a}]
		switch {
		case fwd && !rev:
			directed[nodePair{p.a, p.b}] += bps
		case rev && !fwd:
			directed[nodePair{p.b, p.a}] += bps
		default:
			undirected[p] += bps
		}
	}

	edges := make([]Edge, 0, len(directed)+len(undirected))
	for p, bps := range directed {
		if bps <= 0 {
			continue
		}
		edges = append(edges, Edge{
			From:        p.a,
			To:          p.b,
			Kind:        EdgeNetwork,
			BytesPerSec: floatPtr(bps),
			Source:      SourceOBI,
			Directed:    true,
		})
	}
	for p, bps := range undirected {
		if bps <= 0 {
			continue
		}
		edges = append(edges, Edge{
			From:        p.a,
			To:          p.b,
			Kind:        EdgeNetwork,
			BytesPerSec: floatPtr(bps),
			Source:      SourceOBI,
			Directed:    false,
		})
	}
	sortEdges(edges)
	return nodes, edges
}

func fetchOBIRaw(ctx context.Context, col *promcache.Collector, scope string, q promcache.Query, win Window) ([]promcache.Sample, time.Time, error) {
	if col != nil {
		return col.DoAt(ctx, scope, q, obiBytesQuery(win), win.TTL())
	}
	s, err := q(ctx, obiBytesQuery(win))
	return s, time.Now(), err
}

// MergeSources combines OTel and OBI edges: OTel always wins, so OBI never
// adds an edge for a pair that OTel already covers in either direction.
func MergeSources(otelNodes map[string]Node, otelEdges []Edge, obiNodes map[string]Node, obiEdges []Edge) (map[string]Node, []Edge) {
	nodes := make(map[string]Node, len(otelNodes)+len(obiNodes))
	otelPairs := make(map[nodePair]bool, len(otelEdges))
	edges := make([]Edge, 0, len(otelEdges)+len(obiEdges))

	for _, e := range otelEdges {
		edges = append(edges, e)
		a, b := canonicalPair(e.From, e.To)
		otelPairs[nodePair{a, b}] = true
		if n, ok := otelNodes[e.From]; ok {
			mergeNode(nodes, n)
		}
		if n, ok := otelNodes[e.To]; ok {
			mergeNode(nodes, n)
		}
	}
	for _, e := range obiEdges {
		a, b := canonicalPair(e.From, e.To)
		if otelPairs[nodePair{a, b}] {
			continue
		}
		edges = append(edges, e)
		if n, ok := obiNodes[e.From]; ok {
			mergeNode(nodes, n)
		}
		if n, ok := obiNodes[e.To]; ok {
			mergeNode(nodes, n)
		}
	}
	sortEdges(edges)
	return nodes, edges
}
