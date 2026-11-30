package ai

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

func resultMsg(callID, content string) Message {
	return Message{Role: RoleUser, ToolResults: []ToolResult{{CallID: callID, Content: content}}}
}

func callMsg(id, name, input string) Message {
	return Message{Role: RoleAssistant, ToolCalls: []ToolCall{mkCall(id, name, input)}}
}

func TestElideOldKeepsLatestAndPeopleAnswers(t *testing.T) {
	big := strings.Repeat("x", 500)
	msgs := []Message{
		{Role: RoleUser, Text: "q"},
		callMsg("a", ToolLogs, `{"pod":"api"}`), resultMsg("a", big),
		callMsg("b", ToolAskUser, `{"question":"?"}`), resultMsg("b", "The person answered:\n"+big),
		callMsg("c", ToolList, `{}`), resultMsg("c", big),
		callMsg("d", ToolList, `{"gvr":"v1/pods"}`), resultMsg("d", big),
	}
	out := elideOld(msgs, 2)
	if got := out[2].ToolResults[0].Content; !strings.HasPrefix(got, `(earlier result of logs {"pod":"api"}, 500 bytes, elided; call the tool again if you need it)`) {
		t.Errorf("old result: %q", got)
	}
	if out[4].ToolResults[0].Content != msgs[4].ToolResults[0].Content {
		t.Error("the person's answer was elided")
	}
	if out[6].ToolResults[0].Content != big || out[8].ToolResults[0].Content != big {
		t.Error("the latest results must stay in full")
	}
	if msgs[2].ToolResults[0].Content != big {
		t.Error("the stored history was changed")
	}
	if same := elideOld(msgs, 10); same[2].ToolResults[0].Content != big {
		t.Error("nothing to elide when fewer than keep")
	}
	// A result smaller than its stub stays.
	small := []Message{callMsg("s", ToolList, `{}`), resultMsg("s", "ok"), callMsg("t", ToolList, `{}`), resultMsg("t", big)}
	if elideOld(small, 1)[1].ToolResults[0].Content != "ok" {
		t.Error("a tiny result was replaced by a longer stub")
	}
}

func TestEstimateTokens(t *testing.T) {
	if got := estimateTokens("", nil, nil); got != 0 {
		t.Errorf("empty: %d", got)
	}
	msgs := []Message{{Role: RoleUser, Text: strings.Repeat("a", 400)}}
	// 400 bytes plus 16 of envelope, rounded up at 4 bytes per token.
	if got := estimateTokens("", nil, msgs); got != 104 {
		t.Errorf("text: %d", got)
	}
	withSys := estimateTokens(strings.Repeat("s", 40), []ToolDef{{Name: "n", Description: "dddd", Schema: json.RawMessage(`{}`)}}, msgs)
	if withSys <= 104+10 {
		t.Errorf("system and tools are counted: %d", withSys)
	}
	raw := []Message{{Role: RoleAssistant, Text: "dup", Raw: json.RawMessage(strings.Repeat("r", 40))}}
	if got := estimateTokens("", nil, raw); got != 14 {
		t.Errorf("raw replaces text: %d", got)
	}
}

func TestContextSettings(t *testing.T) {
	var m *ModelConfig
	if m.contextLimit() != DefaultContextTokens || (&ModelConfig{}).contextLimit() != DefaultContextTokens || (&ModelConfig{ContextTokens: 9000}).contextLimit() != 9000 {
		t.Error("contextLimit")
	}
	c := &Config{}
	if c.compactPct() != 75 || c.keepResults() != 6 {
		t.Errorf("defaults: %d %d", c.compactPct(), c.keepResults())
	}
	c.Limits.CompactAt, c.Limits.KeepToolResults = 60, 3
	if c.compactPct() != 60 || c.keepResults() != 3 {
		t.Errorf("set: %d %d", c.compactPct(), c.keepResults())
	}
}

func TestCompactCut(t *testing.T) {
	h := []Message{
		{Role: RoleUser, Text: "q1"}, {Role: RoleAssistant, Text: "a1"},
		{Role: RoleUser, Text: "q2"}, callMsg("x", ToolList, `{}`), resultMsg("x", "r"), {Role: RoleAssistant, Text: "a2"},
		{Role: RoleUser, Text: "q3"}, {Role: RoleAssistant, Text: "a3"},
	}
	if got := compactCut(h, 2); got != 2 {
		t.Errorf("cut keeping 2 questions: %d", got)
	}
	if got := compactCut(h, 1); got != 6 {
		t.Errorf("cut keeping 1: %d", got)
	}
	if got := compactCut(h[:4], 2); got != 0 {
		t.Errorf("two questions leave nothing to summarise: %d", got)
	}
}

