package auth

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// c4BBackend is a Backend whose calls a test can take over.
type c4BBackend struct {
	store.Backend
	load func(ctx context.Context) (store.Snapshot, error)
	save func(ctx context.Context, base store.Snapshot, data map[string][]byte) error
}

func (b *c4BBackend) Load(ctx context.Context) (store.Snapshot, error) {
	if b.load != nil {
		return b.load(ctx)
	}
	return b.Backend.Load(ctx)
}

func (b *c4BBackend) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	if b.save != nil {
		return b.save(ctx, base, data)
	}
	return b.Backend.Save(ctx, base, data)
}

// c4BNilData is a backend that hands out snapshots without a data map, as one
// does before anything was written.
func c4BNilData() *c4BBackend {
	mem := store.NewMemoryBackend()
	return &c4BBackend{Backend: mem, load: func(ctx context.Context) (store.Snapshot, error) {
		s, err := mem.Load(ctx)
		s.Data = nil
		return s, err
	}}
}

func c4BDiscard() *slog.Logger { return slog.New(slog.DiscardHandler) }

var c4BT0 = time.Unix(1_800_000_000, 0)

func c4BActivity(b store.Backend) *activitySync {
	return newActivitySync(b, 30*time.Minute, func() time.Time { return c4BT0 }, c4BDiscard())
}

func c4BStoredActivity(t *testing.T, b store.Backend) map[string]activityRecord {
	t.Helper()
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return decodeActivity(snap.Data[activityDataKey])
}

