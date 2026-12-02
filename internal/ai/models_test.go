package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// modelsServer answers GET /v1/models with the given handler and records the
// request headers it saw.
type modelsServer struct {
	*httptest.Server
	auth, xkey, version, path string
}

func newModelsServer(t *testing.T, h func(w http.ResponseWriter, r *http.Request)) *modelsServer {
	t.Helper()
	m := &modelsServer{}
	m.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		m.auth, m.xkey, m.version, m.path = r.Header.Get("authorization"), r.Header.Get("x-api-key"), r.Header.Get("anthropic-version"), r.URL.RequestURI()
		h(w, r)
	}))
	t.Cleanup(m.Close)
	return m
}

func jsonOK(body string) func(http.ResponseWriter, *http.Request) {
	return func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "application/json")
		fmt.Fprint(w, body)
	}
}

func modelIDs(l []ListedModel) string {
	ids := make([]string, len(l))
	for i, m := range l {
		ids[i] = m.ID
	}
	return strings.Join(ids, ",")
}

func TestListModelsOpenAICompatibleWithoutKey(t *testing.T) {
	s := newModelsServer(t, jsonOK(`{"object":"list","data":[{"id":"qwen3"},{"id":"llama3"},{"id":"qwen3"},{"id":""}]}`))
	got, err := ListModels(context.Background(), TypeOpenAICompatible, s.URL+"/v1/", true, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if modelIDs(got) != "llama3,qwen3" {
		t.Fatalf("models %v", got)
	}
	if s.path != "/v1/models" || s.auth != "" {
		t.Fatalf("path %q auth %q", s.path, s.auth)
	}
}

func TestListModelsSendsTheKey(t *testing.T) {
	s := newModelsServer(t, jsonOK(`{"data":[{"id":"gpt-x"}]}`))
	if _, err := ListModels(context.Background(), "openai", s.URL+"/v1", true, "sk-test-key", nil); err != nil {
		t.Fatal(err)
	}
	if s.auth != "Bearer sk-test-key" {
		t.Fatalf("auth %q", s.auth)
	}
}

func TestListModelsAnthropic(t *testing.T) {
	s := newModelsServer(t, jsonOK(`{"data":[{"id":"claude-b","display_name":"Claude B"},{"id":"claude-a","display_name":"claude-a"}],"has_more":false}`))
	got, err := ListModels(context.Background(), "anthropic", s.URL, true, "sk-ant-x", nil)
	if err != nil {
		t.Fatal(err)
	}
	if modelIDs(got) != "claude-a,claude-b" || got[1].Label != "Claude B" || got[0].Label != "" {
		t.Fatalf("models %+v", got)
	}
	if s.xkey != "sk-ant-x" || s.version != anthropicVersion || s.auth != "" || !strings.HasPrefix(s.path, "/v1/models") {
		t.Fatalf("headers x-api-key %q version %q auth %q path %q", s.xkey, s.version, s.auth, s.path)
	}
	if _, err := ListModels(context.Background(), "anthropic", s.URL, true, "", nil); err == nil {
		t.Fatal("anthropic without a key must fail before any request")
	}
}

func TestListModelsOtherShapes(t *testing.T) {
	for name, body := range map[string]string{
		"models/name": `{"models":[{"name":"b"},{"name":"a"}]}`,
		"bare array":  `[{"id":"b"},{"id":"a"}]`,
	} {
		s := newModelsServer(t, jsonOK(body))
		got, err := ListModels(context.Background(), TypeOpenAICompatible, s.URL, true, "", nil)
		if err != nil || modelIDs(got) != "a,b" {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
}

func TestListModelsCapAndSort(t *testing.T) {
	var sb strings.Builder
	sb.WriteString(`{"data":[`)
	for i := 0; i < 700; i++ {
		if i > 0 {
			sb.WriteString(",")
		}
		fmt.Fprintf(&sb, `{"id":"m%04d"}`, 699-i)
	}
	sb.WriteString(`]}`)
	s := newModelsServer(t, jsonOK(sb.String()))
	got, err := ListModels(context.Background(), TypeOpenAICompatible, s.URL, true, "", nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != MaxListedModels || got[0].ID != "m0000" || got[len(got)-1].ID != "m0499" {
		t.Fatalf("len %d first %s last %s", len(got), got[0].ID, got[len(got)-1].ID)
	}
}

func TestListModelsErrors(t *testing.T) {
	const key = "sk-secret-key-123"
	cases := []struct {
		name string
		h    func(http.ResponseWriter, *http.Request)
		want string
	}{
		{"401", func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(401)
			fmt.Fprint(w, `{"error":{"message":"bad key `+key+`"}}`)
		}, "the key was refused"},
		{"403", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(403) }, "the key was refused"},
		{"404", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(404) }, "no model list"},
		{"429", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(429) }, "slow down"},
		{"500", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(500) }, "has a problem"},
		{"html", jsonOK(`<html>login</html>`), "not a model list"},
		{"object", jsonOK(`{"hello":"world"}`), "not a model list"},
		{"redirect", func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, "http://elsewhere.invalid/", http.StatusFound)
		}, "redirect"},
	}
	for _, c := range cases {
		s := newModelsServer(t, c.h)
		_, err := ListModels(context.Background(), TypeOpenAICompatible, s.URL, true, key, nil)
		var me *ModelsError
		if !errors.As(err, &me) || me.Invalid || !strings.Contains(me.Message, c.want) || strings.Contains(me.Message, key) {
			t.Errorf("%s: %v", c.name, err)
		}
	}
}

