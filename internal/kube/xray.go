package kube

// XRay builds the tree of k9s ":xray": a workload, what it owns down to the
// containers, and the ConfigMaps, Secrets, PersistentVolumeClaims and
// ServiceAccount its pods name. Every read is the caller's own (impersonated),
// and the referenced objects are never read at all: their names come from the
// pod spec, so no value of a Secret can appear.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
)

// Bounds of one tree.
const (
	maxXRayRoots = 200
	maxXRayNodes = 3000
)

// XRayNode is one line of the tree. Resource is empty for lines that are not
// objects of their own (containers, notes).
type XRayNode struct {
	Kind     string      `json:"kind"`
	Group    string      `json:"group,omitempty"`
	Version  string      `json:"version,omitempty"`
	Resource string      `json:"resource,omitempty"`
	NS       string      `json:"ns,omitempty"`
	Name     string      `json:"name"`
	Status   string      `json:"status,omitempty"`
	Children []*XRayNode `json:"children,omitempty"`
}

// XRayTree is the answer of one xray.
type XRayTree struct {
	Nodes []*XRayNode `json:"nodes"`
	// Truncated: the tree or one of its lists was cut at its limit.
	Truncated bool `json:"truncated,omitempty"`
}

var (
	deploymentsGVR  = GVR{"apps", "v1", "deployments"}
	statefulSetsGVR = GVR{"apps", "v1", "statefulsets"}
	daemonSetsGVR   = GVR{"apps", "v1", "daemonsets"}
	replicaSetsGVR  = GVR{"apps", "v1", "replicasets"}
	cronJobsGVR     = GVR{"batch", "v1", "cronjobs"}
	servicesGVR     = GVR{"", "v1", "services"}
)

var xrayKinds = map[GVR]string{
	deploymentsGVR: "Deployment", statefulSetsGVR: "StatefulSet", daemonSetsGVR: "DaemonSet",
	replicaSetsGVR: "ReplicaSet", jobsGVR: "Job", cronJobsGVR: "CronJob",
	podsGVR: "Pod", servicesGVR: "Service",
}

// XRayable reports whether gvr can be the root of an xray.
func XRayable(gvr GVR) bool { _, ok := xrayKinds[gvr]; return ok }

type xrayRef struct{ kind, resource, name string }

// xrayObj is the part of an object the tree needs; the object itself is dropped.
type xrayObj struct {
	ns, name, uid string
	owners        []string
	labels        map[string]string
	selector      map[string]string // services
	status        string
	idle          bool // a ReplicaSet without pods
	containers    []*XRayNode
	refs          []xrayRef // of the pod spec, or of the pod template
}

type xrayList struct {
	objs []*xrayObj
	err  error
	// byOwner and byNS index objs once.
	byOwner map[string][]*xrayObj
	byNS    map[string][]*xrayObj
}

type xrayBuilder struct {
	ctx context.Context
	c   *Client
	ns  string
	// nss, when set, are the namespaces an all-namespace tree reads, one list
	// each (an account limited to namespaces may not list across all of them).
	nss   []string
	hide  func(ns, name string) bool
	lists map[GVR]*xrayList
	nodes int
	cut   bool
}

// XRay returns the tree of the object name of gvr in ns, or, with an empty
// name, of every object of gvr in ns ("" = all namespaces). hide reports the
// objects (namespace and name) the reader must not learn about; nil hides none. A related list
// the reader may not read is a line saying so.
func (c *Client) XRay(ctx context.Context, gvr GVR, ns, name string, hide func(ns, name string) bool) (*XRayTree, error) {
	return c.xray(&xrayBuilder{ctx: ctx, c: c, ns: ns, hide: hide, lists: map[GVR]*xrayList{}}, gvr, name)
}

// XRayIn is the all-namespace tree of every object of gvr for an account limited
// to the namespaces nss: each list is read per namespace and merged, as the
// lists of the page do, so nothing is asked across all namespaces and no other
// namespace shows (D5 of the authorization test). No namespaces: an empty tree.
func (c *Client) XRayIn(ctx context.Context, gvr GVR, nss []string, hide func(ns, name string) bool) (*XRayTree, error) {
	if nss == nil {
		nss = []string{}
	}
	return c.xray(&xrayBuilder{ctx: ctx, c: c, nss: nss, hide: hide, lists: map[GVR]*xrayList{}}, gvr, "")
}

