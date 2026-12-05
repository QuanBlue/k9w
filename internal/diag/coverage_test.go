package diag

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

type stubReader struct {
	listFn   func(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, limit int, cont string) (*kube.RawList, error)
	healthFn func(ctx context.Context, path string) (int, string, error)
	canFn    func(ctx context.Context, gvr kube.GVR, ns string) error
	stats    kube.ReqStats
}

func (s *stubReader) ListPage(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, limit int, cont string) (*kube.RawList, error) {
	if s.listFn != nil {
		return s.listFn(ctx, gvr, ns, sel, limit, cont)
	}
	return &kube.RawList{}, nil
}

func (s *stubReader) HealthText(ctx context.Context, path string) (int, string, error) {
	if s.healthFn != nil {
		return s.healthFn(ctx, path)
	}
	return http.StatusOK, "[+]ping ok\n", nil
}

func (s *stubReader) CanList(ctx context.Context, gvr kube.GVR, ns string) error {
	if s.canFn != nil {
		return s.canFn(ctx, gvr, ns)
	}
	return nil
}

func (s *stubReader) RequestStats() kube.ReqStats { return s.stats }

func TestCheckAPIAllBranches(t *testing.T) {
	t.Run("health error with cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		r := &stubReader{
			healthFn: func(context.Context, string) (int, string, error) {
				return 0, "", context.Canceled
			},
		}
		if _, err := checkAPI(ctx, r); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	})

	t.Run("health error without cancelled context", func(t *testing.T) {
		r := &stubReader{
			healthFn: func(context.Context, string) (int, string, error) {
				return 0, "", errors.New("conn refused")
			},
		}
		s, err := checkAPI(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		if s.Severity != SevCrit || len(s.Findings) == 0 || s.Findings[0].Kind != "APIUnreachable" {
			t.Fatalf("unexpected section: %+v", s)
		}
	})

	t.Run("500 with no parsed failed checks -> APINotReady", func(t *testing.T) {
		r := &stubReader{
			healthFn: func(context.Context, string) (int, string, error) {
				return http.StatusInternalServerError, "", nil
			},
		}
		s, err := checkAPI(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Findings) == 0 || s.Findings[0].Kind != "APINotReady" {
			t.Fatalf("unexpected section: %+v", s)
		}
	})

	t.Run("unexpected health status -> HealthUnexpected", func(t *testing.T) {
		r := &stubReader{
			healthFn: func(context.Context, string) (int, string, error) {
				return http.StatusTeapot, "", nil
			},
		}
		s, err := checkAPI(context.Background(), r)
		if err != nil {
			t.Fatal(err)
		}
		if len(s.Findings) == 0 || s.Findings[0].Kind != "HealthUnexpected" {
			t.Fatalf("unexpected section: %+v", s)
		}
	})

	t.Run("CanList error with cancelled context", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		r := &stubReader{
			canFn: func(context.Context, kube.GVR, string) error {
				cancel()
				return context.Canceled
			},
		}
		if _, err := checkAPI(ctx, r); !errors.Is(err, context.Canceled) {
			t.Fatalf("got %v, want context.Canceled", err)
		}
	})

	t.Run("latency initializes nil Counts map", func(t *testing.T) {
		_, sec := latency(kube.ReqStats{N: 1}, Section{Status: StatusOK})
		if sec.Counts == nil {
			t.Fatal("expected Counts map to be initialized")
		}
	})
}

func TestCacheEvictBranches(t *testing.T) {
	now := t0
	c := NewShared[int](time.Second, 1, 2)
	c.now = func() time.Time { return now }

	// Populate one finished entry, then advance clock past 4*ttl and add another -> evicts stale entry.
	_, _ = c.Get(context.Background(), "a", func(context.Context) int { return 1 })
	now = now.Add(5 * time.Second)
	_, _ = c.Get(context.Background(), "b", func(context.Context) int { return 2 })
	c.mu.Lock()
	_, hasA := c.m["a"]
	c.mu.Unlock()
	if hasA {
		t.Fatal("expected stale entry 'a' to be evicted")
	}

	// All entries still computing when len(m) > max -> evictLocked returns early without panicking.
	c2 := NewShared[int](time.Minute, 1, 1)
	c2.now = func() time.Time { return now }
	unblock := make(chan struct{})
	defer close(unblock)
	ctx1, cancel1 := context.WithCancel(context.Background())
	cancel1()
	// Start two in-flight computations that won't finish until unblock closes.
	c2.mu.Lock()
	c2.m["x"] = &entry[int]{at: now, done: make(chan struct{})}
	c2.m["y"] = &entry[int]{at: now, done: make(chan struct{})}
	c2.evictLocked()
	gotLen := len(c2.m)
	c2.mu.Unlock()
	_ = ctx1
	if gotLen != 2 {
		t.Fatalf("expected 2 in-flight entries to remain, got %d", gotLen)
	}
}

