package kube

import "testing"

// What counts as gaining rights, for the promotion of an account that may
// still have a link or a temporary password out.
func TestGained(t *testing.T) {
	viewer := Rights{Clusters: []string{"default"}, Wide: []string{"default"}}
	editor := Rights{Clusters: []string{"default"}, Wide: []string{"default"}, Writes: []string{"default"}}
	nsViewer := Rights{Clusters: []string{"prod"}}
	nsEditor := Rights{Clusters: []string{"prod"}, Writes: []string{"prod"}}
	for _, tt := range []struct {
		name        string
		now, before Rights
		want        bool
	}{
		{"nothing to nothing", Rights{}, Rights{}, false},
		{"a cluster", nsViewer, Rights{}, true},
		{"viewer to editor on all namespaces", editor, viewer, true},
		{"viewer to editor in a namespace", nsEditor, nsViewer, true},
		{"editor to viewer", viewer, editor, false},
		{"the same", editor, editor, false},
		{"cluster admin", Rights{Clusters: []string{"prod"}, Admin: []string{"prod"}, Wide: []string{"prod"}, Writes: []string{"prod"}}, nsEditor, true},
		{"unknown now", Rights{Unknown: true}, editor, true},
		{"unknown before, nothing now", Rights{}, Rights{Unknown: true}, false},
		{"unknown before, rights now", nsViewer, Rights{Unknown: true}, true},
	} {
		if got := tt.now.Gained(tt.before); got != tt.want {
			t.Errorf("%s: %v, want %v", tt.name, got, tt.want)
		}
	}
}
