package stats

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// The central document: how a process reads it and adds to it. Several
// processes write it at the same time, so every write is a compare-and-swap on
// the version of the store, and the counts of a process leave its memory only
// once a write of them is confirmed.

// Where the central document is.
const (
	KindSecret = "secret" // Secret k9w-stats
	KindFile   = "file"   // stats.json in the data dir
	KindMemory = "memory" // lost at a restart
)

const (
	// dataKey is the key of the document in the store.
	dataKey = "stats"
	// MaxStored is the largest document written to a Secret (compressed),
	// well below the 1 MiB an object may have.
	MaxStored = 900 << 10
	// maxDecoded bounds what a stored document may expand to.
	maxDecoded = 64 << 20

	// writeTimeout bounds one flush, readTimeout one read for a query.
	writeTimeout = 10 * time.Second
	readTimeout  = 5 * time.Second
	// readFresh is how long a query may reuse the document read before.
	readFresh = 2 * time.Second
	// appliedKeep is how long the last batch of a process is remembered, and
	// maxApplied how many processes.
	appliedKeep = 7 * 24 * time.Hour
	maxApplied  = 128
)

// errNewer: a newer version wrote the document; this one leaves it alone.
var errNewer = errors.New("stats: the stored statistics were written by a newer k9w")

// document is what is stored.
type document struct {
	Version int `json:"version"`
	// Since is when counting started, unix seconds.
	Since int64     `json:"since,omitempty"`
	Hours []*Bucket `json:"hours"`
	Days  []*Bucket `json:"days"`
	// Applied is the last batch added by each process.
	Applied map[string]applied `json:"applied,omitempty"`
	// Imported: the file an earlier version kept was added.
	Imported bool `json:"imported,omitempty"`
	// Recent are the latest stretches of use by user, so that what another
	// replica reports late is not counted twice (use.go).
	Recent map[string][]span `json:"recent,omitempty"`
	// SecRecent are the recent security counts by "<class> <name>" and minute,
	// SecMarked the minute a name was last marked (security.go).
	SecRecent map[string]map[int64]int `json:"secRecent,omitempty"`
	SecMarked map[string]int64         `json:"secMarked,omitempty"`
}

type applied struct {
	Seq uint64 `json:"seq"`
	At  int64  `json:"at"`
}

// batch is the part of a process's counts that is being written.
type batch struct {
	seq   uint64
	since int64
	hours map[int64]*Bucket
	days  map[int64]*Bucket
	use   map[string][]span
	sec   map[string]map[int64]int
	secIP map[string]string
}

// New returns a collector whose central document is dir/stats.json; with an
// empty dir it is kept in memory only. A damaged file is moved aside
// (stats.json.bad) and reported in the returned error, with a usable collector.
func New(dir string, now func() time.Time, log *slog.Logger) (*Collector, error) {
	if dir == "" {
		return open(store.NewMemoryBackend(), KindMemory, 0, now, log), nil
	}
	f := newFileBackend(dir)
	c := open(f, KindFile, 0, now, log)
	snap, err := f.Load(context.Background())
	if err == nil {
		var d *document
		if d, err = decode(snap.Data[dataKey]); err == nil {
			c.base, c.baseAt = d, c.now()
			return c, nil
		}
		if !errors.Is(err, errNewer) {
			_ = os.Rename(f.path, f.path+".bad")
			err = fmt.Errorf("stats: %s was unreadable and was moved aside: %w", FileName, err)
		}
	}
	return c, err
}

// NewShared returns a collector whose central document is in b, a Secret that
// every replica writes.
func NewShared(b store.Backend, now func() time.Time, log *slog.Logger) *Collector {
	return open(b, KindSecret, MaxStored, now, log)
}

