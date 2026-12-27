package secscan

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/store"
)

func observation(id string, category Category, ns string) Finding {
	return Finding{ID: id, Rule: "test-rule", Category: category, Severity: Critical,
		Object: ObjectRef{Kind: "Deployment", Namespace: ns, Name: "gateway"}}
}

func TestSecurityMergeCoverage(t *testing.T) {
	base := time.Date(2026, 12, 26, 2, 0, 0, 0, time.UTC)
	old := observation("aa", CategoryEndpoint, "shop")
	old.Endpoint = &Endpoint{Service: "gateway", Via: []ObjectRef{{Kind: "Ingress", Namespace: "edge", Name: "shop"}}}
	old.Image = &Image{UsedBy: []ObjectRef{{Kind: "Deployment", Namespace: "auth", Name: "auth"}}}
	for _, tc := range []struct {
		name string
		gap  Gap
		keep bool
	}{
		{"category-wide gap", Gap{Category: CategoryEndpoint}, true},
		{"gap in another category", Gap{Category: CategoryAccess}, false},
		{"gap on the workload", Gap{Category: CategoryEndpoint, Object: &old.Object}, true},
		{"gap on the route", Gap{Category: CategoryEndpoint, Object: &old.Endpoint.Via[0]}, true},
		{"gap on the service", Gap{Category: CategoryEndpoint, Object: &ObjectRef{Kind: "Service", Namespace: "shop", Name: "gateway"}}, true},
		{"namespace gap", Gap{Category: CategoryEndpoint, Object: &ObjectRef{Kind: "Namespace", Name: "shop"}}, true},
		{"inventory dependency", Gap{Category: CategoryEndpoint, Object: &ObjectRef{Kind: "EndpointSlice", Namespace: "shop", Name: "gateway-1"}}, true},
		{"unread endpoint inventory", Gap{Category: CategoryEndpoint, Object: &ObjectRef{Kind: "EndpointSlice", Group: "discovery.k8s.io"}}, true},
		{"unserved unrelated route kind", Gap{Category: CategoryEndpoint, Object: &ObjectRef{Kind: "HTTPRoute", Group: "gateway.networking.k8s.io"}}, false},
		{"different workload", Gap{Category: CategoryEndpoint, Object: &ObjectRef{Kind: "Deployment", Namespace: "shop", Name: "auth"}}, false},
		{"different namespace", Gap{Category: CategoryEndpoint, Object: &ObjectRef{Kind: "Namespace", Name: "auth-other"}}, false},
		{"global gap", Gap{}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var st clusterState
			merge(&st, Result{Findings: []Finding{old}}, base)
			a := &Acceptance{By: "admin", At: base, Until: base.Add(2 * time.Hour), Reason: "scheduled repair"}
			st.Report.Findings[0].Accepted = a
			now := base.Add(time.Hour)
			merge(&st, Result{Gaps: []Gap{tc.gap}}, now)
			if tc.keep {
				if len(st.Resolved) != 0 || len(st.Report.Findings) != 1 {
					t.Fatalf("finding lost through gap: %+v", st)
				}
				f := st.Report.Findings[0]
				if !f.FirstSeen.Equal(base) || !f.LastSeen.Equal(base) || f.Accepted != a {
					t.Fatalf("finding changed through gap: %+v", f)
				}
				merge(&st, Result{}, now)
			}
			if len(st.Report.Findings) != 0 || len(st.Resolved) != 1 || !st.Resolved[0].At.Equal(now) {
				t.Fatalf("finding was not resolved after complete coverage: %+v", st)
			}
			// The retention starts when a check confirms the fix, rather than
			// at the older last-observed timestamp.
			expire(&st, now.Add(resolvedFor-time.Second))
			if len(st.Resolved) != 1 || st.Resolved[0].Finding.Accepted != nil {
				t.Fatalf("unexpected resolution retention: %+v", st.Resolved)
			}
			expire(&st, now.Add(resolvedFor))
			if len(st.Resolved) != 0 {
				t.Fatal("resolved finding outlived its retention")
			}
		})
	}
}

