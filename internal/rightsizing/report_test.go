package rightsizing

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

func TestPVCQueriesGolden(t *testing.T) {
	q := BuildPVCQueries(7 * 24 * time.Hour)
	const used = `max by (namespace, persistentvolumeclaim) (kubelet_volume_stats_used_bytes)`
	want := PVCQueries{
		Now:         used,
		P95:         `quantile_over_time(0.95, (` + used + `)[168h:5m])`,
		Max:         `max_over_time((` + used + `)[168h:1m])`,
		Start:       `max by (namespace, persistentvolumeclaim) (max_over_time(kubelet_volume_stats_used_bytes[1h] offset 167h))`,
		SlopePerDay: `deriv((` + used + `)[168h:5m]) * 86400`,
	}
	if q != want {
		t.Errorf("%+v\nwant %+v", q, want)
	}
	// A long window is read at a coarser step; a one-day window offsets 23h.
	long := BuildPVCQueries(90 * 24 * time.Hour)
	if !strings.HasSuffix(long.P95, ")[2160h:30m])") || !strings.HasSuffix(long.Max, ")[2160h:10m])") || !strings.Contains(long.Start, "offset 2159h") {
		t.Errorf("%+v", long)
	}
	if got := BuildPVCQueries(24 * time.Hour).Start; !strings.HasSuffix(got, "offset 23h))") {
		t.Errorf("%s", got)
	}
}

func TestNodeQueriesGolden(t *testing.T) {
	ne := BuildNodeExporterQueries(24 * time.Hour)
	want := NodeQueries{
		Label:  "instance",
		CPUP95: `quantile_over_time(0.95, (sum by (instance) (rate(node_cpu_seconds_total{mode!="idle"}[5m])) * 1000)[24h:5m])`,
		CPUMax: `max_over_time((sum by (instance) (rate(node_cpu_seconds_total{mode!="idle"}[5m])) * 1000)[24h:1m])`,
		MemP95: `quantile_over_time(0.95, (max by (instance) (node_memory_MemTotal_bytes - node_memory_MemAvailable_bytes))[24h:5m])`,
		MemMax: `max_over_time((max by (instance) (node_memory_MemTotal_bytes - node_memory_MemAvailable_bytes))[24h:1m])`,
	}
	if ne != want {
		t.Errorf("%+v\nwant %+v", ne, want)
	}
	ca := BuildCadvisorQueries(24 * time.Hour)
	if ca.Label != "node" || !strings.Contains(ca.CPUP95, `sum by (node) (rate(container_cpu_usage_seconds_total{container!="",container!="POD",pod!=""}[5m])) * 1000`) ||
		!strings.Contains(ca.MemMax, `sum by (node) (container_memory_working_set_bytes{container!="",container!="POD",pod!=""})`) {
		t.Errorf("%+v", ca)
	}
}

// fake is a Prometheus answering by the metric name in the query.
type fake struct {
	calls atomic.Int32
	fn    func(expr string) ([]Sample, error)
}

func (f *fake) query(_ context.Context, expr string) ([]Sample, error) {
	f.calls.Add(1)
	return f.fn(expr)
}

func pvcSample(ns, name string, v float64) Sample {
	return Sample{Labels: map[string]string{"namespace": ns, "persistentvolumeclaim": name}, Value: v}
}

