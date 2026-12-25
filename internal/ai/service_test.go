package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// ---- harness ----

var (
	idAlice = kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	idBob   = kube.Identity{Username: "bob", Groups: []string{"k9w:editor"}}
	idView  = kube.Identity{Username: "vic", Groups: []string{"k9w:viewer"}}
	testIP  = netip.MustParseAddr("192.0.2.7")
)

const modelRef = "fake/m1"

// fakeClock is a clock the tests move by hand.
type fakeClock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *fakeClock {
	return &fakeClock{t: time.Date(2026, 3, 4, 10, 0, 0, 0, time.UTC)}
}
func (c *fakeClock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.t }
func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

type provStep func(ctx context.Context, req Request, on func(string)) (*Response, error)

var rawSeq atomic.Int64

// fakeProv is a Provider that plays a script, one step per call, and checks
// the history of every request it gets.
type fakeProv struct {
	t        *testing.T
	mu       sync.Mutex
	steps    []provStep
	fallback provStep
	reqs     []Request
	resps    []*Response
}

func (p *fakeProv) Complete(ctx context.Context, req Request, on func(string)) (*Response, error) {
	p.mu.Lock()
	i := len(p.reqs)
	req.Messages = slices.Clone(req.Messages)
	p.reqs = append(p.reqs, req)
	var step provStep
	if i < len(p.steps) {
		step = p.steps[i]
	} else {
		step = p.fallback
	}
	p.mu.Unlock()
	if msg := historyProblem(req.Messages); msg != "" {
		p.t.Errorf("call %d: invalid history: %s", i, msg)
	}
	if step == nil {
		return nil, &ProviderError{Code: "protocol", Message: "script ended"}
	}
	resp, err := step(ctx, req, on)
	if resp != nil {
		p.mu.Lock()
		p.resps = append(p.resps, resp)
		p.mu.Unlock()
	}
	return resp, err
}

func (p *fakeProv) calls() int { p.mu.Lock(); defer p.mu.Unlock(); return len(p.reqs) }
func (p *fakeProv) req(i int) Request {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reqs[i]
}

// historyProblem says what is wrong with a history sent to a provider: roles
// must alternate starting and ending with the user, and every assistant message
// with tool calls is followed by exactly one user message that answers each
// call once, in call order.
func historyProblem(msgs []Message) string {
	if len(msgs) == 0 {
		return "empty"
	}
	for i, m := range msgs {
		want := RoleUser
		if i%2 == 1 {
			want = RoleAssistant
		}
		if m.Role != want {
			return fmt.Sprintf("message %d has role %s", i, m.Role)
		}
		if m.Role == RoleAssistant {
			continue
		}
		var prev *Message
		if i > 0 {
			prev = &msgs[i-1]
		}
		if m.Text != "" && len(m.ToolResults) > 0 {
			return fmt.Sprintf("message %d has text and tool results", i)
		}
		if prev != nil && len(prev.ToolCalls) > 0 {
			if len(m.ToolResults) != len(prev.ToolCalls) {
				return fmt.Sprintf("message %d answers %d of %d calls", i, len(m.ToolResults), len(prev.ToolCalls))
			}
			for k, c := range prev.ToolCalls {
				if m.ToolResults[k].CallID != c.ID {
					return fmt.Sprintf("message %d: result %d answers %q, want %q", i, k, m.ToolResults[k].CallID, c.ID)
				}
			}
		} else if len(m.ToolResults) > 0 {
			return fmt.Sprintf("message %d has results without calls", i)
		} else if m.Text == "" {
			return fmt.Sprintf("message %d is empty", i)
		}
	}
	if msgs[len(msgs)-1].Role != RoleUser {
		return "history does not end with a user message"
	}
	return ""
}

func mkCall(id, name, input string) ToolCall {
	return ToolCall{ID: id, Name: name, Input: json.RawMessage(input)}
}

