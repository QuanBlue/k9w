// Package ai is the read-only assistant: it asks a language model about the
// cluster, lets the model read through the user's own Kubernetes identity,
// and turns what the model wants to change into proposals a person must
// confirm. Nothing in this package can write to the cluster: it reads through
// Reader, and the client behind Reader refuses every request that is not a GET
// (kube.Client.ReadOnly). See docs/decisions/0008-ai-assistant.md.
package ai

import (
	"context"
	"encoding/json"
	"fmt"
	"io"

	"github.com/QuanBlue/k9w/internal/kube"
)

// ---- provider contract ----

// Role of a conversation message.
type Role string

// Roles.
const (
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
)

// Message is one turn of the conversation in a provider-neutral form.
//
// A user message carries Text, or ToolResults (the answers to the tool calls
// of the assistant message before it), never both. An assistant message
// carries Text and/or ToolCalls.
type Message struct {
	Role        Role         `json:"role"`
	Text        string       `json:"text,omitempty"`
	ToolCalls   []ToolCall   `json:"toolCalls,omitempty"`
	ToolResults []ToolResult `json:"toolResults,omitempty"`

	// Raw is the assistant message exactly as the provider returned it (for
	// Anthropic: the content block array, thinking blocks included). An adapter
	// that set Raw must send it back unchanged instead of rebuilding the
	// message from Text and ToolCalls; RawOf names that adapter's type, and an
	// adapter ignores Raw written by another type.
	Raw   json.RawMessage `json:"raw,omitempty"`
	RawOf string          `json:"rawOf,omitempty"`
}

// ToolCall is the model asking for a tool.
type ToolCall struct {
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

// ToolResult answers one ToolCall.
type ToolResult struct {
	CallID  string `json:"callId"`
	Content string `json:"content"`
	IsError bool   `json:"isError,omitempty"`
}

// ToolDef describes a tool to the model. Schema is a JSON Schema object with
// "additionalProperties": false and every property listed in "required".
type ToolDef struct {
	Name        string
	Description string
	Schema      json.RawMessage
}

// Request is one model call.
type Request struct {
	Model string
	// Effort is the provider's effort level ("low", "medium", "high", ...);
	// empty leaves the provider default.
	Effort    string
	System    string
	Tools     []ToolDef
	Messages  []Message
	MaxTokens int
}

// StopReason says why the model stopped.
type StopReason string

// Stop reasons.
const (
	StopEnd       StopReason = "end"        // finished its answer
	StopToolUse   StopReason = "tool_use"   // wants tools run
	StopMaxTokens StopReason = "max_tokens" // output cut at MaxTokens
	StopRefusal   StopReason = "refusal"    // the provider declined
)

// Usage counts tokens of one model call.
type Usage struct {
	InputTokens  int64 `json:"in"`
	OutputTokens int64 `json:"out"`
}

// Add adds o to u.
func (u *Usage) Add(o Usage) {
	u.InputTokens += o.InputTokens
	u.OutputTokens += o.OutputTokens
}

// Response is the complete answer to a Request.
type Response struct {
	Message Message
	Stop    StopReason
	Usage   Usage
}

// Provider talks to one model API. Implementations are safe for concurrent
// use and hold no conversation state.
type Provider interface {
	// Complete runs one model call with streaming. onText receives the visible
	// text as it arrives (never thinking, never tool input); it may be nil. The
	// returned Response holds the whole assistant message. A ctx that ends
	// aborts the HTTP request.
	Complete(ctx context.Context, req Request, onText func(delta string)) (*Response, error)
}

// ProviderError is a failed model call. Message is safe to show to the user:
// it never contains the API key or the request body.
type ProviderError struct {
	// Status is the HTTP status, or 0 for a network or protocol failure.
	Status int
	// Code is a short machine name: "auth", "rate_limited", "overloaded",
	// "bad_request", "not_found", "network", "protocol", "timeout".
	Code      string
	Message   string
	Retryable bool
}

func (e *ProviderError) Error() string {
	return fmt.Sprintf("model provider: %s (%d): %s", e.Code, e.Status, e.Message)
}

// GuardError is a policy refusal returned by a Reader guard (such as the
// Telegram guard refusing Secrets or out-of-scope namespaces). kerr relays
// Message to the model instead of turning it into a generic 403 RBAC refusal;
// arbitrary Kubernetes API server errors are never GuardErrors.
type GuardError struct {
	Message string
}

func (e *GuardError) Error() string { return e.Message }

// ---- cluster reading ----

// Reader is everything the assistant may ask the cluster. It has no method
// that changes anything, and no exec. *kube.Client implements it; the
// assistant is only ever given a client made with kube.Client.ReadOnly, whose
// transport refuses non-GET requests.
type Reader interface {
	Resources(ctx context.Context) ([]kube.APIResource, error)
	Lookup(ctx context.Context, gvr kube.GVR) (kube.APIResource, bool, error)
	ListTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error)
	GetObject(ctx context.Context, gvr kube.GVR, ns, name string) (kube.Object, error)
	Describe(ctx context.Context, gvr kube.GVR, ns, name string) (string, error)
	Logs(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error)
	PodMetrics(ctx context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error)
	NodeMetrics(ctx context.Context, sel kube.Selectors) (map[string]kube.Usage, error)
	HelmReleases(ctx context.Context, ns string) ([]kube.HelmInfo, string, error)
	HelmHistory(ctx context.Context, ns, name string) ([]kube.HelmInfo, error)
	HelmGet(ctx context.Context, ns, name string, revision int) (*kube.HelmRelease, error)
	// RollbackAccess lists what a rollback between two manifests of a release
	// asks of the API server (kube.Client.RollbackAccess). It writes nothing.
	RollbackAccess(ctx context.Context, ns, cur, tgt string) ([]kube.Access, error)
	// CanList asks the API server, as the person, whether they may list gvr in
	// ns ("" for a cluster-scoped resource or all namespaces): nil when they
	// may, the API error (a 403 *kube.StatusError) when not. It reads one
	// object at most. The metrics tool uses it before it queries Prometheus.
	CanList(ctx context.Context, gvr kube.GVR, ns string) error
}

