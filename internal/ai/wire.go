package ai

// The JSON exchanged with the browser. docs/api.md describes the same shapes;
// change both together.

// Kinds of ClientTurn.
const (
	TurnAsk    = "ask"    // a new question or follow-up from the person
	TurnAnswer = "answer" // the answer to a Question
	TurnResult = "result" // the decision on a proposal: carried out, failed or rejected
	// TurnCompact asks the server to summarise the older turns of the conversation now (/compact).
	TurnCompact = "compact"
)

// Outcomes a browser may report for a proposal. The server trusts "rejected"
// only; whether a write really happened is what the write handler recorded.
const (
	OutcomeDone     = "done"
	OutcomeFailed   = "failed"
	OutcomeRejected = "rejected"
)

// Limits on what a browser may send.
const (
	MaxTurnBytes   = 64 << 10
	MaxTextRunes   = 10500 // 8000 of the person plus up to 3 quotes of 2000 (web/src/ai/cite.ts)
	MaxDetailRunes = 500
	MaxGoalRunes   = 300
	MaxMentions    = 5
)

// ClientTurn is the payload of the WebSocket op "ai" (field "ai" of the
// client message).
type ClientTurn struct {
	// Conv is the conversation id; empty starts a new conversation.
	Conv string `json:"conv"`
	// Rev is the revision of the conversation the browser shows (Snapshot.Rev,
	// or the Rev of the last EvDone). When it is not the current one, another
	// tab or replica changed the conversation and the turn is refused with code
	// "conflict". Empty skips the check.
	Rev string `json:"rev,omitempty"`
	// Model is "<provider>/<model>" from the config endpoint. Required for a
	// new conversation; on a later turn a different value switches the model.
	Model string `json:"model"`
	Kind  string `json:"kind"`
	// FindingID asks the browser assistant to explain a server-loaded finding.
	FindingID string `json:"findingId,omitempty"`
	// Text is the question (ask), or a typed answer (answer).
	Text string `json:"text"`
	// Context is what the person is looking at; only read with Kind ask.
	Context *ViewContext `json:"context,omitempty"`
	// Mentions are the resources the person named with @ in the question (at
	// most MaxMentions); only read with Kind ask. Like Context a hint for the
	// model: the reads still run with the person's own permissions.
	Mentions []Mention `json:"mentions,omitempty"`
	// Files are text files the person attached (at most MaxFiles, MaxFileBytes
	// together); read with Kind ask and with a typed answer. See files.go.
	Files []ClientFile `json:"files,omitempty"`
	// Question and Choice answer a Question: Choice indexes its options; a
	// typed answer leaves Choice nil.
	Question string `json:"question,omitempty"`
	Choice   *int   `json:"choice,omitempty"`
	// Proposal, Outcome and Detail report on a proposal. Detail is the reason
	// of a rejection or the error text of a failure.
	Proposal string `json:"proposal,omitempty"`
	Outcome  string `json:"outcome,omitempty"`
	Detail   string `json:"detail,omitempty"`
	// NS scopes the conversation to one namespace and Goal pins a goal for it;
	// both are only read with Kind ask, and an empty value clears them. They are
	// guidance for the model, not a limit: the reads still run with the person's
	// own permissions.
	NS   string `json:"ns,omitempty"`
	Goal string `json:"goal,omitempty"`
}

// ViewContext is where the person is in the UI. It is a hint for the model,
// passed in the user message; it grants nothing.
type ViewContext struct {
	Namespace string `json:"namespace"`
	GVR       string `json:"gvr"`
	Name      string `json:"name"`
	// View is "table", "describe", "yaml", "logs", ...
	View string `json:"view"`
}

// Mention is one resource the person pointed at with @: a hint for the model
// to look at it, passed in the user message. It grants nothing and carries no
// data: the model reads the object with its tools, as the person.
type Mention struct {
	GVR       string `json:"gvr"`
	Namespace string `json:"namespace,omitempty"`
	Name      string `json:"name"`
}

// Event names.
const (
	EvConv     = "conv"     // first event of a turn: the conversation id
	EvText     = "text"     // a piece of the answer
	EvTool     = "tool"     // a read started or ended
	EvQuestion = "question" // the model asks the person
	EvProposal = "proposal" // a checked proposal to confirm
	EvSys      = "sys"      // a line about the conversation itself ("context compacted")
	EvDone     = "done"     // last event of a turn
)

