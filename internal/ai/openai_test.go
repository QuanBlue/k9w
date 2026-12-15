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

// openAIStream plays scripted data lines (without the "data: " prefix).
func openAIStream(t *testing.T, datas ...string) *httptest.Server {
	t.Helper()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, d := range datas {
			writeSSE(w, "", d)
		}
	}))
	t.Cleanup(srv.Close)
	return srv
}

func TestOpenAIText(t *testing.T) {
	srv := openAIStream(t,
		`{"choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"Hel"}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"lo, "}}]}`,
		`{"choices":[{"index":0,"delta":{"content":"world"}}]}`,
		`{"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		`{"choices":[],"usage":{"prompt_tokens":12,"completion_tokens":5}}`,
		`[DONE]`,
	)
	var got []string
	resp, err := NewOpenAI(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), func(d string) { got = append(got, d) })
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"Hel", "lo, ", "world"}; !reflect.DeepEqual(got, want) {
		t.Errorf("deltas = %q, want %q", got, want)
	}
	if resp.Message.Text != "Hello, world" || resp.Stop != StopEnd || resp.Usage != (Usage{InputTokens: 12, OutputTokens: 5}) {
		t.Errorf("resp = %+v", resp)
	}
}

func TestOpenAIToolCalls(t *testing.T) {
	srv := openAIStream(t,
		`{"choices":[{"delta":{"content":"Checking."}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"list","arguments":""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"gvr\":\"v1/"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"list_kinds","arguments":""}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"pods\"}"}}]}}]}`,
		`{"choices":[{"delta":{"tool_calls":[{"index":1,"function":{"arguments":"{}"}}]}}]}`,
		`{"choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":4,"completion_tokens":9}}`,
		`[DONE]`,
	)
	resp, err := NewOpenAI(srv.URL, "", nil).Complete(context.Background(), simpleRequest(), nil)
	if err != nil {
		t.Fatal(err)
	}
	// finish_reason "stop" with collected calls is still tool use.
	if resp.Stop != StopToolUse || resp.Message.Text != "Checking." || resp.Usage != (Usage{4, 9}) {
		t.Errorf("resp = %+v", resp)
	}
	calls := resp.Message.ToolCalls
	if len(calls) != 2 || calls[0].ID != "call_a" || calls[0].Name != "list" || string(calls[0].Input) != `{"gvr":"v1/pods"}` ||
		calls[1].ID != "call_b" || calls[1].Name != "list_kinds" || string(calls[1].Input) != `{}` {
		t.Errorf("calls = %+v", calls)
	}
}

func TestOpenAIToolCallQuirks(t *testing.T) {
	tests := []struct {
		name  string
		datas []string
		want  []ToolCall
	}{
		{"whole call in one chunk", []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"list","arguments":"{\"a\":1}"}}]},"finish_reason":"tool_calls"}]}`,
		}, []ToolCall{{ID: "c1", Name: "list", Input: json.RawMessage(`{"a":1}`)}}},
		{"no index on a single call", []string{
			`{"choices":[{"delta":{"tool_calls":[{"id":"c1","function":{"name":"list","arguments":""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":"{\"a\""}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"function":{"arguments":":1}"}}]},"finish_reason":"tool_calls"}]}`,
		}, []ToolCall{{ID: "c1", Name: "list", Input: json.RawMessage(`{"a":1}`)}}},
		{"empty id is generated", []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"","function":{"name":"list","arguments":"{}"}},{"index":1,"id":"","function":{"name":"describe","arguments":"{}"}}]},"finish_reason":"function_call"}]}`,
		}, []ToolCall{{ID: "call_1", Name: "list", Input: json.RawMessage(`{}`)}, {ID: "call_2", Name: "describe", Input: json.RawMessage(`{}`)}}},
		{"same index reused for a different id", []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"list","arguments":"{}"}}]}}]}`,
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c2","function":{"name":"describe","arguments":"{}"}}]},"finish_reason":"tool_calls"}]}`,
		}, []ToolCall{{ID: "c1", Name: "list", Input: json.RawMessage(`{}`)}, {ID: "c2", Name: "describe", Input: json.RawMessage(`{}`)}}},
		{"no arguments at all", []string{
			`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"list_kinds"}}]},"finish_reason":"tool_calls"}]}`,
		}, []ToolCall{{ID: "c1", Name: "list_kinds", Input: json.RawMessage(`{}`)}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			srv := openAIStream(t, append(tt.datas, `[DONE]`)...)
			resp, err := NewOpenAI(srv.URL, "", nil).Complete(context.Background(), simpleRequest(), nil)
			if err != nil {
				t.Fatal(err)
			}
			if resp.Stop != StopToolUse || !reflect.DeepEqual(resp.Message.ToolCalls, tt.want) {
				t.Errorf("stop=%q calls=%+v\nwant %+v", resp.Stop, resp.Message.ToolCalls, tt.want)
			}
		})
	}
}

