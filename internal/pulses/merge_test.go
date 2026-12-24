package pulses

import (
	"context"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestDownsamplingKeepsNewNamespacesAndTruncation(t *testing.T) {
	dst := sample{ns: []nsEntry{{ns: 1, kind: 0, c: Count{Bad: 1}}}}
	mergeSample(&dst, sample{truncated: true, ns: []nsEntry{
		{ns: 1, kind: 0, c: Count{Bad: 3}},
		{ns: 2, kind: 0, c: Count{Bad: 2}},
	}})
	if !dst.truncated || len(dst.ns) != 2 || dst.ns[0].c.Bad != 3 || dst.ns[1].ns != 2 {
		t.Fatalf("%+v", dst)
	}
}

func TestUsageHistoryHoldsTheLastCoarseBucket(t *testing.T) {
	at := time.Date(2026, 1, 2, 12, 0, 0, 0, time.UTC)
	r := &clusterRing{usageCoarse: []usageBucket{{at: at, cpuSum: 21, memSum: 41, n: 2}}}
	coarse := Range{Slots: 3, Step: time.Minute, Coarse: true}
	h := r.queryUsage(at.Add(5*time.Minute), coarse)
	if h == nil || len(h.CPU) != 3 || *h.CPU[2] != 11 || *h.Memory[2] != 21 {
		t.Fatalf("%+v", h)
	}
	if h := r.queryUsage(at.Add(time.Hour), coarse); h != nil {
		t.Fatalf("held too long: %+v", h)
	}
}

// cancelling answers a list after the sampler was told to stop.
type cancelling struct{ stop context.CancelFunc }

func (c cancelling) ListTable(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
	c.stop()
	return &kube.Table{}, nil
}

func TestSamplerDropsAPassThatEndsAfterStop(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	s := New(nil)
	opt := SamplerOptions{Interval: time.Hour}
	opt.defaults()
	s.runSampler(ctx, func() []ClusterTarget {
		return []ClusterTarget{{ID: "c", Client: func() (TableLister, error) { return cancelling{cancel}, nil }}}
	}, opt)
	if len(s.clusters) != 0 {
		t.Fatal("recorded")
	}
}
