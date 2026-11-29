package ai

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

// chatServer is an OpenAI-compatible fake for POST {base}/chat/completions.
// A request needs "Bearer good-key" when need is set; the model "bad-model"
// answers 404; everything else streams "ok".
type chatServer struct {
	*httptest.Server
	mu    sync.Mutex
	auths []string
	paths []string
	model string
}

func newChatServer(t *testing.T, need string) *chatServer {
	t.Helper()
	c := &chatServer{}
	c.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		c.mu.Lock()
		c.auths = append(c.auths, r.Header.Get("authorization"))
		c.paths = append(c.paths, r.URL.Path)
		c.model = body.Model
		c.mu.Unlock()
		switch {
		case need != "" && r.Header.Get("authorization") != "Bearer "+need:
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(http.StatusUnauthorized)
			fmt.Fprint(w, `{"error":{"message":"Incorrect API key provided: `+r.Header.Get("authorization")+`"}}`)
		case body.Model == "bad-model":
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			fmt.Fprint(w, `{"error":{"message":"model not found"}}`)
		default:
			w.Header().Set("content-type", "text/event-stream")
			writeSSE(w, "", `{"choices":[{"index":0,"delta":{"content":"ok"},"finish_reason":"stop"}]}`)
			writeSSE(w, "", `[DONE]`)
		}
	}))
	t.Cleanup(c.Close)
	return c
}

func (c *chatServer) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.auths)
}

func TestCheckDraftOK(t *testing.T) {
	srv := newChatServer(t, "good-key")
	e := newAdminEnv(t, nil)
	for _, base := range []string{srv.URL + "/v1", srv.URL + "/v1/", srv.URL} {
		q := DraftCheck{
			ModelsQuery: ModelsQuery{Type: TypeOpenAICompatible, BaseURL: base, AllowInsecure: true, APIKey: "good-key"},
			Model:       "m1", Effort: "low", MaxTokens: 512,
		}
		r, err := e.adm.CheckDraft(context.Background(), q)
		if err != nil || !r.OK || r.Error != "" {
			t.Fatalf("%s: %+v %v", base, r, err)
		}
	}
	if srv.model != "m1" || srv.paths[0] != "/v1/chat/completions" || srv.paths[2] != "/chat/completions" {
		t.Fatalf("model %q paths %v", srv.model, srv.paths)
	}
	if srv.auths[0] != "Bearer good-key" {
		t.Fatalf("auth %q", srv.auths[0])
	}
	if strings.Contains(e.log(), "good-key") {
		t.Fatal("the key reached the log")
	}
}

func TestCheckDraftProviderErrors(t *testing.T) {
	srv := newChatServer(t, "good-key")
	e := newAdminEnv(t, nil)
	q := DraftCheck{
		ModelsQuery: ModelsQuery{Type: TypeOpenAICompatible, BaseURL: srv.URL + "/v1", AllowInsecure: true, APIKey: "wrong-key-1"},
		Model:       "m1",
	}
	r, err := e.adm.CheckDraft(context.Background(), q)
	if err != nil || r.OK || !strings.Contains(r.Error, "auth (HTTP 401") {
		t.Fatalf("401: %+v %v", r, err)
	}
	if strings.Contains(r.Error, "wrong-key-1") || strings.Contains(e.log(), "wrong-key-1") {
		t.Fatal("the key leaked")
	}
	q.APIKey, q.Model = "good-key", "bad-model"
	r, err = e.adm.CheckDraft(context.Background(), q)
	if err != nil || r.OK || !strings.Contains(r.Error, "not_found (HTTP 404") {
		t.Fatalf("404: %+v %v", r, err)
	}
	// Unreachable server.
	q.BaseURL, q.Model = "http://127.0.0.1:1/v1", "m1"
	r, err = e.adm.CheckDraft(context.Background(), q)
	if err != nil || r.OK || r.Error == "" {
		t.Fatalf("unreachable: %+v %v", r, err)
	}
}

func TestCheckDraftRefusesRedirects(t *testing.T) {
	target := newChatServer(t, "")
	redir := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL+"/v1/chat/completions", http.StatusTemporaryRedirect)
	}))
	t.Cleanup(redir.Close)
	e := newAdminEnv(t, nil)
	r, err := e.adm.CheckDraft(context.Background(), DraftCheck{
		ModelsQuery: ModelsQuery{Type: TypeOpenAICompatible, BaseURL: redir.URL + "/v1", AllowInsecure: true, APIKey: "k-1"},
		Model:       "m1",
	})
	if err != nil || r.OK || r.Error == "" || target.calls() != 0 {
		t.Fatalf("%+v %v calls %d", r, err, target.calls())
	}
}

