//go:build integration

// Two replicas list their forwards in the Secret k9w-portforwards of a real
// API server (hack/replicas-it.sh sets up the Secret and the chart's Role):
//
//	K9W_IT_HOST=... K9W_IT_TOKEN=... K9W_IT_CA=... K9W_IT_NS=... \
//	go test -tags integration -run Integration ./internal/portforward/

package portforward

import (
	"context"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/store"
)

func TestIntegrationSharedRecords(t *testing.T) {
	host, token, ca, ns := os.Getenv("K9W_IT_HOST"), os.Getenv("K9W_IT_TOKEN"), os.Getenv("K9W_IT_CA"), os.Getenv("K9W_IT_NS")
	if host == "" || token == "" || ns == "" {
		t.Skip("K9W_IT_* not set")
	}
	cfg := &rest.Config{Host: host, BearerToken: token, TLSClientConfig: rest.TLSClientConfig{CAFile: ca}}
	replica := func() *Records {
		b, err := store.NewSecretBackend(cfg, ns, store.ForwardsSecretName)
		if err != nil {
			t.Fatal(err)
		}
		return NewRecords(b, nil)
	}
	a, b := replica(), replica()
	ctx := context.Background()
	prefix := "it-" + strconv.FormatInt(time.Now().UnixNano(), 36) + "-"
	ours := func(r Record) bool { return strings.HasPrefix(r.Token, prefix) }

	// Both add at the same time, so writes collide.
	var wg sync.WaitGroup
	for i := range 10 {
		wg.Go(func() {
			s := []*Records{a, b}[i%2]
			key := prefix + strconv.Itoa(i)
			err := s.update(ctx, func(m map[string]Record) (bool, error) {
				m[key] = Record{ID: key, Token: key, User: "it", Created: time.Now(), Expires: time.Now().Add(time.Minute)}
				return true, nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	m, _, err := b.since(ctx, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, r := range m {
		if ours(r) {
			n++
		}
	}
	if n != 10 {
		t.Fatalf("%d of 10 records", n)
	}
	// One of two removers gets each record.
	var removed [2][]Record
	for i, s := range []*Records{a, b} {
		wg.Go(func() {
			gone, err := s.remove(ctx, ours)
			if err != nil {
				t.Error(err)
			}
			removed[i] = gone
		})
	}
	wg.Wait()
	if got := len(removed[0]) + len(removed[1]); got != 10 {
		t.Fatalf("%d removals of 10 records", got)
	}
}
