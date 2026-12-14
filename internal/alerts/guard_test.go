package alerts

import (
	"context"
	"io"
	"strings"
	"testing"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
)

// openReader allows everything, as the RBAC of an admin role would.
type openReader struct {
	ai.Reader
	calls []string
}

func (r *openReader) Lookup(_ context.Context, gvr kube.GVR) (kube.APIResource, bool, error) {
	return kube.APIResource{Namespaced: gvr.Resource != "nodes"}, true, nil
}
func (r *openReader) ListTable(_ context.Context, gvr kube.GVR, ns string, _ kube.Selectors, _ string) (*kube.Table, error) {
	r.calls = append(r.calls, "list "+gvr.Resource+" "+ns)
	return &kube.Table{}, nil
}
func (r *openReader) GetObject(_ context.Context, gvr kube.GVR, ns, name string) (kube.Object, error) {
	r.calls = append(r.calls, "get "+gvr.Resource+" "+ns+"/"+name)
	return nil, nil
}
func (r *openReader) Describe(_ context.Context, gvr kube.GVR, ns, name string) (string, error) {
	r.calls = append(r.calls, "describe "+gvr.Resource+" "+ns+"/"+name)
	return "ok", nil
}
func (r *openReader) Logs(_ context.Context, ns, pod string, _ kube.LogOptions) (io.ReadCloser, error) {
	r.calls = append(r.calls, "logs "+ns+"/"+pod)
	return io.NopCloser(strings.NewReader("")), nil
}

func TestGroupReaderNeverReadsSecrets(t *testing.T) {
	ctx := t.Context()
	secrets := kube.GVR{Version: "v1", Resource: "secrets"}
	inner := &openReader{}
	r := GuardReader(inner, nil)
	_, e1 := r.ListTable(ctx, secrets, "", kube.Selectors{}, "")
	_, e2 := r.GetObject(ctx, secrets, "a", "s")
	_, e3 := r.Describe(ctx, secrets, "a", "s")
	e4 := r.CanList(ctx, secrets, "a")
	_, e5 := r.HelmGet(ctx, "a", "rel", 0)
	_, e6 := r.RollbackAccess(ctx, "a", "rel", "1")
	for i, err := range []error{e1, e2, e3, e4, e5, e6} {
		if err == nil {
			t.Errorf("call %d allowed", i+1)
		}
	}
	if len(inner.calls) != 0 {
		t.Fatalf("reached the cluster: %v", inner.calls)
	}
	// Refusal reaches the AI model verbatim via GuardError (not "this user may not").
	tb := ai.NewToolbox(r, true)
	res, ev := tb.Run(ctx, ai.ToolCall{ID: "1", Name: ai.ToolGetYAML, Input: []byte(`{"gvr":"v1/secrets","namespace":"a","name":"s"}`)})
	if !res.IsError || ev.Note != "refused" {
		t.Fatalf("toolbox get secret: res=%+v ev=%+v", res, ev)
	}
	for _, want := range []string{"Secrets are never read in the Telegram group, whoever asks", "not about the person's account rights", "Do not suggest kubectl", "open k9w"} {
		if !strings.Contains(res.Content, want) {
			t.Errorf("guard refusal missing %q: %q", want, res.Content)
		}
	}
	if strings.Contains(res.Content, "this user may not") {
		t.Errorf("guard refusal turned into RBAC error: %q", res.Content)
	}
	// With PrivateSecrets enabled, the refusal mentions the private button and invokes OnSecretRefused
	// for named Secret reads (GetObject, Describe), not List/CanList/HelmGet.
	var refused []SecretRef
	rOn := GuardReaderWith(inner, GuardOptions{
		PrivateSecrets:  true,
		OnSecretRefused: func(ns, name string) { refused = append(refused, SecretRef{Namespace: ns, Name: name}) },
	})
	tbOn := ai.NewToolbox(rOn, true)
	resOn, _ := tbOn.Run(ctx, ai.ToolCall{ID: "2", Name: ai.ToolGetYAML, Input: []byte(`{"gvr":"v1/secrets","namespace":"a","name":"s"}`)})
	if !resOn.IsError || !strings.Contains(resOn.Content, "button to view the Secret privately") {
		t.Fatalf("privateSecrets on refusal: %+v", resOn)
	}
	_, _ = rOn.Describe(ctx, secrets, "b", "s2")
	_, _ = rOn.ListTable(ctx, secrets, "a", kube.Selectors{}, "")
	_ = rOn.CanList(ctx, secrets, "a")
	_, _ = rOn.HelmGet(ctx, "a", "rel", 1)
	if len(refused) != 2 || refused[0] != (SecretRef{"a", "s"}) || refused[1] != (SecretRef{"b", "s2"}) {
		t.Fatalf("OnSecretRefused = %+v", refused)
	}
	// PrivateChat guard uses private-chat wording for both PrivateSecrets off and on.
	rPrivOff := GuardReaderWith(inner, GuardOptions{PrivateChat: true, PrivateSecrets: false})
	if _, err := rPrivOff.GetObject(ctx, secrets, "a", "s"); err == nil || !strings.Contains(err.Error(), "open k9w") {
		t.Fatalf("private chat off: %v", err)
	}
	rPrivOn := GuardReaderWith(inner, GuardOptions{PrivateChat: true, PrivateSecrets: true})
	if _, err := rPrivOn.GetObject(ctx, secrets, "a", "s"); err == nil || !strings.Contains(err.Error(), "/secret") {
		t.Fatalf("private chat on: %v", err)
	}
	// GuardError.Error() returns its message.
	if e2.Error() != noSecretsOff {
		t.Fatalf("e2.Error() = %q, want %q", e2.Error(), noSecretsOff)
	}
}

