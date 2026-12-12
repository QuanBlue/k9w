package pulses

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

func cols(names ...string) []kube.Column {
	out := make([]kube.Column, len(names))
	for i, n := range names {
		out[i] = kube.Column{Name: n}
	}
	return out
}

func makeRow(ns, name string, cells ...any) kube.Row {
	var r kube.Row
	r.Object.Metadata.Namespace = ns
	r.Object.Metadata.Name = name
	r.Cells = make([]json.RawMessage, len(cells))
	for i, c := range cells {
		if raw, ok := c.(json.RawMessage); ok {
			r.Cells[i] = raw
			continue
		}
		b, _ := json.Marshal(c)
		r.Cells[i] = b
	}
	return r
}

func allAllowed() [NumKinds]bool {
	var a [NumKinds]bool
	for i := range a {
		a[i] = true
	}
	return a
}

func TestClassify(t *testing.T) {
	// Deployments / StatefulSets (READY x/y)
	var kc KindCounts
	accumulate(Kinds[KindDeployments], cols("NAME", "READY"), []kube.Row{
		makeRow("default", "a", "a", "2/2"),
		makeRow("default", "b", "b", "1/3"),
		makeRow("prod", "c", "c", "0/0"),
		makeRow("prod", "d", "d", "not-a-ratio"),
	}, &kc)
	if kc.Total != (Count{OK: 3, Bad: 1}) {
		t.Fatalf("deployments total = %+v, want {3 1}", kc.Total)
	}
	if kc.ByNS["default"] != (Count{OK: 1, Bad: 1}) || kc.ByNS["prod"] != (Count{OK: 2, Bad: 0}) {
		t.Fatalf("deployments byNS = %+v", kc.ByNS)
	}

	// DaemonSets / ReplicaSets (DESIRED / READY numbers)
	var rs KindCounts
	accumulate(Kinds[KindReplicaSets], cols("NAME", "DESIRED", "READY"), []kube.Row{
		makeRow("default", "r1", "r1", 3, 3),
		makeRow("default", "r2", "r2", 3.0, 2.5),
		makeRow("default", "r3", "r3", "bad", "2"),
	}, &rs)
	if rs.Total != (Count{OK: 2, Bad: 1}) {
		t.Fatalf("replicasets total = %+v, want {2 1}", rs.Total)
	}
	// Missing READY column -> all ok
	var noReady KindCounts
	accumulate(Kinds[KindDeployments], cols("NAME"), []kube.Row{makeRow("default", "x", "x")}, &noReady)
	if noReady.Total != (Count{OK: 1, Bad: 0}) {
		t.Fatalf("no-ready = %+v", noReady.Total)
	}

	// Pods
	var pods KindCounts
	accumulate(Kinds[KindPods], cols("NAME", "READY", "STATUS"), []kube.Row{
		makeRow("default", "p1", "p1", "1/1", "Running"),
		makeRow("default", "p2", "p2", "0/1", "Completed"),
		makeRow("default", "p3", "p3", "0/1", "Terminating"),
		makeRow("default", "p4", "p4", "0/1", "Running"),
		makeRow("default", "p5", "p5", false, "Running"),
		makeRow("default", "p6", "p6", "0/1", "Pending"),
		makeRow("default", "p7", "p7", "0/1", "CrashLoopBackOff"),
	}, &pods)
	if pods.Total != (Count{OK: 3, Bad: 4}) {
		t.Fatalf("pods total = %+v, want {3 4}", pods.Total)
	}

	// Pod classifier fallback branches (no STATUS column)
	if rowClassifier("pod", cols("TYPE"))(makeRow("d", "x", "Warning").Cells) {
		t.Fatal("Warning type should be bad")
	}
	if !rowClassifier("pod", cols("COMPLETIONS"))(makeRow("d", "x", "1/1").Cells) {
		t.Fatal("1/1 completions should be ok")
	}
	if rowClassifier("pod", cols("COMPLETIONS"))(makeRow("d", "x", "0/1").Cells) {
		t.Fatal("0/1 completions should be bad")
	}
	if rowClassifier("pod", cols("READY"))(makeRow("d", "x", "0/1").Cells) {
		t.Fatal("0/1 ready should be bad")
	}
	if !rowClassifier("pod", cols("NAME"))(makeRow("d", "x", "x").Cells) {
		t.Fatal("plain row should be ok")
	}

	// Jobs
	var jobs KindCounts
	accumulate(Kinds[KindJobs], cols("NAME", "STATUS"), []kube.Row{
		makeRow("default", "j1", "j1", "Complete"),
		makeRow("default", "j2", "j2", "Running"),
		makeRow("default", "j3", "j3", "Failed"),
	}, &jobs)
	if jobs.Total != (Count{OK: 2, Bad: 1}) {
		t.Fatalf("jobs total = %+v, want {2 1}", jobs.Total)
	}

	// Events
	var evs KindCounts
	accumulate(Kinds[KindEvents], cols("TYPE"), []kube.Row{
		makeRow("default", "e1", "Normal"),
		makeRow("default", "e2", "Warning"),
	}, &evs)
	if evs.Total != (Count{OK: 1, Bad: 1}) {
		t.Fatalf("events total = %+v, want {1 1}", evs.Total)
	}

	// PersistentVolumes (cluster-scoped; tracked by ClaimNamespace)
	pv1 := makeRow("", "pv1", "pv1", "Bound")
	pv1.ClaimNamespace = "kube-system"
	pv2 := makeRow("", "pv2", "pv2", "Available")
	pv3 := makeRow("", "pv3", "pv3", "Failed")
	pv3.ClaimNamespace = "default"
	var pvs KindCounts
	accumulate(Kinds[KindPersistentVolumes], cols("NAME", "STATUS"), []kube.Row{pv1, pv2, pv3}, &pvs)
	if pvs.Total != (Count{OK: 2, Bad: 1}) {
		t.Fatalf("pvs total = %+v, want {2 1}", pvs.Total)
	}
	if pvs.ByNS["kube-system"] != (Count{OK: 1, Bad: 0}) || pvs.ByNS["default"] != (Count{OK: 0, Bad: 1}) {
		t.Fatalf("pvs byNS = %+v", pvs.ByNS)
	}

	// Edge cases in cellText / parseRatio / default judge
	if cellText(nil) != "" || cellText(json.RawMessage(`{}`)) != "" || cellText(json.RawMessage(`null`)) != "" || cellText(json.RawMessage(`{bad`)) != "" {
		t.Fatal("unexpected non-empty cellText")
	}
	if cellAt(nil, 5) != "" || cellAt(nil, -1) != "" {
		t.Fatal("cellAt bounds failed")
	}
	if _, _, ok := parseRatio("99999999999999999999999999/1"); ok {
		t.Fatal("overflow ratio should not parse")
	}
	if !rowClassifier("unknown", nil)(nil) {
		t.Fatal("default judge should return true")
	}
}

