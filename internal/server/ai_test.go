package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/ws"
)

var alice = kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}

// textProvider answers every call with a short text, so that a turn creates a
// conversation without a network.
type textProvider struct{}

func (textProvider) Complete(_ context.Context, _ ai.Request, onText func(string)) (*ai.Response, error) {
	if onText != nil {
		onText("hello")
	}
	return &ai.Response{Message: ai.Message{Role: ai.RoleAssistant, Text: "hello"}, Stop: ai.StopEnd}, nil
}

func testAIConfig(t *testing.T, groups string) *ai.Config {
	t.Helper()
	y := "providers:\n  - id: p\n    type: openai\n    apiKeyEnv: K\n    models:\n      - {id: m}\n"
	if groups != "" {
		y += "allowedGroups: [" + groups + "]\n"
	}
	c, err := ai.ParseConfig([]byte(y), func(string) string { return "key" }, func(string) ([]byte, error) { return nil, errors.New("no files") })
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func newTestService(t *testing.T, cfg *ai.Config, rec audit.Auditor) *ai.Service {
	t.Helper()
	svc, err := ai.NewService(ai.Options{
		Config:      cfg,
		Reader:      func(kube.Identity) (ai.Reader, error) { return nil, errors.New("no reader") },
		Audit:       rec,
		NewProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return textProvider{}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(svc.Close)
	return svc
}

// startConversation runs one turn for id and returns the conversation id.
func startConversation(t *testing.T, svc *ai.Service, id kube.Identity) string {
	t.Helper()
	var conv string
	svc.Turn(context.Background(), id, netip.Addr{}, json.RawMessage(`{"kind":"ask","model":"p/m","text":"why"}`), func(ev ai.Event) bool {
		if ev.Ev == ai.EvConv {
			conv = ev.Conv
		}
		return true
	})
	if conv == "" {
		t.Fatal("the turn created no conversation")
	}
	return conv
}

// newAIEnv builds a local-mode server with the given assistant and auth handler.
func newAIEnv(t *testing.T, svc *ai.Service, wa *writeAuth, authHandler http.Handler, flags ...string) *writeEnv {
	t.Helper()
	api := newWriteAPI(t)
	args := append([]string{"--kubeconfig=/kc", "--users-file=/u", "--external-url", "http://127.0.0.1:8080"}, flags...)
	cfg, err := config.Load(args, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f, err := kube.NewImpersonatingFactory(&rest.Config{Host: api.srv.URL}, "kind-test", cfg.Groups, 0)
	if err != nil {
		t.Fatal(err)
	}
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	t.Cleanup(hub.Close)
	rec := &audit.Recorder{}
	if authHandler == nil {
		authHandler = http.NotFoundHandler()
	}
	s, err := New(Options{
		Config: cfg, Kube: f, Auth: wa, Hub: hub, Audit: rec, AI: svc,
		AuthMiddleware: func(h http.Handler) http.Handler { return h },
		AuthHandler:    authHandler,
		Logger:         slog.New(slog.DiscardHandler),
	})
	if err != nil {
		t.Fatal(err)
	}
	return &writeEnv{s: s, api: api, rec: rec}
}

func (e *writeEnv) doWith(method, target, body string, hdr map[string]string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, target, strings.NewReader(body))
	r.Host = "127.0.0.1:8080"
	r.RemoteAddr = "192.0.2.7:5555"
	if body != "" {
		r.Header.Set("Content-Type", "application/json")
	}
	r.Header.Set("X-CSRF-Token", "tok")
	for k, v := range hdr {
		r.Header.Set(k, v)
	}
	w := httptest.NewRecorder()
	e.s.Handler().ServeHTTP(w, r)
	return w
}

func TestAIRoutes(t *testing.T) {
	rec := &audit.Recorder{}
	svc := newTestService(t, testAIConfig(t, ""), rec)
	e := newAIEnv(t, svc, &writeAuth{stepUp: true}, nil)

	w := e.do("GET", "/api/ai/config", "", false)
	var info ai.Info
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &info) != nil || len(info.Models) != 1 || info.Models[0].Ref != "p/m" {
		t.Fatalf("config %d %s", w.Code, w.Body)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("Cache-Control %q", w.Header().Get("Cache-Control"))
	}

	w = e.do("GET", "/api/ai/conversations", "", false)
	if w.Code != 200 || strings.TrimSpace(w.Body.String()) != `{"conversations":[]}` {
		t.Fatalf("empty list %d %s", w.Code, w.Body)
	}

	conv := startConversation(t, svc, alice)
	w = e.do("GET", "/api/ai/conversations", "", false)
	var list struct{ Conversations []ai.Summary }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Conversations) != 1 || list.Conversations[0].ID != conv {
		t.Fatalf("list %d %s", w.Code, w.Body)
	}
	w = e.do("GET", "/api/ai/conversations/"+conv, "", false)
	var snap ai.Snapshot
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &snap) != nil || snap.ID != conv || len(snap.Items) == 0 {
		t.Fatalf("snapshot %d %s", w.Code, w.Body)
	}
	// Another user's conversation does not exist for alice.
	other := startConversation(t, svc, kube.Identity{Username: "bob", Groups: []string{"k9w:editor"}})
	if w = e.do("GET", "/api/ai/conversations/"+other, "", false); w.Code != 404 || errorCode(t, w) != "not_found" {
		t.Fatalf("foreign conversation %d %s", w.Code, w.Body)
	}
	for _, id := range []string{"zz", strings.Repeat("a", 65), "0123456789abcdef0123456789abcdef"} {
		if w = e.do("GET", "/api/ai/conversations/"+id, "", false); w.Code != 404 || errorCode(t, w) != "not_found" {
			t.Fatalf("GET %s: %d %s", id, w.Code, w.Body)
		}
		if w = e.do("DELETE", "/api/ai/conversations/"+id, "", true); w.Code != 404 {
			t.Fatalf("DELETE %s: %d %s", id, w.Code, w.Body)
		}
	}

	if w = e.do("POST", "/api/ai/config", "{}", true); w.Code != 405 {
		t.Fatalf("POST config: %d", w.Code)
	}
	if w = e.do("PUT", "/api/ai/conversations/"+conv, "{}", true); w.Code != 405 {
		t.Fatalf("PUT conversation: %d", w.Code)
	}

	// DELETE is state-changing: it needs the CSRF token.
	if w = e.do("DELETE", "/api/ai/conversations/"+conv, "", false); w.Code != 403 || errorCode(t, w) != "csrf_failed" {
		t.Fatalf("DELETE without token: %d %s", w.Code, w.Body)
	}
	if _, ok := svc.Conversation(alice, conv); !ok {
		t.Fatal("the conversation was deleted without a CSRF token")
	}
	if w = e.do("DELETE", "/api/ai/conversations/"+conv, "", true); w.Code != 204 || w.Body.Len() != 0 {
		t.Fatalf("DELETE %d %s", w.Code, w.Body)
	}
	if w = e.do("GET", "/api/ai/conversations/"+conv, "", false); w.Code != 404 {
		t.Fatalf("after delete: %d", w.Code)
	}
	if w = e.do("DELETE", "/api/ai/conversations/"+conv, "", true); w.Code != 404 {
		t.Fatalf("second delete: %d", w.Code)
	}
}

