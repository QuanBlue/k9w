package ai

import "testing"

// The guard's patterns, the prompt index and the recon pattern are built on
// first use, not at start (they are about 2 MiB of heap). A bad pattern then
// panics at the first message instead of at start: compile them all here.
func TestGuardPatternsCompile(t *testing.T) {
	p := guardRules()
	if len(p.folded) == 0 || len(p.raw) == 0 || p.defensive == nil || p.offTopic == nil || p.onTopic == nil {
		t.Fatalf("guard patterns missing: %+v", p)
	}
	if guardRules() != p {
		t.Error("guard patterns built twice")
	}
	w, h := promptIndex()
	if len(w) == 0 || len(h) == 0 {
		t.Fatalf("prompt index empty: %d windows, %d heads", len(w), len(h))
	}
	if !reconIntentRe().MatchString("find a privilege escalation path") {
		t.Error("recon pattern does not match")
	}
}
