package clusters

import (
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/roles"
)

// The access table of a cluster says which user or group may use it, with
// which role and in which namespaces. It is the only source of the groups k9w
// impersonates on that cluster:
//
//   - a role on all namespaces becomes the group k9w:viewer, k9w:editor or
//     k9w:admin;
//   - a role in a list of namespaces becomes one group per namespace,
//     k9w:ns:<namespace>:<role>, with the namespace checked as a DNS-1123 label;
//   - a "custom" entry (only made by the migration of an old allowlist) is a
//     group of the group allowlist that is impersonated as it is: the cluster's
//     own bindings decide what it may do;
//   - an entry marked None has no namespaces yet and gives nothing: the
//     migration makes viewers and editors such entries, and an administrator
//     assigns their namespaces (assess-1 D3).
//
//   - a "cluster-admin" entry (a user or a group, on all namespaces) makes the
//     account the k9w cluster admin of this cluster: k9w impersonates the group
//     k9w:cluster-admin, which the manifest binds to the ClusterRole admin and
//     to a read of nodes, namespaces and volumes. k9w itself keeps it out of
//     kube-system and the protected namespaces and refuses its RBAC and admission
//     writes (internal/protect). It is not the Kubernetes ClusterRole
//     cluster-admin. Only a super-admin adds, changes or removes such a row; the
//     cluster admin may change the rows of Delegable on this cluster.
//
// The group k9w:super-admin has the row a super-admin gives it, like any group.
// A table without a k9w:super-admin row gives it admin on all namespaces (cluster
// admin), as every table did before the row could be changed; an explicit row
// (viewer, some namespaces, none) replaces that on its cluster (assess-1 D4).
// Administering k9w is a separate thing: see kube.IsSuperAdmin.
//
// A row for a user wins over the rows of the user's groups on that cluster,
// lower or higher: see rowsFor.
//
// The other groups of the account are never passed on. Kubernetes RBAC on the
// cluster does the enforcing; the manifest of RBACManifest holds the bindings
// of these groups.

// Subjects of an access entry.
const (
	SubjectUser  = "user"
	SubjectGroup = "group"
)

// Roles of an access entry.
const (
	RoleViewer = "viewer"
	RoleEditor = "editor"
	RoleAdmin  = "admin"
	// RoleCustom impersonates a group of the allowlist as it is (see above).
	RoleCustom = "custom"
	// RoleClusterAdmin makes the account the k9w cluster admin of the cluster
	// (see above): not the Kubernetes ClusterRole cluster-admin.
	RoleClusterAdmin = "cluster-admin"
)

// ExcludedNamespace is the namespace a k9w cluster admin never reaches, nor
// grants, whatever the protected namespaces are.
const ExcludedNamespace = "kube-system"

// Limits of a table.
const (
	MaxAccessEntries    = 200
	MaxEntryNamespaces  = 50
	maxAccessSubjectLen = 128
)

// AccessEntry is one row of the table.
type AccessEntry struct {
	// Subject is "user" or "group"; Name is the username or the group.
	Subject string `json:"subject"`
	Name    string `json:"name"`
	Role    string `json:"role"`
	// Namespaces empty: all namespaces, unless None.
	Namespaces []string `json:"namespaces"`
	// None: no namespaces yet (Namespaces is empty); the entry gives nothing
	// until an administrator assigns namespaces or all of them.
	None bool `json:"none,omitempty"`
}

// adminEntry is the k9w:super-admin row a table has when it names none.
func adminEntry() AccessEntry {
	return AccessEntry{Subject: SubjectGroup, Name: AdminGroup, Role: RoleAdmin, Namespaces: []string{}}
}

func isAdminRow(e AccessEntry) bool { return e.Subject == SubjectGroup && e.Name == AdminGroup }

// Effective is the table with its implicit k9w:admin row (see above) first
// when it names none: what Compute and the manifest use, and what the admin
// API shows.
func Effective(table []AccessEntry) []AccessEntry {
	if slices.ContainsFunc(table, isAdminRow) {
		return table
	}
	return append([]AccessEntry{adminEntry()}, table...)
}

// implicitAdmin drops a k9w:admin row that says what a table without one means
// (admin on all namespaces), so that a saved table looks the same whether the
// row was sent or not.
func implicitAdmin(t []AccessEntry) []AccessEntry {
	n := 0
	for _, e := range t {
		if isAdminRow(e) {
			n++
		}
	}
	if n != 1 {
		return t
	}
	return slices.DeleteFunc(t, func(e AccessEntry) bool { return entryEqual(e, adminEntry()) })
}

