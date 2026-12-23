package server

// The sizing report (docs/api.md): GET /api/rightsizing/report puts the workloads
// with their totals, the volumes, the nodes and the machines needed in one
// answer, from the cluster (read with the caller's own rights) and the cluster's
// metrics source; POST /api/rightsizing/projection scales the totals to more
// users. Nothing is shown that the caller could not list: every section starts
// from the objects the caller's own account listed, and the metrics are joined
// to those objects only.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/rightsizing"
)

// SizingSources is what the sizing report needs of the metrics sources of the
// clusters (internal/metricsrc).
type SizingSources interface {
	// Query is the metrics source of a cluster ("default" is the primary one) and
	// a scope that changes when the source does; nil when there is none.
	Query(cluster string) (rightsizing.Query, string)
	// Params are the numbers of a report with nothing asked: the built-in defaults
	// changed by what the admin set.
	Params(ctx context.Context) (rightsizing.Params, error)
}

var (
	pvcGVR  = kube.GVR{Version: "v1", Resource: "persistentvolumeclaims"}
	nodeGVR = kube.GVR{Version: "v1", Resource: "nodes"}
	podGVR  = kube.GVR{Version: "v1", Resource: "pods"}
)

// Sections of the report.
const (
	secWorkloads = "workloads"
	secPVCs      = "pvcs"
	secNodes     = "nodes"
)

var allSections = []string{secWorkloads, secPVCs, secNodes}

const (
	// sizingTimeout bounds one report: the cluster reads and the queries.
	sizingTimeout = 50 * time.Second
	// sizingFresh is how long the report of one person with one set of parameters
	// is reused.
	sizingFresh       = 60 * time.Second
	maxSizingCache    = 64
	maxProjectionBody = 64 << 10
)

// sizingParams are the numbers a report was computed with, as the page shows them.
type sizingParams struct {
	HeadroomPercent          float64 `json:"headroomPercent"`
	HorizonDays              int     `json:"horizonDays"`
	PVCStepGiB               int64   `json:"pvcStepGiB"`
	PVCStepLargeGiB          int64   `json:"pvcStepLargeGiB"`
	PVCStepAboveGiB          int64   `json:"pvcStepAboveGiB"`
	TargetUtilisationPercent float64 `json:"targetUtilisationPercent"`
}

func describeParams(p rightsizing.Params) sizingParams {
	return sizingParams{
		HeadroomPercent: round2(p.Headroom * 100), HorizonDays: p.HorizonDays,
		PVCStepGiB: p.PVCStep / rightsizing.GiB, PVCStepLargeGiB: p.PVCStepLarge / rightsizing.GiB, PVCStepAboveGiB: p.PVCStepAbove / rightsizing.GiB,
		TargetUtilisationPercent: round2(p.Target * 100),
	}
}

func round2(v float64) float64 { return float64(int64(v*100+0.5)) / 100 }

type workloadsSection struct {
	// Available is false when no usage is known (no source for the cluster).
	Available    bool                   `json:"available"`
	Message      string                 `json:"message,omitempty"`
	NoData       string                 `json:"noData,omitempty"` // why no container has usage although the source answers
	MinHours     int                    `json:"minHours"`
	CoveredHours float64                `json:"coveredHours"`
	Rows         []rightsizing.Row      `json:"rows"`
	Truncated    bool                   `json:"truncated,omitempty"`
	ByNamespace  []rightsizing.NSTotals `json:"byNamespace"`
	Total        rightsizing.NSTotals   `json:"total"`
}

type sizingReport struct {
	Cluster     string       `json:"cluster"`
	Namespace   string       `json:"namespace,omitempty"`
	Period      string       `json:"period"`
	Periods     []string     `json:"periods"`
	Source      string       `json:"source"`
	Params      sizingParams `json:"params"`
	GeneratedAt time.Time    `json:"generatedAt"`
	Sections    []string     `json:"sections"`
	// Errors name what could not be read or asked.
	Errors    []string                   `json:"errors,omitempty"`
	Workloads *workloadsSection          `json:"workloads,omitempty"`
	PVCs      *rightsizing.PVCSection    `json:"pvcs,omitempty"`
	Nodes     *rightsizing.NodeSection   `json:"nodes,omitempty"`
	Workers   *rightsizing.WorkersReport `json:"workers,omitempty"`
}

