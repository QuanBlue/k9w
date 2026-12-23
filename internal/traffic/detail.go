package traffic

import (
	"context"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/promcache"
)

// RangePoint is one timestamped value from a Prometheus range query.
type RangePoint struct {
	T int64
	V float64
}

// RangeSeries is one labeled series from a Prometheus range query.
type RangeSeries struct {
	Labels map[string]string
	Points []RangePoint
}

// RangeQuery optionally runs a Prometheus range query when the metrics source
// exposes one; when nil, BuildEdgeDetail builds the series from cached offset
// instant queries over promcache.Query.
type RangeQuery func(ctx context.Context, expr string, start, end time.Time, step time.Duration) ([]RangeSeries, error)

// BuildInput holds the inputs to BuildMap, BuildFocus, BuildCallers and BuildEdgeDetail.
type BuildInput struct {
	Collector  *promcache.Collector
	ScopeKey   string
	Query      promcache.Query
	RangeQuery RangeQuery
	SourceMode SourceMode
	Window     Window
	Workloads  []WorkloadInfo
	Services   []ServiceInfo
	Scope      Scope
	Now        func() time.Time
}

func (in BuildInput) now() time.Time {
	if in.Now != nil {
		return in.Now()
	}
	return time.Now()
}

type fetchedGraph struct {
	supported bool
	code      Code
	msg       string
	source    Source
	asOf      time.Time
	filtered  FilteredGraph
	idx       *ClusterIndex
	useOTel   bool
	useOBI    bool
}

// fetchAndFilter reads, resolves and filters the graph. withDNS keeps the lookups
// to the cluster's DNS server, which are left out of maps that are not about it.
func fetchAndFilter(ctx context.Context, in BuildInput, withDNS bool) fetchedGraph {
	if in.Query == nil {
		return fetchedGraph{
			supported: false,
			code:      CodeNoSource,
			msg:       "No metrics source is configured for this cluster. Configure a Prometheus or VictoriaMetrics source in Admin > Clusters > Edit > Metrics source.",
		}
	}
	det, err := detectInternal(ctx, in.Collector, in.ScopeKey, in.Query)
	if err != nil {
		return fetchedGraph{
			supported: false,
			code:      CodeUnreachable,
			msg:       "The metrics source could not be reached. Check the cluster's Metrics source settings and try again.",
		}
	}
	useOTel, useOBI, code, msg := planSources(NormalizeSourceMode(string(in.SourceMode)), det)
	if !useOTel && !useOBI {
		return fetchedGraph{
			supported: false,
			code:      code,
			msg:       msg,
		}
	}

	idx := NewClusterIndex(in.Workloads, in.Services, in.Scope.Visible)

	var (
		wg                sync.WaitGroup
		otelReq, otelFail []promcache.Sample
		obiSamples        []promcache.Sample
		otelAsOf, obiAsOf time.Time
		otelErr, obiErr   error
	)
	if useOTel {
		wg.Add(1)
		go func() {
			defer wg.Done()
			otelReq, otelFail, otelAsOf, otelErr = fetchOTelRaw(ctx, in.Collector, in.ScopeKey, in.Query, in.Window)
		}()
	}
	if useOBI {
		wg.Add(1)
		go func() {
			defer wg.Done()
			obiSamples, obiAsOf, obiErr = fetchOBIRaw(ctx, in.Collector, in.ScopeKey, in.Query, in.Window)
		}()
	}
	wg.Wait()

	if (useOTel && otelErr != nil) && (!useOBI || obiErr != nil) {
		return fetchedGraph{
			supported: false,
			code:      CodeUnreachable,
			msg:       "The metrics source could not be reached. Check the cluster's Metrics source settings and try again.",
		}
	}
	if useOBI && obiErr != nil && !useOTel {
		return fetchedGraph{
			supported: false,
			code:      CodeUnreachable,
			msg:       "The metrics source could not be reached. Check the cluster's Metrics source settings and try again.",
		}
	}

	var otelNodes, obiNodes map[string]Node
	var otelEdges, obiEdges []Edge
	if useOTel && otelErr == nil {
		otelNodes, otelEdges = ParseOTel(otelReq, otelFail, idx)
	}
	if useOBI && obiErr == nil {
		obiNodes, obiEdges = ParseOBI(obiSamples, idx)
	}
	allNodes, allEdges := MergeSources(otelNodes, otelEdges, obiNodes, obiEdges)
	if !withDNS {
		allEdges = dropDNS(allNodes, allEdges)
	}
	filtered := FilterScope(allNodes, allEdges, in.Scope)

	asOf := otelAsOf
	if !obiAsOf.IsZero() && (asOf.IsZero() || obiAsOf.Before(asOf)) {
		asOf = obiAsOf
	}
	if asOf.IsZero() {
		asOf = in.now()
	}

	return fetchedGraph{
		supported: true,
		source:    activeSource(useOTel && otelErr == nil, useOBI && obiErr == nil),
		asOf:      asOf,
		filtered:  filtered,
		idx:       idx,
		useOTel:   useOTel && otelErr == nil,
		useOBI:    useOBI && obiErr == nil,
	}
}

