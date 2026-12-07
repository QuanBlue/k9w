package kube

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"k8s.io/apimachinery/pkg/api/resource"
)

func TestAmount(t *testing.T) {
	tests := []struct {
		name, q string
		want    int64
	}{
		{"cpu", "250m", 250},
		{"cpu", "1", 1000},
		{"cpu", "0.5", 500},
		{"cpu", "1500487841n", 1501}, // metrics-server nanocores round up, like kubectl top
		{"cpu", "100u", 1},
		{"memory", "1500Mi", 1500 << 20},
		{"memory", "2Gi", 2 << 30},
		{"memory", "1G", 1_000_000_000},
		{"memory", "512k", 512_000},
		{"memory", "5708Ki", 5708 << 10},
		{"memory", "128974848", 128974848},
		{"memory", "1e3", 1000},
		{"nvidia.com/gpu", "2", 2},
	}
	for _, tt := range tests {
		t.Run(tt.name+"="+tt.q, func(t *testing.T) {
			if got := amount(tt.name, resource.MustParse(tt.q)); got != tt.want {
				t.Fatalf("got %d, want %d", got, tt.want)
			}
		})
	}
}

func decodePod(t *testing.T, spec string) PodInfo {
	t.Helper()
	var p podObject
	if err := json.Unmarshal([]byte(`{"metadata":{"name":"p"},"spec":`+spec+`}`), &p); err != nil {
		t.Fatal(err)
	}
	return podInfo(&p)
}