// sizingRequest is a validated request for a report.
type sizingRequest struct {
	Namespace string
	Period    rightsizing.Period
	Sections  []string
	Params    rightsizing.Params
	VM        *rightsizing.VMSpec
}

func (q sizingRequest) has(sec string) bool { return slices.Contains(q.Sections, sec) }

// parseSizing validates the query of a report. Every parameter is checked: a
// number outside its bounds, a section that does not exist, a namespace that is
// not a name are a 400.
func parseSizing(r *http.Request, defaults rightsizing.Params) (sizingRequest, error) {
	// A malformed query (a ";" in it) is refused, not read as far as it goes; a
	// parameter given twice is ambiguous.
	v, err := url.ParseQuery(r.URL.RawQuery)
	q := sizingRequest{Params: defaults}
	if err != nil {
		return q, errors.New("the query string is malformed")
	}
	for k, vals := range v {
		if len(vals) > 1 {
			return q, fmt.Errorf("%s is given more than once", k)
		}
	}
	if q.Namespace = v.Get("namespace"); q.Namespace != "" && !kube.ValidNamespace(q.Namespace) {
		return q, errors.New("invalid namespace")
	}
	if q.Period, err = rightsizing.ParsePeriod(v.Get("period")); err != nil {
		return q, err
	}
	if q.Params.Headroom, err = rightsizing.ParsePercent("headroom", v.Get("headroom"), defaults.Headroom, 0, rightsizing.MaxHeadroom*100); err != nil {
		return q, err
	}
	if q.Params.Target, err = rightsizing.ParsePercent("target", v.Get("target"), defaults.Target, 1, 100); err != nil {
		return q, err
	}
	if q.Params.HorizonDays, err = rightsizing.ParseInt("horizon", v.Get("horizon"), defaults.HorizonDays, 1, rightsizing.MaxHorizonDays); err != nil {
		return q, err
	}
	for _, f := range []struct {
		name string
		dst  *int64
	}{{"pvcStep", &q.Params.PVCStep}, {"pvcStepLarge", &q.Params.PVCStepLarge}, {"pvcStepAbove", &q.Params.PVCStepAbove}} {
		def := int(*f.dst / rightsizing.GiB)
		n, err := rightsizing.ParseInt(f.name, v.Get(f.name), def, 1, rightsizing.MaxPVCStepGiB)
		if err != nil {
			return q, err
		}
		*f.dst = int64(n) * rightsizing.GiB
	}
	secs := v.Get("sections")
	if secs == "" {
		q.Sections = allSections
	} else {
		for _, s := range strings.Split(secs, ",") {
			if !slices.Contains(allSections, s) {
				return q, fmt.Errorf("sections must be a list of %s", strings.Join(allSections, ", "))
			}
			if !slices.Contains(q.Sections, s) {
				q.Sections = append(q.Sections, s)
			}
		}
	}
	vcpu, ram := v.Get("vcpu"), v.Get("ramGiB")
	if vcpu != "" || ram != "" {
		var vm rightsizing.VMSpec
		if vm.VCPU, err = parseFloat("vcpu", vcpu); err != nil {
			return q, err
		}
		if vm.RAMGiB, err = parseFloat("ramGiB", ram); err != nil {
			return q, err
		}
		if err := vm.Valid(); err != nil {
			return q, err
		}
		q.VM = &vm
	}
	return q, nil
}

func parseFloat(name, s string) (float64, error) {
	if s == "" {
		return 0, fmt.Errorf("%s is required with the machine size (vcpu and ramGiB)", name)
	}
	f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, fmt.Errorf("%s must be a number", name)
	}
	return f, nil
}