func open(b store.Backend, kind string, limit int, now func() time.Time, log *slog.Logger) *Collector {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	var id [8]byte
	_, _ = rand.Read(id[:])
	return &Collector{now: now, log: log, b: b, kind: kind, limit: limit, writer: hex.EncodeToString(id[:]),
		hours: map[int64]*Bucket{}, days: map[int64]*Bucket{},
		users: map[string]struct{}{}, models: map[string]struct{}{}, tools: map[string]struct{}{}, use: map[string][]span{},
		sec: map[string]map[int64]int{}, secIP: map[string]string{}, started: now()}
}

// Persisted reports whether the totals survive a restart.
func (c *Collector) Persisted() bool { return c != nil && c.kind != KindMemory }

// WrapBackend replaces the store of the document with wrap(store): the app
// fences it while a restore replaces the state. Call it before Start.
func (c *Collector) WrapBackend(wrap func(store.Backend) store.Backend) {
	if c == nil {
		return
	}
	c.writing.Lock()
	defer c.writing.Unlock()
	c.b = wrap(c.b)
}

// ---- writing ----

// Flush adds what this process counted to the central document. What cannot be
// written is kept and tried again by the next call.
func (c *Collector) Flush() error {
	if c == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), writeTimeout)
	defer cancel()
	c.writing.Lock()
	defer c.writing.Unlock()
	err := c.flushTotals(ctx)
	// After the totals: a threshold they crossed is counted for its user.
	return errors.Join(err, c.flushUsers(ctx))
}

func (c *Collector) flushTotals(ctx context.Context) error {
	// Twice: a batch left from a failed try, then what came after it.
	for range 2 {
		b := c.take()
		if b == nil {
			return nil
		}
		d, err := c.commit(ctx, b)
		if err != nil {
			return err
		}
		c.mu.Lock()
		c.pending = nil
		c.base, c.baseAt = d, c.now()
		c.gen++
		c.mu.Unlock()
	}
	return nil
}

// take returns the batch to write: the pending one, else a new one of
// everything counted so far; nil when there is nothing to say.
func (c *Collector) take() *batch {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.pending != nil {
		return c.pending
	}
	rollup(c.hours, c.days, c.now())
	// Session samples that do not raise a peak are not worth a write.
	maps.DeleteFunc(c.hours, func(t int64, b *Bucket) bool { return b.onlySample() && b.SessMax <= c.base.sessions(t) })
	if len(c.hours) == 0 && len(c.days) == 0 && len(c.use) == 0 && len(c.sec) == 0 {
		return nil
	}
	c.seq++
	c.pending = &batch{seq: c.seq, since: c.started.Unix(), hours: c.hours, days: c.days, use: c.use, sec: c.sec, secIP: c.secIP}
	c.hours, c.days, c.use = map[int64]*Bucket{}, map[int64]*Bucket{}, map[string][]span{}
	c.sec, c.secIP = map[string]map[int64]int{}, map[string]string{}
	clear(c.users)
	clear(c.models)
	clear(c.tools)
	return c.pending
}

// onlySample reports whether the bucket holds nothing but a session count.
func (b *Bucket) onlySample() bool {
	return len(b.Pairs) == 0 && len(b.Tools) == 0 && len(b.Outcomes) == 0 && len(b.Actions) == 0 &&
		len(b.Refused) == 0 && len(b.Proposals) == 0 && len(b.Use) == 0 &&
		len(b.Sec) == 0 && len(b.FlagIPs) == 0 && len(b.FlagUsers) == 0 && b.LoginOK == 0 && b.LoginFail == 0 && b.Dur == nil
}

// sessions is the session peak of the hour that starts at t; 0 without one.
func (d *document) sessions(t int64) int {
	if d != nil {
		for _, b := range d.Hours {
			if b.T == t {
				return b.SessMax
			}
		}
	}
	return 0
}

