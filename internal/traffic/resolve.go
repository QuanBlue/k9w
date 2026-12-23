package traffic

import (
	"encoding/json"
	"net"
	"net/netip"
	"regexp"
	"strings"

	"github.com/QuanBlue/k9w/internal/kube"
)

// WorkloadInfo is a Deployment, StatefulSet or DaemonSet listed with the
// caller's own Kubernetes identity.
type WorkloadInfo struct {
	Kind      NodeKind
	Namespace string
	Name      string
	PodLabels map[string]string
	// Ready and Desired count pods; nil when the object does not tell.
	Ready   *int
	Desired *int
}

// ServiceInfo is a Kubernetes Service listed with the caller's own identity.
type ServiceInfo struct {
	Namespace    string
	Name         string
	Type         string
	ExternalName string
	ClusterIPs   []string
	Selector     map[string]string
}

// ParseWorkload extracts WorkloadInfo from a raw Kubernetes workload object.
func ParseWorkload(kind NodeKind, obj kube.Object) WorkloadInfo {
	meta, _ := obj["metadata"].(map[string]any)
	ns, _ := meta["namespace"].(string)
	name, _ := meta["name"].(string)
	var labels map[string]string
	if spec, ok := obj["spec"].(map[string]any); ok {
		if tmpl, ok := spec["template"].(map[string]any); ok {
			if tmeta, ok := tmpl["metadata"].(map[string]any); ok {
				labels = stringMap(tmeta["labels"])
			}
		}
	}
	w := WorkloadInfo{Kind: kind, Namespace: ns, Name: name, PodLabels: labels}
	w.Ready, w.Desired = podCounts(kind, obj)
	return w
}

// podCounts reads ready and wanted pods. An absent readyReplicas is 0 (the API omits
// zeroes), an absent spec.replicas is 1 (the API default).
func podCounts(kind NodeKind, obj kube.Object) (ready, desired *int) {
	spec, _ := obj["spec"].(map[string]any)
	status, _ := obj["status"].(map[string]any)
	if status == nil {
		return nil, nil
	}
	var r, d int
	if kind == NodeDaemonSet {
		r, _ = intValue(status["numberReady"])
		d, _ = intValue(status["desiredNumberScheduled"])
	} else {
		var ok bool
		r, _ = intValue(status["readyReplicas"])
		if d, ok = intValue(spec["replicas"]); !ok {
			d = 1
		}
	}
	return &r, &d
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case int:
		return n, true
	case int64:
		return int(n), true
	case float64:
		return int(n), true
	case json.Number:
		i, err := n.Int64()
		return int(i), err == nil
	}
	return 0, false
}

// withPods fills the pod counts of nodes already filtered to the caller's scope.
func withPods(nodes []Node, workloads []WorkloadInfo) {
	byID := make(map[string]WorkloadInfo, len(workloads))
	for _, w := range workloads {
		byID[NodeID(w.Kind, w.Namespace, w.Name)] = w
	}
	for i := range nodes {
		if w, ok := byID[nodes[i].ID]; ok {
			nodes[i].Ready, nodes[i].Desired = w.Ready, w.Desired
		}
	}
}

// ParseService extracts ServiceInfo from a raw Kubernetes Service object.
func ParseService(obj kube.Object) ServiceInfo {
	meta, _ := obj["metadata"].(map[string]any)
	ns, _ := meta["namespace"].(string)
	name, _ := meta["name"].(string)
	spec, _ := obj["spec"].(map[string]any)
	svcType, _ := spec["type"].(string)
	extName, _ := spec["externalName"].(string)
	sel := stringMap(spec["selector"])
	var ips []string
	addIP := func(raw string) {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.EqualFold(raw, "None") {
			return
		}
		if addr, err := netip.ParseAddr(raw); err == nil {
			s := addr.String()
			for _, ex := range ips {
				if ex == s {
					return
				}
			}
			ips = append(ips, s)
		}
	}
	if cip, _ := spec["clusterIP"].(string); cip != "" {
		addIP(cip)
	}
	if list, ok := spec["clusterIPs"].([]any); ok {
		for _, item := range list {
			if s, ok := item.(string); ok {
				addIP(s)
			}
		}
	}
	return ServiceInfo{
		Namespace:    ns,
		Name:         name,
		Type:         svcType,
		ExternalName: extName,
		ClusterIPs:   ips,
		Selector:     sel,
	}
}

