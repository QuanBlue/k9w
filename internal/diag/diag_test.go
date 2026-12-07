package diag

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/kube"
)

var t0 = time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

func ts(ago time.Duration) string { return t0.Add(-ago).Format(time.RFC3339) }

func pod(t *testing.T, js string) podJSON {
	t.Helper()
	var p podJSON
	if err := json.Unmarshal([]byte(js), &p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestClassifyNode(t *testing.T) {
	var n nodeJSON
	js := `{"metadata":{"name":"n1"},"spec":{"unschedulable":true},"status":{"conditions":[
	  {"type":"Ready","status":"False","reason":"KubeletNotReady","message":"runtime down"},
	  {"type":"DiskPressure","status":"True","message":"low disk"},
	  {"type":"MemoryPressure","status":"False"},
	  {"type":"PIDPressure","status":"True"}]}}`
	if err := json.Unmarshal([]byte(js), &n); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range classifyNode(n) {
		got[f.Kind] = f.Severity
		if f.Object == nil || f.Object.Kind != "Node" || f.Object.Name != "n1" {
			t.Errorf("%s: object %+v", f.Kind, f.Object)
		}
	}
	want := map[string]string{"NotReady": SevCrit, "DiskPressure": SevWarn, "PIDPressure": SevWarn, "Cordoned": SevInfo}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Errorf("got %v want %v", got, want)
	}

	// Ready, schedulable, no pressure: nothing. A node without a Ready condition is not ready.
	var ok nodeJSON
	_ = json.Unmarshal([]byte(`{"metadata":{"name":"n2"},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`), &ok)
	if fs := classifyNode(ok); len(fs) != 0 {
		t.Errorf("healthy node: %v", fs)
	}
	var none nodeJSON
	_ = json.Unmarshal([]byte(`{"metadata":{"name":"n3"}}`), &none)
	if fs := classifyNode(none); len(fs) != 1 || fs[0].Kind != "NotReady" {
		t.Errorf("no conditions: %v", fs)
	}
}

func TestSummariseNodes(t *testing.T) {
	mk := func(name, ready string, cordon bool, extra string) nodeJSON {
		var n nodeJSON
		js := fmt.Sprintf(`{"metadata":{"name":%q},"spec":{"unschedulable":%v},"status":{"conditions":[{"type":"Ready","status":%q}%s]}}`, name, cordon, ready, extra)
		_ = json.Unmarshal([]byte(js), &n)
		return n
	}
	s := summariseNodes([]nodeJSON{
		mk("a", "True", false, ""),
		mk("b", "Unknown", false, ""),
		mk("c", "True", true, ""),
		mk("d", "True", false, `,{"type":"MemoryPressure","status":"True"}`),
	}, false)
	if s.Severity != SevCrit || s.Counts["total"] != 4 || s.Counts["notReady"] != 1 || s.Counts["cordoned"] != 1 || s.Counts["pressure"] != 1 {
		t.Errorf("%+v", s)
	}
	if s.Findings[0].Kind != "NotReady" {
		t.Errorf("worst first: %+v", s.Findings)
	}
	// Only a cordoned node: information, not a problem.
	if s := summariseNodes([]nodeJSON{mk("c", "True", true, "")}, false); s.Severity != SevInfo {
		t.Errorf("cordoned only: %s", s.Severity)
	}
}

func TestClassifyPod(t *testing.T) {
	head := `{"metadata":{"name":"p","namespace":"ns","creationTimestamp":"` + ts(time.Hour) + `"},"status":`
	cases := []struct {
		name, js, kind string
	}{
		{"crashloop", `{"phase":"Running","containerStatuses":[{"name":"c","restartCount":7,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}`, KindCrashLoop},
		{"crashloop in init container", `{"phase":"Pending","initContainerStatuses":[{"name":"i","state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}`, KindCrashLoop},
		{"image pull backoff", `{"phase":"Pending","containerStatuses":[{"name":"c","state":{"waiting":{"reason":"ImagePullBackOff"}}}]}`, KindImagePull},
		{"err image pull", `{"phase":"Pending","containerStatuses":[{"name":"c","state":{"waiting":{"reason":"ErrImagePull"}}}]}`, KindImagePull},
		{"oom just now", `{"phase":"Running","containerStatuses":[{"name":"c","restartCount":2,"state":{"running":{}},"lastState":{"terminated":{"reason":"OOMKilled","finishedAt":"` + ts(3*time.Minute) + `"}}}]}`, KindOOM},
		{"oom long ago", `{"phase":"Running","containerStatuses":[{"name":"c","state":{"running":{}},"lastState":{"terminated":{"reason":"OOMKilled","finishedAt":"` + ts(3*time.Hour) + `"}}}]}`, ""},
		{"oom while crash looping counts as crash loop", `{"phase":"Running","containerStatuses":[{"name":"c","state":{"waiting":{"reason":"CrashLoopBackOff"}},"lastState":{"terminated":{"reason":"OOMKilled","finishedAt":"` + ts(time.Minute) + `"}}}]}`, KindCrashLoop},
		{"evicted", `{"phase":"Failed","reason":"Evicted","message":"The node was low on resource: memory."}`, KindEvicted},
		{"pending long", `{"phase":"Pending","conditions":[{"type":"PodScheduled","status":"False","reason":"Unschedulable","message":"0/3 nodes are available"}]}`, KindPending},
		{"running fine", `{"phase":"Running","containerStatuses":[{"name":"c","state":{"running":{}}}]}`, ""},
		{"completed", `{"phase":"Succeeded"}`, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := classifyPod(pod(t, head+c.js+"}"), t0)
			switch {
			case c.kind == "" && f != nil:
				t.Fatalf("want none, got %+v", f)
			case c.kind != "" && (f == nil || f.Kind != c.kind):
				t.Fatalf("want %s, got %+v", c.kind, f)
			case f != nil && (f.Severity != SevWarn || f.Object == nil || f.Object.Kind != "Pod" || f.Object.Namespace != "ns" || f.Object.Name != "p"):
				t.Fatalf("finding %+v", f)
			}
		})
	}
}

