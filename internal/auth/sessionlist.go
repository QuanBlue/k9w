package auth

// The sessions of an account, for its owner: where they are signed in from and
// when each was last used, and a way to end one of them.
//
// Session cookies are stateless, so the list is what k9w has seen: a login is
// recorded when one of its requests arrives. In local mode it is kept in memory
// (after a restart a login reappears at its next request). With shared state it
// is written with the session activity (Secret k9w-activity), so that every
// replica lists the logins of all of them. What is listed is not what is
// accepted: the cookie and the revocations decide that.

import (
	"cmp"
	"context"
	"net/http"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// sessionMeta describes one session for the list. LID is the reference of its
// login (loginRef), which a step-up keeps.
type sessionMeta struct {
	User    string `json:"u"`
	UID     string `json:"i,omitempty"`
	Epoch   uint64 `json:"p"`
	LID     string `json:"l"`
	IP      string `json:"a,omitempty"`
	Agent   string `json:"g,omitempty"`
	Created int64  `json:"c"`
}

type seenSession struct {
	sessionMeta
	seen, expires time.Time
}

// sessionRegistry holds the sessions this process saw, by session reference.
type sessionRegistry struct {
	mu  sync.Mutex
	max int
	m   map[string]seenSession
}

func newSessionRegistry(max int) *sessionRegistry {
	return &sessionRegistry{max: max, m: map[string]seenSession{}}
}

// note records a session. When full, expired entries and then the least
// recently seen one make room.
func (g *sessionRegistry) note(ref string, e seenSession, now time.Time) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if _, ok := g.m[ref]; !ok && len(g.m) >= g.max {
		var oldest string
		var at time.Time
		for k, v := range g.m {
			if !now.Before(v.expires) {
				delete(g.m, k)
			} else if at.IsZero() || v.seen.Before(at) {
				oldest, at = k, v.seen
			}
		}
		if len(g.m) >= g.max {
			delete(g.m, oldest)
		}
	}
	g.m[ref] = e
}

func (g *sessionRegistry) of(user string) map[string]seenSession {
	g.mu.Lock()
	defer g.mu.Unlock()
	out := map[string]seenSession{}
	for k, v := range g.m {
		if v.User == user {
			out[k] = v
		}
	}
	return out
}

// AgentName shortens a User-Agent header to a concise "Browser on system"
// label (or first product token), safe for display in session lists and
// account security notices.
func AgentName(ua string) string { return agentName(ua) }

// agentName shortens a User-Agent to "Browser on system": enough to tell one's
// devices apart, and small in the shared Secret. Anything else is shown as the
// first product token.
func agentName(ua string) string {
	if ua == "" {
		return ""
	}
	browser := ""
	for _, b := range []struct{ token, name string }{
		{"Edg/", "Edge"}, {"OPR/", "Opera"}, {"Firefox/", "Firefox"}, {"Chrome/", "Chrome"}, {"Chromium/", "Chromium"}, {"Safari/", "Safari"},
	} {
		if strings.Contains(ua, b.token) {
			browser = b.name
			break
		}
	}
	if browser == "" {
		first, _, _ := strings.Cut(ua, " ")
		first, _, _ = strings.Cut(first, "/")
		return printable(first, 32)
	}
	for _, o := range []struct{ token, name string }{
		{"Android", "Android"}, {"iPhone", "iPhone"}, {"iPad", "iPad"}, {"Windows", "Windows"}, {"Mac OS", "macOS"}, {"CrOS", "ChromeOS"}, {"Linux", "Linux"},
	} {
		if strings.Contains(ua, o.token) {
			return browser + " on " + o.name
		}
	}
	return browser
}

func printable(s string, max int) string {
	s = strings.Map(func(r rune) rune {
		if r < 0x20 || r > 0x7e {
			return -1
		}
		return r
	}, s)
	return s[:min(len(s), max)]
}

// noteSession records the session of an accepted request of its user.
func (s *Service) noteSession(r *http.Request, p payload, now time.Time) {
	ip := ""
	if a := s.ClientIP(r); a.IsValid() {
		ip = a.String()
	}
	e := seenSession{
		sessionMeta: sessionMeta{User: p.User, UID: p.UID, Epoch: p.Epoch, LID: loginRef(p), IP: ip, Agent: agentName(r.UserAgent()), Created: p.Issued},
		seen:        now, expires: s.expiry(p),
	}
	ref := store.SessionRef(p.SID)
	s.sessions.note(ref, e, now)
	if s.activity != nil {
		s.activity.describe(ref, e.sessionMeta)
	}
}

// LoginInfo is one login of an account as the session list shows it.
type LoginInfo struct {
	// ID names the login (Session.LoginID).
	ID         string    `json:"id"`
	Current    bool      `json:"current"`
	CreatedAt  time.Time `json:"createdAt"`
	LastSeenAt time.Time `json:"lastSeenAt"`
	ExpiresAt  time.Time `json:"expiresAt"`
	Address    string    `json:"address,omitempty"`
	Agent      string    `json:"agent,omitempty"`
}

type liveLogin struct {
	info LoginInfo
	// refs are the session references of the login that are not revoked.
	refs []string
}

