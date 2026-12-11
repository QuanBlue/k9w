package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// loginTry is one admitted attempt to prove a credential: a step of a sign-in
// (loginAttempt, limited per name, pair and device) or a check made by a
// signed-in session (sessionTry, limited per session). release must be called
// on every exit, after fail or succeed if either is called.
type loginTry interface {
	// fail records a failed attempt; exists says that the name is an account.
	fail(exists bool, now time.Time) failResult
	// succeed ends the waits the attempt is subject to and returns the
	// failures on the name since the previous success.
	succeed(now time.Time) recentFailures
	release()
	// class is the attempt's place in the hash queue.
	class() hashClass
}

func (a *loginAttempt) class() hashClass { return a.cls }

// --- sign-in attempts -------------------------------------------------------

// allowIP applies the limit per address; relaxed is the larger one of a peer
// that forwards for others without being a trusted proxy.
func (s *Service) allowIP(ip netip.Addr, now time.Time, relaxed bool) error {
	l := s.ipLim
	if relaxed {
		l = s.ipLimRelaxed
	}
	if d, ok := l.allow(ip, now); !ok {
		return rateLimited(d)
	}
	return nil
}

// attempt admits one sign-in step on name (lowercased) from the request's
// client. A browser that is a known device for name skips the limits per
// address and per name and has its own. A refusal is audited and returned as
// a locked or rate_limited error; the answer is the same whether the name is
// an account or not.
func (s *Service) attempt(r *http.Request, name string, ip netip.Addr, a audit.Action, now time.Time) (loginTry, error) {
	device := s.knownDevice(r.Context(), r, name, now)
	relaxed := s.forwardedUntrusted(r)
	if device == "" {
		if err := s.allowIP(ip, now, relaxed); err != nil {
			s.refused("", ip, a, "reason=rate_limited")
			return nil, err
		}
	}
	try, ref, err := s.guard.admit(name, ipKey(ip), device, now)
	if err != nil {
		return nil, err
	}
	if ref != nil {
		user := ""
		if ref.account {
			user = name
		}
		reason := "locked"
		if ref.scope == "cap" {
			reason = "cap"
		}
		s.refused(user, ip, a, fmt.Sprintf("reason=%s scope=%s wait=%ds", reason, ref.scope, int64((ref.wait+time.Second-1)/time.Second)))
		return nil, locked(ref.wait)
	}
	try.cls = hashClass{client: hashClient(ip), prio: device != ""}
	try.agent = agentName(r.UserAgent())
	return try, nil
}

// failed records a failed attempt for the limits and the audit log and returns
// the error to answer with. The attempted name is logged only for existing
// accounts: a user who types the password into the username field must not
// have it written to the log.
func (s *Service) failed(try loginTry, name string, exists bool, ip netip.Addr, a audit.Action, now time.Time) error {
	return s.failedDetail(try, name, exists, ip, a, audit.Failure, "", now)
}

func (s *Service) failedDetail(try loginTry, name string, exists bool, ip netip.Addr, a audit.Action, o audit.Outcome, detail string, now time.Time) error {
	user := ""
	if exists {
		user = name
	}
	s.recordDetail(user, ip, a, o, detail)
	res := try.fail(exists, now)
	if res.ended {
		s.recordDetail(user, ip, audit.StepUp, audit.Denied, "reason=too_many_failures session=ended")
		return ErrUnauthenticated
	}
	agent := ""
	if la, ok := try.(*loginAttempt); ok {
		agent = la.agent
	}
	if res.wait > 0 {
		s.recordDetailAgent(user, ip, audit.Lockout, audit.Denied, fmt.Sprintf("scope=%s wait=%ds", res.scope, int64(res.wait/time.Second)), agent)
	}
	if res.capped {
		s.log.Warn("auth: a name reached its cap of failed sign-ins per hour; devices that are not known must wait, known devices still sign in",
			"user", user, "cap", s.limits.NameCap, "per", s.limits.NameCapPer.String())
		s.recordDetailAgent(user, ip, audit.LoginCap, audit.Denied, fmt.Sprintf("cap=%d per=%s", s.limits.NameCap, s.limits.NameCapPer), agent)
	}
	return ErrInvalidCredentials
}

// --- session checks ---------------------------------------------------------

// sessionTry is a credential check made by a signed-in session: a step-up, a
// password change, a factor added from the session. It never touches the
// limits of the name, so failures cannot lock the account; StepUpFailures of
// them end the session instead (on every replica, through the revocation list).
type sessionTry struct {
	s   *Service
	w   http.ResponseWriter
	p   payload
	ip  netip.Addr
	cls hashClass
}

func (s *Service) sessionAttempt(w http.ResponseWriter, p payload, ip netip.Addr) loginTry {
	return &sessionTry{s: s, w: w, p: p, ip: ip, cls: hashClass{client: hashClient(ip), prio: true}}
}

