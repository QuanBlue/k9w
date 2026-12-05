package ai

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

func TestC4AIB_DeniedRefusesTooManyRollbackObjects(t *testing.T) {
	e := newEnv(t, func(_ *Config, o *Options) {
		o.Can = func(context.Context, kube.Identity, kube.Access) (bool, error) { return true, nil }
	})
	got := e.svc.denied(context.Background(), idAlice, Card{Kind: ActionHelmRollback, Namespace: "prod"}, make([]kube.Access, maxRollbackAccess+1))
	if !strings.Contains(got, "too many objects") {
		t.Errorf("%q", got)
	}
}

func TestC4AIB_WriteAccessOfAnUnparsableGVR(t *testing.T) {
	if got := writeAccess(Card{Kind: ActionScale, GVR: "not a gvr"}); got != nil {
		t.Errorf("%v", got)
	}
}

func TestC4AIB_HelmCardProblems(t *testing.T) {
	ctx := context.Background()
	act := Action{Kind: ActionHelmRollback, Namespace: "prod", Name: "rel", Revision: 2}
	hist := func(context.Context, string, string) ([]kube.HelmInfo, error) {
		return []kube.HelmInfo{helmInfo("prod", "rel", 1), helmInfo("prod", "rel", 2), helmInfo("prod", "rel", 3)}, nil
	}
	// A release with no history does not exist.
	e := newEnv(t)
	e.rd.helmHist = func(context.Context, string, string) ([]kube.HelmInfo, error) { return nil, nil }
	var card Card
	if _, problem := e.svc.helmCard(ctx, e.rd, act, &card); problem != "" || card.Blocked != "the release does not exist" || !card.TypeName {
		t.Errorf("%q %+v", problem, card)
	}
	// Manifests that cannot be read stop the proposal: it cannot be checked.
	e.rd.helmHist = hist
	e.rd.helmGet = func(context.Context, string, string, int) (*kube.HelmRelease, error) { return nil, errors.New("boom") }
	if _, problem := e.svc.helmCard(ctx, e.rd, act, &Card{}); !strings.Contains(problem, "could not be read to check the rollback") {
		t.Errorf("%q", problem)
	}
}

func TestC4AIB_ObjectCardInputs(t *testing.T) {
	ctx := context.Background()
	e := newEnv(t)
	if p := e.svc.objectCard(ctx, e.rd, Action{Kind: ActionDelete, GVR: "x/y/z/w"}, &Card{}); !strings.Contains(p, "gvr is not valid") {
		t.Errorf("bad gvr: %q", p)
	}
	e.rd.lookup = func(context.Context, kube.GVR) (kube.APIResource, bool, error) {
		return kube.APIResource{}, false, errors.New("discovery down")
	}
	if p := e.svc.objectCard(ctx, e.rd, Action{Kind: ActionDelete, GVR: "v1/pods", Namespace: "default", Name: "p"}, &Card{}); !strings.Contains(p, "could not be checked right now") {
		t.Errorf("lookup error: %q", p)
	}
}

func TestC4AIB_ScaleCardCountsOutOfRange(t *testing.T) {
	for name, replicas := range map[string]float64{"negative": -1, "huge": 3e9} {
		var card Card
		scaleCard(Action{Kind: ActionScale}, kube.APIResource{Scalable: true}, kube.Object{"spec": map[string]any{"replicas": replicas}}, &card)
		if card.Blocked != "this object cannot be scaled" || card.ReplicasFrom != nil {
			t.Errorf("%s: %+v", name, card)
		}
	}
}

func TestC4AIB_IntValueTypes(t *testing.T) {
	for _, c := range []struct {
		v    any
		want int64
		ok   bool
	}{
		{float64(3), 3, true}, {float64(3.5), 3, false}, {int(4), 4, true}, {int32(5), 5, true}, {int64(6), 6, true}, {"7", 0, false},
	} {
		if got, ok := intValue(c.v); got != c.want || ok != c.ok {
			t.Errorf("intValue(%#v) = %d %v", c.v, got, ok)
		}
	}
}

func TestC4AIB_DeepCopyFailures(t *testing.T) {
	if _, err := deepCopy(kube.Object{"c": make(chan int)}); err == nil {
		t.Error("a value that is not JSON was copied")
	}
	// Deeper than the JSON decoder reads: encoding works, decoding does not.
	var deep any = "x"
	for range 10100 {
		deep = []any{deep}
	}
	if _, err := deepCopy(kube.Object{"deep": deep}); err == nil {
		t.Error("a document nested too deep was copied")
	}
}

