package ws

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Source lists and watches Tables for one identity.
type Source interface {
	ListTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error)
	WatchTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, rv string) (Stream, error)
}

// Scoper is implemented by sources that know from discovery whether a
// resource is namespaced. found is false for resources discovery lacks.
type Scoper interface {
	Scope(ctx context.Context, gvr kube.GVR) (namespaced, found bool, err error)
}

// CachedScoper is implemented by sources that can report discovery scope from
// an in-memory cache without blocking on network I/O.
type CachedScoper interface {
	ScopeCached(gvr kube.GVR) (namespaced, found, cached bool)
}

// Stream is an open watch.
type Stream interface {
	Next() (kube.Event, error)
	Close() error
}

// SourceFunc returns the Source acting as an identity.
type SourceFunc func(kube.Identity) (Source, error)

// ClientSource adapts kube.Factory to SourceFunc.
func ClientSource(f *kube.Factory) SourceFunc {
	return func(id kube.Identity) (Source, error) {
		c, err := f.For(id)
		if err != nil {
			return nil, err
		}
		return clientSource{c}, nil
	}
}

// FactoryFunc returns the factory of the cluster an identity names.
type FactoryFunc func(kube.Identity) (*kube.Factory, error)

// ClusterSource is ClientSource for a registry of clusters: the identity's
// Cluster picks the factory.
func ClusterSource(f FactoryFunc) SourceFunc {
	return func(id kube.Identity) (Source, error) {
		fac, err := f(id)
		if err != nil {
			return nil, err
		}
		c, err := fac.For(id)
		if err != nil {
			return nil, err
		}
		return clientSource{c}, nil
	}
}

// ClusterStreams is ClientStreams for a registry of clusters.
func ClusterStreams(f FactoryFunc) StreamerFunc {
	return func(id kube.Identity) (Streamer, error) {
		fac, err := f(id)
		if err != nil {
			return nil, err
		}
		c, err := fac.For(id)
		if err != nil {
			return nil, err
		}
		return clientSource{c}, nil
	}
}

type clientSource struct{ c *kube.Client }

var _ AccessChecker = clientSource{}
var _ DebugStreamer = clientSource{}

func (s clientSource) Can(ctx context.Context, a kube.Access) (bool, error) { return s.c.Can(ctx, a) }

func (s clientSource) ListTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error) {
	if gvr == kube.HelmGVR {
		// Helm releases live in Secrets; the virtual resource is served from them.
		return s.c.HelmTable(ctx, ns)
	}
	return s.c.ListTable(ctx, gvr, ns, sel, cont)
}

func (s clientSource) WatchTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, rv string) (Stream, error) {
	if gvr == kube.HelmGVR {
		w, err := s.c.WatchHelm(ctx, ns, rv)
		if err != nil {
			return nil, err
		}
		return w, nil
	}
	return s.c.WatchTable(ctx, gvr, ns, sel, rv)
}

func (s clientSource) Scope(ctx context.Context, gvr kube.GVR) (bool, bool, error) {
	return s.c.Scope(ctx, gvr)
}

func (s clientSource) ScopeCached(gvr kube.GVR) (bool, bool, bool) {
	return s.c.ScopeCached(gvr)
}

func (s clientSource) Logs(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
	return s.c.Logs(ctx, ns, pod, o)
}

func (s clientSource) Exec(ctx context.Context, ns, pod string, o kube.ExecOptions) (int, error) {
	return s.c.Exec(ctx, ns, pod, o)
}

func (s clientSource) AddEphemeralContainer(ctx context.Context, ns, pod string, spec kube.EphemeralSpec) (string, error) {
	return s.c.AddEphemeralContainer(ctx, ns, pod, spec)
}

func (s clientSource) CreateDebugCopy(ctx context.Context, ns, src string, o kube.CopyOptions) (string, string, error) {
	return s.c.CreateDebugCopy(ctx, ns, src, o)
}

func (s clientSource) CreateNodeDebugPod(ctx context.Context, ns, node string, o kube.NodeOptions) (string, string, error) {
	return s.c.CreateNodeDebugPod(ctx, ns, node, o)
}

func (s clientSource) WaitContainerRunning(ctx context.Context, ns, pod, container string, kind kube.ContainerKind, progress func(string)) error {
	return s.c.WaitContainerRunning(ctx, ns, pod, container, kind, progress)
}

func (s clientSource) Attach(ctx context.Context, ns, pod, container string, o kube.ExecOptions) (int, error) {
	return s.c.Attach(ctx, ns, pod, container, o)
}

func (s clientSource) DeleteDebugPod(ctx context.Context, ns, name string) error {
	return s.c.DeleteDebugPod(ctx, ns, name)
}

// DebugStreamer runs debug container operations using the user's impersonated
// Kubernetes identity. clientSource implements it; tests use a fake.
type DebugStreamer interface {
	AddEphemeralContainer(ctx context.Context, ns, pod string, spec kube.EphemeralSpec) (string, error)
	CreateDebugCopy(ctx context.Context, ns, src string, o kube.CopyOptions) (podName, container string, err error)
	CreateNodeDebugPod(ctx context.Context, ns, node string, o kube.NodeOptions) (podName, container string, err error)
	WaitContainerRunning(ctx context.Context, ns, pod, container string, kind kube.ContainerKind, progress func(string)) error
	Attach(ctx context.Context, ns, pod, container string, o kube.ExecOptions) (int, error)
	DeleteDebugPod(ctx context.Context, ns, name string) error
}

// Streamer opens log and exec streams for one identity.
type Streamer interface {
	Logs(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error)
	Exec(ctx context.Context, ns, pod string, o kube.ExecOptions) (int, error)
}

// StreamerFunc returns the Streamer acting as an identity.
type StreamerFunc func(kube.Identity) (Streamer, error)

