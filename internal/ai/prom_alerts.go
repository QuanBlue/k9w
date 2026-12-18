package ai

// The alerts of a Prometheus-compatible server (GET /api/v1/alerts), for the
// alerts pull (docs/decisions/0029-alertmanager.md, item 5). It goes through the
// same client as every other query: address policy, no redirects, TLS settings,
// body bound, service proxy of a remote cluster, scrubbed errors.

import (
	"context"
	"encoding/json"
	"regexp"
	"time"
)

// PromAlert is one alert of /api/v1/alerts.
type PromAlert struct {
	Labels      map[string]string
	Annotations map[string]string
	// State is "firing" or "pending" (and "inactive" in some servers).
	State    string
	ActiveAt time.Time
}

// vmalertAlertsPath is where VictoriaMetrics serves the alerts of vmalert when
// /api/v1/alerts itself is not proxied: under the same prefix as the query API.
const vmalertAlertsPath = "/vmalert/api/v1/alerts"

// alerts reads the alerts of the server. Prometheus answers /api/v1/alerts;
// VictoriaMetrics answers it too when started with -vmalert.proxyURL, and else
// serves vmalert under /vmalert/. An answer of 404 from the first path makes
// the second one be tried.
func (c *promClient) alerts(ctx context.Context) ([]PromAlert, *promError) {
	body, perr := c.do(ctx, "/api/v1/alerts", nil)
	if perr != nil && perr.Kind == "http" && perr.Msg == promNoEndpointMsg {
		body, perr = c.do(ctx, vmalertAlertsPath, nil)
	}
	if perr != nil {
		return nil, perr
	}
	data, perr := c.decode(body)
	if perr != nil {
		return nil, perr
	}
	var d struct {
		Alerts []struct {
			Labels      map[string]string `json:"labels"`
			Annotations map[string]string `json:"annotations"`
			State       string            `json:"state"`
			ActiveAt    time.Time         `json:"activeAt"`
		} `json:"alerts"`
	}
	if json.Unmarshal(data, &d) != nil {
		return nil, &promError{"protocol", "the answer is not a list of alerts; check the URL"}
	}
	match := compilePromFilter(c.filter)
	out := make([]PromAlert, 0, len(d.Alerts))
	for _, a := range d.Alerts {
		if !match(a.Labels) {
			continue
		}
		out = append(out, PromAlert{Labels: a.Labels, Annotations: a.Annotations, State: a.State, ActiveAt: a.ActiveAt})
	}
	return out, nil
}

// Alerts reads /api/v1/alerts of the server, keeping only the alerts whose
// labels the endpoint's label filter allows (the filter cannot be put into the
// request as it is into a query). Its errors are safe to show.
func (e *PromEndpoint) Alerts(ctx context.Context) ([]PromAlert, error) {
	a, perr := e.c.alerts(ctx)
	if perr != nil {
		return nil, perr
	}
	return a, nil
}

// compilePromFilter returns a function that reports whether labels satisfy
// every matcher. A missing label is the empty string; regular expressions are
// anchored, as in PromQL. A matcher that cannot be used matches nothing.
func compilePromFilter(ms []PromMatcher) func(labels map[string]string) bool {
	type cm struct {
		PromMatcher
		re *regexp.Regexp
	}
	cs := make([]cm, 0, len(ms))
	for _, m := range ms {
		c := cm{PromMatcher: m}
		if m.Op == "=~" || m.Op == "!~" {
			c.re, _ = regexp.Compile("^(?:" + m.Value + ")$")
		}
		cs = append(cs, c)
	}
	return func(labels map[string]string) bool {
		for _, m := range cs {
			v := labels[m.Label]
			switch m.Op {
			case "=":
				if v != m.Value {
					return false
				}
			case "!=":
				if v == m.Value {
					return false
				}
			case "=~", "!~":
				if m.re == nil || m.re.MatchString(v) != (m.Op == "=~") {
					return false
				}
			default:
				return false
			}
		}
		return true
	}
}
