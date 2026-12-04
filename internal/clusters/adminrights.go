package clusters

import (
	"context"
	"errors"
	"slices"

	"github.com/QuanBlue/k9w/internal/kube"
)

// AdminRights reads the access tables once and answers whether an account (its
// name and its own groups; name "" asks about the groups alone) has, on any
// cluster, rights that only k9w:admin may hand out (assess-1 D4): the editor or
// admin role in any namespace (a new pod can take any service account of its
// namespace, and k9w does not know what those may do), or a custom row, whose
// RBAC bindings k9w does not know. When the tables cannot be read, every account
// counts. It decides who may change the account (auth.SetClusterRights), not
// what the account may do.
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

// ErrAdminRows refuses a change that only a cluster administrator may make
// (Spec.KeepAdminRows).
var ErrAdminRows = errors.New("clusters: this changes an access row with the editor, admin or custom role")

// rowGrantsAdmin reports whether only a cluster administrator may add, change
// or remove an access row, whoever it names: every row but a viewer's and one
// that gives nothing ("none"). See AdminRights.
func rowGrantsAdmin(e AccessEntry) bool { return !e.None && e.Role != RoleViewer }

// sameAdminRows reports whether two tables have the same rows that only a
// cluster administrator may change, the implicit k9w:admin row included: lowering or
// removing a row that restricts k9w:admin brings that row back, so it counts. A
// nil table is the table of a cluster nobody has edited.
func sameAdminRows(a, b []AccessEntry) bool {
	rows := func(t []AccessEntry) []AccessEntry {
		out := []AccessEntry{}
		for _, e := range Effective(t) {
			if rowGrantsAdmin(e) {
				out = append(out, e)
			}
		}
		sortAccess(out)
		return slices.CompactFunc(out, entryEqual)
	}
	return slices.EqualFunc(rows(a), rows(b), entryEqual)
}

// adminGrant reports whether a grant holds more than viewer roles (see AdminRights).
func adminGrant(g Grant) bool {
	return slices.ContainsFunc(g.Groups, func(name string) bool {
		if _, role, ok := kube.ParseNSGroup(name); ok {
			return role != RoleViewer
		}
		// k9w:admin, k9w:editor and custom groups.
		return name != roleGroup(RoleViewer)
	})
}
