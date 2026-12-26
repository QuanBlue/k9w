package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/secscan"
	"github.com/QuanBlue/k9w/internal/store"
)

// SecurityCheck is the cluster state used by the security check routes.
type SecurityCheck interface {
	Report(context.Context, string) (secscan.Report, error)
	Start(context.Context, string, secscan.Trigger) error
	SetAcceptance(context.Context, string, string, string, string, int) (secscan.Acceptance, error)
	Unaccept(context.Context, string, string) error
}

func (s *Server) securityCheckOnFor(ctx context.Context, cluster string, fresh bool) bool {
	return s.securityCheck != nil && s.securityCheckOn != nil && s.securityCheckOn(ctx, securityClusterID(cluster), fresh)
}

func securityClusterID(cluster string) string {
	if cluster == "" {
		return clusters.DefaultID
	}
	return cluster
}

func (s *Server) securityCheckRoutes(mux *http.ServeMux) {
	mux.Handle("GET /api/security", s.authed(s.securityCheckRoute(audit.SecurityRead, s.securityReport)))
	mux.Handle("POST /api/security/analysis", s.authedWithin(securityAnalysisTimeout, s.securityCheckRoute(audit.SecurityRead, s.securityReportAnalysis)))
	mux.Handle("POST /api/security/scan", s.authed(s.securityCheckRoute(audit.SecurityScan, s.securityScan)))
	mux.Handle("PUT /api/security/accepted/{id}", s.authed(s.securityCheckRoute(audit.SecurityAccept, s.securityAccept)))
	mux.Handle("DELETE /api/security/accepted/{id}", s.authed(s.securityCheckRoute(audit.SecurityUnaccept, s.securityAccept)))
}

func (s *Server) securityCheckRoute(action audit.Action, next apiHandler) apiHandler {
	return func(w http.ResponseWriter, r *http.Request, id kube.Identity) {
		cluster, err := clusterSelector(r)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		cluster = securityClusterID(cluster)
		ev := audit.Event{User: id.Username, Account: id.Username, SourceIP: s.sourceIP(r),
			Action: action, Resource: "security", Name: cluster, Cluster: cluster, Detail: clusterDetail("", cluster)}
		deny := func(status int, code, msg string) {
			ev.Outcome = audit.Denied
			s.record(ev)
			writeError(w, status, code, msg)
		}
		super := kube.IsSuperAdmin(id.AccountGroups())
		write := action != audit.SecurityRead
		if write && (!super || id.Dev) || !write && !s.canReadSecurity(id, cluster) {
			deny(http.StatusForbidden, "forbidden", "administrator access to this cluster is required")
			return
		}
		r, id, ok := s.scoped(w, r, id)
		if !ok {
			ev.Outcome = audit.Denied
			s.record(ev)
			return
		}
		if !super && !id.Dev && !requestScope(r).grant.ClusterAdmin {
			deny(http.StatusForbidden, "forbidden", "administrator access to this cluster is required")
			return
		}
		if !s.securityCheckOnFor(r.Context(), cluster, true) {
			deny(http.StatusNotFound, "feature_disabled", "the security check is off")
			return
		}
		if write {
			if _, ok := s.auth.StepUp(r); !ok {
				deny(http.StatusUnauthorized, "stepup_required", "verify your second factor to continue")
				return
			}
		}
		next(w, r, id)
	}
}

func (s *Server) canReadSecurity(id kube.Identity, cluster string) bool {
	return id.Dev || kube.IsSuperAdmin(id.AccountGroups()) ||
		slices.Contains(s.clusters.AdminOf(id.Username, id.AccountGroups()), cluster)
}

func (s *Server) securityAudit(r *http.Request, id kube.Identity, action audit.Action, outcome audit.Outcome, detail string) {
	cluster := securityClusterID(id.Cluster)
	s.record(audit.Event{User: id.Username, Account: id.Username, SourceIP: s.sourceIP(r), Action: action,
		Resource: "security", Name: cluster, Cluster: cluster, Outcome: outcome, Detail: clusterDetail(detail, cluster)})
}

func (s *Server) securityReport(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	v, err := s.visibleSecurityReport(r.Context(), id)
	if err != nil {
		s.securityAudit(r, id, audit.SecurityRead, audit.Failure, "")
		securityError(w, err)
		return
	}
	v.CanScan = !id.Dev && kube.IsSuperAdmin(id.AccountGroups())
	s.securityAudit(r, id, audit.SecurityRead, audit.Success, fmt.Sprintf("findings=%d resolved=%d gaps=%d", len(v.Findings), len(v.Resolved), len(v.Gaps)))
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) visibleSecurityReport(ctx context.Context, id kube.Identity) (secscan.Report, error) {
	v, err := s.securityCheck.Report(ctx, securityClusterID(id.Cluster))
	if err != nil {
		return secscan.Report{}, err
	}
	return filterSecurityReport(v, s.protect.HiddenIn(id)), nil
}

func (s *Server) securityScan(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	err := s.securityCheck.Start(r.Context(), securityClusterID(id.Cluster),
		secscan.Trigger{User: id.Username, Account: id.Username, SourceIP: s.clientIP(r)})
	if err != nil {
		outcome := audit.Failure
		if errors.Is(err, secscan.ErrRunning) || errors.Is(err, secscan.ErrRateLimited) {
			outcome = audit.Denied
		}
		s.securityAudit(r, id, audit.SecurityScan, outcome, "")
		securityError(w, err)
		return
	}
	writeJSON(w, http.StatusAccepted, map[string]string{"state": "running"})
}

