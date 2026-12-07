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

// Bucket is one hour of one container: the p95 and max of its samples. A
// sample is the busiest pod of the workload at one instant.
type Bucket struct {
	Hour   int64 // unix time / 3600
	N      int64 // samples
	CPUP95 int64 // millicores
	CPUMax int64
	MemP95 int64 // bytes
	MemMax int64
}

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

// addBucket merges b into the list, which stays ordered by hour.
func addBucket(list []Bucket, b Bucket) []Bucket {
	i, found := slices.BinarySearchFunc(list, b.Hour, func(x Bucket, h int64) int { return cmp.Compare(x.Hour, h) })
	if found {
		list[i] = mergeBucket(list[i], b)
		return list
	}
	return slices.Insert(list, i, b)
}

// summarize is the usage over the buckets since from: the p95 of the hourly
// p95s, weighted by their samples, and the highest peak.
func summarize(list []Bucket, from int64, interval time.Duration) Usage {
	var u Usage
	var in []Bucket
	var total int64
	var covered time.Duration
	for _, b := range list {
		if b.Hour < from || b.N <= 0 {
			continue
		}
		in = append(in, b)
		total += b.N
		covered += min(time.Duration(b.N)*interval, time.Hour)
		u.MemMax = max(u.MemMax, b.MemMax)
	}
	if total == 0 {
		return u
	}
	weighted := func(value func(Bucket) int64) int64 {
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
	u.CPUP95 = weighted(func(b Bucket) int64 { return b.CPUP95 })
	u.MemP95 = weighted(func(b Bucket) int64 { return b.MemP95 })
	u.Hours = covered.Hours()
	return u
}
