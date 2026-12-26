package ai

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/events"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/stats"
)

// Texts the model reads as tool results. They are fixed on purpose: the model
// should be able to rely on their wording.
const (
	resCutOff       = "the answer was cut off before this call was complete; try again with a smaller step"
	resOneAtATime   = "only one question or proposal at a time; wait for the answer"
	resToolLimit    = "tool-call limit for this turn reached; summarise what you know and what is still unknown"
	noteToolLimit   = "The assistant reached its limit of tool calls for one question. Ask again to let it continue."
	noteMaxTokens   = "The answer was cut off at the model's output limit. Ask a narrower question, or ask it to continue."
	noteRefusal     = "The model declined to answer this request."
	noteNoClient    = "No Kubernetes client is available for your account."
	noteNoProvider  = "The model provider is not set up correctly."
	noteUnexpected  = "The model provider returned an unexpected answer."
	noteStopped     = "Stopped."
	proposalReadTTL = 20 * time.Second
)

// turn is one run of the agent loop for one person.
type turn struct {
	s   *Service
	id  kube.Identity
	key string
	ip  netip.Addr
	em  *emitter

	ctx    context.Context
	cancel context.CancelFunc

	// st is the configuration the turn started with; it keeps it to the end.
	st *state
	c  *conv
	pc *ProviderConfig
	mc *ModelConfig
	// apiKey and keyKind are the key the turn's model calls use; ukey is the
	// limiter key its usage counts against.
	apiKey, keyKind string
	ukey            string
	// tokenLimit is the daily token limit of ukey, 0 without one.
	tokenLimit int

	reader Reader
	tb     *Toolbox
	ns     string // the namespace the person scoped the conversation to
	prov   Provider

	kind  string    // the kind of the client turn
	lang  string    // allow-listed answer language (LangEnglish, LangVietnamese, LangAuto)
	tools []ToolDef // the tools offered to the model

	findingLookup FindingLookup
	findingData   string
	findingRef    string
	reportMode    string // a security report turn has no stored conversation
	// metricsUnavailable is a scrubbed one-line system note when a metrics
	// source is configured for the cluster but cannot be built.
	metricsUnavailable string
	// compactFailed: a compaction failed in this turn; it is not tried again.
	compactFailed bool

	vi        bool // use Vietnamese for fixed notes
	usage     Usage
	toolCalls int // every tool call of the turn, answered or not
	// heard: the model sent something (text, or a whole answer).
	heard    atomic.Bool
	limitHit bool // the model was told the limit was reached
	// intent says whether the person's request reads as hunting for
	// weaknesses (nil: not decided yet); sensitiveReads counts the reads of
	// RBAC objects, ServiceAccounts and Secrets (recon.go).
	intent         *bool
	sensitiveReads int

	// partial is the answer text streamed in the model call in progress; a call
	// that fails after some text was shown keeps it (keepPartial).
	partialMu sync.Mutex
	partial   strings.Builder

	ask bool // the turn began with a question of the person
	// said is what the person typed to start the turn; held: the answer was
	// held back (both for the event log).
	said  string
	files string // the audit detail about attached files (filesDetail)
	held  bool
	t0    time.Time // when it began

	acquired bool // holds the identity's running slot
	finished bool

	// svc marks the turn of a service identity (servicechat.go); nil: a person.
	svc *serviceTurn
}

// run is the turn after begin: the loop, then the closing bookkeeping.
func (t *turn) run() {
	if t.kind == TurnCompact {
		t.finish(t.compactTurn())
		return
	}
	t.finish(t.loop())
}

