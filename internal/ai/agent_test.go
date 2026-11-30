package ai

import (
	"bytes"
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

const (
	listPods = `{"gvr":"v1/pods","namespace":"default","label_selector":"","field_selector":""}`
	listSvcs = `{"gvr":"v1/services","namespace":"default","label_selector":"","field_selector":""}`
)

func podsTable(e *env) *atomic.Int32 {
	var n atomic.Int32
	e.rd.listTable = func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
		n.Add(1)
		return table([]string{"Name", "Status"}, []any{"api-1", "CrashLoopBackOff"}), nil
	}
	return &n
}

func TestDiagnosisScript(t *testing.T) {
	e := newEnv(t)
	podsTable(e)
	e.script(
		stepCalls("Let me look.", mkCall("c1", ToolList, listPods), mkCall("c2", ToolList, listSvcs)),
		stepCalls("", mkCall("c3", ToolAskUser, `{"question":"What changed?","options":["A deploy","Nothing"]}`)),
		stepText("Rolled back then."),
	)
	evs := e.turn(idAlice, ClientTurn{Model: modelRef, Kind: TurnAsk, Text: "why is api failing?", Context: &ViewContext{Namespace: "default", GVR: "v1/pods", View: "table"}})
	wantShape(t, evs, "conv text tool:list:start tool:list:start tool:list:ok tool:list:ok question done:question")
	c := convOf(evs)
	if evs[1].Text != "Let me look." {
		t.Errorf("text: %q", evs[1].Text)
	}
	if st := evs[2].Tool; st.Call != "c1" || st.Target != "pods in default" || evs[3].Tool.Call != "c2" || evs[3].Tool.Target != "services in default" {
		t.Errorf("start events: %+v %+v", evs[2].Tool, evs[3].Tool)
	}
	if evs[4].Tool.Call != "c1" || evs[4].Tool.Note != "1 row" || evs[5].Tool.Call != "c2" {
		t.Errorf("final events: %+v %+v", evs[4].Tool, evs[5].Tool)
	}
	q := evs[6].Question
	if q == nil || q.ID != "c3" || q.Text != "What changed?" || !slices.Equal(q.Options, []string{"A deploy", "Nothing"}) {
		t.Errorf("question: %+v", q)
	}
	if d := last(evs); d.Usage == nil || d.Usage.InputTokens != 20 || d.Usage.OutputTokens != 10 {
		t.Errorf("usage: %+v", d.Usage)
	}
	snap, _ := e.svc.Conversation(idAlice, c)
	if snap.Waiting != "question" || snap.Running {
		t.Errorf("snapshot: %+v", snap)
	}

	// The second call saw the assistant message untouched and both results in one message.
	h := e.prov.req(1).Messages
	if len(h) != 3 || !bytes.Equal(h[1].Raw, e.prov.resps[0].Message.Raw) || h[1].RawOf != "fake" || len(h[1].ToolCalls) != 2 {
		t.Fatalf("history of call 2: %+v", h)
	}
	if len(h[2].ToolResults) != 2 || !strings.Contains(h[2].ToolResults[0].Content, "CrashLoopBackOff") || h[2].ToolResults[0].IsError {
		t.Errorf("results: %+v", h[2].ToolResults)
	}

	// The person picks an option.
	choice := 1
	evs = e.turn(idAlice, ClientTurn{Conv: c, Kind: TurnAnswer, Question: "c3", Choice: &choice})
	wantShape(t, evs, "conv text done:answer")
	h = e.prov.req(2).Messages
	if len(h) != 5 || !bytes.Equal(h[1].Raw, e.prov.resps[0].Message.Raw) || !bytes.Equal(h[3].Raw, e.prov.resps[1].Message.Raw) {
		t.Fatalf("history of call 3: %d messages", len(h))
	}
	if r := h[4].ToolResults; len(r) != 1 || r[0].CallID != "c3" || r[0].Content != "The person answered:\n"+wrapUntrusted("Nothing") || r[0].IsError {
		t.Errorf("answer result: %+v", r)
	}
	snap, _ = e.svc.Conversation(idAlice, c)
	want := []Item{
		{Kind: ItemUser, Text: "why is api failing?"},
		{Kind: ItemText, Text: "Let me look."},
		{Kind: ItemTool, Tool: &ToolEvent{Call: "c1", Name: ToolList, Target: "pods in default", State: "ok", Note: "1 row"}},
		{Kind: ItemTool, Tool: &ToolEvent{Call: "c2", Name: ToolList, Target: "services in default", State: "ok", Note: "1 row"}},
		{Kind: ItemQuestion, Question: &Question{ID: "c3", Text: "What changed?", Options: []string{"A deploy", "Nothing"}}},
		{Kind: ItemAnswer, Text: "Nothing"},
		{Kind: ItemText, Text: "Rolled back then."},
	}
	if len(snap.Items) != len(want) {
		t.Fatalf("items: %+v", snap.Items)
	}
	for i := range want {
		a, b := snap.Items[i], want[i]
		if a.Kind != b.Kind || a.Text != b.Text || (a.Tool == nil) != (b.Tool == nil) || (a.Question == nil) != (b.Question == nil) {
			t.Errorf("item %d: %+v want %+v", i, a, b)
			continue
		}
		if at := a.Tool; at != nil && (func() ToolEvent { c := *at; c.Ms = 0; return c })() != *b.Tool {
			t.Errorf("item %d tool: %+v", i, a.Tool)
		}
		if a.Question != nil && (a.Question.ID != b.Question.ID || !slices.Equal(a.Question.Options, b.Question.Options)) {
			t.Errorf("item %d question: %+v", i, a.Question)
		}
	}
	if snap.Waiting != "" || snap.Usage.InputTokens != 30 {
		t.Errorf("snapshot after: %+v", snap)
	}
	turns := e.auditOf(audit.AITurn)
	if len(turns) != 2 || turns[0].Detail != "tools=3 in=20 out=10" || turns[1].Detail != "tools=0 in=10 out=5" {
		t.Errorf("audit: %+v", turns)
	}
}