// BuildMap builds the GET /api/traffic response.
func BuildMap(ctx context.Context, in BuildInput) Map {
	fg := fetchAndFilter(ctx, in, in.Scope.FilterNamespace == "kube-system")
	if !fg.supported {
		return EmptyMap(in.Window, false, fg.code, fg.msg)
	}
	quiet := QuietWorkloads(in.Workloads, fg.filtered.Edges, in.Scope)
	withPods(fg.filtered.Nodes, in.Workloads)
	withPods(quiet, in.Workloads)
	m := Map{
		Supported: true,
		Source:    fg.source,
		Window:    in.Window,
		Windows:   append([]Window(nil), AllWindows...),
		AsOf:      fg.asOf.UTC().Format(time.RFC3339),
		Truncated: fg.filtered.Truncated,
		Nodes:     fg.filtered.Nodes,
		Edges:     fg.filtered.Edges,
		Quiet:     quiet,
	}
	if len(m.Edges) == 0 {
		m.Code = CodeNoTraffic
		m.Message = fmt.Sprintf("No traffic seen in the last %s. Try a wider window or another namespace. No arrow means not seen, not unused.", in.Window)
	}
	return m
}

// BuildFocus builds the GET /api/traffic/focus response.
func BuildFocus(ctx context.Context, in BuildInput, kind NodeKind, ns, name string, hops int) Map {
	// Focus needs edges across all visible namespaces, not restricted to one namespace.
	in.Scope.FilterNamespace, in.Scope.Uncapped = "", true
	fg := fetchAndFilter(ctx, in, isDNSServer(Node{Kind: kind, Namespace: ns, Name: name}))
	if !fg.supported {
		return EmptyMap(in.Window, false, fg.code, fg.msg)
	}
	targetIDs := []string{NodeID(kind, ns, name)}
	if in.Scope.Visible[ns] {
		targetIDs = fg.idx.ResolveTarget(kind, ns, name)
	} else {
		// Target namespace is not visible to this caller: return empty map without leaking existence.
		m := EmptyMap(in.Window, true, CodeNoTraffic, fmt.Sprintf("No traffic seen in the last %s. No arrow means not seen, not unused.", in.Window))
		m.Source = fg.source
		m.AsOf = fg.asOf.UTC().Format(time.RFC3339)
		m.Focus = targetIDs[0]
		return m
	}
	nodes, edges, focusID := Focus(fg.filtered, targetIDs, hops)
	withPods(nodes, in.Workloads)
	truncated := len(edges) > MaxEdges
	if truncated {
		edges = edges[:MaxEdges]
	}
	m := Map{
		Supported: true,
		Source:    fg.source,
		Window:    in.Window,
		Windows:   append([]Window(nil), AllWindows...),
		AsOf:      fg.asOf.UTC().Format(time.RFC3339),
		Focus:     focusID,
		Truncated: truncated,
		Nodes:     nodes,
		Edges:     edges,
		Quiet:     []Node{},
	}
	if len(edges) == 0 {
		m.Code = CodeNoTraffic
		m.Message = fmt.Sprintf("No traffic seen in the last %s. Try a wider window or check that services are receiving traffic. No arrow means not seen, not unused.", in.Window)
	}
	return m
}

