package events

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/store"
)

// The log: a bounded queue in memory, written to the stores every FlushEvery.

const (
	// FlushEvery is how often the queue is written: about what a process that
	// is killed loses.
	FlushEvery = 30 * time.Second
	// Retention is how long a record is kept.
	Retention = 30 * 24 * time.Hour
	// MergeWindow: identical refusals this close to the first are one record.
	MergeWindow = time.Minute
	// MaxPage is the largest page of a search.
	MaxPage     = 200
	defaultPage = 50

	// The queue: records, records of one user and part (see partLimit),
	// and bytes of questions. More identical refusals only raise a count.
	maxQueue      = 4000
	maxQueueUser  = 200
	maxQueueBytes = 8 << 20
	// maxWaiting bounds what waits for a shard that cannot be written.
	maxWaiting = 1000
	// maxRaw bounds the text of one question before it is redacted.
	maxRaw = 64 << 10

	maxField     = 253
	writeTimeout = 20 * time.Second
	readTimeout  = 15 * time.Second
)

var (
	// ErrUnavailable: there is no store, because the chart is older than it.
	ErrUnavailable = errors.New("events: the event log has no store")
	errNewer       = errors.New("events: the stored events were written by a newer k9w")
)

// Options of New.
type Options struct {
	// Redact hides credentials in a question. Without it no question is kept.
	Redact func(string) string
	Now    func() time.Time
	Logger *slog.Logger
}

type queued struct {
	Event
	part string
}

// identity is what makes two refusals the same.
type identity struct {
	user, ip, channel, sender, typ, reason, cluster, namespace, resource, name, verb, question, hash, model, outcome string
}

func identityOf(e *Event) identity {
	return identity{e.User, e.IP, e.Channel, e.Sender, e.Type, e.Reason, e.Cluster, e.Namespace, e.Resource, e.Name, e.Verb, e.Question, e.Hash, e.Model, e.Outcome}
}

type quota struct {
	user, part string
}

type batch struct {
	seq    uint64
	events []*queued
}

// Log keeps the records. Its methods are safe for concurrent use, and Add,
// Start, Flush and Close do nothing on a nil *Log. The queue takes events from
// New on; Open gives it the stores, or Disable says that there are none.
type Log struct {
	redact func(string) string
	now    func() time.Time
	log    *slog.Logger
	writer string // names this process in the stores

	mu      sync.Mutex
	off     bool
	docs    *docs
	queue   []*queued
	last    map[identity]*queued
	perUser map[quota]int
	bytes   int
	dropped int
	stop    chan struct{}
	done    chan struct{}

	// writing serialises the flushes and guards pending and seq.
	writing sync.Mutex
	pending []*batch    // by shard; stays as it is until its write is confirmed
	waiting [][]*queued // by shard, redacted: what comes after pending
	seq     []uint64

	behind atomic.Bool
}

// New returns a log that queues what it is given.
func New(o Options) *Log {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Logger == nil {
		o.Logger = slog.New(slog.DiscardHandler)
	}
	if o.Redact == nil {
		o.Redact = func(string) string { return "" }
	}
	l := &Log{redact: o.Redact, now: o.Now, log: o.Logger, writer: newID()}
	l.clearLocked()
	return l
}

// Open sets the stores and the key of the installation the records are sealed
// with (a key of its own is derived from it).
func (l *Log) Open(shards []store.Backend, key []byte) error {
	if l == nil {
		return nil
	}
	if len(shards) == 0 || len(key) == 0 {
		l.Disable()
		return ErrUnavailable
	}
	l.writing.Lock()
	defer l.writing.Unlock()
	l.pending, l.waiting, l.seq = make([]*batch, len(shards)), make([][]*queued, len(shards)), make([]uint64, len(shards))
	l.mu.Lock()
	defer l.mu.Unlock()
	l.docs = newDocs(shards, key, l.writer, l.now, l.log)
	return nil
}