func TestAIDisabledAnswers(t *testing.T) {
	// No assistant at all, and an assistant this account may not use.
	off := newWriteEnv(t, false, &writeAuth{stepUp: true})
	notAllowed := newAIEnv(t, newTestService(t, testAIConfig(t, "k9w:super-admin"), nil), &writeAuth{stepUp: true}, nil)
	for name, e := range map[string]*writeEnv{"off": off, "not allowed": notAllowed} {
		// Every route answers the same, whoever asks and whatever the path.
		for _, tt := range []struct{ method, path string }{
			{"GET", "/api/ai/conversations"}, {"GET", "/api/ai/conversations/abc"}, {"DELETE", "/api/ai/conversations/abc"},
			{"GET", "/api/ai/conversations/0123456789abcdef0123456789abcdef"}, {"DELETE", "/api/ai/conversations/0123456789abcdef0123456789abcdef"},
		} {
			if w := e.do(tt.method, tt.path, "", true); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
				t.Fatalf("%s %s %s: %d %s", name, tt.method, tt.path, w.Code, w.Body)
			}
		}
		w := e.do("GET", "/api/ai/config", "", false)
		if w.Code != 403 || errorCode(t, w) != "feature_disabled" || !strings.Contains(w.Body.String(), "the assistant is not enabled for this account") {
			t.Fatalf("%s: %d %s", name, w.Code, w.Body)
		}
	}
}