// ClientStreams adapts kube.Factory to StreamerFunc.
func ClientStreams(f *kube.Factory) StreamerFunc {
	return func(id kube.Identity) (Streamer, error) {
		c, err := f.For(id)
		if err != nil {
			return nil, err
		}
		return clientSource{c}, nil
	}
}

// HubOptions tunes the hub. Zero values get the defaults.
type HubOptions struct {
	Linger      time.Duration // keep a watch this long after the last subscriber leaves (30 s)
	Tick        time.Duration // coalescing interval (200 ms)
	RetryBase   time.Duration // first retry delay after a failure (1 s)
	MaxRetries  int           // >0: consecutive initial list failures before giving up; 0: keep retrying with backoff
	ListTimeout time.Duration // per page (20 s)
	SlowList    time.Duration // a first page later than this is reported as stale (10 s)
	Logger      *slog.Logger

	// MaxWatches and MaxWatchesPerIdentity bound the open watches, lingering
	// ones included (512 and 64).
	MaxWatches            int
	MaxWatchesPerIdentity int
	// MaxRows and MaxRowsPerIdentity bound the rows the watches cache: all of
	// them, and those of one identity (DefaultMaxRows, DefaultMaxRowsPerIdentity).
	// The watch count alone does not bound memory: a watch of a large table
	// costs about 0.5 KiB per row, and the selectors make 64 copies of it.
	MaxRows            int
	MaxRowsPerIdentity int
	// HealthyAfter is how long a watch must run for the next failure to start
	// the retry delays over (30 s).
	HealthyAfter time.Duration

	UsageInterval  time.Duration // metrics poll interval for pods, nodes and stats (15 s)
	UsageBackoff   time.Duration // poll interval while metrics fail (60 s)
	MetricsTimeout time.Duration // per metrics poll (10 s)

	// Volumes, when set, adds USED and %USED to the persistentvolumeclaims and
	// persistentvolumes tables. Nil leaves those tables as the server sends them.
	Volumes VolumeStats

	// OnUsage, when set, is called after each successful cluster stats poll with
	// the cluster id ("" for the primary cluster) and CPU/memory percentages.
	OnUsage func(cluster string, cpu, mem int64)
}