// Disable makes the log drop everything: there is nowhere to keep it.
func (l *Log) Disable() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.off = true
	l.clearLocked()
}

// Available reports whether records are kept.
func (l *Log) Available() bool { return l.store() != nil }

func (l *Log) store() *docs {
	if l == nil {
		return nil
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.docs
}

func (l *Log) clearLocked() {
	l.queue, l.last, l.perUser, l.bytes = nil, map[identity]*queued{}, map[quota]int{}, 0
}

// Behind reports whether the last write left records in memory: another
// replica, and a search, does not see them yet.
func (l *Log) Behind() bool { return l != nil && l.behind.Load() }

// evictLocked drops the oldest record that is not of the assistant.
func (l *Log) evictLocked() bool {
	i := slices.IndexFunc(l.queue, func(q *queued) bool { return q.part != aiPart })
	if i < 0 {
		return false
	}
	q := l.queue[i]
	l.queue = slices.Delete(l.queue, i, i+1)
	l.perUser[quota{q.User, q.part}]--
	l.bytes -= len(q.Question)
	if id := identityOf(&q.Event); l.last[id] == q {
		delete(l.last, id)
	}
	l.dropped++
	return true
}

// Add implements Sink: it only touches memory. What does not fit in the queue
// is dropped and counted; a question the assistant refused takes the place of
// something else.
func (l *Log) Add(e Event) {
	if l == nil {
		return
	}
	now := l.now()
	if e.Time.IsZero() || e.Time.After(now) {
		e.Time = now
	}
	e.User = cmp.Or(field(e.User), UnknownUser)
	e.Count = max(e.Count, 1)
	for _, s := range []*string{&e.IP, &e.Channel, &e.Sender, &e.Type, &e.Reason, &e.Cluster, &e.Namespace, &e.Resource, &e.Name, &e.Verb, &e.Hash, &e.Model, &e.Outcome} {
		*s = field(*s)
	}
	e.Question = clipRaw(e.Question)
	q := quota{e.User, partOf(&e)}
	id := identityOf(&e)

	l.mu.Lock()
	defer l.mu.Unlock()
	if l.off {
		return
	}
	if q.part != questionPart {
		if old := l.last[id]; old != nil && near(old.Time, e.Time) {
			old.Count += e.Count
			return
		}
	}
	if l.perUser[q] >= maxQueueUser {
		l.dropped++
		return
	}
	for len(l.queue) >= maxQueue || l.bytes+len(e.Question) > maxQueueBytes {
		if q.part != aiPart || !l.evictLocked() {
			l.dropped++
			return
		}
	}
	e.ID = newID()
	x := &queued{e, q.part}
	l.queue = append(l.queue, x)
	l.perUser[q]++
	l.bytes += len(e.Question)
	if q.part != questionPart {
		l.last[id] = x
	}
}

func near(first, t time.Time) bool { return t.Sub(first).Abs() < MergeWindow }

// field bounds a field: one line of valid UTF-8.
func field(s string) string {
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, strings.ToValidUTF8(s, ""))
	if len(s) > maxField {
		s = strings.ToValidUTF8(s[:maxField], "")
	}
	return s
}

// clipRaw bounds a question before it is redacted. It cuts at a space, so that
// no half of a credential is left that Redact would not know.
func clipRaw(s string) string {
	if len(s) <= maxRaw {
		return s
	}
	s = s[:maxRaw]
	return s[:max(strings.LastIndexAny(s, " \t\r\n"), 0)]
}

// text is a question as it is stored: redacted first, so that the cut cannot
// split a credential.
func (l *Log) text(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ToValidUTF8(l.redact(s), "\uFFFD")
	if utf8.RuneCountInString(s) > MaxQuestion {
		s = string([]rune(s)[:MaxQuestion])
	}
	return s
}

func newID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

