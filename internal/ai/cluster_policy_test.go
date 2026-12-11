package ai

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestClusterPolicyEnforcement(t *testing.T) {
	yamlCfg := `
providers:
  - id: p1
    type: openai
    apiKeyEnv: K1
    allowUserKeys: true
    models:
      - {id: m1, label: Model 1}
      - {id: m2, label: Model 2}
allowedGroups: [k9w:editor]
`
	cfg, err := ParseConfig([]byte(yamlCfg), func(k string) string {
		if k == "K1" {
			return "sk-shared-1234567890"
		}
		return ""
	}, func(string) ([]byte, error) { return nil, errors.New("no file") })
	if err != nil {
		t.Fatal(err)
	}
	cfg.Providers = append(cfg.Providers, ProviderConfig{
		ID:            "p2",
		Type:          "anthropic",
		AllowUserKeys: true,
		Models:        []ModelConfig{{ID: "m3", Label: "Model 3"}},
	})
	svc, err := NewService(Options{
		Config:      cfg,
		Reader:      func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
		NewProvider: func(*ProviderConfig) (Provider, error) { return simpleProvider{"ok"}, nil },
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	mode := map[string]string{}
	models := map[string][]string{}
	svc.SetClusterPolicy(func(cluster string) (string, []string) {
		m, ok := mode[cluster]
		if !ok {
			return "all", nil
		}
		return m, models[cluster]
	})

	idProd := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}, Cluster: "prod"}
	idOff := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}, Cluster: "offcluster"}
	idDefault := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}, Cluster: ""}

	mode["prod"] = "selected"
	models["prod"] = []string{"p1/m2"}
	mode["offcluster"] = "off"

	if len(svc.ConfiguredModels()) != 3 {
		t.Fatalf("ConfiguredModels = %d, want 3", len(svc.ConfiguredModels()))
	}
	if !svc.Allowed(idDefault) || !svc.Allowed(idProd) || svc.Allowed(idOff) {
		t.Fatalf("Allowed flags mismatch: default=%v prod=%v off=%v", svc.Allowed(idDefault), svc.Allowed(idProd), svc.Allowed(idOff))
	}
	info, err := svc.Info(idProd)
	if err != nil {
		t.Fatal(err)
	}
	if len(info.Models) != 1 || info.Models[0].Ref != "p1/m2" {
		t.Fatalf("prod Info = %+v", info)
	}
	if _, err := svc.Info(idOff); err != ErrNotAllowed {
		t.Fatalf("expected ErrNotAllowed on offcluster, got %v", err)
	}
	// Selecting only p2/m3 (empty key) leaves no usable shared model when user has no personal key.
	models["prod"] = []string{"p2/m3"}
	info2, err := svc.Info(idProd)
	if err != nil || len(info2.Models) != 1 || info2.Models[0].Ref != "p2/m3" {
		t.Fatalf("prod Info2 = %+v, err=%v", info2, err)
	}
	if usable := svc.UsableModelsFor("alice", "prod"); len(usable) != 0 {
		t.Fatalf("expected no usable shared models on prod without p2 key, got %v", usable)
	}

	models["prod"] = []string{"p1/m2"}
	if got := svc.UsableModelsFor("alice", "prod"); !slices.Equal(got, []string{"p1/m2"}) {
		t.Fatalf("UsableModelsFor = %v", got)
	}
	if got := svc.UsableModelsFor("alice", "offcluster"); len(got) != 0 {
		t.Fatalf("offcluster UsableModelsFor = %v", got)
	}

	// Enforce cluster policy in turn.begin and admitLocked (even if personal key would work).
	turnDenied := func(id kube.Identity, reqModel string) string {
		var evDone Event
		em := &emitter{emit: func(ev Event) bool {
			if ev.Ev == EvDone {
				evDone = ev
			}
			return true
		}}
		tr := &turn{s: svc, id: id, em: em}
		tr.key = id.Key()
		msg, _ := json.Marshal(ClientTurn{Model: reqModel, Kind: TurnAsk, Text: "hi"})
		tr.begin(context.Background(), msg)
		return evDone.Code
	}
	if c := turnDenied(idOff, "p1/m1"); c != "forbidden" {
		t.Fatalf("offcluster turn code = %q", c)
	}
	if c := turnDenied(idProd, "p1/m1"); c != "forbidden" {
		t.Fatalf("disallowed model turn code = %q", c)
	}

	// AskService refuses off clusters cleanly.
	ans := svc.AskService(context.Background(), ServiceQuestion{Identity: idOff, Text: "why down"})
	if ans.Text == "" || !svc.clusterOff("offcluster") {
		t.Fatalf("AskService off answer = %+v", ans)
	}

	// Unknown or empty cluster mode must fail closed everywhere.
	mode["corrupt"] = "bogus"
	idCorrupt := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}, Cluster: "corrupt"}
	if !svc.clusterOff("corrupt") || svc.modelAllowedOnCluster("corrupt", "p1/m1") || svc.ConfiguredFor("corrupt") || svc.Allowed(idCorrupt) {
		t.Fatalf("unknown mode failed open")
	}
	if _, err := svc.Info(idCorrupt); err != ErrNotAllowed {
		t.Fatalf("unknown mode Info = %v, want ErrNotAllowed", err)
	}
	if got := svc.UsableModelsFor("alice", "corrupt"); len(got) != 0 {
		t.Fatalf("unknown mode UsableModelsFor = %v", got)
	}
	if c := turnDenied(idCorrupt, "p1/m1"); c != "forbidden" {
		t.Fatalf("unknown mode turn = %q", c)
	}

	// ConfiguredFor reflects selected models (including when none match global config).
	mode["empty-sel"] = "selected"
	models["empty-sel"] = []string{"gone/model"}
	if svc.ConfiguredFor("empty-sel") {
		t.Fatalf("ConfiguredFor should be false when no selected model exists")
	}
	if !svc.ConfiguredFor("prod") || !svc.ConfiguredFor("default") || svc.ConfiguredFor("offcluster") {
		t.Fatalf("ConfiguredFor mismatch: prod=%v default=%v off=%v", svc.ConfiguredFor("prod"), svc.ConfiguredFor("default"), svc.ConfiguredFor("offcluster"))
	}
}