func TestPendingAge(t *testing.T) {
	mk := func(age time.Duration) podJSON {
		return pod(t, `{"metadata":{"name":"p","namespace":"ns","creationTimestamp":"`+ts(age)+`"},"status":{"phase":"Pending"}}`)
	}
	if f := classifyPod(mk(4*time.Minute), t0); f != nil {
		t.Errorf("4m pending is still starting: %+v", f)
	}
	f := classifyPod(mk(6*time.Minute), t0)
	if f == nil || f.Kind != KindPending || !strings.Contains(f.Message, "6m") {
		t.Errorf("6m pending: %+v", f)
	}
	// A pod that is being deleted is not pending.
	p := pod(t, `{"metadata":{"name":"p","creationTimestamp":"`+ts(time.Hour)+`","deletionTimestamp":"`+ts(time.Minute)+`"},"status":{"phase":"Pending"}}`)
	if f := classifyPod(p, t0); f != nil {
		t.Errorf("terminating: %+v", f)
	}
}

func TestPodSeverityEscalates(t *testing.T) {
	crash := func(n int) []Finding {
		var fs []Finding
		for i := 0; i < n; i++ {
			fs = append(fs, Finding{Severity: SevWarn, Kind: KindCrashLoop, Object: &Object{Kind: "Pod", Name: fmt.Sprint(i)}})
		}
		return fs
	}
	s := Section{Counts: map[string]int{"total": 100, "failing": 3, KindCrashLoop: 3}}
	finishPods(&s, crash(3))
	if s.Severity != SevWarn {
		t.Errorf("3 of 100: %s", s.Severity)
	}
	s = Section{Counts: map[string]int{"total": 100, "failing": 5, KindCrashLoop: 5}}
	finishPods(&s, crash(5))
	if s.Severity != SevWarn {
		t.Errorf("5 of 100 is not a quarter: %s", s.Severity)
	}
	s = Section{Counts: map[string]int{"total": 16, "failing": 5, KindCrashLoop: 5}}
	finishPods(&s, crash(5))
	if s.Severity != SevCrit || s.Findings[0].Severity != SevCrit {
		t.Errorf("5 of 16: %+v", s)
	}
	s = Section{Severity: SevOK, Counts: map[string]int{"total": 3, "failing": 0}}
	finishPods(&s, nil)
	if s.Severity != SevOK {
		t.Errorf("none failing: %s", s.Severity)
	}
}

