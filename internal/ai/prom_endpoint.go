package ai

// PromEndpoint is the one Prometheus client of k9w for packages outside ai: the
// assistant's metrics tool, the right-sizing report and the per-cluster metrics
// sources of the admin console all go through it, so the address policy, the
// absence of redirects, the TLS settings, the body bound and the scrubbing of
// secrets from errors are the same everywhere. VictoriaMetrics speaks the same
// HTTP API (/api/v1/query), so it needs nothing else.

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
)

// PromSpec is a Prometheus-compatible server as another package describes it:
// the same fields as PrometheusDoc, plus the secret.
type PromSpec struct {
	// URL is the base URL up to (not including) /api/v1, with any path prefix
	// (for example http://vmselect:8481/select/0/prometheus).
	URL      string
	AuthType string // none, bearer or basic
	Username string
	// Secret is the bearer token or the basic password.
	Secret                string
	CAPEM                 string
	InsecureSkipTLSVerify bool
	Timeout               string
	// Filter is an optional PromQL label-matcher list (e.g. `cluster="prod"`)
	// injected into every query sent through this endpoint.
	Filter string
}

// ErrPromSpec is wrapped by the errors NewPromEndpoint returns for a spec that is
// wrong in itself.
var ErrPromSpec = errors.New("invalid metrics server")

// PromEndpoint queries one Prometheus-compatible server with one credential.
type PromEndpoint struct{ c *promClient }

// NewPromEndpoint validates spec and builds the client. pol is the address
// policy (nil: DefaultNetPolicy); hc replaces the HTTP client (tests).
func NewPromEndpoint(pol *netguard.Policy, spec PromSpec, hc *http.Client) (*PromEndpoint, error) {
	doc := &PrometheusDoc{
		URL: spec.URL, AuthType: spec.AuthType, Username: spec.Username, CAPEM: spec.CAPEM,
		InsecureSkipTLSVerify: spec.InsecureSkipTLSVerify, Timeout: spec.Timeout,
	}
	pc, err := doc.config()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", ErrPromSpec, trimConfigPrefix(err.Error()))
	}
	matchers, err := ParsePromFilter(spec.Filter)
	if err != nil {
		return nil, fmt.Errorf("%w: filter: %s", ErrPromSpec, err)
	}
	secret := spec.Secret
	if pc.Auth.Type != PromAuthNone {
		if secret, err = CleanKey(secret); err != nil {
			return nil, fmt.Errorf("%w: %s", ErrPromSpec, ErrInvalidKey)
		}
	} else {
		secret = ""
	}
	c, _ := newPromClient(pol, pc, secret, hc)
	c.filter = matchers
	return &PromEndpoint{c: c}, nil
}

func trimConfigPrefix(s string) string {
	const p = "ai config: metrics.prometheus: "
	if len(s) > len(p) && s[:len(p)] == p {
		return s[len(p):]
	}
	return s
}

// Query runs one instant query. Its errors are safe to show: they never hold the
// URL or the secret.
func (e *PromEndpoint) Query(ctx context.Context, expr string) ([]PromValue, error) {
	v, perr := e.c.query(ctx, expr)
	if perr != nil {
		return nil, perr
	}
	return v, nil
}

// PromKind is the short machine word of a failed call ("auth", "timeout",
// "network", "tls", "policy", ...), "" for an error that is not from a call.
func PromKind(err error) string {
	var pe *promError
	if errors.As(err, &pe) {
		return pe.Kind
	}
	return ""
}

// PromTestResult is the answer of a connection test.
type PromTestResult struct {
	OK      bool          `json:"ok"`
	Took    time.Duration `json:"-"`
	Version string        `json:"version,omitempty"`
	Error   string        `json:"error,omitempty"`
}

// Test asks for the build information, else runs vector(1).
func (e *PromEndpoint) Test(ctx context.Context) PromTestResult {
	ctx, cancel := context.WithTimeout(ctx, CheckTimeout)
	defer cancel()
	start := time.Now()
	version, perr := e.c.BuildInfo(ctx)
	if perr != nil {
		return PromTestResult{Error: perr.Msg}
	}
	return PromTestResult{OK: true, Took: time.Since(start), Version: version}
}

// PromEndpoint is the Prometheus of the assistant's configuration (the file, the
// chart or the admin console): the default of the primary cluster. nil when none
// is configured or its client cannot be built.
func (s *Service) PromEndpoint() *PromEndpoint {
	st := s.state()
	pc := st.cfg.Prom()
	if pc == nil {
		return nil
	}
	cl := s.promClient(st, pc)
	if cl == nil {
		return nil
	}
	return &PromEndpoint{c: cl}
}

// SetPromSource lets the metrics tool use, for a cluster, the endpoint f returns
// (nil: the assistant's own Prometheus applies, on the primary cluster only).
// f is asked on every use, so a changed source applies at once.
func (s *Service) SetPromSource(f func(cluster string) *PromEndpoint) {
	s.promStatusFor.Store(nil)
	if f == nil {
		s.promFor.Store(nil)
		return
	}
	s.promFor.Store(&f)
}

// SetPromSourceStatus is SetPromSource that also reports a reason when a
// cluster has a configured metrics source that cannot currently be built.
func (s *Service) SetPromSourceStatus(f func(cluster string) (*PromEndpoint, string)) {
	if f == nil {
		s.promStatusFor.Store(nil)
		s.promFor.Store(nil)
		return
	}
	s.promStatusFor.Store(&f)
	plain := func(cluster string) *PromEndpoint {
		ep, _ := f(cluster)
		return ep
	}
	s.promFor.Store(&plain)
}

// SetPromRawAllowed lets per-cluster deployment metrics configuration opt in to
// allowRawPromQL for k9w:super-admin.
func (s *Service) SetPromRawAllowed(f func(cluster string) bool) {
	if f == nil {
		s.promRawFor.Store(nil)
		return
	}
	s.promRawFor.Store(&f)
}

// CheckPromSpec validates a spec without its secret and returns it normalised
// (the URL without a trailing slash, the timeout spelled out).
func CheckPromSpec(spec PromSpec) (PromSpec, error) {
	doc := &PrometheusDoc{
		URL: spec.URL, AuthType: spec.AuthType, Username: spec.Username, CAPEM: spec.CAPEM,
		InsecureSkipTLSVerify: spec.InsecureSkipTLSVerify, Timeout: spec.Timeout,
	}
	pc, err := doc.config()
	if err != nil {
		return PromSpec{}, fmt.Errorf("%w: %s", ErrPromSpec, trimConfigPrefix(err.Error()))
	}
	matchers, err := ParsePromFilter(spec.Filter)
	if err != nil {
		return PromSpec{}, fmt.Errorf("%w: filter: %s", ErrPromSpec, err)
	}
	spec.URL, spec.AuthType, spec.Timeout = pc.URL, pc.Auth.Type, pc.Timeout
	spec.Filter = FormatPromMatchers(matchers)
	return spec, nil
}

// ID names the client: two endpoints with the same ID are the same server with
// the same credential. For cache keys.
func (e *PromEndpoint) ID() string { return fmt.Sprintf("%p", e.c) }

// PromDefaultInfo describes the Prometheus of the assistant's configuration, for
// the console: its URL and authentication type, never its secret. ok is false
// when there is none.
func (s *Service) PromDefaultInfo() (url, authType string, ok bool) {
	pc := s.state().cfg.Prom()
	if pc == nil {
		return "", "", false
	}
	return pc.URL, pc.Auth.Type, true
}
