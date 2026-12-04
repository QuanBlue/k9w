package protect

import (
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// A k9w cluster admin is refused kube-system and the protected namespaces on
// any cluster, reads included, and every write of RBAC, admission and other
// cluster-scoped objects, whether or not namespaces are protected.
func TestScopedAdmin(t *testing.T) {
	scoped := kube.Identity{Username: "pat", Groups: []string{kube.ClusterAdminGroup}, Member: []string{}, Cluster: "prod"}
	both := kube.Identity{Username: "root", Groups: []string{kube.ClusterAdminGroup}, Member: []string{kube.AdminGroup}, Cluster: "prod"}
	remoteEditor := kube.Identity{Username: "e", Groups: []string{"k9w:editor"}, Member: []string{}, Cluster: "prod"}
	nodes := kube.GVR{Version: "v1", Resource: "nodes"}
	crds := kube.GVR{Group: "apiextensions.k8s.io", Version: "v1", Resource: "customresourcedefinitions"}
	roles := kube.GVR{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}
	for _, p := range []*Policy{New(nil), New([]string{"k9w"})} {
		if !ScopedAdmin(scoped) || ScopedAdmin(both) || ScopedAdmin(remoteEditor) || ScopedAdmin(admin) {
			t.Fatal("ScopedAdmin")
		}
		if !p.Applies(scoped) || p.Applies(both) || p.Applies(remoteEditor) && !p.Enabled() {
			t.Fatal("Applies")
		}
		for _, tt := range []struct {
			gvr       kube.GVR
			ns, name  string
			write     bool
			deny      bool
			protected bool
		}{
			{pods, "kube-system", "x", false, true, false},
			{pods, "kube-system", "x", true, true, false},
			{pods, "k9w", "x", false, true, true},
			{pods, "dev", "x", false, false, false},
			{pods, "dev", "x", true, false, false},
			{nsGVR, "", "kube-system", false, true, false},
			{nsGVR, "", "dev", false, false, false},
			{nsGVR, "", "dev", true, true, false},
			{nodes, "", "n1", false, false, false},
			{nodes, "", "n1", true, true, false},
			{crds, "", "x.example.com", true, true, false},
			{crb, "", "x", true, true, false},
			{roles, "dev", "x", true, true, false},
			{roles, "dev", "x", false, false, false},
			{mwc, "", "x", true, true, false},
			{vap, "", "x", true, true, false},
		} {
			want := tt.deny && (!tt.protected || p.Enabled())
			if got := p.Target(scoped, tt.gvr, tt.ns, tt.name, tt.write) != ""; got != want {
				t.Errorf("enabled=%v %v %s/%s write=%v: denied %v, want %v", p.Enabled(), tt.gvr, tt.ns, tt.name, tt.write, got, want)
			}
			// A super-admin in the cluster admin role group passes.
			if tt.gvr == pods && p.Target(both, tt.gvr, tt.ns, tt.name, tt.write) != "" {
				t.Errorf("super-admin refused %s", tt.ns)
			}
		}
		if _, denied := p.Denied(scoped, "kube-system"); !denied {
			t.Error("Denied kube-system")
		}
		if _, denied := p.Denied(remoteEditor, "kube-system"); denied {
			t.Error("an editor is refused kube-system")
		}
		want := []string{"default", "dev", "k9w"}
		if p.Enabled() {
			want = []string{"default", "dev"}
		}
		if got := p.Visible(scoped, []string{"default", "dev", "k9w", "kube-system"}); !slices.Equal(got, want) {
			t.Errorf("visible %v", got)
		}
		if h := p.Hidden(scoped, pods); h == nil || !h("kube-system", "x") || h("dev", "x") {
			t.Error("Hidden rows")
		}
		if h := p.Hidden(scoped, nsGVR); h == nil || !h("", "kube-system") || h("", "dev") {
			t.Error("Hidden namespaces")
		}
		if h := p.HiddenNamespace(scoped); h == nil || !h("kube-system") {
			t.Error("HiddenNamespace")
		}
		pv := kube.Object{"spec": map[string]any{"claimRef": map[string]any{"namespace": "kube-system"}}}
		if !p.HiddenObject(scoped, kube.PVsGVR, pv) || p.HiddenObject(both, kube.PVsGVR, pv) {
			t.Error("HiddenObject")
		}
	}
}
