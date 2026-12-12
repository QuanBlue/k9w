package ws

import (
	"context"
	"encoding/json"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// statsPoll computes the header figures for one identity and feeds every
// stats subscriber of that identity. Like a watch it lingers after the last
// subscriber leaves; it does not poll while nobody listens.
type statsPoll struct {
	key     string
	cluster string        // the cluster of the identity
	ms      MetricsSource // nil: the source cannot read metrics
	cancel  context.CancelFunc

	// Guarded by Hub.mu.
	subs      map[*Sub]struct{}
	last      *usageFigures // the last ones read
	linger    *time.Timer
	lingerGen uint64
	closed    bool
}

// SubscribeStats attaches s to the stats poll of id, starting it if needed.
// s gets the last figures at once when there are any.
func (h *Hub) SubscribeStats(id kube.Identity, s *Sub) error {
	src, err := h.src(id)
	if err != nil {
		return err
	}
	k := id.Key()
	h.mu.Lock()
	defer h.mu.Unlock()
	st := h.stats[k]
	if st == nil {
		ctx, cancel := context.WithCancel(context.Background())
		ms, _ := src.(MetricsSource)
		st = &statsPoll{key: k, cluster: id.Cluster, ms: ms, cancel: cancel, subs: map[*Sub]struct{}{}}
		h.stats[k] = st
		go h.runStats(ctx, st)
	}
	st.lingerGen++
	if st.linger != nil {
		st.linger.Stop()
		st.linger = nil
	}
	st.subs[s] = struct{}{}
	s.st = st
	if st.last != nil {
		h.sendStatsLocked(st, s)
	}
	return nil
}

func (h *Hub) unsubscribeStatsLocked(s *Sub) {
	st := s.st
	s.st = nil
	delete(st.subs, s)
	if len(st.subs) > 0 || st.closed {
		return
	}
	st.lingerGen++
	gen := st.lingerGen
	st.linger = time.AfterFunc(h.opt.Linger, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		if st.closed || gen != st.lingerGen || len(st.subs) > 0 {
			return
		}
		st.closed = true
		if h.stats[st.key] == st {
			delete(h.stats, st.key)
		}
		st.cancel()
	})
}

// StatsPolls returns the number of running stats polls.
func (h *Hub) StatsPolls() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.stats)
}

func (h *Hub) runStats(ctx context.Context, st *statsPoll) {
	log := h.opt.Logger
	failing := ""
	for {
		h.mu.Lock()
		listening := len(st.subs) > 0
		h.mu.Unlock()
		delay := h.opt.UsageInterval
		if listening {
			pctx, cancel := context.WithTimeout(ctx, h.opt.MetricsTimeout)
			fig := clusterStats(pctx, st.ms)
			reason := fig.Reason
			cancel()
			if ctx.Err() != nil {
				return
			}
			if reason != "" {
				delay = h.opt.UsageBackoff
				if reason != failing {
					log.Info("cluster stats unavailable", "reason", reason)
				}
			}
			failing = reason
			h.mu.Lock()
			if st.closed {
				h.mu.Unlock()
				return // the cluster was dropped meanwhile: its figures are too
			}
			st.last = &fig
			if reason == "" {
				h.recordUsageLocked(st.cluster, *fig.CPU, *fig.Mem)
			}
			for s := range st.subs {
				h.sendStatsLocked(st, s)
			}
			h.mu.Unlock()
			if reason == "" && h.opt.OnUsage != nil {
				h.opt.OnUsage(st.cluster, *fig.CPU, *fig.Mem)
			}
		}
		if !sleep(ctx, delay) {
			return
		}
	}
}

// usageFigures are the header figures of a cluster, in percent; Reason is why
// there are none.
type usageFigures struct {
	CPU, Mem *int64
	Reason   string
}

// sendStatsLocked sends the last figures of st to s, the first ones with the
// hour before them. Only an account that can read the node metrics gets that
// hour: the figures it follows were read with its own rights.
func (h *Hub) sendStatsLocked(st *statsPoll, s *Sub) {
	var hist [][]int64
	if st.last.Reason == "" && !s.histSent {
		s.histSent = true
		hist = h.usage[st.cluster].slots(h.now())
	}
	s.sendBody(statsBody(*st.last, hist))
}

// clusterStats reads the figures: summed node usage over summed node
// allocatable, over the nodes that have both.
func clusterStats(ctx context.Context, ms MetricsSource) usageFigures {
	if ms == nil {
		return usageFigures{Reason: reasonUnavailable}
	}
	use, err := ms.NodeMetrics(ctx, kube.Selectors{})
	if err != nil {
		return usageFigures{Reason: metricsReason(err)}
	}
	alloc, err := ms.NodeAllocatable(ctx)
	if err != nil {
		return usageFigures{Reason: metricsReason(err)}
	}
	var cu, ca, mu, ma int64
	for name, u := range use {
		a, ok := alloc[name]
		if !ok {
			continue
		}
		cu, ca, mu, ma = cu+u.CPU, ca+a.CPU, mu+u.Mem, ma+a.Mem
	}
	cpu, mem := percent(cu, ca), percent(mu, ma)
	if cpu < 0 || mem < 0 {
		return usageFigures{Reason: reasonUnavailable}
	}
	return usageFigures{CPU: &cpu, Mem: &mem}
}

func statsBody(f usageFigures, history [][]int64) []byte {
	b, _ := json.Marshal(struct {
		T       string    `json:"t"`
		CPU     *int64    `json:"cpu"`
		Mem     *int64    `json:"mem"`
		Reason  string    `json:"reason,omitempty"`
		History [][]int64 `json:"history,omitempty"`
	}{"stats", f.CPU, f.Mem, f.Reason, history})
	return b
}
