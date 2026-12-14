// Package protect keeps k9w's own namespace (and any other namespace named in
// --protected-namespaces) out of reach of everyone but k9w:super-admin.
//
// Why: k9w impersonates the signed-in user with their k9w groups. A
// ClusterRoleBinding of the built-in "edit" role to k9w:editor would give an
// editor the Secrets of k9w itself (session signing key, TOTP key, user
// records). The chart no longer does that, but a cluster admin may bind roles
// wider than the chart does, so k9w refuses the request itself: whatever
// Kubernetes RBAC would allow, a non-admin gets 403 for anything in a
// protected namespace, reads included.
//
// The policy is pure: it decides, the callers (HTTP handlers, WebSocket ops,
// the assistant's reader) answer and audit.
package protect

import (
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/config"
	"github.com/QuanBlue/k9w/internal/kube"
)

// AdminGroup is kube.AdminGroup (k9w:super-admin): its members are the only
// accounts that may reach a protected namespace; what they may do there is their
// RBAC on the cluster. A k9w cluster admin (the access-table role
// "cluster-admin") is refused kube-system and the protected namespaces on the
// cluster it administers, and every RBAC and admission write (see ScopedOut).
const AdminGroup = kube.AdminGroup

// who names the accounts that pass, in the answers.
const who = "members of " + kube.AdminGroup + " only"

// rbacGroup holds the roles and bindings that could grant access.
const rbacGroup = "rbac.authorization.k8s.io"

var rbacResources = []string{"roles", "rolebindings", "clusterroles", "clusterrolebindings"}

// admissionGroup holds the webhook configurations and admission policies. They
// are cluster-scoped and intercept requests to every namespace, so a user who
// can write one can change or deny what is created in a protected namespace, or
// send what is created there to a server of their own.
const admissionGroup = "admissionregistration.k8s.io"

var admissionResources = []string{
	"mutatingwebhookconfigurations", "validatingwebhookconfigurations",
	"validatingadmissionpolicies", "validatingadmissionpolicybindings",
	"mutatingadmissionpolicies", "mutatingadmissionpolicybindings",
}

// openshiftProjectGroup holds Project and ProjectRequest, which mirror
// namespaces: a project has the name of its namespace, and creating a
// ProjectRequest creates the namespace.
const openshiftProjectGroup = "project.openshift.io"

// mirrorsNamespace reports whether the objects of gvr are named like the
// namespace they stand for: Namespaces and OpenShift Projects and
// ProjectRequests.
func mirrorsNamespace(gvr kube.GVR) bool {
	switch gvr.Group {
	case "":
		return gvr.Resource == "namespaces"
	case openshiftProjectGroup:
		return gvr.Resource == "projects" || gvr.Resource == "projectrequests"
	}
	return false
}

// Release describes how k9w's own namespace is protected when it is shared with
// other software (chart value protect.releaseNamespace=objects): the namespace
// is not hidden, k9w's own objects are, and the namespace is read-only for
// everyone but k9w:super-admin. The zero value is the default, where the
// namespace is one of the protected ones and hidden whole.
type Release struct {
	// Namespace is the namespace k9w runs in.
	Namespace string
	// Objects turns the mode on.
	Objects bool
	// Name is the Helm release; Fullname is the chart's fullname, the name of
	// its Deployment and the prefix of every other object of the release.
	Name, Fullname string
	// Names are more exact object names (an existing ServiceAccount or claim).
	Names []string
}

// ownPrefix names what k9w itself creates besides the objects of the chart:
// its state Secrets (k9w-users, k9w-keys, k9w-conv-0 ...), which have fixed
// names whatever the release is called, and anything an operator names after
// them (k9w-backup-s3). Hiding too much is acceptable, hiding too little is not.
const ownPrefix = "k9w"

// helmSecretPrefix starts the name of a Helm release Secret.
const helmSecretPrefix = "sh.helm.release.v1."

// Policy is the set of protected namespaces. The zero value and nil protect
// nothing.
type Policy struct {
	list []string
	rel  Release
	// system refuses SystemNamespaces to every non-super-admin on every
	// cluster (--protect-system-namespaces, on by default).
	system bool
	// maybeHome reports whether a stored cluster may be the one k9w runs in
	// (clusters.Registry.MaybeHome): found to be, or not checked yet.
	maybeHome func(cluster string) bool
}

