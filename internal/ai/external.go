package ai

// query_external: the model reads what the cluster's Prometheus knows about
// systems that are not workloads of the cluster: a database on a virtual
// machine, a broker, a load balancer, a host behind a blackbox probe.
//
// The rules of query_metrics hold. The model never writes PromQL: it gives
// words to look for, an exact instance and job, and metric names, and k9w
// validates, escapes and builds the query. Kubernetes has no permission for a
// host outside it, so a series without a namespace is infrastructure and needs
// what node metrics need (list nodes, or NodesWithoutRBAC in a team chat). A
// series with a namespace label needs the right to list the pods of that
// namespace. Every returned series is checked again: one that names another
// namespace (kube-state-metrics' exported_namespace, say) is dropped.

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
)

// ToolQueryExternal is the name of the tool.
const ToolQueryExternal = "query_external"

const (
	extTargets = "targets"
	extMetrics = "metrics"
	extHistory = "history"
)

// Bounds of query_external.
const (
	maxExtTerms      = 6
	maxExtValueLen   = 256
	maxExtTargets    = 15
	maxExtNames      = 400
	maxExtNamespaces = 10
	maxExtLabels     = 12
	// maxExtQueries is the most Prometheus queries one call sends.
	maxExtQueries = 4
)

var reMetricIdent = regexp.MustCompile(`^[a-zA-Z_:][a-zA-Z0-9_:]{0,199}$`)

// extHostLabels are the labels searched when no scrape target matches: hosts
// whose metrics are pushed (remote write) have no "up" series.
var extHostLabels = []string{"instance", "host", "hostname", "node", "nodename"}

func externalToolDef() ToolDef {
	ranges := make([]string, len(metricRanges))
	for i, r := range metricRanges {
		ranges[i] = strconv.Quote(r.name)
	}
	return ToolDef{ToolQueryExternal, `Read from the connected Prometheus what it monitors besides the workloads of this cluster: databases (MongoDB, MySQL, PostgreSQL, Redis...), brokers, load balancers and hosts on virtual machines, and blackbox probes. Use it whenever a question or an alert names a host, IP address or service that is not an object of the cluster. The operations, in the order to use them:
- targets: find monitored targets by words of any label (host name, IP address, job, service). Answers whether each is up or down now, since when, and its exact labels.
- metrics: list the metric names one target exposes, optionally only those that contain a word of search.
- history: the values of up to 3 metrics of one target over time. A counter (_total, _count, _sum) comes as a rate per second.
The server builds the queries and only answers for what the person may see. No match means that Prometheus does not know the target, not that the system is healthy.`,
		objSchema(
			prop{"op", `"type":"string","enum":["targets","metrics","history"]`, "What to read."},
			prop{"search", tStr, `Words separated by spaces; any of them may match, in any case. For targets: host name, IP address without the port, or product ("mongodb-01 10.0.0.5"); "" lists the targets outside Kubernetes. For metrics: part of a metric name, or "". For history: "".`},
			prop{"namespace", tStr, `The namespace label of the target, exactly as targets showed it (an exporter that runs in the cluster has one); "" when it has none.`},
			prop{"instance", tStr, `The exact instance label from targets; required for metrics, and for history unless job is given; "" for targets.`},
			prop{"job", tStr, `The exact job label from targets, or "".`},
			prop{"metric", tStr, `For history: 1 to 3 metric names separated by commas; "" otherwise.`},
			prop{"range", `"type":"string","enum":[` + strings.Join(ranges, ",") + `]`, "How far back to look; 1h is a good start."},
		)}
}

func externalTarget(a args) string {
	where := a.Instance
	if where == "" {
		where = a.Job
	}
	where = truncRunes(where, 60)
	rng := orDefault(a.Range, DefaultMetricsRange)
	switch a.Op {
	case extTargets:
		if s := truncRunes(a.Search, 60); s != "" {
			return "external targets " + s + " " + rng
		}
		return "external targets " + rng
	case extMetrics:
		return "external metrics of " + where
	case extHistory:
		return "external " + truncRunes(a.Metric, 80) + " of " + where + " " + rng
	}
	return "external " + truncRunes(a.Op, 30)
}

