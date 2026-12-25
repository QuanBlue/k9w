package ai

// query_metrics: the model reads metrics history from the Prometheus an admin
// configured.
//
// PromQL does not know Kubernetes RBAC: a server that holds the metrics of
// every namespace answers anything. So the server, not the model, decides what
// is asked. By default the model picks a fixed template and fills in a few
// names; k9w validates each name against Kubernetes naming rules, escapes it,
// and builds the PromQL itself. Before every call it asks the Kubernetes API
// server, as the person, whether they may list the pods (or nodes) the
// template is about; that answer includes the protected-namespace rule. Raw
// PromQL exists only when an admin switched it on, only for k9w:super-admin, and is
// audited.

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Name of the tool and the template that stands for a raw PromQL query.
const (
	ToolQueryMetrics = "query_metrics"
	metricsRaw       = "raw"
)

// Bounds of a metrics result.
const (
	maxMetricSeries   = 10
	maxMetricQueries  = 3
	maxPromQLLen      = 2000
	maxLabelsShown    = 6
	maxLabelValueLen  = 80
	metricsRangeCount = 60 // points a query asks for
)

// metricRanges are the ranges the model may ask for.
var metricRanges = []struct {
	name string
	d    time.Duration
}{
	{"5m", 5 * time.Minute}, {"15m", 15 * time.Minute}, {"1h", time.Hour},
	{"6h", 6 * time.Hour}, {"24h", 24 * time.Hour}, {"7d", 7 * 24 * time.Hour},
}

// DefaultMetricsRange is the range used when none is given.
const DefaultMetricsRange = "1h"

func metricRange(name string) (time.Duration, bool) {
	if name == "" {
		name = DefaultMetricsRange
	}
	for _, r := range metricRanges {
		if r.name == name {
			return r.d, true
		}
	}
	return 0, false
}

// metricsStep is the query step of a range: about metricsRangeCount points,
// never finer than 15 s.
func metricsStep(d time.Duration) time.Duration {
	s := (d / metricsRangeCount).Round(time.Second)
	return max(s, 15*time.Second)
}

// ---- validation and escaping ----

var (
	reMetricName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*)$`) // a prefix may end in '-' or '.'
)

// validNamePart reports whether s is usable as a Kubernetes name or name
// prefix inside a selector: lower case letters, digits, '-' and '.', at most max
// characters.
func validNamePart(s string, max int) bool {
	return len(s) > 0 && len(s) <= max && reMetricName.MatchString(s)
}

// promQuote makes s a PromQL string literal (double quoted).
func promQuote(s string) string {
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < ' ' || r == 0x7f {
				fmt.Fprintf(&b, `\x%02x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

// promRegexPrefix is the regex matcher value "prefix.*" as a PromQL string
// literal: the prefix is escaped as a regular expression first.
func promRegexPrefix(prefix string) string { return promQuote(regexp.QuoteMeta(prefix) + ".*") }

// ---- templates ----

// metricScope says which Kubernetes permission a template needs.
type metricScope int

const (
	scopePods metricScope = iota
	scopePVC
	scopeNodes
)

// metricParams are the validated inputs of a template.
type metricParams struct {
	ns, pod, container, node string
	// win is the rate window as a PromQL duration, such as "120s".
	win string
}

// metricQuery is one PromQL expression of a template.
type metricQuery struct {
	// label says what it measures ("cpu", "rx"); it names the group in the result.
	label string
	expr  string
	unit  string
	// by are the labels that tell the series apart; only these are shown.
	by []string
}

type metricTemplate struct {
	name  string
	desc  string
	scope metricScope
	build func(p metricParams) []metricQuery
}

// Units of a result.
const (
	unitCores    = "cores"
	unitBytes    = "bytes"
	unitBytesPS  = "bytes/s"
	unitRatio    = "ratio"
	unitCount    = "count"
	unitSeconds  = "seconds"
	unitReqPS    = "req/s"
	unitFraction = "fraction"
	// of query_external, whose metrics k9w does not know
	unitValue     = "value"
	unitPerSecond = "per second"
)