func TestSecurityMergeTruncationAndReappearance(t *testing.T) {
	now := time.Now().UTC()
	seen := observation("aa", CategoryImage, "shop")
	seen.Image = &Image{UsedBy: []ObjectRef{{Kind: "Deployment", Namespace: "auth", Name: "auth"}}}
	var st clusterState
	merge(&st, Result{Findings: []Finding{seen}}, now)
	merge(&st, Result{Truncated: 1}, now.Add(time.Hour))
	if len(st.Report.Findings) != 1 || len(st.Resolved) != 0 {
		t.Fatal("truncation resolved an unchecked finding")
	}
	merge(&st, Result{Gaps: []Gap{{Category: CategoryImage, Object: &seen.Image.UsedBy[0]}}}, now.Add(2*time.Hour))
	if len(st.Report.Findings) != 1 || len(st.Resolved) != 0 {
		t.Fatal("a gap on an image consumer resolved an unchecked finding")
	}
	merge(&st, Result{Gaps: []Gap{{Category: CategoryEndpoint, Object: &ObjectRef{Kind: "Pod"}}}}, now.Add(3*time.Hour))
	if len(st.Report.Findings) != 1 || len(st.Resolved) != 0 {
		t.Fatal("an unread Pod list resolved a finding on an image used by the Pods")
	}
	merge(&st, Result{}, now.Add(4*time.Hour))
	latest := now.Add(5 * time.Hour)
	if new := merge(&st, Result{Findings: []Finding{seen, seen}}, latest); len(new) != 0 {
		t.Fatalf("a known finding was treated as new: %v", new)
	}
	if len(st.Resolved) != 0 || len(st.Report.Findings) != 1 ||
		!st.Report.Findings[0].FirstSeen.Equal(now) || !st.Report.Findings[0].LastSeen.Equal(latest) {
		t.Fatalf("reappeared finding: %+v", st)
	}
}

func TestSecurityLeaseAndAcceptanceAcrossReplicas(t *testing.T) {
	ctx := t.Context()
	base := time.Now().UTC()
	var elapsed atomic.Int64
	now := func() time.Time { return base.Add(time.Duration(elapsed.Load())) }
	b := store.NewMemoryBackend()
	begun, finish := make(chan struct{}, 3), make(chan Result, 3)
	audits := make(chan ScanEvent, 8)
	var first []bool
	stopped := make(chan struct{}, 4)
	var mu sync.Mutex
	options := ServiceOptions{
		Backend: b, Key: []byte("key"), Now: now,
		Scan: func(ctx context.Context, _ string) (Result, error) {
			begun <- struct{}{}
			select {
			case r := <-finish:
				return r, nil
			case <-ctx.Done():
				return Result{}, ctx.Err()
			}
		},
		Audit: func(e ScanEvent) { audits <- e },
		Critical: func(_ string, initial bool, _ []Finding) {
			mu.Lock()
			defer mu.Unlock()
			first = append(first, initial)
			stopped <- struct{}{}
		},
	}
	a, other := NewService(ctx, options), NewService(ctx, options)
	t.Cleanup(a.Close)
	t.Cleanup(other.Close)
	receive := func() ScanEvent {
		t.Helper()
		select {
		case e := <-audits:
			return e
		case <-time.After(3 * time.Second):
			t.Fatal("scan audit event did not arrive")
			return ScanEvent{}
		}
	}
	start := func(s *Service, cluster string) {
		t.Helper()
		if err := s.Start(ctx, cluster, Trigger{User: "admin"}); err != nil {
			t.Fatal(err)
		}
		if e := receive(); !e.Started || !e.OK || e.Cluster != cluster {
			t.Fatalf("start event: %+v", e)
		}
		<-begun
	}
	read := func(s *Service, cluster string) Report {
		t.Helper()
		v, err := s.Report(ctx, cluster)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	old := observation("aa", CategoryEndpoint, "shop")
	start(a, "default")
	if v := read(other, "default"); v.State != "running" || v.Started == nil {
		t.Fatalf("other replica: %+v", v)
	}
	if err := other.Start(ctx, "default", Trigger{}); !errors.Is(err, ErrRunning) {
		t.Fatalf("concurrent start: %v", err)
	}
	finish <- Result{Findings: []Finding{old}}
	if e := receive(); e.Started || !e.OK || e.Findings != 1 {
		t.Fatalf("finish event: %+v", e)
	}
	<-stopped
	if err := other.Start(ctx, "default", Trigger{}); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("rate limit: %v", err)
	}

	elapsed.Store(int64(2 * time.Minute))
	start(other, "default")
	if _, err := a.SetAcceptance(ctx, "default", old.ID, "admin", "scheduled repair", 1); err != nil {
		t.Fatal(err)
	}
	finish <- Result{Findings: []Finding{old, observation("bb", CategoryConfig, "auth")}}
	if e := receive(); !e.OK || e.Findings != 2 {
		t.Fatalf("finish event: %+v", e)
	}
	<-stopped
	v := read(a, "default")
	if len(v.Findings) != 2 || v.Findings[0].Accepted == nil || v.Findings[0].Accepted.Reason != "scheduled repair" ||
		!v.Findings[0].FirstSeen.Equal(base) || !v.Findings[0].LastSeen.Equal(now()) {
		t.Fatalf("merge lost concurrent update: %+v", v.Findings)
	}
	if !first[0] || first[1] {
		t.Fatalf("first scan markers: %v", first)
	}
	if err := other.Unaccept(ctx, "default", old.ID); err != nil {
		t.Fatal(err)
	}
	if v := read(a, "default"); v.Findings[0].Accepted != nil {
		t.Fatal("unacceptance was not shared")
	}
	if v := read(other, "remote"); v.State != "never" || len(v.Findings) != 0 {
		t.Fatalf("cluster reports crossed: %+v", v)
	}
}

