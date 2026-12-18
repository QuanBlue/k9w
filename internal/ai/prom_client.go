package ai

// The HTTP side of the Prometheus source: one client per configuration, the
// range query the tool uses, the build-info probe of the admin console's test
// button. Nothing here builds PromQL (metrics.go does) or decides who may ask.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
)

// Bounds of one Prometheus answer.
const (
	maxPromBody = 8 << 20
	// maxPromPoints is the points one query may ask for (Prometheus itself
	// refuses more than 11000 per series).
	maxPromPoints = 1000
)

// promNoEndpointMsg is the message of an HTTP 404; alerts() tells it from other errors.
const promNoEndpointMsg = "the Prometheus server has no such endpoint (HTTP 404); check the URL and its path prefix"

// promClient talks to one Prometheus with one credential.
type promClient struct {
	base    string
	hc      *http.Client
	auth    string // the Authorization header value, "" for none
	timeout time.Duration
	secret  string // for scrubbing error text only
	filter  []PromMatcher
}

func (c *promClient) viaKubeProxy() bool {
	return strings.Contains(c.base, "/api/v1/namespaces/") && strings.Contains(c.base, "/proxy")
}

func (c *promClient) applyFilter(expr string) (string, *promError) {
	if len(c.filter) == 0 {
		return expr, nil
	}
	out, err := InjectPromFilter(expr, c.filter)
	if err != nil {
		return "", &promError{"bad_query", "cannot scope the PromQL query to this cluster: " + err.Error()}
	}
	return out, nil
}

func isKubeProxyForbiddenBody(body []byte) bool {
	var st struct {
		Kind   string `json:"kind"`
		Reason string `json:"reason"`
	}
	return json.Unmarshal(body, &st) == nil && st.Kind == "Status" && st.Reason == "Forbidden"
}

// newPromClient builds the client of p with its secret.
func newPromClient(pol *netguard.Policy, p *PrometheusConfig, secret string, hc *http.Client) (*promClient, error) {
	if hc == nil {
		var err error
		if hc, err = newPromHTTP(pol, p); err != nil {
			return nil, err
		}
	}
	timeout := p.timeout
	if timeout <= 0 {
		timeout = DefaultPromTimeout
	}
	return &promClient{base: strings.TrimRight(p.URL, "/"), hc: hc, auth: p.authHeader(secret), timeout: timeout, secret: secret}, nil
}

// promError is a failed call. Msg is safe to give to the model and to the
// admin: it never holds the URL, the secret or a response body beyond a short
// quote of the server's own error text.
type promError struct {
	// Kind is a short machine word: "policy", "timeout", "network", "tls",
	// "auth", "http", "bad_query", "protocol", "too_large", "unreachable".
	Kind string
	Msg  string
}

func (e *promError) Error() string { return e.Msg }

// promSeries is one series of a matrix result.
type promSeries struct {
	Labels map[string]string
	Points []promPoint
}

type promPoint struct {
	T int64 // unix seconds
	V float64
}

func (c *promClient) do(ctx context.Context, path string, q url.Values) ([]byte, *promError) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	u := c.base + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, &promError{"protocol", "the Prometheus URL is not valid"}
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "k9w")
	if c.auth != "" {
		req.Header.Set("Authorization", c.auth)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		return nil, c.transport(ctx, err)
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxPromBody+1))
	if err != nil {
		return nil, c.transport(ctx, err)
	}
	if len(body) > maxPromBody {
		return nil, &promError{"too_large", "the answer is larger than 8 MiB; ask for fewer series (a narrower selector or a shorter range)"}
	}
	switch {
	case resp.StatusCode >= 300 && resp.StatusCode < 400:
		return nil, &promError{"http", "the Prometheus server answered with a redirect, which k9w does not follow; configure its final URL"}
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		if resp.StatusCode == http.StatusForbidden && c.viaKubeProxy() {
			if isKubeProxyForbiddenBody(body) {
				return nil, &promError{"auth", "the target cluster API server refused the metrics service proxy (HTTP 403); re-apply the cluster RBAC manifest (rbac.yaml) so k9w may read services/proxy"}
			}
			return nil, &promError{"auth", "the target cluster API server or metrics server refused the request (HTTP 403); check the cluster RBAC manifest (services/proxy) and credentials"}
		}
		return nil, &promError{"auth", fmt.Sprintf("the Prometheus server refused the credentials (HTTP %d)", resp.StatusCode)}
	case resp.StatusCode == http.StatusNotFound:
		return nil, &promError{"http", promNoEndpointMsg}
	case resp.StatusCode == http.StatusTooManyRequests:
		return nil, &promError{"http", "the Prometheus server asks to slow down (HTTP 429)"}
	case resp.StatusCode >= 500 || resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity:
		// Prometheus explains a bad or too heavy query in its JSON error.
		var e struct {
			Error string `json:"error"`
		}
		_ = json.Unmarshal(body, &e)
		kind := "http"
		if resp.StatusCode == http.StatusBadRequest || resp.StatusCode == http.StatusUnprocessableEntity {
			kind = "bad_query"
		}
		msg := fmt.Sprintf("the Prometheus server answered HTTP %d", resp.StatusCode)
		if e.Error != "" {
			msg += ": " + c.scrub(clip(e.Error, 240))
		}
		return nil, &promError{kind, msg}
	case resp.StatusCode < 200 || resp.StatusCode > 299:
		return nil, &promError{"http", fmt.Sprintf("the Prometheus server answered HTTP %d", resp.StatusCode)}
	}
	return body, nil
}