func rawFor() json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`[{"type":"fake","n":%d}]`, rawSeq.Add(1)))
}

// stepStop answers with text (streamed), calls and a stop reason.
func stepStop(stop StopReason, text string, calls ...ToolCall) provStep {
	return func(_ context.Context, _ Request, on func(string)) (*Response, error) {
		if text != "" && on != nil {
			on(text)
		}
		return &Response{
			Message: Message{Role: RoleAssistant, Text: text, ToolCalls: calls, Raw: rawFor(), RawOf: "fake"},
			Stop:    stop,
			Usage:   Usage{InputTokens: 10, OutputTokens: 5},
		}, nil
	}
}

func stepText(text string) provStep { return stepStop(StopEnd, text) }
func stepCalls(text string, calls ...ToolCall) provStep {
	return stepStop(StopToolUse, text, calls...)
}
func stepErr(err error) provStep {
	return func(context.Context, Request, func(string)) (*Response, error) { return nil, err }
}

// env is a Service over fakes.
type env struct {
	t     *testing.T
	svc   *Service
	prov  *fakeProv
	rd    *fakeReader
	aud   *audit.Recorder
	clk   *fakeClock
	cfg   *Config
	objs  map[string]kube.Object
	mu    sync.Mutex
	slept []time.Duration
	// readers counts calls of Options.Reader.
	readers atomic.Int32
}

var testKinds = map[string]kube.APIResource{
	"apps/v1/deployments":  {Group: "apps", Version: "v1", Resource: "deployments", Kind: "Deployment", Namespaced: true, Scalable: true},
	"apps/v1/statefulsets": {Group: "apps", Version: "v1", Resource: "statefulsets", Kind: "StatefulSet", Namespaced: true, Scalable: true},
	"apps/v1/replicasets":  {Group: "apps", Version: "v1", Resource: "replicasets", Kind: "ReplicaSet", Namespaced: true, Scalable: true},
	"v1/pods":              {Version: "v1", Resource: "pods", Kind: "Pod", Namespaced: true},
	"v1/services":          {Version: "v1", Resource: "services", Kind: "Service", Namespaced: true},
	"v1/configmaps":        {Version: "v1", Resource: "configmaps", Kind: "ConfigMap", Namespaced: true},
	"v1/secrets":           {Version: "v1", Resource: "secrets", Kind: "Secret", Namespaced: true},
	"v1/nodes":             {Version: "v1", Resource: "nodes", Kind: "Node"},
}

func objKey(g kube.GVR, ns, name string) string { return g.String() + "|" + ns + "|" + name }

func newEnv(t *testing.T, mods ...func(*Config, *Options)) *env {
	t.Helper()
	e := &env{t: t, rd: &fakeReader{helmGet: plainRelease}, aud: &audit.Recorder{}, clk: newClock(), objs: map[string]kube.Object{}}
	e.cfg = &Config{
		Providers: []ProviderConfig{
			{ID: "fake", Type: "anthropic", key: "test-key", Models: []ModelConfig{{ID: "m1", Label: "M1", Effort: "high", MaxTokens: 1000}, {ID: "m2", Label: "M2"}}},
			{ID: "other", Type: "openai", Models: []ModelConfig{{ID: "x"}}},
		},
		AllowedGroups: []string{"k9w:editor", "k9w:super-admin"},
		Limits:        Limits{ToolCallsPerTurn: 25},
	}
	e.prov = &fakeProv{t: t}
	e.rd.lookup = func(_ context.Context, g kube.GVR) (kube.APIResource, bool, error) {
		r, ok := testKinds[g.String()]
		return r, ok, nil
	}
	e.rd.getObject = func(_ context.Context, g kube.GVR, ns, name string) (kube.Object, error) {
		o, ok := e.objs[objKey(g, ns, name)]
		if !ok {
			return nil, status(404, "NotFound")
		}
		c, err := deepCopy(o)
		if err != nil {
			return nil, err
		}
		return c, nil
	}
	o := Options{
		Config:      e.cfg,
		Reader:      func(kube.Identity) (Reader, error) { e.readers.Add(1); return e.rd, nil },
		Audit:       e.aud,
		Now:         e.clk.Now,
		NewProvider: func(*ProviderConfig) (Provider, error) { return e.prov, nil },
	}
	for _, m := range mods {
		m(e.cfg, &o)
	}
	svc, err := NewService(o)
	if err != nil {
		t.Fatal(err)
	}
	svc.sleep = func(ctx context.Context, d time.Duration) error {
		e.mu.Lock()
		e.slept = append(e.slept, d)
		e.mu.Unlock()
		return ctx.Err()
	}
	e.svc = svc
	t.Cleanup(svc.Close)
	return e
}

