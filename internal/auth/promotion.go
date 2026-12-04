package auth

import (
	"context"
	"net/http"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// A k9w:app-admin makes and resets the accounts that have no rights to guard,
// and so holds their enrollment links. Such a link, a temporary password or a
// half-done sign-in must not survive the account gaining rights: when a
// k9w:admin gives an account rights that only k9w:admin may hand out (see
// ClusterRights, AdminGroup included), its sessions end, and a link or password
// it could still be taken with is replaced by a new link for that
// administrator to hand over.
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
// did not have, read from one look at the access tables.
func (s *Service) promotes(ctx context.Context) func(name string, before, after []string) bool {
	holds := s.clusterRightsCheck(ctx)
	// An account of no name and no group holds nothing, unless the tables
	// cannot be read: then any new group counts.
	unread := holds("", nil)
	return func(name string, before, after []string) bool {
		added := slices.ContainsFunc(after, func(g string) bool { return !slices.Contains(before, g) })
		switch {
		case !added:
			return false
		case unread, slices.Contains(after, AdminGroup) && !slices.Contains(before, AdminGroup):
			return true
		}
		return !holds(name, before) && holds(name, after)
	}
}

// promotedDone ends what is open for a secured account and records it.
func (s *Service) promotedDone(r *http.Request, sess Session, name string, link *enrollLinkOut) []PromotedLink {
	s.invalidate(name)
	s.accountEnded(r.Context(), name)
	action := audit.UserRevoke
	var out []PromotedLink
	if link != nil {
		action = audit.UserPasswd
		s.clearDelays(r.Context(), name)
		out = []PromotedLink{{Username: name, URL: link.URL, ExpiresAt: link.ExpiresAt}}
	}
	s.audit.Record(audit.Event{Time: s.now(), User: sess.Username, SourceIP: s.ClientIP(r), Action: action, Resource: "users", Name: nameOrEmpty(name), Outcome: audit.Success, Detail: promotedDetail})
	return out
}

// WatchPromotions reads who holds rights now. The function it returns, called
// after a change of an access table, secures every account (the caller's own
// excepted) that holds rights only since then and answers the new links.
func (s *Service) WatchPromotions(r *http.Request, sess Session) func() []PromotedLink {
	before := s.clusterRightsCheck(r.Context())
	if before("", nil) {
		// The tables cannot be read: count nobody but AdminGroup as holding
		// rights before, so that the new table secures every holder.
		before = func(_ string, groups []string) bool { return slices.Contains(groups, AdminGroup) }
	}
	return func() []PromotedLink {
		// The change is stored: finish even if the caller went away.
		r := r.WithContext(context.WithoutCancel(r.Context()))
		after := s.clusterRightsCheck(r.Context())
		users, err := s.users.List(r.Context())
		if err != nil || after("", nil) {
			s.log.Error("admin: cannot tell which accounts gained rights; reset the passwords of new holders by hand", "err", err)
			return nil
		}
		var out []PromotedLink
		for _, u := range users {
			if u.Username == sess.Username || before(u.Username, u.Groups) || !after(u.Username, u.Groups) {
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
			out = append(out, s.promotedDone(r, sess, u.Username, link)...)
		}
		return out
	}
}
