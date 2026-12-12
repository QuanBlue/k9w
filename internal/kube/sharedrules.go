package kube

import (
	"slices"
	"strings"
)

// The rules of the k9w roles, for a cluster in shared-identity mode (shared.go):
// there every account calls the API server as the kubeconfig's own identity,
// so Kubernetes no longer tells the accounts apart and k9w enforces each role
// itself. The rules are those the RBAC manifest binds in impersonation mode
// (internal/clusters, rbac.go):
//
//   - viewer: the built-in ClusterRole "view" (no Secrets);
//   - editor: "view" and k9w-edit (the built-in "edit" without Secrets,
//     serviceaccounts/token and impersonation);
//   - admin in a namespace: the built-in ClusterRole "admin" (Secrets, Roles and
//     RoleBindings of the namespace included, no impersonation);
//   - k9w cluster admin (on all namespaces): "admin" everywhere and a read of
//     nodes, namespaces, volumes, storage classes and CRDs;
//   - admin on all namespaces: the ClusterRole cluster-admin, everything.
//
// Custom resources are left out of viewer, editor and admin, as the built-in
// roles leave them out unless a CRD aggregates into them.

// Level is the highest k9w role a credential can back, in one namespace or on
// the whole cluster, in increasing order.
type Level int

const (
	// LevelNone: not even a viewer's read.
	LevelNone Level = iota
	LevelViewer
	LevelEditor
	// LevelAdmin is the admin of a namespace (the ClusterRole admin there).
	LevelAdmin
	// LevelClusterAdmin is the k9w cluster admin: admin on every namespace and
	// the cluster reads. Only on the whole cluster.
	LevelClusterAdmin
	// LevelFull is everything (the ClusterRole cluster-admin): the admin row on
	// all namespaces. Only on the whole cluster.
	LevelFull
)

// String names the level as the access table names roles.
func (l Level) String() string {
	switch l {
	case LevelViewer:
		return "viewer"
	case LevelEditor:
		return "editor"
	case LevelAdmin:
		return "admin"
	case LevelClusterAdmin:
		return "cluster-admin"
	case LevelFull:
		return "admin-all"
	}
	return "none"
}

var readVerbs = []string{"get", "list", "watch"}
var writeVerbs = []string{"create", "delete", "deletecollection", "patch", "update"}
var allVerbs = []string{"get", "list", "watch", "create", "delete", "deletecollection", "patch", "update"}

func rr(verbs []string, groups []string, res ...string) ResourceRule {
	return ResourceRule{Verbs: verbs, APIGroups: groups, Resources: res}
}

// viewRules is the built-in ClusterRole view (Kubernetes 1.31), with the
// metrics that metrics-server aggregates into it.
var viewRules = []ResourceRule{
	rr(readVerbs, []string{""}, "configmaps", "endpoints", "persistentvolumeclaims", "persistentvolumeclaims/status", "pods", "replicationcontrollers", "replicationcontrollers/scale", "serviceaccounts", "services", "services/status"),
	rr(readVerbs, []string{""}, "bindings", "events", "limitranges", "namespaces/status", "pods/log", "pods/status", "replicationcontrollers/status", "resourcequotas", "resourcequotas/status"),
	rr(readVerbs, []string{""}, "namespaces"),
	rr(readVerbs, []string{"discovery.k8s.io"}, "endpointslices"),
	rr(readVerbs, []string{"apps"}, "controllerrevisions", "daemonsets", "daemonsets/status", "deployments", "deployments/scale", "deployments/status", "replicasets", "replicasets/scale", "replicasets/status", "statefulsets", "statefulsets/scale", "statefulsets/status"),
	rr(readVerbs, []string{"autoscaling"}, "horizontalpodautoscalers", "horizontalpodautoscalers/status"),
	rr(readVerbs, []string{"batch"}, "cronjobs", "cronjobs/status", "jobs", "jobs/status"),
	rr(readVerbs, []string{"extensions"}, "daemonsets", "daemonsets/status", "deployments", "deployments/scale", "deployments/status", "ingresses", "ingresses/status", "networkpolicies", "replicasets", "replicasets/scale", "replicasets/status", "replicationcontrollers/scale"),
	rr(readVerbs, []string{"policy"}, "poddisruptionbudgets", "poddisruptionbudgets/status"),
	rr(readVerbs, []string{"networking.k8s.io"}, "ingresses", "ingresses/status", "networkpolicies"),
	rr(readVerbs, []string{"metrics.k8s.io"}, "pods", "nodes"),
}

