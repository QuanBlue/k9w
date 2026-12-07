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