func TestTypedAnswerThroughAsk(t *testing.T) {
	e := newEnv(t)
	e.script(
		stepCalls("", mkCall("q1", ToolAskUser, `{"question":"Which env?","options":[]}`)),
		stepText("thanks"),
	)
	c := convOf(e.ask(idAlice, "", "help"))
	wantShape(t, e.ask(idAlice, c, "  prod, I think\x00 "), "conv text done:answer")
	r := lastMsg(e.prov.req(1)).ToolResults
	if len(r) != 1 || r[0].CallID != "q1" || r[0].Content != "The person answered:\n"+wrapUntrusted("  prod, I think ") {
		t.Errorf("results: %+v", r)
	}
	snap, _ := e.svc.Conversation(idAlice, c)
	if snap.Items[1].Kind != ItemQuestion || snap.Items[2].Kind != ItemAnswer || snap.Items[2].Text != "  prod, I think " {
		t.Errorf("items: %+v", snap.Items)
	}
}

func TestAnswerValidation(t *testing.T) {
	e := newEnv(t)
	e.script(
		stepCalls("", mkCall("q1", ToolAskUser, `{"question":"Which?","options":["a","b"]}`)),
		stepText("ok"),
	)
	c := convOf(e.ask(idAlice, "", "help"))
	two, neg := 2, -1
	for name, ct := range map[string]ClientTurn{
		"wrong question": {Conv: c, Kind: TurnAnswer, Question: "zzz", Text: "a"},
		"choice too big": {Conv: c, Kind: TurnAnswer, Question: "q1", Choice: &two},
		"negative":       {Conv: c, Kind: TurnAnswer, Question: "q1", Choice: &neg},
		"empty":          {Conv: c, Kind: TurnAnswer, Question: "q1"},
		"a result":       {Conv: c, Kind: TurnResult, Proposal: "q1", Outcome: OutcomeDone},
	} {
		evs := e.turn(idAlice, ct)
		if d := last(evs); d.Code != "bad_request" || len(evs) != 1 {
			t.Errorf("%s: %s", name, shape(evs))
		}
	}
	snap, _ := e.svc.Conversation(idAlice, c)
	if snap.Waiting != "question" || snap.Running {
		t.Errorf("refused answers changed the state: %+v", snap)
	}
	wantShape(t, e.turn(idAlice, ClientTurn{Conv: c, Kind: TurnAnswer, Question: "q1", Text: "free"}), "conv text done:answer")
	// Nothing waits any more.
	wantShape(t, e.turn(idAlice, ClientTurn{Conv: c, Kind: TurnAnswer, Question: "q1", Text: "again"}), "done:error/bad_request")
}

