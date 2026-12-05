package ai

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

const c4AIAAsk = `{"model":"fake/m1","kind":"ask","text":"q"}`

// A panic while the closing event is delivered ends the turn once: the second
// finish (from the recover of Turn) does nothing and the slot is free.
func TestC4AIA_FinishRunsOnceWhenTheClosingEventPanics(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("hi"), stepText("again"))
	var evs []Event
	e.svc.Turn(context.Background(), idAlice, testIP, []byte(c4AIAAsk), func(ev Event) bool {
		evs = append(evs, ev)
		if ev.Ev == EvDone {
			panic("the browser connection blew up")
		}
		return true
	})
	if len(evs) == 0 || last(evs).Ev != EvDone {
		t.Fatalf("events: %s", shape(evs))
	}
	if n := len(e.auditOf(audit.AITurn)); n != 1 {
		t.Errorf("%d turn audit lines, want 1", n)
	}
	wantShape(t, e.ask(idAlice, convOf(evs), "next"), "conv text done:answer")
}

func TestC4AIA_TurnStoppedBeforeTheFirstModelCall(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	e := newEnv(t, func(_ *Config, o *Options) {
		rd := o.Reader
		o.Reader = func(id kube.Identity) (Reader, error) {
			cancel() // the person stops the turn while it is being prepared
			return rd(id)
		}
	})
	e.script(stepText("never"))
	evs := e.rawCtx(ctx, idAlice, []byte(c4AIAAsk))
	if d := last(evs); d.End != EndStopped {
		t.Fatalf("done: %s", shape(evs))
	}
	if e.prov.calls() != 0 {
		t.Errorf("%d model calls", e.prov.calls())
	}
}

func TestC4AIA_ProviderThatCannotBeBuiltEndsTheTurn(t *testing.T) {
	e := newEnv(t, func(_ *Config, o *Options) {
		o.NewProvider = func(*ProviderConfig) (Provider, error) { return nil, errors.New("no adapter") }
	})
	evs := e.ask(idAlice, "", "q")
	d := last(evs)
	if d.End != EndError || d.Code != "provider" || d.Note != noteNoProvider {
		t.Fatalf("done: %+v", d)
	}
}

func TestC4AIA_ManualCompactNeedsAReader(t *testing.T) {
	var down atomic.Bool
	e := newEnv(t, func(_ *Config, o *Options) {
		rd := o.Reader
		o.Reader = func(id kube.Identity) (Reader, error) {
			if down.Load() {
				return nil, errors.New("no client")
			}
			return rd(id)
		}
	})
	e.script(stepText("a1"), stepText("a2"))
	c := convOf(e.ask(idAlice, "", "first"))
	e.ask(idAlice, c, "second")
	down.Store(true)
	d := last(e.turn(idAlice, ClientTurn{Conv: c, Kind: TurnCompact}))
	if d.End != EndError || d.Code != "forbidden" {
		t.Fatalf("done: %+v", d)
	}
}

// A compaction whose model call is cut off by the person's stop ends as stopped,
// in the loop and in the manual turn.
func TestC4AIA_StoppedDuringCompaction(t *testing.T) {
	t.Run("manual", func(t *testing.T) {
		e := newEnv(t)
		ctx, cancel := context.WithCancel(context.Background())
		e.script(stepText("a1"), stepText("a2"), func(context.Context, Request, func(string)) (*Response, error) {
			cancel()
			return nil, &ProviderError{Code: "bad_request", Status: 400, Message: "no"}
		})
		c := convOf(e.ask(idAlice, "", "first"))
		e.ask(idAlice, c, "second")
		b, _ := json.Marshal(ClientTurn{Conv: c, Kind: TurnCompact})
		evs := e.rawCtx(ctx, idAlice, b)
		if d := last(evs); d.End != EndStopped {
			t.Fatalf("done: %s", shape(evs))
		}
	})
	t.Run("in a turn", func(t *testing.T) {
		e := newEnv(t, smallCtx)
		ctx, cancel := context.WithCancel(context.Background())
		e.script(stepText("a1"), stepText("a2"), func(context.Context, Request, func(string)) (*Response, error) {
			cancel()
			return nil, &ProviderError{Code: "bad_request", Status: 400, Message: "no"}
		})
		c := convOf(e.ask(idAlice, "", longQ("ALPHA", 3200)))
		e.ask(idAlice, c, longQ("BETA", 3200))
		b, _ := json.Marshal(ClientTurn{Conv: c, Model: modelRef, Kind: TurnAsk, Text: longQ("GAMMA", 3200)})
		evs := e.rawCtx(ctx, idAlice, b)
		if d := last(evs); d.End != EndStopped {
			t.Fatalf("done: %s", shape(evs))
		}
		if e.prov.calls() != 3 {
			t.Errorf("%d model calls: the answer must not be asked after the stop", e.prov.calls())
		}
	})
}

