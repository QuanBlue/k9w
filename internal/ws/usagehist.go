package ws

import "time"

// The header draws the last hour of a cluster's CPU and memory. The figures
// are kept here, in memory, so that a page opened now shows the hour before it
// and not an empty graph. They come from the polls below and from the
// background check of every cluster (RecordUsage), so they are there when
// nobody was looking.
const (
	histStep  = 15 * time.Second // the spacing of the samples a client gets
	histSlots = 240              // an hour of them
	// histHold is how long a figure stands when no newer one follows: the
	// background check runs every minute, and misses one now and then.
	histHold = 150 * time.Second
)

type usageSample struct {
	at       time.Time
	cpu, mem int64
}

// usageRing holds the samples of the last hour, oldest first.
type usageRing []usageSample

func (r usageRing) add(now time.Time, cpu, mem int64) usageRing {
	n := len(r)
	if n > 0 && now.Sub(r[n-1].at) < histStep/2 {
		return r // several accounts poll the same cluster
	}
	from := 0
	for from < n && now.Sub(r[from].at) > histSlots*histStep+histHold {
		from++
	}
	return append(r[from:], usageSample{now, cpu, mem})
}

// slots returns one [cpu, mem] per histStep, newest last, without the unknown
// ones at the start; an unknown one further on is nil.
func (r usageRing) slots(now time.Time) [][]int64 {
	out := make([][]int64, 0, histSlots)
	next := 0
	for i := histSlots - 1; i >= 0; i-- {
		at := now.Add(-time.Duration(i) * histStep)
		for next < len(r) && !r[next].at.After(at) {
			next++
		}
		if next > 0 && at.Sub(r[next-1].at) <= histHold {
			out = append(out, []int64{r[next-1].cpu, r[next-1].mem})
		} else if len(out) > 0 {
			out = append(out, nil)
		}
	}
	return out
}

// RecordUsage keeps the CPU and memory of cluster ("" is the primary one), in
// percent of what its nodes can allocate, for the header graph.
func (h *Hub) RecordUsage(cluster string, cpu, mem int64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.recordUsageLocked(cluster, cpu, mem)
}

func (h *Hub) recordUsageLocked(cluster string, cpu, mem int64) {
	h.usage[cluster] = h.usage[cluster].add(h.now(), cpu, mem)
}
