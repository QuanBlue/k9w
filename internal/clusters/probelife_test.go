package clusters

import (
	"context"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

// A probe is tied to the life of its cluster: removing the cluster cancels it.
func TestRemovingAClusterCancelsItsProbe(t *testing.T) {
	api := newMonitorAPI(t)
	r, _ := newRegistry(t, store.NewMemoryBackend(), Options{})
	if _, err := r.Add(context.Background(), api.spec("prod"), false); err != nil {
		t.Fatal(err)
	}
	e := r.lookup("prod")
	if e.life.Err() != nil {
		t.Fatal("the life of a live cluster is over")
	}
	if err := r.Remove(context.Background(), "prod"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-e.life.Done():
	case <-time.After(time.Second):
		t.Fatal("removing the cluster did not end its life context")
	}
	// A probe that starts on the ended context fails at once, with no answer
	// from the cluster.
	r.probe(e.life, e)
	e.mu.Lock()
	status := e.status
	e.mu.Unlock()
	if status != StatusUnreachable {
		t.Fatalf("status %q", status)
	}
}
