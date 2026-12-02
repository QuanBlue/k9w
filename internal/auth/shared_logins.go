package auth

import (
	"cmp"
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// The per-username limit and lockout of several replicas, in one document of
// the logins backend (Secret k9w-logins).
//
// An attempt is written before the credential is checked (a reservation), and
// its outcome afterwards, so that attempts spread over the replicas count
// against one limit. An attempt whose outcome was never written (a crash, a
// failed write) counts as a failure once its reservation expires. Names are
// stored as HMACs: the document must not collect what people type into the
// username field.

const (
	loginsDataKey = "logins"
	// loginReservation is far longer than a password check takes.
	loginReservation = time.Minute
	// loginWriteTimeout bounds one write, retries included.
	loginWriteTimeout = 10 * time.Second
	// loginSettleTries times loginSettleGap is the time to settle an outcome
	// that could not be written, well inside loginReservation.
	loginSettleTries = 20
	loginSettleGap   = 2 * time.Second
	// maxSettling bounds the outcomes being settled at once.
	maxSettling = 256
	// maxSharedNames bounds the names that are not known to be accounts,
	// maxSharedAccounts the accounts; both keep the Secret far below 1 MiB.
	maxSharedNames    = 1000
	maxSharedAccounts = 2000
)

type sharedGate struct {
	b   store.Backend
	cfg RateLimits
	key []byte
	gap time.Duration
	// retryGap spaces the tries of settleLater.
	retryGap time.Duration
	now      func() time.Time
	log      *slog.Logger
	// reset reports a damaged document that was replaced; locked a lockout
	// started by attempts whose outcome never arrived.
	reset  func(error)
	locked func()

	// Attempts that arrive while a write runs, or within gap of the last one,
	// share the next write.
	mu      sync.Mutex
	queue   []*loginOp
	busy    bool
	written time.Time

	// settling counts the settleLater calls running.
	settling atomic.Int32
}

// loginOp is one change of the state. apply may run again on a fresh state
// after a write conflict; it reports whether it changed anything.
type loginOp struct {
	apply func(*loginState) bool
	done  chan error
}

func newSharedGate(b store.Backend, cfg RateLimits, csrfKey []byte, gap time.Duration, now func() time.Time, log *slog.Logger) *sharedGate {
	cfg.MaxEntries = min(cfg.MaxEntries, maxSharedNames)
	m := hmac.New(sha256.New, csrfKey)
	m.Write([]byte("k9w/logins/v1"))
	switch {
	case gap == 0:
		gap = defaultLoginGap
	case gap < 0:
		gap = 0
	}
	return &sharedGate{b: b, cfg: cfg, key: m.Sum(nil), gap: gap, retryGap: loginSettleGap, now: now, log: log, reset: func(error) {}, locked: func() {}}
}

// nameKey is the key a name is stored under.
func (g *sharedGate) nameKey(name string) string {
	m := hmac.New(sha256.New, g.key)
	m.Write([]byte(userKey(name)))
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil))
}

func (g *sharedGate) admit(name string, now time.Time) (loginTry, error) {
	t := &sharedTry{g: g, key: g.nameKey(name), id: rand.Text()}
	var wait time.Duration
	var ok bool
	err := g.do(func(s *loginState) bool {
		wait, ok = s.admit(t.key, t.id, now)
		return ok
	})
	if err != nil {
		g.log.Error("auth: cannot write the shared sign-in limits; refusing the attempt", "err", err)
		// The write may have gone through before the error: the attempt is
		// refused and never checked, so a reservation left behind must not
		// count as a failure once it expires.
		go g.settleLater(func(s *loginState) bool { return s.release(t.key, t.id, false) })
		return nil, ErrUnavailable
	}
	if !ok {
		return nil, rateLimited(wait)
	}
	return t, nil
}

type sharedTry struct {
	g       *sharedGate
	key, id string
	// settled: the outcome was recorded, or it could not be and the
	// reservation stays to count as a failure.
	settled bool
}

func (t *sharedTry) fail(exists bool, now time.Time) time.Duration {
	t.settled = true
	var lock time.Duration
	if err := t.g.do(func(s *loginState) bool {
		lock = s.fail(t.key, t.id, exists, now)
		return true
	}); err != nil {
		t.g.log.Error("auth: recording a failed attempt in the shared sign-in limits; it counts when its reservation expires", "err", err)
		return 0
	}
	return lock
}

func (t *sharedTry) succeed() {
	t.settled = true
	apply := func(s *loginState) bool { return s.succeed(t.key, t.id) }
	if err := t.g.do(apply); err != nil {
		// The person is signed in: keep trying, so that the attempt does not
		// count as a failure when its reservation expires. The write may also
		// have gone through; apply then finds no reservation and does nothing.
		t.g.log.Warn("auth: clearing the shared sign-in limits after a success; trying again", "err", err)
		go t.g.settleLater(apply)
	}
}