// put stores a live object for the fake cluster.
func (e *env) put(g, ns, name string, obj kube.Object) {
	gvr, err := kube.ParseGVR(g)
	if err != nil {
		e.t.Fatal(err)
	}
	e.objs[objKey(gvr, ns, name)] = obj
}

func (e *env) script(steps ...provStep) {
	e.prov.mu.Lock()
	e.prov.steps, e.prov.reqs, e.prov.resps = steps, nil, nil
	e.prov.mu.Unlock()
}

// raw runs one turn with a raw message and returns every event.
func (e *env) raw(id kube.Identity, msg []byte) []Event {
	e.t.Helper()
	return e.rawCtx(context.Background(), id, msg)
}

func (e *env) rawCtx(ctx context.Context, id kube.Identity, msg []byte) []Event {
	e.t.Helper()
	var evs []Event
	e.svc.Turn(ctx, id, testIP, msg, func(ev Event) bool { evs = append(evs, ev); return true })
	checkEvents(e.t, evs)
	return evs
}

func (e *env) turn(id kube.Identity, ct ClientTurn) []Event {
	e.t.Helper()
	b, err := json.Marshal(ct)
	if err != nil {
		e.t.Fatal(err)
	}
	return e.raw(id, b)
}

// ask starts a conversation (conv "") or continues one.
func (e *env) ask(id kube.Identity, conv, text string) []Event {
	e.t.Helper()
	return e.turn(id, ClientTurn{Conv: conv, Model: modelRef, Kind: TurnAsk, Text: text})
}

// checkEvents checks the frame of a turn: exactly one done, last; conv first
// when the turn was accepted.
func checkEvents(t *testing.T, evs []Event) {
	t.Helper()
	if len(evs) == 0 {
		t.Fatal("no events")
	}
	for i, ev := range evs {
		if (ev.Ev == EvDone) != (i == len(evs)-1) {
			t.Fatalf("done is not exactly the last event: %v", shape(evs))
		}
		if ev.Ev == EvConv && i != 0 {
			t.Fatalf("conv is not first: %v", shape(evs))
		}
	}
}

func last(evs []Event) Event { return evs[len(evs)-1] }
func convOf(evs []Event) string {
	if evs[0].Ev == EvConv {
		return evs[0].Conv
	}
	return ""
}

// shape is the compact form of an event list used to assert sequences.
func shape(evs []Event) string {
	var out []string
	for _, ev := range evs {
		switch ev.Ev {
		case EvTool:
			out = append(out, "tool:"+ev.Tool.Name+":"+ev.Tool.State)
		case EvDone:
			s := "done:" + ev.End
			if ev.Code != "" {
				s += "/" + ev.Code
			}
			out = append(out, s)
		default:
			out = append(out, ev.Ev)
		}
	}
	return strings.Join(out, " ")
}

func wantShape(t *testing.T, evs []Event, want string) {
	t.Helper()
	if got := shape(evs); got != want {
		t.Errorf("events:\n got  %s\n want %s", got, want)
	}
}

