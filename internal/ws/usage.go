package ws

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/protect"
	"github.com/QuanBlue/k9w/internal/volstats"
)

// MetricsSource reads metrics.k8s.io and the extra data of the pods and
// nodes tables, as one identity. Sources without it serve plain tables.
type MetricsSource interface {
	PodMetrics(ctx context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error)
	NodeMetrics(ctx context.Context, sel kube.Selectors) (map[string]kube.Usage, error)
	NodeAllocatable(ctx context.Context) (map[string]kube.Usage, error)
	NodePods(ctx context.Context) (map[string]int, error)
}

func (s clientSource) PodMetrics(ctx context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error) {
	return s.c.PodMetrics(ctx, ns, sel)
}

func (s clientSource) NodeMetrics(ctx context.Context, sel kube.Selectors) (map[string]kube.Usage, error) {
	return s.c.NodeMetrics(ctx, sel)
}

func (s clientSource) NodeAllocatable(ctx context.Context) (map[string]kube.Usage, error) {
	return s.c.NodeAllocatable(ctx)
}

func (s clientSource) NodePods(ctx context.Context) (map[string]int, error) { return s.c.NodePods(ctx) }

// Kinds of extended table.
const (
	extNone = iota
	extPods
	extNodes
	extPVCs // persistentvolumeclaims, with the used space read from the kubelets
	extPVs  // persistentvolumes, the same through their claim
)

// volumeKind reports whether an extended table shows the used space of volumes.
func volumeKind(kind int) bool { return kind == extPVCs || kind == extPVs }

// extKind is the kind of extended table of gvr for id. The used space comes
// from the operator's stats token, so a table shows it only for claims that id
// lists itself (persistentvolumeclaims). A volume's figures are those of its
// claim, which id may not be allowed to read: the persistentvolumes table shows
// them to k9w:super-admin only, and is the server's plain table for everyone else.
func (h *Hub) extKind(gvr kube.GVR, src Source, id kube.Identity) int {
	if gvr.Group != "" || gvr.Version != "v1" {
		return extNone
	}
	if h.opt.Volumes != nil {
		switch gvr.Resource {
		case "persistentvolumeclaims":
			return extPVCs
		case "persistentvolumes":
			if protect.IsAdmin(id) {
				return extPVs
			}
			return extNone
		}
	}
	if _, ok := src.(MetricsSource); !ok {
		return extNone
	}
	switch gvr.Resource {
	case "pods":
		return extPods
	case "nodes":
		return extNodes
	}
	return extNone
}

// Metrics failure reasons, as sent in stats frames.
const (
	reasonUnavailable = "metrics_unavailable"
	reasonForbidden   = "forbidden"
)

func metricsReason(err error) string {
	if se, ok := kube.AsStatus(err); ok && (se.Code == http.StatusForbidden || se.Code == http.StatusUnauthorized) {
		return reasonForbidden
	}
	return reasonUnavailable
}

// xcol is one column of an extended table: a Table API column taken by
// name (src) or a computed one.
type xcol struct {
	src    string
	prio0  bool // shown by default
	name   string
	typ    string
	usage  bool                   // part of the usage span, re-rendered on each poll
	static func(*kube.Row) []byte // computed once from the object
}

func computed(name string) xcol { return xcol{name: name, typ: "integer", usage: true} }

// Pods, in k9s order. The client adds NAMESPACE.
var podCols = []xcol{
	{src: "Name"}, {src: "Ready"}, {src: "Status"}, {src: "Restarts"},
	computed("CPU"), computed("%CPU/R"), computed("%CPU/L"),
	computed("MEM"), computed("%MEM/R"), computed("%MEM/L"),
	{src: "IP", prio0: true}, {src: "Node", prio0: true}, {src: "Age"},
}

// Nodes, in k9s order. ROLE replaces the Table API "Roles" column.
var nodeCols = []xcol{
	{src: "Name"}, {src: "Status"},
	{name: "ROLE", typ: "string", static: func(r *kube.Row) []byte {
		if r.Node == nil {
			return naCell
		}
		b, _ := json.Marshal(r.Node.Roles)
		return b
	}},
	{name: "TAINTS", typ: "integer", static: func(r *kube.Row) []byte {
		if r.Node == nil {
			return naCell
		}
		return strconv.AppendInt(nil, int64(r.Node.Taints), 10)
	}},
	{src: "Version"},
	computed("PODS"),
	computed("CPU"), computed("CPU/A"), computed("%CPU"),
	computed("MEM"), computed("MEM/A"), computed("%MEM"),
	computed("GPU/A"), computed("GPU/C"),
	{src: "Age"},
}

var nodeDropped = []string{"Roles"}