func c4BPutActivity(t *testing.T, b store.Backend, m map[string]activityRecord) {
	t.Helper()
	raw, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	snap, err := b.Load(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := b.Save(context.Background(), snap, map[string][]byte{activityDataKey: raw}); err != nil {
		t.Fatal(err)
	}
}

func TestC4AuthB_ActivityNoteMakesRoom(t *testing.T) {
	live, gone := c4BT0.Add(time.Hour).Unix(), c4BT0.Add(-time.Hour).Unix()
	fill := func(a *activitySync, expired func(i int) bool) {
		for i := range 2 * maxActivity {
			exp := live
			if expired(i) {
				exp = gone
			}
			ref := fmt.Sprintf("h:s%d", i)
			a.queued[ref] = activityRecord{Seen: c4BT0.Unix(), Expires: exp}
			a.meta[ref] = sessionMeta{User: "u"}
		}
	}

	// Half of the table is over: those go, with their descriptions.
	a := c4BActivity(store.NewMemoryBackend())
	fill(a, func(i int) bool { return i%2 == 0 })
	a.note("h:fresh", c4BT0, c4BT0.Add(time.Hour))
	if len(a.queued) != maxActivity+1 {
		t.Fatalf("%d sessions kept, want %d", len(a.queued), maxActivity+1)
	}
	if _, ok := a.queued["h:s0"]; ok {
		t.Fatal("an ended session was kept")
	}
	if _, ok := a.meta["h:s0"]; ok {
		t.Fatal("the description of an ended session was kept")
	}
	if _, ok := a.meta["h:s1"]; !ok {
		t.Fatal("the description of a live session was dropped")
	}
	a.close()

	// Nothing is over: the table starts again, rather than grow.
	a = c4BActivity(store.NewMemoryBackend())
	fill(a, func(int) bool { return false })
	a.note("h:fresh", c4BT0, c4BT0.Add(time.Hour))
	if len(a.queued) != 1 || len(a.meta) != 0 {
		t.Fatalf("%d sessions and %d descriptions kept", len(a.queued), len(a.meta))
	}
	a.close()

	// After close nothing is queued any more.
	a.note("h:late", c4BT0, c4BT0.Add(time.Hour))
	if len(a.queued) != 1 {
		t.Fatalf("a closed table took a session: %v", a.queued)
	}
}

func TestC4AuthB_ActivityDescribe(t *testing.T) {
	mem := store.NewMemoryBackend()
	a := c4BActivity(mem)
	// Nothing is known of the session yet: the description is not kept.
	a.describe("h:one", sessionMeta{User: "alice"})
	if len(a.meta) != 0 || len(a.pending) != 0 {
		t.Fatalf("%v %v", a.meta, a.pending)
	}
	a.note("h:one", c4BT0, c4BT0.Add(time.Hour))
	a.describe("h:one", sessionMeta{User: "alice", Agent: "Firefox"})
	a.describe("h:one", sessionMeta{User: "alice", Agent: "Firefox"}) // the same again
	a.close()
	got := c4BStoredActivity(t, mem)["h:one"]
	if got.M == nil || got.M.Agent != "Firefox" || got.Seen != c4BT0.Unix() {
		t.Fatalf("%+v", got)
	}
	// After close a description is ignored.
	a.describe("h:one", sessionMeta{User: "alice", Agent: "Chrome"})
	if a.meta["h:one"].Agent != "Firefox" {
		t.Fatalf("a closed table took a description: %v", a.meta)
	}
}

func TestC4AuthB_ActivityReadsAndLooksUp(t *testing.T) {
	mem := store.NewMemoryBackend()
	c4BPutActivity(t, mem, map[string]activityRecord{
		"h:mine":   {Seen: c4BT0.Unix(), Expires: c4BT0.Add(time.Hour).Unix(), M: &sessionMeta{User: "alice", LID: "h:login.x"}},
		"h:other":  {Seen: c4BT0.Unix(), Expires: c4BT0.Add(time.Hour).Unix(), M: &sessionMeta{User: "bob"}},
		"h:nometa": {Seen: c4BT0.Unix(), Expires: c4BT0.Add(time.Hour).Unix()},
	})
	a := c4BActivity(mem)
	ctx := context.Background()
	got := a.sessionsOf(ctx, "alice")
	if len(got) != 1 || got["h:mine"].LID != "h:login.x" || !got["h:mine"].seen.Equal(c4BT0) {
		t.Fatalf("%+v", got)
	}
	if seen, ok := a.lookup(ctx, "h:nometa"); !ok || !seen.Equal(c4BT0) {
		t.Fatalf("lookup: %v %v", seen, ok)
	}
	if _, ok := a.lookup(ctx, "h:unknown"); ok {
		t.Fatal("an unknown session was found")
	}
	if ids := a.live(ctx, c4BT0, time.Minute); len(ids) != 3 {
		t.Fatalf("live: %v", ids)
	}
	if ids := a.live(ctx, c4BT0.Add(2*time.Hour), time.Minute); len(ids) != 0 {
		t.Fatalf("live after the end: %v", ids)
	}

	// Unreadable: nothing is known, and the log says so.
	var logs c4BLog
	down := &c4BBackend{Backend: mem, load: func(context.Context) (store.Snapshot, error) { return store.Snapshot{}, errBackendDown }}
	b := newActivitySync(down, time.Hour, func() time.Time { return c4BT0 }, logs.logger())
	if len(b.sessionsOf(ctx, "alice")) != 0 {
		t.Fatal("sessions of an unreadable document")
	}
	if _, ok := b.lookup(ctx, "h:mine"); ok {
		t.Fatal("lookup in an unreadable document")
	}
	if ids := b.live(ctx, c4BT0, time.Minute); ids != nil {
		t.Fatalf("live in an unreadable document: %v", ids)
	}
	if n := strings.Count(logs.String(), "cannot read the shared session activity"); n != 3 {
		t.Fatalf("%d log lines, want 3:\n%s", n, logs.String())
	}
}

func TestC4AuthB_ActivityScheduleNeedsSomethingPending(t *testing.T) {
	a := c4BActivity(store.NewMemoryBackend())
	a.mu.Lock()
	a.scheduleLocked(time.Second)
	timer := a.timer
	a.mu.Unlock()
	if timer != nil {
		t.Fatal("a write was planned with nothing to write")
	}
}

func TestC4AuthB_ActivityWrite(t *testing.T) {
	far := c4BT0.Add(time.Hour).Unix()
	ctx := context.Background()

	t.Run("a description is added to a record of the same time", func(t *testing.T) {
		mem := store.NewMemoryBackend()
		c4BPutActivity(t, mem, map[string]activityRecord{"h:a": {Seen: 100, Expires: far}})
		a := c4BActivity(mem)
		if err := a.write(map[string]activityRecord{"h:a": {Seen: 100, Expires: far, M: &sessionMeta{User: "u"}}}); err != nil {
			t.Fatal(err)
		}
		if got := c4BStoredActivity(t, mem)["h:a"]; got.M == nil || got.M.User != "u" || got.Seen != 100 {
			t.Fatalf("%+v", got)
		}
	})

	t.Run("the least recently used go past the limit", func(t *testing.T) {
		mem := store.NewMemoryBackend()
		m := map[string]activityRecord{}
		for i := range maxActivity {
			m[fmt.Sprintf("h:s%05d", i)] = activityRecord{Seen: int64(1000 + i), Expires: far}
		}
		c4BPutActivity(t, mem, m)
		a := c4BActivity(mem)
		if err := a.write(map[string]activityRecord{"h:new": {Seen: int64(1000 + maxActivity), Expires: far}}); err != nil {
			t.Fatal(err)
		}
		got := c4BStoredActivity(t, mem)
		if len(got) != maxActivity {
			t.Fatalf("%d records, want %d", len(got), maxActivity)
		}
		if _, ok := got["h:s00000"]; ok {
			t.Fatal("the oldest record stayed")
		}
		if _, ok := got["h:new"]; !ok {
			t.Fatal("the new record was dropped")
		}
	})

	t.Run("a first write has no data to copy", func(t *testing.T) {
		b := c4BNilData()
		a := c4BActivity(b)
		if err := a.write(map[string]activityRecord{"h:a": {Seen: 5, Expires: far}}); err != nil {
			t.Fatal(err)
		}
		if _, ok := c4BStoredActivity(t, b.Backend)["h:a"]; !ok {
			t.Fatal("not written")
		}
	})

	t.Run("endless conflicts end in a conflict", func(t *testing.T) {
		f := newFlaky()
		f.set(func(f *flaky) { f.conflicts = 1000 })
		a := c4BActivity(f)
		if err := a.write(map[string]activityRecord{"h:a": {Seen: 5, Expires: far}}); !errors.Is(err, store.ErrConflict) {
			t.Fatalf("%v", err)
		}
	})

	t.Run("a write that runs out of time stops", func(t *testing.T) {
		f := newFlaky()
		f.set(func(f *flaky) { f.conflicts = 1 })
		a := c4BActivity(f)
		a.timeout = -time.Second
		if err := a.write(map[string]activityRecord{"h:a": {Seen: 5, Expires: far}}); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("%v", err)
		}
	})

	t.Run("a failed write stays pending", func(t *testing.T) {
		f := newFlaky()
		f.set(func(f *flaky) { f.down = true })
		var logs c4BLog
		a := newActivitySync(f, 30*time.Minute, func() time.Time { return c4BT0 }, logs.logger())
		a.mu.Lock()
		a.pending["h:a"] = activityRecord{Seen: 5, Expires: far}
		a.mu.Unlock()
		a.flush()
		a.mu.Lock()
		_, kept := a.pending["h:a"]
		timer := a.timer
		a.mu.Unlock()
		if !kept || timer == nil || !strings.Contains(logs.String(), "cannot write the shared session activity") {
			t.Fatalf("kept %v, timer %v, log %q", kept, timer, logs.String())
		}
		f.set(func(f *flaky) { f.down = false })
		a.close() // writes what is left
		if _, ok := c4BStoredActivity(t, f)["h:a"]; !ok {
			t.Fatal("the pending time was lost")
		}
	})
	_ = ctx
}