// sizingParamsFor are the defaults of this installation.
func (s *Server) sizingDefaults(ctx context.Context) rightsizing.Params {
	if s.sizing == nil {
		return rightsizing.DefaultParams()
	}
	p, err := s.sizing.Params(ctx)
	if err != nil {
		s.log.Warn("sizing: the admin's defaults cannot be read; the built-in ones apply", "err", err)
	}
	return p
}

// clusterKey is the id of the cluster of a request.
func clusterKey(id kube.Identity) string {
	if id.Cluster == "" {
		return clusters.DefaultID
	}
	return id.Cluster
}

// ---- workloads ----

// workloadRows lists the workloads of the scopes the caller may read and joins
// them with the usage. A kind that may not be listed is named in errs; only an
// error that is not an answer of the API server is returned.
func (s *Server) workloadRows(ctx context.Context, c *kube.Client, id kube.Identity, scopes []string, usage rightsizing.Usages, headroom float64) (rows []rightsizing.Row, truncated bool, errs []string, fatal error) {
	for _, kind := range rightsizing.Kinds {
		hide := s.protect.Hidden(id, kind.GVR)
		var failed error
		for _, scope := range scopes {
			n := 0
			err := c.EachObject(ctx, kind.GVR, scope, kube.Selectors{}, maxWorkloads+1, func(obj kube.Object) {
				if n++; n > maxWorkloads {
					truncated = true
					return
				}
				meta, _ := obj["metadata"].(map[string]any)
				ons, _ := meta["namespace"].(string)
				name, _ := meta["name"].(string)
				if hide != nil && hide(ons, name) {
					return
				}
				rows = append(rows, rightsizing.RowsWith(kind.Name, obj, usage, headroom)...)
			})
			if err != nil {
				failed = err
			}
		}
		if failed != nil {
			if _, status := kube.AsStatus(failed); !status {
				return nil, false, errs, failed
			}
			errs = append(errs, kind.GVR.Resource+": "+clientMessage(failed))
		}
	}
	slices.SortStableFunc(rows, func(a, b rightsizing.Row) int {
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	return rows, truncated, errs, nil
}

// ---- the report ----

func (s *Server) sizingEnabled(w http.ResponseWriter, cluster string) bool {
	if !s.sizingOnFor(cluster) || s.rightSizing == nil {
		writeError(w, http.StatusForbidden, "feature_disabled", "right-sizing is off")
		return false
	}
	return true
}

type sizingCacheEntry struct {
	rep *sizingReport
	at  time.Time
}

func (s *Server) sizingCached(key string) *sizingReport {
	s.sizingMu.Lock()
	defer s.sizingMu.Unlock()
	if e, ok := s.sizingMemo[key]; ok && time.Since(e.at) < sizingFresh {
		return e.rep
	}
	return nil
}

func (s *Server) sizingStore(key string, rep *sizingReport) {
	s.sizingMu.Lock()
	defer s.sizingMu.Unlock()
	if s.sizingMemo == nil || len(s.sizingMemo) >= maxSizingCache {
		s.sizingMemo = map[string]sizingCacheEntry{}
	}
	s.sizingMemo[key] = sizingCacheEntry{rep, time.Now()}
}

// handleSizingReport answers GET /api/rightsizing/report.
func (s *Server) handleSizingReport(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if !s.sizingEnabled(w, clusterKey(id)) {
		return
	}
	q, err := parseSizing(r, s.sizingDefaults(r.Context()))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if q.Namespace != "" {
		if msg, denied := s.protect.Denied(id, q.Namespace); denied {
			s.auditProtected(id, s.clientIP(r), "read", "v1/persistentvolumeclaims", q.Namespace, "")
			writeError(w, http.StatusForbidden, "namespace_protected", msg)
			return
		}
	}
	// What the caller sees depends on the caller only: a report is reused for
	// the same person and the same parameters.
	key := clusterKey(id) + "|" + id.Key() + "|" + r.URL.RawQuery
	if rep := s.sizingCached(key); rep != nil {
		writeJSON(w, http.StatusOK, rep)
		return
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), sizingTimeout)
	defer cancel()
	rep, err := s.buildSizing(ctx, r, c, id, q)
	if err != nil {
		s.sizingFail(w, r, err)
		return
	}
	s.sizingStore(key, rep)
	writeJSON(w, http.StatusOK, rep)
}

// buildSizing reads what the caller may list and joins it with the metrics.
func (s *Server) buildSizing(ctx context.Context, r *http.Request, c *kube.Client, id kube.Identity, q sizingRequest) (*sizingReport, error) {
	cluster := clusterKey(id)
	primary := cluster == clusters.DefaultID
	rep := &sizingReport{
		Cluster: cluster, Namespace: q.Namespace, Period: string(q.Period), Params: describeParams(q.Params),
		GeneratedAt: time.Now().UTC(), Sections: q.Sections,
	}
	var query rightsizing.Query
	var scope string
	if s.sizing != nil {
		query, scope = s.sizing.Query(cluster)
	}
	// Usage: from the cluster's metrics source; the primary cluster without one
	// from k9w's own samples of metrics-server (30 days at most).
	var usage rightsizing.Usages
	var usageErr error
	switch {
	case query != nil:
		rep.Source = rightsizing.SourcePrometheus
		rep.Periods = periodStrings(rightsizing.PeriodsFor(rightsizing.SourcePrometheus))
	case primary:
		rep.Source = rightsizing.SourceSamples
		rep.Periods = periodStrings(rightsizing.PeriodsFor(rightsizing.SourceSamples))
		if err := rightsizing.CheckPeriod(q.Period, rep.Source); err != nil {
			return nil, &sizingBadRequest{err}
		}
	default:
		rep.Periods = periodStrings(rightsizing.PeriodsFor(rightsizing.SourceSamples))
	}
	// An account whose roles are all namespace-scoped is read namespace by
	// namespace, as the overview is.
	scopes := []string{q.Namespace}
	nss := s.overviewNamespaces(r, id)
	if q.Namespace == "" && nss != nil {
		scopes = nss
	}

	var mu sync.Mutex
	var wg sync.WaitGroup
	var fatal error
	addErr := func(msgs ...string) {
		mu.Lock()
		rep.Errors = append(rep.Errors, msgs...)
		mu.Unlock()
	}
	var rows []rightsizing.Row
	needRows := q.has(secWorkloads) || q.VM != nil

	if needRows {
		wg.Add(1)
		go func() {
			defer wg.Done()
			switch {
			case query != nil:
				usage, usageErr = s.rightSizing.UsageFrom(ctx, scope, query, q.Period)
			case primary:
				usage, usageErr = s.rightSizing.Usage(ctx, q.Period)
			}
			if usageErr != nil {
				addErr("usage: " + usageErr.Error())
			}
			list, truncated, errs, err := s.workloadRows(ctx, c, id, scopes, usage, q.Params.Headroom)
			if err != nil {
				mu.Lock()
				fatal = err
				mu.Unlock()
				return
			}
			addErr(errs...)
			mu.Lock()
			rows = list
			sec := &workloadsSection{Available: query != nil || primary, NoData: usage.Missing, MinHours: rightsizing.MinHours, Rows: list, Truncated: truncated}
			if !sec.Available {
				sec.Message = rightsizing.NeedsPrometheus
			}
			for _, row := range list {
				sec.CoveredHours = max(sec.CoveredHours, row.Usage.Hours)
			}
			sec.ByNamespace, sec.Total = rightsizing.WorkloadTotals(list)
			if sec.ByNamespace == nil {
				sec.ByNamespace = []rightsizing.NSTotals{}
			}
			if sec.Rows == nil {
				sec.Rows = []rightsizing.Row{}
			}
			if q.has(secWorkloads) {
				rep.Workloads = sec
			}
			mu.Unlock()
		}()
	}
	if q.has(secPVCs) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sec, errs := s.pvcSection(ctx, c, id, scopes, scope, query, q)
			addErr(errs...)
			mu.Lock()
			rep.PVCs = &sec
			mu.Unlock()
		}()
	}
	if q.has(secNodes) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sec, errs := s.nodeSection(ctx, c, id, nss == nil, scope, query, q)
			addErr(errs...)
			mu.Lock()
			rep.Nodes = &sec
			mu.Unlock()
		}()
	}
	wg.Wait()
	if fatal != nil {
		return nil, fatal
	}
	if q.VM != nil {
		_, total := rightsizing.WorkloadTotals(rows)
		w := rightsizing.Workers(*q.VM, q.Params.Target, total)
		rep.Workers = &w
	}
	slices.Sort(rep.Errors)
	return rep, nil
}