// WithMaybeHome makes the protected namespaces apply as well on the stored
// clusters fn names (authz-2 of assessment 1: the cluster k9w runs in, added
// under another id, is refused once known; until its check tells, its
// namespaces of those names are protected). Call it before the policy is used.
func (p *Policy) WithMaybeHome(fn func(cluster string) bool) *Policy {
	if p != nil {
		p.maybeHome = fn
	}
	return p
}

// SystemNamespaces are Kubernetes' own namespaces. Their ConfigMaps, pod logs
// and events often hold cluster tokens and connection strings, so with
// --protect-system-namespaces (the default) only super-admins reach them
// through k9w, on every cluster.
var SystemNamespaces = []string{"kube-system", "kube-public", "kube-node-lease"}

// WithSystemNamespaces turns the SystemNamespaces rule on or off. Call it
// before the policy is used.
func (p *Policy) WithSystemNamespaces(on bool) *Policy {
	if p != nil {
		p.system = on
	}
	return p
}

// systemOut reports whether ns is a system namespace the policy refuses.
func (p *Policy) systemOut(ns string) bool {
	return p != nil && p.system && slices.Contains(SystemNamespaces, ns)
}

// ForConfig returns the policy the configuration asks for: its protected
// namespaces, the system namespaces rule and, in objects mode, how k9w's own
// namespace is shared.
func ForConfig(cfg *config.Config) *Policy {
	p := New(cfg.ProtectedNamespaces).WithSystemNamespaces(cfg.ProtectSystemNamespaces)
	if cfg.ReleaseObjects {
		p.WithRelease(Release{
			Namespace: cfg.ReleaseNamespace, Objects: true,
			Name: cfg.ReleaseName, Fullname: cfg.ReleaseFullname, Names: cfg.ReleaseObjectNames,
		})
	}
	return p
}

// WithRelease sets how k9w's own namespace is protected (see Release). Call it
// before the policy is used.
func (p *Policy) WithRelease(r Release) *Policy {
	if p != nil && r.Objects && r.Namespace != "" {
		p.rel = r
	}
	return p
}

// objects reports whether k9w's namespace is shared: shown, read-only, with
// k9w's own objects hidden.
func (p *Policy) objects() bool { return p != nil && p.rel.Objects }

// New returns a policy for the namespaces; empty names are ignored.
func New(namespaces []string) *Policy {
	p := &Policy{}
	for _, ns := range namespaces {
		if ns = strings.TrimSpace(ns); ns != "" && !slices.Contains(p.list, ns) {
			p.list = append(p.list, ns)
		}
	}
	return p
}

// Enabled reports whether any namespace is protected.
func (p *Policy) Enabled() bool { return p != nil && (len(p.list) > 0 || p.objects()) }

// Namespaces returns the protected namespaces.
func (p *Policy) Namespaces() []string {
	if p == nil {
		return nil
	}
	return slices.Clone(p.list)
}

// IsProtected reports whether ns is protected, whoever asks.
func (p *Policy) IsProtected(ns string) bool {
	return p != nil && ns != "" && slices.Contains(p.list, ns)
}

// IsAdmin reports whether id may reach protected namespaces. The dev
// identity (the local kubeconfig user, no accounts) counts as admin.
func IsAdmin(id kube.Identity) bool {
	return id.Dev || kube.IsSuperAdmin(id.AccountGroups())
}

// ScopedAdmin reports whether id is a k9w cluster admin on its cluster (the
// access table made k9w impersonate k9w:cluster-admin) and not a super-admin.
// On every cluster, whether namespaces are protected or not, such an identity
// is refused kube-system and the protected namespaces, reads included, and
// every write of roles, bindings, webhook configurations, admission policies
// and other cluster-scoped objects: the ClusterRole admin it is bound to holds
// those namespaces too, and Kubernetes RBAC cannot leave them out.
func ScopedAdmin(id kube.Identity) bool {
	return !IsAdmin(id) && slices.Contains(id.Groups, kube.ClusterAdminGroup)
}

