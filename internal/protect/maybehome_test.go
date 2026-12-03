package protect

import (
	"testing"

	"github.com/QuanBlue/k9w/internal/kube"
)

// authz-2 of assessment 1: a stored cluster that may be the one k9w runs in
// gets the protected namespaces too.
func TestMaybeHomeClustersAreProtected(t *testing.T) {
	p := New([]string{"k9w"}).WithMaybeHome(func(c string) bool { return c == "alias" })
	v := kube.Identity{Username: "v", Groups: []string{"k9w:viewer"}}
	for cluster, want := range map[string]bool{"": true, "default": true, "alias": true, "other": false} {
		id := v
		id.Cluster = cluster
		if _, denied := p.Denied(id, "k9w"); denied != want {
			t.Errorf("cluster %q: denied=%v, want %v", cluster, denied, want)
		}
		if got := len(p.Visible(id, []string{"k9w", "x"})) == 1; got != want {
			t.Errorf("cluster %q: hidden=%v, want %v", cluster, got, want)
		}
	}
	var nilp *Policy
	if nilp.WithMaybeHome(nil) != nil {
		t.Fatal("nil policy")
	}
}
