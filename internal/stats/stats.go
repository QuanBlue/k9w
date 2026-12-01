// Package stats keeps the usage statistics of the admin console: counts and
// durations of assistant turns, tool calls, proposal decisions, logins, audited
// actions and refused requests, aggregated in memory into hourly buckets and
// persisted to a small file (stats.json) in the data dir.
//
// Nothing here stores content: no message, prompt, object name or secret. The
// only strings are user names (already in the audit log), model references
// ("provider/model"), tool names and action kinds, each set bounded (see the
// Max constants; the surplus is counted as "other").
//
// Retention is 90 days: hourly buckets for the last 48 hours, daily buckets
// (the hours merged) before that. A collector without a directory keeps
// everything in memory only.
//
// In-cluster, several replicas may share the directory: each writes its own
// file (stats-<replica>.json) and a query adds all of them up (NewReplica).
//
// Size bound of stats.json: 48 hourly + 90 daily buckets, each at most about
// MaxPairs user/model entries plus a few small maps; in the worst case about
// 6 MiB, a typical installation stays under 100 KiB.
package stats

import (
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/audit"
)

// Bounds. A name beyond a bound is counted under Other.
const (
	// FileName is the file in the data dir.
	FileName = "stats.json"
	// HourlyKeep is how long buckets stay hourly.
	HourlyKeep = 48 * time.Hour
	// Retention is how long data is kept.
	Retention = 90 * 24 * time.Hour
	MaxUsers  = 200
	MaxModels = 50
	MaxTools  = 40
	MaxPairs  = 400
	MaxName   = 96
	Other     = "other"

	// FlushEvery is how often the file is written and the sessions sampled.
	FlushEvery  = time.Minute
	fileVersion = 1
)

// Outcomes of an assistant turn.
const (
	OutDone    = "done"
	OutStopped = "stopped"
	OutFailed  = "failed"
	OutLimit   = "limit"
	OutBlocked = "blocked"
	// OutPolicy counts the proposals k9w's policy refused before a card.
	OutPolicy = "policy"
)

// durBounds are the upper bounds (ms) of the turn duration histogram; one more
// bucket holds what is above the last.
var durBounds = [...]int64{250, 500, 1000, 2000, 3000, 5000, 8000, 12000, 20000, 30000, 45000, 60000, 90000, 120000, 180000, 300000}

const nDur = len(durBounds) + 1

// Pair is the usage of one user with one model.
type Pair struct {
	U   string `json:"u"`
	M   string `json:"m"`
	Q   int64  `json:"q,omitempty"` // questions (turns that started with a question)
	T   int64  `json:"t,omitempty"` // turns of every kind
	In  int64  `json:"i,omitempty"` // input tokens
	Out int64  `json:"o,omitempty"` // output tokens
}

// Bucket is the data of one hour or one day.
type Bucket struct {
	T         int64          `json:"t"` // unix seconds, start of the hour or day (UTC)
	Pairs     []Pair         `json:"p,omitempty"`
	Tools     map[string]int `json:"tools,omitempty"`
	Outcomes  map[string]int `json:"out,omitempty"`
	Actions   map[string]int `json:"act,omitempty"`
	Refused   map[string]int `json:"ref,omitempty"`
	Proposals map[string]int `json:"prop,omitempty"`
	LoginOK   int            `json:"lok,omitempty"`
	LoginFail int            `json:"lfail,omitempty"`
	Dur       []int          `json:"d,omitempty"`
	SessMax   int            `json:"s,omitempty"`
}

type fileDoc struct {
	Version int       `json:"version"`
	Hours   []*Bucket `json:"hours"`
	Days    []*Bucket `json:"days"`
}

// Collector aggregates the events. All methods are safe for concurrent use and
// a nil *Collector ignores every event.
type Collector struct {
	now  func() time.Time
	path string
	log  *slog.Logger
	// others is the directory whose other statistics files a query adds to
	// these numbers; empty: none.
	others string

	mu      sync.Mutex
	hours   map[int64]*Bucket
	days    map[int64]*Bucket
	users   map[string]struct{}
	models  map[string]struct{}
	tools   map[string]struct{}
	dirty   bool
	started time.Time

	stop chan struct{}
	done chan struct{}
}