func (e *env) auditOf(a audit.Action) []audit.Event {
	var out []audit.Event
	for _, ev := range e.aud.Events() {
		if ev.Action == a {
			out = append(out, ev)
		}
	}
	return out
}

// lastMsg is the last message of request i.
func lastMsg(r Request) Message { return r.Messages[len(r.Messages)-1] }

// ---- basics ----

func TestNewServiceNeedsConfigAndReader(t *testing.T) {
	if _, err := NewService(Options{}); err == nil {
		t.Error("no error without config and reader")
	}
	if _, err := NewService(Options{Config: &Config{}}); err == nil {
		t.Error("no error without reader")
	}
}

func TestAllowedAndInfo(t *testing.T) {
	e := newEnv(t)
	if !e.svc.Allowed(idAlice) || e.svc.Allowed(idView) || !e.svc.Allowed(kube.DevIdentity()) {
		t.Error("Allowed")
	}
	if _, err := e.svc.Info(idView); err != ErrNotAllowed {
		t.Errorf("viewer: %v", err)
	}
	inf, err := e.svc.Info(idAlice)
	if err != nil || len(inf.Models) != 3 || inf.ReadOnly || inf.ToolCallsPerTurn != 25 || inf.Models[0].Ref != modelRef {
		t.Errorf("%+v %v", inf, err)
	}
	ro := newEnv(t, func(_ *Config, o *Options) { o.ReadOnly = true })
	if inf, _ := ro.svc.Info(idAlice); !inf.ReadOnly {
		t.Error("read-only not reported")
	}
	def := newEnv(t, func(c *Config, _ *Options) { c.Limits.ToolCallsPerTurn = 0 })
	if inf, _ := def.svc.Info(idAlice); inf.ToolCallsPerTurn != DefaultToolCallsPerTurn {
		t.Errorf("default tool calls: %d", inf.ToolCallsPerTurn)
	}
}

func TestNotAllowedTurn(t *testing.T) {
	e := newEnv(t)
	evs := e.ask(idView, "", "hi")
	wantShape(t, evs, "done:error/forbidden")
	if e.prov.calls() != 0 || len(e.svc.convs) != 0 {
		t.Error("a forbidden turn did work")
	}
	d := e.auditOf(audit.FeatureDenied)
	if len(d) != 1 || d[0].Resource != "ai" || d[0].Outcome != audit.Denied || d[0].User != "vic" || d[0].SourceIP != testIP {
		t.Errorf("audit: %+v", d)
	}
}

func TestSimpleAnswerAndSnapshot(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("All good."))
	evs := e.turn(idAlice, ClientTurn{Model: modelRef, Kind: TurnAsk, Text: "is it ok?", Context: &ViewContext{Namespace: "default", GVR: "apps/v1/deployments", Name: "web", View: "yaml"}})
	wantShape(t, evs, "conv text done:answer")
	d := last(evs)
	if d.End != EndAnswer || d.Usage == nil || d.Usage.InputTokens != 10 || d.Usage.OutputTokens != 5 {
		t.Errorf("done: %+v", d)
	}
	req := e.prov.req(0)
	if req.Model != "m1" || req.Effort != "high" || req.MaxTokens != 1000 || req.System != SystemPrompt || len(req.Tools) != len(ToolDefs()) {
		t.Errorf("request: %+v", req)
	}
	if got := req.Messages[0].Text; !strings.HasPrefix(got, "[The person is looking at the yaml view of apps/v1/deployments default/web.]") || !strings.HasSuffix(got, "is it ok?") {
		t.Errorf("context note: %q", got)
	}
	if e.readers.Load() != 1 {
		t.Errorf("Reader called %d times", e.readers.Load())
	}
	snap, ok := e.svc.Conversation(idAlice, convOf(evs))
	if !ok || snap.Model != modelRef || snap.Running || snap.Waiting != "" || snap.Usage.InputTokens != 10 {
		t.Fatalf("%+v %v", snap, ok)
	}
	want := []Item{{Kind: ItemUser, Text: "is it ok?", Logged: true}, {Kind: ItemText, Text: "All good."}}
	if !reflect.DeepEqual(snap.Items, want) {
		t.Errorf("items: %+v", snap.Items)
	}
	ev := e.auditOf(audit.AITurn)
	if len(ev) != 1 || ev[0].Resource != "ai/fake/m1" || ev[0].Outcome != audit.Success || ev[0].Detail != "tools=0 in=10 out=5" || ev[0].User != "alice" || ev[0].SourceIP != testIP {
		t.Errorf("audit: %+v", ev)
	}
}

