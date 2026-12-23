package rightsizing

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// Sources of the usage.
const (
	SourcePrometheus = "prometheus"
	SourceSamples    = "metrics-server"
)

// PodSample is what one container of one pod of a workload uses now.
type PodSample struct {
	Key      Key
	CPU, Mem int64 // millicores, bytes
}

// Options of an Engine.
type Options struct {
	// Backend keeps the hours; nil keeps them in memory. Limit bounds the
	// stored bytes (MaxStored for a Secret, 0 for none).
	Backend store.Backend
	Limit   int
	// Sample reads the usage of every container of the cluster k9w runs in
	// from metrics-server, with k9w's own account; nil never samples.
	Sample func(context.Context) ([]PodSample, error)
	// Prometheus returns the query function of the configured Prometheus, nil
	// when there is none. It is asked on every use: the setting can change.
	Prometheus func() Query
	Interval   time.Duration // between samples
	Retention  time.Duration // how long hours are kept
	Now        func() time.Time
	Logger     *slog.Logger
}

const (
	flushEvery = 5 * time.Minute
	// promFresh is how long an answer of Prometheus is reused: the queries
	// cover days.
	promFresh   = 10 * time.Minute
	promFailed  = 30 * time.Second
	storeFresh  = 30 * time.Second
	callTimeout = 30 * time.Second
)

// Engine samples, stores and answers usage. It is safe for concurrent use.
type Engine struct {
	o   Options
	src func() (Query, string)

	mu sync.Mutex
	// open holds the samples of the hours not yet finished and written.
	open     map[int64]map[Key]*acc
	lastSlot int64
	stored   data
	storedAt time.Time
	flushed  time.Time

	flushMu sync.Mutex

	promMu    sync.Mutex
	prom      map[promCacheKey]promAnswer
	promCalls map[promCacheKey]*promCall

	runMu sync.Mutex
	stop  context.CancelFunc
	done  chan struct{}
}

// New builds an engine; Start begins sampling.
func New(o Options) *Engine {
	if o.Backend == nil {
		o.Backend, o.Limit = store.NewMemoryBackend(), 0
	}
	if o.Interval <= 0 {
		o.Interval = time.Minute
	}
	if o.Retention <= 0 {
		o.Retention = MaxOwnDays * 24 * time.Hour
	}
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	return &Engine{o: o, open: map[int64]map[Key]*acc{}, flushed: o.Now()}
}

// SetPrometheus sets where a configured Prometheus comes from. Call it before
// Start and before the engine is asked for anything.
func (e *Engine) SetPrometheus(f func() Query) { e.o.Prometheus = f }

// SetSource sets where the Prometheus of the primary cluster comes from, with a
// scope that changes whenever the source does (so that the answers of an old
// source are not reused). It replaces SetPrometheus.
func (e *Engine) SetSource(f func() (Query, string)) { e.src = f }

// source is the Prometheus of the primary cluster now, and its scope.
func (e *Engine) source() (Query, string) {
	if e.src != nil {
		return e.src()
	}
	if e.o.Prometheus == nil {
		return nil, ""
	}
	return e.o.Prometheus(), ""
}

func (e *Engine) query() Query {
	q, _ := e.source()
	return q
}

