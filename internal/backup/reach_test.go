package backup

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
)

// reachFixture is an installation whose backup holds n remote clusters, all
// pointing at one local server, and the bundle of its backup.
func reachFixture(t *testing.T, n int, h http.Handler) (*Bundle, *Env, *clusters.NetPolicy) {
	t.Helper()
	ctx := context.Background()
	env := clusterEnv("a")
	sd := seed(t, env, "a")
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	cs, err := clusters.NewStore(env.Backends[PartClusters], sd.keys.TOTP, nil)
	if err != nil {
		t.Fatal(err)
	}
	// The seed's cluster points at a private address: aim it at the server.
	old, err := cs.Load(ctx)
	if err != nil || len(old) != 1 {
		t.Fatalf("seeded clusters %v %v", old, err)
	}
	old[0].Creds = clusters.Credentials{Server: srv.URL, Token: "t-seed", Insecure: true}
	if err := cs.Replace(ctx, old[0]); err != nil {
		t.Fatal(err)
	}
	for i := 1; i < n; i++ {
		c := clusters.Stored{ID: fmt.Sprintf("c%03d", i), DisplayName: fmt.Sprintf("Cluster %d", i), CreatedAt: t0, UpdatedAt: t0,
			Creds: clusters.Credentials{Server: srv.URL, Token: fmt.Sprintf("t-%03d", i), Insecure: true}}
		if err := cs.Create(ctx, c); err != nil {
			t.Fatal(err)
		}
	}
	b, err := Collect(ctx, env, ExportOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return b, env, &clusters.NetPolicy{AllowLoopback: true}
}

// A backup with many remote clusters is checked a few at a time and only up to
// a cap: the others are reported as not checked.
func TestPreviewBoundsClusterChecks(t *testing.T) {
	var mu sync.Mutex
	tokens := map[string]bool{}
	var inflight, peak atomic.Int32
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cur := inflight.Add(1)
		defer inflight.Add(-1)
		for {
			p := peak.Load()
			if cur <= p || peak.CompareAndSwap(p, cur) {
				break
			}
		}
		mu.Lock()
		tokens[r.Header.Get("Authorization")] = true
		mu.Unlock()
		time.Sleep(20 * time.Millisecond)
		if r.URL.Path == "/version" {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]string{"gitVersion": "v1.30.0"})
			return
		}
		w.WriteHeader(http.StatusForbidden)
	})
	const total = 60
	b, env, np := reachFixture(t, total, h)
	pv, err := MakePreview(context.Background(), b, env, PreviewOptions{CheckClusters: true, UserAgent: "test", NetPolicy: np})
	if err != nil {
		t.Fatal(err)
	}
	if len(pv.Reach) != MaxReachChecks || pv.ReachNotChecked != total-MaxReachChecks {
		t.Fatalf("%d checked, %d not checked; want %d and %d", len(pv.Reach), pv.ReachNotChecked, MaxReachChecks, total-MaxReachChecks)
	}
	mu.Lock()
	n := len(tokens)
	mu.Unlock()
	if n != MaxReachChecks {
		t.Fatalf("the server saw %d clusters, want %d", n, MaxReachChecks)
	}
	if p := peak.Load(); p > reachParallel {
		t.Fatalf("%d checks at the same time, want at most %d", p, reachParallel)
	}
	for _, r := range pv.Reach {
		if !r.OK {
			t.Errorf("%s: %s", r.ID, r.Error)
		}
	}
	if !strings.Contains(strings.Join(pv.Warnings, "\n"), "were not tested") {
		t.Fatalf("no warning: %v", pv.Warnings)
	}
	// The JSON has the lowercase names the web client and the API reads.
	raw, _ := json.Marshal(pv)
	if !strings.Contains(string(raw), `"reach":[{"id":`) || !strings.Contains(string(raw), `"reachNotChecked":40`) {
		t.Fatalf("json %.300s", raw)
	}
}

// One deadline bounds all the checks: clusters that hang are cut, and the
// ones not started when it passes are not checked.
func TestPreviewClusterChecksHaveADeadline(t *testing.T) {
	release := make(chan struct{})
	h := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-release:
		}
	})
	const total = 40
	b, env, np := reachFixture(t, total, h)
	start := time.Now()
	pv, err := MakePreview(context.Background(), b, env, PreviewOptions{CheckClusters: true, UserAgent: "test", NetPolicy: np, reachDeadline: 400 * time.Millisecond})
	close(release)
	if err != nil {
		t.Fatal(err)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the preview took %s", d)
	}
	if len(pv.Reach) == 0 || len(pv.Reach) >= MaxReachChecks || len(pv.Reach)+pv.ReachNotChecked != total {
		t.Fatalf("%d checked, %d not checked, of %d", len(pv.Reach), pv.ReachNotChecked, total)
	}
	for _, r := range pv.Reach {
		if r.OK || r.Error == "" {
			t.Errorf("%s answered: %+v", r.ID, r)
		}
	}
}