func (c *promClient) scrub(s string) string {
	if c.auth != "" {
		s = strings.ReplaceAll(s, c.auth, "[redacted]")
		if _, tok, ok := strings.Cut(c.auth, " "); ok && tok != "" {
			s = strings.ReplaceAll(s, tok, "[redacted]")
		}
	}
	if c.secret != "" {
		s = strings.ReplaceAll(s, c.secret, "[redacted]")
	}
	return s
}

// transport phrases a failed round trip from its class alone.
func (c *promClient) transport(ctx context.Context, err error) *promError {
	var ne net.Error
	low := strings.ToLower(err.Error())
	switch {
	case netguard.IsBlocked(err):
		return &promError{"policy", "the address of the Prometheus server is refused by the network policy (SSRF protection); see --ai-allow-cidrs and --ai-deny-cidrs"}
	case errors.Is(ctx.Err(), context.DeadlineExceeded), errors.Is(err, context.DeadlineExceeded), errors.As(err, &ne) && ne.Timeout():
		return &promError{"timeout", fmt.Sprintf("the Prometheus server did not answer within %s", c.timeout)}
	case errors.Is(ctx.Err(), context.Canceled):
		return &promError{"cancelled", "cancelled"}
	case strings.Contains(low, "no such host"), strings.Contains(low, "server misbehaving"):
		return &promError{"network", "the host name of the Prometheus server does not resolve"}
	case strings.Contains(low, "connection refused"):
		return &promError{"network", "cannot reach the Prometheus server: connection refused"}
	case strings.Contains(low, "x509"), strings.Contains(low, "certificate"):
		return &promError{"tls", "the certificate of the Prometheus server is not trusted; add its CA in the configuration"}
	case strings.Contains(low, "tls"), strings.Contains(low, "server gave http response"):
		return &promError{"tls", "the TLS handshake with the Prometheus server failed; is the URL http or https?"}
	}
	return &promError{"unreachable", "cannot reach the Prometheus server"}
}

// envelope is the common shape of an answer of the HTTP API.
type promEnvelope struct {
	Status    string          `json:"status"`
	ErrorType string          `json:"errorType"`
	Error     string          `json:"error"`
	Data      json.RawMessage `json:"data"`
}

func (c *promClient) decode(body []byte) (json.RawMessage, *promError) {
	var env promEnvelope
	if json.Unmarshal(body, &env) != nil || env.Status == "" {
		return nil, &promError{"protocol", "the answer is not from a Prometheus HTTP API; check the URL"}
	}
	if env.Status != "success" {
		msg := "the Prometheus server reported an error"
		if env.ErrorType != "" {
			msg += " (" + clip(env.ErrorType, 40) + ")"
		}
		if env.Error != "" {
			msg += ": " + c.scrub(clip(env.Error, 240))
		}
		return nil, &promError{"bad_query", msg}
	}
	return env.Data, nil
}

// QueryRange runs expr over [start, end] with the given step and returns the
// matrix. A result that is not a matrix is an error.
func (c *promClient) QueryRange(ctx context.Context, expr string, start, end time.Time, step time.Duration) ([]promSeries, *promError) {
	if step <= 0 || end.Sub(start)/step > maxPromPoints {
		return nil, &promError{"bad_query", "the step is too small for the range"}
	}
	expr, perr := c.applyFilter(expr)
	if perr != nil {
		return nil, perr
	}
	q := url.Values{}
	q.Set("query", expr)
	q.Set("start", strconv.FormatInt(start.Unix(), 10))
	q.Set("end", strconv.FormatInt(end.Unix(), 10))
	q.Set("step", strconv.FormatInt(int64(step/time.Second), 10))
	body, perr := c.do(ctx, "/api/v1/query_range", q)
	if perr != nil {
		return nil, perr
	}
	data, perr := c.decode(body)
	if perr != nil {
		return nil, perr
	}
	var d struct {
		ResultType string `json:"resultType"`
		Result     []struct {
			Metric map[string]string `json:"metric"`
			Values [][2]any          `json:"values"`
		} `json:"result"`
	}
	if json.Unmarshal(data, &d) != nil || d.ResultType != "matrix" {
		return nil, &promError{"protocol", "the Prometheus server did not return a matrix"}
	}
	out := make([]promSeries, 0, len(d.Result))
	for _, r := range d.Result {
		s := promSeries{Labels: r.Metric}
		for _, v := range r.Values {
			ts, ok1 := v[0].(float64)
			vs, ok2 := v[1].(string)
			if !ok1 || !ok2 {
				continue
			}
			f, err := strconv.ParseFloat(vs, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				continue
			}
			s.Points = append(s.Points, promPoint{T: int64(ts), V: f})
		}
		out = append(out, s)
	}
	return out, nil
}

// BuildInfo asks for the server's version, for the admin console's test: the
// build-info endpoint, else a trivial query (not every compatible server has
// the first). The version is "" when only the query worked.
func (c *promClient) BuildInfo(ctx context.Context) (string, *promError) {
	body, perr := c.do(ctx, "/api/v1/status/buildinfo", nil)
	if perr == nil {
		if data, derr := c.decode(body); derr == nil {
			var d struct {
				Version string `json:"version"`
			}
			if json.Unmarshal(data, &d) == nil && printable(d.Version) && len(d.Version) <= 40 {
				return d.Version, nil
			}
			return "", nil
		}
	} else if perr.Kind != "http" && perr.Kind != "bad_query" {
		return "", perr
	}
	q := url.Values{}
	q.Set("query", "vector(1)")
	body, perr = c.do(ctx, "/api/v1/query", q)
	if perr != nil {
		return "", perr
	}
	if _, perr = c.decode(body); perr != nil {
		return "", perr
	}
	return "", nil
}
