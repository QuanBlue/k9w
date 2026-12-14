package protect

import (
	"context"
	"io"
	"net/http"
	"strings"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
)

// GuardReader wraps the assistant's cluster view for id, so that the assistant
// cannot read what id may not: a protected namespace is refused with 403 and
// rows of protected namespaces are dropped from all-namespace lists. It
// returns r itself when nothing is protected from id.
func (p *Policy) GuardReader(id kube.Identity, r ai.Reader) ai.Reader {
	if !p.Applies(id) {
		return r
	}
	return &guardedReader{Reader: r, p: p, id: id}
}

type guardedReader struct {
	ai.Reader
	p  *Policy
	id kube.Identity
}

func forbidden(msg string) error {
	return &kube.StatusError{Code: http.StatusForbidden, Reason: "Forbidden", Message: msg}
}

func (g *guardedReader) deny(ns string) error {
	if msg, denied := g.p.Denied(g.id, ns); denied {
		return forbidden(msg)
	}
	return nil
}

// denyRelease refuses a Helm release of a protected namespace, and k9w's own in
// a shared one (as not found).
func (g *guardedReader) denyRelease(ns, name string) error {
	if err := g.deny(ns); err != nil {
		return err
	}
	if g.p.ownObject(g.id, kube.HelmGVR, ns, name) {
		return notFound404(NotFoundMessage(kube.HelmGVR, name))
	}
	return nil
}

func (g *guardedReader) ListTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error) {
	if err := g.deny(ns); err != nil {
		return nil, err
	}
	t, err := g.Reader.ListTable(ctx, gvr, ns, sel, cont)
	if err != nil || t == nil {
		return t, err
	}
	if hide := g.p.Hidden(g.id, gvr); hide != nil {
		rows := t.Rows[:0:0]
		for _, row := range t.Rows {
			m := row.Meta()
			ns, name := m.Namespace, m.Name
			if ns == "" && row.ClaimNamespace != "" {
				ns, name = row.ClaimNamespace, row.ClaimName // a volume: hidden with its claim
			}
			if !hide(ns, name) {
				rows = append(rows, row)
			}
		}
		t.Rows = rows
	}
	return t, nil
}

// CanList refuses a protected namespace before the API server is asked.
func (g *guardedReader) CanList(ctx context.Context, gvr kube.GVR, ns string) error {
	if err := g.deny(ns); err != nil {
		return err
	}
	return g.Reader.CanList(ctx, gvr, ns)
}

// HidesObject reports whether an object of kind ("pods", "persistentvolumeclaims")
// in ns with name is hidden from this identity (protected namespace or k9w's
// own object in a shared release namespace).
func (g *guardedReader) HidesObject(kind, ns, name string) bool {
	if g.p.excluded(g.id, ns) {
		return true
	}
	return g.p.ownObject(g.id, kube.GVR{Version: "v1", Resource: kind}, ns, name)
}

func (g *guardedReader) GetObject(ctx context.Context, gvr kube.GVR, ns, name string) (kube.Object, error) {
	if msg, notFound := g.p.Refusal(g.id, gvr, ns, name, false); msg != "" {
		if notFound {
			return nil, notFound404(msg)
		}
		return nil, forbidden(msg)
	}
	o, err := g.Reader.GetObject(ctx, gvr, ns, name)
	if err == nil && g.p.HiddenObject(g.id, gvr, o) {
		return nil, notFound(gvr, name)
	}
	return o, err
}

func notFound(gvr kube.GVR, name string) error {
	return notFound404(NotFoundMessage(gvr, name))
}

func notFound404(msg string) error {
	return &kube.StatusError{Code: http.StatusNotFound, Reason: "NotFound", Message: msg}
}

// hiddenVolume reads a volume first, so that one in a protected namespace is
// described as not found.
func (g *guardedReader) hiddenVolume(ctx context.Context, gvr kube.GVR, name string) error {
	if gvr != kube.PVsGVR || g.p.HiddenIn(g.id) == nil {
		return nil
	}
	o, err := g.Reader.GetObject(ctx, gvr, "", name)
	if err != nil {
		return err
	}
	if g.p.HiddenObject(g.id, gvr, o) {
		return notFound(gvr, name)
	}
	return nil
}

func (g *guardedReader) Describe(ctx context.Context, gvr kube.GVR, ns, name string) (string, error) {
	if msg, notFound := g.p.Refusal(g.id, gvr, ns, name, false); msg != "" {
		if notFound {
			return "", notFound404(msg)
		}
		return "", forbidden(msg)
	}
	if err := g.hiddenVolume(ctx, gvr, name); err != nil {
		return "", err
	}
	// The node's pods and the claim of a volume come from other namespaces.
	if hide := g.p.HiddenIn(g.id); hide != nil {
		if d, ok := g.Reader.(interface {
			DescribeHiding(ctx context.Context, gvr kube.GVR, ns, name string, hide func(namespace, name string) bool) (string, error)
		}); ok {
			return d.DescribeHiding(ctx, gvr, ns, name, hide)
		}
	}
	return g.Reader.Describe(ctx, gvr, ns, name)
}

func (g *guardedReader) Logs(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
	if msg, notFound := g.p.DeniedObject(g.id, kube.GVR{Version: "v1", Resource: "pods"}, ns, pod); msg != "" {
		if notFound {
			return nil, notFound404(msg)
		}
		return nil, forbidden(msg)
	}
	return g.Reader.Logs(ctx, ns, pod, o)
}

func (g *guardedReader) PodMetrics(ctx context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error) {
	if err := g.deny(ns); err != nil {
		return nil, err
	}
	m, err := g.Reader.PodMetrics(ctx, ns, sel)
	if err != nil || ns != "" {
		return m, err
	}
	// All namespaces: the keys are "namespace/name"; drop the protected ones
	// (of the cluster k9w runs in), as the rows of every other all-namespace
	// list are.
	hide := g.p.HiddenIn(g.id)
	if hide == nil {
		return m, nil
	}
	out := make(map[string]kube.Usage, len(m))
	for k, u := range m {
		if i := strings.IndexByte(k, '/'); i > 0 && hide(k[:i], k[i+1:]) {
			continue
		}
		out[k] = u
	}
	return out, nil
}

func (g *guardedReader) HelmReleases(ctx context.Context, ns string) ([]kube.HelmInfo, string, error) {
	if err := g.deny(ns); err != nil {
		return nil, "", err
	}
	rels, rv, err := g.Reader.HelmReleases(ctx, ns)
	if err != nil {
		return rels, rv, err
	}
	out := rels[:0:0]
	for _, h := range rels {
		if !g.p.excluded(g.id, h.Namespace) && !g.p.ownObject(g.id, kube.HelmGVR, h.Namespace, h.Name) {
			out = append(out, h)
		}
	}
	return out, rv, nil
}

func (g *guardedReader) HelmHistory(ctx context.Context, ns, name string) ([]kube.HelmInfo, error) {
	if err := g.denyRelease(ns, name); err != nil {
		return nil, err
	}
	return g.Reader.HelmHistory(ctx, ns, name)
}

func (g *guardedReader) HelmGet(ctx context.Context, ns, name string, revision int) (*kube.HelmRelease, error) {
	if err := g.denyRelease(ns, name); err != nil {
		return nil, err
	}
	return g.Reader.HelmGet(ctx, ns, name, revision)
}
