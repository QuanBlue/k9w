package ai

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/QuanBlue/k9w/internal/kube"
)

// conv is one conversation. Every field is guarded by Service.mu.
//
// history is append-only: a message that was appended is never changed, because
// the provider checks the assistant messages it gets back. The one exception is
// compaction (compact.go): the oldest messages, whole questions, leave it once
// summary stands for them. The items, which the person sees, always stay.
type conv struct {
	id, key, user string
	model         string // "<provider>/<model>"
	title         string
	last          time.Time
	history       []Message
	size          int
	items         []Item
	usage         Usage
	ns, goal      string // scope and pinned goal of the last question
	// memo is the summary that stands for the turns that were dropped from history (compaction);
	// ctxUsed and ctxMax are the context estimate at the end of the last turn.
	memo            string
	ctxUsed, ctxMax int

	running bool
	cancel  context.CancelFunc
	pend    *pending

	// What the store needs (convpersist.go). cluster is the identity's cluster;
	// rev the revision the browser was given; seq the stored write this copy
	// is based on (0: never stored). dirty: changed since; gen counts the
	// changes. saveTimer is the pending save, saveMu orders the saves. born
	// is when it was started (a deletion of the owner's conversations after
	// it refuses its first write). local: too large to store, so this replica
	// keeps its copy without reading the store (until it is idle).
	cluster   string
	rev       string
	seq       uint64
	dirty     bool
	gen       uint64
	saveTimer *time.Timer
	saveMu    sync.Mutex
	born      time.Time
	local     bool
	// touched is when this copy was last read from, or checked against, the
	// store: a conversation opened again hours later is not idle here.
	touched time.Time
}

// usedAt is when this copy was last needed here: the later of the last turn
// and the last time it was opened.
func (c *conv) usedAt() time.Time {
	if c.touched.After(c.last) {
		return c.touched
	}
	return c.last
}

// pending is what a conversation waits for: the answer to a question or the
// decision on a proposal. The assistant message that made the calls is the
// last one of history; pre holds the answers to its calls that are already
// known, in call order, with a hole at idx for the call that waits.
type pending struct {
	kind  string // "question" or "proposal"
	calls []ToolCall
	pre   []ToolResult
	idx   int

	question Question

	card    Card
	itemIdx int
	expires time.Time
	// used is set by BeginProposal; finished and the two fields after it by
	// finish, with what the write handler saw.
	used, finished bool
	// conflicted: an apply was refused over a field conflict and released, so a
	// force apply of the same card is what the person may confirm next.
	conflicted  bool
	execOutcome string
	execDetail  string
}

// ---- ids and text ----

// randRead is the source of the random bits of newID (a variable for tests).
var randRead = rand.Read

// newID returns 128 random bits as hex.
func newID() string {
	var b [16]byte
	if _, err := randRead(b[:]); err != nil {
		panic("ai: no randomness: " + err.Error())
	}
	return hex.EncodeToString(b[:])
}

// messageSize counts the bytes a message adds to the size of a conversation.
func messageSize(m Message) int {
	n := len(m.Text) + len(m.Raw)
	for _, c := range m.ToolCalls {
		n += len(c.ID) + len(c.Name) + len(c.Input)
	}
	for _, r := range m.ToolResults {
		n += len(r.CallID) + len(r.Content)
	}
	return n
}

// cardSize counts the bytes of the big fields of a card.
func cardSize(c Card) int { return len(c.Before) + len(c.After) }

func errResult(callID, text string) ToolResult {
	return ToolResult{CallID: callID, Content: text, IsError: true}
}

// interrupted answers every call of calls with "interrupted".
func interrupted(calls []ToolCall) []ToolResult {
	out := make([]ToolResult, len(calls))
	for i, c := range calls {
		out[i] = errResult(c.ID, "interrupted")
	}
	return out
}

// ---- the message of the browser ----

var viewRe = regexp.MustCompile(`^[a-z][a-z-]{0,19}$`)

// badTurn is why a message of the browser was refused. Its text is written by
// this package and never echoes the message.
type badTurn string

func (e badTurn) Error() string { return string(e) }

// cleanText drops the control characters except newline and tab.
func cleanText(s string) string {
	if !strings.ContainsFunc(s, isDroppedControl) {
		return s
	}
	return strings.Map(func(r rune) rune {
		if isDroppedControl(r) {
			return -1
		}
		return r
	}, s)
}