var _ Reader = (*kube.Client)(nil)

// ---- tools ----

// Tool names. The first group reads the cluster; the last two talk to the
// person and never touch the cluster.
const (
	ToolListKinds    = "list_kinds"
	ToolList         = "list"
	ToolGetYAML      = "get_yaml"
	ToolDescribe     = "describe"
	ToolEvents       = "events"
	ToolLogs         = "logs"
	ToolUsage        = "usage"
	ToolHelmList     = "helm_list"
	ToolHelmHistory  = "helm_history"
	ToolHelmValues   = "helm_values"
	ToolHelmManifest = "helm_manifest"
	// ToolQueryMetrics is in metrics.go; listed here so the tool names are in one place.

	ToolAskUser       = "ask_user"
	ToolProposeAction = "propose_action"
)

// Limits on what one tool result may hold.
const (
	MaxToolResultBytes = 64 << 10
	MaxListRows        = 200
	MaxEventRows       = 100
	DefaultLogLines    = 200
	MaxLogLines        = 1000
)

// ---- questions and proposals ----

// Question is the model asking the person something only they know.
type Question struct {
	// ID is the tool call id; the answer names it.
	ID   string `json:"id"`
	Text string `json:"text"`
	// Options are up to 4 short choices; the person may always type instead.
	Options []string `json:"options"`
}

// Action kinds a proposal may carry: exactly the write actions k9w already has.
const (
	ActionScale        = "scale"
	ActionRestart      = "restart"
	ActionDelete       = "delete"
	ActionApply        = "apply"
	ActionHelmRollback = "helm_rollback"
	ActionConnect      = "connect"
)