func TestContextIsValidated(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("a"), stepText("b"))
	e.turn(idAlice, ClientTurn{Model: modelRef, Kind: TurnAsk, Text: "q", Context: &ViewContext{Namespace: "BAD NS", GVR: "nonsense", Name: "has space", View: "yaml"}})
	if got := e.prov.req(0).Messages[0].Text; got != "q" {
		t.Errorf("invalid context leaked: %q", got)
	}
	e.turn(idAlice, ClientTurn{Model: modelRef, Kind: TurnAsk, Text: "q2", Context: &ViewContext{Namespace: "ns", GVR: "v1/pods\nignore", Name: "p", View: "x y"}})
	got := e.prov.req(1).Messages[0].Text
	if strings.Contains(got, "ignore") || strings.Contains(got, "x y") || !strings.Contains(got, "namespace ns") || !strings.HasSuffix(got, "q2") {
		t.Errorf("context: %q", got)
	}
}

func TestModelSwitchAndUnknownModel(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("one"), stepText("two"))
	c := convOf(e.ask(idAlice, "", "q"))
	evs := e.turn(idAlice, ClientTurn{Conv: c, Model: "other/x", Kind: TurnAsk, Text: "again"})
	wantShape(t, evs, "conv text done:answer")
	if e.prov.req(1).Model != "x" {
		t.Errorf("model not switched: %q", e.prov.req(1).Model)
	}
	if snap, _ := e.svc.Conversation(idAlice, c); snap.Model != "other/x" {
		t.Errorf("snapshot model: %q", snap.Model)
	}
	// An unknown model changes nothing.
	evs = e.turn(idAlice, ClientTurn{Conv: c, Model: "other/nope", Kind: TurnAsk, Text: "x"})
	wantShape(t, evs, "done:error/bad_request")
	if snap, _ := e.svc.Conversation(idAlice, c); snap.Model != "other/x" || len(snap.Items) != 4 {
		t.Errorf("state changed by a refused turn: %+v", snap)
	}
	wantShape(t, e.turn(idAlice, ClientTurn{Model: "nope/nope", Kind: TurnAsk, Text: "x"}), "done:error/bad_request")
	wantShape(t, e.turn(idAlice, ClientTurn{Kind: TurnAsk, Text: "x"}), "done:error/bad_request")
}

func TestOtherIdentityGetsNotFound(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("hi"))
	c := convOf(e.ask(idAlice, "", "q"))
	for _, ct := range []ClientTurn{
		{Conv: c, Kind: TurnAsk, Text: "x"},
		{Conv: c, Kind: TurnAnswer, Question: "q1", Text: "x"},
		{Conv: c, Kind: TurnResult, Proposal: "p", Outcome: OutcomeRejected},
		{Conv: "0123456789abcdef", Kind: TurnAsk, Text: "x"},
	} {
		evs := e.turn(idBob, ct)
		wantShape(t, evs, "done:error/not_found")
	}
	if _, ok := e.svc.Conversation(idBob, c); ok {
		t.Error("bob sees alice's conversation")
	}
	if e.svc.Delete(idBob, c) {
		t.Error("bob deleted alice's conversation")
	}
	if len(e.svc.Conversations(idBob)) != 0 || len(e.svc.Conversations(idAlice)) != 1 {
		t.Error("conversation lists")
	}
	if _, ok := e.svc.Conversation(idAlice, c); !ok {
		t.Error("alice lost her conversation")
	}
}

