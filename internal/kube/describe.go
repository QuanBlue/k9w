package kube

// The describe output follows kubectl describe (k8s.io/kubectl/pkg/describe,
// v0.37). Formats, field order and helper logic are ported by hand from that
// package, Copyright The Kubernetes Authors, Apache License 2.0. kubectl itself
// is not imported: objects stay unstructured JSON.

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"
	"time"

	"k8s.io/apimachinery/pkg/util/duration"
)

// Describe limits.
const (
	maxDescribeBytes = 1 << 20
	maxEvents        = 200
	// maxListItems bounds the extra lists a describer reads (pods of a node,
	// replica sets of a deployment, ...).
	maxListItems = 5000
	listPageSize = 250
)

// Describe renders gvr/ns/name like kubectl describe, with its events. Extra
// objects (a node's pods, a deployment's replica sets, ...) are read with the
// same identity; a section whose read fails is left out. Secret values are
// never shown. Nothing is retained.
func (c *Client) Describe(ctx context.Context, gvr GVR, ns, name string) (string, error) {
	return c.DescribeHiding(ctx, gvr, ns, name, nil)
}

// DescribeHiding is Describe for a reader who must not learn what is in some
// namespaces and objects (the protected namespaces and k9w's own objects, for anyone but k9w:super-admin): the describers
// that list objects across namespaces (the pods of a node) and the ones that
// name another object's namespace (the claim of a PersistentVolume) leave out
// what hide reports as hidden. A nil hide shows everything.
func (c *Client) DescribeHiding(ctx context.Context, gvr GVR, ns, name string, hide func(namespace, name string) bool) (string, error) {
	if gvr.Group == "autoscaling" && gvr.Version != "v2" && gvr.Resource == "horizontalpodautoscalers" {
		// kubectl describes autoscaling/v2 first; v1 lacks the metrics.
		if obj, err := c.GetObject(ctx, GVR{"autoscaling", "v2", gvr.Resource}, ns, name); err == nil {
			return c.describeObject(ctx, gvr, obj, hide), nil
		}
	}
	obj, err := c.GetObject(ctx, gvr, ns, name)
	if err != nil {
		return "", err
	}
	return c.describeObject(ctx, gvr, obj, hide), nil
}

func (c *Client) describeObject(ctx context.Context, gvr GVR, obj Object, hide func(namespace, name string) bool) string {
	opts := describeOptions{now: time.Now(), loc: time.Local, src: &clientSource{ctx: ctx, c: c}, hideNS: hide}
	if IsSecret(gvr, obj) {
		opts.secretSizes = secretSizes(obj)
	}
	Sanitize(gvr, obj)
	if !skipsEvents(obj) {
		opts.events, opts.eventsErr = c.relatedEvents(ctx, obj)
		opts.withEvents = true
	}
	return renderDescribe(obj, opts)
}

// secretSizes returns the decoded length of each data value, the only thing
// kubectl shows of a Secret.
func secretSizes(obj Object) map[string]int {
	data, _ := obj["data"].(map[string]any)
	sizes := make(map[string]int, len(data))
	for k, v := range data {
		s, _ := v.(string)
		if b, err := base64.StdEncoding.DecodeString(s); err == nil {
			sizes[k] = len(b)
		} else {
			sizes[k] = -1
		}
	}
	return sizes
}

// skipsEvents: kubectl shows no events for these kinds.
func skipsEvents(obj Object) bool {
	switch groupKind(obj) {
	case "/Secret", "rbac.authorization.k8s.io/Role", "rbac.authorization.k8s.io/ClusterRole",
		"rbac.authorization.k8s.io/RoleBinding", "rbac.authorization.k8s.io/ClusterRoleBinding",
		"/Namespace", "/LimitRange", "/ResourceQuota", "networking.k8s.io/NetworkPolicy":
		return true
	}
	return false
}

// ObjectEvent is the part of a core/v1 Event that describe shows.
type ObjectEvent struct {
	Type                string `json:"type"`
	Reason              string `json:"reason"`
	Message             string `json:"message"`
	Count               int64  `json:"count"`
	FirstTimestamp      string `json:"firstTimestamp"`
	LastTimestamp       string `json:"lastTimestamp"`
	EventTime           string `json:"eventTime"`
	ReportingController string `json:"reportingComponent"`
	Source              struct {
		Component string `json:"component"`
		Host      string `json:"host"`
	} `json:"source"`
	InvolvedObject struct {
		FieldPath string `json:"fieldPath"`
	} `json:"involvedObject"`
	Series *struct {
		Count            int64  `json:"count"`
		LastObservedTime string `json:"lastObservedTime"`
	} `json:"series"`
}

