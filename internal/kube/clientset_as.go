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
	return NewClientset(f.impersonatedConfig(user, id.Username, groups))
}