func stringMap(v any) map[string]string {
	m, ok := v.(map[string]any)
	if !ok || len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, val := range m {
		if s, ok := val.(string); ok {
			out[k] = s
		}
	}
	return out
}

type svcKey struct{ ns, name string }
type wlKey struct {
	kind NodeKind
	ns   string
	name string
}

// ClusterIndex resolves metric labels and peer addresses against the workloads
// and Services the caller was able to list.
type ClusterIndex struct {
	visible     map[string]bool
	workloads   map[wlKey]WorkloadInfo
	byNS        map[string][]WorkloadInfo
	services    map[svcKey]ServiceInfo
	byClusterIP map[string]ServiceInfo
}

// NewClusterIndex indexes workloads and services listed for the visible namespaces.
func NewClusterIndex(workloads []WorkloadInfo, services []ServiceInfo, visible map[string]bool) *ClusterIndex {
	idx := &ClusterIndex{
		visible:     visible,
		workloads:   make(map[wlKey]WorkloadInfo, len(workloads)),
		byNS:        map[string][]WorkloadInfo{},
		services:    make(map[svcKey]ServiceInfo, len(services)),
		byClusterIP: map[string]ServiceInfo{},
	}
	for _, w := range workloads {
		if !w.Kind.IsK8s() || w.Namespace == "" || w.Name == "" {
			continue
		}
		k := wlKey{w.Kind, w.Namespace, w.Name}
		idx.workloads[k] = w
		idx.byNS[w.Namespace] = append(idx.byNS[w.Namespace], w)
	}
	for _, s := range services {
		if s.Namespace == "" || s.Name == "" {
			continue
		}
		idx.services[svcKey{s.Namespace, s.Name}] = s
		for _, ip := range s.ClusterIPs {
			idx.byClusterIP[ip] = s
		}
	}
	return idx
}

// HasWorkload reports whether (kind, ns, name) exists in the listed workloads.
func (idx *ClusterIndex) HasWorkload(kind NodeKind, ns, name string) bool {
	if idx == nil {
		return false
	}
	_, ok := idx.workloads[wlKey{kind, ns, name}]
	return ok
}

// ResolveService maps a listed Service to the single workload its selector
// matches, to External for ExternalName Services, or to the Service itself when
// it has no selector or selects zero/multiple workloads.
func (idx *ClusterIndex) ResolveService(ns, name string) (Node, bool) {
	if idx == nil {
		return Node{}, false
	}
	svc, ok := idx.services[svcKey{ns, name}]
	if !ok {
		return Node{}, false
	}
	return idx.nodeForService(svc), true
}

func (idx *ClusterIndex) nodeForService(svc ServiceInfo) Node {
	if strings.EqualFold(svc.Type, "ExternalName") {
		return Node{ID: NodeID(NodeExternal, "", ""), Kind: NodeExternal, Traced: false}
	}
	if len(svc.Selector) > 0 {
		var matched []WorkloadInfo
		for _, w := range idx.byNS[svc.Namespace] {
			if matchesSelector(svc.Selector, w.PodLabels) {
				matched = append(matched, w)
			}
		}
		if len(matched) == 1 {
			w := matched[0]
			return Node{
				ID:        NodeID(w.Kind, w.Namespace, w.Name),
				Kind:      w.Kind,
				Namespace: w.Namespace,
				Name:      w.Name,
				Traced:    false,
			}
		}
	}
	return Node{
		ID:        NodeID(NodeService, svc.Namespace, svc.Name),
		Kind:      NodeService,
		Namespace: svc.Namespace,
		Name:      svc.Name,
		Traced:    false,
	}
}

func matchesSelector(sel, labels map[string]string) bool {
	if len(sel) == 0 || len(labels) < len(sel) {
		return false
	}
	for k, v := range sel {
		if labels[k] != v {
			return false
		}
	}
	return true
}

// ResolveTarget returns the node IDs that represent a focus/callers target
// (for a Service, both the Service ID and the workload it selects if unique).
func (idx *ClusterIndex) ResolveTarget(kind NodeKind, ns, name string) []string {
	primary := NodeID(kind, ns, name)
	if kind != NodeService || idx == nil {
		return []string{primary}
	}
	if n, ok := idx.ResolveService(ns, name); ok && n.ID != primary && n.Kind.IsK8s() {
		return []string{n.ID, primary}
	}
	return []string{primary}
}

// Regexes matching controller-generated ReplicaSet / Pod names to a Deployment.
const k8sNameChars = "bcdfghjklmnpqrstvwxz2456789"