// Start samples every Interval until Close.
func (e *Engine) Start() {
	if e == nil || e.o.Sample == nil {
		return
	}
	e.runMu.Lock()
	defer e.runMu.Unlock()
	if e.stop != nil {
		return
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	e.stop, e.done = cancel, done
	go func() {
		defer close(done)
		t := time.NewTicker(e.o.Interval)
		defer t.Stop()
		var told time.Time
		for {
			if err := e.Tick(ctx); err != nil && ctx.Err() == nil && time.Since(told) > time.Hour {
				told = time.Now()
				e.o.Logger.Warn("rightsizing: cannot sample the usage", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
}

// Pause is Close for a feature that is switched off: it stops sampling, writes
// what is pending (the stored hours stay, so that switching on again continues
// them) and frees what the engine holds in memory. Start resumes.
func (e *Engine) Pause() {
	if e == nil {
		return
	}
	e.Close()
	e.mu.Lock()
	e.open, e.lastSlot, e.stored, e.storedAt = map[int64]map[Key]*acc{}, 0, nil, time.Time{}
	e.mu.Unlock()
	e.promMu.Lock()
	e.prom = nil
	e.promCalls = nil
	e.promMu.Unlock()
}

// Close stops sampling and writes what is pending.
func (e *Engine) Close() {
	if e == nil {
		return
	}
	e.runMu.Lock()
	if e.stop != nil {
		e.stop()
		<-e.done
		e.stop, e.done = nil, nil
	}
	e.runMu.Unlock()
	if err := e.Flush(context.Background()); err != nil {
		e.o.Logger.Warn("rightsizing: cannot write the samples", "err", err)
	}
}

// Tick takes one sample, at most one per interval, and writes the hours when
// they are due. With a Prometheus configured it samples nothing.
func (e *Engine) Tick(ctx context.Context) error {
	if e.o.Sample == nil || e.query() != nil {
		return nil
	}
	now := e.o.Now()
	slot := now.UnixNano() / int64(e.o.Interval)
	e.mu.Lock()
	seen := slot == e.lastSlot
	e.mu.Unlock()
	if seen {
		return nil
	}
	sctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	samples, err := e.o.Sample(sctx)
	if err != nil {
		return err
	}
	// The busiest pod of each workload container.
	top := map[Key][2]int64{}
	for _, s := range samples {
		v := top[s.Key]
		top[s.Key] = [2]int64{max(v[0], s.CPU), max(v[1], s.Mem)}
	}
	hour := now.Unix() / 3600
	e.mu.Lock()
	e.lastSlot = slot
	h := e.open[hour]
	if h == nil {
		h = map[Key]*acc{}
		e.open[hour] = h
	}
	for k, v := range top {
		a := h[k]
		if a == nil {
			if len(h) >= maxSeries {
				continue
			}
			a = &acc{}
			h[k] = a
		}
		a.cpu, a.mem = append(a.cpu, v[0]), append(a.mem, v[1])
	}
	due := now.Sub(e.flushed) >= flushEvery
	e.mu.Unlock()
	if due {
		return e.Flush(ctx)
	}
	return nil
}

// pending is the samples in memory as buckets. The caller holds e.mu.
func (e *Engine) pending() data {
	out := data{}
	for hour, m := range e.open {
		for k, a := range m {
			out[k.String()] = addBucket(out[k.String()], a.bucket(hour))
		}
	}
	return out
}

// Flush merges the samples in memory into the stored hours. Finished hours then
// leave memory; what cannot be written is kept for the next call.
func (e *Engine) Flush(ctx context.Context) error {
	e.flushMu.Lock()
	defer e.flushMu.Unlock()
	now := e.o.Now()
	hour := now.Unix() / 3600
	e.mu.Lock()
	// Hours too old to keep do not wait for a store that stays away.
	maps.DeleteFunc(e.open, func(h int64, _ map[Key]*acc) bool { return h < e.from(now) })
	add := e.pending()
	e.flushed = now
	e.mu.Unlock()
	if len(add) == 0 {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, callTimeout)
	defer cancel()
	d, err := save(ctx, e.o.Backend, add, e.from(now), hour-HotHours, e.o.Limit)
	if err != nil {
		return err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	e.stored, e.storedAt = d, now
	maps.DeleteFunc(e.open, func(h int64, _ map[Key]*acc) bool { return h < hour })
	return nil
}

// from is the oldest hour of the window.
func (e *Engine) from(now time.Time) int64 { return now.Add(-e.o.Retention).Unix() / 3600 }

// promCacheKey is one window of one source.
type promCacheKey struct {
	scope  string
	window time.Duration
}

// promAnswer is the answer of Prometheus for one window.
type promAnswer struct {
	usage   map[promKey]Usage
	missing string
	at      time.Time
	err     error
}

// Source is where usage comes from now: the Prometheus when there is one, else
// k9w's own samples.
func (e *Engine) Source() string {
	if e.query() != nil {
		return SourcePrometheus
	}
	return SourceSamples
}

// Usages is the usage over a period, by container.
type Usages struct {
	Source string
	Period Period
	// Missing says why the source has no usage of any container, and what to do.
	Missing string
	get     func(Key) (Usage, bool)
}

// Get returns the usage of one container; false when nothing is known of it.
func (u Usages) Get(k Key) (Usage, bool) {
	if u.get == nil {
		return Usage{}, false
	}
	return u.get(k)
}

// Usage reads the period from the configured source. A period the source
// cannot answer is an error (CheckPeriod).
func (e *Engine) Usage(ctx context.Context, p Period) (Usages, error) {
	if err := CheckPeriod(p, e.Source()); err != nil {
		return Usages{Source: e.Source(), Period: p}, err
	}
	if q, scope := e.source(); q != nil {
		return e.UsageFrom(ctx, scope, q, p)
	}
	now := e.o.Now()
	e.mu.Lock()
	fresh := e.stored != nil && now.Sub(e.storedAt) < storeFresh
	e.mu.Unlock()
	if !fresh {
		lctx, cancel := context.WithTimeout(ctx, callTimeout)
		defer cancel()
		d, err := load(lctx, e.o.Backend)
		if err != nil {
			e.o.Logger.Warn("rightsizing: cannot read the stored samples", "err", err)
			return Usages{Source: SourceSamples, Period: p}, errors.New("cannot read the stored samples")
		}
		e.mu.Lock()
		e.stored, e.storedAt = d, now
		e.mu.Unlock()
	}
	e.mu.Lock()
	// stored is replaced, never changed, so it can be read without the lock.
	stored, open := e.stored, e.pending()
	e.mu.Unlock()
	from := now.Add(-p.Window()).Unix() / 3600
	return Usages{Source: SourceSamples, Period: p, get: func(k Key) (Usage, bool) {
		name := k.String()
		list := append([]Bucket(nil), stored[name]...)
		for _, b := range open[name] {
			list = addBucket(list, b)
		}
		u := summarize(list, from, e.o.Interval)
		return u, u.Hours > 0
	}}, nil
}

// UsageFrom reads the period from the Prometheus q, the one of the primary
// cluster or of another cluster; scope names the source for the cache.
func (e *Engine) UsageFrom(ctx context.Context, scope string, q Query, p Period) (Usages, error) {
	m, missing, err := e.fromProm(ctx, scope, q, p.Window())
	if err != nil {
		return Usages{Source: SourcePrometheus, Period: p}, err
	}
	return Usages{Source: SourcePrometheus, Period: p, Missing: missing, get: func(k Key) (Usage, bool) {
		u, ok := m[promKey{k.Namespace, k.Name, k.Container}]
		return u, ok
	}}, nil
}

type promCall struct {
	done    chan struct{}
	usage   map[promKey]Usage
	missing string
	err     error
}

func (e *Engine) fromProm(ctx context.Context, scope string, q Query, window time.Duration) (map[promKey]Usage, string, error) {
	now := e.o.Now()
	key := promCacheKey{scope, window}

	e.promMu.Lock()
	if e.prom == nil {
		e.prom = map[promCacheKey]promAnswer{}
	}
	if len(e.prom) > 64 {
		clear(e.prom)
	}
	a, ok := e.prom[key]
	ttl := promFresh
	if a.err != nil || a.missing != "" {
		ttl = promFailed
	}
	if ok && now.Sub(a.at) < ttl {
		e.promMu.Unlock()
		return a.usage, a.missing, a.err
	}
	if e.promCalls == nil {
		e.promCalls = map[promCacheKey]*promCall{}
	}
	call := e.promCalls[key]
	if call == nil {
		call = &promCall{done: make(chan struct{})}
		e.promCalls[key] = call
		go func() {
			// One answer is shared: a caller that goes away must not fail the others.
			pctx, cancel := context.WithTimeout(context.Background(), callTimeout)
			defer cancel()
			usage, err := promUsage(pctx, q, window)
			missing := ""
			if err == nil && len(usage) == 0 {
				missing = missingUsage(pctx, q)
			}
			e.promMu.Lock()
			if e.prom == nil {
				e.prom = map[promCacheKey]promAnswer{}
			}
			e.prom[key] = promAnswer{usage: usage, missing: missing, err: err, at: now}
			call.usage, call.missing, call.err = usage, missing, err
			if e.promCalls[key] == call {
				delete(e.promCalls, key)
			}
			e.promMu.Unlock()
			close(call.done)
		}()
	}
	e.promMu.Unlock()

	select {
	case <-call.done:
		return call.usage, call.missing, call.err
	case <-ctx.Done():
		return nil, "", ctx.Err()
	}
}
