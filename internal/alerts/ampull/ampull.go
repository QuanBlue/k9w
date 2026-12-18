// Package ampull reads the alerts of a cluster's metrics source (Prometheus, or
// vmalert behind VictoriaMetrics) and supplies them to the engine through
// am.Source (docs/decisions/0029-alertmanager.md, item 5). It is for clusters
// whose Prometheus cannot reach k9w to push its alerts: k9w asks instead.
//
// It reads GET <source>/api/v1/alerts every 30 s through the metrics source of
// the cluster (internal/metricsrc: its URL, authentication, remote *.svc service
// proxy, address policy and label filter). Only firing alerts are kept. The
// alerts are held in memory by the replica that polls, which is the leader of the
// alerts; a new leader reads them again within one interval.
package ampull

import (
	"context"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/alerts/amingest"
)

// Defaults and limits.
const (
	// DefaultInterval is how often a cluster is read.
	DefaultInterval = 30 * time.Second
	// MaxAlerts bounds the alerts kept for one cluster (firing and resolved).
	MaxAlerts = amingest.MaxActive
	// ResolvedKeep is how long an alert stays after its end, so that the engine
	// sees it resolved and tells the receivers.
	ResolvedKeep = amingest.ResolvedKeep
	// missesToResolve is the consecutive reads an alert may be missing from
	// before it is resolved.
	missesToResolve = 2
	// leaseIntervals sets the end of an alert read as firing: now + this many intervals.
	leaseIntervals = 3
)

// Endpoints gives the metrics endpoint of a cluster (a *metricsrc.Sources).
type Endpoints interface {
	// Effective returns the endpoint to use for cluster; ok is false when it has none.
	Effective(cluster string) (ep *ai.PromEndpoint, scope string, ok bool)
}

// Options of a Puller.
type Options struct {
	// Endpoints supplies the metrics sources.
	Endpoints Endpoints
	// Clusters lists the IDs of the clusters.
	Clusters func() []string
	// Enabled says whether the pull switch of a cluster is on.
	Enabled func(cluster string) bool
	// IsLeader says whether this replica runs the alerts of the cluster; only
	// then it reads. Nil: always (a single replica).
	IsLeader func(cluster string) bool
	// Interval is the time between reads (default 30 s).
	Interval time.Duration
	Logger   *slog.Logger
	Now      func() time.Time
}

// Puller reads the alerts of the clusters that have the pull switched on. It
// implements am.Source.
type Puller struct {
	o        Options
	interval time.Duration
	log      *slog.Logger
	now      func() time.Time

	mu       sync.Mutex
	leaderFn func(cluster string) bool
	clusters map[string]*state
	changed  chan string

	cancel context.CancelFunc
	done   chan struct{}
}

var _ am.Source = (*Puller)(nil)

// item is one alert of a cluster.
type item struct {
	labels      model.LabelSet
	annotations model.LabelSet
	startsAt    time.Time
	endsAt      time.Time
	missed      int
	resolved    bool
	updatedAt   time.Time
}

type state struct {
	items       map[model.Fingerprint]*item
	lastSuccess time.Time
	lastError   string
	lastErrorAt time.Time
	errors      int64
	reads       int64
	dropped     int
	// sig changes when the alerts do, apart from the end of firing ones.
	sig string
}

// New returns a Puller. Call Start to read in the background.
func New(o Options) *Puller {
	p := &Puller{o: o, interval: o.Interval, log: o.Logger, now: o.Now, leaderFn: o.IsLeader,
		clusters: map[string]*state{}, changed: make(chan string, 64)}
	if p.interval <= 0 {
		p.interval = DefaultInterval
	}
	if p.log == nil {
		p.log = slog.New(slog.DiscardHandler)
	}
	if p.now == nil {
		p.now = time.Now
	}
	return p
}

// SetLeader sets the function that says whether this replica runs the alerts of
// a cluster, for when the alerts service is built after the Puller. Call it
// before Start.
func (p *Puller) SetLeader(f func(cluster string) bool) {
	p.mu.Lock()
	p.leaderFn = f
	p.mu.Unlock()
}

// Interval is the time between reads.
func (p *Puller) Interval() time.Duration { return p.interval }

// Changed implements am.Source.
func (p *Puller) Changed() <-chan string { return p.changed }

func (p *Puller) notify(cluster string) {
	select {
	case p.changed <- cluster:
	default:
	}
}

func (p *Puller) leader(cluster string) bool {
	p.mu.Lock()
	f := p.leaderFn
	p.mu.Unlock()
	return f == nil || f(cluster)
}