func (t *sessionTry) fail(_ bool, now time.Time) failResult {
	if t.s.stepUps.fail(t.p, t.s.expiry(t.p), now) < t.s.limits.StepUpFailures {
		return failResult{}
	}
	t.s.endSession(t.w, t.p, now)
	return failResult{ended: true}
}

func (t *sessionTry) succeed(time.Time) recentFailures {
	t.s.stepUps.reset(t.p)
	return recentFailures{}
}

func (t *sessionTry) release()         {}
func (t *sessionTry) class() hashClass { return t.cls }

// endSession revokes the session of p and clears its cookie.
func (s *Service) endSession(w http.ResponseWriter, p payload, now time.Time) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	exp := s.expiry(p)
	if !s.table.revoke(p.SID, now, exp) || s.persistRevoked(ctx, p.User, p.SID, exp, false, now) != nil {
		// Revocation table full: end all of the user's sessions instead.
		_, err := s.users.Update(ctx, p.User, func(u *store.User) error {
			if !p.matches(*u) {
				return errStale
			}
			u.SessionEpoch++
			return nil
		})
		if err != nil && !errors.Is(err, errStale) && !errors.Is(err, store.ErrNotFound) {
			s.log.Error("auth: ending a session after failed step-ups", "err", err)
		}
		s.invalidate(p.User)
	}
	s.stepUps.reset(p)
	if w != nil {
		s.clearCookie(w)
	}
}

// stepUpGuard counts the failed checks per login (payload.LID, kept across
// step-ups). Its entries end with their session.
type stepUpGuard struct {
	mu sync.Mutex
	m  map[string]stepUpEntry
}

type stepUpEntry struct {
	n   int
	exp time.Time
}

func stepUpKey(p payload) string {
	if p.LID != "" {
		return p.LID
	}
	return p.SID
}

func (g *stepUpGuard) fail(p payload, exp, now time.Time) int {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.m == nil {
		g.m = map[string]stepUpEntry{}
	}
	k := stepUpKey(p)
	if _, ok := g.m[k]; !ok && len(g.m) >= maxSessions {
		for x, e := range g.m {
			if !now.Before(e.exp) {
				delete(g.m, x)
			}
		}
	}
	e := g.m[k]
	e.n++
	e.exp = exp
	g.m[k] = e
	return e.n
}

func (g *stepUpGuard) reset(p payload) {
	g.mu.Lock()
	delete(g.m, stepUpKey(p))
	g.mu.Unlock()
}

// --- refusals ---------------------------------------------------------------

// refusalLog writes a login_refused audit line per refused attempt, up to
// refusalBurst at once and refusalRate per second; beyond that the refusals
// are counted and written as one line with "suppressed=N" within
// refusalSummary, so that a flood cannot fill the audit log but every
// refusal is accounted for.
type refusalLog struct {
	mu         sync.Mutex
	b          bucket
	suppressed int
	timer      bool
}

const (
	refusalBurst   = 100
	refusalRate    = 20
	refusalSummary = 10 * time.Second
)

func (s *Service) refused(user string, ip netip.Addr, a audit.Action, detail string) {
	l, now := &s.refusals, time.Now()
	l.mu.Lock()
	if l.b.last.IsZero() {
		l.b = bucket{tokens: refusalBurst, last: now}
	}
	if _, ok := l.b.take(now, refusalBurst, time.Second/refusalRate); !ok {
		l.suppressed++
		if !l.timer {
			l.timer = true
			time.AfterFunc(refusalSummary, s.refusalSummary)
		}
		l.mu.Unlock()
		return
	}
	l.mu.Unlock()
	s.recordDetail(user, ip, audit.LoginRefused, audit.Denied, "action="+a.String()+" "+detail)
}

func (s *Service) refusalSummary() {
	l := &s.refusals
	l.mu.Lock()
	n := l.suppressed
	l.suppressed, l.timer = 0, false
	l.mu.Unlock()
	if n > 0 {
		s.log.Warn("auth: many sign-in attempts were refused; the audit log counts them in one line", "refused", n)
		s.recordDetail("", netip.Addr{}, audit.LoginRefused, audit.Denied, fmt.Sprintf("suppressed=%d", n))
	}
}

// registerTry is the attempt of a passkey registration: a sign-in step for a
// login waiting for enrollment, a session check otherwise.
func (s *Service) registerTry(w http.ResponseWriter, r *http.Request, reg registrant, ip netip.Addr, now time.Time) (loginTry, error) {
	if reg.p.Stage != stageEnroll {
		return s.sessionAttempt(w, reg.p, ip), nil
	}
	if err := s.pendingAlive(r.Context(), reg.p); err != nil {
		return nil, err
	}
	return s.attempt(r, reg.p.User, ip, audit.WebAuthnRegister, now)
}
