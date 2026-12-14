package app

import (
	"testing"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/protect"
)

func TestCanMuteUsesObjectNamespaceAndClusterRole(t *testing.T) {
	policy := protect.New([]string{"protected"})
	tests := []struct {
		name  string
		ns    string
		rows  []clusters.AccessEntry
		allow bool
	}{
		{name: "viewer", ns: "web", rows: []clusters.AccessEntry{{Role: clusters.RoleViewer}}},
		{name: "namespaced editor", ns: "web", rows: []clusters.AccessEntry{{Role: clusters.RoleEditor, Namespaces: []string{"web"}}}, allow: true},
		{name: "viewer on target with editor elsewhere", ns: "web", rows: []clusters.AccessEntry{{Role: clusters.RoleViewer}, {Role: clusters.RoleEditor, Namespaces: []string{"api"}}}},
		{name: "cluster-wide editor on node", rows: []clusters.AccessEntry{{Role: clusters.RoleEditor}}},
		{name: "namespaced admin on node", rows: []clusters.AccessEntry{{Role: clusters.RoleAdmin, Namespaces: []string{"web"}}}},
		{name: "cluster-wide admin on node", rows: []clusters.AccessEntry{{Role: clusters.RoleAdmin}}, allow: true},
		{name: "delegated cluster admin", ns: "web", rows: []clusters.AccessEntry{{Role: clusters.RoleClusterAdmin}}, allow: true},
		{name: "delegated cluster admin on node", rows: []clusters.AccessEntry{{Role: clusters.RoleClusterAdmin}}},
		{name: "delegated cluster admin in excluded namespace", ns: "kube-system", rows: []clusters.AccessEntry{{Role: clusters.RoleClusterAdmin}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			for i := range tc.rows {
				tc.rows[i].Name, tc.rows[i].Subject = "alice", clusters.SubjectUser
			}
			g := clusters.Compute(tc.rows, "alice", nil, nil)
			id := kube.Identity{Username: "alice", Groups: g.Groups, Member: []string{}}
			if allowed := canMuteAlert(policy, clusters.Resolved{Identity: id, Grant: g}, tc.ns); allowed != tc.allow {
				t.Fatalf("canMuteAlert(%q) = %v, want %v", tc.ns, allowed, tc.allow)
			}
		})
	}
}