func TestOneInteractiveCallPerMessage(t *testing.T) {
	e := newEnv(t)
	podsTable(e)
	e.script(
		stepCalls("",
			mkCall("a", ToolAskUser, `{"question":"first?","options":[]}`),
			mkCall("b", ToolProposeAction, `{"kind":"restart","gvr":"apps/v1/deployments","namespace":"default","name":"web","reason":"r","risk":"r","undo":"r"}`),
			mkCall("c", ToolAskUser, `{"question":"second?","options":[]}`),
			mkCall("d", ToolList, listPods),
			mkCall("e", ToolAskUser, `{"question":"","options":[]}`),
		),
		stepText("done"),
	)
	evs := e.ask(idAlice, "", "q")
	wantShape(t, evs, "conv tool:list:start tool:list:ok question done:question")
	if evs[3].Question.ID != "a" {
		t.Errorf("the first question must wait: %+v", evs[3].Question)
	}
	c := convOf(evs)
	wantShape(t, e.ask(idAlice, c, "my answer"), "conv text done:answer")
	res := lastMsg(e.prov.req(1)).ToolResults
	if len(res) != 5 {
		t.Fatalf("results: %+v", res)
	}
	for i, id := range []string{"a", "b", "c", "d", "e"} {
		if res[i].CallID != id {
			t.Errorf("result %d answers %q", i, res[i].CallID)
		}
	}
	if res[0].Content != "The person answered:\n"+wrapUntrusted("my answer") || res[0].IsError {
		t.Errorf("a: %+v", res[0])
	}
	for _, i := range []int{1, 2} {
		if !res[i].IsError || res[i].Content != resOneAtATime {
			t.Errorf("result %d: %+v", i, res[i])
		}
	}
	if res[3].IsError || !strings.Contains(res[3].Content, "api-1") {
		t.Errorf("d: %+v", res[3])
	}
	if !res[4].IsError || !strings.Contains(res[4].Content, "question") {
		t.Errorf("e: %+v", res[4])
	}
}

func TestProposalWaitsWhenNoQuestion(t *testing.T) {
	e := newEnv(t)
	e.put("apps/v1/deployments", "default", "web", deployment(3))
	e.script(
		stepCalls("",
			mkCall("a", ToolAskUser, `{"question":"","options":[]}`), // invalid: does not take the place
			mkCall("b", ToolProposeAction, `{"kind":"restart","gvr":"apps/v1/deployments","namespace":"default","name":"web","reason":"r","risk":"r","undo":"r"}`),
			mkCall("c", ToolProposeAction, `{"kind":"restart","gvr":"apps/v1/deployments","namespace":"default","name":"web","reason":"r","risk":"r","undo":"r"}`),
		),
	)
	evs := e.ask(idAlice, "", "q")
	wantShape(t, evs, "conv proposal done:proposal")
	snap, _ := e.svc.Conversation(idAlice, convOf(evs))
	if snap.Waiting != "proposal" {
		t.Errorf("waiting: %q", snap.Waiting)
	}
	e.prov.steps = append(e.prov.steps, stepText("ok"))
	e.turn(idAlice, ClientTurn{Conv: convOf(evs), Kind: TurnResult, Proposal: evs[1].Proposal.ID, Outcome: OutcomeRejected})
	res := lastMsg(e.prov.req(1)).ToolResults
	if len(res) != 3 || !res[0].IsError || res[1].IsError || res[2].Content != resOneAtATime {
		t.Errorf("results: %+v", res)
	}
}

