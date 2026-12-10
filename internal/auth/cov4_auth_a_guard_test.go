package auth

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"runtime/debug"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// --- limits.go --------------------------------------------------------------

func TestC4AMillisOfZeroTimeIsZero(t *testing.T) {
	if got := millis(time.Time{}); got != 0 {
		t.Fatalf("millis(zero) = %d", got)
	}
	if got := millis(time.UnixMilli(1234)); got != 1234 {
		t.Fatalf("millis = %d", got)
	}
}

func TestC4APruneClearsAnOldCappedMark(t *testing.T) {
	cfg := RateLimits{}.withDefaults()
	s := newLoginState(cfg)
	now := time.UnixMilli(1_800_000_000_000)
	s.names["a"] = &nameRec{Capped: millis(now.Add(-2 * cfg.NameCapPer)), Since: 1, Last: millis(now.Add(-time.Minute))}
	s.names["b"] = &nameRec{Capped: millis(now.Add(-time.Minute)), Since: 1, Last: millis(now.Add(-time.Minute)), Level: 100, LevelAt: millis(now)}
	s.prune(now)
	if a := s.names["a"]; a == nil || a.Capped != 0 || a.Since != 1 {
		t.Fatalf("old mark: %+v", a)
	}
	if b := s.names["b"]; b == nil || b.Capped == 0 {
		t.Fatalf("a name still over its cap loses its mark: %+v", b)
	}
}

func TestC4ACloneCopiesEveryTable(t *testing.T) {
	s := newLoginState(RateLimits{}.withDefaults())
	s.names["n"] = &nameRec{Since: 2, Acct: true}
	s.pairs["p"] = &waitRec{Name: "n", F: 3, Last: 5}
	s.devices["d"] = &waitRec{Name: "n", F: 1, Last: 7}
	c := s.clone()
	if *c.names["n"] != *s.names["n"] || *c.pairs["p"] != *s.pairs["p"] || *c.devices["d"] != *s.devices["d"] {
		t.Fatalf("clone differs: %+v %+v %+v", c.names["n"], c.pairs["p"], c.devices["d"])
	}
	c.devices["d"].F = 9
	c.pairs["p"].F = 9
	if s.devices["d"].F != 1 || s.pairs["p"].F != 3 {
		t.Fatal("the clone shares records with the original")
	}
}

func TestC4ADecodeLoginsReadsEveryTableAndRefusesOtherVersions(t *testing.T) {
	cfg := RateLimits{}.withDefaults()
	raw := `{"v":2,"n":{"a":{"s":1},"b":null},"p":{"x":{"n":"a","f":2,"lf":5},"y":null},"d":{"z":{"n":"a","f":1,"lf":7},"w":null}}`
	s, err := decodeLogins([]byte(raw), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.names) != 1 || len(s.pairs) != 1 || len(s.devices) != 1 || s.devices["z"].F != 1 || s.pairs["x"].F != 2 {
		t.Fatalf("decoded %+v %+v %+v", s.names, s.pairs, s.devices)
	}
	s, err = decodeLogins([]byte(`{"v":1,"n":{"a":{"s":1}}}`), cfg)
	if !errors.Is(err, store.ErrCorrupt) || !strings.Contains(err.Error(), "version 1") || len(s.names) != 0 {
		t.Fatalf("version 1: %v %+v", err, s.names)
	}
}

// --- hashqueue.go -----------------------------------------------------------

func TestC4AHashSlotsFollowTheMemoryLimit(t *testing.T) {
	prev := debug.SetMemoryLimit(-1)
	defer debug.SetMemoryLimit(prev)
	for limit, want := range map[int64]int{100 << 20: 1, 256 << 20: 2, 1 << 30: 4} {
		debug.SetMemoryLimit(limit)
		if got := hashSlots(65536); got != want {
			t.Errorf("limit %d MiB: %d slots, want %d", limit>>20, got, want)
		}
	}
}

func c4AWaiting(q *hashQueue) int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.waiting
}

// c4AAcquire starts an acquire that has to wait and returns its answer channel.
func c4AAcquire(ctx context.Context, q *hashQueue, c hashClass) <-chan error {
	res := make(chan error, 1)
	go func() {
		_, err := q.acquire(ctx, c)
		res <- err
	}()
	return res
}