func (c *Client) xray(b *xrayBuilder, gvr GVR, name string) (*XRayTree, error) {
	if !XRayable(gvr) {
		return nil, &StatusError{Code: 400, Reason: "BadRequest", Message: "xray is not available for " + gvr.Resource}
	}
	ctx, ns := b.ctx, b.ns
	var roots []*xrayObj
	if name != "" {
		obj, err := c.GetObject(ctx, gvr, ns, name)
		if err != nil {
			return nil, err
		}
		roots = []*xrayObj{reduceXRay(gvr, obj)}
	} else {
		l := b.list(gvr)
		if l.err != nil {
			return nil, l.err
		}
		roots = slices.Clone(l.objs)
		slices.SortFunc(roots, compareXRay)
		if len(roots) > maxXRayRoots {
			roots, b.cut = roots[:maxXRayRoots], true
		}
	}
	t := &XRayTree{Nodes: []*XRayNode{}}
	for _, o := range roots {
		if n := b.node(gvr, o); n != nil {
			t.Nodes = append(t.Nodes, n)
		}
	}
	t.Truncated = b.cut
	return t, nil
}

func compareXRay(a, b *xrayObj) int {
	return cmp.Or(strings.Compare(a.ns, b.ns), strings.Compare(a.name, b.name))
}

// list reads gvr once per tree, in the namespace of the xray.
func (b *xrayBuilder) list(gvr GVR) *xrayList {
	if l := b.lists[gvr]; l != nil {
		return l
	}
	l := &xrayList{byOwner: map[string][]*xrayObj{}, byNS: map[string][]*xrayObj{}}
	b.lists[gvr] = l
	seen := 0
	each := func(ns string) error {
		return b.c.EachObject(b.ctx, gvr, ns, Selectors{}, maxListItems-seen, func(obj Object) {
			seen++
			o := reduceXRay(gvr, obj)
			if b.hide != nil && b.hide(o.ns, o.name) || b.nss != nil && !slices.Contains(b.nss, o.ns) {
				return
			}
			l.objs = append(l.objs, o)
		})
	}
	if b.nss == nil {
		l.err = each(b.ns)
	} else {
		for _, ns := range b.nss {
			if seen >= maxListItems {
				break
			}
			if l.err = each(ns); l.err != nil {
				break
			}
		}
	}
	if seen >= maxListItems {
		b.cut = true
	}
	slices.SortFunc(l.objs, compareXRay)
	for _, o := range l.objs {
		for _, u := range o.owners {
			l.byOwner[u] = append(l.byOwner[u], o)
		}
		l.byNS[o.ns] = append(l.byNS[o.ns], o)
	}
	return l
}

// take counts one line; false once the tree is full.
func (b *xrayBuilder) take() bool {
	if b.nodes >= maxXRayNodes {
		b.cut = true
		return false
	}
	b.nodes++
	return true
}

// add appends one line that is not an object.
func (b *xrayBuilder) add(n *XRayNode, kind, name, status string) {
	if b.take() {
		n.Children = append(n.Children, &XRayNode{Kind: kind, Name: name, Status: status})
	}
}

// owned appends the objects of gvr that o owns, or a line saying why it cannot.
// found counts the lines of objects added, -1 when they cannot be listed.
func (b *xrayBuilder) owned(n *XRayNode, gvr GVR, o *xrayObj) (found int) {
	l := b.list(gvr)
	if l.err != nil {
		b.add(n, "Note", cannotList(gvr, l.err), "")
		return -1
	}
	idle := 0
	for _, child := range l.byOwner[o.uid] {
		if child.ns != o.ns {
			continue // an owner reference never crosses namespaces
		}
		// A ReplicaSet without pods is counted, and carries nothing.
		if child.idle && len(b.list(podsGVR).byOwner[child.uid]) == 0 {
			idle++
			continue
		}
		found++
		if c := b.node(gvr, child); c != nil {
			n.Children = append(n.Children, c)
		}
	}
	if idle > 0 {
		b.add(n, "Note", fmt.Sprintf("%d earlier ReplicaSet(s) without pods", idle), "")
	}
	return found
}

