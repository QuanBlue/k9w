package clusters

import (
	"github.com/QuanBlue/k9w/internal/kube"
	"slices"
	"strconv"
	"strings"
)

// RBACManifest is the YAML an admin applies to a cluster that k9w is going to
// serve: what the credential k9w holds for it needs (impersonation, a read-only
// look at nodes and metrics for the monitor) and the default bindings of the
// k9w groups, the least-privilege ones of the Helm chart. groups is k9w's
// impersonation allowlist: the only groups the credential may impersonate.
// cluster, when not empty, names the cluster in the header.
func RBACManifest(groups []string, cluster string) string {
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
#   2. Lets that subject impersonate users and, of the groups, only the ones k9w may
#      use (resourceNames). Kubernetes cannot limit impersonated user names by
#      prefix; k9w itself prefixes every name with "k9w:". The same subject may read
#      nodes and metrics.k8s.io nodes: k9w's monitor uses that, read-only, without
#      impersonating anyone.
#   3. Binds the k9w groups to roles: the cluster's own RBAC decides what each
#      person may do, k9w adds nothing on top.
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
	has := func(g string) bool { return slices.Contains(groups, g) }
	if has("k9w:viewer") || has("k9w:editor") {
		w(`---
# The built-in "view" role: read most things, no Secrets.
`)
	}
	if has("k9w:viewer") {
		w(`apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: k9w-viewer
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: view
subjects:
  - apiGroup: rbac.authorization.k8s.io
    kind: Group
    name: "k9w:viewer"
`)
	}
	if has("k9w:editor") {
		if has("k9w:viewer") {
			w("---\n")
		}
		w(`# Editors read everywhere (no Secrets) ...
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: k9w-editor-view
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: view
subjects:
  - apiGroup: rbac.authorization.k8s.io
    kind: Group
    name: "k9w:editor"
---
# ... and change things only where you bind k9w-edit: the built-in "edit" role without
# Secrets, serviceaccounts/token and impersonation. This removes the direct read of
# Secrets, not every way to them: an editor who may create pods and use pods/exec in a
# namespace can still read that namespace's Secrets through a pod that mounts them.
# Bind k9w-edit only in namespaces where that is acceptable.
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRole
metadata:
  name: k9w-edit
rules:
  - apiGroups: [""]
    resources: [pods, pods/attach, pods/exec, pods/portforward, pods/proxy]
    verbs: [create, delete, deletecollection, patch, update]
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
# Example: let the editors change things in the namespace "apps". One RoleBinding per
# namespace; do not bind it in k9w's own namespace.
#
# ---
# apiVersion: rbac.authorization.k8s.io/v1
# kind: RoleBinding
# metadata:
#   name: k9w-editor
#   namespace: apps
# roleRef:
#   apiGroup: rbac.authorization.k8s.io
#   kind: ClusterRole
#   name: k9w-edit
# subjects:
#   - apiGroup: rbac.authorization.k8s.io
#     kind: Group
#     name: "k9w:editor"
`)
	}
	if has("k9w:admin") {
		w(`---
# Administrators: everything. Remove this binding to keep k9w from administering this cluster.
apiVersion: rbac.authorization.k8s.io/v1
kind: ClusterRoleBinding
metadata:
  name: k9w-admin
roleRef:
  apiGroup: rbac.authorization.k8s.io
  kind: ClusterRole
  name: cluster-admin
subjects:
  - apiGroup: rbac.authorization.k8s.io
    kind: Group
    name: "k9w:admin"
`)
	}
	var custom []string
	for _, g := range groups {
		if !slices.Contains(kube.DefaultGroups, g) {
			custom = append(custom, strconv.Quote(g))
		}
	}
	if len(custom) > 0 {
		w("# These k9w groups may be impersonated but have no binding here; bind each to a role\n# (ClusterRoleBinding or RoleBinding) of your choice: " + strings.Join(custom, ", ") + "\n")
	}
	return b.String()
}

// RBACManifest returns the manifest for this registry's group allowlist. id,
// when not empty, must be a stored cluster (ErrUnknown otherwise) and is named
// in the header.
func (r *Registry) RBACManifest(id string) (string, error) {
	if id != "" {
		e := r.lookup(id)
		if e == nil || e.primary {
			return "", ErrUnknown
		}
	}
	return RBACManifest(r.groupSource().Allowed(), id), nil
}