func TestParseRange(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want string
		ok   bool
	}{
		{"", "20m", true},
		{"20m", "20m", true},
		{"1h", "1h", true},
		{"6h", "6h", true},
		{"24h", "24h", true},
		{"5m", "", false},
	} {
		rg, ok := ParseRange(tc.in)
		if ok != tc.ok || (ok && rg.Name != tc.want) {
			t.Fatalf("ParseRange(%q) = (%v, %v), want (%q, %v)", tc.in, rg.Name, ok, tc.want, tc.ok)
		}
	}
}

func TestStoreFineCoarseAndFiltering(t *testing.T) {
	base := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	now := base
	st := New(func() time.Time { return now })
	// Empty store query
	empty := st.Query("default", QueryOptions{AllowedKinds: allAllowed(), AllowUsage: true})
	if empty.Range != "20m" || len(empty.Counts) != 0 || empty.Usage != nil {
		t.Fatalf("empty query = %+v", empty)
	}
	// Empty snapshot (no sampled kinds) is ignored
	st.RecordSnapshot("default", Snapshot{})
	// Invalid usage is ignored; >100 is clamped
	st.RecordUsage("default", -1, 50)
	st.RecordUsage("default", 150, 120)

	makeSnap := func(defOK, defBad, ksOK, ksBad, pvAllOK, pvKsOK int32) Snapshot {
		var s Snapshot
		s.Sampled[KindPods] = true
		s.Counts[KindPods] = KindCounts{
			Total: Count{OK: defOK + ksOK, Bad: defBad + ksBad},
			ByNS: map[string]Count{
				"default":     {OK: defOK, Bad: defBad},
				"kube-system": {OK: ksOK, Bad: ksBad},
				"empty-ns":    {OK: 0, Bad: 0},
			},
		}
		s.Sampled[KindPersistentVolumes] = true
		s.Counts[KindPersistentVolumes] = KindCounts{
			Total: Count{OK: pvAllOK, Bad: 0},
			ByNS:  map[string]Count{"kube-system": {OK: pvKsOK, Bad: 0}},
		}
		return s
	}

	// Feed 25 hours of samples (every 5m, plus two fine samples in the last minute to exercise merge & peak bad)
	for m := 0; m <= 25*60; m += 5 {
		now = base.Add(time.Duration(m) * time.Minute)
		bad := int32(0)
		if m%30 == 0 {
			bad = 2
		}
		st.RecordSnapshot("default", makeSnap(5, bad, 3, 1, 4, 1))
		st.RecordUsage("default", 20+(m%30), 40+(m%20))
	}
	// Same 5m bucket: higher bad replaces in coarse; fine records if >= 15s apart
	now = now.Add(30 * time.Second)
	st.RecordSnapshot("", makeSnap(5, 4, 3, 1, 4, 1))
	st.RecordUsage("", 60, 70)
	// Within 5s: fine deduplicates, coarse still merges
	now = now.Add(2 * time.Second)
	st.RecordSnapshot("", makeSnap(5, 1, 3, 0, 4, 1))
	st.RecordUsage("", 30, 50)

	// Query 20m, all namespaces, no hide
	h20 := st.Query("", QueryOptions{Range: Range20m, AllowedKinds: allAllowed(), AllowUsage: true})
	if h20.StepSec != 30 || h20.Slots != 40 {
		t.Fatalf("h20 meta = %+v", h20)
	}
	if len(h20.Counts["pods"]) == 0 || h20.Counts["pods"][len(h20.Counts["pods"])-1][1] != 5 {
		t.Fatalf("h20 pods tail = %+v", h20.Counts["pods"])
	}
	if h20.Counts["persistentvolumes"][len(h20.Counts["persistentvolumes"])-1][0] != 4 {
		t.Fatalf("h20 pv = %+v", h20.Counts["persistentvolumes"])
	}
	if h20.Usage == nil || len(h20.Usage.CPU) == 0 {
		t.Fatalf("h20 usage = %+v", h20.Usage)
	}
	// Unsampled kind (deployments) must be omitted
	if _, ok := h20.Counts["deployments"]; ok {
		t.Fatal("unsampled deployments should be omitted")
	}

	// Query 1h with Hide(kube-system): kube-system pods AND kube-system-bound PVs excluded
	hideKS := func(ns, _ string) bool { return ns == "kube-system" }
	h1 := st.Query("default", QueryOptions{Range: Range1h, AllowedKinds: allAllowed(), Hide: hideKS})
	lastPods := h1.Counts["pods"][len(h1.Counts["pods"])-1]
	if *lastPods != (Pair{5, 4}) {
		t.Fatalf("hide kube-system pods = %v, want [5 4]", *lastPods)
	}
	lastPV := h1.Counts["persistentvolumes"][len(h1.Counts["persistentvolumes"])-1]
	if *lastPV != (Pair{3, 0}) {
		t.Fatalf("hide kube-system pv = %v, want [3 0]", *lastPV)
	}
	if h1.Usage != nil {
		t.Fatal("usage should be omitted when AllowUsage is false")
	}

	// Query specific namespace ("default") and an empty/unseen namespace ("ghost")
	hDef := st.Query("default", QueryOptions{Range: Range20m, Namespace: "default", AllowedKinds: allAllowed()})
	if *hDef.Counts["pods"][len(hDef.Counts["pods"])-1] != (Pair{5, 4}) {
		t.Fatalf("default ns pods = %v", *hDef.Counts["pods"][len(hDef.Counts["pods"])-1])
	}
	hGhost := st.Query("default", QueryOptions{Range: Range20m, Namespace: "ghost", AllowedKinds: allAllowed()})
	if *hGhost.Counts["pods"][len(hGhost.Counts["pods"])-1] != (Pair{0, 0}) {
		t.Fatalf("ghost ns pods = %v, want [0 0]", *hGhost.Counts["pods"][len(hGhost.Counts["pods"])-1])
	}

	// Query with ScopedNS (namespace-scoped user)
	var scoped [NumKinds][]string
	scoped[KindPods] = []string{"default", "kube-system"}
	var allowPodsOnly [NumKinds]bool
	allowPodsOnly[KindPods] = true
	hScoped := st.Query("default", QueryOptions{Range: Range6h, ScopedNS: &scoped, AllowedKinds: allowPodsOnly, Hide: hideKS})
	if len(hScoped.Counts) != 1 || len(hScoped.Counts["pods"]) == 0 {
		t.Fatalf("scoped 6h = %+v", hScoped.Counts)
	}
	if *hScoped.Counts["pods"][len(hScoped.Counts["pods"])-1] != (Pair{5, 4}) {
		t.Fatalf("scoped pods = %v, want [5 4]", *hScoped.Counts["pods"][len(hScoped.Counts["pods"])-1])
	}

	// Query 24h coarse with usage & gaps
	h24 := st.Query("default", QueryOptions{Range: Range24h, AllowedKinds: allAllowed(), AllowUsage: true})
	if h24.Slots != 48 || h24.StepSec != 1800 || len(h24.Counts["pods"]) != 48 || h24.Usage == nil || len(h24.Usage.CPU) != 48 {
		t.Fatalf("h24 = slots %d pods %d usage %v", h24.Slots, len(h24.Counts["pods"]), h24.Usage != nil)
	}

	// Advance time past hold to verify interior gaps (nil) & coarse hold
	now = now.Add(2 * time.Hour)
	st.RecordSnapshot("default", makeSnap(2, 0, 0, 0, 1, 0))
	st.RecordUsage("default", 15, 25)
	hGap := st.Query("default", QueryOptions{Range: Range6h, AllowedKinds: allAllowed(), AllowUsage: true})
	hasNil := false
	for _, p := range hGap.Counts["pods"] {
		if p == nil {
			hasNil = true
			break
		}
	}
	if !hasNil {
		t.Fatal("expected nil interior gap in 6h series after 2h outage")
	}

	// Fine interior gap after 10m outage
	now = now.Add(10 * time.Minute)
	st.RecordSnapshot("default", makeSnap(1, 0, 0, 0, 1, 0))
	st.RecordUsage("default", 10, 20)
	hFineGap := st.Query("default", QueryOptions{Range: Range20m, AllowedKinds: allAllowed(), AllowUsage: true})
	hasFineNil := false
	for _, p := range hFineGap.Counts["pods"] {
		if p == nil {
			hasFineNil = true
			break
		}
	}
	if !hasFineNil {
		t.Fatal("expected nil interior gap in 20m series after 10m outage")
	}

	// Forget clears cluster history
	st.Forget("default")
	if len(st.Query("default", QueryOptions{Range: Range20m, AllowedKinds: allAllowed()}).Counts) != 0 {
		t.Fatal("Forget did not clear history")
	}
}

