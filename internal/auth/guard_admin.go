package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// Two kinds of administrators use /api/admin/:
//
//   - members of AdminGroup (k9w:super-admin): everything;
//   - the k9w cluster admins of some clusters (the access-table role
//     "cluster-admin"): the accounts that have rights on their clusters only,
//     and only rights they could have given (kube.Rights.Within), those
//     clusters' access tables within clusters.Delegable, name, label and colour,
//     their audit events and statistics. The routes that allow them are the
//     Scoped ones; every other admin route is for super-admins.
//
// Without the checks here a cluster admin could take over an account with
// rights elsewhere: by keeping its enrollment link, giving it a new password or
// second factor, or changing its groups (they never may: groups reach every
// cluster).

// RightsSource reads, once, where every account has rights (see
// clusters.Registry.Rights): name and groups are the account's (name "" asks
// about the groups alone). An answer must be Unknown when it cannot tell.
type RightsSource func(ctx context.Context) func(name string, groups []string) kube.Rights

// SetRights gives the service the access tables of the clusters. Call it
// before serving. Without it nobody is a cluster admin, and only super-admins
// may change accounts.
func (s *Service) SetRights(fn RightsSource) { s.rights = fn }

// Scope is what a session administers: everything, or the clusters it is the
// k9w cluster admin of.
type Scope struct {
	Super    bool     `json:"super"`
	Clusters []string `json:"clusters"`
}

// Any reports whether the session administers anything.
func (sc Scope) Any() bool { return sc.Super || len(sc.Clusters) > 0 }

// Has reports whether the session administers cluster id.
func (sc Scope) Has(id string) bool { return sc.Super || slices.Contains(sc.Clusters, id) }

type scopeKey struct{}

// ScopeOf is the scope of the session an admin route was called with (the
// check of the route stored it); the zero Scope without one.
func ScopeOf(r *http.Request) Scope {
	sc, _ := r.Context().Value(scopeKey{}).(Scope)
	return sc
}

// IsSuperAdmin reports whether the session's account is in AdminGroup.
func IsSuperAdmin(sess Session) bool { return kube.IsSuperAdmin(sess.Groups) }

// rightsCheck answers where an account has rights; Unknown for everyone
// without a source.
func (s *Service) rightsCheck(ctx context.Context) func(string, []string) kube.Rights {
	if s.rights == nil {
		return func(string, []string) kube.Rights { return kube.Rights{Unknown: true} }
	}
	return s.rights(ctx)
}

// scopeOf is what sess administers, read from the access tables now.
func (s *Service) scopeOf(ctx context.Context, sess Session) Scope {
	if IsSuperAdmin(sess) {
		return Scope{Super: true}
	}
	if s.rights == nil {
		return Scope{}
	}
	r := s.rights(ctx)(sess.Username, sess.Groups)
	if r.Unknown {
		return Scope{}
	}
	return Scope{Clusters: r.Admin}
}

// outcomeOf is the outcome and detail of an admin change in the audit log: a
// refusal for want of AdminGroup is Denied.
func outcomeOf(err error) (audit.Outcome, string) {
	var ae *Error
	switch {
	case err == nil:
		return audit.Success, ""
	case errors.As(err, &ae) && ae.Code == ErrClusterAdminRequired.Code:
		return audit.Denied, "reason=" + ae.Code
	}
	return audit.Failure, ""
}

// manages reports whether a scoped administrator may change an account with
// these groups and rights: not a super-admin, and nothing but rights it could
// have given on its clusters.
func manages(sc Scope, groups []string, r kube.Rights) bool {
	return sc.Super || !kube.IsSuperAdmin(groups) && r.Within(sc.Clusters)
}

// guardAccount returns ErrClusterAdminRequired unless the caller may change
// the account name with each of the group sets (as it is, or as it would
// become).
func (s *Service) guardAccount(ctx context.Context, sess Session, name string, groupSets ...[]string) error {
	sc := s.scopeOf(ctx, sess)
	if sc.Super {
		return nil
	}
	holds := s.rightsCheck(ctx)
	for _, g := range groupSets {
		if !manages(sc, g, holds(name, g)) {
			return ErrClusterAdminRequired
		}
	}
	return nil
}

// guardExisting is guardAccount for the stored account name, for a change that
// is not a write of its record (delete, unlock).
func (s *Service) guardExisting(ctx context.Context, sess Session, name string) error {
	if IsSuperAdmin(sess) {
		return nil
	}
	u, err := s.users.Get(ctx, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		// The same answer as for an account it may not change: a cluster
		// admin does not learn which names exist.
		return ErrClusterAdminRequired
	case err != nil:
		s.log.Error("admin: reading user", "err", err)
		return ErrUnavailable
	}
	return s.guardAccount(ctx, sess, name, u.Groups)
}
