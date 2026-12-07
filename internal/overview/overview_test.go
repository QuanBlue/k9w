package overview

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

var now = time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

func ts(d time.Duration) string { return now.Add(-d).Format(time.RFC3339) }

func pod(t *testing.T, js string) podJSON {
	t.Helper()
	var p podJSON
	if err := json.Unmarshal([]byte(js), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClassifyPod(t *testing.T) {
	old := ts(time.Hour)
	cases := []struct {
		name, js, reason, sev string
	}{
		{"crash loop", `{"metadata":{"name":"a","namespace":"n","creationTimestamp":"` + old + `"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":7,"state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"reason":"Error","finishedAt":"` + ts(time.Minute) + `"}}}]}}`, ReasonCrashLoop, SevCrit},
		{"image pull", `{"metadata":{"name":"a","namespace":"n","creationTimestamp":"` + old + `"},"status":{"phase":"Pending","containerStatuses":[{"name":"c","image":"nope:1","state":{"waiting":{"reason":"ErrImagePull"}}}]}}`, ReasonImagePull, SevCrit},
		{"oom in the last state", `{"metadata":{"name":"a","namespace":"n","creationTimestamp":"` + old + `"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":1,"state":{"running":{}},"lastState":{"terminated":{"reason":"OOMKilled","finishedAt":"` + ts(10*time.Minute) + `"}}}]}}`, ReasonOOM, SevCrit},
		{"pending with its age", `{"metadata":{"name":"a","namespace":"n","creationTimestamp":"` + ts(5*time.Minute) + `"},"status":{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable","message":"0/1 nodes are available"}]}}`, ReasonPending, SevWarn},
		{"high restarts", `{"metadata":{"name":"a","namespace":"n","creationTimestamp":"` + old + `"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":6,"state":{"running":{}},"lastState":{"terminated":{"reason":"Error","finishedAt":"` + ts(2*time.Hour) + `"}}}]}}`, ReasonRestarts, SevWarn},
		{"evicted", `{"metadata":{"name":"a","namespace":"n","creationTimestamp":"` + old + `"},"status":{"phase":"Failed","reason":"Evicted","message":"low on memory"}}`, ReasonEvicted, SevWarn},
		{"config error", `{"metadata":{"name":"a","namespace":"n","creationTimestamp":"` + old + `"},"status":{"phase":"Pending","containerStatuses":[{"name":"c","state":{"waiting":{"reason":"CreateContainerConfigError","message":"secret \"x\" not found"}}}]}}`, ReasonConfig, SevCrit},
	}
	for _, c := range cases {
		it := classifyPod(pod(t, c.js), now)
		if it == nil || it.Reason != c.reason || it.Severity != c.sev || it.Kind != "Pod" || it.Namespace != "n" || it.Since.IsZero() {
			t.Errorf("%s: %+v", c.name, it)
		}
	}
	quiet := []struct{ name, js string }{
		{"succeeded", `{"metadata":{"name":"a","creationTimestamp":"` + old + `"},"status":{"phase":"Succeeded"}}`},
		{"pending a few seconds", `{"metadata":{"name":"a","creationTimestamp":"` + ts(20*time.Second) + `"},"status":{"phase":"Pending"}}`},
		{"being deleted", `{"metadata":{"name":"a","creationTimestamp":"` + old + `","deletionTimestamp":"` + ts(0) + `"},"status":{"phase":"Running","containerStatuses":[{"name":"c","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`},
		{"old restarts", `{"metadata":{"name":"a","creationTimestamp":"` + ts(72*time.Hour) + `"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":9,"state":{"running":{}},"lastState":{"terminated":{"reason":"Error","finishedAt":"` + ts(48*time.Hour) + `"}}}]}}`},
		{"old oom, few restarts", `{"metadata":{"name":"a","creationTimestamp":"` + ts(72*time.Hour) + `"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":1,"state":{"running":{}},"lastState":{"terminated":{"reason":"OOMKilled","finishedAt":"` + ts(3*time.Hour) + `"}}}]}}`},
		{"one restart", `{"metadata":{"name":"a","creationTimestamp":"` + old + `"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":1,"state":{"running":{}},"lastState":{"terminated":{"reason":"Error","finishedAt":"` + ts(time.Minute) + `"}}}]}}`},
	}
	for _, c := range quiet {
		if it := classifyPod(pod(t, c.js), now); it != nil {
			t.Errorf("%s: %+v", c.name, it)
		}
	}
}

func workload(t *testing.T, kind, js string) workloadJSON {
	t.Helper()
	var w workloadJSON
	if err := json.Unmarshal([]byte(js), &w); err != nil {
		t.Fatal(err)
	}
	w.Kind = kind
	return w
}

func TestClassifyWorkloadAndChanges(t *testing.T) {
	short := workload(t, "Deployment", `{"metadata":{"name":"web","namespace":"n","creationTimestamp":"`+ts(48*time.Hour)+`"},"spec":{"replicas":3},"status":{"readyReplicas":1,"conditions":[{"type":"Available","status":"False","lastTransitionTime":"`+ts(4*time.Minute)+`"}]}}`)
	if it := classifyWorkload(short, now); it == nil || it.Severity != SevWarn || it.Message != "1 of 3 ready" || !it.Since.Equal(now.Add(-4*time.Minute)) {
		t.Errorf("%+v", it)
	}
	none := workload(t, "StatefulSet", `{"metadata":{"name":"db","namespace":"n"},"spec":{"replicas":2},"status":{}}`)
	if it := classifyWorkload(none, now); it == nil || it.Severity != SevCrit {
		t.Errorf("%+v", it)
	}
	ds := workload(t, "DaemonSet", `{"metadata":{"name":"agent","namespace":"n"},"status":{"desiredNumberScheduled":3,"numberReady":2}}`)
	if it := classifyWorkload(ds, now); it == nil || !strings.Contains(it.Message, "2 of 3") {
		t.Errorf("%+v", it)
	}
	for _, w := range []workloadJSON{
		workload(t, "Deployment", `{"metadata":{"name":"ok"},"spec":{"replicas":2},"status":{"readyReplicas":2}}`),
		workload(t, "Deployment", `{"metadata":{"name":"zero"},"spec":{"replicas":0},"status":{}}`),
		workload(t, "DaemonSet", `{"metadata":{"name":"nowhere"},"status":{"desiredNumberScheduled":0}}`),
	} {
		if it := classifyWorkload(w, now); it != nil {
			t.Errorf("%s: %+v", w.Metadata.Name, it)
		}
	}

	mf := func(manager, sub string, d time.Duration, spec bool) string {
		fields := `{"f:metadata":{}}`
		if spec {
			fields = `{"f:spec":{"f:replicas":{}}}`
		}
		return fmt.Sprintf(`{"manager":%q,"operation":"Update","subresource":%q,"time":%q,"fieldsV1":%s}`, manager, sub, ts(d), fields)
	}
	ws := []workloadJSON{
		workload(t, "Deployment", `{"metadata":{"name":"scaled","namespace":"n","creationTimestamp":"`+ts(48*time.Hour)+`","managedFields":[`+mf("kubectl", "scale", 5*time.Minute, true)+`,`+mf("kube-controller-manager", "status", time.Minute, false)+`]},"spec":{"replicas":4}}`),
		workload(t, "Deployment", `{"metadata":{"name":"rolled","namespace":"n","creationTimestamp":"`+ts(48*time.Hour)+`","annotations":{"deployment.kubernetes.io/revision":"7"},"managedFields":[`+mf("helm", "", 20*time.Minute, true)+`]}}`),
		workload(t, "StatefulSet", `{"metadata":{"name":"restarted","namespace":"n","creationTimestamp":"`+ts(48*time.Hour)+`","managedFields":[`+mf("kubectl-rollout", "", 2*time.Minute, true)+`]}}`),
		workload(t, "Deployment", `{"metadata":{"name":"new","namespace":"n","creationTimestamp":"`+ts(30*time.Minute)+`","managedFields":[`+mf("kubectl-client-side-apply", "", 30*time.Minute, true)+`]}}`),
		workload(t, "Deployment", `{"metadata":{"name":"old","namespace":"n","creationTimestamp":"`+ts(48*time.Hour)+`","managedFields":[`+mf("helm", "", 3*time.Hour, true)+`]}}`),
		workload(t, "Deployment", `{"metadata":{"name":"meta-only","namespace":"n","creationTimestamp":"`+ts(48*time.Hour)+`","managedFields":[`+mf("kube-controller-manager", "", time.Minute, false)+`]}}`),
	}
	got := changes(ws, now)
	var lines []string
	for _, c := range got {
		lines = append(lines, c.Name+": "+c.What+" by "+c.By)
	}
	want := []string{"restarted: restarted or rolled back by kubectl-rollout", "scaled: scaled to 4 by kubectl", "rolled: rolled out revision 7 by helm", "new: created by kubectl-client-side-apply"}
	if strings.Join(lines, "\n") != strings.Join(want, "\n") {
		t.Errorf("got\n%s\nwant\n%s", strings.Join(lines, "\n"), strings.Join(want, "\n"))
	}
}

func TestClassifyClaimsJobsNodes(t *testing.T) {
	var p pvcJSON
	_ = json.Unmarshal([]byte(`{"metadata":{"name":"data","namespace":"n","creationTimestamp":"`+ts(10*time.Minute)+`"},"spec":{"storageClassName":"standard"},"status":{"phase":"Pending"}}`), &p)
	if it := classifyPVC(p, now, map[string]bool{}); it == nil || it.Kind != "PersistentVolumeClaim" {
		t.Errorf("%+v", it)
	}
	// Binding on first use and no pod yet: waiting as it should.
	if it := classifyPVC(p, now, map[string]bool{"standard": true}); it != nil {
		t.Errorf("%+v", it)
	}
	p.Metadata.Annotations = map[string]string{"volume.kubernetes.io/selected-node": "n1"}
	if it := classifyPVC(p, now, map[string]bool{"standard": true}); it == nil {
		t.Error("a claim a pod waits for is a problem")
	}
	var j jobJSON
	_ = json.Unmarshal([]byte(`{"metadata":{"name":"backup","namespace":"n"},"status":{"conditions":[{"type":"Failed","status":"True","reason":"BackoffLimitExceeded","lastTransitionTime":"`+ts(time.Hour)+`"}]}}`), &j)
	if it := classifyJob(j); it == nil || !strings.Contains(it.Message, "BackoffLimitExceeded") {
		t.Errorf("%+v", it)
	}
	var n nodeJSON
	_ = json.Unmarshal([]byte(`{"metadata":{"name":"n1"},"spec":{"unschedulable":true},"status":{"conditions":[{"type":"Ready","status":"False","reason":"KubeletNotReady"}],"allocatable":{"cpu":"2","memory":"4Gi"}}}`), &n)
	its := classifyNode(n)
	if len(its) != 2 || its[0].Reason != ReasonNotReady || its[0].Severity != SevCrit || its[1].Reason != ReasonCordoned {
		t.Errorf("%+v", its)
	}
	cl := summariseNodes([]nodeJSON{n}, map[string]kube.Usage{"n1": {CPU: 500, Mem: 1 << 30}}, nil)
	if cl.Nodes != 1 || cl.Ready != 0 || cl.Cordoned != 1 || cl.CPU == nil || cl.CPU.Used != 500 || cl.CPU.Alloc != 2000 || cl.Mem.Alloc != 4<<30 {
		t.Errorf("%+v", cl)
	}
	if cl := summariseNodes([]nodeJSON{n}, nil, &kube.StatusError{Code: 404}); cl.CPU != nil || cl.MetricsNote != "metrics-server is not installed" {
		t.Errorf("%+v", cl)
	}
}

func TestGroupEvents(t *testing.T) {
	ev := func(reason, name string, d time.Duration, count int) eventJSON {
		var e eventJSON
		_ = json.Unmarshal([]byte(fmt.Sprintf(`{"metadata":{"namespace":"n"},"type":"Warning","reason":%q,"message":"m %s","count":%d,"lastTimestamp":%q,"involvedObject":{"kind":"Pod","name":%q}}`, reason, name, count, ts(d), name)), &e)
		return e
	}
	got := groupEvents([]eventJSON{ev("BackOff", "a", 10*time.Minute, 3), ev("BackOff", "b", time.Minute, 5), ev("FailedMount", "c", 2*time.Minute, 1), ev("Old", "d", 2*time.Hour, 50)}, now)
	if len(got) != 2 || got[0].Reason != "BackOff" || got[0].Count != 2 || got[0].Occurrences != 8 || got[0].Object.Name != "b" || got[0].Object.Namespace != "n" || got[1].Reason != "FailedMount" {
		t.Errorf("%+v", got)
	}
}

// ---- Compute ----

// fakeReader answers lists from objects by GVR and namespace; denied GVRs answer 403.
type fakeReader struct {
	mu      sync.Mutex
	objs    map[string][]string // resource -> raw items (with their namespace)
	denied  map[string]bool     // resource -> 403
	calls   []string            // "resource ns"
	podUse  map[string]kube.Usage
	nodeUse map[string]kube.Usage
}

func (f *fakeReader) ListPage(_ context.Context, gvr kube.GVR, ns string, _ kube.Selectors, _ int, _ string) (*kube.RawList, error) {
	f.mu.Lock()
	f.calls = append(f.calls, gvr.Resource+" "+ns)
	f.mu.Unlock()
	if f.denied[gvr.Resource] {
		return nil, &kube.StatusError{Code: http.StatusForbidden, Reason: "Forbidden"}
	}
	out := &kube.RawList{}
	for _, raw := range f.objs[gvr.Resource] {
		var m struct {
			Metadata struct {
				Namespace string `json:"namespace"`
			} `json:"metadata"`
		}
		_ = json.Unmarshal([]byte(raw), &m)
		if ns == "" || m.Metadata.Namespace == ns {
			out.Items = append(out.Items, json.RawMessage(raw))
		}
	}
	return out, nil
}

func (f *fakeReader) NodeMetrics(context.Context, kube.Selectors) (map[string]kube.Usage, error) {
	if f.nodeUse == nil {
		return nil, &kube.StatusError{Code: http.StatusServiceUnavailable}
	}
	return f.nodeUse, nil
}

func (f *fakeReader) PodMetrics(_ context.Context, ns string, _ kube.Selectors) (map[string]kube.Usage, error) {
	out := map[string]kube.Usage{}
	for k, v := range f.podUse {
		if ns == "" || strings.HasPrefix(k, ns+"/") {
			out[k] = v
		}
	}
	return out, nil
}

func fixture() *fakeReader {
	crash := func(ns, name string) string {
		return `{"metadata":{"name":"` + name + `","namespace":"` + ns + `","creationTimestamp":"` + ts(time.Hour) + `"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":9,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}}`
	}
	ok := func(ns, name string) string {
		return `{"metadata":{"name":"` + name + `","namespace":"` + ns + `","creationTimestamp":"` + ts(time.Hour) + `"},"status":{"phase":"Running"}}`
	}
	return &fakeReader{
		objs: map[string][]string{
			"pods":        {crash("team-a", "a-crashy"), ok("team-a", "a-web"), crash("team-b", "b-secret-crashy"), ok("vault", "vault-0"), crash("vault", "vault-1")},
			"deployments": {`{"metadata":{"name":"a-web","namespace":"team-a"},"spec":{"replicas":1},"status":{"readyReplicas":1}}`, `{"metadata":{"name":"b-api","namespace":"team-b"},"spec":{"replicas":2},"status":{"readyReplicas":0}}`},
			"events":      {`{"metadata":{"namespace":"team-b"},"type":"Warning","reason":"BackOff","message":"b secret","lastTimestamp":"` + ts(time.Minute) + `","involvedObject":{"kind":"Pod","name":"b-secret-crashy"}}`, `{"metadata":{"namespace":"team-a"},"type":"Warning","reason":"BackOff","message":"a","lastTimestamp":"` + ts(2*time.Minute) + `","involvedObject":{"kind":"Pod","name":"a-crashy"}}`},
			"namespaces":  {`{"metadata":{"name":"team-a"}}`, `{"metadata":{"name":"team-b"}}`, `{"metadata":{"name":"empty"}}`, `{"metadata":{"name":"vault"}}`},
			"nodes":       {`{"metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"True"}],"allocatable":{"cpu":"4","memory":"8Gi"}}}`},
		},
		denied:  map[string]bool{},
		podUse:  map[string]kube.Usage{"team-a/a-web": {CPU: 100, Mem: 1 << 20}, "team-b/b-api": {CPU: 900, Mem: 1 << 30}},
		nodeUse: map[string]kube.Usage{"n1": {CPU: 1000, Mem: 2 << 30}},
	}
}

func TestComputeWholeCluster(t *testing.T) {
	f := fixture()
	// A pod that restarted often but runs now: listed, but not a failing pod of its namespace.
	f.objs["pods"] = append(f.objs["pods"], `{"metadata":{"name":"a-flappy","namespace":"team-a","creationTimestamp":"`+ts(48*time.Hour)+`"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":6,"ready":true,"state":{"running":{}},"lastState":{"terminated":{"reason":"Error","finishedAt":"`+ts(2*time.Hour)+`"}}}]}}`)
	hide := func(ns, _ string) bool { return ns == "vault" }
	rep := Compute(context.Background(), f, Options{Hide: hide, Now: func() time.Time { return now }})
	b, _ := json.Marshal(rep)
	if strings.Contains(string(b), "vault") {
		t.Errorf("a hidden namespace leaked: %s", b)
	}
	if rep.Limited || len(rep.Attention) != 4 { // two crash loops, b-api with none ready, a-flappy's restarts
		t.Errorf("%+v", rep.Attention)
	}
	names := map[string]NSRow{}
	for _, r := range rep.Namespaces {
		names[r.Name] = r
	}
	// A crash loop caught while it runs: restarted minutes ago, it counts as failing.
	f2 := fixture()
	f2.objs["pods"] = []string{`{"metadata":{"name":"a-loop","namespace":"team-a","creationTimestamp":"` + ts(48*time.Hour) + `"},"status":{"phase":"Running","containerStatuses":[{"name":"c","restartCount":6,"state":{"running":{}},"lastState":{"terminated":{"reason":"Error","finishedAt":"` + ts(3*time.Minute) + `"}}}]}}`}
	if r := Compute(context.Background(), f2, Options{Now: func() time.Time { return now }}); r.Namespaces[0].Name != "team-a" || r.Namespaces[0].Failing != 1 {
		t.Errorf("recent restart: %+v", r.Namespaces)
	}
	if len(names) != 3 || names["empty"].Pods != 0 || names["team-a"].Pods != 3 || names["team-a"].Failing != 1 || names["team-b"].Workloads != 1 || *names["team-b"].CPU != 900 || *names["empty"].CPU != 0 {
		t.Errorf("%+v", rep.Namespaces)
	}
	// The failing namespaces first.
	if rep.Namespaces[2].Name != "empty" {
		t.Errorf("%+v", rep.Namespaces)
	}
	if rep.Cluster == nil || rep.Cluster.Nodes != 1 || rep.Cluster.Ready != 1 || rep.Cluster.CPU.Used != 1000 || rep.Cluster.CPU.Alloc != 4000 {
		t.Errorf("%+v", rep.Cluster)
	}
	if len(rep.Events) != 1 || rep.Events[0].Count != 2 || rep.Events[0].Object.Name != "b-secret-crashy" {
		t.Errorf("%+v", rep.Events)
	}
	if len(rep.Notes) != 0 {
		t.Errorf("%v", rep.Notes)
	}
	// One list per kind for the whole cluster.
	for _, c := range f.calls {
		if !strings.HasSuffix(c, " ") {
			t.Errorf("a namespaced read for the whole cluster: %q", c)
		}
	}
}

// A namespace-scoped identity is read in its namespaces only: no list of the
// whole cluster, and nothing of another namespace in the report, even when the
// cluster would let it list more.
func TestComputeNamespaceLimited(t *testing.T) {
	f := fixture()
	rep := Compute(context.Background(), f, Options{Namespaces: []string{"team-a"}, Now: func() time.Time { return now }})
	b, _ := json.Marshal(rep)
	for _, leak := range []string{"team-b", "b-secret", "b-api", "vault", "empty"} {
		if strings.Contains(string(b), leak) {
			t.Errorf("%s leaked: %s", leak, b)
		}
	}
	if !rep.Limited || len(rep.Namespaces) != 1 || rep.Namespaces[0].Pods != 2 || rep.Namespaces[0].Failing != 1 || *rep.Namespaces[0].CPU != 100 {
		t.Errorf("%+v", rep.Namespaces)
	}
	if len(rep.Attention) != 1 || rep.Attention[0].Name != "a-crashy" {
		t.Errorf("%+v", rep.Attention)
	}
	for _, c := range f.calls {
		res, ns, _ := strings.Cut(c, " ")
		clusterScoped := res == "nodes" || res == "storageclasses"
		if res == "namespaces" || (!clusterScoped && ns != "team-a") {
			t.Errorf("read %q", c)
		}
	}
	// Nodes the cluster lets it read: shown; refused: the block is left out, without a note.
	if rep.Cluster == nil {
		t.Error("readable nodes are shown")
	}
	f.denied["nodes"] = true
	rep = Compute(context.Background(), f, Options{Namespaces: []string{"team-a"}, Now: func() time.Time { return now }})
	if rep.Cluster != nil || len(rep.Notes) != 0 {
		t.Errorf("%+v %v", rep.Cluster, rep.Notes)
	}
}

// A list the identity may not read leaves its part out, with a note; the rest is there.
func TestComputeForbiddenPartial(t *testing.T) {
	f := fixture()
	f.denied["deployments"], f.denied["jobs"] = true, true
	rep := Compute(context.Background(), f, Options{Namespaces: []string{"team-a", "team-b"}, Now: func() time.Time { return now }})
	want := []string{"you may not list deployments in team-a, team-b: not counted", "you may not list jobs in team-a, team-b: not counted"}
	if strings.Join(rep.Notes, "|") != strings.Join(want, "|") {
		t.Errorf("%q", rep.Notes)
	}
	if len(rep.Attention) != 2 || len(rep.Namespaces) != 2 {
		t.Errorf("%+v", rep)
	}
	// Too many namespaces: the first ones, and a note.
	var many []string
	for i := 0; i < MaxNamespaces+3; i++ {
		many = append(many, fmt.Sprintf("ns-%02d", i))
	}
	rep = Compute(context.Background(), &fakeReader{objs: map[string][]string{}, denied: map[string]bool{}}, Options{Namespaces: many, Now: func() time.Time { return now }})
	if len(rep.Namespaces) != MaxNamespaces || !strings.Contains(strings.Join(rep.Notes, "|"), fmt.Sprintf("first %d of your %d", MaxNamespaces, MaxNamespaces+3)) {
		t.Errorf("%d %v", len(rep.Namespaces), rep.Notes)
	}
}

func TestRulesEdgeCases(t *testing.T) {
	old := ts(time.Hour)
	// Failed pod with empty reason uses ReasonFailed and lastFinish across State and LastState.
	failedPod := pod(t, `{"metadata":{"name":"f1","namespace":"n","creationTimestamp":"`+old+`"},"status":{"phase":"Failed","containerStatuses":[{"name":"c1","state":{"terminated":{"finishedAt":"`+ts(10*time.Minute)+`"}},"lastState":{"terminated":{"finishedAt":"`+ts(5*time.Minute)+`"}}}]}}`)
	if it := classifyPod(failedPod, now); it == nil || it.Reason != ReasonFailed || !it.Since.Equal(now.Add(-5*time.Minute)) {
		t.Fatalf("failed pod: %+v", it)
	}

	// Pending pod with no PodScheduled=False falls back to waiting container reason.
	pendingWaiting := pod(t, `{"metadata":{"name":"p1","namespace":"n","creationTimestamp":"`+ts(10*time.Minute)+`"},"status":{"phase":"Pending","containerStatuses":[{"name":"c","state":{"waiting":{"reason":"ContainerCreating"}}}]}}`)
	if it := classifyPod(pendingWaiting, now); it == nil || it.Reason != ReasonPending || !strings.Contains(it.Message, "container c: ContainerCreating") {
		t.Fatalf("pending waiting: %+v", it)
	}

	// Workload being deleted is ignored; paused workload appends "(rollout paused)".
	delW := workload(t, "Deployment", `{"metadata":{"name":"del","namespace":"n","deletionTimestamp":"`+ts(time.Minute)+`"},"spec":{"replicas":2},"status":{"readyReplicas":0}}`)
	if it := classifyWorkload(delW, now); it != nil {
		t.Fatalf("deleting workload: %+v", it)
	}
	pausedW := workload(t, "Deployment", `{"metadata":{"name":"p","namespace":"n"},"spec":{"replicas":2,"paused":true},"status":{"readyReplicas":1}}`)
	if it := classifyWorkload(pausedW, now); it == nil || !strings.Contains(it.Message, "(rollout paused)") {
		t.Fatalf("paused workload: %+v", it)
	}

	// changes truncates at MaxChanges.
	var manyW []workloadJSON
	for i := 0; i < MaxChanges+3; i++ {
		manyW = append(manyW, workload(t, "Deployment", fmt.Sprintf(`{"metadata":{"name":"d-%02d","namespace":"n","creationTimestamp":%q,"managedFields":[{"manager":"helm","operation":"Update","time":%q,"fieldsV1":{"f:spec":{"f:replicas":{}}}}]},"spec":{"replicas":1}}`, i, ts(48*time.Hour), ts(time.Duration(i+1)*time.Minute))))
	}
	if ch := changes(manyW, now); len(ch) != MaxChanges {
		t.Fatalf("changes len = %d, want %d", len(ch), MaxChanges)
	}

	// PVC not pending / too recent returns nil.
	var boundPVC pvcJSON
	_ = json.Unmarshal([]byte(`{"metadata":{"name":"ok","namespace":"n","creationTimestamp":"`+ts(time.Hour)+`"},"status":{"phase":"Bound"}}`), &boundPVC)
	if it := classifyPVC(boundPVC, now, nil); it != nil {
		t.Fatalf("bound pvc: %+v", it)
	}

	// Job with message and zero LastTransitionTime falls back to creationTimestamp; healthy job returns nil.
	var failJob jobJSON
	_ = json.Unmarshal([]byte(`{"metadata":{"name":"j1","namespace":"n","creationTimestamp":"`+ts(30*time.Minute)+`"},"status":{"conditions":[{"type":"Failed","status":"True","reason":"DeadlineExceeded","message":"too slow"}]}}`), &failJob)
	if it := classifyJob(failJob); it == nil || !strings.Contains(it.Message, "(too slow)") || !it.Since.Equal(now.Add(-30*time.Minute)) {
		t.Fatalf("failed job: %+v", it)
	}
	var okJob jobJSON
	_ = json.Unmarshal([]byte(`{"metadata":{"name":"j2","namespace":"n"},"status":{"conditions":[{"type":"Complete","status":"True"}]}}`), &okJob)
	if it := classifyJob(okJob); it != nil {
		t.Fatalf("complete job: %+v", it)
	}

	// Node with no Ready condition, and node with Ready=False + LastTransitionTime + spec managedField for cordon.
	var noCondNode nodeJSON
	_ = json.Unmarshal([]byte(`{"metadata":{"name":"n-nocond","creationTimestamp":"`+ts(time.Hour)+`"}}`), &noCondNode)
	if its := classifyNode(noCondNode); len(its) != 1 || its[0].Message != "has no Ready condition" {
		t.Fatalf("no cond node: %+v", its)
	}
	var cordonedNode nodeJSON
	_ = json.Unmarshal([]byte(`{"metadata":{"name":"n2","creationTimestamp":"`+ts(2*time.Hour)+`","managedFields":[{"manager":"kubectl","time":"`+ts(15*time.Minute)+`","fieldsV1":{"f:spec":{"f:unschedulable":{}}}}]},"spec":{"unschedulable":true},"status":{"conditions":[{"type":"Ready","status":"False","reason":"KubeletNotReady","lastTransitionTime":"`+ts(20*time.Minute)+`"}]}}`), &cordonedNode)
	its := classifyNode(cordonedNode)
	if len(its) != 2 || !its[0].Since.Equal(now.Add(-20*time.Minute)) || !its[1].Since.Equal(now.Add(-15*time.Minute)) {
		t.Fatalf("cordoned node: %+v", its)
	}

	// summariseNodes with unknown node in usage map -> "no node reports its usage", plus metricsNote(nil) and 403.
	if cl := summariseNodes([]nodeJSON{noCondNode}, map[string]kube.Usage{"other": {CPU: 10, Mem: 10}}, nil); cl.MetricsNote != "no node reports its usage" {
		t.Fatalf("no usage alloc: %+v", cl)
	}
	if got := metricsNote(nil); got != "metrics-server is not available" {
		t.Fatalf("metricsNote(nil) = %q", got)
	}
	if got := metricsNote(&kube.StatusError{Code: http.StatusForbidden}); got != "you may not read the node metrics" {
		t.Fatalf("metricsNote(403) = %q", got)
	}

	// groupEvents: Normal skipped, EventTime fallback, Series LastObservedTime + Count, tie-break by reason, truncation at MaxGroups.
	var evs []eventJSON
	addEv := func(js string) {
		var e eventJSON
		if err := json.Unmarshal([]byte(js), &e); err != nil {
			t.Fatal(err)
		}
		evs = append(evs, e)
	}
	addEv(`{"metadata":{"namespace":"n"},"type":"Normal","reason":"Pulled","lastTimestamp":"` + ts(time.Minute) + `"}`)
	addEv(`{"metadata":{"namespace":"n","creationTimestamp":"` + ts(10*time.Minute) + `"},"type":"Warning","reason":"SeriesEv","eventTime":"` + ts(5*time.Minute) + `","count":1,"series":{"count":7,"lastObservedTime":"` + ts(time.Minute) + `"}}`)
	for i := 0; i < MaxGroups+2; i++ {
		addEv(fmt.Sprintf(`{"metadata":{"namespace":"n","creationTimestamp":%q},"type":"Warning","reason":"R%02d","count":2}`, ts(2*time.Minute), i))
	}
	grouped := groupEvents(evs, now)
	if len(grouped) != MaxGroups || grouped[0].Reason != "SeriesEv" || grouped[0].Occurrences != 7 || !grouped[0].Newest.Equal(now.Add(-time.Minute)) {
		t.Fatalf("grouped: %+v", grouped)
	}
	if grouped[1].Reason != "R00" || grouped[2].Reason != "R01" {
		t.Fatalf("tie-break order: %+v %+v", grouped[1], grouped[2])
	}

	// shortAge branches and capText truncation.
	if shortAge(-time.Second) != "0s" || shortAge(30*time.Second) != "30s" || shortAge(72*time.Hour) != "3d" {
		t.Fatalf("shortAge: %q %q %q", shortAge(-time.Second), shortAge(30*time.Second), shortAge(72*time.Hour))
	}
	long := strings.Repeat("a", maxText+20)
	if got := capText(long); !strings.HasSuffix(got, "…") || len([]rune(got)) > maxText+1 {
		t.Fatalf("capText len=%d got=%q", len(got), got)
	}

	// sortItems: kind tie-breaker and MaxItems truncation.
	var manyItems []Item
	manyItems = append(manyItems, Item{Severity: SevCrit, Kind: "Pod", Name: "b", Since: now})
	manyItems = append(manyItems, Item{Severity: SevCrit, Kind: "Deployment", Name: "a", Since: now})
	for i := 0; i < MaxItems; i++ {
		manyItems = append(manyItems, Item{Severity: SevWarn, Kind: "Pod", Name: fmt.Sprintf("p-%03d", i), Since: now.Add(-time.Minute)})
	}
	sorted, trunc := sortItems(manyItems)
	if !trunc || len(sorted) != MaxItems || sorted[0].Kind != "Deployment" || sorted[1].Kind != "Pod" {
		t.Fatalf("sortItems: trunc=%v len=%d first=%+v second=%+v", trunc, len(sorted), sorted[0], sorted[1])
	}
}

type pagedReader struct {
	fakeReader
	fail      map[string]error
	podUseErr error
	listPages map[string]func(cont string) (*kube.RawList, error)
}

func (p *pagedReader) ListPage(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, limit int, cont string) (*kube.RawList, error) {
	if fn := p.listPages[gvr.Resource]; fn != nil {
		return fn(cont)
	}
	if err := p.fail[gvr.Resource]; err != nil {
		return nil, err
	}
	return p.fakeReader.ListPage(ctx, gvr, ns, sel, limit, cont)
}

func (p *pagedReader) PodMetrics(ctx context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error) {
	if p.podUseErr != nil {
		return nil, p.podUseErr
	}
	return p.fakeReader.PodMetrics(ctx, ns, sel)
}

func TestComputeEdgeCases(t *testing.T) {
	// 1. PVCs, Jobs, StorageClasses (WaitForFirstConsumer), hidden podUse key, default Now, and MaxRows truncation.
	f := fixture()
	f.objs["storageclasses"] = []string{`{"metadata":{"name":"wfc"},"volumeBindingMode":"WaitForFirstConsumer"}`}
	f.objs["persistentvolumeclaims"] = []string{
		`{"metadata":{"name":"stuck","namespace":"team-a","creationTimestamp":"` + ts(10*time.Minute) + `"},"spec":{"storageClassName":"std"},"status":{"phase":"Pending"}}`,
		`{"metadata":{"name":"waiting","namespace":"team-a","creationTimestamp":"` + ts(10*time.Minute) + `"},"spec":{"storageClassName":"wfc"},"status":{"phase":"Pending"}}`,
	}
	f.objs["jobs"] = []string{
		`{"metadata":{"name":"nightly","namespace":"team-a","creationTimestamp":"` + ts(20*time.Minute) + `"},"status":{"conditions":[{"type":"Failed","status":"True","reason":"BackoffLimitExceeded"}]}}`,
	}
	f.podUse["hidden-ns/p"] = kube.Usage{CPU: 50, Mem: 100}
	for i := 0; i < MaxRows+2; i++ {
		f.objs["namespaces"] = append(f.objs["namespaces"], fmt.Sprintf(`{"metadata":{"name":"zns-%03d"}}`, i))
	}
	rep := Compute(context.Background(), f, Options{Hide: func(ns, _ string) bool { return ns == "vault" }})
	if rep.At.IsZero() || !rep.NamespacesTruncated || len(rep.Namespaces) != MaxRows {
		t.Fatalf("default Now / MaxRows: at=%v trunc=%v len=%d", rep.At, rep.NamespacesTruncated, len(rep.Namespaces))
	}
	var foundPVC, foundJob bool
	for _, it := range rep.Attention {
		if it.Kind == "PersistentVolumeClaim" && it.Name == "stuck" {
			foundPVC = true
		}
		if it.Kind == "Job" && it.Name == "nightly" {
			foundJob = true
		}
	}
	if !foundPVC || !foundJob {
		t.Fatalf("expected PVC and Job in attention: %+v", rep.Attention)
	}

	// 2. Non-forbidden errors on nodes, namespaces, pods, and podMetrics error.
	pr := &pagedReader{
		fakeReader: fakeReader{objs: map[string][]string{}, denied: map[string]bool{}},
		fail: map[string]error{
			"pods":       &kube.StatusError{Code: http.StatusInternalServerError},
			"nodes":      &kube.StatusError{Code: http.StatusInternalServerError},
			"namespaces": &kube.StatusError{Code: http.StatusInternalServerError},
		},
		podUseErr: &kube.StatusError{Code: http.StatusServiceUnavailable},
	}
	rep = Compute(context.Background(), pr, Options{Now: func() time.Time { return now }})
	joined := strings.Join(rep.Notes, "|")
	for _, want := range []string{"pods could not be read", "nodes could not be read", "namespaces could not be read"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing note %q in %q", want, joined)
		}
	}

	// 3. Truncated nodes (410 Gone on page 2) and truncated namespaces (exceeds maxPages).
	pr2 := &pagedReader{
		fakeReader: fakeReader{objs: map[string][]string{}, denied: map[string]bool{}},
		listPages: map[string]func(cont string) (*kube.RawList, error){
			"nodes": func(cont string) (*kube.RawList, error) {
				if cont == "" {
					return &kube.RawList{Items: []json.RawMessage{json.RawMessage(`{"metadata":{"name":"n1"}}`)}, Continue: "p2"}, nil
				}
				return nil, &kube.StatusError{Code: http.StatusGone}
			},
			"namespaces": func(cont string) (*kube.RawList, error) {
				return &kube.RawList{Items: []json.RawMessage{json.RawMessage(`{"metadata":{"name":"a"}}`)}, Continue: "more"}, nil
			},
		},
	}
	rep = Compute(context.Background(), pr2, Options{Now: func() time.Time { return now }})
	joined = strings.Join(rep.Notes, "|")
	for _, want := range []string{"more nodes than are read", "more namespaces than are read"} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing truncation note %q in %q", want, joined)
		}
	}
}