func TestC4AuthB_MarshalActivityShedsDescriptions(t *testing.T) {
	long := strings.Repeat("a", 300)
	m := map[string]activityRecord{}
	for i := range 4000 {
		m[fmt.Sprintf("h:s%04d", i)] = activityRecord{Seen: int64(i), Expires: 9, M: &sessionMeta{User: "u", Agent: long}}
	}
	raw, err := marshalActivity(m)
	if err != nil || len(raw) > maxActivityBytes {
		t.Fatalf("%d bytes, %v", len(raw), err)
	}
	// The oldest sessions lost their descriptions first; the newest kept them.
	if m["h:s0000"].M != nil || m["h:s3999"].M == nil {
		t.Fatalf("oldest %v, newest %v", m["h:s0000"].M, m["h:s3999"].M)
	}

	// Too big with nothing left to shed: written as it is.
	big := map[string]activityRecord{}
	for i := range 3000 {
		big[fmt.Sprintf("%s%04d", strings.Repeat("k", 300), i)] = activityRecord{Seen: 1, Expires: 9}
	}
	raw, err = marshalActivity(big)
	if err != nil || len(raw) <= maxActivityBytes {
		t.Fatalf("%d bytes, %v", len(raw), err)
	}
}

func TestC4AuthB_DecodeActivityMergesIDAndReference(t *testing.T) {
	stored := map[string]activityRecord{}
	for i := range 40 {
		id := fmt.Sprintf("sid-%d", i)
		// The same session twice: by the ID an earlier release wrote, and by its
		// reference. Only one of them is described.
		stored[id] = activityRecord{Seen: 10, Expires: 100}
		stored[store.SessionRef(id)] = activityRecord{Seen: 20, Expires: 50, M: &sessionMeta{User: "u"}}
	}
	raw, err := json.Marshal(stored)
	if err != nil {
		t.Fatal(err)
	}
	got := decodeActivity(raw)
	if len(got) != 40 {
		t.Fatalf("%d sessions", len(got))
	}
	for ref, r := range got {
		if r.Seen != 20 || r.Expires != 100 || r.M == nil || r.M.User != "u" {
			t.Fatalf("%s: %+v", ref, r)
		}
	}
	if len(decodeActivity([]byte("not json"))) != 0 || len(decodeActivity(nil)) != 0 {
		t.Fatal("a damaged document is not empty")
	}
}