var naCell = []byte(`"n/a"`)

// layout maps Table API cells to the cells sent for an extended table.
type layout struct {
	kind   int
	cols   []wireCol
	src    []int // per sent column: Table cell index, -1 when computed
	static []func(*kube.Row) []byte
	spanAt int // index of the first usage column
	span   int // number of usage columns
	claim  int // persistent volumes: Table cell index of the Claim column, else -1
}

func newLayout(kind int, tcols []kube.Column) *layout {
	spec, drop := podCols, []string(nil)
	switch {
	case kind == extNodes:
		spec, drop = nodeCols, nodeDropped
	case volumeKind(kind):
		spec = volumeSpec(tcols)
	}
	find := func(name string) int {
		for i, c := range tcols {
			if strings.EqualFold(c.Name, name) {
				return i
			}
		}
		return -1
	}
	l := &layout{kind: kind, claim: -1}
	if kind == extPVs {
		l.claim = find("Claim")
	}
	used := make([]bool, len(tcols))
	for _, d := range drop {
		if i := find(d); i >= 0 {
			used[i] = true
		}
	}
	add := func(c wireCol, src int, st func(*kube.Row) []byte) {
		l.cols = append(l.cols, c)
		l.src = append(l.src, src)
		l.static = append(l.static, st)
	}
	for _, x := range spec {
		if x.src == "" {
			if x.usage {
				if l.span == 0 {
					l.spanAt = len(l.cols)
				}
				l.span++
			}
			add(wireCol{Name: x.name, Type: x.typ}, -1, x.static)
			continue
		}
		i := find(x.src)
		if i < 0 || used[i] {
			continue
		}
		used[i] = true
		c := tcols[i]
		p := c.Priority
		if x.prio0 {
			p = 0
		}
		add(wireCol{Name: c.Name, Priority: p, Type: c.Type}, i, nil)
	}
	for i, c := range tcols {
		if !used[i] {
			add(wireCol{Name: c.Name, Priority: c.Priority, Type: c.Type}, i, nil)
		}
	}
	return l
}

func (l *layout) colsBody() []byte {
	b, _ := json.Marshal(struct {
		T    string    `json:"t"`
		Cols []wireCol `json:"cols"`
	}{"cols", l.cols})
	return b
}

// volumeSpec is the persistent volume tables: the columns of the server in
// their order, with USED and %USED after Capacity.
func volumeSpec(tcols []kube.Column) []xcol {
	used := []xcol{{name: "USED", typ: colBytes, usage: true}, computed("%USED")}
	var spec []xcol
	placed := false
	for _, c := range tcols {
		spec = append(spec, xcol{src: c.Name})
		if !placed && strings.EqualFold(c.Name, "Capacity") {
			spec = append(spec, used...)
			placed = true
		}
	}
	if !placed {
		spec = append(spec, used...)
	}
	return spec
}

// colBytes is the type of a column of byte counts; the web formats it (1.2Gi).
const colBytes = "bytes"

// usage is what a row of an extended table keeps to re-render its usage
// cells: the reduced object and the last measured values.
type usage struct {
	start, end int   // byte range of the usage cells in entry.row
	cpu, mem   int64 // measured; kube.Unset when unknown
	pods       int64 // nodes: non-terminated pods; kube.Unset when unknown
	// pods: cpu request, cpu limit, mem request, mem limit;
	// nodes: cpu allocatable, mem allocatable, GPU allocatable, GPU capacity.
	res [4]int64
	// volumes: the claim ("ns/name") whose figures the row shows. cpu holds the
	// used bytes and mem the capacity.
	claim string
}

func (u *usage) measured() bool {
	return u.cpu != kube.Unset || u.mem != kube.Unset || u.pods != kube.Unset
}

