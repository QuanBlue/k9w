package server

// Traffic map (docs/plans/traffic-map.md section 7):
//   GET /api/traffic?namespace=&window=
//   GET /api/traffic/focus?kind=&namespace=&name=&hops=1|2&window=
//   GET /api/traffic/edge?from=&to=&window=
//   GET /api/traffic/callers?kind=&namespace=&name=
//
// Prometheus results are shared in s.collector (internal/promcache) only before
// the rights filter. Every response is filtered with the namespaces the caller's
// own Kubernetes identity can list (Services and workloads), minus protected and
// hidden namespaces. Per-identity filtered responses are memoized briefly by
// identity key only.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/promcache"
	"github.com/QuanBlue/k9w/internal/traffic"
)

const (
	// trafficTimeout bounds one traffic API request (cluster reads + Prometheus queries).
	trafficTimeout = 40 * time.Second
	// trafficMemoTTL bounds how long a filtered per-identity response is reused.
	trafficMemoTTL = 15 * time.Second
	maxTrafficMemo = 64
	// maxTrafficObjects bounds how many objects of one kind are listed per scope.
	maxTrafficObjects = 5000
	// maxTrafficNamespaces bounds per-namespace listing for namespace-scoped grants.
	maxTrafficNamespaces = 200
)

var (
	svcGVR    = kube.GVR{Version: "v1", Resource: "services"}
	deployGVR = kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"}
	stsGVR    = kube.GVR{Group: "apps", Version: "v1", Resource: "statefulsets"}
	dsGVR     = kube.GVR{Group: "apps", Version: "v1", Resource: "daemonsets"}
)

// trafficRangeSources is an optional interface that SizingSources may also
// implement to provide PromQL range queries for /api/traffic/edge.
type trafficRangeSources interface {
	QueryRange(cluster string) (traffic.RangeQuery, string)
}

type trafficCacheEntry struct {
	body any
	at   time.Time
}

func (s *Server) trafficOnFor(cluster string) bool {
	if s.trafficOn == nil {
		return false
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	return s.trafficOn(cluster)
}

func (s *Server) trafficSourceFor(cluster string) traffic.SourceMode {
	if s.trafficSource == nil {
		return traffic.ModeAuto
	}
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	return traffic.NormalizeSourceMode(s.trafficSource(cluster))
}

func (s *Server) trafficQueryFor(cluster string) (promcache.Query, traffic.RangeQuery, string) {
	if s.sizing == nil {
		return nil, nil, ""
	}
	q, scope := s.sizing.Query(cluster)
	var rq traffic.RangeQuery
	if rs, ok := s.sizing.(trafficRangeSources); ok {
		rq, _ = rs.QueryRange(cluster)
	}
	return q, rq, scope
}

// DropTraffic frees per-identity cached traffic map answers.
func (s *Server) DropTraffic() {
	s.trafficMu.Lock()
	s.trafficMemo = nil
	s.trafficMu.Unlock()
}

// DetectTraffic probes the configured metrics source of cluster for OTel
// service-graph metrics, OBI network-flow metrics, and Kubernetes namespace
// labels. Exported for admin routes (GET/PUT /api/admin/clusters/{id}/traffic).
func (s *Server) DetectTraffic(ctx context.Context, cluster string) (traffic.Detection, error) {
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	q, _, scope := s.trafficQueryFor(cluster)
	if q == nil {
		return traffic.Detection{}, traffic.ErrNoSource
	}
	return traffic.DetectCached(ctx, s.collector, scope, q)
}

func (s *Server) trafficMemoGet(key string) (any, bool) {
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()
	if e, ok := s.trafficMemo[key]; ok && time.Since(e.at) < trafficMemoTTL {
		return e.body, true
	}
	return nil, false
}

func (s *Server) trafficMemoPut(key string, body any) {
	s.trafficMu.Lock()
	defer s.trafficMu.Unlock()
	if s.trafficMemo == nil || len(s.trafficMemo) >= maxTrafficMemo {
		s.trafficMemo = map[string]trafficCacheEntry{}
	}
	s.trafficMemo[key] = trafficCacheEntry{body: body, at: time.Now()}
}

func (s *Server) trafficEnabled(w http.ResponseWriter, cluster string) bool {
	if !s.trafficOnFor(cluster) {
		writeError(w, http.StatusForbidden, "feature_disabled", "traffic map is off")
		return false
	}
	return true
}

func parseUniqueQuery(r *http.Request) (url.Values, error) {
	v, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		return nil, errors.New("the query string is malformed")
	}
	for k, vals := range v {
		if len(vals) > 1 {
			return nil, fmt.Errorf("%s is given more than once", k)
		}
	}
	return v, nil
}