// Applies reports whether the policy may refuse anything to id: a namespace is
// protected and id is not a super-admin, or id is a ScopedAdmin.
func (p *Policy) Applies(id kube.Identity) bool {
	return !IsAdmin(id) && (p.Enabled() || ScopedAdmin(id) || (p != nil && p.system))
}

// excluded reports whether ns is out of id's reach: a protected namespace of
// the cluster k9w runs in, or, for a ScopedAdmin on any cluster, kube-system
// and the protected namespaces.
func (p *Policy) excluded(id kube.Identity, ns string) bool {
	switch {
	case ns == "" || IsAdmin(id):
		return false
	case p.systemOut(ns):
		return true
	}
	return p.excludedBase(id, ns)
}

// SystemOnly reports whether ns is out of id's reach only because of the
// system namespaces rule (kube-system, kube-public, kube-node-lease): every
// node runs pods there, so cordoning a node or skipping such pods in a drain
// is not refused for them; evicting one is.
func (p *Policy) SystemOnly(id kube.Identity, ns string) bool {
	return ns != "" && !IsAdmin(id) && p.systemOut(ns) && !p.excludedBase(id, ns)
}

// excludedBase is excluded without the system namespaces rule.
func (p *Policy) excludedBase(id kube.Identity, ns string) bool {
	switch {
	case ns == "" || IsAdmin(id):
		return false
	case ScopedAdmin(id):
		return ns == ScopedOutNamespace || p.IsProtected(ns)
	}
	return p.home(id) && p.IsProtected(ns)
}

// sharedNS reports whether ns is k9w's own namespace in objects mode, for an
// identity that is not a super-admin and is on the cluster k9w runs in.
func (p *Policy) sharedNS(id kube.Identity, ns string) bool {
	return p.objects() && ns == p.rel.Namespace && !IsAdmin(id) && p.home(id)
}

// matchBase reports whether name is base, or base followed by "-" or "." (the
// objects of a release, and the events about them, which are named
// "<object>.<hex>").
func matchBase(name, base string) bool {
	return base != "" && (name == base || (strings.HasPrefix(name, base) && len(name) > len(base) && (name[len(base)] == '-' || name[len(base)] == '.')))
}

// ownName reports whether name, in k9w's own namespace, is an object of k9w:
// the chart's fullname and what follows it, the fixed "k9w" names of its state
// Secrets, the Helm release Secrets, the extra names, and, for a Helm
// release row, the release itself.
func (p *Policy) ownName(gvr kube.GVR, name string) bool {
	if name == "" {
		return false
	}
	r := p.rel
	switch {
	case matchBase(name, r.Fullname), matchBase(name, ownPrefix),
		strings.HasPrefix(name, helmSecretPrefix+r.Name+".v"),
		r.named(name):
		return true
	}
	return gvr == kube.HelmGVR && name == r.Name
}

// named reports whether name is one of the extra names, or the name of an event
// about one ("<object>.<hex>").
func (r Release) named(name string) bool {
	return slices.ContainsFunc(r.Names, func(n string) bool {
		return n != "" && (name == n || strings.HasPrefix(name, n+"."))
	})
}

// ownObject reports whether (ns, name) is an object of k9w that id must not
// see in the shared namespace.
func (p *Policy) ownObject(id kube.Identity, gvr kube.GVR, ns, name string) bool {
	return p.sharedNS(id, ns) && p.ownName(gvr, name)
}

// hides reports whether lists may hide namespaces from id.
func (p *Policy) hides(id kube.Identity) bool {
	return p.Applies(id) && (ScopedAdmin(id) || p.home(id) || (p != nil && p.system))
}

// ScopedOutNamespace is out of a ScopedAdmin's reach whatever is protected.
const ScopedOutNamespace = "kube-system"

// ScopedMessage is the answer to a cluster admin's write of a cluster-scoped object.
func ScopedMessage() string {
	return "a cluster admin cannot change cluster-scoped objects through k9w: " + who
}