// podSel is the selector of cAdvisor-style series of the pods of a namespace:
// namespace, optional pod name prefix and container, and without the pause
// container and the pod-level series (container="").
func podSel(p metricParams, withContainer bool) string {
	parts := []string{"namespace=" + promQuote(p.ns)}
	if p.pod != "" {
		parts = append(parts, "pod=~"+promRegexPrefix(p.pod))
	}
	if withContainer {
		if p.container != "" {
			parts = append(parts, "container="+promQuote(p.container))
		} else {
			parts = append(parts, `container!=""`, `container!="POD"`)
		}
	}
	return "{" + strings.Join(parts, ",") + "}"
}

// nodeSel selects the series of node-exporter by instance; a node name is a
// prefix of the instance label ("node-1" or "node-1:9100").
func nodeSel(p metricParams, extra ...string) string {
	var parts []string
	if p.node != "" {
		parts = append(parts, "instance=~"+promRegexPrefix(p.node))
	}
	parts = append(parts, extra...)
	return "{" + strings.Join(parts, ",") + "}"
}

// byNode makes a node query answer with the name of the node, from
// node_uname_info, and accept it as the filter: the instance label is an address
// in many installations. Without node_uname_info the instance stands alone.
// expr gives the query for a selector of series.
func byNode(p metricParams, expr func(p metricParams) string) string {
	uname := "node_uname_info"
	if p.node != "" {
		uname += "{nodename=~" + promRegexPrefix(p.node) + "}"
	}
	all := p
	all.node = ""
	return fmt.Sprintf("((%s) * on (instance) group_left (nodename) max by (instance, nodename) (%s)) or on (instance) (%s)", expr(all), uname, expr(p))
}

var nodeLabels = []string{"nodename", "instance"}

func byLabels(p metricParams, withContainer bool) (clause string, labels []string) {
	labels = []string{"pod"}
	if withContainer && p.container != "" {
		labels = append(labels, "container")
	}
	return "by (" + strings.Join(labels, ", ") + ")", labels
}