func TestCheckDraftKeyRules(t *testing.T) {
	srv := newChatServer(t, "")
	e := newAdminEnv(t, nil)
	e.put(`{"providers":[{"id":"lm","type":"openai-compatible","baseURL":"` + srv.URL + `/v1","allowInsecure":true,"models":[{"id":"m1"}]}]}`)
	ctx := context.Background()
	if err := e.adm.SetSharedKey(ctx, "lm", "stored-key-1"); err != nil {
		t.Fatal(err)
	}
	q := DraftCheck{
		ModelsQuery: ModelsQuery{Type: TypeOpenAICompatible, BaseURL: srv.URL + "/v1/", AllowInsecure: true, ProviderID: "lm"},
		Model:       "m2",
	}
	// The stored key is used for the saved type and URL.
	if r, err := e.adm.CheckDraft(ctx, q); err != nil || !r.OK || srv.auths[len(srv.auths)-1] != "Bearer stored-key-1" {
		t.Fatalf("stored: %+v %v %v", r, err, srv.auths)
	}
	// A typed key wins.
	q.APIKey = "typed-key-2"
	if r, err := e.adm.CheckDraft(ctx, q); err != nil || !r.OK || srv.auths[len(srv.auths)-1] != "Bearer typed-key-2" {
		t.Fatalf("typed: %+v %v %v", r, err, srv.auths)
	}
	// The stored key is refused for another URL or another type, and nothing is sent.
	q.APIKey = ""
	n := srv.calls()
	for name, mod := range map[string]func(*DraftCheck){
		"other url":  func(q *DraftCheck) { q.BaseURL = "http://127.0.0.1:1/v1" },
		"other type": func(q *DraftCheck) { q.Type = "openai"; q.BaseURL = srv.URL + "/v1" },
	} {
		qq := q
		mod(&qq)
		_, err := e.adm.CheckDraft(ctx, qq)
		var me *ModelsError
		if !errors.As(err, &me) || !me.Invalid || !strings.Contains(me.Message, "saved key") {
			t.Fatalf("%s: %v", name, err)
		}
	}
	if srv.calls() != n {
		t.Fatal("a request was sent despite the refusal")
	}
	// An unknown provider id just means no key.
	q.ProviderID = "nope"
	if r, err := e.adm.CheckDraft(ctx, q); err != nil || !r.OK || srv.auths[len(srv.auths)-1] != "" {
		t.Fatalf("unknown provider: %+v %v", r, err)
	}
	for _, k := range []string{"stored-key-1", "typed-key-2"} {
		if strings.Contains(e.log(), k) {
			t.Fatalf("%s reached the log", k)
		}
	}
}

func TestCheckDraftInvalidRequests(t *testing.T) {
	e := newAdminEnv(t, nil)
	base := DraftCheck{
		ModelsQuery: ModelsQuery{Type: TypeOpenAICompatible, BaseURL: "http://127.0.0.1:1/v1", AllowInsecure: true},
		Model:       "m1",
	}
	tests := map[string]func(*DraftCheck){
		"empty model":   func(q *DraftCheck) { q.Model = "" },
		"long model":    func(q *DraftCheck) { q.Model = strings.Repeat("x", 129) },
		"bad effort":    func(q *DraftCheck) { q.Effort = "huge" },
		"bad tokens":    func(q *DraftCheck) { q.MaxTokens = 10 },
		"bad type":      func(q *DraftCheck) { q.Type = "bard" },
		"http no allow": func(q *DraftCheck) { q.AllowInsecure = false },
		"no base":       func(q *DraftCheck) { q.BaseURL = "" },
		"bad key":       func(q *DraftCheck) { q.APIKey = "bad\x01key" },
	}
	for name, mod := range tests {
		q := base
		mod(&q)
		_, err := e.adm.CheckDraft(context.Background(), q)
		var me *ModelsError
		if !errors.As(err, &me) || !me.Invalid {
			t.Errorf("%s: %v", name, err)
		}
	}
	// Anthropic needs a key: said in the result, nothing is sent.
	r, err := e.adm.CheckDraft(context.Background(), DraftCheck{ModelsQuery: ModelsQuery{Type: "anthropic"}, Model: "opus"})
	if err != nil || r.OK || !strings.Contains(r.Error, "no key") {
		t.Fatalf("anthropic without key: %+v %v", r, err)
	}
}
