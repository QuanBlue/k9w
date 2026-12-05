package auth

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/store"
)

// A k9w cluster admin makes and resets the accounts whose rights are on its
// clusters, and so holds their enrollment links. Such a link, a temporary
// password or a half-done sign-in must not survive the account gaining rights
// that holder could not give: when an account gains rights on another cluster,
// a cluster admin role, a right only a super-admin gives, or k9w:super-admin
// itself (kube.Rights.Gained), its sessions end, and a link or password it could
// still be taken with is replaced by a new link. The administrator who made
// the change gets that link when they may manage the account afterwards; else
// nobody does (Hidden) and a super-admin resets the account.
//
// An account whose owner finished enrolling (own password and second factor,
// no link pending) keeps them: only its sessions end. Whoever enrolled it holds
// it, so an administrator who does not know that its owner did resets the
// password and the second factor first.

// PromotedLink is the new enrollment link of an account that gained rights.
// The answer that carries it is its only copy.
type PromotedLink struct {
	Username  string    `json:"username"`
	URL       string    `json:"url,omitempty"`
	ExpiresAt time.Time `json:"expiresAt,omitzero"`
	// Failed: the account could not be secured; reset its password by hand.
	Failed bool `json:"failed,omitempty"`
	// Hidden: the account was secured with a new link that the caller may not
	// have (the account has rights outside what they administer); a super-admin
	// resets its password to hand one over.
	Hidden bool `json:"hidden,omitempty"`
}

// promotedDetail marks the audit lines of a promotion.
const promotedDetail = "reason=promoted"

// needsLink reports whether u could be signed in to without its owner: a
// pending link, a password someone else chose, or no second factor yet.
func needsLink(u store.User) bool {
	return u.Enroll != nil || u.MustChangePassword || !u.HasSecondFactor()
}

// securePromoted changes the record of an account that is gaining rights. It
// answers the link that replaces the password, when one was needed.
func (s *Service) securePromoted(u *store.User) (*enrollLinkOut, error) {
	if !needsLink(*u) {
		u.SessionEpoch++
		return nil, nil
	}
	token, link, err := NewEnrollLink(u.Username, s.now())
	if err != nil {
		return nil, err
	}
	setEnrollLink(u, link)
	out := s.linkOut(token, link)
	return &out, nil
}

// promotes returns whether a change of an account's groups gives it rights it
// did not have (kube.Rights.Gained), read from one look at the access tables.
func (s *Service) promotes(ctx context.Context) func(name string, before, after []string) bool {
	holds := s.rightsCheck(ctx)
	return func(name string, before, after []string) bool {
		added := slices.ContainsFunc(after, func(g string) bool { return !slices.Contains(before, g) })
		switch {
		case !added:
			return false
		case kube.IsSuperAdmin(after) && !kube.IsSuperAdmin(before):
			return true
		}
		return holds(name, after).Gained(holds(name, before))
	}
}

// promotedDone ends what is open for a secured account and records it. hide
// keeps the new link from the caller.
func (s *Service) promotedDone(r *http.Request, sess Session, name string, link *enrollLinkOut, hide bool) []PromotedLink {
	s.invalidate(name)
	s.accountEnded(r.Context(), name)
	action := audit.UserRevoke
	var out []PromotedLink
	if link != nil {
		action = audit.UserPasswd
		s.clearDelays(r.Context(), name)
		if hide {
			out = []PromotedLink{{Username: name, Hidden: true}}
		} else {
			out = []PromotedLink{{Username: name, URL: link.URL, ExpiresAt: link.ExpiresAt}}
		}
	}
	s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.ClientIP(r), Action: action, Resource: "users", Name: nameOrEmpty(name), Outcome: audit.Success, Detail: promotedDetail})
	return out
}

// WatchPromotions reads who holds rights now. The function it returns, called
// after a change of an access table, secures every account (the caller's own
// excepted) that holds rights it did not hold before, and answers the new
// links the caller may have.
func (s *Service) WatchPromotions(r *http.Request, sess Session) func() []PromotedLink {
	before := s.rightsCheck(r.Context())
	return func() []PromotedLink {
		// The change is stored: finish even if the caller went away.
		r := r.WithContext(context.WithoutCancel(r.Context()))
		after := s.rightsCheck(r.Context())
		sc := s.scopeOf(r.Context(), sess)
		users, err := s.users.List(r.Context())
		if err == nil && after("", nil).Unknown {
			err = errors.New("the access tables cannot be read")
		}
		if err != nil {
			s.log.Error("admin: cannot tell which accounts gained rights; reset the passwords of new holders by hand", "err", err)
			return nil
		}
		// The scopes of the cluster admins, before or after the change: the
		// administrators that may hold an account's link or password.
		var scopes []adminScope
		for _, u := range users {
			for _, r := range []kube.Rights{before(u.Username, u.Groups), after(u.Username, u.Groups)} {
				if len(r.Admin) > 0 && !kube.IsSuperAdmin(u.Groups) {
					scopes = append(scopes, adminScope{u.Username, r.Admin})
				}
			}
		}
		var out []PromotedLink
		for _, u := range users {
			now, was := after(u.Username, u.Groups), before(u.Username, u.Groups)
			if u.Username == sess.Username || !now.Gained(was) {
				continue
			}
			// An account that has nothing to be taken with (own password and
			// second factor) keeps its sessions unless a cluster admin that
			// could manage it no longer can (that one may have signed in), or
			// it gets its first right beyond a viewer's (whoever sits at one of
			// its sessions gets it too).
			firstWrite := len(was.Writes) == 0 && len(now.Writes) > 0
			if !needsLink(u) && !firstWrite && !escapes(scopes, u.Username, u.Groups, was, now) {
				continue
			}
			var link *enrollLinkOut
			_, err := s.users.Update(r.Context(), u.Username, func(cur *store.User) (err error) {
				link, err = s.securePromoted(cur)
				return err
			})
			if err != nil {
				s.log.Error("admin: securing an account that gained rights", "user", u.Username, "err", err)
				s.invalidate(u.Username)
				s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.ClientIP(r), Action: audit.UserRevoke, Resource: "users", Name: nameOrEmpty(u.Username), Outcome: audit.Failure, Detail: promotedDetail})
				out = append(out, PromotedLink{Username: u.Username, Failed: true})
				continue
			}
			out = append(out, s.promotedDone(r, sess, u.Username, link, !manages(sc, u.Groups, now))...)
		}
		return out
	}
}

// adminScope is what the k9w cluster admin owner administers.
type adminScope struct {
	owner    string
	clusters []string
}

// escapes reports whether a cluster admin of scopes (other than the account
// name itself) could manage the account (with groups) before, as it held was,
// and cannot now. An account with no rights at all counts as managed by
// everyone: whoever managed it last may have emptied it. Without knowing
// before, it escapes.
func escapes(scopes []adminScope, name string, groups []string, was, now kube.Rights) bool {
	if was.Unknown {
		return true
	}
	empty := len(was.Clusters) == 0 && len(was.Admin) == 0 && len(was.Wide) == 0
	for _, a := range scopes {
		if a.owner == name {
			continue
		}
		s := Scope{Clusters: a.clusters}
		if (empty && !kube.IsSuperAdmin(groups) || manages(s, groups, was)) && !manages(s, groups, now) {
			return true
		}
	}
	return false
}