func TestPodInfo(t *testing.T) {
	const u = Unset
	tests := []struct {
		name string
		spec string
		want PodInfo
	}{
		{"no resources", `{"containers":[{"name":"a"}]}`, PodInfo{u, u, u, u}},
		{"one container",
			`{"containers":[{"resources":{"requests":{"cpu":"250m","memory":"64Mi"},"limits":{"cpu":"1","memory":"128Mi"}}}]}`,
			PodInfo{250, 1000, 64 << 20, 128 << 20}},
		{"summed",
			`{"containers":[{"resources":{"requests":{"cpu":"100m","memory":"1Gi"},"limits":{"cpu":"200m","memory":"2Gi"}}},
			               {"resources":{"requests":{"cpu":"50m","memory":"512Mi"},"limits":{"cpu":"300m","memory":"1Gi"}}}]}`,
			PodInfo{150, 500, 1536 << 20, 3 << 30}},
		{"one container without limits: limit unset, requests summed",
			`{"containers":[{"resources":{"requests":{"cpu":"100m"},"limits":{"cpu":"200m","memory":"1Gi"}}},
			               {"resources":{"requests":{"cpu":"50m","memory":"10Mi"}}}]}`,
			PodInfo{150, u, 10 << 20, u}},
		{"init containers excluded",
			`{"initContainers":[{"resources":{"requests":{"cpu":"2"},"limits":{"cpu":"2"}}}],
			  "containers":[{"resources":{"requests":{"cpu":"100m"},"limits":{"cpu":"100m"}}}]}`,
			PodInfo{100, 100, u, u}},
		{"sidecar init container included",
			`{"initContainers":[{"restartPolicy":"Always","resources":{"requests":{"cpu":"20m","memory":"16Mi"}}},
			                    {"resources":{"requests":{"cpu":"4"}}}],
			  "containers":[{"resources":{"requests":{"cpu":"100m","memory":"64Mi"},"limits":{"cpu":"1","memory":"1Gi"}}}]}`,
			PodInfo{120, u, 80 << 20, u}},
		{"pod-level resources win",
			`{"resources":{"requests":{"cpu":"1"},"limits":{"memory":"2Gi"}},
			  "containers":[{"resources":{"requests":{"cpu":"100m","memory":"64Mi"}}}]}`,
			PodInfo{1000, u, 64 << 20, 2 << 30}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := decodePod(t, tt.spec); got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestNodeInfo(t *testing.T) {
	const u = Unset
	tests := []struct {
		name string
		obj  string
		want NodeInfo
	}{
		{"plain",
			`{"metadata":{"labels":{"kubernetes.io/hostname":"n"}},"status":{"allocatable":{"cpu":"3920m","memory":"7328Mi"},"capacity":{"cpu":"4","memory":"8Gi"}}}`,
			NodeInfo{3920, 7328 << 20, u, u, "<none>", 0}},
		{"control plane, tainted, nvidia",
			`{"metadata":{"labels":{"node-role.kubernetes.io/control-plane":"","node-role.kubernetes.io/master":""}},
			  "spec":{"taints":[{"key":"a","effect":"NoSchedule"},{"key":"b","effect":"NoExecute"}]},
			  "status":{"allocatable":{"cpu":"4","memory":"8Gi","nvidia.com/gpu":"1"},"capacity":{"cpu":"4","memory":"8Gi","nvidia.com/gpu":"2"}}}`,
			NodeInfo{4000, 8 << 30, 1, 2, "control-plane,master", 2}},
		{"amd and intel summed",
			`{"metadata":{"labels":{"kubernetes.io/role":"worker"}},
			  "status":{"allocatable":{"amd.com/gpu":"2","gpu.intel.com/i915":"1"},"capacity":{"amd.com/gpu":"2","gpu.intel.com/i915":"1"}}}`,
			NodeInfo{u, u, 3, 3, "worker", 0}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var n nodeObject
			if err := json.Unmarshal([]byte(tt.obj), &n); err != nil {
				t.Fatal(err)
			}
			if got := nodeInfo(&n); got != tt.want {
				t.Fatalf("got %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestRolesAndGPU(t *testing.T) {
	roles := []struct {
		labels map[string]string
		want   string
	}{
		{nil, "<none>"},
		{map[string]string{"node-role.kubernetes.io/": ""}, "<none>"},
		{map[string]string{"node-role.kubernetes.io/worker": "", "node-role.kubernetes.io/infra": "true"}, "infra,worker"},
		{map[string]string{"node-role.kubernetes.io/worker": "", "kubernetes.io/role": "worker"}, "worker"},
	}
	for _, tt := range roles {
		if got := Roles(tt.labels); got != tt.want {
			t.Errorf("Roles(%v) = %q, want %q", tt.labels, got, tt.want)
		}
	}
	for name, want := range map[string]bool{
		"nvidia.com/gpu": true, "amd.com/gpu": true, "gpu.intel.com/i915": true, "gpu.intel.com/xe": true,
		"cpu": false, "memory": false, "example.com/foo": false, "gpu": false, "/gpu": false, "nvidia.com/mig-1g.5gb": false,
	} {
		if IsGPU(name) != want {
			t.Errorf("IsGPU(%q) = %v", name, !want)
		}
	}
}

func TestMetricsSelectors(t *testing.T) {
	tests := []struct {
		in, want Selectors
	}{
		{Selectors{}, Selectors{}},
		{Selectors{Label: "app=web"}, Selectors{Label: "app=web"}},
		{Selectors{Field: "metadata.name=x"}, Selectors{Field: "metadata.name=x"}},
		{Selectors{Field: "metadata.namespace!=a,metadata.name==b"}, Selectors{Field: "metadata.namespace!=a,metadata.name==b"}},
		{Selectors{Label: "a=b", Field: "spec.nodeName=n1"}, Selectors{Label: "a=b"}},
		{Selectors{Field: "metadata.name=x,status.phase=Running"}, Selectors{}},
	}
	for _, tt := range tests {
		if got := metricsSelectors(tt.in); got != tt.want {
			t.Errorf("metricsSelectors(%+v) = %+v, want %+v", tt.in, got, tt.want)
		}
	}
}

const podRowJSON = `{"cells":[%q,"1/1","Running","0","1m","10.0.0.1","n1","<none>","<none>"],"object":{"kind":"Pod","metadata":{"name":%q,"namespace":"default","uid":"uid-%s","resourceVersion":"7","managedFields":[{"manager":"x"}]},
 "spec":{"nodeName":"n1","containers":[{"name":"c","image":"i","resources":{"requests":{"cpu":"100m","memory":"64Mi"},"limits":{"cpu":"500m","memory":"128Mi"}}}]},"status":{"phase":"Running"}}}`

func TestListPodsWithObjects(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query()
		if q.Get("includeObject") != "Object" || q.Get("limit") != "100" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		w.Header().Set("Content-Type", tableCT)
		fmt.Fprintf(w, `{"kind":"Table","metadata":{"resourceVersion":"9"},"columnDefinitions":[{"name":"Name","type":"string"}],"rows":[`+podRowJSON+`]}`, "a", "a", "a")
	}))
	tb, err := c.ListTable(context.Background(), podsGVR, "default", Selectors{}, "")
	if err != nil {
		t.Fatal(err)
	}
	r := tb.Rows[0]
	if r.Meta().UID != "uid-a" || r.Meta().ResourceVersion != "7" || len(r.Cells) != 9 || tb.Metadata.ResourceVersion != "9" {
		t.Fatalf("row %+v", r)
	}
	if r.Pod == nil || *r.Pod != (PodInfo{100, 500, 64 << 20, 128 << 20}) || r.Node != nil {
		t.Fatalf("pod info %+v", r.Pod)
	}
}

func TestWatchPodsWithObjects(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("includeObject") != "Object" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		fmt.Fprintf(w, `{"type":"MODIFIED","object":{"kind":"Table","rows":[`+podRowJSON+`]}}`+"\n", "b", "b", "b")
	}))
	wt, err := c.WatchTable(context.Background(), podsGVR, "", Selectors{}, "1")
	if err != nil {
		t.Fatal(err)
	}
	defer wt.Close()
	ev, err := wt.Next()
	if err != nil {
		t.Fatal(err)
	}
	if ev.Type != Modified || len(ev.Rows) != 1 || ev.Rows[0].Pod == nil || ev.Rows[0].Pod.CPULim != 500 || ev.Rows[0].Meta().Name != "b" {
		t.Fatalf("event %+v", ev)
	}
	if _, err := wt.Next(); err != io.EOF {
		t.Fatalf("err %v", err)
	}
}

func TestListNodesWithObjects(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if q := r.URL.Query(); q.Get("includeObject") != "Object" || q.Get("limit") != "50" {
			t.Errorf("query %q", r.URL.RawQuery)
		}
		io.WriteString(w, `{"kind":"Table","columnDefinitions":[{"name":"Name"}],"rows":[{"cells":["n1"],"object":{"kind":"Node",
		  "metadata":{"name":"n1","uid":"u1","labels":{"node-role.kubernetes.io/worker":""}},
		  "status":{"allocatable":{"cpu":"4","memory":"8Gi"},"capacity":{"cpu":"4","memory":"8Gi"},"images":[{"names":["x"]}]}}}]}`)
	}))
	alloc, err := c.NodeAllocatable(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if alloc["n1"] != (Usage{CPU: 4000, Mem: 8 << 30}) {
		t.Fatalf("alloc %+v", alloc)
	}
	tb, _ := c.ListTable(context.Background(), nodesGVR, "", Selectors{}, "")
	if n := tb.Rows[0].Node; n == nil || n.Roles != "worker" || n.GPUAlloc != Unset {
		t.Fatalf("node %+v", n)
	}
}