func TestToolCallLimit(t *testing.T) {
	e := newEnv(t, func(c *Config, _ *Options) { c.Limits.ToolCallsPerTurn = 3 })
	n := podsTable(e)
	reads := []ToolCall{}
	for _, id := range []string{"c1", "c2", "c3", "c4", "c5"} {
		reads = append(reads, mkCall(id, ToolList, listPods))
	}
	e.script(
		stepCalls("", reads...),
		stepText("Here is what I know."),
	)
	evs := e.ask(idAlice, "", "q")
	wantShape(t, evs, "conv tool:list:start tool:list:start tool:list:start tool:list:ok tool:list:ok tool:list:ok text done:answer")
	if n.Load() != 3 {
		t.Errorf("%d reads ran, want 3", n.Load())
	}
	res := lastMsg(e.prov.req(1)).ToolResults
	if len(res) != 5 || res[2].IsError || !res[3].IsError || res[3].Content != resToolLimit || res[4].Content != resToolLimit {
		t.Errorf("results: %+v", res)
	}
	if tools := e.auditOf(audit.AITurn)[0].Detail; !strings.HasPrefix(tools, "tools=5 ") {
		t.Errorf("every call is counted: %s", tools)
	}
}

func TestToolCallsAfterTheLimitEndTheTurn(t *testing.T) {
	e := newEnv(t, func(c *Config, _ *Options) { c.Limits.ToolCallsPerTurn = 2 })
	podsTable(e)
	e.script(
		stepCalls("", mkCall("c1", ToolList, listPods), mkCall("c2", ToolList, listPods), mkCall("c3", ToolList, listPods)),
		stepCalls("", mkCall("d1", ToolList, listPods)), // ignores the limit message
		stepText("fresh start"),
	)
	evs := e.ask(idAlice, "", "q")
	wantShape(t, evs, "conv tool:list:start tool:list:start tool:list:ok tool:list:ok done:limit")
	if last(evs).Note != noteToolLimit {
		t.Errorf("note: %q", last(evs).Note)
	}
	c := convOf(evs)
	snap, _ := e.svc.Conversation(idAlice, c)
	if n := snap.Items[len(snap.Items)-1]; n.Kind != ItemNote || n.Text != noteToolLimit {
		t.Errorf("items: %+v", snap.Items)
	}
	// The history was closed: the next question is valid and the counter is new.
	wantShape(t, e.ask(idAlice, c, "again"), "conv text done:answer")
	h := e.prov.req(2).Messages
	if res := h[len(h)-3].ToolResults; len(res) != 1 || res[0].CallID != "d1" || res[0].Content != "interrupted" || !res[0].IsError {
		t.Errorf("interrupted results: %+v", h[len(h)-3])
	}
}

