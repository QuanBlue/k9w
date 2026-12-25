package clusters

import (
	"context"
	"errors"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/kube"
)

// SetProtected names the protected namespaces (--protected-namespaces): with
// kube-system they are the namespaces a k9w cluster admin never reaches nor
// grants (Delegable). Call it before serving.
func (r *Registry) SetProtected(namespaces []string) {
	r.protected = slices.Clone(namespaces)
}

// SetAccessNamespaces records the namespaces allowed for per-namespace
// impersonation on the primary cluster (K9W_ACCESS_NAMESPACES / Helm
// rbac.accessNamespaces, in-cluster mode only). Call it before serving.
// A nil slice is stored as an empty slice so AdminInfo distinguishes a known
// empty list ([]) from an unknown list (nil/omitted).
func (r *Registry) SetAccessNamespaces(namespaces []string) {
	cp := slices.Clone(namespaces)
	if cp == nil {
		cp = []string{}
	}
	r.accessNS = &cp
}

// Excluded reports whether a k9w cluster admin may not grant ns: kube-system or
// a protected namespace.
func (r *Registry) Excluded(ns string) bool {
	return ns == ExcludedNamespace || slices.Contains(r.protected, ns)
}

// Rights reads the access tables once and answers, for any account (its name
// and its own groups; name "" asks about the groups alone), where it has rights
// (kube.Rights): the clusters whose table gives it anything, those where it is
// the k9w cluster admin, and those where it holds a right a cluster admin cannot
// give (Delegable). When the tables cannot be read every answer is Unknown. It
// decides who may change the account (auth), not what the account may do.
func (r *Registry) Rights(ctx context.Context) func(username string, member []string) kube.Rights {
	r.wmu.Lock()
	err := r.freshLocked(ctx)
	r.wmu.Unlock()
	if err != nil || r.Unread() {
		r.opt.Logger.Warn("clusters: cannot read the access tables; only super-admins may change accounts", "err", err)
		return func(string, []string) kube.Rights { return kube.Rights{Unknown: true} }
	}
	return r.rightsNow()
}

// rightsNow is Rights from the tables as they are in memory. It counts the rows
// of the user and of its groups alike, also where the user's row sets the groups
// aside (rowsFor): a cluster admin may remove that row, so what the groups give
// is within the account's reach and must keep protecting it.
func (r *Registry) rightsNow() func(username string, member []string) kube.Rights {
	type table struct {
		id      string
		entries []AccessEntry
	}
	var tables []table
	for _, e := range append([]*entry{r.primary}, r.sorted()...) {
		tables = append(tables, table{e.id, r.accessOf(e).entries})
	}
	allowed := r.groupSource().Allowed()
	return func(username string, member []string) kube.Rights {
		var out kube.Rights
		for _, t := range tables {
			has, admin, wide, writes := false, false, false, false
			for _, e := range Effective(t.entries) {
				match := (e.Subject == SubjectUser && e.Name == username) || (e.Subject == SubjectGroup && slices.Contains(member, e.Name))
				if !match || e.None || checkEntry(e, allowed) != nil {
					continue
				}
				has = true
				admin = admin || e.Role == RoleClusterAdmin
				wide = wide || !Delegable(e, r.Excluded)
				writes = writes || e.Role != RoleViewer
			}
			if has {
				out.Clusters = append(out.Clusters, t.id)
			}
			if admin {
				out.Admin = append(out.Admin, t.id)
			}
			if wide {
				out.Wide = append(out.Wide, t.id)
			}
			if writes {
				out.Writes = append(out.Writes, t.id)
			}
		}
		return out
	}
}

// AdminOf lists the clusters whose k9w cluster admin the account is, from the
// tables as they are in memory (for /api/me; the admin API reads Rights).
func (r *Registry) AdminOf(username string, member []string) []string {
	if r.Unread() {
		return nil
	}
	return r.rightsNow()(username, member).Admin
}

// ErrAdminRows refuses a change that only a super-admin may make (Spec.Delegated).
var ErrAdminRows = errors.New("clusters: only a super-admin may add, change or remove this access row")

// sameKeptRows reports whether two tables have the same rows that a k9w
// cluster admin may not change (every row but those of Delegable), the
// implicit k9w:super-admin row included: lowering or removing a row that
// restricts k9w:super-admin brings that row back, so it counts. A nil table is
// the table of a cluster nobody has edited.
func (r *Registry) sameKeptRows(a, b []AccessEntry) bool {
	rows := func(t []AccessEntry) []AccessEntry {
		out := []AccessEntry{}
		for _, e := range Effective(t) {
			if !Delegable(e, r.Excluded) {
				out = append(out, e)
			}
		}
		sortAccess(out)
		return slices.CompactFunc(out, entryEqual)
	}
	return slices.EqualFunc(rows(a), rows(b), entryEqual)
}

// AddedUsers are the users that rows of next name and rows of prev do not: a
// k9w cluster admin may name only accounts that exist (the caller checks).
func AddedUsers(prev, next []AccessEntry) []string {
	var out []string
	for _, e := range next {
		if e.Subject == SubjectUser && !slices.ContainsFunc(prev, func(p AccessEntry) bool { return p.Subject == SubjectUser && p.Name == e.Name }) && !slices.Contains(out, e.Name) {
			out = append(out, e.Name)
		}
	}
	return out
}

// TopRole is the highest access-table role the account holds on any cluster
// ("viewer", "editor", "admin" or "cluster-admin"; a custom row counts as
// "editor": its bindings are unknown to k9w, and it usually writes), "" when no
// table gives it anything or the tables are not read.
// It only shapes the user guide; every request is checked on its own.
func (r *Registry) TopRole(username string, member []string) string {
	if r.Unread() {
		return ""
	}
	allowed := r.groupSource().Allowed()
	top := ""
	for _, e := range append([]*entry{r.primary}, r.sorted()...) {
		for _, a := range rowsFor(r.accessOf(e).entries, username, member) {
			if a.None || checkEntry(a, allowed) != nil {
				continue
			}
			role := a.Role
			if role == RoleCustom {
				role = RoleEditor
			}
			if roleRank(role) > roleRank(top) {
				top = role
			}
		}
	}
	return top
}

// ChangedRows are the rows of next that no row of prev equals (a new row, or
// one whose role or namespaces changed), compared as they are stored (names
// trimmed, namespaces sorted): a row a k9w cluster admin sends back unchanged
// is not among them.
func ChangedRows(prev, next []AccessEntry) []AccessEntry {
	norm := func(e AccessEntry) AccessEntry {
		e.Name = strings.TrimSpace(e.Name)
		ns := make([]string, 0, len(e.Namespaces))
		for _, n := range e.Namespaces {
			ns = append(ns, strings.TrimSpace(n))
		}
		slices.Sort(ns)
		e.Namespaces = slices.Compact(ns)
		return e
	}
	var out []AccessEntry
	for _, e := range next {
		e = norm(e)
		if !slices.ContainsFunc(prev, func(p AccessEntry) bool { return entryEqual(norm(p), e) }) {
			out = append(out, e)
		}
	}
	return out
}