func TestC4AuthB_RevocationViewMerge(t *testing.T) {
	now := c4BT0
	first := map[string]store.Revocation{
		"h:old":  {Expires: now.Add(time.Minute)},
		"h:both": {Expires: now.Add(time.Hour), Rotated: true},
	}
	v := newRevocationView(store.NewRevocations(store.NewMemoryBackend()), first, now, func() time.Time { return now }, c4BDiscard())
	// Later: "old" is over; "both" is seen again with a shorter life and no
	// replacement mark, and keeps what was known of it.
	v.mu.Lock()
	v.mergeLocked(map[string]store.Revocation{"h:both": {Expires: now.Add(30 * time.Minute)}}, now.Add(10*time.Minute))
	v.mu.Unlock()
	if _, ok := v.lookup("h:old"); ok {
		t.Fatal("an over revocation was kept")
	}
	got, ok := v.lookup("h:both")
	if !ok || !got.Rotated || !got.Expires.Equal(now.Add(time.Hour)) {
		t.Fatalf("%+v %v", got, ok)
	}
}

func TestC4AuthB_RevocationViewWaitEndsWithTheRequest(t *testing.T) {
	mem := store.NewMemoryBackend()
	gate := make(chan struct{})
	b := &c4BBackend{Backend: mem, load: func(ctx context.Context) (store.Snapshot, error) {
		<-gate
		return mem.Load(ctx)
	}}
	now := c4BT0
	v := newRevocationView(store.NewRevocations(b), nil, now.Add(-time.Hour), func() time.Time { return now }, c4BDiscard())
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := v.ensure(ctx, time.Second); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("%v", err)
	}
	// The read goes on for others; once it is done they are served.
	close(gate)
	if err := v.ensure(context.Background(), time.Second); err != nil {
		t.Fatal(err)
	}
}

// --- shared passkey challenges ---------------------------------------------

func c4BChallenges(b store.Backend) *sharedChallengeStore {
	return &sharedChallengeStore{
		b: b, log: c4BDiscard(),
		seal: func(aad, data []byte) ([]byte, error) { return append([]byte("sealed:"), data...), nil },
		open: func(aad, sealed []byte) ([]byte, error) {
			d, ok := strings.CutPrefix(string(sealed), "sealed:")
			if !ok {
				return nil, errBadShared
			}
			return []byte(d), nil
		},
	}
}

func c4BChallenge(user string, expires time.Time) challenge {
	return challenge{user: user, uid: "uid-" + user, epoch: 1, expires: expires}
}

func c4BPayloadOf(user string) payload { return payload{User: user, UID: "uid-" + user, Epoch: 1} }

func TestC4AuthB_SharedChallengesPutRefusals(t *testing.T) {
	ctx := context.Background()
	cs := c4BChallenges(store.NewMemoryBackend())
	k := challengeKey{"sid", ceremonyLogin}
	// A time that cannot be written as JSON.
	if err := cs.put(ctx, k, c4BChallenge("u", time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC)), c4BT0); err == nil {
		t.Fatal("a challenge that cannot be encoded was stored")
	}
	cs.seal = func([]byte, []byte) ([]byte, error) { return nil, errC4BEntropy }
	if err := cs.put(ctx, k, c4BChallenge("u", c4BT0.Add(time.Minute)), c4BT0); !errors.Is(err, errC4BEntropy) {
		t.Fatalf("%v", err)
	}
}