func gvrForNodeKind(k traffic.NodeKind) kube.GVR {
	switch k {
	case traffic.NodeDeployment:
		return deployGVR
	case traffic.NodeStatefulSet:
		return stsGVR
	case traffic.NodeDaemonSet:
		return dsGVR
	default:
		return svcGVR
	}
}

type trafficClusterSnap struct {
	workloads []traffic.WorkloadInfo
	services  []traffic.ServiceInfo
	scope     traffic.Scope
}

// trafficSnapshot lists Services and workloads with the caller's own Kubernetes
// client and determines the exact visible namespace set and SeesAll flag.
func (s *Server) trafficSnapshot(ctx context.Context, r *http.Request, c *kube.Client, id kube.Identity, filterNS string) (trafficClusterSnap, error) {
	hideNS := s.protect.HiddenIn(id)
	nss := s.overviewNamespaces(r, id)

	var hiddenObj func(traffic.NodeKind, string, string) bool
	if s.protect.Applies(id) {
		hiddenObj = func(kind traffic.NodeKind, ns, name string) bool {
			if h := s.protect.Hidden(id, gvrForNodeKind(kind)); h != nil {
				return h(ns, name)
			}
			return false
		}
	}

	// Branch 1: all-namespace grant (or Dev mode).
	if nss == nil {
		snap, err := s.trafficListClusterWide(ctx, c, id, hideNS, filterNS)
		if err != nil {
			return trafficClusterSnap{}, err
		}
		snap.scope.HiddenObject = hiddenObj
		snap.scope.FilterNamespace = filterNS
		return snap, nil
	}

	// Branch 2: namespace-scoped grants (including shared-identity clusters).
	// Never list cluster-wide; only list the namespaces in overviewNamespaces.
	snap, err := s.trafficListNamespaces(ctx, c, id, nss, hideNS, filterNS)
	if err != nil {
		return trafficClusterSnap{}, err
	}
	snap.scope.HiddenObject = hiddenObj
	snap.scope.FilterNamespace = filterNS
	return snap, nil
}

type kindListResult struct {
	workloads []traffic.WorkloadInfo
	services  []traffic.ServiceInfo
	ok        bool
	fatal     error
}

func (s *Server) listScopeObjects(ctx context.Context, c *kube.Client, id kube.Identity, nsScope string) (services []traffic.ServiceInfo, workloads []traffic.WorkloadInfo, svcOK, wlOK bool, fatal error) {
	type spec struct {
		gvr  kube.GVR
		kind traffic.NodeKind
	}
	specs := []spec{
		{svcGVR, traffic.NodeService},
		{deployGVR, traffic.NodeDeployment},
		{stsGVR, traffic.NodeStatefulSet},
		{dsGVR, traffic.NodeDaemonSet},
	}
	res := make([]kindListResult, len(specs))
	var wg sync.WaitGroup
	for i, sp := range specs {
		wg.Add(1)
		go func(idx int, sp spec) {
			defer wg.Done()
			hide := s.protect.Hidden(id, sp.gvr)
			n := 0
			var svcs []traffic.ServiceInfo
			var wls []traffic.WorkloadInfo
			err := c.EachObject(ctx, sp.gvr, nsScope, kube.Selectors{}, maxTrafficObjects+1, func(obj kube.Object) {
				if n++; n > maxTrafficObjects {
					return
				}
				meta, _ := obj["metadata"].(map[string]any)
				ons, _ := meta["namespace"].(string)
				name, _ := meta["name"].(string)
				if hide != nil && hide(ons, name) {
					return
				}
				if sp.kind == traffic.NodeService {
					svcs = append(svcs, traffic.ParseService(obj))
				} else {
					wls = append(wls, traffic.ParseWorkload(sp.kind, obj))
				}
			})
			if err != nil {
				if _, status := kube.AsStatus(err); !status {
					res[idx].fatal = err
				}
				return
			}
			res[idx] = kindListResult{workloads: wls, services: svcs, ok: true}
		}(i, sp)
	}
	wg.Wait()

	for _, r := range res {
		if r.fatal != nil {
			return nil, nil, false, false, r.fatal
		}
	}
	svcOK = res[0].ok
	services = res[0].services
	// Every workload kind must be listable: with only some of them, names of the
	// refused kinds would come from the metric labels.
	wlOK = true
	for _, r := range res[1:] {
		wlOK = wlOK && r.ok
		workloads = append(workloads, r.workloads...)
	}
	return services, workloads, svcOK, wlOK, nil
}

