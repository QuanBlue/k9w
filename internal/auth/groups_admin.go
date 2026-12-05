package auth

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

var (
	errLastGroup     = &Error{Status: http.StatusConflict, Code: "last_group", Message: "this would leave a user without any group"}
	errGroupNotFound = &Error{Status: http.StatusNotFound, Code: "group_not_found", Message: "no such group"}
)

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
	// Check everything first, so that a bad name changes nothing.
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
		after := slices.DeleteFunc(slices.Clone(u.Groups), func(g string) bool { return g == group })
		if slices.Contains(add, n) {
			after = append(after, group)
		}
		if err := s.guardAccount(r.Context(), sess, n, u.Groups, after); err != nil {
			s.adminRecord(r, sess, audit.UserGroups, n, err)
			return nil, err
		}
		if slices.Contains(remove, n) && slices.Contains(u.Groups, group) && len(u.Groups) == 1 {
			return nil, errLastGroup
		}
	}
	promotes := s.promotes(r.Context())
	apply := func(name string, adding bool) error {
		changed, last, secured := false, false, false
		var link *enrollLinkOut
		var linkErr error
		_, err := s.guardedUpdate(r, sess, name, func(u *store.User) {
			// The write may be retried: start over.
			secured, link, linkErr = false, nil, nil
			before := u.Groups
			switch {
			case adding && !slices.Contains(u.Groups, group):
				u.Groups = append(slices.Clone(u.Groups), group)
				slices.Sort(u.Groups)
				changed = true
			case !adding && slices.Contains(u.Groups, group):
				if len(u.Groups) == 1 {
					last = true
					return
				}
				u.Groups = slices.DeleteFunc(slices.Clone(u.Groups), func(g string) bool { return g == group })
				changed = true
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
