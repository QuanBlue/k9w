package kube

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strings"
	"text/tabwriter"
	"time"
)

// Describe limits.
const (
	maxDescribeBytes = 1 << 20
	maxDescribeDepth = 24
	maxEvents        = 200
	keyWidth         = 16
)

// Describe renders gvr/ns/name as readable text with its related events,
// newest last. Secret values are masked. Nothing is retained.
func (c *Client) Describe(ctx context.Context, gvr GVR, ns, name string) (string, error) {
	obj, err := c.GetObject(ctx, gvr, ns, name)
	if err != nil {
		return "", err
	}
	Sanitize(gvr, obj)
	evs, evErr := c.relatedEvents(ctx, obj)
	return RenderDescribe(obj, evs, evErr, time.Now()), nil
}

// ObjectEvent is the part of a core/v1 Event that describe shows.
type ObjectEvent struct {
	Type               string `json:"type"`
	Reason             string `json:"reason"`
	Message            string `json:"message"`
	Count              int64  `json:"count"`
	FirstTimestamp     string `json:"firstTimestamp"`
	LastTimestamp      string `json:"lastTimestamp"`
	EventTime          string `json:"eventTime"`
	ReportingComponent string `json:"reportingComponent"`
	Source             struct {
		Component string `json:"component"`
		Host      string `json:"host"`
	} `json:"source"`
	Series *struct {
		Count            int64  `json:"count"`
		LastObservedTime string `json:"lastObservedTime"`
	} `json:"series"`
	Metadata struct {
		CreationTimestamp string `json:"creationTimestamp"`
	} `json:"metadata"`
}

func (e *ObjectEvent) last() time.Time {
	for _, s := range []string{e.LastTimestamp, seriesLast(e), e.EventTime, e.Metadata.CreationTimestamp} {
		if t, ok := parseTime(s); ok {
			return t
		}
	}
	return time.Time{}
}

func (e *ObjectEvent) first() time.Time {
	for _, s := range []string{e.FirstTimestamp, e.EventTime, e.Metadata.CreationTimestamp} {
		if t, ok := parseTime(s); ok {
			return t
		}
	}
	return time.Time{}
}

func seriesLast(e *ObjectEvent) string {
	if e.Series != nil {
		return e.Series.LastObservedTime
	}
	return ""
}

func (e *ObjectEvent) count() int64 {
	if e.Series != nil && e.Series.Count > 0 {
		return e.Series.Count
	}
	return max(e.Count, 1)
}

