package protect

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
)

// The release namespace shared with other software (objects mode): the
// namespace is shown and read-only, k9w's own objects are hidden, and the
// protected namespaces stay hidden whole.
var (
	sharedRelease = Release{
		Namespace: "monitoring", Objects: true,
		Name: "k9w", Fullname: "k9w", Names: []string{"my-sa", "my-claim"},
	}
	secrets   = kube.GVR{Version: "v1", Resource: "secrets"}
	configMap = kube.GVR{Version: "v1", Resource: "configmaps"}
	eventsGVR = kube.GVR{Version: "v1", Resource: "events"}
)

// policyFor returns the policy of each mode: namespace (the release namespace is
// one of the protected ones, as the configuration makes it) and objects.
func policyFor(mode string) *Policy {
	if mode == "namespace" {
		return New([]string{"monitoring", "vault"})
	}
	return New([]string{"vault"}).WithRelease(sharedRelease)
}

func TestObjectsModeNames(t *testing.T) {
	rel := Release{Namespace: "monitoring", Objects: true, Name: "prom-stack", Fullname: "prom-stack-k9w", Names: []string{"custom-sa"}}
	p := New(nil).WithRelease(rel)
	for _, tt := range []struct {
		gvr  kube.GVR
		name string
		own  bool
	}{
		{pods, "prom-stack-k9w", true},
		{pods, "prom-stack-k9w-6d9f7c-abcde", true},
		{kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"}, "prom-stack-k9w", true},
		{secrets, "prom-stack-k9w-ai-apikeys", true},
		{secrets, "prom-stack-k9w-alerts-tokens", true},
		{eventsGVR, "prom-stack-k9w-6d9f7c-abcde.17a8f3c2b1d4e5f6", true},
		{secrets, "k9w-users", true},
		{secrets, "k9w-keys", true},
		{secrets, "k9w-conv-15", true},
		{secrets, "k9w-events-7", true},
		{secrets, "k9w-user-stats", true},
		{secrets, "k9w-backup-s3", true},
		{eventsGVR, "k9w-users.17a8f3c2b1d4e5f6", true},
		{secrets, "sh.helm.release.v1.prom-stack.v3", true},
		{secrets, "custom-sa", true},
		{kube.HelmGVR, "prom-stack", true},
		{pods, "prometheus-0", false},
		{pods, "k9wfoo", false},
		{pods, "prom-stack-k9wx", false},
		{secrets, "sh.helm.release.v1.prometheus.v3", false},
		{secrets, "sh.helm.release.v1.prom-stack-other.v1", false},
		{kube.HelmGVR, "prometheus", false},
		{configMap, "grafana", false},
		{pods, "", false},
	} {
		if got := p.ownName(tt.gvr, tt.name); got != tt.own {
			t.Errorf("%s %q: own=%v, want %v", tt.gvr.Resource, tt.name, got, tt.own)
		}
	}
}

func TestObjectsModeVisibleNamespaces(t *testing.T) {
	all := []string{"default", "monitoring", "vault", "kube-system"}
	for _, tt := range []struct {
		mode string
		id   kube.Identity
		want []string
	}{
		{"namespace", editor, []string{"default", "kube-system"}},
		{"objects", editor, []string{"default", "monitoring", "kube-system"}},
		{"namespace", admin, all},
		{"objects", admin, all},
	} {
		if got := policyFor(tt.mode).Visible(tt.id, all); !slices.Equal(got, tt.want) {
			t.Errorf("%s %s: %v, want %v", tt.mode, tt.id.Username, got, tt.want)
		}
	}
	// Enabled even when nothing else is protected.
	if !New(nil).WithRelease(sharedRelease).Enabled() || !New(nil).WithRelease(sharedRelease).Applies(editor) {
		t.Error("objects mode does not enable the policy")
	}
	// The Namespace object of the release namespace is listed, a protected one is not.
	h := policyFor("objects").Hidden(editor, nsGVR)
	if h("", "monitoring") || !h("", "vault") {
		t.Error("namespace rows")
	}
	if !policyFor("namespace").Hidden(editor, nsGVR)("", "monitoring") {
		t.Error("namespace mode lists the release namespace")
	}
}

func TestObjectsModeRowsAndReads(t *testing.T) {
	for _, tt := range []struct {
		name         string
		mode         string
		id           kube.Identity
		gvr          kube.GVR
		ns, obj      string
		rowHidden    bool
		readRefused  bool
		readNotFound bool
	}{
		{"objects: k9w pod", "objects", editor, pods, "monitoring", "k9w-5d8c-xyz", true, true, true},
		{"objects: k9w state secret", "objects", editor, secrets, "monitoring", "k9w-users", true, true, true},
		{"objects: helm release secret", "objects", editor, secrets, "monitoring", "sh.helm.release.v1.k9w.v1", true, true, true},
		{"objects: k9w event", "objects", editor, eventsGVR, "monitoring", "k9w-5d8c-xyz.17a8f3c2b1d4e5f6", true, true, true},
		{"objects: helm row", "objects", editor, kube.HelmGVR, "monitoring", "k9w", true, true, true},
		{"objects: other pod", "objects", editor, pods, "monitoring", "prometheus-0", false, false, false},
		{"objects: other secret", "objects", editor, secrets, "monitoring", "grafana-admin", false, false, false},
		{"objects: other helm release", "objects", editor, kube.HelmGVR, "monitoring", "prometheus", false, false, false},
		{"objects: k9w name elsewhere", "objects", editor, pods, "default", "k9w-0", false, false, false},
		{"objects: protected namespace is whole", "objects", editor, pods, "vault", "anything", true, true, false},
		{"objects: super-admin", "objects", admin, pods, "monitoring", "k9w-5d8c-xyz", false, false, false},
		{"objects: dev", "objects", kube.DevIdentity(), pods, "monitoring", "k9w-5d8c-xyz", false, false, false},
		{"namespace: k9w pod", "namespace", editor, pods, "monitoring", "k9w-5d8c-xyz", true, true, false},
		{"namespace: other pod", "namespace", editor, pods, "monitoring", "prometheus-0", true, true, false},
		{"namespace: protected", "namespace", editor, pods, "vault", "anything", true, true, false},
		{"namespace: super-admin", "namespace", admin, pods, "monitoring", "prometheus-0", false, false, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			p := policyFor(tt.mode)
			h := p.Hidden(tt.id, tt.gvr)
			if got := h != nil && h(tt.ns, tt.obj); got != tt.rowHidden {
				t.Errorf("row hidden=%v, want %v", got, tt.rowHidden)
			}
			if in := p.HiddenIn(tt.id); tt.rowHidden && (in == nil || !in(tt.ns, tt.obj)) {
				t.Errorf("HiddenIn does not hide it")
			} else if !tt.rowHidden && in != nil && in(tt.ns, tt.obj) {
				t.Errorf("HiddenIn hides it")
			}
			msg, notFound := p.Refusal(tt.id, tt.gvr, tt.ns, tt.obj, false)
			if (msg != "") != tt.readRefused || notFound != tt.readNotFound {
				t.Errorf("read: %q notFound=%v, want refused=%v notFound=%v", msg, notFound, tt.readRefused, tt.readNotFound)
			}
			if tt.readNotFound && (strings.Contains(msg, "k9w") && !strings.Contains(tt.obj, "k9w") || strings.Contains(msg, "protected") || strings.Contains(msg, "read-only")) {
				t.Errorf("the not found answer says why: %q", msg)
			}
		})
	}
}

