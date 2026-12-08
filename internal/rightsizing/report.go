package rightsizing

// The sections of the sizing report that come from the cluster and a Prometheus:
// totals of the workloads per namespace, the volumes with their suggested size,
// and the nodes with what they carry and use. The caller reads the Kubernetes
// objects with the identity of the person asking and gives only those here, so
// a series of a volume or node the person may not list is never shown: every
// section starts from the objects listed.

import (
	"context"
	"errors"
	"math"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// NeedsPrometheus is the message of a section whose numbers need a Prometheus.
const NeedsPrometheus = "needs Prometheus: no metrics source is configured for this cluster (Admin > Clusters)"

// Bounds of a report.
const (
	MaxPVCs  = 5000
	MaxNodes = 2000
	MaxPods  = 50000
	// maxAnswerSeries bounds the series read from one query.
	maxAnswerSeries = 20000
	// reportFresh is how long the answer of a query is reused.
	reportFresh  = 10 * time.Minute
	reportFailed = 30 * time.Second
	maxCached    = 512
)

// Collector asks a Prometheus the queries of a report and keeps the answers for
// a while, per cluster and source, so that a page that is reloaded or shared
// between people does not repeat them. Queries run at the same time, a few at
// once, and the same query asked twice at the same time runs once. It is safe
// for concurrent use.
type Collector struct {
	Now func() time.Time

	mu    sync.Mutex
	cache map[string]*cachedAnswer
	sem   chan struct{}
}

type cachedAnswer struct {
	done    chan struct{} // closed when the answer is in
	samples []Sample
	err     error
	at      time.Time
}

// maxParallel is how many queries one Collector sends at the same time.
const maxParallel = 6

func (c *Collector) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Do runs expr through q. scope names the source (cluster and its generation) so
// that two sources never share an answer. A caller whose context ends stops
// waiting; the query itself finishes for the others.
func (c *Collector) Do(ctx context.Context, scope string, q Query, expr string) ([]Sample, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	key := scope + "|" + expr // a scope has no |
	now := c.now()
	c.mu.Lock()
	if c.cache == nil {
		c.cache = map[string]*cachedAnswer{}
		c.sem = make(chan struct{}, maxParallel)
	}
	if a, ok := c.cache[key]; ok {
		finished := false
		select {
		case <-a.done:
			finished = true
		default:
		}
		ttl := reportFresh
		if a.err != nil {
			ttl = reportFailed
		}
		if !finished || now.Sub(a.at) < ttl {
			c.mu.Unlock()
			select {
			case <-a.done:
				return a.samples, a.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	if len(c.cache) >= maxCached {
		for k, v := range c.cache {
			select {
			case <-v.done:
				if now.Sub(v.at) > reportFresh {
					delete(c.cache, k)
				}
			default:
			}
		}
		if len(c.cache) >= maxCached {
			clear(c.cache)
		}
	}
	a := &cachedAnswer{done: make(chan struct{}), at: now}
	c.cache[key] = a
	sem := c.sem
	c.mu.Unlock()

	go func() {
		defer close(a.done)
		sem <- struct{}{}
		defer func() { <-sem }()
		// The answer is shared: it does not end when this caller goes away.
		qctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), callTimeout)
		defer cancel()
		s, err := q(qctx, expr)
		if len(s) > maxAnswerSeries {
			s = s[:maxAnswerSeries]
		}
		a.samples, a.err = s, err
	}()
	select {
	case <-a.done:
		return a.samples, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func okValue(v float64) bool { return !math.IsNaN(v) && !math.IsInf(v, 0) && v >= 0 && v <= 1e18 }

// ---- workloads ----

// NSTotals are the totals of the workloads of one namespace: every container
// counted for all its replicas. CPU is in millicores, memory in bytes.
type NSTotals struct {
	Namespace  string `json:"namespace"`
	Containers int    `json:"containers"`
	// Collecting counts the containers without enough data for a suggestion;
	// their suggested request is the one they have now.
	Collecting   int   `json:"collecting"`
	CPURequest   int64 `json:"cpuRequest"`
	CPULimit     int64 `json:"cpuLimit"`
	CPUP95       int64 `json:"cpuP95"`
	CPUSuggested int64 `json:"cpuSuggested"`
	MemRequest   int64 `json:"memRequest"`
	MemLimit     int64 `json:"memLimit"`
	MemP95       int64 `json:"memP95"`
	MemSuggested int64 `json:"memSuggested"`
}

func atLeast0(v int64) int64 { return max(v, 0) }

// WorkloadTotals sums the rows per namespace (sorted) and over all of them.
func WorkloadTotals(rows []Row) (perNS []NSTotals, all NSTotals) {
	by := map[string]*NSTotals{}
	for _, r := range rows {
		t := by[r.Namespace]
		if t == nil {
			t = &NSTotals{Namespace: r.Namespace}
			by[r.Namespace] = t
		}
		n := max(r.Replicas, 0)
		t.Containers++
		t.CPURequest += atLeast0(r.Current.CPUReq) * n
		t.CPULimit += atLeast0(r.Current.CPULim) * n
		t.MemRequest += atLeast0(r.Current.MemReq) * n
		t.MemLimit += atLeast0(r.Current.MemLim) * n
		t.CPUP95 += r.Usage.CPUP95 * n
		t.MemP95 += r.Usage.MemP95 * n
		if r.Status == StatusCollecting {
			t.Collecting++
			t.CPUSuggested += effective(r.Current.CPUReq, r.Current.CPULim) * n
			t.MemSuggested += effective(r.Current.MemReq, r.Current.MemLim) * n
			continue
		}
		t.CPUSuggested += atLeast0(r.Suggested.CPUReq) * n
		t.MemSuggested += atLeast0(r.Suggested.MemReq) * n
	}
	for _, t := range by {
		perNS = append(perNS, *t)
	}
	slices.SortFunc(perNS, func(a, b NSTotals) int { return strings.Compare(a.Namespace, b.Namespace) })
	for _, t := range perNS {
		all.Containers += t.Containers
		all.Collecting += t.Collecting
		all.CPURequest += t.CPURequest
		all.CPULimit += t.CPULimit
		all.CPUP95 += t.CPUP95
		all.CPUSuggested += t.CPUSuggested
		all.MemRequest += t.MemRequest
		all.MemLimit += t.MemLimit
		all.MemP95 += t.MemP95
		all.MemSuggested += t.MemSuggested
	}
	return perNS, all
}

// ---- volumes ----

// PVCInfo is a PersistentVolumeClaim as the cluster lists it.
type PVCInfo struct {
	Namespace    string
	Name         string
	StorageClass string
	Phase        string
	VolumeName   string
	// SpecBytes is the size asked for, StatusBytes the size the volume has (0:
	// unknown, for a claim not bound yet).
	SpecBytes, StatusBytes int64
}

// PVCRow is one volume of the report.
type PVCRow struct {
	Namespace    string `json:"namespace"`
	Name         string `json:"name"`
	StorageClass string `json:"storageClass"`
	Phase        string `json:"phase"`
	VolumeName   string `json:"volume,omitempty"`
	SpecBytes    int64  `json:"specBytes"`
	StatusBytes  int64  `json:"statusBytes"`
	// CapacityBytes is what the volume has now (the status, else the request): the
	// "before" of the report.
	CapacityBytes int64     `json:"capacityBytes"`
	Usage         *PVCUsage `json:"usage,omitempty"`
	PVCAdvice
}

// PVCTotal sums volumes: before (the capacity), after (the suggested size) and
// what is used now.
type PVCTotal struct {
	Key         string `json:"key"`
	Count       int    `json:"count"`
	NoData      int    `json:"noData"`
	BeforeBytes int64  `json:"beforeBytes"`
	AfterBytes  int64  `json:"afterBytes"`
	UsedBytes   int64  `json:"usedBytes"`
}

// PVCSection is the volumes of a report.
type PVCSection struct {
	// Available is false when there is no Prometheus: the volumes are listed with
	// their capacity but nothing is suggested.
	Available bool   `json:"available"`
	Message   string `json:"message,omitempty"`
	// ListError says why the volumes could not be listed (the person's rights).
	ListError   string     `json:"listError,omitempty"`
	HorizonDays int        `json:"horizonDays"`
	StepGiB     int64      `json:"stepGiB"`
	StepLarge   int64      `json:"stepLargeGiB"`
	StepAbove   int64      `json:"stepAboveGiB"`
	Rows        []PVCRow   `json:"rows"`
	Truncated   bool       `json:"truncated,omitempty"`
	ByNamespace []PVCTotal `json:"byNamespace"`
	ByClass     []PVCTotal `json:"byStorageClass"`
	Total       PVCTotal   `json:"total"`
}

type pvcKey struct{ ns, name string }

func keyedSamples(s []Sample, ok func(Sample) bool) map[pvcKey]float64 {
	m := map[pvcKey]float64{}
	for _, x := range s {
		k := pvcKey{x.Labels["namespace"], x.Labels["persistentvolumeclaim"]}
		if k.ns == "" || k.name == "" || !okValue(x.Value) && !(ok != nil && ok(x)) {
			continue
		}
		m[k] = x.Value
	}
	return m
}

// BuildPVCs joins the listed volumes with their use over the window. scope names
// the source for the cache; q nil means there is no Prometheus.
func BuildPVCs(ctx context.Context, col *Collector, scope string, q Query, infos []PVCInfo, window time.Duration, p Params) (PVCSection, []string) {
	sec := PVCSection{
		Available: q != nil, HorizonDays: p.HorizonDays,
		StepGiB: p.PVCStep / GiB, StepLarge: p.PVCStepLarge / GiB, StepAbove: p.PVCStepAbove / GiB,
		Rows: []PVCRow{},
	}
	var notes []string
	if len(infos) > MaxPVCs {
		infos, sec.Truncated = infos[:MaxPVCs], true
	}
	var now, p95, mx, start, slope map[pvcKey]float64
	if q == nil {
		sec.Message = NeedsPrometheus
	} else {
		pq := BuildPVCQueries(window)
		var mu sync.Mutex
		var wg sync.WaitGroup
		fetch := func(dst *map[pvcKey]float64, name, expr string, signed bool) {
			wg.Add(1)
			go func() {
				defer wg.Done()
				s, err := col.Do(ctx, scope, q, expr)
				mu.Lock()
				defer mu.Unlock()
				if err != nil {
					notes = append(notes, "volume "+name+": "+err.Error())
					return
				}
				*dst = keyedSamples(s, func(x Sample) bool { return signed && !math.IsNaN(x.Value) && !math.IsInf(x.Value, 0) })
			}()
		}
		fetch(&now, "use", pq.Now, false)
		fetch(&p95, "p95", pq.P95, false)
		fetch(&mx, "maximum", pq.Max, false)
		fetch(&start, "start", pq.Start, false)
		fetch(&slope, "trend", pq.SlopePerDay, true)
		wg.Wait()
		slices.Sort(notes)
		if now == nil {
			// Without the current use nothing can be said.
			sec.Available, sec.Message = false, "the metrics source did not answer for the volumes"
		}
	}
	for _, in := range infos {
		r := PVCRow{
			Namespace: in.Namespace, Name: in.Name, StorageClass: in.StorageClass, Phase: in.Phase, VolumeName: in.VolumeName,
			SpecBytes: in.SpecBytes, StatusBytes: in.StatusBytes, CapacityBytes: cmpNonZero(in.StatusBytes, in.SpecBytes),
		}
		k := pvcKey{in.Namespace, in.Name}
		if used, ok := now[k]; ok && sec.Available {
			u := PVCUsage{UsedNow: int64(used), Days: window.Hours() / 24}
			u.P95, u.Max = int64(p95[k]), int64(mx[k])
			if v, ok := start[k]; ok {
				u.AtStart, u.HasStart = int64(v), true
			}
			if v, ok := slope[k]; ok {
				u.Slope, u.HasTrend = v, true
			}
			r.Usage = &u
			r.PVCAdvice = SuggestPVC(u, r.CapacityBytes, p)
		} else {
			r.PVCAdvice = PVCAdvice{Status: PVCNoData, SuggestedBytes: r.CapacityBytes, GrowthSource: GrowthNone}
		}
		sec.Rows = append(sec.Rows, r)
	}
	slices.SortStableFunc(sec.Rows, func(a, b PVCRow) int {
		return strings.Compare(a.Namespace+"/"+a.Name, b.Namespace+"/"+b.Name)
	})
	sec.ByNamespace, sec.ByClass, sec.Total = pvcTotals(sec.Rows)
	return sec, notes
}

func cmpNonZero(a, b int64) int64 {
	if a != 0 {
		return a
	}
	return b
}

func pvcTotals(rows []PVCRow) (byNS, byClass []PVCTotal, all PVCTotal) {
	ns, cl := map[string]*PVCTotal{}, map[string]*PVCTotal{}
	add := func(m map[string]*PVCTotal, key string, r PVCRow) {
		t := m[key]
		if t == nil {
			t = &PVCTotal{Key: key}
			m[key] = t
		}
		t.Count++
		t.BeforeBytes += r.CapacityBytes
		t.AfterBytes += r.SuggestedBytes
		if r.Status == PVCNoData {
			t.NoData++
		}
		if r.Usage != nil {
			t.UsedBytes += r.Usage.UsedNow
		}
	}
	for _, r := range rows {
		add(ns, r.Namespace, r)
		class := r.StorageClass
		if class == "" {
			class = "(none)"
		}
		add(cl, class, r)
		all.Count++
		all.BeforeBytes += r.CapacityBytes
		all.AfterBytes += r.SuggestedBytes
		if r.Status == PVCNoData {
			all.NoData++
		}
		if r.Usage != nil {
			all.UsedBytes += r.Usage.UsedNow
		}
	}
	flat := func(m map[string]*PVCTotal) []PVCTotal {
		out := make([]PVCTotal, 0, len(m))
		for _, t := range m {
			out = append(out, *t)
		}
		slices.SortFunc(out, func(a, b PVCTotal) int { return strings.Compare(a.Key, b.Key) })
		return out
	}
	all.Key = "all"
	return flat(ns), flat(cl), all
}

// PVCMeasures is the volumes of a namespace as the projection's input.
func (s PVCSection) PVCMeasures() map[string]Measures {
	out := map[string]Measures{}
	for _, t := range s.ByNamespace {
		out[t.Key] = Measures{PVCBefore: t.BeforeBytes, PVCAfter: t.AfterBytes}
	}
	return out
}

// ErrNoSource: the cluster has no metrics source.
var ErrNoSource = errors.New("rightsizing: no metrics source")

// ParsePVC reads a PersistentVolumeClaim object.
func ParsePVC(obj kube.Object) PVCInfo {
	meta := nestedMap(obj, "metadata")
	spec, status := nestedMap(obj, "spec"), nestedMap(obj, "status")
	in := PVCInfo{}
	in.Namespace, _ = meta["namespace"].(string)
	in.Name, _ = meta["name"].(string)
	in.StorageClass, _ = spec["storageClassName"].(string)
	in.VolumeName, _ = spec["volumeName"].(string)
	in.Phase, _ = status["phase"].(string)
	if q := quantity(nestedMap(spec, "resources", "requests"), "storage"); q > 0 {
		in.SpecBytes = q
	}
	if q := quantity(nestedMap(status, "capacity"), "storage"); q > 0 {
		in.StatusBytes = q
	}
	return in
}
