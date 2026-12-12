package clusters

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"strconv"
	"strings"

	rbacv1 "k8s.io/api/rbac/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/roles"
)

// RBACManifest is the YAML an admin applies to a cluster that k9w is going to
// serve: what the credential k9w holds for it needs (impersonation, a read-only
// look at nodes and metrics for the monitor) and the bindings that the access
// table of the cluster needs (bindingsYAML). user is the one user k9w
// impersonates (kube.InstallUser); groups is k9w's impersonation allowlist: the
// only groups the credential may impersonate. cluster, when not empty, names
// the cluster in the header.
func RBACManifest(user string, groups []string, cluster string, table []AccessEntry) string {
	groups = slices.Clone(groups)
	slices.Sort(groups)
	groups = slices.Compact(groups)
	var b strings.Builder
	w := func(s string) { b.WriteString(s) }

	w(`# RBAC for k9w on this cluster.`)
	if cluster != "" {
		w(" (k9w cluster: " + cluster + ")")
	}
	w(`
#
# What it does
#   1. Creates the ServiceAccount k9w-remote in the namespace k9w-system. This is a
#      PLACEHOLDER: use another subject (a user, a group, another ServiceAccount) by
#      editing "subjects" of the ClusterRoleBinding k9w-impersonator below.
#   2. Lets that subject impersonate one user, the user of this k9w install (every
#      k9w account is sent as that user, with the account's name in the extra
#      k9w.io/user, which the API server's audit log shows), and of the groups only
#      the ones k9w may use (resourceNames). No other user, no ServiceAccount, no
#      uid: whoever holds this credential cannot act as system:kube-controller-manager
#      or any other built-in user. It may read nodes and metrics.k8s.io nodes: k9w's
#      monitor uses that, read-only, without impersonating anyone.
#   3. Binds the groups that the access table of the cluster uses to roles: the
#      cluster's own RBAC decides what each person may do, k9w adds nothing on top.
#      Each change of the table changes this manifest: apply it again. Do not bind
#      anything to the user above: k9w sends it for every account.
#
# Apply it as a cluster admin:
#   kubectl apply -f rbac.yaml
#
# Give k9w a credential of the ServiceAccount and paste it into k9w
# (Admin console > Clusters > Add cluster: the API server URL, its CA, the token):
#   - a short-lived token (renew it before it ends; k9w reports the cluster as down after):
#       kubectl -n k9w-system create token k9w-remote --duration=8760h
#     (the API server may cap the duration)
#   - or a long-lived token that lives as long as the Secret below does:
#       kubectl apply -f - <<'EOF'
#       apiVersion: v1
#       kind: Secret
#       metadata:
#         name: k9w-remote-token
#         namespace: k9w-system
#         annotations:
#           kubernetes.io/service-account.name: k9w-remote
#       type: kubernetes.io/service-account-token
#       EOF
#       kubectl -n k9w-system get secret k9w-remote-token -o jsonpath='{.data.token}' | base64 -d
#   - the CA certificate of the API server:
#       kubectl -n k9w-system get secret k9w-remote-token -o jsonpath='{.data.ca\.crt}' | base64 -d
---
apiVersion: v1
kind: Namespace
metadata:
  name: k9w-system
---
apiVersion: v1
kind: ServiceAccount
metadata:
  name: k9w-remote
  namespace: k9w-system
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: k9w-impersonator
rules:
  - apiGroups: [""]
    resources: [users]
    verbs: [impersonate]
    resourceNames: [` + strconv.Quote(user) + `]
  # The k9w username, for the audit log. Any value: RBAC grants nothing to extras.
  - apiGroups: [authentication.k8s.io]
    resources: [userextras/` + kube.UserExtraKey + `]
    verbs: [impersonate]
  - apiGroups: [""]
    resources: [groups]
    verbs: [impersonate]
`)
	if len(groups) == 0 {
		w("    resourceNames: []\n")
	} else {
		w("    resourceNames:\n")
		for _, g := range groups {
			w("      - " + strconv.Quote(g) + "\n")
		}
	}
	w(`  # The monitor (read-only, not impersonating): node count and readiness, CPU and memory.
  - apiGroups: [""]
    resources: [nodes]
    verbs: [get, list]
  - apiGroups: [metrics.k8s.io]
    resources: [nodes]
    verbs: [get, list]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: k9w-impersonator
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: k9w-impersonator
subjects:
  # The placeholder: change it to the subject whose credential you give k9w.
  - kind: ServiceAccount
    name: k9w-remote
    namespace: k9w-system
`)
	w(bindingsYAML(table))
	var custom []string
	for _, e := range table {
		if e.Role == RoleCustom {
			custom = append(custom, strconv.Quote(e.Name))
		}
	}
	if len(custom) > 0 {
		w("# These groups are impersonated as they are (the custom role of the access table); bind each to a role\n# (ClusterRoleBinding or RoleBinding) of your choice: " + strings.Join(custom, ", ") + "\n")
	}
	return b.String()
}