// change reads the central document, lets edit change it and writes it back,
// again when another process wrote in between. edit reports whether there is
// anything to write. The returned document is the stored one.
func (c *Collector) change(ctx context.Context, edit func(*document) bool) (*document, error) {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return nil, err
		}
		snap, err := c.b.Load(ctx)
		if err != nil {
			return nil, err
		}
		d, err := decode(snap.Data[dataKey])
		if errors.Is(err, errNewer) {
			return nil, err
		}
		if err != nil {
			c.log.Error("stats: the stored statistics are unreadable and are replaced", "store", c.kind, "err", err)
			d = &document{Version: fileVersion}
		}
		if !edit(d) {
			return d, nil
		}
		raw, err := encode(d, c.limit)
		if err != nil {
			return nil, err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[dataKey] = raw
		err = c.b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		return d, nil
	}
	return nil, store.ErrConflict
}

// commit adds b to the central document, unless an earlier try already did.
func (c *Collector) commit(ctx context.Context, b *batch) (*document, error) {
	var alerts []Alert
	d, err := c.change(ctx, func(d *document) bool {
		// Only those of the attempt that is written count.
		alerts = nil
		if d.Applied[c.writer].Seq >= b.seq {
			return false
		}
		now := c.now()
		alerts = d.add(b, now)
		if d.Applied == nil {
			d.Applied = map[string]applied{}
		}
		d.Applied[c.writer] = applied{Seq: b.seq, At: now.Unix()}
		d.pruneApplied(now)
		return true
	})
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	tell := c.alert
	for _, a := range alerts {
		if a.User != "" {
			uc := c.userLocked(a.User)
			inc(&uc.Flags, a.Signal, 1)
			if a.Signal == SignalDestructive {
				inc(&uc.Sec, SecMassDestructive, 1)
			}
		}
	}
	c.mu.Unlock()
	if tell != nil {
		for _, a := range alerts {
			tell(a)
		}
	}
	return d, nil
}

// Import adds the statistics file at path, which an earlier version kept, to the
// central document, once for the whole deployment, and renames the file to
// <path>.imported. It reports whether this call added it.
func (c *Collector) Import(ctx context.Context, path string) (bool, error) {
	if c == nil {
		return false, nil
	}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	old, err := decode(raw)
	if err != nil {
		return false, err
	}
	hours, days := old.maps()
	since := int64(0)
	for _, m := range []map[int64]*Bucket{hours, days} {
		for t := range m {
			if since == 0 || t < since {
				since = t
			}
		}
	}
	var added bool
	d, err := c.change(ctx, func(d *document) bool {
		if added = !d.Imported; !added {
			return false
		}
		d.add(&batch{since: since, hours: hours, days: days}, c.now())
		if since != 0 {
			d.Since = min(d.Since, since)
		}
		d.Imported = true
		return true
	})
	if err != nil {
		return false, err
	}
	c.mu.Lock()
	c.base, c.baseAt = d, c.now()
	c.gen++
	c.mu.Unlock()
	if added {
		if err := os.Rename(path, path+".imported"); err != nil {
			c.log.Warn("stats: imported, but the old file cannot be renamed", "err", err)
		}
	}
	return added, nil
}

// maps returns the buckets by their start.
func (d *document) maps() (hours, days map[int64]*Bucket) {
	hours, days = map[int64]*Bucket{}, map[int64]*Bucket{}
	for _, b := range d.Hours {
		merge(bucketOf(hours, b.T), b)
	}
	for _, b := range d.Days {
		merge(bucketOf(days, b.T), b)
	}
	return hours, days
}

// add merges a batch into the document. The bounds on names hold for the whole
// document: what does not fit next to the names in it is counted as "other".
// It returns the security thresholds crossed with the batch.
func (d *document) add(b *batch, now time.Time) []Alert {
	hours, days := d.maps()
	known := namesOf(hours, days)
	into := func(dst, src map[int64]*Bucket) {
		for _, t := range slices.Sorted(maps.Keys(src)) {
			merge(bucketOf(dst, t), known.capped(src[t]))
		}
	}
	into(hours, b.hours)
	into(days, b.days)
	if len(b.use) > 0 {
		if d.Recent == nil {
			d.Recent = map[string][]span{}
		}
		account(d.Recent, b.use, hours, func(u string) string { return fold(known.users, MaxUsers, u) })
	}
	pruneRecent(d.Recent, now)
	if len(d.Recent) == 0 {
		d.Recent = nil
	}
	alerts := d.accountSecurity(b, hours, now)
	rollup(hours, days, now)
	d.Version = fileVersion
	d.Hours, d.Days = sortedBuckets(hours), sortedBuckets(days)
	if d.Since == 0 {
		d.Since = b.since
	}
	return alerts
}

