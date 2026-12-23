package traffic

import (
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestPodCounts(t *testing.T) {
	obj := func(spec, status map[string]any) kube.Object {
		o := kube.Object{"metadata": map[string]any{"namespace": "shop", "name": "web"}, "spec": spec}
		if status != nil {
			o["status"] = status
		}
		return o
	}
	for _, tc := range []struct {
		name           string
		kind           NodeKind
		obj            kube.Object
		ready, desired int
		none           bool
	}{
		{"ready", NodeDeployment, obj(map[string]any{"replicas": float64(3)}, map[string]any{"readyReplicas": float64(2)}), 2, 3, false},
		{"zeroes are omitted by the API", NodeStatefulSet, obj(map[string]any{}, map[string]any{}), 0, 1, false},
		{"scaled to 0", NodeDeployment, obj(map[string]any{"replicas": int64(0)}, map[string]any{}), 0, 0, false},
		{"daemonset", NodeDaemonSet, obj(nil, map[string]any{"numberReady": float64(4), "desiredNumberScheduled": float64(5)}), 4, 5, false},
		{"no status", NodeDeployment, obj(map[string]any{"replicas": float64(3)}, nil), 0, 0, true},
	} {
		w := ParseWorkload(tc.kind, tc.obj)
		if tc.none {
			if w.Ready != nil || w.Desired != nil {
				t.Errorf("%s: want no counts", tc.name)
			}
			continue
		}
		if w.Ready == nil || w.Desired == nil || *w.Ready != tc.ready || *w.Desired != tc.desired {
			t.Errorf("%s: got %v/%v, want %d/%d", tc.name, w.Ready, w.Desired, tc.ready, tc.desired)
		}
	}
	nodes := []Node{{ID: "Deployment/shop/web", Kind: NodeDeployment}, {ID: "External", Kind: NodeExternal}}
	one := 1
	withPods(nodes, []WorkloadInfo{{Kind: NodeDeployment, Namespace: "shop", Name: "web", Ready: &one, Desired: &one}})
	if nodes[0].Ready == nil || nodes[1].Ready != nil {
		t.Errorf("counts belong to the workload only: %+v", nodes)
	}
}