var metricTemplates = []metricTemplate{
	{"pod_cpu", "CPU used by each pod, in cores (rate of container_cpu_usage_seconds_total)", scopePods, func(p metricParams) []metricQuery {
		by, l := byLabels(p, true)
		return []metricQuery{{"cpu", fmt.Sprintf("sum %s (rate(container_cpu_usage_seconds_total%s[%s]))", by, podSel(p, true), p.win), unitCores, l}}
	}},
	{"pod_memory", "Working-set memory of each pod, in bytes (container_memory_working_set_bytes)", scopePods, func(p metricParams) []metricQuery {
		by, l := byLabels(p, true)
		return []metricQuery{{"memory", fmt.Sprintf("sum %s (container_memory_working_set_bytes%s)", by, podSel(p, true)), unitBytes, l}}
	}},
	{"pod_restarts", "Container restart count of each pod (kube_pod_container_status_restarts_total, kube-state-metrics)", scopePods, func(p metricParams) []metricQuery {
		by, l := byLabels(p, true)
		return []metricQuery{{"restarts", fmt.Sprintf("sum %s (kube_pod_container_status_restarts_total%s)", by, podSel(p, true)), unitCount, l}}
	}},
	{"container_cpu_throttling", "Share of CPU periods in which a container was throttled by its CPU limit (container_cpu_cfs_throttled_periods_total)", scopePods, func(p metricParams) []metricQuery {
		sel := podSel(p, true)
		return []metricQuery{{"throttled", fmt.Sprintf(
			"sum by (pod, container) (rate(container_cpu_cfs_throttled_periods_total%s[%s])) / sum by (pod, container) (rate(container_cpu_cfs_periods_total%s[%s]))",
			sel, p.win, sel, p.win), unitFraction, []string{"pod", "container"}}}
	}},
	{"pod_network_rx_tx", "Network bytes per second received and transmitted by each pod (container_network_*_bytes_total)", scopePods, func(p metricParams) []metricQuery {
		sel := podSel(p, false)
		return []metricQuery{
			{"rx", fmt.Sprintf("sum by (pod) (rate(container_network_receive_bytes_total%s[%s]))", sel, p.win), unitBytesPS, []string{"pod"}},
			{"tx", fmt.Sprintf("sum by (pod) (rate(container_network_transmit_bytes_total%s[%s]))", sel, p.win), unitBytesPS, []string{"pod"}},
		}
	}},
	{"pod_oom_kills", "Out-of-memory kills: containers whose last termination was OOMKilled (kube-state-metrics) and OOM events (cAdvisor container_oom_events_total)", scopePods, func(p metricParams) []metricQuery {
		return []metricQuery{
			{"last_terminated_oomkilled", fmt.Sprintf(`sum by (pod, container) (kube_pod_container_status_last_terminated_reason%s)`, strings.TrimSuffix(podSel(p, true), "}")+`,reason="OOMKilled"}`), unitCount, []string{"pod", "container"}},
			{"oom_events", fmt.Sprintf("sum by (pod, container) (container_oom_events_total%s)", podSel(p, true)), unitCount, []string{"pod", "container"}},
		}
	}},
	{"namespace_cpu", "CPU used by the whole namespace, in cores", scopePods, func(p metricParams) []metricQuery {
		sel := podSel(metricParams{ns: p.ns}, true)
		return []metricQuery{{"cpu", fmt.Sprintf("sum (rate(container_cpu_usage_seconds_total%s[%s]))", sel, p.win), unitCores, nil}}
	}},
	{"namespace_memory", "Working-set memory of the whole namespace, in bytes", scopePods, func(p metricParams) []metricQuery {
		sel := podSel(metricParams{ns: p.ns}, true)
		return []metricQuery{{"memory", fmt.Sprintf("sum (container_memory_working_set_bytes%s)", sel), unitBytes, nil}}
	}},
	{"pvc_usage", "Used share of each PersistentVolumeClaim (kubelet_volume_stats_used_bytes / kubelet_volume_stats_capacity_bytes); pod filters by claim name prefix", scopePVC, func(p metricParams) []metricQuery {
		sel := "{namespace=" + promQuote(p.ns)
		if p.pod != "" {
			sel += ",persistentvolumeclaim=~" + promRegexPrefix(p.pod)
		}
		sel += "}"
		return []metricQuery{
			{"used_share", fmt.Sprintf("max by (persistentvolumeclaim) (kubelet_volume_stats_used_bytes%s / kubelet_volume_stats_capacity_bytes%s)", sel, sel), unitFraction, []string{"persistentvolumeclaim"}},
			{"used", fmt.Sprintf("max by (persistentvolumeclaim) (kubelet_volume_stats_used_bytes%s)", sel), unitBytes, []string{"persistentvolumeclaim"}},
		}
	}},
	{"node_cpu", "CPU busy share of each node (1 - idle, node-exporter node_cpu_seconds_total)", scopeNodes, func(p metricParams) []metricQuery {
		return []metricQuery{{"cpu_busy", byNode(p, func(p metricParams) string {
			return fmt.Sprintf(`1 - avg by (instance) (rate(node_cpu_seconds_total%s[%s]))`, nodeSel(p, `mode="idle"`), p.win)
		}), unitFraction, nodeLabels}}
	}},
	{"node_memory", "Used share of each node's memory (1 - MemAvailable / MemTotal, node-exporter)", scopeNodes, func(p metricParams) []metricQuery {
		return []metricQuery{{"memory_used", byNode(p, func(p metricParams) string {
			return fmt.Sprintf("1 - max by (instance) (node_memory_MemAvailable_bytes%s / node_memory_MemTotal_bytes%s)", nodeSel(p), nodeSel(p))
		}), unitFraction, nodeLabels}}
	}},
	{"node_disk", "Used share and free bytes of each node's root filesystem (node-exporter node_filesystem_*)", scopeNodes, func(p metricParams) []metricQuery {
		sel := func(p metricParams) string {
			return nodeSel(p, `mountpoint="/"`, `fstype!~"tmpfs|overlay|squashfs|rootfs"`)
		}
		return []metricQuery{
			{"disk_used", byNode(p, func(p metricParams) string {
				return fmt.Sprintf("1 - min by (instance) (node_filesystem_avail_bytes%s / node_filesystem_size_bytes%s)", sel(p), sel(p))
			}), unitFraction, nodeLabels},
			{"disk_free", byNode(p, func(p metricParams) string {
				return fmt.Sprintf("min by (instance) (node_filesystem_avail_bytes%s)", sel(p))
			}), unitBytes, nodeLabels},
		}
	}},
	{"http_request_rate", "HTTP requests per second of the pods, if they expose http_requests_total with namespace and pod labels", scopePods, func(p metricParams) []metricQuery {
		return []metricQuery{{"requests", fmt.Sprintf("sum by (pod) (rate(http_requests_total%s[%s]))", podSel(p, false), p.win), unitReqPS, []string{"pod"}}}
	}},
	{"http_error_rate", "Share of HTTP responses with status 5xx, if the pods expose http_requests_total with a code label", scopePods, func(p metricParams) []metricQuery {
		sel := podSel(p, false)
		errSel := strings.TrimSuffix(sel, "}") + `,code=~"5.."}`
		return []metricQuery{{"errors", fmt.Sprintf("sum by (pod) (rate(http_requests_total%s[%s])) / sum by (pod) (rate(http_requests_total%s[%s]))", errSel, p.win, sel, p.win), unitFraction, []string{"pod"}}}
	}},
	{"http_latency_p95", "95th percentile HTTP request latency in seconds, if the pods expose http_request_duration_seconds_bucket", scopePods, func(p metricParams) []metricQuery {
		return []metricQuery{{"p95", fmt.Sprintf("histogram_quantile(0.95, sum by (pod, le) (rate(http_request_duration_seconds_bucket%s[%s])))", podSel(p, false), p.win), unitSeconds, []string{"pod"}}}
	}},
}

