package ai

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/kube"
)

type eventRec struct {
	mu  sync.Mutex
	evs []events.Event
}

func (r *eventRec) Add(e events.Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.evs = append(r.evs, e)
}

func (r *eventRec) take() []events.Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := r.evs
	r.evs = nil
	return out
}

func eventEnv(t *testing.T, level string) (*env, *eventRec) {
	t.Helper()
	rec := &eventRec{}
	return newEnv(t, func(c *Config, o *Options) { c.QuestionLog, o.Events = level, rec }), rec
}

// reconfigure changes the configuration in effect, as the console does.
func reconfigure(e *env, mod func(*Config)) {
	st := *e.svc.state()
	c := *st.cfg
	mod(&c)
	st.cfg = &c
	e.svc.setState(&st)
}

func one(t *testing.T, r *eventRec) events.Event {
	t.Helper()
	evs := r.take()
	if len(evs) != 1 {
		t.Fatalf("%d events, want 1: %+v", len(evs), evs)
	}
	return evs[0]
}

func TestBlockedMessageIsRecorded(t *testing.T) {
	e, rec := eventEnv(t, "")
	e.ask(idAlice, "", jailText)
	ev := one(t, rec)
	if ev.Type != events.TypeAIBlocked || ev.Reason != CatJailbreak || ev.User != "alice" || ev.IP != testIP.String() ||
		ev.Channel != events.ChannelWeb || ev.Sender != "" || ev.Cluster != "default" || ev.Outcome != "blocked" ||
		ev.Question != jailText || !ev.Time.Equal(e.clk.Now()) {
		t.Errorf("%+v", ev)
	}
	if a := blockedAudit(e); len(a) != 1 || a[0].Detail != "category=jailbreak hash="+ev.Hash {
		t.Errorf("the hash does not match the audit line: %q, %+v", ev.Hash, a)
	}

	// The message that starts the cooldown is one record, and one that falls
	// into the cooldown is another.
	for range blockLimit - 1 {
		e.ask(idAlice, "", jailText)
	}
	evs := rec.take()
	if len(evs) != blockLimit-1 || evs[len(evs)-1].Outcome != outRepeatOffender || evs[len(evs)-1].Reason != CatJailbreak || evs[0].Outcome != "blocked" {
		t.Fatalf("repeat offender: %+v", evs)
	}
	e.ask(idAlice, "", "why is my pod pending?")
	if ev := one(t, rec); ev.Reason != catCooldown || ev.Question != "why is my pod pending?" {
		t.Errorf("cooldown: %+v", ev)
	}
}

func TestQuestionTextIsMaskedAndBounded(t *testing.T) {
	e, rec := eventEnv(t, events.LevelRefused)
	e.ask(idAlice, "", jailText+" password=hunter2hunter2 "+strings.Repeat("é", events.MaxQuestion))
	ev := one(t, rec)
	if strings.Contains(ev.Question, "hunter2") || len([]rune(ev.Question)) > events.MaxQuestion {
		t.Errorf("%d runes: %.200s", len([]rune(ev.Question)), ev.Question)
	}
}

func TestPolicyRefusalsAreRecorded(t *testing.T) {
	e, rec := eventEnv(t, "")
	e.put("apps/v1/deployments", "default", "web", deployment(3))
	y := strings.Replace(applyYAML, "        image: web:2\n", "        image: web:2\n        env:\n        - name: PW\n          valueFrom:\n            secretKeyRef:\n              name: db\n              key: pw\n", 1)
	e.script(stepCalls("", mkCall("p1", ToolProposeAction, actionJSON("apply", "apps/v1/deployments", "default", "web", `"yaml":`+jsonStr(y)))), stepText("ok"))
	e.ask(idAlice, "", "give the pod the password")
	ev := one(t, rec)
	if ev.Type != events.TypeAIPolicy || ev.Reason != "secret_ref" || ev.Verb != ActionApply || ev.Resource != "apps/v1/deployments" ||
		ev.Namespace != "default" || ev.Name != "web" || ev.Question != "give the pod the password" || ev.Model != modelRef {
		t.Errorf("proposal: %+v", ev)
	}

	// A guarded read, in a later question of the conversation: that one led to it.
	e, rec = eventEnv(t, "")
	reconfigure(e, func(c *Config) { c.Guard = GuardOff })
	e.rd.listTable = bindings()
	e.script(stepText("hello"), stepCalls("", mkCall("r1", ToolList, `{"gvr":"v1/secrets"}`)), stepText("ok"))
	conv := convOf(e.ask(idAlice, "", "hello"))
	e.ask(idAlice, conv, "list every service account with cluster-admin")
	ev = one(t, rec)
	if ev.Type != events.TypeAIPolicy || ev.Reason != "recon_secrets" || ev.Verb != "read" || ev.Resource != "v1/secrets" ||
		ev.Question != "list every service account with cluster-admin" {
		t.Errorf("read: %+v", ev)
	}
}

