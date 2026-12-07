// Package overview is the cluster overview, the page k9w opens on: what needs
// attention (failing pods, workloads short of ready replicas, nodes, pending
// claims, failed jobs), one row per namespace, the nodes and the usage of the
// cluster, and the Warning events and changes of the last hour.
//
// It is read with one identity's own credentials, so the cluster's RBAC
// decides what it holds; a list the identity may not read leaves its part out
// and adds a quiet note. An identity whose roles are namespace-scoped is read
// namespace by namespace, over its namespaces only, so nothing of another
// namespace is counted or named. Every list is paged and capped, each read
// has a time box, and the server shares a report between callers with the
// same identity and scope for a few seconds (see internal/server/overview.go).
// The rules are plain functions of the objects, tested without a cluster.
package overview

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Limits: the cost of one report is a bounded number of list pages.
const (
	// MaxNamespaces is how many namespaces a namespace-scoped identity is read in.
	MaxNamespaces = 25
	PodPage       = 500
	PodPages      = 8 // 4000 pods
	WorkloadPage  = 500
	WorkloadPages = 4
	NodePage      = 200
	NodePages     = 5
	EventPage     = 500
	EventPages    = 4
	NSPage        = 500
	NSPages       = 2
	// MaxItems caps the attention list, MaxRows the namespace rows, MaxGroups the
	// event groups and MaxChanges the recent changes.
	MaxItems   = 200
	MaxRows    = 500
	MaxGroups  = 50
	MaxChanges = 50
	// parallel is how many reads run at once.
	parallel = 6
	maxText  = 240
)

// Windows and thresholds of the rules.
const (
	// PendingAge: a pod pending longer needs attention.
	PendingAge = time.Minute
	// OOMWindow: an OOM kill this recent needs attention.
	OOMWindow = time.Hour
	// HighRestarts: a container restarted this often, the last time within
	// RestartWindow, needs attention.
	HighRestarts  = 5
	RestartWindow = 24 * time.Hour
	// RecentRestart: such a pod restarted this recently counts as failing in its namespace.
	RecentRestart = 15 * time.Minute
	// PVCPendingAge: a claim pending longer needs attention.
	PVCPendingAge = time.Minute
	// EventWindow is the window of the Warning events and of the recent changes.
	EventWindow  = time.Hour
	ChangeWindow = time.Hour
)

// Severities.
const (
	SevWarn = "warn"
	SevCrit = "crit"
)