func (o *HubOptions) defaults() {
	if o.Linger == 0 {
		o.Linger = 30 * time.Second
	}
	if o.Tick == 0 {
		o.Tick = 200 * time.Millisecond
	}
	if o.RetryBase == 0 {
		o.RetryBase = time.Second
	}
	if o.SlowList == 0 {
		o.SlowList = 10 * time.Second
	}
	if o.ListTimeout == 0 {
		o.ListTimeout = kube.DefaultReadTimeout
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.MaxWatches == 0 {
		o.MaxWatches = 512
	}
	if o.MaxWatchesPerIdentity == 0 {
		o.MaxWatchesPerIdentity = 64
	}
	if o.MaxRows == 0 {
		o.MaxRows = DefaultMaxRows
	}
	if o.MaxRowsPerIdentity == 0 {
		o.MaxRowsPerIdentity = DefaultMaxRowsPerIdentity
	}
	if o.HealthyAfter == 0 {
		o.HealthyAfter = 30 * time.Second
	}
	if o.UsageInterval == 0 {
		o.UsageInterval = 15 * time.Second
	}
	if o.UsageBackoff == 0 {
		o.UsageBackoff = 60 * time.Second
	}
	if o.MetricsTimeout == 0 {
		o.MetricsTimeout = 10 * time.Second
	}
}

// Default row budgets. Measured (2026-12, Go heap after a collection): a cached
// row costs about 430 bytes for a ConfigMap and 540 for a pod row of nine
// columns, so 100 000 rows are 40 to 55 MiB for one identity and 200 000 are 80
// to 105 MiB for the process. The process needs more than that: about 750 bytes
// of RSS per row without a memory limit, and its own base of some 35 MiB. Under
// the 192Mi of the chart the 90% soft limit holds it, with little to spare at
// the full budget; listing large pod tables takes far more while it runs
// (docs/benchmark.md). A table of a few thousand rows, even in a dozen views,
// is far below these budgets.
const (
	DefaultMaxRowsPerIdentity = 100_000
	DefaultMaxRows            = 200_000
)

// ErrTooManyWatches is returned by Subscribe when a watch budget is full: the
// number of watches, or the rows they cache.
var ErrTooManyWatches = errors.New("too many open watches")

// tooManyWatchesMsg is what the client is told when a budget is full.
const tooManyWatchesMsg = "too many open watches; close some views and try again"

// Hub owns the watches. A watch is keyed by (identity, gvr, namespace), so a
// watch opened for one identity never feeds another.
type Hub struct {
	src SourceFunc
	opt HubOptions

	mu      sync.Mutex
	watches map[watchKey]*watch
	stats   map[string]*statsPoll // by identity key
	usage   map[string]usageRing  // by cluster, for the header graph
	now     func() time.Time
	hidden  func(kube.Identity, kube.GVR) func(ns, name string) bool

	rmu     sync.Mutex     // leaf lock: the row counters
	rowsBy  map[string]int // rows cached per identity
	rowsAll int
}

type watchKey struct {
	identity string
	cluster  string // the cluster of the identity, "" for the primary one
	gvr      kube.GVR
	ns       string
	sel      kube.Selectors
	// hidden is whether the row filter of protected namespaces applies. The
	// identity key leaves out the account's own groups, which decide it, so
	// watches are never shared across it.
	hidden bool
}

// NewHub creates a hub.
func NewHub(src SourceFunc, opt HubOptions) *Hub {
	opt.defaults()
	return &Hub{src: src, opt: opt, watches: map[watchKey]*watch{}, stats: map[string]*statsPoll{}, usage: map[string]usageRing{}, now: time.Now}
}

// Sub is one subscriber stream.
type Sub struct {
	ID string
	// Selectors narrow the list; they are part of the watch key.
	Selectors kube.Selectors
	// Send queues a complete frame. It must not block.
	Send func(frame []byte)
	// SendBody, when set, queues the frame of body (a frame without the
	// subscription id) without copying body: the frames of a change are shared
	// by every subscriber of the table, and a metrics poll of 20,000 pods is
	// about 6 MiB of them. It must not block, nor keep or change body beyond
	// sending it. Nil sends withID(ID, body) through Send.
	SendBody func(body []byte)
	// Ended is called after the server sent a terminal err frame and
	// released the subscription.
	Ended func()
	// Listed, when set, is told once how the first list of the watch ended: nil,
	// or why it was given up. ns is the namespace that was listed ("" for all).
	// It runs on its own goroutine.
	Listed func(ns string, err error)
	told   bool // Listed was called; guarded by the watch's mu
	// Wait, when set, blocks until the subscriber can take more frames and
	// returns false when it is gone. The snapshot of a cached table, and a
	// change too large for one frame, are sent in chunks paced by it, so that a
	// table larger than the send queue does not make the client "too slow". Nil
	// sends them at once.
	Wait func() bool

	w  *watch     // guarded by Hub.mu
	st *statsPoll // guarded by Hub.mu
	// histSent is whether the hour before was sent with the figures; guarded by Hub.mu.
	histSent bool

	// Paced sending; guarded by the watch's mu. While replaying (a snapshot or
	// a large change), the frames the watch broadcasts are held back, so they
	// follow it.
	replaying bool
	backlog   []heldFrame // frame bodies without the id, shared between subscribers
	backFree  int         // leading frames of backlog that do not count against the limits
	backBytes int         // bytes of the others
}

// heldFrame is a broadcast frame waiting in a subscriber's replay backlog.
type heldFrame struct {
	body []byte
	at   int64 // Unix ms when body was encoded; 0 when it carries no row ages
}

// Held-back frames of a subscriber that is being sent a snapshot or a large
// change beyond which it is ended: it is not reading fast enough to catch up.
const (
	maxBacklogFrames = 4096
	maxBacklogBytes  = 16 << 20
)

// A diff or rows frame holds at most kube.PageSize rows and about this many bytes, so
// that a change of a whole table (a metrics poll updates nearly every pod)
// does not become one frame larger than the send queue of a connection.
const maxDiffBytes = 512 << 10

// Subscribe attaches s to the watch for key, starting it if needed. The
// subscriber receives cols and rows for the current table right away when
// the watch already has one.
func (h *Hub) Subscribe(id kube.Identity, gvr kube.GVR, ns string, s *Sub) error {
	src, err := h.src(id)
	if err != nil {
		return err
	}
	// A cluster-scoped resource asked for under a namespace shares the
	// cluster-wide watch instead of opening one per namespace. Never block the
	// WebSocket read loop on network discovery: use cached scope when available.
	if ns != "" {
		if cs, ok := src.(CachedScoper); ok {
			if namespaced, found, cached := cs.ScopeCached(gvr); cached && found && !namespaced {
				ns = ""
			}
		} else if !namespacedOrUnknown(src, gvr) {
			ns = ""
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	hide := h.hideFor(id, gvr)
	k := watchKey{identity: id.Key(), cluster: id.Cluster, gvr: gvr, ns: ns, sel: s.Selectors, hidden: hide != nil}
	w := h.watches[k]
	if w == nil {
		if !h.makeRoomLocked(k.identity) {
			return ErrTooManyWatches
		}
		w = newWatch(h, k, withOwnNamespaces(src, id, gvr, s.Selectors), hide, id)
		h.watches[k] = w
	}
	w.mu.Lock()
	w.lingerGen++ // cancels a pending linger expiry
	if w.linger != nil {
		w.linger.Stop()
		w.linger = nil
	}
	w.flushLocked() // existing subscribers first, so the new one starts from a current table
	w.subs[s] = struct{}{}
	s.w = w
	w.snapshotLocked(s)
	if w.cols != nil {
		s.tellLocked(w.key.ns, nil)
	}
	w.mu.Unlock()
	return nil
}

// Unsubscribe detaches s. The watch stops Linger after its last subscriber leaves.
func (h *Hub) Unsubscribe(s *Sub) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if s.st != nil {
		h.unsubscribeStatsLocked(s)
		return
	}
	w := s.w
	if w == nil {
		return
	}
	s.w = nil
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.subs, s)
	if len(w.subs) > 0 || w.closed {
		return
	}
	select {
	case <-w.listed:
	default:
		// Nothing complete is worth keeping: stop listing at once.
		h.dropLocked(w)
		return
	}
	w.idleSince = time.Now()
	w.lingerGen++
	gen := w.lingerGen
	w.linger = time.AfterFunc(h.opt.Linger, func() { h.expire(w, gen) })
}

func (h *Hub) expire(w *watch, gen uint64) {
	h.mu.Lock()
	defer h.mu.Unlock()
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.closed || gen != w.lingerGen || len(w.subs) > 0 {
		return
	}
	h.dropLocked(w)
}

// dropLocked stops w and forgets it. Both h.mu and w.mu are held.
func (h *Hub) dropLocked(w *watch) {
	w.closed = true
	w.syncRowsLocked()
	if w.linger != nil {
		w.linger.Stop()
		w.linger = nil
	}
	if h.watches[w.key] == w {
		delete(h.watches, w.key)
	}
	w.cancel()
}

// makeRoomLocked reports whether identity may open one more watch, closing
// lingering watches (longest idle first) where a budget is full. A watch with
// subscribers is never closed.
func (h *Hub) makeRoomLocked(identity string) bool {
	own := 0
	for k := range h.watches {
		if k.identity == identity {
			own++
		}
	}
	for ; own >= h.opt.MaxWatchesPerIdentity; own-- {
		if !h.evictLocked(func(k watchKey) bool { return k.identity == identity }) {
			return false
		}
	}
	for len(h.watches) >= h.opt.MaxWatches {
		if !h.evictLocked(func(watchKey) bool { return true }) {
			return false
		}
	}
	// Rows: a new watch is refused while the rows already cached fill a budget.
	mine := func(k watchKey) bool { return k.identity == identity }
	for h.rowsOf(identity) >= h.opt.MaxRowsPerIdentity {
		if !h.evictLocked(mine) {
			return false
		}
	}
	all := func(watchKey) bool { return true }
	for h.rowsOf("") >= h.opt.MaxRows {
		if !h.evictLocked(all) {
			return false
		}
	}
	return true
}

// Row accounting. Every watch reports the size of its table to the hub when
// the table changes (a list page, a flushed tick, the watch ending), so the
// budgets are checked against counters instead of walking the watches.
// rmu is a leaf lock.

// addRows changes the rows cached for an identity by d.
func (h *Hub) addRows(identity string, d int) {
	h.rmu.Lock()
	defer h.rmu.Unlock()
	if h.rowsBy == nil {
		h.rowsBy = map[string]int{}
	}
	if n := h.rowsBy[identity] + d; n == 0 {
		delete(h.rowsBy, identity)
	} else {
		h.rowsBy[identity] = n
	}
	h.rowsAll += d
}

// rowsOf returns the rows cached for an identity, or for all ("").
func (h *Hub) rowsOf(identity string) int {
	h.rmu.Lock()
	defer h.rmu.Unlock()
	if identity == "" {
		return h.rowsAll
	}
	return h.rowsBy[identity]
}

// syncRowsLocked reports the table size to the hub. w.mu is held. A closed
// watch holds no rows.
func (w *watch) syncRowsLocked() {
	n := len(w.table)
	if w.closed {
		n = 0
	}
	if n != w.counted {
		w.hub.addRows(w.key.identity, n-w.counted)
		w.counted = n
	}
}

// overBudget reports whether the rows cached have outgrown a budget. It is
// checked as a list pages in and after every flushed tick: a watch admitted
// while empty can still grow, by its list or by add events.
func (w *watch) overBudget() bool {
	w.mu.Lock()
	closed := w.closed
	w.mu.Unlock()
	if closed {
		return false
	}
	h := w.hub
	return h.rowsOf(w.key.identity) > h.opt.MaxRowsPerIdentity || h.rowsOf("") > h.opt.MaxRows
}

func (h *Hub) evictLocked(match func(watchKey) bool) bool {
	var oldest *watch
	var since time.Time
	for k, w := range h.watches {
		if !match(k) {
			continue
		}
		w.mu.Lock()
		if len(w.subs) == 0 && (oldest == nil || w.idleSince.Before(since)) {
			oldest, since = w, w.idleSince
		}
		w.mu.Unlock()
	}
	if oldest == nil {
		return false
	}
	oldest.mu.Lock()
	defer oldest.mu.Unlock()
	h.dropLocked(oldest)
	return true
}

// Watches returns the number of open watches.
func (h *Hub) Watches() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.watches)
}