// logins returns the live logins of the account of sess, newest use first.
func (s *Service) logins(ctx context.Context, sess Session, now time.Time) []liveLogin {
	seen := s.sessions.of(sess.Username)
	if s.activity != nil {
		for ref, e := range s.activity.sessionsOf(ctx, sess.Username) {
			cur, ok := seen[ref]
			if !ok {
				seen[ref] = e
				continue
			}
			if e.seen.After(cur.seen) {
				cur.seen = e.seen
				seen[ref] = cur
			}
		}
	}
	if s.remote != nil {
		_ = s.remote.ensure(ctx, revocationFresh)
	}
	ended := func(ref string) bool {
		if _, revoked := s.table.get(ref); revoked {
			return true
		}
		if s.remote != nil {
			_, ok := s.remote.lookup(ref)
			return ok
		}
		return false
	}
	byLogin := map[string]*liveLogin{}
	for ref, e := range seen {
		if t, _ := s.table.get(ref); t.After(e.seen) {
			e.seen = t
		}
		// Of another account of this name, before a sign-out of all
		// sessions, ended or idle.
		if e.UID != sess.p.UID || e.Epoch != sess.p.Epoch || !now.Before(e.expires) || now.Sub(e.seen) >= s.idleTimeout() || ended(ref) || ended(e.LID) {
			continue
		}
		id := loginIDOf(e.LID)
		l := byLogin[id]
		if l == nil {
			l = &liveLogin{info: LoginInfo{ID: id, Current: id == sess.LoginID(), CreatedAt: time.Unix(e.Created, 0).UTC(), ExpiresAt: e.expires.UTC()}}
			byLogin[id] = l
		}
		l.refs = append(l.refs, ref)
		if e.seen.After(l.info.LastSeenAt) {
			l.info.LastSeenAt, l.info.Address, l.info.Agent = e.seen.UTC(), e.IP, e.Agent
		}
	}
	out := make([]liveLogin, 0, len(byLogin))
	for _, l := range byLogin {
		l.info.LastSeenAt = l.info.LastSeenAt.Truncate(time.Second)
		out = append(out, *l)
	}
	slices.SortFunc(out, func(a, b liveLogin) int {
		if a.info.Current != b.info.Current {
			if a.info.Current {
				return -1
			}
			return 1
		}
		return cmp.Or(b.info.LastSeenAt.Compare(a.info.LastSeenAt), cmp.Compare(a.info.ID, b.info.ID))
	})
	return out
}

func loginIDOf(ref string) string { return strings.TrimPrefix(ref, loginRefPrefix) }

// handleSessions serves GET /api/auth/sessions: the caller's own logins.
func (s *Service) handleSessions(w http.ResponseWriter, r *http.Request) error {
	sess, err := s.Authenticate(r)
	if err != nil {
		return err
	}
	list := []LoginInfo{}
	for _, l := range s.logins(r.Context(), sess, s.now()) {
		list = append(list, l.info)
	}
	writeJSON(w, http.StatusOK, map[string]any{"sessions": list, "idleSeconds": int(s.idleTimeout() / time.Second)})
	return nil
}

var (
	errNoSuchSession   = &Error{Status: http.StatusNotFound, Code: "session_not_found", Message: "no such session; it may have ended already"}
	errCurrentSession  = &Error{Status: http.StatusConflict, Code: "current_session", Message: "this is the session you are using; sign out instead"}
	errSessionNotEnded = &Error{Status: http.StatusServiceUnavailable, Code: "session_not_ended", Message: "the session could not be ended on its own; use \"sign out everywhere\""}
)

// handleSessionRevoke serves POST /api/auth/sessions/revoke {id}: the caller
// ends one of their other logins, with whatever it has open.
func (s *Service) handleSessionRevoke(w http.ResponseWriter, r *http.Request) error {
	if err := s.checkOrigin(r, false); err != nil {
		return err
	}
	var req struct {
		ID string `json:"id"`
	}
	if err := decode(r, &req, false); err != nil {
		return err
	}
	sess, err := s.Authenticate(r)
	if err != nil {
		return err
	}
	if err := s.csrfMatches(r, sess.p.SID); err != nil {
		return err
	}
	now, ip := s.now(), s.ClientIP(r)
	if req.ID == sess.LoginID() {
		return errCurrentSession
	}
	logins := s.logins(r.Context(), sess, now)
	i := slices.IndexFunc(logins, func(l liveLogin) bool { return l.info.ID == req.ID })
	if i < 0 {
		return errNoSuchSession
	}
	if err := s.endLogin(r.Context(), sess.Username, logins[i], now); err != nil {
		s.recordSession(sess.Username, ip, audit.Failure)
		return err
	}
	s.recordSession(sess.Username, ip, audit.Success)
	writeJSON(w, http.StatusOK, struct{}{})
	return nil
}

func (s *Service) recordSession(user string, ip netip.Addr, o audit.Outcome) {
	s.record(user, ip, audit.SessionRevoke, o)
}

// endLogin revokes the login (every session of it, also one a step-up makes
// from a copy of its cookie) and its known sessions.
func (s *Service) endLogin(ctx context.Context, user string, l liveLogin, now time.Time) error {
	exp := l.info.ExpiresAt
	for _, ref := range append([]string{loginRefPrefix + l.info.ID}, l.refs...) {
		if !s.table.revoke(ref, now, exp) || s.persistRevoked(ctx, user, ref, exp, false, now) != nil {
			return errSessionNotEnded
		}
	}
	return nil
}