func TestC4AuthB_SharedChallengesAreBounded(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	cs := c4BChallenges(mem)
	// One account keeps its newest eight.
	for i := range challengesPerAccount + 1 {
		k := challengeKey{fmt.Sprintf("sid%d", i), ceremonyLogin}
		if err := cs.put(ctx, k, c4BChallenge("u", c4BT0.Add(time.Duration(i+1)*time.Minute)), c4BT0); err != nil {
			t.Fatal(err)
		}
	}
	if _, ok, err := cs.take(ctx, challengeKey{"sid0", ceremonyLogin}, c4BPayloadOf("u"), c4BT0); err != nil || ok {
		t.Fatalf("the oldest challenge of a full account stayed: %v %v", ok, err)
	}
	if _, ok, err := cs.take(ctx, challengeKey{"sid8", ceremonyLogin}, c4BPayloadOf("u"), c4BT0); err != nil || !ok {
		t.Fatalf("the newest challenge is gone: %v %v", ok, err)
	}

	// All accounts together keep sharedChallenges.
	doc := challengesDoc{Version: challengesVersion, Challenges: map[string]challengeRecord{}}
	for i := range sharedChallenges {
		doc.Challenges[fmt.Sprintf("n%04d", i)] = challengeRecord{Account: fmt.Sprintf("a%d", i), Expires: c4BT0.Add(time.Duration(i+1) * time.Second).Unix(), Sealed: []byte("x")}
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		t.Fatal(err)
	}
	full := store.NewMemoryBackend()
	snap, _ := full.Load(ctx)
	if err := full.Save(ctx, snap, map[string][]byte{challengesKey: raw}); err != nil {
		t.Fatal(err)
	}
	cs = c4BChallenges(full)
	if err := cs.put(ctx, challengeKey{"new", ceremonyStepUp}, c4BChallenge("fresh", c4BT0.Add(time.Hour)), c4BT0); err != nil {
		t.Fatal(err)
	}
	snap, _ = full.Load(ctx)
	var got challengesDoc
	if err := json.Unmarshal(snap.Data[challengesKey], &got); err != nil {
		t.Fatal(err)
	}
	if _, ok := got.Challenges["n0000"]; ok || len(got.Challenges) != sharedChallenges {
		t.Fatalf("%d records; the one expiring first stayed: %v", len(got.Challenges), ok)
	}
}

func TestC4AuthB_SharedChallengesTakeRefusesWhatItCannotRead(t *testing.T) {
	ctx := context.Background()
	mem := store.NewMemoryBackend()
	cs := c4BChallenges(mem)
	var logs c4BLog
	cs.log = logs.logger()
	k := challengeKey{"sid", ceremonyLogin}
	name := challengeName(k)
	plant := func(sealed []byte) {
		t.Helper()
		if err := cs.change(ctx, c4BT0, func(m map[string]challengeRecord) bool {
			m[name] = challengeRecord{Account: "a", Expires: c4BT0.Add(time.Hour).Unix(), Sealed: sealed}
			return true
		}); err != nil {
			t.Fatal(err)
		}
	}
	p := c4BPayloadOf("u")
	// Sealed with another key.
	plant([]byte("foreign"))
	if _, ok, err := cs.take(ctx, k, p, c4BT0); ok || err != nil || !strings.Contains(logs.String(), "cannot be opened") {
		t.Fatalf("%v %v %q", ok, err, logs.String())
	}
	// Opens, but is not a challenge.
	plant([]byte("sealed:{not json"))
	if _, ok, err := cs.take(ctx, k, p, c4BT0); ok || err != nil {
		t.Fatalf("%v %v", ok, err)
	}
	// Removed by the failed take: nothing is left to ask for again.
	if _, ok, _ := cs.take(ctx, k, p, c4BT0); ok {
		t.Fatal("a challenge was given out twice")
	}
}

func TestC4AuthB_SharedChallengesChangeFailures(t *testing.T) {
	ctx := context.Background()
	k := challengeKey{"sid", ceremonyLogin}
	c := c4BChallenge("u", c4BT0.Add(time.Minute))

	t.Run("no data in the first snapshot", func(t *testing.T) {
		b := c4BNilData()
		cs := c4BChallenges(b)
		if err := cs.put(ctx, k, c, c4BT0); err != nil {
			t.Fatal(err)
		}
		snap, err := b.Backend.Load(ctx)
		if err != nil || len(snap.Data[challengesKey]) == 0 {
			t.Fatalf("nothing stored: %v", err)
		}
	})
	t.Run("a write that fails", func(t *testing.T) {
		f := newFlaky()
		f.set(func(f *flaky) { f.failSave = func(int) bool { return true } })
		cs := c4BChallenges(f)
		if err := cs.put(ctx, k, c, c4BT0); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("%v", err)
		}
	})
	t.Run("a write that runs out of time", func(t *testing.T) {
		f := newFlaky()
		f.set(func(f *flaky) { f.conflicts = 1 })
		cs := c4BChallenges(f)
		cs.timeout = -time.Second
		if err := cs.put(ctx, k, c, c4BT0); !errors.Is(err, ErrUnavailable) {
			t.Fatalf("%v", err)
		}
	})
}
