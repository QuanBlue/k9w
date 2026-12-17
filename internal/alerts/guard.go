package alerts

import (
	"context"
	"io"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/ai"
	"github.com/QuanBlue/k9w/internal/kube"
)

// What the assistant reads for the group goes to everyone in it, so on top of
// the identity's RBAC and of internal/protect: no Secret is read whatever the
// role, and the admin's namespace scope is enforced here. Every method of
// ai.Reader is written out (nothing is embedded), so that a new one does not
// compile until it is decided here.

// GuardOptions configures GuardReaderWith.
type GuardOptions struct {
	// Namespaces restricts reads to these namespaces; empty means every namespace.
	Namespaces []string
	// PrivateSecrets reports whether the per-cluster private Secret view switch
	// is enabled, so the refusal tells the model a button to view the Secret
	// privately will be added.
	PrivateSecrets bool
	// PrivateChat marks a direct-chat turn running as the person's own identity
	// (ADR 0021 item 4): still read-only and never reading Secrets.
	PrivateChat bool
	// Channel selects channel-specific refusal hints ("" or "telegram", or "mattermost").
	Channel string
	// OnSecretRefused is called when GetObject or Describe refuses a named Secret.
	OnSecretRefused func(ns, name string)
}

type groupReader struct {
	r               ai.Reader
	ns              []string // empty: every namespace
	privateSecrets  bool
	privateChat     bool
	channel         string
	onSecretRefused func(ns, name string)
}

// GuardReader wraps the cluster view of the group identity.
func GuardReader(r ai.Reader, namespaces []string) ai.Reader {
	return GuardReaderWith(r, GuardOptions{Namespaces: namespaces})
}

// GuardReaderWith wraps r with the Telegram group guard configured by opts.
func GuardReaderWith(r ai.Reader, opts GuardOptions) ai.Reader {
	return &groupReader{
		r:               r,
		ns:              slices.Clone(opts.Namespaces),
		privateSecrets:  opts.PrivateSecrets,
		privateChat:     opts.PrivateChat,
		channel:         opts.Channel,
		onSecretRefused: opts.OnSecretRefused,
	}
}

var _ ai.Reader = (*groupReader)(nil)

const (
	noSecretsBase        = "Secrets are never read in the Telegram group, whoever asks. This is a rule of the group chat, not about the person's account rights. Do not suggest kubectl as a way round. "
	noSecretsOff         = noSecretsBase + "Tell them to open k9w to see it."
	noSecretsOn          = noSecretsBase + "A button to view the Secret privately in a direct chat with the bot will be added to your answer. " + secretExactNames
	noSecretsPrivateBase = "Secrets are never read in Telegram chat, whoever asks. This is a rule of the Telegram chat, not about the person's account rights. Do not suggest kubectl as a way round. "
	noSecretsPrivateOff  = noSecretsPrivateBase + "Tell them to open k9w to see it."
	noSecretsPrivateOn   = noSecretsPrivateBase + "A button to see it will be added, or they can send /secret <namespace>/<name>. " + secretExactNames
	noSecretsMMBase      = "Secrets are never read in chat, whoever asks. This is a rule of the chat channel, not about the person's account rights. Do not suggest kubectl as a way round. "
	noSecretsMMOff       = noSecretsMMBase + "Tell them to open k9w to see it."
	noSecretsMMOn        = noSecretsMMBase + "Tell them to send `secret <namespace>/<name>` in a direct message to this bot to get a one-time k9w link. " + secretExactNames
)

// secretExactNames makes the answer name the real Secrets: people mistype
// namespaces and names, so a template command is no help.
const secretExactNames = "The workload itself can still be read: read it (list the namespace when the name given is not exact), take the Secret names from its env, envFrom, volumes and projected sources, and give one ready command per Secret with the real namespace and name. Never answer with a placeholder or an example name."

func refuse(msg string) error {
	return &ai.GuardError{Message: msg}
}

func (g *groupReader) noSecretsMsg() string {
	if g.channel == ChannelMattermost {
		if g.privateSecrets {
			return noSecretsMMOn
		}
		return noSecretsMMOff
	}
	if g.privateChat {
		if g.privateSecrets {
			return noSecretsPrivateOn
		}
		return noSecretsPrivateOff
	}
	if g.privateSecrets {
		return noSecretsOn
	}
	return noSecretsOff
}

func isSecret(gvr kube.GVR) bool { return strings.HasPrefix(strings.ToLower(gvr.Resource), "secrets") }

func (g *groupReader) scoped() bool { return len(g.ns) > 0 }

func (g *groupReader) in(ns string) bool { return !g.scoped() || slices.Contains(g.ns, ns) }

func (g *groupReader) outside(ns string) error {
	if g.in(ns) {
		return nil
	}
	if ns == "" {
		return refuse("the group may only read the namespaces " + strings.Join(g.ns, ", "))
	}
	return refuse("namespace " + ns + " is outside what the group may read (" + strings.Join(g.ns, ", ") + ")")
}

// one checks a read of one object.
func (g *groupReader) one(gvr kube.GVR, ns, name string) error {
	if isSecret(gvr) {
		if g.onSecretRefused != nil && ns != "" && name != "" {
			g.onSecretRefused(ns, name)
		}
		return refuse(g.noSecretsMsg())
	}
	// The namespace objects of the scope may be read.
	if ns == "" && gvr.Group == "" && gvr.Resource == "namespaces" {
		return g.outside(name)
	}
	return g.outside(ns)
}

