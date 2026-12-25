// Package stats keeps the usage statistics of the admin console: counts and
// durations of assistant turns, tool calls, proposal decisions, logins, audited
// actions and refused requests, aggregated into hourly buckets.
//
// There is one set of totals for the whole deployment, the central document:
// Secret k9w-stats in a cluster, stats.json in the data dir in local mode,
// memory only without either. A process counts what happens to it in memory and
// adds that to the central document every FlushEvery and when it closes; a
// query shows the central totals plus what this process has not written yet
// (central.go, docs/decisions/0015-central-state.md).
//
// Security events (security.go) add client addresses, as the audit log has
// them.
//
// Nothing here stores content: no message, prompt, object name or secret. The
// only other strings are user names (already in the audit log), model references
// ("provider/model"), tool names and action kinds, each set bounded (see the
// Max constants; the surplus is counted as "other").
//
// Retention is 90 days: hourly buckets for the last 48 hours, daily buckets
// (the hours merged) before that.
//
// Size bound of the document: 48 hourly + 90 daily buckets, each at most about
// MaxPairs user/model entries plus a few small maps; in the worst case about
// 6 MiB of JSON, a typical installation stays under 100 KiB. In a Secret it is
// stored compressed and never above MaxStored: past that the oldest buckets are
// merged.
package stats

import (
	"cmp"
	"log/slog"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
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

	// FlushEvery is how often a process adds its counts to the central document
	// and samples the sessions: about what a process that is killed loses.
	FlushEvery  = 30 * time.Second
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
	// Use is the time of use by user (use.go).
	Use map[string]Use `json:"use,omitempty"`
	// Security events by kind, by address and by user, and the names that
	// crossed a threshold with the count that did (security.go).
	Sec       map[string]int `json:"sec,omitempty"`
	SecIPs    map[string]int `json:"sip,omitempty"`
	SecUsers  map[string]int `json:"sus,omitempty"`
	FlagIPs   map[string]int `json:"fip,omitempty"`
	FlagUsers map[string]int `json:"fus,omitempty"`
}

// Collector aggregates the events. All methods are safe for concurrent use and
// a nil *Collector ignores every event.
type Collector struct {
	now func() time.Time
	log *slog.Logger
	// b holds the central document; kind says what b is.
	b    store.Backend
	kind string
	// limit is the largest compressed document b takes; 0: plain JSON, no cap.
	limit int
	// writer names this process in the central document, so that a batch whose
	// write failed in an unclear way is never added twice.
	writer string

	mu sync.Mutex
	// hours and days hold what is counted here and not yet in a batch; users,
	// models and tools are the names in them.
	hours  map[int64]*Bucket
	days   map[int64]*Bucket
	users  map[string]struct{}
	models map[string]struct{}
	tools  map[string]struct{}
	// per counts by user into a document of its own; nil without a store
	// (peruser.go).
	per *perUser
	// use holds the stretches of use of this process not yet in a batch.
	use map[string][]span
	// sec holds the recent security counts by "<class> <name>" and minute not
	// yet in a batch, secIP the last address of a user's destructive actions,
	// and alert is told of a crossed threshold (security.go).
	sec   map[string]map[int64]int
	secIP map[string]string
	alert func(Alert)
	// secLog is told of the security events that have no audit line of their
	// own; secLines counts its lines by key in the minute secMinute.
	secLog    audit.Auditor
	secLines  map[string]int
	secMinute int64
	// pending is the batch being written. It never changes and stays until a
	// write of it is confirmed.
	pending *batch
	seq     uint64
	// base is the last central document seen, never changed once set; gen
	// counts how often it was replaced.
	base    *document
	baseAt  time.Time
	gen     uint64
	started time.Time

	// writing serialises the flushes; readCall deduplicates central reads without holding a lock over I/O.
	writing  sync.Mutex
	readCall *statsRead

	stop chan struct{}
	done chan struct{}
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
	if _, ok := set[name]; ok || name == Other {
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
		rollup(c.hours, c.days, now)
		b = bucketOf(c.hours, t)
	}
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
	d := durIndex(r.Dur.Milliseconds())
	b.Dur[d]++
	uc := c.userLocked(r.User)
	inc(&uc.Outcomes, r.Outcome, 1)
	if uc.Dur == nil {
		uc.Dur = make([]int, nDur)
	}
	uc.Dur[d]++
}

func durIndex(ms int64) int {
	for i, ub := range durBounds {
		if ms <= ub {
			return i
		}
	}
	return nDur - 1
}

// Tool records one tool call made for user.
func (c *Collector) Tool(user, name string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.hourLocked()
	name = fold(c.tools, MaxTools, name)
	inc(&b.Tools, name, 1)
	inc(&c.userLocked(user).Tools, name, 1)
}

// Proposal records a decision of user on a proposal: done, failed, rejected or
// expired.
func (c *Collector) Proposal(user, outcome string) {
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
	inc(&c.userLocked(user).Proposals, outcome, 1)
}

