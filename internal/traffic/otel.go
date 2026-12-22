package traffic

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/promcache"
)

const otelGroupBy = `client, server, connection_type, virtual_node, ` +
	`client_k8s_namespace_name, client_k8s_deployment_name, client_k8s_statefulset_name, client_k8s_daemonset_name, ` +
	`server_k8s_namespace_name, server_k8s_deployment_name, server_k8s_statefulset_name, server_k8s_daemonset_name`

// Fixed PromQL templates for OpenTelemetry Collector service_graph metrics.
// No user input ever enters these expressions; win is validated by ParseWindow.
func otelRequestQuery(win Window) string {
	return fmt.Sprintf(`sum by (%s) (rate(traces_service_graph_request_total[%s]))`, otelGroupBy, string(win))
}

func otelFailedQuery(win Window) string {
	return fmt.Sprintf(`sum by (%s) (rate(traces_service_graph_request_failed_total[%s]))`, otelGroupBy, string(win))
}

func otelLatencyQuery(metric string, quantile string, win Window) string {
	return fmt.Sprintf(`histogram_quantile(%s, sum by (le, %s) (rate(%s[%s])))`, quantile, otelGroupBy, metric, string(win))
}

func otelOffsetQuery(metric, rateWin, offset string) string {
	if offset == "" {
		return fmt.Sprintf(`sum by (%s) (rate(%s[%s]))`, otelGroupBy, metric, rateWin)
	}
	return fmt.Sprintf(`sum by (%s) (rate(%s[%s] offset %s))`, otelGroupBy, metric, rateWin, offset)
}

func otelEdgeKind(connType string) EdgeKind {
	switch strings.ToLower(strings.TrimSpace(connType)) {
	case "database":
		return EdgeDatabase
	case "messaging", "messaging_system":
		return EdgeMessaging
	default:
		return EdgeRequest
	}
}

func otelK8sLabels(labels map[string]string, prefix string) (kind, ns, name string, ok bool) {
	ns = cleanLabel(labels[prefix+"_k8s_namespace_name"], MaxLabelLen)
	if ns == "" {
		return "", "", "", false
	}
	for _, k := range []struct {
		label string
		kind  string
	}{
		{prefix + "_k8s_deployment_name", string(NodeDeployment)},
		{prefix + "_k8s_statefulset_name", string(NodeStatefulSet)},
		{prefix + "_k8s_daemonset_name", string(NodeDaemonSet)},
	} {
		if n := cleanLabel(labels[k.label], MaxLabelLen); n != "" {
			return k.kind, ns, n, true
		}
	}
	return "", ns, "", false
}

// resolveOTelSample resolves both ends of one service_graph series.
func resolveOTelSample(labels map[string]string, idx *ClusterIndex) (from, to Node, kind EdgeKind, ok bool) {
	kind = otelEdgeKind(labels["connection_type"])
	virt := strings.ToLower(strings.TrimSpace(labels["virtual_node"]))
	clientRaw := cleanLabel(labels["client"], MaxAddrLen)
	serverRaw := cleanLabel(labels["server"], MaxAddrLen)

	cKind, cNS, cName, cHasWL := otelK8sLabels(labels, "client")
	sKind, sNS, sName, sHasWL := otelK8sLabels(labels, "server")

	var fromOK, toOK bool
	if cHasWL && virt != "client" {
		from, fromOK = idx.ResolveWorkloadLabel(cKind, cNS, cName, true)
	}
	if sHasWL && virt != "server" {
		to, toOK = idx.ResolveWorkloadLabel(sKind, sNS, sName, true)
	}

	// Resolve client if it had no explicit workload label.
	if !fromOK {
		if strings.EqualFold(clientRaw, "user") {
			from = Node{ID: NodeID(NodeUntracedCaller, "", ""), Kind: NodeUntracedCaller, Traced: false}
			fromOK = true
		} else if clientRaw != "" {
			refNS := cNS
			if refNS == "" && toOK && to.Kind.IsK8s() {
				refNS = to.Namespace
			}
			from = idx.ResolveAddress(clientRaw, refNS, kind)
			fromOK = true
		}
	}

	// Resolve server if it had no explicit workload label.
	if !toOK {
		if serverRaw != "" {
			refNS := sNS
			if refNS == "" && fromOK && from.Kind.IsK8s() {
				refNS = from.Namespace
			}
			to = idx.ResolveAddress(serverRaw, refNS, kind)
			toOK = true
		}
	}

	if !fromOK || !toOK {
		return Node{}, Node{}, "", false
	}
	return from, to, kind, true
}

