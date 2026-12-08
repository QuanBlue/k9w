package server

// Right-sizing (docs/api.md): GET /api/rightsizing lists the containers of the
// workloads the caller can list, with their usage and suggested values; POST
// /api/rightsize/<target> applies values to a workload through the write gate.

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/rightsizing"
)

// maxWorkloads bounds the objects of one kind and scope in a report.
const maxWorkloads = 2000

var opRightSize = writeOp{action: audit.ObjectResources, verb: "rightsize", enabled: rightSizeEnabled, run: (*Server).rightSizeObject}

func rightSizeEnabled(f config.Features) bool { return !f.ReadOnly && f.RightSizing }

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
	if !s.cfg.Features.RightSizing || s.rightSizing == nil {
		writeError(w, http.StatusForbidden, "feature_disabled", "right-sizing is disabled on this server")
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
	source := s.rightSizing.Source()
	if err := rightsizing.CheckPeriod(period, source); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	out := rightSizingReport{Supported: true, MinHours: rightsizing.MinHours, Period: string(period), Rows: []rightsizing.Row{}}
	for _, p := range rightsizing.PeriodsFor(source) {
		out.Periods = append(out.Periods, string(p))
	}
	// Usage is collected on the cluster k9w runs in only.
	if id.Cluster != "" && id.Cluster != "default" {
		out.Supported, out.Message = false, "Right-sizing covers the cluster k9w runs in only."
		writeJSON(w, http.StatusOK, out)
		return
	}
	if ns != "" {
		if msg, denied := s.protect.Denied(id, ns); denied {
			s.auditProtected(id, s.clientIP(r), "apps/v1/deployments", ns, "")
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
	usage, err := s.rightSizing.Usage(r.Context(), period)
	out.Source = usage.Source
	if err != nil {
		out.Errors = append(out.Errors, "usage: "+err.Error())
	}
	for _, kind := range rightsizing.Kinds {
		hide := s.protect.Hidden(id, kind.GVR)
		var failed error
		for _, scope := range scopes {
			n := 0
			err := c.EachObject(r.Context(), kind.GVR, scope, kube.Selectors{}, maxWorkloads+1, func(obj kube.Object) {
				if n++; n > maxWorkloads {
					out.Truncated = true
					return
				}
				meta, _ := obj["metadata"].(map[string]any)
				ons, _ := meta["namespace"].(string)
				name, _ := meta["name"].(string)
				if hide != nil && hide(ons, name) {
					return
				}
				out.Rows = append(out.Rows, rightsizing.Rows(kind.Name, obj, usage)...)
			})
			if err != nil {
				failed = err
			}
		}
		if failed != nil {
			if _, status := kube.AsStatus(failed); !status {
				s.kubeError(w, r, failed)
				return
			}
			out.Errors = append(out.Errors, kind.GVR.Resource+": "+clientMessage(failed))
		}
	}
	for _, row := range out.Rows {
		out.CoveredHours = max(out.CoveredHours, row.Usage.Hours)
	}
	slices.SortStableFunc(out.Rows, func(a, b rightsizing.Row) int {
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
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
	if errors.Is(err, kube.ErrUnknownContainer) {
		return badRequest("unknown_container", err.Error())
	}
	if err != nil {
		return err
	}
	auditNote(r, "resources="+strings.Join(notes, ";"))
	ctx, cancel := mutationContext(r)
	defer cancel()
	if err := c.SetResources(ctx, t.gvr, t.ns, t.name, patch); err != nil {
		return explainWrite(err)
	}
	writeJSON(w, http.StatusOK, map[string]any{"containers": len(body.Containers)})
	return nil
}