func (t *Toolbox) queryExternal(ctx context.Context, a args) outcome {
	m := t.metrics
	if m == nil || m.client == nil {
		return fail("disabled", "metrics are not configured on this server: there is no Prometheus to ask")
	}
	rng, okr := metricRange(a.Range)
	if !okr {
		return bad("range", "must be one of 5m, 15m, 1h, 6h, 24h, 7d")
	}
	for _, f := range []struct{ name, v string }{{"search", a.Search}, {"instance", a.Instance}, {"job", a.Job}} {
		if len(f.v) > maxExtValueLen || !printable(f.v) {
			return bad(f.name, fmt.Sprintf("must be at most %d characters of printable text", maxExtValueLen))
		}
	}
	if a.Namespace != "" && !validNamePart(a.Namespace, 63) {
		return bad("namespace", "is not a valid namespace name")
	}
	now := time.Now
	if m.Now != nil {
		now = m.Now
	}
	x := &extRead{t: t, c: m.client, end: now(), rng: rng, rngName: orDefault(a.Range, DefaultMetricsRange), allowed: map[string]bool{}}
	switch a.Op {
	case extTargets:
		return x.targets(ctx, a)
	case extMetrics:
		return x.names(ctx, a)
	case extHistory:
		return x.history(ctx, a)
	}
	return bad("op", "must be one of targets, metrics, history")
}

// extRead is one call of query_external.
type extRead struct {
	t       *Toolbox
	c       *promClient
	end     time.Time
	rng     time.Duration
	rngName string
	allowed map[string]bool // by namespace, "" for outside Kubernetes
}

// authorize asks the API server, as the person, about the series of one
// namespace, or of the infrastructure when ns is "".
func (x *extRead) authorize(ctx context.Context, ns string) *outcome {
	scope := scopePods
	if ns == "" {
		scope = scopeNodes
	}
	return x.t.authorizeMetrics(ctx, &metricTemplate{scope: scope}, metricParams{ns: ns})
}

// may is authorize with a memory, for the namespaces found in a result. It
// refuses what it cannot check, and every namespace after maxExtNamespaces.
func (x *extRead) may(ctx context.Context, ns string) bool {
	if v, ok := x.allowed[ns]; ok {
		return v
	}
	v := len(x.allowed) < maxExtNamespaces && (ns == "" || validNamePart(ns, 63)) && x.authorize(ctx, ns) == nil
	x.allowed[ns] = v
	return v
}

// ofScope reports whether the labels belong to the series of namespace ns ("":
// outside Kubernetes) and name no other namespace or, outside, no pod.
func ofScope(ns string, labels map[string]string) bool {
	if labels["namespace"] != ns {
		return false
	}
	for k, v := range labels {
		if v == "" {
			continue
		}
		k = strings.ToLower(k)
		if strings.Contains(k, "namespace") && v != ns {
			return false
		}
		if ns == "" && strings.Contains(k, "pod") {
			return false
		}
	}
	return true
}

// keep drops the series the scope or the reader hides.
func (x *extRead) keep(ns string, series []promSeries) []promSeries {
	return x.t.filterMetricSeries(ns, slices.DeleteFunc(series, func(s promSeries) bool { return !ofScope(ns, s.Labels) }))
}

// extSel is the selector of one target; every value is escaped.
func extSel(ns, instance, job string) string {
	parts := []string{"namespace=" + promQuote(ns)}
	if ns == "" {
		parts = append(parts, `pod=""`)
	}
	if instance != "" {
		parts = append(parts, "instance="+promQuote(instance))
	}
	if job != "" {
		parts = append(parts, "job="+promQuote(job))
	}
	return "{" + strings.Join(parts, ",") + "}"
}

func extFail(e *promError) outcome {
	if e.Kind == "cancelled" {
		return fail("cancelled", "cancelled")
	}
	return fail("metrics "+e.Kind, "the metrics query failed: "+e.Msg)
}

func (x *extRead) head(step time.Duration) string {
	return fmt.Sprintf("Metrics from Prometheus, window %s to %s UTC (last %s, step %s).\n",
		x.end.Add(-x.rng).UTC().Format("2006-01-02 15:04"), x.end.UTC().Format("2006-01-02 15:04"), x.rngName, step)
}

// ---- targets ----

func searchTerms(s string) []string {
	f := strings.Fields(strings.ToLower(strings.ReplaceAll(s, ",", " ")))
	return f[:min(len(f), maxExtTerms)]
}

// matches counts the terms found in the label values.
func matches(terms []string, labels map[string]string) int {
	n := 0
	for _, term := range terms {
		for k, v := range labels {
			if k != "__name__" && strings.Contains(strings.ToLower(v), term) {
				n++
				break
			}
		}
	}
	return n
}

type extTarget struct {
	labels map[string]string
	score  int
	state  string
	down   bool
}