func ev(reason, obj string, ago time.Duration, count int) eventJSON {
	var e eventJSON
	js := fmt.Sprintf(`{"metadata":{"namespace":"ns"},"type":"Warning","reason":%q,"message":"msg of %s","count":%d,"lastTimestamp":%q,"involvedObject":{"kind":"Pod","namespace":"ns","name":%q}}`, reason, reason, count, ts(ago), obj)
	_ = json.Unmarshal([]byte(js), &e)
	return e
}

func TestSummariseEvents(t *testing.T) {
	evs := []eventJSON{
		ev("BackOff", "a", time.Minute, 3),
		ev("BackOff", "b", 2*time.Minute, 1),
		ev("FailedScheduling", "c", 5*time.Minute, 1),
		ev("Unhealthy", "d", 14*time.Minute, 9),
		ev("FailedMount", "e", 16*time.Minute, 1), // outside the window
	}
	normal := ev("Pulled", "f", time.Minute, 1)
	normal.Type = "Normal"
	evs = append(evs, normal)
	s := summariseEvents(evs, t0, false)
	if s.Counts["total"] != 4 || s.Counts["reasons"] != 3 || s.Counts["occurrences"] != 14 {
		t.Fatalf("counts %v", s.Counts)
	}
	if s.Severity != SevInfo { // 4 < EventsWarnMin
		t.Errorf("severity %s", s.Severity)
	}
	if s.Findings[0].Kind != "BackOff" || s.Findings[0].Count != 2 || s.Findings[0].Object.Name != "a" {
		t.Errorf("top reason: %+v", s.Findings[0])
	}
	evs = append(evs, ev("BackOff", "g", time.Minute, 1))
	if s := summariseEvents(evs, t0, false); s.Severity != SevWarn {
		t.Errorf("5 warnings: %s", s.Severity)
	}
	if s := summariseEvents(nil, t0, false); s.Severity != SevOK || len(s.Findings) != 0 {
		t.Errorf("no events: %+v", s)
	}
}

func TestEventTime(t *testing.T) {
	// The new events API leaves lastTimestamp empty and has eventTime and a series.
	var e eventJSON
	js := `{"metadata":{"namespace":"ns","creationTimestamp":"` + ts(time.Hour) + `"},"type":"Warning","reason":"X","eventTime":"` + ts(10*time.Minute) + `","series":{"count":4,"lastObservedTime":"` + ts(time.Minute) + `"},"involvedObject":{"kind":"Pod","name":"p"}}`
	if err := json.Unmarshal([]byte(js), &e); err != nil {
		t.Fatal(err)
	}
	if got := t0.Sub(e.at()); got != time.Minute {
		t.Errorf("at: %v ago", got)
	}
	if e.occurrences() != 4 {
		t.Errorf("occurrences %d", e.occurrences())
	}
	if s := summariseEvents([]eventJSON{e}, t0, false); s.Counts["total"] != 1 {
		t.Errorf("%v", s.Counts)
	}
}

func TestParseHealth(t *testing.T) {
	failed, total := parseHealth("[+]ping ok\n[+]log ok\n[-]etcd failed: reason withheld\n[-]poststarthook/x failed: reason withheld\nreadyz check failed\n")
	if total != 4 || len(failed) != 2 || failed[0] != "etcd" || failed[1] != "poststarthook/x" {
		t.Errorf("%v %d", failed, total)
	}
}