func TestListModelsUnreachableAndInvalid(t *testing.T) {
	s := newModelsServer(t, jsonOK(`{"data":[]}`))
	url := s.URL
	s.Close()
	_, err := ListModels(context.Background(), TypeOpenAICompatible, url, true, "", nil)
	var me *ModelsError
	if !errors.As(err, &me) || me.Invalid || !strings.Contains(me.Message, "cannot reach") {
		t.Fatalf("unreachable: %v", err)
	}
	for name, c := range map[string][3]string{
		"no base":     {TypeOpenAICompatible, "", ""},
		"http":        {TypeOpenAICompatible, "http://x.example/v1", ""},
		"bad type":    {"gemini", "https://x.example", ""},
		"query":       {TypeOpenAICompatible, "https://x.example/v1?a=b", ""},
		"credentials": {"openai", "https://u:p@x.example/v1", ""},
	} {
		_, err := ListModels(context.Background(), c[0], c[1], false, c[2], nil)
		if !errors.As(err, &me) || !me.Invalid {
			t.Errorf("%s: %v", name, err)
		}
	}
}

func TestOpenAICompatibleRequest(t *testing.T) {
	req := Request{Model: "m", System: "s", MaxTokens: 777, Messages: []Message{{Role: RoleUser, Text: "hi"}}}
	build := func(p Provider, r Request) map[string]any {
		b, err := p.(*openAI).buildBody(r)
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if err := json.Unmarshal(b, &m); err != nil {
			t.Fatal(err)
		}
		return m
	}
	c := build(NewOpenAICompatible("http://x/v1", "", nil), req)
	if c["max_tokens"] != float64(777) || c["max_completion_tokens"] != nil || c["reasoning_effort"] != nil {
		t.Fatalf("compat body %v", c)
	}
	req.Effort = "high"
	if c = build(NewOpenAICompatible("http://x/v1", "", nil), req); c["reasoning_effort"] != "high" {
		t.Fatalf("a configured effort is sent: %v", c)
	}
	o := build(NewOpenAI("", "k", nil), req)
	if o["max_completion_tokens"] != float64(777) || o["max_tokens"] != nil {
		t.Fatalf("openai body %v", o)
	}
}

func TestOpenAICompatibleConfig(t *testing.T) {
	ok := "providers:\n  - id: lm\n    type: openai-compatible\n    baseURL: http://localhost:1234/v1\n    allowInsecure: true\n    models: [{id: m1}]\n"
	c, err := ParseConfig([]byte(ok), func(string) string { return "" }, nil)
	if err != nil {
		t.Fatal(err)
	}
	p, err := c.Providers[0].NewProvider(nil)
	if err != nil || !p.(*openAI).compat {
		t.Fatalf("provider %v %v", p, err)
	}
	for name, y := range map[string]string{
		"no baseURL": "providers:\n  - id: lm\n    type: openai-compatible\n    models: [{id: m1}]\n",
		"http":       "providers:\n  - id: lm\n    type: openai-compatible\n    baseURL: http://localhost:1234/v1\n    models: [{id: m1}]\n",
	} {
		if _, err := ParseConfig([]byte(y), func(string) string { return "" }, nil); err == nil {
			t.Errorf("%s: want an error", name)
		}
	}
}

func TestAdminListModelsKeyHandling(t *testing.T) {
	s := newModelsServer(t, jsonOK(`{"data":[{"id":"m1"}]}`))
	e := newAdminEnv(t, nil)
	e.put(`{"providers":[{"id":"lm","type":"openai-compatible","baseURL":"` + s.URL + `/v1","allowInsecure":true,"models":[{"id":"m1"}]}]}`)
	if err := e.adm.SetSharedKey(context.Background(), "lm", "stored-key-1"); err != nil {
		t.Fatal(err)
	}
	q := ModelsQuery{Type: TypeOpenAICompatible, BaseURL: s.URL + "/v1/", AllowInsecure: true, ProviderID: "lm"}
	// The stored key is used for the saved URL.
	if _, err := e.adm.ListModels(context.Background(), q); err != nil || s.auth != "Bearer stored-key-1" {
		t.Fatalf("stored key: %v auth %q", err, s.auth)
	}
	// The stored key is not used when allowInsecure differs from the saved one.
	q.AllowInsecure = false
	k0, err0 := e.adm.draftKey(q)
	var me0 *ModelsError
	if !errors.As(err0, &me0) || !me0.Invalid || k0 != "" {
		t.Fatalf("other allowInsecure: key %q err %v", k0, err0)
	}
	q.AllowInsecure = true
	// A typed key wins.
	q.APIKey = "typed-key-2"
	if _, err := e.adm.ListModels(context.Background(), q); err != nil || s.auth != "Bearer typed-key-2" {
		t.Fatalf("typed key: %v auth %q", err, s.auth)
	}
	// The stored key never goes to another URL.
	s.auth = ""
	q.APIKey, q.BaseURL = "", "http://127.0.0.1:1/v1"
	_, err := e.adm.ListModels(context.Background(), q)
	var me *ModelsError
	if !errors.As(err, &me) || !me.Invalid || s.auth != "" {
		t.Fatalf("other URL: %v", err)
	}
	// An unknown provider id just means no key.
	q.ProviderID, q.BaseURL = "nope", s.URL+"/v1"
	if _, err := e.adm.ListModels(context.Background(), q); err != nil || s.auth != "" {
		t.Fatalf("unknown provider: %v auth %q", err, s.auth)
	}
	if strings.Contains(e.log(), "stored-key-1") || strings.Contains(e.log(), "typed-key-2") {
		t.Fatal("a key reached the log")
	}
}
