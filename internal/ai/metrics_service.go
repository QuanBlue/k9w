package ai

import (
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// onHomeCluster reports whether id is on the cluster k9w runs in: the
// configured Prometheus describes that cluster only.
func onHomeCluster(id kube.Identity) bool { return id.Cluster == "" || id.Cluster == "default" }

// metricsFor returns the metrics source of one person for state st, or nil
// when the tool must not be offered: no Prometheus configured, the person is
// on a remote cluster, or the client cannot be built.
func (s *Service) metricsFor(st *state, id kube.Identity) *MetricsSource {
	pc := st.cfg.Prom()
	// A metrics source set for the cluster in the admin console wins over the
	// assistant's own Prometheus, and is the only one for a remote cluster.
	if f := s.promFor.Load(); f != nil {
		cluster := id.Cluster
		if cluster == "" {
			cluster = "default"
		}
		if ep := (*f)(cluster); ep != nil {
			raw := false
			if rf := s.promRawFor.Load(); rf != nil && (*rf)(cluster) {
				raw = true
			}
			return &MetricsSource{
				client: ep.c,
				Raw:    raw,
				Admin:  id.Dev || kube.IsSuperAdmin(id.AccountGroups()),
				Now:    s.now,
			}
		}
	}
	if pc == nil || !onHomeCluster(id) {
		return nil
	}
	cl := s.promClient(st, pc)
	if cl == nil {
		return nil
	}
	return &MetricsSource{
		client: cl,
		Raw:    pc.AllowRawPromQL,
		Admin:  id.Dev || kube.IsSuperAdmin(id.AccountGroups()),
		Now:    s.now,
	}
}

// promClient builds, once per state, the client of the Prometheus of st.
func (s *Service) promClient(st *state, pc *PrometheusConfig) *promClient {
	st.promMu.Lock()
	defer st.promMu.Unlock()
	if st.prom != nil {
		return st.prom
	}
	cl, err := newPromClient(s.opt.Net, pc, st.promSecret.key, s.opt.PromHTTPClient)
	if err != nil {
		s.log.Warn("ai: the Prometheus client cannot be built; the metrics tool is off", "problem", err.Error())
		return nil
	}
	st.prom = cl
	return cl
}

// auditRawMetrics writes the audit line of one raw PromQL attempt.
func (t *turn) auditRawMetrics(query string, refused bool) {
	o := audit.Success
	if refused {
		o = audit.Denied
	}
	t.s.record(audit.Event{
		Time: t.s.now(), User: t.id.Username, SourceIP: t.ip, Action: audit.AIMetricsRaw,
		Resource: "ai/metrics", Outcome: o, Detail: "via=ai promql=" + clip(query, 200),
	})
}
