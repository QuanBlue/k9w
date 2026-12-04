package ai

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const cfgTestKey = "sk-test-key-do-not-print-0123456789"

func cfgFiles(files map[string]string) func(string) ([]byte, error) {
	return func(p string) ([]byte, error) {
		if s, ok := files[p]; ok {
			return []byte(s), nil
		}
		return nil, &fs.PathError{Op: "open", Path: p, Err: fs.ErrNotExist}
	}
}

func cfgEnv(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

const goodYAML = `
providers:
  - id: claude
    type: anthropic
    apiKeyFile: /k/claude
    allowUserKeys: true
    models:
      - {id: claude-opus-5-5, label: "Claude Opus", effort: medium}
      - {id: claude-haiku-5-5}
  - id: local
    type: openai
    baseURL: http://ollama.ai.svc:11434/v1
    allowInsecure: true
    redact: false
    models: [{id: qwen3-coder, maxTokens: 4096}]
`

func TestParseConfigGood(t *testing.T) {
	c, err := ParseConfig([]byte(goodYAML), cfgEnv(nil), cfgFiles(map[string]string{"/k/claude": "  " + cfgTestKey + " \n"}))
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Providers) != 2 || c.Providers[0].key != cfgTestKey || c.Providers[1].key != "" {
		t.Fatalf("providers %+v", c.Providers)
	}
	if !c.Providers[0].AllowUserKeys || !c.Providers[0].RedactOn() || c.Providers[1].RedactOn() {
		t.Fatalf("flags %+v", c.Providers)
	}
	if c.Providers[0].Models[1].Label != "claude-haiku-5-5" || c.Providers[0].Models[0].Label != "Claude Opus" {
		t.Fatalf("labels %+v", c.Providers[0].Models)
	}
	if strings.Join(c.AllowedGroups, ",") != "k9w:editor,k9w:super-admin" || c.Limits.ToolCallsPerTurn != DefaultToolCallsPerTurn {
		t.Fatalf("defaults %+v %v", c.Limits, c.AllowedGroups)
	}
	// Changing the returned defaults must not alter the package default.
	c.AllowedGroups[0] = "x"
	if DefaultAllowedGroups[0] != "k9w:editor" {
		t.Fatal("DefaultAllowedGroups aliased")
	}
}

func TestParseConfigJSONAndOpenAIDefaults(t *testing.T) {
	j := `{"providers":[{"id":"oai","type":"openai","apiKeyEnv":"OAI","models":[{"id":"gpt-x"}]}],"allowedGroups":["k9w:viewer"],"limits":{"requestsPerMinute":5,"toolCallsPerTurn":10}}`
	c, err := ParseConfig([]byte(j), cfgEnv(map[string]string{"OAI": " " + cfgTestKey + "\n"}), cfgFiles(nil))
	if err != nil {
		t.Fatal(err)
	}
	p := c.Providers[0]
	if p.BaseURL != "https://api.openai.com/v1" || p.key != cfgTestKey {
		t.Fatalf("provider %+v", p)
	}
	if c.Limits.RequestsPerMinute != 5 || c.Limits.ToolCallsPerTurn != 10 || c.AllowedGroups[0] != "k9w:viewer" {
		t.Fatalf("config %+v", c)
	}
}

