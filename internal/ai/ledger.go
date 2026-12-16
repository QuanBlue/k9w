package ai

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// The counts that hold for the whole deployment (docs/decisions/
// 0015-central-state.md): the tokens each person used per UTC day, the cooldown
// of the input guard, and the requests of the last minute for the admin
// console. With a store (Secret k9w-ai-usage in a cluster, ai-usage.json in
// local mode) every replica adds what it counted to one document, with a
// compare-and-swap, and keeps its counts in memory until a write of them is
// confirmed. A turn is checked against the central count plus what this
// process has not written yet; another replica's tokens are seen at most about
// usageEvery late. Without a store the counts stay in memory.

// Where the counters are, for the admin console.
const (
	UsageSecret = "secret"
	UsageFile   = "file"
	UsageMemory = "memory"
)

const (
	usageDataKey = "usage"
	usageVersion = 1
	// usageEvery is how often a process writes what it counted. It writes at
	// once when what is not written passes a tenth of the person's daily limit.
	usageEvery = 10 * time.Second
	// usageFresh is how old the copy of the central counts may be when a turn
	// is checked against it, and usageMaxStale how old it may become while the
	// store cannot be read before turns with a daily limit are refused.
	usageFresh    = 2 * time.Second
	usageMaxStale = time.Minute

	usageReadTimeout  = 3 * time.Second
	usageWriteTimeout = 10 * time.Second
	// usageDays is how many UTC days of tokens are kept.
	usageDays = 2
	// maxReqTimes bounds the request times kept per person.
	maxReqTimes = 600
	// usageAppliedKeep is how long the last batch of a process is remembered.
	usageAppliedKeep = 48 * time.Hour
	maxUsageDecoded  = 8 << 20
)

// counts are what is added up over processes.
type counts struct {
	// Days maps a UTC day (2006-01-02) to the tokens by usage key.
	Days map[string]map[string]int64 `json:"days,omitempty"`
	// Reqs maps a usage key to the times (unix ms) of its requests of the last
	// minute.
	Reqs map[string][]int64 `json:"reqs,omitempty"`
}

func dayKey(t time.Time) string { return t.UTC().Format(time.DateOnly) }

func (c *counts) addTokens(day, key string, n int64) {
	if c.Days == nil {
		c.Days = map[string]map[string]int64{}
	}
	if c.Days[day] == nil {
		c.Days[day] = map[string]int64{}
	}
	c.Days[day][key] += n
}

func (c *counts) addRequests(key string, at ...int64) {
	if len(at) == 0 {
		return
	}
	if c.Reqs == nil {
		c.Reqs = map[string][]int64{}
	}
	w := append(c.Reqs[key], at...)
	slices.Sort(w)
	if over := len(w) - maxReqTimes; over > 0 {
		w = w[over:]
	}
	c.Reqs[key] = w
}

// add adds o to c; c shares nothing with o afterwards.
func (c *counts) add(o counts) {
	for day, m := range o.Days {
		for k, n := range m {
			c.addTokens(day, k, n)
		}
	}
	for k, w := range o.Reqs {
		c.addRequests(k, w...)
	}
}

// prune forgets what can no longer matter.
func (c *counts) prune(now time.Time) {
	oldest := dayKey(now.Add(-(usageDays - 1) * 24 * time.Hour))
	maps.DeleteFunc(c.Days, func(day string, _ map[string]int64) bool { return day < oldest })
	cut := now.Add(-rateWindow).UnixMilli()
	for k, w := range c.Reqs {
		if w = after(w, cut); len(w) == 0 {
			delete(c.Reqs, k)
		} else {
			c.Reqs[k] = w
		}
	}
}

func (c *counts) empty() bool { return len(c.Days) == 0 && len(c.Reqs) == 0 }

// after returns the times of w (ascending) that are later than cut, in a new
// slice.
func after(w []int64, cut int64) []int64 {
	i, _ := slices.BinarySearch(w, cut+1)
	return slices.Clone(w[i:])
}