func TestBuildPVCs(t *testing.T) {
	gib := float64(GiB)
	f := &fake{fn: func(expr string) ([]Sample, error) {
		switch {
		case strings.HasPrefix(expr, "deriv"):
			return []Sample{pvcSample("shop", "data", gib*86400/86400), pvcSample("shop", "neg", -5)}, nil
		case strings.HasPrefix(expr, "quantile_over_time"):
			return []Sample{pvcSample("shop", "data", 38*gib)}, nil
		case strings.HasPrefix(expr, "max_over_time"):
			return []Sample{pvcSample("shop", "data", 41*gib)}, nil
		case strings.Contains(expr, "offset"):
			return []Sample{pvcSample("shop", "data", 10*gib)}, nil
		}
		return []Sample{pvcSample("shop", "data", 40*gib), pvcSample("shop", "logs", 1*gib), pvcSample("secret-ns", "hidden", 99*gib)}, nil
	}}
	infos := []PVCInfo{
		{Namespace: "shop", Name: "data", StorageClass: "fast", Phase: "Bound", SpecBytes: 100 * GiB, StatusBytes: 100 * GiB},
		{Namespace: "shop", Name: "logs", StorageClass: "fast", Phase: "Bound", SpecBytes: 20 * GiB},
		{Namespace: "shop", Name: "idle", Phase: "Pending", SpecBytes: 8 * GiB},
		{Namespace: "ops", Name: "db", StorageClass: "slow", Phase: "Bound", SpecBytes: 50 * GiB, StatusBytes: 50 * GiB},
	}
	col := &Collector{}
	sec, notes := BuildPVCs(context.Background(), col, "default#1", f.query, infos, 30*24*time.Hour, DefaultParams())
	if len(notes) != 0 || !sec.Available || sec.HorizonDays != 90 || sec.StepGiB != 5 || sec.StepLarge != 10 || sec.StepAbove != 50 {
		t.Fatalf("%+v %v", sec, notes)
	}
	by := map[string]PVCRow{}
	for _, r := range sec.Rows {
		by[r.Namespace+"/"+r.Name] = r
	}
	// The series of a volume that was not listed (secret-ns/hidden) is not in the report.
	if len(sec.Rows) != 4 || by["secret-ns/hidden"].Name != "" {
		t.Fatalf("%+v", sec.Rows)
	}
	d := by["shop/data"]
	// 40 GiB now, 10 at the start of 30 days: 1 GiB a day -> (40+90) x 1.2 = 156 -> 160.
	if d.CapacityBytes != 100*GiB || d.SuggestedBytes != 160*GiB || d.Status != PVCUnder || d.GrowthSource != GrowthPeriod ||
		d.Usage == nil || d.Usage.P95 != 38*GiB || d.Usage.Max != 41*GiB || d.Usage.AtStart != 10*GiB {
		t.Errorf("%+v %+v", d, d.Usage)
	}
	// logs: no value at the start and no trend: not growing; 1 GiB x 1.2 rounds up to one step.
	l := by["shop/logs"]
	if l.CapacityBytes != 20*GiB || l.SuggestedBytes != 5*GiB || l.Status != PVCOver {
		t.Errorf("%+v", l)
	}
	// No use known: unchanged, no-data.
	if i := by["shop/idle"]; i.Status != PVCNoData || i.SuggestedBytes != 8*GiB || i.Usage != nil {
		t.Errorf("%+v", i)
	}
	if o := by["ops/db"]; o.Status != PVCNoData || o.CapacityBytes != 50*GiB {
		t.Errorf("%+v", o)
	}
	// Totals per namespace and per class, before and after.
	if sec.Total.Count != 4 || sec.Total.BeforeBytes != (100+20+8+50)*GiB || sec.Total.AfterBytes != (160+5+8+50)*GiB || sec.Total.NoData != 2 {
		t.Errorf("%+v", sec.Total)
	}
	if len(sec.ByNamespace) != 2 || sec.ByNamespace[0].Key != "ops" || sec.ByNamespace[1].BeforeBytes != 128*GiB {
		t.Errorf("%+v", sec.ByNamespace)
	}
	if len(sec.ByClass) != 3 || sec.ByClass[0].Key != "(none)" {
		t.Errorf("%+v", sec.ByClass)
	}
	// The same window is answered from the cache.
	n := f.calls.Load()
	BuildPVCs(context.Background(), col, "default#1", f.query, infos, 30*24*time.Hour, DefaultParams())
	if f.calls.Load() != n {
		t.Errorf("%d calls, want %d", f.calls.Load(), n)
	}
	// Another source does not share it.
	BuildPVCs(context.Background(), col, "other#1", f.query, infos, 30*24*time.Hour, DefaultParams())
	if f.calls.Load() != 2*n {
		t.Errorf("%d calls, want %d", f.calls.Load(), 2*n)
	}
}

func TestBuildPVCsWithoutPrometheus(t *testing.T) {
	sec, _ := BuildPVCs(context.Background(), &Collector{}, "x", nil, []PVCInfo{{Namespace: "a", Name: "b", SpecBytes: 10 * GiB}}, 7*24*time.Hour, DefaultParams())
	if sec.Available || sec.Message != NeedsPrometheus || len(sec.Rows) != 1 || sec.Rows[0].Status != PVCNoData || sec.Total.BeforeBytes != 10*GiB {
		t.Errorf("%+v", sec)
	}
	// A server that fails does not fail the report.
	f := &fake{fn: func(string) ([]Sample, error) { return nil, errors.New("down") }}
	sec, notes := BuildPVCs(context.Background(), &Collector{}, "y", f.query, []PVCInfo{{Namespace: "a", Name: "b", SpecBytes: 10 * GiB}}, 7*24*time.Hour, DefaultParams())
	if sec.Available || len(notes) == 0 || sec.Rows[0].Status != PVCNoData {
		t.Errorf("%+v %v", sec, notes)
	}
}

