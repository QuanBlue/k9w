package ai

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// flakyStore is a store whose reads and writes can be made to fail.
type flakyStore struct {
	store.Backend
	mu sync.Mutex
	// down fails every call; unclear fails the next writes after doing them.
	down    bool
	unclear int
}

var errStoreDown = errors.New("test: store down")

func newFlakyStore() *flakyStore { return &flakyStore{Backend: store.NewMemoryBackend()} }

func (f *flakyStore) set(down bool, unclear int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.down, f.unclear = down, unclear
}

func (f *flakyStore) Load(ctx context.Context) (store.Snapshot, error) {
	f.mu.Lock()
	down := f.down
	f.mu.Unlock()
	if down {
		return store.Snapshot{}, errStoreDown
	}
	return f.Backend.Load(ctx)
}

func (f *flakyStore) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errStoreDown
	}
	err := f.Backend.Save(ctx, base, data)
	if err == nil && f.unclear > 0 {
		f.unclear--
		return errors.New("test: timeout while writing")
	}
	return err
}

// twoReplicas are two services of one deployment: the same store and clock.
func twoReplicas(t *testing.T, b store.Backend, mods ...func(*Config, *Options)) (a, z *env) {
	t.Helper()
	shared := func(c *Config, o *Options) {
		o.Usage, o.UsageKind, o.Replicas = b, UsageSecret, 2
		for _, m := range mods {
			m(c, o)
		}
	}
	a = newEnv(t, shared)
	z = newEnv(t, shared, func(_ *Config, o *Options) { o.Now = a.clk.Now })
	z.clk = a.clk
	a.prov.fallback, z.prov.fallback = stepText("ok"), stepText("ok") // 15 tokens a call
	return a, z
}

func usageOf(e *env, user string) UsageRow {
	for _, r := range e.svc.Usage() {
		if r.User == user {
			return r
		}
	}
	return UsageRow{}
}

func TestDailyTokensHoldAcrossReplicas(t *testing.T) {
	b := store.NewMemoryBackend()
	a, z := twoReplicas(t, b, func(c *Config, _ *Options) { c.Limits.TokensPerDay = 100 })
	// Alternate between the two: 7 turns of 15 tokens fit, the 8th does not.
	var refused int
	for i := range 10 {
		e := []*env{a, z}[i%2]
		d := last(e.ask(idAlice, "", "q"))
		switch {
		case d.Code == "rate_limited":
			refused++
		case d.End != EndAnswer:
			t.Fatalf("turn %d: %+v", i, d)
		case i >= 7:
			t.Fatalf("turn %d passed the limit of the deployment", i)
		}
		// What a turn adds is over a tenth of the limit: it is written at once.
		e.svc.FlushUsage()
		a.clk.Advance(usageFresh)
	}
	if refused != 3 {
		t.Fatalf("refused %d", refused)
	}
	for _, e := range []*env{a, z} {
		if r := usageOf(e, "alice"); r.TokensToday != 7*15 {
			t.Fatalf("one total on every replica: %+v", r)
		}
	}
	// A replica that starts later knows it too.
	c, _ := twoReplicas(t, b, func(c *Config, _ *Options) { c.Limits.TokensPerDay = 100 })
	c.clk.Advance(a.clk.Now().Sub(c.clk.Now()))
	if d := last(c.ask(idAlice, "", "q")); d.Code != "rate_limited" {
		t.Fatalf("after a restart: %+v", d)
	}
}