func findMetricTemplate(name string) *metricTemplate {
	for i := range metricTemplates {
		if metricTemplates[i].name == name {
			return &metricTemplates[i]
		}
	}
	return nil
}

// MetricTemplateNames lists the templates in the order the tool offers them.
func MetricTemplateNames() []string {
	out := make([]string, len(metricTemplates))
	for i, t := range metricTemplates {
		out[i] = t.name
	}
	return out
}

// ---- tool definition ----

func metricsToolDef(raw bool) ToolDef {
	names := MetricTemplateNames()
	var desc strings.Builder
	desc.WriteString("Read metrics history (trends over the last minutes to days) from the Prometheus the administrators connected: CPU, memory, restarts, throttling, OOM kills, network, disk, latency. Use it for \"why slow\", \"when did it start\", restarts, OOM and capacity questions; a point-in-time reading is what usage gives. Data exists only if the exporters (cAdvisor, kube-state-metrics, node-exporter) are scraped; an empty answer means no data, not a healthy system. You pick a template; the server builds the query and only answers for namespaces and nodes the person may list. Templates:")
	for _, t := range metricTemplates {
		desc.WriteString("\n- " + t.name + ": " + t.desc)
	}
	rangeEnum := make([]string, len(metricRanges))
	for i, r := range metricRanges {
		rangeEnum[i] = strconv.Quote(r.name)
	}
	enum := make([]string, 0, len(names)+1)
	for _, n := range names {
		enum = append(enum, strconv.Quote(n))
	}
	props := []prop{
		{"template", `"type":"string","enum":[` + strings.Join(enum, ",") + `]`, "Which metric to read."},
		{"namespace", tStr, `Namespace, required for every template except node_*; "" for node_*.`},
		{"pod", tStr, `Pod name or workload name prefix ("web" matches web-5d9f-x1); PVC name prefix for pvc_usage; "" for all.`},
		{"container", tStr, `Container name; "" for all containers.`},
		{"node", tStr, `Node name (or instance address) prefix for node_* templates; "" for all nodes.`},
		{"range", `"type":"string","enum":[` + strings.Join(rangeEnum, ",") + `]`, "How far back to look; 1h is a good start."},
	}
	if raw {
		props[0].typ = `"type":"string","enum":[` + strings.Join(append(enum, strconv.Quote(metricsRaw)), ",") + `]`
		props = append(props, prop{"promql", tStr, `Only with template "raw", and only when the person is an administrator: a PromQL expression (at most 2000 characters). "" for every other template.`})
		desc.WriteString("\n- raw: your own PromQL (administrators only; the query is audited and Kubernetes permissions do not apply to it)")
	}
	return ToolDef{ToolQueryMetrics, desc.String(), objSchema(props...)}
}