func TestCollectorBounds(t *testing.T) {
	now := time.Unix(1000, 0)
	c := &Collector{Now: func() time.Time { return now }}
	calls := 0
	q := func(context.Context, string) ([]Sample, error) {
		calls++
		return make([]Sample, maxAnswerSeries+5), nil
	}
	s, _ := c.Do(context.Background(), "a", q, "x")
	if len(s) != maxAnswerSeries {
		t.Errorf("%d series", len(s))
	}
	c.Do(context.Background(), "a", q, "x")
	if calls != 1 {
		t.Errorf("%d calls", calls)
	}
	now = now.Add(reportFresh + time.Second)
	c.Do(context.Background(), "a", q, "x")
	if calls != 2 {
		t.Errorf("%d calls after expiry", calls)
	}
	for i := range maxCached + 10 {
		c.Do(context.Background(), "a", q, strings.Repeat("y", i+1))
	}
	if len(c.cache) > maxCached {
		t.Errorf("%d cached", len(c.cache))
	}
}

func obj(t *testing.T, js string) kube.Object {
	t.Helper()
	var o kube.Object
	dec := json.NewDecoder(strings.NewReader(js))
	dec.UseNumber()
	if err := dec.Decode(&o); err != nil {
		t.Fatal(err)
	}
	return o
}

func TestParsePVC(t *testing.T) {
	p := ParsePVC(obj(t, `{"metadata":{"namespace":"shop","name":"data"},"spec":{"storageClassName":"fast","volumeName":"pv-1","resources":{"requests":{"storage":"50Gi"}}},"status":{"phase":"Bound","capacity":{"storage":"60Gi"}}}`))
	want := PVCInfo{Namespace: "shop", Name: "data", StorageClass: "fast", Phase: "Bound", VolumeName: "pv-1", SpecBytes: 50 * GiB, StatusBytes: 60 * GiB}
	if p != want {
		t.Errorf("%+v", p)
	}
	if p := ParsePVC(obj(t, `{"metadata":{"namespace":"a","name":"b"},"spec":{"resources":{"requests":{"storage":"junk"}}}}`)); p.SpecBytes != 0 || p.StatusBytes != 0 {
		t.Errorf("%+v", p)
	}
}

const nodeJSON = `{"metadata":{"name":"w1","labels":{"node-role.kubernetes.io/worker":"","topology.kubernetes.io/zone":"z1","node.kubernetes.io/instance-type":"m5.xlarge"}},
 "spec":{},"status":{"conditions":[{"type":"Ready","status":"True"}],"addresses":[{"type":"InternalIP","address":"10.0.0.5"},{"type":"Hostname","address":"w1"}],
 "capacity":{"cpu":"4","memory":"16Gi","ephemeral-storage":"100Gi"},"allocatable":{"cpu":"3920m","memory":"15Gi","ephemeral-storage":"90Gi"}}}`

func TestParseNode(t *testing.T) {
	n := ParseNode(obj(t, nodeJSON))
	if n.Name != "w1" || n.Zone != "z1" || n.InstanceType != "m5.xlarge" || !n.Ready || len(n.Roles) != 1 || n.Roles[0] != "worker" {
		t.Errorf("%+v", n)
	}
	if n.Capacity != (NodeRes{4000, 16 * GiB, 100 * GiB}) || n.Allocatable != (NodeRes{3920, 15 * GiB, 90 * GiB}) {
		t.Errorf("%+v", n)
	}
	if len(n.Addresses) != 3 || n.Addresses[1] != "10.0.0.5" {
		t.Errorf("%v", n.Addresses)
	}
}

