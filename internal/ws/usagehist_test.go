package ws

import (
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestUsageRingSlots(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	var r usageRing
	if got := r.slots(now); len(got) != 0 {
		t.Fatalf("empty: %v", got)
	}
	r = r.add(now.Add(-2*time.Hour), 1, 1) // older than the graph
	r = r.add(now.Add(-10*time.Minute), 10, 20)
	r = r.add(now.Add(-10*time.Minute+time.Second), 99, 99) // another account, the same moment
	r = r.add(now, 30, 40)
	if len(r) != 2 {
		t.Fatalf("kept %v", r)
	}
	got := r.slots(now)
	if len(got) != 41 { // 10 minutes of 15 s, and now
		t.Fatalf("%d slots", len(got))
	}
	if got[0][0] != 10 || got[10] == nil || got[11] != nil || got[40][1] != 40 {
		t.Fatalf("slots %v", got)
	}
}

func histOf(t *testing.T, r *recorder) [][]int64 {
	t.Helper()
	f := r.next(t)
	var h [][]int64
	if len(f.History) > 0 {
		if err := json.Unmarshal(f.History, &h); err != nil {
			t.Fatal(err)
		}
	}
	return h
}

// What was recorded before a page opened comes with its first figures, once,
// and only to an account that can read the metrics.
func TestStatsCarryHistory(t *testing.T) {
	refuse := false
	src := &statsSource{metricsSource: newMetricsSource(newFakeSource())}
	src.nodeMetrics = func() (map[string]kube.Usage, error) {
		if refuse {
			return nil, errors.New("no metrics")
		}
		return map[string]kube.Usage{"n1": {CPU: 500, Mem: 1 << 30}}, nil
	}
	src.alloc = map[string]kube.Usage{"n1": {CPU: 1000, Mem: 4 << 30}}
	var cbCPU, cbMem atomic.Int64
	cbSeen := make(chan struct{}, 1)
	h := hubOf(src, HubOptions{
		UsageInterval: 10 * time.Millisecond,
		UsageBackoff:  10 * time.Millisecond,
		OnUsage: func(_ string, cpu, mem int64) {
			cbCPU.Store(cpu)
			cbMem.Store(mem)
			select {
			case cbSeen <- struct{}{}:
			default:
			}
		},
	})
	t.Cleanup(h.Close)
	start := time.Now()
	h.now = func() time.Time { return start.Add(-time.Minute) }
	h.RecordUsage("", 7, 8)
	h.RecordUsage("other", 70, 80)
	h.now = func() time.Time { return start }

	s, r := newSub(t, "st")
	if err := h.SubscribeStats(kube.DevIdentity(), s); err != nil {
		t.Fatal(err)
	}
	got := histOf(t, r)
	if len(got) != 5 || got[0][0] != 7 || got[4][0] != 50 || got[4][1] != 25 {
		t.Fatalf("history %v", got)
	}
	<-cbSeen
	if cbCPU.Load() != 50 || cbMem.Load() != 25 {
		t.Fatalf("OnUsage got (%d, %d), want (50, 25)", cbCPU.Load(), cbMem.Load())
	}
	if got := histOf(t, r); got != nil {
		t.Fatalf("sent twice: %v", got)
	}
	h.Unsubscribe(s)

	refuse = true
	bob, rb := newSub(t, "st")
	if err := h.SubscribeStats(kube.Identity{Username: "bob"}, bob); err != nil {
		t.Fatal(err)
	}
	if got := histOf(t, rb); got != nil {
		t.Fatalf("an account without metrics got %v", got)
	}
	h.DropCluster("")
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.usage[""]) != 0 || len(h.usage["other"]) != 1 {
		t.Fatalf("usage %v", h.usage)
	}
}
