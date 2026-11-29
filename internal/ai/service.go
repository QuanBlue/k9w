package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// Options for NewService.
type Options struct {
	Config *Config
	// Reader returns the read-only view of the cluster for one identity. The
	// application passes factory.For(id) then ReadOnly(); the service has no
	// other way to reach the cluster.
	Reader func(kube.Identity) (Reader, error)
	// ReadOnly is the server's read-only feature flag: proposals are then
	// never executable.
	ReadOnly bool
	// SecretReveal is the server's secret-reveal flag; it changes nothing for
	// the assistant today (Secrets are never proposed for apply) and is kept
	// so the card can say why.
	SecretReveal bool
	Audit        audit.Auditor
	Logger       *slog.Logger
	Now          func() time.Time
	// HTTPClient is used for model calls; nil builds the default.
	HTTPClient *http.Client
	// NewProvider replaces ProviderConfig.NewProvider in tests.
	NewProvider func(*ProviderConfig) (Provider, error)
}

// Service is the assistant: conversations in memory, the agent loop, the
// proposals waiting for a decision. It is safe for concurrent use.
//
// Nothing here writes to the cluster. The service reads through the Reader it
// is given; a change happens only when a person confirms a proposal and the
// existing write handler carries it out (BeginProposal checks that request
// against the proposal).
type Service struct {
	opt   Options
	cfg   *Config
	aud   audit.Auditor
	log   *slog.Logger
	now   func() time.Time
	sleep func(context.Context, time.Duration) error

	mu      sync.Mutex
	closed  bool
	convs   map[string]*conv
	running map[string]*conv // by identity key: the conversation with a running turn
	lim     *limiter

	pmu       sync.Mutex
	providers map[string]Provider
}

// ErrNotAllowed is returned when the identity may not use the assistant.
var ErrNotAllowed = errors.New("ai: not allowed for this user")

// NewService validates o and builds the service.
func NewService(o Options) (*Service, error) {
	if o.Config == nil || o.Reader == nil {
		return nil, errors.New("ai: missing configuration or reader")
	}
	s := &Service{
		opt:       o,
		cfg:       o.Config,
		aud:       o.Audit,
		log:       o.Logger,
		now:       o.Now,
		sleep:     sleepCtx,
		convs:     map[string]*conv{},
		running:   map[string]*conv{},
		lim:       newLimiter(),
		providers: map[string]Provider{},
	}
	if s.aud == nil {
		s.aud = audit.Nop{}
	}
	if s.log == nil {
		s.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	if s.now == nil {
		s.now = time.Now
	}
	return s, nil
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func (s *Service) record(e audit.Event) { s.aud.Record(e) }

// toolLimit is the tool-call cap of one turn.
func (s *Service) toolLimit() int {
	if n := s.cfg.Limits.ToolCallsPerTurn; n > 0 {
		return n
	}
	return DefaultToolCallsPerTurn
}

// provider returns the adapter of pc, built once per provider id.
func (s *Service) provider(pc *ProviderConfig) (Provider, error) {
	s.pmu.Lock()
	defer s.pmu.Unlock()
	if p, ok := s.providers[pc.ID]; ok {
		return p, nil
	}
	var p Provider
	var err error
	if s.opt.NewProvider != nil {
		p, err = s.opt.NewProvider(pc)
	} else {
		p, err = pc.NewProvider(s.opt.HTTPClient)
	}
	if err != nil {
		return nil, err
	}
	if p == nil {
		return nil, errors.New("ai: no provider")
	}
	s.providers[pc.ID] = p
	return p, nil
}

// Close stops running turns and drops every conversation.
func (s *Service) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	for _, c := range s.convs {
		s.dropLocked(c)
	}
	for _, c := range s.running {
		if c.cancel != nil {
			c.cancel()
		}
	}
}

// Allowed reports whether id may use the assistant.
func (s *Service) Allowed(id kube.Identity) bool { return s.cfg.Allowed(id.Groups, id.Dev) }

// Info is what the browser needs to offer the assistant to id.
func (s *Service) Info(id kube.Identity) (Info, error) {
	if !s.Allowed(id) {
		return Info{}, ErrNotAllowed
	}
	return Info{Models: s.cfg.ModelList(), ReadOnly: s.opt.ReadOnly, ToolCallsPerTurn: s.toolLimit()}, nil
}

// Conversations lists id's conversations, newest first.
func (s *Service) Conversations(id kube.Identity) []Summary {
	key := id.Key()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(s.now())
	var cs []*conv
	for _, c := range s.convs {
		if c.key == key {
			cs = append(cs, c)
		}
	}
	slices.SortFunc(cs, func(a, b *conv) int {
		if x := b.last.Compare(a.last); x != 0 {
			return x
		}
		return strings.Compare(a.id, b.id)
	})
	out := make([]Summary, len(cs))
	for i, c := range cs {
		out[i] = c.summary()
	}
	return out
}

// Conversation returns one of id's conversations.
func (s *Service) Conversation(id kube.Identity, conv string) (Snapshot, bool) {
	key := id.Key()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sweepLocked(s.now())
	c := s.convs[conv]
	if c == nil || c.key != key {
		return Snapshot{}, false
	}
	return c.snapshot(), true
}

// Delete removes one of id's conversations, stopping its turn.
func (s *Service) Delete(id kube.Identity, conv string) bool {
	key := id.Key()
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.convs[conv]
	if c == nil || c.key != key {
		return false
	}
	s.dropLocked(c)
	return true
}

// DropUser removes every conversation of a username (logout, account change).
func (s *Service) DropUser(username string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, c := range s.convs {
		if c.user == username {
			s.dropLocked(c)
		}
	}
}

// ---- one turn ----

const (
	noteInternal  = "Something went wrong inside the assistant. Try again."
	noteSizeLimit = "This conversation has reached its size limit. Start a new conversation to continue."
)

// endInfo is how a turn ended.
type endInfo struct {
	End, Code, Note string
	// failed marks a turn that ended in a provider or internal error, for audit.
	failed bool
}

// emitter delivers events to the browser. Once the browser is gone it stops
// delivering and cancels the turn; the closing EvDone is sent exactly once.
type emitter struct {
	mu       sync.Mutex
	emit     func(Event) bool
	cancel   context.CancelFunc
	gone     bool
	finished bool
}

func (e *emitter) send(ev Event) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.gone || e.finished {
		return false
	}
	if !e.emit(ev) {
		e.gone = true
		if e.cancel != nil {
			e.cancel()
		}
		return false
	}
	return true
}