func TestAIOptionsChecks(t *testing.T) {
	cfg, err := config.Load([]string{"--dev-kubeconfig", "--feature-ai", "--ai-config=/x"}, func(string) string { return "" }, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	f := kube.NewDevFactoryForConfig(&rest.Config{Host: "http://127.0.0.1:1"})
	hub := ws.NewHub(ws.ClientSource(f), ws.HubOptions{})
	defer hub.Close()
	da, _ := NewDevAuth()
	base := Options{Config: cfg, Kube: f, Auth: da, Hub: hub, Audit: &audit.Recorder{}}
	if _, err := New(base); err == nil {
		t.Fatal("the AI feature was accepted without an assistant")
	}
	svc := newTestService(t, testAIConfig(t, ""), nil)
	with := base
	with.AI = svc
	if _, err := New(with); err != nil {
		t.Fatal(err)
	}
	with.Audit = nil
	cfg.Features.ReadOnly = true
	if _, err := New(with); err == nil {
		t.Fatal("an assistant was accepted without an audit log")
	}
}

func TestAILogoutDropsConversations(t *testing.T) {
	svc := newTestService(t, testAIConfig(t, ""), nil)
	wa := &writeAuth{stepUp: true}
	var status int
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The session ends inside the handler; the drop must not need it after.
		wa.noID = true
		w.WriteHeader(status)
	})
	e := newAIEnv(t, svc, wa, h)
	post := func(path string, st int) {
		wa.noID = false
		status = st
		r := httptest.NewRequest("POST", path, nil)
		r.Host = "127.0.0.1:8080"
		w := httptest.NewRecorder()
		e.s.Handler().ServeHTTP(w, r)
		if w.Code != st {
			t.Fatalf("%s: %d", path, w.Code)
		}
	}
	alive := func() bool { return len(svc.Conversations(alice)) > 0 }

	startConversation(t, svc, alice)
	post("/api/auth/login", 200)
	post("/api/auth/logout", 500) // a failed logout keeps the conversations
	post("/api/auth/logout-all", 401)
	if !alive() {
		t.Fatal("conversations dropped without a successful logout")
	}
	post("/api/auth/logout", 200)
	if alive() {
		t.Fatal("conversations kept after logout")
	}
	startConversation(t, svc, alice)
	post("/api/auth/logout-all", 200)
	if alive() {
		t.Fatal("conversations kept after logout-all")
	}
}

// fakeProposals records BeginProposal and what each finish was told.
type fakeProposals struct {
	mu       sync.Mutex
	err      error
	ids      []kube.Identity
	proposal []string
	ex       []ai.Executed
	finished [][2]string
}

func (f *fakeProposals) BeginProposal(id kube.Identity, p string, ex ai.Executed) (func(string, string), error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.ids, f.proposal, f.ex = append(f.ids, id), append(f.proposal, p), append(f.ex, ex)
	if f.err != nil {
		return nil, f.err
	}
	return func(outcome, detail string) {
		f.mu.Lock()
		f.finished = append(f.finished, [2]string{outcome, detail})
		f.mu.Unlock()
	}, nil
}

func (f *fakeProposals) begun() []ai.Executed {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.ex)
}

const proposalID = "0123456789abcdef0123456789abcdef"

func i32(n int32) *int32 { return &n }

