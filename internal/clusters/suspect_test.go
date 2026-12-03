package clusters

import (
	"context"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// A failed request has the cluster checked at once (r2ops-6), at most once per
// suspectGap.
func TestSuspectChecksTheClusterNow(t *testing.T) {
	api := newMonitorAPI(t)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	if _, err := r.Add(context.Background(), api.spec("prod"), false); err != nil {
		t.Fatal(err)
	}
	e := r.lookup("prod")
	r.probe(context.Background(), e)
	api.down.Store(true)

	r.Suspect("prod") // too soon after the check
	e.mu.Lock()
	if e.checking || e.status != StatusOK {
		t.Fatalf("checked again at once: %v %q", e.checking, e.status)
	}
	e.checkedAt = time.Now().Add(-2 * suspectGap)
	e.mu.Unlock()
	r.Suspect("prod")
	for deadline := time.Now().Add(30 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		if r.adminInfo(e).Status == StatusUnreachable {
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("the cluster still reads as reachable")
		}
	}
}
