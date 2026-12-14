package ai

import (
	"net/url"
	"regexp"
	"strings"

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
	ms, _ := s.metricsForStatus(st, id)
	return ms
}

// metricsForStatus is metricsFor along with a single scrubbed note line when a
// metrics source IS configured for the cluster but cannot be built, so the
// model can tell the user instead of staying silent about metrics.
func (s *Service) metricsForStatus(st *state, id kube.Identity) (ms *MetricsSource, unavailable string) {
	pc := st.cfg.Prom()
	cluster := id.Cluster
	if cluster == "" {
		cluster = "default"
	}
	// A metrics source set for the cluster in the admin console wins over the
	// assistant's own Prometheus, and is the only one for a remote cluster.
	var ep *PromEndpoint
	var reason string
	if f := s.promStatusFor.Load(); f != nil {
		ep, reason = (*f)(cluster)
	} else if f := s.promFor.Load(); f != nil {
		ep = (*f)(cluster)
	}
	if ep != nil {
		raw := false
		if rf := s.promRawFor.Load(); rf != nil && (*rf)(cluster) {
			raw = true
		}
		return &MetricsSource{
			client: ep.c,
			Raw:    raw,
			Admin:  id.Dev || kube.IsSuperAdmin(id.AccountGroups()),
			Now:    s.now,
		}, ""
	}
	if pc != nil && onHomeCluster(id) {
		cl, err := s.promClientErr(st, pc)
		if cl != nil {
			return &MetricsSource{
				client: cl,
				Raw:    pc.AllowRawPromQL,
				Admin:  id.Dev || kube.IsSuperAdmin(id.AccountGroups()),
				Now:    s.now,
			}, ""
		}
		if err != nil {
			return nil, metricsUnavailableLine(scrubMetricsReason(err.Error(), st.promSecret.key))
		}
		return nil, metricsUnavailableLine("")
	}
	if reason != "" {
		return nil, metricsUnavailableLine(scrubMetricsReason(reason, ""))
	}
	return nil, ""
}

var reAnyURL = regexp.MustCompile(`(?i)\b[a-z][a-z0-9+.\-]*://[^\s"'` + "`" + `<>]+`)

// scrubMetricsReason removes credentials and URLs that may carry credentials or
// query parameters before a build error reaches the model.
func scrubMetricsReason(reason, secret string) string {
	if secret != "" {
		reason = strings.ReplaceAll(reason, secret, Redacted)
	}
	reason = reAnyURL.ReplaceAllStringFunc(reason, func(raw string) string {
		u, err := url.Parse(raw)
		if err != nil || u.User != nil || u.RawQuery != "" || strings.Contains(raw, "@") {
			return "[redacted URL]"
		}
		return raw
	})
	reason = Redact(reason)
	return clip(reason, 200)
}

func metricsUnavailableLine(reason string) string {
	if reason != "" {
		return "A metrics source is configured for this cluster, but query_metrics is currently unavailable (" + reason + "); if metrics history would help or the user asks about metrics, tell them it is configured but unavailable for that reason."
	}
	return "A metrics source is configured for this cluster, but query_metrics is currently unavailable; if metrics history would help or the user asks about metrics, tell them it is configured but unavailable."
}

// promClient builds, once per state, the client of the Prometheus of st.
func (s *Service) promClient(st *state, pc *PrometheusConfig) *promClient {
	cl, _ := s.promClientErr(st, pc)
	return cl
}

func (s *Service) promClientErr(st *state, pc *PrometheusConfig) (*promClient, error) {
	st.promMu.Lock()
	defer st.promMu.Unlock()
	if st.prom != nil {
		return st.prom, nil
	}
	cl, err := newPromClient(s.opt.Net, pc, st.promSecret.key, s.opt.PromHTTPClient)
	if err != nil {
		s.log.Warn("ai: the Prometheus client cannot be built; the metrics tool is off", "problem", err.Error())
		return nil, err
	}
	st.prom = cl
	return cl, nil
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