// EditRoleName is the ClusterRole of editors: the built-in "edit" without
// Secrets, serviceaccounts/token and impersonation. The manifest defines it and
// the groups API binds it for the role "edit" (EditRole).
const EditRoleName = "k9w-edit"

// EditRole is the ClusterRole k9w-edit of the manifest, as an object.
func EditRole() *rbacv1.ClusterRole {
	w := []string{"create", "delete", "deletecollection", "patch", "update"}
	rule := func(groups []string, res ...string) rbacv1.PolicyRule {
		return rbacv1.PolicyRule{APIGroups: groups, Resources: res, Verbs: w}
	}
	return &rbacv1.ClusterRole{
		ObjectMeta: metav1.ObjectMeta{Name: EditRoleName, Labels: map[string]string{"app.kubernetes.io/managed-by": "k9w-access"}},
		Rules: []rbacv1.PolicyRule{
			// The built-in edit reads these with Secrets in one rule; without it the
			// shell is refused: its WebSocket upgrade is a GET on pods/exec.
			{APIGroups: []string{""}, Resources: []string{"pods/attach", "pods/exec", "pods/portforward", "pods/proxy"}, Verbs: []string{"get"}},
			rule([]string{""}, "pods", "pods/attach", "pods/exec", "pods/portforward", "pods/proxy"),
			{APIGroups: []string{""}, Resources: []string{"pods/ephemeralcontainers"}, Verbs: []string{"get", "patch", "update"}},
			rule([]string{""}, "configmaps", "endpoints", "persistentvolumeclaims", "persistentvolumeclaims/status", "replicationcontrollers", "replicationcontrollers/scale", "serviceaccounts", "services", "services/proxy"),
			rule([]string{"apps"}, "daemonsets", "deployments", "deployments/rollback", "deployments/scale", "replicasets", "replicasets/scale", "statefulsets", "statefulsets/scale"),
			rule([]string{"autoscaling"}, "horizontalpodautoscalers"),
			rule([]string{"batch"}, "cronjobs", "jobs"),
			rule([]string{"extensions", "networking.k8s.io"}, "ingresses", "networkpolicies"),
			rule([]string{"policy"}, "poddisruptionbudgets"),
			rule([]string{"coordination.k8s.io"}, "leases"),
		},
	}
}

// managedLabel marks what the manifest creates, so that bindings of access that
// was removed can be found and deleted.
const managedLabel = "app.kubernetes.io/managed-by: k9w-access"

