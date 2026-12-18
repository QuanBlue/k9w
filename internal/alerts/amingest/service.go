package amingest

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/prometheus/alertmanager/alert"
	"github.com/prometheus/common/model"

	"github.com/QuanBlue/k9w/internal/alerts/am"
	"github.com/QuanBlue/k9w/internal/store"
)

// ResolvedKeep is how long an alert stays after its end, so that the engine
// sees it resolved and tells the receivers.
const ResolvedKeep = 10 * time.Minute

// refreshWithin is how close to its end a re-sent alert is written again: the
// store holds an end that never lapses while the alert is re-sent.
const refreshWithin = time.Minute

// maxStoredBytes bounds the compressed value of one cluster in the store.
const maxStoredBytes = 512 << 10

// Defaults of Options.
const (
	DefaultSyncEvery  = 5 * time.Second
	DefaultRatePerSec = 20.0
	DefaultBurst      = 40
	DefaultTokenTTL   = 10 * time.Second
)

// Options configure a Service. Zero values take the defaults.
type Options struct {
	// Backend is the shared store; nil keeps everything in memory.
	Backend store.Backend
	Now     func() time.Time
	Logger  *slog.Logger
	// Listen is the receiver's address, shown in the status.
	Listen string
	// SyncEvery is how often changes are written and the store is read for the
	// changes of other replicas.
	SyncEvery      time.Duration
	ResolveTimeout time.Duration
	// RatePerSec and Burst are the token bucket of one token.
	RatePerSec float64
	Burst      int
	// MaxActive is the active external alerts of one cluster.
	MaxActive int
	TokenTTL  time.Duration
}

// Service holds the external alerts and the tokens of all clusters.
type Service struct {
	b      store.Backend
	now    func() time.Time
	log    *slog.Logger
	listen string

	syncEvery      time.Duration
	resolveTimeout time.Duration
	rate           float64
	burst          int
	maxActive      int
	tokenTTL       time.Duration

	mu        sync.Mutex
	tokens    tokenCache
	used      map[string]time.Time
	usedDirty bool
	clusters  map[string]*cluster
	buckets   map[string]*bucket
	changed   chan string

	cancel context.CancelFunc
	done   chan struct{}
}

var _ am.Source = (*Service)(nil)

// New returns a Service. Call Start to write in the background.
func New(o Options) *Service {
	s := &Service{
		b: o.Backend, now: o.Now, log: o.Logger, listen: o.Listen,
		syncEvery: o.SyncEvery, resolveTimeout: o.ResolveTimeout, rate: o.RatePerSec, burst: o.Burst,
		maxActive: o.MaxActive, tokenTTL: o.TokenTTL,
		used: map[string]time.Time{}, clusters: map[string]*cluster{},
		buckets: map[string]*bucket{}, changed: make(chan string, 64),
	}
	if s.b == nil {
		s.b = store.NewMemoryBackend()
	}
	if s.now == nil {
		s.now = time.Now
	}
	if s.log == nil {
		s.log = slog.New(slog.DiscardHandler)
	}
	if s.syncEvery <= 0 {
		s.syncEvery = DefaultSyncEvery
	}
	if s.resolveTimeout <= 0 {
		s.resolveTimeout = DefaultResolveTimeout
	}
	if s.rate <= 0 {
		s.rate = DefaultRatePerSec
	}
	if s.burst <= 0 {
		s.burst = DefaultBurst
	}
	if s.maxActive <= 0 {
		s.maxActive = MaxActive
	}
	if s.tokenTTL <= 0 {
		s.tokenTTL = DefaultTokenTTL
	}
	return s
}

type cluster struct {
	view    map[model.Fingerprint]*entry
	pending map[model.Fingerprint]*entry
	bytes   int

	sum     [sha256.Size]byte
	haveSum bool

	received     ring
	dropped      map[string]*ring
	droppedTotal map[string]int64
	receivedAll  int64
	lastReceived time.Time
	lastErr      string
	lastErrAt    time.Time
}

func (s *Service) cl(id string) *cluster {
	c := s.clusters[id]
	if c == nil {
		c = &cluster{
			view: map[model.Fingerprint]*entry{}, pending: map[model.Fingerprint]*entry{},
			dropped: map[string]*ring{}, droppedTotal: map[string]int64{},
		}
		s.clusters[id] = c
	}
	return c
}

func extKey(cluster string) string { return "cluster." + cluster + ".extalerts" }

func clusterOfKey(key string) (string, bool) {
	rest, ok := strings.CutPrefix(key, "cluster.")
	if !ok {
		return "", false
	}
	id, ok := strings.CutSuffix(rest, ".extalerts")
	return id, ok && id != ""
}

