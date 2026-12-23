package ai

import (
	"slices"
	"strings"
)

// askNudge follows an answer that ends with a question in plain text. It is
// k9w's own message, never the person's: whatever looks for what the person
// wrote skips it (personText).
const askNudge = `[This message comes from k9w, not from the person.] Your answer ends with a question in plain text, so the person has nothing to click. If you want them to choose or to tell you something, call ask_user now, alone: repeat the question in one sentence and give 2 to 4 short options that each stand on their own, in the language of your answer. Offer only what you can do with your tools. If no answer is needed, reply with the single word OK and call no tool.`

// personText reports whether m is a message the person wrote.
func personText(m Message) bool { return m.Role == RoleUser && m.Text != "" && m.Text != askNudge }

// endsWithQuestion reports whether the last line of an answer asks something
// (the web UI's splitQuestion looks for the same).
func endsWithQuestion(s string) bool {
	s = strings.TrimRight(s, " \t\r\n*_)\"'”’")
	return strings.HasSuffix(s, "?") || strings.HasSuffix(s, "？")
}

// askAsMenu gives a finished answer that ends with a question its menu: the
// prompt asks for ask_user, but models still write the choices as text. One
// more model call turns the question into an ask_user call; nothing of it is
// shown but the question. It returns nil, and leaves the history as it was,
// when the model has nothing to ask or the call fails: the answer stands.
func (t *turn) askAsMenu(answer string) *endInfo {
	if t.svc != nil || t.limitHit || t.toolCalls >= t.st.cfg.toolLimit() || !endsWithQuestion(answer) ||
		!slices.ContainsFunc(t.tools, func(d ToolDef) bool { return d.Name == ToolAskUser }) {
		return nil
	}
	req := t.buildRequest()
	nudge := Message{Role: RoleUser, Text: askNudge}
	req.Messages = append(slices.Clone(req.Messages), nudge)
	resp, err := t.complete(req, true)
	if err != nil {
		return nil
	}
	u := callUsage(req, resp)
	t.usage.Add(u)
	t.noteUsage(u)
	m := resp.Message
	m.Role = RoleAssistant
	if resp.Stop == StopMaxTokens || len(m.ToolCalls) != 1 || m.ToolCalls[0].Name != ToolAskUser || leakIn(m) {
		return nil
	}
	if _, err := ParseQuestion(m.ToolCalls[0]); err != nil {
		return nil
	}
	if !t.appendMsg(nudge) {
		return nil
	}
	if !t.appendMsg(m) {
		return &endInfo{End: EndLimit, Note: noteSizeLimit}
	}
	return t.handleCalls(m.ToolCalls, false)
}