func c4aibConfigMap(extra map[string]any) kube.Object {
	o := kube.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "cm", "namespace": "default"}}
	for k, v := range extra {
		o[k] = v
	}
	return o
}

func TestC4AIB_ApplyCardRendering(t *testing.T) {
	gvr := kube.GVR{Version: "v1", Resource: "configmaps"}
	res := kube.APIResource{Version: "v1", Resource: "configmaps", Kind: "ConfigMap", Namespaced: true}
	apply := func(live kube.Object, yamlText string) Card {
		card := Card{Namespace: "default", Name: "cm", GVR: "v1/configmaps"}
		applyCard(Action{Kind: ActionApply, Name: "cm", YAML: yamlText}, gvr, res, live, &card)
		return card
	}
	doc := func(data string) string {
		return "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: cm\n  namespace: default\ndata:\n  k: " + data + "\n"
	}

	// A live object that is not JSON cannot be shown as it is.
	if c := apply(c4aibConfigMap(map[string]any{"bad": make(chan int)}), doc("v")); c.Blocked != "the object could not be read from the cluster" {
		t.Errorf("unreadable live object: %+v", c)
	}
	// A live object with a key too long for YAML cannot be rendered.
	long := strings.Repeat("k", 2000)
	if c := apply(c4aibConfigMap(map[string]any{"data": map[string]any{long: "x"}}), doc("v")); c.Blocked != "the YAML could not be rendered" {
		t.Errorf("unrenderable live object: %q", c.Blocked)
	}
	// A proposal over the size of the apply endpoint is blocked.
	if c := apply(c4aibConfigMap(nil), doc(strings.Repeat("a", maxCardYAML+10))); c.Blocked != "the YAML is too large" {
		t.Errorf("too large: %q", c.Blocked)
	}
}

func TestC4AIB_WorkloadsAndPodSpecs(t *testing.T) {
	pod := func(spec map[string]any) map[string]any { return map[string]any{"spec": spec} }
	if podSpecOf(pod(map[string]any{"containers": []any{}})) == nil {
		t.Error("a Pod holds its own spec")
	}
	cron := map[string]any{"spec": map[string]any{"jobTemplate": map[string]any{"spec": map[string]any{"template": map[string]any{"spec": map[string]any{"containers": []any{}}}}}}}
	if podSpecOf(cron) == nil {
		t.Error("a CronJob holds its pod spec in the job template")
	}
	if podSpecOf(map[string]any{"spec": map[string]any{"replicas": 1}}) != nil || podSpecOf(map[string]any{}) != nil {
		t.Error("other objects have no pod spec")
	}

	// Numbers are compared as they are.
	if !differs(1.0, 2.0) || differs(1.0, 1.0) || differs(nil, "") || differs(map[string]any{}, []any{}) {
		t.Error("differs")
	}

	live := pod(map[string]any{
		"containers": []any{map[string]any{"name": "app", "image": "a", "command": []any{"x"}, "args": []any{"x"}, "env": []any{map[string]any{"name": "A", "value": "1"}}, "securityContext": map[string]any{"runAsUser": 1.0}}},
	})
	proposed := pod(map[string]any{
		"securityContext": map[string]any{"fsGroup": 5.0},
		"containers": []any{
			"not a container",
			map[string]any{"name": "app", "image": "b", "command": []any{"y"}, "args": []any{"y"}, "env": []any{map[string]any{"name": "A", "value": "2"}}, "securityContext": map[string]any{"runAsUser": 2.0}},
			map[string]any{"name": "extra", "image": "c"},
		},
	})
	got := workloadChange(live, proposed)
	if !strings.HasPrefix(got, "high risk: changes the pod securityContext, image of container app, command of container app, args of container app, env of container app, securityContext of container app, more") {
		t.Errorf("%q", got)
	}
	if strings.Contains(got, "extra") {
		t.Errorf("only six changes are named: %q", got)
	}
}

func TestC4AIB_TargetMismatchNamespaceMustBeAString(t *testing.T) {
	obj := kube.Object{"apiVersion": "v1", "kind": "ConfigMap", "metadata": map[string]any{"name": "cm", "namespace": 5.0}}
	got := targetMismatch(obj, nil, kube.GVR{Version: "v1", Resource: "configmaps"}, kube.APIResource{Kind: "ConfigMap"}, "default", "cm")
	if got != "the YAML does not match the object: namespace is not a string" {
		t.Errorf("%q", got)
	}
}