func (d *document) pruneApplied(now time.Time) { pruneApplied(d.Applied, now) }

func pruneApplied(m map[string]applied, now time.Time) {
	old := now.Add(-appliedKeep).Unix()
	maps.DeleteFunc(m, func(_ string, a applied) bool { return a.At < old })
	if over := len(m) - maxApplied; over > 0 {
		ids := slices.SortedFunc(maps.Keys(m), func(x, y string) int { return cmp.Compare(m[x].At, m[y].At) })
		for _, id := range ids[:over] {
			delete(m, id)
		}
	}
}

// names are the user, model and tool names of a document.
type names struct{ users, models, tools map[string]struct{} }

func namesOf(ms ...map[int64]*Bucket) names {
	n := names{map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}}
	for _, m := range ms {
		for _, b := range m {
			for _, p := range b.Pairs {
				n.users[p.U], n.models[p.M] = struct{}{}, struct{}{}
			}
			for t := range b.Tools {
				n.tools[t] = struct{}{}
			}
			for u := range b.Use {
				n.users[u] = struct{}{}
			}
		}
	}
	delete(n.users, Other)
	delete(n.models, Other)
	delete(n.tools, Other)
	return n
}

// capped is a copy of b whose names are folded to the bounds.
func (n names) capped(b *Bucket) *Bucket {
	out := *b
	out.Pairs = slices.Clone(b.Pairs)
	for i := range out.Pairs {
		p := &out.Pairs[i]
		p.U, p.M = fold(n.users, MaxUsers, p.U), fold(n.models, MaxModels, p.M)
	}
	out.Tools = nil
	for _, t := range slices.Sorted(maps.Keys(b.Tools)) {
		inc(&out.Tools, fold(n.tools, MaxTools, t), b.Tools[t])
	}
	out.Use = nil
	for _, u := range slices.Sorted(maps.Keys(b.Use)) {
		out.addUse(fold(n.users, MaxUsers, u), b.Use[u])
	}
	return &out
}

// ---- encoding ----

// encode writes the document: plain JSON without a limit, else gzip of at most
// limit bytes, dropping detail until it fits.
func encode(d *document, limit int) ([]byte, error) {
	for {
		raw, err := json.Marshal(d)
		if err != nil || limit <= 0 {
			return raw, err
		}
		if out := deflate(raw); len(out) <= limit {
			return out, nil
		}
		if !d.shrink() {
			return nil, errors.New("stats: the statistics do not fit in their store")
		}
	}
}

func deflate(raw []byte) []byte {
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	return out.Bytes()
}

