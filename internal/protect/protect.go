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

// Policy is the set of protected namespaces. The zero value and nil protect
// nothing.
type Policy struct {
	list []string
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
func (p *Policy) Enabled() bool { return p != nil && len(p.list) > 0 }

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
	return !IsAdmin(id) && (p.Enabled() || ScopedAdmin(id))
}

// excluded reports whether ns is out of id's reach: a protected namespace of
// the cluster k9w runs in, or, for a ScopedAdmin on any cluster, kube-system
// and the protected namespaces.
func (p *Policy) excluded(id kube.Identity, ns string) bool {
	switch {
	case ns == "" || IsAdmin(id):
		return false
	case ScopedAdmin(id):
		return ns == ScopedOutNamespace || p.IsProtected(ns)
	}
	return p.home(id) && p.IsProtected(ns)
}

// hides reports whether lists may hide namespaces from id.
func (p *Policy) hides(id kube.Identity) bool {
	return p.Applies(id) && (ScopedAdmin(id) || p.home(id))
}

// ScopedOutNamespace is out of a ScopedAdmin's reach whatever is protected.
const ScopedOutNamespace = "kube-system"

// ScopedMessage is the answer to a cluster admin's write of a cluster-scoped object.
func ScopedMessage() string {
	return "a cluster admin cannot change cluster-scoped objects through k9w: " + who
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
	if !p.Applies(id) {
		return ""
	}
	if p.excluded(id, ns) {
		return Message(ns)
	}
	if mirrorsNamespace(gvr) && p.excluded(id, name) {
		return Message(name)
	}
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

// HiddenNamespace returns the function that says whether a namespace must stay
// out of what id reads (a node's pods, a volume's claim), or nil when nothing
// is hidden from id. Protected namespaces name namespaces of the cluster k9w
// runs in only.
func (p *Policy) HiddenNamespace(id kube.Identity) func(ns string) bool {
	if !p.hides(id) {
		return nil
	}
	return func(ns string) bool { return p.excluded(id, ns) }
}

// HiddenObject reports whether id must not see obj at all, a cluster-scoped
// object that belongs to a protected namespace: a PersistentVolume bound to a
// claim there (authz-7 of assessment 1: its claimRef and local path named
// k9w's namespace and data volume). The answer to a hidden object is "not
// found", which does not name the namespace.
func (p *Policy) HiddenObject(id kube.Identity, gvr kube.GVR, obj kube.Object) bool {
	if !p.hides(id) || gvr != kube.PVsGVR || obj == nil {
		return false
	}
	return p.excluded(id, kube.ClaimNamespace(obj))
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
	return func(ns, _ string) bool { return p.excluded(id, ns) }
}