// DropCluster ends every watch and stats poll of cluster ("" is the primary
// one) at once: each subscriber gets an err frame with reason
// "unknown_cluster" and is released. It is for a cluster that was removed or
// whose credentials changed; a watch left running would keep reading the
// cluster with credentials that are gone.
func (h *Hub) DropCluster(cluster string) {
	body := unknownClusterBody()
	h.mu.Lock()
	var ws []*watch
	for k, w := range h.watches {
		if k.cluster == cluster {
			ws = append(ws, w)
		}
	}
	delete(h.usage, cluster)
	var polls []*statsPoll
	for k, st := range h.stats {
		if st.cluster == cluster {
			polls = append(polls, st)
			delete(h.stats, k)
		}
	}
	var told []*Sub
	for _, st := range polls {
		st.closed = true
		if st.linger != nil {
			st.linger.Stop()
		}
		st.cancel()
		for s := range st.subs {
			s.st = nil
			told = append(told, s)
		}
		st.subs = map[*Sub]struct{}{}
	}
	h.mu.Unlock()
	for _, w := range ws {
		w.terminate(body) // takes h.mu itself
	}
	for _, s := range told {
		s.sendBody(body)
		if s.Ended != nil {
			s.Ended()
		}
	}
}

// Close stops every watch.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()
	for k, w := range h.watches {
		w.mu.Lock()
		w.closed = true
		w.syncRowsLocked()
		w.mu.Unlock()
		w.cancel()
		delete(h.watches, k)
	}
	for k, st := range h.stats {
		st.closed = true
		st.cancel()
		delete(h.stats, k)
	}
}

type pend struct {
	e       entry
	deleted bool
}

type watch struct {
	hub    *Hub
	key    watchKey
	src    Source
	cancel context.CancelFunc
	ns     string                     // effective namespace; owned by the fetch goroutine
	hide   func(ns, name string) bool // rows this identity must not see; nil shows all
	ext    int                        // extPods, extNodes or extNone
	flay   *layout                    // owned by the fetch goroutine
	listed chan struct{}              // closed when the first list completes
	once   sync.Once

	mu        sync.Mutex
	subs      map[*Sub]struct{}
	cols      []byte           // cols frame body; nil until the first page arrives
	listing   bool             // the initial list (or a re-list) is still paging
	table     map[string]entry // current rows by UID
	pending   map[string]pend  // events of the current tick by UID
	linger    *time.Timer
	lingerGen uint64
	idleSince time.Time // when the last subscriber left
	closed    bool
	stale     []byte           // stale body while the API server does not answer, else nil
	counted   int              // rows reported to the hub's counters
	lay       *layout          // extended tables: current layout
	carried   map[string]entry // during a re-list: the previous rows, for their usage
}

