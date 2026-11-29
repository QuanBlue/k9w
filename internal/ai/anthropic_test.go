package ai

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

const testKey = "sk-test-SECRET-key-123"

// anthropicStream plays a scripted list of (event, data) pairs.
func anthropicStream(t *testing.T, events ...[2]string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, e := range events {
			writeSSE(w, e[0], e[1])
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func ev(name, data string) [2]string { return [2]string{name, data} }

func simpleRequest() Request {
	return Request{Model: "claude-x", System: "sys", Messages: []Message{{Role: RoleUser, Text: "hi"}}}
}

func TestAnthropicText(t *testing.T) {
	srv := anthropicStream(t,
		ev("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":10,"cache_read_input_tokens":5,"cache_creation_input_tokens":2,"output_tokens":1}}}`),
		ev("ping", `{"type":"ping"}`),
		ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hel"}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"lo, "}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"world"}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":0}`),
		ev("some_future_event", `{"type":"some_future_event","x":1}`),
		ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":7}}`),
		ev("message_stop", `{"type":"message_stop"}`),
	)
	var got []string
	resp, err := NewAnthropic(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), func(d string) { got = append(got, d) })
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Hel", "lo, ", "world"}; !reflect.DeepEqual(got, want) {
		t.Errorf("deltas = %q, want %q", got, want)
	}
	if resp.Message.Text != "Hello, world" || resp.Message.Role != RoleAssistant {
		t.Errorf("message = %+v", resp.Message)
	}
	if resp.Stop != StopEnd {
		t.Errorf("stop = %q", resp.Stop)
	}
	if resp.Usage != (Usage{InputTokens: 17, OutputTokens: 7}) {
		t.Errorf("usage = %+v", resp.Usage)
	}
	if resp.Message.RawOf != "anthropic" || string(resp.Message.Raw) != `[{"type":"text","text":"Hello, world"}]` {
		t.Errorf("raw = %s (%s)", resp.Message.Raw, resp.Message.RawOf)
	}
}

func TestAnthropicToolCalls(t *testing.T) {
	srv := anthropicStream(t,
		ev("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":3}}}`),
		ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"thinking","thinking":"","signature":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"let me "}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"thinking_delta","thinking":"look"}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"sig-"}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"abc"}}`),
		ev("content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"redacted_thinking","data":"ENC"}}`),
		ev("content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"Checking "}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"two things."}}`),
		ev("content_block_start", `{"type":"content_block_start","index":3,"content_block":{"type":"tool_use","id":"toolu_1","name":"list","input":{}}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"{\"gvr\":\"v1/po"}}`),
		ev("content_block_start", `{"type":"content_block_start","index":4,"content_block":{"type":"tool_use","id":"toolu_2","name":"list_kinds","input":{}}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":3,"delta":{"type":"input_json_delta","partial_json":"ds\",\"ns\":\"a\"}"}}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":3}`),
		ev("content_block_stop", `{"type":"content_block_stop","index":4}`),
		ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"tool_use"},"usage":{"output_tokens":40}}`),
		ev("message_stop", `{"type":"message_stop"}`),
	)
	// nil onText must not panic.
	resp, err := NewAnthropic(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if resp.Stop != StopToolUse || resp.Message.Text != "Checking two things." {
		t.Errorf("stop=%q text=%q", resp.Stop, resp.Message.Text)
	}
	calls := resp.Message.ToolCalls
	if len(calls) != 2 || calls[0].ID != "toolu_1" || calls[0].Name != "list" || string(calls[0].Input) != `{"gvr":"v1/pods","ns":"a"}` ||
		calls[1].ID != "toolu_2" || calls[1].Name != "list_kinds" || string(calls[1].Input) != `{}` {
		t.Errorf("calls = %+v", calls)
	}
	want := `[{"type":"thinking","thinking":"let me look","signature":"sig-abc"},
		{"type":"redacted_thinking","data":"ENC"},
		{"type":"text","text":"Checking two things."},
		{"type":"tool_use","id":"toolu_1","name":"list","input":{"gvr":"v1/pods","ns":"a"}},
		{"type":"tool_use","id":"toolu_2","name":"list_kinds","input":{}}]`
	assertJSONEq(t, string(resp.Message.Raw), want)
}

func assertJSONEq(t *testing.T, got, want string) {
	t.Helper()
	var g, w any
	if err := json.Unmarshal([]byte(got), &g); err != nil {
		t.Fatalf("got is not JSON: %v\n%s", err, got)
	}
	if err := json.Unmarshal([]byte(want), &w); err != nil {
		t.Fatalf("want is not JSON: %v", err)
	}
	if !reflect.DeepEqual(g, w) {
		t.Errorf("JSON differs\n got: %s\nwant: %s", got, want)
	}
}

func TestAnthropicStopReasons(t *testing.T) {
	tests := map[string]StopReason{
		"end_turn": StopEnd, "stop_sequence": StopEnd, "pause_turn": StopEnd,
		"tool_use": StopToolUse, "max_tokens": StopMaxTokens, "refusal": StopRefusal,
	}
	for reason, want := range tests {
		t.Run(reason, func(t *testing.T) {
			srv := anthropicStream(t,
				ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"`+reason+`"},"usage":{"output_tokens":1}}`),
				ev("message_stop", `{"type":"message_stop"}`))
			resp, err := NewAnthropic(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
			if err != nil || resp.Stop != want {
				t.Fatalf("stop = %v err = %v, want %q", resp, err, want)
			}
		})
	}
}