func TestComputeAndHelpersCoverage(t *testing.T) {
	// ClusterOnly + nil Now + APIServer timeout
	r := &stubReader{
		healthFn: func(ctx context.Context, path string) (int, string, error) {
			<-ctx.Done()
			return 0, "", ctx.Err()
		},
	}
	rep := Compute(context.Background(), r, Options{ClusterOnly: true, Timeout: 5 * time.Millisecond})
	if rep.Pods.Status != StatusSkipped || rep.Events.Status != StatusSkipped {
		t.Fatalf("expected skipped pods/events: pods=%+v events=%+v", rep.Pods, rep.Events)
	}
	if rep.APIServer.Status != StatusTimeout || rep.APIServer.Severity != SevWarn {
		t.Fatalf("expected APIServer timeout warn: %+v", rep.APIServer)
	}

	// failed default branches: generic error and kube.StatusError
	s1 := failed(context.Background(), errors.New("boom"))
	if s1.Status != StatusError || s1.Message != "could not be read" {
		t.Fatalf("s1 = %+v", s1)
	}
	s2 := failed(context.Background(), &kube.StatusError{Code: http.StatusInternalServerError})
	if s2.Status != StatusError || s2.Message != "could not be read (500)" {
		t.Fatalf("s2 = %+v", s2)
	}

	// capText truncation
	longStr := strings.Repeat("a", maxText+20)
	if got := capText(longStr); !strings.HasSuffix(got, "…") {
		t.Fatalf("capText did not truncate: len=%d", len(got))
	}

	// objKey(nil), Worse, WithK9W
	if objKey(nil) != "" {
		t.Fatal("objKey(nil) != empty")
	}
	if Worse(SevOK, SevCrit) != SevCrit {
		t.Fatal("Worse failed")
	}
	if WithK9W(nil, nil) != nil {
		t.Fatal("WithK9W(nil, nil) != nil")
	}
	if WithK9W(rep, nil) != rep {
		t.Fatal("WithK9W(rep, nil) != rep")
	}
	repWithK9W := WithK9W(&Report{Severity: SevOK}, []Finding{{Severity: SevCrit, Kind: "Test", Message: "m"}})
	if repWithK9W.K9W == nil || repWithK9W.Severity != SevCrit {
		t.Fatalf("WithK9W = %+v", repWithK9W)
	}

	// checkEvents skips invalid JSON item
	rBadEv := &stubReader{
		listFn: func(context.Context, kube.GVR, string, kube.Selectors, int, string) (*kube.RawList, error) {
			return &kube.RawList{Items: []json.RawMessage{json.RawMessage(`{invalid`)}}, nil
		},
	}
	secEv, err := checkEvents(context.Background(), rBadEv, Options{}, t0)
	if err != nil || secEv.Counts["total"] != 0 {
		t.Fatalf("checkEvents = %+v, %v", secEv, err)
	}

	// Pending pod with waiting container reason (no PodScheduled condition)
	pendingPod := pod(t, `{"metadata":{"name":"p","namespace":"ns","creationTimestamp":"`+ts(time.Hour)+`"},"status":{"phase":"Pending","containerStatuses":[{"name":"c","state":{"waiting":{"reason":"ContainerCreating"}}}]}}`)
	f := classifyPod(pendingPod, t0)
	if f == nil || f.Kind != KindPending || !strings.Contains(f.Message, "ContainerCreating") {
		t.Fatalf("classifyPod pending = %+v", f)
	}

	// shortAge branches
	if got := shortAge(-time.Second); got != "0s" {
		t.Fatalf("shortAge(-1s) = %q", got)
	}
	if got := shortAge(30 * time.Second); got != "30s" {
		t.Fatalf("shortAge(30s) = %q", got)
	}
	if got := shortAge(72 * time.Hour); got != "3d" {
		t.Fatalf("shortAge(72h) = %q", got)
	}
}
