package pulses

import (
	"slices"
	"sync"
	"time"
)

// Range is one selectable time window on the :pulses dashboard.
type Range struct {
	Name   string
	Span   time.Duration
	Step   time.Duration
	Slots  int
	Coarse bool
}

var (
	Range20m = Range{Name: "20m", Span: 20 * time.Minute, Step: 30 * time.Second, Slots: 40, Coarse: false}
	Range1h  = Range{Name: "1h", Span: time.Hour, Step: time.Minute, Slots: 60, Coarse: false}
	Range6h  = Range{Name: "6h", Span: 6 * time.Hour, Step: 10 * time.Minute, Slots: 36, Coarse: true}
	Range24h = Range{Name: "24h", Span: 24 * time.Hour, Step: 30 * time.Minute, Slots: 48, Coarse: true}
)

// ParseRange resolves a range query parameter; "" defaults to 20m.
func ParseRange(s string) (Range, bool) {
	switch s {
	case "", "20m":
		return Range20m, true
	case "1h":
		return Range1h, true
	case "6h":
		return Range6h, true
	case "24h":
		return Range24h, true
	default:
		return Range{}, false
	}
}

const (
	// Two-tier in-memory retention per cluster:
	//   - fine:   1h at >= 15s spacing (serves 20m and 1h)
	//   - coarse: 24h at 5m buckets    (serves 6h and 24h)
	fineMinGap      = 15 * time.Second
	fineRetention   = time.Hour + 5*time.Minute
	fineHold        = 150 * time.Second
	usageMinGap     = 7500 * time.Millisecond
	coarseStep      = 5 * time.Minute
	coarseRetention = 24*time.Hour + 15*time.Minute
	coarseHold      = 10 * time.Minute
	// maxTrackedNamespaces caps the per-cluster namespace dictionary so memory
	// stays bounded even on clusters with thousands of namespaces.
	maxTrackedNamespaces = 1024
)

// Snapshot is one point-in-time reading of a cluster's Pulses kinds.
type Snapshot struct {
	Sampled [NumKinds]bool
	Counts  [NumKinds]KindCounts
}

// Pair is one [ok, bad] bar sample in JSON responses.
type Pair [2]int

// UsageHistory holds CPU and memory percentage series (oldest first; nil for interior gaps).
type UsageHistory struct {
	CPU    []*int `json:"cpu,omitempty"`
	Memory []*int `json:"memory,omitempty"`
}

// History is the JSON response of GET /api/pulses/history.
type History struct {
	Range   string             `json:"range"`
	StepSec int                `json:"stepSec"`
	Slots   int                `json:"slots"`
	Counts  map[string][]*Pair `json:"counts"`
	Usage   *UsageHistory      `json:"usage,omitempty"`
}

// QueryOptions controls RBAC and scope filtering when reading History from Store.
type QueryOptions struct {
	Range        Range
	Namespace    string                     // "" for all namespaces (or ScopedNS)
	ScopedNS     *[NumKinds][]string        // non-nil for namespace-scoped users when Namespace == ""
	AllowedKinds [NumKinds]bool             // kinds the caller may list
	AllowUsage   bool                       // caller may list nodes and node metrics
	Hide         func(ns, name string) bool // protected namespaces hidden from the caller
}

type nsEntry struct {
	ns   uint16
	kind uint8
	c    Count
}

type sample struct {
	at        time.Time
	sampled   uint8
	all       [NumKinds]Count
	ns        []nsEntry
	truncated bool
}

type usageSample struct {
	at       time.Time
	cpu, mem int32
}

type usageBucket struct {
	at             time.Time
	cpuSum, memSum int64
	n              int64
}

type clusterRing struct {
	nsToID      map[string]uint16
	idToNS      []string
	fine        []sample
	coarse      []sample
	usageFine   []usageSample
	usageCoarse []usageBucket
}

// Store holds in-memory Pulses count and usage histories per cluster.
type Store struct {
	mu       sync.Mutex
	now      func() time.Time
	clusters map[string]*clusterRing
}

// New returns an empty Store using now as its clock (time.Now if nil).
func New(now func() time.Time) *Store {
	if now == nil {
		now = time.Now
	}
	return &Store{now: now, clusters: map[string]*clusterRing{}}
}

func normCluster(id string) string {
	if id == "default" {
		return ""
	}
	return id
}