// inflate returns the JSON of a stored document, compressed or not, after a
// check of its version: errNewer for one of a newer k9w.
func inflate(raw []byte, version int) ([]byte, error) {
	if len(raw) > 2 && raw[0] == 0x1f && raw[1] == 0x8b {
		zr, err := gzip.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		if raw, err = io.ReadAll(io.LimitReader(zr, maxDecoded+1)); err != nil {
			return nil, err
		}
	}
	if len(raw) > maxDecoded {
		return nil, errors.New("stats: the stored statistics are too large")
	}
	var v struct {
		Version int `json:"version"`
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	switch {
	case v.Version > version:
		return nil, errNewer
	case v.Version != version:
		return nil, errors.New("unknown version")
	}
	return raw, nil
}

// shrink drops detail, the oldest first: days are merged into later days, then
// hours into days, then the pairs of the last day into "other". It reports
// whether there was anything left to drop.
func (d *document) shrink() bool {
	switch {
	case len(d.Days) > 1:
		n := max(1, len(d.Days)/4)
		for _, b := range d.Days[:n] {
			merge(d.Days[n], b)
		}
		d.Days = d.Days[n:]
	case len(d.Hours) > 0:
		n := max(1, len(d.Hours)/2)
		_, days := (&document{Days: d.Days}).maps()
		for _, h := range d.Hours[:n] {
			merge(bucketOf(days, dayOf(h.T)), h)
		}
		d.Hours, d.Days = d.Hours[n:], sortedBuckets(days)
	case len(d.Days) == 1 && len(d.Days[0].Pairs) > 2:
		d.Days[0].foldPairs(len(d.Days[0].Pairs) / 2)
	case len(d.Days) == 1:
		d.Days = nil
	case len(d.Recent) > 0:
		d.Recent = nil
	case len(d.SecRecent) > 0:
		d.SecRecent, d.SecMarked = nil, nil
	case len(d.Applied) > 1:
		d.Applied = nil
	default:
		return false
	}
	return true
}

// foldPairs keeps the keep busiest pairs and counts the others as "other".
func (b *Bucket) foldPairs(keep int) {
	slices.SortStableFunc(b.Pairs, func(x, y Pair) int { return cmp.Compare(y.In+y.Out+y.T, x.In+x.Out+x.T) })
	rest := b.Pairs[keep:]
	b.Pairs = slices.Clone(b.Pairs[:keep])
	for _, p := range rest {
		q := b.pair(Other, Other)
		q.Q, q.T, q.In, q.Out = q.Q+p.Q, q.T+p.T, q.In+p.In, q.Out+p.Out
	}
}

// decode reads a stored document, compressed or not; nothing stored is an empty
// one.
func decode(raw []byte) (*document, error) {
	if len(raw) == 0 {
		return &document{Version: fileVersion}, nil
	}
	raw, err := inflate(raw, fileVersion)
	if err != nil {
		return nil, err
	}
	d := &document{}
	if err := json.Unmarshal(raw, d); err != nil {
		return nil, err
	}
	d.Hours = slices.DeleteFunc(d.Hours, func(b *Bucket) bool { return b == nil })
	d.Days = slices.DeleteFunc(d.Days, func(b *Bucket) bool { return b == nil })
	return d, nil
}

// ---- reading ----

type statsRead struct {
	done  chan struct{}
	stale bool
}

// refresh reads the central document unless that was done a moment ago. It
// reports whether what is shown may be out of date. Concurrent queries share
// one bounded store load without holding a lock across I/O.
func (c *Collector) refresh(ctx context.Context) (stale bool) {
	c.mu.Lock()
	if c.base != nil && c.now().Sub(c.baseAt) < readFresh {
		c.mu.Unlock()
		return false
	}
	call := c.readCall
	if call == nil {
		gen := c.gen
		call = &statsRead{done: make(chan struct{})}
		c.readCall = call
		go func() {
			rctx, cancel := context.WithTimeout(context.Background(), readTimeout)
			defer cancel()
			snap, err := c.b.Load(rctx)
			var d *document
			if err == nil {
				d, err = decode(snap.Data[dataKey])
			}
			if err != nil {
				c.log.Warn("stats: cannot read the statistics; the totals shown may be out of date", "store", c.kind, "err", err)
			}
			c.mu.Lock()
			if err == nil {
				// A flush in the meantime has seen something newer.
				if c.gen == gen {
					c.base, c.baseAt = d, c.now()
					c.gen++
				}
			} else {
				call.stale = true
			}
			if c.readCall == call {
				c.readCall = nil
			}
			c.mu.Unlock()
			close(call.done)
		}()
	}
	c.mu.Unlock()

	select {
	case <-call.done:
		return call.stale
	case <-ctx.Done():
		return true
	}
}