type stepProvider struct {
	onCall func(ctx context.Context, req Request) (*Response, error)
}

func (p stepProvider) Complete(ctx context.Context, req Request, _ func(string)) (*Response, error) {
	return p.onCall(ctx, req)
}

func TestClusterPolicyOpenConversationsProposalsAndSwitching(t *testing.T) {
	yamlCfg := `
providers:
  - id: p1
    type: openai
    apiKeyEnv: K1
    models:
      - {id: m1, label: Model 1}
      - {id: m2, label: Model 2}
allowedGroups: [k9w:editor]
`
	cfg, err := ParseConfig([]byte(yamlCfg), func(k string) string {
		if k == "K1" {
			return "sk-shared-1234567890"
		}
		return ""
	}, func(string) ([]byte, error) { return nil, errors.New("no file") })
	if err != nil {
		t.Fatal(err)
	}
	globalOn := true
	mode := map[string]string{"default": "all", "prod": "all"}
	models := map[string][]string{}
	var seenTools []string
	var callNum int
	var onFirstCall func()
	svc, err := NewService(Options{
		Config:    cfg,
		EnabledFn: func() bool { return globalOn },
		Reader:    func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
		NewProvider: func(*ProviderConfig) (Provider, error) {
			return stepProvider{onCall: func(ctx context.Context, req Request) (*Response, error) {
				callNum++
				seenTools = nil
				for _, td := range req.Tools {
					seenTools = append(seenTools, td.Name)
				}
				if onFirstCall != nil {
					fn := onFirstCall
					onFirstCall = nil
					fn()
				}
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				default:
				}
				if callNum == 1 && len(req.Messages) == 1 && req.Messages[0].Text == "loop-tool" {
					return &Response{
						Message: Message{
							Role:      RoleAssistant,
							ToolCalls: []ToolCall{{ID: "tc1", Name: ToolListKinds, Input: json.RawMessage(`{}`)}},
						},
						Stop: StopToolUse,
					}, nil
				}
				return &Response{Message: Message{Role: RoleAssistant, Text: "done"}, Stop: StopEnd}, nil
			}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svc.Close()

	svc.SetClusterPolicy(func(cluster string) (string, []string) {
		return mode[cluster], models[cluster]
	})
	rsOn := map[string]bool{"default": true, "prod": false}
	svc.SetRightSizingFor(func(cluster string) RightSizingFunc {
		if !rsOn[cluster] {
			return nil
		}
		return func(context.Context, kube.GVR, kube.Object) (string, error) { return "rs ok", nil }
	})

	idDefault := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}, Cluster: ""}
	idProd := kube.Identity{Username: "alice", Groups: []string{"k9w:editor"}, Cluster: "prod"}

	runTurn := func(id kube.Identity, ct ClientTurn) (convID string, done Event) {
		msg, _ := json.Marshal(ct)
		svc.Turn(context.Background(), id, netipAddr(), msg, func(ev Event) bool {
			if ev.Ev == EvConv {
				convID = ev.Conv
			}
			if ev.Ev == EvDone {
				done = ev
			}
			return true
		})
		return convID, done
	}

	// 1. Right-sizing tool is offered on default (rsOn=true), omitted on prod (rsOn=false).
	convDef, done := runTurn(idDefault, ClientTurn{Model: "p1/m1", Kind: TurnAsk, Text: "hello"})
	if done.End != EndAnswer || convDef == "" {
		t.Fatalf("default turn = (%q, %+v)", convDef, done)
	}
	if !slices.Contains(seenTools, ToolRightSizing) {
		t.Fatalf("expected rightsizing tool on default, got %v", seenTools)
	}
	convProd, done := runTurn(idProd, ClientTurn{Model: "p1/m1", Kind: TurnAsk, Text: "hello prod"})
	if done.End != EndAnswer || convProd == "" {
		t.Fatalf("prod turn = (%q, %+v)", convProd, done)
	}
	if slices.Contains(seenTools, ToolRightSizing) {
		t.Fatalf("unexpected rightsizing tool on prod when rsOn=false: %v", seenTools)
	}

	// 2. Changing cluster inside an open conversation is refused.
	_, done = runTurn(idProd, ClientTurn{Conv: convDef, Kind: TurnAsk, Text: "cross cluster"})
	if done.Code != "not_found" {
		t.Fatalf("cross-cluster conv continuation code = %q, want not_found", done.Code)
	}

	// 3. Open conversation on prod with p1/m1: switching prod to selected=[p1/m2] refuses follow-up (even with empty model).
	mode["prod"] = "selected"
	models["prod"] = []string{"p1/m2"}
	_, done = runTurn(idProd, ClientTurn{Conv: convProd, Kind: TurnAsk, Text: "follow up"})
	if done.Code != "forbidden" {
		t.Fatalf("open conv after model removed code = %q, want forbidden", done.Code)
	}

	// 4. Open pending proposal on prod is refused when model is disallowed or cluster/global AI is off.
	cardID := "deadbeef01"
	svc.mu.Lock()
	svc.convs[convProd].pend = &pending{
		kind:    "proposal",
		expires: svc.now().Add(time.Hour),
		card:    Card{ID: cardID, Kind: ActionRestart, GVR: "apps/v1/deployments", Namespace: "default", Name: "web", Executable: true},
	}
	svc.mu.Unlock()
	ex := Executed{Kind: ActionRestart, GVR: "apps/v1/deployments", Namespace: "default", Name: "web"}
	// Model p1/m1 is disallowed on prod -> proposal refused.
	if _, err := svc.BeginProposal(idProd, cardID, ex); err == nil {
		t.Fatalf("expected BeginProposal refused when model disallowed on cluster")
	}
	// Wrong cluster (default) -> proposal refused.
	if _, err := svc.BeginProposal(idDefault, cardID, ex); err == nil {
		t.Fatalf("expected BeginProposal refused from another cluster")
	}
	// Cluster off -> proposal refused.
	mode["prod"] = "off"
	if _, err := svc.BeginProposal(idProd, cardID, ex); err == nil {
		t.Fatalf("expected BeginProposal refused when cluster AI off")
	}
	// Global off -> proposal refused.
	mode["prod"] = "all"
	globalOn = false
	if _, err := svc.BeginProposal(idProd, cardID, ex); err == nil {
		t.Fatalf("expected BeginProposal refused when global AI off")
	}
	if got := svc.UsableModelsFor("alice", "prod"); len(got) != 0 {
		t.Fatalf("UsableModelsFor while global off = %v", got)
	}
	if ans := svc.AskService(context.Background(), ServiceQuestion{Identity: idProd, Text: "hi"}); ans.Text != noteOff {
		t.Fatalf("AskService while global off = %+v", ans)
	}
	globalOn = true

	// 5. StopClusterTurns cancels running turn on prod when policy turns off or removes model, leaving default alone.
	started := make(chan struct{})
	release := make(chan struct{})
	onFirstCall = func() {
		close(started)
		<-release
	}
	var prodDone Event
	doneCh := make(chan struct{})
	go func() {
		defer close(doneCh)
		_, prodDone = runTurn(idProd, ClientTurn{Model: "p1/m1", Kind: TurnAsk, Text: "running"})
	}()
	<-started
	mode["prod"] = "off"
	svc.StopClusterTurns("prod")
	close(release)
	<-doneCh
	if prodDone.End != EndStopped {
		t.Fatalf("StopClusterTurns end = %+v, want stopped", prodDone)
	}

	// 6. loop() re-checks policy on subsequent iterations (multi-replica case).
	mode["prod"] = "all"
	callNum = 0
	onFirstCall = func() {
		// Policy changes mid-turn before the second loop iteration.
		mode["prod"] = "selected"
		models["prod"] = []string{"p1/m2"}
	}
	_, done = runTurn(idProd, ClientTurn{Model: "p1/m1", Kind: TurnAsk, Text: "loop-tool"})
	if done.Code != "forbidden" {
		t.Fatalf("mid-turn policy change (model removed) = %+v, want forbidden", done)
	}

	mode["prod"] = "all"
	callNum = 0
	onFirstCall = func() { mode["prod"] = "off" }
	_, done = runTurn(idProd, ClientTurn{Model: "p1/m1", Kind: TurnAsk, Text: "loop-tool"})
	if done.Code != "forbidden" {
		t.Fatalf("mid-turn policy change (cluster off) = %+v, want forbidden", done)
	}

	mode["prod"] = "all"
	callNum = 0
	onFirstCall = func() { globalOn = false }
	_, done = runTurn(idProd, ClientTurn{Model: "p1/m1", Kind: TurnAsk, Text: "loop-tool"})
	if done.Code != "forbidden" {
		t.Fatalf("mid-turn policy change (global off) = %+v, want forbidden", done)
	}
	globalOn = true
	// 7. StopClusterTurns ignores turns on other clusters; StopTurns stops all;
	// SetClusterPolicy(nil) and SetRightSizingFor(nil) reset hooks; admitLocked
	// enforces global and cluster switches under s.mu; Options.RightSizingFor works.
	started2 := make(chan struct{})
	release2 := make(chan struct{})
	onFirstCall = func() {
		close(started2)
		<-release2
	}
	doneCh2 := make(chan struct{})
	var defDone Event
	go func() {
		defer close(doneCh2)
		_, defDone = runTurn(idDefault, ClientTurn{Model: "p1/m1", Kind: TurnAsk, Text: "running-default"})
	}()
	<-started2
	// Stopping "prod" leaves "default" running (exercises continue branch).
	svc.StopClusterTurns("prod")
	// StopTurns stops every running turn.
	svc.StopTurns()
	close(release2)
	<-doneCh2
	if defDone.End != EndStopped {
		t.Fatalf("StopTurns end = %+v, want stopped", defDone)
	}

	// admitLocked race guards under s.mu.
	svc.mu.Lock()
	globalOn = false
	if rej, _, _ := (&turn{s: svc, id: idProd}).admitLocked(ClientTurn{Kind: TurnAsk, Model: "p1/m1"}, svc.now()); rej == nil || rej.code != "forbidden" {
		svc.mu.Unlock()
		t.Fatalf("admitLocked global off = %+v", rej)
	}
	globalOn = true
	mode["prod"] = "off"
	if rej, _, _ := (&turn{s: svc, id: idProd}).admitLocked(ClientTurn{Kind: TurnAsk, Model: "p1/m1"}, svc.now()); rej == nil || rej.code != "forbidden" {
		svc.mu.Unlock()
		t.Fatalf("admitLocked cluster off = %+v", rej)
	}
	svc.mu.Unlock()

	svc.SetClusterPolicy(nil)
	svc.SetRightSizingFor(nil)

	// Options.RightSizingFor (without SetRightSizingFor) enables the right-sizing tool.
	rsCalled := false
	svcRS, err := NewService(Options{
		Config: cfg,
		Reader: func(kube.Identity) (Reader, error) { return &fakeReader{}, nil },
		NewProvider: func(*ProviderConfig) (Provider, error) {
			return &policyTestProvider{fn: func(_ context.Context, req Request) (*Response, error) {
				for _, td := range req.Tools {
					if td.Name == ToolRightSizing {
						rsCalled = true
					}
				}
				return &Response{Message: Message{Role: RoleAssistant, Text: "ok"}, Stop: StopEnd}, nil
			}}, nil
		},
		RightSizingFor: func(cluster string) RightSizingFunc {
			return func(context.Context, kube.GVR, kube.Object) (string, error) { return "rs:" + cluster, nil }
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer svcRS.Close()
	rawRS, _ := json.Marshal(ClientTurn{Kind: TurnAsk, Model: "p1/m1", Text: "rs"})
	svcRS.Turn(context.Background(), idProd, netipAddr(), rawRS, func(Event) bool { return true })
	if !rsCalled {
		t.Fatal("Options.RightSizingFor did not enable right-sizing tool")
	}

	// PromSpec filter errors, query() applyFilter error, and non-Kube-status 403 via kube proxy.
	if _, err := NewPromEndpoint(nil, PromSpec{URL: "http://prom:9090", Filter: "bad="}, nil); err == nil {
		t.Fatal("expected NewPromEndpoint invalid filter error")
	}
	if _, err := CheckPromSpec(PromSpec{URL: "http://prom:9090", Filter: "bad="}); err == nil {
		t.Fatal("expected CheckPromSpec invalid filter error")
	}
	proxySrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("plain backend 403"))
	}))
	defer proxySrv.Close()
	ep, err := NewPromEndpoint(nil, PromSpec{
		URL:    proxySrv.URL + "/api/v1/namespaces/monitoring/services/prom:9090/proxy",
		Filter: `cluster="prod"`,
	}, proxySrv.Client())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ep.Query(context.Background(), "unclosed{"); err == nil {
		t.Fatal("expected query() filter injection error on invalid PromQL")
	}
	if _, err := ep.Query(context.Background(), "up"); err == nil || !strings.Contains(err.Error(), "HTTP 403") {
		t.Fatalf("expected non-Kube-status proxy 403 error, got %v", err)
	}
}

func netipAddr() netip.Addr { return netip.MustParseAddr("127.0.0.1") }

type policyTestProvider struct {
	fn func(context.Context, Request) (*Response, error)
}

func (p *policyTestProvider) Complete(ctx context.Context, req Request, _ func(string)) (*Response, error) {
	return p.fn(ctx, req)
}