func TestSecurityExpiredLeaseAndScheduledSlot(t *testing.T) {
	b := store.NewMemoryBackend()
	now := time.Now().UTC()
	s := NewService(t.Context(), ServiceOptions{Backend: b, Now: func() time.Time { return now },
		Scan: func(context.Context, string) (Result, error) { return Result{}, nil }})
	t.Cleanup(s.Close)
	slot := now.Truncate(time.Hour)
	if err := s.update(t.Context(), "default", func(st *clusterState) error {
		st.Lease = &scanLease{ID: "dead-replica", Expires: now.Add(-time.Second)}
		st.LastSchedule = slot
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := s.start(t.Context(), "default", Trigger{}, slot, nil); !errors.Is(err, errAlreadyRun) {
		t.Fatalf("replayed schedule slot: %v", err)
	}
	run, err := s.Report(t.Context(), "default")
	if err != nil || run.State != "failed" {
		t.Fatalf("interrupted report: %+v %v", run, err)
	}
	if err := s.Start(t.Context(), "default", Trigger{}); err != nil {
		t.Fatalf("expired lease did not allow a scan: %v", err)
	}
}

type scanScheduleFunc func(time.Time) time.Time

func (f scanScheduleFunc) Next(now time.Time) time.Time { return f(now) }

func TestSecurityScheduleChangesReplacePendingTimer(t *testing.T) {
	ctx := t.Context()
	events := make(chan ScanEvent, 8)
	s := NewService(ctx, ServiceOptions{
		Backend:  store.NewMemoryBackend(),
		Clusters: func() []string { return []string{"default"} },
		Scan:     func(context.Context, string) (Result, error) { return Result{}, nil },
		Audit:    func(ev ScanEvent) { events <- ev },
	})
	t.Cleanup(s.Close)
	waitEvent := func() ScanEvent {
		t.Helper()
		select {
		case ev := <-events:
			return ev
		case <-time.After(3 * time.Second):
			t.Fatal("scan event did not arrive")
			return ScanEvent{}
		}
	}

	oldTimer := make(chan time.Time, 1)
	s.SetSchedule(scanScheduleFunc(func(now time.Time) time.Time {
		next := now.Add(time.Hour)
		oldTimer <- next
		return next
	}))
	var oldSlot time.Time
	select {
	case oldSlot = <-oldTimer:
	case <-time.After(3 * time.Second):
		t.Fatal("scheduler did not wake from off")
	}
	_, changed := s.scheduleSnapshot()
	var firstSlot time.Time
	s.SetSchedule(scanScheduleFunc(func(now time.Time) time.Time {
		if firstSlot.IsZero() {
			firstSlot = now.Add(40 * time.Millisecond)
		}
		if now.Before(firstSlot) {
			return firstSlot
		}
		return time.Time{}
	}))
	if ev := waitEvent(); !ev.Started || ev.Trigger.User != "system" {
		t.Fatalf("replacement timer did not start the scheduled scan: %+v", ev)
	}
	if ev := waitEvent(); ev.Started || !ev.OK {
		t.Fatalf("scheduled scan did not finish: %+v", ev)
	}
	s.SetSchedule(nil)
	if err := s.start(ctx, "default", Trigger{}, oldSlot, changed); !errors.Is(err, errRescheduled) {
		t.Fatalf("an obsolete schedule can still claim a scan: %v", err)
	}
	if r, err := s.Report(ctx, "default"); err != nil || r.Next != nil {
		t.Fatalf("manual-only report: %+v %v", r, err)
	}
	if err := s.Start(ctx, "default", Trigger{User: "admin"}); err != nil {
		t.Fatal(err)
	}
	if ev := waitEvent(); !ev.Started || ev.Trigger.User != "admin" {
		t.Fatalf("manual scan did not start while scheduling was off: %+v", ev)
	}
}

func TestSecuritySealedBudgetAndNewerVersion(t *testing.T) {
	key := sealKey([]byte("conv"))
	f := observation("aa", CategoryImage, "shop")
	f.Title = "sensitive finding text"
	weak := observation("bb", CategoryConfig, "auth")
	weak.Severity = Low
	random := make([]byte, 6000)
	if _, err := rand.Read(random); err != nil {
		t.Fatal(err)
	}
	weak.Evidence = []string{base64.StdEncoding.EncodeToString(random)}
	d := document{Version: Schema, Clusters: map[string]*clusterState{
		"default": {Report: Report{Findings: []Finding{f}}}, "remote": {Report: Report{Findings: []Finding{weak}}},
	}}
	raw, err := encodeState(d, key, 2048)
	if err != nil || len(raw) >= 2048 || bytes.Contains(raw, []byte(f.Title)) {
		t.Fatalf("encoded size %d, error %v", len(raw), err)
	}
	out, err := decodeState(raw, key)
	if err != nil || len(out.Clusters["default"].Report.Findings) != 1 ||
		len(out.Clusters["remote"].Report.Findings) != 0 || out.Clusters["remote"].Report.Truncated != 1 {
		t.Fatalf("wrong finding truncated: %+v %v", out, err)
	}
	if _, err := decodeState(raw, sealKey([]byte("wrong"))); !errors.Is(err, store.ErrDecrypt) {
		t.Fatalf("report opened with wrong key: %v", err)
	}
	d.Version++
	raw, err = encodeState(d, key, stateBudget)
	if err != nil {
		t.Fatal(err)
	}
	b := store.NewMemoryBackend()
	snap, _ := b.Load(t.Context())
	if err := b.Save(t.Context(), snap, map[string][]byte{documentKey: raw}); err != nil {
		t.Fatal(err)
	}
	s := NewService(t.Context(), ServiceOptions{Backend: b, Key: []byte("conv")})
	t.Cleanup(s.Close)
	if err := s.Unaccept(t.Context(), "default", "aa"); !errors.Is(err, store.ErrNewerSchema) {
		t.Fatalf("updated newer report: %v", err)
	}
	snap, _ = b.Load(t.Context())
	if !bytes.Equal(snap.Data[documentKey], raw) {
		t.Fatal("newer bytes changed")
	}
	if _, err := s.SetAcceptance(t.Context(), "default", "aa", "admin", strings.Repeat("a", MaxReasonLen+1), 1); err == nil {
		t.Fatal("oversized acceptance reason")
	}
}

func TestRestoredSecurityReportDropsLease(t *testing.T) {
	key := []byte("conv")
	now := time.Now().UTC()
	d := document{Version: Schema, Clusters: map[string]*clusterState{"default": {
		Report: Report{State: "ok", Findings: []Finding{observation("aa", CategoryConfig, "shop")}},
		Lease:  &scanLease{ID: "lease", Expires: now.Add(time.Minute)},
	}}}
	raw, err := encodeState(d, sealKey(key), stateBudget)
	if err != nil {
		t.Fatal(err)
	}
	data := map[string][]byte{documentKey: raw}
	if err := CheckState(data, key); err != nil {
		t.Fatal(err)
	}
	if err := RestoreState(data, key); err != nil {
		t.Fatal(err)
	}
	got, err := decodeState(data[documentKey], sealKey(key))
	if err != nil {
		t.Fatal(err)
	}
	st := got.Clusters["default"]
	if st.Lease != nil || st.Report.State != "ok" || len(st.Report.Findings) != 1 {
		t.Fatalf("restored state: %+v", st)
	}
}

func TestSecurityProgressIsSharedWhileTheScanRuns(t *testing.T) {
	ctx := t.Context()
	finish := make(chan struct{})
	options := ServiceOptions{Backend: store.NewMemoryBackend(), Key: []byte("key"),
		Scan: func(ctx context.Context, _ string) (Result, error) {
			progress(ctx, PhaseEndpoints, 3, 8)
			select {
			case <-finish:
			case <-ctx.Done():
			}
			return Result{}, nil
		}}
	a, other := NewService(ctx, options), NewService(ctx, options)
	t.Cleanup(a.Close)
	t.Cleanup(other.Close)
	if err := a.Start(ctx, "default", Trigger{User: "admin"}); err != nil {
		t.Fatal(err)
	}
	until := func(ok func(Report) bool) {
		t.Helper()
		for deadline := time.Now().Add(3 * time.Second); ; time.Sleep(10 * time.Millisecond) {
			v, err := other.Report(ctx, "default")
			if err != nil {
				t.Fatal(err)
			}
			if ok(v) {
				return
			}
			if time.Now().After(deadline) {
				t.Fatalf("report: %+v", v)
			}
		}
	}
	until(func(v Report) bool {
		return v.Progress != nil && *v.Progress == Progress{Phase: PhaseEndpoints, Done: 3, Total: 8}
	})
	close(finish)
	until(func(v Report) bool { return v.State == "ok" && v.Progress == nil && v.Took >= 1 })
}