var (
	reReplicaSetSuffix = regexp.MustCompile(`^(.+)-[` + k8sNameChars + `]{6,10}$`)
	reDeployPodSuffix  = regexp.MustCompile(`^(.+)-[` + k8sNameChars + `]{6,10}-[` + k8sNameChars + `]{5}$`)
)

// ResolveWorkloadLabel validates and checks explicit Kubernetes namespace and
// workload labels against the listed cluster objects.
//
// If ns is not in idx.visible, the K8s node is preserved so FilterScope can
// collapse it to OtherNamespaces (or drop the edge if both ends are hidden).
// If ns IS in idx.visible and the object no longer exists (deleted workload),
// it resolves to Unresolved.
func (idx *ClusterIndex) ResolveWorkloadLabel(rawKind, rawNS, rawName string, traced bool) (Node, bool) {
	ns := cleanLabel(rawNS, MaxLabelLen)
	name := cleanLabel(rawName, MaxLabelLen)
	if ns == "" || !kube.ValidNamespace(ns) || !kube.ValidName(name) {
		return Node{}, false
	}
	kind := parseWorkloadKind(rawKind)
	if idx == nil {
		if kind == "" {
			return Node{}, false
		}
		return Node{ID: NodeID(kind, ns, name), Kind: kind, Namespace: ns, Name: name, Traced: traced}, true
	}
	if !idx.visible[ns] {
		// Hidden namespace: keep the K8s identity only for FilterScope to collapse or drop.
		if kind == "" {
			kind = NodeDeployment
		}
		return Node{ID: NodeID(kind, ns, name), Kind: kind, Namespace: ns, Name: name, Traced: traced}, true
	}
	if kind != "" {
		if idx.HasWorkload(kind, ns, name) {
			return Node{ID: NodeID(kind, ns, name), Kind: kind, Namespace: ns, Name: name, Traced: traced}, true
		}
		// Workload in a visible namespace was deleted (not found in live objects).
		rawHint := ns + "/" + name
		return Node{ID: NodeID(NodeUnresolved, "", rawHint), Kind: NodeUnresolved, Name: rawHint, Traced: false}, true
	}
	// OBI may report owner type ReplicaSet or Pod: map to a live Deployment if matched.
	if strings.EqualFold(rawKind, "ReplicaSet") {
		if m := reReplicaSetSuffix.FindStringSubmatch(name); len(m) == 2 && idx.HasWorkload(NodeDeployment, ns, m[1]) {
			return Node{ID: NodeID(NodeDeployment, ns, m[1]), Kind: NodeDeployment, Namespace: ns, Name: m[1], Traced: traced}, true
		}
	}
	if strings.EqualFold(rawKind, "Pod") {
		if m := reDeployPodSuffix.FindStringSubmatch(name); len(m) == 2 && idx.HasWorkload(NodeDeployment, ns, m[1]) {
			return Node{ID: NodeID(NodeDeployment, ns, m[1]), Kind: NodeDeployment, Namespace: ns, Name: m[1], Traced: traced}, true
		}
	}
	rawHint := ns + "/" + name
	return Node{ID: NodeID(NodeUnresolved, "", rawHint), Kind: NodeUnresolved, Name: rawHint, Traced: false}, true
}

func parseWorkloadKind(raw string) NodeKind {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "deployment":
		return NodeDeployment
	case "statefulset":
		return NodeStatefulSet
	case "daemonset":
		return NodeDaemonSet
	default:
		return ""
	}
}

// knownExternalKinds maps safe well-known database/cache/queue product names
// to display names for External nodes. Raw hostnames and IPs are never included.
var knownExternalKinds = map[string]string{
	"mariadb":       "MariaDB",
	"mysql":         "MySQL",
	"postgres":      "PostgreSQL",
	"postgresql":    "PostgreSQL",
	"redis":         "Redis",
	"memcached":     "Memcached",
	"mongodb":       "MongoDB",
	"mongo":         "MongoDB",
	"kafka":         "Kafka",
	"rabbitmq":      "RabbitMQ",
	"amqp":          "RabbitMQ",
	"nats":          "NATS",
	"elasticsearch": "Elasticsearch",
	"opensearch":    "OpenSearch",
	"cassandra":     "Cassandra",
	"clickhouse":    "ClickHouse",
	"mssql":         "MSSQL",
	"sqlserver":     "MSSQL",
	"oracle":        "Oracle",
	"dynamodb":      "DynamoDB",
	"cockroachdb":   "CockroachDB",
}

