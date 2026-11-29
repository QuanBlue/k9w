package main

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/w9s/internal/ai"
)

const aiTestKey = "sk-ai-cmd-test-key-0123456789"

type fakeProvider struct {
	mu   sync.Mutex
	reqs []ai.Request
	fn   func(ai.Request) (*ai.Response, error)
}

func (f *fakeProvider) Complete(ctx context.Context, req ai.Request, _ func(string)) (*ai.Response, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	f.mu.Unlock()
	return f.fn(req)
}

func writeAIConfig(t *testing.T, body string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "key"), []byte(aiTestKey+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	p := filepath.Join(dir, "ai.yaml")
	body = strings.ReplaceAll(body, "KEYFILE", filepath.Join(dir, "key"))
	if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

const twoModelsYAML = `
providers:
  - id: claude
    type: anthropic
    apiKeyFile: KEYFILE
    models:
      - {id: claude-opus-5-5, effort: medium}
  - id: local
    type: openai
    baseURL: http://127.0.0.1:9/v1
    allowInsecure: true
    models: [{id: qwen}]
`

func noEnv(string) string { return "" }

func TestAICheckFake(t *testing.T) {
	cfg := writeAIConfig(t, twoModelsYAML)
	fake := &fakeProvider{fn: func(r ai.Request) (*ai.Response, error) {
		if r.Model == "qwen" {
			return nil, &ai.ProviderError{Status: 401, Code: "auth", Message: "invalid key"}
		}
		return &ai.Response{Stop: ai.StopEnd, Usage: ai.Usage{InputTokens: 12, OutputTokens: 3}}, nil
	}}
	factory := func(*ai.ProviderConfig) (ai.Provider, error) { return fake, nil }

	var out, errb bytes.Buffer
	code := runAI(context.Background(), []string{"check", "--ai-config", cfg}, &out, &errb, noEnv, factory)
	if code != 1 {
		t.Fatalf("code %d, stderr %q", code, errb.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("out %q", out.String())
	}
	if !regexp.MustCompile(`^ok    claude/claude-opus-5-5  +\S+  in=12 out=3$`).MatchString(lines[0]) {
		t.Errorf("line 0 %q", lines[0])
	}
	if !regexp.MustCompile(`^FAIL  local/qwen +auth: invalid key$`).MatchString(lines[1]) {
		t.Errorf("line 1 %q", lines[1])
	}
	if len(fake.reqs) != 2 {
		t.Fatalf("requests %d", len(fake.reqs))
	}
	r := fake.reqs[0]
	if r.System != "You are a connectivity check." || r.MaxTokens != 256 || len(r.Tools) != 0 || r.Effort != "medium" ||
		len(r.Messages) != 1 || r.Messages[0].Role != ai.RoleUser || r.Messages[0].Text != "Reply with the single word: ok" {
		t.Errorf("request %+v", r)
	}
	if strings.Contains(out.String()+errb.String(), aiTestKey) {
		t.Fatal("key printed")
	}
}

func TestAICheckAllPass(t *testing.T) {
	cfg := writeAIConfig(t, twoModelsYAML)
	fake := &fakeProvider{fn: func(ai.Request) (*ai.Response, error) { return &ai.Response{}, nil }}
	var out, errb bytes.Buffer
	code := runAI(context.Background(), []string{"check", "--ai-config", cfg}, &out, &errb, noEnv,
		func(*ai.ProviderConfig) (ai.Provider, error) { return fake, nil })
	if code != 0 || strings.Contains(out.String(), "FAIL") {
		t.Fatalf("code %d out %q", code, out.String())
	}
}

func TestAICheckModelFlagAndEnv(t *testing.T) {
	cfg := writeAIConfig(t, twoModelsYAML)
	fake := &fakeProvider{fn: func(ai.Request) (*ai.Response, error) { return &ai.Response{}, nil }}
	factory := func(*ai.ProviderConfig) (ai.Provider, error) { return fake, nil }
	var out, errb bytes.Buffer
	// The path comes from W9S_AI_CONFIG here.
	env := func(k string) string {
		if k == "W9S_AI_CONFIG" {
			return cfg
		}
		return ""
	}
	if code := runAI(context.Background(), []string{"check", "--model", "local/qwen"}, &out, &errb, env, factory); code != 0 {
		t.Fatalf("code %d %q", code, errb.String())
	}
	if len(fake.reqs) != 1 || fake.reqs[0].Model != "qwen" || !strings.HasPrefix(out.String(), "ok    local/qwen") {
		t.Fatalf("reqs %+v out %q", fake.reqs, out.String())
	}
}

func TestAICheckUsageErrors(t *testing.T) {
	cfg := writeAIConfig(t, twoModelsYAML)
	bad := writeAIConfig(t, "providers: []\n")
	factory := func(*ai.ProviderConfig) (ai.Provider, error) {
		t.Fatal("provider must not be built")
		return nil, nil
	}
	tests := []struct {
		name string
		args []string
		want string
	}{
		{"no subcommand", nil, "Usage"},
		{"unknown subcommand", []string{"nope"}, "unknown command"},
		{"no config flag", []string{"check"}, "--ai-config is required"},
		{"unknown flag", []string{"check", "--bogus"}, "bogus"},
		{"extra arg", []string{"check", "--ai-config", cfg, "x"}, "unexpected argument"},
		{"bad timeout", []string{"check", "--ai-config", cfg, "--timeout", "0s"}, "--timeout"},
		{"missing file", []string{"check", "--ai-config", filepath.Join(t.TempDir(), "none")}, "ai config"},
		{"bad config", []string{"check", "--ai-config", bad}, "at least one provider"},
		{"unknown model", []string{"check", "--ai-config", cfg, "--model", "claude/none"}, "unknown model"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var out, errb bytes.Buffer
			code := runAI(context.Background(), tt.args, &out, &errb, noEnv, factory)
			if code != 2 || !strings.Contains(errb.String(), tt.want) {
				t.Fatalf("code %d, stderr %q", code, errb.String())
			}
			if strings.Contains(errb.String(), aiTestKey) {
				t.Fatal("key printed")
			}
		})
	}
}

func TestAICheckTimeoutAndFactoryError(t *testing.T) {
	cfg := writeAIConfig(t, twoModelsYAML)
	slow := &fakeProvider{fn: func(ai.Request) (*ai.Response, error) { return nil, context.DeadlineExceeded }}
	var out, errb bytes.Buffer
	code := runAI(context.Background(), []string{"check", "--ai-config", cfg, "--model", "claude/claude-opus-5-5", "--timeout", "1s"}, &out, &errb, noEnv,
		func(*ai.ProviderConfig) (ai.Provider, error) { return slow, nil })
	if code != 1 || !strings.Contains(out.String(), "FAIL  claude/claude-opus-5-5  timeout") {
		t.Fatalf("code %d out %q", code, out.String())
	}

	out.Reset()
	code = runAI(context.Background(), []string{"check", "--ai-config", cfg, "--model", "local/qwen"}, &out, &errb, noEnv,
		func(*ai.ProviderConfig) (ai.Provider, error) { return nil, errors.New("boom") })
	if code != 1 || !strings.Contains(out.String(), "FAIL  local/qwen  boom") {
		t.Fatalf("code %d out %q", code, out.String())
	}
}

func TestAICheckRealAdaptersAgainstHTTPTest(t *testing.T) {
	var gotAuth, gotPath sync.Map
	anth := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store("anthropic", r.Header.Get("x-api-key"))
		gotPath.Store("anthropic", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"invalid x-api-key"}}`))
	}))
	defer anth.Close()
	oai := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth.Store("openai", r.Header.Get("Authorization"))
		gotPath.Store("openai", r.URL.Path)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusTooManyRequests)
		_, _ = w.Write([]byte(`{"error":{"message":"slow down","type":"rate_limit"}}`))
	}))
	defer oai.Close()

	cfg := writeAIConfig(t, `
providers:
  - id: claude
    type: anthropic
    baseURL: `+anth.URL+`
    allowInsecure: true
    apiKeyFile: KEYFILE
    models: [{id: m1}]
  - id: local
    type: openai
    baseURL: `+oai.URL+`/v1
    allowInsecure: true
    apiKeyFile: KEYFILE
    models: [{id: m2}]
`)
	var out, errb bytes.Buffer
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	code := runAI(ctx, []string{"check", "--ai-config", cfg, "--timeout", "10s"}, &out, &errb, noEnv, realProvider)
	if code != 1 {
		t.Fatalf("code %d out %q err %q", code, out.String(), errb.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 || !regexp.MustCompile(`^FAIL  claude/m1 +auth: `).MatchString(lines[0]) || !regexp.MustCompile(`^FAIL  local/m2 +rate_limited: `).MatchString(lines[1]) {
		t.Fatalf("out %q", out.String())
	}
	if v, _ := gotAuth.Load("anthropic"); v != aiTestKey {
		t.Errorf("anthropic key header %v", v)
	}
	if v, _ := gotAuth.Load("openai"); v != "Bearer "+aiTestKey {
		t.Errorf("openai auth header %v", v)
	}
	if v, _ := gotPath.Load("anthropic"); v != "/v1/messages" {
		t.Errorf("anthropic path %v", v)
	}
	if v, _ := gotPath.Load("openai"); v != "/v1/chat/completions" {
		t.Errorf("openai path %v", v)
	}
	if strings.Contains(out.String()+errb.String(), aiTestKey) {
		t.Fatal("key printed")
	}
}

func TestRunDispatchesAI(t *testing.T) {
	var out, errb bytes.Buffer
	if code := run([]string{"ai"}, strings.NewReader(""), &out, &errb); code != 2 || !strings.Contains(errb.String(), "w9s ai check") {
		t.Fatalf("code %d err %q", code, errb.String())
	}
	if !strings.Contains(usage, "w9s ai check") {
		t.Fatal("usage does not mention ai")
	}
}