func (x *extRead) targets(ctx context.Context, a args) outcome {
	if a.Instance != "" || a.Metric != "" {
		return bad("instance", `and metric must be "" for targets; put the words to look for in search`)
	}
	terms := searchTerms(a.Search)
	// Without words only one scope is listed, so its right decides alone. With
	// words every target is searched and each match is checked on its own.
	note := ""
	if len(terms) == 0 || a.Namespace != "" {
		if bo := x.authorize(ctx, a.Namespace); bo != nil {
			return *bo
		}
		x.allowed[a.Namespace] = true
	} else if !x.may(ctx, "") {
		note = "Targets outside Kubernetes are left out: the person may not list nodes, which k9w asks for before it shows infrastructure.\n"
	}
	sel := ""
	if len(terms) == 0 || a.Namespace != "" {
		sel = extSel(a.Namespace, "", a.Job)
	} else if a.Job != "" {
		sel = "{job=" + promQuote(a.Job) + "}"
	}
	step := metricsStep(x.rng)
	var found []extTarget
	total := 0
	for _, metric := range []string{"up", "probe_success"} {
		// Looking back over the window also finds a target that is gone now.
		vals, perr := x.c.query(ctx, fmt.Sprintf("last_over_time(%s%s[%ds])", metric, sel, int(x.rng/time.Second)))
		if perr != nil {
			return extFail(perr)
		}
		var hit []PromValue
		for _, v := range vals {
			if len(terms) == 0 || matches(terms, v.Labels) > 0 {
				hit = append(hit, v)
			}
		}
		sort.SliceStable(hit, func(i, j int) bool { return matches(terms, hit[i].Labels) > matches(terms, hit[j].Labels) })
		var inst []string
		n := 0
		for _, v := range hit {
			ns := v.Labels["namespace"]
			if !x.may(ctx, ns) || len(x.keep(ns, []promSeries{{Labels: v.Labels}})) == 0 {
				continue
			}
			n++
			if q := regexp.QuoteMeta(v.Labels["instance"]); n <= maxExtTargets && !slices.Contains(inst, q) {
				inst = append(inst, q)
			}
		}
		total += n
		if n == 0 {
			continue
		}
		rsel := "{instance=~" + promQuote(strings.Join(inst, "|"))
		if sel != "" {
			rsel += "," + strings.TrimPrefix(sel, "{")
		} else {
			rsel += "}"
		}
		series, perr := x.c.QueryRange(ctx, metric+rsel, x.end.Add(-x.rng), x.end, step)
		if perr != nil {
			return extFail(perr)
		}
		for _, s := range series {
			ns := s.Labels["namespace"]
			score := matches(terms, s.Labels)
			if len(terms) > 0 && score == 0 || len(s.Points) == 0 || !x.may(ctx, ns) || len(x.keep(ns, []promSeries{s})) == 0 {
				continue
			}
			state, down := upState(s.Points, x.end, step)
			found = append(found, extTarget{s.Labels, score, metric + ": " + state, down})
		}
	}
	if len(found) == 0 {
		return x.pushed(ctx, terms, note)
	}
	sort.SliceStable(found, func(i, j int) bool {
		if found[i].score != found[j].score {
			return found[i].score > found[j].score
		}
		return found[i].down && !found[j].down
	})
	var b strings.Builder
	b.WriteString(x.head(step) + note)
	if n := max(total, len(found)); n > maxExtTargets {
		fmt.Fprintf(&b, "%d targets match; showing %d. Use more precise words to see others.\n", n, min(len(found), maxExtTargets))
	}
	for _, f := range found[:min(len(found), maxExtTargets)] {
		fmt.Fprintf(&b, "- %s\n  %s\n", extLabels(f.labels), f.state)
	}
	b.WriteString("up is 0 when Prometheus could not scrape the target: the host, the exporter on it or the network between them. An exporter that is up can still report that its database is down: read its own metric (op metrics, then history).\n")
	return ok(x.t.maybeRedact(b.String()), fmt.Sprintf("%d targets", len(found)))
}

