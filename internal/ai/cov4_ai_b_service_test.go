package ai

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// c4aibLog collects log lines.
type c4aibLog struct {
	mu sync.Mutex
	b  strings.Builder
}

func (l *c4aibLog) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *c4aibLog) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func c4aibLogger(l *c4aibLog) *slog.Logger { return slog.New(slog.NewTextHandler(l, nil)) }

// c4aibPanicAudit is an audit sink that panics.
type c4aibPanicAudit struct{}

func (c4aibPanicAudit) Record(audit.Event) { panic("audit down") }

// c4aibFailableReplicas are two replicas over one store whose reads fail on
// demand.
func c4aibFailableReplicas(t *testing.T, lg *c4aibLog) (a, b *env, loads []*c4aibLoadFails) {
	t.Helper()
	shards := make([]store.Backend, store.ConvShards)
	loads = make([]*c4aibLoadFails, store.ConvShards)
	for i := range shards {
		loads[i] = &c4aibLoadFails{Backend: store.NewMemoryBackend()}
		shards[i] = loads[i]
	}
	mod := func(_ *Config, o *Options) {
		if lg != nil {
			o.Logger = c4aibLogger(lg)
		}
	}
	key := convKey()
	a, b = newEnv(t, mod), newEnv(t, mod)
	b.clk = a.clk
	b.svc.now = a.clk.Now
	a.svc.SetConversations(newTestConvStore(t, shards, key, a.clk.Now))
	b.svc.SetConversations(newTestConvStore(t, shards, key, a.clk.Now))
	return a, b, loads
}

func c4aibFailLoads(loads []*c4aibLoadFails, fail bool) {
	for _, l := range loads {
		l.fail.Store(fail)
	}
}

func TestC4AIB_FlushUsageReportsAFailedWrite(t *testing.T) {
	back := &c4aibLoadFails{Backend: store.NewMemoryBackend()}
	lg := &c4aibLog{}
	e := newEnv(t, func(_ *Config, o *Options) {
		o.Usage, o.UsageKind, o.Logger = back, UsageFile, c4aibLogger(lg)
	})
	back.fail.Store(true)
	e.script(stepText("hi"))
	e.ask(idAlice, "", "q")
	e.svc.FlushUsage()
	if !strings.Contains(lg.String(), "cannot write the usage counters") {
		t.Errorf("log: %s", lg.String())
	}
}