// Changed implements am.Source.
func (s *Service) Changed() <-chan string { return s.changed }

func (s *Service) notify(cluster string) {
	select {
	case s.changed <- cluster:
	default:
	}
}

// Result is what one request did.
type Result struct {
	Accepted int
	Dropped  map[string]int
	// Errors says why alerts were dropped (the first few).
	Errors []string
}

func (s *Service) setError(cluster, msg string) {
	s.mu.Lock()
	c := s.cl(cluster)
	c.lastErr, c.lastErrAt = msg, s.now()
	s.mu.Unlock()
}

// Count records a request that was refused before its alerts were read.
func (s *Service) Count(cluster, reason string, n int, msg string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.countLocked(s.cl(cluster), reason, n, msg)
}

func (s *Service) countLocked(c *cluster, reason string, n int, msg string) {
	if n <= 0 {
		return
	}
	now := s.now()
	r := c.dropped[reason]
	if r == nil {
		r = &ring{}
		c.dropped[reason] = r
	}
	r.add(now, n)
	c.droppedTotal[reason] += int64(n)
	if msg != "" {
		c.lastErr, c.lastErrAt = msg, now
	}
}

// Ingest takes alerts of cluster. It never fails: an alert that cannot be
// kept is counted and described in the result.
func (s *Service) Ingest(cluster string, rs []raw) Result {
	res := Result{Dropped: map[string]int{}}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cl(cluster)
	s.pruneLocked(c, now)
	active := 0
	for _, e := range c.view {
		if !e.resolved(now) {
			active++
		}
	}
	changed := false
	drop := func(reason, msg string) {
		res.Dropped[reason]++
		if len(res.Errors) < 5 {
			res.Errors = append(res.Errors, msg)
		}
		s.countLocked(c, reason, 1, msg)
	}
	for i, r := range rs {
		e, err := normalize(r, now, s.resolveTimeout)
		if err != nil {
			drop(reasonOf(err), fmt.Sprintf("alert %d: %v", i, err))
			continue
		}
		if e.resolved(now) && now.Sub(e.EndsAt) > ResolvedKeep {
			drop(ReasonStale, fmt.Sprintf("alert %d: resolved %s ago, not kept", i, now.Sub(e.EndsAt).Round(time.Second)))
			continue
		}
		old := c.view[e.fp]
		switch {
		case old == nil:
			if !e.resolved(now) && active >= s.maxActive {
				drop(ReasonCap, fmt.Sprintf("alert %d: the cluster already has %d active external alerts", i, s.maxActive))
				continue
			}
			if e.resolved(now) && len(c.view) >= 2*s.maxActive {
				drop(ReasonCap, fmt.Sprintf("alert %d: too many resolved alerts are kept", i))
				continue
			}
			if c.bytes+e.rawSize() > MaxClusterBytes {
				drop(ReasonSize, fmt.Sprintf("alert %d: the external alerts of the cluster fill their %d bytes", i, MaxClusterBytes))
				continue
			}
			c.view[e.fp], c.pending[e.fp] = e, e
			c.bytes += e.rawSize()
			if !e.resolved(now) {
				active++
			}
			changed = true
		default:
			wasResolved := old.resolved(now)
			dirty := wasResolved != e.resolved(now) || !old.sameContent(e) || (e.resolved(now) && !old.EndsAt.Equal(e.EndsAt))
			if !dirty && !e.resolved(now) && old.persistedEnd.Sub(now) < refreshWithin {
				dirty = true
			}
			if delta := e.rawSize() - old.rawSize(); delta > 0 && c.bytes+delta > MaxClusterBytes {
				drop(ReasonSize, fmt.Sprintf("alert %d: the external alerts of the cluster fill their %d bytes", i, MaxClusterBytes))
				continue
			}
			if wasResolved && !e.resolved(now) {
				if active >= s.maxActive {
					drop(ReasonCap, fmt.Sprintf("alert %d: the cluster already has %d active external alerts", i, s.maxActive))
					continue
				}
				active++
			} else if !wasResolved && e.resolved(now) {
				active--
			}
			if e.StartsAt.After(old.StartsAt) && !wasResolved {
				e.StartsAt = old.StartsAt
			}
			e.persistedEnd = old.persistedEnd
			c.bytes += e.rawSize() - old.rawSize()
			c.view[e.fp] = e
			if dirty {
				c.pending[e.fp] = e
				changed = true
			} else if p := c.pending[e.fp]; p != nil {
				c.pending[e.fp] = e
			}
		}
		res.Accepted++
	}
	if res.Accepted > 0 {
		c.received.add(now, res.Accepted)
		c.receivedAll += int64(res.Accepted)
		c.lastReceived = now
	}
	if changed {
		s.notify(cluster)
	}
	return res
}

