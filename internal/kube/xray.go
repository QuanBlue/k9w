package kube

// XRay builds the tree of k9s ":xray": a workload, what it owns down to the
// containers, the Node each pod runs on, the Services that select it, and the
// ConfigMaps, Secrets, PersistentVolumeClaims and ServiceAccount its pods name.
// When rooted at a pod, its owner chain sits above it. Every read is the
// caller's own (impersonated), and the referenced objects are never read at
// all: their names come from the pod spec, so no value of a Secret can appear.

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"strings"
)

// Bounds of one tree.
const (
	maxXRayRoots      = 200
	maxXRayNodes      = 3000
	maxXRayOwnerDepth = 4
)

// XRayNode is one line of the tree. Resource is empty for lines that are not
// objects of their own (containers, notes) or cannot be opened (a Node the
// caller may not read).
type XRayNode struct {
	Kind     string      `json:"kind"`
	Group    string      `json:"group,omitempty"`
	Version  string      `json:"version,omitempty"`
	Resource string      `json:"resource,omitempty"`
	NS       string      `json:"ns,omitempty"`
	Name     string      `json:"name"`
	Status   string      `json:"status,omitempty"`
	Image    string      `json:"image,omitempty"`
	Restarts *int64      `json:"restarts,omitempty"`
	Focus    bool        `json:"focus,omitempty"`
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

type xrayOwnerRef struct {
	apiVersion, kind, name, uid string
	controller                  bool
}

// xrayObj is the part of an object the tree needs; the object itself is dropped.
type xrayObj struct {
	ns, name, uid string
	owners        []string
	ownerRefs     []xrayOwnerRef
	labels        map[string]string
	selector      map[string]string // services
	nodeName      string            // pods
	status        string
	idle          bool // a ReplicaSet without pods
	containers    []*XRayNode
	refs          []xrayRef // of the pod spec, or of the pod template
}

type xrayList struct {
	objs []*xrayObj
	err  error
	// byOwner, byNS, byUID and byName index objs once.
	byOwner map[string][]*xrayObj
	byNS    map[string][]*xrayObj
	byUID   map[string]*xrayObj
	byName  map[string]*xrayObj
}

type xrayBuilder struct {
	ctx context.Context
	c   *Client
	ns  string
	// nss, when set, are the namespaces an all-namespace tree reads, one list
	// each (an account limited to namespaces may not list across all of them).
	nss      []string
	hide     func(ns, name string) bool
	lists    map[GVR]*xrayList
	nodeList *xrayList
	nodes    int
	cut      bool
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
	if gvr == podsGVR {
		idx := map[string]*XRayNode{}
		for _, o := range roots {
			b.attachPod(&t.Nodes, idx, o, name != "")
		}
	} else {
		for _, o := range roots {
			if n := b.node(gvr, o); n != nil {
				t.Nodes = append(t.Nodes, n)
			}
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
	l := &xrayList{byOwner: map[string][]*xrayObj{}, byNS: map[string][]*xrayObj{}, byUID: map[string]*xrayObj{}}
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
		if o.uid != "" {
			l.byUID[o.uid] = o
		}
	}
	return l
}

// listNodes reads cluster-scoped Nodes once per tree. A refusal (403) or other
// error is stored on the list so pod lines still show the node name as a
// non-openable line without failing the tree.
func (b *xrayBuilder) listNodes() *xrayList {
	if b.nodeList != nil {
		return b.nodeList
	}
	l := &xrayList{byName: map[string]*xrayObj{}}
	b.nodeList = l
	seen := 0
	l.err = b.c.EachObject(b.ctx, nodesGVR, "", Selectors{}, maxListItems, func(obj Object) {
		seen++
		name := str(obj, "metadata", "name")
		if name == "" || (b.hide != nil && b.hide("", name)) {
			return
		}
		o := &xrayObj{name: name, status: xrayNodeStatus(obj)}
		l.objs = append(l.objs, o)
		l.byName[name] = o
	})
	if seen >= maxListItems {
		b.cut = true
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

type xrayAncestor struct {
	gvr      GVR
	kind     string
	ns       string
	name     string
	status   string
	openable bool
}

func ownerGVR(apiVersion, kind string) (GVR, bool) {
	group := ""
	if g, _, ok := strings.Cut(apiVersion, "/"); ok {
		group = g
	}
	switch {
	case group == "apps" && kind == "ReplicaSet":
		return replicaSetsGVR, true
	case group == "apps" && kind == "Deployment":
		return deploymentsGVR, true
	case group == "apps" && kind == "StatefulSet":
		return statefulSetsGVR, true
	case group == "apps" && kind == "DaemonSet":
		return daemonSetsGVR, true
	case group == "batch" && kind == "Job":
		return jobsGVR, true
	case group == "batch" && kind == "CronJob":
		return cronJobsGVR, true
	default:
		return GVR{}, false
	}
}

func controllerOwner(refs []xrayOwnerRef) (xrayOwnerRef, bool) {
	for _, r := range refs {
		if r.controller && r.kind != "" && r.name != "" {
			return r, true
		}
	}
	for _, r := range refs {
		if r.kind != "" && r.name != "" {
			return r, true
		}
	}
	return xrayOwnerRef{}, false
}

// ownerChain walks controller ownerReferences upwards from o, returning the
// ancestors top-down (e.g. Deployment, then ReplicaSet).
func (b *xrayBuilder) ownerChain(o *xrayObj) []xrayAncestor {
	var chain []xrayAncestor
	seen := map[string]bool{}
	if o.uid != "" {
		seen[o.uid] = true
	}
	cur := o
	for range maxXRayOwnerDepth {
		ref, ok := controllerOwner(cur.ownerRefs)
		if !ok || (ref.apiVersion == "v1" && ref.kind == "Node") {
			break
		}
		if b.hide != nil && b.hide(cur.ns, ref.name) {
			break
		}
		if ref.uid != "" {
			if seen[ref.uid] {
				break
			}
			seen[ref.uid] = true
		}
		gvr, known := ownerGVR(ref.apiVersion, ref.kind)
		if !known {
			chain = append(chain, xrayAncestor{kind: ref.kind, ns: cur.ns, name: ref.name})
			break
		}
		l := b.list(gvr)
		if l.err != nil {
			chain = append(chain, xrayAncestor{kind: ref.kind, ns: cur.ns, name: ref.name})
			break
		}
		var owner *xrayObj
		if ref.uid != "" {
			if cand := l.byUID[ref.uid]; cand != nil && cand.ns == cur.ns {
				owner = cand
			}
		} else {
			for _, cand := range l.byNS[cur.ns] {
				if cand.name == ref.name {
					owner = cand
					break
				}
			}
		}
		if owner == nil {
			chain = append(chain, xrayAncestor{kind: ref.kind, ns: cur.ns, name: ref.name})
			break
		}
		chain = append(chain, xrayAncestor{
			gvr: gvr, kind: xrayKinds[gvr], ns: owner.ns, name: owner.name, status: owner.status, openable: true,
		})
		cur = owner
	}
	slices.Reverse(chain)
	return chain
}

func (b *xrayBuilder) attachPod(roots *[]*XRayNode, idx map[string]*XRayNode, o *xrayObj, focus bool) {
	if b.hide != nil && b.hide(o.ns, o.name) {
		return
	}
	var parent *XRayNode
	parentKey := ""
	for _, a := range b.ownerChain(o) {
		key := parentKey + "/" + a.kind + ":" + a.ns + ":" + a.name
		if existing := idx[key]; existing != nil {
			parent, parentKey = existing, key
			continue
		}
		if !b.take() {
			return
		}
		an := &XRayNode{Kind: a.kind, NS: a.ns, Name: a.name, Status: a.status}
		if a.openable {
			an.Group, an.Version, an.Resource = a.gvr.Group, a.gvr.Version, a.gvr.Resource
		}
		if parent == nil {
			*roots = append(*roots, an)
		} else {
			parent.Children = append(parent.Children, an)
		}
		idx[key] = an
		parent, parentKey = an, key
	}
	p := b.podNode(o, "", focus)
	if p == nil {
		return
	}
	if parent == nil {
		*roots = append(*roots, p)
	} else {
		parent.Children = append(parent.Children, p)
	}
}

func (b *xrayBuilder) podNode(o *xrayObj, skipSvc string, focus bool) *XRayNode {
	if (b.hide != nil && b.hide(o.ns, o.name)) || !b.take() {
		return nil
	}
	n := &XRayNode{
		Kind: "Pod", Version: "v1", Resource: "pods",
		NS: o.ns, Name: o.name, Status: o.status, Focus: focus,
	}
	for _, c := range o.containers {
		if b.take() {
			n.Children = append(n.Children, c)
		}
	}
	b.podHostNode(n, o)
	b.podServices(n, o, skipSvc)
	b.refs(n, o)
	return n
}

func (b *xrayBuilder) podHostNode(n *XRayNode, o *xrayObj) {
	if o.nodeName == "" || (b.hide != nil && b.hide("", o.nodeName)) || !b.take() {
		return
	}
	l := b.listNodes()
	if l.err != nil {
		// Forbidden or unreadable: still show the node name, without Resource so it cannot be opened.
		n.Children = append(n.Children, &XRayNode{Kind: "Node", Name: o.nodeName})
		return
	}
	status := ""
	if nd := l.byName[o.nodeName]; nd != nil {
		status = nd.status
	}
	n.Children = append(n.Children, &XRayNode{
		Kind: "Node", Version: "v1", Resource: "nodes", Name: o.nodeName, Status: status,
	})
}

func (b *xrayBuilder) podServices(n *XRayNode, o *xrayObj, skipSvc string) {
	if len(o.labels) == 0 {
		return
	}
	l := b.list(servicesGVR)
	if l.err != nil {
		return
	}
	for _, svc := range l.byNS[o.ns] {
		if len(svc.selector) == 0 || (skipSvc != "" && svc.name == skipSvc) || !matchLabels(svc.selector, o.labels) {
			continue
		}
		if b.take() {
			n.Children = append(n.Children, &XRayNode{
				Kind: "Service", Version: "v1", Resource: "services",
				NS: svc.ns, Name: svc.name, Status: svc.status,
			})
		}
	}
}

func (b *xrayBuilder) node(gvr GVR, o *xrayObj) *XRayNode {
	if gvr == podsGVR {
		return b.podNode(o, "", false)
	}
	if (b.hide != nil && b.hide(o.ns, o.name)) || !b.take() {
		return nil
	}
	n := &XRayNode{
		Kind: xrayKinds[gvr], Group: gvr.Group, Version: gvr.Version, Resource: gvr.Resource,
		NS: o.ns, Name: o.name, Status: o.status,
	}
	found := 0
	switch gvr {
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
		if c := b.podNode(p, o.name, false); c != nil {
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
		u := str(ref, "uid")
		if u != "" {
			o.owners = append(o.owners, u)
		}
		o.ownerRefs = append(o.ownerRefs, xrayOwnerRef{
			apiVersion: str(ref, "apiVersion"),
			kind:       str(ref, "kind"),
			name:       str(ref, "name"),
			uid:        u,
			controller: boolAt(ref, "controller"),
		})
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
		o.nodeName = str(obj, "spec", "nodeName")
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

func xrayNodeStatus(obj Object) string {
	st := "Unknown"
	for _, c := range listAt(obj, "status", "conditions") {
		if str(c, "type") == "Ready" {
			if str(c, "status") == "True" {
				st = "Ready"
			} else {
				st = "NotReady"
			}
			break
		}
	}
	if boolAt(obj, "spec", "unschedulable") {
		st += ",SchedulingDisabled"
	}
	return st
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
	phase := str(obj, "status", "phase")
	if phase == "Failed" {
		for _, field := range []string{"initContainerStatuses", "containerStatuses"} {
			for _, s := range listAt(obj, "status", field) {
				if r := str(s, "state", "terminated", "reason"); r != "" && r != "Completed" {
					return r
				}
			}
		}
	}
	return phase
}

func xrayContainers(obj Object) []*XRayNode {
	var out []*XRayNode
	for _, f := range []struct{ spec, status, kind string }{
		{"initContainers", "initContainerStatuses", "InitContainer"},
		{"containers", "containerStatuses", "Container"},
		{"ephemeralContainers", "ephemeralContainerStatuses", "EphemeralContainer"},
	} {
		byName := map[string]any{}
		for _, s := range listAt(obj, "status", f.status) {
			byName[str(s, "name")] = s
		}
		for _, c := range listAt(obj, "spec", f.spec) {
			name := str(c, "name")
			image := str(c, "image")
			s := byName[name]
			if image == "" && s != nil {
				image = str(s, "image")
			}
			status := ""
			var r int64
			if s != nil {
				status = xrayContainerState(s, f.spec == "containers")
				r = num(s, "restartCount")
			}
			restarts := r
			out = append(out, &XRayNode{Kind: f.kind, Name: name, Status: status, Image: image, Restarts: &restarts})
		}
	}
	return out
}

func xrayContainerState(s any, checkReady bool) string {
	switch {
	case has(s, "state", "running"):
		if checkReady && !boolAt(s, "ready") {
			return "running, not ready"
		}
		return "running"
	case has(s, "state", "waiting"):
		st := "waiting"
		if r := str(s, "state", "waiting", "reason"); r != "" {
			st += ": " + r
		}
		if last := xrayTerminated(mapAt(s, "lastState", "terminated"), ", "); last != "" {
			st += " (last: " + last + ")"
		}
		return st
	case has(s, "state", "terminated"):
		if term := xrayTerminated(mapAt(s, "state", "terminated"), " ("); term != "" {
			return "terminated: " + term
		}
		return "terminated"
	default:
		return ""
	}
}

func xrayTerminated(term map[string]any, sep string) string {
	if term == nil {
		return ""
	}
	reason := str(term, "reason")
	exitCode := num(term, "exitCode")
	hasExit := has(term, "exitCode")
	switch {
	case reason != "" && hasExit && exitCode != 0:
		if sep == " (" {
			return fmt.Sprintf("%s (exit %d)", reason, exitCode)
		}
		return fmt.Sprintf("%s%sexit %d", reason, sep, exitCode)
	case reason != "":
		return reason
	case hasExit && exitCode != 0:
		return fmt.Sprintf("exit %d", exitCode)
	default:
		return ""
	}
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
	for _, field := range []string{"initContainers", "containers", "ephemeralContainers"} {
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
