// Package roles names the k9w groups with a fixed meaning and migrates the
// names older releases used. It has no dependencies, so that every package that
// reads stored groups (the user store, the settings, backups) can use it.
//
// k9w:super-admin administers the whole system. k9w:admin is its old name and
// k9w:app-admin the global role that went away with per-cluster administrators
// (the access-table role "cluster-admin"): MigrateGroups turns the first into
// k9w:super-admin and drops the second wherever stored groups are read, so old
// users files, Secrets and backups keep working.
package roles

import "slices"

const (
	// SuperAdmin administers everything: accounts, every cluster and its access
	// table, settings, AI, backups.
	SuperAdmin = "k9w:super-admin"
	// LegacyAdmin is the old name of SuperAdmin, read and migrated.
	LegacyAdmin = "k9w:admin"
	// LegacyAppAdmin was a global role that administered k9w without cluster
	// rights. It is dropped on read: its members lose it (they keep their access
	// rows).
	LegacyAppAdmin = "k9w:app-admin"
	// ClusterAdmin is the group k9w impersonates for an account that is the
	// k9w cluster admin of a cluster (the access-table role "cluster-admin"). It is
	// never an account group (the group policy reserves it).
	ClusterAdmin = "k9w:cluster-admin"
)

// IsSuperAdmin reports whether an account with these (own, migrated) groups is
// a super-admin.
func IsSuperAdmin(groups []string) bool { return slices.Contains(groups, SuperAdmin) }

// MigrateGroups returns groups with the old names migrated: k9w:admin becomes
// k9w:super-admin, k9w:app-admin is dropped, duplicates go, the order stays. changed
// reports whether anything was migrated. A nil slice stays nil.
func MigrateGroups(groups []string) (out []string, changed bool) {
	if !slices.Contains(groups, LegacyAdmin) && !slices.Contains(groups, LegacyAppAdmin) {
		return groups, false
	}
	out = make([]string, 0, len(groups))
	for _, g := range groups {
		switch g {
		case LegacyAppAdmin:
			continue
		case LegacyAdmin:
			g = SuperAdmin
		}
		if !slices.Contains(out, g) {
			out = append(out, g)
		}
	}
	return out, true
}

// Legacy reports whether g is a group name of an older release that is migrated
// on read and refused as a new name.
func Legacy(g string) bool { return g == LegacyAdmin || g == LegacyAppAdmin }