// usageDoc is what the store holds.
type usageDoc struct {
	Version int `json:"version"`
	// Since is when counting started, unix seconds.
	Since int64 `json:"since,omitempty"`
	counts
	// Blocks maps a username to the times (unix ms) of the messages the input
	// guard refused in the last blockWindow, Cool to the end of the cooldown.
	Blocks map[string][]int64 `json:"blocks,omitempty"`
	Cool   map[string]int64   `json:"cool,omitempty"`
	// Applied is the last batch added by each process.
	Applied map[string]usageApplied `json:"applied,omitempty"`
}

type usageApplied struct {
	Seq uint64 `json:"seq"`
	At  int64  `json:"at"`
}

func (d *usageDoc) pruneAll(now time.Time) {
	d.prune(now)
	cut := now.Add(-blockWindow).UnixMilli()
	for u, w := range d.Blocks {
		if w = after(w, cut); len(w) == 0 {
			delete(d.Blocks, u)
		} else {
			d.Blocks[u] = w
		}
	}
	maps.DeleteFunc(d.Cool, func(_ string, end int64) bool { return end <= now.UnixMilli() })
	old := now.Add(-usageAppliedKeep).Unix()
	maps.DeleteFunc(d.Applied, func(_ string, a usageApplied) bool { return a.At < old })
}

type usageBatch struct {
	seq uint64
	counts
}

// ledger is one process's view of the counts. It is safe for concurrent use.
type ledger struct {
	b    store.Backend // nil: the counts stay in this process
	kind string
	now  func() time.Time
	log  *slog.Logger
	// writer names this process in the document, so that a batch whose write
	// failed in an unclear way is never added twice.
	writer string

	mu    sync.Mutex
	delta counts
	// pending is the batch being written; it never changes and stays until a
	// write of it is confirmed.
	pending *usageBatch
	seq     uint64
	// deferred holds the refusals block did not write because a write was in
	// progress (see block).
	deferred []deferredBlock
	// base is the last central document seen, never changed once set; it was
	// current at readAt. gen counts how often it was replaced.
	base    *usageDoc
	readAt  time.Time
	triedAt time.Time
	gen     uint64
	started time.Time

	// writing serialises the writes; readCall deduplicates reads without holding a lock over I/O.
	writing  sync.Mutex
	readCall *ledgerRead

	kick chan struct{}
	stop chan struct{}
	done chan struct{}
}

// newLedger counts in b; nil keeps the counts in memory.
func newLedger(b store.Backend, kind string, now func() time.Time, log *slog.Logger) *ledger {
	if b == nil {
		kind = UsageMemory
	}
	var id [8]byte
	_, _ = rand.Read(id[:])
	// The store was readable when the app started.
	return &ledger{b: b, kind: kind, now: now, log: log, writer: hex.EncodeToString(id[:]),
		started: now(), readAt: now(), kick: make(chan struct{}, 1)}
}

// start runs the writing loop of a ledger with a store; close ends it.
func (l *ledger) start() {
	if l.b == nil {
		return
	}
	l.stop, l.done = make(chan struct{}), make(chan struct{})
	go func() {
		defer close(l.done)
		t := time.NewTicker(usageEvery)
		defer t.Stop()
		var told time.Time
		for {
			select {
			case <-l.stop:
				return
			case <-t.C:
			case <-l.kick:
			}
			switch err := l.flush(); {
			case err == nil:
				told = time.Time{}
			case time.Since(told) >= time.Minute:
				told = time.Now()
				l.log.Warn("ai: cannot write the usage counters; they are kept in memory and tried again", "err", err)
			}
		}
	}()
}

// close stops the loop and writes what is not written. It is called once.
func (l *ledger) close() {
	if l.stop == nil {
		return
	}
	close(l.stop)
	<-l.done
	if err := l.flush(); err != nil {
		l.log.Warn("ai: the last usage counts of this process could not be written and are lost", "err", err)
	}
}

