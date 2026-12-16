package alerts

import (
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/QuanBlue/k9w/internal/audit"
)

func hasAskAIButton(btns []button) bool {
	return slices.ContainsFunc(btns, func(b button) bool {
		return b.Text == "Ask AI" || strings.HasPrefix(b.Data, "ask:")
	})
}

func TestAIOnUnsetMeansOn(t *testing.T) {
	cs := fake.NewClientset(crashPod("a", "one"))
	e := newEnv(t, func(o *Options) {
		o.AIOn = nil
		o.Client = func(string) (kubernetes.Interface, error) { return cs, nil }
	})
	e.linkGroup(t)

	v, err := e.s.View(t.Context(), primaryID)
	if err != nil || !v.AI || len(v.Models) == 0 {
		t.Fatalf("View with nil AIOn = %+v, %v; want AI=true with models", v, err)
	}

	e.deliver(t, update(groupID, 7, "/ask status?"))
	if len(e.ai.questions) != 1 {
		t.Fatalf("questions = %d, want 1", len(e.ai.questions))
	}

	st := DefaultSettings()
	e.s.check(t.Context(), primaryID, st)
	e.clock.add(2 * time.Minute)
	e.s.flush(t.Context(), primaryID, st, groupID)
	m := last(t, e)
	if !strings.Contains(m.Text, "a/one") || !hasAskAIButton(m.Buttons) {
		t.Fatalf("alert with nil AIOn = %+v, want alert with Ask AI button", m)
	}
}

func TestAIOnSwitchOffRefusesQuestionsAndOmitsAskButton(t *testing.T) {
	var aiOn atomic.Bool
	aiOn.Store(false)

	cs := fake.NewClientset(crashPod("a", "loop-pod"))
	e := newEnv(t, func(o *Options) {
		o.AIOn = aiOn.Load
		o.Client = func(string) (kubernetes.Interface, error) { return cs, nil }
	})
	e.linkGroup(t)

	v, err := e.s.View(t.Context(), primaryID)
	if err != nil || v.AI || len(v.Models) != 0 {
		t.Fatalf("View with AIOn=false = %+v, %v; want AI=false and no models", v, err)
	}

	// Group question is refused without calling AI, replies "Assistant disabled",
	// and audits denied reason=chat_off.
	e.deliver(t, update(groupID, 7, "/ask why is loop-pod crashing?"))
	if len(e.ai.questions) != 0 {
		t.Fatalf("AI was called while AIOn=false: %+v", e.ai.questions)
	}
	if m := last(t, e); m.Text != globalAIOffHTML {
		t.Fatalf("reply = %q, want %q", m.Text, globalAIOffHTML)
	}
	ev := e.audit.events[len(e.audit.events)-1]
	if ev.Action != audit.TelegramQuestion || ev.Outcome != audit.Denied || !strings.Contains(ev.Detail, "reason=chat_off") {
		t.Fatalf("audit = %+v, want telegram_question denied reason=chat_off", ev)
	}

	// A question already queued when AIOn turns off is dropped in answerOne.
	e.s.answerOne(t.Context(), ask{
		cluster: primaryID, chat: formatTGID(groupID), replyTo: "1", text: "queued before off",
		user: tgUser{ID: 7, FirstName: "Ann"},
	})
	if len(e.ai.questions) != 0 {
		t.Fatalf("answerOne called AI while AIOn=false: %+v", e.ai.questions)
	}

	// Alerts themselves are still sent, without the "Ask AI" button.
	st := DefaultSettings()
	e.s.check(t.Context(), primaryID, st)
	e.clock.add(2 * time.Minute)
	e.s.flush(t.Context(), primaryID, st, groupID)
	m := last(t, e)
	if !strings.Contains(m.Text, "a/loop-pod") {
		t.Fatalf("alert not sent while AIOn=false: %+v", m)
	}
	if hasAskAIButton(m.Buttons) {
		t.Fatalf("alert carried Ask AI button while AIOn=false: %+v", m.Buttons)
	}

	// Switching AIOn back on restores questions and View.
	aiOn.Store(true)
	v, err = e.s.View(t.Context(), primaryID)
	if err != nil || !v.AI || len(v.Models) == 0 {
		t.Fatalf("View after AIOn=true = %+v, %v", v, err)
	}
	e.deliver(t, update(groupID, 7, "/ask now?"))
	if len(e.ai.questions) != 1 {
		t.Fatalf("questions after AIOn=true = %d, want 1", len(e.ai.questions))
	}
}