func TestC4AIB_SleepCtx(t *testing.T) {
	if err := sleepCtx(context.Background(), 0); err != nil {
		t.Errorf("a timer that fires: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := sleepCtx(ctx, time.Hour); !errors.Is(err, context.Canceled) {
		t.Errorf("a cancelled wait: %v", err)
	}
}

func TestC4AIB_ProviderBuilding(t *testing.T) {
	e := newEnv(t)
	st := e.svc.state()
	pc := &st.cfg.Providers[0]
	e.svc.opt.NewProvider = func(*ProviderConfig) (Provider, error) { return nil, errors.New("no adapter") }
	if _, err := e.svc.provider(st, pc, "alice", "k", KeyShared); err == nil || err.Error() != "no adapter" {
		t.Errorf("provider: %v", err)
	}
	e.svc.opt.NewProvider = func(*ProviderConfig) (Provider, error) { return nil, nil }
	if _, err := e.svc.build(pc, "k"); err == nil || err.Error() != "ai: no provider" {
		t.Errorf("nil provider: %v", err)
	}
	// Without a test hook the adapter of the provider's type is built.
	e.svc.opt.NewProvider = nil
	e.svc.opt.HTTPClient = &http.Client{Transport: c4aibRT(func(*http.Request) (*http.Response, error) { return nil, errors.New("no network") })}
	for _, typ := range []string{"anthropic", "openai", TypeOpenAICompatible} {
		if p, err := e.svc.build(&ProviderConfig{ID: "x", Type: typ, BaseURL: "https://llm.example/v1"}, "k"); err != nil || p == nil {
			t.Errorf("%s: %v", typ, err)
		}
	}
	if _, err := e.svc.build(&ProviderConfig{ID: "x", Type: "nope"}, "k"); err == nil || !strings.Contains(err.Error(), "unknown type") {
		t.Errorf("unknown type: %v", err)
	}
}

func TestC4AIB_ConfiguredNeedsAModel(t *testing.T) {
	if !newEnv(t).svc.Configured() {
		t.Error("a provider with models is configured")
	}
	rd := func(kube.Identity) (Reader, error) { return &fakeReader{}, nil }
	for name, cfg := range map[string]*Config{
		"nothing":        EmptyConfig(),
		"no model":       {Providers: []ProviderConfig{{ID: "p", Type: "openai"}}},
		"a second model": {Providers: []ProviderConfig{{ID: "p", Type: "openai"}, {ID: "q", Type: "openai", Models: []ModelConfig{{ID: "m"}}}}},
	} {
		svc, err := NewService(Options{Config: cfg, Reader: rd})
		if err != nil {
			t.Fatal(err)
		}
		if got, want := svc.Configured(), name == "a second model"; got != want {
			t.Errorf("%s: %v", name, got)
		}
		svc.Close()
	}
}

func TestC4AIB_DropUnsavedCountsWhatWasNotSaved(t *testing.T) {
	a, _, fs := flakyReplicas(t)
	a.script(stepText("x"))
	conv := convOf(a.askUnsaved(fs, "q"))
	if n := a.svc.DropUnsaved(); n != 1 {
		t.Errorf("dropped %d", n)
	}
	if a.cached(conv) != nil {
		t.Error("the conversation is still held")
	}
}

func TestC4AIB_DropUnsavedCancelsARunningTurn(t *testing.T) {
	e := newEnv(t)
	started := make(chan struct{})
	e.script(func(ctx context.Context, _ Request, _ func(string)) (*Response, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	done := make(chan []Event, 1)
	go func() {
		var evs []Event
		e.svc.Turn(context.Background(), idAlice, testIP, []byte(`{"model":"fake/m1","kind":"ask","text":"q"}`), func(ev Event) bool { evs = append(evs, ev); return true })
		done <- evs
	}()
	<-started
	if n := e.svc.DropUnsaved(); n != 1 {
		t.Errorf("dropped %d", n)
	}
	evs := <-done
	if d := last(evs); d.Ev != EvDone || d.End != EndStopped {
		t.Errorf("events: %s", shape(evs))
	}
}

func TestC4AIB_CloseSavesTheUnsavedConversation(t *testing.T) {
	a, b, fs := flakyReplicas(t)
	a.script(stepText("x"))
	conv := convOf(a.askUnsaved(fs, "q"))
	a.svc.Close()
	if _, ok := b.svc.Conversation(idAlice, conv); !ok {
		t.Error("the conversation was not saved by Close")
	}
}

func TestC4AIB_StoreReadFailuresAreLoggedNotFatal(t *testing.T) {
	lg := &c4aibLog{}
	a, b, loads := c4aibFailableReplicas(t, lg)
	a.script(stepText("x"))
	conv := convOf(a.ask(idAlice, "", "q"))
	a.flush()
	// b reads it once, then the store goes away.
	if _, ok := b.svc.Conversation(idAlice, conv); !ok {
		t.Fatal("b cannot read the conversation")
	}
	c4aibFailLoads(loads, true)
	if got := a.svc.Conversations(idAlice); len(got) != 1 || got[0].ID != conv {
		t.Errorf("the local copy is still listed: %+v", got)
	}
	if _, ok := b.svc.Conversation(idAlice, conv); !ok {
		t.Error("the copy b holds is still served")
	}
	// A message continuing it cannot be accepted: the stored state is unknown.
	b.script(stepText("never"))
	wantShape(t, b.ask(idAlice, conv, "more"), "done:error/busy")
	// Deleting still drops the local copy.
	if !b.svc.Delete(idAlice, conv) {
		t.Error("the held copy was not deleted")
	}
	for _, want := range []string{"the stored conversations cannot be listed", "a stored conversation cannot be read", "a stored conversation could not be deleted"} {
		if !strings.Contains(lg.String(), want) {
			t.Errorf("log lacks %q", want)
		}
	}
}

func TestC4AIB_ConversationDeletedElsewhereIsNotListed(t *testing.T) {
	a, b, _ := replicas(t)
	a.script(stepText("x"))
	conv := convOf(a.ask(idAlice, "", "q"))
	a.flush()
	if !b.svc.Delete(idAlice, conv) {
		t.Fatal("not deleted")
	}
	if got := a.svc.Conversations(idAlice); len(got) != 0 {
		t.Errorf("a conversation deleted on another replica is listed: %+v", got)
	}
}

func TestC4AIB_ConversationsOfTheSameInstantAreOrderedByID(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("x"), stepText("y"))
	e.prov.fallback = stepText("z")
	c1 := convOf(e.ask(idAlice, "", "one"))
	c2 := convOf(e.ask(idAlice, "", "two"))
	got := e.svc.Conversations(idAlice)
	if len(got) != 2 {
		t.Fatalf("%+v", got)
	}
	want := []string{c1, c2}
	if c2 < c1 {
		want = []string{c2, c1}
	}
	if got[0].ID != want[0] || got[1].ID != want[1] {
		t.Errorf("order %s %s, want %v", got[0].ID, got[1].ID, want)
	}
}

func TestC4AIB_DropUserKeepsUnsavedConversations(t *testing.T) {
	a, _, fs := flakyReplicas(t)
	a.script(stepText("x"))
	conv := convOf(a.askUnsaved(fs, "q"))
	a.svc.DropUser("alice")
	if a.cached(conv) == nil {
		t.Error("a conversation with unsaved changes was dropped at logout")
	}
}

func TestC4AIB_EmitterAfterTheEnd(t *testing.T) {
	n := 0
	em := &emitter{emit: func(Event) bool { n++; return true }}
	em.done(Event{Ev: EvDone})
	if em.send(Event{Ev: EvText}) || n != 1 {
		t.Errorf("an event after done was delivered (%d)", n)
	}
}

func TestC4AIB_TurnWithoutASink(t *testing.T) {
	e := newEnv(t)
	// The closing event of a refusal goes nowhere, without a panic.
	e.svc.Turn(context.Background(), idAlice, testIP, []byte(`not json`), nil)
	e.script(stepText("x"))
	e.svc.Turn(context.Background(), idAlice, testIP, []byte(`{"model":"fake/m1","kind":"ask","text":"q"}`), nil)
	if got := e.svc.Conversations(idAlice); len(got) != 1 {
		t.Errorf("the turn did not run: %+v", got)
	}
}

func TestC4AIB_AbortSurvivesAPanicInFinish(t *testing.T) {
	e := newEnv(t, func(_ *Config, o *Options) { o.Audit = c4aibPanicAudit{} })
	e.script(stepText("x"))
	var evs []Event
	e.svc.Turn(context.Background(), idAlice, testIP, []byte(`{"model":"fake/m1","kind":"ask","text":"q"}`), func(ev Event) bool {
		evs = append(evs, ev)
		if ev.Ev == EvConv {
			panic("sink")
		}
		return true
	})
	// The sink panicked, then the audit sink did while finishing: the closing event still comes.
	if d := last(evs); d.Ev != EvDone || d.End != EndError || d.Code != "internal" {
		t.Errorf("events: %s", shape(evs))
	}
}

func c4aibAdmit(e *env, ct ClientTurn) (*rejection, *endInfo) {
	t := &turn{s: e.svc, id: idAlice, key: idAlice.Key(), st: e.svc.state(), cancel: func() {}}
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	rej, pre, _ := t.admitLocked(ct, e.svc.now())
	return rej, pre
}

func TestC4AIB_AdmissionRefusals(t *testing.T) {
	e := newEnv(t)
	if rej, _ := c4aibAdmit(e, ClientTurn{Kind: TurnCompact, Model: modelRef}); rej == nil || rej.code != "bad_request" || rej.note != "A new conversation starts with a question." {
		t.Errorf("a new conversation that is not a question: %+v", rej)
	}

	// Compacting while something waits for the person.
	e.put("apps/v1/deployments", "default", "web", deployment(3))
	_, cid := e.proposal(actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))
	if rej, _ := c4aibAdmit(e, ClientTurn{Conv: cid, Kind: TurnCompact}); rej == nil || rej.code != "bad_request" || !strings.Contains(rej.note, "decide on the proposal first") {
		t.Errorf("compact while pending: %+v", rej)
	}

	// No room for a new conversation when the identity's others are all busy.
	e2 := newEnv(t)
	now := e2.svc.now()
	for i := range maxConvsPerIdentity {
		id := fmt.Sprintf("busy%d", i)
		e2.svc.convs[id] = &conv{id: id, key: idAlice.Key(), user: "alice", running: true, last: now}
	}
	if rej, _ := c4aibAdmit(e2, ClientTurn{Kind: TurnAsk, Model: modelRef, Text: "q"}); rej == nil || rej.code != "busy" {
		t.Errorf("no room: %+v", rej)
	}
}

func TestC4AIB_SizeLimitAnswersWhatWaits(t *testing.T) {
	e := newEnv(t)
	e.put("apps/v1/deployments", "default", "web", deployment(3))
	card, conv := e.proposal(actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))
	e.svc.mu.Lock()
	e.svc.convs[conv].size = maxConvBytes
	e.svc.mu.Unlock()
	evs := e.result(conv, card, OutcomeRejected, "")
	if d := last(evs); d.Ev != EvDone || d.End != EndLimit {
		t.Fatalf("events: %s", shape(evs))
	}
	// The proposal was answered, so the history is valid and nothing waits.
	snap, _ := e.svc.Conversation(idAlice, conv)
	if snap.Waiting != "" {
		t.Errorf("still waiting for %q", snap.Waiting)
	}
}

func TestC4AIB_ConstantEq(t *testing.T) {
	if constantEq("abc", "ab") || !constantEq("abc", "abc") || constantEq("abc", "abd") {
		t.Error("constantEq")
	}
}

func TestC4AIB_ListWhenDiscoveryFails(t *testing.T) {
	f := &fakeReader{lookup: func(context.Context, kube.GVR) (kube.APIResource, bool, error) {
		return kube.APIResource{}, false, errors.New("discovery down")
	}}
	res, ev := run(t, f, false, ToolList, `{"gvr":"v1/pods","namespace":"default"}`)
	if !res.IsError || ev.Note != "unreachable" {
		t.Errorf("%+v %+v", res, ev)
	}
}
