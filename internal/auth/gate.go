package auth

import "time"

// userGate limits the sign-in attempts per username and locks names out. With
// one replica the state is in memory (localGate); with several it is shared
// (sharedGate). Both apply the rules of userLimiter.
type userGate interface {
	// admit admits one attempt on a name. The error is a rate limit answer, or
	// ErrUnavailable when the shared state cannot be written.
	admit(name string, now time.Time) (loginTry, error)
}

// loginTry is one admitted attempt. release must be called on every exit, after
// fail or succeed if either is called.
type loginTry interface {
	// fail records a failed attempt and returns the lockout it started, if any.
	// exists says that the name is a real account.
	fail(exists bool, now time.Time) time.Duration
	// succeed forgets the failures of the name.
	succeed()
	// release ends the attempt; one that neither failed nor succeeded counts
	// as nothing.
	release(exists bool)
}

type localGate struct{ l *userLimiter }

func (g localGate) admit(name string, now time.Time) (loginTry, error) {
	release, wait, ok := g.l.check(name, now)
	if !ok {
		return nil, rateLimited(wait)
	}
	return &localTry{l: g.l, name: name, end: release}, nil
}

type localTry struct {
	l    *userLimiter
	name string
	end  func(exists bool)
}

func (t *localTry) fail(exists bool, now time.Time) time.Duration {
	return t.l.fail(t.name, exists, now)
}

func (t *localTry) succeed() { t.l.success(t.name) }

func (t *localTry) release(exists bool) { t.end(exists) }