// BuildCallers builds the GET /api/traffic/callers response (fixed 24h window).
func BuildCallers(ctx context.Context, in BuildInput, kind NodeKind, ns, name string) Callers {
	in.Window = Window24h
	in.Scope.FilterNamespace, in.Scope.Uncapped = "", true
	fg := fetchAndFilter(ctx, in, true)
	if !fg.supported {
		return Callers{
			Supported: false,
			Code:      fg.code,
			Message:   fg.msg,
			Window:    Window24h,
			Callers:   []Caller{},
		}
	}
	// The caller cannot list this namespace: the answer is "unknown", never an empty
	// list that reads as "nobody calls it". It depends on the caller's rights only.
	if !in.Scope.Visible[ns] {
		return Callers{
			Supported: false,
			Message:   "Callers are not known: you cannot list the Services and workloads of this namespace.",
			Window:    Window24h,
			Callers:   []Caller{},
		}
	}
	targetIDs := fg.idx.ResolveTarget(kind, ns, name)
	callers, otherNS, untraced := ExtractCallers(fg.filtered, targetIDs)
	return Callers{
		Supported:       true,
		Window:          Window24h,
		Callers:         callers,
		OtherNamespaces: otherNS,
		UntracedCaller:  untraced,
	}
}

// BuildEdgeDetail builds the GET /api/traffic/edge response.
// Both ends are checked against in.Scope: a hidden pair and a non-existent pair
// return the exact same unsupported empty response.
func BuildEdgeDetail(ctx context.Context, in BuildInput, fromID, toID string) EdgeDetail {
	empty := EdgeDetail{
		From:      fromID,
		To:        toID,
		Window:    in.Window,
		Supported: false,
		Points:    []EdgePoint{},
	}
	// Check both ends against scope before touching Prometheus if either names a
	// K8s namespace the caller cannot see (or an unresolved name when !SeesAll).
	if !edgeEndAllowed(fromID, in.Scope) || !edgeEndAllowed(toID, in.Scope) {
		return empty
	}
	in.Scope.FilterNamespace, in.Scope.Uncapped = "", true
	fg := fetchAndFilter(ctx, in, true)
	if !fg.supported {
		return empty
	}
	matched, found := findFilteredEdge(fg.filtered.Edges, fromID, toID)
	if !found {
		return empty
	}

	detail := EdgeDetail{
		From:      fromID,
		To:        toID,
		Window:    in.Window,
		Supported: true,
		Points:    []EdgePoint{},
	}

	if matched.Source == SourceOTel {
		var wg sync.WaitGroup
		var p50, p95 *float64
		var pts []EdgePoint
		wg.Add(2)
		go func() {
			defer wg.Done()
			p50, p95 = fetchOTelLatency(ctx, in, fg.idx, matched.From, matched.To)
		}()
		go func() {
			defer wg.Done()
			pts = fetchOTelSeries(ctx, in, fg.idx, matched.From, matched.To)
		}()
		wg.Wait()
		detail.P50, detail.P95 = p50, p95
		if pts != nil {
			detail.Points = pts
		}
		return detail
	}

	// OBI edge: no latency (p50/p95 nil), bytesPerSec series only.
	if pts := fetchOBISeries(ctx, in, fg.idx, matched.From, matched.To, matched.Directed); pts != nil {
		detail.Points = pts
	}
	return detail
}

func edgeEndAllowed(rawID string, sc Scope) bool {
	p, err := ParseNodeID(rawID)
	if err != nil {
		return false
	}
	if p.Kind.IsK8s() {
		if !sc.Visible[p.Namespace] {
			return false
		}
		if sc.HiddenObject != nil && sc.HiddenObject(p.Kind, p.Namespace, p.Name) {
			return false
		}
		return true
	}
	if p.Kind == NodeUnresolved && p.Name != "" && !sc.SeesAll {
		return false
	}
	return true
}