func TestLatency(t *testing.T) {
	base := Section{Status: StatusOK, Severity: SevOK, Counts: map[string]int{}}
	ms := time.Millisecond
	cases := []struct {
		name string
		st   kube.ReqStats
		sev  string
		kind string
	}{
		{"fast", kube.ReqStats{N: 50, P50: 20 * ms, P95: 80 * ms}, SevOK, ""},
		{"too few requests to judge", kube.ReqStats{N: 3, Errors: 3, P95: 9 * time.Second}, SevOK, ""},
		{"slow", kube.ReqStats{N: 50, P50: 400 * ms, P95: 1200 * ms}, SevWarn, "APILatency"},
		{"very slow", kube.ReqStats{N: 50, P95: 6 * time.Second}, SevCrit, "APILatency"},
		{"some errors", kube.ReqStats{N: 40, Errors: 4, P95: 50 * ms}, SevWarn, "APIErrors"},
		{"many errors", kube.ReqStats{N: 40, Errors: 12, P95: 50 * ms}, SevCrit, "APIErrors"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			a, s := latency(c.st, base)
			if s.Severity != c.sev {
				t.Fatalf("severity %s want %s", s.Severity, c.sev)
			}
			if c.kind != "" && s.Findings[0].Kind != c.kind {
				t.Fatalf("findings %+v", s.Findings)
			}
			if a.Requests != c.st.N {
				t.Fatalf("api %+v", a)
			}
		})
	}
	// A section that could not be read is left alone.
	if _, s := latency(kube.ReqStats{N: 50, P95: 9 * time.Second}, Section{Status: StatusTimeout, Severity: SevInfo}); len(s.Findings) != 0 {
		t.Errorf("%+v", s)
	}
}

// fake is a Reader over canned lists.
type fake struct {
	mu     sync.Mutex
	pages  map[string][][]string // by resource: pages of raw items
	errs   map[string]error
	block  map[string]bool // the resource never answers (until the context ends)
	health func(path string) (int, string, error)
	metric error
	stats  kube.ReqStats
	calls  map[string]int
}

func (f *fake) ListPage(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, limit int, cont string) (*kube.RawList, error) {
	f.mu.Lock()
	if f.calls == nil {
		f.calls = map[string]int{}
	}
	f.calls[gvr.Resource+"|"+ns+"|"+sel.Field]++
	err, block := f.errs[gvr.Resource], f.block[gvr.Resource]
	pages := f.pages[gvr.Resource]
	f.mu.Unlock()
	if block {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if err != nil {
		return nil, err
	}
	i := 0
	if cont != "" {
		fmt.Sscan(cont, &i)
	}
	if i >= len(pages) {
		return &kube.RawList{}, nil
	}
	l := &kube.RawList{}
	for _, it := range pages[i] {
		l.Items = append(l.Items, json.RawMessage(it))
	}
	if i+1 < len(pages) {
		l.Continue = fmt.Sprint(i + 1)
	}
	return l, nil
}

func (f *fake) HealthText(ctx context.Context, path string) (int, string, error) {
	if f.health != nil {
		return f.health(path)
	}
	return 200, "[+]ping ok\n[+]etcd ok\nreadyz check passed\n", nil
}

func (f *fake) CanList(context.Context, kube.GVR, string) error { return f.metric }
func (f *fake) RequestStats() kube.ReqStats                     { return f.stats }

func forbidden() error {
	return &kube.StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: "secret detail"}
}

func podItem(name, ns, status string) string {
	return fmt.Sprintf(`{"metadata":{"name":%q,"namespace":%q,"creationTimestamp":%q},"status":%s}`, name, ns, ts(time.Hour), status)
}

