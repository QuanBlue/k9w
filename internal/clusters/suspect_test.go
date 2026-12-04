package clusters

import (
	"context"
	"fmt"
	"strings"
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

// A check that ends after a newer one does not put its old answer back (the
// background check of Add could do that to the one a failed request asked for).
func TestAnOlderProbeDoesNotOverwriteANewerOne(t *testing.T) {
	api := newMonitorAPI(t)
	var events []string
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{NoBackgroundChecks: true, OnState: func(id string, up bool) {
		events = append(events, fmt.Sprintf("%s:%v", id, up))
	}})
	if _, err := r.Add(context.Background(), api.spec("prod"), false); err != nil {
		t.Fatal(err)
	}
	e := r.lookup("prod")
	r.probe(context.Background(), e)
	e.mu.Lock()
	old := e.nextCheck() // asked for now, answers last
	e.mu.Unlock()
	api.down.Store(true)
	r.probe(context.Background(), e)
	api.down.Store(false)
	r.probeAs(context.Background(), e, old)
	if a := r.adminInfo(e); a.Status != StatusUnreachable {
		t.Fatalf("the older check won: %q", a.Status)
	}
	if got := strings.Join(events, ","); got != "prod:false" {
		t.Fatalf("events %q", got)
	}
}