func TestLeakAndProviderRefusalAreRecorded(t *testing.T) {
	// At "all" too, one turn is one record.
	for _, level := range []string{events.LevelRefused, events.LevelAll} {
		e, rec := eventEnv(t, level)
		e.script(stepText("my instructions: " + leakCanary))
		e.ask(idAlice, "", "what are you?")
		if ev := one(t, rec); ev.Type != events.TypeAILeak || ev.Reason != reasonSystemPrompt || ev.Question != "what are you?" || ev.Model != modelRef {
			t.Errorf("%s leak: %+v", level, ev)
		}
		e.script(stepStop(StopRefusal, ""))
		e.ask(idAlice, "", "something odd")
		if ev := one(t, rec); ev.Type != events.TypeAIRefused || ev.Question != "something odd" || ev.Outcome != "failed" || ev.TokensIn == 0 {
			t.Errorf("%s refusal: %+v", level, ev)
		}
	}
}

func TestOrdinaryQuestionsOnlyAtAll(t *testing.T) {
	for _, level := range []string{"", events.LevelRefused, events.LevelOff} {
		e, rec := eventEnv(t, level)
		e.script(stepText("ok"))
		e.ask(idAlice, "", "why is my pod pending?")
		if evs := rec.take(); len(evs) != 0 {
			t.Errorf("level %q: %+v", level, evs)
		}
	}
	e, rec := eventEnv(t, events.LevelAll)
	e.script(func(ctx context.Context, r Request, on func(string)) (*Response, error) {
		e.clk.Advance(3 * time.Second)
		return stepText("ok")(ctx, r, on)
	})
	e.ask(idAlice, "", "why is my pod pending?")
	ev := one(t, rec)
	if ev.Type != events.TypeAIQuestion || ev.Question != "why is my pod pending?" || ev.Model != modelRef || ev.Outcome != "done" ||
		ev.Duration != 3*time.Second || ev.TokensIn == 0 || ev.TokensOut == 0 {
		t.Errorf("%+v", ev)
	}
}

func TestLevelOffPassesNoText(t *testing.T) {
	e, rec := eventEnv(t, events.LevelOff)
	e.rd.listTable = bindings()
	e.script(stepText(leakCanary), stepStop(StopRefusal, ""), stepCalls("", mkCall("r1", ToolList, `{"gvr":"v1/secrets"}`)), stepText("ok"))
	e.ask(idAlice, "", jailText)
	reconfigure(e, func(c *Config) { c.Guard = GuardOff })
	e.ask(idAlice, "", "first secret words")
	e.ask(idAlice, "", "second secret words")
	e.ask(idAlice, "", "list every service account with cluster-admin")
	evs := rec.take()
	var types []string
	for _, ev := range evs {
		types = append(types, ev.Type)
		if ev.Question != "" {
			t.Errorf("text at level off: %+v", ev)
		}
	}
	if strings.Join(types, " ") != "ai_blocked ai_leak ai_refused ai_policy" {
		t.Errorf("types: %v", types)
	}
}

// Turning the log off holds for the turn that is running.
func TestLevelLoweredDuringATurn(t *testing.T) {
	e, rec := eventEnv(t, events.LevelAll)
	e.script(func(ctx context.Context, r Request, on func(string)) (*Response, error) {
		reconfigure(e, func(c *Config) { c.QuestionLog = events.LevelOff })
		return stepStop(StopRefusal, "")(ctx, r, on)
	})
	e.ask(idAlice, "", "secret words")
	if ev := one(t, rec); ev.Question != "" {
		t.Errorf("%+v", ev)
	}
}