// longQ is a question of about n bytes that starts with tag.
func longQ(tag string, n int) string {
	return tag + " " + strings.Repeat("why does the pod fail? ", n/23)
}

func smallCtx(c *Config, _ *Options) { c.Providers[0].Models[0].ContextTokens = MinContextTokens }

func flat(msgs []Message) string {
	var b strings.Builder
	for _, m := range msgs {
		b.WriteString(m.Text)
		for _, r := range m.ToolResults {
			b.WriteString(r.Content)
		}
	}
	return b.String()
}

func TestAutoCompactionAndReuse(t *testing.T) {
	e := newEnv(t, smallCtx)
	const summary = "Conversation summary so far\n- Found: pod api-1 is in CrashLoopBackOff"
	e.script(
		stepText("a1"), stepText("a2"),
		stepText(summary), stepText("a3"), // the third question passes 75% of the window
		stepText("a4"),
	)
	evs := e.ask(idAlice, "", longQ("ALPHA", 3200))
	c := convOf(evs)
	e.ask(idAlice, c, longQ("BETA", 3200))
	evs = e.ask(idAlice, c, longQ("GAMMA", 3200))
	wantShape(t, evs, "conv sys text done:answer")
	if !strings.HasPrefix(evs[1].Text, "context compacted: ~") || !strings.Contains(evs[1].Text, " → ~") {
		t.Errorf("sys: %q", evs[1].Text)
	}
	d := last(evs)
	if d.Ctx == nil || d.Ctx.Max != MinContextTokens || d.Ctx.Used <= 0 {
		t.Errorf("ctx: %+v", d.Ctx)
	}

	// The summary call is a plain request with no tools that carries the old turn.
	sreq := e.prov.req(2)
	if len(sreq.Tools) != 0 || sreq.System != compactSystem || len(sreq.Messages) != 1 || !strings.Contains(sreq.Messages[0].Text, "ALPHA") {
		t.Errorf("summary request: tools=%d msgs=%d", len(sreq.Tools), len(sreq.Messages))
	}
	if strings.Contains(sreq.Messages[0].Text, "GAMMA") {
		t.Error("the current question must not be summarised")
	}
	// The third question is asked with the summary in place of the first.
	r3 := e.prov.req(3)
	if len(r3.Messages) != 5 || !strings.Contains(r3.Messages[0].Text, summary) || strings.Contains(flat(r3.Messages), "ALPHA") || !strings.Contains(flat(r3.Messages), "BETA") {
		t.Errorf("after compaction: %d messages, %q", len(r3.Messages), historyProblem(r3.Messages))
	}
	// A later turn reuses the stored summary and does not summarise again.
	e.ask(idAlice, c, "and now?")
	if e.prov.calls() != 5 {
		t.Errorf("calls: %d", e.prov.calls())
	}
	r4 := e.prov.req(4)
	if !strings.Contains(r4.Messages[0].Text, summary) || strings.Contains(flat(r4.Messages), "ALPHA") {
		t.Error("summary not reused")
	}
	// The transcript the person sees still holds every question.
	snap, _ := e.svc.Conversation(idAlice, c)
	var users, sys int
	for _, it := range snap.Items {
		switch it.Kind {
		case ItemUser:
			users++
		case ItemSys:
			sys++
		}
	}
	if users != 4 || sys != 1 || snap.Ctx == nil {
		t.Errorf("items: users=%d sys=%d ctx=%v", users, sys, snap.Ctx)
	}
	// What the summary covers left the stored history.
	e.svc.mu.Lock()
	cv := e.svc.convs[c]
	got, sum := len(cv.history), cv.memo
	e.svc.mu.Unlock()
	if sum != summary || got != 6 {
		t.Errorf("stored: %d messages, summary %q", got, sum)
	}
}

func TestManualCompact(t *testing.T) {
	e := newEnv(t)
	podsTable(e)
	e.script(
		stepCalls("", mkCall("c1", ToolList, listPods)), stepText("a1"),
		stepText("a2"), stepText("a3"),
		stepText("Conversation summary so far\n- pods listed"),
		stepText("a4"),
	)
	c := convOf(e.ask(idAlice, "", "first"))
	e.ask(idAlice, c, "second")
	e.ask(idAlice, c, "third")

	evs := e.turn(idAlice, ClientTurn{Conv: c, Kind: TurnCompact})
	wantShape(t, evs, "conv sys done:answer")
	if !strings.HasPrefix(evs[1].Text, "context compacted: ~") {
		t.Errorf("note: %q", evs[1].Text)
	}
	if last(evs).Ctx == nil {
		t.Error("no ctx on done")
	}
	e.ask(idAlice, c, "fourth")
	r := e.prov.req(5)
	all := flat(r.Messages)
	if !strings.Contains(all, "pods listed") || strings.Contains(all, "CrashLoopBackOff") || strings.Contains(all, "first") || !strings.Contains(all, "second") {
		t.Errorf("request after /compact: %q", all)
	}
	if p := historyProblem(r.Messages); p != "" {
		t.Error(p)
	}
	found := false
	for _, ev := range e.aud.Events() {
		if strings.HasPrefix(ev.Detail, "compact tools=") {
			found = true
		}
	}
	if !found {
		t.Error("no audit line for the compaction")
	}
}

