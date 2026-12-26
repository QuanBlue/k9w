package ai

import (
	"fmt"
	"slices"
	"strings"
)

const noteCompactFailed = "The conversation could not be compacted: the model call failed. Nothing was lost; older tool results are still left out of the requests."

// CtxInfo is how full the context window is: the estimate of the next request
// and the window of the model, both in tokens.
type CtxInfo struct {
	Used int `json:"used"`
	Max  int `json:"max"`
}

// messagesLocked is the history as the provider gets it: the summary (if any)
// in front of the stored messages, old tool results elided. The caller holds
// Service.mu.
func (t *turn) messagesLocked() []Message {
	h := t.c.history
	if t.c.memo != "" {
		h = append(summaryPair(t.c.memo), h...)
	} else {
		h = slices.Clone(h)
	}
	return elideOld(h, t.st.cfg.keepResults())
}

func (t *turn) systemPrompt() string {
	askUser := slices.ContainsFunc(t.tools, func(d ToolDef) bool { return d.Name == ToolAskUser })
	s := systemPromptFor(t.lang, askUser)
	if t.metricsUnavailable != "" {
		s += "\n\n" + t.metricsUnavailable
	}
	switch t.reportMode {
	case reportProblem:
		s += "\n\n" + reportInstructions + "\n" + reportProblemInstruction
	case reportSummary:
		s += "\n\n" + reportInstructions + "\n" + reportSummaryInstruction
	default:
		if t.findingData != "" {
			s += "\n\n" + findingInstruction
		}
	}
	return s
}

// buildRequest is the next model call of the turn.
func (t *turn) buildRequest() Request {
	t.s.mu.Lock()
	msgs := t.messagesLocked()
	t.s.mu.Unlock()
	if t.findingData != "" {
		msgs[len(msgs)-1].Text += "\n\n" + t.findingData
	}
	maxTokens := t.mc.MaxTokens
	if t.reportMode != "" && (maxTokens == 0 || maxTokens > reportOutputTokens) {
		maxTokens = reportOutputTokens
	}
	return Request{
		Model:     t.mc.ID,
		Effort:    t.mc.Effort,
		System:    t.systemPrompt(),
		Tools:     t.tools,
		Messages:  msgs,
		MaxTokens: maxTokens,
	}
}

// ctxInfoLocked estimates the next request of the conversation.
func (t *turn) ctxInfoLocked() *CtxInfo {
	if t.c == nil || t.mc == nil {
		return nil
	}
	return &CtxInfo{Used: estimateTokens(t.systemPrompt(), t.tools, t.messagesLocked()), Max: t.mc.contextLimit()}
}

// wantCompact reports whether req is big enough to compact first: past the
// configured share of the window, or the stored history near its size cap.
func (t *turn) wantCompact(req Request) bool {
	if t.compactFailed {
		return false
	}
	est := estimateTokens(req.System, req.Tools, req.Messages)
	if est*100 > t.mc.contextLimit()*t.st.cfg.compactPct() {
		return true
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	return t.c.size*4 > maxConvBytes*3
}

type compactResult int

const (
	compactNone   compactResult = iota // nothing older than the last questions
	compactDone                        // the summary was stored
	compactFailed                      // the model call failed or gave nothing usable
)

// compact summarises the older turns of the conversation with the model of the
// turn and stores the summary; the messages it covers leave the stored history
// (the transcript the person sees is made of items and stays whole). The last
// keepUserTurns questions and what follows them stay. A manual compaction with
// fewer questions than that keeps only the last one.
//
// The summary is written from data the secret filter has already seen, and
// goes through it again; it is never logged.
func (t *turn) compact(manual bool) (res compactResult, before, after int) {
	s := t.s
	s.mu.Lock()
	h := slices.Clone(t.c.history)
	prev := t.c.memo
	cut := compactCut(h, keepUserTurns)
	if cut == 0 && manual {
		cut = compactCut(h, 1)
	}
	before = estimateTokens(t.systemPrompt(), t.tools, t.messagesLocked())
	s.mu.Unlock()
	if cut == 0 {
		return compactNone, before, before
	}

	req := Request{
		Model:     t.mc.ID,
		Effort:    t.mc.Effort,
		System:    compactSystem,
		Messages:  []Message{{Role: RoleUser, Text: compactRequestText(prev, h[:cut], t.mc.contextLimit()*bytesPerToken/2)}},
		MaxTokens: t.mc.MaxTokens,
	}
	resp, err := t.complete(req, true)
	if err != nil {
		t.compactFailed = true
		t.s.log.Warn("context compaction failed", "provider", t.pc.ID)
		return compactFailed, before, before
	}
	u := callUsage(req, resp)
	t.usage.Add(u)
	t.noteUsage(u)
	sum := strings.TrimSpace(resp.Message.Text)
	if sum == "" || hasCanary(sum) {
		t.compactFailed = true
		t.s.log.Warn("context compaction gave no usable summary", "provider", t.pc.ID)
		return compactFailed, before, before
	}
	if t.pc.RedactOn() {
		sum = Redact(sum)
	}
	sum = clipHead(sum, maxSummaryBytes)

	s.mu.Lock()
	defer s.mu.Unlock()
	c := t.c
	dropped := 0
	for _, m := range c.history[:cut] {
		dropped += messageSize(m)
	}
	c.history = slices.Clone(c.history[cut:])
	c.size += len(sum) - len(c.memo) - dropped
	c.memo = sum
	after = estimateTokens(t.systemPrompt(), t.tools, t.messagesLocked())
	return compactDone, before, after
}

// sys tells the person something about the conversation itself: a dim line in
// the transcript, kept in the items like the rest.
func (t *turn) sys(text string) {
	t.addItem(Item{Kind: ItemSys, Text: text})
	t.em.send(Event{Ev: EvSys, Text: text})
}

func compactedText(before, after int) string {
	return fmt.Sprintf("context compacted: ~%d → ~%d tokens", before, after)
}

// compactTurn is the turn of the client turn kind "compact".
func (t *turn) compactTurn() endInfo {
	if end := t.prepare(); end != nil {
		return *end
	}
	res, before, after := t.compact(true)
	switch res {
	case compactNone:
		t.sys("nothing to compact yet: the last questions always stay in full")
	case compactFailed:
		if t.ctx.Err() != nil {
			return endInfo{End: EndStopped, Note: noteStopped}
		}
		return endInfo{End: EndError, Code: "provider", Note: noteCompactFailed, failed: true}
	default:
		t.sys(compactedText(before, after))
	}
	return endInfo{End: EndAnswer}
}

// detailPrefix marks the audit line of a compaction turn.
func detailPrefix(kind string) string {
	if kind == TurnCompact {
		return "compact "
	}
	return ""
}