// pushed looks for hosts whose metrics have no scrape target.
func (x *extRead) pushed(ctx context.Context, terms []string, note string) outcome {
	none := x.head(metricsStep(x.rng)) + note +
		"No target matched. That means this Prometheus does not know it by these words (or the cluster's label filter leaves it out), not that it is healthy. Try another word: the IP address alone, the product, the job.\n"
	if len(terms) == 0 || !x.may(ctx, "") {
		return ok(none, "no targets")
	}
	quoted := make([]string, len(terms))
	for i, s := range terms {
		quoted[i] = regexp.QuoteMeta(s)
	}
	re := promQuote("(?i).*(" + strings.Join(quoted, "|") + ").*")
	exprs := make([]string, len(extHostLabels))
	for i, l := range extHostLabels {
		by := []string{"job", "instance"}
		if l != "instance" {
			by = append(by, l)
		}
		exprs[i] = fmt.Sprintf(`count by (%s) ({%s=~%s,namespace="",pod=""})`, strings.Join(by, ", "), l, re)
	}
	vals, perr := x.c.query(ctx, strings.Join(exprs, " or "))
	if perr != nil {
		return extFail(perr)
	}
	if len(vals) == 0 {
		return ok(none, "no targets")
	}
	var b strings.Builder
	b.WriteString(x.head(metricsStep(x.rng)) + "No scrape target matched, but these sources send metrics now:\n")
	for _, v := range vals[:min(len(vals), maxExtTargets)] {
		fmt.Fprintf(&b, "- %s: %s series\n", extLabels(v.Labels), fmtMetric(v.Value, unitCount))
	}
	return ok(x.t.maybeRedact(b.String()), fmt.Sprintf("%d sources", len(vals)))
}

// extLabels lists the labels of a target, job and instance first.
func extLabels(l map[string]string) string {
	keys := make([]string, 0, len(l))
	for k := range l {
		if k != "__name__" && k != "job" && k != "instance" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	keys = append([]string{"job", "instance"}, keys...)
	var parts []string
	for _, k := range keys[:min(len(keys), maxExtLabels)] {
		if v := l[k]; v != "" {
			// The model gives these values back: never cut an instance or a job.
			n := maxLabelValueLen
			if k == "job" || k == "instance" {
				n = maxExtValueLen
			}
			parts = append(parts, k+"="+strconv.Quote(clip(v, n)))
		}
	}
	return strings.Join(parts, " ")
}

// upState says what a 0/1 series shows: the state now and since when.
func upState(p []promPoint, end time.Time, step time.Duration) (text string, down bool) {
	last := p[len(p)-1]
	isUp := func(v float64) bool { return v >= 0.5 }
	word := func(up bool) string {
		if up {
			return "UP"
		}
		return "DOWN"
	}
	at := func(t int64) string { return time.Unix(t, 0).UTC().Format("2006-01-02 15:04") + " UTC" }
	ups, since := 0, last.T
	for _, q := range p {
		if isUp(q.V) {
			ups++
		}
	}
	first := true // the state holds since the first sample of the window
	for i := len(p) - 2; i >= 0; i-- {
		if isUp(p[i].V) != isUp(last.V) {
			first = false
			break
		}
		since = p[i].T
	}
	share := fmt.Sprintf(", up in %s of the samples", fmtMetric(float64(ups)/float64(len(p)), unitFraction))
	if end.Unix()-last.T > int64((2*step+5*time.Minute)/time.Second) {
		return "no samples since " + at(last.T) + " (no longer scraped or sent), " + word(isUp(last.V)) + " before that" + share, true
	}
	s := word(isUp(last.V)) + " now, "
	if first {
		s += "for the whole window (since " + at(since) + " or earlier)"
	} else {
		s += "since about " + at(since) + ", " + word(!isUp(last.V)) + " before that"
	}
	return s + share, !isUp(last.V)
}

// ---- metric names and values ----

func (x *extRead) names(ctx context.Context, a args) outcome {
	if a.Instance == "" {
		return bad("instance", "is required: the exact instance label from op targets")
	}
	if bo := x.authorize(ctx, a.Namespace); bo != nil {
		return *bo
	}
	// Over the window, so that a target that is down now still shows what it had.
	step := max(metricsStep(x.rng), x.rng/12)
	series, perr := x.c.QueryRange(ctx, "count by (__name__, namespace, pod) ("+extSel(a.Namespace, a.Instance, a.Job)+")", x.end.Add(-x.rng), x.end, step)
	if perr != nil {
		return extFail(perr)
	}
	terms := searchTerms(a.Search)
	var names []string
	for _, s := range x.keep(a.Namespace, series) {
		n := s.Labels["__name__"]
		if n == "" || len(terms) > 0 && matches(terms, map[string]string{"n": n}) == 0 {
			continue
		}
		names = append(names, n)
	}
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) == 0 {
		return ok(x.head(step)+"No metric matched for this target in this window. Check instance, job and namespace against op targets, or use a longer range: a target that is down sends nothing.\n", "no metrics")
	}
	var b strings.Builder
	b.WriteString(x.head(step))
	if len(names) > maxExtNames {
		fmt.Fprintf(&b, "%d metrics; showing the first %d. Use search to narrow.\n", len(names), maxExtNames)
	}
	b.WriteString(strings.Join(names[:min(len(names), maxExtNames)], "\n") + "\n")
	return ok(x.t.maybeRedact(b.String()), fmt.Sprintf("%d metrics", len(names)))
}

