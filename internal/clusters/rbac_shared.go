package clusters

import (
	"slices"
	"strconv"
	"strings"
	"time"
)

// sharedManifest is the RBAC manifest of a shared-identity cluster. Nothing is
// impersonated there, so the bindings of k9w groups would be pointless and are
// not offered: it explains the mode, what the kubeconfig can back now, and what
// it would need for the rows above that (bindings of the kubeconfig's own
// identity, which the admin may apply or not), or how to go back to
// impersonation.
func sharedManifest(id string, st *sharedState, table []AccessEntry) string {
	c := st.ceiling
	var b strings.Builder
	w := func(s string) { b.WriteString(s) }
	who := "the kubeconfig's identity"
	if c != nil && c.Identity != "" {
		who = strconv.Quote(c.Identity)
	}
	w("# RBAC for k9w on this cluster (k9w cluster: " + id + "): SHARED-IDENTITY mode.\n#\n")
	w("# The kubeconfig k9w holds for this cluster may not impersonate, so every k9w user\n")
	w("# calls the cluster as " + who + " and k9w alone enforces each user's role\n")
	w("# (viewer, editor, admin, k9w cluster admin; namespaces) from the access table.\n")
	w("# The cluster's Kubernetes audit log shows only " + who + ";\n")
	w("# per-user attribution is k9w's audit log. Bindings of k9w groups would be pointless\n")
	w("# here (nothing is impersonated), so this manifest has none.\n#\n")
	switch {
	case c == nil || !c.Known:
		w("# The kubeconfig's rights could not be read")
		if c != nil && c.Error != "" {
			w(": " + oneLine(c.Error))
		}
		w(".\n# Until they are, nobody has access to this cluster.\n")
	default:
		w("# What the kubeconfig can back now")
		if c.CheckedAt != nil {
			w(" (read " + c.CheckedAt.UTC().Format(time.RFC3339) + ")")
		}
		w(":\n#   on all namespaces: " + c.Wide)
		if c.WideReason != "" {
			w(" (the next role up lacks " + c.WideReason + ")")
		}
		w("\n")
		for _, n := range c.Namespaces {
			w("#   " + n.Name + ": up to " + n.Max)
			if n.Reason != "" {
				w(" (the next role up lacks " + n.Reason + ")")
			}
			w("\n")
		}
		if !c.Listed {
			w("#   (the kubeconfig may not list namespaces: only its context's namespace is used)\n")
		}
		if c.Hidden > 0 {
			w("#   " + strconv.Itoa(c.Hidden) + " namespace(s) it cannot read are hidden from every k9w user.\n")
		}
	}
	var over []AccessEntry
	for _, e := range Effective(table) {
		if why := rowExcess(e, c); why != "" && c != nil && c.Known {
			over = append(over, e)
			if len(over) == 1 {
				w("#\n# Rows of the access table above that (kept, and capped to what the kubeconfig can back):\n")
			}
			w("#   " + e.Subject + " " + e.Name + ": " + roleText(e) + ": " + oneLine(why) + "\n")
		}
	}
	w(`#
# To give more than that, either
#   1. (recommended) let the credential impersonate: apply the impersonation manifest of
#      k9w (Admin console > Clusters > Add cluster > RBAC YAML, or
#      GET /api/admin/clusters/rbac.yaml) to this cluster, with the kubeconfig's identity
#      as the subject of k9w-impersonator. k9w switches to impersonation mode at its next
#      check (within 5 minutes, or at once with a test of the cluster), the cluster's own
#      RBAC checks every user again and its audit log names them. Then apply the
#      cluster's manifest (y) again: it holds the bindings of the k9w groups.
#   2. or give the kubeconfig's identity the rights those rows need`)
	subject := subjectYAML(c)
	if len(over) == 0 {
		w(".\n#      No row needs more now.\n")
		return b.String()
	}
	w(" (below). Mind that\n#      whoever holds the kubeconfig gets them too, and k9w still enforces each row.\n")
	if subject == "" {
		w("#      The kubeconfig's user name could not be read: replace KUBECONFIG-USER below.\n")
		subject = "  - apiGroup: rbac.authorization.k8s.io\n    kind: User\n    name: KUBECONFIG-USER\n"
	}
	seen := map[string]bool{}
	bind := func(kind, ns, role string) {
		name := "k9w-shared-" + role
		key := kind + "/" + ns + "/" + role
		if seen[key] {
			return
		}
		seen[key] = true
		w("---\napiVersion: rbac.authorization.k8s.io/v1\nkind: " + kind + "\nmetadata:\n  name: " + name + "\n")
		if ns != "" {
			w("  namespace: " + ns + "\n")
		}
		roleKind := "ClusterRole"
		w("  labels:\n    " + managedLabel + "\nroleRef:\n  apiGroup: rbac.authorization.k8s.io\n  kind: " + roleKind + "\n  name: " + role + "\nsubjects:\n" + subject)
	}
	needEdit, needRead := false, false
	for _, e := range over {
		needEdit = needEdit || e.Role == RoleEditor
		needRead = needRead || e.Role == RoleClusterAdmin
	}
	if needEdit {
		w(editRoleYAML)
	}
	if needRead {
		w(clusterReadYAML)
	}
	for _, e := range over {
		wide := len(e.Namespaces) == 0 || e.Role == RoleClusterAdmin
		roles := map[string][]string{RoleViewer: {"view"}, RoleEditor: {"view", EditRoleName}, RoleAdmin: {"admin"}}[e.Role]
		switch {
		case e.Role == RoleClusterAdmin:
			bind("ClusterRoleBinding", "", "admin")
			bind("ClusterRoleBinding", "", "k9w-cluster-read")
		case wide && e.Role == RoleAdmin:
			bind("ClusterRoleBinding", "", "cluster-admin")
		case wide:
			for _, r := range roles {
				bind("ClusterRoleBinding", "", r)
			}
		default:
			for _, ns := range e.Namespaces {
				if c.nsLevel(ns) >= roleLevel(e.Role, false) {
					continue
				}
				for _, r := range roles {
					bind("RoleBinding", ns, r)
				}
			}
		}
	}
	return b.String()
}

