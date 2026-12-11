package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

func isBuiltinRole(g string) bool {
	return g == "k9w:viewer" || g == "k9w:editor" || g == AdminGroup
}

func groupsAfterMemberChange(cur []string, group string, adding bool) []string {
	replaceBuiltin := adding && isBuiltinRole(group)
	after := make([]string, 0, len(cur)+1)
	for _, g := range cur {
		if g == group || (replaceBuiltin && isBuiltinRole(g)) {
			continue
		}
		after = append(after, g)
	}
	if adding {
		after = append(after, group)
	}
	slices.Sort(after)
	return after
}

var (
	errLastGroup     = &Error{Status: http.StatusConflict, Code: "last_group", Message: "this would leave a user without any group"}
	errLastAdmin     = &Error{Status: http.StatusConflict, Code: "last_admin", Message: "this would remove the last enabled " + AdminGroup}
	errGroupNotFound = &Error{Status: http.StatusNotFound, Code: "group_not_found", Message: "no such group"}
)

// hasRemainingSuperAdmin reports whether at least one enabled account outside
// losing still holds AdminGroup.
func (s *Service) hasRemainingSuperAdmin(ctx context.Context, losing map[string]bool) (bool, error) {
	us, err := s.users.List(ctx)
	if err != nil {
		return false, err
	}
	for _, u := range us {
		if !u.Disabled && !losing[u.Username] && slices.Contains(u.Groups, AdminGroup) {
			return true, nil
		}
	}
	return false, nil
}

// GroupPolicy returns the live group allowlist, which the Kubernetes client
// factory can share (kube.Factory.UseAllowlist).
func (s *Service) GroupPolicy() *GroupPolicy { return s.groups }

// SetGroupMembers adds users to and removes users from group, as the admin
// API does for PATCH users: every user whose groups change gets a new session
// epoch. All users are checked before any is changed. It records user_groups
// for each user it changes; the caller records nothing for the call itself.
func (s *Service) SetGroupMembers(r *http.Request, sess Session, group string, add, remove []string) (promoted []PromotedLink, err error) {
	if !slices.Contains(s.groups.Allowed(), group) {
		return nil, errGroupNotFound
	}
	if len(add) == 0 && len(remove) == 0 {
		return nil, errNothingToChange
	}
	all := slices.Concat(add, remove)
	for _, n := range all {
		if n == sess.Username {
			return nil, errSelfChange
		}
	}
	for _, n := range remove {
		if slices.Contains(add, n) {
			return nil, invalid("bad_request", fmt.Sprintf("%s is both added and removed", n))
		}
	}
	// Group membership spans every cluster, so only super-admins may change it
	// (a cluster admin must never touch a super-admin or any account's groups).
	if !IsSuperAdmin(sess) {
		s.adminRecord(r, sess, audit.UserGroups, all[0], ErrClusterAdminRequired)
		return nil, ErrClusterAdminRequired
	}
	// Check everything first, so that a bad name or last-admin demotion changes nothing.
	losesAdmin := map[string]bool{}
	firstLoser := ""
	for _, n := range all {
		if store.ValidateUsername(n) != nil {
			return nil, errUserNotFound
		}
		u, err := s.users.Get(r.Context(), n)
		switch {
		case errors.Is(err, store.ErrNotFound):
			return nil, errUserNotFound
		case err != nil:
			s.log.Error("admin: reading user", "err", err)
			return nil, ErrUnavailable
		}
		after := groupsAfterMemberChange(u.Groups, group, slices.Contains(add, n))
		if slices.Contains(remove, n) && slices.Contains(u.Groups, group) && len(u.Groups) == 1 {
			return nil, errLastGroup
		}
		if !u.Disabled && slices.Contains(u.Groups, AdminGroup) && !slices.Contains(after, AdminGroup) {
			losesAdmin[n] = true
			if firstLoser == "" {
				firstLoser = n
			}
		}
	}
	if len(losesAdmin) > 0 {
		ok, lerr := s.hasRemainingSuperAdmin(r.Context(), losesAdmin)
		if lerr != nil {
			s.log.Error("admin: listing users", "err", lerr)
			s.adminRecord(r, sess, audit.UserGroups, firstLoser, ErrUnavailable)
			return nil, ErrUnavailable
		}
		if !ok {
			s.adminRecord(r, sess, audit.UserGroups, firstLoser, errLastAdmin)
			return nil, errLastAdmin
		}
	}
	promotes := s.promotes(r.Context())
	apply := func(name string, adding bool) error {
		changed, last, lastAdmin, secured := false, false, false, false
		var link *enrollLinkOut
		var linkErr, listErr error
		_, err := s.guardedUpdate(r, sess, name, func(u *store.User) {
			// The write may be retried: start over.
			changed, last, lastAdmin, secured, link, linkErr, listErr = false, false, false, false, nil, nil, nil
			before := u.Groups
			switch {
			case adding && (!slices.Contains(u.Groups, group) || (isBuiltinRole(group) && slices.ContainsFunc(u.Groups, func(g string) bool { return g != group && isBuiltinRole(g) }))):
				u.Groups = groupsAfterMemberChange(u.Groups, group, true)
				changed = true
			case !adding && slices.Contains(u.Groups, group):
				if len(u.Groups) == 1 {
					last = true
					return
				}
				u.Groups = groupsAfterMemberChange(u.Groups, group, false)
				changed = true
			}
			if changed && !u.Disabled && slices.Contains(before, AdminGroup) && !slices.Contains(u.Groups, AdminGroup) {
				ok, lerr := s.hasRemainingSuperAdmin(r.Context(), map[string]bool{name: true})
				if lerr != nil {
					u.Groups = before
					changed = false
					listErr = lerr
					return
				}
				if !ok {
					u.Groups = before
					changed = false
					lastAdmin = true
					return
				}
			}
			if changed {
				// Watches are keyed by identity: new groups need a new session.
				u.SessionEpoch++
			}
			if changed && promotes(name, before, u.Groups) {
				secured = true
				link, linkErr = s.securePromoted(u)
			}
		})
		if err == nil && listErr != nil {
			s.log.Error("admin: listing users", "err", listErr)
			err = ErrUnavailable
		}
		if err == nil && lastAdmin {
			err = errLastAdmin
		}
		if err == nil && linkErr != nil {
			s.log.Error("admin: making an enrollment link", "err", linkErr)
			err = ErrUnavailable
		}
		if err == nil && last {
			err = errLastGroup
		}
		if changed || err != nil {
			s.adminRecord(r, sess, audit.UserGroups, name, err)
		}
		if err == nil && secured {
			promoted = append(promoted, s.promotedDone(r, sess, name, link, false)...)
		}
		return err
	}
	for _, n := range add {
		if err := apply(n, true); err != nil {
			return promoted, err
		}
	}
	for _, n := range remove {
		if err := apply(n, false); err != nil {
			return promoted, err
		}
	}
	return promoted, nil
}

// RecordGroup writes a group_create or group_delete audit event.
func (s *Service) RecordGroup(r *http.Request, sess Session, a audit.Action, group string, err error) {
	o, detail := outcomeOf(err)
	group = strings.Map(func(c rune) rune {
		if c < ' ' || c == 0x7f {
			return -1
		}
		return c
	}, group)
	s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.ClientIP(r), Action: a, Resource: "groups", Name: group, Outcome: o, Detail: detail})
}
