package kube

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/api/resource"
)

// Pod and node lists carry the full object so that requests, limits and
// allocatable can be read. Each object is reduced to the integers below
// while its page is decoded and is not kept.

// Unset marks a request, limit or GPU count that is not set.
const Unset = -1

// PodInfo holds a pod's summed container requests and limits: CPU in
// millicores, memory in bytes, Unset when not set.
type PodInfo struct {
	CPUReq, CPULim, MemReq, MemLim int64
}

// NodeInfo holds what the nodes table needs from a node object.
type NodeInfo struct {
	CPUAlloc, MemAlloc int64 // millicores, bytes
	GPUAlloc, GPUCap   int64 // Unset when the node has no GPU resource
	Roles              string
	Taints             int
}

// Page sizes for lists that carry full objects (a pod is a few KiB, a node
// with its image list tens of KiB); a page is buffered whole while decoded.
const (
	podPageSize  = 100
	nodePageSize = 50
)

var (
	podsGVR  = GVR{Version: "v1", Resource: "pods"}
	nodesGVR = GVR{Version: "v1", Resource: "nodes"}
)

// WithObjects reports whether lists of gvr fill Row.Pod or Row.Node.
func WithObjects(gvr GVR) bool { return gvr == podsGVR || gvr == nodesGVR }

type quantities map[string]resource.Quantity

type resources struct {
	Requests quantities `json:"requests"`
	Limits   quantities `json:"limits"`
}

type container struct {
	RestartPolicy string    `json:"restartPolicy"`
	Resources     resources `json:"resources"`
}

type podObject struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     struct {
		Containers     []container `json:"containers"`
		InitContainers []container `json:"initContainers"`
		Resources      *resources  `json:"resources"` // pod-level resources
	} `json:"spec"`
}

type nodeObject struct {
	Metadata struct {
		ObjectMeta
		Labels map[string]string `json:"labels"`
	} `json:"metadata"`
	Spec struct {
		Taints []struct{} `json:"taints"`
	} `json:"spec"`
	Status struct {
		Allocatable quantities `json:"allocatable"`
		Capacity    quantities `json:"capacity"`
	} `json:"status"`
}

// jobObject is the metadata of a Job row, owners included.
type jobObject struct {
	Metadata struct {
		ObjectMeta
		OwnerReferences []struct {
			UID        string `json:"uid"`
			Controller bool   `json:"controller"`
		} `json:"ownerReferences"`
	} `json:"metadata"`
}

// object is an embedded object that reduces itself into a Row.
type object interface {
	reduce(r *Row)
}

func (o *podObject) reduce(r *Row) {
	r.Object.Metadata = o.Metadata
	pi := podInfo(o)
	r.Pod = &pi
}

// PVsGVR is the PersistentVolume resource. Its table rows carry the namespace
// of the claim (Row.ClaimNamespace), so the volumes of protected namespaces can
// be hidden.
var PVsGVR = GVR{Version: "v1", Resource: "persistentvolumes"}

type pvObject struct {
	Metadata ObjectMeta `json:"metadata"`
	Spec     struct {
		ClaimRef *struct {
			Namespace string `json:"namespace"`
			Name      string `json:"name"`
		} `json:"claimRef"`
	} `json:"spec"`
}

func (o *pvObject) reduce(r *Row) {
	r.Object.Metadata = o.Metadata
	if o.Spec.ClaimRef != nil {
		r.ClaimNamespace = o.Spec.ClaimRef.Namespace
		r.ClaimName = o.Spec.ClaimRef.Name
	}
}

// ClaimName is the name of the claim a PersistentVolume object is bound to,
// "" when none.
func ClaimName(obj map[string]any) string {
	spec, _ := obj["spec"].(map[string]any)
	cr, _ := spec["claimRef"].(map[string]any)
	n, _ := cr["name"].(string)
	return n
}

// ClaimNamespace is the namespace of the claim a PersistentVolume object is
// bound to, "" when none.
func ClaimNamespace(obj map[string]any) string {
	spec, _ := obj["spec"].(map[string]any)
	cr, _ := spec["claimRef"].(map[string]any)
	ns, _ := cr["namespace"].(string)
	return ns
}

func (o *jobObject) reduce(r *Row) {
	r.Object.Metadata = o.Metadata.ObjectMeta
	for _, ref := range o.Metadata.OwnerReferences {
		if ref.Controller {
			r.Controller = ref.UID
		}
	}
}

func (o *nodeObject) reduce(r *Row) {
	r.Object.Metadata = o.Metadata.ObjectMeta
	ni := nodeInfo(o)
	r.Node = &ni
}

