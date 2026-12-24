package kube

import (
	"k8s.io/client-go/kubernetes"
)

// ClientsetFor returns a typed client that acts as id (impersonated, with the
// same rules and the same transport guard as For). It is for the few places
// where k9w asks the API server a question about a user, such as a
// SelfSubjectAccessReview; the user's data is read with For. A dev factory has
// no such client.
func (f *Factory) ClientsetFor(id Identity) (kubernetes.Interface, error) {
	if id.Dev || f.dev {
		return nil, ErrNoImpersonation
	}
	user, groups, err := f.check(id)
	if err != nil {
		return nil, err
	}
	return asInterface(NewClientset(f.impersonatedConfig(user, id.Username, groups)))
}

// ImpersonatedClient returns a fresh, uncached raw Client that acts as id
// (impersonated, with the same rules and the same transport guard as For).
// Unlike For, it never enters the per-identity client cache, so read-only
// probes across many synthetic identities (such as per-namespace access checks)
// do not evict live user clients. Dev and shared-identity factories have no
// such client.
func (f *Factory) ImpersonatedClient(id Identity) (*Client, error) {
	if id.Dev || f.dev || f.shared.Load() {
		return nil, ErrNoImpersonation
	}
	user, groups, err := f.check(id)
	if err != nil {
		return nil, err
	}
	return f.impersonated(user, id.Username, groups)
}
