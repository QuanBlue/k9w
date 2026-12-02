package kube

import (
	"net/http"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

// An API server never needs to redirect k9w. A redirect is not followed by any
// client k9w builds: following it would send the bearer token, the client
// certificate's identity and the Impersonate-* headers to the new address,
// over plain http too. The 3xx answer comes back as it is and is an error for
// the caller (a non-2xx status).

// refuseRedirect is the CheckRedirect of every client k9w builds.
func refuseRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

// HTTPClientFor is rest.HTTPClientFor with redirects refused.
func HTTPClientFor(cfg *rest.Config) (*http.Client, error) {
	hc, err := rest.HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}
	// A copy: rest.HTTPClientFor may return the shared http.DefaultClient.
	c := *hc
	c.CheckRedirect = refuseRedirect
	return &c, nil
}

// NewClientset is kubernetes.NewForConfig with redirects refused.
func NewClientset(cfg *rest.Config) (*kubernetes.Clientset, error) {
	hc, err := HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}
	return kubernetes.NewForConfigAndClient(cfg, hc)
}
