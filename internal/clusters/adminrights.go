package clusters

import (
	"context"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/kube"
)

// systemNamespace is the namespace in which an editor or admin role is as good
// as cluster admin: its service accounts run the cluster.
const systemNamespace = "kube-system"

// AdminRights reads the access tables once and answers whether an account (its
// name and its own groups; name "" asks about the groups alone) has, on any
// cluster, rights that amount to cluster admin: the admin or editor role on all
// namespaces (a new pod anywhere can take any service account), either role in
// kube-system, or a custom row, whose RBAC bindings k9w does not know. When the
// tables cannot be read, every account counts. It decides who may change the
// account (auth.SetClusterRights), not what the account may do.
func (r *Registry) AdminRights(ctx context.Context) func(username string, member []string) bool {
	r.wmu.Lock()
	err := r.freshLocked(ctx)
	r.wmu.Unlock()
	if err != nil || r.Unread() {
		r.opt.Logger.Warn("clusters: cannot read the access tables; treating every account as a cluster administrator", "err", err)
		return func(string, []string) bool { return true }
	}
	r.mu.RLock()
	entries := []*entry{r.primary}
	for _, e := range r.entries {
		entries = append(entries, e)
	}
	r.mu.RUnlock()
	tables := make([][]AccessEntry, len(entries))
	for i, e := range entries {
		tables[i] = r.accessOf(e).entries
	}
	allowed := r.groupSource().Allowed()
	return func(username string, member []string) bool {
		return slices.ContainsFunc(tables, func(t []AccessEntry) bool {
			return adminGrant(Compute(t, username, member, allowed))
		})
	}
}

// adminGrant reports whether a grant amounts to cluster admin (see AdminRights).
func adminGrant(g Grant) bool {
	return slices.ContainsFunc(g.Groups, func(name string) bool {
		switch name {
		case roleGroup(RoleViewer):
			return false
		case kube.NSGroup(systemNamespace, RoleEditor), kube.NSGroup(systemNamespace, RoleAdmin):
			return true
		}
		// k9w:admin, k9w:editor and custom groups.
		return !strings.HasPrefix(name, kube.NSGroupPrefix)
	})
}