func TestParseConfigErrors(t *testing.T) {
	files := map[string]string{
		"/k/ok":    cfgTestKey,
		"/k/empty": " \n",
		"/k/big":   strings.Repeat("b", 4097),
	}
	env := map[string]string{"SET": cfgTestKey}
	prov := func(extra string) string {
		return "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1}]\n" + extra
	}
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"not yaml", "providers: [", "ai config"},
		{"unknown field", prov("bogus: 1\n"), "bogus"},
		{"unknown provider field", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    keey: x\n    models: [{id: m1}]\n", "keey"},
		{"no providers", "providers: []", "at least one provider"},
		{"empty", "", "at least one provider"},
		{"bad id", "providers:\n  - id: Bad_ID\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m}]\n", `provider "Bad_ID": id`},
		{"long id", "providers:\n  - id: " + strings.Repeat("a", 33) + "\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m}]\n", "id"},
		{"bad type", "providers:\n  - id: p1\n    type: gemini\n    models: [{id: m}]\n", `provider "p1": type`},
		{"duplicate provider", prov("") + "  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1}]\n", `provider "p1": id is not unique`},
		{"no models", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n", `provider "p1": models`},
		{"duplicate model", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1}, {id: m1}]\n", `model "m1": id is not unique`},
		{"empty model id", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{label: x}]\n", "models[0].id"},
		{"bad effort", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1, effort: huge}]\n", `model "m1": effort`},
		{"max tokens low", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1, maxTokens: 10}]\n", `model "m1": maxTokens`},
		{"price in negative", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1, priceIn: -1}]\n", `model "m1": priceIn`},
		{"price out too high", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1, priceOut: 1000000}]\n", `model "m1": priceOut`},
		{"max tokens high", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1, maxTokens: 128001}]\n", `model "m1": maxTokens`},
		{"anthropic needs key", "providers:\n  - id: p1\n    type: anthropic\n    models: [{id: m1}]\n", "API key is required"},
		{"both key sources", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    apiKeyEnv: SET\n    models: [{id: m1}]\n", "exclude each other"},
		{"key file missing", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/none\n    models: [{id: m1}]\n", "apiKeyFile"},
		{"key file empty", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/empty\n    models: [{id: m1}]\n", "is empty"},
		{"key file big", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/big\n    models: [{id: m1}]\n", "larger than"},
		{"env empty", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyEnv: NOPE\n    models: [{id: m1}]\n", "NOPE is empty or unset"},
		{"openai env empty still errors", "providers:\n  - id: p1\n    type: openai\n    apiKeyEnv: NOPE\n    models: [{id: m1}]\n", "NOPE"},
		{"http without insecure", "providers:\n  - id: p1\n    type: openai\n    baseURL: http://x.example/v1\n    models: [{id: m1}]\n", "allowInsecure"},
		{"ftp scheme", "providers:\n  - id: p1\n    type: openai\n    baseURL: ftp://x.example/v1\n    allowInsecure: true\n    models: [{id: m1}]\n", "scheme"},
		{"no host", "providers:\n  - id: p1\n    type: openai\n    baseURL: https:///v1\n    models: [{id: m1}]\n", "host"},
		{"userinfo", "providers:\n  - id: p1\n    type: openai\n    baseURL: https://u:p@x.example/v1\n    models: [{id: m1}]\n", "credentials"},
		{"query", "providers:\n  - id: p1\n    type: openai\n    baseURL: https://x.example/v1?a=b\n    models: [{id: m1}]\n", "query"},
		{"fragment", "providers:\n  - id: p1\n    type: openai\n    baseURL: https://x.example/v1#f\n    models: [{id: m1}]\n", "fragment"},
		{"negative rpm", prov("limits: {requestsPerMinute: -1}\n"), "requestsPerMinute"},
		{"negative tokens", prov("limits: {tokensPerDay: -1}\n"), "tokensPerDay"},
		{"tool calls too high", prov("limits: {toolCallsPerTurn: 101}\n"), "toolCallsPerTurn"},
		{"tool calls negative", prov("limits: {toolCallsPerTurn: -2}\n"), "toolCallsPerTurn"},
		{"context tokens low", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1, contextTokens: 7999}]\n", `model "m1": contextTokens`},
		{"context tokens high", "providers:\n  - id: p1\n    type: anthropic\n    apiKeyFile: /k/ok\n    models: [{id: m1, contextTokens: 2000001}]\n", `model "m1": contextTokens`},
		{"compact at low", prov("limits: {compactAt: 49}\n"), "compactAt"},
		{"compact at high", prov("limits: {compactAt: 96}\n"), "compactAt"},
		{"keep results high", prov("limits: {keepToolResults: 51}\n"), "keepToolResults"},
		{"keep results negative", prov("limits: {keepToolResults: -1}\n"), "keepToolResults"},
		{"group prefix", prov("allowedGroups: [admins]\n"), "k9w:"},
		{"group bare prefix", prov("allowedGroups: ['k9w:']\n"), "k9w:"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := ParseConfig([]byte(tt.in), cfgEnv(env), cfgFiles(files))
			if err == nil || !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("err = %v, want containing %q", err, tt.want)
			}
			if strings.Contains(err.Error(), cfgTestKey) || strings.Contains(err.Error(), "bbbbbbbb") {
				t.Fatalf("error leaks a key: %v", err)
			}
		})
	}
}