func TestPodAndNodeMetrics(t *testing.T) {
	var paths []string
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		paths = append(paths, r.URL.Path+"?"+r.URL.RawQuery)
		switch {
		case strings.HasSuffix(r.URL.Path, "/pods"):
			io.WriteString(w, `{"kind":"PodMetricsList","items":[
			  {"metadata":{"name":"a","namespace":"ns1"},"containers":[{"name":"x","usage":{"cpu":"1500000n","memory":"10Mi"}},{"name":"y","usage":{"cpu":"3m","memory":"512Ki"}}]},
			  {"metadata":{"name":"b","namespace":"ns2"},"containers":[]}]}`)
		case strings.HasSuffix(r.URL.Path, "/nodes"):
			io.WriteString(w, `{"kind":"NodeMetricsList","items":[{"metadata":{"name":"n1"},"usage":{"cpu":"460m","memory":"5048Mi"}}]}`)
		}
	}))
	pm, err := c.PodMetrics(context.Background(), "ns1", Selectors{Label: "app=web", Field: "spec.nodeName=n1"})
	if err != nil {
		t.Fatal(err)
	}
	if pm["ns1/a"] != (Usage{CPU: 5, Mem: 10<<20 + 512<<10}) || pm["ns2/b"] != (Usage{}) || len(pm) != 2 {
		t.Fatalf("pod metrics %+v", pm)
	}
	nm, err := c.NodeMetrics(context.Background(), Selectors{})
	if err != nil || nm["n1"] != (Usage{CPU: 460, Mem: 5048 << 20}) {
		t.Fatalf("node metrics %+v %v", nm, err)
	}
	if _, err := c.PodMetrics(context.Background(), "", Selectors{}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"/apis/metrics.k8s.io/v1beta1/namespaces/ns1/pods?labelSelector=app%3Dweb",
		"/apis/metrics.k8s.io/v1beta1/nodes?",
		"/apis/metrics.k8s.io/v1beta1/pods?",
	}
	if strings.Join(paths, " ") != strings.Join(want, " ") {
		t.Fatalf("paths %v, want %v", paths, want)
	}
}