func TestStoreTruncationAndNegativeClamp(t *testing.T) {
	now := time.Date(2026, 12, 12, 12, 0, 0, 0, time.UTC)
	st := New(func() time.Time { return now })
	// Exceed maxTrackedNamespaces -> truncated sample fails closed when Hide != nil
	var s Snapshot
	s.Sampled[KindPods] = true
	s.Counts[KindPods] = KindCounts{Total: Count{OK: 2000}, ByNS: map[string]Count{}}
	for i := range maxTrackedNamespaces + 5 {
		s.Counts[KindPods].ByNS[fmt.Sprintf("ns-%d", i)] = Count{OK: 1}
	}
	st.RecordSnapshot("big", s)
	// Without Hide: returns total
	if h := st.Query("big", QueryOptions{Range: Range20m, AllowedKinds: allAllowed()}); len(h.Counts["pods"]) == 0 {
		t.Fatal("expected total without hide")
	}
	// With Hide: truncated sample omitted (fail closed)
	if h := st.Query("big", QueryOptions{Range: Range20m, AllowedKinds: allAllowed(), Hide: func(string, string) bool { return false }}); len(h.Counts["pods"]) != 0 {
		t.Fatalf("expected truncated sample hidden, got %+v", h.Counts["pods"])
	}
	// Merge into coarse preserves truncated flag and merges new namespaces
	now = now.Add(30 * time.Second)
	var s2 Snapshot
	s2.Sampled[KindPods] = true
	s2.Counts[KindPods] = KindCounts{Total: Count{OK: 1, Bad: 1}, ByNS: map[string]Count{"ns-0": {OK: 1, Bad: 1}}}
	st.RecordSnapshot("big", s2)
	// Also test merge when next has no ns entries and when total < subtracted (clamped to 0)
	var s3 Snapshot
	s3.Sampled[KindEvents] = true
	s3.Counts[KindEvents] = KindCounts{Total: Count{OK: 1, Bad: 0}, ByNS: map[string]Count{"secret-ns": {OK: 5, Bad: 2}}}
	st.RecordSnapshot("clamp", s3)
	st.RecordSnapshot("clamp", Snapshot{Sampled: [NumKinds]bool{KindEvents: true}}) // empty ns merge
	hc := st.Query("clamp", QueryOptions{Range: Range20m, AllowedKinds: allAllowed(), Hide: func(ns, _ string) bool { return ns == "secret-ns" }})
	if *hc.Counts["events"][0] != (Pair{0, 0}) {
		t.Fatalf("clamped = %v, want [0 0]", *hc.Counts["events"][0])
	}
}