// EditRules are the rules of the ClusterRole k9w-edit (clusters.EditRole, whose
// test keeps the two the same).
var EditRules = []ResourceRule{
	rr([]string{"get"}, []string{""}, "pods/attach", "pods/exec", "pods/portforward", "pods/proxy"),
	rr(writeVerbs, []string{""}, "pods", "pods/attach", "pods/exec", "pods/portforward", "pods/proxy"),
	rr([]string{"get", "patch", "update"}, []string{""}, "pods/ephemeralcontainers"),
	rr(writeVerbs, []string{""}, "configmaps", "endpoints", "persistentvolumeclaims", "persistentvolumeclaims/status", "replicationcontrollers", "replicationcontrollers/scale", "serviceaccounts", "services", "services/proxy"),
	rr(writeVerbs, []string{"apps"}, "daemonsets", "deployments", "deployments/rollback", "deployments/scale", "replicasets", "replicasets/scale", "statefulsets", "statefulsets/scale"),
	rr(writeVerbs, []string{"autoscaling"}, "horizontalpodautoscalers"),
	rr(writeVerbs, []string{"batch"}, "cronjobs", "jobs"),
	rr(writeVerbs, []string{"extensions", "networking.k8s.io"}, "ingresses", "networkpolicies"),
	rr(writeVerbs, []string{"policy"}, "poddisruptionbudgets"),
	rr(writeVerbs, []string{"coordination.k8s.io"}, "leases"),
}

// adminExtra is what the ClusterRole admin has on top of view and k9w-edit:
// Secrets, ServiceAccount tokens, evictions, Roles and RoleBindings. Its
// impersonation of ServiceAccounts is left out: the shared transport sends no
// impersonation at all.
var adminExtra = []ResourceRule{
	rr(append(slices.Clone(readVerbs), writeVerbs...), []string{""}, "secrets"),
	rr([]string{"create"}, []string{""}, "serviceaccounts/token", "pods/eviction"),
	rr(allVerbs, []string{"rbac.authorization.k8s.io"}, "roles", "rolebindings"),
}

// clusterReadRules is the read of k9w-cluster-read (the manifest's ClusterRole of
// k9w cluster admins).
var clusterReadRules = []ResourceRule{
	rr(readVerbs, []string{""}, "nodes", "namespaces", "persistentvolumes"),
	rr(readVerbs, []string{"storage.k8s.io"}, "storageclasses"),
	rr(readVerbs, []string{"apiextensions.k8s.io"}, "customresourcedefinitions"),
	rr([]string{"get", "list"}, []string{"metrics.k8s.io"}, "nodes", "pods"),
}

var fullRules = []ResourceRule{{Verbs: []string{"*"}, APIGroups: []string{"*"}, Resources: []string{"*"}}}

// RoleRules are the rules of a k9w role at a level: what a shared-identity
// client lets through for it.
func RoleRules(l Level) []ResourceRule {
	switch l {
	case LevelViewer:
		return slices.Clone(viewRules)
	case LevelEditor:
		return slices.Concat(viewRules, EditRules)
	case LevelAdmin:
		return slices.Concat(viewRules, EditRules, adminExtra)
	case LevelClusterAdmin:
		return slices.Concat(viewRules, EditRules, adminExtra, clusterReadRules)
	case LevelFull:
		return slices.Clone(fullRules)
	}
	return nil
}

// The needed sets: what a credential must be allowed for k9w to give a role in
// shared-identity mode. They are what k9w shows and changes for that role, a
// little less than the role's rules: the deprecated extensions group, the
// metrics (no metrics-server is not a lower right) and rarely used subresources
// are not asked for.
var neededView = []ResourceRule{
	rr(readVerbs, []string{""}, "pods", "pods/log", "services", "configmaps", "endpoints", "persistentvolumeclaims", "serviceaccounts", "events", "replicationcontrollers", "resourcequotas", "limitranges"),
	rr(readVerbs, []string{"apps"}, "deployments", "replicasets", "statefulsets", "daemonsets", "controllerrevisions"),
	rr(readVerbs, []string{"batch"}, "jobs", "cronjobs"),
	rr(readVerbs, []string{"autoscaling"}, "horizontalpodautoscalers"),
	rr(readVerbs, []string{"networking.k8s.io"}, "ingresses", "networkpolicies"),
	rr(readVerbs, []string{"policy"}, "poddisruptionbudgets"),
	rr(readVerbs, []string{"discovery.k8s.io"}, "endpointslices"),
}

var neededEdit = []ResourceRule{
	rr(writeVerbs, []string{""}, "pods", "configmaps", "services", "persistentvolumeclaims", "serviceaccounts"),
	rr([]string{"create"}, []string{""}, "pods/exec", "pods/portforward"),
	rr(writeVerbs, []string{"apps"}, "deployments", "replicasets", "statefulsets", "daemonsets"),
	rr([]string{"get", "patch", "update"}, []string{"apps"}, "deployments/scale", "statefulsets/scale", "replicasets/scale"),
	rr(writeVerbs, []string{"batch"}, "jobs", "cronjobs"),
	rr(writeVerbs, []string{"autoscaling"}, "horizontalpodautoscalers"),
	rr(writeVerbs, []string{"networking.k8s.io"}, "ingresses", "networkpolicies"),
	rr(writeVerbs, []string{"policy"}, "poddisruptionbudgets"),
}

var neededAdmin = []ResourceRule{
	rr(append(slices.Clone(readVerbs), writeVerbs...), []string{""}, "secrets"),
	rr(allVerbs, []string{"rbac.authorization.k8s.io"}, "roles", "rolebindings"),
}

