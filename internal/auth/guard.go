package auth

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"maps"
	"net/netip"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// loginGuard applies the limits of loginState to sign-in attempts. Without a
// backend the state is in memory. With one (the Secret k9w-logins in a
// cluster, logins.json in local mode) every replica decides on its own copy
// and writes its changes in batches:
//
//   - A decision uses this replica's copy of the document, read again when it
//     is older than viewFresh, plus the changes not written yet. Attempts open
//     on this replica count too (inflight), so that parallel requests to one
//     replica cannot pass a limit.
//   - Changes (failures, successes, unlocks) are applied to the copy at once
//     and written at most once per gap, together, with a compare-and-swap that
//     applies them to the newest document. Refused attempts change nothing and
//     write nothing.
//
// So under attack a replica writes the Secret at most once per gap (1 s by
// default) and reads it at most once per viewFresh, however many requests
// arrive; a document that grows is bounded (limits.go). The price is that the
// replicas learn of each other's failures within about gap + viewFresh: a
// burst spread over n replicas can get up to n times the free failures of a
// pair before the first wait starts, and the cap per name can be passed by
// what the replicas admit in that time. The waits that follow, and the cap,
// then hold on every replica. docs/security.md ("Replicas") says so.
//
// The alternative, a reservation written before every check (as up to
// v0.1), kept the replicas exact but cost one Secret write per batch of
// attempts and a read per attempt under attack.
type loginGuard struct {
	b   store.Backend // nil: memory only
	cfg RateLimits
	key []byte
	// gap is the shortest time between two writes; fresh how old the copy may
	// be before a decision reads it again; stale how old it may be when the
	// read fails before attempts are refused.
	gap, fresh, stale time.Duration
	now               func() time.Time // the time of records
	wall              func() time.Time // the time of reads and writes
	log               *slog.Logger
	// reset reports a damaged document that was replaced.
	reset func(error)

	mu       sync.Mutex
	view     *loginState
	pending  []func(*loginState)
	inflight map[string]int
	read     time.Time // when view was read or written (wall)
	tried    time.Time // the last read or write that failed (wall)
	written  time.Time
	flushing bool
	dropped  bool
	// first is the number of changes ever removed from pending (written or
	// dropped): pending[0] is change number first.
	first int

	// syncSem serialises reads and writes of the backend.
	syncSem chan struct{}
	// immediate: LoginGap < 0, see newLoginGuard.
	immediate bool
}

const (
	defaultLoginGap = time.Second
	loginViewFresh  = time.Second
	loginViewStale  = 30 * time.Second
	// loginWriteTimeout bounds one read or write, retries included.
	loginWriteTimeout = 10 * time.Second
	// loginReadWait bounds how long a decision waits for a read.
	loginReadWait = 3 * time.Second
	// loginRetry spaces the reads and writes while they fail.
	loginRetry = 2 * time.Second
	// maxPendingLogins bounds the changes kept while the store cannot be
	// written; the oldest go first.
	maxPendingLogins = 10000
)

func newLoginGuard(b store.Backend, cfg RateLimits, csrfKey []byte, gap time.Duration, now func() time.Time, log *slog.Logger) *loginGuard {
	if gap == 0 {
		gap = defaultLoginGap
	}
	g := &loginGuard{
		b: b, cfg: cfg, key: loginsKey(csrfKey), gap: gap, fresh: loginViewFresh, stale: loginViewStale,
		now: now, wall: time.Now, log: log, reset: func(error) {},
		view: newLoginState(cfg), inflight: map[string]int{}, syncSem: make(chan struct{}, 1),
	}
	if gap < 0 {
		// Every change is written before the answer and every decision
		// reads the document first: the tests of several replicas.
		g.gap, g.fresh, g.immediate = 0, 0, true
	}
	return g
}

// loginsKey derives the key of the HMACs in the document from the CSRF key, so
// that every replica, and the CLI, computes the same.
func loginsKey(csrfKey []byte) []byte {
	m := hmac.New(sha256.New, csrfKey)
	m.Write([]byte("k9w/logins/v2"))
	return m.Sum(nil)
}

func hmacKey(key []byte, parts ...string) string {
	m := hmac.New(sha256.New, key)
	for _, p := range parts {
		m.Write([]byte(p))
		m.Write([]byte{0})
	}
	return base64.RawURLEncoding.EncodeToString(m.Sum(nil)[:16])
}

func (g *loginGuard) nameKey(name string) string { return hmacKey(g.key, "n", userKey(name)) }

func (g *loginGuard) pairKey(name string, client netip.Prefix) string {
	return hmacKey(g.key, "p", userKey(name), client.String())
}

func (g *loginGuard) deviceKey(id string) string { return hmacKey(g.key, "d", id) }