// Start reads in the background until Close.
func (p *Puller) Start(ctx context.Context) {
	p.mu.Lock()
	if p.cancel != nil {
		p.mu.Unlock()
		return
	}
	ctx, p.cancel = context.WithCancel(ctx)
	p.done = make(chan struct{})
	done := p.done
	p.mu.Unlock()
	go func() {
		defer close(done)
		p.run(ctx)
	}()
}

// Close stops the background reads.
func (p *Puller) Close() {
	p.mu.Lock()
	cancel, done := p.cancel, p.done
	p.cancel = nil
	p.mu.Unlock()
	if cancel != nil {
		cancel()
		<-done
	}
}

func (p *Puller) run(ctx context.Context) {
	t := time.NewTicker(p.interval)
	defer t.Stop()
	for {
		p.Poll(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// Poll reads every cluster that is due: switch on and leader here. A cluster
// that is not has its alerts dropped. The background loop calls it every interval.
func (p *Puller) Poll(ctx context.Context) {
	var ids []string
	if p.o.Clusters != nil {
		ids = p.o.Clusters()
	}
	var wg sync.WaitGroup
	for _, id := range ids {
		if p.o.Enabled == nil || !p.o.Enabled(id) || !p.leader(id) {
			p.forget(id)
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			p.pollOne(ctx, id)
		}()
	}
	wg.Wait()
	// Clusters that are gone.
	p.mu.Lock()
	var gone []string
	for id := range p.clusters {
		if !slices.Contains(ids, id) {
			gone = append(gone, id)
		}
	}
	p.mu.Unlock()
	for _, id := range gone {
		p.forget(id)
	}
}

// forget drops what is held for cluster; its alerts end for the engine.
func (p *Puller) forget(cluster string) {
	p.mu.Lock()
	_, had := p.clusters[cluster]
	delete(p.clusters, cluster)
	p.mu.Unlock()
	if had {
		p.notify(cluster)
	}
}

func (p *Puller) pollOne(ctx context.Context, cluster string) {
	alerts, err := p.read(ctx, cluster)
	now := p.now()
	p.mu.Lock()
	st := p.clusters[cluster]
	if st == nil {
		st = &state{items: map[model.Fingerprint]*item{}}
		p.clusters[cluster] = st
	}
	st.reads++
	if err != nil {
		st.errors++
		st.lastError, st.lastErrorAt = err.Error(), now
		p.mu.Unlock()
		p.log.Warn("alerts pull: cannot read the alerts", "cluster", cluster, "err", err)
		return
	}
	st.lastSuccess = now
	p.apply(st, alerts, now)
	changed := false
	if sig := st.signature(); sig != st.sig {
		st.sig, changed = sig, true
	}
	p.mu.Unlock()
	if changed {
		p.notify(cluster)
	}
}

// read returns the firing alerts of the metrics source of cluster.
func (p *Puller) read(ctx context.Context, cluster string) ([]ai.PromAlert, error) {
	if p.o.Endpoints == nil {
		return nil, errNoSource
	}
	ep, _, ok := p.o.Endpoints.Effective(cluster)
	if !ok || ep == nil {
		return nil, errNoSource
	}
	all, err := ep.Alerts(ctx)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	for _, a := range all {
		if a.State == "firing" {
			out = append(out, a)
		}
	}
	return out, nil
}

type pullError string

func (e pullError) Error() string { return string(e) }

const errNoSource = pullError("this cluster has no metrics source to read the alerts from")

// apply folds one successful read into the state of a cluster. p.mu is held.
func (p *Puller) apply(st *state, read []ai.PromAlert, now time.Time) {
	end := now.Add(leaseIntervals * p.interval)
	seen := map[model.Fingerprint]bool{}
	st.dropped = 0
	// Alerts already held come first, so that a cluster at its cap keeps them.
	type cand struct {
		fp model.Fingerprint
		ls model.LabelSet
		as model.LabelSet
		at time.Time
	}
	var fresh []cand
	for _, a := range read {
		ls, as, ok := clean(a.Labels, a.Annotations)
		if !ok {
			st.dropped++
			continue
		}
		fp := ls.Fingerprint()
		if seen[fp] {
			continue
		}
		seen[fp] = true
		if it := st.items[fp]; it != nil {
			it.annotations, it.endsAt, it.missed, it.resolved, it.updatedAt = as, end, 0, false, now
			continue
		}
		fresh = append(fresh, cand{fp, ls, as, a.ActiveAt})
	}
	// Not in this read: one miss is forgiven, the second resolves.
	for fp, it := range st.items {
		if seen[fp] {
			continue
		}
		if it.resolved {
			if now.Sub(it.endsAt) > ResolvedKeep {
				delete(st.items, fp)
			}
			continue
		}
		if it.missed++; it.missed >= missesToResolve {
			it.resolved, it.endsAt, it.updatedAt = true, now, now
		}
	}
	slices.SortFunc(fresh, func(a, b cand) int { return strings.Compare(a.fp.String(), b.fp.String()) })
	for _, c := range fresh {
		if len(st.items) >= MaxAlerts {
			st.dropped++
			continue
		}
		start := c.at
		if start.IsZero() || start.After(now) {
			start = now
		}
		st.items[c.fp] = &item{labels: c.ls, annotations: c.as, startsAt: start, endsAt: end, updatedAt: now}
	}
}

// signature changes with the alerts that are held, not with the end of the
// firing ones, which moves with every read.
func (st *state) signature() string {
	var b strings.Builder
	fps := make([]string, 0, len(st.items))
	byFP := map[string]*item{}
	for fp, it := range st.items {
		k := fp.String()
		fps = append(fps, k)
		byFP[k] = it
	}
	sort.Strings(fps)
	for _, k := range fps {
		it := byFP[k]
		b.WriteString(k)
		if it.resolved {
			b.WriteByte('r')
		}
		b.WriteString(it.annotations.String())
		b.WriteByte(';')
	}
	return b.String()
}

// clean validates and clips the labels and annotations of one alert as the
// receiver does (amingest). ok is false for an alert that is not kept.
func clean(labels, annotations map[string]string) (model.LabelSet, model.LabelSet, bool) {
	if len(labels) == 0 || len(labels) > amingest.MaxLabels || len(annotations) > amingest.MaxAnnotations {
		return nil, nil, false
	}
	ls := make(model.LabelSet, len(labels))
	for k, v := range labels {
		if !validName(k) {
			return nil, nil, false
		}
		if v = am.Clip(v, amingest.MaxLabelValue); v != "" {
			ls[model.LabelName(k)] = model.LabelValue(v)
		}
	}
	if ls[model.AlertNameLabel] == "" {
		return nil, nil, false
	}
	as := make(model.LabelSet, len(annotations))
	for k, v := range annotations {
		if !validName(k) {
			return nil, nil, false
		}
		if v = am.Clip(v, amingest.MaxAnnotationValue); v != "" {
			as[model.LabelName(k)] = model.LabelValue(v)
		}
	}
	return ls, as, true
}

func validName(n string) bool {
	return n != "" && len(n) <= amingest.MaxLabelName && model.LegacyValidation.IsValidLabelName(n)
}

// Snapshot implements am.Source: the firing alerts of cluster, and those that
// ended within ResolvedKeep, which the engine reads as resolved.
func (p *Puller) Snapshot(_ context.Context, cluster string) ([]*alert.Alert, error) {
	if cluster == "" {
		cluster = "default"
	}
	now := p.now()
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.clusters[cluster]
	if st == nil {
		return nil, nil
	}
	out := make([]*alert.Alert, 0, len(st.items))
	for fp, it := range st.items {
		if it.resolved && now.Sub(it.endsAt) > ResolvedKeep {
			delete(st.items, fp)
			continue
		}
		out = append(out, alert.New(model.Alert{
			Labels: it.labels, Annotations: it.annotations, StartsAt: it.startsAt, EndsAt: it.endsAt,
		}, it.updatedAt, !it.resolved))
	}
	slices.SortFunc(out, func(a, b *alert.Alert) int {
		return strings.Compare(a.Fingerprint().String(), b.Fingerprint().String())
	})
	return out, nil
}

// Status is what the admin console shows of the pull of one cluster.
type Status struct {
	Enabled         bool      `json:"enabled"`
	LastSuccess     time.Time `json:"lastSuccess,omitzero"`
	LastError       string    `json:"lastError,omitempty"`
	LastErrorAt     time.Time `json:"lastErrorAt,omitzero"`
	Alerts          int       `json:"alerts"`
	Resolved        int       `json:"resolved"`
	Dropped         int       `json:"dropped"`
	Reads           int64     `json:"reads"`
	Errors          int64     `json:"errors"`
	IntervalSeconds int       `json:"intervalSeconds"`
}

// Status describes the pull of cluster as this replica sees it. Only the leader
// reads, so a replica that is not the leader shows the switch and no alerts.
func (p *Puller) Status(cluster string) Status {
	if cluster == "" {
		cluster = "default"
	}
	st := Status{IntervalSeconds: int(p.interval / time.Second)}
	if p.o.Enabled != nil {
		st.Enabled = p.o.Enabled(cluster)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if c := p.clusters[cluster]; c != nil {
		st.LastSuccess, st.LastError, st.LastErrorAt = c.lastSuccess, c.lastError, c.lastErrorAt
		st.Reads, st.Errors, st.Dropped = c.reads, c.errors, c.dropped
		for _, it := range c.items {
			if it.resolved {
				st.Resolved++
			} else {
				st.Alerts++
			}
		}
	}
	return st
}