func TestRetryableProviderError(t *testing.T) {
	retry := &ProviderError{Status: 529, Code: "overloaded", Message: "busy", Retryable: true}
	e := newEnv(t)
	e.script(stepErr(retry), stepErr(retry), stepText("finally"))
	evs := e.ask(idAlice, "", "q")
	wantShape(t, evs, "conv text done:answer")
	if !slices.Equal(e.slept, []time.Duration{time.Second, 3 * time.Second}) || e.prov.calls() != 3 {
		t.Errorf("slept %v, %d calls", e.slept, e.prov.calls())
	}
	if d := last(evs).Usage; d.InputTokens != 10 {
		t.Errorf("only the successful call counts: %+v", d)
	}

	// Three failures in a row end the turn.
	e = newEnv(t)
	e.script(stepErr(retry), stepErr(retry), stepErr(retry), stepText("never"))
	evs = e.ask(idAlice, "", "q")
	d := last(evs)
	if d.End != EndError || d.Code != "provider" || !strings.Contains(d.Note, "overloaded") || !strings.Contains(d.Note, "try again later") || e.prov.calls() != 3 {
		t.Errorf("done: %+v, %d calls", d, e.prov.calls())
	}
	if turns := e.auditOf(audit.AITurn); len(turns) != 1 || turns[0].Outcome != audit.Failure {
		t.Errorf("audit: %+v", turns)
	}
	// The history stayed valid: the next question works (the fake checks it).
	e.prov.steps = append(e.prov.steps, stepText("back"))
	wantShape(t, e.ask(idAlice, convOf(evs), "again"), "conv text done:answer")
}

func TestNonRetryableProviderError(t *testing.T) {
	e := newEnv(t)
	e.script(stepErr(&ProviderError{Status: 401, Code: "auth", Message: "the API key was refused"}), stepText("never"))
	evs := e.ask(idAlice, "", "q")
	d := last(evs)
	if d.End != EndError || d.Code != "provider" || !strings.Contains(d.Note, "the provider refused the key") || strings.Contains(d.Note, "the API key was refused") || e.prov.calls() != 1 || len(e.slept) != 0 {
		t.Errorf("done: %+v, %d calls", d, e.prov.calls())
	}
	snap, _ := e.svc.Conversation(idAlice, convOf(evs))
	if snap.Items[len(snap.Items)-1].Kind != ItemNote {
		t.Errorf("items: %+v", snap.Items)
	}
}

func TestRetryableErrorAfterTextIsNotRetried(t *testing.T) {
	e := newEnv(t)
	e.script(func(_ context.Context, _ Request, on func(string)) (*Response, error) {
		on("half an ans")
		return nil, &ProviderError{Code: "network", Message: "reset", Retryable: true}
	}, stepText("never"))
	evs := e.ask(idAlice, "", "q")
	wantShape(t, evs, "conv text done:error/provider")
	if e.prov.calls() != 1 {
		t.Errorf("%d calls", e.prov.calls())
	}
}

func TestPlainErrorIsNotShown(t *testing.T) {
	e := newEnv(t)
	e.script(stepErr(errors.New("Post https://x?key=SECRET-KEY: boom")))
	d := last(e.ask(idAlice, "", "q"))
	if d.Code != "provider" || strings.Contains(d.Note, "SECRET") || d.Note == "" {
		t.Errorf("done: %+v", d)
	}
}

func TestContextCancelledMidCall(t *testing.T) {
	e := newEnv(t)
	started := make(chan struct{})
	e.script(func(ctx context.Context, _ Request, on func(string)) (*Response, error) {
		on("partial")
		close(started)
		<-ctx.Done()
		return nil, &ProviderError{Code: "network", Message: "cancelled", Retryable: true}
	}, stepText("next"))
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	evs := e.rawCtx(ctx, idAlice, []byte(`{"model":"fake/m1","kind":"ask","text":"q"}`))
	if d := last(evs); d.End != EndStopped || d.Code != "" {
		t.Errorf("done: %+v", d)
	}
	if e.prov.calls() != 1 || len(e.slept) != 0 {
		t.Errorf("a cancelled call must not be retried (%d calls)", e.prov.calls())
	}
	c := convOf(evs)
	wantShape(t, e.ask(idAlice, c, "again"), "conv text done:answer")
	h := e.prov.req(1).Messages
	if len(h) != 3 || h[1].Role != RoleAssistant || h[2].Text != "again" {
		t.Errorf("history: %+v", h)
	}
}