// New returns a collector that persists to dir/stats.json; an empty dir keeps
// the data in memory only. An unreadable or damaged file is moved aside
// (stats.json.bad) and reported in the returned error, with a usable empty
// collector.
func New(dir string, now func() time.Time, log *slog.Logger) (*Collector, error) {
	if now == nil {
		now = time.Now
	}
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	c := &Collector{now: now, log: log, hours: map[int64]*Bucket{}, days: map[int64]*Bucket{},
		users: map[string]struct{}{}, models: map[string]struct{}{}, tools: map[string]struct{}{}, started: now()}
	if dir == "" {
		return c, nil
	}
	c.path = filepath.Join(dir, FileName)
	if err := c.load(); err != nil {
		return c, err
	}
	return c, nil
}

// NewReplica is New for a directory that other replicas may write too. The
// collector writes stats-<replica>.json (stats.json when replica is empty) and
// its queries add up every statistics file of the directory, so one left behind
// by an earlier pod still counts. Files not written for the whole retention are
// removed.
func NewReplica(dir, replica string, now func() time.Time, log *slog.Logger) (*Collector, error) {
	c, err := New("", now, log)
	if err != nil || dir == "" {
		return c, err
	}
	name := FileName
	if replica != "" {
		name = "stats-" + replica + ".json"
	}
	c.path, c.others = filepath.Join(dir, name), dir
	for _, f := range otherFiles(dir, c.path) {
		if c.now().Sub(f.written) > Retention {
			_ = os.Remove(f.path)
		}
	}
	return c, c.load()
}

// Persisted reports whether the data is written to a file.
func (c *Collector) Persisted() bool { return c != nil && c.path != "" }

func (c *Collector) load() error {
	b, err := os.ReadFile(c.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err == nil {
		var d fileDoc
		if err = json.Unmarshal(b, &d); err == nil && d.Version != fileVersion {
			err = errors.New("unknown version")
		}
		if err == nil {
			for _, h := range d.Hours {
				if h != nil {
					c.hours[h.T] = h
				}
			}
			for _, h := range d.Days {
				if h != nil {
					c.days[h.T] = h
				}
			}
			c.rollupLocked(c.now())
			c.reindexLocked()
			return nil
		}
	}
	_ = os.Rename(c.path, c.path+".bad")
	return errors.New("stats: " + filepath.Base(c.path) + " was unreadable and was moved aside: " + err.Error())
}

// reindexLocked rebuilds the sets of known names from the buckets.
func (c *Collector) reindexLocked() {
	c.users, c.models, c.tools = map[string]struct{}{}, map[string]struct{}{}, map[string]struct{}{}
	for _, m := range []map[int64]*Bucket{c.hours, c.days} {
		for _, b := range m {
			for _, p := range b.Pairs {
				c.users[p.U], c.models[p.M] = struct{}{}, struct{}{}
			}
			for t := range b.Tools {
				c.tools[t] = struct{}{}
			}
		}
	}
	delete(c.users, Other)
	delete(c.models, Other)
	delete(c.tools, Other)
}

func hourOf(t time.Time) int64 { return t.UTC().Truncate(time.Hour).Unix() }
func dayOf(unix int64) int64 {
	return time.Unix(unix, 0).UTC().Truncate(24 * time.Hour).Unix()
}

// clean bounds a name: valid UTF-8 without control characters, at most MaxName bytes.
func clean(s string) string {
	if !utf8.ValidString(s) {
		return Other
	}
	s = strings.Map(func(r rune) rune {
		if r < ' ' || r == 0x7f {
			return -1
		}
		return r
	}, s)
	if len(s) > MaxName {
		s = s[:MaxName]
		for !utf8.ValidString(s) {
			s = s[:len(s)-1]
		}
	}
	if s == "" {
		return "-"
	}
	return s
}

// fold returns name if it is known or fits in the set, else Other.
func fold(set map[string]struct{}, limit int, name string) string {
	name = clean(name)
	if _, ok := set[name]; ok {
		return name
	}
	if len(set) < limit {
		set[name] = struct{}{}
		return name
	}
	return Other
}

func (c *Collector) hourLocked() *Bucket {
	now := c.now()
	t := hourOf(now)
	b := c.hours[t]
	if b == nil {
		c.rollupLocked(now)
		b = &Bucket{T: t}
		c.hours[t] = b
	}
	c.dirty = true
	return b
}

func inc(m *map[string]int, k string, n int) {
	if *m == nil {
		*m = map[string]int{}
	}
	(*m)[k] += n
}

// pair finds or adds the entry of (user, model). At MaxPairs entries a new
// pair is folded: the user into "other", then the model too, so a bucket never
// grows beyond MaxPairs+2 entries.
func (b *Bucket) pair(u, m string) *Pair {
	find := func(u, m string) *Pair {
		for i := range b.Pairs {
			if b.Pairs[i].U == u && b.Pairs[i].M == m {
				return &b.Pairs[i]
			}
		}
		return nil
	}
	if p := find(u, m); p != nil {
		return p
	}
	if len(b.Pairs) >= MaxPairs {
		if p := find(Other, m); p != nil {
			return p
		}
		if len(b.Pairs) < MaxPairs+1 {
			u = Other
		} else {
			if p := find(Other, Other); p != nil {
				return p
			}
			u, m = Other, Other
		}
	}
	b.Pairs = append(b.Pairs, Pair{U: u, M: m})
	return &b.Pairs[len(b.Pairs)-1]
}

// TurnRec is one finished assistant turn.
type TurnRec struct {
	User    string
	Model   string // "provider/model"
	Ask     bool   // the turn started with a question (not an answer or a decision)
	In, Out int64
	Dur     time.Duration
	Outcome string
}

// Turn records a finished turn.
func (c *Collector) Turn(r TurnRec) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.hourLocked()
	p := b.pair(fold(c.users, MaxUsers, r.User), fold(c.models, MaxModels, r.Model))
	p.T++
	if r.Ask {
		p.Q++
	}
	p.In += max(r.In, 0)
	p.Out += max(r.Out, 0)
	inc(&b.Outcomes, r.Outcome, 1)
	if b.Dur == nil {
		b.Dur = make([]int, nDur)
	}
	b.Dur[durIndex(r.Dur.Milliseconds())]++
}

