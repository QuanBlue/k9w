package ampull

import "testing"

// Only k9w sets the labels that mark its own alerts.
func TestCleanDropsReservedLabels(t *testing.T) {
	ls, _, ok := clean(map[string]string{"alertname": "K9wNodeNotReady", "k9w_source": "builtin", "node": "n1"}, nil)
	if !ok || len(ls) != 2 || ls["node"] != "n1" {
		t.Fatalf("%v %v", ls, ok)
	}
}