func (s *Store) ringLocked(cluster string) *clusterRing {
	k := normCluster(cluster)
	r := s.clusters[k]
	if r == nil {
		r = &clusterRing{nsToID: map[string]uint16{}}
		s.clusters[k] = r
	}
	return r
}

func (r *clusterRing) intern(ns string) (uint16, bool) {
	if id, ok := r.nsToID[ns]; ok {
		return id, true
	}
	if len(r.idToNS) >= maxTrackedNamespaces {
		return 0, false
	}
	id := uint16(len(r.idToNS))
	r.idToNS = append(r.idToNS, ns)
	r.nsToID[ns] = id
	return id, true
}

func (r *clusterRing) buildSample(now time.Time, snap Snapshot) sample {
	sm := sample{at: now}
	for k := range NumKinds {
		if !snap.Sampled[k] {
			continue
		}
		sm.sampled |= 1 << uint(k)
		sm.all[k] = snap.Counts[k].Total
		for ns, c := range snap.Counts[k].ByNS {
			if c.OK == 0 && c.Bad == 0 {
				continue
			}
			id, ok := r.intern(ns)
			if !ok {
				sm.truncated = true
				continue
			}
			sm.ns = append(sm.ns, nsEntry{ns: id, kind: uint8(k), c: c})
		}
	}
	return sm
}

// mergeSample folds next into dst for a coarse 5-minute bucket: per kind and
// namespace it keeps whichever observation had the higher bad count (tie-breaking
// in favour of next), so brief incidents are not hidden by downsampling.
func mergeSample(dst *sample, next sample) {
	dst.at = next.at
	if next.truncated {
		dst.truncated = true
	}
	for k := range NumKinds {
		bit := uint8(1 << uint(k))
		if next.sampled&bit == 0 {
			continue
		}
		if dst.sampled&bit == 0 || next.all[k].Bad >= dst.all[k].Bad {
			dst.all[k] = next.all[k]
		}
		dst.sampled |= bit
	}
	if len(next.ns) == 0 {
		return
	}
	type key struct {
		ns   uint16
		kind uint8
	}
	idx := make(map[key]int, len(dst.ns))
	for i, e := range dst.ns {
		idx[key{e.ns, e.kind}] = i
	}
	for _, e := range next.ns {
		if i, ok := idx[key{e.ns, e.kind}]; ok {
			if e.c.Bad >= dst.ns[i].c.Bad {
				dst.ns[i].c = e.c
			}
		} else {
			idx[key{e.ns, e.kind}] = len(dst.ns)
			dst.ns = append(dst.ns, e)
		}
	}
}

// RecordSnapshot records a sampled cluster snapshot into both the fine (1h) and
// coarse (24h) rings.
func (s *Store) RecordSnapshot(cluster string, snap Snapshot) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	r := s.ringLocked(cluster)
	sm := r.buildSample(now, snap)
	if sm.sampled == 0 {
		return
	}

	// Fine ring (1h)
	if n := len(r.fine); n == 0 || now.Sub(r.fine[n-1].at) >= fineMinGap {
		from := 0
		for from < n && now.Sub(r.fine[from].at) > fineRetention {
			from++
		}
		r.fine = append(r.fine[from:], sm)
	}

	// Coarse ring (24h, 5m buckets)
	bt := now.Truncate(coarseStep)
	if n := len(r.coarse); n > 0 && r.coarse[n-1].at.Truncate(coarseStep).Equal(bt) {
		mergeSample(&r.coarse[n-1], sm)
	} else {
		from := 0
		for from < n && now.Sub(r.coarse[from].at) > coarseRetention {
			from++
		}
		// Copy ns slice so coarse and fine never alias.
		csm := sm
		csm.ns = slices.Clone(sm.ns)
		r.coarse = append(r.coarse[from:], csm)
	}
}

