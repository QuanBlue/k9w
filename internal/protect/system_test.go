package protect

import (
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Pentest 2026-12-14 F1: an editor read ConfigMaps and logs of kube-system.
// With the system namespaces rule, only super-admins reach kube-system,
// kube-public and kube-node-lease, on every cluster.
func TestSystemNamespacesRefusedToNonSuperAdmins(t *testing.T) {
	p := New(nil).WithSystemNamespaces(true)
	editor := kube.Identity{Username: "e", Groups: []string{"k9w:editor"}, Member: []string{"devs"}, Cluster: "remote"}
	viewer := kube.Identity{Username: "v", Groups: []string{"k9w:viewer"}, Member: []string{"devs"}}
	wideAdmin := kube.Identity{Username: "a", Groups: []string{"k9w:admin"}, Member: []string{"ops"}}
	super := kube.Identity{Username: "s", Groups: []string{"k9w:admin"}, Member: []string{kube.AdminGroup}}
	for _, id := range []kube.Identity{editor, viewer, wideAdmin} {
		if !p.Applies(id) {
			t.Fatalf("%s: policy does not apply", id.Username)
		}
		for _, ns := range SystemNamespaces {
			if _, denied := p.Denied(id, ns); !denied {
				t.Errorf("%s may reach %s", id.Username, ns)
			}
			if !p.SystemOnly(id, ns) {
				t.Errorf("%s/%s: SystemOnly = false", id.Username, ns)
			}
		}
		if _, denied := p.Denied(id, "dms4-qa"); denied {
			t.Errorf("%s refused an ordinary namespace", id.Username)
		}
		if got := p.Visible(id, []string{"default", "kube-system", "kube-public", "kube-node-lease", "web"}); len(got) != 2 {
			t.Errorf("%s sees %v", id.Username, got)
		}
	}
	if _, denied := p.Denied(super, "kube-system"); denied || p.Applies(super) {
		t.Fatal("a super-admin is refused kube-system")
	}

	// A cluster admin was already refused kube-system: that is not "system only".
	scoped := kube.Identity{Username: "c", Groups: []string{kube.ClusterAdminGroup}, Member: []string{"ops"}}
	if _, denied := p.Denied(scoped, "kube-public"); !denied || p.SystemOnly(scoped, "kube-system") || !p.SystemOnly(scoped, "kube-public") {
		t.Fatal("cluster admin system namespaces")
	}

	// Off: Kubernetes RBAC decides, as before.
	off := New(nil).WithSystemNamespaces(false)
	if off.Applies(editor) {
		t.Fatal("policy applies with nothing protected")
	}
	if _, denied := off.Denied(editor, "kube-system"); denied {
		t.Fatal("kube-system refused with the rule off")
	}
}
