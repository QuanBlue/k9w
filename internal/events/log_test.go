package events

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

var t0 = time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) add(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.t = c.t.Add(d)
}

// flaky can refuse calls, or fail writes after doing them.
type flaky struct {
	store.Backend
	mu      sync.Mutex
	down    bool
	unclear int
}

func (f *flaky) Load(ctx context.Context) (store.Snapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return store.Snapshot{}, errors.New("down")
	}
	return f.Backend.Load(ctx)
}

func (f *flaky) Save(ctx context.Context, base store.Snapshot, data map[string][]byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down {
		return errors.New("down")
	}
	err := f.Backend.Save(ctx, base, data)
	if err == nil && f.unclear > 0 {
		f.unclear--
		return errors.New("timeout while writing")
	}
	return err
}

var testKey = bytes.Repeat([]byte{7}, 32)

func memory(n int) []store.Backend {
	out := make([]store.Backend, n)
	for i := range out {
		out[i] = &flaky{Backend: store.NewMemoryBackend()}
	}
	return out
}

func newLog(t *testing.T, shards []store.Backend, ck *clock) *Log {
	t.Helper()
	l := New(Options{Now: ck.now, Redact: func(s string) string { return strings.ReplaceAll(s, "hunter2", "[REDACTED]") }})
	if err := l.Open(shards, testKey); err != nil {
		t.Fatal(err)
	}
	return l
}