// addRequest counts one accepted request of key.
func (l *ledger) addRequest(key string, now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.delta.addRequests(key, now.UnixMilli())
}

// addTokens counts the tokens of one model call of key, whose daily limit is
// limit (0: none).
func (l *ledger) addTokens(key string, now time.Time, n int64, limit int) {
	if n <= 0 {
		return
	}
	day := dayKey(now)
	l.mu.Lock()
	defer l.mu.Unlock()
	l.delta.addTokens(day, key, n)
	if l.b != nil && limit > 0 && l.delta.Days[day][key] > int64(limit)/10 {
		select {
		case l.kick <- struct{}{}:
		default:
		}
	}
}

// unwrittenLocked calls f with the counts the central document does not hold.
func (l *ledger) unwrittenLocked(f func(counts)) {
	if p := l.pending; p != nil && (l.base == nil || l.base.Applied[l.writer].Seq < p.seq) {
		f(p.counts)
	}
	f(l.delta)
}

// tokensToday is what key used since 00:00 UTC, in the whole deployment as far
// as this process knows.
func (l *ledger) tokensToday(key string, now time.Time) (n int64) {
	day := dayKey(now)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.base != nil {
		n = l.base.Days[day][key]
	}
	l.unwrittenLocked(func(c counts) { n += c.Days[day][key] })
	return n
}

// usable reports whether the central counts are recent enough to hold a daily
// limit against them.
func (l *ledger) usable(now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b == nil || now.Sub(l.readAt) <= usageMaxStale
}

// coolWait reports how long the central cooldown of user lasts; 0 means none.
func (l *ledger) coolWait(user string, now time.Time) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.base == nil {
		return 0
	}
	if end := time.UnixMilli(l.base.Cool[user]); end.After(now) {
		return end.Sub(now)
	}
	return 0
}

// rows sums the counts by user (see usageKey), most tokens first.
func (l *ledger) rows(now time.Time) []UsageRow {
	var all counts
	l.mu.Lock()
	if l.base != nil {
		all.add(l.base.counts)
	}
	l.unwrittenLocked(all.add)
	l.mu.Unlock()
	all.prune(now)
	by := map[string]*UsageRow{}
	row := func(key string) *UsageRow {
		_, user, _ := strings.Cut(key, "\x00")
		r := by[user]
		if r == nil {
			r = &UsageRow{User: user}
			by[user] = r
		}
		return r
	}
	for k, w := range all.Reqs {
		row(k).RequestsLastMinute += len(w)
	}
	for k, n := range all.Days[dayKey(now)] {
		if strings.HasPrefix(k, "o\x00") {
			row(k).OwnKeyTokensToday += n
		} else {
			row(k).TokensToday += n
		}
	}
	out := make([]UsageRow, 0, len(by))
	for _, r := range by {
		out = append(out, *r)
	}
	slices.SortFunc(out, func(a, b UsageRow) int {
		return cmp.Or(cmp.Compare(b.TokensToday, a.TokensToday), cmp.Compare(b.OwnKeyTokensToday, a.OwnKeyTokensToday), strings.Compare(a.User, b.User))
	})
	if len(out) > maxUsageRows {
		out = out[:maxUsageRows]
	}
	return out
}

// since is when counting started.
func (l *ledger) since() time.Time {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.base != nil && l.base.Since != 0 {
		return time.Unix(l.base.Since, 0)
	}
	return l.started
}

// sweep forgets old counts of this process.
func (l *ledger) sweep(now time.Time) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.delta.prune(now)
}

type ledgerRead struct {
	done chan struct{}
}