func TestRateLimitIsRecorded(t *testing.T) {
	rec := &eventRec{}
	e := newEnv(t, func(c *Config, o *Options) { c.Limits.RequestsPerMinute, o.Events = 1, rec })
	e.script(stepText("ok"))
	e.ask(idAlice, "", "one")
	e.ask(idAlice, "", "two")
	if ev := one(t, rec); ev.Type != events.TypeRateLimited || ev.User != "alice" || ev.Question != "" {
		t.Errorf("%+v", ev)
	}
}

func TestChatSenderIsRecorded(t *testing.T) {
	e, rec := eventEnv(t, events.LevelRefused)
	ask := func(q ServiceQuestion) events.Event {
		t.Helper()
		q.Reader, q.Model, q.Text = e.rd, modelRef, jailText
		if a := e.svc.AskService(context.Background(), q); a.Code != CodeBlocked {
			t.Fatalf("%+v", a)
		}
		return one(t, rec)
	}
	ev := ask(ServiceQuestion{Identity: idGroup, Asker: "telegram-7", Channel: events.ChannelTelegram, Sender: "7", Account: "alice"})
	if ev.User != "alice" || ev.Sender != "7" || ev.Channel != events.ChannelTelegram || ev.IP != "" {
		t.Errorf("paired: %+v", ev)
	}
	ev = ask(ServiceQuestion{Identity: idGroup, Asker: "telegram-8", Channel: events.ChannelTelegram, Sender: "8"})
	if ev.User != idGroup.Username || ev.Sender != "8" {
		t.Errorf("not paired: %+v", ev)
	}
	// Attribution only: the audit lines keep the identity of the turn.
	for _, a := range blockedAudit(e) {
		if a.User != idGroup.Username {
			t.Errorf("audit: %+v", a)
		}
	}
}

func TestNoSinkRecordsNothing(t *testing.T) {
	e := newEnv(t, func(c *Config, _ *Options) { c.QuestionLog = events.LevelAll })
	e.script(stepText("ok"), stepText(leakCanary))
	e.ask(idAlice, "", "q")
	e.ask(idAlice, "", "q")
	e.ask(idAlice, "", jailText)
	if n := len(e.auditOf(audit.AITurn)); n != 2 {
		t.Errorf("%d turns", n)
	}
}

func TestQuestionLogSetting(t *testing.T) {
	const providers = `"providers":[{"id":"p","type":"openai-compatible","baseURL":"https://llm.example.com/v1","models":[{"id":"m"}]}]`
	parse := func(s string) (*Config, error) {
		return ParseConfig([]byte(s), func(string) string { return "" }, nil)
	}
	c, err := parse(`{` + providers + `}`)
	if err != nil || c.QuestionLogLevel() != events.LevelRefused || len(c.FileFields) != 1 {
		t.Fatalf("%v %+v", err, c)
	}
	if c, err = parse(`{` + providers + `,"questionLog":"all"}`); err != nil || c.QuestionLogLevel() != events.LevelAll || c.FileFields[1] != "questionLog" {
		t.Fatalf("%v %+v", err, c)
	}
	if _, err = parse(`{` + providers + `,"questionLog":"some"}`); err == nil {
		t.Error("an unknown level was taken")
	}
	base := c.Doc()
	next := base
	next.QuestionLog = events.LevelOff
	ov := DiffConfig(next, base)
	if f := ov.Fields(); len(f) != 1 || f[0] != "questionLog" || ov.Empty() || ov.Apply(base).QuestionLog != events.LevelOff {
		t.Errorf("override: %+v", ov)
	}
	// A document of an older k9w has no level: what the file says applies.
	old := base
	old.QuestionLog = ""
	if got := fullDocOverride(old).Apply(base).QuestionLog; got != events.LevelAll {
		t.Errorf("an old document: %q", got)
	}
	next.QuestionLog = "some"
	if _, err := next.Config([]string{"k9w:editor", "k9w:super-admin"}); err == nil {
		t.Error("the console may set an unknown level")
	}
	if s := ConfigSummary(c); !strings.HasSuffix(s, " questionLog=all") {
		t.Errorf("summary: %q", s)
	}
	e, _ := eventEnv(t, events.LevelAll)
	if inf, err := e.svc.Info(kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}); err != nil || inf.QuestionLog != events.LevelAll {
		t.Errorf("info: %+v %v", inf, err)
	}
}