// finish ends the turn once: it leaves the history valid, frees the running
// slot, audits the turn and sends the closing event. The slot is freed before
// the event so that a browser reacting to it can start the next turn at once.
func (t *turn) finish(end endInfo) {
	if t.finished {
		return
	}
	t.finished = true
	s := t.s
	now := s.now()
	if t.cancel != nil {
		defer t.cancel()
	}
	var ctxi *CtxInfo
	var rev string
	if t.acquired {
		func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			c := t.c
			if end.Note != "" && end.End != EndQuestion && end.End != EndProposal {
				c.items = append(c.items, Item{Kind: ItemNote, Text: end.Note})
			}
			c.closeLocked()
			ctxi = t.ctxInfoLocked()
			if ctxi != nil {
				c.ctxUsed, c.ctxMax = ctxi.Used, ctxi.Max
			}
			c.running, c.cancel = false, nil
			c.last = now
			if s.running[t.key] == c {
				delete(s.running, t.key)
			}
			// The turn is complete: a new revision, saved soon (at once when it
			// waits for the person, whose answer may reach another replica).
			if t.reportMode == "" {
				c.rev = newRev(c.rev)
				rev = c.rev
				delay := convSaveDelay
				if c.pend != nil {
					delay = 0
				}
				s.markDirtyLocked(c, delay)
			}
		}()

		// The turn is saved before the browser learns that it is done: the next
		// message may reach another replica, and a crash right after must not
		// lose an answer that was shown.
		if t.reportMode == "" {
			s.saveBeforeDone(t.c)
		}

		o := audit.Success
		if end.failed {
			o = audit.Failure
		}
		note := ""
		if end.End == EndStopped && !t.heard.Load() && now.Sub(t.t0) >= noAnswerAfter {
			// Closed or stopped after a long wait with nothing from the model:
			// not a success.
			o, note = audit.Failure, " reason=no_answer"
		}
		prefix := detailPrefix(t.kind)
		if t.reportMode != "" {
			prefix = "via=security_report section=" + t.reportMode + " "
		}
		s.record(audit.Event{
			Time:     now,
			User:     t.id.Username,
			SourceIP: t.ip,
			Action:   audit.AITurn,
			Resource: "ai/" + t.pc.ID + "/" + t.mc.ID,
			Outcome:  o,
			Detail:   fmt.Sprintf("%stools=%d in=%d out=%d%s%s", prefix, t.toolCalls, t.usage.InputTokens, t.usage.OutputTokens, t.files, note),
		})
		s.opt.Stats.Turn(stats.TurnRec{
			User: t.account(), Model: t.pc.ID + "/" + t.mc.ID, Ask: t.ask,
			In: t.usage.InputTokens, Out: t.usage.OutputTokens, Dur: now.Sub(t.t0), Outcome: statsOutcome(end),
		})
		t.noteEnd(end, now)
	}
	u := t.usage
	t.em.done(Event{Ev: EvDone, End: end.End, Usage: &u, Note: end.Note, Code: end.Code, Ctx: ctxi, Rev: rev})
}

// noAnswerAfter is how long a turn that was stopped must have waited, with
// nothing from the model, to be audited as a failure (a variable for tests).
var noAnswerAfter = 10 * time.Second

// statsOutcome is the outcome class of a turn for the statistics.
func statsOutcome(end endInfo) string {
	switch {
	case end.failed, end.End == EndError, end.End == EndRefusal:
		return stats.OutFailed
	case end.End == EndStopped:
		return stats.OutStopped
	case end.End == EndLimit:
		return stats.OutLimit
	}
	return stats.OutDone
}

// appendMsg appends m to the history; false when that would pass the size cap.
func (t *turn) appendMsg(m Message, items ...Item) bool {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	if !t.c.appendLocked(m) {
		return false
	}
	t.c.items = append(t.c.items, items...)
	return true
}

// noteUsage counts one model call against the daily limit and the conversation.
func (t *turn) noteUsage(u Usage) {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	t.s.usage.addTokens(t.ukey, t.s.now(), u.InputTokens+u.OutputTokens, t.tokenLimit)
	t.c.usage.Add(u)
}

func (t *turn) addCardSize(card Card) {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	t.c.size += cardSize(card)
}

func (t *turn) addItem(it Item) {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	t.c.items = append(t.c.items, it)
}