var neededClusterRead = []ResourceRule{
	rr(readVerbs, []string{""}, "nodes", "namespaces", "persistentvolumes"),
	rr(readVerbs, []string{"storage.k8s.io"}, "storageclasses"),
	rr(readVerbs, []string{"apiextensions.k8s.io"}, "customresourcedefinitions"),
}

// NeededRules is what a credential must be allowed for k9w to give the role of
// level l (see the needed sets above).
func NeededRules(l Level) []ResourceRule {
	switch l {
	case LevelViewer:
		return slices.Clone(neededView)
	case LevelEditor:
		return slices.Concat(neededView, neededEdit)
	case LevelAdmin:
		return slices.Concat(neededView, neededEdit, neededAdmin)
	case LevelClusterAdmin:
		return slices.Concat(neededView, neededEdit, neededAdmin, neededClusterRead)
	case LevelFull:
		return slices.Clone(fullRules)
	}
	return nil
}

// Attributes is one request as RBAC sees it.
type Attributes struct {
	Verb        string
	Group       string
	Resource    string
	Subresource string
	Namespace   string
	Name        string
	// Path is set for a request that is not about a resource (NonResource).
	Path        string
	NonResource bool
}

func hasOrStar(list []string, v string) bool {
	return slices.Contains(list, v) || slices.Contains(list, "*")
}

// resourceMatches is RBAC's match of a rule's resources: "*", the resource, the
// resource with its subresource, "res/*" and "*/sub".
func resourceMatches(rule ResourceRule, res, sub string) bool {
	full := res
	if sub != "" {
		full = res + "/" + sub
	}
	for _, r := range rule.Resources {
		switch {
		case r == "*", r == full:
			return true
		case sub != "" && (r == res+"/*" || r == "*/"+sub):
			return true
		}
	}
	return false
}

// RuleAllows reports whether rule allows the resource request a, as RBAC does.
// A rule with resource names allows only those names (and never a list or a
// create, which have none).
func RuleAllows(rule ResourceRule, a Attributes) bool {
	if a.NonResource || !hasOrStar(rule.Verbs, a.Verb) || !hasOrStar(rule.APIGroups, a.Group) || !resourceMatches(rule, a.Resource, a.Subresource) {
		return false
	}
	return len(rule.ResourceNames) == 0 || a.Name != "" && slices.Contains(rule.ResourceNames, a.Name)
}

// RulesAllow reports whether one of rules allows a.
func RulesAllow(rules []ResourceRule, a Attributes) bool {
	return slices.ContainsFunc(rules, func(r ResourceRule) bool { return RuleAllows(r, a) })
}

// Missing lists what of needed the rules do not allow, as "verb group/resource"
// (at most max entries; 0: all). Only rules without resource names count: a
// role needs the whole resource, not some objects of it.
func Missing(rules []ResourceRule, needed []ResourceRule, max int) []string {
	open := slices.DeleteFunc(slices.Clone(rules), func(r ResourceRule) bool { return len(r.ResourceNames) > 0 })
	var out []string
	for _, n := range needed {
		for _, g := range n.APIGroups {
			for _, res := range n.Resources {
				base, sub, _ := strings.Cut(res, "/")
				for _, v := range n.Verbs {
					if RulesAllow(open, Attributes{Verb: v, Group: g, Resource: base, Subresource: sub}) {
						continue
					}
					out = append(out, v+" "+groupResource(g, res))
					if max > 0 && len(out) >= max {
						return out
					}
				}
			}
		}
	}
	return out
}

func groupResource(g, res string) string {
	if g == "" || g == "*" && res == "*" {
		return res
	}
	return g + "/" + res
}

// Covers reports whether the rules allow everything of needed.
func Covers(rules []ResourceRule, needed []ResourceRule) bool {
	return len(Missing(rules, needed, 1)) == 0
}

// NamespaceLevel is the highest namespace role (viewer, editor, admin) the rules
// back in a namespace, and, when it is below admin, what the next role up lacks.
func NamespaceLevel(rules []ResourceRule) (Level, []string) {
	l := LevelNone
	for _, next := range []Level{LevelViewer, LevelEditor, LevelAdmin} {
		if m := Missing(rules, NeededRules(next), 3); len(m) > 0 {
			return l, m
		}
		l = next
	}
	return l, nil
}

// WideLevel is the highest role the rules back on the whole cluster (rules
// bound cluster-wide only), and what the next role up lacks.
func WideLevel(rules []ResourceRule) (Level, []string) {
	l := LevelNone
	for _, next := range []Level{LevelViewer, LevelEditor, LevelClusterAdmin, LevelFull} {
		need := NeededRules(next)
		if next == LevelViewer || next == LevelEditor {
			// A role on all namespaces reads the namespaces too.
			need = append(need, rr([]string{"get", "list", "watch"}, []string{""}, "namespaces"))
		}
		if m := Missing(rules, need, 3); len(m) > 0 {
			return l, m
		}
		l = next
	}
	return l, nil
}