func newWatch(h *Hub, k watchKey, src Source, hide func(ns, name string) bool, id kube.Identity) *watch {
	ctx, cancel := context.WithCancel(context.Background())
	w := &watch{
		hub: h, key: k, src: src, cancel: cancel, hide: hide,
		ext:     h.extKind(k.gvr, src, id),
		listed:  make(chan struct{}),
		subs:    map[*Sub]struct{}{},
		table:   map[string]entry{},
		pending: map[string]pend{},
	}
	go w.run(ctx)
	return w
}

// msg is what the fetch goroutine hands to the run loop.
type msg struct {
	cols  []byte  // set on the first page of a (re-)list: fresh snapshot
	lay   *layout // with cols, for extended tables
	rows  []entry
	more  bool
	event kube.EventType // set for watch events
	fail  []byte         // terminal err body
	err   error          // with fail: why
	stale []byte         // the data is old from now on
}

func (w *watch) run(ctx context.Context) {
	msgs := make(chan msg, 4)
	go w.fetch(ctx, msgs)
	var polls chan pollResult
	switch {
	case volumeKind(w.ext):
		polls = make(chan pollResult, 1)
		go w.pollVolumes(ctx, w.hub.opt.Volumes, polls)
	case w.ext != extNone:
		polls = make(chan pollResult, 1)
		go w.poll(ctx, w.src.(MetricsSource), polls)
	}
	t := time.NewTicker(w.hub.opt.Tick)
	defer t.Stop()
	slow := time.NewTimer(w.hub.opt.SlowList)
	defer slow.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-slow.C:
			w.mu.Lock()
			if w.cols == nil && w.stale == nil {
				w.setStaleLocked(staleReasonBody(http.StatusGatewayTimeout, ReasonAPIServerTimeout, "the Kubernetes API server has not answered yet"))
			}
			w.mu.Unlock()
		case r := <-polls:
			w.mu.Lock()
			w.applyUsageLocked(r)
			w.mu.Unlock()
		case m := <-msgs:
			if m.fail != nil {
				w.mu.Lock()
				for s := range w.subs {
					s.tellLocked(w.key.ns, m.err)
				}
				w.mu.Unlock()
				w.terminate(m.fail)
				return
			}
			w.mu.Lock()
			if m.stale != nil {
				w.setStaleLocked(m.stale)
				w.mu.Unlock()
				continue
			}
			w.apply(m)
			w.mu.Unlock()
			if m.event == "" && w.overBudget() {
				w.terminate(errReasonBody(http.StatusTooManyRequests, "too_many_watches", tooManyWatchesMsg))
				return
			}
		case <-t.C:
			w.mu.Lock()
			before := w.counted
			w.flushLocked()
			grew := w.counted > before
			w.mu.Unlock()
			// Add events can grow a watch past the budget; the watch that grew ends.
			if grew && w.overBudget() {
				w.terminate(errReasonBody(http.StatusTooManyRequests, "too_many_watches", tooManyWatchesMsg))
				return
			}
		}
	}
}

// tellLocked calls Listed, once. The watch's mu is held, and what Listed does
// may block (it writes the audit log).
func (s *Sub) tellLocked(ns string, err error) {
	if s.told || s.Listed == nil {
		return
	}
	s.told = true
	go s.Listed(ns, err)
}

// setStaleLocked tells the subscribers, once per outage state, that no fresh
// data comes. The next snapshot (a cols frame) ends it.
func (w *watch) setStaleLocked(body []byte) {
	if !bytes.Equal(w.stale, body) {
		w.broadcast(body)
	}
	w.stale = body
}

func (w *watch) nowMilli() int64 {
	if w.hub != nil && w.hub.now != nil {
		return w.hub.now().UnixMilli()
	}
	return time.Now().UnixMilli()
}

func (w *watch) apply(m msg) {
	if m.event != "" {
		for _, e := range m.rows {
			if e.uid == "" {
				continue
			}
			if w.hide != nil && w.hide(e.scope()) {
				// A row that becomes hidden (a volume bound to a claim in a
				// protected namespace) leaves the table the subscribers have.
				w.pending[e.uid] = pend{e: e, deleted: true}
				continue
			}
			if w.lay != nil {
				prior, ok := w.pending[e.uid]
				if !ok || prior.deleted {
					prior = pend{e: w.table[e.uid]}
				}
				e = w.lay.carry(e, prior.e)
			}
			w.pending[e.uid] = pend{e: e, deleted: m.event == kube.Deleted}
		}
		return
	}
	m.rows = w.visible(m.rows)
	if m.cols != nil {
		if m.lay != nil && len(w.table) > 0 {
			w.carried = w.table
		}
		w.cols, w.lay = m.cols, m.lay
		w.stale = nil
		w.table = make(map[string]entry, len(m.rows))
		w.resetPendingLocked()
		w.broadcast(m.cols)
		for s := range w.subs {
			s.tellLocked(w.key.ns, nil)
		}
	}
	// The pages of a list that has several are paced like a snapshot: the server
	// lists faster than a slow client reads, and a table larger than the send
	// queue would make the client "too slow".
	paged := w.listing || m.more
	w.listing = m.more
	for i, e := range m.rows {
		if w.carried != nil {
			if prior, ok := w.carried[e.uid]; ok {
				e = w.lay.carry(e, prior)
				m.rows[i] = e
			}
		}
		w.table[e.uid] = e
	}
	w.syncRowsLocked()
	w.broadcastFrames(paged, rowsBodiesAt(m.rows, m.more, w.nowMilli())...)
	if !m.more {
		w.carried = nil
		w.once.Do(func() { close(w.listed) })
	}
}

