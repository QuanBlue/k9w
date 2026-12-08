package rightsizing

import (
	"cmp"
	"math"
	"slices"
	"time"
)

// Key names one container of one workload.
type Key struct {
	Namespace string
	Kind      string // Deployment, StatefulSet or DaemonSet
	Name      string
	Container string
}

func (k Key) String() string {
	return k.Namespace + "/" + k.Kind + "/" + k.Name + "/" + k.Container
}

// The two tiers of the stored data. The last HotHours are kept one bucket per
// hour; older data is folded into buckets of coarseHours, which keeps 30 days
// of many containers inside the 1 MiB of a Secret (about 4x fewer buckets).
const (
	HotHours    = 48
	coarseHours = 6
)

// Bucket is a span of one container: the p95 and max of its samples. A sample
// is the busiest pod of the workload at one instant. A bucket is one hour
// (Span 0 or 1) or, once folded, coarseHours starting at an aligned Hour; its
// p95 is then the sample-weighted p95 of the hourly p95s, an approximation of
// the true p95 of the span.
type Bucket struct {
	Hour   int64 // unix time / 3600; of a folded bucket, its first hour
	Span   int64 // hours; 0 means 1
	N      int64 // samples
	CPUP95 int64 // millicores
	CPUMax int64
	MemP95 int64 // bytes
	MemMax int64
}

func (b Bucket) span() int64 {
	if b.Span <= 1 {
		return 1
	}
	return b.Span
}

// end is the first hour after the bucket.
func (b Bucket) end() int64 { return b.Hour + b.span() }

// percentile is the nearest-rank p-th percentile (0 < p <= 1) of v, which it
// sorts. 0 without values.
func percentile(v []int64, p float64) int64 {
	if len(v) == 0 {
		return 0
	}
	slices.Sort(v)
	i := int(math.Ceil(p*float64(len(v))-1e-9)) - 1
	return v[min(max(i, 0), len(v)-1)]
}

// acc collects the samples of one container in one hour.
type acc struct{ cpu, mem []int64 }

func (a *acc) bucket(hour int64) Bucket {
	cpu, mem := slices.Clone(a.cpu), slices.Clone(a.mem)
	b := Bucket{Hour: hour, N: int64(len(cpu)), CPUP95: percentile(cpu, 0.95), MemP95: percentile(mem, 0.95)}
	if len(cpu) > 0 {
		b.CPUMax, b.MemMax = cpu[len(cpu)-1], mem[len(mem)-1]
	}
	return b
}

// mergeBucket joins two views of the same hour (another replica, or this one
// before a restart): the one with more samples wins, the peaks are kept.
func mergeBucket(a, b Bucket) Bucket {
	if b.N > a.N {
		a, b = b, a
	}
	a.CPUMax, a.MemMax = max(a.CPUMax, b.CPUMax), max(a.MemMax, b.MemMax)
	return a
}

func compareBuckets(a, b Bucket) int {
	return cmp.Or(cmp.Compare(a.Hour, b.Hour), cmp.Compare(a.span(), b.span()))
}

// addBucket merges b into the list, which stays ordered by hour.
func addBucket(list []Bucket, b Bucket) []Bucket {
	i, found := slices.BinarySearchFunc(list, b, compareBuckets)
	if found {
		list[i] = mergeBucket(list[i], b)
		return list
	}
	return slices.Insert(list, i, b)
}

// weightedP95 is the p95 of value over the buckets, each counting as many
// times as it has samples. total is the sum of the samples; in is reordered.
func weightedP95(in []Bucket, total int64, value func(Bucket) int64) int64 {
	slices.SortFunc(in, func(a, b Bucket) int { return cmp.Compare(value(a), value(b)) })
	rank := int64(math.Ceil(0.95*float64(total) - 1e-9))
	var seen int64
	for _, b := range in {
		if seen += b.N; seen >= rank {
			return value(b)
		}
	}
	return value(in[len(in)-1])
}

// fold joins the buckets of one coarse span into one.
func fold(first int64, members []Bucket) Bucket {
	out := Bucket{Hour: first, Span: coarseHours}
	var in []Bucket
	for _, b := range members {
		out.CPUMax, out.MemMax = max(out.CPUMax, b.CPUMax), max(out.MemMax, b.MemMax)
		if b.N > 0 {
			in = append(in, b)
			out.N += b.N
		}
	}
	if out.N > 0 {
		out.CPUP95 = weightedP95(in, out.N, func(b Bucket) int64 { return b.CPUP95 })
		out.MemP95 = weightedP95(in, out.N, func(b Bucket) int64 { return b.MemP95 })
	}
	return out
}

// compact folds the hourly buckets of whole coarse spans that end before hot.
func compact(list []Bucket, hot int64) []Bucket {
	groups := map[int64][]Bucket{}
	for _, b := range list {
		if g := b.Hour / coarseHours * coarseHours; b.span() == 1 && g+coarseHours <= hot {
			groups[g] = append(groups[g], b)
		}
	}
	if len(groups) == 0 {
		return list
	}
	var out []Bucket
	for _, b := range list {
		g := b.Hour / coarseHours * coarseHours
		if _, ok := groups[g]; ok && (b.span() == 1 || (b.span() == coarseHours && b.Hour == g)) {
			if b.span() != 1 {
				groups[g] = append(groups[g], b)
			}
			continue
		}
		out = append(out, b)
	}
	for g, members := range groups {
		out = append(out, fold(g, members))
	}
	slices.SortFunc(out, compareBuckets)
	return out
}

// summarize is the usage over the buckets since from: the p95 of the hourly
// p95s, weighted by their samples, and the highest peak. A folded bucket
// counts when any part of it is inside the window.
func summarize(list []Bucket, from int64, interval time.Duration) Usage {
	var u Usage
	var in []Bucket
	var total int64
	var covered time.Duration
	for _, b := range list {
		if b.end() <= from || b.N <= 0 {
			continue
		}
		in = append(in, b)
		total += b.N
		covered += min(time.Duration(b.N)*interval, time.Duration(b.span())*time.Hour)
		u.MemMax = max(u.MemMax, b.MemMax)
	}
	if total == 0 {
		return u
	}
	u.CPUP95 = weightedP95(in, total, func(b Bucket) int64 { return b.CPUP95 })
	u.MemP95 = weightedP95(in, total, func(b Bucket) int64 { return b.MemP95 })
	u.Hours = covered.Hours()
	return u
}