func TestParsePod(t *testing.T) {
	// Containers add up; an init container counts only when larger; a sidecar adds;
	// a limit without a request is the request.
	p, ok := ParsePod(obj(t, `{"spec":{"nodeName":"w1",
	  "containers":[{"resources":{"requests":{"cpu":"100m","memory":"100Mi"},"limits":{"cpu":"200m","memory":"200Mi"}}},{"resources":{"limits":{"cpu":"300m","memory":"50Mi"}}}],
	  "initContainers":[{"resources":{"requests":{"cpu":"1","memory":"10Mi"}}},{"restartPolicy":"Always","resources":{"requests":{"cpu":"50m","memory":"5Mi"}}}],
	  "overhead":{"cpu":"10m","memory":"1Mi"}},"status":{"phase":"Running"}}`))
	if !ok || p.Node != "w1" {
		t.Fatal(p, ok)
	}
	// requests: containers 100+300 = 400m, sidecar +50 = 450m; init 1000m is larger -> 1000m; + overhead 10 = 1010m.
	if p.Requests.CPUMilli != 1010 || p.Requests.MemBytes != 156*MiB {
		t.Errorf("%+v", p.Requests)
	}
	if p.Limits.CPUMilli != 510 || p.Limits.MemBytes != 251*MiB {
		t.Errorf("%+v", p.Limits)
	}
	for _, js := range []string{
		`{"spec":{"nodeName":"w1"},"status":{"phase":"Succeeded"}}`,
		`{"spec":{"nodeName":"w1"},"status":{"phase":"Failed"}}`,
		`{"spec":{},"status":{"phase":"Pending"}}`,
	} {
		if _, ok := ParsePod(obj(t, js)); ok {
			t.Errorf("%s has a load", js)
		}
	}
}

func nodeSample(label, v string, x float64) Sample {
	return Sample{Labels: map[string]string{label: v}, Value: x}
}

func TestBuildNodes(t *testing.T) {
	infos := []NodeInfo{ParseNode(obj(t, nodeJSON)), {Name: "cp1", Roles: []string{"control-plane"}, Capacity: NodeRes{2000, 8 * GiB, 0}, Allocatable: NodeRes{1900, 7 * GiB, 0}}}
	pods := []PodLoad{
		{Node: "w1", Requests: CPUMem{500, 1 * GiB}, Limits: CPUMem{1000, 2 * GiB}},
		{Node: "w1", Requests: CPUMem{250, 1 * GiB}},
		{Node: "cp1", Requests: CPUMem{100, 100 * MiB}},
		{Node: "gone", Requests: CPUMem{9999, 1}},
	}
	f := &fake{fn: func(expr string) ([]Sample, error) {
		if !strings.Contains(expr, "node_cpu_seconds_total") && !strings.Contains(expr, "node_memory_MemTotal_bytes") {
			t.Errorf("unexpected query %s", expr)
		}
		cpu := strings.Contains(expr, "node_cpu")
		max := strings.HasPrefix(expr, "max_over_time")
		v := 1.0
		switch {
		case cpu && max:
			v = 3000
		case cpu:
			v = 2000
		case max:
			v = 12 * float64(GiB)
		default:
			v = 10 * float64(GiB)
		}
		// By address for the worker, by name for the control plane, one stranger.
		return []Sample{nodeSample("instance", "10.0.0.5:9100", v), nodeSample("instance", "cp1:9100", v/2), nodeSample("instance", "10.9.9.9:9100", 1)}, nil
	}}
	sec, notes := BuildNodes(context.Background(), &Collector{}, "d", f.query, infos, pods, true, 7*24*time.Hour)
	if len(notes) != 0 || !sec.Available || !sec.UsageAvailable || sec.UsageSource != "node-exporter" || !sec.PodsKnown {
		t.Fatalf("%+v %v", sec, notes)
	}
	w := sec.Rows[1] // cp1, w1
	if w.Name != "w1" || *w.Pods != 2 || w.Requests.CPUMilli != 750 || w.Requests.MemBytes != 2*GiB || w.Limits.CPUMilli != 1000 {
		t.Errorf("%+v", w)
	}
	if w.Usage == nil || w.Usage.CPUP95 != 2000 || w.Usage.CPUMax != 3000 || w.Usage.MemP95 != 10*int64(GiB) || w.Usage.MemMax != 12*int64(GiB) {
		t.Errorf("%+v", w.Usage)
	}
	if c := sec.Rows[0]; c.Name != "cp1" || c.Usage == nil || c.Usage.CPUP95 != 1000 || *c.Pods != 1 {
		t.Errorf("%+v", c)
	}
	// Totals: the control plane is not a worker.
	tt := sec.Total
	if tt.Count != 2 || tt.Workers != 1 || tt.Capacity.CPUMilli != 6000 || tt.Allocatable.MemBytes != 22*GiB || tt.Requests.CPUMilli != 850 ||
		tt.UsageP95.CPUMilli != 3000 || tt.UsageMaxSum.CPUMilli != 4500 {
		t.Errorf("%+v", tt)
	}
}

