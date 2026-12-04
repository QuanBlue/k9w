package kube

import "slices"

// Rights is where an account has rights, over every cluster k9w serves (from
// the access tables). It decides who may manage the account: a super-admin
// always; the k9w cluster admin of a cluster only an account whose every right
// is one it could give on a cluster it administers.
type Rights struct {
	// Clusters are the clusters whose access table gives the account anything.
	Clusters []string
	// Admin are those where it is the k9w cluster admin.
	Admin []string
	// Wide are those where it holds a right a cluster admin cannot give
	// (clusters.Delegable): admin, custom, cluster-admin, a role on all
	// namespaces, kube-system or a protected namespace, or a group row.
	Wide []string
	// Writes are those where it holds more than a viewer: editor, admin,
	// custom or cluster-admin (a raise from viewer to editor counts as gained).
	Writes []string
	// Unknown: the tables could not be read; nothing can be told.
	Unknown bool
}

// Within reports whether the account holds nothing but rights a k9w cluster admin
// of the clusters scope could have given, and some of them: no Wide right, no
// cluster admin role, and every cluster with rights in scope.
func (r Rights) Within(scope []string) bool {
	if r.Unknown || len(r.Wide) > 0 || len(r.Admin) > 0 || len(r.Clusters) == 0 {
		return false
	}
	for _, c := range r.Clusters {
		if !slices.Contains(scope, c) {
			return false
		}
	}
	return true
}

// Touches reports whether the account has rights on one of the clusters scope.
func (r Rights) Touches(scope []string) bool {
	return slices.ContainsFunc(r.Clusters, func(c string) bool { return slices.Contains(scope, c) })
}

// Gained reports whether r holds something before did not: a cluster with
// rights, a cluster admin role, a right a cluster admin cannot give, more than
// a viewer's rights on a cluster. When r is
// not known it counts as gained.
func (r Rights) Gained(before Rights) bool {
	switch {
	case r.Unknown:
		return true
	case before.Unknown:
		// Nothing is known of before: any right counts as new.
		return len(r.Clusters) > 0
	}
	gained := func(a, b []string) bool {
		return slices.ContainsFunc(a, func(c string) bool { return !slices.Contains(b, c) })
	}
	return gained(r.Clusters, before.Clusters) || gained(r.Admin, before.Admin) || gained(r.Wide, before.Wide) || gained(r.Writes, before.Writes)
}