type fakeLister struct {
	pages map[string][]*kube.Table
	errs  map[string]error
}

func (f *fakeLister) ListTable(_ context.Context, gvr kube.GVR, _ string, _ kube.Selectors, cont string) (*kube.Table, error) {
	if err := f.errs[gvr.Resource]; err != nil {
		return nil, err
	}
	ps := f.pages[gvr.Resource]
	if len(ps) == 0 {
		return &kube.Table{Columns: cols("NAME", "STATUS", "READY", "TYPE")}, nil
	}
	idx := 0
	if cont != "" {
		idx = 1
	}
	if idx >= len(ps) {
		return &kube.Table{}, nil
	}
	return ps[idx], nil
}

func TestSampleAndStart(t *testing.T) {
	p1 := &kube.Table{
		Columns: cols("NAME", "READY", "STATUS"),
		Rows:    []kube.Row{makeRow("default", "p1", "p1", "1/1", "Running")},
	}
	p1.Metadata.Continue = "next"
	p2 := &kube.Table{
		Columns: cols("NAME", "READY", "STATUS"),
		Rows:    []kube.Row{makeRow("default", "p2", "p2", "0/1", "CrashLoopBackOff")},
	}
	fl := &fakeLister{
		pages: map[string][]*kube.Table{"pods": {p1, p2}},
		errs:  map[string]error{"events": errors.New("forbidden")},
	}
	snap := Sample(context.Background(), fl)
	if !snap.Sampled[KindPods] || snap.Counts[KindPods].Total != (Count{OK: 1, Bad: 1}) {
		t.Fatalf("Sample pods = %+v", snap.Counts[KindPods])
	}
	if snap.Sampled[KindEvents] {
		t.Fatal("events should not be sampled on error")
	}

	// Cancelled context stops Sample cleanly
	cctx, ccancel := context.WithCancel(context.Background())
	ccancel()
	_ = Sample(cctx, fl)

	// Start sampler: test default options, failure backoff, recovery, and removed cluster cleanup
	st := New(nil)
	var failFirst atomic.Bool
	failFirst.Store(true)
	var calls atomic.Int32
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	st.Start(ctx, func() []ClusterTarget {
		n := calls.Add(1)
		targets := []ClusterTarget{
			{
				ID: "default",
				Client: func() (TableLister, error) {
					if failFirst.Load() {
						return nil, errors.New("down")
					}
					return fl, nil
				},
			},
		}
		if n == 1 {
			targets = append(targets, ClusterTarget{
				ID: "ephemeral",
				Client: func() (TableLister, error) {
					return &fakeLister{errs: map[string]error{"deployments": errors.New("x"), "replicasets": errors.New("x"), "statefulsets": errors.New("x"), "daemonsets": errors.New("x"), "pods": errors.New("x"), "events": errors.New("x"), "jobs": errors.New("x"), "persistentvolumes": errors.New("x")}}, nil
				},
			})
		}
		return targets
	}, SamplerOptions{Interval: 5 * time.Millisecond, Timeout: time.Second, MaxBackoff: 10 * time.Millisecond})

	// Wait for first failure + backoff skip, then recover
	time.Sleep(15 * time.Millisecond)
	failFirst.Store(false)
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		h := st.Query("default", QueryOptions{Range: Range20m, AllowedKinds: allAllowed()})
		if len(h.Counts["pods"]) > 0 {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if len(st.Query("default", QueryOptions{Range: Range20m, AllowedKinds: allAllowed()}).Counts["pods"]) == 0 {
		t.Fatal("sampler never recorded pods after recovery")
	}
	cancel()

	// Exercise SamplerOptions.defaults() with zero values
	var defOpt SamplerOptions
	defOpt.defaults()
	if defOpt.Interval != 30*time.Second || defOpt.Timeout != 15*time.Second || defOpt.MaxBackoff != 5*time.Minute || defOpt.Logger == nil {
		t.Fatalf("defaults = %+v", defOpt)
	}
}