func TestContextCancelledDuringReads(t *testing.T) {
	e := newEnv(t)
	started := make(chan struct{})
	var once sync.Once
	e.rd.listTable = func(ctx context.Context, _ kube.GVR, _ string, _ kube.Selectors, _ string) (*kube.Table, error) {
		once.Do(func() { close(started) })
		<-ctx.Done()
		return nil, ctx.Err()
	}
	e.script(
		stepCalls("", mkCall("c1", ToolList, listPods), mkCall("c2", ToolAskUser, `{"question":"x","options":[]}`)),
		stepText("later"),
	)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { <-started; cancel() }()
	evs := e.rawCtx(ctx, idAlice, []byte(`{"model":"fake/m1","kind":"ask","text":"q"}`))
	if d := last(evs); d.End != EndStopped {
		t.Errorf("done: %s", shape(evs))
	}
	for _, ev := range evs {
		if ev.Ev == EvQuestion {
			t.Error("a stopped turn asked its question")
		}
	}
	c := convOf(evs)
	snap, _ := e.svc.Conversation(idAlice, c)
	if snap.Waiting != "" || snap.Running {
		t.Errorf("snapshot: %+v", snap)
	}
	wantShape(t, e.ask(idAlice, c, "again"), "conv text done:answer")
	h := e.prov.req(1).Messages
	res := h[2].ToolResults
	if len(h) != 5 || len(res) != 2 || res[0].Content != "interrupted" || res[1].Content != "interrupted" || !res[0].IsError {
		t.Errorf("history: %+v", h)
	}
}

func TestRefusal(t *testing.T) {
	e := newEnv(t)
	e.script(stepStop(StopRefusal, ""), stepStop(StopRefusal, "no", mkCall("c1", ToolList, listPods)), stepText("ok"))
	evs := e.ask(idAlice, "", "q")
	if d := last(evs); d.End != EndRefusal || d.Note == "" {
		t.Errorf("done: %+v", d)
	}
	c := convOf(evs)
	podsTable(e)
	evs = e.ask(idAlice, c, "q2")
	wantShape(t, evs, "conv text done:refusal")
	// A refusal with unanswered calls leaves a valid history.
	wantShape(t, e.ask(idAlice, c, "q3"), "conv text done:answer")
}

func TestMaxTokens(t *testing.T) {
	e := newEnv(t)
	podsTable(e)
	e.script(
		stepStop(StopMaxTokens, "a long ans"),
		stepStop(StopMaxTokens, "", mkCall("c1", ToolList, listPods)),
		stepText("smaller"),
	)
	evs := e.ask(idAlice, "", "q")
	if d := last(evs); d.End != EndLimit || d.Note == "" {
		t.Errorf("done: %+v", d)
	}
	c := convOf(evs)
	evs = e.ask(idAlice, c, "q2")
	wantShape(t, evs, "conv text done:answer")
	res := lastMsg(e.prov.req(2)).ToolResults
	if len(res) != 1 || !res[0].IsError || res[0].Content != resCutOff {
		t.Errorf("results: %+v", res)
	}
}

func TestReaderFailureEndsTheTurn(t *testing.T) {
	e := newEnv(t, func(_ *Config, o *Options) {
		o.Reader = func(kube.Identity) (Reader, error) { return nil, errors.New("no client") }
	})
	evs := e.ask(idAlice, "", "q")
	wantShape(t, evs, "conv done:error/forbidden")
	if e.prov.calls() != 0 {
		t.Error("model called")
	}
}

func TestProviderIsBuiltOncePerID(t *testing.T) {
	var built atomic.Int32
	e := newEnv(t, func(_ *Config, o *Options) {
		o.NewProvider = func(pc *ProviderConfig) (Provider, error) {
			built.Add(1)
			return &fakeProv{t: t, fallback: stepText("x")}, nil
		}
	})
	c := convOf(e.ask(idAlice, "", "q"))
	e.ask(idAlice, c, "q")
	e.ask(idBob, "", "q")
	if built.Load() != 1 {
		t.Errorf("built %d times", built.Load())
	}
	e.turn(idAlice, ClientTurn{Conv: c, Model: "other/x", Kind: TurnAsk, Text: "q"})
	if built.Load() != 2 {
		t.Errorf("built %d times after a second provider", built.Load())
	}
}