// done sends the closing event unless one was sent already.
func (e *emitter) done(ev Event) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.finished {
		return
	}
	e.finished = true
	e.emit(ev)
}

// rejection refuses a turn before it starts.
type rejection struct{ code, note string }

// Turn runs one turn for id and reports it through emit, ending with one
// EvDone event (also for errors). It returns when the turn is over or ctx
// ends. msg is a ClientTurn as JSON, untrusted. emit returning false means the
// browser is gone. ip is the client address, for the audit log.
func (s *Service) Turn(ctx context.Context, id kube.Identity, ip netip.Addr, msg json.RawMessage, emit func(Event) bool) {
	if emit == nil {
		emit = func(Event) bool { return true }
	}
	em := &emitter{emit: emit}
	t := &turn{s: s, id: id, ip: ip, em: em}
	defer func() {
		if r := recover(); r != nil {
			t.abort(endInfo{End: EndError, Code: "internal", Note: noteInternal, failed: true})
		}
	}()
	t.key = id.Key()
	if t.begin(ctx, msg) {
		t.run()
	}
}

func (t *turn) reject(code, note string) {
	t.em.done(Event{Ev: EvDone, End: EndError, Code: code, Note: note})
}

// abort ends the turn after a panic: whatever else fails, the browser gets its
// closing event.
func (t *turn) abort(end endInfo) {
	defer func() {
		if recover() != nil {
			t.reject(end.Code, end.Note)
		}
	}()
	t.finish(end)
	t.reject(end.Code, end.Note)
}

// begin checks the message and the limits and commits the message to the
// conversation. It reports false when the turn is over already.
func (t *turn) begin(parent context.Context, msg json.RawMessage) bool {
	s := t.s
	now := s.now()
	if !s.cfg.Allowed(t.id.Groups, t.id.Dev) {
		s.record(audit.Event{Time: now, User: t.id.Username, SourceIP: t.ip, Action: audit.FeatureDenied, Resource: "ai", Outcome: audit.Denied})
		t.reject("forbidden", "The assistant is not available for your account.")
		return false
	}
	ct, err := decodeTurn(msg)
	if err != nil {
		t.reject("bad_request", err.Error())
		return false
	}
	t.ctx, t.cancel = context.WithCancel(parent)
	t.em.cancel = t.cancel

	rej, preEnd, audits := func() (*rejection, *endInfo, []audit.Event) {
		s.mu.Lock()
		defer s.mu.Unlock()
		return t.admitLocked(ct, now)
	}()
	for _, e := range audits {
		s.record(e)
	}
	if rej != nil {
		t.cancel()
		t.reject(rej.code, rej.note)
		return false
	}
	t.em.send(Event{Ev: EvConv, Conv: t.c.id})
	if preEnd != nil {
		t.finish(*preEnd)
		return false
	}
	return true
}