// sizingFail answers an error of buildSizing.
func (s *Server) sizingFail(w http.ResponseWriter, r *http.Request, err error) {
	var bad *sizingBadRequest
	if errors.As(err, &bad) {
		writeError(w, http.StatusBadRequest, "bad_request", bad.Error())
		return
	}
	s.kubeError(w, r, err)
}

// sizingBadRequest is a refusal of the parameters found while building.
type sizingBadRequest struct{ error }

func periodStrings(ps []rightsizing.Period) []string {
	out := make([]string, len(ps))
	for i, p := range ps {
		out[i] = string(p)
	}
	return out
}

// listObjects lists gvr in the scopes with the caller's own account. denied is
// the API server's refusal, when every scope was refused.
func (s *Server) listObjects(ctx context.Context, c *kube.Client, id kube.Identity, gvr kube.GVR, scopes []string, limit int, fn func(kube.Object)) (truncated, hidden bool, denied error, fatal error) {
	hide := s.protect.Hidden(id, gvr)
	refused := 0
	for _, scope := range scopes {
		n := 0
		err := c.EachObject(ctx, gvr, scope, kube.Selectors{}, limit+1, func(obj kube.Object) {
			if n++; n > limit {
				truncated = true
				return
			}
			if hide != nil {
				meta, _ := obj["metadata"].(map[string]any)
				ns, _ := meta["namespace"].(string)
				name, _ := meta["name"].(string)
				if hide(ns, name) {
					hidden = true
					return
				}
			}
			fn(obj)
		})
		if err != nil {
			if _, status := kube.AsStatus(err); !status {
				return truncated, hidden, nil, err
			}
			denied = err
			refused++
		}
	}
	if refused < len(scopes) {
		denied = nil
	}
	return truncated, hidden, denied, nil
}