// loop calls the model until it has an answer, waits for the person, or hits a
// limit.
func (t *turn) loop() endInfo {
	if end := t.prepare(); end != nil {
		return *end
	}
	for {
		if t.ctx.Err() != nil {
			return endInfo{End: EndStopped, Note: noteStopped}
		}
		if !t.s.Enabled() {
			return endInfo{End: EndError, Code: "forbidden", Note: noteOff}
		}
		if t.s.clusterOff(t.id.Cluster) {
			return endInfo{End: EndError, Code: "forbidden", Note: "The assistant is turned off for this cluster."}
		}
		if !t.s.modelAllowedOnCluster(t.id.Cluster, t.pc.ID+"/"+t.mc.ID) {
			return endInfo{End: EndError, Code: "forbidden", Note: "That model is not enabled for this cluster."}
		}
		req := t.buildRequest()
		if t.findingData == "" && t.wantCompact(req) {
			switch res, before, after := t.compact(false); res {
			case compactDone:
				t.sys(compactedText(before, after))
				req = t.buildRequest()
			case compactFailed:
				if t.ctx.Err() != nil {
					return endInfo{End: EndStopped, Note: noteStopped}
				}
			}
		}
		resp, err := t.complete(req, t.reportMode != "")
		if err != nil {
			t.keepPartial()
			return t.providerEnd(err)
		}
		u := callUsage(req, resp)
		t.usage.Add(u)
		t.noteUsage(u)

		m := resp.Message
		m.Role = RoleAssistant
		if leakIn(m) {
			return t.leaked()
		}
		if t.findingData != "" && len(m.ToolCalls) > 0 {
			if t.reportMode != "" {
				return endInfo{End: EndError, Code: "tool_refused", Note: "Security report analysis cannot run tools.", failed: true}
			}
			return endInfo{End: EndError, Code: "forbidden", Note: "Security finding explanations cannot run tools.", failed: true}
		}
		var items []Item
		if m.Text != "" {
			items = []Item{{Kind: ItemText, Text: m.Text}}
		}
		if !t.appendMsg(m, items...) {
			return endInfo{End: EndLimit, Note: noteSizeLimit}
		}
		switch {
		case resp.Stop == StopRefusal:
			return endInfo{End: EndRefusal, Note: noteRefusal}
		case len(m.ToolCalls) == 0 && resp.Stop == StopMaxTokens:
			return endInfo{End: EndLimit, Note: noteMaxTokens}
		case len(m.ToolCalls) == 0:
			if t.findingData == "" {
				if end := t.askAsMenu(m.Text); end != nil {
					return *end
				}
			}
			return endInfo{End: EndAnswer}
		}
		if end := t.handleCalls(m.ToolCalls, resp.Stop == StopMaxTokens); end != nil {
			return *end
		}
	}
}