// refresh reads the central counts unless that was done a moment ago. A read
// that fails leaves the old ones (see usable). Concurrent callers share one
// bounded load without holding a lock across I/O.
func (l *ledger) refresh(ctx context.Context) {
	if l.b == nil {
		return
	}
	now := l.now()
	l.mu.Lock()
	fresh := l.base != nil && now.Sub(l.readAt) < usageFresh
	// While the store fails, one try per usageFresh: turns do not queue on it.
	skip := fresh || now.Sub(l.triedAt) < usageFresh && !l.triedAt.IsZero() && l.triedAt.After(l.readAt)
	if skip {
		l.mu.Unlock()
		return
	}
	call := l.readCall
	if call == nil {
		gen := l.gen
		call = &ledgerRead{done: make(chan struct{})}
		l.readCall = call
		go func() {
			rctx, cancel := context.WithTimeout(context.Background(), usageReadTimeout)
			defer cancel()
			snap, err := l.b.Load(rctx)
			var d *usageDoc
			if err == nil {
				d, err = decodeUsage(snap.Data[usageDataKey])
			}
			l.mu.Lock()
			l.triedAt = now
			if err != nil {
				l.log.Warn("ai: cannot read the usage counters", "err", err)
			} else if l.gen == gen {
				// A write in the meantime has seen something newer.
				l.base, l.readAt = d, now
				l.gen++
			}
			if l.readCall == call {
				l.readCall = nil
			}
			l.mu.Unlock()
			close(call.done)
		}()
	}
	l.mu.Unlock()

	select {
	case <-call.done:
	case <-ctx.Done():
	}
}

// take returns the batch to write: the pending one, else a new one of
// everything counted so far; nil when there is nothing.
func (l *ledger) take() *usageBatch {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.pending != nil {
		return l.pending
	}
	l.delta.prune(l.now())
	if l.delta.empty() {
		return nil
	}
	l.seq++
	l.pending = &usageBatch{seq: l.seq, counts: l.delta}
	l.delta = counts{}
	return l.pending
}

// flush adds what this process counted to the central document.
func (l *ledger) flush() error {
	if l.b == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), usageWriteTimeout)
	defer cancel()
	l.writing.Lock()
	defer l.writing.Unlock()
	// Twice: a batch left from a failed try, then what came after it.
	for range 2 {
		b := l.take()
		if b == nil {
			break
		}
		err := l.change(ctx, func(d *usageDoc) bool {
			if d.Applied[l.writer].Seq >= b.seq {
				return false
			}
			d.add(b.counts)
			if d.Applied == nil {
				d.Applied = map[string]usageApplied{}
			}
			d.Applied[l.writer] = usageApplied{Seq: b.seq, At: l.now().Unix()}
			return true
		})
		if err != nil {
			return err
		}
		l.mu.Lock()
		l.pending = nil
		l.mu.Unlock()
	}
	return l.flushBlocks(ctx)
}

// addBlock counts a refused message of user at at (Unix ms) in d and reports
// whether that started the cooldown there.
func addBlock(d *usageDoc, user string, at int64) (started bool) {
	w := append(after(d.Blocks[user], at-blockWindow.Milliseconds()), at)
	if len(w) >= blockLimit {
		delete(d.Blocks, user)
		if d.Cool == nil {
			d.Cool = map[string]int64{}
		}
		d.Cool[user] = at + blockCooldown.Milliseconds()
		return true
	}
	if d.Blocks == nil {
		d.Blocks = map[string][]int64{}
	}
	d.Blocks[user] = w
	return false
}

// maxDeferredBlocks bounds the refusals held back while a write is in progress.
const maxDeferredBlocks = 256

// deferredBlock is a refused message counted in memory until the next write.
type deferredBlock struct {
	user string
	at   int64
}

// block counts a refused message of user in the central document and reports
// whether that started the cooldown there. It does not wait for a write in
// progress (a flush that stalls on the store holds l.writing for up to
// usageWriteTimeout, and the refusal is on the path of the person's message):
// the refusal is then kept in memory and written by the next flush, which also
// starts the cooldown if it is the one that reaches the limit. The cooldown of
// this process does not depend on it (limiter.noteBlock).
func (l *ledger) block(ctx context.Context, user string, now time.Time) (started bool, err error) {
	if l.b == nil {
		return false, nil
	}
	if !l.writing.TryLock() {
		l.deferBlock(user, now)
		return false, nil
	}
	defer l.writing.Unlock()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), usageReadTimeout)
	defer cancel()
	err = l.change(ctx, func(d *usageDoc) bool {
		started = addBlock(d, user, now.UnixMilli())
		return true
	})
	return started && err == nil, err
}