func TestProposalExecuted(t *testing.T) {
	applyJSON := applyBody(cmYAML)
	tests := []struct {
		name           string
		method, path   string
		body           string
		want           ai.Executed
		status         int
		calls          int // requests that reach the fake API server
		outcome, extra string
		auditLine      string
	}{
		{name: "apply", method: "PUT", path: "/api/object/_/v1/configmaps/default/cm", body: applyJSON,
			want:   ai.Executed{Kind: ai.ActionApply, GVR: "v1/configmaps", Namespace: "default", Name: "cm", Body: []byte(applyJSON)},
			status: 200, calls: 2, outcome: "done", auditLine: "apply success v1/configmaps default cm"},
		{name: "delete", method: "DELETE", path: "/api/object/_/v1/pods/default/web-0",
			want:   ai.Executed{Kind: ai.ActionDelete, GVR: "v1/pods", Namespace: "default", Name: "web-0"},
			status: 200, calls: 1, outcome: "done", auditLine: "delete success v1/pods default web-0"},
		{name: "scale", method: "POST", path: "/api/scale/apps/v1/deployments/default/web", body: `{"replicas":3}`,
			want:   ai.Executed{Kind: ai.ActionScale, GVR: "apps/v1/deployments", Namespace: "default", Name: "web", Replicas: i32(3)},
			status: 200, calls: 1, outcome: "done", auditLine: "scale success apps/v1/deployments default web"},
		{name: "restart", method: "POST", path: "/api/restart/apps/v1/deployments/default/web",
			want:   ai.Executed{Kind: ai.ActionRestart, GVR: "apps/v1/deployments", Namespace: "default", Name: "web"},
			status: 200, calls: 1, outcome: "done", auditLine: "restart success apps/v1/deployments default web"},
		{name: "cluster-scoped namespace is empty", method: "PUT", path: "/api/object/_/v1/nodes/_/n1",
			body:   applyBody("apiVersion: v1\nkind: Node\nmetadata: {name: n1, resourceVersion: '5'}\n"),
			want:   ai.Executed{Kind: ai.ActionApply, GVR: "v1/nodes", Name: "n1", Body: []byte(applyBody("apiVersion: v1\nkind: Node\nmetadata: {name: n1, resourceVersion: '5'}\n"))},
			status: 200, calls: 2, outcome: "done", auditLine: "apply success v1/nodes  n1"},
		{name: "helm rollback", method: "POST", path: "/api/helm/default/rel/rollback", body: `{"revision":4}`,
			want:   ai.Executed{Kind: ai.ActionHelmRollback, GVR: kube.HelmGVR.String(), Namespace: "default", Name: "rel", Revision: 4},
			status: 404, outcome: "failed"},
		{name: "failure is reported", method: "DELETE", path: "/api/object/_/v1/pods/default/forbidden",
			want:   ai.Executed{Kind: ai.ActionDelete, GVR: "v1/pods", Namespace: "default", Name: "forbidden"},
			status: 403, calls: 1, outcome: "failed", extra: "is forbidden", auditLine: "delete denied v1/pods default forbidden"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
			fp := &fakeProposals{}
			e.s.proposals = fp
			w := e.doWith(tt.method, tt.path, tt.body, map[string]string{proposalHeader: proposalID})
			if tt.name == "helm rollback" {
				// Helm needs a real release; what matters is what was claimed.
				if w.Code < 400 {
					t.Fatalf("%d %s", w.Code, w.Body)
				}
			} else if w.Code != tt.status {
				t.Fatalf("%d %s, want %d", w.Code, w.Body, tt.status)
			}
			got := fp.begun()
			if len(got) != 1 || got[0].Kind != tt.want.Kind || got[0].GVR != tt.want.GVR || got[0].Namespace != tt.want.Namespace ||
				got[0].Name != tt.want.Name || got[0].Revision != tt.want.Revision || string(got[0].Body) != string(tt.want.Body) ||
				(got[0].Replicas == nil) != (tt.want.Replicas == nil) || (got[0].Replicas != nil && *got[0].Replicas != *tt.want.Replicas) {
				t.Fatalf("executed %+v, want %+v", got, tt.want)
			}
			if fp.ids[0].Username != "alice" || fp.proposal[0] != proposalID {
				t.Fatalf("identity %+v proposal %q", fp.ids[0], fp.proposal[0])
			}
			if tt.name != "helm rollback" && len(e.api.calls()) != tt.calls {
				t.Fatalf("API calls %q", e.api.calls())
			}
			if len(fp.finished) != 1 || fp.finished[0][0] != tt.outcome || (tt.outcome == "done") != (fp.finished[0][1] == "") ||
				!strings.Contains(fp.finished[0][1], tt.extra) {
				t.Fatalf("finish %q, want %s", fp.finished, tt.outcome)
			}
			evs := e.rec.Events()
			if len(evs) != 1 || evs[0].Detail != "via=ai proposal=0123456789ab cluster=default" {
				t.Fatalf("audit %+v", evs)
			}
			if tt.auditLine != "" {
				ev := evs[0]
				if line := strings.Join([]string{ev.Action.String(), ev.Outcome.String(), ev.Resource, ev.Namespace, ev.Name}, " "); line != tt.auditLine {
					t.Fatalf("audit line %q, want %q", line, tt.auditLine)
				}
			}
		})
	}
}

