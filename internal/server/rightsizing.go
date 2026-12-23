package server

// Right-sizing (docs/api.md): GET /api/rightsizing lists the containers of the
// workloads the caller can list, with their usage and suggested values; POST
// /api/rightsize/<target> applies values to a workload through the write gate.

import (
	"fmt"
	"net/http"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/rightsizing"
	"github.com/QuanBlue/k9w/internal/ws"
)

// maxWorkloads bounds the objects of one kind and scope in a report.
const maxWorkloads = 2000

var opRightSize = writeOp{action: audit.ObjectResources, verb: "rightsize", enabled: rightSizeEnabled, run: (*Server).rightSizeObject}

func rightSizeEnabled(f config.Features) bool { return !f.ReadOnly && f.RightSizing }

// sizingOnFor is whether right-sizing is on for cluster: the per-cluster switch
// when set, else RightSizingOn, else the deployment's default.
func (s *Server) sizingOnFor(cluster string) bool {
	if s.rightSizingClusterOn != nil {
		if cluster == "" {
			cluster = "default"
		}
		return s.rightSizingClusterOn(cluster)
	}
	if s.rightSizingOn != nil {
		return s.rightSizingOn()
	}
	return s.cfg.Features.RightSizing
}

// features is the configuration's features as they are now: those that an admin
// can switch at runtime are read live.
func (s *Server) features() config.Features {
	return s.featuresFor("")
}

func (s *Server) featuresFor(cluster string) config.Features {
	f := s.cfg.Features
	if s.featuresFn != nil {
		f = s.featuresFn()
	}
	f.RightSizing = s.sizingOnFor(cluster)
	return f
}

func (s *Server) timezone() string {
	if s.timezoneFn != nil {
		return s.timezoneFn()
	}
	return s.cfg.Timezone
}

func (s *Server) debugConfig() config.Debug {
	var d config.Debug
	if s.debugFn != nil {
		d = s.debugFn()
	} else {
		d = s.cfg.Debug
	}
	if d.Images == nil {
		d.Images = append([]config.DebugImage(nil), config.DefaultDebugImages...)
	}
	if d.NodeNamespace == "" {
		d.NodeNamespace = config.DefaultDebugNodeNamespace
	}
	if d.PodTTL <= 0 {
		d.PodTTL = config.DefaultDebugPodTTL
	}
	return d
}

func (s *Server) clusterDebugFor(cluster string) ws.ClusterDebug {
	if cluster == "" {
		cluster = clusters.DefaultID
	}
	if s.clusterDebugFn != nil {
		d := s.clusterDebugFn(cluster)
		if d.NodeNamespace == "" {
			d.NodeNamespace = config.DefaultDebugNodeNamespace
		}
		return d
	}
	d := s.clusters.DebugOf(cluster)
	if d.NodeNamespace == "" {
		d.NodeNamespace = config.DefaultDebugNodeNamespace
	}
	return ws.ClusterDebug{
		Enabled:       d.Enabled,
		NodeEnabled:   d.NodeEnabled,
		NodeNamespace: d.NodeNamespace,
	}
}

// DropRightSizing frees what the sizing report keeps in memory (the right-sizing
// switch went off).
func (s *Server) DropRightSizing() {
	s.sizingMu.Lock()
	s.sizingMemo = nil
	s.sizingMu.Unlock()
}

type rightSizingReport struct {
	// Supported is false on a cluster whose usage k9w does not collect.
	Supported bool   `json:"supported"`
	Message   string `json:"message,omitempty"`
	Source    string `json:"source,omitempty"`
	MinHours  int    `json:"minHours"`
	// Period is what the statistics cover, Periods the ones this source can
	// answer; CoveredHours is how much of the period has data (the most of
	// any container).
	Period       string   `json:"period"`
	Periods      []string `json:"periods"`
	CoveredHours float64  `json:"coveredHours"`
	// Errors name what could not be read (a kind the account may not list).
	Errors    []string          `json:"errors,omitempty"`
	Truncated bool              `json:"truncated,omitempty"`
	Rows      []rightsizing.Row `json:"rows"`
}

