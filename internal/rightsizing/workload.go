package rightsizing

// The rows of a report: read from the workload objects the caller listed with
// its own identity, joined with the usage.

import (
	"encoding/json"
	"fmt"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Kind is a workload type that gets suggestions.
type Kind struct {
	Name string
	GVR  kube.GVR
}

// Kinds are the workload types of the report.
var Kinds = []Kind{
	{"Deployment", kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"}},
	{"StatefulSet", kube.GVR{Group: "apps", Version: "v1", Resource: "statefulsets"}},
	{"DaemonSet", kube.GVR{Group: "apps", Version: "v1", Resource: "daemonsets"}},
}

// KindOf returns the workload type of gvr.
func KindOf(gvr kube.GVR) (Kind, bool) {
	for _, k := range Kinds {
		if k.GVR == gvr {
			return k, true
		}
	}
	return Kind{}, false
}

// Row is one container of one workload.
type Row struct {
	Namespace string `json:"namespace"`
	Kind      string `json:"kind"`
	Name      string `json:"name"`
	Container string `json:"container"`
	// Init: a sidecar listed under initContainers.
	Init     bool      `json:"init,omitempty"`
	Replicas int64     `json:"replicas"`
	Current  Resources `json:"current"`
	Usage    Usage     `json:"usage"`
	Advice
}

func nestedMap(m map[string]any, path ...string) map[string]any {
	for _, k := range path {
		m, _ = m[k].(map[string]any)
	}
	return m
}

func number(v any) (int64, bool) {
	switch n := v.(type) {
	case json.Number:
		i, err := n.Int64()
		return i, err == nil
	case float64:
		return int64(n), true
	case int64:
		return n, true
	}
	return 0, false
}

// quantity reads a resource value as millicores (cpu) or bytes.
func quantity(m map[string]any, name string) int64 {
	v, ok := m[name]
	if !ok {
		return Unset
	}
	q, err := resource.ParseQuantity(fmt.Sprint(v))
	if err != nil {
		return Unset
	}
	if name == "cpu" {
		return q.MilliValue()
	}
	return q.Value()
}

// Rows are the containers (and sidecars) of one workload object with their
// advice.
func Rows(kind string, obj kube.Object, u Usages) []Row {
	return RowsWith(kind, obj, u, DefaultHeadroom)
}

// RowsWith is Rows with the given headroom (AdviseWith).
func RowsWith(kind string, obj kube.Object, u Usages, headroom float64) []Row {
	meta := nestedMap(obj, "metadata")
	ns, _ := meta["namespace"].(string)
	name, _ := meta["name"].(string)
	replicas := int64(1)
	if kind == "DaemonSet" {
		replicas, _ = number(nestedMap(obj, "status")["desiredNumberScheduled"])
	} else if n, ok := number(nestedMap(obj, "spec")["replicas"]); ok {
		replicas = n
	}
	spec := nestedMap(obj, "spec", "template", "spec")
	var out []Row
	for _, field := range []string{"containers", "initContainers"} {
		list, _ := spec[field].([]any)
		for _, e := range list {
			c, _ := e.(map[string]any)
			cname, _ := c["name"].(string)
			init := field == "initContainers"
			if cname == "" || (init && c["restartPolicy"] != "Always") {
				continue
			}
			req, lim := nestedMap(c, "resources", "requests"), nestedMap(c, "resources", "limits")
			r := Row{Namespace: ns, Kind: kind, Name: name, Container: cname, Init: init, Replicas: replicas,
				Current: Resources{CPUReq: quantity(req, "cpu"), CPULim: quantity(lim, "cpu"), MemReq: quantity(req, "memory"), MemLim: quantity(lim, "memory")}}
			r.Usage, _ = u.Get(Key{ns, kind, name, cname})
			r.Advice = AdviseWith(r.Current, r.Usage, headroom)
			out = append(out, r)
		}
	}
	return out
}

// CPUText writes millicores as the tables do: 250m.
func CPUText(v int64) string {
	if v == Unset {
		return "-"
	}
	return fmt.Sprintf("%dm", v)
}

// MemText writes bytes in Mi, rounded up.
func MemText(v int64) string {
	if v == Unset {
		return "-"
	}
	return fmt.Sprintf("%dMi", (v+mi-1)/mi)
}

// Describe writes the rows of one workload as text, for the assistant.
func (u Usages) Describe(rows []Row) string {
	s := Describe(u.Source, rows)
	if u.Missing != "" {
		s += "Note: " + u.Missing + ".\n"
	}
	return s
}

// Describe is the text of rows for the assistant.
func Describe(source string, rows []Row) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Right-sizing from %s (p95 and peak of the busiest pod). Rule: CPU request = p95 x %.2f rounded up to 5m (min 10m); memory request = max(p95 x %.2f, peak x 1.05) rounded up to 1Mi (min 16Mi); a memory limit is at least the request x 1.5; a CPU limit changes only when it is below the p95. A suggestion needs %dh of data.\n", source, 1+DefaultHeadroom, 1+DefaultHeadroom, MinHours)
	for _, r := range rows {
		fmt.Fprintf(&b, "container %s (%d replicas): request cpu %s mem %s, limit cpu %s mem %s. ",
			r.Container, r.Replicas, CPUText(r.Current.CPUReq), MemText(r.Current.MemReq), CPUText(r.Current.CPULim), MemText(r.Current.MemLim))
		if r.Status == StatusCollecting {
			fmt.Fprintf(&b, "Collecting data (%dh of %dh): no suggestion yet.\n", int(r.Usage.Hours), MinHours)
			continue
		}
		s := r.Suggested
		fmt.Fprintf(&b, "Used over %dh of data: cpu p95 %s, mem p95 %s, mem peak %s. Status %s. Suggested request cpu %s mem %s, limit cpu %s mem %s.",
			int(r.Usage.Hours), CPUText(r.Usage.CPUP95), MemText(r.Usage.MemP95), MemText(r.Usage.MemMax), r.Status,
			CPUText(s.CPUReq), MemText(s.MemReq), CPUText(s.CPULim), MemText(s.MemLim))
		if r.OOMRisk {
			b.WriteString(" Out-of-memory risk: the peak is above 90% of the memory limit.")
		}
		if r.Throttle {
			b.WriteString(" Throttling risk: the CPU limit is below the p95 of use.")
		}
		if r.CPUSave > 0 || r.MemSave > 0 {
			fmt.Fprintf(&b, " Saving over all replicas: cpu %s, mem %s.", CPUText(r.CPUSave*r.Replicas), MemText(r.MemSave*r.Replicas))
		}
		b.WriteByte('\n')
	}
	return b.String()
}