func TestC4AHashQueueDropsAPriorityWaiterThatTimesOut(t *testing.T) {
	q := newHashQueue(1, time.Hour, nil)
	if _, err := q.acquire(context.Background(), hashClass{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	res := c4AAcquire(ctx, q, hashClass{prio: true})
	c4AUntil(t, "the waiter", func() bool { return c4AWaiting(q) == 1 })
	cancel()
	if err := <-res; !errors.Is(err, errHashBusy) {
		t.Fatalf("got %v", err)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.waiting != 0 || len(q.prio) != 0 || q.busy.Load() != 1 {
		t.Fatalf("waiting %d prio %d busy %d", q.waiting, len(q.prio), q.busy.Load())
	}
}

func TestC4AHashQueuePriorityWaiterAlreadyGoneIsStillCounted(t *testing.T) {
	q := newHashQueue(1, time.Hour, nil)
	if _, err := q.acquire(context.Background(), hashClass{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	res := c4AAcquire(ctx, q, hashClass{prio: true})
	c4AUntil(t, "the waiter", func() bool { return c4AWaiting(q) == 1 })
	// Removed behind the waiter's back while its timeout fires.
	q.mu.Lock()
	q.prio = nil
	cancel()
	q.mu.Unlock()
	if err := <-res; !errors.Is(err, errHashBusy) {
		t.Fatalf("got %v", err)
	}
	if got := c4AWaiting(q); got != 0 {
		t.Fatalf("waiting = %d", got)
	}
}

// A slot handed over just as the wait ends goes on to the next one instead of
// being lost.
func TestC4AHashQueueHandsOnASlotGrantedAsTheWaitEnds(t *testing.T) {
	q := newHashQueue(1, time.Hour, nil)
	if _, err := q.acquire(context.Background(), hashClass{}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	res := c4AAcquire(ctx, q, hashClass{prio: true})
	c4AUntil(t, "the waiter", func() bool { return c4AWaiting(q) == 1 })
	q.mu.Lock()
	w := q.prio[0]
	q.prio, q.waiting = nil, q.waiting-1
	w.granted = true
	cancel()
	q.mu.Unlock()
	if err := <-res; !errors.Is(err, errHashBusy) {
		t.Fatalf("got %v", err)
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.free != 1 {
		t.Fatalf("free = %d: the granted slot was lost", q.free)
	}
}

func TestC4AHashQueueKeepsTheOtherWaitersOfAClient(t *testing.T) {
	q := newHashQueue(1, time.Hour, nil)
	rel, err := q.acquire(context.Background(), hashClass{})
	if err != nil {
		t.Fatal(err)
	}
	client := netip.MustParsePrefix("192.0.2.7/32")
	ctx1, cancel1 := context.WithCancel(context.Background())
	first := c4AAcquire(ctx1, q, hashClass{client: client})
	c4AUntil(t, "the first waiter", func() bool { return c4AWaiting(q) == 1 })
	second := c4AAcquire(context.Background(), q, hashClass{client: client})
	c4AUntil(t, "the second waiter", func() bool { return c4AWaiting(q) == 2 })
	cancel1()
	if err := <-first; !errors.Is(err, errHashBusy) {
		t.Fatalf("first: %v", err)
	}
	q.mu.Lock()
	left, ordered := len(q.byClient[client]), len(q.order)
	q.mu.Unlock()
	if left != 1 || ordered != 1 {
		t.Fatalf("waiters of the client %d, in the order %d", left, ordered)
	}
	rel()
	if err := <-second; err != nil {
		t.Fatalf("second: %v", err)
	}
}

func TestC4AHashQueueLogsBusyRefusalsOncePerTenSeconds(t *testing.T) {
	lg := &c4ALog{}
	q := newHashQueue(1, time.Hour, lg.logger())
	q.refused()
	q.refused()
	q.refused()
	if n := strings.Count(lg.String(), "password checks are at capacity"); n != 1 {
		t.Fatalf("%d log lines for 3 refusals:\n%s", n, lg.String())
	}
	// The first line counted the refusal that opened it; the other two wait for the next line.
	if got := q.busy.Load(); got != 2 {
		t.Fatalf("busy = %d, want 2", got)
	}
}

// --- guard.go ---------------------------------------------------------------

func c4AGuard(b store.Backend, gap time.Duration, lg *c4ALog) *loginGuard {
	return newLoginGuard(b, RateLimits{}.withDefaults(), []byte("k9w-test-csrf-key"), gap, time.Now, lg.logger())
}

func TestC4AGuardDropsTheOldestChangesWhenTheStoreStaysDown(t *testing.T) {
	b := newFlaky()
	b.down = true
	lg := &c4ALog{}
	g := c4AGuard(b, time.Hour, lg)
	g.flushing = true // no timer: the writes are not what is tested
	for range maxPendingLogins + 2 {
		g.change(func(*loginState) {}, func(*loginState) {})
	}
	if len(g.pending) != maxPendingLogins || g.first != 2 || !g.dropped {
		t.Fatalf("pending %d first %d dropped %v", len(g.pending), g.first, g.dropped)
	}
	if n := strings.Count(lg.String(), "the oldest changes are dropped"); n != 1 {
		t.Fatalf("%d warnings:\n%s", n, lg.String())
	}
}

func TestC4AGuardFlushThatFailsTriesAgainLater(t *testing.T) {
	b := newFlaky()
	b.down = true
	lg := &c4ALog{}
	g := c4AGuard(b, time.Hour, lg)
	g.flushing = true
	g.change(func(*loginState) {}, func(*loginState) {})
	t.Cleanup(func() {
		// Ends the chain of retries.
		g.mu.Lock()
		g.pending = nil
		g.mu.Unlock()
	})
	g.flush()
	g.mu.Lock()
	again, n := g.flushing, len(g.pending)
	g.mu.Unlock()
	if !again || n != 1 {
		t.Fatalf("retry planned %v, pending %d", again, n)
	}
	if !strings.Contains(lg.String(), "writing the sign-in limits; trying again") {
		t.Fatalf("log: %s", lg.String())
	}
}

func TestC4AGuardCloseWithoutStoreDoesNothing(t *testing.T) {
	g := c4AGuard(nil, 0, &c4ALog{})
	g.change(func(*loginState) {}, func(*loginState) {})
	g.close()
	if len(g.pending) != 0 {
		t.Fatal("a guard without a store keeps changes")
	}
}

func TestC4AGuardCloseWarnsWhenTheLastChangesCannotBeWritten(t *testing.T) {
	b := newFlaky()
	b.down = true
	lg := &c4ALog{}
	g := c4AGuard(b, time.Hour, lg)
	g.flushing = true
	g.change(func(*loginState) {}, func(*loginState) {})
	g.close()
	if !strings.Contains(lg.String(), "could not be written at shutdown") {
		t.Fatalf("log: %s", lg.String())
	}
}

func TestC4AGuardSyncGivesUpWhenItsContextEndsWhileWaiting(t *testing.T) {
	g := c4AGuard(newFlaky(), 0, &c4ALog{})
	g.syncSem <- struct{}{}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := g.sync(ctx, false); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
	<-g.syncSem
}

func TestC4AGuardWriteWithNothingPendingWritesNothing(t *testing.T) {
	b := newFlaky()
	g := c4AGuard(b, 0, &c4ALog{})
	if err := g.sync(context.Background(), true); err != nil {
		t.Fatal(err)
	}
	if b.saves != 0 {
		t.Fatalf("%d saves", b.saves)
	}
}

func TestC4AGuardCommitStopsWhenItsContextEndsBetweenTries(t *testing.T) {
	b := newFlaky()
	b.conflicts = 1
	g := c4AGuard(b, 0, &c4ALog{})
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := g.commit(ctx, []func(*loginState){func(*loginState) {}}); !errors.Is(err, context.Canceled) {
		t.Fatalf("got %v", err)
	}
}

func TestC4AGuardCommitGivesUpAfterTooManyConflicts(t *testing.T) {
	b := newFlaky()
	b.conflicts = 1000
	g := c4AGuard(b, 0, &c4ALog{})
	if _, err := g.commit(context.Background(), []func(*loginState){func(*loginState) {}}); !errors.Is(err, store.ErrConflict) {
		t.Fatalf("got %v", err)
	}
	if b.saves != store.CASAttempts {
		t.Fatalf("%d saves, want %d", b.saves, store.CASAttempts)
	}
}

func TestC4AGuardCommitReportsAStateThatCannotBeEncoded(t *testing.T) {
	b := newFlaky()
	g := c4AGuard(b, 0, &c4ALog{})
	bad := func(s *loginState) { s.name("x").Level = math.Inf(1) }
	if _, err := g.commit(context.Background(), []func(*loginState){bad}); err == nil {
		t.Fatal("an infinite level was written")
	}
	if b.saves != 0 {
		t.Fatalf("%d saves of a document that cannot be encoded", b.saves)
	}
}

// c4ABackend is a backend that starts without any data at all (a nil map), as
// a store that was never written may answer.
type c4ABackend struct {
	mu    sync.Mutex
	data  map[string][]byte
	saves int
}

func (b *c4ABackend) Load(context.Context) (store.Snapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return store.Snapshot{Data: b.data, Version: "v"}, nil
}

func (b *c4ABackend) Save(_ context.Context, _ store.Snapshot, data map[string][]byte) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.data = data
	b.saves++
	return nil
}

func TestC4AGuardCommitCreatesTheDocumentInAnEmptyStore(t *testing.T) {
	b := &c4ABackend{}
	g := c4AGuard(b, 0, &c4ALog{})
	op := func(s *loginState) { n := s.name("x"); n.Level, n.LevelAt = 5, millis(time.Now()) }
	st, err := g.commit(context.Background(), []func(*loginState){op})
	if err != nil {
		t.Fatal(err)
	}
	got, err := decodeLogins(b.data[loginsDataKey], g.cfg)
	if err != nil || got.names["x"] == nil || got.names["x"].Level != 5 || st.names["x"] == nil || b.saves != 1 {
		t.Fatalf("stored %+v err %v saves %d", got.names, err, b.saves)
	}
}

func TestC4AGuardSnapshotFailsWhenTheStoreCannotBeRead(t *testing.T) {
	b := newFlaky()
	b.down = true
	g := c4AGuard(b, time.Hour, &c4ALog{})
	if _, err := g.snapshot(); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v", err)
	}
}

func TestC4AGuardUnlockIsWrittenToTheStore(t *testing.T) {
	mem := store.NewMemoryBackend()
	g := c4AGuard(mem, -1, &c4ALog{})
	client := netip.MustParsePrefix("192.0.2.7/32")
	now := time.Now()
	a, ref, err := g.admit("bob", client, "", now)
	if err != nil || ref != nil {
		t.Fatalf("admit: %v %v", err, ref)
	}
	a.fail(true, now)
	a.release()
	read := func() *loginState {
		t.Helper()
		snap, err := mem.Load(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		st, err := decodeLogins(snap.Data[loginsDataKey], g.cfg)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	if st := read(); st.names[g.nameKey("bob")] == nil || len(st.pairs) != 1 {
		t.Fatalf("the failure was not written: %+v %+v", st.names, st.pairs)
	}
	if err := g.unlock(context.Background(), "bob"); err != nil {
		t.Fatal(err)
	}
	if st := read(); len(st.names) != 0 || len(st.pairs) != 0 {
		t.Fatalf("the unlock was not written: %+v %+v", st.names, st.pairs)
	}
}

func TestC4AAttemptReleasedTwiceFreesItsSlotOnce(t *testing.T) {
	g := c4AGuard(nil, 0, &c4ALog{})
	client := netip.MustParsePrefix("192.0.2.7/32")
	now := time.Now()
	a1, _, err := g.admit("bob", client, "", now)
	if err != nil {
		t.Fatal(err)
	}
	a1.release()
	a2, _, err := g.admit("bob", client, "", now)
	if err != nil {
		t.Fatal(err)
	}
	a1.release() // a late second release of the first attempt
	if g.inflight[a2.pk] != 1 || g.inflight["c"+a2.nk] != 1 {
		t.Fatalf("the second attempt lost its slot: %v", g.inflight)
	}
	a2.release()
	if len(g.inflight) != 0 {
		t.Fatalf("inflight %v", g.inflight)
	}
}

// --- attempts.go ------------------------------------------------------------

func TestC4AStepUpKeyFallsBackToTheSessionID(t *testing.T) {
	if got := stepUpKey(payload{SID: "s1"}); got != "s1" {
		t.Fatalf("got %q", got)
	}
	if got := stepUpKey(payload{SID: "s1", LID: "l1"}); got != "l1" {
		t.Fatalf("got %q", got)
	}
}

func TestC4AStepUpGuardDropsEndedEntriesWhenFull(t *testing.T) {
	now := time.Now()
	var g stepUpGuard
	g.m = map[string]stepUpEntry{"live": {n: 2, exp: now.Add(time.Hour)}}
	for i := 0; len(g.m) < maxSessions; i++ {
		g.m[string(rune('A'+i%26))+strings.Repeat("x", i/26)] = stepUpEntry{n: 1, exp: now.Add(-time.Second)}
	}
	if n := g.fail(payload{LID: "new"}, now.Add(time.Hour), now); n != 1 {
		t.Fatalf("count = %d", n)
	}
	if len(g.m) != 2 || g.m["live"].n != 2 || g.m["new"].n != 1 {
		t.Fatalf("entries: %d", len(g.m))
	}
}

func TestC4ASessionTryReleaseIsANoOp(t *testing.T) {
	h := newHarness(t, nil)
	try := h.svc.sessionAttempt(httptest.NewRecorder(), payload{SID: "s", LID: "l"}, netip.MustParseAddr("192.0.2.1"))
	try.release()
	if try.class().prio != true {
		t.Fatal("a session check has priority in the hash queue")
	}
}

func c4AAliceSession(t *testing.T, h *harness) payload {
	t.Helper()
	h.addUser("alice", []string{"k9w:viewer"}, false)
	u := h.user("alice")
	now := h.clock.Now()
	return payload{V: payloadVersion, SID: "sid-1", LID: "lid-1", User: "alice", UID: u.ID, Epoch: u.SessionEpoch, Stage: stageFull, Issued: now.Unix(), Seen: now.Unix()}
}

func TestC4AEndSessionEndsAllSessionsWhenTheTableIsFull(t *testing.T) {
	h, _, _ := c4AHarness(t, nil)
	h.svc.table = newSessionTable(0)
	p := c4AAliceSession(t, h)
	rr := httptest.NewRecorder()
	h.svc.endSession(rr, p, h.clock.Now())
	if got := h.user("alice").SessionEpoch; got != p.Epoch+1 {
		t.Fatalf("epoch %d, want %d", got, p.Epoch+1)
	}
	if len(rr.Result().Cookies()) != 1 || rr.Result().Cookies()[0].MaxAge >= 0 {
		t.Fatalf("cookies: %v", rr.Result().Cookies())
	}
}

func TestC4AEndSessionLeavesAChangedAccountAlone(t *testing.T) {
	h, _, lg := c4AHarness(t, nil)
	h.svc.table = newSessionTable(0)
	p := c4AAliceSession(t, h)
	p.Epoch += 5 // the cookie is of an earlier state of the account
	h.svc.endSession(nil, p, h.clock.Now())
	if got := h.user("alice").SessionEpoch; got != p.Epoch-5 {
		t.Fatalf("epoch %d changed", got)
	}
	p.User = "ghost"
	h.svc.endSession(nil, p, h.clock.Now())
	if strings.Contains(lg.String(), "ending a session after failed step-ups") {
		t.Fatalf("an account that is gone is not an error: %s", lg.String())
	}
}

func TestC4AEndSessionLogsAStoreThatCannotBeWritten(t *testing.T) {
	h, users, lg := c4AHarness(t, nil)
	h.svc.table = newSessionTable(0)
	p := c4AAliceSession(t, h)
	users.failUpdate = errors.New("test: disk gone")
	h.svc.endSession(nil, p, h.clock.Now())
	if !strings.Contains(lg.String(), "ending a session after failed step-ups") || !strings.Contains(lg.String(), "disk gone") {
		t.Fatalf("log: %s", lg.String())
	}
}

func TestC4ARegisterTryRefusesAnEndedLogin(t *testing.T) {
	h := newHarness(t, nil)
	p := payload{SID: "sid-ended", User: "alice", Stage: stageEnroll}
	h.svc.table.revoke(p.SID, h.clock.Now(), h.clock.Now().Add(time.Hour))
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	_, err := h.svc.registerTry(httptest.NewRecorder(), r, registrant{p: p}, netip.MustParseAddr("192.0.2.1"), h.clock.Now())
	c4AErrIs(t, err, ErrUnauthenticated)
}

// --- device.go --------------------------------------------------------------

func c4ADeviceRequest(svc *Service, value string) *http.Request {
	r := httptest.NewRequest(http.MethodPost, "/x", nil)
	r.AddCookie(&http.Cookie{Name: svc.deviceCookieName(), Value: value})
	return r
}

// c4ASealDevice makes a device cookie value of pt under a, as rememberDevice does.
func c4ASealDevice(t *testing.T, svc *Service, c *codec, pt []byte) string {
	t.Helper()
	a := c.aeads[0]
	out := make([]byte, 1+a.NonceSize())
	out[0] = cookieVersion
	if _, err := rand.Read(out[1:]); err != nil {
		t.Fatal(err)
	}
	out = a.Seal(out, out[1:1+a.NonceSize()], pt, svc.deviceAAD())
	return c4ABase64(out)
}

func TestC4AReadDevicesRefusesWhatDoesNotOpen(t *testing.T) {
	h := newHarness(t, nil)
	svc := h.svc
	foreign, err := newCodec([][]byte{bytes.Repeat([]byte{7}, 32)})
	if err != nil {
		t.Fatal(err)
	}
	now := h.clock.Now()
	valid := `{"v":1,"es":[{"u":"alice","uid":"u1","e":1,"d":"dev","iat":` + c4AInt(now.Unix()) + `}]}`
	for name, value := range map[string]string{
		"not base64":       "***",
		"another version":  c4ABase64([]byte{0x02, 1, 2, 3}),
		"too short":        c4ABase64([]byte{cookieVersion, 1, 2, 3}),
		"another key":      c4ASealDevice(t, svc, foreign, []byte(valid)),
		"not json":         c4ASealDevice(t, svc, svc.codec, []byte("not json")),
		"another document": c4ASealDevice(t, svc, svc.codec, []byte(`{"v":2,"es":[]}`)),
	} {
		if got := svc.readDevices(c4ADeviceRequest(svc, value), now); got != nil {
			t.Errorf("%s: %+v", name, got)
		}
	}
	got := svc.readDevices(c4ADeviceRequest(svc, c4ASealDevice(t, svc, svc.codec, []byte(valid))), now)
	if len(got) != 1 || got[0].User != "alice" || got[0].ID != "dev" {
		t.Fatalf("a valid cookie: %+v", got)
	}
}

func TestC4ARememberDeviceKeepsOtherAccountsAndTheNewestFour(t *testing.T) {
	h := newHarness(t, nil)
	svc := h.svc
	now := h.clock.Now()
	value := ""
	for _, name := range []string{"u1", "u2", "u3", "u4", "u5"} {
		r := httptest.NewRequest(http.MethodPost, "/x", nil)
		if value != "" {
			r.AddCookie(&http.Cookie{Name: svc.deviceCookieName(), Value: value})
		}
		w := httptest.NewRecorder()
		svc.rememberDevice(w, r, store.User{Username: name, ID: "id-" + name, SessionEpoch: 1}, now)
		cs := w.Result().Cookies()
		if len(cs) != 1 || cs[0].Name != svc.deviceCookieName() {
			t.Fatalf("%s: cookies %v", name, cs)
		}
		value = cs[0].Value
	}
	got := svc.readDevices(c4ADeviceRequest(svc, value), now)
	var names []string
	for _, e := range got {
		names = append(names, e.User)
	}
	if strings.Join(names, ",") != "u2,u3,u4,u5" {
		t.Fatalf("devices: %v", names)
	}
}

func TestC4ARememberDeviceSetsNoCookieWhenRandomnessFails(t *testing.T) {
	h, _, lg := c4AHarness(t, nil)
	prev := deviceRandRead
	defer func() { deviceRandRead = prev }()
	u := store.User{Username: "alice", ID: "id-alice", SessionEpoch: 1}
	r := httptest.NewRequest(http.MethodPost, "/x", nil)

	deviceRandRead = func([]byte) (int, error) { return 0, errors.New("test: no entropy") }
	w := httptest.NewRecorder()
	h.svc.rememberDevice(w, r, u, h.clock.Now())
	if len(w.Result().Cookies()) != 0 || !strings.Contains(lg.String(), "making a device ID") {
		t.Fatalf("cookies %v log %s", w.Result().Cookies(), lg.String())
	}

	// The ID is made, the nonce of the cookie is not.
	calls := 0
	deviceRandRead = func(b []byte) (int, error) {
		calls++
		if calls == 2 {
			return 0, errors.New("test: no entropy")
		}
		return rand.Read(b)
	}
	w = httptest.NewRecorder()
	h.svc.rememberDevice(w, r, u, h.clock.Now())
	if calls != 2 || len(w.Result().Cookies()) != 0 {
		t.Fatalf("calls %d cookies %v", calls, w.Result().Cookies())
	}
}

type guardHookBackend struct {
	store.Backend
	onLoad func()
}

func (b *guardHookBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.onLoad != nil {
		b.onLoad()
	}
	return b.Backend.Load(ctx)
}

func TestC4AGuardSyncReplaysPendingOpsAddedDuringLoad(t *testing.T) {
	base := newFlaky()
	hb := &guardHookBackend{Backend: base}
	lg := &c4ALog{}
	g := c4AGuard(hb, time.Hour, lg)
	var replayed bool
	hb.onLoad = func() {
		hb.onLoad = nil
		g.mu.Lock()
		g.pending = append(g.pending, func(*loginState) { replayed = true })
		g.mu.Unlock()
	}
	if err := g.sync(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	if !replayed {
		t.Fatal("sync did not replay op queued while load ran")
	}
}