// ---- the toolbox side ----

// MetricsSource is what a Toolbox needs to answer query_metrics for one person.
type MetricsSource struct {
	client *promClient
	// Raw is true when the configuration allows raw PromQL.
	Raw bool
	// Admin is true when the person is a member of k9w:super-admin (or the dev
	// identity): the only ones who may use raw PromQL.
	Admin bool
	// OnRaw (may be nil) is told about every raw PromQL attempt: the query
	// (cut), and whether it was refused.
	OnRaw func(query string, refused bool)
	Now   func() time.Time
	// NodesWithoutRBAC answers node templates without asking the API server:
	// the chat of a team, whose admin gave it every namespace. They are shares
	// of CPU, memory and disk, not objects.
	NodesWithoutRBAC bool
}

// EnableMetrics lets Run answer query_metrics through m. Without it the tool is
// refused.
func (t *Toolbox) EnableMetrics(m *MetricsSource) { t.metrics = m }

func (a args) metricParams() metricParams {
	return metricParams{ns: a.Namespace, pod: a.Pod, container: a.Container, node: a.Node}
}

func metricsTarget(a args) string {
	rng := a.Range
	if rng == "" {
		rng = DefaultMetricsRange
	}
	t := findMetricTemplate(a.Template)
	switch {
	case a.Template == metricsRaw:
		return "metrics raw promql " + rng
	case t == nil:
		return "metrics " + truncRunes(a.Template, 30)
	case t.scope == scopeNodes:
		s := "metrics " + t.name + " on nodes"
		if a.Node != "" {
			s += "/" + truncRunes(a.Node, 40)
		}
		return s + " " + rng
	}
	s := "metrics " + t.name + " in " + truncRunes(a.Namespace, 63)
	if a.Pod != "" {
		s += "/" + truncRunes(a.Pod, 40)
	}
	if a.Container != "" {
		s += "/" + truncRunes(a.Container, 40)
	}
	return s + " " + rng
}

