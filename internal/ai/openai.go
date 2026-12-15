package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
)

const openAIDefaultBase = "https://api.openai.com/v1"

// openAI talks to any OpenAI-compatible Chat Completions server (OpenAI,
// Ollama, vLLM, LiteLLM) over plain HTTP with streaming.
type openAI struct {
	base string
	key  string
	hc   *http.Client
	log  *slog.Logger
	// compat is the "openai-compatible" type: a server of unknown make, so the
	// request carries only fields every such server knows (max_tokens rather
	// than max_completion_tokens).
	compat bool
}

// NewOpenAICompatible returns a Provider for any server that speaks the Chat
// Completions wire format (vLLM, Ollama, LM Studio, OpenRouter, LiteLLM, Groq).
// baseURL is required. It differs from NewOpenAI in the request body only: the
// token cap is sent as max_tokens, and reasoning_effort only when the model
// configures an effort.
func NewOpenAICompatible(baseURL, apiKey string, hc *http.Client) Provider {
	return newOpenAI(baseURL, apiKey, hc, true, slog.Default())
}

// NewOpenAI returns a Provider for the Chat Completions API. baseURL "" means
// https://api.openai.com/v1; otherwise it is the full prefix, usually ending in
// /v1. apiKey may be empty (local servers). hc nil means a client with dial,
// TLS and response-header timeouts but no overall timeout.
func NewOpenAI(baseURL, apiKey string, hc *http.Client) Provider {
	return newOpenAI(baseURL, apiKey, hc, false, slog.Default())
}

func newOpenAI(baseURL, apiKey string, hc *http.Client, compat bool, log *slog.Logger) *openAI {
	if baseURL == "" {
		baseURL = openAIDefaultBase
	}
	if hc == nil {
		hc = newStreamClient()
	} else {
		hc = noRedirects(hc)
	}
	return &openAI{base: strings.TrimRight(baseURL, "/"), key: apiKey, hc: hc, compat: compat, log: log}
}

// ---- request ----

type oFunctionDef struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

type oTool struct {
	Type     string       `json:"type"`
	Function oFunctionDef `json:"function"`
}

type oCallFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type oToolCall struct {
	ID       string        `json:"id"`
	Type     string        `json:"type"`
	Function oCallFunction `json:"function"`
}

type oMessage struct {
	Role       string      `json:"role"`
	Content    any         `json:"content"`
	ToolCalls  []oToolCall `json:"tool_calls,omitempty"`
	ToolCallID string      `json:"tool_call_id,omitempty"`
}

type oStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

// oRequest is the request body; it has no temperature.
type oRequest struct {
	Model               string         `json:"model"`
	Messages            []oMessage     `json:"messages"`
	Tools               []oTool        `json:"tools,omitempty"`
	Stream              bool           `json:"stream"`
	StreamOptions       oStreamOptions `json:"stream_options"`
	MaxCompletionTokens int            `json:"max_completion_tokens,omitempty"`
	MaxTokens           int            `json:"max_tokens,omitempty"`
	ReasoningEffort     string         `json:"reasoning_effort,omitempty"`
}

func (o *openAI) buildBody(req Request) ([]byte, error) {
	body := oRequest{
		Model:               req.Model,
		Messages:            []oMessage{{Role: "system", Content: req.System}},
		Stream:              true,
		StreamOptions:       oStreamOptions{IncludeUsage: true},
		MaxCompletionTokens: max(req.MaxTokens, 0),
		ReasoningEffort:     req.Effort,
	}
	if o.compat {
		body.MaxTokens, body.MaxCompletionTokens = body.MaxCompletionTokens, 0
	}
	for _, t := range req.Tools {
		schema := t.Schema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		body.Tools = append(body.Tools, oTool{Type: "function", Function: oFunctionDef{Name: t.Name, Description: t.Description, Parameters: schema}})
	}
	for _, m := range req.Messages {
		body.Messages = append(body.Messages, openAIMessages(m)...)
	}
	return json.Marshal(body)
}