// prepare gets the cluster reader, the provider and the tools ready. It
// returns how the turn ends when that is not possible.
func (t *turn) prepare() *endInfo {
	var r Reader
	var err error
	if t.svc != nil {
		r = t.svc.reader
	} else {
		r, err = t.s.opt.Reader(t.id)
	}
	if err != nil || r == nil {
		return &endInfo{End: EndError, Code: "forbidden", Note: noteNoClient, failed: true}
	}
	prov, err := t.s.provider(t.st, t.pc, t.id.Username, t.apiKey, t.keyKind)
	if err != nil {
		t.s.log.Error("ai provider is not usable", "provider", t.pc.ID)
		return &endInfo{End: EndError, Code: "provider", Note: noteNoProvider, failed: true}
	}
	r = t.audited(r)
	t.reader, t.prov = r, prov
	if t.findingData != "" {
		return nil
	}
	if t.svc != nil {
		// What is read here leaves the cluster for a chat: redacted always.
		t.tb = NewToolbox(r, true)
		ms, unavail := t.s.metricsForStatus(t.st, t.id)
		if ms != nil {
			ms.Raw, ms.NodesWithoutRBAC = false, t.svc.nodeMetrics
			t.tb.EnableMetrics(ms)
		}
		t.metricsUnavailable = unavail
		t.tools = t.svc.toolDefs(ms != nil)
		return nil
	}
	t.tb = NewToolbox(r, t.pc.RedactOn())
	t.tb.scopeNS = t.ns
	secretReveal := t.s.secretReveal()
	if secretReveal {
		t.tb.EnableHelmValues(t.auditHelmValues)
	}
	ms, unavail := t.s.metricsForStatus(t.st, t.id)
	if ms != nil {
		ms.OnRaw = t.auditRawMetrics
		t.tb.EnableMetrics(ms)
	}
	t.metricsUnavailable = unavail
	t.tools = ToolDefsFor(secretReveal, ms != nil, ms != nil && ms.Raw)
	if fp := t.s.rightSizingFor.Load(); fp != nil && *fp != nil {
		if fn := (*fp)(normClusterID(t.id.Cluster)); fn != nil {
			t.tb.EnableRightSizing(fn)
			t.tools = withRightSizing(t.tools)
		}
	} else if t.s.opt.RightSizingFor != nil {
		if fn := t.s.opt.RightSizingFor(normClusterID(t.id.Cluster)); fn != nil {
			t.tb.EnableRightSizing(fn)
			t.tools = withRightSizing(t.tools)
		}
	} else if t.s.opt.RightSizing != nil && (t.s.opt.RightSizingOn == nil || t.s.opt.RightSizingOn()) && onHomeCluster(t.id) {
		// Legacy fallback when RightSizingFor is unset (unit tests).
		t.tb.EnableRightSizing(t.s.opt.RightSizing)
		t.tools = withRightSizing(t.tools)
	}
	return nil
}

// leaked ends a turn whose answer contained the assistant's instructions: the
// answer (and any tool call with it) is dropped, the history keeps a fixed
// refusal in its place, and the event is audited.
func (t *turn) leaked() endInfo {
	t.s.record(audit.Event{
		Time: t.s.now(), User: t.id.Username, SourceIP: t.ip, Action: audit.AILeakBlocked,
		Resource: "ai/" + t.pc.ID + "/" + t.mc.ID, Outcome: audit.Denied, Account: t.account(),
	})
	t.held = true
	t.noteEvent(events.Event{Type: events.TypeAILeak, Reason: reasonSystemPrompt, Outcome: "held"}, t.asked())
	note := LeakNote(t.vi)
	t.em.send(Event{Ev: EvText, Text: note})
	if !t.appendMsg(Message{Role: RoleAssistant, Text: note}, Item{Kind: ItemText, Text: note}) {
		return endInfo{End: EndLimit, Note: noteSizeLimit}
	}
	return endInfo{End: EndAnswer}
}

// policyRefused records a proposal that k9w's policy refused before a card: an
// audit event (no object body; a short reason code, since the sentence holds
// characters the audit line does not take), and a short note in the
// conversation.
func (t *turn) policyRefused(act Action, reason string) {
	reason = clipRunes(reason, 300)
	gvr := policyObject(act)
	t.notePolicy(act.Kind, gvr, act.Namespace, act.Name, policyCode(reason))
	t.s.record(audit.Event{
		Time: t.s.now(), User: t.id.Username, SourceIP: t.ip, Action: audit.AIPolicyRefused,
		Resource: gvr, Namespace: act.Namespace, Name: act.Name, Outcome: audit.Denied, Account: t.account(),
		Detail: "via=ai action=" + act.Kind + " reason=" + policyCode(reason),
	})
	text := "blocked by policy: " + reason
	t.addItem(Item{Kind: ItemSys, Text: text})
	t.em.send(Event{Ev: EvSys, Text: text})
}