func (t *Toolbox) queryMetrics(ctx context.Context, a args) outcome {
	m := t.metrics
	if m == nil || m.client == nil {
		return fail("disabled", "metrics are not configured on this server: there is no Prometheus to ask")
	}
	rng, okr := metricRange(a.Range)
	if !okr {
		return bad("range", "must be one of 5m, 15m, 1h, 6h, 24h, 7d")
	}
	now := time.Now
	if m.Now != nil {
		now = m.Now
	}
	end := now()
	step := metricsStep(rng)
	var queries []metricQuery
	var tpl *metricTemplate

	if a.Template == metricsRaw {
		if !m.Raw {
			return fail("disabled", "raw PromQL is not enabled on this server; use a template")
		}
		q := strings.TrimSpace(a.PromQL)
		if q == "" || len(q) > maxPromQLLen || !printableQuery(q) {
			return bad("promql", "must be 1 to 2000 characters of printable text")
		}
		if !m.Admin {
			if m.OnRaw != nil {
				m.OnRaw(q, true)
			}
			return fail("forbidden", "raw PromQL is only for members of k9w:super-admin; use a template")
		}
		if m.OnRaw != nil {
			m.OnRaw(q, false)
		}
		queries = []metricQuery{{"result", q, "", nil}}
	} else {
		if tpl = findMetricTemplate(a.Template); tpl == nil {
			return bad("template", "is not one of "+strings.Join(MetricTemplateNames(), ", "))
		}
		if a.PromQL != "" {
			return bad("promql", `must be "" unless the template is "raw"`)
		}
		p := a.metricParams()
		if bo := t.checkMetricParams(tpl, p); bo != nil {
			return *bo
		}
		if bo := t.authorizeMetrics(ctx, tpl, p); bo != nil {
			return *bo
		}
		win := max(2*step, 2*time.Minute)
		p.win = strconv.Itoa(int(win/time.Second)) + "s"
		queries = tpl.build(p)
	}
	if len(queries) > maxMetricQueries {
		queries = queries[:maxMetricQueries]
	}

	start := end.Add(-rng)
	var b strings.Builder
	total := 0
	for _, q := range queries {
		series, perr := m.client.QueryRange(ctx, q.expr, start, end, step)
		if perr != nil {
			if perr.Kind == "cancelled" {
				return fail("cancelled", "cancelled")
			}
			return fail("metrics "+perr.Kind, "the metrics query failed: "+perr.Msg)
		}
		series = t.filterMetricSeries(a.Namespace, series)
		total += len(series)
		b.WriteString(summarizeMetric(q, series))
	}
	head := fmt.Sprintf("Metrics from Prometheus, window %s to %s UTC (last %s, step %s).\n",
		start.UTC().Format("2006-01-02 15:04"), end.UTC().Format("2006-01-02 15:04"), orDefault(a.Range, DefaultMetricsRange), step)
	if tpl != nil {
		head += "Template " + tpl.name + ": " + tpl.desc + ".\n"
	} else {
		head += "Raw PromQL.\n"
	}
	if total == 0 {
		return ok(head+b.String()+"No series matched. That means no data (the exporter may not be scraped, the labels may differ, or the object did not exist in this window), not that the value is zero.\n", "no data")
	}
	return ok(t.maybeRedact(head+b.String()), fmt.Sprintf("%d series", total))
}

func orDefault(s, d string) string {
	if s == "" {
		return d
	}
	return s
}

// printableQuery reports whether q has no control characters other than
// newline and tab.
func printableQuery(q string) bool {
	for _, r := range q {
		if r == '\n' || r == '\t' {
			continue
		}
		if r < ' ' || r == 0x7f {
			return false
		}
	}
	return true
}

// checkMetricParams validates the names of a template call before anything is
// asked of the cluster or of Prometheus.
func (t *Toolbox) checkMetricParams(tpl *metricTemplate, p metricParams) *outcome {
	if tpl.scope == scopeNodes {
		if p.ns != "" {
			o := bad("namespace", `must be "" for node_* templates`)
			return &o
		}
		if p.pod != "" || p.container != "" {
			o := bad("pod", `and container must be "" for node_* templates`)
			return &o
		}
		if p.node != "" && !validNamePart(p.node, 253) {
			o := bad("node", "is not a valid node name or prefix")
			return &o
		}
		return nil
	}
	if p.node != "" {
		o := bad("node", `must be "" unless the template is node_*`)
		return &o
	}
	if p.ns == "" {
		o := bad("namespace", "is required for this template")
		return &o
	}
	if !kube.ValidNamespace(p.ns) || !validNamePart(p.ns, 63) {
		o := bad("namespace", "is not a valid namespace name")
		return &o
	}
	if p.pod != "" && !validNamePart(p.pod, 253) {
		o := bad("pod", "is not a valid pod name or prefix")
		return &o
	}
	if p.container != "" && !validNamePart(p.container, 63) {
		o := bad("container", "is not a valid container name")
		return &o
	}
	if tpl.scope == scopePVC && p.container != "" {
		o := bad("container", `must be "" for pvc_usage`)
		return &o
	}
	return nil
}