// Item is one thing that needs attention.
type Item struct {
	Severity  string `json:"severity"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
	// Reason is short ("CrashLoopBackOff", "NotReady"); Message says more.
	Reason  string `json:"reason"`
	Message string `json:"message"`
	// Since is when the problem started, as well as it is known (the age shown).
	Since time.Time `json:"since"`
}

// NSRow is one namespace.
type NSRow struct {
	Name      string `json:"name"`
	Pods      int    `json:"pods"`
	Failing   int    `json:"failing"`
	Workloads int    `json:"workloads"`
	// CPU (millicores) and memory (bytes) used by its pods; absent without metrics.
	CPU *int64 `json:"cpu,omitempty"`
	Mem *int64 `json:"mem,omitempty"`
}

// Amount is used against allocatable: CPU in millicores, memory in bytes.
type Amount struct {
	Used  int64 `json:"used"`
	Alloc int64 `json:"alloc"`
}

// Health is the cluster diagnostic (internal/diag) in short: what "!" shows in full.
type Health struct {
	Severity string            `json:"severity"`
	Sections map[string]string `json:"sections"`
	Failing  int               `json:"failingPods"`
}

// Cluster is the nodes and the usage of the cluster.
type Cluster struct {
	Version   string  `json:"version,omitempty"`
	Nodes     int     `json:"nodes"`
	Ready     int     `json:"ready"`
	Cordoned  int     `json:"cordoned"`
	Truncated bool    `json:"truncated,omitempty"`
	CPU       *Amount `json:"cpu,omitempty"`
	Mem       *Amount `json:"mem,omitempty"`
	// MetricsNote says why there is no usage ("metrics-server is not available").
	MetricsNote string  `json:"metricsNote,omitempty"`
	Health      *Health `json:"health,omitempty"`
	// Allocatable is the sum over all the nodes read; Requests the requests of
	// the pods scheduled on them (whole-cluster reports only: a namespace-scoped
	// report would set a part against the whole). CPU in millicores, memory in bytes.
	Allocatable *Resources `json:"allocatable,omitempty"`
	Requests    *Resources `json:"requests,omitempty"`
	// NodeRows is a row per node, at most MaxNodeRows: the NotReady first, then the cordoned.
	NodeRows []NodeRow `json:"nodeRows,omitempty"`
}

// MaxNodeRows bounds the per-node rows of the cluster section.
const MaxNodeRows = 50

// NodeRow is one node in short. CPU and Mem are percentages of its allocatable, absent
// without metrics for the node; Pods (the non-finished pods scheduled on it) is absent
// when the pods were not read over the whole cluster.
type NodeRow struct {
	Name     string    `json:"name"`
	Ready    bool      `json:"ready"`
	Cordoned bool      `json:"cordoned,omitempty"`
	Roles    []string  `json:"roles,omitempty"`
	Version  string    `json:"version,omitempty"`
	Since    time.Time `json:"since"`
	CPU      *int      `json:"cpu,omitempty"`
	Mem      *int      `json:"mem,omitempty"`
	Pods     *int      `json:"pods,omitempty"`
}

// Resources is an amount of CPU (millicores) and memory (bytes).
type Resources struct {
	CPU int64 `json:"cpu"`
	Mem int64 `json:"mem"`
}

// PodCounts counts the pods read by phase. A pod in a crash loop is counted in
// CrashLoop only, so the parts add up to Total.
type PodCounts struct {
	Total     int `json:"total"`
	Running   int `json:"running"`
	Pending   int `json:"pending"`
	Failed    int `json:"failed"`
	Succeeded int `json:"succeeded"`
	CrashLoop int `json:"crashLoop"`
	Unknown   int `json:"unknown"`
}

// Buckets is how many TimelineStep slots the timelines of the last EventWindow have.
const (
	TimelineStep = 5 * time.Minute
	Buckets      = int(EventWindow / TimelineStep)
)

// SlotTopN is how many reasons and objects a timeline slot names.
const SlotTopN = 3

// NameCount is a name and how many Warning events it had in a slot.
type NameCount struct {
	Name  string `json:"name"`
	Count int    `json:"count"`
}

// SlotTop is what happened most in one slot of the Warning timeline. An
// object is named "Kind/namespace/name" ("Kind/name" without a namespace).
type SlotTop struct {
	Reasons []NameCount `json:"reasons"`
	Objects []NameCount `json:"objects,omitempty"`
}

// Object names an object.
type Object struct {
	Kind      string `json:"kind"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// EventGroup is the Warning events of one reason.
type EventGroup struct {
	Reason string `json:"reason"`
	// Count is how many events; Occurrences how many times they happened.
	Count       int       `json:"count"`
	Occurrences int       `json:"occurrences"`
	Newest      time.Time `json:"newest"`
	// Object and Message are those of the newest event.
	Object  *Object `json:"object,omitempty"`
	Message string  `json:"message"`
}

// Change is a workload changed recently: rolled out, restarted, scaled, created.
type Change struct {
	Kind      string    `json:"kind"`
	Namespace string    `json:"namespace"`
	Name      string    `json:"name"`
	What      string    `json:"what"`
	By        string    `json:"by,omitempty"`
	At        time.Time `json:"at"`
}

// Report is the overview of one cluster for one identity and scope.
type Report struct {
	At time.Time `json:"at"`
	// Limited: counted over the identity's namespaces only (Namespaces of Options).
	Limited             bool         `json:"limited"`
	Attention           []Item       `json:"attention"`
	AttentionTruncated  bool         `json:"attentionTruncated,omitempty"`
	Namespaces          []NSRow      `json:"namespaces"`
	NamespacesTruncated bool         `json:"namespacesTruncated,omitempty"`
	Cluster             *Cluster     `json:"cluster,omitempty"`
	Events              []EventGroup `json:"events"`
	Changes             []Change     `json:"changes"`
	// Pods counts the pods read (in the identity's scope) by phase.
	Pods PodCounts `json:"pods"`
	// WarningTimeline is how many Warning events last happened in each
	// TimelineStep of the last EventWindow, the oldest first (Buckets slots).
	WarningTimeline []int `json:"warningTimeline"`
	// WarningTop is, for each slot of WarningTimeline, its most frequent
	// reasons and objects (SlotTopN of each); null for an empty slot.
	WarningTop []*SlotTop `json:"warningTop"`
	// Notes are what could not be read or was cut, in plain words.
	Notes []string `json:"notes"`
}

// Reader is what the overview reads; *kube.Client implements it.
type Reader interface {
	ListPage(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, limit int, cont string) (*kube.RawList, error)
	NodeMetrics(ctx context.Context, sel kube.Selectors) (map[string]kube.Usage, error)
	PodMetrics(ctx context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error)
}

// Options of Compute.
type Options struct {
	// Namespaces: nil reads the whole cluster; else only these namespaces, one by one.
	Namespaces []string
	// Hide reports objects (namespace and name) the user must not learn about
	// (protected namespaces, k9w's own objects); nil hides none. A name "" asks
	// about the namespace only.
	Hide func(ns, name string) bool
	// Timeout is the time box of each read (default 5 s).
	Timeout time.Duration
	Now     func() time.Time
}

var (
	podsGVR     = kube.GVR{Version: "v1", Resource: "pods"}
	pvcsGVR     = kube.GVR{Version: "v1", Resource: "persistentvolumeclaims"}
	eventsGVR   = kube.GVR{Version: "v1", Resource: "events"}
	nodesGVR    = kube.GVR{Version: "v1", Resource: "nodes"}
	nsGVR       = kube.GVR{Version: "v1", Resource: "namespaces"}
	deployGVR   = kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"}
	stsGVR      = kube.GVR{Group: "apps", Version: "v1", Resource: "statefulsets"}
	dsGVR       = kube.GVR{Group: "apps", Version: "v1", Resource: "daemonsets"}
	jobsGVR     = kube.GVR{Group: "batch", Version: "v1", Resource: "jobs"}
	scGVR       = kube.GVR{Group: "storage.k8s.io", Version: "v1", Resource: "storageclasses"}
	warningOnly = kube.Selectors{Field: "type=Warning"}
)

// read is one list (or metrics read) of the report.
type read struct {
	what  string // for the notes: "pods", "deployments"...
	ns    string
	err   error
	trunc bool
}

// collected is what the reads brought, before the rules run.
type collected struct {
	mu        sync.Mutex
	pods      []podJSON
	workloads []workloadJSON
	pvcs      []pvcJSON
	jobs      []jobJSON
	events    []eventJSON
	nodes     []nodeJSON
	// podsPartial: pods behind a hidden namespace or past the page limit are not in pods.
	podsPartial bool
	nsNames     []string
	waitFirst   map[string]bool // storage classes that bind on first use
	scRead      bool
	podUse      map[string]kube.Usage // "namespace/name"
	podUseOK    bool
	nodeUse     map[string]kube.Usage
	nodeUseErr  error
	nodesErr    error
	nsErr       error
	podsRead    bool // every pod list was read (perhaps cut)
	reads       []read
}

// Compute reads the cluster (or the namespaces of o) and builds the report.
func Compute(ctx context.Context, r Reader, o Options) *Report {
	if o.Timeout <= 0 {
		o.Timeout = 5 * time.Second
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	now := o.Now()
	rep := &Report{At: now.UTC(), Limited: o.Namespaces != nil, Notes: []string{}}
	hide := func(ns, name string) bool { return ns != "" && o.Hide != nil && o.Hide(ns, name) }
	scopes := []string{""}
	if o.Namespaces != nil {
		scopes = nil
		for _, ns := range o.Namespaces {
			if !hide(ns, "") {
				scopes = append(scopes, ns)
			}
		}
		if len(scopes) > MaxNamespaces {
			rep.Notes = append(rep.Notes, fmt.Sprintf("only the first %d of your %d namespaces are counted", MaxNamespaces, len(scopes)))
			scopes = scopes[:MaxNamespaces]
		}
	}
	c := &collected{waitFirst: map[string]bool{}, podsPartial: o.Hide != nil}
	sem := make(chan struct{}, parallel)
	var wg sync.WaitGroup
	do := func(fn func(context.Context)) {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			cctx, cancel := context.WithTimeout(ctx, o.Timeout)
			defer cancel()
			fn(cctx)
		}()
	}
	keep := func(ns, name string) bool { return !hide(ns, name) }
	for _, ns := range scopes {
		do(func(ctx context.Context) {
			listKind(ctx, r, c, "pods", podsGVR, ns, kube.Selectors{}, PodPage, PodPages, &c.pods, func(raw json.RawMessage, p *podJSON) bool {
				return json.Unmarshal(raw, p) == nil && keep(p.Metadata.Namespace, p.Metadata.Name)
			})
		})
		for _, w := range []struct {
			kind string
			gvr  kube.GVR
		}{{"Deployment", deployGVR}, {"StatefulSet", stsGVR}, {"DaemonSet", dsGVR}} {
			do(func(ctx context.Context) {
				listKind(ctx, r, c, strings.ToLower(w.kind)+"s", w.gvr, ns, kube.Selectors{}, WorkloadPage, WorkloadPages, &c.workloads, func(raw json.RawMessage, x *workloadJSON) bool {
					if json.Unmarshal(raw, x) != nil || !keep(x.Metadata.Namespace, x.Metadata.Name) {
						return false
					}
					x.Kind = w.kind
					return true
				})
			})
		}
		do(func(ctx context.Context) {
			listKind(ctx, r, c, "persistent volume claims", pvcsGVR, ns, kube.Selectors{}, WorkloadPage, WorkloadPages, &c.pvcs, func(raw json.RawMessage, x *pvcJSON) bool {
				return json.Unmarshal(raw, x) == nil && keep(x.Metadata.Namespace, x.Metadata.Name)
			})
		})
		do(func(ctx context.Context) {
			listKind(ctx, r, c, "jobs", jobsGVR, ns, kube.Selectors{}, WorkloadPage, WorkloadPages, &c.jobs, func(raw json.RawMessage, x *jobJSON) bool {
				return json.Unmarshal(raw, x) == nil && keep(x.Metadata.Namespace, x.Metadata.Name)
			})
		})
		do(func(ctx context.Context) {
			listKind(ctx, r, c, "events", eventsGVR, ns, warningOnly, EventPage, EventPages, &c.events, func(raw json.RawMessage, e *eventJSON) bool {
				return json.Unmarshal(raw, e) == nil && keep(e.Metadata.Namespace, e.Metadata.Name) && keep(cmp.Or(e.InvolvedObject.Namespace, e.Metadata.Namespace), e.InvolvedObject.Name)
			})
		})
		do(func(ctx context.Context) {
			use, err := r.PodMetrics(ctx, ns, kube.Selectors{})
			c.mu.Lock()
			defer c.mu.Unlock()
			if err != nil {
				return
			}
			if c.podUse == nil {
				c.podUse = map[string]kube.Usage{}
			}
			c.podUseOK = true
			for k, u := range use {
				c.podUse[k] = u
			}
		})
	}
	// Cluster-scoped reads: the nodes (and their metrics), the storage classes, and, for the
	// whole cluster, the namespaces. A namespace-scoped identity's namespaces are its own.
	do(func(ctx context.Context) {
		var nodes []nodeJSON
		trunc, err := listAll(ctx, r, nodesGVR, "", kube.Selectors{}, NodePage, NodePages, func(raw json.RawMessage) {
			var n nodeJSON
			if json.Unmarshal(raw, &n) == nil {
				nodes = append(nodes, n)
			}
		})
		var use map[string]kube.Usage
		var uerr error
		if err == nil {
			use, uerr = r.NodeMetrics(ctx, kube.Selectors{})
		}
		c.mu.Lock()
		defer c.mu.Unlock()
		c.nodes, c.nodesErr, c.nodeUse, c.nodeUseErr = nodes, err, use, uerr
		if err == nil && trunc {
			c.reads = append(c.reads, read{what: "nodes", trunc: true})
		}
	})
	do(func(ctx context.Context) {
		wf := map[string]bool{}
		_, err := listAll(ctx, r, scGVR, "", kube.Selectors{}, 100, 1, func(raw json.RawMessage) {
			var s scJSON
			if json.Unmarshal(raw, &s) == nil && s.VolumeBindingMode == "WaitForFirstConsumer" {
				wf[s.Metadata.Name] = true
			}
		})
		c.mu.Lock()
		defer c.mu.Unlock()
		if err == nil {
			c.waitFirst, c.scRead = wf, true
		}
	})
	if o.Namespaces == nil {
		do(func(ctx context.Context) {
			var names []string
			trunc, err := listAll(ctx, r, nsGVR, "", kube.Selectors{}, NSPage, NSPages, func(raw json.RawMessage) {
				var n struct {
					Metadata struct {
						Name string `json:"name"`
					} `json:"metadata"`
				}
				if json.Unmarshal(raw, &n) == nil && n.Metadata.Name != "" && keep(n.Metadata.Name, "") {
					names = append(names, n.Metadata.Name)
				}
			})
			c.mu.Lock()
			defer c.mu.Unlock()
			c.nsNames, c.nsErr = names, err
			if err == nil && trunc {
				c.reads = append(c.reads, read{what: "namespaces", trunc: true})
			}
		})
	} else {
		c.nsNames = scopes
	}
	wg.Wait()
	c.podsRead = true
	for _, rd := range c.reads {
		if rd.what == "pods" && rd.err != nil {
			c.podsRead = false
		}
		if rd.what == "pods" && rd.trunc {
			c.podsPartial = true
		}
	}

	rep.Notes = append(rep.Notes, readNotes(c.reads, o.Namespaces != nil)...)
	build(rep, c, now)
	return rep
}

// readNotes says, once per kind, what could not be read or was cut.
func readNotes(reads []read, perNS bool) []string {
	type agg struct {
		denied, failed []string
		trunc          bool
	}
	by := map[string]*agg{}
	var order []string
	for _, rd := range reads {
		a := by[rd.what]
		if a == nil {
			a = &agg{}
			by[rd.what] = a
			order = append(order, rd.what)
		}
		switch {
		case rd.err == nil:
			a.trunc = a.trunc || rd.trunc
		case isForbidden(rd.err):
			a.denied = append(a.denied, rd.ns)
		default:
			a.failed = append(a.failed, rd.ns)
		}
	}
	sort.Strings(order)
	var out []string
	where := func(nss []string) string {
		if !perNS {
			return ""
		}
		sort.Strings(nss)
		return " in " + strings.Join(nss, ", ")
	}
	for _, w := range order {
		a := by[w]
		if len(a.denied) > 0 {
			out = append(out, fmt.Sprintf("you may not list %s%s: not counted", w, where(a.denied)))
		}
		if len(a.failed) > 0 {
			out = append(out, fmt.Sprintf("%s could not be read%s", w, where(a.failed)))
		}
		if a.trunc {
			out = append(out, fmt.Sprintf("there are more %s than are read: the counts cover the first ones", w))
		}
	}
	return out
}

// build runs the rules over what was read.
func build(rep *Report, c *collected, now time.Time) {
	rows := map[string]*NSRow{}
	row := func(ns string) *NSRow {
		r := rows[ns]
		if r == nil {
			r = &NSRow{Name: ns}
			rows[ns] = r
		}
		return r
	}
	for _, ns := range c.nsNames {
		row(ns)
	}
	var items []Item
	var req Resources
	for _, p := range c.pods {
		r := row(p.Metadata.Namespace)
		if p.Status.Phase != "Succeeded" && p.Status.Phase != "Failed" {
			r.Pods++
			if p.Spec.NodeName != "" {
				cpu, mem := p.requests()
				req.CPU, req.Mem = req.CPU+cpu, req.Mem+mem
			}
		}
		countPod(&rep.Pods, p)
		if it := classifyPod(p, now); it != nil {
			// Restarts long ago: worth a look, but the pod runs; it is not a failing pod. A
			// restart in the last minutes is a crash loop caught while running.
			if it.Reason != ReasonRestarts || now.Sub(it.Since) < RecentRestart {
				r.Failing++
			}
			items = append(items, *it)
		}
	}
	for _, w := range c.workloads {
		row(w.Metadata.Namespace).Workloads++
		if it := classifyWorkload(w, now); it != nil {
			items = append(items, *it)
		}
	}
	for _, p := range c.pvcs {
		if it := classifyPVC(p, now, c.waitFirst); it != nil {
			items = append(items, *it)
		}
	}
	for _, j := range c.jobs {
		if it := classifyJob(j); it != nil {
			items = append(items, *it)
		}
	}
	for _, n := range c.nodes {
		items = append(items, classifyNode(n)...)
	}
	rep.Attention, rep.AttentionTruncated = sortItems(items)

	if c.podUseOK {
		for key, u := range c.podUse {
			ns, _, _ := strings.Cut(key, "/")
			r, ok := rows[ns]
			if !ok {
				continue // a namespace not read (hidden, or not one of the identity's)
			}
			if r.CPU == nil {
				r.CPU, r.Mem = new(int64), new(int64)
			}
			*r.CPU += u.CPU
			*r.Mem += u.Mem
		}
		// A namespace without running pods uses nothing, which metrics-server does not list.
		for _, r := range rows {
			if r.CPU == nil {
				r.CPU, r.Mem = new(int64), new(int64)
			}
		}
	}
	rep.Namespaces = make([]NSRow, 0, len(rows))
	for _, r := range rows {
		rep.Namespaces = append(rep.Namespaces, *r)
	}
	sort.Slice(rep.Namespaces, func(i, j int) bool {
		a, b := rep.Namespaces[i], rep.Namespaces[j]
		if (a.Failing > 0) != (b.Failing > 0) {
			return a.Failing > 0
		}
		return a.Name < b.Name
	})
	if len(rep.Namespaces) > MaxRows {
		rep.Namespaces, rep.NamespacesTruncated = rep.Namespaces[:MaxRows], true
	}

	if c.nodesErr == nil {
		rep.Cluster = summariseNodes(c.nodes, c.nodeUse, c.nodeUseErr)
		if !rep.Limited && c.podsRead && rep.Cluster.Allocatable != nil {
			rep.Cluster.Requests = &req
			// Pods per node only when every pod was read: not behind a hidden namespace.
			if !c.podsPartial {
				perNode := map[string]int{}
				for _, p := range c.pods {
					if p.Spec.NodeName != "" && p.Status.Phase != "Succeeded" && p.Status.Phase != "Failed" {
						perNode[p.Spec.NodeName]++
					}
				}
				for i := range rep.Cluster.NodeRows {
					n := perNode[rep.Cluster.NodeRows[i].Name]
					rep.Cluster.NodeRows[i].Pods = &n
				}
			}
		}
	} else if !isForbidden(c.nodesErr) {
		rep.Notes = append(rep.Notes, "nodes could not be read")
	}
	if c.nsErr != nil && !isForbidden(c.nsErr) {
		rep.Notes = append(rep.Notes, "namespaces could not be read: only those with objects are listed")
	}
	rep.Events = groupEvents(c.events, now)
	rep.WarningTimeline, rep.WarningTop = warningTimeline(c.events, now)
	rep.Changes = changes(c.workloads, now)
}

func sortItems(items []Item) ([]Item, bool) {
	sort.SliceStable(items, func(i, j int) bool {
		a, b := items[i], items[j]
		if (a.Severity == SevCrit) != (b.Severity == SevCrit) {
			return a.Severity == SevCrit
		}
		// Restarts long ago are the least of the problems: after every other warning.
		if (a.Reason == ReasonRestarts) != (b.Reason == ReasonRestarts) {
			return b.Reason == ReasonRestarts
		}
		if !a.Since.Equal(b.Since) {
			return a.Since.After(b.Since) // the newest problem first
		}
		if a.Kind != b.Kind {
			return a.Kind < b.Kind
		}
		return a.Namespace+"/"+a.Name < b.Namespace+"/"+b.Name
	})
	if items == nil {
		items = []Item{}
	}
	if len(items) > MaxItems {
		return items[:MaxItems], true
	}
	return items, false
}

func isForbidden(err error) bool {
	se, ok := kube.AsStatus(err)
	return ok && (se.Code == http.StatusForbidden || se.Code == http.StatusUnauthorized)
}

// listKind reads one kind in one scope. Each item is decoded as its page
// arrives, so only one page of raw objects is held at a time, not the whole
// list; what decode keeps joins *into (a field of c) when the whole list was
// read. The read is recorded either way.
func listKind[T any](ctx context.Context, r Reader, c *collected, what string, gvr kube.GVR, ns string, sel kube.Selectors, page, pages int, into *[]T, decode func(json.RawMessage, *T) bool) {
	var kept []T
	trunc, err := listAll(ctx, r, gvr, ns, sel, page, pages, func(raw json.RawMessage) {
		var v T
		if decode(raw, &v) {
			kept = append(kept, v)
		}
	})
	c.mu.Lock()
	defer c.mu.Unlock()
	c.reads = append(c.reads, read{what: what, ns: ns, err: err, trunc: trunc})
	if err == nil {
		*into = append(*into, kept...)
	}
}

// listAll reads pages of gvr until the end or maxPages; truncated says there was more.
// A continue token that expired ends the list as truncated, not as failed.
func listAll(ctx context.Context, r Reader, gvr kube.GVR, ns string, sel kube.Selectors, page, maxPages int, each func(json.RawMessage)) (truncated bool, err error) {
	cont := ""
	for i := 0; i < maxPages; i++ {
		l, err := r.ListPage(ctx, gvr, ns, sel, page, cont)
		if err != nil {
			if i > 0 {
				if se, ok := kube.AsStatus(err); ok && se.Code == http.StatusGone {
					return true, nil
				}
			}
			return false, err
		}
		for _, it := range l.Items {
			each(it)
		}
		if cont = l.Continue; cont == "" {
			return false, nil
		}
	}
	return true, nil
}

func capText(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if len(s) > maxText {
		s = strings.ToValidUTF8(s[:maxText], "") + "…"
	}
	return s
}