// auditHelmValues writes the audit line of one helm_values read, like the HTTP
// endpoint does, marked as made through the assistant.
func (t *turn) auditHelmValues(ns, name string, err error) {
	o := audit.Success
	if err != nil {
		o = audit.Failure
		if se, ok := kube.AsStatus(err); ok && se.Code == 403 {
			o = audit.Denied
		}
	}
	t.s.record(audit.Event{
		Time:      t.s.now(),
		User:      t.id.Username,
		SourceIP:  t.ip,
		Action:    audit.HelmValues,
		Resource:  kube.HelmGVR.String(),
		Namespace: ns,
		Name:      name,
		Outcome:   o,
		Detail:    "via=ai",
	})
}

// complete is one model call, retried when the provider says it may be and
// nothing of the answer has been shown yet.
func (t *turn) complete(req Request, quiet bool) (*Response, error) {
	for attempt := 0; ; attempt++ {
		var shown atomic.Bool
		t.partialMu.Lock()
		t.partial.Reset()
		t.partialMu.Unlock()
		var lw leakWatch
		var on func(string)
		if !quiet {
			on = func(delta string) {
				if !lw.pass(delta) {
					return
				}
				shown.Store(true)
				t.heard.Store(true)
				t.partialMu.Lock()
				t.partial.WriteString(delta)
				t.partialMu.Unlock()
				t.em.send(Event{Ev: EvText, Text: delta})
			}
		}
		resp, err := t.prov.Complete(t.ctx, req, on)
		if err == nil && resp == nil {
			err = errors.New("ai: provider returned nothing")
		}
		if err == nil {
			t.heard.Store(true)
			return resp, nil
		}
		if t.ctx.Err() != nil {
			return nil, t.ctx.Err()
		}
		var pe *ProviderError
		if !errors.As(err, &pe) || !pe.Retryable || shown.Load() || attempt >= len(retryDelays) {
			return nil, err
		}
		if t.s.sleep(t.ctx, retryDelays[attempt]) != nil {
			return nil, t.ctx.Err()
		}
	}
}

// keepPartial stores the text the person already saw from a model call that
// failed or was stopped, as the assistant message that closes the history, so a
// reload shows what the live view showed. The history stays append-only and
// valid: it ends with a user message here, and the message has no tool calls.
func (t *turn) keepPartial() {
	t.partialMu.Lock()
	text := t.partial.String()
	t.partial.Reset()
	t.partialMu.Unlock()
	if strings.TrimSpace(text) == "" {
		return
	}
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	if n := len(t.c.history); n == 0 || t.c.history[n-1].Role != RoleUser {
		return
	}
	t.c.forceLocked(Message{Role: RoleAssistant, Text: text})
	t.c.items = append(t.c.items, Item{Kind: ItemText, Text: text})
}

// providerEnd turns a failed model call into the end of the turn.
func (t *turn) providerEnd(err error) endInfo {
	if t.ctx.Err() != nil {
		return endInfo{End: EndStopped, Note: noteStopped}
	}
	var pe *ProviderError
	if errors.As(err, &pe) {
		t.s.log.Warn("model call failed", "provider", t.pc.ID, "code", pe.Code, "status", pe.Status, "detail", clip(pe.Message, 300))
		return endInfo{End: EndError, Code: "provider", Note: providerNote(pe), failed: true}
	}
	t.s.log.Warn("model call failed", "provider", t.pc.ID)
	return endInfo{End: EndError, Code: "provider", Note: noteUnexpected, failed: true}
}

// providerNote is a plain sentence from a ProviderError, which is safe to show:
// the generic class text of ProbeError. The provider's own message (key-redacted
// but still the provider's words) goes to the log, not to the chat.
func providerNote(pe *ProviderError) string {
	return "The model provider reported a problem. " + ProbeError(pe, 0)
}

