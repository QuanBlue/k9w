package server

// GET /api/overview: the cluster overview, the page k9w opens on
// (internal/overview). It is read with the caller's own credentials, so the
// cluster's RBAC decides what it holds. An account whose roles are all
// namespace-scoped is read in its namespaces only, one by one: nothing of
// another namespace is counted or named, whatever the cluster would let it
// list. Reports are shared for overviewTTL between callers with the same
// identity, cluster and scope, so any number of tabs cost one set of reads
// per window. The health line is the header's diagnostic of the whole
// cluster (GET /api/diag), from the same shared cache; for a namespace-scoped
// account only its cluster-scoped part (nodes, API server) is read.

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/diag"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/overview"
)

// overviewTTL is how long a report is shared; the page asks every 10 s.
const overviewTTL = 8 * time.Second

// overviewNamespaces is the scope of id's overview: nil for the whole cluster,
// else the namespaces of its namespace-scoped roles that it may see (the rule
// of GET /api/namespaces).
func (s *Server) overviewNamespaces(r *http.Request, id kube.Identity) []string {
	sc := requestScope(r)
	if id.Dev || sc.grant.All {
		return nil
	}
	nss := s.visibleNamespaces(id, append([]string{}, sc.grant.Namespaces...))
	if nss == nil {
		nss = []string{}
	}
	return nss
}

func (s *Server) handleOverview(w http.ResponseWriter, r *http.Request, id kube.Identity) {
	c, ok := s.client(w, r, id)
	if !ok {
		return
	}
	hide := s.protect.HiddenNamespace(id)
	nss := s.overviewNamespaces(r, id)
	// The health of the cluster, read meanwhile; shared with the header's diagnostic for the
	// whole cluster. A namespace-scoped account gets the nodes and the API server only.
	health := make(chan *diag.Report, 1)
	go func() {
		var rep *diag.Report
		if nss == nil {
			rep, _ = s.diagReport(r.Context(), id, c, "", hide)
		} else {
			key := id.Key() + "\x00cluster-only"
			rep, _ = s.diag.Get(r.Context(), key, func(ctx context.Context) *diag.Report {
				return diag.Compute(ctx, c, diag.Options{ClusterOnly: true})
			})
		}
		health <- rep
	}()
	key := id.Key() + "\x00" + strconv.FormatBool(hide != nil) + "\x00" + strconv.FormatBool(nss != nil) + "\x00" + strings.Join(nss, ",")
	rep, err := s.overview.Get(r.Context(), key, func(ctx context.Context) *overview.Report {
		return overview.Compute(ctx, c, overview.Options{Namespaces: nss, Hide: hide})
	})
	if err != nil || rep == nil {
		writeError(w, http.StatusGatewayTimeout, "timeout", "the overview is not ready; try again")
		return
	}
	// The report is shared: the per-request parts go on a copy.
	out := *rep
	if rep.Cluster != nil {
		cl := *rep.Cluster
		if v, err := requestScope(r).factory.ServerVersion(r.Context()); err == nil {
			cl.Version = v
		}
		if d := <-health; d != nil {
			cl.Health = healthOf(d)
		}
		out.Cluster = &cl
	}
	writeJSON(w, http.StatusOK, &out)
}

// healthOf is the diagnostic in short: its severity and that of each part read.
func healthOf(d *diag.Report) *overview.Health {
	h := &overview.Health{Severity: d.Severity, Sections: map[string]string{}}
	for name, sec := range map[string]diag.Section{"nodes": d.Nodes, "pods": d.Pods, "api": d.APIServer, "events": d.Events} {
		switch sec.Status {
		case diag.StatusSkipped:
		case diag.StatusOK:
			h.Sections[name] = sec.Severity
		default:
			h.Sections[name] = sec.Status
		}
	}
	if d.Pods.Status == diag.StatusOK {
		h.Failing = d.Pods.Counts["failing"]
	}
	return h
}