func validRole(r string) bool {
	return r == RoleViewer || r == RoleEditor || r == RoleAdmin || r == RoleCustom || r == RoleClusterAdmin
}

func roleRank(r string) int {
	switch r {
	case RoleClusterAdmin:
		return 5
	case RoleAdmin:
		return 4
	case RoleEditor:
		return 3
	case RoleViewer:
		return 2
	case RoleCustom:
		return 1
	}
	return 0
}

func roleGroup(role string) string { return "k9w:" + role }

// CleanAccess validates a table and returns it normalised: sorted, without
// duplicates, namespaces sorted. allowed is the group allowlist (a custom entry
// must name one of its groups). The error names the field.
func CleanAccess(in []AccessEntry, allowed []string) ([]AccessEntry, error) {
	if len(in) > MaxAccessEntries {
		return nil, invalid("access", "at most %d entries", MaxAccessEntries)
	}
	out := make([]AccessEntry, 0, len(in))
	for i, e := range in {
		e.Name = strings.TrimSpace(e.Name)
		if err := checkEntry(e, allowed); err != nil {
			return nil, invalid("access", "entry %d: %v", i+1, err)
		}
		ns, err := cleanNamespaces(e.Namespaces)
		if err != nil {
			return nil, invalid("access", "entry %d: %v", i+1, err)
		}
		e.Namespaces = ns
		out = append(out, e)
	}
	sortAccess(out)
	return implicitAdmin(slices.CompactFunc(out, entryEqual)), nil
}

type entryErr string

func (e entryErr) Error() string { return string(e) }

func checkEntry(e AccessEntry, allowed []string) error {
	switch e.Subject {
	case SubjectUser:
		if err := kube.CheckUsername(e.Name); err != nil || len(e.Name) > maxAccessSubjectLen {
			return entryErr("invalid user name")
		}
	case SubjectGroup:
		if err := kube.CheckGroupName(e.Name); err != nil || len(e.Name) > maxAccessSubjectLen || strings.ContainsRune(e.Name, ',') {
			return entryErr("invalid group name")
		}
		if strings.HasPrefix(e.Name, kube.NSGroupPrefix) {
			return entryErr("the group name prefix " + kube.NSGroupPrefix + " is reserved")
		}
		if e.Name == roles.ClusterAdmin || roles.Legacy(e.Name) {
			return entryErr("the group " + e.Name + " cannot have a row: give the role cluster-admin to a user or another group")
		}
	default:
		return entryErr("subject must be \"user\" or \"group\"")
	}
	if !validRole(e.Role) {
		return entryErr("role must be viewer, editor, admin, custom or cluster-admin")
	}
	if e.Role == RoleClusterAdmin && (len(e.Namespaces) > 0 || e.None) {
		return entryErr("the cluster-admin role applies to the whole cluster: list no namespaces")
	}
	if e.Role == RoleCustom {
		switch {
		case e.Subject != SubjectGroup:
			return entryErr("the custom role is for groups only")
		case len(e.Namespaces) > 0:
			return entryErr("the custom role applies to all namespaces")
		case slices.Contains(kube.RoleGroups, e.Name) || e.Name == AdminGroup || !slices.Contains(allowed, e.Name):
			return entryErr("the custom role needs a group of the allowlist that is not a k9w role")
		}
	}
	if e.None && (len(e.Namespaces) > 0 || e.Role == RoleCustom) {
		return entryErr("an entry without namespaces lists none")
	}
	return nil
}