// admitLocked applies steps 3 to 5 of Turn. On success it has marked the
// conversation as running, appended the person's message to its history and
// set t.c, t.pc and t.mc; a turn that is accepted but cannot go on (size cap)
// comes back with preEnd. Nothing is changed when it returns a rejection,
// except that a request is counted against the rate limit.
func (t *turn) admitLocked(ct ClientTurn, now time.Time) (rej *rejection, preEnd *endInfo, audits []audit.Event) {
	s := t.s
	if s.closed {
		return &rejection{"internal", "The assistant is shutting down."}, nil, nil
	}
	s.sweepLocked(now)
	lim := s.cfg.Limits
	if lim.TokensPerDay > 0 && s.lim.tokensToday(t.key, now) >= int64(lim.TokensPerDay) {
		return &rejection{"rate_limited", fmt.Sprintf(
			"The daily limit of %d tokens is used up. It resets at 00:00 UTC; try again in about %s.",
			lim.TokensPerDay, humanWait(untilMidnight(now)))}, nil, nil
	}
	if lim.RequestsPerMinute > 0 {
		if w := s.lim.requestWait(t.key, now, lim.RequestsPerMinute); w > 0 {
			return &rejection{"rate_limited", fmt.Sprintf(
				"The limit of %d requests per minute is reached; try again in about %s.",
				lim.RequestsPerMinute, humanWait(w))}, nil, nil
		}
	}
	if s.running[t.key] != nil {
		return &rejection{"busy", "Another request of yours is still running. Wait for it to finish or stop it."}, nil, nil
	}
	if lim.RequestsPerMinute > 0 {
		s.lim.noteRequest(t.key, now)
	}

	// The conversation and the model.
	fresh := ct.Conv == ""
	var c *conv
	model := ct.Model
	if fresh {
		switch {
		case ct.Kind != TurnAsk:
			return &rejection{"bad_request", "A new conversation starts with a question."}, nil, nil
		case model == "":
			return &rejection{"bad_request", "Choose a model."}, nil, nil
		}
	} else {
		c = s.convs[ct.Conv]
		if c == nil || c.key != t.key {
			return &rejection{"not_found", "That conversation does not exist (any more)."}, nil, nil
		}
		if model == "" {
			model = c.model
		}
	}
	pc, mc, ok := s.cfg.Model(model)
	if !ok {
		return &rejection{"bad_request", "That model is not available."}, nil, nil
	}

	// What the message does to the history.
	var (
		msg      Message
		items    []Item
		decided  *pending // a proposal this message decides
		decision string   // its outcome
		p        *pending
	)
	userMsg := Message{Role: RoleUser, Text: contextNote(ct.Context) + ct.Text}
	if !fresh {
		p = c.pend
	}
	switch {
	case fresh || (ct.Kind == TurnAsk && p == nil):
		msg = userMsg
		items = []Item{{Kind: ItemUser, Text: ct.Text}}
	case ct.Kind == TurnAsk && p.kind == "question":
		msg = p.resultsMessage("The person answered: " + ct.Text)
		items = []Item{{Kind: ItemAnswer, Text: ct.Text}}
	case ct.Kind == TurnAsk:
		var text string
		text, decision = p.decision(now, OutcomeRejected, "the person wrote a new message instead")
		msg = p.resultsMessage(text + "\n\nThe person then wrote a new message:\n\n" + userMsg.Text)
		items = []Item{{Kind: ItemUser, Text: ct.Text}}
		decided = p
	case ct.Kind == TurnAnswer:
		if p == nil || p.kind != "question" || ct.Question != p.question.ID {
			return &rejection{"bad_request", "No question is waiting for that answer."}, nil, nil
		}
		text := ct.Text
		if ct.Choice != nil {
			if *ct.Choice >= len(p.question.Options) {
				return &rejection{"bad_request", "That choice does not exist."}, nil, nil
			}
			text = p.question.Options[*ct.Choice]
		}
		msg = p.resultsMessage("The person answered: " + text)
		items = []Item{{Kind: ItemAnswer, Text: text}}
	default: // TurnResult
		if p == nil || p.kind != "proposal" || !constantEq(ct.Proposal, p.card.ID) {
			return &rejection{"bad_request", "No proposal is waiting for that result."}, nil, nil
		}
		var text string
		text, decision = p.decision(now, ct.Outcome, ct.Detail)
		msg = p.resultsMessage(text)
		decided = p
	}

	// Commit.
	if fresh {
		if !s.makeRoomLocked(t.key) {
			return &rejection{"busy", "The assistant is busy; try again in a moment."}, nil, nil
		}
		c = &conv{id: newID(), key: t.key, user: t.id.Username, title: titleOf(ct.Text)}
		s.convs[c.id] = c
	}
	c.model = model
	c.last = now
	c.running, c.cancel = true, t.cancel
	s.running[t.key] = c
	t.c, t.pc, t.mc, t.acquired = c, pc, mc, true

	if decided != nil {
		c.items[decided.itemIdx].Outcome = decision
		audits = append(audits, withIP(proposalAudit(c, decided, decision, now), t.ip))
	}
	if c.size+messageSize(msg) > maxConvBytes {
		// Answer what waits so the history stays valid, then stop.
		if p != nil {
			c.forceLocked(Message{Role: RoleUser, ToolResults: interrupted(p.calls)})
			c.pend = nil
		}
		return nil, &endInfo{End: EndLimit, Note: noteSizeLimit}, audits
	}
	c.appendLocked(msg)
	c.items = append(c.items, items...)
	if p != nil {
		c.pend = nil
	}
	return nil, nil, audits
}

func withIP(e audit.Event, ip netip.Addr) audit.Event {
	e.SourceIP = ip
	return e
}

func constantEq(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	var d byte
	for i := 0; i < len(a); i++ {
		d |= a[i] ^ b[i]
	}
	return d == 0
}