// Start writes the queue every FlushEvery until Close.
func (l *Log) Start() {
	if l == nil {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.stop != nil || l.docs == nil {
		return
	}
	l.stop, l.done = make(chan struct{}), make(chan struct{})
	go func(stop, done chan struct{}) {
		defer close(done)
		t := time.NewTicker(FlushEvery)
		defer t.Stop()
		var told time.Time
		for {
			select {
			case <-stop:
				return
			case <-t.C:
			}
			switch err := l.Flush(context.Background()); {
			case err == nil:
				told = time.Time{}
			case time.Since(told) >= 10*time.Minute:
				told = time.Now()
				l.log.Warn("events: cannot write the event log; the records are kept in memory and tried again", "err", err)
			}
		}
	}(l.stop, l.done)
}

// Close stops the loop and writes what is waiting.
func (l *Log) Close() {
	if l == nil {
		return
	}
	l.mu.Lock()
	stop, done := l.stop, l.done
	l.stop = nil
	l.mu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
	if err := l.Flush(context.Background()); err != nil {
		l.log.Warn("events: the last records of this process could not be written and are lost", "err", err)
	}
}

// Flush writes the queue. What cannot be written is kept and tried again by
// the next call.
func (l *Log) Flush(ctx context.Context) error {
	d := l.store()
	if d == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	l.writing.Lock()
	defer l.writing.Unlock()
	l.take(d)
	l.nextBatches()
	err := l.writePending(ctx, d)
	// A shard that had an earlier batch to write can take what came after it.
	if l.nextBatches() {
		err = l.writePending(ctx, d)
	}
	l.behind.Store(err != nil)
	return err
}

// nextBatches makes a batch of what waits for each shard without one. A batch
// never grows: its write may have been done although it was not confirmed.
func (l *Log) nextBatches() (made bool) {
	for i, w := range l.waiting {
		if len(w) == 0 || l.pending[i] != nil {
			continue
		}
		l.seq[i]++
		l.pending[i], l.waiting[i], made = &batch{l.seq[i], w}, nil, true
	}
	return made
}

// take moves the queue to what waits for the shards, redacted.
func (l *Log) take(d *docs) {
	l.mu.Lock()
	queue, dropped := l.queue, l.dropped
	l.clearLocked()
	l.dropped = 0
	l.mu.Unlock()
	if dropped > 0 {
		l.log.Warn("events: too many events at once; some were not recorded", "dropped", dropped)
	}
	for _, q := range queue {
		q.Question = l.text(q.Question)
		i := d.shard(q.User)
		l.waiting[i] = append(l.waiting[i], q)
	}
	lost := 0
	for i, w := range l.waiting {
		if l.pending[i] == nil {
			continue // written now
		}
		for ; len(w) > maxWaiting; lost++ {
			at := max(slices.IndexFunc(w, func(q *queued) bool { return q.part != aiPart }), 0)
			w = slices.Delete(w, at, at+1)
		}
		l.waiting[i] = w
	}
	if lost > 0 {
		l.log.Warn("events: the event log cannot be written for too long; some records are lost", "dropped", lost)
	}
}

// writePending writes every waiting batch; one shard that fails does not hold
// back the others.
func (l *Log) writePending(ctx context.Context, d *docs) error {
	var errs []error
	for i, b := range l.pending {
		if b == nil {
			continue
		}
		if err := d.commit(ctx, i, b); err != nil {
			errs = append(errs, err)
			continue
		}
		l.pending[i] = nil
	}
	return errors.Join(errs...)
}

// DeleteUser deletes every record of user, also those of this process that are
// not written yet.
func (l *Log) DeleteUser(ctx context.Context, user string) error {
	d := l.store()
	if d == nil {
		return ErrUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, writeTimeout)
	defer cancel()
	l.writing.Lock()
	defer l.writing.Unlock()
	mine := func(q *queued) bool { return q.User == user }
	l.mu.Lock()
	rest := slices.DeleteFunc(l.queue, mine)
	l.clearLocked()
	for _, q := range rest {
		l.queue = append(l.queue, q)
		l.perUser[quota{q.User, q.part}]++
		l.bytes += len(q.Question)
		if q.part != questionPart {
			l.last[identityOf(&q.Event)] = q
		}
	}
	l.mu.Unlock()
	i := d.shard(user)
	if b := l.pending[i]; b != nil {
		b.events = slices.DeleteFunc(b.events, mine)
	}
	l.waiting[i] = slices.DeleteFunc(l.waiting[i], mine)
	return d.deleteUser(ctx, i, user)
}

// Query selects records. Empty fields match everything.
type Query struct {
	User, Type, Cluster, Channel string // exact; Type may be TypeRefusals
	// Q is looked for in the question and the other texts, whatever the case.
	Q string
	// After and Before are unix milliseconds: at or after, strictly before.
	After, Before int64
	Limit         int // 0 is 50, at most MaxPage
}

func (q Query) limit() int {
	if q.Limit <= 0 {
		return defaultPage
	}
	return min(q.Limit, MaxPage)
}

func (q Query) matchType(t string) bool {
	switch q.Type {
	case "":
		return true
	case TypeRefusals:
		return t != TypeAIQuestion
	}
	return t == q.Type
}

// Match reports whether e is one of q.
func (q Query) Match(e *Event) bool {
	t := e.Time.UnixMilli()
	switch {
	case q.User != "" && e.User != q.User, !q.matchType(e.Type),
		q.Cluster != "" && e.Cluster != q.Cluster, q.Channel != "" && e.Channel != q.Channel,
		t < q.After, q.Before != 0 && t >= q.Before:
		return false
	case q.Q == "":
		return true
	}
	want := strings.ToLower(q.Q)
	for _, s := range []string{e.Question, e.User, e.Name, e.Namespace, e.Resource, e.Verb, e.Reason, e.Type, e.Cluster, e.IP, e.Sender, e.Hash, e.Model} {
		if strings.Contains(strings.ToLower(s), want) {
			return true
		}
	}
	return false
}

// Page is the newest page of list and whether there is more. The next page is
// asked for with the time of the last record (Query.Before, strictly older), so
// a page never ends between two records of one millisecond: it is a little
// shorter, or longer when one millisecond alone has more than fits.
func (q Query) Page(list []Event) (page []Event, more bool) {
	sortNewest(list)
	n := q.limit()
	if len(list) <= n {
		return list, false
	}
	at := func(i int) int64 { return list[i].Time.UnixMilli() }
	for n > 0 && at(n-1) == at(n) {
		n--
	}
	if n == 0 {
		for n = q.limit(); n < len(list) && at(n) == at(0); n++ {
		}
	}
	return list[:n], n < len(list)
}

func sortNewest(list []Event) {
	slices.SortStableFunc(list, func(a, b Event) int {
		return cmp.Or(cmp.Compare(b.Time.UnixMilli(), a.Time.UnixMilli()), cmp.Compare(b.ID, a.ID))
	})
}

// newest drops what cannot be on the page of q, whatever else is found: it
// keeps the page, all of the millisecond it could end in, and one record more,
// which says that there is a next page.
func (q Query) newest(list []Event) []Event {
	n := q.limit()
	if len(list) <= n+1 {
		return list
	}
	sortNewest(list)
	end := n + 1
	for end < len(list) && list[end].Time.UnixMilli() == list[n].Time.UnixMilli() {
		end++
	}
	return slices.Clone(list[:min(end+1, len(list))])
}

// Search returns the newest records of q, newest first, and whether there are
// more. What this process has not written yet is written first.
func (l *Log) Search(ctx context.Context, q Query) ([]Event, bool, error) {
	d := l.store()
	if d == nil {
		return nil, false, ErrUnavailable
	}
	if err := l.Flush(ctx); err != nil {
		l.log.Warn("events: the newest records are not in this answer", "err", err)
	}
	ctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	q.After = max(q.After, l.now().Add(-Retention).UnixMilli())
	list, err := d.search(ctx, q)
	if err != nil {
		return nil, false, err
	}
	page, more := q.Page(list)
	return page, more, nil
}