func cleanNamespaces(in []string) ([]string, error) {
	if len(in) > MaxEntryNamespaces {
		return nil, entryErr("at most " + strconv.Itoa(MaxEntryNamespaces) + " namespaces")
	}
	out := make([]string, 0, len(in))
	for _, ns := range in {
		ns = strings.TrimSpace(ns)
		if ns == "" || !kube.ValidNamespace(ns) {
			return nil, entryErr("namespace names must be DNS-1123 labels (lowercase letters, digits, '-')")
		}
		out = append(out, ns)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

func entryEqual(a, b AccessEntry) bool {
	return a.Subject == b.Subject && a.Name == b.Name && a.Role == b.Role && slices.Equal(a.Namespaces, b.Namespaces) && a.None == b.None
}

func sortAccess(t []AccessEntry) {
	sort.SliceStable(t, func(i, j int) bool {
		a, b := t[i], t[j]
		if a.Subject != b.Subject {
			return a.Subject < b.Subject
		}
		if a.Name != b.Name {
			return a.Name < b.Name
		}
		if a.Role != b.Role {
			return roleRank(a.Role) > roleRank(b.Role)
		}
		if a.None != b.None {
			return a.None
		}
		return strings.Join(a.Namespaces, ",") < strings.Join(b.Namespaces, ",")
	})
}

// sameAccess reports whether two tables are the same.
func sameAccess(a, b []AccessEntry) bool {
	return slices.EqualFunc(a, b, entryEqual)
}

func cloneAccess(in []AccessEntry) []AccessEntry {
	out := make([]AccessEntry, len(in))
	for i, e := range in {
		e.Namespaces = slices.Clone(e.Namespaces)
		if e.Namespaces == nil {
			e.Namespaces = []string{}
		}
		out[i] = e
	}
	return out
}

// MigrateAccess is the table made from a group allowlist (the allowedGroups of a
// cluster, or the group allowlist of the server for the primary cluster) when a
// cluster has none: k9w:admin keeps admin on all namespaces (the implicit row),
// k9w:viewer and k9w:editor get entries without namespaces, which an
// administrator assigns (a role on all namespaces includes kube-system and every
// namespace made later; for an editor that is as good as cluster admin), and any
// other group becomes a custom entry (impersonated as it is).
func MigrateAccess(groups []string) []AccessEntry {
	out := []AccessEntry{}
	for _, g := range groups {
		e := AccessEntry{Subject: SubjectGroup, Name: g, Namespaces: []string{}}
		switch g {
		case AdminGroup, roles.LegacyAdmin, roles.LegacyAppAdmin, roles.ClusterAdmin:
			continue
		case "k9w:viewer":
			e.Role, e.None = RoleViewer, true
		case "k9w:editor":
			e.Role, e.None = RoleEditor, true
		default:
			if kube.CheckGroupName(g) != nil || strings.HasPrefix(g, kube.NSGroupPrefix) {
				continue
			}
			e.Role = RoleCustom
		}
		out = append(out, e)
	}
	sortAccess(out)
	return slices.CompactFunc(out, entryEqual)
}

// allowlistAccess is MigrateAccess with the viewers and editors on all
// namespaces: the table of a server that has no store, where nobody can assign
// namespaces.
func allowlistAccess(groups []string) []AccessEntry {
	t := MigrateAccess(groups)
	for i := range t {
		t[i].None = false
	}
	return t
}

// Grant is what an account may do on one cluster.
type Grant struct {
	// Groups are the groups to impersonate, sorted. Empty: no access.
	Groups []string
	// All: a role that covers every namespace.
	All bool
	// Namespaces lists the namespaces of the namespace-scoped roles, sorted.
	Namespaces []string
	// Role is the highest role the account holds anywhere on the cluster ("" without access).
	Role string
	// NSRoles is the highest namespace-scoped role per namespace.
	NSRoles map[string]string
	// ClusterAdmin: the account is the k9w cluster admin of the cluster.
	ClusterAdmin bool
}

// None reports that the account has no access.
func (g Grant) None() bool { return len(g.Groups) == 0 }

// rowsFor are the rows of the table that decide for an account. When a row names
// the user, the rows of its groups do not count: the user's own rows (several add
// up) say what it may do here, less or more than the groups, and a "none" row
// gives it nothing. A row of its own that is not valid still sets the groups
// aside: a damaged table never widens a grant.
//
// Administering is not taken away like that: the k9w:super-admin row and the
// cluster-admin rows of groups always count. A k9w cluster admin may add user
// rows (Delegable) and must not lower a super-admin or another cluster admin.
func rowsFor(table []AccessEntry, username string, member []string) []AccessEntry {
	named := func(e AccessEntry) bool {
		return username != "" && e.Subject == SubjectUser && e.Name == username
	}
	rows := Effective(table)
	own := slices.ContainsFunc(rows, named)
	var out []AccessEntry
	for _, e := range rows {
		group := e.Subject == SubjectGroup && slices.Contains(member, e.Name)
		if named(e) || group && (!own || isAdminRow(e) || e.Role == RoleClusterAdmin) {
			out = append(out, e)
		}
	}
	return out
}

// Compute is the grant of the account username, member of member, from the
// table (the rows of rowsFor). allowed is the group allowlist (a custom entry whose group left it is
// ignored). An entry that does not pass the checks of CleanAccess is ignored too
// (the table of a store somebody edited by hand); it never widens the grant.
func Compute(table []AccessEntry, username string, member []string, allowed []string) Grant {
	groups := map[string]bool{}
	nsRoles := map[string]string{}
	var g Grant
	for _, e := range rowsFor(table, username, member) {
		if e.None || checkEntry(e, allowed) != nil {
			continue
		}
		ns, err := cleanNamespaces(e.Namespaces)
		if err != nil {
			continue
		}
		if roleRank(e.Role) > roleRank(g.Role) {
			g.Role = e.Role
		}
		switch {
		case e.Role == RoleCustom:
			groups[e.Name] = true
			g.All = true
		case e.Role == RoleClusterAdmin:
			groups[roles.ClusterAdmin] = true
			g.All, g.ClusterAdmin = true, true
		case len(ns) == 0:
			groups[roleGroup(e.Role)] = true
			g.All = true
		default:
			for _, n := range ns {
				groups[kube.NSGroup(n, e.Role)] = true
				if roleRank(e.Role) > roleRank(nsRoles[n]) {
					nsRoles[n] = e.Role
				}
			}
		}
	}
	for k := range groups {
		g.Groups = append(g.Groups, k)
	}
	slices.Sort(g.Groups)
	for n := range nsRoles {
		g.Namespaces = append(g.Namespaces, n)
	}
	slices.Sort(g.Namespaces)
	if len(nsRoles) > 0 {
		g.NSRoles = nsRoles
	}
	return g
}

// tableGroups are the groups the table can make k9w impersonate (the
// impersonation permission of the manifest covers them): the cluster-wide role
// groups that occur, the namespace groups, the custom groups.
func tableGroups(table []AccessEntry) []string {
	set := map[string]bool{}
	for _, e := range Effective(table) {
		switch {
		case e.None:
		case e.Role == RoleCustom:
			set[e.Name] = true
		case e.Role == RoleClusterAdmin:
			set[roles.ClusterAdmin] = true
		case len(e.Namespaces) == 0:
			set[roleGroup(e.Role)] = true
		default:
			for _, n := range e.Namespaces {
				set[kube.NSGroup(n, e.Role)] = true
			}
		}
	}
	out := make([]string, 0, len(set))
	for g := range set {
		out = append(out, g)
	}
	slices.Sort(out)
	return out
}

// groupNames are the group subjects of the table, the old allowedGroups.
func groupNames(table []AccessEntry) []string {
	out := []string{}
	for _, e := range table {
		if e.Subject == SubjectGroup {
			out = append(out, e.Name)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// AppliedBaseline is the RBACApplied of a table made by the migration of an old
// allowlist: nobody has been shown a manifest, and none is out of date until the
// table changes (the registry then replaces it by the hash of the manifest the
// cluster was running with).
const AppliedBaseline = "baseline"

// MigrateTable is a stored table with the group names of older releases
// migrated (roles.MigrateGroups): a k9w:admin row names k9w:super-admin, a
// k9w:app-admin row goes (it could only be a viewer or none row). changed reports
// whether anything changed. The manifest does not change: it binds role groups.
func MigrateTable(t []AccessEntry) (out []AccessEntry, changed bool) {
	if !slices.ContainsFunc(t, func(e AccessEntry) bool { return e.Subject == SubjectGroup && roles.Legacy(e.Name) }) {
		return t, false
	}
	out = make([]AccessEntry, 0, len(t))
	for _, e := range t {
		if e.Subject == SubjectGroup {
			switch e.Name {
			case roles.LegacyAppAdmin:
				continue
			case roles.LegacyAdmin:
				e.Name = AdminGroup
			}
		}
		out = append(out, e)
	}
	sortAccess(out)
	return slices.CompactFunc(out, entryEqual), true
}

// Delegable reports whether the k9w cluster admin of a cluster may add, change
// or remove the row: a user's viewer or editor row in listed namespaces (or in
// none yet), none of which is excluded (kube-system and the protected
// namespaces). A row on all namespaces is never delegable: its groups are bound
// cluster-wide, kube-system included, and would cover every namespace made
// later. Group rows are not either: a group's members are accounts the cluster
// admin does not manage, and its rows on other clusters are not theirs.
func Delegable(e AccessEntry, excluded func(ns string) bool) bool {
	if e.Subject != SubjectUser || (e.Role != RoleViewer && e.Role != RoleEditor) {
		return false
	}
	if e.None {
		return len(e.Namespaces) == 0
	}
	return len(e.Namespaces) > 0 && !slices.ContainsFunc(e.Namespaces, excluded)
}
