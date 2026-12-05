package ai

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func c4AIAStream(events ...string) string {
	var b strings.Builder
	for _, e := range events {
		b.WriteString("data: " + e + "\n\n")
	}
	return b.String()
}

func TestC4AIA_AnthropicToolWithoutSchemaGetsAnObjectSchema(t *testing.T) {
	a := NewAnthropic("", "k", nil).(*anthropic)
	body, err := a.buildBody(Request{Model: "m", Tools: []ToolDef{{Name: "t", Description: "d"}}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Tools []struct {
			InputSchema json.RawMessage `json:"input_schema"`
		} `json:"tools"`
	}
	if err := json.Unmarshal(body, &got); err != nil || len(got.Tools) != 1 {
		t.Fatalf("%v %s", err, body)
	}
	assertJSONEq(t, string(got.Tools[0].InputSchema), `{"type":"object"}`)
}

func TestC4AIA_AnthropicCompleteRefusesWhatCannotBeSent(t *testing.T) {
	// A tool schema that is not JSON cannot be encoded: nothing is sent.
	p := NewAnthropic("http://127.0.0.1:1", "k", nil)
	_, err := p.Complete(t.Context(), Request{Model: "m", Tools: []ToolDef{{Name: "t", Schema: json.RawMessage(`{bad`)}}}, nil)
	if err == nil || !strings.Contains(err.Error(), "encode model request") {
		t.Fatalf("err %v", err)
	}

	// A base URL that is not a URL never reaches the network and does not quote the key.
	p = NewAnthropic("http://bad host", "sk-secret-key-value", nil)
	_, err = p.Complete(t.Context(), Request{Model: "m"}, nil)
	var pe *ProviderError
	if !errors.As(err, &pe) || pe.Code != "bad_request" || strings.Contains(pe.Message, "sk-secret-key-value") {
		t.Fatalf("err %v", err)
	}
}

func TestC4AIA_AnthropicStreamErrorEvents(t *testing.T) {
	cases := []struct {
		typ, msg, code string
		retry          bool
		message        string
	}{
		{"overloaded_error", "busy", "overloaded", true, "busy (overloaded_error)"},
		{"rate_limit_error", "slow", "rate_limited", true, "slow (rate_limit_error)"},
		{"authentication_error", "no", "auth", false, "no (authentication_error)"},
		{"permission_error", "no", "auth", false, "no (permission_error)"},
		{"invalid_request_error", "bad", "bad_request", false, "bad (invalid_request_error)"},
		{"not_found_error", "gone", "not_found", false, "gone (not_found_error)"},
		{"weird_error", "?", "protocol", false, "? (weird_error)"},
		{"", "plain", "protocol", false, "plain"},
		{"", "", "protocol", false, "error event in model stream"},
	}
	for _, tc := range cases {
		data, _ := json.Marshal(map[string]any{"type": "error", "error": map[string]string{"type": tc.typ, "message": tc.msg}})
		a := NewAnthropic("", "k", nil).(*anthropic)
		_, err := a.readStream(t.Context(), strings.NewReader(c4AIAStream(string(data))), nil)
		var pe *ProviderError
		if !errors.As(err, &pe) || pe.Code != tc.code || pe.Retryable != tc.retry || pe.Message != tc.message {
			t.Errorf("%q: %+v", tc.typ, err)
		}
	}
}

func TestC4AIA_AnthropicStreamProtocolErrors(t *testing.T) {
	cases := map[string]struct {
		in   string
		want string
	}{
		"event too large":     {"data: " + strings.Repeat("x", maxSSEEvent+10) + "\n\n", "too large"},
		"event is not JSON":   {c4AIAStream("not json"), "not JSON"},
		"bad content block":   {c4AIAStream(`{"type":"content_block_start","index":0,"content_block":"text"}`), "bad content block"},
		"no content block":    {c4AIAStream(`{"type":"content_block_start","index":0}`), "bad content block"},
		"ends without a stop": {c4AIAStream(`{"type":"ping"}`), "ended before message_stop"},
	}
	for name, tc := range cases {
		a := NewAnthropic("", "k", nil).(*anthropic)
		_, err := a.readStream(t.Context(), strings.NewReader(tc.in), nil)
		var pe *ProviderError
		if !errors.As(err, &pe) || pe.Code != "protocol" || !strings.Contains(pe.Message, tc.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestC4AIA_AnthropicStreamTextInTheBlockStartAndStrayDeltas(t *testing.T) {
	a := NewAnthropic("", "k", nil).(*anthropic)
	var got []string
	in := c4AIAStream(
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"Hi "}}`,
		// A delta for a block that never started is ignored.
		`{"type":"content_block_delta","index":9,"delta":{"type":"text_delta","text":"lost"}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"there"}}`,
		`{"type":"message_stop"}`,
	)
	resp, err := a.readStream(context.Background(), strings.NewReader(in), func(s string) { got = append(got, s) })
	if err != nil {
		t.Fatal(err)
	}
	if resp.Message.Text != "Hi there" || strings.Join(got, "|") != "Hi |there" {
		t.Fatalf("text %q deltas %q", resp.Message.Text, got)
	}
}