func TestAnthropicRequest(t *testing.T) {
	raw := `[{"type":"thinking","thinking":"hmm","signature":"SIG"},{"type":"tool_use","id":"t1","name":"list","input":{"a":1}}]`
	req := Request{
		Model:  "claude-x",
		Effort: "high",
		System: "You are k9w.",
		Tools: []ToolDef{
			{Name: "zeta", Description: "z tool", Schema: json.RawMessage(`{"type":"object","properties":{},"required":[],"additionalProperties":false}`)},
			{Name: "alpha", Description: "a tool", Schema: json.RawMessage(`{"type":"object","properties":{"x":{"type":"string"}},"required":["x"],"additionalProperties":false}`)},
		},
		Messages: []Message{
			{Role: RoleUser, Text: "why is it down?"},
			{Role: RoleAssistant, Raw: json.RawMessage(raw), RawOf: "anthropic", Text: "ignored", ToolCalls: []ToolCall{{ID: "t1", Name: "list"}}},
			{Role: RoleUser, ToolResults: []ToolResult{{CallID: "t1", Content: "r1"}, {CallID: "t2", Content: "boom", IsError: true}}},
			{Role: RoleAssistant, Text: "ok", ToolCalls: []ToolCall{{ID: "t3", Name: "alpha", Input: json.RawMessage(`{"x":"y"}`)}, {ID: "t4", Name: "zeta"}}},
			{Role: RoleAssistant, Raw: json.RawMessage(`[{"type":"text","text":"from openai"}]`), RawOf: "openai", Text: "plain"},
		},
	}
	var hdr http.Header
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr = r.Header.Clone()
		if r.Method != http.MethodPost || r.URL.Path != "/v1/messages" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(w, "message_stop", `{"type":"message_stop"}`)
	}))
	defer srv.Close()
	if _, err := NewAnthropic(srv.URL+"/", testKey, nil).Complete(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	if hdr.Get("x-api-key") != testKey || hdr.Get("anthropic-version") != "2023-06-01" || hdr.Get("content-type") != "application/json" {
		t.Errorf("headers = %v", hdr)
	}

	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"temperature", "top_p", "top_k", "thinking", "budget_tokens", "tool_choice"} {
		if _, ok := top[forbidden]; ok {
			t.Errorf("forbidden field %q sent", forbidden)
		}
	}
	assertJSONEq(t, string(top["stream"]), `true`)
	assertJSONEq(t, string(top["max_tokens"]), `16000`)
	assertJSONEq(t, string(top["model"]), `"claude-x"`)
	assertJSONEq(t, string(top["output_config"]), `{"effort":"high"}`)
	assertJSONEq(t, string(top["system"]), `[{"type":"text","text":"You are k9w.","cache_control":{"type":"ephemeral"}}]`)
	assertJSONEq(t, string(top["tools"]), `[
		{"name":"zeta","description":"z tool","input_schema":{"type":"object","properties":{},"required":[],"additionalProperties":false},"strict":true},
		{"name":"alpha","description":"a tool","input_schema":{"type":"object","properties":{"x":{"type":"string"}},"required":["x"],"additionalProperties":false},"strict":true}]`)
	if strings.Index(string(top["tools"]), `"zeta"`) > strings.Index(string(top["tools"]), `"alpha"`) {
		t.Error("tool order changed")
	}

	var msgs []struct {
		Role    string          `json:"role"`
		Content json.RawMessage `json:"content"`
	}
	if err := json.Unmarshal(top["messages"], &msgs); err != nil {
		t.Fatal(err)
	}
	if len(msgs) != 5 {
		t.Fatalf("%d messages", len(msgs))
	}
	assertJSONEq(t, string(msgs[0].Content), `[{"type":"text","text":"why is it down?"}]`)
	if msgs[1].Role != "assistant" || string(msgs[1].Content) != raw {
		t.Errorf("replayed assistant content = %s", msgs[1].Content)
	}
	if msgs[2].Role != "user" {
		t.Errorf("role = %s", msgs[2].Role)
	}
	assertJSONEq(t, string(msgs[2].Content), `[
		{"type":"tool_result","tool_use_id":"t1","content":"r1","is_error":false},
		{"type":"tool_result","tool_use_id":"t2","content":"boom","is_error":true}]`)
	assertJSONEq(t, string(msgs[3].Content), `[{"type":"text","text":"ok"},
		{"type":"tool_use","id":"t3","name":"alpha","input":{"x":"y"}},
		{"type":"tool_use","id":"t4","name":"zeta","input":{}}]`)
	assertJSONEq(t, string(msgs[4].Content), `[{"type":"text","text":"plain"}]`)

	// Without effort and with an explicit MaxTokens.
	req.Effort, req.MaxTokens = "", 500
	body = nil
	if _, err := NewAnthropic(srv.URL, testKey, nil).Complete(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	top = nil
	if err := json.Unmarshal(body, &top); err != nil {
		t.Fatal(err)
	}
	if _, ok := top["output_config"]; ok {
		t.Error("output_config sent without effort")
	}
	assertJSONEq(t, string(top["max_tokens"]), `500`)
}