func findFilteredEdge(edges []Edge, fromID, toID string) (Edge, bool) {
	// Prefer exact match, then undirected match in reverse order.
	for _, e := range edges {
		if e.From == fromID && e.To == toID {
			return e, true
		}
	}
	for _, e := range edges {
		if !e.Directed && e.From == toID && e.To == fromID {
			return e, true
		}
	}
	return Edge{}, false
}

// fetchOTelLatency fetches p50 and p95 in seconds from server histogram,
// falling back to client histogram when server has no finite value.
func fetchOTelLatency(ctx context.Context, in BuildInput, idx *ClusterIndex, fromID, toID string) (p50, p95 *float64) {
	run := func(expr string) []promcache.Sample {
		if in.Collector != nil {
			s, err := in.Collector.Do(ctx, in.ScopeKey, in.Query, expr, in.Window.TTL())
			if err != nil {
				return nil
			}
			return s
		}
		s, err := in.Query(ctx, expr)
		if err != nil {
			return nil
		}
		return s
	}

	const (
		srvMetric = "traces_service_graph_request_server_seconds_bucket"
		cliMetric = "traces_service_graph_request_client_seconds_bucket"
	)

	var srv50, srv95 []promcache.Sample
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		srv50 = run(otelLatencyQuery(srvMetric, "0.50", in.Window))
	}()
	go func() {
		defer wg.Done()
		srv95 = run(otelLatencyQuery(srvMetric, "0.95", in.Window))
	}()
	wg.Wait()

	p50 = matchLatency(srv50, idx, in.Scope, fromID, toID)
	p95 = matchLatency(srv95, idx, in.Scope, fromID, toID)
	if p50 != nil && p95 != nil {
		return p50, p95
	}

	var cli50, cli95 []promcache.Sample
	wg.Add(2)
	go func() {
		defer wg.Done()
		if p50 == nil {
			cli50 = run(otelLatencyQuery(cliMetric, "0.50", in.Window))
		}
	}()
	go func() {
		defer wg.Done()
		if p95 == nil {
			cli95 = run(otelLatencyQuery(cliMetric, "0.95", in.Window))
		}
	}()
	wg.Wait()
	if p50 == nil {
		p50 = matchLatency(cli50, idx, in.Scope, fromID, toID)
	}
	if p95 == nil {
		p95 = matchLatency(cli95, idx, in.Scope, fromID, toID)
	}
	return p50, p95
}

func matchLatency(samples []promcache.Sample, idx *ClusterIndex, sc Scope, fromID, toID string) *float64 {
	var best float64
	found := false
	for _, s := range samples {
		if !validLatency(s.Value) {
			continue
		}
		fn, tn, kind, ok := resolveOTelSample(s.Labels, idx)
		if !ok {
			continue
		}
		nodes := map[string]Node{fn.ID: fn, tn.ID: tn}
		_, _, mapped, ok := sc.mapEdge(nodes, Edge{From: fn.ID, To: tn.ID, Kind: kind, Source: SourceOTel, Directed: true})
		if !ok || mapped.From != fromID || mapped.To != toID {
			continue
		}
		if !found || s.Value > best {
			best = s.Value
			found = true
		}
	}
	if !found {
		return nil
	}
	return floatPtr(best)
}

type sliceSpec struct {
	count   int
	step    time.Duration
	rateWin string
}

func seriesSlices(win Window) sliceSpec {
	switch win {
	case Window1h:
		return sliceSpec{count: 12, step: 5 * time.Minute, rateWin: "5m"}
	case Window24h:
		return sliceSpec{count: 12, step: 2 * time.Hour, rateWin: "2h"}
	case Window7d:
		return sliceSpec{count: 14, step: 12 * time.Hour, rateWin: "12h"}
	default:
		return sliceSpec{count: 12, step: 75 * time.Second, rateWin: "2m"}
	}
}