// bindingsYAML is the part of the manifest that follows from the access table:
// the cluster-wide bindings of the k9w groups that the table uses, the role
// k9w-edit, and one RoleBinding per namespace and role. The k9w:admin row is
// the one of Effective: a table without one binds k9w:admin to cluster-admin.
func bindingsYAML(table []AccessEntry) string {
	var b strings.Builder
	w := func(s string) { b.WriteString(s) }
	wide := map[string]bool{}
	perNS := map[string]map[string]bool{}
	for _, e := range Effective(table) {
		if e.Role == RoleCustom || e.None || !validRole(e.Role) {
			continue
		}
		if len(e.Namespaces) == 0 {
			wide[e.Role] = true
			continue
		}
		for _, ns := range e.Namespaces {
			if perNS[ns] == nil {
				perNS[ns] = map[string]bool{}
			}
			perNS[ns][e.Role] = true
		}
	}
	anyEditor := wide[RoleEditor]
	nss := make([]string, 0, len(perNS))
	for ns, roles := range perNS {
		nss = append(nss, ns)
		anyEditor = anyEditor || roles[RoleEditor]
	}
	slices.Sort(nss)
	binding := func(kind, name, ns, role, roleKind, group string) {
		w("---\napiVersion: rbac.authorization.k8s.io/v1\nkind: " + kind + "\nmetadata:\n  name: " + name + "\n")
		if ns != "" {
			w("  namespace: " + ns + "\n")
		}
		w("  labels:\n    " + managedLabel + "\nroleRef:\n  apiGroup: rbac.authorization.k8s.io\n  kind: " + roleKind + "\n  name: " + role + "\nsubjects:\n  - apiGroup: rbac.authorization.k8s.io\n    kind: Group\n    name: " + strconv.Quote(group) + "\n")
	}
	w(`---
# Bindings of the access table of this cluster (Admin console > Clusters > access).
# Each is labelled "` + managedLabel + `". Apply does not delete a binding that
# the table no longer needs; list them with
#   kubectl get clusterrolebindings,rolebindings -A -l ` + managedLabel + `
# and delete the ones you no longer want.
`)
	if wide[RoleAdmin] {
		w("---\n# Admins on all namespaces (the k9w:super-admin row, unless the table lowers it, and every\n# other admin entry without namespaces): cluster-admin, kube-system included.\n")
		binding("ClusterRoleBinding", "k9w-admin", "", "cluster-admin", "ClusterRole", roleGroup(RoleAdmin))
	}
	if wide[RoleClusterAdmin] {
		w(`---
# k9w cluster admins (the cluster-admin row of the access table; NOT the Kubernetes
# ClusterRole cluster-admin): the ClusterRole admin, and a read of nodes, namespaces,
# volumes, storage classes and CRDs. RBAC cannot leave namespaces out of a binding:
# k9w itself keeps these accounts out of kube-system and the protected namespaces
# and refuses their RBAC, admission and other cluster-scoped writes.
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: k9w-cluster-read
  labels:
    ` + managedLabel + `
rules:
  - apiGroups: [""]
    resources: [nodes, namespaces, persistentvolumes]
    verbs: [get, list, watch]
  - apiGroups: [storage.k8s.io]
    resources: [storageclasses]
    verbs: [get, list, watch]
  - apiGroups: [apiextensions.k8s.io]
    resources: [customresourcedefinitions]
    verbs: [get, list, watch]
  - apiGroups: [metrics.k8s.io]
    resources: [nodes, pods]
    verbs: [get, list]
`)
		binding("ClusterRoleBinding", "k9w-cluster-admin", "", "admin", "ClusterRole", roles.ClusterAdmin)
		binding("ClusterRoleBinding", "k9w-cluster-admin-read", "", "k9w-cluster-read", "ClusterRole", roles.ClusterAdmin)
	}
	if wide[RoleViewer] {
		w("---\n# Viewers on all namespaces: the built-in \"view\" role (read most things, no Secrets).\n")
		binding("ClusterRoleBinding", "k9w-viewer", "", "view", "ClusterRole", "k9w:viewer")
	}
	if anyEditor {
		w(`---
# k9w-edit: the built-in "edit" role without Secrets, serviceaccounts/token and
# impersonation. This removes the direct read of Secrets, not every way to them:
# an editor who may create pods and use pods/exec in a namespace can still read
# that namespace's Secrets through a pod that mounts them. k9w itself refuses
# non-admins in its own namespace.
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: k9w-edit
  labels:
    ` + managedLabel + `
rules:
  # The built-in edit reads these together with Secrets; a shell's WebSocket upgrade is a GET.
  - apiGroups: [""]
    resources: [pods/attach, pods/exec, pods/portforward, pods/proxy]
    verbs: [get]
  - apiGroups: [""]
    resources: [pods, pods/attach, pods/exec, pods/portforward, pods/proxy]
    verbs: [create, delete, deletecollection, patch, update]
  - apiGroups: [""]
    resources: [pods/ephemeralcontainers]
    verbs: [get, patch, update]
  - apiGroups: [""]
    resources: [configmaps, endpoints, persistentvolumeclaims, persistentvolumeclaims/status, replicationcontrollers, replicationcontrollers/scale, serviceaccounts, services, services/proxy]
    verbs: [create, delete, deletecollection, patch, update]
  - apiGroups: [apps]
    resources: [daemonsets, deployments, deployments/rollback, deployments/scale, replicasets, replicasets/scale, statefulsets, statefulsets/scale]
    verbs: [create, delete, deletecollection, patch, update]
  - apiGroups: [autoscaling]
    resources: [horizontalpodautoscalers]
    verbs: [create, delete, deletecollection, patch, update]
  - apiGroups: [batch]
    resources: [cronjobs, jobs]
    verbs: [create, delete, deletecollection, patch, update]
  - apiGroups: [extensions, networking.k8s.io]
    resources: [ingresses, networkpolicies]
    verbs: [create, delete, deletecollection, patch, update]
  - apiGroups: [policy]
    resources: [poddisruptionbudgets]
    verbs: [create, delete, deletecollection, patch, update]
  - apiGroups: [coordination.k8s.io]
    resources: [leases]
    verbs: [create, delete, deletecollection, patch, update]
`)
	}
	if wide[RoleEditor] {
		w("---\n# Editors on all namespaces: read everywhere, change things everywhere (k9w-edit).\n")
		binding("ClusterRoleBinding", "k9w-editor-view", "", "view", "ClusterRole", "k9w:editor")
		binding("ClusterRoleBinding", "k9w-editor-edit", "", "k9w-edit", "ClusterRole", "k9w:editor")
	}
	for _, ns := range nss {
		roles := perNS[ns]
		w("---\n# Namespace " + ns + ".\n")
		if roles[RoleViewer] {
			binding("RoleBinding", "k9w-ns-viewer", ns, "view", "ClusterRole", kube.NSGroup(ns, RoleViewer))
		}
		if roles[RoleEditor] {
			binding("RoleBinding", "k9w-ns-editor-view", ns, "view", "ClusterRole", kube.NSGroup(ns, RoleEditor))
			binding("RoleBinding", "k9w-ns-editor-edit", ns, "k9w-edit", "ClusterRole", kube.NSGroup(ns, RoleEditor))
		}
		if roles[RoleAdmin] {
			binding("RoleBinding", "k9w-ns-admin", ns, "admin", "ClusterRole", kube.NSGroup(ns, RoleAdmin))
		}
	}
	return b.String()
}