// escapeField escapes a field selector value.
func escapeField(s string) string {
	return strings.NewReplacer(`\`, `\\`, `,`, `\,`, `=`, `\=`).Replace(s)
}

func (c *Client) relatedEvents(ctx context.Context, obj Object) ([]ObjectEvent, error) {
	meta, _ := obj["metadata"].(map[string]any)
	name, _ := meta["name"].(string)
	ns, _ := meta["namespace"].(string)
	uid, _ := meta["uid"].(string)
	kind, _ := obj["kind"].(string)
	sel := []string{"involvedObject.name=" + escapeField(name)}
	if ns != "" {
		sel = append(sel, "involvedObject.namespace="+escapeField(ns))
	}
	if kind != "" {
		sel = append(sel, "involvedObject.kind="+escapeField(kind))
	}
	if uid != "" {
		sel = append(sel, "involvedObject.uid="+escapeField(uid))
	}
	q := url.Values{"fieldSelector": {strings.Join(sel, ",")}, "limit": {"500"}}
	var list struct {
		Items []ObjectEvent `json:"items"`
	}
	// Events of cluster-scoped objects live in any namespace.
	if err := getJSON(ctx, c, GVR{Version: "v1", Resource: "events"}.path(ns), q, "application/json", &list); err != nil {
		return nil, err
	}
	evs := list.Items
	slices.SortStableFunc(evs, func(a, b ObjectEvent) int { return a.last().Compare(b.last()) })
	if len(evs) > maxEvents {
		evs = evs[len(evs)-maxEvents:]
	}
	return evs, nil
}

// RenderDescribe renders an already sanitized object.
func RenderDescribe(obj Object, events []ObjectEvent, eventsErr error, now time.Time) string {
	d := &describer{now: now}
	d.header(obj)
	kind, _ := obj["kind"].(string)
	av, _ := obj["apiVersion"].(string)
	if kind == "Pod" && av == "v1" {
		d.pod(obj)
	} else {
		d.generic(obj)
	}
	d.events(events, eventsErr)
	d.flush()
	if d.truncated {
		d.b.WriteString("\n... output truncated\n")
	}
	return d.b.String()
}

type describer struct {
	b         strings.Builder
	now       time.Time
	truncated bool
	// Consecutive fields wait here so each run is aligned on its longest key.
	pending []pendingField
}

type pendingField struct {
	indent int
	label  string
	lines  []string
}

func (d *describer) full() bool {
	if d.b.Len() > maxDescribeBytes {
		d.truncated = true
	}
	return d.truncated
}

func (d *describer) line(indent int, s string) {
	d.flush()
	d.write(indent, s)
}

func (d *describer) write(indent int, s string) {
	if d.full() {
		return
	}
	d.b.WriteString(strings.Repeat(" ", indent))
	d.b.WriteString(s)
	d.b.WriteByte('\n')
}

// field writes "Key:  value". Values of a run of fields at the same indent
// line up (like kubectl's tabwriter); extra value lines sit under the first.
func (d *describer) field(indent int, key, value string) {
	d.pending = append(d.pending, pendingField{indent, key + ":", strings.Split(value, "\n")})
}

func (d *describer) flush() {
	if len(d.pending) == 0 {
		return
	}
	width := map[int]int{}
	for _, f := range d.pending {
		width[f.indent] = max(width[f.indent], keyWidth, len(f.label)+2)
	}
	fs := d.pending
	d.pending = nil
	for _, f := range fs {
		w := width[f.indent]
		d.write(f.indent, f.label+strings.Repeat(" ", w-len(f.label))+f.lines[0])
		for _, l := range f.lines[1:] {
			d.write(f.indent+w, l)
		}
	}
}

func (d *describer) mapField(indent int, key string, m map[string]any, sep string) {
	if len(m) == 0 {
		d.field(indent, key, "<none>")
		return
	}
	var parts []string
	for _, k := range sortedKeys(m) {
		v := scalar(m[k])
		if len(v) > 512 {
			v = v[:512] + "..."
		}
		parts = append(parts, k+sep+strings.ReplaceAll(v, "\n", " "))
	}
	d.field(indent, key, strings.Join(parts, "\n"))
}

func (d *describer) when(s string) string {
	t, ok := parseTime(s)
	if !ok {
		return s
	}
	return t.UTC().Format(time.RFC3339) + " (" + age(d.now.Sub(t)) + " ago)"
}

func (d *describer) header(obj Object) {
	meta, _ := obj["metadata"].(map[string]any)
	str := func(k string) string { s, _ := meta[k].(string); return s }
	d.field(0, "Name", str("name"))
	if ns := str("namespace"); ns != "" {
		d.field(0, "Namespace", ns)
	}
	kind, _ := obj["kind"].(string)
	av, _ := obj["apiVersion"].(string)
	d.field(0, "Kind", kind)
	d.field(0, "API Version", av)
	labels, _ := meta["labels"].(map[string]any)
	d.mapField(0, "Labels", labels, "=")
	ann, _ := meta["annotations"].(map[string]any)
	if _, ok := ann[lastApplied]; ok {
		// A copy of the whole object; kubectl describe hides it too.
		ann = maps.Clone(ann)
		delete(ann, lastApplied)
	}
	d.mapField(0, "Annotations", ann, ": ")
	if owners, _ := meta["ownerReferences"].([]any); len(owners) > 0 {
		var parts []string
		for _, o := range owners {
			om, _ := o.(map[string]any)
			s := scalar(om["kind"]) + "/" + scalar(om["name"])
			if c, _ := om["controller"].(bool); c {
				s += " (controller)"
			}
			parts = append(parts, s)
		}
		d.field(0, "Owner", strings.Join(parts, "\n"))
	}
	d.field(0, "Created", d.when(str("creationTimestamp")))
	if del := str("deletionTimestamp"); del != "" {
		d.field(0, "Deleting", "since "+d.when(del))
	}
	if fin, _ := meta["finalizers"].([]any); len(fin) > 0 {
		d.field(0, "Finalizers", joinScalars(fin, ", "))
	}
}

// generic renders every top-level field but the header ones: spec first,
// status last.
func (d *describer) generic(obj Object) {
	var keys []string
	for k := range obj {
		switch k {
		case "apiVersion", "kind", "metadata", "spec", "status":
		default:
			keys = append(keys, k)
		}
	}
	slices.Sort(keys)
	if _, ok := obj["spec"]; ok {
		keys = append([]string{"spec"}, keys...)
	}
	if _, ok := obj["status"]; ok {
		keys = append(keys, "status")
	}
	for _, k := range keys {
		d.value(0, title(k), obj[k], 0)
	}
}

func title(k string) string {
	if k == "" {
		return k
	}
	return strings.ToUpper(k[:1]) + k[1:]
}

func (d *describer) value(indent int, key string, v any, depth int) {
	if d.full() {
		return
	}
	if depth > maxDescribeDepth {
		d.line(indent, key+": ...")
		return
	}
	switch t := v.(type) {
	case map[string]any:
		if len(t) == 0 {
			d.line(indent, key+": {}")
			return
		}
		d.line(indent, key+":")
		for _, k := range sortedKeys(t) {
			d.value(indent+2, k, t[k], depth+1)
		}
	case []any:
		if len(t) == 0 {
			d.line(indent, key+": []")
			return
		}
		if key == "conditions" && d.conditions(indent, t) {
			return
		}
		if s, ok := inlineList(t); ok {
			d.line(indent, key+": "+s)
			return
		}
		d.line(indent, key+":")
		for _, it := range t {
			d.item(indent+2, it, depth+1)
		}
	default:
		s := scalar(t)
		if strings.Contains(s, "\n") {
			d.line(indent, key+": |")
			for _, l := range strings.Split(strings.TrimRight(s, "\n"), "\n") {
				d.line(indent+2, l)
			}
			return
		}
		d.line(indent, key+": "+s)
	}
}

// item renders one list element as "- ...".
func (d *describer) item(indent int, v any, depth int) {
	m, ok := v.(map[string]any)
	if !ok {
		if s, isList := v.([]any); isList {
			d.line(indent, "-")
			for _, it := range s {
				d.item(indent+2, it, depth+1)
			}
			return
		}
		d.line(indent, "- "+strings.ReplaceAll(scalar(v), "\n", "\\n"))
		return
	}
	if len(m) == 0 {
		d.line(indent, "- {}")
		return
	}
	for i, k := range sortedKeys(m) {
		if i == 0 {
			// Render the first key on the dash line.
			var tmp describer
			tmp.now = d.now
			tmp.value(0, k, m[k], depth+1)
			lines := strings.Split(strings.TrimRight(tmp.b.String(), "\n"), "\n")
			d.line(indent, "- "+lines[0])
			for _, l := range lines[1:] {
				d.line(indent+2, l)
			}
			continue
		}
		d.value(indent+2, k, m[k], depth+1)
	}
}

// conditions renders a status condition list as a table.
func (d *describer) conditions(indent int, list []any) bool {
	rows := make([]map[string]any, 0, len(list))
	for _, it := range list {
		m, ok := it.(map[string]any)
		if !ok || m["type"] == nil || m["status"] == nil {
			return false
		}
		rows = append(rows, m)
	}
	d.line(indent, "conditions:")
	var sb strings.Builder
	tw := tabwriter.NewWriter(&sb, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "Type\tStatus\tReason\tAge\tMessage")
	for _, m := range rows {
		a := ""
		if t, ok := parseTime(scalar(m["lastTransitionTime"])); ok {
			a = age(d.now.Sub(t))
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", scalar(m["type"]), scalar(m["status"]), opt(m["reason"]), a, oneLine(opt(m["message"]), 300))
	}
	_ = tw.Flush()
	for _, l := range strings.Split(strings.TrimRight(sb.String(), "\n"), "\n") {
		d.line(indent+2, strings.TrimRight(l, " "))
	}
	return true
}

func (d *describer) pod(obj Object) {
	spec, _ := obj["spec"].(map[string]any)
	status, _ := obj["status"].(map[string]any)
	meta, _ := obj["metadata"].(map[string]any)
	if sa := opt(spec["serviceAccountName"]); sa != "" {
		d.field(0, "Service Account", sa)
	}
	d.field(0, "Node", orNone(opt(spec["nodeName"])))
	if st := opt(status["startTime"]); st != "" {
		d.field(0, "Start Time", d.when(st))
	}
	phase := opt(status["phase"])
	if meta["deletionTimestamp"] != nil {
		phase = "Terminating (was " + phase + ")"
	}
	d.field(0, "Status", phase)
	if r := opt(status["reason"]); r != "" {
		d.field(0, "Reason", r)
	}
	if m := opt(status["message"]); m != "" {
		d.field(0, "Message", m)
	}
	d.field(0, "IP", orNone(opt(status["podIP"])))
	if ips, _ := status["podIPs"].([]any); len(ips) > 1 {
		var s []string
		for _, ip := range ips {
			im, _ := ip.(map[string]any)
			s = append(s, opt(im["ip"]))
		}
		d.field(0, "IPs", strings.Join(s, ", "))
	}
	if h := opt(status["hostIP"]); h != "" {
		d.field(0, "Host IP", h)
	}
	if p := opt(spec["priorityClassName"]); p != "" {
		d.field(0, "Priority Class", p)
	}
	if q := opt(status["qosClass"]); q != "" {
		d.field(0, "QoS Class", q)
	}
	d.containers("Init Containers", spec["initContainers"], status["initContainerStatuses"])
	d.containers("Containers", spec["containers"], status["containerStatuses"])
	d.containers("Ephemeral Containers", spec["ephemeralContainers"], status["ephemeralContainerStatuses"])
	if conds, _ := status["conditions"].([]any); len(conds) > 0 {
		d.line(0, "Conditions:")
		var sb strings.Builder
		tw := tabwriter.NewWriter(&sb, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "Type\tStatus\tReason")
		for _, c := range conds {
			cm, _ := c.(map[string]any)
			fmt.Fprintf(tw, "%s\t%s\t%s\n", opt(cm["type"]), opt(cm["status"]), opt(cm["reason"]))
		}
		_ = tw.Flush()
		for _, l := range strings.Split(strings.TrimRight(sb.String(), "\n"), "\n") {
			d.line(2, strings.TrimRight(l, " "))
		}
	}
	if vols, _ := spec["volumes"].([]any); len(vols) > 0 {
		d.line(0, "Volumes:")
		for _, v := range vols {
			vm, _ := v.(map[string]any)
			d.line(2, opt(vm["name"])+":")
			for _, k := range sortedKeys(vm) {
				if k != "name" {
					d.value(4, k, vm[k], 2)
				}
			}
		}
	}
	if ns, _ := spec["nodeSelector"].(map[string]any); len(ns) > 0 {
		d.mapField(0, "Node-Selectors", ns, "=")
	}
	if tol, _ := spec["tolerations"].([]any); len(tol) > 0 {
		var s []string
		for _, t := range tol {
			tm, _ := t.(map[string]any)
			x := opt(tm["key"])
			if op := opt(tm["operator"]); op == "Exists" {
				x += " op=Exists"
			} else if v := opt(tm["value"]); v != "" {
				x += "=" + v
			}
			if e := opt(tm["effect"]); e != "" {
				x += ":" + e
			}
			if ts := opt(tm["tolerationSeconds"]); ts != "" {
				x += " for " + ts + "s"
			}
			s = append(s, strings.TrimSpace(x))
		}
		d.field(0, "Tolerations", strings.Join(s, "\n"))
	}
}

func (d *describer) containers(heading string, specs, statuses any) {
	list, _ := specs.([]any)
	if len(list) == 0 {
		return
	}
	byName := map[string]map[string]any{}
	sts, _ := statuses.([]any)
	for _, s := range sts {
		if sm, ok := s.(map[string]any); ok {
			byName[opt(sm["name"])] = sm
		}
	}
	d.line(0, heading+":")
	for _, c := range list {
		cm, _ := c.(map[string]any)
		name := opt(cm["name"])
		st := byName[name]
		d.line(2, name+":")
		d.field(4, "Image", opt(cm["image"]))
		if cmd, _ := cm["command"].([]any); len(cmd) > 0 {
			d.field(4, "Command", joinScalars(cmd, "\n"))
		}
		if args, _ := cm["args"].([]any); len(args) > 0 {
			d.field(4, "Args", joinScalars(args, "\n"))
		}
		if ports, _ := cm["ports"].([]any); len(ports) > 0 {
			var p []string
			for _, x := range ports {
				pm, _ := x.(map[string]any)
				s := opt(pm["containerPort"]) + "/" + cmp.Or(opt(pm["protocol"]), "TCP")
				if n := opt(pm["name"]); n != "" {
					s += " (" + n + ")"
				}
				p = append(p, s)
			}
			d.field(4, "Ports", strings.Join(p, ", "))
		}
		if st != nil {
			d.state(4, "State", st["state"])
			if ls, _ := st["lastState"].(map[string]any); len(ls) > 0 {
				d.state(4, "Last State", ls)
			}
			d.field(4, "Ready", opt(st["ready"]))
			d.field(4, "Restarts", cmp.Or(opt(st["restartCount"]), "0"))
		} else {
			d.field(4, "State", "<unknown>")
		}
		if res, _ := cm["resources"].(map[string]any); len(res) > 0 {
			for _, k := range []string{"requests", "limits"} {
				if m, _ := res[k].(map[string]any); len(m) > 0 {
					d.mapField(4, title(k), m, ": ")
				}
			}
		}
		if env, _ := cm["env"].([]any); len(env) > 0 {
			var e []string
			for _, x := range env {
				em, _ := x.(map[string]any)
				e = append(e, envLine(em))
			}
			d.field(4, "Environment", strings.Join(e, "\n"))
		}
		if mounts, _ := cm["volumeMounts"].([]any); len(mounts) > 0 {
			var m []string
			for _, x := range mounts {
				mm, _ := x.(map[string]any)
				s := opt(mm["mountPath"]) + " from " + opt(mm["name"])
				if ro, _ := mm["readOnly"].(bool); ro {
					s += " (ro)"
				}
				m = append(m, s)
			}
			d.field(4, "Mounts", strings.Join(m, "\n"))
		}
	}
}

func envLine(em map[string]any) string {
	name := opt(em["name"])
	if vf, ok := em["valueFrom"].(map[string]any); ok {
		for _, k := range sortedKeys(vf) {
			ref, _ := vf[k].(map[string]any)
			switch k {
			case "secretKeyRef":
				return name + " (from Secret " + opt(ref["name"]) + ", key " + opt(ref["key"]) + ")"
			case "configMapKeyRef":
				return name + " (from ConfigMap " + opt(ref["name"]) + ", key " + opt(ref["key"]) + ")"
			case "fieldRef":
				return name + " (field " + opt(ref["fieldPath"]) + ")"
			case "resourceFieldRef":
				return name + " (resource " + opt(ref["resource"]) + ")"
			}
		}
		return name + " (from " + strings.Join(sortedKeys(vf), ",") + ")"
	}
	return name + "=" + oneLine(opt(em["value"]), 300)
}

func (d *describer) state(indent int, label string, v any) {
	m, _ := v.(map[string]any)
	for _, k := range []string{"running", "waiting", "terminated"} {
		s, ok := m[k].(map[string]any)
		if !ok {
			continue
		}
		d.field(indent, label, title(k))
		if r := opt(s["reason"]); r != "" {
			d.field(indent+2, "Reason", r)
		}
		if k == "terminated" {
			d.field(indent+2, "Exit Code", opt(s["exitCode"]))
		}
		if t := opt(s["startedAt"]); t != "" {
			d.field(indent+2, "Started", d.when(t))
		}
		if t := opt(s["finishedAt"]); t != "" {
			d.field(indent+2, "Finished", d.when(t))
		}
		if msg := opt(s["message"]); msg != "" {
			d.field(indent+2, "Message", oneLine(msg, 500))
		}
		return
	}
	d.field(indent, label, "<unknown>")
}

func (d *describer) events(evs []ObjectEvent, err error) {
	if err != nil {
		msg := "cannot list events"
		if se, ok := AsStatus(err); ok {
			msg += ": " + se.Message
		}
		d.field(0, "Events", "<"+msg+">")
		return
	}
	if len(evs) == 0 {
		d.field(0, "Events", "<none>")
		return
	}
	d.line(0, "Events:")
	var sb strings.Builder
	tw := tabwriter.NewWriter(&sb, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "Type\tReason\tAge\tFrom\tMessage")
	fmt.Fprintln(tw, "----\t------\t---\t----\t-------")
	for i := range evs {
		e := &evs[i]
		a := age(d.now.Sub(e.last()))
		if n := e.count(); n > 1 {
			a = fmt.Sprintf("%s (x%d over %s)", a, n, age(d.now.Sub(e.first())))
		}
		from := cmp.Or(e.Source.Component, e.ReportingComponent)
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", e.Type, e.Reason, a, from, oneLine(e.Message, 1000))
	}
	_ = tw.Flush()
	for _, l := range strings.Split(strings.TrimRight(sb.String(), "\n"), "\n") {
		d.line(2, strings.TrimRight(l, " "))
	}
}

func parseTime(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	t, err := time.Parse(time.RFC3339, s)
	return t, err == nil && !t.IsZero()
}

// age formats a duration the way kubectl does, roughly.
func age(d time.Duration) string {
	switch {
	case d < 0:
		return "0s"
	case d < 2*time.Minute:
		return fmt.Sprintf("%ds", int(d.Seconds()))
	case d < 2*time.Hour:
		return fmt.Sprintf("%dm", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh", int(d.Hours()))
	default:
		return fmt.Sprintf("%dd", int(d.Hours()/24))
	}
}

func sortedKeys(m map[string]any) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(a, b string) int {
		// "name" first reads best in list items.
		switch {
		case a == b:
			return 0
		case a == "name":
			return -1
		case b == "name":
			return 1
		}
		return cmp.Compare(a, b)
	})
	return keys
}

func scalar(v any) string {
	switch t := v.(type) {
	case nil:
		return "null"
	case string:
		return t
	case json.Number:
		return t.String()
	case bool, float64, int, int64:
		return fmt.Sprint(t)
	default:
		b, _ := json.Marshal(t)
		return string(b)
	}
}

// opt is scalar with "" for a missing value.
func opt(v any) string {
	if v == nil {
		return ""
	}
	return scalar(v)
}

func orNone(s string) string { return cmp.Or(s, "<none>") }

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > n {
		s = s[:n] + "..."
	}
	return s
}

func joinScalars(l []any, sep string) string {
	s := make([]string, len(l))
	for i, v := range l {
		s[i] = scalar(v)
	}
	return strings.Join(s, sep)
}

// inlineList renders a short list of scalars on one line.
func inlineList(l []any) (string, bool) {
	parts := make([]string, 0, len(l))
	n := 0
	for _, v := range l {
		switch v.(type) {
		case map[string]any, []any:
			return "", false
		}
		s := scalar(v)
		if strings.Contains(s, "\n") {
			return "", false
		}
		n += len(s) + 2
		parts = append(parts, s)
	}
	if n > 120 {
		return "", false
	}
	return strings.Join(parts, ", "), true
}
