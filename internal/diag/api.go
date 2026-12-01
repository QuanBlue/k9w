package diag

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// parseHealth reads the text of /readyz?verbose: "[+]name ok" and
// "[-]name failed: reason withheld". It returns the names of the failed checks.
func parseHealth(body string) (failed []string, total int) {
	for _, l := range strings.Split(body, "\n") {
		l = strings.TrimSpace(l)
		switch {
		case strings.HasPrefix(l, "[+]"):
			total++
		case strings.HasPrefix(l, "[-]"):
			total++
			name := strings.TrimPrefix(l, "[-]")
			if i := strings.IndexAny(name, " :"); i > 0 {
				name = name[:i]
			}
			failed = append(failed, name)
		}
	}
	return failed, total
}

// checkAPI reads the API server's own health endpoints and whether
// metrics.k8s.io answers, as far as the user may read them.
func checkAPI(ctx context.Context, r Reader) (Section, error) {
	s := Section{Status: StatusOK, Severity: SevOK, Counts: map[string]int{"checks": 0, "failed": 0, "metrics": 0}}
	var fs []Finding

	// Component health: /readyz, else /livez.
	code, body, err := r.HealthText(ctx, "readyz")
	if err == nil && code == http.StatusNotFound {
		code, body, err = r.HealthText(ctx, "livez")
	}
	switch {
	case err != nil:
		if ctx.Err() != nil {
			return Section{}, ctx.Err()
		}
		fs = append(fs, Finding{Severity: SevCrit, Kind: "APIUnreachable", Message: "the API server did not answer its health check"})
	case code == http.StatusForbidden || code == http.StatusUnauthorized:
		s.Counts["healthNoAccess"] = 1
		fs = append(fs, Finding{Severity: SevInfo, Kind: "HealthNoAccess", Message: "component health: no access (your role may not read /readyz)"})
	case code == http.StatusOK || code == http.StatusInternalServerError || code == http.StatusServiceUnavailable:
		failed, total := parseHealth(body)
		s.Counts["checks"], s.Counts["failed"] = total, len(failed)
		for _, name := range failed {
			fs = append(fs, Finding{Severity: SevCrit, Kind: "ComponentFailed", Message: "API server check failed: " + capText(name)})
		}
		if code != http.StatusOK && len(failed) == 0 {
			fs = append(fs, Finding{Severity: SevCrit, Kind: "APINotReady", Message: fmt.Sprintf("the API server answers %d to its readiness check", code)})
		}
	default:
		fs = append(fs, Finding{Severity: SevWarn, Kind: "HealthUnexpected", Message: fmt.Sprintf("the health endpoint answered %d", code)})
	}

	// metrics-server (metrics.k8s.io): the CPU and MEM charts and the usage columns need it.
	switch merr := r.CanList(ctx, metricsGVR, ""); {
	case merr == nil:
		s.Counts["metrics"] = 1
	case isForbidden(merr):
		s.Counts["metrics"] = -1
		fs = append(fs, Finding{Severity: SevInfo, Kind: "MetricsNoAccess", Message: "metrics-server: no access (your role may not read node metrics)"})
	case ctx.Err() != nil:
		return Section{}, ctx.Err()
	default:
		fs = append(fs, Finding{Severity: SevInfo, Kind: "MetricsUnavailable", Message: "metrics-server (metrics.k8s.io) does not answer: CPU and MEM figures are n/a"})
	}
	for _, f := range fs {
		s.Severity = worse(s.Severity, f.Severity)
	}
	s.Findings = fs
	return s, nil
}

// latency adds the API server latency and error rate of k9w's own requests
// to the section: they are judged only from a few requests on.
func latency(st kube.ReqStats, s Section) (API, Section) {
	a := API{Requests: st.N, P50Ms: int(st.P50 / time.Millisecond), P95Ms: int(st.P95 / time.Millisecond)}
	if st.N > 0 {
		a.ErrorPct = st.Errors * 100 / st.N
	}
	if s.Status != StatusOK {
		return a, s
	}
	if s.Counts == nil {
		s.Counts = map[string]int{}
	}
	s.Counts["p95Ms"], s.Counts["errorPct"] = a.P95Ms, a.ErrorPct
	if st.N < minRequests {
		return a, s
	}
	add := func(sev, kind, msg string) {
		s.Findings = append([]Finding{{Severity: sev, Kind: kind, Message: msg}}, s.Findings...)
		s.Severity = worse(s.Severity, sev)
	}
	switch {
	case st.P95 >= LatencyCrit:
		add(SevCrit, "APILatency", fmt.Sprintf("API server latency is very high: p95 %dms, median %dms over %d requests", a.P95Ms, a.P50Ms, st.N))
	case st.P95 >= LatencyWarn:
		add(SevWarn, "APILatency", fmt.Sprintf("API server latency is high: p95 %dms, median %dms over %d requests", a.P95Ms, a.P50Ms, st.N))
	}
	switch {
	case a.ErrorPct >= ErrorPctCrit:
		add(SevCrit, "APIErrors", fmt.Sprintf("%d%% of the requests to the API server failed (%d of %d, 5xx or no answer)", a.ErrorPct, st.Errors, st.N))
	case a.ErrorPct >= ErrorPctWarn:
		add(SevWarn, "APIErrors", fmt.Sprintf("%d%% of the requests to the API server failed (%d of %d, 5xx or no answer)", a.ErrorPct, st.Errors, st.N))
	}
	return a, s
}
