package ai

import (
	"context"
	"io"
	"net/http"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
)

// auditedReader records what the assistant reads for a person: asking it must
// not be a way around the record of what that person looked at.
type auditedReader struct {
	Reader
	note func(view, resource, ns, name string, err error)
}

// audited wraps r with the record of the reads of this turn.
func (t *turn) audited(r Reader) Reader {
	if t.s.opt.Reads == nil || r == nil {
		return r
	}
	via, cluster := "ai", normClusterID(t.id.Cluster)
	if t.svc != nil && t.svc.channel != "" {
		via = t.svc.channel
	}
	return auditedReader{r, func(view, resource, ns, name string, err error) {
		out := audit.Success
		if err != nil {
			if se, ok := kube.AsStatus(err); !ok || se.Code != http.StatusForbidden {
				return
			}
			out = audit.Denied
		}
		t.s.opt.Reads.Record(audit.ReadEvent{User: t.id.Username, Cluster: cluster, View: view, Via: via,
			Event: audit.Event{SourceIP: t.ip, Resource: resource, Namespace: ns, Name: name, Outcome: out}})
	}}
}

func (a auditedReader) ListTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error) {
	t, err := a.Reader.ListTable(ctx, gvr, ns, sel, cont)
	a.note("list", gvr.String(), ns, "", err)
	return t, err
}

func (a auditedReader) GetObject(ctx context.Context, gvr kube.GVR, ns, name string) (kube.Object, error) {
	o, err := a.Reader.GetObject(ctx, gvr, ns, name)
	a.note("yaml", gvr.String(), ns, name, err)
	return o, err
}

func (a auditedReader) Describe(ctx context.Context, gvr kube.GVR, ns, name string) (string, error) {
	s, err := a.Reader.Describe(ctx, gvr, ns, name)
	a.note("describe", gvr.String(), ns, name, err)
	return s, err
}

func (a auditedReader) Logs(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
	rc, err := a.Reader.Logs(ctx, ns, pod, o)
	a.note("logs", "pods/log", ns, pod, err)
	return rc, err
}

func (a auditedReader) PodMetrics(ctx context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error) {
	m, err := a.Reader.PodMetrics(ctx, ns, sel)
	a.note("metrics", "metrics.k8s.io/v1beta1/pods", ns, "", err)
	return m, err
}

func (a auditedReader) NodeMetrics(ctx context.Context, sel kube.Selectors) (map[string]kube.Usage, error) {
	m, err := a.Reader.NodeMetrics(ctx, sel)
	a.note("metrics", "metrics.k8s.io/v1beta1/nodes", "", "", err)
	return m, err
}

func (a auditedReader) HelmReleases(ctx context.Context, ns string) ([]kube.HelmInfo, string, error) {
	h, rv, err := a.Reader.HelmReleases(ctx, ns)
	a.note("list", kube.HelmGVR.String(), ns, "", err)
	return h, rv, err
}

func (a auditedReader) HelmHistory(ctx context.Context, ns, name string) ([]kube.HelmInfo, error) {
	h, err := a.Reader.HelmHistory(ctx, ns, name)
	a.note("helm_history", kube.HelmGVR.String(), ns, name, err)
	return h, err
}

func (a auditedReader) HelmGet(ctx context.Context, ns, name string, revision int) (*kube.HelmRelease, error) {
	h, err := a.Reader.HelmGet(ctx, ns, name, revision)
	a.note("helm_release", kube.HelmGVR.String(), ns, name, err)
	return h, err
}

// CanList is what the metrics tool asks before it reads the metrics of ns.
func (a auditedReader) CanList(ctx context.Context, gvr kube.GVR, ns string) error {
	err := a.Reader.CanList(ctx, gvr, ns)
	a.note("metrics", gvr.String(), ns, "", err)
	return err
}

// HidesObject passes on what the wrapped reader hides (objectHider): embedding
// the Reader alone would lose it, and with it the filter of the metrics.
func (a auditedReader) HidesObject(kind, ns, name string) bool {
	h, ok := a.Reader.(objectHider)
	return ok && h.HidesObject(kind, ns, name)
}