func (l *layout) encode(r *kube.Row) (entry, error) {
	m := r.Meta()
	u := &usage{cpu: kube.Unset, mem: kube.Unset, pods: kube.Unset,
		res: [4]int64{kube.Unset, kube.Unset, kube.Unset, kube.Unset}}
	switch {
	case l.kind == extPods && r.Pod != nil:
		u.res = [4]int64{r.Pod.CPUReq, r.Pod.CPULim, r.Pod.MemReq, r.Pod.MemLim}
	case l.kind == extNodes && r.Node != nil:
		u.res = [4]int64{r.Node.CPUAlloc, r.Node.MemAlloc, r.Node.GPUAlloc, r.Node.GPUCap}
	}
	if l.claim >= 0 && l.claim < len(r.Cells) {
		// "namespace/name"; an unbound volume has an empty cell.
		var c string
		if json.Unmarshal(r.Cells[l.claim], &c) == nil {
			u.claim = c
		}
	}
	var b bytes.Buffer
	b.Grow(64 + len(m.UID) + len(m.Namespace) + len(m.Name) + 24*len(l.cols))
	str := func(s string) {
		q, _ := json.Marshal(s)
		b.Write(q)
	}
	b.WriteString(`{"uid":`)
	str(m.UID)
	b.WriteString(`,"ns":`)
	str(m.Namespace)
	b.WriteString(`,"name":`)
	str(m.Name)
	b.WriteString(`,"cells":[`)
	for i := 0; i < len(l.cols); {
		if i > 0 {
			b.WriteByte(',')
		}
		if l.span > 0 && i == l.spanAt {
			u.start = b.Len()
			b.Write(l.renderSpan(u))
			u.end = b.Len()
			i += l.span
			continue
		}
		switch src := l.src[i]; {
		case l.static[i] != nil:
			b.Write(l.static[i](r))
		case src >= 0 && src < len(r.Cells) && len(r.Cells[src]) > 0:
			b.Write(r.Cells[src])
		default:
			b.WriteString("null")
		}
		i++
	}
	b.WriteString("]}")
	return entry{uid: m.UID, ns: m.Namespace, name: m.Name, row: b.Bytes(), u: u}, nil
}

// renderSpan returns the usage cells, comma-separated.
func (l *layout) renderSpan(u *usage) []byte {
	b := make([]byte, 0, 64)
	cell := func(v int64) {
		if len(b) > 0 {
			b = append(b, ',')
		}
		if v < 0 {
			b = append(b, naCell...)
		} else {
			b = strconv.AppendInt(b, v, 10)
		}
	}
	if volumeKind(l.kind) {
		cell(u.cpu)
		cell(percent(u.cpu, u.mem))
		return b
	}
	if l.kind == extPods {
		cpuReq, cpuLim, memReq, memLim := u.res[0], u.res[1], u.res[2], u.res[3]
		cell(u.cpu)
		cell(percent(u.cpu, cpuReq))
		cell(percent(u.cpu, cpuLim))
		cell(mib(u.mem))
		cell(percent(u.mem, memReq))
		cell(percent(u.mem, memLim))
		return b
	}
	cpuA, memA, gpuA, gpuC := u.res[0], u.res[1], u.res[2], u.res[3]
	cell(u.pods)
	cell(u.cpu)
	cell(cpuA)
	cell(percent(u.cpu, cpuA))
	cell(mib(u.mem))
	cell(mib(memA))
	cell(percent(u.mem, memA))
	cell(gpuA)
	cell(gpuC)
	return b
}

// percent is v of total, rounded; Unset when either is unknown or total is 0.
func percent(v, total int64) int64 {
	if v < 0 || total <= 0 {
		return kube.Unset
	}
	return int64(math.Round(float64(v) * 100 / float64(total)))
}

// mib converts bytes to MiB, truncating like kubectl top.
func mib(v int64) int64 {
	if v < 0 {
		return kube.Unset
	}
	return v >> 20
}

// withUsage returns e with new measured values and its usage cells re-rendered.
// e.at stays unchanged because the Table API age cells in e.row are untouched,
// so diff frames from metrics polls report how old those cells still are.
func (l *layout) withUsage(e entry, cpu, mem, pods int64) entry {
	nu := *e.u
	nu.cpu, nu.mem, nu.pods = cpu, mem, pods
	span := l.renderSpan(&nu)
	row := make([]byte, 0, len(e.row)-(e.u.end-e.u.start)+len(span))
	row = append(row, e.row[:e.u.start]...)
	row = append(row, span...)
	row = append(row, e.row[e.u.end:]...)
	nu.end = nu.start + len(span)
	e.row, e.u = row, &nu
	return e
}

// carry copies the measured values of prior into e, a newer version of
// the same row, so an update does not blank the usage until the next poll.
func (l *layout) carry(e, prior entry) entry {
	if e.u == nil || prior.u == nil || !prior.u.measured() {
		return e
	}
	return l.withUsage(e, prior.u.cpu, prior.u.mem, prior.u.pods)
}

// pollResult is one metrics poll for a watch.
type pollResult struct {
	usage map[string]kube.Usage     // pods: "ns/name"; nodes: node name. nil when failed
	pods  map[string]int            // nodes only; nil when unknown
	vols  map[string]volstats.Usage // volumes: "ns/claim"; nil when unknown
}