// handleCalls answers the tool calls of the assistant message just appended.
// It returns nil when the loop goes on, or how the turn ends.
func (t *turn) handleCalls(calls []ToolCall, cutOff bool) *endInfo {
	if t.limitHit {
		// The model was told to stop calling tools and called some again; the
		// history is closed with "interrupted" answers by finish.
		return &endInfo{End: EndLimit, Note: noteToolLimit}
	}
	limit := t.st.cfg.toolLimit()
	res := make([]ToolResult, len(calls))
	var reads, asks, props []int
	qs := map[int]Question{}
	acts := map[int]Action{}
	for i, c := range calls {
		t.toolCalls++
		over := t.toolCalls > limit
		if over {
			t.limitHit = true
		}
		switch {
		case cutOff:
			res[i] = errResult(c.ID, resCutOff)
		case over:
			res[i] = errResult(c.ID, resToolLimit)
		case t.svc != nil && !t.svc.may(c.Name):
			// Not offered, and refused however the model came to call it.
			res[i] = errResult(c.ID, resNotInChat)
		case c.Name == ToolAskUser:
			t.s.opt.Stats.Tool(t.account(), c.Name)
			q, err := ParseQuestion(c)
			if err != nil {
				res[i] = errResult(c.ID, "invalid question: "+err.Error())
				break
			}
			qs[i] = q
			asks = append(asks, i)
		case c.Name == ToolProposeAction:
			t.s.opt.Stats.Tool(t.account(), c.Name)
			a, err := ParseAction(c)
			if err != nil {
				res[i] = errResult(c.ID, "invalid proposal: "+err.Error())
				break
			}
			acts[i] = a
			props = append(props, i)
		default:
			reads = append(reads, i)
		}
	}

	// At most one interactive call waits: the first question, else the first proposal.
	waiting := -1
	switch {
	case len(asks) > 0:
		waiting = asks[0]
		asks = asks[1:]
	case len(props) > 0:
		waiting = props[0]
		props = props[1:]
	}
	for _, i := range slices.Concat(asks, props) {
		res[i] = errResult(calls[i].ID, resOneAtATime)
	}

	reads = t.guardReads(calls, reads, res)
	t.runReads(calls, reads, res)
	for _, i := range reads {
		res[i].Content = wrapUntrusted(res[i].Content)
	}
	if t.ctx.Err() != nil {
		return &endInfo{End: EndStopped, Note: noteStopped}
	}

	var card Card
	if waiting >= 0 {
		if q, ok := qs[waiting]; ok {
			return t.askQuestion(calls, res, waiting, q)
		}
		cctx, cancel := context.WithTimeout(t.ctx, proposalReadTTL)
		var problem string
		r := t.reader
		if t.svc != nil {
			r = t.audited(t.svc.cards)
		}
		card, problem = t.s.buildCard(cctx, t.id, r, acts[waiting], t.s.now())
		cancel()
		if t.ctx.Err() != nil {
			return &endInfo{End: EndStopped, Note: noteStopped}
		}
		switch {
		case isPolicyRefusal(problem):
			res[waiting] = errResult(calls[waiting].ID, problem)
			t.policyRefused(acts[waiting], policyReason(problem))
		case problem != "":
			res[waiting] = errResult(calls[waiting].ID, "cannot propose this: "+problem)
		default:
			return t.askProposal(calls, res, waiting, card)
		}
	}
	if !t.appendMsg(Message{Role: RoleUser, ToolResults: res}) {
		return &endInfo{End: EndLimit, Note: noteSizeLimit}
	}
	return nil
}