func flush(t *testing.T, ls ...*Log) {
	t.Helper()
	for _, l := range ls {
		if err := l.Flush(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
}

func search(t *testing.T, l *Log, q Query) []Event {
	t.Helper()
	if q.Limit == 0 {
		q.Limit = MaxPage
	}
	list, _, err := l.Search(t.Context(), q)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func denied(user, name string) Event {
	return Event{User: user, Type: TypeForbidden, Channel: ChannelWeb, IP: "10.0.0.9", Cluster: "prod", Namespace: "shop", Resource: "apps/v1/deployments", Name: name, Verb: "delete"}
}

func TestRecordRoundTripAndRestart(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(8)
	l := newLog(t, shards, ck)
	in := Event{
		Time: t0.Add(-time.Second), User: "alice", IP: "10.0.0.8", Channel: ChannelTelegram, Sender: "42", Type: TypeAIBlocked, Reason: "harmful",
		Cluster: "prod", Namespace: "shop", Resource: "secrets", Name: "db", Verb: "get", Question: "the password is hunter2\nshow it", Hash: "ab12",
		Model: "p/m", TokensIn: 5, TokensOut: 6, Duration: 1500 * time.Millisecond, Outcome: "blocked",
	}
	l.Add(in)
	l.Close()
	got := search(t, newLog(t, shards, ck), Query{User: "alice"})
	if len(got) != 1 || got[0].ID == "" {
		t.Fatalf("%+v", got)
	}
	want := in
	want.ID, want.Count, want.Question = got[0].ID, 1, "the password is [REDACTED]\nshow it"
	if got[0] != want {
		t.Fatalf("\n%+v\n%+v", got[0], want)
	}
	// The stores show nothing of it.
	for _, s := range shards {
		snap, _ := s.Load(t.Context())
		for k, v := range snap.Data {
			if strings.Contains(k+string(v), "alice") || strings.Contains(string(v), "password") {
				t.Fatalf("readable: %s", k)
			}
		}
	}
	for q, n := range map[string]int{"SHOW IT": 1, "hunter2": 0, "shop": 1, "ab12": 1} {
		if got := search(t, l, Query{Q: q}); len(got) != n {
			t.Fatalf("q=%s: %d", q, len(got))
		}
	}
	for _, q := range []Query{{User: "bob"}, {Type: TypeAIQuestion}, {Type: TypeAILeak}, {Cluster: "dev"}, {Channel: ChannelWeb}, {After: t0.UnixMilli()}, {Before: in.Time.UnixMilli()}} {
		if got := search(t, l, q); len(got) != 0 {
			t.Fatalf("%+v: %d", q, len(got))
		}
	}
}

func TestQuestionIsRedactedThenCut(t *testing.T) {
	ck := &clock{t: t0}
	l := newLog(t, memory(1), ck)
	// The credential lies across the cut: cut first, it would not be known.
	l.Add(Event{User: "a", Type: TypeAIQuestion, Question: strings.Repeat("é", MaxQuestion-3) + "hunter2 end"})
	l.Add(Event{User: "a", Type: TypeAIQuestion, Question: strings.Repeat("word ", maxRaw)})
	for _, e := range search(t, l, Query{}) {
		if n := len([]rune(e.Question)); n != MaxQuestion || strings.Contains(e.Question, "hun") {
			t.Fatalf("%d runes: ...%s", n, e.Question[len(e.Question)-20:])
		}
	}
	// Without a redactor no text is kept.
	bare := New(Options{Now: ck.now})
	if err := bare.Open(memory(1), testKey); err != nil {
		t.Fatal(err)
	}
	bare.Add(Event{User: "a", Type: TypeAIBlocked, Question: "secret"})
	if got := search(t, bare, Query{}); len(got) != 1 || got[0].Question != "" {
		t.Fatalf("%+v", got)
	}
}

func TestIdenticalRefusalsAreOneRecord(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(2)
	a, b := newLog(t, shards, ck), newLog(t, shards, ck)
	for range 3 {
		a.Add(denied("bob", "api"))
		b.Add(denied("bob", "api"))
		ck.add(10 * time.Second)
		flush(t, a, b)
	}
	a.Add(denied("bob", "web"))
	got := search(t, a, Query{})
	if len(got) != 2 || got[1].Count != 6 || !got[1].Time.Equal(t0) || got[0].Name != "web" {
		t.Fatalf("%+v", got)
	}
	ck.add(time.Minute)
	a.Add(denied("bob", "api"))
	if got := search(t, a, Query{}); len(got) != 3 {
		t.Fatalf("a minute later it is a record of its own: %+v", got)
	}
	// Ordinary questions are never merged.
	for range 2 {
		a.Add(Event{User: "bob", Type: TypeAIQuestion, Question: "why?"})
	}
	if got := search(t, a, Query{Type: TypeAIQuestion}); len(got) != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestUnclearWriteAndStoreAway(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(1)
	f := shards[0].(*flaky)
	l, other := newLog(t, shards, ck), newLog(t, shards, ck)
	l.Add(denied("bob", "api"))
	l.Add(Event{User: "bob", Type: TypeAIQuestion, Question: "one"})
	f.unclear = 1
	if l.Flush(t.Context()) == nil {
		t.Fatal("no error")
	}
	other.Add(denied("bob", "api"))
	f.down = true
	if l.Flush(t.Context()) == nil || other.Flush(t.Context()) == nil {
		t.Fatal("no error")
	}
	if _, _, err := l.Search(t.Context(), Query{}); err == nil {
		t.Fatal("no error")
	}
	if l.DeleteUser(t.Context(), "bob") == nil {
		t.Fatal("no error")
	}
	l.Add(Event{User: "bob", Type: TypeAIQuestion, Question: "two"})
	f.down = false
	flush(t, l, other, l, other)
	got := search(t, other, Query{})
	n := map[string]int{}
	for _, e := range got {
		n[e.Question] += e.Count
	}
	// DeleteUser failed on the store but the caller was told; what it dropped
	// from memory was asked to go. The record written before stays.
	if n[""] != 2 || n["one"] != 1 || n["two"] != 1 {
		t.Fatalf("%+v", got)
	}
}

func TestConcurrentReplicasLoseNothing(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(2)
	var wg sync.WaitGroup
	for r := range 4 {
		l := newLog(t, shards, ck)
		wg.Go(func() {
			for i := range 40 {
				l.Add(denied(fmt.Sprintf("u%d", i%4), fmt.Sprintf("r%d-%d", r, i)))
				if i%10 == 9 {
					if err := l.Flush(context.Background()); err != nil {
						t.Log(err) // a lost race is tried again
					}
				}
			}
			for range 5 {
				if l.Flush(context.Background()) == nil {
					return
				}
			}
			t.Error("not written")
		})
	}
	wg.Wait()
	if got := search(t, newLog(t, shards, ck), Query{}); len(got) != 160 {
		t.Fatalf("%d records", len(got))
	}
}

func noise(r *rand.Rand, n int) string {
	b := make([]byte, n)
	for i := range b {
		b[i] = byte('!' + r.IntN(90))
	}
	return string(b)
}

func TestFloodOfOneUserLeavesTheOthers(t *testing.T) {
	t.Parallel()
	ck, shards := &clock{t: t0}, memory(1)
	l := newLog(t, shards, ck)
	r := rand.New(rand.NewPCG(1, 1))
	for i := range 20 {
		for u := range 5 {
			l.Add(denied(fmt.Sprintf("user%d", u), fmt.Sprintf("n%d", i)))
			l.Add(Event{User: fmt.Sprintf("user%d", u), Type: TypeAIQuestion, Question: fmt.Sprintf("question %d", i)})
		}
	}
	for range 4 {
		for range 300 {
			l.Add(Event{User: "mallory", Type: TypeAIBlocked, Reason: "harmful", Question: noise(r, 1500)})
			l.Add(Event{User: "mallory", Type: TypeAIQuestion, Question: noise(r, 1500)})
		}
		flush(t, l)
		ck.add(time.Minute)
	}
	for u := range 5 {
		name := fmt.Sprintf("user%d", u)
		if got := search(t, l, Query{User: name}); len(got) != 40 {
			t.Fatalf("%s has %d records left", name, len(got))
		}
	}
	if got := search(t, l, Query{User: "mallory", Type: TypeAIBlocked}); len(got) < 20 {
		t.Fatalf("mallory: %d", len(got))
	}
	size(t, shards[0])
}

func size(t *testing.T, b store.Backend) (n int) {
	t.Helper()
	snap, err := b.Load(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range snap.Data {
		n += len(v)
	}
	if n > maxStored {
		t.Fatalf("a shard of %d bytes", n)
	}
	return n
}

func TestQuestionsNeverPushOutRefusals(t *testing.T) {
	t.Parallel()
	ck, shards := &clock{t: t0}, memory(1)
	l := newLog(t, shards, ck)
	r := rand.New(rand.NewPCG(1, 1))
	for i := range 100 {
		l.Add(denied("quiet", fmt.Sprintf("n%d", i)))
	}
	for u := range 8 {
		for range 130 { // more than a value holds
			l.Add(Event{User: fmt.Sprintf("user%d", u), Type: TypeAIQuestion, Question: noise(r, 1500)})
		}
		flush(t, l)
	}
	if got := search(t, l, Query{User: "quiet"}); len(got) != 100 {
		t.Fatalf("%d refusals left", len(got))
	}
	if n := size(t, shards[0]); n < maxStored/2 {
		t.Fatalf("only %d bytes used", n)
	}
	// Refusals beyond a shard take the place of the questions, then of the
	// refusals of those who have the most.
	for u := range 8 {
		for range 130 { // more than a value holds
			l.Add(Event{User: fmt.Sprintf("user%d", u), Type: TypeAIBlocked, Question: noise(r, 1500)})
		}
		flush(t, l)
	}
	size(t, shards[0])
	if got := search(t, l, Query{User: "quiet"}); len(got) != 100 {
		t.Fatalf("%d refusals left", len(got))
	}
	if got := search(t, l, Query{Type: TypeAIQuestion}); len(got) != 0 {
		t.Fatalf("%d questions left", len(got))
	}
}

func TestQuotaPerUserAndRetention(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(1)
	l := newLog(t, shards, ck)
	for i := range maxRefusals + 200 {
		l.Add(denied("bob", fmt.Sprintf("n%d", i)))
		if i%150 == 149 {
			flush(t, l)
		}
		ck.add(time.Second)
	}
	flush(t, l)
	count := func(user string) (n int) {
		q := Query{User: user, Limit: MaxPage}
		for {
			list, more, err := l.Search(t.Context(), q)
			if err != nil {
				t.Fatal(err)
			}
			n += len(list)
			if !more {
				return n
			}
			q.Before = list[len(list)-1].Time.UnixMilli()
		}
	}
	if n := count("bob"); n != maxRefusals {
		t.Fatalf("%d records", n)
	}
	// Another user's write drops what expired of bob, whom nobody touches.
	ck.add(Retention)
	if n := count("bob"); n != 0 {
		t.Fatalf("%d records after the retention", n)
	}
	l.Add(denied("ann", "x"))
	flush(t, l)
	snap, _ := shards[0].Load(t.Context())
	if len(snap.Data) != 2 {
		t.Fatalf("%d values stored, want ann's and meta", len(snap.Data))
	}
}

func TestQueueIsBounded(t *testing.T) {
	var out bytes.Buffer
	ck := &clock{t: t0}
	l := New(Options{Now: ck.now, Redact: strings.Clone, Logger: slog.New(slog.NewTextHandler(&out, nil))})
	for i := range 3 * maxQueueUser {
		l.Add(denied("mallory", fmt.Sprint(i)))
	}
	l.Add(denied("ann", "x"))
	for u := range 2 * maxQueue / maxQueueUser {
		for i := range maxQueueUser {
			l.Add(denied(fmt.Sprint("u", u), fmt.Sprint(i)))
		}
	}
	if len(l.queue) != maxQueue || l.perUser[quota{"mallory", refusalsPart}] != maxQueueUser || l.perUser[quota{"ann", refusalsPart}] != 1 {
		t.Fatalf("%d queued, %d of mallory", len(l.queue), l.perUser[quota{"mallory", refusalsPart}])
	}
	if err := l.Open(memory(8), testKey); err != nil {
		t.Fatal(err)
	}
	flush(t, l)
	if got := search(t, l, Query{User: "ann"}); len(got) != 1 {
		t.Fatal("ann's record was lost")
	}
	if !strings.Contains(out.String(), "some were not recorded") {
		t.Fatal("not said")
	}
	big := strings.Repeat("x ", maxRaw/2)
	for u := range 300 {
		l.Add(Event{User: fmt.Sprint("b", u), Type: TypeAIQuestion, Question: big})
	}
	if l.bytes > maxQueueBytes {
		t.Fatalf("%d bytes", l.bytes)
	}
}

func TestMovedRecordDoesNotOpen(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(2)
	l := newLog(t, shards, ck)
	d := l.docs
	// Two users of one shard, and one of the other.
	byShard := map[int][]string{}
	for i := range 20 {
		u := fmt.Sprint("user", i)
		byShard[d.shard(u)] = append(byShard[d.shard(u)], u)
	}
	ann, bob, eve := byShard[0][0], byShard[0][1], byShard[1][0]
	for _, u := range []string{ann, bob, eve} {
		l.Add(denied(u, "x"))
		l.Add(Event{User: u, Type: TypeAIQuestion, Question: "of " + u})
	}
	flush(t, l)
	s0, _ := shards[0].Load(t.Context())
	s1, _ := shards[1].Load(t.Context())
	from := func(data map[string][]byte, u, part string) []byte { return data[d.key(u)+part] }
	try := func(what string, shard int, name string, raw []byte) {
		t.Helper()
		if err := d.open(shard, name, raw, &value{}); !errors.Is(err, store.ErrDecrypt) {
			t.Errorf("%s: %v", what, err)
		}
	}
	try("another user", 0, d.key(bob)+refusalsPart, from(s0.Data, ann, refusalsPart))
	try("questions as refusals", 0, d.key(ann)+refusalsPart, from(s0.Data, ann, questionPart))
	try("another shard", 1, d.key(ann)+refusalsPart, from(s0.Data, ann, refusalsPart))
	flipped := bytes.Clone(from(s0.Data, ann, refusalsPart))
	flipped[len(flipped)-1] ^= 1
	try("changed", 0, d.key(ann)+refusalsPart, flipped)
	// In the store: what was moved is left out, and the rest still reads.
	moved := maps.Clone(s0.Data)
	moved[d.key(bob)+refusalsPart] = from(s0.Data, ann, refusalsPart)
	if err := shards[0].Save(t.Context(), s0, moved); err != nil {
		t.Fatal(err)
	}
	if got := search(t, l, Query{User: bob}); len(got) != 1 || got[0].Type != TypeAIQuestion {
		t.Fatalf("%+v", got)
	}
	if err := CheckShard(0, moved, testKey); err == nil {
		t.Fatal("CheckShard")
	}
	if err := errors.Join(CheckShard(0, s0.Data, testKey), CheckShard(1, s1.Data, testKey)); err != nil {
		t.Fatal(err)
	}
	if CheckShard(0, s0.Data, bytes.Repeat([]byte{8}, 32)) == nil {
		t.Fatal("opened with another key")
	}
	// Written again, the damaged value starts anew.
	l.Add(denied(bob, "y"))
	if got := search(t, l, Query{User: bob, Type: TypeForbidden}); len(got) != 1 || got[0].Name != "y" {
		t.Fatalf("%+v", got)
	}
}

func TestOtherKeysAndNewerFormat(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(1)
	l := newLog(t, shards, ck)
	l.Add(denied("ann", "x"))
	flush(t, l)
	// Keys replaced by a restore: the old records are gone, new ones are kept.
	l2 := New(Options{Now: ck.now})
	if err := l2.Open(shards, bytes.Repeat([]byte{9}, 32)); err != nil {
		t.Fatal(err)
	}
	if got := search(t, l2, Query{}); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	l2.Add(denied("bob", "y"))
	if got := search(t, l2, Query{}); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	// A newer format is left alone.
	snap, _ := shards[0].Load(t.Context())
	raw, _ := l2.docs.seal(0, metaKey, meta{Version: Schema + 1})
	if err := shards[0].Save(t.Context(), snap, map[string][]byte{metaKey: raw}); err != nil {
		t.Fatal(err)
	}
	l2.Add(denied("bob", "z"))
	if err := l2.Flush(t.Context()); !errors.Is(err, errNewer) {
		t.Fatal(err)
	}
	if err := CheckShard(0, map[string][]byte{metaKey: raw}, bytes.Repeat([]byte{9}, 32)); !errors.Is(err, store.ErrNewerSchema) {
		t.Fatal(err)
	}
}

func TestPagingWithinOneMillisecond(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(8)
	l := newLog(t, shards, ck)
	r := rand.New(rand.NewPCG(3, 3))
	want := map[string]bool{}
	for i := range 150 {
		e := denied(fmt.Sprint("u", i%9), fmt.Sprint("n", i))
		e.Time = t0.Add(-time.Duration(r.IntN(40)) * time.Millisecond)
		if i >= 120 {
			e.Time = t0.Add(-time.Second) // thirty at once
		}
		l.Add(e)
		want[e.Name] = true
	}
	flush(t, l)
	for _, limit := range []int{1, 7, 10, 50, 149, 150, 200} {
		seen, q, last := map[string]bool{}, Query{Limit: limit}, int64(1<<62)
		for {
			list, more, err := l.Search(t.Context(), q)
			if err != nil || len(list) == 0 {
				t.Fatal(limit, len(list), err)
			}
			for _, e := range list {
				if seen[e.Name] || e.Time.UnixMilli() > last {
					t.Fatalf("limit %d: %s twice or out of order", limit, e.Name)
				}
				seen[e.Name], last = true, e.Time.UnixMilli()
			}
			if !more {
				break
			}
			q.Before = last
		}
		if !maps.Equal(seen, want) {
			t.Fatalf("limit %d: %d of %d records", limit, len(seen), len(want))
		}
	}
}

func TestDeleteUser(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(1)
	l := newLog(t, shards, ck)
	add := func() {
		l.Add(denied("ann", "x"))
		l.Add(denied("bob", "x"))
		l.Add(Event{User: "ann", Type: TypeAIQuestion, Question: "?"})
	}
	add()
	flush(t, l)
	ck.add(2 * time.Minute)
	add() // still queued
	if err := l.DeleteUser(t.Context(), "ann"); err != nil {
		t.Fatal(err)
	}
	if err := l.DeleteUser(t.Context(), "nobody"); err != nil {
		t.Fatal(err)
	}
	l.Add(denied("bob", "x")) // still merged with the queued one
	got := search(t, l, Query{})
	if len(got) != 2 || got[0].User != "bob" || got[1].User != "bob" || got[0].Count != 2 {
		t.Fatalf("%+v", got)
	}
}

func TestWithoutAStore(t *testing.T) {
	var none *Log
	none.Add(Event{})
	none.Start()
	none.Close()
	none.Disable()
	if err := errors.Join(none.Open(nil, nil), none.Flush(t.Context())); err != nil || none.Available() {
		t.Fatal(err)
	}
	var sink Sink = none
	sink.Add(Event{Type: TypeForbidden})

	l := New(Options{})
	l.Add(denied("", "x"))
	if len(l.queue) != 1 || l.queue[0].User != UnknownUser {
		t.Fatal("the queue takes events before the store is open")
	}
	if err := l.Open(nil, testKey); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	l.Add(denied("ann", "x"))
	l.Start()
	l.Close()
	if len(l.queue) != 0 || l.Available() {
		t.Fatal("kept without a store")
	}
	if _, _, err := l.Search(t.Context(), Query{}); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
	if err := l.DeleteUser(t.Context(), "ann"); !errors.Is(err, ErrUnavailable) {
		t.Fatal(err)
	}
}

func TestStartAndClose(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(1)
	l := newLog(t, shards, ck)
	l.Start()
	l.Start()
	l.Add(Event{User: "a\x00b\nc" + strings.Repeat("x", 500), Type: TypeForbidden, Time: t0.Add(time.Hour)})
	l.Close()
	l.Close()
	got := search(t, newLog(t, shards, ck), Query{})
	if len(got) != 1 || !strings.HasPrefix(got[0].User, "abcx") || len(got[0].User) != maxField || !got[0].Time.Equal(t0) {
		t.Fatalf("%+v", got)
	}
}

// WP0 of the plan: how many records a shard holds, and what a write costs. The
// numbers are in section 3 of the plan.
func TestEventLogMeasured(t *testing.T) {
	words := strings.Fields("why is the pod of my deployment in namespace shop not ready show me the logs and events for service payment restart scale delete secret token cluster admin node memory cpu limit ingress returns 502 after rollout image tag wrong please check")
	r := rand.New(rand.NewPCG(5, 5))
	question := func(n int) string {
		var b strings.Builder
		for b.Len() < n {
			b.WriteString(words[r.IntN(len(words))])
			b.WriteByte(' ')
		}
		return b.String()
	}
	ck, shards := &clock{t: t0.Add(-Retention + time.Hour)}, memory(1)
	l := newLog(t, shards, ck)
	const users = 25 // 200 users over 8 shards
	added, rounds := 0, 16
	if raceEnabled {
		rounds = 4 // the size is measured without the race detector
	}
	for range rounds {
		for u := range users {
			for i := range 20 {
				l.Add(denied(fmt.Sprintf("firstname.lastname%02d", u), fmt.Sprintf("deploy-%s-%d", words[r.IntN(len(words))], i)))
				l.Add(Event{User: fmt.Sprintf("firstname.lastname%02d", u), Channel: ChannelWeb, IP: "10.0.0.9", Type: TypeAIQuestion, Question: question(120), Hash: newID()[:12],
					Model: "provider/model-name", TokensIn: int64(r.IntN(9e4)), TokensOut: int64(r.IntN(3e3)), Duration: time.Duration(r.IntN(6e4)) * time.Millisecond, Outcome: "done"})
				added += 2
				ck.add(4 * time.Second)
			}
		}
		flush(t, l)
	}
	full := size(t, shards[0])
	kept := map[bool]int{}
	snap, _ := shards[0].Load(t.Context())
	for name, raw := range snap.Data {
		v := &value{}
		if name != metaKey {
			if err := l.docs.open(0, name, raw, v); err != nil {
				t.Fatal(err)
			}
			kept[strings.HasSuffix(name, questionPart)] += len(v.Records)
		}
	}
	l.Add(denied("firstname.lastname03", "one-more"))
	start := time.Now()
	flush(t, l)
	one := time.Since(start)
	start = time.Now()
	n := len(search(t, l, Query{Q: "one-more"}))
	t.Logf("%d records added; a shard of %d KiB keeps %d refusals and %d questions of %d users; a write takes %v, a text search of the shard %v (%d found)",
		added, full>>10, kept[false], kept[true], users, one.Round(time.Millisecond), time.Since(start).Round(time.Millisecond), n)
	if kept[false] != added/2 {
		t.Fatalf("refusals lost: %d of %d", kept[false], added/2)
	}
}

func TestQueryRefusals(t *testing.T) {
	q := Query{Type: TypeRefusals}
	if !q.Match(&Event{Time: t0, Type: TypeForbidden}) || q.Match(&Event{Time: t0, Type: TypeAIQuestion}) {
		t.Fatal("refusals are every type but the ordinary questions")
	}
}

// Neither the user nor somebody who signs in under the name pushes a question
// the assistant refused out of the log, or keeps it from getting there.
func TestFloodKeepsRefusedQuestions(t *testing.T) {
	ck := &clock{t: t0}
	l := newLog(t, memory(1), ck)
	ask := func(q string) { l.Add(Event{User: "ann", Type: TypeAIBlocked, Reason: "harmful", Question: q}) }
	ask("first")
	for i := range maxRefusals + 100 {
		l.Add(denied("ann", fmt.Sprint("x", i)))
		l.Add(Event{User: "ann", Type: TypeLockout, IP: fmt.Sprint("ip", i)})
		l.Add(Event{User: "ann", Type: TypeAIBlocked, Reason: reasonCooldown, Question: fmt.Sprint("again ", i)})
		if i%(maxQueueUser/2) == 0 {
			flush(t, l)
		}
	}
	// The queue of the user is full, then the queue of all.
	for i := range 2 * maxQueueUser {
		l.Add(denied("ann", fmt.Sprint("y", i)))
	}
	ask("second")
	for u := range maxQueue / maxQueueUser {
		for i := range maxQueueUser {
			l.Add(denied(fmt.Sprint("u", u), fmt.Sprint(i)))
		}
	}
	if len(l.queue) != maxQueue {
		t.Fatalf("%d queued", len(l.queue))
	}
	ask("third")
	if len(l.queue) != maxQueue {
		t.Fatalf("%d queued after the third", len(l.queue))
	}
	flush(t, l)
	var got []string
	for _, e := range search(t, l, Query{User: "ann", Type: TypeAIBlocked, Limit: MaxPage}) {
		if e.Reason != reasonCooldown {
			got = append(got, e.Question)
		}
	}
	slices.Sort(got)
	if !slices.Equal(got, []string{"first", "second", "third"}) {
		t.Fatalf("%q", got)
	}
}

type brokenStore struct {
	store.Backend
	broken bool
}

func (b *brokenStore) Save(ctx context.Context, s store.Snapshot, d map[string][]byte) error {
	if b.broken {
		return errors.New("no")
	}
	return b.Backend.Save(ctx, s, d)
}

func TestOneShardThatFails(t *testing.T) {
	ck, shards := &clock{t: t0}, memory(2)
	bad := &brokenStore{shards[0], true}
	shards[0] = bad
	l := newLog(t, shards, ck)
	in := [2]string{}
	for i := 0; in[0] == "" || in[1] == ""; i++ {
		u := fmt.Sprint("u", i)
		in[l.docs.shard(u)] = u
	}
	for round := range 3 {
		for i := range maxQueueUser {
			l.Add(denied(in[0], fmt.Sprint(round, "-", i)))
		}
		l.Add(denied(in[1], fmt.Sprint(round)))
		if l.Flush(t.Context()) == nil || !l.Behind() {
			t.Fatal("the failure is not said")
		}
		if n := len(search(t, l, Query{User: in[1]})); n != round+1 {
			t.Fatalf("round %d: %d records of the other shard", round, n)
		}
	}
	bad.broken = false
	flush(t, l)
	if n := len(search(t, l, Query{User: in[0], Limit: MaxPage})); n != 3*maxQueueUser || // one millisecond
		l.Behind() {
		t.Fatalf("%d records after the repair", n)
	}
}