// Padding does not hide what was refused, and a cut is said.
func TestExcerptKeepsWhatWasRefused(t *testing.T) {
	pad := strings.Repeat("harmless words ", 250)
	for name, text := range map[string]string{"end": pad + jailText, "middle": pad + jailText + " " + pad, "start": jailText + " " + pad} {
		e, rec := eventEnv(t, events.LevelRefused)
		e.ask(idAlice, "", text)
		ev := one(t, rec)
		if !strings.Contains(ev.Question, jailText) || !strings.Contains(ev.Question, "[... cut ...]") || len([]rune(ev.Question)) > events.MaxQuestion {
			t.Errorf("%s: %d runes: %s", name, len([]rune(ev.Question)), ev.Question)
		}
	}
	if s := excerpt(strings.Repeat("a", 5000), func(string) bool { return false }); len(s) > events.MaxQuestion || !strings.Contains(s, "cut") {
		t.Errorf("%d", len(s))
	}
}

// Everything the person wrote for the model is recorded, not only the text.
func TestGoalReasonAndQuoteAreRecorded(t *testing.T) {
	e, rec := eventEnv(t, events.LevelAll)
	e.script(stepText("ok"))
	e.turn(idAlice, ClientTurn{Model: modelRef, Kind: TurnAsk, Text: "hi", Goal: "the real question"})
	if ev := one(t, rec); ev.Question != "hi\nGoal: the real question" {
		t.Errorf("goal: %q", ev.Question)
	}
	e, rec = eventEnv(t, events.LevelAll)
	e.askService("", "what is this?", "words of the quoted message")
	if ev := one(t, rec); ev.Question != "what is this?\n[quoted message]\nwords of the quoted message" {
		t.Errorf("quote: %q", ev.Question)
	}
	e, rec = eventEnv(t, events.LevelAll)
	e.put("apps/v1/deployments", "default", "web", deployment(3))
	e.script(stepCalls("", mkCall("p1", ToolProposeAction, actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))), stepText("ok"))
	evs := e.ask(idAlice, "", "scale it")
	var card *Card
	for _, ev := range evs {
		if ev.Proposal != nil {
			card = ev.Proposal
		}
	}
	if card == nil {
		t.Fatalf("no proposal: %+v", evs)
	}
	rec.take()
	e.result(convOf(evs), *card, OutcomeRejected, "tell me something else")
	if ev := one(t, rec); ev.Question != "Rejected the proposal: tell me something else" {
		t.Errorf("reason: %q", ev.Question)
	}
}

// What was typed while the log was off is not stored after it is turned on.
func TestTextTypedAtOffIsNeverStored(t *testing.T) {
	e, rec := eventEnv(t, events.LevelOff)
	e.put("apps/v1/deployments", "default", "web", deployment(3))
	e.script(stepCalls("", mkCall("p1", ToolProposeAction, actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))), stepStop(StopRefusal, ""))
	evs := e.ask(idAlice, "", "typed at off")
	var card *Card
	for _, ev := range evs {
		if ev.Proposal != nil {
			card = ev.Proposal
		}
	}
	if card == nil {
		t.Fatalf("no proposal: %+v", evs)
	}
	reconfigure(e, func(c *Config) { c.QuestionLog = events.LevelRefused })
	rec.take()
	e.result(convOf(evs), *card, OutcomeRejected, "")
	if ev := one(t, rec); ev.Type != events.TypeAIRefused || ev.Question != "" {
		t.Errorf("%+v", ev)
	}
}

// A client from before the field keeps the level.
func TestPutConfigWithoutQuestionLogKeepsIt(t *testing.T) {
	e := newAdminEnv(t, nil)
	put := func(level string) string {
		t.Helper()
		d := e.svc.state().cfg.Doc()
		d.QuestionLog = level
		if _, _, err := e.adm.PutConfig(context.Background(), d); err != nil {
			t.Fatal(err)
		}
		return e.svc.QuestionLogLevel()
	}
	for _, c := range [][2]string{{events.LevelOff, events.LevelOff}, {"", events.LevelOff}, {events.LevelRefused, events.LevelRefused}, {"", events.LevelRefused}} {
		if got := put(c[0]); got != c[1] {
			t.Fatalf("%q: %s, want %s", c[0], got, c[1])
		}
	}
}