// guardReads applies the read guard (recon.go) to the read tools at
// calls[reads...]: a refused one gets its error result, a tool event, an audit
// event and a note now, and is left out of the reads it returns.
func (t *turn) guardReads(calls []ToolCall, reads []int, res []ToolResult) []int {
	if len(reads) == 0 {
		return reads
	}
	if t.intent == nil {
		v := reconIntent(t.recentAsk())
		t.intent = &v
	}
	kept := reads[:0:0]
	noted := false
	for _, i := range reads {
		a, err := decodeArgs(calls[i].Input)
		if err != nil {
			kept = append(kept, i) // Run reports bad input
			continue
		}
		a = t.tb.scoped(calls[i].Name, a)
		why := reconCheck(calls[i].Name, a, *t.intent, &t.sensitiveReads)
		if why == "" {
			kept = append(kept, i)
			continue
		}
		res[i] = errResult(calls[i].ID, refusal(why))
		ev := t.tb.Describe(calls[i])
		ev.State, ev.Note = "error", "blocked by policy"
		t.em.send(Event{Ev: EvTool, Tool: &ev})
		t.addItem(Item{Kind: ItemTool, Tool: &ev})
		t.s.record(audit.Event{
			Time: t.s.now(), User: t.id.Username, SourceIP: t.ip, Action: audit.AIPolicyRefused,
			Resource: a.GVR, Namespace: a.Namespace, Outcome: audit.Denied, Account: t.account(),
			Detail: "via=ai action=read tool=" + calls[i].Name + " reason=" + reconCode(why),
		})
		t.notePolicy("read", a.GVR, a.Namespace, a.Name, reconCode(why))
		if !noted {
			noted = true
			text := "blocked by policy: " + why
			t.addItem(Item{Kind: ItemSys, Text: text})
			t.em.send(Event{Ev: EvSys, Text: text})
		}
	}
	return kept
}

// recentAsk is the text of the person's last three messages, which the read
// guard reads for intent.
func (t *turn) recentAsk() string {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	var parts []string
	for i := len(t.c.history) - 1; i >= 0 && len(parts) < 3; i-- {
		if m := t.c.history[i]; personText(m) {
			parts = append(parts, m.Text)
		}
	}
	return strings.Join(parts, "\n")
}

// runReads runs the read tools at calls[reads...] at most maxParallelReads at a
// time. The start events go out first, the final ones in call order once all
// are done; res gets the results.
func (t *turn) runReads(calls []ToolCall, reads []int, res []ToolResult) {
	if len(reads) == 0 {
		return
	}
	for _, i := range reads {
		ev := t.tb.Describe(calls[i])
		t.em.send(Event{Ev: EvTool, Tool: &ev})
	}
	evs := make([]ToolEvent, len(reads))
	sem := make(chan struct{}, maxParallelReads)
	var wg sync.WaitGroup
	for k, i := range reads {
		sem <- struct{}{}
		wg.Add(1)
		go func() {
			defer func() { <-sem; wg.Done() }()
			res[i], evs[k] = t.tb.Run(t.ctx, calls[i])
		}()
	}
	wg.Wait()
	for _, i := range reads {
		t.s.opt.Stats.Tool(t.account(), calls[i].Name)
	}
	for k := range evs {
		ev := evs[k]
		t.em.send(Event{Ev: EvTool, Tool: &ev})
		t.addItem(Item{Kind: ItemTool, Tool: &ev})
	}
}

// park stores what the turn waits for. The results of the other calls of the
// message are kept until the person answers; then they go out together with
// the answer in one user message.
func (t *turn) park(p *pending, it Item) {
	t.s.mu.Lock()
	defer t.s.mu.Unlock()
	t.c.items = append(t.c.items, it)
	p.itemIdx = len(t.c.items) - 1
	t.c.pend = p
}

func (t *turn) askQuestion(calls []ToolCall, res []ToolResult, idx int, q Question) *endInfo {
	q.Options = slices.Clone(q.Options)
	t.park(&pending{kind: "question", calls: calls, pre: res, idx: idx, question: q}, Item{Kind: ItemQuestion, Question: &q})
	t.em.send(Event{Ev: EvQuestion, Question: &q})
	return &endInfo{End: EndQuestion}
}

func (t *turn) askProposal(calls []ToolCall, res []ToolResult, idx int, card Card) *endInfo {
	// The card ID points to the conversation's shard (ADR 0014).
	card.ID = cardIDFor(t.c.id)
	exp, _ := time.Parse(time.RFC3339, card.Expires)
	p := &pending{kind: "proposal", calls: calls, pre: res, idx: idx, card: card, expires: exp}
	shown := card
	t.addCardSize(card)
	t.park(p, Item{Kind: ItemProposal, Proposal: &shown})
	t.em.send(Event{Ev: EvProposal, Proposal: &shown})
	return &endInfo{End: EndProposal}
}
