//go:build integration

// Two collectors add up in the Secret k9w-stats of a real API server, as two
// pods do (hack/replicas-it.sh sets up the Secret and the chart's Role):
//
//	K9W_IT_HOST=... K9W_IT_TOKEN=... K9W_IT_CA=... K9W_IT_NS=... \
//	go test -tags integration -run Integration ./internal/stats/

package stats

import (
	"os"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestIntegrationSharedTotals(t *testing.T) {
	host, token, ca, ns := os.Getenv("K9W_IT_HOST"), os.Getenv("K9W_IT_TOKEN"), os.Getenv("K9W_IT_CA"), os.Getenv("K9W_IT_NS")
	if host == "" || token == "" || ns == "" {
		t.Skip("K9W_IT_* not set")
	}
	cfg := &rest.Config{Host: host, BearerToken: token, TLSClientConfig: rest.TLSClientConfig{CAFile: ca}}
	replica := func() *Collector {
		b, err := store.NewSecretBackend(cfg, ns, store.StatsSecretName)
		if err != nil {
			t.Fatal(err)
		}
		return NewShared(b, time.Now, nil)
	}
	first := replica()
	before := questions(t, first)
	a, b := replica(), replica()

	// Both count and write at the same time, so writes collide.
	const each = 25
	var wg sync.WaitGroup
	for _, c := range []*Collector{a, b} {
		wg.Go(func() {
			for i := range each {
				ask(c, "it-user")
				if i%5 == 4 {
					if err := c.Flush(); err != nil {
						t.Log("flush, to be repeated:", err)
					}
				}
			}
		})
	}
	wg.Wait()
	// What a failed write left is written now, once.
	for _, c := range []*Collector{a, b} {
		if err := c.Close(); err != nil {
			t.Fatal(err)
		}
	}
	for name, c := range map[string]*Collector{"a new replica": replica(), "the first": a, "the second": b} {
		time.Sleep(readFresh)
		if n := questions(t, c) - before; n != 2*each {
			t.Fatalf("%s counts %d questions, want %d", name, n, 2*each)
		}
	}
}