func isDroppedControl(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\t' }

// decodeTurn reads the untrusted JSON of a ClientTurn and checks everything
// that does not need the state of a conversation.
func decodeTurn(msg json.RawMessage) (ClientTurn, error) {
	var ct ClientTurn
	if len(msg) > MaxTurnBytes {
		return ct, badTurn("the message is too large")
	}
	if !utf8.Valid(msg) {
		return ct, badTurn("the message is not valid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(msg))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&ct); err != nil {
		return ClientTurn{}, badTurn("the message is not a valid request")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return ClientTurn{}, badTurn("the message is not a valid request")
	}
	for _, f := range []string{ct.Conv, ct.Rev, ct.Model, ct.Question, ct.Proposal} {
		if len(f) > 256 {
			return ClientTurn{}, badTurn("the message is not a valid request")
		}
	}
	if ct.FindingID != "" {
		if !validFindingID(ct.FindingID) || ct.Kind != TurnAsk || ct.Text != "" || ct.Context != nil ||
			len(ct.Mentions) != 0 || len(ct.Files) != 0 || ct.Question != "" || ct.Choice != nil ||
			ct.Proposal != "" || ct.Outcome != "" || ct.Detail != "" || ct.NS != "" || ct.Goal != "" {
			return ClientTurn{}, badTurn("a security finding turn accepts only its id and conversation fields")
		}
		ct.Text = findingQuestion
	}
	if utf8.RuneCountInString(ct.Text) > MaxTextRunes {
		return ClientTurn{}, badTurn("the text is too long")
	}
	if utf8.RuneCountInString(ct.Detail) > MaxDetailRunes {
		return ClientTurn{}, badTurn("the detail is too long")
	}
	ct.Text, ct.Detail = cleanText(ct.Text), cleanText(ct.Detail)
	if !kube.ValidNamespace(ct.NS) {
		return ClientTurn{}, badTurn("the namespace is not valid")
	}
	ct.Goal = cleanGoal(ct.Goal)
	switch ct.Kind {
	case TurnAsk:
		if strings.TrimSpace(ct.Text) == "" {
			return ClientTurn{}, badTurn("the message is empty")
		}
	case TurnAnswer:
		if ct.Question == "" {
			return ClientTurn{}, badTurn("an answer must name its question")
		}
		if ct.Choice == nil && strings.TrimSpace(ct.Text) == "" {
			return ClientTurn{}, badTurn("the answer is empty")
		}
		if ct.Choice != nil && *ct.Choice < 0 {
			return ClientTurn{}, badTurn("the choice is out of range")
		}
	case TurnCompact:
		if ct.Conv == "" {
			return ClientTurn{}, badTurn("there is no conversation to compact")
		}
	case TurnResult:
		if ct.Proposal == "" {
			return ClientTurn{}, badTurn("a result must name its proposal")
		}
		switch ct.Outcome {
		case OutcomeDone, OutcomeFailed, OutcomeRejected:
		default:
			return ClientTurn{}, badTurn("the outcome is not valid")
		}
	default:
		return ClientTurn{}, badTurn("the kind of the message is not valid")
	}
	ct.Context = validContext(ct.Context)
	ms, err := validMentions(ct.Mentions)
	if err != nil {
		return ClientTurn{}, err
	}
	if ct.Kind != TurnAsk {
		ms = nil
	}
	ct.Mentions = ms
	if len(ct.Files) > 0 && ct.Kind != TurnAsk && (ct.Kind != TurnAnswer || ct.Choice != nil) {
		return ClientTurn{}, badTurn("files can only go with a question or a typed answer")
	}
	if ct.Files, err = validFiles(ct.Files); err != nil {
		return ClientTurn{}, err
	}
	return ct, nil
}

// cleanGoal turns a pinned goal into one short line: control characters and line
// breaks become spaces, and it is cut to MaxGoalRunes.
func cleanGoal(s string) string {
	s = strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, s)), " ")
	if utf8.RuneCountInString(s) > MaxGoalRunes {
		s = string([]rune(s)[:MaxGoalRunes])
	}
	return s
}

