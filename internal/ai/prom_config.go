package ai

// The Prometheus metrics source of the assistant: its configuration (in the
// file given by --ai-config and in the document the admin console saves), the
// secret it authenticates with, and the HTTP client that reaches it. The query
// tool itself is metrics.go.

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
)

// Metrics sources of a Config. Only Prometheus (or a server that speaks its
// HTTP API: Thanos, VictoriaMetrics, Mimir) exists today.
type MetricsConfig struct {
	Prometheus *PrometheusConfig `json:"prometheus"`
}

// Authentication types of a Prometheus server.
const (
	PromAuthNone   = "none"
	PromAuthBearer = "bearer"
	PromAuthBasic  = "basic"
)

// Bounds of the Prometheus settings.
const (
	DefaultPromTimeout = 10 * time.Second
	minPromTimeout     = time.Second
	maxPromTimeout     = time.Minute
	maxPromURLLen      = 512
	maxCAPEMBytes      = 64 << 10
	maxUsernameLen     = 128
)

// PrometheusConfig is the Prometheus server the assistant may query. The
// secret (bearer token or basic password) is never a field of the document:
// the file names where to read it (SecretFile, SecretEnv), the admin console
// stores it sealed (Store, entry prom.secret).
type PrometheusConfig struct {
	// URL is the base URL, e.g. http://prometheus.monitoring:9090. http and
	// https only; the address it resolves to goes through the address policy
	// of the model providers (netguard), and no redirect is followed.
	URL  string         `json:"url"`
	Auth PrometheusAuth `json:"auth"`
	// CAFile (file only) or CAPEM: extra root certificates for an https URL.
	// A CAFile is read at load and shows as CAPEM afterwards.
	CAFile string `json:"caFile"`
	CAPEM  string `json:"caPEM"`
	// InsecureSkipTLSVerify turns the certificate check off. The admin console
	// warns about it.
	InsecureSkipTLSVerify bool `json:"insecureSkipTLSVerify"`
	// Timeout of one query, "10s" when empty; 1s to 60s.
	Timeout string `json:"timeout"`
	// AllowRawPromQL lets members of k9w:super-admin send their own PromQL through
	// the assistant. PromQL is not subject to Kubernetes RBAC: off by default.
	AllowRawPromQL bool `json:"allowRawPromQL"`

	secret  string
	timeout time.Duration
}

// PrometheusAuth says how k9w authenticates to Prometheus.
type PrometheusAuth struct {
	// Type is none (also when empty), bearer or basic.
	Type string `json:"type"`
	// Username is the user of basic authentication.
	Username string `json:"username"`
	// SecretFile and SecretEnv (file configuration only, mutually exclusive)
	// hold the bearer token, or the password of basic authentication.
	SecretFile string `json:"secretFile"`
	SecretEnv  string `json:"secretEnv"`
}

// PrometheusDoc is PrometheusConfig as the admin console exchanges it: no
// secret source, no file name.
type PrometheusDoc struct {
	URL                   string `json:"url"`
	AuthType              string `json:"authType"`
	Username              string `json:"username"`
	CAPEM                 string `json:"caPEM"`
	InsecureSkipTLSVerify bool   `json:"insecureSkipTLSVerify"`
	Timeout               string `json:"timeout"`
	AllowRawPromQL        bool   `json:"allowRawPromQL"`
}

// MetricsDoc is MetricsConfig in a ConfigDoc.
type MetricsDoc struct {
	Prometheus *PrometheusDoc `json:"prometheus"`
}

// Prom returns the configured Prometheus, nil when there is none.
func (c *Config) Prom() *PrometheusConfig {
	if c == nil {
		return nil
	}
	return c.Metrics.Prometheus
}