func TestOpenAIKeyOptional(t *testing.T) {
	in := "providers:\n  - id: local\n    type: openai\n    baseURL: https://llm.example/v1\n    models: [{id: m}]\n"
	c, err := ParseConfig([]byte(in), cfgEnv(nil), cfgFiles(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Providers[0].key != "" {
		t.Fatal("unexpected key")
	}
}

func TestConfigNeverMarshalsKey(t *testing.T) {
	c, err := ParseConfig([]byte(goodYAML), cfgEnv(nil), cfgFiles(map[string]string{"/k/claude": cfgTestKey}))
	if err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), cfgTestKey) || strings.Contains(string(b), "sk-test") {
		t.Fatalf("marshalled config holds the key: %s", b)
	}
	b, _ = json.Marshal(c.ModelList())
	if strings.Contains(string(b), "sk-test") {
		t.Fatalf("model list holds the key: %s", b)
	}
}

func TestLoadConfig(t *testing.T) {
	dir := t.TempDir()
	keyPath := filepath.Join(dir, "claude.key")
	if err := os.WriteFile(keyPath, []byte(cfgTestKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "ai.yaml")
	body := "providers:\n  - id: claude\n    type: anthropic\n    apiKeyFile: " + keyPath + "\n    models: [{id: m}]\n"
	if err := os.WriteFile(cfgPath, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := LoadConfig(cfgPath, cfgEnv(nil))
	if err != nil {
		t.Fatal(err)
	}
	if c.Providers[0].key != cfgTestKey {
		t.Fatal("key not resolved")
	}
	if _, err := LoadConfig(filepath.Join(dir, "none.yaml"), cfgEnv(nil)); err == nil || !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("err = %v", err)
	}
}

func TestConfigModelAndList(t *testing.T) {
	c, err := ParseConfig([]byte(goodYAML), cfgEnv(nil), cfgFiles(map[string]string{"/k/claude": cfgTestKey}))
	if err != nil {
		t.Fatal(err)
	}
	p, m, ok := c.Model("claude/claude-haiku-5-5")
	if !ok || p.ID != "claude" || m.ID != "claude-haiku-5-5" {
		t.Fatalf("got %v %v %v", p, m, ok)
	}
	for _, ref := range []string{"", "claude", "claude/nope", "nope/qwen3-coder", "claude/"} {
		if _, _, ok := c.Model(ref); ok {
			t.Errorf("%q found", ref)
		}
	}
	want := []ModelInfo{
		{Ref: "claude/claude-opus-5-5", Label: "Claude Opus", Provider: "claude", Redact: true},
		{Ref: "claude/claude-haiku-5-5", Label: "claude-haiku-5-5", Provider: "claude", Redact: true},
		{Ref: "local/qwen3-coder", Label: "qwen3-coder", Provider: "local"},
	}
	got := c.ModelList()
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("[%d] %+v, want %+v", i, got[i], want[i])
		}
	}
	b, _ := json.Marshal(got[0])
	if string(b) != `{"ref":"claude/claude-opus-5-5","label":"Claude Opus","provider":"claude","redact":true}` {
		t.Fatalf("json %s", b)
	}
}

func TestConfigAllowed(t *testing.T) {
	c := &Config{}
	tests := []struct {
		name   string
		groups []string
		dev    bool
		want   bool
	}{
		{"editor", []string{"k9w:editor"}, false, true},
		{"admin among others", []string{"x", "k9w:super-admin"}, false, true},
		{"viewer", []string{"k9w:viewer"}, false, false},
		{"none", nil, false, false},
		{"dev", nil, true, true},
	}
	for _, tt := range tests {
		if got := c.Allowed(tt.groups, tt.dev); got != tt.want {
			t.Errorf("%s: %v", tt.name, got)
		}
	}
	c.AllowedGroups = []string{"k9w:viewer"}
	if !c.Allowed([]string{"k9w:viewer"}, false) || c.Allowed([]string{"k9w:editor"}, false) {
		t.Error("custom groups")
	}
}

func TestNewProvider(t *testing.T) {
	for _, typ := range []string{"anthropic", "openai"} {
		p := &ProviderConfig{ID: "x", Type: typ, key: "k"}
		pr, err := p.NewProvider(nil)
		if err != nil || pr == nil {
			t.Errorf("%s: %v %v", typ, pr, err)
		}
	}
	if _, err := (&ProviderConfig{ID: "x", Type: "nope"}).NewProvider(nil); err == nil {
		t.Error("unknown type accepted")
	}
}