func TestProposalApplyFreshness(t *testing.T) {
	cm := func(name, meta string) string {
		return applyBody("apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: " + name + "\n  namespace: default\n" + meta + "data:\n  k: v\n")
	}
	tests := []struct {
		name, obj, body string
		stale           bool
	}{
		{"generation matches", "gen", cm("gen", "  generation: 5\n  resourceVersion: \"1\"\n"), false},
		{"generation differs", "gen", cm("gen", "  generation: 4\n"), true},
		{"generation missing from the document", "gen", cm("gen", "  resourceVersion: \"900\"\n"), true},
		{"no live generation uses resourceVersion", "cm", cm("cm", "  resourceVersion: \"42\"\n"), false},
		{"no live generation, other resourceVersion", "cm", cm("cm", "  resourceVersion: \"41\"\n  generation: 5\n"), true},
		{"object deleted meanwhile", "gone", cm("gone", "  generation: 5\n"), true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
			fp := &fakeProposals{}
			e.s.proposals = fp
			w := e.doWith("PUT", "/api/object/_/v1/configmaps/default/"+tt.obj, tt.body, map[string]string{proposalHeader: proposalID})
			patched := slices.ContainsFunc(e.api.calls(), func(c string) bool { return strings.HasPrefix(c, "PATCH ") })
			if !tt.stale {
				if w.Code != 200 || !patched {
					t.Fatalf("%d %s %q", w.Code, w.Body, e.api.calls())
				}
				return
			}
			if w.Code != 409 || errorCode(t, w) != "proposal_stale" || !strings.Contains(w.Body.String(), "the object changed after this proposal was made; ask the assistant to look again") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if patched {
				t.Fatalf("the API server got a write: %q", e.api.calls())
			}
			if len(fp.finished) != 1 || fp.finished[0][0] != "failed" || !strings.Contains(fp.finished[0][1], "the object changed") {
				t.Fatalf("finish %q", fp.finished)
			}
			if evs := e.rec.Events(); len(evs) != 1 || evs[0].Outcome != audit.Failure {
				t.Fatalf("audit %+v", evs)
			}
		})
	}

	t.Run("no header: no read, no check", func(t *testing.T) {
		e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
		e.s.proposals = &fakeProposals{}
		// An editor save: one PUT, no freshness read.
		w := e.do("PUT", "/api/object/_/v1/configmaps/default/gen", cm("gen", "  generation: 1\n  resourceVersion: \"900\"\n"), true)
		if w.Code != 200 || len(e.api.calls()) != 1 || !strings.HasPrefix(e.api.calls()[0], "PUT ") {
			t.Fatalf("%d %s %q", w.Code, w.Body, e.api.calls())
		}
	})
}

func TestProposalMismatchWritesNothing(t *testing.T) {
	tests := []struct{ name, method, path, body string }{
		{"apply", "PUT", "/api/object/_/v1/configmaps/default/cm", applyBody(cmYAML)},
		{"delete", "DELETE", "/api/object/_/v1/pods/default/web-0", ""},
		{"scale", "POST", "/api/scale/apps/v1/deployments/default/web", `{"replicas":3}`},
		{"restart", "POST", "/api/restart/apps/v1/deployments/default/web", ""},
		{"helm rollback", "POST", "/api/helm/default/rel/rollback", `{"revision":2}`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
			fp := &fakeProposals{err: errors.New("no such proposal")}
			e.s.proposals = fp
			w := e.doWith(tt.method, tt.path, tt.body, map[string]string{proposalHeader: proposalID})
			if w.Code != 409 || errorCode(t, w) != "proposal_mismatch" ||
				!strings.Contains(w.Body.String(), "this request does not match the proposal, or the proposal is no longer valid") {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if len(e.api.calls()) != 0 {
				t.Fatalf("the API server was called: %q", e.api.calls())
			}
			if len(fp.finished) != 0 {
				t.Fatalf("finish called for a refused request: %q", fp.finished)
			}
			evs := e.rec.Events()
			if len(evs) != 1 || evs[0].Outcome != audit.Denied || evs[0].Detail != "via=ai proposal=0123456789ab cluster=default" {
				t.Fatalf("audit %+v", evs)
			}
		})
	}
}