var (
	podsGVR  = kube.GVR{Version: "v1", Resource: "pods"}
	pvcsGVR  = kube.GVR{Version: "v1", Resource: "persistentvolumeclaims"}
	nodesGVR = kube.GVR{Version: "v1", Resource: "nodes"}
)

// authorizeMetrics asks the API server, as the person, whether they may list
// what the template is about. Prometheus is never asked before this passes.
func (t *Toolbox) authorizeMetrics(ctx context.Context, tpl *metricTemplate, p metricParams) *outcome {
	gvr, ns := podsGVR, p.ns
	switch tpl.scope {
	case scopePVC:
		gvr = pvcsGVR
	case scopeNodes:
		gvr, ns = nodesGVR, ""
	}
	if tpl.scope == scopeNodes && t.metrics != nil && t.metrics.NodesWithoutRBAC {
		return nil
	}
	if err := t.r.CanList(ctx, gvr, ns); err != nil {
		o := kerr(err, "list", gvr.Resource, scopeOf(ns, ns != ""))
		if o.note == "forbidden" {
			o.text += "; metrics for it are refused too (Prometheus does not know Kubernetes permissions, so k9w checks them first)"
		}
		return &o
	}
	return nil
}

type objectHider interface {
	HidesObject(kind, ns, name string) bool
}

// filterMetricSeries drops result series whose pod or persistentvolumeclaim
// label names an object hidden by the reader (such as k9w's own pods or PVCs
// in a shared release namespace).
func (t *Toolbox) filterMetricSeries(ns string, series []promSeries) []promSeries {
	h, ok := t.r.(objectHider)
	if !ok || len(series) == 0 {
		return series
	}
	out := make([]promSeries, 0, len(series))
	for _, s := range series {
		sns := s.Labels["namespace"]
		if sns == "" {
			sns = ns
		}
		if pod := s.Labels["pod"]; pod != "" && h.HidesObject("pods", sns, pod) {
			continue
		}
		if pvc := s.Labels["persistentvolumeclaim"]; pvc != "" && h.HidesObject("persistentvolumeclaims", sns, pvc) {
			continue
		}
		out = append(out, s)
	}
	return out
}

// ---- summary ----

type seriesStat struct {
	labels              string
	min, avg, max, last float64
	first               float64
	trend               string
	n                   int
	peakAt              int64
	lastT               int64
	delta               float64
	sortKey             float64
	hasData             bool
	values              []float64
}

func statOf(s promSeries, show []string) seriesStat {
	st := seriesStat{labels: labelText(s.Labels, show)}
	if len(s.Points) == 0 {
		return st
	}
	st.hasData = true
	st.n = len(s.Points)
	st.min, st.max = math.Inf(1), math.Inf(-1)
	sum := 0.0
	for _, p := range s.Points {
		if p.V < st.min {
			st.min = p.V
		}
		if p.V > st.max {
			st.max, st.peakAt = p.V, p.T
		}
		sum += p.V
		st.values = append(st.values, p.V)
	}
	st.avg = sum / float64(st.n)
	st.first, st.last = s.Points[0].V, s.Points[st.n-1].V
	st.lastT = s.Points[st.n-1].T
	st.delta = st.last - st.first
	st.trend = trendOf(st.values)
	st.sortKey = st.max
	return st
}

// trendOf compares the mean of the first third with that of the last third:
// within 10% of the overall mean (or of the spread) is flat.
func trendOf(v []float64) string {
	if len(v) < 3 {
		return "flat"
	}
	k := max(len(v)/3, 1)
	mean := func(x []float64) float64 {
		s := 0.0
		for _, f := range x {
			s += f
		}
		return s / float64(len(x))
	}
	a, b := mean(v[:k]), mean(v[len(v)-k:])
	lo, hi := slices.Min(v), slices.Max(v)
	scale := math.Max(math.Abs(mean(v)), (hi-lo)/2)
	if scale == 0 || math.Abs(b-a) <= 0.10*scale {
		return "flat"
	}
	if b > a {
		return "rising"
	}
	return "falling"
}