// ReadOnlyMessage is the answer to a write in k9w's own namespace when it is
// shared with other software.
func ReadOnlyMessage(ns string) string {
	return "namespace " + ns + " is read-only because k9w runs there: " + who
}

// NotFoundMessage is the answer to a read of an object of k9w in the shared
// namespace: it does not say what hides it.
func NotFoundMessage(gvr kube.GVR, name string) string {
	return gvr.Resource + " \"" + name + "\" not found"
}

// Message is the answer to a request for protected namespace ns.
func Message(ns string) string {
	return "namespace " + ns + " is protected: " + who
}

// RBACMessage is the answer to a write on RBAC objects.
func RBACMessage() string {
	return "roles and bindings cannot be changed through k9w while namespace protection is on: " + who
}

// AdmissionMessage is the answer to a write on webhook configurations and
// admission policies.
func AdmissionMessage() string {
	return "webhook configurations and admission policies cannot be changed through k9w while namespace protection is on: " + who
}

// home reports whether id is on the cluster k9w runs in, or on a stored one
// that may be it: protected namespaces name namespaces there. On the other
// remote clusters only the RBAC rule applies.
func (p *Policy) home(id kube.Identity) bool {
	if id.Cluster == "" || id.Cluster == "default" {
		return true
	}
	return p != nil && p.maybeHome != nil && p.maybeHome(id.Cluster)
}

// Denied reports whether id must not reach ns, and the message to answer.
func (p *Policy) Denied(id kube.Identity, ns string) (string, bool) {
	if p.excluded(id, ns) {
		return Message(ns), true
	}
	return "", false
}

// DeniedWrite is Denied for a request that changes ns, or opens a shell, an
// attach or a port forward in it: k9w's own namespace is also refused when it
// is shared (objects mode).
func (p *Policy) DeniedWrite(id kube.Identity, ns string) (string, bool) {
	if msg, denied := p.Denied(id, ns); denied {
		return msg, true
	}
	if p.sharedNS(id, ns) {
		return ReadOnlyMessage(ns), true
	}
	return "", false
}

// DeniedObject is Denied for a read of one object (the logs of a pod): the
// message ("" when the read may go on), and whether the object is only hidden,
// to be answered as not found.
func (p *Policy) DeniedObject(id kube.Identity, gvr kube.GVR, ns, name string) (msg string, notFound bool) {
	if msg, denied := p.Denied(id, ns); denied {
		return msg, false
	}
	if p.ownObject(id, gvr, ns, name) {
		return NotFoundMessage(gvr, name), true
	}
	return "", false
}

// Target decides a request on one object. ns is the namespace (empty for a
// cluster-scoped object), write says whether the request changes the cluster.
// It returns the message to answer with, or "" when the request may go on.
//
//   - anything in a protected namespace is refused to non-admins, reads too;
//   - the Namespace object of a protected namespace is refused likewise, and so
//     are the OpenShift Project and ProjectRequest of that name;
//   - roles, rolebindings, clusterroles and clusterrolebindings cannot be
//     written by non-admins while protection is on: with them a user could
//     bind themselves to a role in the protected namespace;
//   - webhook configurations and admission policies likewise, because they
//     intercept requests to every namespace, the protected ones included.
//
// A ScopedAdmin is also refused every write of a cluster-scoped object.
func (p *Policy) Target(id kube.Identity, gvr kube.GVR, ns, name string, write bool) string {
	msg, _ := p.Refusal(id, gvr, ns, name, write)
	return msg
}

// Refusal is Target that also says whether the answer should be "not found":
// the request is a read of an object of k9w in the shared namespace (objects
// mode), which must not be told apart from an object that does not exist.
// Writes in the shared namespace are refused whatever the object (the
// namespace is read-only, ReadOnlyMessage), and so is the write of its
// Namespace object.
func (p *Policy) Refusal(id kube.Identity, gvr kube.GVR, ns, name string, write bool) (msg string, notFound bool) {
	if !p.Applies(id) {
		return "", false
	}
	if p.excluded(id, ns) {
		return Message(ns), false
	}
	if mirrorsNamespace(gvr) && p.excluded(id, name) {
		return Message(name), false
	}
	if write && mirrorsNamespace(gvr) && p.sharedNS(id, name) {
		return ReadOnlyMessage(name), false
	}
	if p.sharedNS(id, ns) {
		if write {
			return ReadOnlyMessage(ns), false
		}
		if p.ownName(gvr, name) {
			return NotFoundMessage(gvr, name), true
		}
	}
	return p.refusal(id, gvr, ns, write), false
}