// mentionNameRe is what an object name may look like in a mention: wider than
// a DNS name (RBAC objects are "system:..."), narrower than kube.ValidName, so
// nothing in it can end the bracket of the note it is written into.
var mentionNameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,252}$`)

// validMentions checks the resources a message names: at most MaxMentions, each
// with a valid gvr, namespace and name. A repeated one is kept once; any invalid
// one refuses the message.
func validMentions(in []Mention) ([]Mention, error) {
	if len(in) == 0 {
		return nil, nil
	}
	if len(in) > MaxMentions {
		return nil, badTurn(fmt.Sprintf("at most %d resources can be mentioned", MaxMentions))
	}
	out := make([]Mention, 0, len(in))
	seen := map[Mention]bool{}
	for _, m := range in {
		g, err := kube.ParseGVR(m.GVR)
		if err != nil || !kube.ValidNamespace(m.Namespace) || !mentionNameRe.MatchString(m.Name) {
			return nil, badTurn("a mentioned resource is not valid")
		}
		m.GVR = g.String()
		if seen[m] {
			continue
		}
		seen[m] = true
		out = append(out, m)
	}
	return out, nil
}

// validContext keeps the fields of c that are valid and blanks the others.
func validContext(c *ViewContext) *ViewContext {
	if c == nil {
		return nil
	}
	out := ViewContext{}
	if kube.ValidNamespace(c.Namespace) {
		out.Namespace = c.Namespace
	}
	if g, err := kube.ParseGVR(c.GVR); err == nil {
		out.GVR = g.String()
	}
	if kube.ValidName(c.Name) {
		out.Name = c.Name
	}
	if viewRe.MatchString(c.View) {
		out.View = c.View
	}
	return &out
}

// ---- snapshot ----

func (c *conv) waiting() string {
	if c.pend == nil {
		return ""
	}
	return c.pend.kind
}

func (c *conv) snapshot() Snapshot {
	var ctxi *CtxInfo
	if c.ctxMax > 0 {
		ctxi = &CtxInfo{Used: c.ctxUsed, Max: c.ctxMax}
	}
	return Snapshot{
		Ctx:     ctxi,
		Rev:     c.rev,
		ID:      c.id,
		Model:   c.model,
		Items:   append([]Item{}, c.items...),
		Waiting: c.waiting(),
		Running: c.running,
		Usage:   c.usage,
		NS:      c.ns,
		Goal:    c.goal,
	}
}

func (c *conv) summary() Summary {
	return Summary{ID: c.id, Title: c.title, Model: c.model, Updated: c.last.UTC().Format(time.RFC3339)}
}

// titleOf cuts the first question to 80 runes.
func titleOf(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if utf8.RuneCountInString(s) <= 80 {
		return s
	}
	return string([]rune(s)[:80])
}

// ---- store operations (callers hold Service.mu) ---

// dropLocked removes c from the store and stops its turn.
func (s *Service) dropLocked(c *conv) {
	delete(s.convs, c.id)
	if c.cancel != nil {
		c.cancel()
	}
}

// sweepLocked drops the copies nobody used or opened for convIdleExpiry (a
// stored conversation is read again when it is opened) and forgets old usage
// counters.
func (s *Service) sweepLocked(now time.Time) {
	for _, c := range s.convs {
		if !c.running && !c.dirty && now.Sub(c.usedAt()) > convIdleExpiry {
			s.dropLocked(c)
		}
	}
	s.lim.sweep(now)
	s.usage.sweep(now)
}

// makeRoomLocked frees a place for a new conversation of key: it drops the
// least recently used idle conversation of the identity when it has too many,
// and the least recently used idle one of the process when the store is full.
// It reports false when nothing can be dropped.
func (s *Service) makeRoomLocked(key string) bool {
	own := 0
	for _, c := range s.convs {
		if c.key == key {
			own++
		}
	}
	if own >= maxConvsPerIdentity {
		v := s.lruLocked(func(c *conv) bool { return c.key == key })
		if v == nil {
			return false
		}
		s.dropLocked(v)
	}
	if len(s.convs) >= maxConvsTotal {
		v := s.lruLocked(func(*conv) bool { return true })
		if v == nil {
			return false
		}
		s.dropLocked(v)
	}
	return true
}

// lruLocked returns the least recently used idle conversation that match
// selects, or nil.
func (s *Service) lruLocked(match func(*conv) bool) *conv {
	var v *conv
	for _, c := range s.convs {
		if c.running || c.dirty || !match(c) {
			continue
		}
		if v == nil || c.usedAt().Before(v.usedAt()) || (c.usedAt().Equal(v.usedAt()) && c.id < v.id) {
			v = c
		}
	}
	return v
}

// appendLocked appends m to the history unless that passes the size cap.
func (c *conv) appendLocked(m Message) bool {
	n := messageSize(m)
	if c.size+n > maxConvBytes {
		return false
	}
	c.history = append(c.history, m)
	c.size += n
	return true
}

// forceLocked appends m whatever the size: used only for the short messages
// that keep the history valid ("interrupted", the placeholder answer).
func (c *conv) forceLocked(m Message) {
	c.history = append(c.history, m)
	c.size += messageSize(m)
}

// closeLocked leaves the history valid after a turn that ended without a
// waiting question or proposal: calls without answers are answered with
// "interrupted", and a history that ends with a user message gets a short
// assistant message, so the next user message does not follow another one.
func (c *conv) closeLocked() {
	if c.pend != nil || len(c.history) == 0 {
		return
	}
	last := c.history[len(c.history)-1]
	if last.Role == RoleAssistant && len(last.ToolCalls) > 0 {
		c.forceLocked(Message{Role: RoleUser, ToolResults: interrupted(last.ToolCalls)})
		last = c.history[len(c.history)-1]
	}
	if last.Role == RoleUser {
		c.forceLocked(Message{Role: RoleAssistant, Text: "(This turn ended before an answer was written.)"})
	}
}

// resultsMessage builds the user message that answers every call of the
// pending assistant message: the known results plus the one for the call that
// waited.
func (p *pending) resultsMessage(text string) Message {
	res := slices.Clone(p.pre)
	res[p.idx] = ToolResult{CallID: p.calls[p.idx].ID, Content: text}
	return Message{Role: RoleUser, ToolResults: res}
}