func TestObjectsModeWrites(t *testing.T) {
	deploy := kube.GVR{Group: "apps", Version: "v1", Resource: "deployments"}
	for _, tt := range []struct {
		name   string
		mode   string
		id     kube.Identity
		gvr    kube.GVR
		ns, ob string
		refuse bool
		msg    string
	}{
		{"objects: other pod", "objects", editor, pods, "monitoring", "prometheus-0", true, "read-only"},
		{"objects: new object", "objects", editor, configMap, "monitoring", "", true, "read-only"},
		{"objects: scale/restart a deployment", "objects", editor, deploy, "monitoring", "grafana", true, "read-only"},
		{"objects: k9w deployment", "objects", editor, deploy, "monitoring", "k9w", true, "read-only"},
		{"objects: helm rollback of another release", "objects", editor, kube.HelmGVR, "monitoring", "prometheus", true, "read-only"},
		{"objects: delete the namespace", "objects", editor, nsGVR, "", "monitoring", true, "read-only"},
		{"objects: another namespace", "objects", editor, pods, "default", "x", false, ""},
		{"objects: another Namespace object", "objects", editor, nsGVR, "", "default", false, ""},
		{"objects: protected namespace", "objects", editor, pods, "vault", "x", true, "protected"},
		{"objects: super-admin", "objects", admin, pods, "monitoring", "x", false, ""},
		{"objects: dev", "objects", kube.DevIdentity(), pods, "monitoring", "x", false, ""},
		{"namespace: any write", "namespace", editor, pods, "monitoring", "x", true, "protected"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			msg := policyFor(tt.mode).Target(tt.id, tt.gvr, tt.ns, tt.ob, true)
			if (msg != "") != tt.refuse || !strings.Contains(msg, tt.msg) {
				t.Errorf("%q, want refused=%v containing %q", msg, tt.refuse, tt.msg)
			}
		})
	}
	// Shells, attach and port forwards are not Target calls: DeniedWrite.
	p := policyFor("objects")
	if msg, denied := p.DeniedWrite(editor, "monitoring"); !denied || !strings.Contains(msg, "read-only because k9w runs there") {
		t.Errorf("exec in the release namespace: %q %v", msg, denied)
	}
	if _, denied := p.DeniedWrite(editor, "default"); denied {
		t.Error("exec elsewhere refused")
	}
	if _, denied := p.DeniedWrite(editor, "vault"); !denied {
		t.Error("exec in a protected namespace allowed")
	}
	if _, denied := p.DeniedWrite(admin, "monitoring"); denied {
		t.Error("super-admin refused")
	}
	// Reads in the namespace are not refused: logs of another pod, not k9w's.
	if _, denied := p.Denied(editor, "monitoring"); denied {
		t.Error("the namespace is read-only, not hidden")
	}
	if msg, nf := p.DeniedObject(editor, pods, "monitoring", "prometheus-0"); msg != "" || nf {
		t.Errorf("logs of another pod: %q", msg)
	}
	if msg, nf := p.DeniedObject(editor, pods, "monitoring", "k9w-5d8c-xyz"); msg == "" || !nf {
		t.Errorf("logs of k9w's pod: %q", msg)
	}
	// The write rules of RBAC and admission objects are kept.
	if p.Target(editor, crb, "", "x", true) == "" || p.Target(editor, mwc, "", "x", true) == "" {
		t.Error("RBAC or admission write allowed")
	}
	// A remote cluster's namespace of the same name is not k9w's.
	remote := editor
	remote.Cluster = "prod"
	if p.Target(remote, pods, "monitoring", "k9w-0", true) != "" || p.HiddenIn(remote) != nil {
		t.Error("the shared namespace applies on a remote cluster")
	}
	// Names in the namespace mode are unchanged: no read-only message, the whole namespace is protected.
	if got := policyFor("namespace").ReadOnlyNamespace(editor, "monitoring"); got {
		t.Error("namespace mode is not the shared mode")
	}
	if !p.ReadOnlyNamespace(editor, "monitoring") || p.ReadOnlyNamespace(admin, "monitoring") || p.ReadOnlyNamespace(editor, "default") {
		t.Error("ReadOnlyNamespace")
	}
}