// refusal is the rest of Refusal: the RBAC, admission and cluster-scoped rules.
func (p *Policy) refusal(id kube.Identity, gvr kube.GVR, ns string, write bool) string {
	if write && gvr.Group == rbacGroup && slices.Contains(rbacResources, gvr.Resource) {
		return RBACMessage()
	}
	if write && gvr.Group == admissionGroup && slices.Contains(admissionResources, gvr.Resource) {
		return AdmissionMessage()
	}
	if write && ns == "" && ScopedAdmin(id) && gvr.Resource != "" && gvr != kube.HelmGVR {
		return ScopedMessage()
	}
	return ""
}

// Visible filters a namespace list for id: non-admins do not see protected
// namespaces at all (the alternative, listing them greyed out, would still
// tell an attacker where k9w runs).
func (p *Policy) Visible(id kube.Identity, namespaces []string) []string {
	if !p.hides(id) {
		return namespaces
	}
	out := make([]string, 0, len(namespaces))
	for _, ns := range namespaces {
		if !p.excluded(id, ns) {
			out = append(out, ns)
		}
	}
	return out
}

// Own reports whether the object belongs to k9w itself, running in namespace
// release: everything there, or in objects mode k9w's own objects of it.
// Whoever asks, such objects have no change history.
func (p *Policy) Own(release string, gvr kube.GVR, ns, name string) bool {
	if p.objects() {
		return ns == p.rel.Namespace && p.ownName(gvr, name)
	}
	return release != "" && ns == release
}

// HiddenIn returns the function that says whether an object (namespace and
// name) must stay out of what id reads (a node's pods, a volume's claim, the
// pods and events an overview counts), or nil when nothing is hidden from id.
// A hidden namespace hides everything in it; in objects mode only k9w's own
// objects of its namespace are hidden. A name "" asks about the namespace only
// (a namespace's own listing, the volumes of a metrics read). Protected
// namespaces name namespaces of the cluster k9w runs in only.
func (p *Policy) HiddenIn(id kube.Identity) func(ns, name string) bool {
	if !p.hides(id) {
		return nil
	}
	return func(ns, name string) bool {
		return p.excluded(id, ns) || p.ownObject(id, kube.GVR{}, ns, name)
	}
}

// ReadOnlyNamespace reports whether ns is k9w's own namespace shared with other
// software (objects mode) for id: it is shown, but nothing in it may be written.
func (p *Policy) ReadOnlyNamespace(id kube.Identity, ns string) bool { return p.sharedNS(id, ns) }

// HiddenObject reports whether id must not see obj at all, a cluster-scoped
// object that belongs to a protected namespace: a PersistentVolume bound to a
// claim there (authz-7 of assessment 1: its claimRef and local path named
// k9w's namespace and data volume). The answer to a hidden object is "not
// found", which does not name the namespace.
func (p *Policy) HiddenObject(id kube.Identity, gvr kube.GVR, obj kube.Object) bool {
	if !p.hides(id) || gvr != kube.PVsGVR || obj == nil {
		return false
	}
	ns := kube.ClaimNamespace(obj)
	return p.excluded(id, ns) || p.ownObject(id, kube.GVR{}, ns, kube.ClaimName(obj))
}

// Hidden returns the row filter of a Table watch of gvr for id: it reports
// whether the row (namespace and name) is in a protected namespace, or is the
// Namespace object of one. It returns nil when nothing is hidden from id.
func (p *Policy) Hidden(id kube.Identity, gvr kube.GVR) func(ns, name string) bool {
	if !p.hides(id) {
		return nil
	}
	if mirrorsNamespace(gvr) {
		return func(_, name string) bool { return p.excluded(id, name) }
	}
	return func(ns, name string) bool { return p.excluded(id, ns) || p.ownObject(id, gvr, ns, name) }
}