// podInfo sums requests and limits over the regular containers and the
// sidecars (init containers with restartPolicy Always), which run beside
// them. Other init containers are left out, as k9s does. A limit is Unset
// when any counted container lacks it; a request is Unset when none sets it.
// Pod-level resources, when set, take precedence.
func podInfo(p *podObject) PodInfo {
	var cs []*container
	for i := range p.Spec.Containers {
		cs = append(cs, &p.Spec.Containers[i])
	}
	for i := range p.Spec.InitContainers {
		if p.Spec.InitContainers[i].RestartPolicy == "Always" {
			cs = append(cs, &p.Spec.InitContainers[i])
		}
	}
	sum := func(name string, req bool) int64 {
		total, seen := int64(0), false
		for _, c := range cs {
			m := c.Resources.Limits
			if req {
				m = c.Resources.Requests
			}
			q, ok := m[name]
			if !ok {
				if !req {
					return Unset
				}
				continue
			}
			total += amount(name, q)
			seen = true
		}
		if !seen {
			return Unset
		}
		return total
	}
	pi := PodInfo{
		CPUReq: sum("cpu", true), CPULim: sum("cpu", false),
		MemReq: sum("memory", true), MemLim: sum("memory", false),
	}
	if pr := p.Spec.Resources; pr != nil {
		set := func(dst *int64, m quantities, name string) {
			if q, ok := m[name]; ok {
				*dst = amount(name, q)
			}
		}
		set(&pi.CPUReq, pr.Requests, "cpu")
		set(&pi.CPULim, pr.Limits, "cpu")
		set(&pi.MemReq, pr.Requests, "memory")
		set(&pi.MemLim, pr.Limits, "memory")
	}
	return pi
}

// amount is millicores for cpu and the plain value (bytes, counts) otherwise.
func amount(name string, q resource.Quantity) int64 {
	if name == "cpu" {
		return q.MilliValue()
	}
	return q.Value()
}

func nodeInfo(n *nodeObject) NodeInfo {
	a, c := n.Status.Allocatable, n.Status.Capacity
	ni := NodeInfo{
		CPUAlloc: Unset, MemAlloc: Unset,
		GPUAlloc: gpus(a), GPUCap: gpus(c),
		Roles:  Roles(n.Metadata.Labels),
		Taints: len(n.Spec.Taints),
	}
	if q, ok := a["cpu"]; ok {
		ni.CPUAlloc = q.MilliValue()
	}
	if q, ok := a["memory"]; ok {
		ni.MemAlloc = q.Value()
	}
	return ni
}

// IsGPU reports whether an extended resource name counts as a GPU:
// "<vendor>/gpu" (nvidia.com/gpu, amd.com/gpu) or a "gpu.<vendor>" domain
// (gpu.intel.com/i915, gpu.intel.com/xe).
func IsGPU(name string) bool {
	domain, res, ok := strings.Cut(name, "/")
	return ok && domain != "" && res != "" && (res == "gpu" || strings.HasPrefix(domain, "gpu."))
}

func gpus(m quantities) int64 {
	total, seen := int64(0), false
	for name, q := range m {
		if IsGPU(name) {
			total += q.Value()
			seen = true
		}
	}
	if !seen {
		return Unset
	}
	return total
}

// Roles returns the node roles from node-role.kubernetes.io/<role> labels
// (and the older kubernetes.io/role), sorted and comma-joined, or "<none>".
func Roles(labels map[string]string) string {
	var roles []string
	for k, v := range labels {
		if r, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok && r != "" {
			roles = append(roles, r)
		} else if k == "kubernetes.io/role" && v != "" {
			roles = append(roles, v)
		}
	}
	if len(roles) == 0 {
		return "<none>"
	}
	slices.Sort(roles)
	return strings.Join(slices.Compact(roles), ",")
}

// objRow and objTable decode a Table whose rows embed full objects of type T.
type objRow[T any] struct {
	Cells  []json.RawMessage `json:"cells"`
	Object T                 `json:"object"`
}

type objTable[T any] struct {
	Kind     string `json:"kind"`
	Metadata struct {
		ResourceVersion string `json:"resourceVersion"`
		Continue        string `json:"continue"`
	} `json:"metadata"`
	Columns []Column    `json:"columnDefinitions"`
	Rows    []objRow[T] `json:"rows"`
}

func reduceRows[T any, P interface {
	*T
	object
}](in []objRow[T]) []Row {
	out := make([]Row, len(in))
	for i := range in {
		out[i].Cells = in[i].Cells
		P(&in[i].Object).reduce(&out[i])
	}
	return out
}

func toTable[T any, P interface {
	*T
	object
}](t *objTable[T]) *Table {
	out := &Table{Kind: t.Kind, Columns: t.Columns, Rows: reduceRows[T, P](t.Rows)}
	out.Metadata.ResourceVersion = t.Metadata.ResourceVersion
	out.Metadata.Continue = t.Metadata.Continue
	return out
}

// Usage is measured or allocatable CPU (millicores) and memory (bytes).
type Usage struct{ CPU, Mem int64 }

// metricsSelectors keeps the label selector and the field selector when
// metrics-server supports it (metadata.name and metadata.namespace only).
func metricsSelectors(sel Selectors) Selectors {
	out := Selectors{Label: sel.Label}
	if sel.Field == "" {
		return out
	}
	for term := range strings.SplitSeq(sel.Field, ",") {
		key := strings.TrimSpace(term)
		if i := strings.IndexAny(key, "!="); i >= 0 {
			key = strings.TrimSpace(key[:i])
		}
		if key != "metadata.name" && key != "metadata.namespace" {
			return out
		}
	}
	out.Field = sel.Field
	return out
}