func TestAnthropicRequestIsDeterministic(t *testing.T) {
	req := simpleRequest()
	req.Tools = []ToolDef{{Name: "a", Description: "d", Schema: json.RawMessage(`{"type":"object"}`)}, {Name: "b", Description: "e", Schema: json.RawMessage(`{"type":"object"}`)}}
	a := NewAnthropic("", testKey, nil).(*anthropic)
	b1, _ := a.buildBody(req)
	b2, _ := a.buildBody(req)
	if string(b1) != string(b2) {
		t.Error("body differs between calls")
	}
}

func TestAnthropicHTTPErrors(t *testing.T) {
	tests := []struct {
		status    int
		body      string
		code      string
		retryable bool
		msgHas    string
	}{
		{401, `{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key ` + testKey + `"}}`, "auth", false, "invalid x-api-key"},
		{403, `{"error":{"type":"permission_error","message":"no"}}`, "auth", false, "no"},
		{404, `{"error":{"type":"not_found_error","message":"model: nope"}}`, "not_found", false, "model: nope"},
		{400, `{"error":{"type":"invalid_request_error","message":"bad field"}}`, "bad_request", false, "bad field (invalid_request_error)"},
		{413, `{"error":{"type":"request_too_large","message":"big"}}`, "bad_request", false, "big"},
		{422, `not json`, "bad_request", false, "HTTP 422"},
		{429, `{"error":{"type":"rate_limit_error","message":"slow down"}}`, "rate_limited", true, "slow down"},
		{529, `{"error":{"type":"overloaded_error","message":"Overloaded"}}`, "overloaded", true, "Overloaded"},
		{500, ``, "overloaded", true, "HTTP 500"},
		{502, `<html>bad gateway ` + testKey + `</html>`, "overloaded", true, "HTTP 502"},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			_, err := NewAnthropic(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
			checkProviderError(t, err, tt.status, tt.code, tt.retryable, tt.msgHas)
		})
	}
}