// check validates p and applies its defaults. It does not read files or the
// environment (resolve does).
func (p *PrometheusConfig) check() error {
	bad := func(format string, a ...any) error {
		return fmt.Errorf("ai config: metrics.prometheus: "+format, a...)
	}
	p.URL = strings.TrimSpace(p.URL)
	if p.URL == "" {
		return bad("url: required")
	}
	if len(p.URL) > maxPromURLLen {
		return bad("url: at most %d characters", maxPromURLLen)
	}
	if err := checkPromURL(p.URL); err != nil {
		return bad("url: %s", err)
	}
	p.URL = strings.TrimRight(p.URL, "/")
	switch p.Auth.Type {
	case "":
		p.Auth.Type = PromAuthNone
	case PromAuthNone, PromAuthBearer, PromAuthBasic:
	default:
		return bad("auth.type: %q is not one of none, bearer, basic", p.Auth.Type)
	}
	if p.Auth.Type == PromAuthBasic {
		u := p.Auth.Username
		if u == "" || len(u) > maxUsernameLen || !printable(u) || strings.Contains(u, ":") {
			return bad("auth.username: required for basic authentication, at most %d printable characters, no ':'", maxUsernameLen)
		}
	} else if p.Auth.Username != "" {
		return bad("auth.username: only for basic authentication")
	}
	if p.Auth.Type == PromAuthNone && (p.Auth.SecretFile != "" || p.Auth.SecretEnv != "") {
		return bad("auth.secretFile and auth.secretEnv need auth.type bearer or basic")
	}
	if p.Auth.SecretFile != "" && p.Auth.SecretEnv != "" {
		return bad("auth.secretFile and auth.secretEnv exclude each other")
	}
	if len(p.CAPEM) > maxCAPEMBytes {
		return bad("caPEM: larger than %d bytes", maxCAPEMBytes)
	}
	if p.CAFile != "" && p.CAPEM != "" {
		return bad("caFile and caPEM exclude each other")
	}
	if p.CAPEM != "" {
		if !x509.NewCertPool().AppendCertsFromPEM([]byte(p.CAPEM)) {
			return bad("caPEM: no PEM certificate found")
		}
	}
	p.timeout = DefaultPromTimeout
	if p.Timeout != "" {
		d, err := time.ParseDuration(p.Timeout)
		if err != nil || d < minPromTimeout || d > maxPromTimeout {
			return bad("timeout: a duration from 1s to 60s, such as 10s")
		}
		p.timeout = d
	}
	p.Timeout = p.timeout.String()
	return nil
}

// checkPromURL requires an absolute http or https URL with a host and no
// credentials, query or fragment.
func checkPromURL(s string) error {
	if strings.ContainsAny(s, "?#") {
		return errors.New("must not have a query or fragment")
	}
	u, err := url.Parse(s)
	if err != nil {
		return errors.New("not a valid URL")
	}
	if u.Host == "" || u.Hostname() == "" {
		return errors.New("missing host")
	}
	if u.User != nil {
		return errors.New("must not contain credentials")
	}
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || u.Opaque != "" {
		return errors.New("must not have a query or fragment")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("scheme must be http or https")
	}
	return nil
}

// resolve reads the CA file and the secret named by the file configuration.
func (p *PrometheusConfig) resolve(getenv func(string) string, readFile func(string) ([]byte, error)) error {
	name := "ai config: metrics.prometheus"
	if p.CAFile != "" {
		b, err := readFile(p.CAFile)
		if err != nil {
			return fmt.Errorf("%s: caFile: cannot read %s: %w", name, p.CAFile, unwrapPath(err))
		}
		if len(b) > maxCAPEMBytes {
			return fmt.Errorf("%s: caFile: %s is larger than %d bytes", name, p.CAFile, maxCAPEMBytes)
		}
		p.CAPEM, p.CAFile = string(b), ""
		if !x509.NewCertPool().AppendCertsFromPEM(b) {
			return fmt.Errorf("%s: caFile: no PEM certificate found", name)
		}
	}
	switch {
	case p.Auth.SecretFile != "":
		b, err := readFile(p.Auth.SecretFile)
		if err != nil {
			return fmt.Errorf("%s: auth.secretFile: cannot read %s: %w", name, p.Auth.SecretFile, unwrapPath(err))
		}
		if len(b) > maxKeyFileBytes {
			return fmt.Errorf("%s: auth.secretFile: %s is larger than %d bytes", name, p.Auth.SecretFile, maxKeyFileBytes)
		}
		p.secret = strings.TrimSpace(string(b))
		if p.secret == "" {
			return fmt.Errorf("%s: auth.secretFile: %s is empty", name, p.Auth.SecretFile)
		}
	case p.Auth.SecretEnv != "":
		p.secret = strings.TrimSpace(getenv(p.Auth.SecretEnv))
		if p.secret == "" {
			return fmt.Errorf("%s: auth.secretEnv: environment variable %s is empty or unset", name, p.Auth.SecretEnv)
		}
	case p.Auth.Type != PromAuthNone:
		return fmt.Errorf("%s: auth.secretFile or auth.secretEnv is required for auth.type %s", name, p.Auth.Type)
	}
	if p.secret != "" && !validKey(p.secret) {
		return fmt.Errorf("%s: the secret must be 1 to %d printable ASCII characters", name, MaxKeyLen)
	}
	p.Auth.SecretFile, p.Auth.SecretEnv = "", ""
	return nil
}