func formatOffset(d time.Duration) string {
	if d <= 0 {
		return ""
	}
	secs := int64(d / time.Second)
	if secs%3600 == 0 {
		return fmt.Sprintf("%dh", secs/3600)
	}
	if secs%60 == 0 {
		return fmt.Sprintf("%dm", secs/60)
	}
	return fmt.Sprintf("%ds", secs)
}

func fetchOTelSeries(ctx context.Context, in BuildInput, idx *ClusterIndex, fromID, toID string) []EdgePoint {
	end := in.now().UTC().Truncate(time.Second)
	if in.RangeQuery != nil {
		return fetchOTelRangeSeries(ctx, in, idx, fromID, toID, end)
	}
	sp := seriesSlices(in.Window)
	ttl := in.Window.TTL()
	run := func(expr string) []promcache.Sample {
		if in.Collector != nil {
			s, err := in.Collector.Do(ctx, in.ScopeKey, in.Query, expr, ttl)
			if err != nil {
				return nil
			}
			return s
		}
		s, err := in.Query(ctx, expr)
		if err != nil {
			return nil
		}
		return s
	}

	pts := make([]EdgePoint, sp.count)
	var wg sync.WaitGroup
	for i := range sp.count {
		idxSlot := i
		off := time.Duration(sp.count-1-idxSlot) * sp.step
		t := end.Add(-off).Unix()
		offStr := formatOffset(off)
		wg.Add(1)
		go func() {
			defer wg.Done()
			reqS := run(otelOffsetQuery("traces_service_graph_request_total", sp.rateWin, offStr))
			failS := run(otelOffsetQuery("traces_service_graph_request_failed_total", sp.rateWin, offStr))
			nodes, edges := ParseOTel(reqS, failS, idx)
			fg := FilterScope(nodes, edges, in.Scope)
			pt := EdgePoint{T: t}
			if e, ok := findFilteredEdge(fg.Edges, fromID, toID); ok {
				pt.RPS = e.RPS
				pt.FailedRatio = e.FailedRatio
			} else {
				pt.RPS = floatPtr(0)
				pt.FailedRatio = floatPtr(0)
			}
			pts[idxSlot] = pt
		}()
	}
	wg.Wait()
	return pts
}

func fetchOTelRangeSeries(ctx context.Context, in BuildInput, idx *ClusterIndex, fromID, toID string, end time.Time) []EdgePoint {
	start := end.Add(-in.Window.Duration())
	step := max(in.Window.Duration()/59, time.Second)
	rateWin := seriesSlices(in.Window).rateWin

	var wg sync.WaitGroup
	var reqM, failM []RangeSeries
	var reqErr error
	wg.Add(2)
	go func() {
		defer wg.Done()
		reqM, reqErr = in.RangeQuery(ctx, otelOffsetQuery("traces_service_graph_request_total", rateWin, ""), start, end, step)
	}()
	go func() {
		defer wg.Done()
		failM, _ = in.RangeQuery(ctx, otelOffsetQuery("traces_service_graph_request_failed_total", rateWin, ""), start, end, step)
	}()
	wg.Wait()
	if reqErr != nil {
		return []EdgePoint{}
	}

	byT := map[int64]*struct {
		rps  float64
		fail float64
	}{}
	addSeries := func(series []RangeSeries, isFail bool) {
		for _, rs := range series {
			fn, tn, kind, ok := resolveOTelSample(rs.Labels, idx)
			if !ok {
				continue
			}
			nodes := map[string]Node{fn.ID: fn, tn.ID: tn}
			_, _, mapped, ok := in.Scope.mapEdge(nodes, Edge{From: fn.ID, To: tn.ID, Kind: kind, Source: SourceOTel, Directed: true})
			if !ok || mapped.From != fromID || mapped.To != toID {
				continue
			}
			for _, p := range rs.Points {
				if !validRate(p.V) {
					continue
				}
				acc := byT[p.T]
				if acc == nil {
					acc = &struct{ rps, fail float64 }{}
					byT[p.T] = acc
				}
				if isFail {
					acc.fail += p.V
				} else {
					acc.rps += p.V
				}
			}
		}
	}
	addSeries(reqM, false)
	addSeries(failM, true)

	ts := make([]int64, 0, len(byT))
	for t := range byT {
		ts = append(ts, t)
	}
	slices.Sort(ts)
	out := make([]EdgePoint, 0, len(ts))
	for _, t := range ts {
		acc := byT[t]
		ratio := 0.0
		if acc.rps > 0 {
			ratio = acc.fail / acc.rps
			if ratio > 1 {
				ratio = 1
			}
		}
		out = append(out, EdgePoint{
			T:           t,
			RPS:         floatPtr(acc.rps),
			FailedRatio: floatPtr(ratio),
		})
	}
	return out
}