// extQuery builds the query of one metric: a counter by its name is a rate.
func extQuery(name, sel, win string) metricQuery {
	base, counter := name, false
	for _, suf := range []string{"_total", "_count", "_sum"} {
		if s, okc := strings.CutSuffix(name, suf); okc {
			base, counter = s, true
			break
		}
	}
	unit := unitValue
	switch {
	case strings.HasSuffix(name, "_count"): // of a histogram: how many, whatever it measures
	case strings.HasSuffix(base, "_bytes"):
		unit = unitBytes
	case strings.HasSuffix(base, "_seconds") && !strings.Contains(base, "timestamp") && !counter:
		unit = unitSeconds
	case strings.HasSuffix(base, "_ratio"):
		unit = unitRatio
	}
	if !counter {
		return metricQuery{name, name + sel, unit, nil}
	}
	if unit == unitBytes {
		unit = unitBytesPS
	} else {
		unit = unitPerSecond
	}
	return metricQuery{name, "rate(" + name + sel + "[" + win + "])", unit, nil}
}

func (x *extRead) history(ctx context.Context, a args) outcome {
	if a.Instance == "" && a.Job == "" {
		return bad("instance", "or job is required: the exact label from op targets")
	}
	var metrics []string
	for _, n := range strings.Split(a.Metric, ",") {
		if n = strings.TrimSpace(n); n != "" && !slices.Contains(metrics, n) {
			metrics = append(metrics, n)
		}
	}
	if len(metrics) == 0 || len(metrics) > maxMetricQueries {
		return bad("metric", "must be 1 to 3 metric names separated by commas")
	}
	for _, n := range metrics {
		if !reMetricIdent.MatchString(n) {
			return bad("metric", "is not a valid metric name; take names from op metrics")
		}
		if strings.HasSuffix(n, "_bucket") {
			return bad("metric", "must not be a histogram bucket; read its _sum and _count")
		}
	}
	if bo := x.authorize(ctx, a.Namespace); bo != nil {
		return *bo
	}
	step := metricsStep(x.rng)
	win := strconv.Itoa(int(max(2*step, 2*time.Minute)/time.Second)) + "s"
	sel := extSel(a.Namespace, a.Instance, a.Job)
	var b strings.Builder
	b.WriteString(x.head(step))
	total := 0
	for _, n := range metrics {
		q := extQuery(n, sel, win)
		series, perr := x.c.QueryRange(ctx, q.expr, x.end.Add(-x.rng), x.end, step)
		if perr != nil {
			return extFail(perr)
		}
		series = x.keep(a.Namespace, series)
		total += len(series)
		q.by = varyingLabels(series)
		b.WriteString(summarizeMetric(q, series))
	}
	if total == 0 {
		return ok(b.String()+"No series matched. That means no data for this target and window, not that the value is zero.\n", "no data")
	}
	return ok(x.t.maybeRedact(b.String()), fmt.Sprintf("%d series", total))
}

// varyingLabels are the labels that tell the series apart (nil for fewer than
// two series: the first labels are shown), at most maxLabelsShown.
func varyingLabels(series []promSeries) []string {
	if len(series) < 2 {
		return nil
	}
	seen := map[string]bool{}
	for _, s := range series {
		for k := range s.Labels {
			seen[k] = true
		}
	}
	var out []string
	for k := range seen {
		if k == "__name__" {
			continue
		}
		if slices.ContainsFunc(series, func(s promSeries) bool { return s.Labels[k] != series[0].Labels[k] }) {
			out = append(out, k)
		}
	}
	sort.Strings(out)
	return out[:min(len(out), maxLabelsShown)]
}

// fmtValue is a number without a unit: whole numbers in full, others with
// three decimals (or three digits when they are small).
func fmtValue(v float64) string {
	if v != 0 && math.Abs(v) < 0.01 {
		return strconv.FormatFloat(v, 'g', 3, 64)
	}
	return strconv.FormatFloat(math.Round(v*1000)/1000, 'f', -1, 64)
}