// refusal is why an attempt was not admitted.
type refusal struct {
	wait time.Duration
	// scope is "pair", "device" or "cap".
	scope string
	// account: the name is known to be an account.
	account bool
}

// loginAttempt is one admitted attempt. release must be called on every exit.
type loginAttempt struct {
	g        *loginGuard
	nk, pk   string
	dk       string // the device, when known
	cls      hashClass
	agent    string
	released bool
}

// admit decides on an attempt on name from client, or from the known device
// (device is "" for a device that is not known).
func (g *loginGuard) admit(name string, client netip.Prefix, device string, now time.Time) (*loginAttempt, *refusal, error) {
	if err := g.ensureFresh(); err != nil {
		return nil, nil, err
	}
	a := &loginAttempt{g: g, nk: g.nameKey(name)}
	if device != "" {
		a.dk = g.deviceKey(device)
	} else {
		a.pk = g.pairKey(name, client)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	st := g.view
	acct := st.names[a.nk] != nil && st.names[a.nk].Acct
	if a.dk != "" {
		if w := st.waitFor(st.devices[a.dk], g.inflight[a.dk], now); w > 0 {
			return nil, &refusal{wait: w, scope: "device", account: acct}, nil
		}
		g.inflight[a.dk]++
		return a, nil, nil
	}
	if w := st.waitFor(st.pairs[a.pk], g.inflight[a.pk], now); w > 0 {
		return nil, &refusal{wait: w, scope: "pair", account: acct}, nil
	}
	if w := st.capWait(a.nk, g.inflight["c"+a.nk], now); w > 0 {
		return nil, &refusal{wait: w, scope: "cap", account: acct}, nil
	}
	g.inflight[a.pk]++
	g.inflight["c"+a.nk]++
	return a, nil, nil
}

func (a *loginAttempt) keys() []string {
	if a.dk != "" {
		return []string{a.dk}
	}
	return []string{a.pk, "c" + a.nk}
}

// release ends the attempt; one that neither failed nor succeeded counts as
// nothing.
func (a *loginAttempt) release() {
	g := a.g
	g.mu.Lock()
	defer g.mu.Unlock()
	if a.released {
		return
	}
	a.released = true
	for _, k := range a.keys() {
		if g.inflight[k]--; g.inflight[k] <= 0 {
			delete(g.inflight, k)
		}
	}
}

// fail records a failed attempt. exists says that the name is an account.
func (a *loginAttempt) fail(exists bool, now time.Time) failResult {
	f := failure{nk: a.nk, pk: a.pk, dk: a.dk, exists: exists, at: now}
	var out failResult
	a.g.change(func(s *loginState) { out = s.fail(f) }, func(s *loginState) { s.fail(f) })
	return out
}

// succeed ends the waits of the attempt's pair or device and returns the
// failures on the name since the previous success.
func (a *loginAttempt) succeed(now time.Time) recentFailures {
	var out recentFailures
	nk, pk, dk := a.nk, a.pk, a.dk
	a.g.change(func(s *loginState) { out = s.succeed(nk, pk, dk, now) }, func(s *loginState) { s.succeed(nk, pk, dk, now) })
	return out
}

// unlock forgets the waits of a name and returns once that is written.
func (g *loginGuard) unlock(ctx context.Context, name string) error {
	nk := g.nameKey(name)
	g.change(func(s *loginState) { s.unlock(nk) }, func(s *loginState) { s.unlock(nk) })
	return g.flushNow(ctx)
}

// change applies here to this replica's copy at once, and keep to the stored
// document with the next write.
func (g *loginGuard) change(here, keep func(*loginState)) {
	if g.b != nil && g.immediate {
		defer g.writeNow()
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	here(g.view)
	if g.b == nil {
		return
	}
	if len(g.pending) >= maxPendingLogins {
		g.pending = g.pending[1:]
		g.first++
		if !g.dropped {
			g.dropped = true
			g.log.Error("auth: the sign-in limits could not be written for a long time; the oldest changes are dropped")
		}
	}
	g.pending = append(g.pending, keep)
	if !g.immediate {
		g.scheduleLocked(0)
	}
}

// writeNow writes the pending changes before the answer (LoginGap < 0); a
// failed write is tried again later.
func (g *loginGuard) writeNow() {
	ctx, cancel := context.WithTimeout(context.Background(), loginWriteTimeout)
	defer cancel()
	if err := g.sync(ctx, true); err != nil {
		g.mu.Lock()
		g.scheduleLocked(loginRetry)
		g.mu.Unlock()
	}
}

// scheduleLocked starts a write after the gap, unless one is planned.
func (g *loginGuard) scheduleLocked(min time.Duration) {
	if g.flushing || len(g.pending) == 0 {
		return
	}
	g.flushing = true
	wait := max(min, g.written.Add(g.gap).Sub(g.wall()))
	time.AfterFunc(max(wait, 0), g.flush)
}

func (g *loginGuard) flush() {
	ctx, cancel := context.WithTimeout(context.Background(), loginWriteTimeout)
	defer cancel()
	err := g.sync(ctx, true)
	g.mu.Lock()
	defer g.mu.Unlock()
	g.flushing = false
	if err != nil {
		g.log.Error("auth: writing the sign-in limits; trying again", "err", err)
		g.scheduleLocked(loginRetry)
		return
	}
	g.scheduleLocked(0)
}

// flushNow writes the pending changes and returns when they are written.
func (g *loginGuard) flushNow(ctx context.Context) error {
	if g.b == nil {
		return nil
	}
	return g.sync(ctx, true)
}

// close writes what is pending, for a shutdown.
func (g *loginGuard) close() {
	if g.b == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	g.mu.Lock()
	n := len(g.pending)
	g.mu.Unlock()
	if n > 0 {
		if err := g.sync(ctx, true); err != nil {
			g.log.Warn("auth: the last sign-in failures could not be written at shutdown", "err", err)
		}
	}
}

// ensureFresh reads the document when this replica's copy is older than
// fresh. It fails only when the copy is older than stale and cannot be read.
func (g *loginGuard) ensureFresh() error {
	if g.b == nil {
		return nil
	}
	g.mu.Lock()
	age, retry := g.wall().Sub(g.read), g.wall().Sub(g.tried) < loginRetry/2
	g.mu.Unlock()
	if age < g.fresh {
		return nil
	}
	if !retry {
		ctx, cancel := context.WithTimeout(context.Background(), loginReadWait)
		err := g.sync(ctx, false)
		cancel()
		if err == nil {
			return nil
		}
		g.log.Error("auth: reading the sign-in limits", "err", err)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.read.IsZero() || g.wall().Sub(g.read) > g.stale {
		return ErrUnavailable
	}
	return nil
}

// sync reads the document, or with write applies the pending changes to it,
// and makes it this replica's copy. One runs at a time; a read that finds
// the copy fresh again (another sync just ran) does nothing.
func (g *loginGuard) sync(ctx context.Context, write bool) error {
	select {
	case g.syncSem <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	defer func() { <-g.syncSem }()
	g.mu.Lock()
	ops, start := g.pending, g.first
	n := len(ops)
	fresh := g.wall().Sub(g.read) < g.fresh
	g.mu.Unlock()
	if !write && fresh {
		return nil
	}
	if write && n == 0 {
		return nil
	}
	var st *loginState
	var err error
	if write {
		st, err = g.commit(ctx, ops[:n])
	} else {
		st, err = g.load(ctx)
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if err != nil {
		g.tried = g.wall()
		return err
	}
	if write {
		// Changes made meanwhile were appended after the first n.
		if done := start + n - g.first; done > 0 {
			g.pending = g.pending[min(done, len(g.pending)):]
			g.first += done
		}
		g.written = g.wall()
		g.dropped = false
	}
	g.read = g.wall()
	g.view = st
	for _, op := range g.pending {
		op(st)
	}
	return nil
}

func (g *loginGuard) load(ctx context.Context) (*loginState, error) {
	snap, err := g.b.Load(ctx)
	if err != nil {
		return nil, err
	}
	st, damaged := decodeLogins(snap.Data[loginsDataKey], g.cfg)
	if damaged != nil {
		// Replaced at the next write; until then it is an empty one.
		g.log.Error("auth: the sign-in limits in the store are damaged", "err", damaged)
	}
	return st, nil
}

// commit applies ops to the stored document with a compare-and-swap and
// returns the state written.
func (g *loginGuard) commit(ctx context.Context, ops []func(*loginState)) (*loginState, error) {
	for attempt := range store.CASAttempts {
		if err := store.CASBackoff(ctx, attempt); err != nil {
			return nil, err
		}
		snap, err := g.b.Load(ctx)
		if err != nil {
			return nil, err
		}
		st, damaged := decodeLogins(snap.Data[loginsDataKey], g.cfg)
		for _, op := range ops {
			op(st)
		}
		st.prune(g.now())
		raw, err := st.encode()
		if err != nil {
			return nil, err
		}
		data := maps.Clone(snap.Data)
		if data == nil {
			data = map[string][]byte{}
		}
		data[loginsDataKey] = raw
		delete(data, legacyLoginsDataKey)
		err = g.b.Save(ctx, snap, data)
		if errors.Is(err, store.ErrConflict) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if damaged != nil {
			g.reset(damaged)
		}
		return st, nil
	}
	return nil, store.ErrConflict
}

// snapshot returns a copy of the state as this replica knows it, read again if
// it is old.
func (g *loginGuard) snapshot() (*loginState, error) {
	if err := g.ensureFresh(); err != nil {
		return nil, err
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.view.clone(), nil
}