// labelText shows only the labels in show (all but __name__, at most
// maxLabelsShown, when show is nil).
func labelText(l map[string]string, show []string) string {
	keys := show
	if keys == nil {
		for k := range l {
			if k != "__name__" {
				keys = append(keys, k)
			}
		}
		sort.Strings(keys)
		if len(keys) > maxLabelsShown {
			keys = keys[:maxLabelsShown]
		}
	}
	var parts []string
	for _, k := range keys {
		if v, ok := l[k]; ok {
			parts = append(parts, k+"="+clip(v, maxLabelValueLen))
		}
	}
	return strings.Join(parts, " ")
}

func summarizeMetric(q metricQuery, series []promSeries) string {
	var b strings.Builder
	if q.unit != "" {
		fmt.Fprintf(&b, "\n[%s, unit %s]\n", q.label, q.unit)
	} else {
		fmt.Fprintf(&b, "\n[%s]\n", q.label)
	}
	stats := make([]seriesStat, 0, len(series))
	for _, s := range series {
		if st := statOf(s, q.by); st.hasData {
			stats = append(stats, st)
		}
	}
	if len(stats) == 0 {
		b.WriteString("no series with data\n")
		return b.String()
	}
	sort.SliceStable(stats, func(i, j int) bool {
		if stats[i].sortKey != stats[j].sortKey {
			return stats[i].sortKey > stats[j].sortKey
		}
		return stats[i].labels < stats[j].labels
	})
	if len(stats) > maxMetricSeries {
		fmt.Fprintf(&b, "%d series; showing the %d with the highest maximum\n", len(stats), maxMetricSeries)
		stats = stats[:maxMetricSeries]
	}
	for _, st := range stats {
		name := st.labels
		if name == "" {
			name = "(total)"
		}
		fmt.Fprintf(&b, "%s: min %s avg %s max %s last %s, %s", name,
			fmtMetric(st.min, q.unit), fmtMetric(st.avg, q.unit), fmtMetric(st.max, q.unit), fmtMetric(st.last, q.unit), st.trend)
		if st.max > st.avg*1.5 && st.max > st.last*1.5 && st.n > 3 {
			fmt.Fprintf(&b, ", peak at %s", time.Unix(st.peakAt, 0).UTC().Format("15:04"))
		}
		if q.unit == unitCount && st.delta != 0 {
			fmt.Fprintf(&b, ", change %+g over the window", st.delta)
		} else if q.unit == unitValue && st.delta != 0 {
			fmt.Fprintf(&b, ", change %s over the window", fmtValue(st.delta))
		}
		fmt.Fprintf(&b, " (%d points)\n", st.n)
	}
	return b.String()
}

// fmtMetric formats v for its unit.
func fmtMetric(v float64, unit string) string {
	switch unit {
	case unitBytes:
		return humanBytes(v)
	case unitBytesPS:
		return humanBytes(v) + "/s"
	case unitFraction, unitRatio:
		return strconv.FormatFloat(v*100, 'f', 1, 64) + "%"
	case unitCores:
		return strconv.FormatFloat(v, 'g', 3, 64) + " cores"
	case unitSeconds:
		if v < 1 {
			return strconv.FormatFloat(v*1000, 'g', 3, 64) + " ms"
		}
		return strconv.FormatFloat(v, 'g', 3, 64) + " s"
	case unitReqPS:
		return strconv.FormatFloat(v, 'g', 3, 64) + " req/s"
	case unitValue, unitPerSecond:
		return fmtValue(v)
	case unitCount:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return strconv.FormatFloat(v, 'g', 4, 64)
}

func humanBytes(v float64) string {
	neg := ""
	if v < 0 {
		neg, v = "-", -v
	}
	units := []string{"B", "KiB", "MiB", "GiB", "TiB"}
	i := 0
	for v >= 1024 && i < len(units)-1 {
		v /= 1024
		i++
	}
	if i == 0 {
		return neg + strconv.FormatFloat(v, 'f', 0, 64) + " B"
	}
	return neg + strconv.FormatFloat(v, 'g', 3, 64) + " " + units[i]
}
