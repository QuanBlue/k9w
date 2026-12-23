package ai

import (
	"errors"
	"strings"
	"testing"
)

func TestEndsWithQuestion(t *testing.T) {
	for s, want := range map[string]bool{
		"Which one?": true, "Bạn chọn hướng nào?\n": true, "**Which one?**": true, "どれ？": true, "(ok?)": true,
		"Why? Because.": false, "": false, "Done.": false,
	} {
		if got := endsWithQuestion(s); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}

func TestPlainQuestionBecomesAMenu(t *testing.T) {
	e := newEnv(t)
	e.script(
		stepText("It crashes.\n\n- read the logs\n- read the values\n\nWhich one?"),
		stepCalls("not shown", mkCall("q1", ToolAskUser, `{"question":"Which one?","options":["Read the logs","Read the values"]}`)),
		stepText("Here are the logs."),
	)
	evs := e.ask(idAlice, "", "why does obi crash")
	wantShape(t, evs, "conv text question done:question")
	c := convOf(evs)
	if got := lastMsg(e.prov.req(1)); got.Role != RoleUser || got.Text != askNudge {
		t.Fatalf("nudge: %+v", got)
	}
	snap, _ := e.svc.Conversation(idAlice, c)
	for _, it := range snap.Items {
		if strings.Contains(it.Text, "not from the person") || it.Text == "not shown" {
			t.Errorf("internal text shown: %+v", it)
		}
	}
	if snap.Waiting != "question" || snap.Usage.InputTokens != 20 {
		t.Errorf("snapshot: %+v", snap)
	}
	choice := 0
	wantShape(t, e.turn(idAlice, ClientTurn{Conv: c, Kind: TurnAnswer, Question: "q1", Choice: &choice}), "conv text done:answer")
	h := e.prov.req(2).Messages
	if len(h) != 5 || h[2].Text != askNudge || len(h[4].ToolResults) != 1 || h[4].ToolResults[0].CallID != "q1" {
		t.Fatalf("history: %+v", h)
	}
	if at := userStarts(h); len(at) != 1 {
		t.Errorf("the nudge counts as a question of the person: %v", at)
	}
	if strings.Contains(transcript("", h, 100), "not from the person") {
		t.Error("the nudge is in the transcript as the person's words")
	}
}

func TestPlainQuestionStaysWhenThereIsNoMenu(t *testing.T) {
	for name, second := range map[string]provStep{
		"declined":     stepText("OK"),
		"other tool":   stepCalls("", mkCall("r1", ToolList, `{"gvr":"v1/pods","namespace":"default"}`)),
		"bad question": stepCalls("", mkCall("q1", ToolAskUser, `{"question":"","options":[]}`)),
		"failed":       stepErr(errors.New("down")),
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			e.script(stepText("Fixed. Anything else?"), second, stepText("bye"))
			evs := e.ask(idAlice, "", "hi")
			wantShape(t, evs, "conv text done:answer")
			e.ask(idAlice, convOf(evs), "no")
			if h := e.prov.req(2).Messages; len(h) != 3 {
				t.Errorf("history kept the nudge: %+v", h)
			}
		})
	}
}