func TestProposalHeaderRules(t *testing.T) {
	const sec = "/api/object/_/v1/secrets/default/db"
	tests := []struct {
		name         string
		method, path string
		body         string
		header       []string
		flags        []string
		noProposals  bool
		noStepUp     bool
		status       int
		code         string
		auditN       int
		calls        int
	}{
		{name: "malformed", method: "POST", path: "/api/restart/apps/v1/deployments/default/web", header: []string{"not-hex"}, status: 400, code: "bad_request", auditN: 1},
		{name: "empty", method: "POST", path: "/api/restart/apps/v1/deployments/default/web", header: []string{""}, status: 400, code: "bad_request", auditN: 1},
		{name: "too long", method: "POST", path: "/api/restart/apps/v1/deployments/default/web", header: []string{strings.Repeat("a", 65)}, status: 400, code: "bad_request", auditN: 1},
		{name: "two values", method: "POST", path: "/api/restart/apps/v1/deployments/default/web", header: []string{"ab", "cd"}, status: 400, code: "bad_request", auditN: 1},
		{name: "assistant off", method: "POST", path: "/api/restart/apps/v1/deployments/default/web", header: []string{"abc123"}, noProposals: true, status: 400, code: "bad_request", auditN: 1},
		{name: "reveal", method: "GET", path: sec + "?reveal=true", header: []string{"abc123"}, flags: []string{"--feature-secret-reveal"}, status: 400, code: "bad_request", auditN: 1},
		{name: "helm uninstall", method: "DELETE", path: "/api/helm/default/rel", header: []string{"abc123"}, status: 400, code: "bad_request", auditN: 1},
		{name: "helm values", method: "GET", path: "/api/helm/default/rel/values", header: []string{"abc123"}, flags: []string{"--feature-secret-reveal"}, status: 400, code: "bad_request", auditN: 1},
		{name: "step-up first", method: "POST", path: "/api/restart/apps/v1/deployments/default/web", header: []string{"abc123"}, noStepUp: true, status: 401, code: "stepup_required", auditN: 1},
		{name: "read-only first", method: "POST", path: "/api/restart/apps/v1/deployments/default/web", header: []string{"abc123"}, flags: []string{"--read-only=true"}, status: 403, code: "feature_disabled", auditN: 1},
		{name: "validation before the proposal", method: "POST", path: "/api/scale/apps/v1/deployments/default/web", body: `{}`, header: []string{"abc123"}, status: 400, code: "bad_request", auditN: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			flags := tt.flags
			if !slices.ContainsFunc(flags, func(f string) bool { return strings.HasPrefix(f, "--read-only") }) {
				flags = append([]string{"--read-only=false"}, flags...)
			}
			e := newWriteEnv(t, false, &writeAuth{stepUp: !tt.noStepUp}, flags...)
			fp := &fakeProposals{}
			if !tt.noProposals {
				e.s.proposals = fp
			}
			r := httptest.NewRequest(tt.method, tt.path, strings.NewReader(tt.body))
			r.Host, r.RemoteAddr = "127.0.0.1:8080", "192.0.2.7:5555"
			r.Header.Set("X-CSRF-Token", "tok")
			if tt.body != "" {
				r.Header.Set("Content-Type", "application/json")
			}
			r.Header["X-K9w-Ai-Proposal"] = tt.header
			w := httptest.NewRecorder()
			e.s.Handler().ServeHTTP(w, r)
			if w.Code != tt.status || errorCode(t, w) != tt.code {
				t.Fatalf("%d %s", w.Code, w.Body)
			}
			if len(fp.begun()) != 0 || len(fp.finished) != 0 {
				t.Fatalf("the proposal was used: %+v %q", fp.begun(), fp.finished)
			}
			if len(e.api.calls()) != 0 {
				t.Fatalf("API calls %q", e.api.calls())
			}
			if n := len(e.rec.Events()); n != tt.auditN {
				t.Fatalf("audit %+v", e.rec.Events())
			}
		})
	}
}

