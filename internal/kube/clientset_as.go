package kube

import (
	"net/http"
	"slices"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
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
	cfg := rest.CopyConfig(f.base)
	cfg.Impersonate = rest.ImpersonationConfig{UserName: user, Groups: groups}
	inner := cfg.WrapTransport
	cfg.WrapTransport = func(rt http.RoundTripper) http.RoundTripper {
		if inner != nil {
			rt = inner(rt)
		}
		return &impersonationGuard{next: rt, user: user, groups: slices.Clone(groups)}
	}
	return kubernetes.NewForConfig(cfg)
}