// Action is a change the model proposes. It is input from the model and is
// checked against the cluster before a person ever sees it.
type Action struct {
	Kind      string `json:"kind"`
	GVR       string `json:"gvr"` // "v1/pods", "apps/v1/deployments"; unused for helm_rollback
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	// Replicas is the new count (scale).
	Replicas *int32 `json:"replicas,omitempty"`
	// YAML is the whole object after the change (apply).
	YAML string `json:"yaml,omitempty"`
	// Revision is the release revision to return to (helm_rollback).
	Revision int `json:"revision,omitempty"`
	// Connect: container, target host/IP, TCP port, and optional TLS handshake check.
	Container string `json:"container,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	TLS       bool   `json:"tls,omitempty"`
	// Reason, Risk and Undo are the model's words; the card shows them as such.
	Reason string `json:"reason"`
	Risk   string `json:"risk"`
	Undo   string `json:"undo"`
}

// Card is a checked proposal as the browser shows it. Everything except
// Reason, Risk and Undo was read from the cluster by the server.
type Card struct {
	ID        string `json:"id"`
	Kind      string `json:"kind"`
	GVR       string `json:"gvr"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Reason    string `json:"reason"`
	Risk      string `json:"risk"`
	Undo      string `json:"undo"`

	// Executable is false when the server would refuse the action anyway
	// (read-only server, Secret, missing object); Blocked says why, and the
	// card then only explains what to do by hand.
	Executable bool   `json:"executable"`
	Blocked    string `json:"blocked,omitempty"`
	// TypeName asks the person to type the object name to confirm (delete,
	// helm_rollback).
	TypeName bool `json:"typeName"`

	// Scale: current and new replica count.
	ReplicasFrom *int32 `json:"replicasFrom,omitempty"`
	ReplicasTo   *int32 `json:"replicasTo,omitempty"`
	// Apply: the object now and after, as YAML; ResourceVersion is the one the
	// "after" document carries, so a change in between is a conflict.
	Before          string `json:"before,omitempty"`
	After           string `json:"after,omitempty"`
	ResourceVersion string `json:"resourceVersion,omitempty"`
	// Helm rollback: current and target revision.
	RevisionFrom int `json:"revisionFrom,omitempty"`
	RevisionTo   int `json:"revisionTo,omitempty"`
	// Connect: container, target host/IP, TCP port, and whether to test TLS.
	Container string `json:"container,omitempty"`
	Host      string `json:"host,omitempty"`
	Port      int    `json:"port,omitempty"`
	TLS       bool   `json:"tls,omitempty"`
	// Impact is a short server-made note: owner, pods affected.
	Impact string `json:"impact,omitempty"`
	// Warnings are server-made cautions (a system namespace, a large scale-up);
	// a card with one also asks for the name to be typed.
	Warnings []string `json:"warnings,omitempty"`
	// Expires is RFC 3339.
	Expires string `json:"expires"`
}

// Executed describes a write request that claims to carry out a proposal. The
// write handlers fill it from the request they are about to run.
type Executed struct {
	Kind      string
	GVR       string
	Namespace string
	Name      string
	Replicas  *int32
	// Body is the request body of an apply, byte for byte.
	Body     []byte
	Revision int
	// Connect fields checked against the card.
	Container string
	Host      string
	Port      int
	TLS       bool
	// Force is the force flag of an apply or of a delete; GracePeriodSeconds and
	// PropagationPolicy are options of a delete the request carried. A card
	// proposes none of them (see matchesCard).
	Force              bool
	GracePeriodSeconds *int64
	PropagationPolicy  string
}

// ---- events sent to the browser ----

// ToolEvent tells the browser a read is running or done. It never carries the
// data that was read.
type ToolEvent struct {
	Call string `json:"call"`
	Name string `json:"name"`
	// Target is a short human label: "pods in default", "logs api-7d9/app".
	Target string `json:"target"`
	// State is "start", "ok" or "error".
	State string `json:"state"`
	// Note is a short result summary: "42 rows", "forbidden".
	Note string `json:"note,omitempty"`
	// Ms is how long the read took, in milliseconds (set on the final event only).
	Ms int64 `json:"ms,omitempty"`
}

// Why a turn ended.
const (
	EndAnswer   = "answer"   // the model finished
	EndQuestion = "question" // waiting for the person's answer
	EndProposal = "proposal" // waiting for a decision on a proposal
	EndLimit    = "limit"    // tool-call or size limit reached
	EndRefusal  = "refusal"  // the provider declined
	EndStopped  = "stopped"  // the person stopped it
)

// Sink receives what a turn produces. Calls come from one goroutine. A method
// returning false means the browser is gone and the turn should stop.
type Sink interface {
	Text(delta string) bool
	Tool(ToolEvent) bool
	Question(Question) bool
	Proposal(Card) bool
}
