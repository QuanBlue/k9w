package protect

import (
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestHiddenObjectVolumes(t *testing.T) {
	p := New([]string{"k9w"})
	viewer := kube.Identity{Username: "v", Groups: []string{"k9w:viewer"}}
	admin := kube.Identity{Username: "a", Groups: []string{kube.AdminGroup}}
	bound := kube.Object{"spec": map[string]any{"claimRef": map[string]any{"namespace": "k9w", "name": "data"}}}
	other := kube.Object{"spec": map[string]any{"claimRef": map[string]any{"namespace": "default", "name": "data"}}}
	if !p.HiddenObject(viewer, kube.PVsGVR, bound) {
		t.Fatal("a volume of a protected claim is shown")
	}
	if p.HiddenObject(admin, kube.PVsGVR, bound) || p.HiddenObject(viewer, kube.PVsGVR, other) || p.HiddenObject(viewer, kube.PVsGVR, kube.Object{}) {
		t.Fatal("hidden too much")
	}
	if p.HiddenObject(viewer, kube.GVR{Version: "v1", Resource: "configmaps"}, bound) {
		t.Fatal("only volumes are hidden by their claim")
	}
	remote := viewer
	remote.Cluster = "prod"
	if p.HiddenObject(remote, kube.PVsGVR, bound) {
		t.Fatal("a remote cluster's volume is hidden")
	}
}