// Doc is p as the admin console shows it.
func (p *PrometheusConfig) Doc() *PrometheusDoc {
	if p == nil {
		return nil
	}
	return &PrometheusDoc{
		URL: p.URL, AuthType: p.Auth.Type, Username: p.Auth.Username, CAPEM: p.CAPEM,
		InsecureSkipTLSVerify: p.InsecureSkipTLSVerify, Timeout: p.Timeout, AllowRawPromQL: p.AllowRawPromQL,
	}
}

// config validates d and returns the configuration it describes.
func (d *PrometheusDoc) config() (*PrometheusConfig, error) {
	if d == nil {
		return nil, nil
	}
	p := &PrometheusConfig{
		URL: d.URL, Auth: PrometheusAuth{Type: d.AuthType, Username: d.Username}, CAPEM: d.CAPEM,
		InsecureSkipTLSVerify: d.InsecureSkipTLSVerify, Timeout: d.Timeout, AllowRawPromQL: d.AllowRawPromQL,
	}
	if err := p.check(); err != nil {
		return nil, err
	}
	return p, nil
}

// promFP is the fingerprint of the server a stored secret was entered for:
// URL, authentication type and user name, and how the connection is trusted
// (the extra CA and the certificate check). A secret is only ever sent where it
// was entered, and to whoever the entry trusted.
func promFP(p *PrometheusConfig) string {
	if p == nil {
		return ""
	}
	h := sha256.Sum256([]byte(p.Auth.Username + "\x00" + strings.TrimSpace(p.CAPEM) + "\x00" + fmt.Sprint(p.InsecureSkipTLSVerify)))
	return bindFP("prometheus", strings.ToLower(p.URL), false) + "/" + p.Auth.Type + "/" + hex.EncodeToString(h[:8])
}

// promDocFP is promFP of a document.
func promDocFP(d *PrometheusDoc) string {
	if d == nil {
		return ""
	}
	c, err := d.config()
	if err != nil || c == nil {
		return ""
	}
	return promFP(c)
}

// authHeader returns the Authorization header value, "" for none.
func (p *PrometheusConfig) authHeader(secret string) string {
	switch p.Auth.Type {
	case PromAuthBearer:
		if secret != "" {
			return "Bearer " + secret
		}
	case PromAuthBasic:
		if secret != "" {
			r := http.Request{Header: http.Header{}}
			r.SetBasicAuth(p.Auth.Username, secret)
			return r.Header.Get("Authorization")
		}
	}
	return ""
}

// systemCertPool loads the system roots; a variable so that a test can fail it.
var systemCertPool = x509.SystemCertPool

// newPromHTTP is the client of a Prometheus: every connection goes through the
// address policy pol (nil: DefaultNetPolicy), on the address that is dialed; no
// redirect is followed; the certificate check uses the system roots plus
// p.CAPEM unless it is switched off.
func newPromHTTP(pol *netguard.Policy, p *PrometheusConfig) (*http.Client, error) {
	if pol == nil {
		pol = DefaultNetPolicy()
	}
	tc := &tls.Config{MinVersion: tls.VersionTLS12, InsecureSkipVerify: p.InsecureSkipTLSVerify} //nolint:gosec // an admin's explicit, warned choice
	if p.CAPEM != "" {
		pool, err := systemCertPool()
		if err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
		if !pool.AppendCertsFromPEM([]byte(p.CAPEM)) {
			return nil, errors.New("the CA certificate is not valid PEM")
		}
		tc.RootCAs = pool
	}
	return noRedirects(&http.Client{Transport: &http.Transport{
		Proxy:                 pol.GuardProxy(http.ProxyFromEnvironment),
		DialContext:           pol.DialContext,
		TLSClientConfig:       tc,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: p.timeout,
		IdleConnTimeout:       90 * time.Second,
		MaxIdleConnsPerHost:   4,
		ForceAttemptHTTP2:     true,
	}}), nil
}
