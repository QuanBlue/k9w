package protect

import (
	"context"
	"net/http"
	"slices"
	"testing"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
)

var (
	editor = kube.Identity{Username: "e", Groups: []string{"k9w:editor"}}
	admin  = kube.Identity{Username: "a", Groups: []string{"k9w:super-admin"}}
	pods   = kube.GVR{Version: "v1", Resource: "pods"}
	nsGVR  = kube.GVR{Version: "v1", Resource: "namespaces"}
	crb    = kube.GVR{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}
	mwc    = kube.GVR{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "mutatingwebhookconfigurations"}
	vwc    = kube.GVR{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingwebhookconfigurations"}
	vap    = kube.GVR{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicies"}
	vapb   = kube.GVR{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "validatingadmissionpolicybindings"}
)

func TestTarget(t *testing.T) {
	p := New([]string{"k9w"})
	for _, tt := range []struct {
		id    kube.Identity
		gvr   kube.GVR
		ns    string
		name  string
		write bool
		deny  bool
	}{
		{editor, pods, "k9w", "x", false, true},
		{editor, pods, "default", "x", true, false},
		{editor, nsGVR, "", "k9w", false, true},
		{editor, nsGVR, "", "default", false, false},
		{editor, crb, "", "x", true, true},
		{editor, crb, "", "x", false, false},
		{editor, mwc, "", "x", true, true},
		{editor, mwc, "", "x", false, false},
		{editor, vwc, "", "x", true, true},
		{editor, vap, "", "x", true, true},
		{editor, vapb, "", "x", true, true},
		{editor, kube.GVR{Group: "admissionregistration.k8s.io", Version: "v1", Resource: "somethingelse"}, "", "x", true, false},
		{admin, pods, "k9w", "x", true, false},
		{admin, crb, "", "x", true, false},
		{admin, mwc, "", "x", true, false},
		{kube.DevIdentity(), pods, "k9w", "x", true, false},
	} {
		if got := p.Target(tt.id, tt.gvr, tt.ns, tt.name, tt.write) != ""; got != tt.deny {
			t.Errorf("%+v: denied=%v", tt, got)
		}
	}
	if (*Policy)(nil).Target(editor, pods, "k9w", "x", true) != "" || New(nil).Enabled() {
		t.Error("an empty policy protects something")
	}
}

func TestVisibleAndHidden(t *testing.T) {
	p := New([]string{"k9w"})
	if got := p.Visible(editor, []string{"a", "k9w", "b"}); !slices.Equal(got, []string{"a", "b"}) {
		t.Fatal(got)
	}
	if got := p.Visible(admin, []string{"a", "k9w"}); len(got) != 2 {
		t.Fatal(got)
	}
	if h := p.Hidden(editor, pods); !h("k9w", "x") || h("default", "x") {
		t.Fatal("pods filter")
	}
	if h := p.Hidden(editor, nsGVR); !h("", "k9w") || h("", "default") {
		t.Fatal("namespaces filter")
	}
	if p.Hidden(admin, pods) != nil {
		t.Fatal("admin filter")
	}
}

type stubReader struct {
	ai.Reader
	calls []string
}

func (s *stubReader) ListTable(_ context.Context, _ kube.GVR, ns string, _ kube.Selectors, _ string) (*kube.Table, error) {
	s.calls = append(s.calls, "list "+ns)
	t := &kube.Table{}
	for _, n := range []string{"default", "k9w"} {
		var r kube.Row
		r.Object.Metadata.Namespace, r.Object.Metadata.Name = n, "p"
		t.Rows = append(t.Rows, r)
	}
	return t, nil
}

func (s *stubReader) GetObject(_ context.Context, _ kube.GVR, ns, name string) (kube.Object, error) {
	s.calls = append(s.calls, "get "+ns)
	return kube.Object{}, nil
}

func (s *stubReader) HelmGet(_ context.Context, ns, _ string, _ int) (*kube.HelmRelease, error) {
	s.calls = append(s.calls, "helm "+ns)
	return nil, nil
}

func (s *stubReader) CanList(_ context.Context, _ kube.GVR, ns string) error {
	s.calls = append(s.calls, "canlist "+ns)
	return nil
}

func TestGuardReaderRefusesMetricsAccessToAProtectedNamespace(t *testing.T) {
	p := New([]string{"k9w"})
	st := &stubReader{}
	r := p.GuardReader(editor, st)
	err := r.CanList(context.Background(), pods, "k9w")
	if se, ok := kube.AsStatus(err); !ok || se.Code != http.StatusForbidden || len(st.calls) != 0 {
		t.Fatalf("%v %v", err, st.calls)
	}
	if err := r.CanList(context.Background(), pods, "default"); err != nil || len(st.calls) != 1 {
		t.Fatalf("%v %v", err, st.calls)
	}
}

func TestGuardReader(t *testing.T) {
	p := New([]string{"k9w"})
	st := &stubReader{}
	r := p.GuardReader(editor, st)
	ctx := context.Background()

	for name, err := range map[string]error{
		"get":  func() error { _, err := r.GetObject(ctx, pods, "k9w", "x"); return err }(),
		"list": func() error { _, err := r.ListTable(ctx, pods, "k9w", kube.Selectors{}, ""); return err }(),
		"helm": func() error { _, err := r.HelmGet(ctx, "k9w", "x", 0); return err }(),
	} {
		se, ok := kube.AsStatus(err)
		if !ok || se.Code != http.StatusForbidden {
			t.Errorf("%s: %v", name, err)
		}
	}
	if len(st.calls) != 0 {
		t.Fatalf("reached the cluster: %v", st.calls)
	}
	// An all-namespaces list drops the protected rows.
	tbl, err := r.ListTable(ctx, pods, "", kube.Selectors{}, "")
	if err != nil || len(tbl.Rows) != 1 || tbl.Rows[0].Meta().Namespace != "default" {
		t.Fatalf("%v %+v", err, tbl)
	}
	// Other namespaces and admins pass.
	if _, err := r.GetObject(ctx, pods, "default", "x"); err != nil {
		t.Fatal(err)
	}
	if got := p.GuardReader(admin, st); got != ai.Reader(st) {
		t.Fatal("admin reader is wrapped")
	}
}

func TestRemoteClustersOnlyKeepTheRBACRule(t *testing.T) {
	p := New([]string{"k9w"})
	remote := kube.Identity{Username: "ed", Groups: []string{"k9w:editor"}, Cluster: "prod"}
	if _, denied := p.Denied(remote, "k9w"); denied {
		t.Fatal("a namespace named k9w on a remote cluster is not k9w's")
	}
	rb := kube.GVR{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}
	if p.Target(remote, rb, "", "x", true) == "" {
		t.Fatal("RBAC writes stay refused on remote clusters")
	}
	if p.Target(remote, mwc, "", "x", true) == "" {
		t.Fatal("webhook configuration writes stay refused on remote clusters")
	}
	home := remote
	home.Cluster = ""
	if _, denied := p.Denied(home, "k9w"); !denied {
		t.Fatal("the home cluster's protected namespace must stay refused")
	}
}

func (s *stubReader) PodMetrics(_ context.Context, ns string, _ kube.Selectors) (map[string]kube.Usage, error) {
	s.calls = append(s.calls, "metrics "+ns)
	return map[string]kube.Usage{"default/web": {CPU: 1}, "k9w/k9w-0": {CPU: 2}, "kube-system/dns": {CPU: 3}}, nil
}

// hidingReader is a reader that can describe with a namespace filter, like *kube.Client.
type hidingReader struct {
	stubReader
	hidden bool
}

func (h *hidingReader) DescribeHiding(_ context.Context, _ kube.GVR, _, _ string, hide func(string) bool) (string, error) {
	h.hidden = hide != nil && hide("k9w") && !hide("default")
	return "described", nil
}

func (h *hidingReader) Describe(context.Context, kube.GVR, string, string) (string, error) {
	return "unfiltered", nil
}

func TestPodMetricsOfAllNamespacesDropTheProtectedOnes(t *testing.T) {
	p := New([]string{"k9w"})
	st := &stubReader{}
	ctx := context.Background()
	m, err := p.GuardReader(editor, st).PodMetrics(ctx, "", kube.Selectors{})
	if err != nil || len(m) != 2 || m["k9w/k9w-0"] != (kube.Usage{}) || m["default/web"].CPU != 1 {
		t.Fatalf("%v %v", m, err)
	}
	if _, ok := m["k9w/k9w-0"]; ok {
		t.Fatalf("a protected pod is in the metrics: %v", m)
	}
	if _, err := p.GuardReader(editor, st).PodMetrics(ctx, "k9w", kube.Selectors{}); err == nil {
		t.Fatal("the metrics of a protected namespace were answered")
	}
	// The admin and a remote cluster see everything.
	if got := p.GuardReader(admin, st); got != ai.Reader(st) {
		t.Fatal("admin reader is wrapped")
	}
	remote := kube.Identity{Username: "ed", Groups: []string{"k9w:editor"}, Cluster: "prod"}
	if m, _ := p.GuardReader(remote, st).PodMetrics(ctx, "", kube.Selectors{}); len(m) != 3 {
		t.Fatalf("remote cluster: %v", m)
	}
}

func TestDescribeHidesWhatTheProtectedNamespaceHolds(t *testing.T) {
	p := New([]string{"k9w"})
	h := &hidingReader{}
	node := kube.GVR{Version: "v1", Resource: "nodes"}
	got, err := p.GuardReader(editor, h).Describe(context.Background(), node, "", "n1")
	if err != nil || got != "described" || !h.hidden {
		t.Fatalf("%q %v hidden=%v", got, err, h.hidden)
	}
	if got, _ := p.GuardReader(admin, h).Describe(context.Background(), node, "", "n1"); got != "unfiltered" {
		t.Fatalf("admin: %q", got)
	}
	remote := kube.Identity{Username: "ed", Groups: []string{"k9w:editor"}, Cluster: "prod"}
	if got, _ := p.GuardReader(remote, h).Describe(context.Background(), node, "", "n1"); got != "unfiltered" {
		t.Fatalf("remote: %q", got)
	}
	if p.HiddenNamespace(admin) != nil || p.HiddenNamespace(editor) == nil || p.HiddenNamespace(remote) != nil || New(nil).HiddenNamespace(editor) != nil {
		t.Fatal("HiddenNamespace")
	}
}

func TestOpenShiftProjectsMirrorNamespaces(t *testing.T) {
	p := New([]string{"k9w"})
	projects := kube.GVR{Group: "project.openshift.io", Version: "v1", Resource: "projects"}
	requests := kube.GVR{Group: "project.openshift.io", Version: "v1", Resource: "projectrequests"}
	for _, g := range []kube.GVR{projects, requests} {
		for _, write := range []bool{false, true} {
			if p.Target(editor, g, "", "k9w", write) == "" {
				t.Errorf("%s k9w write=%v: not refused", g, write)
			}
			if p.Target(editor, g, "", "other", write) != "" {
				t.Errorf("%s other write=%v: refused", g, write)
			}
			if p.Target(admin, g, "", "k9w", write) != "" {
				t.Errorf("%s k9w write=%v: admin refused", g, write)
			}
		}
	}
	// Another group's "projects" is not a namespace mirror.
	other := kube.GVR{Group: "example.com", Version: "v1", Resource: "projects"}
	if p.Target(editor, other, "", "k9w", false) != "" {
		t.Error("a foreign projects resource was refused")
	}
	// Rows of a project watch are filtered like namespace rows.
	hide := p.Hidden(editor, projects)
	if hide == nil || !hide("", "k9w") || hide("", "other") {
		t.Error("project rows of a protected namespace are not hidden")
	}
	if p.Hidden(admin, projects) != nil {
		t.Error("admin has rows hidden")
	}
}
