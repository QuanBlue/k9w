package kube

import (
	"encoding/json"
	"errors"
	"slices"
	"sync"

	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
)

// Identity is who a request is made for. Every client is obtained through
// Factory.For(identity), so impersonation can be added without changing callers.
type Identity struct {
	Username string
	Groups   []string
	// Dev marks the local-kubeconfig identity: requests use the kubeconfig
	// user and nothing is impersonated.
	Dev bool
}

// DevIdentity is the identity used in dev mode.
func DevIdentity() Identity { return Identity{Username: "dev", Dev: true} }

// Key returns a stable key that distinguishes identities. Watches are shared
// only between subscribers with the same key.
func (id Identity) Key() string {
	g := slices.Clone(id.Groups)
	slices.Sort(g)
	// JSON encoding keeps the parts unambiguous whatever they contain.
	b, _ := json.Marshal(struct {
		Dev    bool     `json:"d"`
		User   string   `json:"u"`
		Groups []string `json:"g"`
	}{id.Dev, id.Username, g})
	return string(b)
}

// Factory hands out API clients per identity.
type Factory struct {
	base *rest.Config
	dev  bool

	once   sync.Once
	devCli *Client
	devErr error
}

// NewDevFactory builds a factory from a local kubeconfig. An empty path uses
// the client-go loading rules ($KUBECONFIG, then ~/.kube/config); an empty
// context uses the current context.
func NewDevFactory(path, context, userAgent string) (*Factory, error) {
	rules := clientcmd.NewDefaultClientConfigLoadingRules()
	if path != "" {
		rules.ExplicitPath = path
	}
	overrides := &clientcmd.ConfigOverrides{CurrentContext: context}
	cfg, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(rules, overrides).ClientConfig()
	if err != nil {
		return nil, err
	}
	cfg.UserAgent = userAgent
	// Watches are long-lived; per-request timeouts come from contexts.
	cfg.Timeout = 0
	return NewDevFactoryForConfig(cfg), nil
}

// NewDevFactoryForConfig builds a dev-mode factory from a ready rest.Config.
func NewDevFactoryForConfig(cfg *rest.Config) *Factory {
	return &Factory{base: cfg, dev: true}
}

// ErrNoImpersonation is returned when a client is requested for a user
// identity but impersonation is not available. Failing closed here means a
// bug can never fall back to the server's own credentials.
var ErrNoImpersonation = errors.New("kube: impersonated clients are not available in this build")

// For returns a client acting as id.
func (f *Factory) For(id Identity) (*Client, error) {
	if !f.dev || !id.Dev {
		return nil, ErrNoImpersonation
	}
	f.once.Do(func() { f.devCli, f.devErr = newClient(f.base) })
	return f.devCli, f.devErr
}

// Host returns the API server URL, for logging.
func (f *Factory) Host() string { return f.base.Host }