func TestBusy(t *testing.T) {
	e := newEnv(t)
	started, release := make(chan struct{}), make(chan struct{})
	e.script(func(ctx context.Context, _ Request, _ func(string)) (*Response, error) {
		close(started)
		<-release
		return stepText("late")(ctx, Request{}, nil)
	})
	e.prov.fallback = stepText("other")
	done := make(chan []Event)
	go func() { done <- e.ask(idAlice, "", "slow") }()
	<-started
	evs := e.ask(idAlice, "", "second")
	wantShape(t, evs, "done:error/busy")
	if last(evs).Note == "" {
		t.Error("no note")
	}
	// Someone else is not blocked.
	wantShape(t, e.ask(idBob, "", "mine"), "conv text done:answer")
	list := e.svc.Conversations(idAlice)
	if len(list) != 1 {
		t.Fatalf("conversations: %+v", list)
	}
	if snap, _ := e.svc.Conversation(idAlice, list[0].ID); !snap.Running {
		t.Error("not running")
	}
	close(release)
	if evs := <-done; last(evs).End != EndAnswer {
		t.Errorf("first turn: %s", shape(evs))
	}
	wantShape(t, e.ask(idAlice, list[0].ID, "now"), "conv text done:answer")
}

func TestDeleteWhileRunning(t *testing.T) {
	e := newEnv(t)
	started := make(chan struct{})
	e.script(func(ctx context.Context, _ Request, _ func(string)) (*Response, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	done := make(chan []Event)
	go func() { done <- e.ask(idAlice, "", "slow") }()
	<-started
	list := e.svc.Conversations(idAlice)
	if len(list) != 1 || !e.svc.Delete(idAlice, list[0].ID) {
		t.Fatalf("delete: %+v", list)
	}
	evs := <-done
	if last(evs).End != EndStopped {
		t.Errorf("done: %s", shape(evs))
	}
	if _, ok := e.svc.Conversation(idAlice, list[0].ID); ok || len(e.svc.Conversations(idAlice)) != 0 {
		t.Error("conversation still there")
	}
	if e.svc.Delete(idAlice, list[0].ID) {
		t.Error("deleted twice")
	}
	// The slot is free again.
	e.prov.fallback = stepText("ok")
	wantShape(t, e.ask(idAlice, "", "new"), "conv text done:answer")
}

func TestCloseStopsEverything(t *testing.T) {
	e := newEnv(t)
	started := make(chan struct{})
	e.script(func(ctx context.Context, _ Request, _ func(string)) (*Response, error) {
		close(started)
		<-ctx.Done()
		return nil, ctx.Err()
	})
	e.prov.fallback = stepText("ok")
	done := make(chan []Event)
	go func() { done <- e.ask(idAlice, "", "slow") }()
	<-started
	c2 := convOf(e.ask(idBob, "", "idle"))
	e.svc.Close()
	if evs := <-done; last(evs).End != EndStopped {
		t.Errorf("done: %s", shape(evs))
	}
	if len(e.svc.Conversations(idBob)) != 0 {
		t.Error("conversations survived Close")
	}
	evs := e.ask(idBob, c2, "again")
	wantShape(t, evs, "done:error/internal")
	wantShape(t, e.ask(idBob, "", "again"), "done:error/internal")
	e.svc.Close() // twice is fine
}

func TestConcurrentTurnsOfDifferentIdentities(t *testing.T) {
	e := newEnv(t)
	podsTable(e)
	e.prov.fallback = func(ctx context.Context, req Request, on func(string)) (*Response, error) {
		// A read first, then the answer, so turns interleave.
		if lastMsg(req).Text != "" {
			return stepCalls("", mkCall("c1", ToolList, listPods), mkCall("c2", ToolList, listSvcs))(ctx, req, on)
		}
		return stepText("done")(ctx, req, on)
	}
	var wg sync.WaitGroup
	for i := range 12 {
		id := kube.Identity{Username: "user" + string(rune('a'+i)), Groups: []string{"k9w:editor"}}
		wg.Add(1)
		go func() {
			defer wg.Done()
			c := ""
			for range 3 {
				evs := e.ask(id, c, "q")
				if last(evs).End != EndAnswer {
					t.Errorf("%s: %s", id.Username, shape(evs))
					return
				}
				c = convOf(evs)
				e.svc.Conversation(id, c)
				e.svc.Conversations(id)
			}
		}()
	}
	wg.Wait()
	if n := len(e.auditOf(audit.AITurn)); n != 36 {
		t.Errorf("%d audit events", n)
	}
}

// A turn that stops after some text was streamed keeps that text as the
// closing assistant message, so a reload shows what the live view showed.
func TestStoppedTurnKeepsTheStreamedText(t *testing.T) {
	cutOff := func(ctx context.Context, _ Request, on func(string)) (*Response, error) {
		on("The pod is ")
		on("crash-looping because")
		return nil, &ProviderError{Code: "network", Message: "reset"}
	}
	t.Run("provider error", func(t *testing.T) {
		e := newEnv(t)
		e.script(cutOff, stepText("next"))
		evs := e.ask(idAlice, "", "q")
		wantShape(t, evs, "conv text text done:error/provider")
		c := convOf(evs)
		snap, _ := e.svc.Conversation(idAlice, c)
		n := len(snap.Items)
		if n < 3 || snap.Items[n-2].Kind != ItemText || snap.Items[n-2].Text != "The pod is crash-looping because" || snap.Items[n-1].Kind != ItemNote {
			t.Fatalf("items: %+v", snap.Items)
		}
		// The next provider call gets a valid history (the fake checks it) that
		// holds the partial answer and no placeholder.
		wantShape(t, e.ask(idAlice, c, "again"), "conv text done:answer")
		h := e.prov.req(1).Messages
		if len(h) != 3 || h[1].Role != RoleAssistant || h[1].Text != "The pod is crash-looping because" || len(h[1].ToolCalls) != 0 || h[2].Text != "again" {
			t.Errorf("history: %+v", h)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		e := newEnv(t)
		started := make(chan struct{})
		e.script(func(ctx context.Context, _ Request, on func(string)) (*Response, error) {
			on("partial")
			close(started)
			<-ctx.Done()
			return nil, ctx.Err()
		})
		ctx, cancel := context.WithCancel(context.Background())
		go func() { <-started; cancel() }()
		evs := e.rawCtx(ctx, idAlice, []byte(`{"model":"fake/m1","kind":"ask","text":"q"}`))
		if d := last(evs); d.End != EndStopped {
			t.Fatalf("done: %+v", d)
		}
		snap, _ := e.svc.Conversation(idAlice, convOf(evs))
		n := len(snap.Items)
		if snap.Items[n-2].Text != "partial" || snap.Items[n-2].Kind != ItemText || snap.Items[n-1].Kind != ItemNote {
			t.Errorf("items: %+v", snap.Items)
		}
	})
	t.Run("no text: placeholder", func(t *testing.T) {
		e := newEnv(t)
		e.script(stepErr(&ProviderError{Code: "network", Message: "reset"}), stepText("next"))
		evs := e.ask(idAlice, "", "q")
		c := convOf(evs)
		snap, _ := e.svc.Conversation(idAlice, c)
		for _, it := range snap.Items {
			if it.Kind == ItemText {
				t.Errorf("unexpected text item: %+v", it)
			}
		}
		wantShape(t, e.ask(idAlice, c, "again"), "conv text done:answer")
		h := e.prov.req(1).Messages
		if len(h) != 3 || h[1].Role != RoleAssistant || h[1].Text != "(This turn ended before an answer was written.)" {
			t.Errorf("history: %+v", h)
		}
	})
}
