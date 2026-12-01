package ai

import (
	"slices"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// adminGroup is the group whose members may use raw PromQL (internal/protect
// has the same constant; it imports this package, so it cannot be shared).
const adminGroup = "k9w:admin"

// onHomeCluster reports whether id is on the cluster k9w runs in: the
// configured Prometheus describes that cluster only.
func onHomeCluster(id kube.Identity) bool { return id.Cluster == "" || id.Cluster == "default" }

// metricsFor returns the metrics source of one person for state st, or nil
// when the tool must not be offered: no Prometheus configured, the person is
// on a remote cluster, or the client cannot be built.
func (s *Service) metricsFor(st *state, id kube.Identity) *MetricsSource {
	pc := st.cfg.Prom()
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
		Admin:  id.Dev || slices.Contains(id.AccountGroups(), adminGroup),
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