func TestC4AIB_DecisionWithoutDetailAndShortIDs(t *testing.T) {
	p := &pending{used: true, finished: true, execOutcome: OutcomeFailed}
	text, outcome := p.decision(time.Now(), "", "")
	if outcome != OutcomeFailed || text != failedText("no detail was given") {
		t.Errorf("%q %q", outcome, text)
	}
	if shortID("abc") != "abc" || shortID("0123456789abcdef") != "0123456789ab" {
		t.Error("shortID")
	}
}

// ---- BeginProposal over a store ----

// c4aibLoadFails is a shard whose reads fail while fail is set.
type c4aibLoadFails struct {
	store.Backend
	fail atomic.Bool
}

func (b *c4aibLoadFails) Load(ctx context.Context) (store.Snapshot, error) {
	if b.fail.Load() {
		return store.Snapshot{}, errors.New("the API server cannot be reached")
	}
	return b.Backend.Load(ctx)
}

func TestC4AIB_BeginProposalGivesUpWhenTheConversationKeepsChanging(t *testing.T) {
	a, b, _ := replicas(t)
	for _, e := range []*env{a, b} {
		e.put("apps/v1/deployments", "default", "web", deployment(3))
	}
	card, conv := a.proposal(actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))
	a.flush()
	var writes int
	testHookProposalSave = func() {
		// Replica a saves its copy after every read of b: b's compare-and-swap
		// loses each time.
		writes++
		c := a.cached(conv)
		a.svc.mu.Lock()
		c.dirty = true
		c.gen++
		a.svc.mu.Unlock()
		a.flush()
	}
	t.Cleanup(func() { testHookProposalSave = nil })
	if _, err := b.svc.BeginProposal(idAlice, card.ID, exOf(card)); !errors.Is(err, errUnknownProposal) {
		t.Fatalf("err = %v", err)
	}
	if writes != proposalAttempts {
		t.Errorf("tried %d times, want %d", writes, proposalAttempts)
	}
	// Nothing was used: once the writes stop, the proposal can begin.
	testHookProposalSave = nil
	if _, err := b.svc.BeginProposal(idAlice, card.ID, exOf(card)); err != nil {
		t.Errorf("begin after the contention: %v", err)
	}
}

func TestC4AIB_BeginProposalWhenTheStoredProposalCannotBeRead(t *testing.T) {
	shards := make([]store.Backend, store.ConvShards)
	loads := make([]*c4aibLoadFails, store.ConvShards)
	for i := range shards {
		loads[i] = &c4aibLoadFails{Backend: store.NewMemoryBackend()}
		shards[i] = loads[i]
	}
	key := convKey()
	a, b := newEnv(t), newEnv(t)
	b.clk = a.clk
	b.svc.now = a.clk.Now
	a.svc.SetConversations(newTestConvStore(t, shards, key, a.clk.Now))
	b.svc.SetConversations(newTestConvStore(t, shards, key, a.clk.Now))
	a.put("apps/v1/deployments", "default", "web", deployment(3))
	card, _ := a.proposal(actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))
	a.flush()
	for _, l := range loads {
		l.fail.Store(true)
	}
	if _, err := b.svc.BeginProposal(idAlice, card.ID, exOf(card)); !errors.Is(err, errUnknownProposal) {
		t.Errorf("err = %v", err)
	}
}

func TestC4AIB_FinishKeepsTheOutcomeWhenTheStoreCannotBeWritten(t *testing.T) {
	a, _, fs := flakyReplicas(t)
	a.put("apps/v1/deployments", "default", "web", deployment(3))
	card, conv := a.proposal(actionJSON("scale", "apps/v1/deployments", "default", "web", `"replicas":5`))
	a.flush()
	finish, err := a.svc.BeginProposal(idAlice, card.ID, exOf(card))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range fs {
		f.fail.Store(true)
	}
	finish("done", "")
	for _, f := range fs {
		f.fail.Store(false)
	}
	// The outcome is held in memory: the model is told it was done.
	wantShape(t, a.result(conv, card, OutcomeDone, ""), "conv text done:answer")
	res := lastMsg(a.prov.req(1)).ToolResults
	if len(res) != 1 || res[0].Content != "The person confirmed. The action was carried out successfully." {
		t.Errorf("%+v", res)
	}
}