func TestWriteWithoutProposalHeaderIgnoresAssistant(t *testing.T) {
	e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
	fp := &fakeProposals{}
	e.s.proposals = fp
	if w := e.do("POST", "/api/restart/apps/v1/deployments/default/web", "", true); w.Code != 200 {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(fp.begun()) != 0 {
		t.Fatal("a request without the header consumed a proposal")
	}
	if evs := e.rec.Events(); len(evs) != 1 || evs[0].Detail != "cluster=default" {
		t.Fatalf("audit %+v", evs)
	}
}

// A conversation of a person who may no longer use the assistant stays out of
// reach: the routes answer 403 before they look anything up.
func TestAIConversationRoutesNeedPermission(t *testing.T) {
	svc := newTestService(t, testAIConfig(t, "k9w:editor"), nil)
	conv := startConversation(t, svc, alice)
	wa := &writeAuth{stepUp: true}
	e := newAIEnv(t, svc, wa, nil)
	if w := e.do("GET", "/api/ai/conversations/"+conv, "", false); w.Code != 200 {
		t.Fatalf("allowed: %d %s", w.Code, w.Body)
	}
	wa.id = &kube.Identity{Username: "alice", Groups: []string{"k9w:viewer"}}
	for _, tt := range []struct {
		method, path string
		csrf         bool
	}{
		{"GET", "/api/ai/conversations", false},
		{"GET", "/api/ai/conversations/" + conv, false},
		{"DELETE", "/api/ai/conversations/" + conv, true},
	} {
		if w := e.do(tt.method, tt.path, "", tt.csrf); w.Code != 403 || errorCode(t, w) != "feature_disabled" {
			t.Fatalf("%s %s: %d %s", tt.method, tt.path, w.Code, w.Body)
		}
	}
	wa.id = nil
	if _, ok := svc.Conversation(alice, conv); !ok {
		t.Fatal("a refused DELETE removed the conversation")
	}
}

func TestMeReportsAIPerIdentity(t *testing.T) {
	editor := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}}
	viewer := kube.Identity{Username: "vic", Groups: []string{"k9w:viewer"}}
	dev := kube.Identity{Username: "dev", Dev: true}
	on := []string{"--feature-ai", "--ai-config=/x"}
	tests := []struct {
		name  string
		allow string
		flags []string
		id    kube.Identity
		want  bool
	}{
		{"allowed group", "k9w:editor", on, editor, true},
		{"viewer", "k9w:editor", on, viewer, false},
		{"dev mode", "k9w:editor", on, dev, true},
		{"assistant off", "", nil, editor, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			svc := newTestService(t, testAIConfig(t, tt.allow), nil)
			id := tt.id
			e := newAIEnv(t, svc, &writeAuth{stepUp: true, id: &id}, nil, tt.flags...)
			w := e.do("GET", "/api/me", "", false)
			var me struct {
				Features struct{ AI bool }
			}
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &me) != nil || me.Features.AI != tt.want {
				t.Fatalf("%d %s, want ai=%v", w.Code, w.Body, tt.want)
			}
			if e.s.cfg.Features.AI != (tt.flags != nil) {
				t.Fatal("the shared config was changed")
			}
		})
	}
}