const (
	crashStatus = `{"phase":"Running","containerStatuses":[{"name":"c","restartCount":3,"state":{"waiting":{"reason":"CrashLoopBackOff"}}}]}`
	okStatus    = `{"phase":"Running","containerStatuses":[{"name":"c","state":{"running":{}}}]}`
)

func newFake() *fake {
	return &fake{
		pages: map[string][][]string{
			"nodes":  {{`{"metadata":{"name":"n1"},"status":{"conditions":[{"type":"Ready","status":"True"}]}}`}},
			"pods":   {{podItem("good", "app", okStatus), podItem("crashy", "app", crashStatus), podItem("hidden-crash", "secret-ns", crashStatus)}},
			"events": {{}},
		},
		errs: map[string]error{}, block: map[string]bool{},
	}
}

func TestComputeHealthy(t *testing.T) {
	f := newFake()
	f.pages["pods"] = [][]string{{podItem("good", "app", okStatus)}}
	rep := Compute(context.Background(), f, Options{Now: func() time.Time { return t0 }})
	if rep.Severity != SevOK || rep.Nodes.Status != StatusOK || rep.Pods.Status != StatusOK || rep.Events.Status != StatusOK || rep.APIServer.Status != StatusOK {
		t.Errorf("%+v", rep)
	}
	if rep.Pods.Counts["total"] != 1 || rep.Nodes.Counts["total"] != 1 || rep.APIServer.Counts["metrics"] != 1 {
		t.Errorf("counts %v %v %v", rep.Pods.Counts, rep.Nodes.Counts, rep.APIServer.Counts)
	}
	b, _ := json.Marshal(rep)
	if !strings.Contains(string(b), `"findings":[]`) {
		t.Errorf("findings must be [] not null: %s", b)
	}
}

func TestComputeFailingPodsAndScope(t *testing.T) {
	f := newFake()
	rep := Compute(context.Background(), f, Options{Namespace: "app", Now: func() time.Time { return t0 }})
	if rep.Severity != SevWarn || rep.Pods.Counts[KindCrashLoop] != 2 {
		t.Fatalf("%+v", rep.Pods)
	}
	if f.calls["pods|app|"] != 1 || f.calls["events|app|type=Warning"] != 1 || f.calls["nodes||"] != 1 {
		t.Errorf("a scoped diagnostic reads the namespace's pods and Warning events, nodes cluster-wide: %v", f.calls)
	}
}

func TestComputeHidesProtectedNamespaces(t *testing.T) {
	f := newFake()
	f.pages["events"] = [][]string{{
		`{"metadata":{"namespace":"secret-ns"},"type":"Warning","reason":"BackOff","lastTimestamp":"` + ts(time.Minute) + `","involvedObject":{"kind":"Pod","namespace":"secret-ns","name":"hidden-crash"}}`,
		`{"metadata":{"namespace":"app"},"type":"Warning","reason":"BackOff","lastTimestamp":"` + ts(time.Minute) + `","involvedObject":{"kind":"Pod","namespace":"app","name":"crashy"}}`,
	}}
	hide := func(ns, _ string) bool { return ns == "secret-ns" }
	rep := Compute(context.Background(), f, Options{Hide: hide, Now: func() time.Time { return t0 }})
	b, _ := json.Marshal(rep)
	if strings.Contains(string(b), "hidden-crash") || strings.Contains(string(b), "secret-ns") {
		t.Errorf("a protected namespace leaked: %s", b)
	}
	if rep.Pods.Counts["total"] != 2 || rep.Pods.Counts[KindCrashLoop] != 1 || rep.Events.Counts["total"] != 1 {
		t.Errorf("counts %v %v", rep.Pods.Counts, rep.Events.Counts)
	}
}

