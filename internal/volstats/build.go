package volstats

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"time"

	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"

	"github.com/QuanBlue/k9w/internal/kube"
)

// Setup is what New needs to reach the kubelets.
type Setup struct {
	Port     int
	Interval time.Duration
	// CAFile verifies the kubelet certificates; empty: the CA of Base.
	CAFile string
	// Insecure skips that verification. It is refused unless a dedicated token
	// (TokenFile or ServiceAccount) is used: the credentials of Base must never
	// cross an unverified connection.
	Insecure bool
	// TokenFile or ServiceAccount select a dedicated credential that can read
	// node statistics and nothing else. With neither, Base's credentials are used.
	TokenFile      string
	ServiceAccount string
	// Namespace is the namespace of ServiceAccount.
	Namespace string
	// Base holds the API server address and CA, and the credentials used when
	// there is no dedicated token (the kubeconfig, or the pod's ServiceAccount).
	Base *rest.Config
	// Own is a client with k9w's own credentials, used only to request tokens of
	// ServiceAccount (create on serviceaccounts/token of that one account).
	Own    kubernetes.Interface
	Logger *slog.Logger
	// Timeout bounds the request to one kubelet (default 10s).
	Timeout time.Duration
}

// New builds a poller for the kubelets of the cluster Base points at.
func New(s Setup) (*Poller, error) {
	if s.Base == nil {
		return nil, errors.New("volstats: no cluster credentials")
	}
	if s.Port < 1 || s.Port > 65535 {
		return nil, errors.New("volstats: invalid kubelet port")
	}
	if s.Timeout <= 0 {
		s.Timeout = 10 * time.Second
	}
	var tokens TokenSource
	switch {
	case s.TokenFile != "" && s.ServiceAccount != "":
		return nil, errors.New("volstats: token file and service account exclude each other")
	case s.TokenFile != "":
		tokens = FileToken(s.TokenFile)
	case s.ServiceAccount != "":
		if s.Own == nil || s.Namespace == "" {
			return nil, errors.New("volstats: a service account needs k9w's own client and namespace")
		}
		tokens = NewRequestedToken(s.Own, s.Namespace, s.ServiceAccount)
	}
	if s.Insecure && tokens == nil {
		return nil, errors.New("volstats: skipping TLS verification needs a dedicated token; the kubeconfig credentials are never sent over an unverified connection")
	}
	if s.Insecure && s.CAFile != "" {
		return nil, errors.New("volstats: skipping TLS verification and a CA file exclude each other")
	}

	var rt http.RoundTripper
	var nodeCfg *rest.Config
	if tokens != nil {
		pool, err := caPool(s.CAFile, s.Base)
		if err != nil {
			return nil, err
		}
		tr := &http.Transport{
			Proxy:                 nil, // the token is never sent through a proxy
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second}).DialContext,
			TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: pool, InsecureSkipVerify: s.Insecure}, //nolint:gosec // only with a dedicated stats-only token, see Setup.Insecure
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: s.Timeout,
			MaxIdleConnsPerHost:   1,
			IdleConnTimeout:       30 * time.Second,
		}
		rt = bearer{src: tokens, next: tr}
		nodeCfg = dedicatedAPIConfig(s.Base, tokens)
	} else {
		cfg := rest.CopyConfig(s.Base)
		// Verify against the CA only: not what the kubeconfig says about the API server.
		cfg.TLSClientConfig.Insecure = false
		cfg.TLSClientConfig.ServerName = ""
		if s.CAFile != "" {
			cfg.TLSClientConfig.CAFile, cfg.TLSClientConfig.CAData = s.CAFile, nil
		}
		cfg.Proxy = func(*http.Request) (*url.URL, error) { return nil, nil }
		cfg.Timeout = 0
		var err error
		if rt, err = rest.TransportFor(cfg); err != nil {
			return nil, fmt.Errorf("volstats: %w", err)
		}
		nodeCfg = rest.CopyConfig(s.Base)
	}
	nodeCfg.Timeout = 30 * time.Second
	cs, err := kube.NewClientset(nodeCfg)
	if err != nil {
		return nil, fmt.Errorf("volstats: %w", err)
	}
	return NewPoller(Options{
		Nodes:    ListNodes(cs),
		Kubelet:  NewKubelet(rt, s.Port, s.Timeout),
		Interval: s.Interval,
		Logger:   s.Logger,
	}), nil
}

// caPool returns the roots that verify the kubelets: the CA file, else the CA of
// the API server connection. Nil means the system roots.
func caPool(file string, base *rest.Config) (*x509.CertPool, error) {
	var pem []byte
	switch {
	case file != "":
		b, err := os.ReadFile(file)
		if err != nil {
			return nil, fmt.Errorf("volstats: CA file: %w", err)
		}
		pem = b
	case len(base.TLSClientConfig.CAData) > 0:
		pem = base.TLSClientConfig.CAData
	case base.TLSClientConfig.CAFile != "":
		b, err := os.ReadFile(base.TLSClientConfig.CAFile)
		if err != nil {
			return nil, fmt.Errorf("volstats: cluster CA: %w", err)
		}
		pem = b
	default:
		return nil, nil
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pem) {
		return nil, errors.New("volstats: the CA bundle has no certificate")
	}
	return pool, nil
}

// dedicatedAPIConfig is a client config for the API server that has the address
// and CA of base but none of its credentials: it authenticates with tokens only.
func dedicatedAPIConfig(base *rest.Config, tokens TokenSource) *rest.Config {
	return &rest.Config{
		Host:      base.Host,
		UserAgent: base.UserAgent,
		Proxy:     base.Proxy,
		TLSClientConfig: rest.TLSClientConfig{
			Insecure:   base.TLSClientConfig.Insecure,
			ServerName: base.TLSClientConfig.ServerName,
			CAFile:     base.TLSClientConfig.CAFile,
			CAData:     base.TLSClientConfig.CAData,
		},
		WrapTransport: func(rt http.RoundTripper) http.RoundTripper { return bearer{src: tokens, next: rt} },
	}
}