func TestOpenAIInlineMiniMaxToolCalls(t *testing.T) {
	const garbled = `]<]minimax[>[<invoke name="ask_user">]<]minimax[>[<question>Bạn đang thấy lỗi ở đâu?]<]minimax[>[</question>]<]minimax[>[<options>]<]minimax[>[<item>Từ HTTP API (response 4xx/5xx khi gọi service)]<]minimax[>[</item>]<]minimax[>[</options>]<]minimax[>[</invoke>]<]minimax[>[</tool_call>`
	const clean = `<minimax:tool_call><invoke name="ask_user"><parameter name="question">Which app &amp; namespace?</parameter><parameter name="options">["api", "web"]</parameter></invoke></minimax:tool_call>`
	const read = `<minimax:tool_call><invoke name="logs"><parameter name="pod">help-center</parameter><parameter name="previous">true</parameter><parameter name="tail_lines">20</parameter></invoke></minimax:tool_call>`
	for _, tc := range []struct {
		name, markup, tool, args, tail string
		withoutTools, split            bool
	}{
		{name: "garbled", markup: garbled, tool: ToolAskUser, args: `{"options":["Từ HTTP API (response 4xx/5xx khi gọi service)"],"question":"Bạn đang thấy lỗi ở đâu?"}`},
		{name: "clean", markup: clean, tool: ToolAskUser, args: `{"options":["api","web"],"question":"Which app & namespace?"}`, tail: " Next sentence."},
		{name: "typed arguments", markup: read, tool: ToolLogs, args: `{"pod":"help-center","previous":true,"tail_lines":20}`},
		{name: "unoffered", markup: garbled, withoutTools: true},
		{name: "malformed", markup: `<minimax:tool_call><invoke name="ask_user"><question>never display</invoke></minimax:tool_call>`, tail: " Next sentence."},
		{name: "partial tag", markup: `<minimax:tool_`, split: true},
		{name: "partial call", markup: `]<]minimax[>[<invoke name="ask_user"><question>never display`, split: true},
		{name: "split garbled", markup: garbled, tool: ToolAskUser, args: `{"options":["Từ HTTP API (response 4xx/5xx khi gọi service)"],"question":"Bạn đang thấy lỗi ở đâu?"}`, split: true},
		{name: "split clean", markup: clean, tool: ToolAskUser, args: `{"options":["api","web"],"question":"Which app & namespace?"}`, split: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const prose = "I checked the Deployment."
			chunk := func(content string) string {
				encoded, err := json.Marshal(content)
				if err != nil {
					t.Fatal(err)
				}
				return `{"choices":[{"delta":{"content":` + string(encoded) + `}}]}`
			}
			var chunks []string
			if tc.split {
				// Put the first byte of the marker in the prose chunk, then send
				// each character separately so both delimiters can span chunks.
				chunks = append(chunks, chunk(prose+tc.markup[:1]))
				for _, r := range tc.markup[1:] + tc.tail {
					chunks = append(chunks, chunk(string(r)))
				}
			} else {
				chunks = append(chunks, chunk(prose+tc.markup+tc.tail))
			}
			srv := openAIStream(t, append(chunks, `{"choices":[{"finish_reason":"stop"}]}`, `[DONE]`)...)
			req := simpleRequest()
			if !tc.withoutTools {
				req.Tools = ToolDefs()
			}
			var streamed []string
			resp, err := NewOpenAICompatible(srv.URL, "", nil).Complete(t.Context(), req, func(s string) { streamed = append(streamed, s) })
			if err != nil {
				t.Fatal(err)
			}
			if want := prose + tc.tail; resp.Message.Text != want || strings.Join(streamed, "") != want {
				t.Errorf("text = %q, streamed = %q, want %q", resp.Message.Text, streamed, want)
			}
			if tc.split && (len(streamed) == 0 || streamed[0] != prose) {
				t.Errorf("prose was not delivered separately from tool markup: %q", streamed)
			}
			calls := resp.Message.ToolCalls
			if tc.tool == "" {
				if len(calls) != 0 || resp.Stop != StopEnd {
					t.Fatalf("unexpected tool use: %+v", resp)
				}
				return
			}
			// Marshal the expected args to match JSON escaping on the wire.
			wantArgs, err := json.Marshal(json.RawMessage(tc.args))
			if err != nil {
				t.Fatal(err)
			}
			if resp.Stop != StopToolUse || len(calls) != 1 || calls[0].Name != tc.tool || calls[0].ID == "" || string(calls[0].Input) != string(wantArgs) {
				t.Fatalf("stop = %s, calls = %+v, want %s with %s", resp.Stop, calls, tc.tool, wantArgs)
			}
		})
	}
}