func (s *Server) trafficListClusterWide(ctx context.Context, c *kube.Client, id kube.Identity, hideNS func(ns, name string) bool, filterNS string) (trafficClusterSnap, error) {
	var nsList []string
	var nsErr error
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		nsList, nsErr = c.Namespaces(ctx)
	}()

	services, workloads, svcOK, wlOK, fatal := s.listScopeObjects(ctx, c, id, "")
	wg.Wait()
	if fatal != nil {
		return trafficClusterSnap{}, fatal
	}
	if nsErr != nil {
		if _, status := kube.AsStatus(nsErr); !status {
			return trafficClusterSnap{}, nsErr
		}
		nsList = nil
	}

	visible := map[string]bool{}
	addVisible := func(ns string) {
		if ns == "" {
			return
		}
		if _, denied := s.protect.Denied(id, ns); denied {
			return
		}
		if hideNS != nil && hideNS(ns, "") {
			return
		}
		visible[ns] = true
	}

	if svcOK && wlOK {
		for _, ns := range s.visibleNamespaces(id, nsList) {
			addVisible(ns)
		}
		for _, svc := range services {
			addVisible(svc.Namespace)
		}
		for _, wl := range workloads {
			addVisible(wl.Namespace)
		}
		// If the caller could list Services and workloads cluster-wide (even if
		// listing Namespace objects was refused), a non-protected requestedNS is visible.
		if filterNS != "" && nsErr != nil {
			addVisible(filterNS)
		}
		return trafficClusterSnap{
			workloads: workloads,
			services:  services,
			scope: traffic.Scope{
				Visible: visible,
				SeesAll: hideNS == nil,
			},
		}, nil
	}

	// Cluster-wide listing was refused by Kubernetes RBAC. If a specific
	// namespace was requested, try listing that namespace alone.
	if filterNS != "" {
		svcs, wls, sOK, wOK, err := s.listScopeObjects(ctx, c, id, filterNS)
		if err != nil {
			return trafficClusterSnap{}, err
		}
		if sOK && wOK {
			addVisible(filterNS)
			return trafficClusterSnap{
				workloads: wls,
				services:  svcs,
				scope: traffic.Scope{
					Visible: visible,
					SeesAll: false,
				},
			}, nil
		}
	}

	return trafficClusterSnap{
		scope: traffic.Scope{
			Visible: visible,
			SeesAll: false,
		},
	}, nil
}

func (s *Server) trafficListNamespaces(ctx context.Context, c *kube.Client, id kube.Identity, nss []string, hideNS func(ns, name string) bool, _ string) (trafficClusterSnap, error) {
	if len(nss) > maxTrafficNamespaces {
		nss = nss[:maxTrafficNamespaces]
	}
	visible := map[string]bool{}
	var (
		mu        sync.Mutex
		workloads []traffic.WorkloadInfo
		services  []traffic.ServiceInfo
		fatal     error
		wg        sync.WaitGroup
		sem       = make(chan struct{}, 6)
	)
	for _, ns := range nss {
		if ns == "" {
			continue
		}
		if _, denied := s.protect.Denied(id, ns); denied {
			continue
		}
		if hideNS != nil && hideNS(ns, "") {
			continue
		}
		wg.Add(1)
		go func(ns string) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			svcs, wls, sOK, wOK, err := s.listScopeObjects(ctx, c, id, ns)
			mu.Lock()
			defer mu.Unlock()
			if err != nil && fatal == nil {
				fatal = err
				return
			}
			if sOK && wOK {
				visible[ns] = true
				services = append(services, svcs...)
				workloads = append(workloads, wls...)
			}
		}(ns)
	}
	wg.Wait()
	if fatal != nil {
		return trafficClusterSnap{}, fatal
	}
	return trafficClusterSnap{
		workloads: workloads,
		services:  services,
		scope: traffic.Scope{
			Visible: visible,
			SeesAll: false,
		},
	}, nil
}

