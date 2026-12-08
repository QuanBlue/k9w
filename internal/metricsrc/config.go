// Package metricsrc is the metrics source of each cluster: the Prometheus or
// VictoriaMetrics that the right-sizing report and the assistant's metrics tool
// read, as an admin sets it in Admin > Clusters.
//
// The primary cluster keeps the Prometheus of the deployment (the chart value
// ai.metrics.prometheus, which lives in the assistant's configuration) as its
// default; a source set here overrides it. A remote cluster has a source only
// when one is set here. The URL, the kind and the authentication are stored in
// the clusters store next to the clusters; the bearer token or basic password is
// sealed (AES-256-GCM under the key of the assistant's API keys), bound to the
// cluster and to the server it was entered for, and is write-only: no view,
// audit line or log line carries it.
package metricsrc

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/QuanBlue/k9w/internal/ai"
)

// Kinds of metrics server. All speak the Prometheus HTTP API; a VictoriaMetrics
// cluster serves it under /select/<tenant>/prometheus of its vmselect.
const (
	KindPrometheus     = "prometheus"
	KindVMSingle       = "victoriametrics-single"
	KindVMCluster      = "victoriametrics-cluster"
	DefaultVMTenant    = "0"
	maxTenantLen       = 21
	vmSelectPathPrefix = "/select/"
)

// Authentication types.
const (
	AuthNone   = "none"
	AuthBearer = "bearer"
	AuthBasic  = "basic"
)

// Errors. Compare with errors.Is.
var (
	// ErrInvalid is wrapped by the errors of a source that is wrong in itself.
	ErrInvalid = errors.New("invalid metrics source")
	// ErrNoStore: sources cannot be saved here (no clusters store).
	ErrNoStore = errors.New("metricsrc: there is no store for metrics sources")
	// ErrNoSource: nothing is configured for the cluster.
	ErrNoSource = errors.New("metricsrc: no metrics source for this cluster")
)

func invalidf(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, a...))
}

var tenantRE = regexp.MustCompile(`^[0-9]{1,10}(:[0-9]{1,10})?$`)

// Config is a metrics source as the console exchanges it: everything but the
// secret.
type Config struct {
	Kind string `json:"kind"`
	// URL is the base URL of the server: of the Prometheus, of the single-node
	// VictoriaMetrics, or of the vmselect of a VictoriaMetrics cluster (without
	// /select/...: the tenant adds it).
	URL string `json:"url"`
	// Tenant is "accountID" or "accountID:projectID" of a VictoriaMetrics
	// cluster ("0" when empty); it is empty for the other kinds.
	Tenant   string `json:"tenant,omitempty"`
	AuthType string `json:"authType"`
	Username string `json:"username,omitempty"`
	// CAPEM adds root certificates for an https URL. InsecureSkipTLSVerify
	// turns the certificate check off; it is false unless the admin says so.
	CAPEM                 string `json:"caPEM,omitempty"`
	InsecureSkipTLSVerify bool   `json:"insecureSkipTLSVerify"`
	// Timeout of one query, "10s" when empty; 1s to 60s.
	Timeout string `json:"timeout,omitempty"`
}

// normalize validates c and returns it with the defaults applied.
func (c Config) normalize() (Config, error) {
	switch c.Kind {
	case KindPrometheus, KindVMSingle:
		if c.Tenant != "" {
			return c, invalidf("tenant: only for %s", KindVMCluster)
		}
	case KindVMCluster:
		if c.Tenant == "" {
			c.Tenant = DefaultVMTenant
		}
		if len(c.Tenant) > maxTenantLen || !tenantRE.MatchString(c.Tenant) {
			return c, invalidf("tenant: an account id, or account:project, of digits")
		}
		if strings.Contains(c.URL, vmSelectPathPrefix) {
			return c, invalidf("url: give the address of the vmselect only; the tenant adds /select/%s/prometheus", c.Tenant)
		}
	case "":
		return c, invalidf("kind: required (%s, %s or %s)", KindPrometheus, KindVMSingle, KindVMCluster)
	default:
		return c, invalidf("kind: %q is not one of %s, %s, %s", clip(c.Kind, 40), KindPrometheus, KindVMSingle, KindVMCluster)
	}
	if c.AuthType == "" {
		c.AuthType = AuthNone
	}
	spec, err := ai.CheckPromSpec(c.spec(""))
	if err != nil {
		return c, fmt.Errorf("%w: %s", ErrInvalid, strings.TrimPrefix(err.Error(), ai.ErrPromSpec.Error()+": "))
	}
	// The URL is kept as the admin gave it, without a trailing slash; the tenant
	// path is added when the client is built.
	c.URL = c.cleanURL()
	c.Timeout = spec.Timeout
	return c, nil
}

func (c Config) cleanURL() string { return strings.TrimRight(strings.TrimSpace(c.URL), "/") }

func clip(s string, n int) string {
	if len(s) > n {
		return s[:n]
	}
	return s
}

// baseURL is the URL of the Prometheus API of the source, up to /api/v1.
func (c Config) baseURL() string {
	u := c.cleanURL()
	if c.Kind == KindVMCluster {
		tenant := c.Tenant
		if tenant == "" {
			tenant = DefaultVMTenant
		}
		return u + vmSelectPathPrefix + tenant + "/prometheus"
	}
	return u
}

// spec is the client's description of c with a secret.
func (c Config) spec(secret string) ai.PromSpec {
	return ai.PromSpec{
		URL: c.baseURL(), AuthType: c.AuthType, Username: c.Username, Secret: secret,
		CAPEM: c.CAPEM, InsecureSkipTLSVerify: c.InsecureSkipTLSVerify, Timeout: c.Timeout,
	}
}

// fingerprint says which server, with which trust, a secret was entered for: the
// whole configuration but the timeout. A secret is only ever sent where it was
// entered.
func (c Config) fingerprint() string {
	b, _ := json.Marshal([]any{c.Kind, strings.ToLower(c.baseURL()), c.AuthType, c.Username, strings.TrimSpace(c.CAPEM), c.InsecureSkipTLSVerify})
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:12])
}