func TestObjectsModeVolumes(t *testing.T) {
	p := policyFor("objects")
	claim := func(ns, name string) kube.Object {
		return kube.Object{"spec": map[string]any{"claimRef": map[string]any{"namespace": ns, "name": name}}}
	}
	for _, tt := range []struct {
		name   string
		obj    kube.Object
		id     kube.Identity
		hidden bool
	}{
		{"claim of k9w", claim("monitoring", "k9w-data"), editor, true},
		{"claim of k9w audit log", claim("monitoring", "k9w-audit"), editor, true},
		{"existing claim", claim("monitoring", "my-claim"), editor, true},
		{"claim of another app in the shared namespace", claim("monitoring", "prometheus-data"), editor, false},
		{"claim of a protected namespace", claim("vault", "data"), editor, true},
		{"claim elsewhere", claim("default", "k9w-data"), editor, false},
		{"unbound", kube.Object{}, editor, false},
		{"super-admin", claim("monitoring", "k9w-data"), admin, false},
	} {
		if got := p.HiddenObject(tt.id, kube.PVsGVR, tt.obj); got != tt.hidden {
			t.Errorf("%s: hidden=%v, want %v", tt.name, got, tt.hidden)
		}
	}
	// A volume row is judged by its claim, through the same row filter.
	h := p.Hidden(editor, kube.PVsGVR)
	if !h("monitoring", "k9w-data") || h("monitoring", "prometheus-data") {
		t.Error("volume rows")
	}
	// In the namespace mode a volume of any claim in the namespace is hidden.
	if !policyFor("namespace").HiddenObject(editor, kube.PVsGVR, claim("monitoring", "prometheus-data")) {
		t.Error("namespace mode shows a volume of its namespace")
	}
}