// ResolveAddress resolves a virtual-node or untraced peer address according to
// section 5: ClusterIP -> Services; name.namespace[.svc...] -> Services;
// short name in callerNS -> Services; external host/IP -> External (no address);
// otherwise Unresolved.
func (idx *ClusterIndex) ResolveAddress(rawAddr, callerNS string, edgeKind EdgeKind) Node {
	addr := cleanLabel(rawAddr, MaxAddrLen)
	if addr == "" {
		return Node{ID: NodeID(NodeUnresolved, "", ""), Kind: NodeUnresolved, Traced: false}
	}
	host := stripPort(addr)
	hostLower := strings.ToLower(strings.TrimSuffix(host, "."))

	// 1. IP address: match ClusterIP of a visible Service, else External (never expose raw IP).
	if ip, err := netip.ParseAddr(hostLower); err == nil {
		if idx != nil {
			if svc, ok := idx.byClusterIP[ip.String()]; ok {
				return idx.nodeForService(svc)
			}
		}
		return Node{ID: NodeID(NodeExternal, "", ""), Kind: NodeExternal, Traced: false}
	}

	// 2. Kubernetes Service DNS: <svc>.<ns>.svc[.domain] or <pod>.<svc>.<ns>.svc[.domain].
	parts := strings.Split(hostLower, ".")
	if len(parts) >= 3 && parts[2] == "svc" && kube.ValidName(parts[0]) && kube.ValidNamespace(parts[1]) {
		return idx.resolveSvcInNamespace(parts[1], parts[0])
	}
	if len(parts) >= 4 && parts[3] == "svc" && kube.ValidName(parts[1]) && kube.ValidNamespace(parts[2]) {
		return idx.resolveSvcInNamespace(parts[2], parts[1])
	}

	// 3. Two-part <svc>.<ns>: match ONLY if it exists in listed Services (avoids confusing example.com).
	if len(parts) == 2 && kube.ValidName(parts[0]) && kube.ValidNamespace(parts[1]) {
		if idx != nil {
			if n, ok := idx.ResolveService(parts[1], parts[0]); ok {
				return n
			}
		}
		return Node{ID: NodeID(NodeExternal, "", ""), Kind: NodeExternal, Traced: false}
	}

	// 4. Short name (no dots): look up ONLY in the caller's own namespace.
	if len(parts) == 1 {
		if callerNS != "" && kube.ValidName(hostLower) && idx != nil {
			if n, ok := idx.ResolveService(callerNS, hostLower); ok {
				return n
			}
		}
		if edgeKind == EdgeDatabase || edgeKind == EdgeMessaging {
			if disp, ok := knownExternalKinds[hostLower]; ok {
				return Node{ID: NodeID(NodeExternal, "", disp), Kind: NodeExternal, Name: disp, Traced: false}
			}
		}
		return Node{ID: NodeID(NodeUnresolved, "", addr), Kind: NodeUnresolved, Name: addr, Traced: false}
	}

	// 5. Multi-label FQDN outside .svc: treat as External (address never shown).
	return Node{ID: NodeID(NodeExternal, "", ""), Kind: NodeExternal, Traced: false}
}

func (idx *ClusterIndex) resolveSvcInNamespace(ns, svc string) Node {
	if idx != nil && !idx.visible[ns] {
		// Service explicitly addressed in a namespace the caller cannot see:
		// keep as a K8s node in ns so FilterScope turns it into OtherNamespaces
		// (or drops it if the other end is also hidden). Never leaks its name.
		return Node{ID: NodeID(NodeService, ns, svc), Kind: NodeService, Namespace: ns, Name: svc, Traced: false}
	}
	if idx != nil {
		if n, ok := idx.ResolveService(ns, svc); ok {
			return n
		}
	}
	hint := ns + "/" + svc
	return Node{ID: NodeID(NodeUnresolved, "", hint), Kind: NodeUnresolved, Name: hint, Traced: false}
}

// stripPort strips :port from host:port or [ipv6]:port while leaving bare IPs intact.
func stripPort(raw string) string {
	// Reject scheme prefixes if a peer attribute included one (e.g. "http://host:80/path").
	if i := strings.Index(raw, "://"); i >= 0 {
		raw = raw[i+3:]
	}
	if i := strings.IndexByte(raw, '/'); i >= 0 {
		raw = raw[:i]
	}
	if h, _, err := net.SplitHostPort(raw); err == nil {
		return h
	}
	return strings.Trim(raw, "[]")
}
