package clusters

import (
	"context"
	"math/rand/v2"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Health is the latest snapshot the monitor took of a cluster. Only the
// latest one is kept: there is no history. An absent field is "n/a": the
// credential of the cluster may not read nodes or metrics, which is not an
// error and is not reported as one.
type Health struct {
	NodesReady *int `json:"nodesReady,omitempty"`
	NodesTotal *int `json:"nodesTotal,omitempty"`
	// CPUPct and MemPct are the node usage (metrics.k8s.io) over the node
	// allocatable, summed over the nodes that have both.
	CPUPct *int `json:"cpuPct,omitempty"`
	MemPct *int `json:"memPct,omitempty"`
	// LatencyMs is how long the /readyz call took (0 when it failed).
	LatencyMs int64 `json:"latencyMs"`
	// LastError is why /readyz last failed, and LastErrorAt when. They stay
	// after the cluster recovers, until the next failure replaces them.
	LastError   string     `json:"lastError,omitempty"`
	LastErrorAt *time.Time `json:"lastErrorAt,omitempty"`
	CheckedAt   *time.Time `json:"checkedAt,omitempty"`
}

// StateChange is called once when a cluster goes down (up false) or comes
// back (up true). The first check of a cluster that is up is no change.
type StateChange func(id string, up bool)

// UsageRead gets the CPU and memory of a cluster, in percent of allocatable.
type UsageRead func(id string, cpuPct, memPct int)

func intp(v int) *int { return &v }

// pct is v over total as a rounded percentage, nil when total is 0.
func pct(v, total int64) *int {
	if total <= 0 || v < 0 {
		return nil
	}
	p := int((v*100 + total/2) / total)
	return &p
}

// A probe ends with parent: the monitor of the entry, or the life of the entry
// (cancelled when the cluster is removed or replaced).
// probe checks one cluster with the cluster's own credential (the one that
// impersonates, used without impersonating anyone) and stores the snapshot.
// The node and metrics reads go through a read-only client: only GET leaves.
func (r *Registry) probe(parent context.Context, e *entry) {
	e.mu.Lock()
	seq := e.nextCheck()
	e.mu.Unlock()
	r.probeAs(parent, e, seq)
}

// nextCheck numbers a new check. The caller holds e.mu.
func (e *entry) nextCheck() uint64 {
	e.started++
	return e.started
}

// probeAs runs the check numbered seq. A background check is numbered when it
// is asked for, not when its goroutine gets to run.
func (r *Registry) probeAs(parent context.Context, e *entry, seq uint64) {
	ctx, cancel := context.WithTimeout(parent, 2*r.opt.ProbeTimeout)
	defer cancel()
	now := time.Now() // not r.opt.Now: that clock is the one of the stored timestamps
	h := Health{CheckedAt: &now}
	status, version := StatusOK, ""

	rctx, rcancel := context.WithTimeout(ctx, r.opt.ProbeTimeout)
	start := time.Now()
	err := e.factory.Ready(rctx)
	rcancel()
	if err != nil {
		status = StatusUnreachable
		h.LastError, h.LastErrorAt = errorClass(err), &now
		// The credential itself was refused: a ceiling read with it before no
		// longer holds (D2 of the authorization test).
		r.markRefused(e, refusedCode(err))
	} else {
		h.LatencyMs = time.Since(start).Milliseconds()
		if v, err := e.factory.ServerVersion(ctx); err == nil {
			version = v
		}
		r.readNodes(ctx, e, &h)
		r.checkHome(ctx, e)
	}

	e.mu.Lock()
	if seq < e.published {
		// A check asked for later has already answered: this one is old news.
		e.mu.Unlock()
		return
	}
	e.published = seq
	prev := e.status
	if h.LastError == "" { // keep the last error across successes
		h.LastError, h.LastErrorAt = e.health.LastError, e.health.LastErrorAt
	}
	switch status {
	case StatusUnreachable:
		if prev != StatusUnreachable || e.downSince.IsZero() {
			e.downSince = now
		}
	case StatusOK:
		e.downSince = time.Time{}
	}
	e.status, e.version, e.checkedAt, e.checking, e.health = status, version, time.Now(), false, h
	e.mu.Unlock()

	if r.opt.OnUsage != nil && h.CPUPct != nil && h.MemPct != nil && parent.Err() == nil {
		r.opt.OnUsage(e.id, *h.CPUPct, *h.MemPct)
	}
	switch {
	case status == StatusUnreachable && prev != StatusUnreachable:
		r.opt.Logger.Warn("cluster is down", "cluster", e.id)
		r.notify(e.id, false)
	case status == StatusOK && prev == StatusUnreachable:
		r.opt.Logger.Info("cluster is up again", "cluster", e.id)
		r.notify(e.id, true)
	}
}

func (r *Registry) notify(id string, up bool) {
	if r.opt.OnState != nil {
		r.opt.OnState(id, up)
	}
}

// readNodes fills the node figures. Whatever fails here (a forbidden list, no
// metrics-server) leaves those fields unset: n/a, not an error.
func (r *Registry) readNodes(ctx context.Context, e *entry, h *Health) {
	c, err := e.factory.Own()
	if err != nil {
		return
	}
	ns, err := c.NodeSummary(ctx)
	if err != nil {
		return
	}
	h.NodesReady, h.NodesTotal = intp(ns.Ready), intp(ns.Total)
	use, err := c.NodeMetrics(ctx, kube.Selectors{})
	if err != nil {
		return
	}
	var cu, ca, mu, ma int64
	for name, u := range use {
		a, ok := ns.Alloc[name]
		if !ok {
			continue
		}
		cu, ca, mu, ma = cu+u.CPU, ca+a.CPU, mu+u.Mem, ma+a.Mem
	}
	h.CPUPct, h.MemPct = pct(cu, ca), pct(mu, ma)
}

// suspectGap is the least time between a check and one a failed request asks
// for.
const suspectGap = 5 * time.Second

// Suspect is told that a request could not reach the cluster: it is checked
// now instead of at the next poll, so that its status does not read healthy
// for a minute. The check decides; one failed request changes nothing.
func (r *Registry) Suspect(clusterID string) {
	e := r.lookup(clusterID)
	if e == nil || e.factory == nil || r.opt.NoBackgroundChecks {
		return
	}
	e.mu.Lock()
	if e.checking || e.status == StatusUnreachable || (!e.checkedAt.IsZero() && time.Since(e.checkedAt) < suspectGap) {
		e.mu.Unlock()
		return
	}
	e.checking = true
	seq := e.nextCheck()
	e.mu.Unlock()
	go r.probeAs(e.life, e, seq)
}

// StartMonitor polls every cluster, the primary one included, until ctx ends:
// once at once, then every MonitorInterval, with a growing wait after
// failures (up to MonitorMaxBackoff). Clusters added later join the polling.
// While the monitor runs, listing clusters never starts a check of its own.
func (r *Registry) StartMonitor(ctx context.Context) {
	r.wmu.Lock()
	defer r.wmu.Unlock()
	r.monCtx = ctx
	r.monitoring.Store(true)
	go func() {
		<-ctx.Done()
		r.monitoring.Store(false)
	}()
	r.startEntry(r.primary)
	if r.unread.Load() {
		r.retryLocked() // the store could not be read at the start
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, e := range r.entries {
		r.startEntry(e)
	}
}

// startEntry begins polling e. The caller holds wmu (or is StartMonitor).
func (r *Registry) startEntry(e *entry) {
	if r.monCtx == nil || e.stop != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.monCtx)
	e.stop = cancel
	go r.monitor(ctx, e)
}

// stopEntry ends the polling of e (it was removed or replaced).
func stopEntry(e *entry) {
	if e == nil {
		return
	}
	if e.stop != nil {
		e.stop()
	}
	if e.end != nil {
		e.end()
	}
}

func (r *Registry) monitor(ctx context.Context, e *entry) {
	failures := 0
	for {
		if r.ceilingDue(e) {
			r.recheck(ctx, e)
		}
		r.probe(ctx, e)
		e.mu.Lock()
		ok := e.status == StatusOK
		e.mu.Unlock()
		if ok {
			failures = 0
		} else {
			failures++
		}
		d := r.nextDelay(failures)
		// The header of the primary cluster should recover soon after it does.
		if e == r.primary && failures > 0 {
			d = min(d, primaryRetry)
		}
		t := time.NewTimer(d)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-t.C:
		}
	}
}

// primaryRetry is the longest wait between checks of an unreachable primary
// cluster.
const primaryRetry = 5 * time.Second

// nextDelay is the wait before the next check: the interval, doubled for
// each failure in a row (at most 8 times the interval and MonitorMaxBackoff),
// with 10% jitter so that clusters do not all fire together.
func (r *Registry) nextDelay(failures int) time.Duration {
	d := r.opt.MonitorInterval
	if failures > 0 {
		d <<= min(failures, 3)
		d = min(d, max(r.opt.MonitorMaxBackoff, r.opt.MonitorInterval))
	}
	j := float64(d) * 0.1
	return d + time.Duration((rand.Float64()*2-1)*j)
}