// flushLocked sends the coalesced events of this tick as one diff (several
// frames when it is large). The last event per UID wins; whether it is an add
// or an update depends on whether subscribers already have the row.
func (w *watch) flushLocked() {
	if len(w.pending) == 0 {
		return
	}
	var add, upd []entry
	var del []string
	for uid, p := range w.pending {
		_, had := w.table[uid]
		switch {
		case p.deleted:
			if had {
				del = append(del, uid)
				delete(w.table, uid)
			}
		case had:
			upd = append(upd, p.e)
			w.table[uid] = p.e
		default:
			add = append(add, p.e)
			w.table[uid] = p.e
		}
	}
	w.resetPendingLocked()
	w.syncRowsLocked()
	w.broadcast(diffBodiesAt(add, upd, del, w.nowMilli())...)
}

// snapshotLocked sends the current table to one subscriber.
func (w *watch) snapshotLocked(s *Sub) {
	if w.cols == nil {
		if w.stale != nil {
			s.sendBody(w.stale)
		}
		return // the first page has not arrived; it is broadcast when it does
	}
	s.sendBody(w.cols)
	rows := make([]entry, 0, len(w.table))
	for _, e := range w.table {
		rows = append(rows, e)
	}
	slices.SortFunc(rows, func(a, b entry) int {
		return cmp.Or(cmp.Compare(a.ns, b.ns), cmp.Compare(a.name, b.name))
	})
	// Only the encoded rows and receive times are kept, in order (32 bytes a
	// row, not the ~120 of an entry).
	raw := make([]snapRow, len(rows))
	for i := range rows {
		raw[i] = snapRow{row: rows[i].row, at: rows[i].at}
	}
	// Chunks of at most a page of rows and about maxDiffBytes each.
	sn := newSnapshot(raw, w.listing, w.stale, w.nowMilli)
	if s.Wait != nil && len(sn.chunks) > 1 {
		// A big table: replay it from a goroutine, a chunk each time the
		// subscriber has room, and hold the live frames back meanwhile. Nothing
		// blocks while the hub or the watch is locked.
		s.replaying = true
		go w.replay(s, sn)
		return
	}
	for i := range sn.frames() {
		s.sendBody(sn.frame(i))
	}
}

// replay sends the snapshot chunk by chunk, each encoded when the subscriber
// has room for it, then the frames held back meanwhile.
func (w *watch) replay(s *Sub, sn *snapshot) {
	for i := range sn.frames() {
		if !s.Wait() {
			w.abortReplay(s)
			return
		}
		b := sn.frame(i)
		w.mu.Lock()
		if _, ok := w.subs[s]; !ok {
			s.stopHolding()
			w.mu.Unlock()
			return
		}
		s.sendBody(b)
		w.mu.Unlock()
	}
	w.drain(s)
}

// drain sends the frames held back for s, one each time it has room, until none
// is left; then broadcasts reach it directly again.
func (w *watch) drain(s *Sub) {
	for w.holds(s) {
		if !s.Wait() {
			w.abortReplay(s)
			return
		}
		w.sendHeld(s)
	}
}

// holds reports whether frames wait for s. When there are none (or s is gone)
// it ends the paced sending, in the same critical section.
func (w *watch) holds(s *Sub) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.subs[s]; ok && len(s.backlog) > 0 {
		return true
	}
	s.stopHolding()
	return false
}

// sendHeld sends the oldest frame held back for s.
func (w *watch) sendHeld(s *Sub) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if _, ok := w.subs[s]; !ok || len(s.backlog) == 0 {
		return
	}
	h := s.backlog[0]
	s.backlog[0] = heldFrame{}
	s.backlog = s.backlog[1:]
	if s.backFree > 0 {
		s.backFree--
	} else {
		s.backBytes -= len(h.body)
	}
	b := h.body
	if h.at > 0 {
		if d := w.nowMilli() - h.at; d >= minAgeMs {
			b = appendAgeMs(b, d)
		}
	}
	s.sendBody(b)
}

// sendBody sends body as a frame of s, shared when s can take it so.
func (s *Sub) sendBody(body []byte) {
	if s.SendBody != nil {
		s.SendBody(body)
		return
	}
	s.Send(withID(s.ID, body))
}

// stopHolding drops what is held back. The watch's mu is held.
func (s *Sub) stopHolding() {
	s.replaying, s.backlog, s.backFree, s.backBytes = false, nil, 0, 0
}

func (w *watch) abortReplay(s *Sub) {
	w.mu.Lock()
	s.stopHolding()
	w.mu.Unlock()
}

// broadcast sends the frames to every subscriber. Several frames at once are a
// change too large for the send queue: each subscriber that can pace itself is
// sent them as it has room.
func (w *watch) broadcast(bodies ...[]byte) { w.broadcastFrames(false, bodies...) }

// broadcastFrames is broadcast; with paced a subscriber that can pace itself is
// sent even a single frame as it has room (a page of a list that has several).
func (w *watch) broadcastFrames(paced bool, bodies ...[]byte) {
	var now int64
	hold := func(b []byte) heldFrame {
		if !isRowFrame(b) {
			return heldFrame{body: b}
		}
		if now == 0 {
			now = w.nowMilli()
		}
		return heldFrame{body: b, at: now}
	}
	for s := range w.subs {
		switch {
		case s.replaying:
			if s.backBytes > maxBacklogBytes || len(s.backlog)-s.backFree > maxBacklogFrames {
				// Cannot catch up: end it, the client resubscribes.
				s.stopHolding()
				delete(w.subs, s)
				go w.endSlow(s)
				continue
			}
			for _, b := range bodies {
				s.backlog = append(s.backlog, hold(b))
				s.backBytes += len(b)
			}
		case (paced || len(bodies) > 1) && s.Wait != nil:
			// The change that starts the pacing is held whatever its size.
			hs := make([]heldFrame, len(bodies))
			for i, b := range bodies {
				hs[i] = hold(b)
			}
			s.replaying, s.backlog, s.backFree = true, hs, len(hs)
			go w.drain(s)
		default:
			for _, b := range bodies {
				s.sendBody(b)
			}
		}
	}
}