func TestObjectsModeGuardReader(t *testing.T) {
	p := policyFor("objects")
	st := &objReader{}
	r := p.GuardReader(editor, st)
	ctx := context.Background()

	// The shared namespace can be listed; k9w's rows are dropped.
	tbl, err := r.ListTable(ctx, pods, "monitoring", kube.Selectors{}, "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, row := range tbl.Rows {
		names = append(names, row.Meta().Name)
	}
	if !slices.Equal(names, []string{"prometheus-0"}) {
		t.Fatalf("rows %v", names)
	}
	// Reads of k9w's objects are "not found" and never reach the cluster.
	st.calls = nil
	if _, err := r.GetObject(ctx, pods, "monitoring", "k9w-0"); !isStatus(err, http.StatusNotFound) {
		t.Fatalf("get: %v", err)
	}
	if _, err := r.Describe(ctx, pods, "monitoring", "k9w-0"); !isStatus(err, http.StatusNotFound) {
		t.Fatalf("describe: %v", err)
	}
	if _, err := r.Logs(ctx, "monitoring", "k9w-0", kube.LogOptions{}); !isStatus(err, http.StatusNotFound) {
		t.Fatalf("logs: %v", err)
	}
	if _, err := r.HelmGet(ctx, "monitoring", "k9w", 0); !isStatus(err, http.StatusNotFound) {
		t.Fatalf("helm get: %v", err)
	}
	if _, err := r.HelmHistory(ctx, "monitoring", "k9w"); !isStatus(err, http.StatusNotFound) {
		t.Fatalf("helm history: %v", err)
	}
	if _, err := r.GetObject(ctx, pods, "vault", "x"); !isStatus(err, http.StatusForbidden) {
		t.Fatalf("protected namespace: %v", err)
	}
	if len(st.calls) != 0 {
		t.Fatalf("reached the cluster: %v", st.calls)
	}
	// Other objects of the namespace are read.
	if _, err := r.GetObject(ctx, pods, "monitoring", "prometheus-0"); err != nil {
		t.Fatal(err)
	}
	if rc, err := r.Logs(ctx, "monitoring", "prometheus-0", kube.LogOptions{}); err != nil {
		t.Fatal(err)
	} else if rc != nil {
		rc.Close()
	}
	// Helm releases: k9w's own is dropped.
	rels, _, err := r.HelmReleases(ctx, "monitoring")
	if err != nil || len(rels) != 1 || rels[0].Name != "prometheus" {
		t.Fatalf("%v %v", rels, err)
	}
	// The usage of k9w's pods is dropped from the metrics of all namespaces.
	m, err := r.PodMetrics(ctx, "", kube.Selectors{})
	if err != nil || len(m) != 1 || m["monitoring/prometheus-0"].CPU != 1 {
		t.Fatalf("%v %v", m, err)
	}
}