func durIndex(ms int64) int {
	for i, ub := range durBounds {
		if ms <= ub {
			return i
		}
	}
	return nDur - 1
}

// Tool records one tool call.
func (c *Collector) Tool(name string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.hourLocked()
	inc(&b.Tools, fold(c.tools, MaxTools, name), 1)
}

// Proposal records a decision on a proposal: done, failed, rejected or expired.
func (c *Collector) Proposal(outcome string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.hourLocked()
	switch outcome {
	case "done", "failed", "rejected", "expired":
	default:
		outcome = Other
	}
	inc(&b.Proposals, outcome, 1)
}

// Refuse records a refused request: forbidden, protected, rate_limited, feature_disabled.
func (c *Collector) Refuse(kind string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	inc(&c.hourLocked().Refused, clean(kind), 1)
}

// Sample records the number of active sessions now.
func (c *Collector) Sample(active int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if b := c.hourLocked(); active > b.SessMax {
		b.SessMax = active
	}
}

// quiet actions are not counted as audited actions: logins have their own
// numbers, assistant events are in the assistant's, and refusals in Refused.
var quiet = map[string]bool{
	audit.Login.String(): true, audit.Logout.String(): true, audit.StepUp.String(): true,
	audit.TOTPVerify.String(): true, audit.RecoveryCode.String(): true, audit.UserList.String(): true,
	audit.AITurn.String(): true, audit.AIProposal.String(): true, audit.AIProbe.String(): true,
	audit.ClusterTest.String(): true, audit.ClusterUp.String(): true, audit.ClusterDown.String(): true,
	audit.ExecEnd.String(): true, audit.Lockout.String(): true, audit.WebAuthnLogin.String(): true,
}

// Record counts an audit event. Only its action and outcome are used.
func (c *Collector) Record(e audit.Event) {
	if c == nil {
		return
	}
	act := e.Action.String()
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.hourLocked()
	switch {
	case e.Action == audit.Login:
		if e.Outcome == audit.Success {
			b.LoginOK++
		} else {
			b.LoginFail++
		}
	case e.Action == audit.AIBlocked, e.Action == audit.AILeakBlocked:
		inc(&b.Outcomes, OutBlocked, 1)
	case e.Action == audit.AIPolicyRefused:
		inc(&b.Outcomes, OutPolicy, 1)
	case e.Action == audit.Lockout:
		inc(&b.Refused, "rate_limited", 1)
	case e.Action == audit.ProtectedNamespaceDenied:
		inc(&b.Refused, "protected", 1)
	case e.Action == audit.FeatureDenied:
		inc(&b.Refused, "feature_disabled", 1)
	case e.Outcome == audit.Denied && e.Action != audit.AIProposal && e.Action != audit.AIMetricsRaw:
		inc(&b.Refused, "forbidden", 1)
	case quiet[act], e.Outcome == audit.Denied:
	default:
		inc(&b.Actions, act, 1)
	}
}

type tee struct {
	next audit.Auditor
	c    *Collector
}