func (g *groupReader) Resources(ctx context.Context) ([]kube.APIResource, error) {
	return g.r.Resources(ctx)
}

func (g *groupReader) Lookup(ctx context.Context, gvr kube.GVR) (kube.APIResource, bool, error) {
	return g.r.Lookup(ctx, gvr)
}

func (g *groupReader) ListTable(ctx context.Context, gvr kube.GVR, ns string, sel kube.Selectors, cont string) (*kube.Table, error) {
	if isSecret(gvr) {
		return nil, refuse(g.noSecretsMsg())
	}
	if ns != "" {
		if err := g.outside(ns); err != nil {
			return nil, err
		}
	}
	namespaces := gvr.Group == "" && gvr.Resource == "namespaces"
	if g.scoped() && ns == "" && !namespaces {
		res, ok, err := g.r.Lookup(ctx, gvr)
		if err != nil {
			return nil, err
		}
		if !ok || !res.Namespaced {
			return nil, refuse("cluster-wide objects are outside what the group may read")
		}
	}
	t, err := g.r.ListTable(ctx, gvr, ns, sel, cont)
	if err != nil || t == nil || !g.scoped() || ns != "" {
		return t, err
	}
	rows := t.Rows[:0:0]
	for _, row := range t.Rows {
		m := row.Meta()
		in := m.Namespace
		if namespaces {
			in = m.Name
		}
		if g.in(in) {
			rows = append(rows, row)
		}
	}
	out := *t
	out.Rows = rows
	return &out, nil
}

func (g *groupReader) GetObject(ctx context.Context, gvr kube.GVR, ns, name string) (kube.Object, error) {
	if err := g.one(gvr, ns, name); err != nil {
		return nil, err
	}
	return g.r.GetObject(ctx, gvr, ns, name)
}

func (g *groupReader) Describe(ctx context.Context, gvr kube.GVR, ns, name string) (string, error) {
	if err := g.one(gvr, ns, name); err != nil {
		return "", err
	}
	return g.r.Describe(ctx, gvr, ns, name)
}

func (g *groupReader) Logs(ctx context.Context, ns, pod string, o kube.LogOptions) (io.ReadCloser, error) {
	if err := g.outside(ns); err != nil {
		return nil, err
	}
	return g.r.Logs(ctx, ns, pod, o)
}

func (g *groupReader) PodMetrics(ctx context.Context, ns string, sel kube.Selectors) (map[string]kube.Usage, error) {
	if ns != "" {
		if err := g.outside(ns); err != nil {
			return nil, err
		}
	}
	m, err := g.r.PodMetrics(ctx, ns, sel)
	if err != nil || ns != "" || !g.scoped() {
		return m, err
	}
	out := map[string]kube.Usage{}
	for k, u := range m {
		if n, _, ok := strings.Cut(k, "/"); ok && g.in(n) {
			out[k] = u
		}
	}
	return out, nil
}

func (g *groupReader) NodeMetrics(ctx context.Context, sel kube.Selectors) (map[string]kube.Usage, error) {
	if err := g.outside(""); err != nil {
		return nil, err
	}
	return g.r.NodeMetrics(ctx, sel)
}

// Helm releases are stored in Secrets: the group sees the list and the
// history (names, charts, states), never values or manifests.
func (g *groupReader) HelmReleases(ctx context.Context, ns string) ([]kube.HelmInfo, string, error) {
	if ns != "" {
		if err := g.outside(ns); err != nil {
			return nil, "", err
		}
	}
	rels, rv, err := g.r.HelmReleases(ctx, ns)
	if err != nil || !g.scoped() {
		return rels, rv, err
	}
	out := rels[:0:0]
	for _, h := range rels {
		if g.in(h.Namespace) {
			out = append(out, h)
		}
	}
	return out, rv, nil
}

func (g *groupReader) HelmHistory(ctx context.Context, ns, name string) ([]kube.HelmInfo, error) {
	if err := g.outside(ns); err != nil {
		return nil, err
	}
	return g.r.HelmHistory(ctx, ns, name)
}

func (g *groupReader) HelmGet(context.Context, string, string, int) (*kube.HelmRelease, error) {
	return nil, refuse("Helm values and manifests are stored in Secrets. " + g.noSecretsMsg())
}

// RollbackAccess only serves proposal cards, which the group never gets.
func (g *groupReader) RollbackAccess(context.Context, string, string, string) ([]kube.Access, error) {
	return nil, refuse("changes cannot be prepared from the Telegram group")
}

func (g *groupReader) CanList(ctx context.Context, gvr kube.GVR, ns string) error {
	if isSecret(gvr) {
		return refuse(g.noSecretsMsg())
	}
	if err := g.outside(ns); err != nil {
		return err
	}
	return g.r.CanList(ctx, gvr, ns)
}

// HidesObject reports whether an object is outside the group's namespace scope
// or hidden by the wrapped reader (for example protect in a shared namespace).
func (g *groupReader) HidesObject(kind, ns, name string) bool {
	if ns != "" && !g.in(ns) {
		return true
	}
	if h, ok := g.r.(interface {
		HidesObject(kind, ns, name string) bool
	}); ok {
		return h.HidesObject(kind, ns, name)
	}
	return false
}