// Event is one frame of a turn, as sent to the browser inside the WebSocket
// frame of the stream.
type Event struct {
	Ev       string     `json:"ev"`
	Conv     string     `json:"conv,omitempty"`
	Text     string     `json:"text,omitempty"`
	Tool     *ToolEvent `json:"tool,omitempty"`
	Question *Question  `json:"question,omitempty"`
	Proposal *Card      `json:"proposal,omitempty"`
	// End, Usage and Note come with EvDone. End is one of the End* values;
	// Note is a short text for the person (why a limit was hit, a provider
	// error in plain words); Code is a machine name for errors ("rate_limited",
	// "provider", "busy", "bad_request", "not_found", "forbidden").
	End   string `json:"end,omitempty"`
	Usage *Usage `json:"usage,omitempty"`
	Note  string `json:"note,omitempty"`
	Code  string `json:"code,omitempty"`
	// Ctx comes with EvDone: how full the context window is.
	Ctx *CtxInfo `json:"ctx,omitempty"`
	// Rev comes with EvDone of a turn that changed the conversation: its new
	// revision, to send with the next turn.
	Rev string `json:"rev,omitempty"`
}

// EndError is the End value of a turn that failed; Code and Note say how.
const EndError = "error"

// Info is the answer of GET /api/ai/config.
type Info struct {
	Models []ModelInfo `json:"models"`
	// ReadOnly is true when the server refuses writes: proposals then only
	// explain what to do by hand.
	ReadOnly         bool `json:"readOnly"`
	ToolCallsPerTurn int  `json:"toolCallsPerTurn"`
	// UserKeys is true when at least one provider accepts a personal API key
	// (GET/PUT/DELETE /api/ai/keys).
	UserKeys bool `json:"userKeys,omitempty"`
	// QuestionLog says which questions admins can read: "off", "refused" or
	// "all". The UI tells the person.
	QuestionLog string `json:"questionLog"`
}

// Item kinds of a Snapshot.
const (
	ItemUser     = "user"     // Text: what the person asked
	ItemText     = "text"     // Text: what the model answered
	ItemTool     = "tool"     // Tool: a finished read
	ItemQuestion = "question" // Question
	ItemAnswer   = "answer"   // Text: the person's answer
	ItemProposal = "proposal" // Proposal, and Outcome once decided
	ItemNote     = "note"     // Text: a limit, an error, a stop
	ItemSys      = "sys"      // Text: a line about the conversation itself, shown dim
)

// Item is one thing the conversation view shows.
type Item struct {
	Kind     string     `json:"kind"`
	Text     string     `json:"text,omitempty"`
	Tool     *ToolEvent `json:"tool,omitempty"`
	Question *Question  `json:"question,omitempty"`
	Proposal *Card      `json:"proposal,omitempty"`
	// Outcome of a decided proposal: "done", "failed", "rejected", "expired".
	Outcome string `json:"outcome,omitempty"`
	// Logged: the person wrote it while the question log was on, and was told so.
	Logged bool `json:"logged,omitempty"`
	// Files went with what the person wrote.
	Files []FileInfo `json:"files,omitempty"`
}

// Snapshot is a conversation as the browser redraws it after a reload
// (GET /api/ai/conversations/{id}).
type Snapshot struct {
	ID string `json:"id"`
	// Rev is the revision of the conversation (see ClientTurn.Rev).
	Rev   string `json:"rev,omitempty"`
	Model string `json:"model"`
	Items []Item `json:"items"`
	// Waiting is "", "question" or "proposal": what the conversation waits for.
	Waiting string `json:"waiting"`
	Running bool   `json:"running"`
	Usage   Usage  `json:"usage"`
	// NS and Goal are the scope and the pinned goal of the last question.
	NS   string `json:"ns,omitempty"`
	Goal string `json:"goal,omitempty"`
	// Ctx is how full the context window was at the end of the last turn.
	Ctx *CtxInfo `json:"ctx,omitempty"`
}

// Summary is one line of GET /api/ai/conversations.
type Summary struct {
	ID    string `json:"id"`
	Title string `json:"title"` // the first question, cut to 80 runes
	Model string `json:"model"`
	// Updated is RFC 3339.
	Updated string `json:"updated"`
}