func (t tee) Record(e audit.Event) {
	t.next.Record(e)
	t.c.Record(e)
}

// Tee returns an auditor that records to next and counts the event.
func (c *Collector) Tee(next audit.Auditor) audit.Auditor { return tee{next, c} }

// ---- rollup, merge ----

func mergeMap(dst *map[string]int, src map[string]int) {
	for k, v := range src {
		inc(dst, k, v)
	}
}

// merge adds src into dst.
func merge(dst, src *Bucket) {
	for _, p := range src.Pairs {
		q := dst.pair(p.U, p.M)
		q.Q, q.T, q.In, q.Out = q.Q+p.Q, q.T+p.T, q.In+p.In, q.Out+p.Out
	}
	mergeMap(&dst.Tools, src.Tools)
	mergeMap(&dst.Outcomes, src.Outcomes)
	mergeMap(&dst.Actions, src.Actions)
	mergeMap(&dst.Refused, src.Refused)
	mergeMap(&dst.Proposals, src.Proposals)
	dst.LoginOK += src.LoginOK
	dst.LoginFail += src.LoginFail
	if len(src.Dur) > 0 {
		if dst.Dur == nil {
			dst.Dur = make([]int, nDur)
		}
		for i := 0; i < len(src.Dur) && i < nDur; i++ {
			dst.Dur[i] += src.Dur[i]
		}
	}
	dst.SessMax = max(dst.SessMax, src.SessMax)
}

// rollupLocked merges hours older than HourlyKeep into days and drops days
// older than Retention.
func (c *Collector) rollupLocked(now time.Time) {
	cut := hourOf(now.Add(-HourlyKeep))
	for t, b := range c.hours {
		if t >= cut {
			continue
		}
		d := dayOf(t)
		db := c.days[d]
		if db == nil {
			db = &Bucket{T: d}
			c.days[d] = db
		}
		merge(db, b)
		delete(c.hours, t)
		c.dirty = true
	}
	old := now.Add(-Retention).Unix()
	for t := range c.days {
		if t+86400 <= old {
			delete(c.days, t)
			c.dirty = true
		}
	}
}

// ---- persistence ----

// Flush writes the file when something changed. It does nothing without a dir.
func (c *Collector) Flush() error {
	if c == nil || c.path == "" {
		return nil
	}
	c.mu.Lock()
	c.rollupLocked(c.now())
	if !c.dirty {
		c.mu.Unlock()
		return nil
	}
	doc := fileDoc{Version: fileVersion, Hours: sortedBuckets(c.hours), Days: sortedBuckets(c.days)}
	b, err := json.Marshal(doc)
	c.dirty = false
	c.mu.Unlock()
	if err != nil {
		return err
	}
	err = writeAtomic(c.path, b)
	if err != nil {
		c.mu.Lock()
		c.dirty = true
		c.mu.Unlock()
	}
	return err
}

func sortedBuckets(m map[int64]*Bucket) []*Bucket {
	out := make([]*Bucket, 0, len(m))
	for _, b := range m {
		out = append(out, b)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].T < out[j].T })
	return out
}

func writeAtomic(path string, b []byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), ".stats-*.tmp")
	if err != nil {
		return err
	}
	name := tmp.Name()
	_, err = tmp.Write(b)
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Chmod(name, 0o600)
	}
	if err == nil {
		err = os.Rename(name, path)
	}
	if err != nil {
		_ = os.Remove(name)
	}
	return err
}

// Start runs the minute loop: it samples the active sessions with sessions (may
// be nil) and writes the file. Close stops it and writes a last time.
func (c *Collector) Start(sessions func() int) {
	if c == nil {
		return
	}
	c.mu.Lock()
	if c.stop != nil {
		c.mu.Unlock()
		return
	}
	c.stop, c.done = make(chan struct{}), make(chan struct{})
	stop, done := c.stop, c.done
	c.mu.Unlock()
	go func() {
		defer close(done)
		t := time.NewTicker(FlushEvery)
		defer t.Stop()
		for {
			if sessions != nil {
				c.Sample(sessions())
			}
			if err := c.Flush(); err != nil {
				c.log.Warn("stats: cannot write "+filepath.Base(c.path), "err", err)
			}
			select {
			case <-stop:
				return
			case <-t.C:
			}
		}
	}()
}

// Close stops the loop and writes the file.
func (c *Collector) Close() error {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	stop, done := c.stop, c.done
	c.stop = nil
	c.mu.Unlock()
	if stop != nil {
		close(stop)
		<-done
	}
	return c.Flush()
}