func isStatus(err error, code int) bool {
	se, ok := kube.AsStatus(err)
	return ok && se.Code == code
}

type objReader struct{ stubReader }

func (s *objReader) ListTable(_ context.Context, _ kube.GVR, ns string, _ kube.Selectors, _ string) (*kube.Table, error) {
	s.calls = append(s.calls, "list "+ns)
	t := &kube.Table{}
	for _, n := range []string{"prometheus-0", "k9w-5d8c-xyz", "k9w-users"} {
		var r kube.Row
		r.Object.Metadata.Namespace, r.Object.Metadata.Name = "monitoring", n
		t.Rows = append(t.Rows, r)
	}
	return t, nil
}

func (s *objReader) Logs(_ context.Context, ns, pod string, _ kube.LogOptions) (io.ReadCloser, error) {
	s.calls = append(s.calls, "logs "+ns+"/"+pod)
	return nil, nil
}

func (s *objReader) HelmReleases(context.Context, string) ([]kube.HelmInfo, string, error) {
	return []kube.HelmInfo{{Namespace: "monitoring", Name: "k9w"}, {Namespace: "monitoring", Name: "prometheus"}}, "1", nil
}

func (s *objReader) HelmHistory(_ context.Context, ns, _ string) ([]kube.HelmInfo, error) {
	s.calls = append(s.calls, "history "+ns)
	return nil, nil
}

func (s *objReader) PodMetrics(_ context.Context, ns string, _ kube.Selectors) (map[string]kube.Usage, error) {
	return map[string]kube.Usage{"monitoring/prometheus-0": {CPU: 1}, "monitoring/k9w-5d8c-xyz": {CPU: 2}}, nil
}

func (s *objReader) Describe(_ context.Context, _ kube.GVR, ns, name string) (string, error) {
	s.calls = append(s.calls, "describe "+ns+"/"+name)
	return "described", nil
}

type scriptProvider struct {
	calls int
	seen  []ai.Request
	steps []ai.Response
}

func (p *scriptProvider) Complete(_ context.Context, req ai.Request, onText func(string)) (*ai.Response, error) {
	p.seen = append(p.seen, req)
	r := p.steps[p.calls]
	p.calls++
	if onText != nil && r.Message.Text != "" {
		onText(r.Message.Text)
	}
	return &r, nil
}

