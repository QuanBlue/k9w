package auth

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// When sessions were last used, for the idle timeout of several replicas and
// for the number of sessions in use. The cookie carries the activity of HTTP requests to every replica; this covers a
// WebSocket held by one replica while the requests of its session reach
// others. It is written rarely and read only when a replica is about to end a
// session as idle, so another replica's activity is seen late by up to a step
// plus a write interval: a session may then end that much early, never late.

const (
	activityDataKey = "activity"
	// maxActivity keeps the Secret far below 1 MiB.
	maxActivity = 5000
	// The most and, with a short idle timeout, a quarter of it between two
	// published times of one session; writes are collected for half of that.
	maxActivityStep  = time.Minute
	maxActivityEvery = 30 * time.Second
	// newSessionEvery is how soon a session this replica sees for the first
	// time is written, so that every replica counts it.
	newSessionEvery = time.Second

	activityTimeout = 10 * time.Second
)

type activityRecord struct {
	Seen    int64 `json:"s"`
	Expires int64 `json:"e"`
	// M describes the session for the session list; absent from older
	// releases, and dropped first when the document grows too large.
	M *sessionMeta `json:"m,omitempty"`
}

// maxActivityBytes keeps the document within the 1 MiB of a Secret.
const maxActivityBytes = 700 << 10

type activitySync struct {
	b     store.Backend
	now   func() time.Time
	log   *slog.Logger
	step  time.Duration
	every time.Duration
	// timeout bounds one read or write of the shared document.
	timeout time.Duration

	mu      sync.Mutex
	pending map[string]activityRecord
	// queued is the last time queued per session, to skip near repeats.
	queued map[string]activityRecord
	// meta describes the queued sessions.
	meta map[string]sessionMeta
	// timer runs the next write, due at due.
	timer  *time.Timer
	due    time.Time
	closed bool
	// writing serialises flushes.
	writing sync.Mutex
}

func newActivitySync(b store.Backend, idle time.Duration, now func() time.Time, log *slog.Logger) *activitySync {
	step := min(maxActivityStep, idle/4)
	return &activitySync{b: b, now: now, log: log, step: step, every: min(maxActivityEvery, step/2), timeout: activityTimeout,
		pending: map[string]activityRecord{}, queued: map[string]activityRecord{}, meta: map[string]sessionMeta{}}
}

func (a *activitySync) setIdle(idle time.Duration) {
	step := min(maxActivityStep, idle/4)
	a.mu.Lock()
	a.step = step
	a.every = min(maxActivityEvery, step/2)
	a.mu.Unlock()
}

// note records that sid was used at seen; expires is when its login ends.
func (a *activitySync) note(sid string, seen, expires time.Time) {
	sid = store.SessionRef(sid)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed {
		return
	}
	last, known := a.queued[sid]
	if known && seen.Sub(time.Unix(last.Seen, 0)) < a.step {
		return
	}
	if len(a.queued) >= 2*maxActivity {
		now := a.now().Unix()
		maps.DeleteFunc(a.queued, func(_ string, r activityRecord) bool { return r.Expires <= now })
		if len(a.queued) >= 2*maxActivity {
			clear(a.queued)
		}
		maps.DeleteFunc(a.meta, func(id string, _ sessionMeta) bool { _, ok := a.queued[id]; return !ok })
	}
	r := activityRecord{Seen: seen.Unix(), Expires: expires.Unix()}
	a.queued[sid], a.pending[sid] = r, r
	if known {
		a.scheduleLocked(a.every)
	} else {
		a.scheduleLocked(min(a.every, newSessionEvery))
	}
}

// describe attaches the description of a session to what is written of it.
func (a *activitySync) describe(ref string, m sessionMeta) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if _, ok := a.queued[ref]; !ok || a.closed {
		return
	}
	old, had := a.meta[ref]
	if had && old == m {
		return
	}
	a.meta[ref] = m
	// A new description goes out with the next write, even without a newer time.
	a.pending[ref] = a.queued[ref]
	a.scheduleLocked(a.every)
}

// sessionsOf returns the described sessions of user that any replica wrote.
func (a *activitySync) sessionsOf(ctx context.Context, user string) map[string]seenSession {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	snap, err := a.b.Load(ctx)
	if err != nil {
		a.log.Warn("auth: cannot read the shared session activity", "err", err)
		return nil
	}
	out := map[string]seenSession{}
	for ref, r := range decodeActivity(snap.Data[activityDataKey]) {
		if r.M != nil && r.M.User == user {
			out[ref] = seenSession{sessionMeta: *r.M, seen: time.Unix(r.Seen, 0), expires: time.Unix(r.Expires, 0)}
		}
	}
	return out
}

// scheduleLocked makes sure what is pending is written within d.
func (a *activitySync) scheduleLocked(d time.Duration) {
	if a.closed || len(a.pending) == 0 {
		return
	}
	due := time.Now().Add(d)
	if a.timer != nil {
		if !due.Before(a.due) {
			return
		}
		a.timer.Stop()
	}
	a.timer, a.due = time.AfterFunc(d, a.flush), due
}