func (r *pollResult) values(kind int, e entry, hide func(ns, name string) bool) (cpu, mem, pods int64) {
	cpu, mem, pods = kube.Unset, kube.Unset, kube.Unset
	if volumeKind(kind) {
		key := e.ns + "/" + e.name
		if kind == extPVs {
			// A volume is shown with the figures of its claim, unless the claim is in a
			// namespace this identity must not see (protected namespaces).
			key = ""
			if e.u != nil {
				key = e.u.claim
			}
			if ns, claim, ok := strings.Cut(key, "/"); !ok || (hide != nil && hide(ns, claim)) {
				return cpu, mem, pods
			}
		}
		if u, ok := r.vols[key]; ok {
			cpu, mem = u.Used, u.Capacity
		}
		return cpu, mem, pods
	}
	key := e.name
	if kind == extPods {
		key = e.ns + "/" + e.name
	}
	if u, ok := r.usage[key]; ok {
		cpu, mem = u.CPU, u.Mem
	}
	if kind == extNodes && r.pods != nil {
		pods = int64(r.pods[e.name])
	}
	return cpu, mem, pods
}

// applyUsageLocked puts every row whose usage changed into pending, so the
// next tick sends it as an ordinary diff update.
func (w *watch) applyUsageLocked(r pollResult) {
	if w.lay == nil {
		return
	}
	update := func(uid string, e entry) {
		if e.u == nil {
			return
		}
		cpu, mem, pods := r.values(w.lay.kind, e, w.hide)
		if cpu == e.u.cpu && mem == e.u.mem && pods == e.u.pods {
			return
		}
		w.pending[uid] = pend{e: w.lay.withUsage(e, cpu, mem, pods)}
	}
	for uid, p := range w.pending {
		if !p.deleted {
			update(uid, p.e)
		}
	}
	for uid, e := range w.table {
		if _, ok := w.pending[uid]; !ok {
			update(uid, e)
		}
	}
}

// poll fetches usage every UsageInterval while the watch has subscribers,
// starting after the first list, and every UsageBackoff while metrics fail.
func (w *watch) poll(ctx context.Context, ms MetricsSource, out chan<- pollResult) {
	select {
	case <-w.listed:
	case <-ctx.Done():
		return
	}
	opt := &w.hub.opt
	log := opt.Logger.With("gvr", w.key.gvr.String(), "ns", w.key.ns)
	failing, podsFailing := "", false
	var podsRetry time.Time
	for {
		delay := opt.UsageInterval
		if w.hasSubs() {
			var r pollResult
			pctx, cancel := context.WithTimeout(ctx, opt.MetricsTimeout)
			var err error
			if w.ext == extPods {
				r.usage, err = ms.PodMetrics(pctx, w.ns, w.key.sel)
			} else {
				r.usage, err = ms.NodeMetrics(pctx, w.key.sel)
				if time.Now().After(podsRetry) {
					var perr error
					r.pods, perr = w.nodePods(pctx, ms)
					if perr != nil {
						// No cluster-wide pod list: PODS is n/a; retry now and then.
						podsRetry = time.Now().Add(opt.UsageBackoff)
						if !podsFailing {
							log.Debug("node pod counts unavailable", "err", perr)
						}
					}
					podsFailing = perr != nil
				}
			}
			cancel()
			if ctx.Err() != nil {
				return
			}
			if err != nil {
				r.usage = nil
				delay = opt.UsageBackoff
				if reason := metricsReason(err); reason != failing {
					log.Info("metrics unavailable, usage cells show n/a", "reason", reason, "err", err)
					failing = reason
				}
			} else if failing != "" {
				log.Info("metrics available again")
				failing = ""
			}
			select {
			case out <- r:
			case <-ctx.Done():
				return
			}
		}
		if !sleep(ctx, delay) {
			return
		}
	}
}

// FilteredNodePods is implemented by sources that can leave the pods of some
// namespaces out of the per-node counts.
type FilteredNodePods interface {
	NodePodsExcept(ctx context.Context, hide func(ns, name string) bool) (map[string]int, error)
}

func (s clientSource) NodePodsExcept(ctx context.Context, hide func(ns, name string) bool) (map[string]int, error) {
	return s.c.NodePodsExcept(ctx, hide)
}

// nodePods counts the pods per node without those of the namespaces the
// watch's identity must not see (protected namespaces): a count that includes
// them would tell a non-admin that something runs there. A source that cannot
// filter gives no count (the PODS cell shows n/a) rather than a leaking one.
func (w *watch) nodePods(ctx context.Context, ms MetricsSource) (map[string]int, error) {
	if w.hide == nil {
		return ms.NodePods(ctx)
	}
	f, ok := ms.(FilteredNodePods)
	if !ok {
		return nil, errors.New("node pod counts cannot be filtered")
	}
	return f.NodePodsExcept(ctx, w.hide)
}

func (w *watch) hasSubs() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return len(w.subs) > 0
}