// checkProviderError asserts err is the expected ProviderError and that the
// key is nowhere in it.
func checkProviderError(t *testing.T, err error, status int, code string, retryable bool, msgHas string) {
	t.Helper()
	var pe *ProviderError
	if !errors.As(err, &pe) {
		t.Fatalf("err = %v (%T), want *ProviderError", err, err)
	}
	if pe.Status != status || pe.Code != code || pe.Retryable != retryable || !strings.Contains(pe.Message, msgHas) {
		t.Errorf("got %+v, want status=%d code=%s retryable=%v message containing %q", pe, status, code, retryable, msgHas)
	}
	if strings.Contains(err.Error(), testKey) {
		t.Errorf("error text leaks the API key: %v", err)
	}
}

func TestAnthropicErrorBodyIsBounded(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		io.WriteString(w, strings.Repeat("x", 10<<20))
	}))
	defer srv.Close()
	_, err := NewAnthropic(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	var pe *ProviderError
	if !errors.As(err, &pe) || len(pe.Message) > 200 {
		t.Fatalf("err = %v", err)
	}
}

func TestAnthropicErrorEventMidStream(t *testing.T) {
	srv := anthropicStream(t,
		ev("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":3}}}`),
		ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"par"}}`),
		ev("error", `{"type":"error","error":{"type":"overloaded_error","message":"Overloaded `+testKey+`"}}`),
	)
	_, err := NewAnthropic(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	checkProviderError(t, err, 0, "overloaded", true, "Overloaded")
}

func TestAnthropicStreamCut(t *testing.T) {
	srv := anthropicStream(t,
		ev("message_start", `{"type":"message_start","message":{"usage":{"input_tokens":3}}}`),
		ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"par"}}`),
	)
	_, err := NewAnthropic(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	checkProviderError(t, err, 0, "protocol", true, "before message_stop")
}

func TestAnthropicStreamCutMidEvent(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000") // promise more than is sent
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "event: message_start\ndata: {\"type\":\"mess")
	}))
	defer srv.Close()
	_, err := NewAnthropic(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	checkProviderError(t, err, 0, "protocol", true, "before message_stop")
}

func TestAnthropicInvalidToolJSON(t *testing.T) {
	srv := anthropicStream(t,
		ev("content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"t","name":"list","input":{}}}`),
		ev("content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"a\":"}}`),
		ev("message_delta", `{"type":"message_delta","delta":{"stop_reason":"max_tokens"},"usage":{"output_tokens":1}}`),
		ev("message_stop", `{"type":"message_stop"}`),
	)
	_, err := NewAnthropic(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	checkProviderError(t, err, 0, "protocol", false, "invalid JSON")
}

func TestAnthropicContextCancelled(t *testing.T) {
	srv, started := stalledServer(func(w http.ResponseWriter) {
		writeSSE(w, "message_start", `{"type":"message_start","message":{"usage":{"input_tokens":1}}}`)
	})
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-started
		cancel()
	}()
	_, err := completeWithin(t, 5*time.Second, NewAnthropic(srv.URL, testKey, nil), ctx, simpleRequest(), nil)
	var pe *ProviderError
	if !errors.Is(err, context.Canceled) || errors.As(err, &pe) {
		t.Fatalf("err = %v, want wrapped context.Canceled and no ProviderError", err)
	}
}

func TestAnthropicNetworkErrorHidesKey(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := NewAnthropic(url, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	checkProviderError(t, err, 0, "network", true, "")
}

func TestAnthropicDefaults(t *testing.T) {
	a := NewAnthropic("", "k", nil).(*anthropic)
	if a.base != "https://api.anthropic.com" || a.hc == nil || a.hc.Timeout != 0 {
		t.Errorf("defaults = %+v", a)
	}
}