func mergeNode(nodes map[string]Node, n Node) {
	if ex, ok := nodes[n.ID]; ok {
		if n.Traced && !ex.Traced {
			ex.Traced = true
			nodes[n.ID] = ex
		}
		return
	}
	nodes[n.ID] = n
}

type otelAggKey struct {
	from string
	to   string
	kind EdgeKind
}

type otelAgg struct {
	rps    float64
	failed float64
}

// ParseOTel builds resolved nodes and edges from OTel request and failed rate samples.
func ParseOTel(reqSamples, failSamples []promcache.Sample, idx *ClusterIndex) (map[string]Node, []Edge) {
	nodes := map[string]Node{}
	agg := map[otelAggKey]*otelAgg{}

	for _, s := range reqSamples {
		if !validRate(s.Value) || s.Value == 0 {
			continue
		}
		from, to, kind, ok := resolveOTelSample(s.Labels, idx)
		if !ok {
			continue
		}
		mergeNode(nodes, from)
		mergeNode(nodes, to)
		k := otelAggKey{from.ID, to.ID, kind}
		a := agg[k]
		if a == nil {
			a = &otelAgg{}
			agg[k] = a
		}
		a.rps += s.Value
	}

	for _, s := range failSamples {
		if !validRate(s.Value) || s.Value == 0 {
			continue
		}
		from, to, kind, ok := resolveOTelSample(s.Labels, idx)
		if !ok {
			continue
		}
		k := otelAggKey{from.ID, to.ID, kind}
		if a := agg[k]; a != nil {
			a.failed += s.Value
		}
	}

	edges := make([]Edge, 0, len(agg))
	for k, a := range agg {
		if a.rps <= 0 {
			continue
		}
		ratio := a.failed / a.rps
		if ratio < 0 {
			ratio = 0
		} else if ratio > 1 {
			ratio = 1
		}
		edges = append(edges, Edge{
			From:        k.from,
			To:          k.to,
			Kind:        k.kind,
			RPS:         floatPtr(a.rps),
			FailedRatio: floatPtr(ratio),
			Source:      SourceOTel,
			Directed:    true,
		})
	}
	sortEdges(edges)
	return nodes, edges
}

func fetchOTelRaw(ctx context.Context, col *promcache.Collector, scope string, q promcache.Query, win Window) (req, fail []promcache.Sample, asOf time.Time, err error) {
	ttl := win.TTL()
	run := func(expr string) ([]promcache.Sample, time.Time, error) {
		if col != nil {
			return col.DoAt(ctx, scope, q, expr, ttl)
		}
		s, e := q(ctx, expr)
		return s, time.Now(), e
	}
	var wg sync.WaitGroup
	var reqErr, failErr error
	var t1, t2 time.Time
	wg.Add(2)
	go func() {
		defer wg.Done()
		req, t1, reqErr = run(otelRequestQuery(win))
	}()
	go func() {
		defer wg.Done()
		fail, t2, failErr = run(otelFailedQuery(win))
	}()
	wg.Wait()
	if reqErr != nil {
		return nil, nil, time.Time{}, reqErr
	}
	if failErr != nil {
		// Failed counter is secondary: if request_total worked, continue with empty fail samples.
		fail = nil
	}
	asOf = t1
	if !t2.IsZero() && (asOf.IsZero() || t2.Before(asOf)) {
		asOf = t2
	}
	return req, fail, asOf, nil
}

func sortEdges(edges []Edge) {
	slices.SortFunc(edges, func(a, b Edge) int {
		if c := strings.Compare(a.From, b.From); c != 0 {
			return c
		}
		if c := strings.Compare(a.To, b.To); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.Kind), string(b.Kind)); c != 0 {
			return c
		}
		if c := strings.Compare(string(a.Source), string(b.Source)); c != 0 {
			return c
		}
		if a.Directed != b.Directed {
			if a.Directed {
				return -1
			}
			return 1
		}
		return 0
	})
}