func TestOpenAIStopReasons(t *testing.T) {
	tests := map[string]StopReason{"stop": StopEnd, "length": StopMaxTokens, "content_filter": StopRefusal, "tool_calls": StopToolUse}
	for reason, want := range tests {
		t.Run(reason, func(t *testing.T) {
			// A stream that ends without [DONE] after a finish_reason is fine.
			srv := openAIStream(t, `{"choices":[{"delta":{"content":"x"},"finish_reason":"`+reason+`"}]}`)
			resp, err := NewOpenAI(srv.URL, "", nil).Complete(context.Background(), simpleRequest(), nil)
			if err != nil || resp.Stop != want {
				t.Fatalf("resp=%+v err=%v, want stop %q", resp, err, want)
			}
		})
	}
}

func TestOpenAIRequest(t *testing.T) {
	req := Request{
		Model:     "gpt-x",
		Effort:    "low",
		System:    "You are k9w.",
		MaxTokens: 777,
		Tools: []ToolDef{
			{Name: "zeta", Description: "z", Schema: json.RawMessage(`{"type":"object","properties":{},"required":[],"additionalProperties":false}`)},
			{Name: "alpha", Description: "a", Schema: json.RawMessage(`{"type":"object"}`)},
		},
		Messages: []Message{
			{Role: RoleUser, Text: "why?"},
			{Role: RoleAssistant, Text: "let me look", ToolCalls: []ToolCall{
				{ID: "t1", Name: "alpha", Input: json.RawMessage(`{"x":"y"}`)}, {ID: "t2", Name: "zeta"}}},
			{Role: RoleUser, ToolResults: []ToolResult{{CallID: "t1", Content: "r1"}, {CallID: "t2", Content: "boom", IsError: true}}},
			{Role: RoleAssistant, ToolCalls: []ToolCall{{ID: "t3", Name: "zeta", Input: json.RawMessage(`{}`)}}},
			{Role: RoleAssistant, Text: "done"},
		},
	}
	var hdr http.Header
	var body []byte
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hdr = r.Header.Clone()
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" {
			t.Errorf("%s %s", r.Method, r.URL.Path)
		}
		body, _ = io.ReadAll(r.Body)
		w.Header().Set("Content-Type", "text/event-stream")
		writeSSE(w, "", `{"choices":[{"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
		writeSSE(w, "", `[DONE]`)
	}))
	defer srv.Close()
	// Trailing slash on the base must not double up.
	if _, err := NewOpenAI(srv.URL+"/v1/", testKey, nil).Complete(context.Background(), req, nil); err != nil {
		t.Fatal(err)
	}
	if hdr.Get("Authorization") != "Bearer "+testKey || hdr.Get("content-type") != "application/json" {
		t.Errorf("headers = %v", hdr)
	}
	var top map[string]json.RawMessage
	if err := json.Unmarshal(body, &top); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"temperature", "top_p", "max_tokens", "thinking"} {
		if _, ok := top[forbidden]; ok {
			t.Errorf("forbidden field %q sent", forbidden)
		}
	}
	assertJSONEq(t, string(top["model"]), `"gpt-x"`)
	assertJSONEq(t, string(top["stream"]), `true`)
	assertJSONEq(t, string(top["stream_options"]), `{"include_usage":true}`)
	assertJSONEq(t, string(top["max_completion_tokens"]), `777`)
	assertJSONEq(t, string(top["reasoning_effort"]), `"low"`)
	assertJSONEq(t, string(top["tools"]), `[
		{"type":"function","function":{"name":"zeta","description":"z","parameters":{"type":"object","properties":{},"required":[],"additionalProperties":false}}},
		{"type":"function","function":{"name":"alpha","description":"a","parameters":{"type":"object"}}}]`)
	assertJSONEq(t, string(top["messages"]), `[
		{"role":"system","content":"You are k9w."},
		{"role":"user","content":"why?"},
		{"role":"assistant","content":"let me look","tool_calls":[
			{"id":"t1","type":"function","function":{"name":"alpha","arguments":"{\"x\":\"y\"}"}},
			{"id":"t2","type":"function","function":{"name":"zeta","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"t1","content":"r1"},
		{"role":"tool","tool_call_id":"t2","content":"ERROR: boom"},
		{"role":"assistant","content":null,"tool_calls":[{"id":"t3","type":"function","function":{"name":"zeta","arguments":"{}"}}]},
		{"role":"assistant","content":"done"}]`)

	// No key, no effort, no max tokens: those are left out.
	hdr, body = nil, nil
	if _, err := NewOpenAI(srv.URL+"/v1", "", nil).Complete(context.Background(), Request{Model: "m", Messages: []Message{{Role: RoleUser, Text: "x"}}}, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok := hdr["Authorization"]; ok {
		t.Error("Authorization sent without a key")
	}
	top = nil
	if err := json.Unmarshal(body, &top); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"max_completion_tokens", "reasoning_effort", "tools"} {
		if _, ok := top[f]; ok {
			t.Errorf("%q sent", f)
		}
	}
}

func TestOpenAIHTTPErrors(t *testing.T) {
	tests := []struct {
		status    int
		body      string
		code      string
		retryable bool
		msgHas    string
	}{
		{401, `{"error":{"message":"Incorrect API key provided: ` + testKey + `","type":"invalid_request_error","code":"invalid_api_key"}}`, "auth", false, "Incorrect API key"},
		{403, `{"error":{"message":"nope","type":"x"}}`, "auth", false, "nope"},
		{404, `{"error":"model 'x' not found"}`, "not_found", false, "model 'x' not found"},
		{400, `{"error":{"message":"bad","type":"invalid_request_error"}}`, "bad_request", false, "bad (invalid_request_error)"},
		{429, `{"error":{"message":"Rate limit reached","type":"requests","code":"rate_limit_exceeded"}}`, "rate_limited", true, "Rate limit reached"},
		{500, `{"error":{"message":"server had an error","type":"server_error"}}`, "overloaded", true, "server had an error"},
		{529, ``, "overloaded", true, "HTTP 529"},
		{503, `<html>` + testKey + `</html>`, "overloaded", true, "HTTP 503"},
	}
	for _, tt := range tests {
		t.Run(http.StatusText(tt.status), func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				io.WriteString(w, tt.body)
			}))
			defer srv.Close()
			_, err := NewOpenAI(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
			checkProviderError(t, err, tt.status, tt.code, tt.retryable, tt.msgHas)
		})
	}
}

func TestOpenAIErrorChunkMidStream(t *testing.T) {
	srv := openAIStream(t,
		`{"choices":[{"delta":{"content":"par"}}]}`,
		`{"error":{"message":"Rate limit hit `+testKey+`","type":"rate_limit_error"}}`,
	)
	_, err := NewOpenAI(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	checkProviderError(t, err, 0, "rate_limited", true, "Rate limit hit")
}

func TestOpenAIStreamCut(t *testing.T) {
	srv := openAIStream(t, `{"choices":[{"delta":{"content":"par"}}]}`)
	_, err := NewOpenAI(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	checkProviderError(t, err, 0, "protocol", true, "ended before")
}

func TestOpenAIStreamCutMidChunk(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Length", "1000")
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: {\"choices\":[{\"delta\":{\"cont")
	}))
	defer srv.Close()
	_, err := NewOpenAI(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	checkProviderError(t, err, 0, "protocol", true, "ended before")
}

func TestOpenAIInvalidToolJSON(t *testing.T) {
	srv := openAIStream(t,
		`{"choices":[{"delta":{"tool_calls":[{"index":0,"id":"c1","function":{"name":"list","arguments":"{\"a\":"}}]},"finish_reason":"length"}]}`,
		`[DONE]`)
	_, err := NewOpenAI(srv.URL, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	checkProviderError(t, err, 0, "protocol", false, "invalid JSON")
}

func TestOpenAIContextCancelled(t *testing.T) {
	srv, started := stalledServer(func(w http.ResponseWriter) {
		writeSSE(w, "", `{"choices":[{"delta":{"content":"a"}}]}`)
	})
	defer srv.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		<-started
		cancel()
	}()
	_, err := completeWithin(t, 5*time.Second, NewOpenAI(srv.URL, testKey, nil), ctx, simpleRequest(), nil)
	var pe *ProviderError
	if !errors.Is(err, context.Canceled) || errors.As(err, &pe) {
		t.Fatalf("err = %v, want wrapped context.Canceled and no ProviderError", err)
	}
}

func TestOpenAINetworkErrorHidesKey(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	_, err := NewOpenAI(url, testKey, nil).Complete(context.Background(), simpleRequest(), nil)
	checkProviderError(t, err, 0, "network", true, "")
	if strings.Contains(err.Error(), testKey) {
		t.Error("key leaked")
	}
}

func TestOpenAIDefaults(t *testing.T) {
	o := NewOpenAI("", "", nil).(*openAI)
	if o.base != "https://api.openai.com/v1" || o.hc == nil || o.hc.Timeout != 0 {
		t.Errorf("defaults = %+v", o)
	}
}