func TestGroupReaderNamespaceScope(t *testing.T) {
	ctx := t.Context()
	pods := kube.GVR{Version: "v1", Resource: "pods"}
	nodes := kube.GVR{Version: "v1", Resource: "nodes"}
	namespaces := kube.GVR{Version: "v1", Resource: "namespaces"}
	inner := &openReader{}
	r := GuardReader(inner, []string{"web"})

	if _, err := r.GetObject(ctx, pods, "kube-system", "p"); err == nil {
		t.Error("get outside the scope")
	}
	if _, err := r.Logs(ctx, "kube-system", "p", kube.LogOptions{}); err == nil {
		t.Error("logs outside the scope")
	}
	if _, err := r.ListTable(ctx, pods, "kube-system", kube.Selectors{}, ""); err == nil {
		t.Error("list outside the scope")
	}
	if _, err := r.ListTable(ctx, nodes, "", kube.Selectors{}, ""); err == nil {
		t.Error("cluster-scoped list in a scoped group")
	}
	if _, err := r.GetObject(ctx, namespaces, "", "kube-system"); err == nil {
		t.Error("namespace outside the scope")
	}
	if _, err := r.NodeMetrics(ctx, kube.Selectors{}); err == nil {
		t.Error("node metrics in a scoped group")
	}
	if len(inner.calls) != 0 {
		t.Fatalf("reached the cluster: %v", inner.calls)
	}
	if _, err := r.GetObject(ctx, pods, "web", "p"); err != nil {
		t.Error(err)
	}
	if _, err := r.GetObject(ctx, namespaces, "", "web"); err != nil {
		t.Error(err)
	}
	if _, err := r.ListTable(ctx, pods, "", kube.Selectors{}, ""); err != nil {
		t.Error(err)
	}
}

type hidingReader struct {
	openReader
	hide func(kind, ns, name string) bool
}

func (h *hidingReader) HidesObject(kind, ns, name string) bool { return h.hide(kind, ns, name) }

func TestGroupReaderHidesObject(t *testing.T) {
	inner := &hidingReader{hide: func(kind, ns, name string) bool {
		return kind == "pods" && ns == "monitoring" && strings.HasPrefix(name, "k9w-")
	}}
	r := GuardReader(inner, []string{"monitoring"})
	h, ok := r.(interface {
		HidesObject(kind, ns, name string) bool
	})
	if !ok {
		t.Fatal("groupReader does not implement HidesObject")
	}
	if !h.HidesObject("pods", "monitoring", "k9w-abc") {
		t.Error("expected inner hidden pod to remain hidden")
	}
	if h.HidesObject("pods", "monitoring", "prometheus-0") {
		t.Error("expected non-hidden pod in allowed namespace to be visible")
	}
	if !h.HidesObject("pods", "kube-system", "coredns-1") {
		t.Error("expected pod outside group namespace scope to be hidden")
	}
}