// pruneLocked forgets the alerts that ended more than ResolvedKeep ago.
func (s *Service) pruneLocked(c *cluster, now time.Time) {
	for fp, e := range c.view {
		if now.Sub(e.EndsAt) > ResolvedKeep {
			c.bytes -= e.rawSize()
			delete(c.view, fp)
			delete(c.pending, fp)
		}
	}
}

// reconcileLocked makes the view the stored alerts, overlaid with what this
// replica has not written yet and with what it holds newer than the store.
func (s *Service) reconcileLocked(c *cluster, stored map[model.Fingerprint]*entry, now time.Time) {
	view := make(map[model.Fingerprint]*entry, len(stored)+len(c.pending))
	for fp, se := range stored {
		if now.Sub(se.EndsAt) > ResolvedKeep {
			continue
		}
		if p := c.pending[fp]; p != nil {
			if !p.UpdatedAt.Before(se.UpdatedAt) {
				p.persistedEnd = se.EndsAt
				view[fp] = p
				continue
			}
			delete(c.pending, fp)
		}
		if l := c.view[fp]; l != nil && l.UpdatedAt.After(se.UpdatedAt) {
			l.persistedEnd = se.EndsAt
			view[fp] = l
			continue
		}
		view[fp] = se
	}
	for fp, p := range c.pending {
		if now.Sub(p.EndsAt) > ResolvedKeep {
			delete(c.pending, fp)
			continue
		}
		if _, ok := view[fp]; !ok {
			view[fp] = p
		}
	}
	c.view = view
	c.bytes = 0
	for _, e := range view {
		c.bytes += e.rawSize()
	}
}

// Snapshot implements am.Source: the active external alerts of cluster, read
// from the store (so those another replica received are in), and the ones that
// ended within ResolvedKeep, which the engine reads as resolved.
func (s *Service) Snapshot(ctx context.Context, cluster string) ([]*alert.Alert, error) {
	if cluster == "" {
		cluster = "default"
	}
	snap, err := s.b.Load(ctx)
	if err != nil {
		return nil, err
	}
	raw := snap.Data[extKey(cluster)]
	stored, err := decodeAlerts(raw)
	if err != nil {
		return nil, err
	}
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cl(cluster)
	s.reconcileLocked(c, stored, now)
	c.sum, c.haveSum = sha256.Sum256(raw), true
	out := make([]*alert.Alert, 0, len(c.view))
	for _, e := range c.view {
		out = append(out, e.toAlert())
	}
	slices.SortFunc(out, func(a, b *alert.Alert) int {
		return strings.Compare(a.Fingerprint().String(), b.Fingerprint().String())
	})
	return out, nil
}

// Sync writes what changed, the last use of tokens, and reads the store for
// the changes of other replicas. The background loop calls it every SyncEvery.
func (s *Service) Sync(ctx context.Context) error {
	var errs []error
	if err := s.flushUsed(ctx); err != nil {
		errs = append(errs, err)
	}
	s.mu.Lock()
	ids := make([]string, 0, len(s.clusters))
	for id, c := range s.clusters {
		if len(c.pending) > 0 {
			ids = append(ids, id)
		}
	}
	for id, b := range s.buckets {
		if b.idle(s.now()) {
			delete(s.buckets, id)
		}
	}
	s.mu.Unlock()
	for _, id := range ids {
		if err := s.flushCluster(ctx, id); err != nil {
			s.setError(id, "cannot write the external alerts: "+err.Error())
			errs = append(errs, err)
		}
	}
	if err := s.poll(ctx); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// flushCluster writes the pending alerts of one cluster.
func (s *Service) flushCluster(ctx context.Context, id string) error {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := s.b.Load(ctx)
		if err != nil {
			return err
		}
		stored, err := decodeAlerts(snap.Data[extKey(id)])
		if err != nil {
			// A value nobody can read is replaced rather than kept forever.
			s.log.Warn("amingest: replacing an unreadable value", "cluster", id, "err", err)
			stored = map[model.Fingerprint]*entry{}
		}
		now := s.now()
		s.mu.Lock()
		c := s.cl(id)
		sent := make(map[model.Fingerprint]*entry, len(c.pending))
		for fp, p := range c.pending {
			sent[fp] = p
		}
		s.mu.Unlock()
		if len(sent) == 0 {
			return nil
		}
		for fp, p := range sent {
			if cur, ok := stored[fp]; !ok || !p.UpdatedAt.Before(cur.UpdatedAt) {
				cp := *p
				stored[fp] = &cp
			}
		}
		for fp, e := range stored {
			if now.Sub(e.EndsAt) > ResolvedKeep {
				delete(stored, fp)
			}
		}
		val, err := encodeAlerts(stored)
		if err != nil {
			return err
		}
		if len(val) > maxStoredBytes {
			for fp, e := range stored {
				if e.resolved(now) {
					delete(stored, fp)
				}
			}
			if val, err = encodeAlerts(stored); err != nil {
				return err
			}
			if len(val) > maxStoredBytes {
				return fmt.Errorf("the external alerts take %d bytes compressed, more than the %d allowed", len(val), maxStoredBytes)
			}
		}
		data := cloneData(snap.Data)
		data[extKey(id)] = val
		err = s.b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return err
		}
		s.mu.Lock()
		c = s.cl(id)
		for fp, p := range sent {
			if c.pending[fp] == p {
				delete(c.pending, fp)
			}
		}
		for _, e := range stored {
			e.persistedEnd = e.EndsAt
		}
		s.reconcileLocked(c, stored, now)
		c.sum, c.haveSum = sha256.Sum256(val), true
		s.mu.Unlock()
		s.notify(id)
		return nil
	}
	return store.ErrConflict
}