// openAIMessages maps one neutral message to one or more API messages (a user
// message with tool results becomes one "tool" message per result).
func openAIMessages(m Message) []oMessage {
	if m.Role == RoleAssistant {
		am := oMessage{Role: "assistant"}
		if m.Text != "" {
			am.Content = m.Text
		}
		for _, c := range m.ToolCalls {
			args := string(c.Input)
			if strings.TrimSpace(args) == "" {
				args = "{}"
			}
			am.ToolCalls = append(am.ToolCalls, oToolCall{ID: c.ID, Type: "function", Function: oCallFunction{Name: c.Name, Arguments: args}})
		}
		return []oMessage{am}
	}
	if len(m.ToolResults) > 0 {
		out := make([]oMessage, 0, len(m.ToolResults))
		for _, r := range m.ToolResults {
			content := r.Content
			if r.IsError {
				content = "ERROR: " + content
			}
			out = append(out, oMessage{Role: "tool", ToolCallID: r.CallID, Content: content})
		}
		return out
	}
	return []oMessage{{Role: "user", Content: m.Text}}
}

// ---- call ----

// Complete implements Provider. It does not retry.
func (o *openAI) Complete(ctx context.Context, req Request, onText func(string)) (*Response, error) {
	body, err := o.buildBody(req)
	if err != nil {
		return nil, fmt.Errorf("encode model request: %w", err)
	}
	// idle cancels the request when the stream goes silent.
	rctx, idle := context.WithCancel(ctx)
	defer idle()
	hreq, err := http.NewRequestWithContext(rctx, http.MethodPost, o.base+"/chat/completions", bytes.NewReader(body))
	if err != nil {
		return nil, &ProviderError{Code: "bad_request", Message: redact(err.Error(), o.key)}
	}
	hreq.Header.Set("content-type", "application/json")
	hreq.Header.Set("accept", "text/event-stream")
	if o.key != "" {
		hreq.Header.Set("authorization", "Bearer "+o.key)
	}

	resp, err := o.hc.Do(hreq)
	if err != nil {
		return nil, transportError(ctx, err, o.key)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, redirectError(resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return nil, httpError(resp.StatusCode, b, o.key)
	}
	ib := newIdleBody(resp.Body, sseIdleTimeout, idle)
	defer ib.Close()
	out, err := o.readStream(rctx, ib, req.Tools, onText)
	if err != nil && ib.fired.Load() && ctx.Err() == nil {
		return nil, idleError()
	}
	return out, err
}

// ---- stream ----

type oChunk struct {
	Choices []struct {
		Delta struct {
			Content   string `json:"content"`
			ToolCalls []struct {
				Index    *int   `json:"index"`
				ID       string `json:"id"`
				Function struct {
					Name      string `json:"name"`
					Arguments string `json:"arguments"`
				} `json:"function"`
			} `json:"tool_calls"`
		} `json:"delta"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage *struct {
		PromptTokens     int64 `json:"prompt_tokens"`
		CompletionTokens int64 `json:"completion_tokens"`
	} `json:"usage"`
	Error json.RawMessage `json:"error"`
}

// oCall collects one tool call from its fragments.
type oCall struct {
	id, name string
	args     strings.Builder
}

// openAIStopReason maps finish_reason.
func openAIStopReason(s string) StopReason {
	switch s {
	case "tool_calls", "function_call":
		return StopToolUse
	case "length":
		return StopMaxTokens
	case "content_filter":
		return StopRefusal
	default:
		return StopEnd
	}
}

func (o *openAI) readStream(ctx context.Context, body io.Reader, tools []ToolDef, onText func(string)) (*Response, error) {
	var (
		calls    []*oCall
		byIndex  = map[int]*oCall{}
		text     strings.Builder
		usage    Usage
		finish   string
		finished bool
		hasText  bool
		inline   = inlineCallStream{log: o.log}
		sse      = newSSEReader(body)
	)
	emit := func(delta string) {
		if delta != "" {
			text.WriteString(delta)
			if onText != nil {
				onText(delta)
			}
		}
	}
loop:
	for {
		_, data, err := sse.Next()
		if err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, fmt.Errorf("model request: %w", cerr)
			}
			if errors.Is(err, errSSEEventTooLarge) {
				return nil, &ProviderError{Code: "protocol", Message: "model stream event is too large"}
			}
			if errors.Is(err, io.EOF) && finished {
				break loop
			}
			return nil, &ProviderError{Code: "protocol", Message: "model stream ended before it finished", Retryable: true}
		}
		data = strings.TrimSpace(data)
		if data == "[DONE]" {
			break loop
		}
		var ch oChunk
		if err := json.Unmarshal([]byte(data), &ch); err != nil {
			return nil, &ProviderError{Code: "protocol", Message: "model stream sent a chunk that is not JSON"}
		}
		if len(ch.Error) > 0 && string(ch.Error) != "null" {
			msg, typ := parseErrorBody([]byte(`{"error":` + string(ch.Error) + `}`))
			return nil, openAIStreamError(msg, typ, o.key)
		}
		if ch.Usage != nil {
			usage = Usage{InputTokens: ch.Usage.PromptTokens, OutputTokens: ch.Usage.CompletionTokens}
		}
		if len(ch.Choices) == 0 {
			continue
		}
		c := ch.Choices[0]
		if c.Delta.Content != "" {
			hasText = true
			emit(inline.add(c.Delta.Content))
		}
		for _, tc := range c.Delta.ToolCalls {
			var call *oCall
			switch {
			case tc.Index != nil:
				call = byIndex[*tc.Index]
				// An id that differs from the one this index already has is a
				// new call on servers that reuse index 0 for every call.
				if call != nil && tc.ID != "" && call.id != "" && tc.ID != call.id {
					call = nil
				}
				if call == nil {
					call = &oCall{}
					calls = append(calls, call)
					byIndex[*tc.Index] = call
				}
			default:
				if n := len(calls); n > 0 && (tc.ID == "" || tc.ID == calls[n-1].id) {
					call = calls[n-1]
				} else {
					call = &oCall{}
					calls = append(calls, call)
				}
			}
			if tc.ID != "" && call.id == "" {
				call.id = tc.ID
			}
			if tc.Function.Name != "" && call.name == "" {
				call.name = tc.Function.Name
			}
			call.args.WriteString(tc.Function.Arguments)
		}
		if c.FinishReason != "" {
			finish, finished = c.FinishReason, true
		}
	}
	if !finished && len(calls) == 0 && !hasText {
		return nil, &ProviderError{Code: "protocol", Message: "model stream ended before it finished", Retryable: true}
	}

	tail, inlineCalls := inline.finish(ctx, tools)
	emit(tail)
	msg := Message{Role: RoleAssistant, Text: text.String()}
	for i, c := range calls {
		args := strings.TrimSpace(c.args.String())
		if args == "" {
			args = "{}"
		}
		if !json.Valid([]byte(args)) {
			return nil, &ProviderError{Code: "protocol", Message: fmt.Sprintf("model sent invalid JSON arguments for tool %q", c.name)}
		}
		id := c.id
		if id == "" {
			id = fmt.Sprintf("call_%d", i+1)
		}
		msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: id, Name: c.name, Input: json.RawMessage(args)})
	}
	for i, c := range inlineCalls {
		c.ID = fmt.Sprintf("call_inline_%d", i+1)
		msg.ToolCalls = append(msg.ToolCalls, c)
	}
	stop := openAIStopReason(finish)
	if len(msg.ToolCalls) > 0 {
		stop = StopToolUse
	}
	return &Response{Message: msg, Stop: stop, Usage: usage}, nil
}

// openAIStreamError maps an error object sent inside the stream.
func openAIStreamError(msg, typ, key string) *ProviderError {
	pe := &ProviderError{Code: "protocol", Message: redact(msg, key)}
	switch {
	case strings.Contains(typ, "rate_limit"), strings.Contains(typ, "insufficient_quota"):
		pe.Code, pe.Retryable = "rate_limited", true
	case strings.Contains(typ, "server_error"), strings.Contains(typ, "overloaded"):
		pe.Code, pe.Retryable = "overloaded", true
	case strings.Contains(typ, "invalid_request"):
		pe.Code = "bad_request"
	case strings.Contains(typ, "authentication"), strings.Contains(typ, "permission"):
		pe.Code = "auth"
	}
	if pe.Message == "" {
		pe.Message = "error in model stream"
	} else if typ != "" {
		pe.Message += " (" + typ + ")"
	}
	return pe
}