// The charts of the page: the pods by phase, the requests against allocatable and the
// Warning events per five minutes.
func TestPodCountsRequestsTimeline(t *testing.T) {
	f := fixture()
	sched := func(ns, name, phase, spec string) string {
		return `{"metadata":{"name":"` + name + `","namespace":"` + ns + `","creationTimestamp":"` + ts(time.Hour) + `"},"spec":` + spec + `,"status":{"phase":"` + phase + `"}}`
	}
	f.objs["pods"] = append(f.objs["pods"],
		// 250m + 250m of containers, an init container of 1 core: 1 core; 64Mi + 64Mi.
		sched("team-a", "a-req", "Running", `{"nodeName":"n1","containers":[{"resources":{"requests":{"cpu":"250m","memory":"64Mi"}}},{"resources":{"requests":{"cpu":"250m","memory":"64Mi"}}}],"initContainers":[{"resources":{"requests":{"cpu":"1"}}}]}`),
		// Not scheduled, or done: reserves nothing.
		sched("team-a", "a-wait", "Pending", `{"containers":[{"resources":{"requests":{"cpu":"2"}}}]}`),
		sched("team-a", "a-done", "Succeeded", `{"nodeName":"n1","containers":[{"resources":{"requests":{"cpu":"2"}}}]}`),
		sched("team-b", "b-gone", "Failed", `{"nodeName":"n1"}`),
		// A hidden namespace's pods are neither counted nor requested.
		sched("vault", "vault-2", "Running", `{"nodeName":"n1","containers":[{"resources":{"requests":{"cpu":"3"}}}]}`),
	)
	ev := func(reason string, d time.Duration) string {
		return `{"metadata":{"namespace":"team-a"},"type":"Warning","reason":"` + reason + `","lastTimestamp":"` + ts(d) + `","involvedObject":{"kind":"Pod","name":"x"}}`
	}
	f.objs["events"] = append(f.objs["events"], ev("A", 7*time.Minute), ev("B", 59*time.Minute), ev("C", 61*time.Minute))
	rep := Compute(context.Background(), f, Options{Hide: func(ns, _ string) bool { return ns == "vault" }, Now: func() time.Time { return now }})
	want := PodCounts{Total: 7, Running: 2, Pending: 1, Failed: 1, Succeeded: 1, CrashLoop: 2}
	if rep.Pods != want {
		t.Errorf("pods %+v, want %+v", rep.Pods, want)
	}
	if c := rep.Cluster; c == nil || c.Allocatable == nil || *c.Allocatable != (Resources{CPU: 4000, Mem: 8 << 30}) || c.Requests == nil || *c.Requests != (Resources{CPU: 1000, Mem: 128 << 20}) {
		t.Errorf("cluster %+v", rep.Cluster)
	}
	// The two fixture events (1 and 2 minutes ago) and A in the newest slots, B in the oldest.
	tl := rep.WarningTimeline
	if len(tl) != Buckets || Buckets != 12 || tl[11] != 2 || tl[10] != 1 || tl[0] != 1 {
		t.Errorf("timeline %v", tl)
	}
	sum := 0
	for _, n := range tl {
		sum += n
	}
	total := 0
	for _, g := range rep.Events {
		total += g.Count
	}
	if sum != total {
		t.Errorf("the slots add up to %d, the groups to %d", sum, total)
	}
	// Each slot with events names its reasons and objects; an empty slot is null.
	top := rep.WarningTop
	if len(top) != Buckets || top[5] != nil || top[10] == nil || top[0] == nil {
		t.Fatalf("top %v", top)
	}
	if want := []NameCount{{Name: "A", Count: 1}}; !reflect.DeepEqual(top[10].Reasons, want) || !reflect.DeepEqual(top[10].Objects, []NameCount{{Name: "Pod/team-a/x", Count: 1}}) {
		t.Errorf("slot 10 %+v", top[10])
	}
	if top[0].Reasons[0].Name != "B" {
		t.Errorf("slot 0 %+v", top[0])
	}
	// A namespace-scoped report counts its own pods and sets no requests against the whole cluster.
	lim := Compute(context.Background(), f, Options{Namespaces: []string{"team-a"}, Now: func() time.Time { return now }})
	if lim.Pods.Total != 5 || lim.Cluster == nil || lim.Cluster.Requests != nil || lim.Cluster.Allocatable == nil {
		t.Errorf("limited %+v %+v", lim.Pods, lim.Cluster)
	}
	// Pods not readable: no requests (a zero would read as an idle cluster).
	f.denied["pods"] = true
	if r := Compute(context.Background(), f, Options{Now: func() time.Time { return now }}); r.Cluster == nil || r.Cluster.Requests != nil || r.Pods.Total != 0 {
		t.Errorf("pods denied %+v", r.Cluster)
	}
}

