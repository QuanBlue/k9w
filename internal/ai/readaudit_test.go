package ai

import (
	"context"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

func TestAuditedReader(t *testing.T) {
	var fail error
	pods := kube.GVR{Version: "v1", Resource: "pods"}
	base := &fakeReader{
		listTable: func(context.Context, kube.GVR, string, kube.Selectors, string) (*kube.Table, error) { return nil, fail },
		getObject: func(context.Context, kube.GVR, string, string) (kube.Object, error) { return nil, fail },
		describe:  func(context.Context, kube.GVR, string, string) (string, error) { return "", fail },
		logs:      func(context.Context, string, string, kube.LogOptions) (io.ReadCloser, error) { return nil, fail },
		podMet:    func(context.Context, string, kube.Selectors) (map[string]kube.Usage, error) { return nil, fail },
		nodeMet:   func(context.Context, kube.Selectors) (map[string]kube.Usage, error) { return nil, fail },
		helmList:  func(context.Context, string) ([]kube.HelmInfo, string, error) { return nil, "", fail },
		helmHist:  func(context.Context, string, string) ([]kube.HelmInfo, error) { return nil, fail },
		helmGet:   func(context.Context, string, string, int) (*kube.HelmRelease, error) { return nil, fail },
	}
	run := func(svc *serviceTurn) []string {
		rec := &audit.Recorder{}
		tn := &turn{s: &Service{opt: Options{Reads: audit.NewReads(rec, audit.ReadsAll, time.Now)}}, id: kube.Identity{Username: "ann"}, svc: svc}
		r := tn.audited(base)
		ctx := context.Background()
		_, _ = r.ListTable(ctx, pods, "a", kube.Selectors{Label: "secret=filter"}, "")
		_, _ = r.GetObject(ctx, pods, "a", "p")
		_, _ = r.Describe(ctx, pods, "a", "p")
		_, _ = r.Logs(ctx, "a", "p", kube.LogOptions{})
		_, _ = r.PodMetrics(ctx, "a", kube.Selectors{})
		_, _ = r.NodeMetrics(ctx, kube.Selectors{})
		_, _, _ = r.HelmReleases(ctx, "a")
		_, _ = r.HelmHistory(ctx, "a", "rel")
		_, _ = r.HelmGet(ctx, "a", "rel", 1)
		var out []string
		for _, e := range rec.Events() {
			if e.User != "ann" || strings.Contains(e.Detail, "filter") {
				t.Errorf("%+v", e)
			}
			out = append(out, strings.Join([]string{e.Outcome.String(), e.Resource, e.Namespace, e.Name, e.Detail}, " "))
		}
		return out
	}
	got := run(nil)
	want := []string{
		"success v1/pods a  cluster=default view=list via=ai",
		"success v1/pods a p cluster=default view=yaml via=ai",
		"success v1/pods a p cluster=default view=describe via=ai",
		"success pods/log a p cluster=default view=logs via=ai",
		"success metrics.k8s.io/v1beta1/pods a  cluster=default view=metrics via=ai",
		"success metrics.k8s.io/v1beta1/nodes   cluster=default view=metrics via=ai",
		"success helm.k9w.io/v1/helm a  cluster=default view=list via=ai",
		"success helm.k9w.io/v1/helm a rel cluster=default view=helm_history via=ai",
		"success helm.k9w.io/v1/helm a rel cluster=default view=helm_release via=ai",
	}
	if !slices.Equal(got, want) {
		t.Errorf("got  %q\nwant %q", got, want)
	}
	fail = &kube.StatusError{Code: http.StatusForbidden}
	if got = run(&serviceTurn{channel: "telegram"}); len(got) != 9 || !strings.HasPrefix(got[0], "denied ") || !strings.HasSuffix(got[0], "via=telegram") {
		t.Errorf("%q", got)
	}
	fail = errors.New("down")
	if got = run(nil); len(got) != 0 {
		t.Errorf("%q", got)
	}
}

// The wrapper keeps what the protected reader hides from the metrics.
func TestAuditedReaderStillHides(t *testing.T) {
	tn := &turn{s: &Service{opt: Options{Reads: audit.NewReads(audit.Nop{}, audit.ReadsOff, time.Now)}}}
	h, ok := tn.audited(hidingReader{}).(objectHider)
	if !ok {
		t.Fatal("the wrapper hides that the reader hides objects")
	}
	in := hidingReader{}
	for _, name := range []string{"k9w-0", "web-0", "hidden"} {
		if h.HidesObject("pods", "k9w", name) != in.HidesObject("pods", "k9w", name) {
			t.Errorf("%s: another answer", name)
		}
	}
	if (auditedReader{Reader: &fakeReader{}}).HidesObject("pods", "a", "b") {
		t.Error("a reader that hides nothing hides something")
	}
	r := &fakeReader{}
	if (&turn{s: &Service{}}).audited(r) != Reader(r) {
		t.Error("wrapped without a recorder")
	}
}