// poll reads the store once and tells Changed about every cluster whose
// alerts another replica changed.
func (s *Service) poll(ctx context.Context) error {
	snap, err := s.b.Load(ctx)
	if err != nil {
		return err
	}
	now := s.now()
	seen := map[string]bool{}
	var changed []string
	s.mu.Lock()
	for key, val := range snap.Data {
		id, ok := clusterOfKey(key)
		if !ok {
			continue
		}
		seen[id] = true
		c := s.cl(id)
		sum := sha256.Sum256(val)
		if c.haveSum && sum == c.sum {
			continue
		}
		c.sum, c.haveSum = sum, true
		if stored, err := decodeAlerts(val); err == nil {
			s.reconcileLocked(c, stored, now)
		}
		changed = append(changed, id)
	}
	for id, c := range s.clusters {
		if !seen[id] && c.haveSum && len(c.pending) == 0 {
			// The value was removed (a restore, an operator): the alerts are gone.
			c.haveSum = false
			s.reconcileLocked(c, nil, now)
			changed = append(changed, id)
		}
	}
	s.mu.Unlock()
	for _, id := range changed {
		s.notify(id)
	}
	return nil
}

// Start writes in the background until Close.
func (s *Service) Start(ctx context.Context) {
	ctx, s.cancel = context.WithCancel(ctx)
	s.done = make(chan struct{})
	go func() {
		defer close(s.done)
		t := time.NewTicker(s.syncEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := s.Sync(ctx); err != nil && ctx.Err() == nil {
					s.log.Warn("amingest: sync failed", "err", err)
				}
			}
		}
	}()
}

// Close stops the loop and writes what is pending.
func (s *Service) Close() {
	if s.cancel != nil {
		s.cancel()
		<-s.done
		s.cancel = nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.Sync(ctx); err != nil {
		s.log.Warn("amingest: final write failed", "err", err)
	}
}

// bucket is a token bucket.
type bucket struct {
	tokens float64
	last   time.Time
}

func (b *bucket) idle(now time.Time) bool { return now.Sub(b.last) > 10*time.Minute }

// Allow takes one request of token id from its bucket.
func (s *Service) Allow(id string) bool {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	b := s.buckets[id]
	if b == nil {
		b = &bucket{tokens: float64(s.burst), last: now}
		s.buckets[id] = b
	}
	b.tokens = min(float64(s.burst), b.tokens+now.Sub(b.last).Seconds()*s.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// ring counts events of the last minute in one-second buckets.
type ring struct {
	n     [60]int
	stamp [60]int64
}

func (r *ring) add(now time.Time, n int) {
	sec := now.Unix()
	i := int(sec % 60)
	if r.stamp[i] != sec {
		r.stamp[i], r.n[i] = sec, 0
	}
	r.n[i] += n
}

func (r *ring) sum(now time.Time) int {
	sec, t := now.Unix(), 0
	for i := range r.n {
		if r.stamp[i] > sec-60 && r.stamp[i] <= sec {
			t += r.n[i]
		}
	}
	return t
}

// Backend is the store of the receiver's state.
func (s *Service) Backend() store.Backend { return s.b }
