package rightsizing

// The nodes of the sizing report: what each machine has, what the pods on it
// ask for, and what it uses over the window.

import (
	"context"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// NodeRes is the size of a machine: CPU in millicores, memory and disk in bytes.
type NodeRes struct {
	CPUMilli  int64 `json:"cpuMilli"`
	MemBytes  int64 `json:"memBytes"`
	DiskBytes int64 `json:"diskBytes"`
}

// CPUMem is a load: millicores and bytes.
type CPUMem struct {
	CPUMilli int64 `json:"cpuMilli"`
	MemBytes int64 `json:"memBytes"`
}

// NodeInfo is a node as the cluster lists it.
type NodeInfo struct {
	Name          string
	Roles         []string
	Zone          string
	InstanceType  string
	Ready         bool
	Unschedulable bool
	Capacity      NodeRes
	Allocatable   NodeRes
	// Addresses are the node's addresses and names, to match a metrics instance.
	Addresses []string
}

// NodeUse is what a machine used over the window.
type NodeUse struct {
	// Source is node-exporter, or cadvisor (the containers only).
	Source string `json:"source"`
	CPUP95 int64  `json:"cpuP95"`
	CPUMax int64  `json:"cpuMax"`
	MemP95 int64  `json:"memP95"`
	MemMax int64  `json:"memMax"`
}

// NodeRow is one node of the report.
type NodeRow struct {
	Name          string   `json:"name"`
	Roles         []string `json:"roles"`
	Zone          string   `json:"zone,omitempty"`
	InstanceType  string   `json:"instanceType,omitempty"`
	Ready         bool     `json:"ready"`
	Unschedulable bool     `json:"unschedulable,omitempty"`
	Capacity      NodeRes  `json:"capacity"`
	Allocatable   NodeRes  `json:"allocatable"`
	// Pods, Requests and Limits are what the pods on the node ask for; present
	// only when the report could read the pods of the whole cluster.
	Pods     *int     `json:"pods,omitempty"`
	Requests *CPUMem  `json:"requests,omitempty"`
	Limits   *CPUMem  `json:"limits,omitempty"`
	Usage    *NodeUse `json:"usage,omitempty"`
}

// NodeTotals sums the nodes. Workers are the machines counted as workers: the
// ones that are not control-plane nodes.
type NodeTotals struct {
	Count       int     `json:"count"`
	Workers     int     `json:"workers"`
	Capacity    NodeRes `json:"capacity"`
	Allocatable NodeRes `json:"allocatable"`
	Requests    CPUMem  `json:"requests"`
	Limits      CPUMem  `json:"limits"`
	// UsageP95 adds the p95 of every node; UsageMaxSum adds their maxima, which is
	// above the maximum of the sum (the peaks are not at the same time).
	UsageP95    CPUMem `json:"usageP95"`
	UsageMaxSum CPUMem `json:"usageMaxSum"`
}

// NodeSection is the nodes of a report.
type NodeSection struct {
	// Available is false when the person may not list nodes.
	Available bool   `json:"available"`
	Message   string `json:"message,omitempty"`
	// UsageAvailable is false without a Prometheus, or one with no node metrics.
	UsageAvailable bool       `json:"usageAvailable"`
	UsageMessage   string     `json:"usageMessage,omitempty"`
	UsageSource    string     `json:"usageSource,omitempty"`
	PodsKnown      bool       `json:"podsKnown"`
	PodsMessage    string     `json:"podsMessage,omitempty"`
	Rows           []NodeRow  `json:"rows"`
	Truncated      bool       `json:"truncated,omitempty"`
	Total          NodeTotals `json:"total"`
}

func labelOf(labels map[string]any, keys ...string) string {
	for _, k := range keys {
		if v, _ := labels[k].(string); v != "" {
			return v
		}
	}
	return ""
}

// ParseNode reads a node object.
func ParseNode(obj kube.Object) NodeInfo {
	meta := nestedMap(obj, "metadata")
	name, _ := meta["name"].(string)
	labels := nestedMap(obj, "metadata", "labels")
	n := NodeInfo{Name: name, Addresses: []string{name}}
	n.Zone = labelOf(labels, "topology.kubernetes.io/zone", "failure-domain.beta.kubernetes.io/zone")
	n.InstanceType = labelOf(labels, "node.kubernetes.io/instance-type", "beta.kubernetes.io/instance-type")
	for k := range labels {
		if role, ok := strings.CutPrefix(k, "node-role.kubernetes.io/"); ok && role != "" {
			n.Roles = append(n.Roles, role)
		}
	}
	if r := labelOf(labels, "kubernetes.io/role"); r != "" && !slices.Contains(n.Roles, r) {
		n.Roles = append(n.Roles, r)
	}
	slices.Sort(n.Roles)
	if len(n.Roles) == 0 {
		n.Roles = []string{}
	}
	n.Unschedulable, _ = nestedMap(obj, "spec")["unschedulable"].(bool)
	status := nestedMap(obj, "status")
	conds, _ := status["conditions"].([]any)
	for _, c := range conds {
		m, _ := c.(map[string]any)
		if m["type"] == "Ready" && m["status"] == "True" {
			n.Ready = true
		}
	}
	addrs, _ := status["addresses"].([]any)
	for _, a := range addrs {
		m, _ := a.(map[string]any)
		if s, _ := m["address"].(string); s != "" {
			n.Addresses = append(n.Addresses, s)
		}
	}
	res := func(m map[string]any) NodeRes {
		return NodeRes{CPUMilli: atLeast0(quantity(m, "cpu")), MemBytes: atLeast0(quantity(m, "memory")), DiskBytes: atLeast0(quantity(m, "ephemeral-storage"))}
	}
	n.Capacity, n.Allocatable = res(nestedMap(status, "capacity")), res(nestedMap(status, "allocatable"))
	return n
}

// PodLoad is what the containers of one pod ask for.
type PodLoad struct {
	Node             string
	Requests, Limits CPUMem
}

// ParsePod reads a pod: where it runs and what it asks for, counted as the
// scheduler counts it (the containers added up, an init container only when it
// is larger, a restartable init container as a sidecar, plus the overhead). A
// pod that is finished or not placed has no load (ok is false).
func ParsePod(obj kube.Object) (PodLoad, bool) {
	spec := nestedMap(obj, "spec")
	node, _ := spec["nodeName"].(string)
	phase, _ := nestedMap(obj, "status")["phase"].(string)
	if node == "" || phase == "Succeeded" || phase == "Failed" {
		return PodLoad{}, false
	}
	var req, lim CPUMem
	add := func(dst *CPUMem, r map[string]any) {
		dst.CPUMilli += atLeast0(quantity(r, "cpu"))
		dst.MemBytes += atLeast0(quantity(r, "memory"))
	}
	cs, _ := spec["containers"].([]any)
	for _, e := range cs {
		c, _ := e.(map[string]any)
		add(&req, effectiveMap(nestedMap(c, "resources", "requests"), nestedMap(c, "resources", "limits")))
		add(&lim, nestedMap(c, "resources", "limits"))
	}
	var initMaxReq, initMaxLim CPUMem
	ics, _ := spec["initContainers"].([]any)
	for _, e := range ics {
		c, _ := e.(map[string]any)
		r := effectiveMap(nestedMap(c, "resources", "requests"), nestedMap(c, "resources", "limits"))
		l := nestedMap(c, "resources", "limits")
		if c["restartPolicy"] == "Always" {
			add(&req, r)
			add(&lim, l)
			continue
		}
		var cr, cl CPUMem
		add(&cr, r)
		add(&cl, l)
		initMaxReq = CPUMem{max(initMaxReq.CPUMilli, cr.CPUMilli), max(initMaxReq.MemBytes, cr.MemBytes)}
		initMaxLim = CPUMem{max(initMaxLim.CPUMilli, cl.CPUMilli), max(initMaxLim.MemBytes, cl.MemBytes)}
	}
	req = CPUMem{max(req.CPUMilli, initMaxReq.CPUMilli), max(req.MemBytes, initMaxReq.MemBytes)}
	lim = CPUMem{max(lim.CPUMilli, initMaxLim.CPUMilli), max(lim.MemBytes, initMaxLim.MemBytes)}
	if oh := nestedMap(spec, "overhead"); oh != nil {
		add(&req, oh)
		add(&lim, oh)
	}
	return PodLoad{Node: node, Requests: req, Limits: lim}, true
}

// effectiveMap is the requests of a container, where a limit without a request
// is the request (what the scheduler counts).
func effectiveMap(req, lim map[string]any) map[string]any {
	out := map[string]any{}
	for _, k := range []string{"cpu", "memory"} {
		if v, ok := req[k]; ok {
			out[k] = v
		} else if v, ok := lim[k]; ok {
			out[k] = v
		}
	}
	return out
}

// hostOf is the host part of a metrics instance: "10.0.0.5:9100" is 10.0.0.5.
func hostOf(instance string) string {
	if h, _, err := net.SplitHostPort(instance); err == nil {
		return h
	}
	return strings.Trim(instance, "[]")
}

// BuildNodes joins the listed nodes with the pods on them and with their use. pods
// is nil when the pods of the whole cluster could not be read. scope names the
// source for the cache; q nil means there is no Prometheus.
func BuildNodes(ctx context.Context, col *Collector, scope string, q Query, infos []NodeInfo, pods []PodLoad, podsKnown bool, window time.Duration) (NodeSection, []string) {
	sec := NodeSection{Available: true, Rows: []NodeRow{}, PodsKnown: podsKnown}
	var notes []string
	if len(infos) > MaxNodes {
		infos, sec.Truncated = infos[:MaxNodes], true
	}
	if !podsKnown {
		sec.PodsMessage = "the pods of the whole cluster cannot be listed with your rights: requests and limits per node are not shown"
	}
	rows := make([]NodeRow, len(infos))
	byName := map[string]int{}
	for i, n := range infos {
		rows[i] = NodeRow{Name: n.Name, Roles: n.Roles, Zone: n.Zone, InstanceType: n.InstanceType, Ready: n.Ready,
			Unschedulable: n.Unschedulable, Capacity: n.Capacity, Allocatable: n.Allocatable}
		byName[n.Name] = i
		if podsKnown {
			zero, req, lim := 0, CPUMem{}, CPUMem{}
			rows[i].Pods, rows[i].Requests, rows[i].Limits = &zero, &req, &lim
		}
	}
	if podsKnown {
		for _, p := range pods {
			if i, ok := byName[p.Node]; ok {
				*rows[i].Pods++
				rows[i].Requests.CPUMilli += p.Requests.CPUMilli
				rows[i].Requests.MemBytes += p.Requests.MemBytes
				rows[i].Limits.CPUMilli += p.Limits.CPUMilli
				rows[i].Limits.MemBytes += p.Limits.MemBytes
			}
		}
	}
	if q == nil {
		sec.UsageMessage = NeedsPrometheus
	} else {
		sec.UsageAvailable = nodeUsage(ctx, col, scope, q, infos, rows, window, &sec, &notes)
	}
	sec.Rows = rows
	slices.SortStableFunc(sec.Rows, func(a, b NodeRow) int { return strings.Compare(a.Name, b.Name) })
	sec.Total = nodeTotals(sec.Rows)
	return sec, notes
}

// nodeUsage fills the use of the rows from node-exporter, else from cadvisor.
func nodeUsage(ctx context.Context, col *Collector, scope string, q Query, infos []NodeInfo, rows []NodeRow, window time.Duration, sec *NodeSection, notes *[]string) bool {
	for _, src := range []struct {
		name string
		q    NodeQueries
	}{{"node-exporter", BuildNodeExporterQueries(window)}, {"cadvisor", BuildCadvisorQueries(window)}} {
		got := map[string]*NodeUse{}
		results := []struct {
			expr string
			set  func(u *NodeUse, v float64)
		}{
			{src.q.CPUP95, func(u *NodeUse, v float64) { u.CPUP95 = int64(v + 0.5) }},
			{src.q.CPUMax, func(u *NodeUse, v float64) { u.CPUMax = int64(v + 0.5) }},
			{src.q.MemP95, func(u *NodeUse, v float64) { u.MemP95 = int64(v) }},
			{src.q.MemMax, func(u *NodeUse, v float64) { u.MemMax = int64(v) }},
		}
		// The four queries run at the same time.
		answers := make([][]Sample, len(results))
		errs := make([]error, len(results))
		var wg sync.WaitGroup
		for i, r := range results {
			wg.Add(1)
			go func() {
				defer wg.Done()
				answers[i], errs[i] = col.Do(ctx, scope, q, r.expr, reportFresh)
			}()
		}
		wg.Wait()
		failed := false
		for _, err := range errs {
			if err != nil {
				*notes = append(*notes, "nodes ("+src.name+"): "+err.Error())
				failed = true
				break
			}
		}
		for i, r := range results {
			if failed {
				break
			}
			for _, x := range answers[i] {
				if !okValue(x.Value) {
					continue
				}
				ni := matchNode(infos, src.q.Label, x.Labels[src.q.Label])
				if ni < 0 {
					continue
				}
				u := got[infos[ni].Name]
				if u == nil {
					u = &NodeUse{Source: src.name}
					got[infos[ni].Name] = u
				}
				r.set(u, x.Value)
			}
		}
		if failed {
			// A source that cannot answer is not tried again with the other one: the
			// same server failed.
			sec.UsageMessage = "the metrics source did not answer for the nodes"
			return false
		}
		if len(got) == 0 {
			continue
		}
		for i := range rows {
			rows[i].Usage = got[rows[i].Name]
		}
		sec.UsageSource = src.name
		if src.name == "cadvisor" {
			sec.UsageMessage = "no node-exporter found: use is what the containers on each node use, not the machine"
		}
		return true
	}
	sec.UsageMessage = "the metrics source has no node-exporter or kubelet metrics with a node label for these nodes"
	return false
}

// matchNode finds the node a series belongs to: by node name for the label
// "node", by name or address for the label "instance".
func matchNode(infos []NodeInfo, label, value string) int {
	if value == "" {
		return -1
	}
	host := value
	if label == "instance" {
		host = hostOf(value)
	}
	for i, n := range infos {
		if n.Name == host {
			return i
		}
	}
	if label == "instance" {
		for i, n := range infos {
			if slices.Contains(n.Addresses, host) {
				return i
			}
		}
	}
	return -1
}

func nodeTotals(rows []NodeRow) NodeTotals {
	var t NodeTotals
	for _, r := range rows {
		t.Count++
		if !slices.Contains(r.Roles, "control-plane") && !slices.Contains(r.Roles, "master") {
			t.Workers++
		}
		t.Capacity.CPUMilli += r.Capacity.CPUMilli
		t.Capacity.MemBytes += r.Capacity.MemBytes
		t.Capacity.DiskBytes += r.Capacity.DiskBytes
		t.Allocatable.CPUMilli += r.Allocatable.CPUMilli
		t.Allocatable.MemBytes += r.Allocatable.MemBytes
		t.Allocatable.DiskBytes += r.Allocatable.DiskBytes
		if r.Requests != nil {
			t.Requests.CPUMilli += r.Requests.CPUMilli
			t.Requests.MemBytes += r.Requests.MemBytes
		}
		if r.Limits != nil {
			t.Limits.CPUMilli += r.Limits.CPUMilli
			t.Limits.MemBytes += r.Limits.MemBytes
		}
		if r.Usage != nil {
			t.UsageP95.CPUMilli += r.Usage.CPUP95
			t.UsageP95.MemBytes += r.Usage.MemP95
			t.UsageMaxSum.CPUMilli += r.Usage.CPUMax
			t.UsageMaxSum.MemBytes += r.Usage.MemMax
		}
	}
	return t
}

// WorkersReport is the machines a load takes, for one machine size and one
// target utilisation.
type WorkersReport struct {
	VM          VMSpec  `json:"vm"`
	Utilisation float64 `json:"utilisation"`
	// ByCurrentRequests, BySuggestedRequests and ByP95 size the workloads' sums.
	ByCurrentRequests   Need `json:"byCurrentRequests"`
	BySuggestedRequests Need `json:"bySuggestedRequests"`
	ByP95               Need `json:"byP95"`
}

// Workers computes the machines for the totals of the workloads.
func Workers(vm VMSpec, util float64, t NSTotals) WorkersReport {
	return WorkersReport{
		VM: vm, Utilisation: util,
		ByCurrentRequests:   WorkersNeeded(vm, util, t.CPURequest, t.MemRequest),
		BySuggestedRequests: WorkersNeeded(vm, util, t.CPUSuggested, t.MemSuggested),
		ByP95:               WorkersNeeded(vm, util, t.CPUP95, t.MemP95),
	}
}