func TestMetricsErrors(t *testing.T) {
	for _, code := range []int{http.StatusNotFound, http.StatusServiceUnavailable, http.StatusForbidden} {
		c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(code)
			fmt.Fprintf(w, `{"kind":"Status","code":%d,"message":"nope"}`, code)
		}))
		_, err := c.NodeMetrics(context.Background(), Selectors{})
		if se, ok := AsStatus(err); !ok || se.Code != code {
			t.Fatalf("%d: err %v", code, err)
		}
	}
}

// NodePodsExcept asks for the metadata of the rows and leaves out the pods of
// the namespaces hide names.
func TestNodePodsExcept(t *testing.T) {
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("includeObject"); got != "Metadata" {
			t.Errorf("includeObject=%q", got)
		}
		fmt.Fprint(w, `{"kind":"Table","metadata":{},"columnDefinitions":[{"name":"Name"},{"name":"Node"}],"rows":[`+
			`{"cells":["a","n1"],"object":{"metadata":{"namespace":"default"}}},`+
			`{"cells":["b","n1"],"object":{"metadata":{"namespace":"k9w"}}},`+
			`{"cells":["c","n2"],"object":{"metadata":{"namespace":"k9w"}}}]}`)
	}))
	got, err := c.NodePodsExcept(context.Background(), func(ns, _ string) bool { return ns == "k9w" })
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got["n1"] != 1 {
		t.Fatalf("counts %v", got)
	}
}

func TestNodePods(t *testing.T) {
	calls := 0
	c := testClient(t, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		q := r.URL.Query()
		if r.URL.Path != "/api/v1/pods" || q.Get("includeObject") != "None" ||
			q.Get("fieldSelector") != "status.phase!=Succeeded,status.phase!=Failed" || q.Get("limit") != "500" {
			t.Errorf("request %s?%s", r.URL.Path, r.URL.RawQuery)
		}
		cols := `"columnDefinitions":[{"name":"Name"},{"name":"Ready"},{"name":"Node"}]`
		if q.Get("continue") == "" {
			fmt.Fprintf(w, `{"kind":"Table","metadata":{"continue":"c"},%s,"rows":[{"cells":["a","1/1","n1"]},{"cells":["b","1/1","n2"]},{"cells":["c","0/1","<none>"]}]}`, cols)
			return
		}
		fmt.Fprintf(w, `{"kind":"Table","metadata":{},%s,"rows":[{"cells":["d","1/1","n1"]},{"cells":["e"]}]}`, cols)
	}))
	got, err := c.NodePods(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if calls != 2 || len(got) != 2 || got["n1"] != 2 || got["n2"] != 1 {
		t.Fatalf("calls=%d counts %v", calls, got)
	}
}

// A list is read item by item: other keys before or after "items" are
// skipped, a null or empty list is no items, and a broken one is an error.
func TestDecodeItems(t *testing.T) {
	for _, tt := range []struct {
		body string
		want []string
		bad  bool
	}{
		{body: `{"kind":"PodMetricsList","metadata":{"resourceVersion":"1","x":[1,{"a":2}]},"items":[{"n":"a"},{"n":"b"}],"after":true}`, want: []string{"a", "b"}},
		{body: `{"items":[{"n":"a"}],"metadata":{}}`, want: []string{"a"}},
		{body: `{"kind":"List","items":null}`},
		{body: `{"items":[]}`},
		{body: `{}`},
		{body: `{"items":{"n":"a"}}`, bad: true},
		{body: `[{"n":"a"}]`, bad: true},
		{body: `{"items":[{"n":"a"},`, bad: true},
	} {
		var got []string
		err := decodeItems(json.NewDecoder(strings.NewReader(tt.body)), func(dec *json.Decoder) error {
			var it struct {
				N string `json:"n"`
			}
			if err := dec.Decode(&it); err != nil {
				return err
			}
			got = append(got, it.N)
			return nil
		})
		if (err != nil) != tt.bad || (!tt.bad && strings.Join(got, ",") != strings.Join(tt.want, ",")) {
			t.Errorf("%s: got %v, %v", tt.body, got, err)
		}
	}
}