// Restarts come after every other warning, whatever their age, so the list cut keeps the rest.
func TestSortItemsRestartsLast(t *testing.T) {
	items, _ := sortItems([]Item{
		{Severity: SevWarn, Reason: ReasonRestarts, Name: "r", Since: now},
		{Severity: SevWarn, Reason: ReasonPending, Name: "p", Since: now.Add(-time.Hour)},
		{Severity: SevCrit, Reason: ReasonCrashLoop, Name: "c", Since: now.Add(-2 * time.Hour)},
	})
	if items[0].Name != "c" || items[1].Name != "p" || items[2].Name != "r" {
		t.Errorf("%+v", items)
	}
}

// pagedPods serves the pods of the fixture one per page and fails on page
// failAt (0: never), recording how many raw items each page handed out.
type pagedPods struct {
	*fakeReader
	failAt int
	pages  int
}

func (p *pagedPods) ListPage(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, limit int, cont string) (*kube.RawList, error) {
	if gvr.Resource != "pods" {
		return p.fakeReader.ListPage(ctx, gvr, ns, sel, limit, cont)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.pages++
	if p.pages == p.failAt {
		return nil, &kube.StatusError{Code: http.StatusInternalServerError, Reason: "InternalError"}
	}
	items := p.objs["pods"]
	i := p.pages - 1
	if i >= len(items) {
		return &kube.RawList{}, nil
	}
	l := &kube.RawList{Items: []json.RawMessage{json.RawMessage(items[i])}}
	if i+1 < len(items) {
		l.Continue = fmt.Sprint(i + 1)
	}
	return l, nil
}

// A list is decoded page by page, and what it read counts only when the whole
// list was read: a failure on a later page leaves the earlier pages out.
func TestComputePagedList(t *testing.T) {
	f := &pagedPods{fakeReader: fixture()}
	rep := Compute(context.Background(), f, Options{Now: func() time.Time { return now }})
	pods := 0
	for _, r := range rep.Namespaces {
		pods += r.Pods
	}
	if f.pages != 5 || pods != 5 || len(rep.Notes) != 0 {
		t.Fatalf("pages %d, pods %d, notes %v", f.pages, pods, rep.Notes)
	}
	f = &pagedPods{fakeReader: fixture(), failAt: 3}
	rep = Compute(context.Background(), f, Options{Now: func() time.Time { return now }})
	for _, r := range rep.Namespaces {
		if r.Pods != 0 {
			t.Errorf("pods of a failed list counted: %+v", r)
		}
	}
	if len(rep.Notes) == 0 || len(rep.Attention) != 1 { // b-api's deployment only
		t.Errorf("notes %v, attention %+v", rep.Notes, rep.Attention)
	}
}

// A slot names at most SlotTopN reasons, the most frequent first, ties by name.
func TestTopCounts(t *testing.T) {
	got := topCounts(map[string]int{"b": 2, "a": 2, "c": 5, "d": 1}, SlotTopN)
	want := []NameCount{{"c", 5}, {"a", 2}, {"b", 2}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("%v", got)
	}
	if got := topCounts(map[string]int{}, SlotTopN); len(got) != 0 {
		t.Errorf("%v", got)
	}
}

func TestNodeRows(t *testing.T) {
	node := func(name, ready string, cordon bool, role string) nodeJSON {
		var n nodeJSON
		lbl := ""
		if role != "" {
			lbl = `"labels":{"node-role.kubernetes.io/` + role + `":""},`
		}
		_ = json.Unmarshal([]byte(fmt.Sprintf(`{"metadata":{%s"name":%q},"spec":{"unschedulable":%v},"status":{"conditions":[{"type":"Ready","status":%q}],"allocatable":{"cpu":"2","memory":"4Gi"},"nodeInfo":{"kubeletVersion":"v1.31.0"}}}`, lbl, name, cordon, ready)), &n)
		return n
	}
	nodes := []nodeJSON{node("b", "True", false, "worker"), node("a", "True", true, ""), node("c", "False", false, "control-plane")}
	use := map[string]kube.Usage{"b": {CPU: 500, Mem: 1 << 30}}
	cl := summariseNodes(nodes, use, nil)
	rows := cl.NodeRows
	if len(rows) != 3 || rows[0].Name != "c" || rows[1].Name != "a" || rows[2].Name != "b" {
		t.Fatalf("order %+v", rows)
	}
	if rows[0].CPU != nil || rows[2].CPU == nil || *rows[2].CPU != 25 || *rows[2].Mem != 25 {
		t.Errorf("usage %+v", rows)
	}
	if rows[0].Version != "v1.31.0" || len(rows[0].Roles) != 1 || rows[0].Roles[0] != "control-plane" || !rows[1].Cordoned || rows[0].Ready {
		t.Errorf("fields %+v", rows)
	}
	// No metrics: no usage, rows stay.
	if r := summariseNodes(nodes, nil, &kube.StatusError{Code: 404}).NodeRows; len(r) != 3 || r[2].CPU != nil {
		t.Errorf("no metrics %+v", r)
	}
	// Bounded.
	many := make([]nodeJSON, 0, MaxNodeRows+10)
	for i := 0; i < MaxNodeRows+10; i++ {
		many = append(many, node(fmt.Sprintf("n%03d", i), "True", false, ""))
	}
	if cl := summariseNodes(many, nil, nil); len(cl.NodeRows) != MaxNodeRows || cl.Nodes != MaxNodeRows+10 {
		t.Errorf("cap %d", len(cl.NodeRows))
	}
}

func TestNodeRowsPods(t *testing.T) {
	f := fixture()
	f.objs["pods"] = append(f.objs["pods"],
		`{"metadata":{"name":"p1","namespace":"team-a","creationTimestamp":"`+ts(time.Hour)+`"},"spec":{"nodeName":"n1"},"status":{"phase":"Running"}}`,
		`{"metadata":{"name":"p2","namespace":"team-a","creationTimestamp":"`+ts(time.Hour)+`"},"spec":{"nodeName":"n1"},"status":{"phase":"Succeeded"}}`)
	rep := Compute(context.Background(), f, Options{Now: func() time.Time { return now }})
	if rep.Cluster == nil || len(rep.Cluster.NodeRows) == 0 || rep.Cluster.NodeRows[0].Pods == nil {
		t.Fatalf("rows %+v", rep.Cluster)
	}
	for _, r := range rep.Cluster.NodeRows {
		if r.Name == "n1" && *r.Pods < 1 {
			t.Errorf("n1 pods %d", *r.Pods)
		}
	}
	// Hidden namespaces: the counts would be short, so none are given.
	h := Compute(context.Background(), f, Options{Hide: func(ns, _ string) bool { return ns == "vault" }, Now: func() time.Time { return now }})
	if h.Cluster.NodeRows[0].Pods != nil {
		t.Errorf("pods set with hidden namespaces")
	}
	// A namespace-scoped report: none either.
	l := Compute(context.Background(), f, Options{Namespaces: []string{"team-a"}, Now: func() time.Time { return now }})
	if l.Cluster.NodeRows[0].Pods != nil {
		t.Errorf("pods set when limited")
	}
}