// escapeField escapes a field selector value.
func escapeField(s string) string {
	return strings.NewReplacer(`\`, `\\`, `,`, `\,`, `=`, `\=`).Replace(s)
}

// relatedEvents lists the events of obj the way kubectl's searchEvents does:
// by name, namespace, kind and uid. A pod's events match without the kind;
// a node's also match its name as the uid (the kubelet reports them so).
func (c *Client) relatedEvents(ctx context.Context, obj Object) ([]ObjectEvent, error) {
	name := str(obj, "metadata", "name")
	ns := str(obj, "metadata", "namespace")
	uid := str(obj, "metadata", "uid")
	kind := str(obj, "kind")
	gk := groupKind(obj)
	if gk == "/Pod" {
		kind = ""
		if mirror := str(obj, "metadata", "annotations", "kubernetes.io/config.mirror"); mirror != "" {
			uid = mirror
		}
	}
	uids := []string{uid}
	if gk == "/Node" {
		uids = append(uids, name)
	}
	var evs []ObjectEvent
	for _, u := range uids {
		sel := []string{"involvedObject.name=" + escapeField(name), "involvedObject.namespace=" + escapeField(ns)}
		if kind != "" {
			sel = append(sel, "involvedObject.kind="+escapeField(kind))
		}
		if u != "" {
			sel = append(sel, "involvedObject.uid="+escapeField(u))
		}
		q := url.Values{"fieldSelector": {strings.Join(sel, ",")}, "limit": {"500"}}
		var list struct {
			Items []ObjectEvent `json:"items"`
		}
		// Events of cluster-scoped objects live in any namespace.
		if err := getJSON(ctx, c, GVR{Version: "v1", Resource: "events"}.path(ns), q, "application/json", &list); err != nil {
			return nil, err
		}
		evs = append(evs, list.Items...)
	}
	return evs, nil
}

// RenderDescribe renders an already sanitized object with the given events
// (nil and a nil error: no events). Related objects are not looked up.
func RenderDescribe(obj Object, events []ObjectEvent, eventsErr error, now time.Time) string {
	return renderDescribe(obj, describeOptions{
		now: now, loc: time.Local, events: events, eventsErr: eventsErr, withEvents: !skipsEvents(obj),
	})
}

type describeOptions struct {
	now        time.Time
	loc        *time.Location
	events     []ObjectEvent
	eventsErr  error
	withEvents bool
	// secretSizes are the value sizes of a Secret, taken before masking.
	secretSizes map[string]int
	// src reads related objects; nil reads nothing.
	src describeSource
	// hideNS reports objects (namespace and name) the reader must not learn
	// about; nil hides none.
	hideNS func(namespace, name string) bool
}

// hidden reports whether the object ns/name is hidden from the reader.
func (o describeOptions) hidden(ns, name string) bool {
	return o.hideNS != nil && ns != "" && o.hideNS(ns, name)
}

// describeSource reads the related objects some describers show.
type describeSource interface {
	get(gvr GVR, ns, name string) (Object, error)
	// list calls fn for each matching object, in pages, up to maxListItems.
	list(gvr GVR, ns string, sel Selectors, fn func(Object)) error
}

type clientSource struct {
	ctx context.Context
	c   *Client
}

func (s *clientSource) get(gvr GVR, ns, name string) (Object, error) {
	return s.c.GetObject(s.ctx, gvr, ns, name)
}

func (s *clientSource) list(gvr GVR, ns string, sel Selectors, fn func(Object)) error {
	return s.c.EachObject(s.ctx, gvr, ns, sel, maxListItems, fn)
}

// noSource answers every read with an error, so the sections are left out.
type noSource struct{}

var errNoSource = &StatusError{Code: 403, Reason: "Forbidden", Message: "not looked up"}

func (noSource) get(GVR, string, string) (Object, error)         { return nil, errNoSource }
func (noSource) list(GVR, string, Selectors, func(Object)) error { return errNoSource }

func renderDescribe(obj Object, opts describeOptions) string {
	if opts.src == nil {
		opts.src = noSource{}
	}
	if opts.loc == nil {
		opts.loc = time.Local
	}
	var buf bytes.Buffer
	d := &describer{opts: opts, obj: obj, out: &buf}
	d.tw = tabwriter.NewWriter(&buf, 0, 8, 2, ' ', 0)
	fn := describers[groupKind(obj)]
	if fn == nil {
		fn = (*describer).generic
	}
	fn(d)
	if opts.withEvents {
		d.describeEvents()
	}
	_ = d.tw.Flush()
	// The cap counts bytes before tabwriter padding; cut the padded text too,
	// at a line end, so the result stays within it.
	if buf.Len() > maxDescribeBytes {
		b := buf.Bytes()[:maxDescribeBytes]
		if i := bytes.LastIndexByte(b, '\n'); i > 0 {
			b = b[:i+1]
		}
		buf.Truncate(len(b))
		d.truncated = true
	}
	if d.truncated {
		buf.WriteString("\n... output truncated\n")
	}
	return buf.String()
}

// groupKind is "group/Kind" of obj, "/Kind" for the core group.
func groupKind(obj Object) string {
	av := str(obj, "apiVersion")
	group := ""
	if i := strings.LastIndexByte(av, '/'); i >= 0 {
		group = av[:i]
	}
	return group + "/" + str(obj, "kind")
}

var describers map[string]func(*describer)

func init() {
	describers = map[string]func(*describer){
		"/Pod":                   (*describer).pod,
		"/ReplicationController": (*describer).replicationController,
		"/Secret":                (*describer).secret,
		"/Service":               (*describer).service,
		"/ServiceAccount":        (*describer).serviceAccount,
		"/Node":                  (*describer).node,
		"/LimitRange":            (*describer).limitRange,
		"/ResourceQuota":         (*describer).resourceQuota,
		"/PersistentVolume":      (*describer).persistentVolume,
		"/PersistentVolumeClaim": (*describer).persistentVolumeClaim,
		"/Namespace":             (*describer).namespaceObject,
		"/Endpoints":             (*describer).endpoints,
		"/ConfigMap":             (*describer).configMap,

		"discovery.k8s.io/EndpointSlice":               (*describer).endpointSlice,
		"autoscaling/HorizontalPodAutoscaler":          (*describer).hpa,
		"networking.k8s.io/Ingress":                    (*describer).ingress,
		"networking.k8s.io/IngressClass":               (*describer).ingressClass,
		"batch/Job":                                    (*describer).job,
		"batch/CronJob":                                (*describer).cronJob,
		"apps/StatefulSet":                             (*describer).statefulSet,
		"apps/Deployment":                              (*describer).deployment,
		"apps/DaemonSet":                               (*describer).daemonSet,
		"apps/ReplicaSet":                              (*describer).replicaSet,
		"storage.k8s.io/StorageClass":                  (*describer).storageClass,
		"policy/PodDisruptionBudget":                   (*describer).podDisruptionBudget,
		"scheduling.k8s.io/PriorityClass":              (*describer).priorityClass,
		"rbac.authorization.k8s.io/Role":               (*describer).role,
		"rbac.authorization.k8s.io/ClusterRole":        (*describer).role,
		"rbac.authorization.k8s.io/RoleBinding":        (*describer).roleBinding,
		"rbac.authorization.k8s.io/ClusterRoleBinding": (*describer).roleBinding,
	}
}

// describer is kubectl's PrefixWriter over one tabwriter: runs of
// "Key:\tvalue" lines align on their longest key.
type describer struct {
	opts      describeOptions
	obj       Object
	out       *bytes.Buffer
	tw        *tabwriter.Writer
	written   int
	truncated bool
	// nest is the extra level of kubectl's NewNestedPrefixWriter.
	nest int
}

const (
	level0 = iota
	level1
	level2
	level3
	level4
)

// terminalEscaper is kubectl's: no terminal escapes reach the output.
var terminalEscaper = strings.NewReplacer("\x1b", "^[", "\r", "\\r")

func (d *describer) raw(s string) {
	if d.truncated {
		return
	}
	s = terminalEscaper.Replace(s)
	if d.written+len(s) > maxDescribeBytes {
		s = s[:maxDescribeBytes-d.written]
		d.truncated = true
	}
	d.written += len(s)
	_, _ = d.tw.Write([]byte(s))
}

// w is PrefixWriter.Write: two spaces per level, then the formatted text.
func (d *describer) w(level int, format string, a ...any) {
	d.raw(strings.Repeat("  ", level+d.nest) + fmt.Sprintf(format, a...))
}

// line is PrefixWriter.WriteLine; a nested writer indents it too.
func (d *describer) line(a ...any) { d.raw(strings.Repeat("  ", d.nest) + fmt.Sprintln(a...)) }

// flush ends the current alignment block.
func (d *describer) flush() { _ = d.tw.Flush() }

// ---- unstructured access ----

// get walks maps by key.
func get(v any, path ...string) any {
	for _, k := range path {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// str is the value at path as text, "" when missing.
func str(v any, path ...string) string { return opt(get(v, path...)) }

func has(v any, path ...string) bool { return get(v, path...) != nil }

func mapAt(v any, path ...string) map[string]any { m, _ := get(v, path...).(map[string]any); return m }

func listAt(v any, path ...string) []any { l, _ := get(v, path...).([]any); return l }

// num is the integer at path, 0 when missing.
func num(v any, path ...string) int64 {
	switch t := get(v, path...).(type) {
	case interface{ Int64() (int64, error) }:
		n, err := t.Int64()
		if err != nil {
			if f, ok := t.(interface{ Float64() (float64, error) }); ok {
				x, _ := f.Float64()
				return int64(x)
			}
		}
		return n
	case float64:
		return int64(t)
	case int64:
		return t
	case int:
		return int64(t)
	}
	return 0
}

func boolAt(v any, path ...string) bool { b, _ := get(v, path...).(bool); return b }

// strMap is the map at path with text values.
func strMap(v any, path ...string) map[string]string {
	m := mapAt(v, path...)
	if m == nil {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, x := range m {
		out[k] = opt(x)
	}
	return out
}

// strList is the list at path as text.
func strList(v any, path ...string) []string {
	l := listAt(v, path...)
	out := make([]string, 0, len(l))
	for _, x := range l {
		out = append(out, opt(x))
	}
	return out
}

// goList formats a list like Go's %v of a []string: "[a b]".
func goList(l []string) string { return "[" + strings.Join(l, " ") + "]" }

func scalar(v any) string {
	switch t := v.(type) {
	case nil:
		return "<nil>"
	case string:
		return t
	case fmt.Stringer:
		return t.String()
	case []any:
		parts := make([]string, len(t))
		for i, x := range t {
			parts[i] = scalar(x)
		}
		return "[" + strings.Join(parts, " ") + "]"
	case map[string]any:
		parts := make([]string, 0, len(t))
		for _, k := range sortedKeys(t) {
			parts = append(parts, k+":"+scalar(t[k]))
		}
		return "map[" + strings.Join(parts, " ") + "]"
	default:
		return fmt.Sprint(t)
	}
}

// opt is scalar with "" for a missing value.
func opt(v any) string {
	if v == nil {
		return ""
	}
	return scalar(v)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func stringOrNone(s string) string { return stringOrDefault(s, "<none>") }

func stringOrDefault(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// printBool is kubectl's: True or False.
func printBool(b bool) string {
	if b {
		return "True"
	}
	return "False"
}

// boolPtr prints an optional bool: True, False or <unset>.
func boolPtr(v any, path ...string) string {
	b, ok := get(v, path...).(bool)
	if !ok {
		return "<unset>"
	}
	return printBool(b)
}

// ---- time ----

func parseTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339Nano, s)
	return t, err == nil && !t.IsZero()
}

// date is kubectl's time format (RFC 1123 with a numeric zone) in the
// server's zone. A missing time prints as Go's zero time, as in kubectl.
func (d *describer) date(s string) string {
	t, ok := parseTime(s)
	if !ok {
		return time.Time{}.Format(time.RFC1123Z)
	}
	return t.In(d.opts.loc).Format(time.RFC1123Z)
}

// since is translateTimestampSince: a human age, <unknown> without a time.
func (d *describer) since(s string) string {
	t, ok := parseTime(s)
	if !ok {
		return "<unknown>"
	}
	return duration.HumanDuration(d.opts.now.Sub(t))
}

// ---- shared printers ----

// labelsMultiline is printLabelsMultilineWithIndent.
func (d *describer) labelsMultiline(initialIndent, title, innerIndent string, labels map[string]string) {
	d.w(level0, "%s%s:%s", initialIndent, title, innerIndent)
	if len(labels) == 0 {
		d.line("<none>")
		return
	}
	for i, k := range sortedKeys(labels) {
		if i != 0 {
			d.w(level0, "%s", initialIndent)
			d.w(level0, "%s", innerIndent)
		}
		d.w(level0, "%s=%s\n", k, labels[k])
	}
}

func (d *describer) labels(title string, labels map[string]string) {
	d.labelsMultiline("", title, "\t", labels)
}

const maxAnnotationLen = 140

// annotations is printAnnotationsMultiline; it hides last-applied.
func (d *describer) annotations(title string, ann map[string]string) {
	d.w(level0, "%s:\t", title)
	keys := make([]string, 0, len(ann))
	for _, k := range sortedKeys(ann) {
		if k != lastApplied {
			keys = append(keys, k)
		}
	}
	if len(keys) == 0 {
		d.line("<none>")
		return
	}
	indent := "\t"
	for i, k := range keys {
		if i != 0 {
			d.w(level0, "%s", indent)
		}
		value := strings.TrimSuffix(ann[k], "\n")
		if len(value)+len(k)+2 > maxAnnotationLen || strings.Contains(value, "\n") {
			d.w(level0, "%s:\n", k)
			for _, s := range strings.Split(value, "\n") {
				d.w(level0, "%s  %s\n", indent, shorten(s, maxAnnotationLen-2))
			}
		} else {
			d.w(level0, "%s: %s\n", k, value)
		}
	}
}

func shorten(s string, n int) string {
	if len(s) > n {
		return s[:n] + "..."
	}
	return s
}

func (d *describer) metaLabels() map[string]string { return strMap(d.obj, "metadata", "labels") }

func (d *describer) metaAnnotations() map[string]string {
	return strMap(d.obj, "metadata", "annotations")
}

func (d *describer) name() string      { return str(d.obj, "metadata", "name") }
func (d *describer) namespace() string { return str(d.obj, "metadata", "namespace") }

// controller is printController: Kind/name of the controlling owner.
func controller(obj Object) string {
	for _, o := range listAt(obj, "metadata", "ownerReferences") {
		if boolAt(o, "controller") {
			return str(o, "kind") + "/" + str(o, "name")
		}
	}
	return ""
}

func controllerUID(obj Object) string {
	for _, o := range listAt(obj, "metadata", "ownerReferences") {
		if boolAt(o, "controller") {
			return str(o, "uid")
		}
	}
	return ""
}

// describeEvents is DescribeEvents. The events are sorted by lastTimestamp,
// oldest first; at most maxEvents of the newest are shown.
func (d *describer) describeEvents() {
	if d.opts.eventsErr != nil {
		msg := "cannot list events"
		if se, ok := AsStatus(d.opts.eventsErr); ok {
			msg += ": " + se.Message
		}
		d.w(level0, "Events:\t<%s>\n", msg)
		return
	}
	evs := d.opts.events
	if len(evs) == 0 {
		d.w(level0, "Events:\t<none>\n")
		return
	}
	d.flush()
	evs = slices.Clone(evs)
	slices.SortStableFunc(evs, func(a, b ObjectEvent) int {
		ta, _ := parseTime(a.LastTimestamp)
		tb, _ := parseTime(b.LastTimestamp)
		return ta.Compare(tb)
	})
	if len(evs) > maxEvents {
		evs = evs[len(evs)-maxEvents:]
	}
	d.w(level0, "Events:\n  Type\tReason\tAge\tFrom\tMessage\n")
	d.w(level1, "----\t------\t----\t----\t-------\n")
	for i := range evs {
		e := &evs[i]
		first := d.since(e.EventTime)
		if _, ok := parseTime(e.EventTime); !ok {
			first = d.since(e.FirstTimestamp)
		}
		interval := first
		switch {
		case e.Series != nil:
			interval = fmt.Sprintf("%s (x%d over %s)", d.since(e.Series.LastObservedTime), e.Series.Count, first)
		case e.Count > 1:
			interval = fmt.Sprintf("%s (x%d over %s)", d.since(e.LastTimestamp), e.Count, first)
		}
		source := stringOrDefault(e.Source.Component, e.ReportingController)
		// One line per event: a multi-line message would break the table.
		msg := strings.Join(strings.Fields(e.Message), " ")
		if e.InvolvedObject.FieldPath != "" {
			msg = e.InvolvedObject.FieldPath + ": " + msg
		}
		d.w(level1, "%v\t%v\t%s\t%v\t%v\n", e.Type, e.Reason, interval, source, msg)
	}
}
