package ai

// What a workload's ServiceAccount may do. Changing the code of pods (image,
// command, args, environment, volumes) that run as a ServiceAccount with RBAC
// rights hands those rights to the new code: with a prompt-injected model and
// one click, "wget ... | sh" would run as cluster-admin. So an apply that
// changes what the pods run is refused when the pods run as a ServiceAccount
// that has any RoleBinding or ClusterRoleBinding, and, for a ServiceAccount
// other than "default", also when the bindings cannot be read (the person may
// not list them): "unknown" counts as "powerful". The "default" ServiceAccount
// is only refused when a binding is seen, since most people cannot list
// ClusterRoleBindings and a binding to it is the exception.

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/QuanBlue/k9w/internal/kube"
)

const (
	reasonSARights  = "its pods run as a ServiceAccount that has RBAC rights"
	reasonSAUnknown = "what its ServiceAccount may do could not be checked"
)

// benignGroupRoles are the ClusterRoles that clusters bind to every
// ServiceAccount (the group system:serviceaccounts) or to everyone; such a
// binding gives no rights worth taking over.
var benignGroupRoles = map[string]bool{
	"system:service-account-issuer-discovery": true,
	"system:discovery":                        true,
	"system:basic-user":                       true,
	"system:public-info-viewer":               true,
}

// maxBindingPages bounds the reads of one binding list.
const maxBindingPages = 5

// podCodeFields are the container fields that decide what runs and with which
// data; a change of any other field (resources, probes' timing) is not one.
var podCodeFields = []string{"image", "command", "args", "env", "envFrom", "volumeMounts", "volumeDevices", "workingDir", "lifecycle", "livenessProbe", "readinessProbe", "startupProbe"}

// codeChange reports whether proposed runs other code or data than live: a
// container field of podCodeFields, a new container, or the volumes differ.
func codeChange(live, proposed map[string]any) bool {
	lp, pp := podSpecOf(live), podSpecOf(proposed)
	if lp == nil || pp == nil {
		return false
	}
	if differs(lp["volumes"], pp["volumes"]) {
		return true
	}
	for _, list := range []string{"containers", "initContainers", "ephemeralContainers"} {
		old := map[string]map[string]any{}
		ol, _ := lp[list].([]any)
		for _, e := range ol {
			if c, _ := e.(map[string]any); c != nil {
				n, _ := c["name"].(string)
				old[n] = c
			}
		}
		pl, _ := pp[list].([]any)
		for _, e := range pl {
			c, _ := e.(map[string]any)
			if c == nil {
				continue
			}
			n, _ := c["name"].(string)
			o, had := old[n]
			if !had {
				return true
			}
			for _, f := range podCodeFields {
				if differs(o[f], c[f]) {
					return true
				}
			}
		}
	}
	return false
}

// serviceAccountOf is the ServiceAccount the pods of a pod spec run as, and
// whether its token is mounted.
func serviceAccountOf(ps map[string]any) (sa string, mounted bool) {
	sa, _ = ps["serviceAccountName"].(string)
	if sa == "" {
		sa, _ = ps["serviceAccount"].(string)
	}
	if sa == "" {
		sa = "default"
	}
	b, set := ps["automountServiceAccountToken"].(bool)
	return sa, !set || b
}

// policySARights refuses an apply that changes the code of a workload whose
// ServiceAccount has RBAC rights (or, for one other than "default", whose
// rights cannot be read). ns is the workload's namespace.
func policySARights(ctx context.Context, r Reader, ns string, live, proposed map[string]any) string {
	if live == nil || !codeChange(live, proposed) {
		return ""
	}
	lp, pp := podSpecOf(live), podSpecOf(proposed)
	sa, liveMounted := serviceAccountOf(lp)
	_, propMounted := serviceAccountOf(pp)
	if !liveMounted && !propMounted {
		return "" // no token in the pods, before or after
	}
	name := clipRunes(keepNameChars(sa), 63)
	bound, err := saBinding(ctx, r, ns, sa)
	switch {
	case bound != "":
		return "the change alters what a workload runs, and " + reasonSARights + " (" + name + ", bound by " + bound + "); the new code would get those rights"
	case err != nil && sa != "default":
		return "the change alters what a workload runs, and " + reasonSAUnknown + " (" + name + "): you cannot read its RoleBindings and ClusterRoleBindings"
	}
	return ""
}

// saBinding returns the first binding that gives ServiceAccount ns/sa rights,
// as "Kind/name", or "" when there is none. An error means the bindings could
// not all be read.
func saBinding(ctx context.Context, r Reader, ns, sa string) (string, error) {
	for _, b := range []struct {
		gvr  kube.GVR
		ns   string
		kind string
	}{
		{kube.GVR{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "rolebindings"}, ns, "RoleBinding"},
		{kube.GVR{Group: "rbac.authorization.k8s.io", Version: "v1", Resource: "clusterrolebindings"}, "", "ClusterRoleBinding"},
	} {
		cont := ""
		for page := 0; ; page++ {
			if page == maxBindingPages {
				return "", errTooManyBindings
			}
			t, err := r.ListTable(ctx, b.gvr, b.ns, kube.Selectors{}, cont)
			if err != nil {
				return "", err
			}
			if t == nil {
				return "", errTooManyBindings
			}
			col := map[string]int{}
			for i, c := range t.Columns {
				col[strings.ToLower(c.Name)] = i
			}
			if _, ok := col["serviceaccounts"]; !ok {
				return "", errNoBindingColumns
			}
			for _, row := range t.Rows {
				if bindsSA(row, col, ns, sa, b.kind == "RoleBinding") {
					return b.kind + "/" + clipRunes(keepNameChars(row.Meta().Name), 63), nil
				}
			}
			cont = t.Metadata.Continue
			if cont == "" {
				break
			}
		}
	}
	return "", nil
}

type bindingErr string

func (e bindingErr) Error() string { return string(e) }

const (
	errTooManyBindings  = bindingErr("ai: too many bindings to check")
	errNoBindingColumns = bindingErr("ai: the binding table has no subject columns")
)

// cellStr is a Table cell as a string ("" for anything else).
func cellStr(row kube.Row, i int) string {
	if i < 0 || i >= len(row.Cells) {
		return ""
	}
	var s string
	if json.Unmarshal(row.Cells[i], &s) != nil {
		return ""
	}
	return s
}

// bindsSA reports whether a binding row names ns/sa: as a ServiceAccount
// subject, as its user name, or through the ServiceAccount groups with a role
// that is not one every account has.
func bindsSA(row kube.Row, col map[string]int, ns, sa string, namespaced bool) bool {
	idx := func(name string) int {
		if i, ok := col[name]; ok {
			return i
		}
		return -1
	}
	for _, s := range splitSubjects(cellStr(row, idx("serviceaccounts"))) {
		sns, sname, _ := strings.Cut(s, "/")
		if sname == sa && (sns == ns || (sns == "" && namespaced)) {
			return true
		}
	}
	for _, u := range splitSubjects(cellStr(row, idx("users"))) {
		if u == "system:serviceaccount:"+ns+":"+sa {
			return true
		}
	}
	role := cellStr(row, idx("role"))
	if _, rname, ok := strings.Cut(role, "/"); ok {
		role = rname
	}
	if benignGroupRoles[role] {
		return false
	}
	for _, g := range splitSubjects(cellStr(row, idx("groups"))) {
		if g == "system:serviceaccounts" || g == "system:serviceaccounts:"+ns || g == "system:authenticated" {
			return true
		}
	}
	return false
}

func splitSubjects(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}