// flush writes the pending times. What cannot be written stays pending.
func (a *activitySync) flush() {
	a.writing.Lock()
	defer a.writing.Unlock()
	a.mu.Lock()
	batch := a.pending
	a.pending = map[string]activityRecord{}
	for ref, r := range batch {
		if m, ok := a.meta[ref]; ok {
			r.M = &m
			batch[ref] = r
		}
	}
	a.timer = nil
	a.mu.Unlock()
	if len(batch) == 0 {
		return
	}
	err := a.write(batch)
	if err == nil {
		return
	}
	a.log.Warn("auth: cannot write the shared session activity; idle sessions may end early on other replicas", "err", err)
	a.mu.Lock()
	defer a.mu.Unlock()
	for sid, r := range batch {
		if r.Seen > a.pending[sid].Seen && len(a.pending) < maxActivity {
			a.pending[sid] = r
		}
	}
	a.scheduleLocked(a.every)
}

func (a *activitySync) write(batch map[string]activityRecord) error {
	ctx, cancel := context.WithTimeout(context.Background(), a.timeout)
	defer cancel()
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return err
		}
		snap, err := a.b.Load(ctx)
		if err != nil {
			return err
		}
		m := decodeActivity(snap.Data[activityDataKey])
		for sid, r := range batch {
			cur := m[sid]
			if r.M == nil {
				r.M = cur.M
			}
			if r.Seen > cur.Seen {
				m[sid] = r
			} else if cur.M == nil && r.M != nil {
				cur.M = r.M
				m[sid] = cur
			}
		}
		now := a.now().Unix()
		maps.DeleteFunc(m, func(_ string, r activityRecord) bool { return r.Expires <= now })
		if over := len(m) - maxActivity; over > 0 {
			ids := slices.SortedFunc(maps.Keys(m), func(x, y string) int { return cmp.Compare(m[x].Seen, m[y].Seen) })
			for _, id := range ids[:over] {
				delete(m, id)
			}
		}
		raw := marshalActivity(m)
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[activityDataKey] = raw
		err = a.b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		return err
	}
	return store.ErrConflict
}

// marshalActivity encodes the document, leaving out the descriptions of the
// least recently used sessions until it fits.
func marshalActivity(m map[string]activityRecord) []byte {
	for {
		raw, _ := json.Marshal(m)
		if len(raw) <= maxActivityBytes {
			return raw
		}
		var described []string
		for id, r := range m {
			if r.M != nil {
				described = append(described, id)
			}
		}
		if len(described) == 0 {
			return raw
		}
		slices.SortFunc(described, func(x, y string) int { return cmp.Compare(m[x].Seen, m[y].Seen) })
		for _, id := range described[:(len(described)+3)/4] {
			r := m[id]
			r.M = nil
			m[id] = r
		}
	}
}

// decodeActivity reads the document, by session reference. A damaged one is
// empty: losing activity only ends sessions sooner. Entries of an earlier
// release are keyed by session ID; they are read as references, and the next
// write keeps only those.
func decodeActivity(raw []byte) map[string]activityRecord {
	var stored map[string]activityRecord
	if len(raw) == 0 || json.Unmarshal(raw, &stored) != nil {
		return map[string]activityRecord{}
	}
	m := make(map[string]activityRecord, len(stored))
	for sid, r := range stored {
		ref := store.SessionRef(sid)
		if cur, ok := m[ref]; ok {
			r.Seen, r.Expires = max(r.Seen, cur.Seen), max(r.Expires, cur.Expires)
			if r.M == nil {
				r.M = cur.M
			}
		}
		m[ref] = r
	}
	return m
}

// lookup returns the shared last activity of sid.
func (a *activitySync) lookup(ctx context.Context, sid string) (time.Time, bool) {
	ctx, cancel := context.WithTimeout(ctx, a.timeout)
	defer cancel()
	snap, err := a.b.Load(ctx)
	if err != nil {
		a.log.Warn("auth: cannot read the shared session activity", "err", err)
		return time.Time{}, false
	}
	r, ok := decodeActivity(snap.Data[activityDataKey])[store.SessionRef(sid)]
	if !ok {
		return time.Time{}, false
	}
	return time.Unix(r.Seen, 0), true
}

// live returns the references of the sessions that any replica saw within idle
// and that have not expired; none when the activity cannot be read.
func (a *activitySync) live(ctx context.Context, now time.Time, idle time.Duration) []string {
	snap, err := a.b.Load(ctx)
	if err != nil {
		a.log.Warn("auth: cannot read the shared session activity", "err", err)
		return nil
	}
	var ids []string
	for id, r := range decodeActivity(snap.Data[activityDataKey]) {
		if now.Unix() < r.Expires && now.Sub(time.Unix(r.Seen, 0)) < idle {
			ids = append(ids, id)
		}
	}
	return ids
}

// close writes what is pending and stops writing.
func (a *activitySync) close() {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return
	}
	a.closed = true
	if a.timer != nil {
		a.timer.Stop()
		a.timer = nil
	}
	a.mu.Unlock()
	a.flush()
}