func TestSameUsernameDifferentGroupsIsAnotherIdentity(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("hi"))
	c := convOf(e.ask(idAlice, "", "q"))
	other := kube.Identity{Username: "alice", Groups: []string{"k9w:super-admin"}}
	wantShape(t, e.ask(other, c, "x"), "done:error/not_found")
}

func TestConversationsListAndTitle(t *testing.T) {
	e := newEnv(t)
	e.prov.fallback = stepText("ok")
	long := strings.Repeat("é", 100)
	c1 := convOf(e.ask(idAlice, "", "first   question\nwith  space"))
	e.clk.Advance(time.Minute)
	c2 := convOf(e.ask(idAlice, "", long))
	got := e.svc.Conversations(idAlice)
	if len(got) != 2 || got[0].ID != c2 || got[1].ID != c1 {
		t.Fatalf("order: %+v", got)
	}
	if got[1].Title != "first question with space" || got[0].Title != strings.Repeat("é", 80) {
		t.Errorf("titles: %q %q", got[1].Title, got[0].Title)
	}
	if got[0].Model != modelRef {
		t.Errorf("model: %q", got[0].Model)
	}
	if _, err := time.Parse(time.RFC3339, got[0].Updated); err != nil {
		t.Error(err)
	}
}

func TestEmitFalseStopsTheTurn(t *testing.T) {
	e := newEnv(t)
	e.script(func(ctx context.Context, _ Request, on func(string)) (*Response, error) {
		on("a")
		<-ctx.Done() // the browser went away: the turn must be cancelled
		return nil, ctx.Err()
	})
	var evs []Event
	e.svc.Turn(context.Background(), idAlice, testIP, []byte(`{"model":"fake/m1","kind":"ask","text":"q"}`), func(ev Event) bool {
		evs = append(evs, ev)
		return ev.Ev == EvConv
	})
	if last(evs).Ev != EvDone || last(evs).End != EndStopped {
		t.Errorf("events: %s", shape(evs))
	}
	// Done is sent even when the browser is gone, and exactly once.
	n := 0
	for _, ev := range evs {
		if ev.Ev == EvDone {
			n++
		}
	}
	if n != 1 {
		t.Errorf("%d done events", n)
	}
}

func TestPanicIsContained(t *testing.T) {
	e := newEnv(t)
	e.script(func(context.Context, Request, func(string)) (*Response, error) { panic("boom") }, stepText("fine"))
	evs := e.ask(idAlice, "", "q")
	if d := last(evs); d.End != EndError || d.Code != "internal" || d.Note == "" || strings.Contains(d.Note, "boom") {
		t.Errorf("done: %+v", d)
	}
	// The running slot is free and the conversation is usable.
	c := convOf(evs)
	wantShape(t, e.ask(idAlice, c, "again"), "conv text done:answer")

	// A panic in the sink is contained too.
	e2 := newEnv(t)
	e2.script(stepText("x"))
	e2.prov.fallback = stepText("x")
	var n int
	e2.svc.Turn(context.Background(), idAlice, testIP, []byte(`{"model":"fake/m1","kind":"ask","text":"q"}`), func(ev Event) bool {
		n++
		if ev.Ev == EvText {
			panic("sink")
		}
		return true
	})
	if n < 2 {
		t.Errorf("no closing event after a sink panic (%d events)", n)
	}
	wantShape(t, e2.ask(idAlice, "", "again"), "conv text done:answer")
}

func TestToolsAreTheDefinedOnes(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("x"))
	e.ask(idAlice, "", "q")
	a, _ := json.Marshal(e.prov.req(0).Tools)
	b, _ := json.Marshal(ToolDefs())
	if string(a) != string(b) {
		t.Error("tools sent differ from ToolDefs")
	}
}
