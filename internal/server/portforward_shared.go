package server

// Port forwards served by several replicas (portforward.Options.Shared,
// docs/decisions/0015-central-state.md). Whatever a replica needs to serve a
// forward made elsewhere is sealed with the session keys into its record: the
// login session, the account, and what the forward was allowed as. A replica
// that adopts it makes every check of the one that created it.

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"time"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
	"github.com/QuanBlue/k9w/internal/portforward"
)

// SessionSharer is what port forwards served by several replicas need of the
// Authenticator.
type SessionSharer interface {
	SessionBinder
	// ShareSession returns the session of r in the form ResumeSession reads. It
	// identifies the login: it is only stored sealed.
	ShareSession(r *http.Request) ([]byte, error)
	// ResumeSession is BindSession for a session another replica shared.
	ResumeSession(data []byte) (id string, check func(context.Context) error, err error)
	// Seal and Open encrypt what the replicas share, bound to aad.
	Seal(aad, data []byte) ([]byte, error)
	Open(aad, sealed []byte) ([]byte, error)
}

// forwardBinding is the sealed part of a forward's record.
type forwardBinding struct {
	// User, SessionID, Target, Created and Expires repeat the record, which
	// is not protected by itself.
	User      string             `json:"user"`
	SessionID string             `json:"sessionId"`
	Target    portforward.Target `json:"target"`
	Created   time.Time          `json:"created"`
	Expires   time.Time          `json:"expires"`
	// Session is what ShareSession returned.
	Session []byte `json:"session"`
	// Account is the account as it signed in, Identity the key of what it was
	// on the cluster, Credentials the connection the cluster was reached with.
	Account     kube.Identity `json:"account"`
	Identity    string        `json:"identity"`
	Credentials string        `json:"credentials,omitempty"`
	PodUID      string        `json:"podUid"`
	Aliases     []string      `json:"aliases,omitempty"`
}

func forwardAAD(r portforward.Record) []byte {
	return []byte("k9w/portforward/v1\x00" + r.ID + "\x00" + r.Token)
}

// sealForward returns the portforward.Spec.Seal of b.
func sealForward(sharer SessionSharer, b forwardBinding) func(portforward.Record) ([]byte, error) {
	return func(r portforward.Record) ([]byte, error) {
		b := b
		b.User, b.SessionID, b.Target, b.Created, b.Expires = r.User, r.Session, r.Target, r.Created, r.Expires
		data, err := json.Marshal(b)
		if err != nil {
			return nil, err
		}
		return sharer.Seal(forwardAAD(r), data)
	}
}

// resumeForward is portforward.Options.Resume: it rebuilds the forward of a
// record, with the same checks as one made here.
func (s *Server) resumeForward(ctx context.Context, r portforward.Record) (portforward.Spec, error) {
	var none portforward.Spec
	ended := func(reason string) (portforward.Spec, error) { return none, &portforward.Ended{Reason: reason} }
	sharer, ok := s.auth.(SessionSharer)
	if !ok {
		return none, errors.New("server: the authenticator cannot share sessions")
	}
	data, err := sharer.Open(forwardAAD(r), r.Sealed)
	if err != nil {
		// Perhaps sealed with a key this replica does not have yet: refused,
		// not ended. It cannot be used and goes when it has been idle.
		return none, err
	}
	var b forwardBinding
	if json.Unmarshal(data, &b) != nil || b.User != r.User || b.SessionID != r.Session || b.Target != r.Target ||
		!b.Created.Equal(r.Created) || !b.Expires.Equal(r.Expires) || b.Account.Username != b.User || b.Account.Dev || b.Account.Cluster != b.Target.Cluster {
		return ended(portforward.ReasonSession)
	}
	session, alive, err := sharer.ResumeSession(b.Session)
	if err != nil || session != b.SessionID {
		return ended(portforward.ReasonSession)
	}
	current := func(res clusters.Resolved, err error) bool {
		return err == nil && res.Identity.Key() == b.Identity && s.clusters.CredentialsID(b.Target.Cluster) == b.Credentials
	}
	res, err := s.clusters.Resolve(b.Account)
	if !current(res, err) {
		// This replica may not have read the latest clusters and access tables.
		if rerr := s.clusters.Reload(ctx); rerr != nil {
			return none, rerr
		}
		res, err = s.clusters.Resolve(b.Account)
	}
	switch {
	case errors.Is(err, clusters.ErrNoAccess):
		return ended(portforward.ReasonAccess)
	case err != nil || s.clusters.CredentialsID(b.Target.Cluster) != b.Credentials:
		return ended(portforward.ReasonCluster)
	case res.Identity.Key() != b.Identity:
		return ended(portforward.ReasonAccess)
	}
	c, err := res.Factory.For(res.Identity)
	if err != nil {
		return ended(portforward.ReasonAccess)
	}
	return portforward.Spec{
		User: b.User, Session: b.SessionID, Target: b.Target, Expires: b.Expires, Aliases: slices.Clone(b.Aliases),
		Dial:   dialForward(c, b.Target),
		Check:  s.checkForward(b.Account, b.Identity, res.Factory, b.Target.Namespace, alive),
		Verify: verifyForward(c, b.Target, b.PodUID),
	}, nil
}