// endSlow tells a subscriber that fell behind its snapshot that it was ended.
func (w *watch) endSlow(s *Sub) {
	w.hub.Unsubscribe(s) // lets the watch linger if nobody else uses it
	s.sendBody(errReasonBody(http.StatusServiceUnavailable, "client_too_slow", "the table is too large to keep up with; narrow the view"))
	if s.Ended != nil {
		s.Ended()
	}
}

// terminate sends a terminal err to every subscriber and removes the watch.
func (w *watch) terminate(body []byte) {
	h := w.hub
	h.mu.Lock()
	if h.watches[w.key] == w {
		delete(h.watches, w.key)
	}
	w.mu.Lock()
	w.closed = true
	w.syncRowsLocked()
	if w.linger != nil {
		w.linger.Stop()
	}
	subs := w.subs
	w.subs = map[*Sub]struct{}{}
	for s := range subs {
		s.w = nil
	}
	w.mu.Unlock()
	h.mu.Unlock()
	w.cancel()
	for s := range subs {
		s.sendBody(body)
		if s.Ended != nil {
			s.Ended()
		}
	}
}

// fetch lists, then watches, re-listing on watch failure. It runs until ctx
// ends or a non-retryable error occurs.
func (w *watch) fetch(ctx context.Context, out chan<- msg) {
	log := w.hub.opt.Logger.With("gvr", w.key.gvr.String(), "ns", w.key.ns)
	send := func(m msg) bool {
		select {
		case out <- m:
			return true
		case <-ctx.Done():
			return false
		}
	}
	w.ns = w.key.ns // Subscribe already dropped it for cluster-scoped resources
	failures := 0
	// listed: a list has worked. Such a watch holds rows somebody looks at, so it
	// outlasts any outage and asks again every few seconds.
	listed := false
	// restarts counts watch failures and instant ends since a watch last ran
	// for HealthyAfter, so a list that works with a watch that does not cannot
	// re-list in a tight loop.
	restarts := 0
	for {
		rv, err := w.list(ctx, send)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			failures++
			if !retryable(err) || (!listed && w.hub.opt.MaxRetries > 0 && failures > w.hub.opt.MaxRetries) {
				log.Debug("list failed", "err", err)
				send(msg{fail: failBody(err), err: err})
				return
			}
			log.Debug("list failed, retrying", "err", err, "attempt", failures)
			if !send(msg{stale: staleFrom(err)}) {
				return
			}
			delay := retryDelay(w.hub.opt.RetryBase, failures, err)
			if listed || w.hub.opt.MaxRetries <= 0 {
				delay = capDelay(delay, err)
			}
			if !sleep(ctx, delay) {
				return
			}
			continue
		}
		failures = 0
		listed = true
		for {
			start := time.Now()
			err = w.watchOnce(ctx, rv, send, &rv)
			if ctx.Err() != nil {
				return
			}
			ran := time.Since(start)
			if ran >= w.hub.opt.HealthyAfter {
				restarts = 0
			}
			if errors.Is(err, io.EOF) {
				// Clean end (server timeout): resume from the last version.
				if ran < time.Second {
					restarts++
					if !sleep(ctx, retryDelay(w.hub.opt.RetryBase, restarts, nil)) {
						return
					}
				}
				continue
			}
			if se, ok := kube.AsStatus(err); ok && !retryable(err) {
				log.Debug("watch failed", "err", err)
				send(msg{fail: failBody(se), err: err})
				return
			}
			// 410 Gone or a network error: re-list and send a fresh snapshot.
			log.Debug("watch failed, re-listing", "err", err)
			restarts++
			n := restarts
			if isGone(err) {
				n-- // an expired version is normal: the first re-list is immediate
			}
			if n > 0 && !sleep(ctx, retryDelay(w.hub.opt.RetryBase, n, err)) {
				return
			}
			break
		}
	}
}

