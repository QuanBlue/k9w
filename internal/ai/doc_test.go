package ai

import (
	"errors"
	"strings"
	"testing"
)

var testAllowlist = []string{"k9w:viewer", "k9w:editor", "k9w:super-admin"}

func TestConfigDocValidation(t *testing.T) {
	const okProvider = `{"id":"claude","label":"Claude","type":"anthropic","models":[{"id":"claude-opus-5-5","effort":"medium"}]}`
	many := func(n int, item string) string {
		parts := make([]string, n)
		for i := range parts {
			parts[i] = strings.ReplaceAll(item, "#", string(rune('a'+i%26))+string(rune('a'+i/26)))
		}
		return strings.Join(parts, ",")
	}
	tests := []struct {
		name, doc, want string // want "" means valid
	}{
		{"minimal", `{"providers":[` + okProvider + `]}`, ""},
		{"empty", `{}`, ""},
		{"full", `{"providers":[{"id":"ollama","type":"openai","baseURL":"http://ollama:11434/v1","allowInsecure":true,"redact":false,"allowUserKeys":true,"models":[{"id":"qwen3","maxTokens":4096}]}],
			"allowedGroups":["k9w:viewer"],"limits":{"requestsPerMinute":5,"tokensPerDay":0,"toolCallsPerTurn":10},
			"ownKeyLimits":{"requestsPerMinute":1,"tokensPerDay":2},"groupLimits":{"k9w:viewer":{"requestsPerMinute":5,"tokensPerDay":200000}},
			"userLimits":{"alice":{"requestsPerMinute":0,"tokensPerDay":0}}}`, ""},
		{"unknown field", `{"providers":[],"x":1}`, "unknown field"},
		{"key file refused", `{"providers":[{"id":"c","type":"anthropic","apiKeyFile":"/k","models":[{"id":"m"}]}]}`, "unknown field"},
		{"key env refused", `{"providers":[{"id":"c","type":"anthropic","apiKeyEnv":"K","models":[{"id":"m"}]}]}`, "unknown field"},
		{"trailing data", `{} {}`, "data after the object"},
		{"not json", `{"providers":`, "not a valid configuration document"},
		{"wrong type", `{"providers":"x"}`, "wrong type"},
		{"id leading dash", `{"providers":[{"id":"-c","type":"openai","models":[{"id":"m"}]}]}`, "providers[0].id"},
		{"id upper case", `{"providers":[{"id":"Claude","type":"openai","models":[{"id":"m"}]}]}`, "providers[0].id"},
		{"duplicate id", `{"providers":[` + okProvider + `,` + okProvider + `]}`, "not unique"},
		{"bad type", `{"providers":[{"id":"c","type":"gemini","models":[{"id":"m"}]}]}`, "type"},
		{"http without insecure", `{"providers":[{"id":"c","type":"openai","baseURL":"http://x/v1","models":[{"id":"m"}]}]}`, "baseURL"},
		{"credentials in url", `{"providers":[{"id":"c","type":"openai","baseURL":"https://u:p@x/v1","models":[{"id":"m"}]}]}`, "credentials"},
		{"no models", `{"providers":[{"id":"c","type":"openai","models":[]}]}`, "at least one model"},
		{"bad effort", `{"providers":[{"id":"c","type":"openai","models":[{"id":"m","effort":"huge"}]}]}`, "effort"},
		{"bad max tokens", `{"providers":[{"id":"c","type":"openai","models":[{"id":"m","maxTokens":5}]}]}`, "maxTokens"},
		{"too many providers", `{"providers":[` + many(17, `{"id":"p#","type":"openai","models":[{"id":"m"}]}`) + `]}`, "at most 16"},
		{"too many models", `{"providers":[{"id":"c","type":"openai","models":[` + many(33, `{"id":"m#"}`) + `]}]}`, "at most 32"},
		{"group outside allowlist", `{"allowedGroups":["k9w:ops"]}`, `"k9w:ops" is not in the server's group allowlist`},
		{"group limit outside allowlist", `{"groupLimits":{"k9w:ops":{"requestsPerMinute":1}}}`, "groupLimits"},
		{"negative limit", `{"limits":{"requestsPerMinute":-1}}`, "limits.requestsPerMinute"},
		{"context window and compaction", `{"providers":[{"id":"c","type":"openai","models":[{"id":"m","contextTokens":200000}]}],"limits":{"compactAt":60,"keepToolResults":10}}`, ""},
		{"context tokens too small", `{"providers":[{"id":"c","type":"openai","models":[{"id":"m","contextTokens":100}]}]}`, "contextTokens"},
		{"compact at too high", `{"limits":{"compactAt":99}}`, "compactAt"},
		{"keep tool results too many", `{"limits":{"keepToolResults":51}}`, "keepToolResults"},
		{"too many tool calls", `{"limits":{"toolCallsPerTurn":101}}`, "toolCallsPerTurn"},
		{"negative own key limit", `{"ownKeyLimits":{"tokensPerDay":-1}}`, "ownKeyLimits.tokensPerDay"},
		{"negative user limit", `{"userLimits":{"alice":{"tokensPerDay":-1}}}`, `userLimits["alice"]`},
		{"bad username", `{"userLimits":{"Alice!":{"tokensPerDay":1}}}`, "not a valid username"},
		{"control char in label", `{"providers":[{"id":"c","label":"a\u0007","type":"openai","models":[{"id":"m"}]}]}`, "label"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			d, err := DecodeDoc([]byte(tt.doc))
			var c *Config
			if err == nil {
				c, err = d.Config(testAllowlist)
			}
			if tt.want == "" {
				if err != nil {
					t.Fatalf("unexpected error: %v", err)
				}
				if c == nil {
					t.Fatal("no config")
				}
				return
			}
			if err == nil || !errors.Is(err, ErrInvalidConfig) || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("error %v, want ErrInvalidConfig with %q", err, tt.want)
			}
		})
	}
}