type usageQ struct {
	CPU    resource.Quantity `json:"cpu"`
	Memory resource.Quantity `json:"memory"`
}

func (u usageQ) usage() Usage { return Usage{CPU: u.CPU.MilliValue(), Mem: u.Memory.Value()} }

// PodMetrics returns current pod usage from metrics.k8s.io, summed over
// containers and keyed by "namespace/name".
func (c *Client) PodMetrics(ctx context.Context, ns string, sel Selectors) (map[string]Usage, error) {
	q := url.Values{}
	metricsSelectors(sel).apply(q)
	p := []string{"apis", "metrics.k8s.io", "v1beta1"}
	if ns != "" {
		p = append(p, "namespaces", ns)
	}
	out := map[string]Usage{}
	err := getItems(ctx, c, append(p, "pods"), q, "application/json", func(dec *json.Decoder) error {
		var it struct {
			Metadata struct {
				Name      string `json:"name"`
				Namespace string `json:"namespace"`
			} `json:"metadata"`
			Containers []struct {
				Usage usageQ `json:"usage"`
			} `json:"containers"`
		}
		if err := dec.Decode(&it); err != nil {
			return err
		}
		// Sum the quantities, then round once, as kubectl top does.
		var sum usageQ
		for _, ct := range it.Containers {
			sum.CPU.Add(ct.Usage.CPU)
			sum.Memory.Add(ct.Usage.Memory)
		}
		out[it.Metadata.Namespace+"/"+it.Metadata.Name] = sum.usage()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// NodeMetrics returns current node usage from metrics.k8s.io by node name.
func (c *Client) NodeMetrics(ctx context.Context, sel Selectors) (map[string]Usage, error) {
	q := url.Values{}
	metricsSelectors(sel).apply(q)
	out := map[string]Usage{}
	err := getItems(ctx, c, []string{"apis", "metrics.k8s.io", "v1beta1", "nodes"}, q, "application/json", func(dec *json.Decoder) error {
		var it struct {
			Metadata struct {
				Name string `json:"name"`
			} `json:"metadata"`
			Usage usageQ `json:"usage"`
		}
		if err := dec.Decode(&it); err != nil {
			return err
		}
		out[it.Metadata.Name] = it.Usage.usage()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

// NodeAllocatable returns allocatable CPU and memory by node name.
func (c *Client) NodeAllocatable(ctx context.Context) (map[string]Usage, error) {
	out := map[string]Usage{}
	cont := ""
	for {
		t, err := c.ListTable(ctx, nodesGVR, "", Selectors{}, cont)
		if err != nil {
			return nil, err
		}
		for _, r := range t.Rows {
			if r.Node != nil && r.Node.CPUAlloc != Unset && r.Node.MemAlloc != Unset {
				out[r.Meta().Name] = Usage{CPU: r.Node.CPUAlloc, Mem: r.Node.MemAlloc}
			}
		}
		if cont = t.Metadata.Continue; cont == "" {
			return out, nil
		}
	}
}

// NodePods counts non-terminated pods per node across all namespaces. It
// lists Table cells only (no objects) and reads the Node column.
func (c *Client) NodePods(ctx context.Context) (map[string]int, error) {
	return c.NodePodsExcept(ctx, nil)
}

// NodePodsExcept is NodePods without the pods hide reports (by namespace and
// name: protected namespaces and k9w's own pods, for a user who must not learn
// what runs there). With hide set the rows carry their metadata so that the
// namespace and name are known.
func (c *Client) NodePodsExcept(ctx context.Context, hide func(ns, name string) bool) (map[string]int, error) {
	out := map[string]int{}
	cont := ""
	for {
		var t struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Columns []Column `json:"columnDefinitions"`
			Rows    []struct {
				Cells  []json.RawMessage `json:"cells"`
				Object struct {
					Metadata struct {
						Namespace string `json:"namespace"`
						Name      string `json:"name"`
					} `json:"metadata"`
				} `json:"object"`
			} `json:"rows"`
		}
		include := "None"
		if hide != nil {
			include = "Metadata"
		}
		q := url.Values{
			"includeObject": {include},
			"fieldSelector": {"status.phase!=Succeeded,status.phase!=Failed"},
			"limit":         {strconv.Itoa(PageSize)},
		}
		if cont != "" {
			q.Set("continue", cont)
		}
		if err := getJSON(ctx, c, podsGVR.path(""), q, acceptTable, &t); err != nil {
			return nil, err
		}
		col := slices.IndexFunc(t.Columns, func(c Column) bool { return strings.EqualFold(c.Name, "Node") })
		if col < 0 {
			return nil, errNoTable
		}
		for _, r := range t.Rows {
			if hide != nil && hide(r.Object.Metadata.Namespace, r.Object.Metadata.Name) {
				continue
			}
			var node string
			if col < len(r.Cells) && json.Unmarshal(r.Cells[col], &node) == nil && node != "" && node != "<none>" {
				out[node]++
			}
		}
		if cont = t.Metadata.Continue; cont == "" {
			return out, nil
		}
	}
}