func TestBuildNodesFallbacks(t *testing.T) {
	infos := []NodeInfo{ParseNode(obj(t, nodeJSON))}
	// No node-exporter: cadvisor by node label.
	f := &fake{fn: func(expr string) ([]Sample, error) {
		if strings.Contains(expr, "container_") {
			return []Sample{nodeSample("node", "w1", 500), nodeSample("node", "", 7)}, nil
		}
		return nil, nil
	}}
	sec, _ := BuildNodes(context.Background(), &Collector{}, "a", f.query, infos, nil, false, 24*time.Hour)
	if !sec.UsageAvailable || sec.UsageSource != "cadvisor" || sec.UsageMessage == "" || sec.Rows[0].Usage.CPUP95 != 500 {
		t.Errorf("%+v", sec)
	}
	// Pods unknown: no requests shown, and it says why.
	if sec.PodsKnown || sec.PodsMessage == "" || sec.Rows[0].Requests != nil || sec.Rows[0].Pods != nil {
		t.Errorf("%+v", sec)
	}
	// Nothing at all.
	none := &fake{fn: func(string) ([]Sample, error) { return nil, nil }}
	sec, _ = BuildNodes(context.Background(), &Collector{}, "b", none.query, infos, nil, true, 24*time.Hour)
	if sec.UsageAvailable || sec.UsageMessage == "" || sec.Rows[0].Usage != nil {
		t.Errorf("%+v", sec)
	}
	// A failing server.
	bad := &fake{fn: func(string) ([]Sample, error) { return nil, errors.New("boom") }}
	sec, notes := BuildNodes(context.Background(), &Collector{}, "c", bad.query, infos, nil, true, 24*time.Hour)
	if sec.UsageAvailable || len(notes) != 1 {
		t.Errorf("%+v %v", sec, notes)
	}
	// Without Prometheus.
	sec, _ = BuildNodes(context.Background(), &Collector{}, "e", nil, infos, nil, true, 24*time.Hour)
	if sec.UsageAvailable || sec.UsageMessage != NeedsPrometheus {
		t.Errorf("%+v", sec)
	}
}

func TestWorkloadTotals(t *testing.T) {
	rows := []Row{
		{Namespace: "b", Replicas: 2, Current: Resources{CPUReq: 100, CPULim: 200, MemReq: 10 * MiB, MemLim: 20 * MiB}, Usage: Usage{CPUP95: 50, MemP95: 5 * MiB},
			Advice: Advice{Status: StatusOver, Suggested: Resources{CPUReq: 60, MemReq: 6 * MiB}}},
		{Namespace: "a", Replicas: 3, Current: Resources{CPUReq: Unset, CPULim: 400, MemReq: Unset, MemLim: Unset},
			Advice: Advice{Status: StatusCollecting, Suggested: Resources{Unset, Unset, Unset, Unset}}},
		{Namespace: "b", Replicas: 1, Current: Resources{CPUReq: 10, CPULim: Unset, MemReq: MiB, MemLim: Unset}, Usage: Usage{CPUP95: 5},
			Advice: Advice{Status: StatusOK, Suggested: Resources{CPUReq: 10, MemReq: MiB}}},
	}
	per, all := WorkloadTotals(rows)
	if len(per) != 2 || per[0].Namespace != "a" {
		t.Fatalf("%+v", per)
	}
	// a: collecting: the suggestion is what it has (a limit without a request requests its limit).
	if a := per[0]; a.Collecting != 1 || a.CPUSuggested != 1200 || a.CPURequest != 0 || a.CPULimit != 1200 {
		t.Errorf("%+v", a)
	}
	b := per[1]
	if b.Containers != 2 || b.CPURequest != 210 || b.CPULimit != 400 || b.CPUP95 != 105 || b.CPUSuggested != 130 ||
		b.MemRequest != 21*MiB || b.MemP95 != 10*MiB || b.MemSuggested != 13*MiB {
		t.Errorf("%+v", b)
	}
	if all.Containers != 3 || all.CPUSuggested != 1330 || all.Collecting != 1 {
		t.Errorf("%+v", all)
	}
	if w := Workers(VMSpec{VCPU: 4, RAMGiB: 16}, 0.5, all); w.BySuggestedRequests.ByCPU != 1 || w.ByP95.Nodes != 1 {
		// 1330m / (4 x 0.5) is 0.665
		t.Errorf("%+v", w)
	}
}