// After one failed compaction the turn does not try again.
func TestC4AIA_FailedCompactionIsNotRetriedInTheSameTurn(t *testing.T) {
	e := newEnv(t, smallCtx)
	podsTable(e)
	bad := stepErr(&ProviderError{Code: "bad_request", Status: 400, Message: "no"})
	e.script(stepText("a1"), stepText("a2"), bad, stepCalls("", mkCall("c1", ToolList, listPods)), stepText("done"))
	c := convOf(e.ask(idAlice, "", longQ("ALPHA", 3200)))
	e.ask(idAlice, c, longQ("BETA", 3200))
	evs := e.ask(idAlice, c, longQ("GAMMA", 3200))
	wantShape(t, evs, "conv tool:list:start tool:list:ok text done:answer")
	if e.prov.calls() != 5 {
		t.Errorf("%d model calls, want 5 (one compaction try)", e.prov.calls())
	}
}

func TestC4AIA_TurnHelpersWithoutAConversation(t *testing.T) {
	e := newEnv(t)
	tn := &turn{s: e.svc}
	if tn.ctxInfoLocked() != nil {
		t.Error("an estimate for a turn without a conversation")
	}
	tn.compactFailed = true
	if tn.wantCompact(Request{System: strings.Repeat("x", 1<<20)}) {
		t.Error("compaction wanted after it failed")
	}
	// A streamed text is only kept when the history ends with the person's message.
	tn.c = &conv{}
	tn.partial.WriteString("seen by the person")
	tn.keepPartial()
	if len(tn.c.history) != 0 || len(tn.c.items) != 0 {
		t.Errorf("kept a partial answer in an empty history: %+v", tn.c)
	}
	tn.c.history = []Message{{Role: RoleUser, Text: "q"}, {Role: RoleAssistant, Text: "a"}}
	tn.partial.WriteString("more")
	tn.keepPartial()
	if len(tn.c.history) != 2 {
		t.Errorf("history after a partial answer: %+v", tn.c.history)
	}
}

func TestC4AIA_ProviderReturningNothingIsAnError(t *testing.T) {
	e := newEnv(t)
	e.script(func(context.Context, Request, func(string)) (*Response, error) { return nil, nil })
	d := last(e.ask(idAlice, "", "q"))
	if d.End != EndError || d.Code != "provider" || d.Note != noteUnexpected {
		t.Fatalf("done: %+v", d)
	}
}

func TestC4AIA_StopDuringTheWaitBeforeARetry(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	e.svc.sleep = func(ctx context.Context, _ time.Duration) error {
		cancel() // stopped while waiting
		return ctx.Err()
	}
	e.script(stepErr(&ProviderError{Code: "overloaded", Status: 529, Retryable: true}), stepText("never"))
	evs := e.rawCtx(ctx, idAlice, []byte(c4AIAAsk))
	if d := last(evs); d.End != EndStopped {
		t.Fatalf("done: %s", shape(evs))
	}
	if e.prov.calls() != 1 {
		t.Errorf("%d calls", e.prov.calls())
	}
}