func TestComputeNoAccess(t *testing.T) {
	f := newFake()
	f.errs["nodes"] = forbidden()
	f.errs["events"] = forbidden()
	f.health = func(string) (int, string, error) { return 403, "forbidden", nil }
	f.metric = forbidden()
	rep := Compute(context.Background(), f, Options{Now: func() time.Time { return t0 }})
	if rep.Nodes.Status != StatusNoAccess || rep.Events.Status != StatusNoAccess {
		t.Errorf("nodes %+v events %+v", rep.Nodes, rep.Events)
	}
	if rep.Pods.Status != StatusOK {
		t.Errorf("pods are still read: %+v", rep.Pods)
	}
	if rep.APIServer.Status != StatusOK || rep.APIServer.Counts["metrics"] != -1 || rep.APIServer.Counts["healthNoAccess"] != 1 {
		t.Errorf("api: %+v", rep.APIServer)
	}
	b, _ := json.Marshal(rep)
	if strings.Contains(string(b), "secret detail") {
		t.Errorf("the server's message must not be passed on: %s", b)
	}
	// No access is not a problem of the cluster: it does not colour the line.
	if rep.Severity != SevWarn { // the crashing pod only
		t.Errorf("severity %s", rep.Severity)
	}
	f.pages["pods"] = [][]string{{podItem("good", "app", okStatus)}}
	if rep := Compute(context.Background(), f, Options{Now: func() time.Time { return t0 }}); rep.Severity != SevOK {
		t.Errorf("only no-access: %s", rep.Severity)
	}
}

func TestComputeTimeout(t *testing.T) {
	f := newFake()
	f.block["pods"] = true
	start := time.Now()
	rep := Compute(context.Background(), f, Options{Timeout: 60 * time.Millisecond, Now: func() time.Time { return t0 }})
	if d := time.Since(start); d > 2*time.Second {
		t.Fatalf("took %v: a category must not hang the rest", d)
	}
	if rep.Pods.Status != StatusTimeout || rep.Nodes.Status != StatusOK {
		t.Errorf("pods %+v nodes %+v", rep.Pods, rep.Nodes)
	}
	// A slow API server is a finding.
	f = newFake()
	f.block["nodes"] = false
	f.health = func(string) (int, string, error) { time.Sleep(200 * time.Millisecond); return 200, "", nil }
	rep = Compute(context.Background(), f, Options{Timeout: 50 * time.Millisecond, Now: func() time.Time { return t0 }})
	if rep.APIServer.Status != StatusTimeout && rep.APIServer.Status != StatusOK {
		t.Errorf("api %+v", rep.APIServer)
	}
}

func TestComputeAPIServerDown(t *testing.T) {
	f := newFake()
	f.health = func(string) (int, string, error) {
		return 500, "[+]ping ok\n[-]etcd failed: reason withheld\nreadyz check failed\n", nil
	}
	f.metric = &kube.StatusError{Code: 503, Reason: "ServiceUnavailable"}
	rep := Compute(context.Background(), f, Options{Now: func() time.Time { return t0 }})
	if rep.Severity != SevCrit || rep.APIServer.Counts["failed"] != 1 {
		t.Fatalf("%+v", rep)
	}
	var kinds []string
	for _, x := range rep.APIServer.Findings {
		kinds = append(kinds, x.Kind)
	}
	if fmt.Sprint(kinds) != "[ComponentFailed MetricsUnavailable]" {
		t.Errorf("kinds %v", kinds)
	}
	// /readyz missing: /livez is tried.
	var paths []string
	f.health = func(p string) (int, string, error) {
		paths = append(paths, p)
		if p == "readyz" {
			return 404, "", nil
		}
		return 200, "[+]ping ok\n", nil
	}
	f.metric = nil
	rep = Compute(context.Background(), f, Options{Now: func() time.Time { return t0 }})
	if fmt.Sprint(paths) != "[readyz livez]" || rep.APIServer.Counts["checks"] != 1 {
		t.Errorf("%v %v", paths, rep.APIServer.Counts)
	}
}