// namespacedOrUnknown reports false only when discovery says gvr is
// cluster-scoped. Discovery is cached by the client, so this is cheap.
func namespacedOrUnknown(src Source, gvr kube.GVR) bool {
	sc, ok := src.(Scoper)
	if !ok {
		return true
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	namespaced, found, err := sc.Scope(ctx, gvr)
	return err != nil || !found || namespaced
}

// list pages through the collection, streaming every page. It returns the
// resource version to watch from.
func (w *watch) list(ctx context.Context, send func(msg) bool) (string, error) {
	cont := ""
	first := true
	for {
		pctx, cancel := context.WithTimeout(ctx, w.hub.opt.ListTimeout)
		t, err := w.src.ListTable(pctx, w.key.gvr, w.ns, w.key.sel, cont)
		cancel()
		if err != nil {
			return "", err
		}
		at := w.nowMilli()
		m := msg{rows: make([]entry, 0, len(t.Rows)), more: t.Metadata.Continue != ""}
		if first && w.ext != extNone {
			w.flay = newLayout(w.ext, t.Columns)
		}
		for i := range t.Rows {
			e, err := w.encode(&t.Rows[i])
			if err != nil || e.uid == "" {
				continue
			}
			e.at = at
			m.rows = append(m.rows, e)
		}
		if first {
			if w.flay != nil {
				m.cols, m.lay = w.flay.colsBody(), w.flay
			} else {
				m.cols = colsBody(t.Columns)
			}
			first = false
		}
		if !send(m) {
			return "", ctx.Err()
		}
		if !m.more {
			return t.Metadata.ResourceVersion, nil
		}
		cont = t.Metadata.Continue
	}
}

func (w *watch) watchOnce(ctx context.Context, rv string, send func(msg) bool, lastRV *string) error {
	st, err := w.src.WatchTable(ctx, w.key.gvr, w.ns, w.key.sel, rv)
	if err != nil {
		return err
	}
	defer st.Close()
	for {
		ev, err := st.Next()
		if err != nil {
			return err
		}
		at := w.nowMilli()
		m := msg{event: ev.Type, rows: make([]entry, 0, len(ev.Rows))}
		for i := range ev.Rows {
			if v := ev.Rows[i].Meta().ResourceVersion; v != "" {
				*lastRV = v
			}
			e, err := w.encode(&ev.Rows[i])
			if err != nil {
				continue
			}
			e.at = at
			m.rows = append(m.rows, e)
		}
		if !send(m) {
			return ctx.Err()
		}
	}
}

// encode turns a Table row into an entry, through the layout for extended tables.
func (w *watch) encode(r *kube.Row) (entry, error) {
	if w.flay != nil {
		return w.flay.encode(r)
	}
	return encodeRow(r)
}

func isGone(err error) bool {
	se, ok := kube.AsStatus(err)
	return ok && se.Code == http.StatusGone
}

// retryable: network errors, 410, 429 and 5xx.
func retryable(err error) bool {
	se, ok := kube.AsStatus(err)
	if !ok {
		return true
	}
	return se.Code == http.StatusGone || se.Code == http.StatusTooManyRequests || se.Code >= 500
}

// outageRetry is the longest wait between lists of a watch that had data.
const outageRetry = 5 * time.Second

// capDelay shortens d to outageRetry, but not below what the server asked for.
func capDelay(d time.Duration, err error) time.Duration {
	capped := min(d, outageRetry)
	if se, ok := kube.AsStatus(err); ok {
		capped = max(capped, min(se.RetryAfter, maxRetryAfter))
	}
	return capped
}

func staleFrom(err error) []byte {
	if kube.IsTimeout(err) {
		msg := "the Kubernetes API server did not answer in time"
		if se, ok := kube.AsStatus(err); ok && se.Message != "" {
			msg = se.Message
		}
		return staleReasonBody(http.StatusGatewayTimeout, ReasonAPIServerTimeout, msg)
	}
	if se, ok := kube.AsStatus(err); ok {
		if se.Code == http.StatusServiceUnavailable {
			return staleReasonBody(http.StatusServiceUnavailable, ReasonAPIServerUnavailable, se.Message)
		}
		return staleBody(se.Code, se.Message)
	}
	return staleReasonBody(http.StatusServiceUnavailable, ReasonAPIServerUnavailable, "cannot reach the Kubernetes API server")
}

func failBody(err error) []byte {
	if kube.IsTimeout(err) {
		msg := "the Kubernetes API server did not answer in time"
		if se, ok := kube.AsStatus(err); ok && se.Message != "" {
			msg = se.Message
		}
		return errReasonBody(http.StatusGatewayTimeout, ReasonAPIServerTimeout, msg)
	}
	if se, ok := kube.AsStatus(err); ok {
		if se.Code == http.StatusServiceUnavailable {
			return errReasonBody(http.StatusServiceUnavailable, ReasonAPIServerUnavailable, se.Message)
		}
		if im, ok := kube.AsImpersonationForbidden(err); ok {
			return errImpersonationBody(im, se.Message)
		}
		return errBody(se.Code, se.Message)
	}
	return errReasonBody(http.StatusServiceUnavailable, ReasonAPIServerUnavailable, "cannot reach the Kubernetes API server")
}

func backoff(base time.Duration, n int) time.Duration {
	d := base << min(n-1, 5)
	return min(d, 30*time.Second)
}

// maxRetryAfter bounds the wait an API server can ask for.
const maxRetryAfter = 2 * time.Minute

// retryDelay is the wait before attempt n+1: the backoff with jitter (between
// half and all of it), and no less than the server's Retry-After.
func retryDelay(base time.Duration, n int, err error) time.Duration {
	d := backoff(base, n)
	d = d/2 + rand.N(d/2+1)
	if se, ok := kube.AsStatus(err); ok {
		d = max(d, min(se.RetryAfter, maxRetryAfter))
	}
	return d
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// SetHidden installs the row filter for protected namespaces. For every
// watch the hub opens, f(id, gvr) returns the function that says which rows
// (by namespace and name) id must not see, or nil to show all. A watch is
// keyed by identity and by whether a filter applies, so the answer holds for
// every subscriber of that watch.
func (h *Hub) SetHidden(f func(id kube.Identity, gvr kube.GVR) func(ns, name string) bool) {
	h.mu.Lock()
	h.hidden = f
	h.mu.Unlock()
}

// hideFor returns the row filter for a new watch. h.mu is held.
func (h *Hub) hideFor(id kube.Identity, gvr kube.GVR) func(ns, name string) bool {
	if h.hidden == nil {
		return nil
	}
	return h.hidden(id, gvr)
}

// visible drops the rows the watch's identity must not see.
func (w *watch) visible(rows []entry) []entry {
	if w.hide == nil {
		return rows
	}
	out := rows[:0:0]
	for _, e := range rows {
		if !w.hide(e.scope()) {
			out = append(out, e)
		}
	}
	return out
}

// pendingKeep is the most events of a tick whose map is cleared and kept for
// the next tick; a larger one (a metrics poll changes every row) is dropped.
const pendingKeep = 1024

// resetPendingLocked empties pending. clear keeps the map's memory: after a
// metrics poll of 20,000 pods that was about 3 MiB per table, kept for good.
func (w *watch) resetPendingLocked() {
	if len(w.pending) > pendingKeep {
		w.pending = map[string]pend{}
		return
	}
	clear(w.pending)
}