// deferBlock keeps a refusal for the next flush and asks for one.
func (l *ledger) deferBlock(user string, now time.Time) {
	l.mu.Lock()
	l.deferred = append(l.deferred, deferredBlock{user, now.UnixMilli()})
	if n := len(l.deferred) - maxDeferredBlocks; n > 0 {
		l.deferred = slices.Clone(l.deferred[n:])
	}
	l.mu.Unlock()
	select {
	case l.kick <- struct{}{}:
	default:
	}
}

// flushBlocks writes the refusals held back by block. The caller holds l.writing.
func (l *ledger) flushBlocks(ctx context.Context) error {
	l.mu.Lock()
	bs := l.deferred
	l.deferred = nil
	l.mu.Unlock()
	if len(bs) == 0 {
		return nil
	}
	err := l.change(ctx, func(d *usageDoc) bool {
		for _, b := range bs {
			addBlock(d, b.user, b.at)
		}
		return true
	})
	if err != nil {
		l.mu.Lock()
		l.deferred = append(bs, l.deferred...)
		if n := len(l.deferred) - maxDeferredBlocks; n > 0 {
			l.deferred = slices.Clone(l.deferred[n:])
		}
		l.mu.Unlock()
	}
	return err
}

// change reads the central document, lets edit change it, writes it back (again
// when another process wrote in between) and remembers the result. edit reports
// whether there is anything to write. The caller holds l.writing.
func (l *ledger) change(ctx context.Context, edit func(*usageDoc) bool) error {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		at := l.now()
		snap, err := l.b.Load(ctx)
		if err != nil {
			return err
		}
		d, err := decodeUsage(snap.Data[usageDataKey])
		if errors.Is(err, errNewerUsage) {
			return err
		}
		if err != nil {
			l.log.Error("ai: the stored usage counters are unreadable and start over", "err", err)
			d = &usageDoc{Version: usageVersion}
		}
		if edit(d) {
			if d.Since == 0 {
				d.Since = l.started.Unix()
			}
			d.pruneAll(at)
			raw := encodeUsage(d)
			data := maps.Clone(snap.Data)
			if data == nil {
				data = map[string][]byte{}
			}
			data[usageDataKey] = raw
			err = l.b.Save(ctx, snap, data)
			if errors.Is(err, store.ErrConflict) {
				continue
			}
			if err != nil {
				return err
			}
		}
		l.mu.Lock()
		l.base, l.readAt = d, at
		l.gen++
		l.mu.Unlock()
		return nil
	}
	return store.ErrConflict
}

var errNewerUsage = errors.New("ai: the usage counters were written by a newer k9w")

func encodeUsage(d *usageDoc) []byte {
	raw, _ := json.Marshal(d)
	var out bytes.Buffer
	zw := gzip.NewWriter(&out)
	_, _ = zw.Write(raw)
	_ = zw.Close()
	return out.Bytes()
}

// decodeUsage reads the stored document; nothing stored is an empty one.
func decodeUsage(raw []byte) (*usageDoc, error) {
	if len(raw) == 0 {
		return &usageDoc{Version: usageVersion}, nil
	}
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	if raw, err = io.ReadAll(io.LimitReader(zr, maxUsageDecoded+1)); err != nil {
		return nil, err
	}
	if len(raw) > maxUsageDecoded {
		return nil, errors.New("ai: the stored usage counters are too large")
	}
	d := &usageDoc{}
	if err := json.Unmarshal(raw, d); err != nil {
		return nil, err
	}
	switch {
	case d.Version > usageVersion:
		return nil, errNewerUsage
	case d.Version != usageVersion:
		return nil, errors.New("ai: unknown version of the usage counters")
	}
	return d, nil
}
