package ai

// What the assistant hands to the event log (internal/events): the messages it
// refused, and at level "all" the ordinary questions. The audit log keeps its
// rule (no free text, only a hash); this is the one place where the text of a
// question leaves the package, and only when the level allows it.

import (
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/kube"
)

// Outcomes of a record besides those of the statistics.
const outRepeatOffender = "repeat_offender" // blocked, and the cooldown started

// reasonSystemPrompt says what an answer that was held back contained.
const reasonSystemPrompt = "system_prompt"

// ValidQuestionLog reports whether v is a value of the "questionLog" field; ""
// (not set) is valid and means refused.
func ValidQuestionLog(v string) bool {
	switch v {
	case "", events.LevelOff, events.LevelRefused, events.LevelAll:
		return true
	}
	return false
}

// QuestionLogLevel says which questions the event log keeps:
// events.LevelRefused when nothing is set.
func (c *Config) QuestionLogLevel() string {
	if c == nil || c.QuestionLog == "" {
		return events.LevelRefused
	}
	return c.QuestionLog
}

// QuestionLogLevel is the level in effect now.
func (s *Service) QuestionLogLevel() string { return s.state().cfg.QuestionLogLevel() }

// questionLevel is the level for this turn: the lower of the one it started
// with, which the person was told, and the one in effect now.
func (t *turn) questionLevel() string {
	a, b := t.st.cfg.QuestionLogLevel(), t.s.state().cfg.QuestionLogLevel()
	for _, l := range []string{events.LevelOff, events.LevelRefused} {
		if a == l || b == l {
			return l
		}
	}
	return events.LevelAll
}

// noteEvent completes ev with who, when and where, and hands it over. question
// is dropped at level off.
func (t *turn) noteEvent(ev events.Event, question string) {
	sink := t.s.opt.Events
	if sink == nil {
		return
	}
	ev.Time, ev.User, ev.Channel = t.s.now(), t.id.Username, events.ChannelWeb
	if t.ip.IsValid() {
		ev.IP = t.ip.String()
	}
	if v := t.svc; v != nil {
		if v.channel != "" {
			ev.Channel = v.channel
		}
		if v.account != "" {
			ev.User = v.account
		}
		ev.Sender = v.sender
	}
	ev.Cluster = normClusterID(t.id.Cluster)
	if t.pc != nil && t.mc != nil {
		ev.Model = t.pc.ID + "/" + t.mc.ID
	}
	if question = strings.TrimSpace(question); question != "" && t.questionLevel() != events.LevelOff {
		ev.Question = clipRunes(Redact(question), events.MaxQuestion)
	}
	sink.Add(ev)
}

// noteBlocked records a message the guard refused; text is what the audit line
// has the hash of.
func (t *turn) noteBlocked(category, text, outcome string) {
	t.noteEvent(events.Event{Type: events.TypeAIBlocked, Reason: category, Hash: textHash(text), Outcome: outcome}, text)
}

// notePolicy records a proposal or a read that policy refused, with the
// question that led to it.
func (t *turn) notePolicy(verb, gvr, ns, name, reason string) {
	t.noteEvent(events.Event{
		Type: events.TypeAIPolicy, Reason: reason, Resource: gvr, Namespace: ns, Name: name, Verb: verb, Outcome: "denied",
	}, t.asked())
}

// noteEnd records the end of a turn: a refusal the provider reported, or at
// level "all" an ordinary question. A turn whose answer was held back has its
// record already.
func (t *turn) noteEnd(end endInfo, now time.Time) {
	ev := events.Event{
		Type: events.TypeAIRefused, TokensIn: int64(t.usage.InputTokens), TokensOut: int64(t.usage.OutputTokens),
		Duration: now.Sub(t.t0), Outcome: statsOutcome(end),
	}
	if end.End == EndRefusal {
		ev.Reason = "provider"
		t.noteEvent(ev, t.asked())
		return
	}
	if t.said == "" || t.held || t.questionLevel() != events.LevelAll {
		return
	}
	ev.Type = events.TypeAIQuestion
	t.noteEvent(ev, t.said)
}

// asked is what the person wrote since their last question, that included: the
// text that led to what the model does now.
func (t *turn) asked() string {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	if t.c == nil {
		return t.said
	}
	var parts []string
	for i := len(t.c.items) - 1; i >= 0; i-- {
		it := t.c.items[i]
		if it.Kind != ItemUser && it.Kind != ItemAnswer {
			continue
		}
		parts = append([]string{it.Text}, parts...)
		if it.Kind == ItemUser {
			break
		}
	}
	return strings.Join(parts, "\n")
}

// policyObject is the object of act as the audit log names it.
func policyObject(act Action) string {
	if act.Kind == ActionHelmRollback {
		return kube.HelmGVR.String()
	}
	return act.GVR
}