// RecordUsage records a cluster CPU and memory percentage (0-100).
func (s *Store) RecordUsage(cluster string, cpu, mem int) {
	if cpu < 0 || mem < 0 {
		return
	}
	if cpu > 100 {
		cpu = 100
	}
	if mem > 100 {
		mem = 100
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := s.now()
	r := s.ringLocked(cluster)

	// Fine usage ring (1h)
	if n := len(r.usageFine); n == 0 || now.Sub(r.usageFine[n-1].at) >= usageMinGap {
		from := 0
		for from < n && now.Sub(r.usageFine[from].at) > fineRetention {
			from++
		}
		r.usageFine = append(r.usageFine[from:], usageSample{at: now, cpu: int32(cpu), mem: int32(mem)})
	}

	// Coarse usage ring (24h, 5m average buckets)
	bt := now.Truncate(coarseStep)
	if n := len(r.usageCoarse); n > 0 && r.usageCoarse[n-1].at.Equal(bt) {
		b := &r.usageCoarse[n-1]
		b.cpuSum += int64(cpu)
		b.memSum += int64(mem)
		b.n++
	} else {
		from := 0
		for from < n && now.Sub(r.usageCoarse[from].at) > coarseRetention {
			from++
		}
		r.usageCoarse = append(r.usageCoarse[from:], usageBucket{at: bt, cpuSum: int64(cpu), memSum: int64(mem), n: 1})
	}
}

// Forget drops all stored history for cluster (called when a cluster is removed
// or its credentials are replaced).
func (s *Store) Forget(cluster string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.clusters, normCluster(cluster))
}