func (t *sharedTry) release(exists bool) {
	if t.settled {
		return
	}
	t.settled = true
	if err := t.g.do(func(s *loginState) bool { return s.release(t.key, t.id, exists) }); err != nil {
		t.g.log.Error("auth: releasing an attempt in the shared sign-in limits; it counts as a failure when its reservation expires", "err", err)
	}
}

// settleLater tries a change again while its reservation is still open, for a
// little less than the reservation lasts. The change must do nothing once the
// reservation is gone: an earlier write that reported an error may have
// happened, and the reservation may have expired as a failure meanwhile.
func (g *sharedGate) settleLater(apply func(*loginState) bool) {
	// While the store is down every attempt would add one; the rest simply
	// count when their reservation expires.
	if g.settling.Add(1) > maxSettling {
		g.settling.Add(-1)
		return
	}
	defer g.settling.Add(-1)
	for range loginSettleTries {
		time.Sleep(g.retryGap)
		if g.do(apply) == nil {
			return
		}
	}
	g.log.Error("auth: the shared sign-in limits could not be written; the attempt counts as a failure when its reservation expires")
}

// do applies a change and waits until it is written.
func (g *sharedGate) do(apply func(*loginState) bool) error {
	op := &loginOp{apply: apply, done: make(chan error, 1)}
	g.mu.Lock()
	g.queue = append(g.queue, op)
	if !g.busy {
		g.busy = true
		go g.drain()
	}
	g.mu.Unlock()
	return <-op.done
}

func (g *sharedGate) drain() {
	for {
		g.mu.Lock()
		if len(g.queue) == 0 {
			g.busy = false
			g.mu.Unlock()
			return
		}
		wait := time.Until(g.written.Add(g.gap))
		g.mu.Unlock()
		if wait > 0 {
			time.Sleep(wait)
		}
		g.mu.Lock()
		batch := g.queue
		g.queue = nil
		g.mu.Unlock()
		wrote, err := g.commit(batch)
		if wrote {
			g.mu.Lock()
			g.written = time.Now()
			g.mu.Unlock()
		}
		for _, op := range batch {
			op.done <- err
		}
	}
}

// commit applies a batch to the stored state with a compare-and-swap.
func (g *sharedGate) commit(batch []*loginOp) (wrote bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), loginWriteTimeout)
	defer cancel()
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return false, err
		}
		snap, err := g.b.Load(ctx)
		if err != nil {
			return false, err
		}
		state, damaged := decodeLogins(snap.Data[loginsDataKey], g.cfg)
		locks := state.expire(g.now())
		changed := locks.expired
		for _, op := range batch {
			if op.apply(state) {
				changed = true
			}
		}
		if !changed {
			return false, nil
		}
		raw, err := state.encode(g.now())
		if err != nil {
			return false, err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[loginsDataKey] = raw
		err = g.b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return false, err
		}
		if damaged != nil {
			g.reset(damaged)
		}
		for range locks.started {
			g.locked()
		}
		return true, nil
	}
	return false, store.ErrConflict
}

// --- the document -----------------------------------------------------------

// loginState is the document in memory: a userLimiter, whose rules then apply
// to all replicas, plus the open reservations.
type loginState struct {
	l *userLimiter
	// reserved is name key -> attempt ID -> expiry. The inflight count of an
	// entry is the number of its reservations.
	reserved map[string]map[string]time.Time
}

// loginRecord is one name. Times are Unix milliseconds.
type loginRecord struct {
	Failures    int              `json:"f,omitempty"`
	LastFailure int64            `json:"lf,omitempty"`
	LockedUntil int64            `json:"lu,omitempty"`
	Tokens      float64          `json:"t"`
	Refilled    int64            `json:"at"`
	Attempts    map[string]int64 `json:"a,omitempty"`
}

type loginDocument struct {
	Accounts map[string]loginRecord `json:"accounts,omitempty"`
	Names    map[string]loginRecord `json:"names,omitempty"`
}

func millis(t time.Time) int64 {
	if t.IsZero() {
		return 0
	}
	return t.UnixMilli()
}

func fromMillis(ms int64) time.Time {
	if ms == 0 {
		return time.Time{}
	}
	return time.UnixMilli(ms)
}