// Refuse records a refused request of user: forbidden, protected, rate_limited, feature_disabled.
func (c *Collector) Refuse(user, kind string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	kind = clean(kind)
	inc(&c.hourLocked().Refused, kind, 1)
	inc(&c.userLocked(user).Refused, kind, 1)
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
	audit.ClusterTest.String(): true, audit.MetricsSourceTest.String(): true, audit.ClusterUp.String(): true, audit.ClusterDown.String(): true,
	audit.ExecEnd.String(): true, audit.DebugEnd.String(): true, audit.Lockout.String(): true, audit.WebAuthnLogin.String(): true,
}

// Record counts an audit event. Only its action and outcome are used.
func (c *Collector) Record(e audit.Event) {
	if c == nil {
		return
	}
	act := e.Action.String()
	// What a threshold reported is not itself counted, nor the line of a
	// security event, which SecurityIn counted when it wrote it.
	// The start of a write is not a second one, and reads are not actions.
	if e.Action == audit.SuspectedAttack || e.Action == audit.SecurityEvent || e.Action == audit.WriteStart || e.Action == audit.ObjectRead {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.hourLocked()
	c.auditSecurityLocked(b, e)
	who := cmp.Or(e.Account, e.User)
	// An address counts as the user's own only when what they did succeeded:
	// anyone may try a sign-in in their name.
	if e.Outcome == audit.Success && e.SourceIP.IsValid() {
		c.per.from(who, e.SourceIP.String())
	}
	refuse := func(kind string) {
		inc(&b.Refused, kind, 1)
		inc(&c.userLocked(who).Refused, kind, 1)
	}
	outcome := func(kind string) {
		inc(&b.Outcomes, kind, 1)
		inc(&c.userLocked(who).Outcomes, kind, 1)
	}
	switch {
	case e.Action == audit.Login:
		if e.Outcome == audit.Success {
			b.LoginOK++
			c.userLocked(who).LoginOK++
		} else {
			b.LoginFail++
			c.userLocked(who).LoginFail++
		}
	case e.Action == audit.AIBlocked, e.Action == audit.AILeakBlocked:
		outcome(OutBlocked)
	case e.Action == audit.AIPolicyRefused:
		outcome(OutPolicy)
	case e.Action == audit.Lockout:
		refuse("rate_limited")
	case e.Action == audit.ProtectedNamespaceDenied:
		refuse("protected")
	case e.Action == audit.FeatureDenied:
		refuse("feature_disabled")
	case e.Outcome == audit.Denied && e.Action != audit.AIProposal && e.Action != audit.AIMetricsRaw:
		refuse("forbidden")
	case quiet[act], e.Outcome == audit.Denied:
	default:
		inc(&b.Actions, act, 1)
		inc(&c.userLocked(who).Actions, act, 1)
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

// merge adds src into dst. dst shares nothing with src afterwards.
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
	// Every process samples the sessions of the whole deployment, so the
	// peaks do not add up.
	dst.SessMax = max(dst.SessMax, src.SessMax)
	for _, k := range slices.Sorted(maps.Keys(src.Use)) {
		dst.addUse(k, src.Use[k])
	}
	mergeSecurity(dst, src)
}

// bucketOf returns the bucket of m that starts at t, added when it is missing.
func bucketOf(m map[int64]*Bucket, t int64) *Bucket {
	b := m[t]
	if b == nil {
		b = &Bucket{T: t}
		m[t] = b
	}
	return b
}

// rollup merges the hours older than HourlyKeep into days and drops the days
// older than Retention.
func rollup(hours, days map[int64]*Bucket, now time.Time) {
	cut := hourOf(now.Add(-HourlyKeep))
	for _, t := range slices.Sorted(maps.Keys(hours)) {
		if t >= cut {
			break
		}
		merge(bucketOf(days, dayOf(t)), hours[t])
		delete(hours, t)
	}
	old := now.Add(-Retention).Unix()
	maps.DeleteFunc(days, func(t int64, _ *Bucket) bool { return t+86400 <= old })
}

func sortedBuckets(m map[int64]*Bucket) []*Bucket {
	return slices.SortedFunc(maps.Values(m), func(a, b *Bucket) int { return cmp.Compare(a.T, b.T) })
}

// ---- loop ----

// Start runs the loop: every FlushEvery it samples the active sessions with
// sessions (may be nil) and writes what was counted. Close stops it and writes
// a last time.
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
		var told time.Time
		for {
			if sessions != nil {
				c.Sample(sessions())
			}
			switch err := c.Flush(); {
			case err == nil:
				told = time.Time{}
			case time.Since(told) >= 10*time.Minute:
				told = time.Now()
				c.log.Warn("stats: cannot write the statistics; they are kept in memory and tried again", "store", c.kind, "err", err)
			}
			select {
			case <-stop:
				return
			case <-t.C:
			}
		}
	}()
}

// Close stops the loop and writes what is not written yet.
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
	err := c.Flush()
	if err != nil {
		c.log.Warn("stats: the last counts of this process could not be written and are lost", "store", c.kind, "err", err)
	}
	return err
}