func (s *Server) pvcSection(ctx context.Context, c *kube.Client, id kube.Identity, scopes []string, scope string, query rightsizing.Query, q sizingRequest) (rightsizing.PVCSection, []string) {
	var infos []rightsizing.PVCInfo
	truncated, _, denied, fatal := s.listObjects(ctx, c, id, pvcGVR, scopes, rightsizing.MaxPVCs, func(obj kube.Object) {
		infos = append(infos, rightsizing.ParsePVC(obj))
	})
	var errs []string
	if fatal != nil {
		errs = append(errs, "persistentvolumeclaims: cannot reach the Kubernetes API server")
	}
	sec, notes := rightsizing.BuildPVCs(ctx, s.collector, scope, query, infos, q.Period.Window(), q.Params)
	sec.Truncated = sec.Truncated || truncated
	if denied != nil {
		sec.ListError = "persistentvolumeclaims: " + clientMessage(denied)
	}
	return sec, append(errs, notes...)
}

func (s *Server) nodeSection(ctx context.Context, c *kube.Client, id kube.Identity, clusterWide bool, scope string, query rightsizing.Query, q sizingRequest) (rightsizing.NodeSection, []string) {
	var infos []rightsizing.NodeInfo
	truncated, _, denied, fatal := s.listObjects(ctx, c, id, nodeGVR, []string{""}, rightsizing.MaxNodes, func(obj kube.Object) {
		infos = append(infos, rightsizing.ParseNode(obj))
	})
	if fatal != nil {
		return rightsizing.NodeSection{Rows: []rightsizing.NodeRow{}, Message: "cannot reach the Kubernetes API server"}, []string{"nodes: cannot reach the Kubernetes API server"}
	}
	if denied != nil {
		// Nothing about nodes, and no metrics about them, without the right to list them.
		return rightsizing.NodeSection{Rows: []rightsizing.NodeRow{}, Message: "you may not list nodes: " + clientMessage(denied)}, nil
	}
	// What the pods on each node ask for needs every pod of the cluster; an
	// account that reads some namespaces only, or that is hidden some, would see
	// a total that is not the node's.
	var pods []rightsizing.PodLoad
	podsKnown := false
	if clusterWide {
		podsKnown = true
		cut, hidden, perr, pfatal := s.listObjects(ctx, c, id, podGVR, []string{""}, rightsizing.MaxPods, func(obj kube.Object) {
			if p, ok := rightsizing.ParsePod(obj); ok {
				pods = append(pods, p)
			}
		})
		if cut || hidden || perr != nil || pfatal != nil {
			podsKnown, pods = false, nil
		}
	}
	sec, notes := rightsizing.BuildNodes(ctx, s.collector, scope, query, infos, pods, podsKnown, q.Period.Window())
	sec.Truncated = sec.Truncated || truncated
	return sec, notes
}