func TestConfigDocDefaultsAndRoundTrip(t *testing.T) {
	d, err := DecodeDoc([]byte(`{"providers":[{"id":"c","type":"openai","models":[{"id":"m"}]}]}`))
	if err != nil {
		t.Fatal(err)
	}
	c, err := d.Config(testAllowlist)
	if err != nil {
		t.Fatal(err)
	}
	out := c.Doc()
	p := out.Providers[0]
	if p.Label != "c" || p.BaseURL != configOpenAIBase || p.Redact == nil || !*p.Redact || p.Models[0].Label != "m" {
		t.Fatalf("defaults not applied: %+v", p)
	}
	if out.Limits.ToolCallsPerTurn != DefaultToolCallsPerTurn || strings.Join(out.AllowedGroups, ",") != "k9w:editor,k9w:super-admin" {
		t.Fatalf("defaults: %+v", out)
	}
	if out.GroupLimits == nil || out.UserLimits == nil {
		t.Fatal("nil maps in the document")
	}
	// The normalised document validates to the same thing again.
	again, err := out.Config(testAllowlist)
	if err != nil || again.Doc().Providers[0].BaseURL != p.BaseURL {
		t.Fatalf("round trip: %v", err)
	}
}

func TestFileConfigKeepsPrefixRule(t *testing.T) {
	y := "providers:\n  - id: p\n    type: openai\n    models: [{id: m}]\ngroupLimits:\n  ops: {requestsPerMinute: 1}\n"
	if _, err := ParseConfig([]byte(y), func(string) string { return "" }, nil); err == nil || !strings.Contains(err.Error(), `prefix "k9w:"`) {
		t.Fatalf("err %v", err)
	}
	y = "providers:\n  - id: p\n    label: Local\n    type: openai\n    allowUserKeys: true\n    models: [{id: m}]\nownKeyLimits: {tokensPerDay: 5}\nuserLimits:\n  alice: {requestsPerMinute: 2}\n"
	c, err := ParseConfig([]byte(y), func(string) string { return "" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	if c.Providers[0].Label != "Local" || c.OwnKeyLimits.TokensPerDay != 5 || c.UserLimits["alice"].RequestsPerMinute != 2 {
		t.Fatalf("%+v", c)
	}
}