func roleText(e AccessEntry) string {
	if e.Role == RoleClusterAdmin {
		return "k9w cluster admin"
	}
	return e.Role + " in " + nsList(e.Namespaces)
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

// subjectYAML is the subject of the kubeconfig's identity, "" when not known.
func subjectYAML(c *Ceiling) string {
	if c == nil || c.Identity == "" {
		return ""
	}
	if parts := strings.Split(c.Identity, ":"); len(parts) == 4 && parts[0] == "system" && parts[1] == "serviceaccount" {
		return "  - kind: ServiceAccount\n    name: " + strconv.Quote(parts[3]) + "\n    namespace: " + strconv.Quote(parts[2]) + "\n"
	}
	return "  - apiGroup: rbac.authorization.k8s.io\n    kind: User\n    name: " + strconv.Quote(c.Identity) + "\n"
}

var editRoleYAML = func() string {
	var b strings.Builder
	b.WriteString("---\n# k9w-edit: the built-in \"edit\" role without Secrets, serviceaccounts/token and impersonation.\napiVersion: rbac.authorization.k8s.io/v1\nkind: ClusterRole\nmetadata:\n  name: " + EditRoleName + "\n  labels:\n    " + managedLabel + "\nrules:\n")
	for _, r := range EditRole().Rules {
		groups := slices.Clone(r.APIGroups)
		for i, g := range groups {
			if g == "" {
				groups[i] = `""`
			}
		}
		b.WriteString("  - apiGroups: [" + strings.Join(groups, ", ") + "]\n    resources: [" + strings.Join(r.Resources, ", ") + "]\n    verbs: [" + strings.Join(r.Verbs, ", ") + "]\n")
	}
	return b.String()
}()

const clusterReadYAML = `---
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
`