func cannotList(gvr GVR, err error) string {
	if se, ok := AsStatus(err); ok && se.Code == 403 {
		return "no access to " + gvr.Resource
	}
	return "cannot list " + gvr.Resource
}

func (b *xrayBuilder) node(gvr GVR, o *xrayObj) *XRayNode {
	if (b.hide != nil && b.hide(o.ns, o.name)) || !b.take() {
		return nil
	}
	n := &XRayNode{
		Kind: xrayKinds[gvr], Group: gvr.Group, Version: gvr.Version, Resource: gvr.Resource,
		NS: o.ns, Name: o.name, Status: o.status,
	}
	found := 0
	switch gvr {
	case podsGVR:
		for _, c := range o.containers {
			if b.take() {
				n.Children = append(n.Children, c)
			}
		}
		b.refs(n, o)
		return n
	case deploymentsGVR:
		found = b.owned(n, replicaSetsGVR, o)
	case cronJobsGVR:
		found = b.owned(n, jobsGVR, o)
	case replicaSetsGVR, statefulSetsGVR, daemonSetsGVR, jobsGVR:
		found = b.owned(n, podsGVR, o)
	case servicesGVR:
		found = b.selected(n, o)
	}
	// With no child to carry them, the template's references are shown here.
	if found == 0 {
		b.refs(n, o)
	}
	return n
}

// selected appends the pods the selector of a Service matches.
func (b *xrayBuilder) selected(n *XRayNode, o *xrayObj) (found int) {
	if len(o.selector) == 0 {
		b.add(n, "Note", "no selector: selects no pods", "")
		return -1
	}
	l := b.list(podsGVR)
	if l.err != nil {
		b.add(n, "Note", cannotList(podsGVR, l.err), "")
		return -1
	}
	for _, p := range l.byNS[o.ns] {
		if !matchLabels(o.selector, p.labels) {
			continue
		}
		found++
		if c := b.node(podsGVR, p); c != nil {
			n.Children = append(n.Children, c)
		}
	}
	return found
}

func matchLabels(sel, labels map[string]string) bool {
	for k, v := range sel {
		if got, ok := labels[k]; !ok || got != v {
			return false
		}
	}
	return true
}

// refs appends the objects the spec of o names. They are not read.
func (b *xrayBuilder) refs(n *XRayNode, o *xrayObj) {
	for _, r := range o.refs {
		if b.take() {
			n.Children = append(n.Children, &XRayNode{Kind: r.kind, Version: "v1", Resource: r.resource, NS: o.ns, Name: r.name})
		}
	}
}

func reduceXRay(gvr GVR, obj Object) *xrayObj {
	o := &xrayObj{
		ns: str(obj, "metadata", "namespace"), name: str(obj, "metadata", "name"), uid: str(obj, "metadata", "uid"),
		labels: strMap(obj, "metadata", "labels"),
	}
	for _, ref := range listAt(obj, "metadata", "ownerReferences") {
		if u := str(ref, "uid"); u != "" {
			o.owners = append(o.owners, u)
		}
	}
	// A missing replica count means one.
	desired := func() int64 {
		if has(obj, "spec", "replicas") {
			return num(obj, "spec", "replicas")
		}
		return 1
	}
	ready := func() string { return fmt.Sprintf("%d/%d ready", num(obj, "status", "readyReplicas"), desired()) }
	var spec map[string]any
	switch gvr {
	case podsGVR:
		spec = mapAt(obj, "spec")
		o.status = xrayPodStatus(obj)
		o.containers = xrayContainers(obj)
	case deploymentsGVR, statefulSetsGVR:
		spec = mapAt(obj, "spec", "template", "spec")
		o.status = ready()
	case replicaSetsGVR:
		spec = mapAt(obj, "spec", "template", "spec")
		o.status = ready()
		o.idle = desired() == 0 && num(obj, "status", "replicas") == 0
	case daemonSetsGVR:
		spec = mapAt(obj, "spec", "template", "spec")
		o.status = fmt.Sprintf("%d/%d ready", num(obj, "status", "numberReady"), num(obj, "status", "desiredNumberScheduled"))
	case jobsGVR:
		spec = mapAt(obj, "spec", "template", "spec")
		o.status = fmt.Sprintf("%d succeeded, %d active, %d failed", num(obj, "status", "succeeded"), num(obj, "status", "active"), num(obj, "status", "failed"))
	case cronJobsGVR:
		spec = mapAt(obj, "spec", "jobTemplate", "spec", "template", "spec")
		o.status = str(obj, "spec", "schedule")
		if boolAt(obj, "spec", "suspend") {
			o.status += " (suspended)"
		}
	case servicesGVR:
		o.selector = strMap(obj, "spec", "selector")
		o.status = str(obj, "spec", "type")
	}
	o.refs = xrayRefs(spec)
	return o
}