// ---- the projection ----

type projectionRequest struct {
	Namespace    string   `json:"namespace"`
	Period       string   `json:"period"`
	Headroom     *float64 `json:"headroom"`
	Horizon      *int     `json:"horizon"`
	PVCStep      *int     `json:"pvcStep"`
	PVCStepLarge *int     `json:"pvcStepLarge"`
	Users        struct {
		Current int64                `json:"current"`
		Targets []rightsizing.Target `json:"targets"`
	} `json:"users"`
	PerNamespace []rightsizing.NSUsers `json:"perNamespace"`
	VM           *rightsizing.VMSpec   `json:"vm"`
	Target       *float64              `json:"targetUtilisation"`
	// Base gives the totals to scale instead of reading them from the cluster.
	Base []rightsizing.NSBase `json:"base"`
}

type projectionResponse struct {
	Cluster string `json:"cluster"`
	// Base is what was scaled: the totals per namespace.
	Base   []rightsizing.NSBase        `json:"base"`
	Total  rightsizing.Measures        `json:"total"`
	Params sizingParams                `json:"params"`
	Rows   []rightsizing.ProjectionRow `json:"rows"`
	Errors []string                    `json:"errors,omitempty"`
}

// handleProjection answers POST /api/rightsizing/projection.
func (s *Server) handleProjection(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	if !s.sizingEnabled(w, clusterKey(id)) {
		return
	}
	var body projectionRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxProjectionBody))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&body); err != nil || dec.More() {
		writeError(w, http.StatusBadRequest, "bad_request", "the request is not a valid projection")
		return
	}
	defaults := s.sizingDefaults(r.Context())
	p := defaults
	if body.Headroom != nil {
		if *body.Headroom < 0 || *body.Headroom > rightsizing.MaxHeadroom*100 || *body.Headroom != *body.Headroom {
			writeError(w, http.StatusBadRequest, "bad_request", "headroom must be a number from 0 to 200")
			return
		}
		p.Headroom = *body.Headroom / 100
	}
	if body.Horizon != nil {
		if *body.Horizon < 1 || *body.Horizon > rightsizing.MaxHorizonDays {
			writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("horizon must be a whole number from 1 to %d", rightsizing.MaxHorizonDays))
			return
		}
		p.HorizonDays = *body.Horizon
	}
	for _, f := range []struct {
		v   *int
		dst *int64
		nm  string
	}{{body.PVCStep, &p.PVCStep, "pvcStep"}, {body.PVCStepLarge, &p.PVCStepLarge, "pvcStepLarge"}} {
		if f.v != nil {
			if *f.v < 1 || *f.v > rightsizing.MaxPVCStepGiB {
				writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("%s must be a whole number from 1 to %d", f.nm, rightsizing.MaxPVCStepGiB))
				return
			}
			*f.dst = int64(*f.v) * rightsizing.GiB
		}
	}
	util := p.Target
	if body.Target != nil {
		if *body.Target < 1 || *body.Target > 100 || *body.Target != *body.Target {
			writeError(w, http.StatusBadRequest, "bad_request", "targetUtilisation must be a number from 1 to 100")
			return
		}
		util = *body.Target / 100
	}
	in := rightsizing.ProjectionInput{
		CurrentUsers: body.Users.Current, Targets: body.Users.Targets, PerNamespace: body.PerNamespace, Utilisation: util,
	}
	if body.VM != nil {
		in.VM = *body.VM
	}
	if err := in.Validate(); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if body.Namespace != "" && !kube.ValidNamespace(body.Namespace) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid namespace")
		return
	}
	period, err := rightsizing.ParsePeriod(body.Period)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	out := projectionResponse{Cluster: clusterKey(id), Params: describeParams(p)}
	out.Params.TargetUtilisationPercent = round2(util * 100)
	switch {
	case body.Base != nil:
		if len(body.Base) > rightsizing.MaxNSProjection*10 {
			writeError(w, http.StatusBadRequest, "bad_request", "too many namespaces in base")
			return
		}
		in.Namespaces = body.Base
	default:
		if body.Namespace != "" {
			if msg, denied := s.protect.Denied(id, body.Namespace); denied {
				s.auditProtected(id, s.clientIP(r), "read", "v1/persistentvolumeclaims", body.Namespace, "")
				writeError(w, http.StatusForbidden, "namespace_protected", msg)
				return
			}
		}
		c, ok := s.client(w, r, id)
		if !ok {
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), sizingTimeout)
		defer cancel()
		q := sizingRequest{Namespace: body.Namespace, Period: period, Sections: []string{secWorkloads, secPVCs}, Params: p}
		rep, err := s.buildSizing(ctx, r, c, id, q)
		if err != nil {
			s.sizingFail(w, r, err)
			return
		}
		out.Errors = rep.Errors
		in.Namespaces = measuresFromReport(rep)
	}
	for _, n := range in.Namespaces {
		out.Total = out.Total.Add(n.Measures)
	}
	out.Base = in.Namespaces
	out.Rows, _ = rightsizing.Project(in)
	writeJSON(w, http.StatusOK, out)
}

