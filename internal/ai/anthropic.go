package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

const (
	anthropicDefaultBase = "https://api.anthropic.com"
	anthropicVersion     = "2023-06-01"
	anthropicMaxTokens   = 16000
	anthropicRawOf       = "anthropic"
)

// anthropic talks to the Anthropic Messages API over plain HTTP with streaming.
type anthropic struct {
	base string
	key  string
	hc   *http.Client
}

// NewAnthropic returns a Provider for the Anthropic Messages API. baseURL ""
// means https://api.anthropic.com. hc nil means a client with dial, TLS and
// response-header timeouts but no overall timeout (the caller's context bounds
// a stream).
func NewAnthropic(baseURL, apiKey string, hc *http.Client) Provider {
	if baseURL == "" {
		baseURL = anthropicDefaultBase
	}
	if hc == nil {
		hc = newStreamClient()
	} else {
		hc = noRedirects(hc)
	}
	return &anthropic{base: strings.TrimRight(baseURL, "/"), key: apiKey, hc: hc}
}

// ---- request ----

type aCacheControl struct {
	Type string `json:"type"`
}

type aSystemBlock struct {
	Type         string        `json:"type"`
	Text         string        `json:"text"`
	CacheControl aCacheControl `json:"cache_control"`
}

type aTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"input_schema"`
	Strict      bool            `json:"strict"`
}

type aMessage struct {
	Role    string `json:"role"`
	Content any    `json:"content"`
}

type aTextBlock struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type aToolUseBlock struct {
	Type  string          `json:"type"`
	ID    string          `json:"id"`
	Name  string          `json:"name"`
	Input json.RawMessage `json:"input"`
}

type aToolResultBlock struct {
	Type      string `json:"type"`
	ToolUseID string `json:"tool_use_id"`
	Content   string `json:"content"`
	IsError   bool   `json:"is_error"`
}

type aOutputConfig struct {
	Effort string `json:"effort"`
}

// aRequest is the request body. It deliberately has no temperature, top_p,
// top_k, thinking or tool_choice: current Claude models reject several of
// them and thinking is always on.
type aRequest struct {
	Model        string         `json:"model"`
	MaxTokens    int            `json:"max_tokens"`
	Stream       bool           `json:"stream"`
	System       []aSystemBlock `json:"system,omitempty"`
	Tools        []aTool        `json:"tools,omitempty"`
	Messages     []aMessage     `json:"messages"`
	OutputConfig *aOutputConfig `json:"output_config,omitempty"`
}

// buildBody encodes req. Tools and system are encoded in the order and form
// given, with nothing time- or request-dependent, so the prompt-cache prefix is
// byte-stable between calls.
func (a *anthropic) buildBody(req Request) ([]byte, error) {
	body := aRequest{
		Model:     req.Model,
		MaxTokens: req.MaxTokens,
		Stream:    true,
		Messages:  make([]aMessage, 0, len(req.Messages)),
	}
	if body.MaxTokens == 0 {
		body.MaxTokens = anthropicMaxTokens
	}
	if req.System != "" {
		body.System = []aSystemBlock{{Type: "text", Text: req.System, CacheControl: aCacheControl{Type: "ephemeral"}}}
	}
	for _, t := range req.Tools {
		schema := t.Schema
		if len(schema) == 0 {
			schema = json.RawMessage(`{"type":"object"}`)
		}
		body.Tools = append(body.Tools, aTool{Name: t.Name, Description: t.Description, InputSchema: schema, Strict: true})
	}
	if req.Effort != "" {
		body.OutputConfig = &aOutputConfig{Effort: req.Effort}
	}
	for _, m := range req.Messages {
		body.Messages = append(body.Messages, anthropicMessage(m))
	}
	return json.Marshal(body)
}

// anthropicMessage maps one neutral message to the API shape.
func anthropicMessage(m Message) aMessage {
	if m.Role == RoleAssistant {
		if m.RawOf == anthropicRawOf && len(m.Raw) > 0 {
			return aMessage{Role: "assistant", Content: m.Raw}
		}
		blocks := []any{}
		if m.Text != "" {
			blocks = append(blocks, aTextBlock{Type: "text", Text: m.Text})
		}
		for _, c := range m.ToolCalls {
			in := c.Input
			if len(in) == 0 {
				in = json.RawMessage(`{}`)
			}
			blocks = append(blocks, aToolUseBlock{Type: "tool_use", ID: c.ID, Name: c.Name, Input: in})
		}
		return aMessage{Role: "assistant", Content: blocks}
	}
	if len(m.ToolResults) > 0 {
		blocks := make([]any, 0, len(m.ToolResults))
		for _, r := range m.ToolResults {
			blocks = append(blocks, aToolResultBlock{Type: "tool_result", ToolUseID: r.CallID, Content: r.Content, IsError: r.IsError})
		}
		return aMessage{Role: "user", Content: blocks}
	}
	return aMessage{Role: "user", Content: []any{aTextBlock{Type: "text", Text: m.Text}}}
}

// ---- call ----

// Complete implements Provider. It does not retry.
func (a *anthropic) Complete(ctx context.Context, req Request, onText func(string)) (*Response, error) {
	body, err := a.buildBody(req)
	if err != nil {
		return nil, fmt.Errorf("encode model request: %w", err)
	}
	// idle cancels the request when the stream goes silent.
	rctx, idle := context.WithCancel(ctx)
	defer idle()
	hreq, err := http.NewRequestWithContext(rctx, http.MethodPost, a.base+"/v1/messages", bytes.NewReader(body))
	if err != nil {
		return nil, &ProviderError{Code: "bad_request", Message: redact(err.Error(), a.key)}
	}
	hreq.Header.Set("x-api-key", a.key)
	hreq.Header.Set("anthropic-version", anthropicVersion)
	hreq.Header.Set("content-type", "application/json")
	hreq.Header.Set("accept", "text/event-stream")

	resp, err := a.hc.Do(hreq)
	if err != nil {
		return nil, transportError(ctx, err, a.key)
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 300 && resp.StatusCode < 400 {
		return nil, redirectError(resp.StatusCode)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		b, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
		return nil, httpError(resp.StatusCode, b, a.key)
	}
	ib := newIdleBody(resp.Body, sseIdleTimeout, idle)
	defer ib.Close()
	out, err := a.readStream(rctx, ib, onText)
	if err != nil && ib.fired.Load() && ctx.Err() == nil {
		return nil, idleError()
	}
	return out, err
}

// ---- stream ----

type aUsage struct {
	InputTokens              int64 `json:"input_tokens"`
	OutputTokens             int64 `json:"output_tokens"`
	CacheReadInputTokens     int64 `json:"cache_read_input_tokens"`
	CacheCreationInputTokens int64 `json:"cache_creation_input_tokens"`
}

// aEvent is the union of every stream event's data.
type aEvent struct {
	Type         string                 `json:"type"`
	Index        int                    `json:"index"`
	Message      struct{ Usage aUsage } `json:"message"`
	ContentBlock json.RawMessage        `json:"content_block"`
	Delta        struct {
		Type        string `json:"type"`
		Text        string `json:"text"`
		PartialJSON string `json:"partial_json"`
		Thinking    string `json:"thinking"`
		Signature   string `json:"signature"`
		StopReason  string `json:"stop_reason"`
	} `json:"delta"`
	Usage aUsage `json:"usage"`
	Error struct {
		Type    string `json:"type"`
		Message string `json:"message"`
	} `json:"error"`
}

// aBlock collects one content block while it streams.
type aBlock struct {
	typ       string
	start     json.RawMessage // the block as content_block_start gave it
	id, name  string
	text      strings.Builder // text, or thinking text
	signature strings.Builder
	input     strings.Builder
}

// raw renders the block in the form the API accepts back.
func (b *aBlock) raw() (json.RawMessage, error) {
	switch b.typ {
	case "text":
		return json.Marshal(aTextBlock{Type: "text", Text: b.text.String()})
	case "thinking":
		return json.Marshal(struct {
			Type      string `json:"type"`
			Thinking  string `json:"thinking"`
			Signature string `json:"signature"`
		}{"thinking", b.text.String(), b.signature.String()})
	case "tool_use":
		in, err := b.toolInput()
		if err != nil {
			return nil, err
		}
		return json.Marshal(aToolUseBlock{Type: "tool_use", ID: b.id, Name: b.name, Input: in})
	default: // redacted_thinking and anything unknown: verbatim
		return b.start, nil
	}
}

// toolInput is the accumulated tool arguments; none means an empty object.
func (b *aBlock) toolInput() (json.RawMessage, error) {
	s := strings.TrimSpace(b.input.String())
	if s == "" {
		return json.RawMessage(`{}`), nil
	}
	if !json.Valid([]byte(s)) {
		return nil, &ProviderError{Code: "protocol", Message: fmt.Sprintf("model sent invalid JSON arguments for tool %q", b.name)}
	}
	return json.RawMessage(s), nil
}

// anthropicStopReason maps the API's stop_reason.
func anthropicStopReason(s string) StopReason {
	switch s {
	case "tool_use":
		return StopToolUse
	case "max_tokens":
		return StopMaxTokens
	case "refusal":
		return StopRefusal
	default: // end_turn, stop_sequence, pause_turn, unknown
		return StopEnd
	}
}

// anthropicStreamError maps an in-stream error event.
func anthropicStreamError(typ, msg, key string) *ProviderError {
	pe := &ProviderError{Message: redact(msg, key)}
	switch typ {
	case "overloaded_error", "api_error":
		pe.Code, pe.Retryable = "overloaded", true
	case "rate_limit_error":
		pe.Code, pe.Retryable = "rate_limited", true
	case "authentication_error", "permission_error":
		pe.Code = "auth"
	case "invalid_request_error", "request_too_large":
		pe.Code = "bad_request"
	case "not_found_error":
		pe.Code = "not_found"
	default:
		pe.Code = "protocol"
	}
	if pe.Message == "" {
		pe.Message = "error event in model stream"
	} else if typ != "" {
		pe.Message += " (" + typ + ")"
	}
	return pe
}

func (a *anthropic) readStream(ctx context.Context, body io.Reader, onText func(string)) (*Response, error) {
	var (
		blocks  = map[int]*aBlock{}
		order   []*aBlock
		usage   Usage
		stop    string
		sse     = newSSEReader(body)
		emit    = func(s string) {}
		protoer = func(msg string) error { return &ProviderError{Code: "protocol", Message: msg} }
	)
	if onText != nil {
		emit = onText
	}
	for {
		_, data, err := sse.Next()
		if err != nil {
			if cerr := ctx.Err(); cerr != nil {
				return nil, fmt.Errorf("model request: %w", cerr)
			}
			if errors.Is(err, errSSEEventTooLarge) {
				return nil, protoer("model stream event is too large")
			}
			return nil, &ProviderError{Code: "protocol", Message: "model stream ended before message_stop", Retryable: true}
		}
		var ev aEvent
		if err := json.Unmarshal([]byte(data), &ev); err != nil {
			return nil, protoer("model stream sent an event that is not JSON")
		}
		switch ev.Type {
		case "message_start":
			u := ev.Message.Usage
			usage.InputTokens = u.InputTokens + u.CacheReadInputTokens + u.CacheCreationInputTokens
		case "content_block_start":
			var cb struct {
				Type      string `json:"type"`
				ID        string `json:"id"`
				Name      string `json:"name"`
				Text      string `json:"text"`
				Thinking  string `json:"thinking"`
				Signature string `json:"signature"`
			}
			if err := json.Unmarshal(ev.ContentBlock, &cb); err != nil {
				return nil, protoer("model stream sent a bad content block")
			}
			b := &aBlock{typ: cb.Type, start: ev.ContentBlock, id: cb.ID, name: cb.Name}
			switch cb.Type {
			case "text":
				b.text.WriteString(cb.Text)
				if cb.Text != "" {
					emit(cb.Text)
				}
			case "thinking":
				b.text.WriteString(cb.Thinking)
				b.signature.WriteString(cb.Signature)
			}
			blocks[ev.Index] = b
			order = append(order, b)
		case "content_block_delta":
			b := blocks[ev.Index]
			if b == nil {
				continue
			}
			switch ev.Delta.Type {
			case "text_delta":
				b.text.WriteString(ev.Delta.Text)
				if ev.Delta.Text != "" {
					emit(ev.Delta.Text)
				}
			case "input_json_delta":
				b.input.WriteString(ev.Delta.PartialJSON)
			case "thinking_delta":
				b.text.WriteString(ev.Delta.Thinking)
			case "signature_delta":
				b.signature.WriteString(ev.Delta.Signature)
			}
		case "message_delta":
			if ev.Delta.StopReason != "" {
				stop = ev.Delta.StopReason
			}
			if ev.Usage.OutputTokens > 0 {
				usage.OutputTokens = ev.Usage.OutputTokens
			}
		case "message_stop":
			return a.finish(order, stop, usage)
		case "error":
			return nil, anthropicStreamError(ev.Error.Type, ev.Error.Message, a.key)
		}
		// content_block_stop, ping and unknown events carry nothing to keep.
	}
}

// finish builds the Response from the collected blocks.
func (a *anthropic) finish(order []*aBlock, stop string, usage Usage) (*Response, error) {
	msg := Message{Role: RoleAssistant}
	raws := make([]json.RawMessage, 0, len(order))
	var text strings.Builder
	for _, b := range order {
		raw, err := b.raw()
		if err != nil {
			return nil, err
		}
		raws = append(raws, raw)
		switch b.typ {
		case "text":
			text.WriteString(b.text.String())
		case "tool_use":
			in, _ := b.toolInput()
			msg.ToolCalls = append(msg.ToolCalls, ToolCall{ID: b.id, Name: b.name, Input: in})
		}
	}
	msg.Text = text.String()
	if len(raws) > 0 {
		r, err := json.Marshal(raws)
		if err != nil {
			return nil, fmt.Errorf("encode model message: %w", err)
		}
		msg.Raw, msg.RawOf = r, anthropicRawOf
	}
	return &Response{Message: msg, Stop: anthropicStopReason(stop), Usage: usage}, nil
}