func (s *Server) handleRightSizing(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	cluster := clusterKey(id)
	if !s.sizingOnFor(cluster) || s.rightSizing == nil {
		writeError(w, http.StatusForbidden, "feature_disabled", "right-sizing is off")
		return
	}
	ns := r.URL.Query().Get("namespace")
	if ns != "" && !kube.ValidNamespace(ns) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid namespace")
		return
	}
	period, err := rightsizing.ParsePeriod(r.URL.Query().Get("period"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	headroom, err := rightsizing.ParsePercent("headroom", r.URL.Query().Get("headroom"), s.sizingDefaults(r.Context()).Headroom, 0, rightsizing.MaxHeadroom*100)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	primary := cluster == "default"
	var query rightsizing.Query
	var scope string
	if s.sizing != nil {
		query, scope = s.sizing.Query(cluster)
	}
	source := rightsizing.SourcePrometheus
	if query == nil {
		if !primary {
			out := rightSizingReport{
				Supported: false,
				Message:   rightsizing.NeedsPrometheus,
				MinHours:  rightsizing.MinHours,
				Period:    string(period),
				Rows:      []rightsizing.Row{},
			}
			for _, p := range rightsizing.PeriodsFor(rightsizing.SourceSamples) {
				out.Periods = append(out.Periods, string(p))
			}
			writeJSON(w, http.StatusOK, out)
			return
		}
		source = s.rightSizing.Source()
	}
	if err := rightsizing.CheckPeriod(period, source); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	out := rightSizingReport{Supported: true, MinHours: rightsizing.MinHours, Period: string(period), Rows: []rightsizing.Row{}}
	for _, p := range rightsizing.PeriodsFor(source) {
		out.Periods = append(out.Periods, string(p))
	}
	if ns != "" {
		if msg, denied := s.protect.Denied(id, ns); denied {
			s.auditProtected(id, s.clientIP(r), "read", "apps/v1/deployments", ns, "")
			writeError(w, http.StatusForbidden, "namespace_protected", msg)
			return
		}
	}
	// An account whose roles are all namespace-scoped is read namespace by
	// namespace, as the overview is.
	scopes := []string{ns}
	if nss := s.overviewNamespaces(r, id); ns == "" && nss != nil {
		scopes = nss
	}
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	var usage rightsizing.Usages
	if query != nil {
		usage, err = s.rightSizing.UsageFrom(r.Context(), scope, query, period)
	} else {
		usage, err = s.rightSizing.Usage(r.Context(), period)
	}
	out.Source = usage.Source
	if err != nil {
		out.Errors = append(out.Errors, "usage: "+err.Error())
	}
	if usage.Missing != "" {
		out.Errors = append(out.Errors, usage.Missing)
	}
	rows, truncated, errs, err := s.workloadRows(r.Context(), c, id, scopes, usage, headroom)
	if err != nil {
		s.kubeError(w, r, err)
		return
	}
	out.Rows, out.Truncated = append(out.Rows, rows...), truncated
	out.Errors = append(out.Errors, errs...)
	for _, row := range out.Rows {
		out.CoveredHours = max(out.CoveredHours, row.Usage.Hours)
	}
	writeJSON(w, http.StatusOK, out)
}

// checkResources validates the requests or limits of one change.
func checkResources(container, what string, m map[string]string) error {
	for k, v := range m {
		if k != "cpu" && k != "memory" {
			return badRequest("bad_request", "only cpu and memory can be set")
		}
		q, err := resource.ParseQuantity(v)
		if err != nil || len(v) > 32 || q.Sign() <= 0 {
			return badRequest("bad_request", fmt.Sprintf("%s: the %s %s is not a positive quantity", container, k, what))
		}
	}
	return nil
}

func (s *Server) rightSizeObject(w http.ResponseWriter, r *http.Request, c *kube.Client, t target) error {
	var body struct {
		Containers []kube.ResourceChange `json:"containers"`
	}
	if err := decodeBody(r, &body, false); err != nil {
		return err
	}
	if _, ok := rightsizing.KindOf(t.gvr); !ok {
		return badRequest("not_supported", "resources can be right-sized on deployments, statefulsets and daemonsets")
	}
	if n := len(body.Containers); n == 0 || n > maxImageChanges {
		return badRequest("bad_request", fmt.Sprintf("give 1 to %d containers", maxImageChanges))
	}
	seen := map[string]bool{}
	var notes []string
	for _, ch := range body.Containers {
		switch {
		case ch.Name == "" || !kube.ValidContainerName(ch.Name):
			return badRequest("bad_request", "invalid container name")
		case seen[ch.Name]:
			return badRequest("bad_request", "container "+ch.Name+" is named twice")
		case len(ch.Requests)+len(ch.Limits) == 0:
			return badRequest("bad_request", ch.Name+": nothing to change")
		}
		seen[ch.Name] = true
		if err := checkResources(ch.Name, "request", ch.Requests); err != nil {
			return err
		}
		if err := checkResources(ch.Name, "limit", ch.Limits); err != nil {
			return err
		}
		note := ch.Name
		for _, f := range []struct {
			label string
			m     map[string]string
		}{{"requests", ch.Requests}, {"limits", ch.Limits}} {
			for _, k := range []string{"cpu", "memory"} {
				if v, ok := f.m[k]; ok {
					note += "," + f.label + "." + k + "=" + v
				}
			}
		}
		notes = append(notes, note)
	}
	obj, err := c.GetObject(r.Context(), t.gvr, t.ns, t.name)
	if err != nil {
		return err
	}
	patch, err := kube.ResourcesPatch(obj, body.Containers)
	if err != nil {
		return badRequest("unknown_container", err.Error())
	}
	auditNote(r, "resources="+strings.Join(notes, ";"))
	ctx, cancel := s.mutationContext(r)
	defer cancel()
	if err := c.SetResources(ctx, t.gvr, t.ns, t.name, patch); err != nil {
		return explainWrite(err)
	}
	writeJSON(w, http.StatusOK, map[string]any{"containers": len(body.Containers)})
	return nil
}
