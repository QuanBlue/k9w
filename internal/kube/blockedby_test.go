package kube

import "testing"

// The causes of a refused eviction name the disruption budget.
func TestBlockedByNamesTheBudget(t *testing.T) {
	got := blockedBy(&StatusError{Message: "Cannot evict pod.", Causes: []StatusCause{{Message: "The disruption budget web needs 2 healthy pods and has 2 currently"}}})
	if got != "Cannot evict pod. The disruption budget web needs 2 healthy pods and has 2 currently" {
		t.Fatalf("%q", got)
	}
}