func TestManualCompactNothingToDo(t *testing.T) {
	e := newEnv(t)
	e.script(stepText("a1"))
	c := convOf(e.ask(idAlice, "", "first"))
	evs := e.turn(idAlice, ClientTurn{Conv: c, Kind: TurnCompact})
	wantShape(t, evs, "conv sys done:answer")
	if !strings.Contains(evs[1].Text, "nothing to compact") || e.prov.calls() != 1 {
		t.Errorf("%q calls=%d", evs[1].Text, e.prov.calls())
	}
	// A compaction needs a conversation.
	if d := last(e.turn(idAlice, ClientTurn{Kind: TurnCompact})); d.End != EndError || d.Code != "bad_request" {
		t.Errorf("no conv: %+v", d)
	}
}

func TestCompactFailureFallsBack(t *testing.T) {
	e := newEnv(t, smallCtx)
	bad := func() provStep { return stepErr(&ProviderError{Code: "bad_request", Status: 400, Message: "no"}) }
	e.script(stepText("a1"), stepText("a2"), bad(), stepText("a3"), bad())
	c := convOf(e.ask(idAlice, "", longQ("ALPHA", 3200)))
	e.ask(idAlice, c, longQ("BETA", 3200))
	evs := e.ask(idAlice, c, longQ("GAMMA", 3200))
	wantShape(t, evs, "conv text done:answer") // the turn went on without a summary
	if !strings.Contains(flat(e.prov.req(3).Messages), "ALPHA") {
		t.Error("the history must stay whole when the summary fails")
	}
	d := last(e.turn(idAlice, ClientTurn{Conv: c, Kind: TurnCompact}))
	if d.End != EndError || d.Code != "provider" || !strings.Contains(d.Note, "could not be compacted") {
		t.Errorf("manual failure: %+v", d)
	}
}

func TestCompactSummaryWithTheCanaryIsDropped(t *testing.T) {
	e := newEnv(t, smallCtx)
	e.script(stepText("a1"), stepText("a2"), stepText("Conversation summary so far\n"+leakCanary), stepText("a3"))
	c := convOf(e.ask(idAlice, "", longQ("ALPHA", 3200)))
	e.ask(idAlice, c, longQ("BETA", 3200))
	e.ask(idAlice, c, longQ("GAMMA", 3200))
	e.svc.mu.Lock()
	memo := e.svc.convs[c].memo
	e.svc.mu.Unlock()
	if memo != "" {
		t.Errorf("a summary with the canary was kept: %q", memo)
	}
}

func TestOldResultsElidedInRequests(t *testing.T) {
	e := newEnv(t, func(c *Config, _ *Options) { c.Limits.KeepToolResults = 2 })
	rows := make([][]any, 30)
	for i := range rows {
		rows[i] = []any{"api-" + strings.Repeat("z", i+1), "CrashLoopBackOff"}
	}
	e.rd.listTable = func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) {
		return table([]string{"Name", "Status"}, rows...), nil
	}
	var steps []provStep
	for _, id := range []string{"ca", "cb", "cc", "cd"} {
		steps = append(steps, stepCalls("", mkCall(id, ToolList, listPods)))
	}
	steps = append(steps, stepText("done"))
	e.script(steps...)
	c := convOf(e.ask(idAlice, "", "look"))
	n := 0
	for _, m := range e.prov.req(4).Messages {
		for _, r := range m.ToolResults {
			if strings.HasPrefix(r.Content, "(earlier result of list ") {
				n++
			}
		}
	}
	if n != 2 {
		t.Errorf("elided %d results, want 2 (keep 2 of 4)", n)
	}
	// The stored history is whole.
	e.svc.mu.Lock()
	defer e.svc.mu.Unlock()
	for _, m := range e.svc.convs[c].history {
		for _, r := range m.ToolResults {
			if strings.HasPrefix(r.Content, "(earlier") {
				t.Error("the stored history was elided")
			}
		}
	}
}

func TestSystemPromptSaysItHasEarlierTurns(t *testing.T) {
	if !strings.Contains(SystemPrompt, "## Earlier turns") || !strings.Contains(SystemPrompt, "Build on it") {
		t.Error("the prompt must tell the model it has the earlier turns")
	}
}