// accessGroups are the groups the credential of k9w must be allowed to
// impersonate: the allowlist and the groups of the table.
func accessGroups(allowlist []string, table []AccessEntry) []string {
	return append(slices.Clone(allowlist), tableGroups(table)...)
}

// ManifestHash identifies a manifest.
func ManifestHash(y string) string {
	sum := sha256.Sum256([]byte(y))
	return hex.EncodeToString(sum[:8])
}

// MetricsProxyRBACYAML returns a Role and RoleBinding in ns allowing k9w's
// remote credential (or whichever placeholder subject the admin substitutes) to
// read services/proxy for the cluster's in-cluster Prometheus / VictoriaMetrics
// service.
func MetricsProxyRBACYAML(ns, svc, serviceSeg string) string {
	names := []string{svc}
	if serviceSeg != "" && serviceSeg != svc {
		names = append(names, serviceSeg)
	}
	var resLines strings.Builder
	for _, n := range names {
		resLines.WriteString("      - " + strconv.Quote(n) + "\n")
	}
	return `---
# Metrics service proxy for k9w on this cluster (read-only access to ` + svc + ` in ` + ns + `).
apiVersion: rbac.authorization.k8s.io/v1
kind: Role
metadata:
  name: k9w-metrics-proxy
  namespace: ` + strconv.Quote(ns) + `
rules:
  - apiGroups: [""]
    resources: [services/proxy]
    resourceNames:
` + resLines.String() + `    verbs: [get]
---
apiVersion: rbac.authorization.k8s.io/v1
kind: RoleBinding
metadata:
  name: k9w-metrics-proxy
  namespace: ` + strconv.Quote(ns) + `
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: Role
  name: k9w-metrics-proxy
subjects:
  # Same subject as ClusterRoleBinding k9w-impersonator above.
  - kind: ServiceAccount
    name: k9w-remote
    namespace: k9w-system
`
}

// manifest is the manifest of cluster id (the primary one: DefaultID) for table.
func (r *Registry) manifest(id string, table []AccessEntry) string {
	return RBACManifest(r.InstallUser(), accessGroups(r.groupSource().Allowed(), table), id, table)
}

// RBACManifest returns the manifest for this registry's group allowlist and
// the access table of cluster id. id, when not empty, must be a cluster
// (ErrUnknown otherwise) and is named in the header; "" is the manifest of a
// cluster that is not added yet (an empty table: administrators only).
func (r *Registry) RBACManifest(id string) (string, error) {
	if id == "" {
		return r.manifest("", nil), nil
	}
	e := r.lookup(id)
	if e == nil {
		return "", ErrUnknown
	}
	if st := r.sharedOf(e); st.shared() {
		return sharedManifest(id, st, r.accessOf(e).entries), nil
	}
	return r.manifest(id, r.accessOf(e).entries), nil
}

// StaleManifestNote is added to a refusal of the API server on a cluster whose
// RBAC manifest is out of date (D6 of the authorization test).
const StaleManifestNote = "k9w: this cluster's RBAC manifest is out of date (its access table changed since the manifest was applied), so Kubernetes may not grant this role yet; a k9w administrator must apply it (Admin > Clusters, y)"

// staleNote is StaleManifestNote when k9w knows that the manifest of cluster id
// is out of date (an impersonation cluster whose table changed since it was
// applied), "" otherwise. It is asked only when the API server refused a request.
func (r *Registry) staleNote(id string) string {
	e := r.lookup(id)
	if e == nil || e.home.Load() || (!e.primary && e.shared.Load() == nil) {
		return ""
	}
	if _, stale := r.rbacState(e, r.accessOf(e)); stale {
		return StaleManifestNote
	}
	return ""
}