// Query computes the time-bucketed Pulses history for cluster under opts.
func (s *Store) Query(cluster string, opts QueryOptions) History {
	rg := opts.Range
	if rg.Slots <= 0 {
		rg = Range20m
	}
	out := History{
		Range:   rg.Name,
		StepSec: int(rg.Step / time.Second),
		Slots:   rg.Slots,
		Counts:  map[string][]*Pair{},
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	r := s.clusters[normCluster(cluster)]
	if r == nil {
		return out
	}
	now := s.now()

	var scopedSets *[NumKinds]map[uint16]bool
	if opts.Namespace == "" && opts.ScopedNS != nil {
		var sets [NumKinds]map[uint16]bool
		for k := range NumKinds {
			if len(opts.ScopedNS[k]) == 0 {
				continue
			}
			m := make(map[uint16]bool, len(opts.ScopedNS[k]))
			for _, ns := range opts.ScopedNS[k] {
				if opts.Hide != nil && opts.Hide(ns, "") {
					continue
				}
				if id, ok := r.nsToID[ns]; ok {
					m[id] = true
				}
			}
			sets[k] = m
		}
		scopedSets = &sets
	}
	var targetNSID uint16
	hasTargetNS := false
	if opts.Namespace != "" {
		targetNSID, hasTargetNS = r.nsToID[opts.Namespace]
	}

	samples := r.fine
	hold := fineHold
	if rg.Coarse {
		samples = r.coarse
		hold = coarseHold
	}

	for k := range NumKinds {
		if !opts.AllowedKinds[k] {
			continue
		}
		spec := Kinds[k]
		bit := uint8(1 << uint(k))
		var allowedSet map[uint16]bool
		if scopedSets != nil {
			allowedSet = scopedSets[k]
		}
		series := make([]*Pair, 0, rg.Slots)
		for i := rg.Slots - 1; i >= 0; i-- {
			end := now.Add(-time.Duration(i) * rg.Step)
			start := end.Add(-rg.Step)
			p := slotCount(r, samples, spec, bit, start, end, hold, opts, targetNSID, hasTargetNS, allowedSet)
			if p != nil || len(series) > 0 {
				series = append(series, p)
			}
		}
		if len(series) > 0 {
			out.Counts[spec.ID] = series
		}
	}

	if opts.AllowUsage {
		if u := r.queryUsage(now, rg); u != nil {
			out.Usage = u
		}
	}
	return out
}

func slotCount(
	r *clusterRing,
	samples []sample,
	spec KindSpec,
	bit uint8,
	start, end time.Time,
	hold time.Duration,
	opts QueryOptions,
	targetNSID uint16,
	hasTargetNS bool,
	allowedSet map[uint16]bool,
) *Pair {
	var best *Pair
	// Samples inside (start, end]: pick the observation with the highest bad count
	// (tie-break latest) so spikes are preserved across downsampling.
	for i := range samples {
		sm := &samples[i]
		if !sm.at.After(start) || sm.at.After(end) {
			continue
		}
		p := extractCount(r, sm, spec, bit, opts, targetNSID, hasTargetNS, allowedSet)
		if p == nil {
			continue
		}
		if best == nil || p[1] >= best[1] {
			best = p
		}
	}
	if best != nil {
		return best
	}
	// Hold-last-value up to hold when a poll sits just before this bucket.
	for i := len(samples) - 1; i >= 0; i-- {
		sm := &samples[i]
		if sm.at.After(end) {
			continue
		}
		if end.Sub(sm.at) > hold {
			break
		}
		return extractCount(r, sm, spec, bit, opts, targetNSID, hasTargetNS, allowedSet)
	}
	return nil
}

func extractCount(
	r *clusterRing,
	sm *sample,
	spec KindSpec,
	bit uint8,
	opts QueryOptions,
	targetNSID uint16,
	hasTargetNS bool,
	allowedSet map[uint16]bool,
) *Pair {
	if sm.sampled&bit == 0 {
		return nil
	}
	if opts.Hide != nil && sm.truncated {
		return nil // fail closed: cannot guarantee hidden namespaces are excluded
	}
	k := uint8(spec.Kind)
	var c Count
	switch {
	case !spec.Namespaced:
		c = sm.all[spec.Kind]
		if opts.Hide != nil {
			for _, e := range sm.ns {
				if e.kind == k && opts.Hide(r.idToNS[e.ns], "") {
					c.OK -= e.c.OK
					c.Bad -= e.c.Bad
				}
			}
		}
	case opts.Namespace != "":
		if hasTargetNS {
			for _, e := range sm.ns {
				if e.kind == k && e.ns == targetNSID {
					c = e.c
					break
				}
			}
		}
	case opts.ScopedNS != nil:
		for _, e := range sm.ns {
			if e.kind == k && allowedSet[e.ns] {
				c.OK += e.c.OK
				c.Bad += e.c.Bad
			}
		}
	default:
		c = sm.all[spec.Kind]
		if opts.Hide != nil {
			for _, e := range sm.ns {
				if e.kind == k && opts.Hide(r.idToNS[e.ns], "") {
					c.OK -= e.c.OK
					c.Bad -= e.c.Bad
				}
			}
		}
	}
	if c.OK < 0 {
		c.OK = 0
	}
	if c.Bad < 0 {
		c.Bad = 0
	}
	return &Pair{int(c.OK), int(c.Bad)}
}

func intPtr(v int) *int { return &v }

func (r *clusterRing) queryUsage(now time.Time, rg Range) *UsageHistory {
	cpu := make([]*int, 0, rg.Slots)
	mem := make([]*int, 0, rg.Slots)
	for i := rg.Slots - 1; i >= 0; i-- {
		end := now.Add(-time.Duration(i) * rg.Step)
		start := end.Add(-rg.Step)
		c, m, ok := r.slotUsage(start, end, rg.Coarse)
		if ok {
			cpu = append(cpu, intPtr(c))
			mem = append(mem, intPtr(m))
		} else if len(cpu) > 0 {
			cpu = append(cpu, nil)
			mem = append(mem, nil)
		}
	}
	if len(cpu) == 0 {
		return nil
	}
	return &UsageHistory{CPU: cpu, Memory: mem}
}

func (r *clusterRing) slotUsage(start, end time.Time, coarse bool) (cpu, mem int, ok bool) {
	if coarse {
		var cs, ms, n int64
		for _, b := range r.usageCoarse {
			if b.at.Before(start) || b.at.After(end) {
				continue
			}
			cs += b.cpuSum
			ms += b.memSum
			n += b.n
		}
		if n > 0 {
			return int((cs + n/2) / n), int((ms + n/2) / n), true
		}
		for i := len(r.usageCoarse) - 1; i >= 0; i-- {
			b := r.usageCoarse[i]
			if b.at.After(end) {
				continue
			}
			if end.Sub(b.at) > coarseHold {
				break
			}
			return int((b.cpuSum + b.n/2) / b.n), int((b.memSum + b.n/2) / b.n), true
		}
		return 0, 0, false
	}

	var cs, ms, n int64
	for _, u := range r.usageFine {
		if !u.at.After(start) || u.at.After(end) {
			continue
		}
		cs += int64(u.cpu)
		ms += int64(u.mem)
		n++
	}
	if n > 0 {
		return int((cs + n/2) / n), int((ms + n/2) / n), true
	}
	for i := len(r.usageFine) - 1; i >= 0; i-- {
		u := r.usageFine[i]
		if u.at.After(end) {
			continue
		}
		if end.Sub(u.at) > fineHold {
			break
		}
		return int(u.cpu), int(u.mem), true
	}
	return 0, 0, false
}