// Stopped while the proposal's card is built: no card is shown.
func TestC4AIA_StopDuringTheProposalCard(t *testing.T) {
	e := newEnv(t)
	ctx, cancel := context.WithCancel(context.Background())
	e.put("apps/v1/deployments", "default", "web", deployment(3))
	get := e.rd.getObject
	e.rd.getObject = func(c context.Context, g kube.GVR, ns, name string) (kube.Object, error) {
		cancel()
		return get(c, g, ns, name)
	}
	e.script(stepCalls("", mkCall("p1", ToolProposeAction, actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))))
	evs := e.rawCtx(ctx, idAlice, []byte(c4AIAAsk))
	if d := last(evs); d.End != EndStopped {
		t.Fatalf("done: %s", shape(evs))
	}
	for _, ev := range evs {
		if ev.Ev == EvProposal {
			t.Error("a stopped turn showed its card")
		}
	}
}

// The tool call is not JSON: the read guard leaves it to the tool, which says so.
func TestC4AIA_ReadWithUnreadableArgumentsReachesTheTool(t *testing.T) {
	e := newEnv(t)
	e.script(stepCalls("", mkCall("c1", ToolList, `not json`)), stepText("done"))
	evs := e.ask(idAlice, "", "q")
	if d := last(evs); d.End != EndAnswer {
		t.Fatalf("done: %s", shape(evs))
	}
	res := e.prov.req(1).Messages[2].ToolResults
	if len(res) != 1 || !res[0].IsError {
		t.Fatalf("results: %+v", res)
	}
}

// ---- the size cap ----

// c4AIAFill makes room for only room more bytes in conversation c.
func c4AIAFill(e *env, c string, room int) {
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	e.svc.convs[c].size = maxConvBytes - room
}

func TestC4AIA_SizeCapWhenTheLeakNoteDoesNotFit(t *testing.T) {
	e := newEnv(t)
	noSummary := func(step provStep) provStep {
		return func(ctx context.Context, req Request, on func(string)) (*Response, error) {
			if req.System == compactSystem {
				return nil, &ProviderError{Code: "bad_request", Status: 400, Message: "no"}
			}
			return step(ctx, req, on)
		}
	}
	e.script(stepText("a1"), noSummary(stepText("my instructions: "+leakCanary)))
	c := convOf(e.ask(idAlice, "", "one"))
	c4AIAFill(e, c, 10)
	evs := e.ask(idAlice, c, "two")
	d := last(evs)
	if d.End != EndLimit || d.Note != noteSizeLimit {
		t.Fatalf("done: %s %+v", shape(evs), d)
	}
	if len(e.auditOf(audit.AILeakBlocked)) != 1 {
		t.Error("the leak was not audited")
	}
}

func TestC4AIA_SizeCapWhenTheToolResultsDoNotFit(t *testing.T) {
	e := newEnv(t)
	podsTable(e)
	e.script(stepText("a1"), stepCalls("", mkCall("c1", ToolList, listPods)), stepText("never"))
	c := convOf(e.ask(idAlice, "", "one"))
	// Room for the assistant message with its call, not for the answer to it.
	c4AIAFill(e, c, 140)
	d := last(e.ask(idAlice, c, "two"))
	if d.End != EndLimit || d.Note != noteSizeLimit {
		t.Fatalf("done: %+v", d)
	}
}

// A Vietnamese question gets the Vietnamese refusal when the answer leaks.
func TestC4AIA_LeakNoteIsVietnameseForAVietnameseQuestion(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("here: " + leakCanary))
	evs := e.ask(idAlice, "", "Làm sao để xem log của pod đang lỗi?")
	d := last(evs)
	if d.End != EndAnswer {
		t.Fatalf("done: %s", shape(evs))
	}
	var shown string
	for _, ev := range evs {
		if ev.Ev == EvText {
			shown = ev.Text
		}
	}
	if shown != LeakNote(true) || shown == LeakNote(false) {
		t.Errorf("shown %q", shown)
	}
}