func TestProposalApplyConflictThenForce(t *testing.T) {
	e := newWriteEnv(t, false, &writeAuth{stepUp: true}, "--read-only=false")
	fp := &fakeProposals{}
	e.s.proposals = fp
	const cm = "/api/object/_/v1/configmaps/default/cm"
	body := applyBody(cmYAML + "  mode: owned-by-other\n")
	hdr := map[string]string{proposalHeader: proposalID}

	w := e.doWith("PUT", cm, body, hdr)
	if w.Code != 409 || errorCode(t, w) != "apply_conflict" {
		t.Fatalf("conflict: %d %s", w.Code, w.Body)
	}
	if len(fp.finished) != 1 || fp.finished[0][0] != "conflict" {
		t.Fatalf("finish after a conflict: %q", fp.finished)
	}
	w = e.doWith("PUT", cm+"?force=true", body, hdr)
	if w.Code != 200 {
		t.Fatalf("forced: %d %s", w.Code, w.Body)
	}
	if len(fp.finished) != 2 || fp.finished[1][0] != "done" {
		t.Fatalf("finish after force: %q", fp.finished)
	}
	// Force changes how the cluster is asked, not what the proposal is.
	got := fp.begun()
	if len(got) != 2 || got[0].Force || !got[1].Force {
		t.Fatalf("force is not carried to the proposal: %+v", got)
	}
	got[1].Force = false
	if !reflect.DeepEqual(got[0], got[1]) {
		t.Fatalf("executed differs with force: %+v", got)
	}

	// Another refusal still ends the proposal as failed.
	fp2 := &fakeProposals{}
	e.s.proposals = fp2
	if w = e.doWith("PUT", cm, applyBody(cmYAML+"  x: stale-uid\n"), hdr); w.Code != 409 || errorCode(t, w) != "conflict" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	if len(fp2.finished) != 1 || fp2.finished[0][0] != "failed" {
		t.Fatalf("finish after another 409: %q", fp2.finished)
	}
}

func TestAIRenameConversation(t *testing.T) {
	svc := newTestService(t, testAIConfig(t, ""), &audit.Recorder{})
	e := newAIEnv(t, svc, &writeAuth{stepUp: true}, nil)
	conv := startConversation(t, svc, alice)
	other := startConversation(t, svc, kube.Identity{Username: "bob", Groups: []string{"k9w:editor"}})
	body := `{"title":"  Renamed  "}`

	if w := e.do("PATCH", "/api/ai/conversations/"+conv, body, false); w.Code != 403 || errorCode(t, w) != "csrf_failed" {
		t.Fatalf("without token: %d %s", w.Code, w.Body)
	}
	w := e.do("PATCH", "/api/ai/conversations/"+conv, body, true)
	var sum ai.Summary
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &sum) != nil || sum.ID != conv || sum.Title != "Renamed" {
		t.Fatalf("rename: %d %s", w.Code, w.Body)
	}
	w = e.do("GET", "/api/ai/conversations", "", false)
	var list struct{ Conversations []ai.Summary }
	if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list.Conversations) != 1 || list.Conversations[0].Title != "Renamed" {
		t.Fatalf("list: %d %s", w.Code, w.Body)
	}
	// Another user's id and unknown ids are 404 and change nothing.
	for _, id := range []string{other, "zz", "0123456789abcdef0123456789abcdef"} {
		if w = e.do("PATCH", "/api/ai/conversations/"+id, body, true); w.Code != 404 || errorCode(t, w) != "not_found" {
			t.Fatalf("PATCH %s: %d %s", id, w.Code, w.Body)
		}
	}
	// Bad bodies and titles.
	for _, b := range []string{``, `{}`, `{"title":""}`, `{"title":"  "}`, `{"title":"a\u0000b"}`, `{"title":"` + strings.Repeat("x", 81) + `"}`,
		`{"title":"ok","x":1}`, `{"title":"ok"}{}`, `[]`} {
		if w = e.do("PATCH", "/api/ai/conversations/"+conv, b, true); w.Code != 400 {
			t.Fatalf("PATCH %q: %d %s", b, w.Code, w.Body)
		}
	}
	if w = e.do("GET", "/api/ai/conversations", "", false); !strings.Contains(w.Body.String(), `"Renamed"`) {
		t.Fatalf("title changed by a bad request: %s", w.Body)
	}
	// Delete then rename: gone.
	if w = e.do("DELETE", "/api/ai/conversations/"+conv, "", true); w.Code != 204 {
		t.Fatal(w.Code)
	}
	if w = e.do("PATCH", "/api/ai/conversations/"+conv, body, true); w.Code != 404 {
		t.Fatalf("rename after delete: %d", w.Code)
	}
}