func fetchOBISeries(ctx context.Context, in BuildInput, idx *ClusterIndex, fromID, toID string, directed bool) []EdgePoint {
	end := in.now().UTC().Truncate(time.Second)
	if in.RangeQuery != nil {
		return fetchOBIRangeSeries(ctx, in, idx, fromID, toID, end)
	}
	sp := seriesSlices(in.Window)
	ttl := in.Window.TTL()
	run := func(expr string) []promcache.Sample {
		if in.Collector != nil {
			s, err := in.Collector.Do(ctx, in.ScopeKey, in.Query, expr, ttl)
			if err != nil {
				return nil
			}
			return s
		}
		s, err := in.Query(ctx, expr)
		if err != nil {
			return nil
		}
		return s
	}

	pts := make([]EdgePoint, sp.count)
	var wg sync.WaitGroup
	for i := range sp.count {
		idxSlot := i
		off := time.Duration(sp.count-1-idxSlot) * sp.step
		t := end.Add(-off).Unix()
		offStr := formatOffset(off)
		wg.Add(1)
		go func() {
			defer wg.Done()
			s := run(obiOffsetQuery(sp.rateWin, offStr))
			nodes, edges := ParseOBI(s, idx)
			fg := FilterScope(nodes, edges, in.Scope)
			pt := EdgePoint{T: t}
			if e, ok := findFilteredEdge(fg.Edges, fromID, toID); ok {
				pt.BytesPerSec = e.BytesPerSec
			} else if !directed {
				if e, ok := findFilteredEdge(fg.Edges, toID, fromID); ok {
					pt.BytesPerSec = e.BytesPerSec
				} else {
					pt.BytesPerSec = floatPtr(0)
				}
			} else {
				pt.BytesPerSec = floatPtr(0)
			}
			pts[idxSlot] = pt
		}()
	}
	wg.Wait()
	return pts
}

func fetchOBIRangeSeries(ctx context.Context, in BuildInput, idx *ClusterIndex, fromID, toID string, end time.Time) []EdgePoint {
	start := end.Add(-in.Window.Duration())
	step := max(in.Window.Duration()/59, time.Second)
	rateWin := seriesSlices(in.Window).rateWin

	series, err := in.RangeQuery(ctx, obiOffsetQuery(rateWin, ""), start, end, step)
	if err != nil {
		return []EdgePoint{}
	}
	byT := map[int64][]promcache.Sample{}
	for _, rs := range series {
		for _, p := range rs.Points {
			if !validRate(p.V) {
				continue
			}
			byT[p.T] = append(byT[p.T], promcache.Sample{Labels: rs.Labels, Value: p.V})
		}
	}
	ts := make([]int64, 0, len(byT))
	for t := range byT {
		ts = append(ts, t)
	}
	slices.Sort(ts)
	out := make([]EdgePoint, 0, len(ts))
	for _, t := range ts {
		nodes, edges := ParseOBI(byT[t], idx)
		fg := FilterScope(nodes, edges, in.Scope)
		pt := EdgePoint{T: t}
		if e, ok := findFilteredEdge(fg.Edges, fromID, toID); ok {
			pt.BytesPerSec = e.BytesPerSec
		} else {
			pt.BytesPerSec = floatPtr(0)
		}
		out = append(out, pt)
	}
	return out
}