func TestBigTurnIsWrittenAtOnce(t *testing.T) {
	b := store.NewMemoryBackend()
	a, _ := twoReplicas(t, b, func(c *Config, _ *Options) { c.Limits.TokensPerDay = 100 })
	if d := last(a.ask(idAlice, "", "q")); d.End != EndAnswer {
		t.Fatalf("%+v", d)
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		snap, _ := b.Load(t.Context())
		d, err := decodeUsage(snap.Data[usageDataKey])
		if err != nil {
			t.Fatal(err)
		}
		if d.Days[dayKey(a.clk.Now())]["s\x00alice"] == 15 {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the tokens of a turn above a tenth of the limit stayed in memory")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestRequestsPerMinuteArePerReplica(t *testing.T) {
	a, z := twoReplicas(t, store.NewMemoryBackend(), func(c *Config, _ *Options) { c.Limits.RequestsPerMinute = 5 })
	// A tab's turns all reach one replica: each holds the whole limit, not a share.
	for _, e := range []*env{a, z} {
		for i := range 5 {
			if d := last(e.ask(idAlice, "", "q")); d.End != EndAnswer {
				t.Fatalf("turn %d: %+v", i, d)
			}
		}
		if d := last(e.ask(idAlice, "", "q")); d.Code != "rate_limited" {
			t.Fatalf("over the limit: %+v", d)
		}
	}
}

func TestCooldownHoldsAcrossReplicas(t *testing.T) {
	a, z := twoReplicas(t, store.NewMemoryBackend())
	// Blocked messages alternate: no replica sees blockLimit of them.
	var final Event
	for i := range blockLimit {
		e := []*env{a, z}[i%2]
		final = last(e.ask(idAlice, "", jailText))
		if final.Code != CodeBlocked {
			t.Fatalf("%+v", final)
		}
		a.clk.Advance(usageFresh)
	}
	if !strings.Contains(final.Note, CooldownNote(humanWait(blockCooldown), false)) {
		t.Fatalf("the fifth block does not start the cooldown: %q", final.Note)
	}
	for _, e := range []*env{a, z} {
		if d := last(e.ask(idAlice, "", "an ordinary question")); d.Code != CodeBlocked {
			t.Fatalf("not in the cooldown: %+v", d)
		}
	}
	if d := last(z.ask(idBob, "", "q")); d.End != EndAnswer {
		t.Fatalf("somebody else: %+v", d)
	}
	a.clk.Advance(blockCooldown)
	if d := last(z.ask(idAlice, "", "q")); d.End != EndAnswer {
		t.Fatalf("after the cooldown: %+v", d)
	}
}

func TestCooldownWithoutTheStore(t *testing.T) {
	f := newFlakyStore()
	a, _ := twoReplicas(t, f)
	f.set(true, 0)
	for range blockLimit {
		a.ask(idAlice, "", jailText)
	}
	if d := last(a.ask(idAlice, "", "q")); d.Code != CodeBlocked {
		t.Fatalf("the replica's own count does not hold: %+v", d)
	}
}

func TestDailyLimitNeedsTheStore(t *testing.T) {
	f := newFlakyStore()
	a, _ := twoReplicas(t, f, func(c *Config, _ *Options) { c.Limits.TokensPerDay = 1000 })
	f.set(true, 0)
	// For a minute the last counts are used.
	a.clk.Advance(usageMaxStale)
	if d := last(a.ask(idAlice, "", "q")); d.End != EndAnswer {
		t.Fatalf("%+v", d)
	}
	a.clk.Advance(time.Second)
	if d := last(a.ask(idAlice, "", "q")); d.Code != "busy" {
		t.Fatalf("a limit that cannot be checked: %+v", d)
	}
	f.set(false, 0)
	a.clk.Advance(usageFresh)
	if d := last(a.ask(idAlice, "", "q")); d.End != EndAnswer {
		t.Fatalf("after the store is back: %+v", d)
	}
	// Without a limit the store does not matter.
	n, _ := twoReplicas(t, f)
	f.set(true, 0)
	n.clk.Advance(time.Hour)
	if d := last(n.ask(idAlice, "", "q")); d.End != EndAnswer {
		t.Fatalf("no limit: %+v", d)
	}
}

func TestUsageWritesAreCountedOnce(t *testing.T) {
	f := newFlakyStore()
	a, _ := twoReplicas(t, f)
	a.ask(idAlice, "", "q")
	f.set(true, 0)
	if a.svc.usage.flush() == nil {
		t.Fatal("written while down")
	}
	a.ask(idAlice, "", "q")
	f.set(false, 1) // the write is done, the answer lost
	if a.svc.usage.flush() == nil {
		t.Fatal("want the error")
	}
	a.clk.Advance(usageFresh)
	if r := usageOf(a, "alice"); r.TokensToday != 30 || r.RequestsLastMinute != 2 {
		t.Fatalf("%+v", r)
	}
	if err := a.svc.usage.flush(); err != nil {
		t.Fatal(err)
	}
	a.clk.Advance(usageFresh)
	if r := usageOf(a, "alice"); r.TokensToday != 30 || r.RequestsLastMinute != 2 {
		t.Fatalf("after the retry: %+v", r)
	}
}

func TestUsageSurvivesARestartAndKeepsTwoDays(t *testing.T) {
	b := store.NewMemoryBackend()
	a, _ := twoReplicas(t, b)
	first := a.clk.Now()
	for range 3 {
		a.ask(idAlice, "", "q")
		a.svc.Close() // writes
		next, _ := twoReplicas(t, b)
		next.clk.Advance(a.clk.Now().Add(24 * time.Hour).Sub(next.clk.Now()))
		a = next
	}
	snap, _ := b.Load(t.Context())
	d, err := decodeUsage(snap.Data[usageDataKey])
	if err != nil {
		t.Fatal(err)
	}
	if len(d.Days) != usageDays {
		t.Fatalf("days: %v", d.Days)
	}
	if got := a.svc.UsageSince(); got.After(first.Add(time.Second)) {
		t.Fatalf("since %s, first turn %s", got, first)
	}
	if a.svc.UsageStore() != UsageSecret {
		t.Fatal(a.svc.UsageStore())
	}
}

func TestDamagedUsageStartsOver(t *testing.T) {
	b := store.NewMemoryBackend()
	snap, _ := b.Load(t.Context())
	if err := b.Save(t.Context(), snap, map[string][]byte{usageDataKey: []byte("junk")}); err != nil {
		t.Fatal(err)
	}
	a, _ := twoReplicas(t, b)
	a.ask(idAlice, "", "q")
	if err := a.svc.usage.flush(); err != nil {
		t.Fatal(err)
	}
	a.clk.Advance(usageFresh)
	if r := usageOf(a, "alice"); r.TokensToday != 15 {
		t.Fatalf("%+v", r)
	}
}

// stallStore holds its next Load until gate is closed.
type stallStore struct {
	store.Backend
	armed atomic.Bool
	in    chan struct{} // receives once when the Load stalls
	gate  chan struct{}
}

func (s *stallStore) Load(ctx context.Context) (store.Snapshot, error) {
	if s.armed.CompareAndSwap(true, false) {
		s.in <- struct{}{}
		<-s.gate
	}
	return s.Backend.Load(ctx)
}

// A refused message does not wait for a flush that is stuck on the store; it is
// written by the next flush, and the fifth one starts the cooldown there.
func TestBlockDoesNotWaitForAStalledFlush(t *testing.T) {
	st := &stallStore{Backend: store.NewMemoryBackend(), in: make(chan struct{}), gate: make(chan struct{})}
	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	l := newLedger(st, UsageSecret, func() time.Time { return now }, slog.New(slog.DiscardHandler))
	l.addRequest("s\x00alice", now) // something for the flush to write
	st.armed.Store(true)
	flushed := make(chan error, 1)
	go func() { flushed <- l.flush() }()
	<-st.in // the flush holds l.writing and waits on the store

	done := make(chan error, 1)
	go func() {
		for range blockLimit {
			if started, err := l.block(t.Context(), "alice", now); started || err != nil {
				done <- errors.Join(err, errors.New("started or failed while the flush was stuck"))
				return
			}
		}
		done <- nil
	}()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("block waited for the stuck flush")
	}

	close(st.gate)
	if err := <-flushed; err != nil {
		t.Fatal(err)
	}
	if err := l.flush(); err != nil { // the kicked flush of the loop, run by hand
		t.Fatal(err)
	}
	snap, err := st.Backend.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	d, err := decodeUsage(snap.Data[usageDataKey])
	if err != nil {
		t.Fatal(err)
	}
	if end := d.Cool["alice"]; end != now.Add(blockCooldown).UnixMilli() {
		t.Fatalf("the cooldown was not persisted: %v", d.Cool)
	}
	if len(d.Blocks["alice"]) != 0 {
		t.Fatalf("blocks left after the cooldown: %v", d.Blocks)
	}
}