func TestObjectsModeQueryMetricsHidesOwnSeries(t *testing.T) {
	now := time.Now().Unix()
	promSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		q := r.URL.Query().Get("query")
		type row struct {
			Metric map[string]string `json:"metric"`
			Values [][2]any          `json:"values"`
		}
		var rows []row
		if strings.Contains(q, "kubelet_volume_stats") {
			rows = []row{
				{Metric: map[string]string{"persistentvolumeclaim": "k9w-data"}, Values: [][2]any{{now - 60, "0.5"}, {now, "0.6"}}},
				{Metric: map[string]string{"persistentvolumeclaim": "my-claim"}, Values: [][2]any{{now - 60, "0.4"}, {now, "0.5"}}},
				{Metric: map[string]string{"persistentvolumeclaim": "prom-data"}, Values: [][2]any{{now - 60, "0.2"}, {now, "0.3"}}},
			}
		} else {
			rows = []row{
				{Metric: map[string]string{"pod": "k9w-5d8c-xyz"}, Values: [][2]any{{now - 60, "0.1"}, {now, "0.2"}}},
				{Metric: map[string]string{"pod": "prometheus-0"}, Values: [][2]any{{now - 60, "0.3"}, {now, "0.4"}}},
			}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "success",
			"data":   map[string]any{"resultType": "matrix", "result": rows},
		})
	}))
	defer promSrv.Close()

	ep, err := ai.NewPromEndpoint(nil, ai.PromSpec{URL: promSrv.URL, AuthType: ai.PromAuthNone}, promSrv.Client())
	if err != nil {
		t.Fatal(err)
	}

	p := policyFor("objects")
	runFor := func(id kube.Identity, tpl string) string {
		t.Helper()
		prov := &scriptProvider{steps: []ai.Response{
			{Message: ai.Message{Role: ai.RoleAssistant, ToolCalls: []ai.ToolCall{{
				ID:    "m1",
				Name:  ai.ToolQueryMetrics,
				Input: json.RawMessage(`{"template":"` + tpl + `","namespace":"monitoring","pod":"","container":"","node":"","range":"1h"}`),
			}}}},
			{Message: ai.Message{Role: ai.RoleAssistant, Text: "done"}},
		}}
		cfg := &ai.Config{Providers: []ai.ProviderConfig{{
			ID: "p", Type: "openai", BaseURL: "http://127.0.0.1",
			Models: []ai.ModelConfig{{ID: "m"}},
		}}}
		svc, err := ai.NewService(ai.Options{
			Config:      cfg,
			Reader:      func(kube.Identity) (ai.Reader, error) { return &objReader{}, nil },
			NewProvider: func(*ai.ProviderConfig) (ai.Provider, error) { return prov, nil },
		})
		if err != nil {
			t.Fatal(err)
		}
		defer svc.Close()
		svc.SetPromSource(func(string) *ai.PromEndpoint { return ep })

		guarded := p.GuardReader(id, &objReader{})
		ans := svc.AskService(context.Background(), ai.ServiceQuestion{
			Identity: id, Reader: guarded, Model: "p/m", Text: "check metrics in monitoring",
		})
		if ans.Text != "done" || len(prov.seen) < 2 {
			t.Fatalf("unexpected answer=%+v seen=%d", ans, len(prov.seen))
		}
		msgs := prov.seen[1].Messages
		res := msgs[len(msgs)-1].ToolResults[0]
		if res.IsError {
			t.Fatalf("tool error: %s", res.Content)
		}
		return res.Content
	}

	// Non-admin in shared namespace: k9w's own pod and PVC series must be dropped.
	podOut := runFor(editor, "pod_cpu")
	if strings.Contains(podOut, "k9w-5d8c-xyz") {
		t.Errorf("k9w pod leaked in query_metrics for editor: %s", podOut)
	}
	if !strings.Contains(podOut, "prometheus-0") {
		t.Errorf("non-k9w pod missing in query_metrics for editor: %s", podOut)
	}
	pvcOut := runFor(editor, "pvc_usage")
	if strings.Contains(pvcOut, "k9w-data") || strings.Contains(pvcOut, "my-claim") {
		t.Errorf("k9w PVC leaked in query_metrics for editor: %s", pvcOut)
	}
	if !strings.Contains(pvcOut, "prom-data") {
		t.Errorf("non-k9w PVC missing in query_metrics for editor: %s", pvcOut)
	}

	// Super-admin sees everything unchanged.
	adminPodOut := runFor(admin, "pod_cpu")
	if !strings.Contains(adminPodOut, "k9w-5d8c-xyz") || !strings.Contains(adminPodOut, "prometheus-0") {
		t.Errorf("super-admin pod metrics missing series: %s", adminPodOut)
	}
	adminPVCOut := runFor(admin, "pvc_usage")
	if !strings.Contains(adminPVCOut, "k9w-data") || !strings.Contains(adminPVCOut, "prom-data") {
		t.Errorf("super-admin pvc metrics missing series: %s", adminPVCOut)
	}
}
