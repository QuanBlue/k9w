package clusters

import (
	"errors"
	"net/http"
)

// ServiceProxyClient returns an HTTP client and API server service-proxy base
// URL targeting namespace/serviceSeg (+ optional subPath) on cluster id using
// k9w's own read-only cluster credentials. It refuses to run before the cluster
// factory is ready or if id is unknown / home.
func (r *Registry) ServiceProxyClient(id, namespace, serviceSeg, subPath string) (*http.Client, string, error) {
	if r == nil || id == "" || id == DefaultID {
		return nil, "", ErrUnknown
	}
	f, err := r.FactoryByID(id)
	if err != nil {
		return nil, "", err
	}
	c, err := f.OwnClient()
	if err != nil {
		return nil, "", err
	}
	hc, base, err := c.ProxyHTTPClient(namespace, serviceSeg, subPath)
	if err != nil {
		return nil, "", errors.New("clusters: cannot build service proxy client: " + err.Error())
	}
	return hc, base, nil
}