// measuresFromReport is the totals of every namespace of a report: the workloads'
// requests and use, and the volumes before and after.
func measuresFromReport(rep *sizingReport) []rightsizing.NSBase {
	by := map[string]*rightsizing.NSBase{}
	get := func(ns string) *rightsizing.NSBase {
		b := by[ns]
		if b == nil {
			b = &rightsizing.NSBase{Namespace: ns}
			by[ns] = b
		}
		return b
	}
	if rep.Workloads != nil {
		for _, t := range rep.Workloads.ByNamespace {
			b := get(t.Namespace)
			b.CPURequest, b.CPUP95, b.CPUSuggested = t.CPURequest, t.CPUP95, t.CPUSuggested
			b.MemRequest, b.MemP95, b.MemSuggested = t.MemRequest, t.MemP95, t.MemSuggested
		}
	}
	if rep.PVCs != nil {
		for _, t := range rep.PVCs.ByNamespace {
			b := get(t.Key)
			b.PVCBefore, b.PVCAfter = t.BeforeBytes, t.AfterBytes
		}
	}
	out := make([]rightsizing.NSBase, 0, len(by))
	for _, b := range by {
		out = append(out, *b)
	}
	slices.SortFunc(out, func(a, b rightsizing.NSBase) int { return strings.Compare(a.Namespace, b.Namespace) })
	return out
}