// decodeLogins reads the document. A damaged one yields an empty state and the
// error.
func decodeLogins(raw []byte, cfg RateLimits) (*loginState, error) {
	s := &loginState{l: newUserLimiter(cfg), reserved: map[string]map[string]time.Time{}}
	if len(raw) == 0 {
		return s, nil
	}
	var doc loginDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return s, fmt.Errorf("%w: %s: %v", store.ErrCorrupt, loginsDataKey, err)
	}
	add := func(into map[string]*userEntry, m map[string]loginRecord) {
		for k, r := range m {
			e := &userEntry{
				bucket:      bucket{tokens: r.Tokens, last: fromMillis(r.Refilled)},
				failures:    r.Failures,
				lastFailure: fromMillis(r.LastFailure),
				lockedUntil: fromMillis(r.LockedUntil),
				inflight:    len(r.Attempts),
			}
			into[k] = e
			for id, exp := range r.Attempts {
				s.reserve(k, id, fromMillis(exp))
			}
		}
	}
	add(s.l.known, doc.Accounts)
	add(s.l.m, doc.Names)
	return s, nil
}

// encode writes the document, leaving out what no longer matters.
func (s *loginState) encode(now time.Time) ([]byte, error) {
	records := func(m map[string]*userEntry) map[string]loginRecord {
		out := make(map[string]loginRecord, len(m))
		for k, e := range m {
			if e.inflight <= 0 && s.l.recentFailures(e, now) == 0 && !now.Before(e.lockedUntil) && e.full(now, s.l.burst, s.l.cfg.UserEvery) {
				continue
			}
			r := loginRecord{Failures: e.failures, LastFailure: millis(e.lastFailure), LockedUntil: millis(e.lockedUntil), Tokens: e.tokens, Refilled: millis(e.last)}
			for id, exp := range s.reserved[k] {
				if r.Attempts == nil {
					r.Attempts = map[string]int64{}
				}
				r.Attempts[id] = millis(exp)
			}
			out[k] = r
		}
		return out
	}
	doc := loginDocument{Accounts: records(s.l.known), Names: records(s.l.m)}
	// Accounts are bounded by their number; a very large installation under
	// attack drops the unlocked entries with the fewest failures.
	if over := len(doc.Accounts) - maxSharedAccounts; over > 0 {
		keys := slices.SortedFunc(maps.Keys(doc.Accounts), func(a, b string) int {
			x, y := doc.Accounts[a], doc.Accounts[b]
			return cmp.Or(cmp.Compare(x.LockedUntil, y.LockedUntil), cmp.Compare(x.Failures, y.Failures), cmp.Compare(x.Refilled, y.Refilled), cmp.Compare(a, b))
		})
		for _, k := range keys[:over] {
			delete(doc.Accounts, k)
		}
	}
	return json.Marshal(doc)
}

func (s *loginState) reserve(k, id string, expires time.Time) {
	if s.reserved[k] == nil {
		s.reserved[k] = map[string]time.Time{}
	}
	s.reserved[k][id] = expires
}

type expiry struct {
	expired bool
	// started counts the lockouts the expired attempts began.
	started int
}

// expire turns attempts without an outcome into failures.
func (s *loginState) expire(now time.Time) expiry {
	var out expiry
	for k, ids := range s.reserved {
		// Oldest first, so that the lockout runs from the last of them.
		sorted := slices.SortedFunc(maps.Keys(ids), func(a, b string) int { return ids[a].Compare(ids[b]) })
		for _, id := range sorted {
			at := ids[id]
			if now.Before(at) {
				continue
			}
			delete(ids, id)
			e := s.l.lookupLocked(k)
			if e == nil {
				continue
			}
			e.inflight--
			out.expired = true
			if s.l.fail(k, s.l.known[k] != nil, at) > 0 && now.Before(e.lockedUntil) {
				out.started++
			}
		}
	}
	return out
}

func (s *loginState) admit(k, id string, now time.Time) (time.Duration, bool) {
	_, wait, ok := s.l.check(k, now)
	if ok {
		s.reserve(k, id, now.Add(loginReservation))
	}
	return wait, ok
}

// release ends the reservation of an attempt, if it is still open.
func (s *loginState) release(k, id string, exists bool) bool {
	if _, ok := s.reserved[k][id]; !ok {
		return false
	}
	delete(s.reserved[k], id)
	if e := s.l.lookupLocked(k); e != nil {
		s.l.release(k, e, exists)
	}
	return true
}

// fail counts a failure unless the attempt's reservation is gone: it expired
// and was counted as a failure already, or an earlier write of this outcome
// went through.
func (s *loginState) fail(k, id string, exists bool, now time.Time) time.Duration {
	if _, ok := s.reserved[k][id]; !ok {
		return 0
	}
	d := s.l.fail(k, exists, now)
	s.release(k, id, exists)
	return d
}

// succeed forgets the failures of the name, if the attempt's reservation is
// still open; it reports whether it changed anything. Without one the outcome
// was written already or counted as a failure, and a repeat must not clear the
// failures of attempts that came after.
func (s *loginState) succeed(k, id string) bool {
	if _, ok := s.reserved[k][id]; !ok {
		return false
	}
	s.l.success(k)
	s.release(k, id, true)
	return true
}