func (s *Server) securityAccept(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	cluster, finding := securityClusterID(id.Cluster), r.PathValue("id")
	action := audit.SecurityAccept
	if r.Method == http.MethodDelete {
		action = audit.SecurityUnaccept
	}
	if !validHexID(finding) {
		s.securityAudit(r, id, action, audit.Denied, "")
		securityError(w, store.ErrNotFound)
		return
	}
	if r.Method == http.MethodDelete {
		if err := s.securityCheck.Unaccept(r.Context(), cluster, finding); err != nil {
			s.securityAudit(r, id, action, audit.Failure, "")
			securityError(w, err)
			return
		}
		s.securityAudit(r, id, action, audit.Success, "findings=1")
		w.WriteHeader(http.StatusNoContent)
		return
	}
	var req struct {
		Reason string `json:"reason"`
		Days   int    `json:"days"`
	}
	if mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		s.securityAudit(r, id, action, audit.Failure, "")
		writeError(w, http.StatusUnsupportedMediaType, "unsupported_media_type", "Content-Type must be application/json")
		return
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<10))
	dec.DisallowUnknownFields()
	err := dec.Decode(&req)
	if err == nil {
		if _, err = dec.Token(); errors.Is(err, io.EOF) {
			err = nil
		} else if err == nil {
			err = store.ErrCorrupt
		}
	}
	if err != nil {
		s.securityAudit(r, id, action, audit.Failure, "")
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeError(w, http.StatusRequestEntityTooLarge, "body_too_large", "request body too large")
		} else {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		}
		return
	}
	req.Reason = strings.TrimSpace(req.Reason)
	if len(req.Reason) == 0 || len(req.Reason) > secscan.MaxReasonLen || req.Days < 1 || req.Days > secscan.MaxAcceptDays {
		s.securityAudit(r, id, action, audit.Failure, "")
		writeError(w, http.StatusBadRequest, "bad_request", "give a reason of up to 500 bytes and days between 1 and 180")
		return
	}
	a, err := s.securityCheck.SetAcceptance(r.Context(), cluster, finding, id.Username, req.Reason, req.Days)
	if err != nil {
		s.securityAudit(r, id, action, audit.Failure, "")
		securityError(w, err)
		return
	}
	s.securityAudit(r, id, action, audit.Success, "findings=1")
	writeJSON(w, http.StatusOK, a)
}

func securityError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, secscan.ErrRunning):
		writeError(w, http.StatusConflict, "scan_running", "a security check is already running")
	case errors.Is(err, secscan.ErrRateLimited):
		w.Header().Set("Retry-After", "60")
		writeError(w, http.StatusTooManyRequests, "rate_limited", "wait one minute between manual security checks")
	case errors.Is(err, store.ErrNotFound):
		writeError(w, http.StatusNotFound, "not_found", "no such security finding")
	case errors.Is(err, store.ErrNewerSchema):
		writeError(w, http.StatusServiceUnavailable, "newer_state", "this security check report requires a newer version of k9w")
	default:
		writeError(w, http.StatusServiceUnavailable, "unavailable", "security check state is unavailable")
	}
}

func filterSecurityReport(v secscan.Report, hide func(string, string) bool) secscan.Report {
	if hide == nil {
		return v
	}
	hidden := func(r secscan.ObjectRef) bool {
		if r.Kind == "Namespace" {
			return hide(r.Name, "")
		}
		return hide(r.Namespace, r.Name)
	}
	filterRefs := func(refs []secscan.ObjectRef) []secscan.ObjectRef {
		return slices.DeleteFunc(slices.Clone(refs), hidden)
	}
	filterFindings := func(in []secscan.Finding) []secscan.Finding {
		out := make([]secscan.Finding, 0, len(in))
		for _, f := range in {
			if hidden(f.Object) {
				continue
			}
			// Evidence can include names of dependencies, including subjects
			// of the cluster-scoped RBAC objects in the finding.
			f.Evidence = nil
			// A super-admin's reason may mention other namespaces.
			if f.Accepted != nil {
				a := *f.Accepted
				a.Reason = ""
				f.Accepted = &a
			}
			f.Rotate = filterRefs(f.Rotate)
			if f.Endpoint != nil {
				e := *f.Endpoint
				e.Via = filterRefs(e.Via)
				if len(e.Via) != len(f.Endpoint.Via) {
					e.PublicPath, e.Path = "", ""
				}
				f.Endpoint = &e
			}
			if f.Image != nil {
				i := *f.Image
				i.UsedBy = filterRefs(i.UsedBy)
				f.Image = &i
			}
			out = append(out, f)
		}
		return out
	}
	v.Findings, v.Resolved = filterFindings(v.Findings), filterFindings(v.Resolved)
	gaps := make([]secscan.Gap, 0, len(v.Gaps))
	for _, g := range v.Gaps {
		if g.Object != nil && hidden(*g.Object) {
			continue
		}
		g.Count = 0
		gaps = append(gaps, g)
	}
	v.Gaps = gaps
	// The engine supplies aggregate check and truncation counts. There is no
	// namespace breakdown from which to compute a filtered version.
	v.Checked, v.Truncated = map[string]int{}, 0
	advice := make(map[string]secscan.Advice)
	for _, f := range v.Findings {
		if a, ok := v.Advice[f.Rule]; ok {
			advice[f.Rule] = a
		}
	}
	v.Advice = advice
	return v
}
