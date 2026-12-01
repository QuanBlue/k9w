package ai

// How the guard meets a turn: the check of the message before the provider is
// called, the cooldown of repeat offenders, the delimiters around tool
// results and the check of the answer for the assistant's own instructions.

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
)

// CodeBlocked is the code of the closing event of a turn that the guard
// refused (or that fell in the cooldown); Note is the fixed refusal.
const CodeBlocked = "blocked"

// Categories that appear in the audit log besides the guard's own.
const (
	catCooldown       = "cooldown"
	catRepeatOffender = "repeat_offender"
)

// textHash is a short hash of text, so that two blocks of the same message
// can be told apart in the audit log without keeping the message.
func textHash(text string) string {
	h := sha256.Sum256([]byte(strings.TrimSpace(text)))
	return hex.EncodeToString(h[:6])
}

func (t *turn) blockEvent(now time.Time, cat, text string) audit.Event {
	return audit.Event{
		Time: now, User: t.id.Username, SourceIP: t.ip, Action: audit.AIBlocked,
		Resource: "ai", Outcome: audit.Denied,
		Detail: "category=" + cat + " hash=" + textHash(text),
	}
}

// screen applies the input guard to a turn that is about to start. It returns
// the refusal, or nil to go on. Nothing reaches the provider on a refusal and
// no conversation is created or changed.
func (t *turn) screen(ctx context.Context, ct ClientTurn, now time.Time) *rejection {
	s := t.s
	if ct.Kind == TurnCompact {
		return nil // nothing the person wrote
	}
	mode := t.st.cfg.GuardMode()
	text := ct.Text
	if ct.Kind == TurnAnswer && ct.Choice != nil {
		text = ""
	}
	t.vi = looksVietnamese(text, fold(text))
	if mode == GuardOff {
		return nil
	}
	user := t.id.Username

	wait := func() time.Duration {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.lim.coolWait(user, now)
	}()
	wait = max(wait, s.usage.coolWait(user, now))
	if wait > 0 {
		s.record(t.blockEvent(now, catCooldown, text))
		return &rejection{CodeBlocked, CooldownNote(humanWait(wait), t.vi)}
	}
	// The reason that goes with a rejected proposal reaches the model like any
	// other message of the person, so it is checked the same way.
	if ct.Kind == TurnResult {
		text = ct.Detail
	}
	if strings.TrimSpace(text) == "" {
		return nil
	}
	if ct.Kind == TurnAsk && ct.Goal != "" {
		text += "\n" + ct.Goal // the pinned goal reaches the model with the message
	}
	v := CheckInput(text, mode)
	if !v.Blocked {
		return nil
	}
	started := func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.lim.noteBlock(user, now)
	}()
	// The same count over all replicas. When it cannot be written, the one of
	// this replica still holds.
	everywhere, err := s.usage.block(ctx, user, now)
	if err != nil {
		s.log.Warn("ai: cannot count a blocked message in the central store", "err", err)
	}
	if everywhere && !started {
		started = true
		s.mu.Lock()
		s.lim.cool[user] = now.Add(blockCooldown)
		delete(s.lim.blocks, user)
		s.mu.Unlock()
	}
	s.record(t.blockEvent(now, v.Category, text))
	note := Refusal(v.Category, v.Vietnamese)
	if started {
		s.record(t.blockEvent(now, catRepeatOffender, text))
		note += " " + CooldownNote(humanWait(blockCooldown), v.Vietnamese)
	}
	return &rejection{CodeBlocked, note}
}

// ---- tool results ----

// wrapUntrusted marks a tool result as data. A delimiter inside the text is
// broken, so cluster data cannot close the block and write outside it.
func wrapUntrusted(s string) string {
	s = strings.ReplaceAll(s, toolDataClose, "</k9w-tool-data_>")
	s = strings.ReplaceAll(s, toolDataOpen, "<k9w-tool-data_>")
	return toolDataOpen + "\n" + s + "\n" + toolDataClose
}

// unwrapToolData removes the data delimiters a model copied along with a tool
// result (a proposal built from get_yaml), so the YAML is the object again.
func unwrapToolData(s string) string {
	t := strings.TrimSpace(s)
	if !strings.HasPrefix(t, toolDataOpen) || !strings.HasSuffix(t, toolDataClose) {
		return s
	}
	t = strings.TrimSuffix(strings.TrimPrefix(t, toolDataOpen), toolDataClose)
	return strings.Trim(t, "\n") + "\n"
}

// ---- answers ----

// leakIn reports whether m carries the canary of the system prompt, in its
// text or in the input of a tool call.
func leakIn(m Message) bool {
	if hasCanary(m.Text) {
		return true
	}
	for _, c := range m.ToolCalls {
		if hasCanary(string(c.Input)) {
			return true
		}
	}
	return false
}

func hasCanary(s string) bool {
	return strings.Contains(strings.ToLower(s), leakCanary)
}

// leakWatch looks at the streamed text of one model call for the canary,
// across the boundaries of deltas. Once it shows up, no more of the stream is
// passed on; the answer as a whole is replaced when the call ends (leakIn).
type leakWatch struct {
	tail   string
	leaked bool
}

// pass reports whether delta may be shown.
func (w *leakWatch) pass(delta string) bool {
	if w.leaked {
		return false
	}
	s := w.tail + delta
	if hasCanary(s) {
		w.leaked = true
		return false
	}
	if n := len(leakCanary) - 1; len(s) > n {
		s = s[len(s)-n:]
	}
	w.tail = s
	return true
}
