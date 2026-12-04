package auth

import (
	"context"
	"errors"
	"slices"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// k9w:app-admin administers k9w and nothing more (assess-1 D4). Without the
// checks here it could become a cluster admin through the accounts: by making a
// user in k9w:admin and keeping the enrollment link, by adding the group to a
// user, or by taking over an existing member (new password, new second factor).

// ClusterRights reads who holds rights that only AdminGroup may hand out (see
// clusters.Registry.AdminRights), once, and answers for any account: name and
// groups are the account's (name "" asks about the groups alone). It must
// answer true when it cannot tell.
type ClusterRights func(ctx context.Context) func(name string, groups []string) bool

// SetClusterRights gives the service the access tables of the clusters. Call it
// before serving. Without it only AdminGroup counts.
func (s *Service) SetClusterRights(fn ClusterRights) { s.clusterRights = fn }

// IsClusterAdmin reports whether the session's account is in AdminGroup, the
// only group that may touch accounts with such rights.
func IsClusterAdmin(sess Session) bool { return slices.Contains(sess.Groups, AdminGroup) }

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

// clusterRightsCheck answers whether an account has such rights:
// AdminGroup itself, whatever the tables say, or what the tables give.
func (s *Service) clusterRightsCheck(ctx context.Context) func(string, []string) bool {
	var tables func(string, []string) bool
	if s.clusterRights != nil {
		tables = s.clusterRights(ctx)
	}
	return func(name string, groups []string) bool {
		return slices.Contains(groups, AdminGroup) || tables != nil && tables(name, groups)
	}
}

// guardAccount returns ErrClusterAdminRequired when sess is not in AdminGroup
// and the account name has such rights with any of the group sets (as
// it is, or as it would become).
func (s *Service) guardAccount(ctx context.Context, sess Session, name string, groupSets ...[]string) error {
	if IsClusterAdmin(sess) {
		return nil
	}
	holds := s.clusterRightsCheck(ctx)
	for _, g := range groupSets {
		if holds(name, g) {
			return ErrClusterAdminRequired
		}
	}
	return nil
}

// guardExisting is guardAccount for the stored account name, for a change that
// is not a write of its record (delete, unlock).
func (s *Service) guardExisting(ctx context.Context, sess Session, name string) error {
	if IsClusterAdmin(sess) {
		return nil
	}
	u, err := s.users.Get(ctx, name)
	switch {
	case errors.Is(err, store.ErrNotFound):
		return errUserNotFound
	case err != nil:
		s.log.Error("admin: reading user", "err", err)
		return ErrUnavailable
	}
	return s.guardAccount(ctx, sess, name, u.Groups)
}