func xrayPodStatus(obj Object) string {
	if has(obj, "metadata", "deletionTimestamp") {
		return "Terminating"
	}
	for _, field := range []string{"initContainerStatuses", "containerStatuses"} {
		for _, s := range listAt(obj, "status", field) {
			if r := str(s, "state", "waiting", "reason"); r != "" && r != "PodInitializing" {
				return r
			}
		}
	}
	if r := str(obj, "status", "reason"); r != "" {
		return r
	}
	return str(obj, "status", "phase")
}

func xrayContainers(obj Object) []*XRayNode {
	var out []*XRayNode
	for _, f := range []struct{ spec, status, kind string }{
		{"initContainers", "initContainerStatuses", "InitContainer"},
		{"containers", "containerStatuses", "Container"},
	} {
		states := map[string]string{}
		for _, s := range listAt(obj, "status", f.status) {
			state := ""
			switch {
			case has(s, "state", "running"):
				state = "running"
				if !boolAt(s, "ready") && f.spec == "containers" {
					state = "running, not ready"
				}
			case has(s, "state", "waiting"):
				state = "waiting: " + str(s, "state", "waiting", "reason")
			case has(s, "state", "terminated"):
				state = "terminated: " + str(s, "state", "terminated", "reason")
			}
			states[str(s, "name")] = state
		}
		for _, c := range listAt(obj, "spec", f.spec) {
			name := str(c, "name")
			out = append(out, &XRayNode{Kind: f.kind, Name: name, Status: states[name]})
		}
	}
	return out
}

// xrayRefs collects the names a pod spec refers to, each once: the
// ServiceAccount, then ConfigMaps, Secrets and claims by name. Environment
// values are not looked at, only the names of what they come from.
func xrayRefs(spec map[string]any) []xrayRef {
	if spec == nil {
		return nil
	}
	cms, secrets, claims := map[string]bool{}, map[string]bool{}, map[string]bool{}
	add := func(m map[string]bool, name string) {
		if name != "" {
			m[name] = true
		}
	}
	for _, v := range listAt(spec, "volumes") {
		add(cms, str(v, "configMap", "name"))
		add(secrets, str(v, "secret", "secretName"))
		add(secrets, str(v, "csi", "nodePublishSecretRef", "name"))
		add(claims, str(v, "persistentVolumeClaim", "claimName"))
		for _, s := range listAt(v, "projected", "sources") {
			add(cms, str(s, "configMap", "name"))
			add(secrets, str(s, "secret", "name"))
		}
	}
	for _, field := range []string{"initContainers", "containers"} {
		for _, c := range listAt(spec, field) {
			for _, e := range listAt(c, "envFrom") {
				add(cms, str(e, "configMapRef", "name"))
				add(secrets, str(e, "secretRef", "name"))
			}
			for _, e := range listAt(c, "env") {
				add(cms, str(e, "valueFrom", "configMapKeyRef", "name"))
				add(secrets, str(e, "valueFrom", "secretKeyRef", "name"))
			}
		}
	}
	for _, s := range listAt(spec, "imagePullSecrets") {
		add(secrets, str(s, "name"))
	}
	var out []xrayRef
	if sa := str(spec, "serviceAccountName"); sa != "" {
		out = append(out, xrayRef{"ServiceAccount", "serviceaccounts", sa})
	}
	for _, g := range []struct {
		kind, resource string
		names          map[string]bool
	}{{"ConfigMap", "configmaps", cms}, {"Secret", "secrets", secrets}, {"PersistentVolumeClaim", "persistentvolumeclaims", claims}} {
		for _, name := range sortedKeys(g.names) {
			out = append(out, xrayRef{g.kind, g.resource, name})
		}
	}
	return out
}