// handleTraffic answers GET /api/traffic?namespace=&window=.
func (s *Server) handleTraffic(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	cluster := clusterKey(id)
	if !s.trafficEnabled(w, cluster) {
		return
	}
	v, err := parseUniqueQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	ns := v.Get("namespace")
	if ns != "" && !kube.ValidNamespace(ns) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid namespace")
		return
	}
	win, err := traffic.ParseWindow(v.Get("window"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if ns != "" {
		if msg, denied := s.protect.Denied(id, ns); denied {
			s.auditProtected(id, s.clientIP(r), "read", svcGVR.String(), ns, "")
			writeError(w, http.StatusForbidden, "namespace_protected", msg)
			return
		}
	}

	q, rq, scopeKey := s.trafficQueryFor(cluster)
	srcMode := s.trafficSourceFor(cluster)
	memoKey := cluster + "|" + id.Key() + "|" + scopeKey + "|" + string(srcMode) + "|map|" + ns + "|" + string(win)
	if cached, ok := s.trafficMemoGet(memoKey); ok {
		writeJSON(w, http.StatusOK, cached)
		return
	}

	if q == nil {
		out := traffic.BuildMap(r.Context(), traffic.BuildInput{Window: win})
		writeJSON(w, http.StatusOK, out)
		return
	}

	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	snap, err := s.trafficSnapshot(r.Context(), r, c, id, ns)
	if err != nil {
		s.kubeError(w, r, err)
		return
	}

	out := traffic.BuildMap(r.Context(), traffic.BuildInput{
		Collector:  s.collector,
		ScopeKey:   scopeKey,
		Query:      q,
		RangeQuery: rq,
		SourceMode: srcMode,
		Window:     win,
		Workloads:  snap.workloads,
		Services:   snap.services,
		Scope:      snap.scope,
	})
	if out.Supported {
		s.trafficMemoPut(memoKey, out)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleTrafficFocus answers GET /api/traffic/focus?kind=&namespace=&name=&hops=1|2&window=.
func (s *Server) handleTrafficFocus(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	cluster := clusterKey(id)
	if !s.trafficEnabled(w, cluster) {
		return
	}
	v, err := parseUniqueQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	kind, err := traffic.ParseK8sKind(v.Get("kind"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	ns := v.Get("namespace")
	if ns == "" || !kube.ValidNamespace(ns) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid namespace")
		return
	}
	name := v.Get("name")
	if name == "" || !kube.ValidName(name) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid name")
		return
	}
	hops := 1
	if rawHops := v.Get("hops"); rawHops != "" {
		h, herr := strconv.Atoi(rawHops)
		if herr != nil || (h != 1 && h != 2) {
			writeError(w, http.StatusBadRequest, "bad_request", "hops must be 1 or 2")
			return
		}
		hops = h
	}
	win, err := traffic.ParseWindow(v.Get("window"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if msg, denied := s.protect.Denied(id, ns); denied {
		s.auditProtected(id, s.clientIP(r), "read", gvrForNodeKind(kind).String(), ns, name)
		writeError(w, http.StatusForbidden, "namespace_protected", msg)
		return
	}

	q, rq, scopeKey := s.trafficQueryFor(cluster)
	srcMode := s.trafficSourceFor(cluster)
	memoKey := fmt.Sprintf("%s|%s|%s|%s|focus|%s/%s/%s|%d|%s", cluster, id.Key(), scopeKey, srcMode, kind, ns, name, hops, win)
	if cached, ok := s.trafficMemoGet(memoKey); ok {
		writeJSON(w, http.StatusOK, cached)
		return
	}

	if q == nil {
		out := traffic.BuildFocus(r.Context(), traffic.BuildInput{Window: win}, kind, ns, name, hops)
		writeJSON(w, http.StatusOK, out)
		return
	}

	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	snap, err := s.trafficSnapshot(r.Context(), r, c, id, "")
	if err != nil {
		s.kubeError(w, r, err)
		return
	}

	out := traffic.BuildFocus(r.Context(), traffic.BuildInput{
		Collector:  s.collector,
		ScopeKey:   scopeKey,
		Query:      q,
		RangeQuery: rq,
		SourceMode: srcMode,
		Window:     win,
		Workloads:  snap.workloads,
		Services:   snap.services,
		Scope:      snap.scope,
	}, kind, ns, name, hops)
	if out.Supported {
		s.trafficMemoPut(memoKey, out)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleTrafficEdge answers GET /api/traffic/edge?from=&to=&window=.
func (s *Server) handleTrafficEdge(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	cluster := clusterKey(id)
	if !s.trafficEnabled(w, cluster) {
		return
	}
	v, err := parseUniqueQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	fromRaw := v.Get("from")
	toRaw := v.Get("to")
	fromParsed, err := traffic.ParseNodeID(fromRaw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid from node id")
		return
	}
	toParsed, err := traffic.ParseNodeID(toRaw)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid to node id")
		return
	}
	win, err := traffic.ParseWindow(v.Get("window"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	// Protected namespace asked by name on either end is 403 namespace_protected with audit.
	for _, end := range []traffic.ParsedNodeID{fromParsed, toParsed} {
		if end.Kind.IsK8s() {
			if msg, denied := s.protect.Denied(id, end.Namespace); denied {
				s.auditProtected(id, s.clientIP(r), "read", gvrForNodeKind(end.Kind).String(), end.Namespace, end.Name)
				writeError(w, http.StatusForbidden, "namespace_protected", msg)
				return
			}
		}
	}

	q, rq, scopeKey := s.trafficQueryFor(cluster)
	srcMode := s.trafficSourceFor(cluster)
	memoKey := fmt.Sprintf("%s|%s|%s|%s|edge|%s|%s|%s", cluster, id.Key(), scopeKey, srcMode, fromRaw, toRaw, win)
	if cached, ok := s.trafficMemoGet(memoKey); ok {
		writeJSON(w, http.StatusOK, cached)
		return
	}

	if q == nil {
		out := traffic.EdgeDetail{From: fromRaw, To: toRaw, Window: win, Supported: false, Points: []traffic.EdgePoint{}}
		writeJSON(w, http.StatusOK, out)
		return
	}

	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	snap, err := s.trafficSnapshot(r.Context(), r, c, id, "")
	if err != nil {
		s.kubeError(w, r, err)
		return
	}

	out := traffic.BuildEdgeDetail(r.Context(), traffic.BuildInput{
		Collector:  s.collector,
		ScopeKey:   scopeKey,
		Query:      q,
		RangeQuery: rq,
		SourceMode: srcMode,
		Window:     win,
		Workloads:  snap.workloads,
		Services:   snap.services,
		Scope:      snap.scope,
	}, fromRaw, toRaw)
	if out.Supported {
		s.trafficMemoPut(memoKey, out)
	}
	writeJSON(w, http.StatusOK, out)
}

// handleTrafficCallers answers GET /api/traffic/callers?kind=&namespace=&name=.
func (s *Server) handleTrafficCallers(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	cluster := clusterKey(id)
	if !s.trafficEnabled(w, cluster) {
		return
	}
	v, err := parseUniqueQuery(r)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	kind, err := traffic.ParseK8sKind(v.Get("kind"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	ns := v.Get("namespace")
	if ns == "" || !kube.ValidNamespace(ns) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid namespace")
		return
	}
	name := v.Get("name")
	if name == "" || !kube.ValidName(name) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid name")
		return
	}
	if msg, denied := s.protect.Denied(id, ns); denied {
		s.auditProtected(id, s.clientIP(r), "read", gvrForNodeKind(kind).String(), ns, name)
		writeError(w, http.StatusForbidden, "namespace_protected", msg)
		return
	}

	q, rq, scopeKey := s.trafficQueryFor(cluster)
	srcMode := s.trafficSourceFor(cluster)
	memoKey := fmt.Sprintf("%s|%s|%s|%s|callers|%s/%s/%s", cluster, id.Key(), scopeKey, srcMode, kind, ns, name)
	if cached, ok := s.trafficMemoGet(memoKey); ok {
		writeJSON(w, http.StatusOK, cached)
		return
	}

	if q == nil {
		out := traffic.BuildCallers(r.Context(), traffic.BuildInput{Window: traffic.Window24h}, kind, ns, name)
		writeJSON(w, http.StatusOK, out)
		return
	}

	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	snap, err := s.trafficSnapshot(r.Context(), r, c, id, "")
	if err != nil {
		s.kubeError(w, r, err)
		return
	}

	out := traffic.BuildCallers(r.Context(), traffic.BuildInput{
		Collector:  s.collector,
		ScopeKey:   scopeKey,
		Query:      q,
		RangeQuery: rq,
		SourceMode: srcMode,
		Window:     traffic.Window24h,
		Workloads:  snap.workloads,
		Services:   snap.services,
		Scope:      snap.scope,
	}, kind, ns, name)
	if out.Supported {
		s.trafficMemoPut(memoKey, out)
	}
	writeJSON(w, http.StatusOK, out)
}
