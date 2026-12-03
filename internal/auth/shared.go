package auth

import (
	"errors"
	"time"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/store"
)

// Central sign-in state (ADR 0012 and 0015). A sealed cookie is accepted by
// every replica, so what a cookie cannot carry is kept in Kubernetes Secrets,
// which also lets it survive a restart:
//
//   - revoked and replaced session IDs, in the keys blob (shared_revocations.go)
//   - lockouts and the per-username limit (shared_logins.go)
//   - the last activity of sessions, for the idle timeout and the number of
//     sessions in use (shared_activity.go)
//   - the passkey requests waiting for an answer (webauthn_shared.go)
//   - TOTP steps already used, in the user records (store.TOTP.LastStep)
//
// Logout-all, disabling and deleting accounts and group changes are in the
// user records, which with several replicas each reads again after
// UserCacheTTL, at most sharedUserCacheTTL here. The step-up time is in the
// cookie. The limit per client address stays in memory and is divided by the
// number of replicas.

// Shared keeps the sign-in state of a Service outside the process, for one
// replica or several. Options.Revocations is required with it.
type Shared struct {
	// Replicas is how many replicas run, at least 1.
	Replicas int
	// Logins holds lockouts and the per-username limit (Secret k9w-logins).
	Logins store.Backend
	// Activity holds when sessions were last used (Secret k9w-activity).
	Activity store.Backend
	// Challenges holds the passkey requests waiting for an answer (Secret
	// k9w-challenges).
	Challenges store.Backend
	// LoginGap is the shortest time between two writes of the sign-in limits
	// by this replica; changes made meanwhile share one write (guard.go). Zero
	// means the default (1 s). Negative, for tests: every change is written before
	// the answer and every decision reads the document first.
	LoginGap time.Duration
}

// The bounds of what one replica knows about the others. docs/security.md
// ("Replicas") states them.
const (
	// sharedUserCacheTTL caps Options.UserCacheTTL: a logout-all, a disabled
	// or deleted account or a group change made on another replica applies
	// within it.
	sharedUserCacheTTL = 4 * time.Second

	// revocationFresh is how old this replica's copy of the revocation list
	// may be before a request reads it again.
	revocationFresh = 2 * time.Second
	// revocationReadTimeout bounds one read.
	revocationReadTimeout = 3 * time.Second
	// revocationRetry spaces the reads while they fail.
	revocationRetry = time.Second
	// revocationGrace is how long an old copy is still used while the list
	// cannot be read. After it every signed-in request is refused (503).
	revocationGrace = 10 * time.Second

	// minReplicaIPBurst keeps one address able to sign in (password, TOTP, a
	// typo) on any single replica.
	minReplicaIPBurst = 4
)

func (o *Shared) validate(revocations *store.Revocations) error {
	switch {
	case o.Replicas < 1:
		return errors.New("auth: shared state needs the number of replicas")
	case revocations == nil || o.Logins == nil || o.Activity == nil || o.Challenges == nil:
		return errors.New("auth: shared state needs the revocation list and the logins, activity and challenges backends")
	}
	return nil
}

// perReplica divides the limit per client address between the replicas: each
// refills n times slower and starts with a share of the burst, so that the
// total stays about the single-replica limit however requests are spread.
func (r RateLimits) perReplica(n int) RateLimits {
	if n <= 1 {
		return r
	}
	r.IPBurst = max(minReplicaIPBurst, (r.IPBurst+n-1)/n)
	r.IPEvery *= time.Duration(n)
	return r
}

// integrityReset reports shared state that was damaged and started anew.
func (s *Service) integrityReset(resource, what string) func(error) {
	return func(err error) {
		s.log.Error("auth: "+what+" Someone may have written to the Secret: rotate the keys if in doubt", "err", err)
		s.audit.Record(audit.Event{Time: s.now(), Action: audit.IntegrityViolation, Resource: resource, Outcome: audit.Denied})
	}
}

// Close writes what is still pending to the shared state. It is safe to call
// more than once and without shared state, where it does nothing.
func (s *Service) Close() {
	if s.activity != nil {
		s.activity.close()
	}
	if s.guard != nil {
		s.guard.close()
	}
}