func TestPagingAndCaps(t *testing.T) {
	f := newFake()
	var pages [][]string
	for i := 0; i < PodPages+3; i++ {
		pages = append(pages, []string{podItem(fmt.Sprint("p", i), "app", okStatus)})
	}
	f.pages["pods"] = pages
	rep := Compute(context.Background(), f, Options{Now: func() time.Time { return t0 }})
	if !rep.Pods.Truncated || rep.Pods.Counts["total"] != PodPages {
		t.Errorf("a long list is cut at %d pages: %+v", PodPages, rep.Pods.Counts)
	}
	// An expired continue token on a later page keeps what was read.
	f.pages["pods"] = [][]string{{podItem("a", "app", okStatus)}, {podItem("b", "app", okStatus)}}
	f.errs["pods"] = nil
	g := &goneAfterFirst{fake: f}
	s, err := checkPods(context.Background(), g, Options{}, t0)
	if err != nil || !s.Truncated || s.Counts["total"] != 1 {
		t.Errorf("%v %+v", err, s)
	}
}

type goneAfterFirst struct{ *fake }

func (g *goneAfterFirst) ListPage(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, limit int, cont string) (*kube.RawList, error) {
	if cont != "" {
		return nil, &kube.StatusError{Code: http.StatusGone, Reason: "Expired"}
	}
	return g.fake.ListPage(ctx, gvr, ns, sel, limit, cont)
}

func TestFindingsAreCapped(t *testing.T) {
	var fs []Finding
	for i := 0; i < MaxFindings+40; i++ {
		fs = append(fs, Finding{Severity: SevWarn, Kind: KindPending, Object: &Object{Name: fmt.Sprint(i)}})
	}
	fs = append(fs, Finding{Severity: SevCrit, Kind: "NotReady", Object: &Object{Name: "z"}})
	got := sortFindings(fs)
	if len(got) != MaxFindings || got[0].Kind != "NotReady" {
		t.Errorf("%d, first %s", len(got), got[0].Kind)
	}
}

func TestCacheSharesAndExpires(t *testing.T) {
	c := NewCache(time.Hour, 2, 10)
	var builds atomic.Int32
	build := func(context.Context) *Report {
		time.Sleep(20 * time.Millisecond)
		builds.Add(1)
		return &Report{Severity: SevOK}
	}
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if r, err := c.Get(context.Background(), "k", build); err != nil || r == nil {
				t.Errorf("%v %v", r, err)
			}
		}()
	}
	wg.Wait()
	if builds.Load() != 1 {
		t.Errorf("20 callers built %d reports", builds.Load())
	}
	if _, err := c.Get(context.Background(), "other", build); err != nil || builds.Load() != 2 {
		t.Errorf("another key is its own report: %d", builds.Load())
	}
	// After the ttl a new report is made.
	now := time.Now()
	c.now = func() time.Time { return now.Add(2 * time.Hour) }
	if _, err := c.Get(context.Background(), "k", build); err != nil || builds.Load() != 3 {
		t.Errorf("expired: %d", builds.Load())
	}
}

func TestCacheCallerLeaves(t *testing.T) {
	c := NewCache(time.Hour, 1, 10)
	release := make(chan struct{})
	build := func(context.Context) *Report { <-release; return &Report{Severity: SevWarn} }
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
	defer cancel()
	if _, err := c.Get(ctx, "k", build); err == nil {
		t.Fatal("the waiting caller must give up with its context")
	}
	close(release)
	// The computation went on for the next caller.
	r, err := c.Get(context.Background(), "k", build)
	if err != nil || r.Severity != SevWarn {
		t.Errorf("%v %v", r, err)
	}
}

func TestCacheBounded(t *testing.T) {
	c := NewCache(time.Hour, 4, 3)
	for i := 0; i < 10; i++ {
		if _, err := c.Get(context.Background(), fmt.Sprint("k", i), func(context.Context) *Report { return &Report{} }); err != nil {
			t.Fatal(err)
		}
	}
	c.mu.Lock()
	n := len(c.m)
	c.mu.Unlock()
	if n > 4 { // the cap, plus the entry just added
		t.Errorf("%d entries", n)
	}
}
