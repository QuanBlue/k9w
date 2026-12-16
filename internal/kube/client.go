// Package kube talks to the Kubernetes API server: client construction and
// impersonation per identity, Table API list and watch, API discovery,
// objects, describe, logs and exec.
package kube

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"k8s.io/client-go/rest"
)

// DefaultReadTimeout bounds a single non-streaming API server request when the
// caller's context carries no deadline. It is a var so tests can shorten it.
var DefaultReadTimeout = 20 * time.Second

func withDefaultTimeout(ctx context.Context, d time.Duration) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return ctx, func() {}
	}
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, d)
}

// IsTimeout reports whether err indicates an API server request timed out
// (context deadline exceeded, net timeout, or HTTP 504 status from upstream).
func IsTimeout(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return true
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return true
	}
	if se, ok := AsStatus(err); ok && se.Code == http.StatusGatewayTimeout {
		return true
	}
	return false
}

// jsonMarshal is json.Marshal. The values k9w encodes for a request always
// encode; tests replace it to reach what happens when one does not.
var jsonMarshal = json.Marshal

// Client makes raw HTTP requests to the API server with the credentials of
// one identity. It is safe for concurrent use.
type Client struct {
	hc   *http.Client
	base *url.URL
	// cfg builds the exec transports; it carries the same identity as hc.
	cfg *rest.Config
	// readOnly marks a client made by ReadOnly: no writes, no exec.
	readOnly bool

	// Discovery is cached per client, and clients are per identity.
	discMu   sync.Mutex
	disc     []APIResource
	discAt   time.Time
	discTTL  time.Duration
	discCall *discCall

	// reqs keeps the latency and outcome of the recent requests, for the
	// cluster diagnostic (diag.go).
	reqs reqLog
}

func newClient(cfg *rest.Config) (*Client, error) {
	hc, err := HTTPClientFor(cfg)
	if err != nil {
		return nil, err
	}
	base, _, err := rest.DefaultServerUrlFor(cfg)
	if err != nil {
		return nil, err
	}
	return &Client{hc: hc, base: base, cfg: cfg, discTTL: DiscoveryTTL}, nil
}

// Selectors are optional label and field selectors, passed to the API
// server unchanged.
type Selectors struct {
	Label string
	Field string
}

func (s Selectors) apply(q url.Values) {
	if s.Label != "" {
		q.Set("labelSelector", s.Label)
	}
	if s.Field != "" {
		q.Set("fieldSelector", s.Field)
	}
}

// StatusError is an error response from the API server.
type StatusError struct {
	Code    int
	Reason  string
	Message string
	// Causes are the details.causes of the Status, when given.
	Causes []StatusCause
	// RetryAfter is how long the server asked to wait, when it did.
	RetryAfter time.Duration
}

// StatusCause is one entry of a Status's details.causes.
type StatusCause struct {
	Type    string `json:"reason"`
	Message string `json:"message"`
	Field   string `json:"field"`
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("kubernetes: %d %s: %s", e.Code, e.Reason, e.Message)
}

// AsStatus returns the StatusError in err's chain, if any.
func AsStatus(err error) (*StatusError, bool) {
	var se *StatusError
	ok := errors.As(err, &se)
	return se, ok
}

// GVR identifies a resource type.
type GVR struct {
	Group    string
	Version  string
	Resource string
}

func (g GVR) String() string {
	if g.Group == "" {
		return g.Version + "/" + g.Resource
	}
	return g.Group + "/" + g.Version + "/" + g.Resource
}

var (
	reGroup = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]*[a-z0-9])?$`)
	reName  = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)
)

// ParseGVR parses "group/version/resource", "version/resource" (core group)
// or "_/version/resource".
func ParseGVR(s string) (GVR, error) {
	parts := strings.Split(s, "/")
	var g GVR
	switch len(parts) {
	case 2:
		g = GVR{Version: parts[0], Resource: parts[1]}
	case 3:
		g = GVR{Group: parts[0], Version: parts[1], Resource: parts[2]}
		switch g.Group {
		case "_":
			g.Group = ""
		case "":
			return GVR{}, fmt.Errorf("invalid gvr %q", s)
		}
	default:
		return GVR{}, fmt.Errorf("invalid gvr %q", s)
	}
	if len(s) > 253 ||
		(g.Group != "" && !reGroup.MatchString(g.Group)) ||
		!reName.MatchString(g.Version) ||
		!reGroup.MatchString(g.Resource) {
		return GVR{}, fmt.Errorf("invalid gvr %q", s)
	}
	// "watch" and "proxy" are API server path verbs, not resources: as a
	// resource segment they turn a request into a different one (for example
	// /api/v1/watch/secrets), past every check keyed on the resource.
	if g.Resource == "watch" || g.Resource == "proxy" {
		return GVR{}, fmt.Errorf("invalid gvr %q", s)
	}
	return g, nil
}

// ValidNamespace reports whether ns is "" (all namespaces) or a valid name.
func ValidNamespace(ns string) bool {
	return ns == "" || (len(ns) <= 63 && reName.MatchString(ns))
}

// ValidName reports whether s is usable as an object name in a URL path.
// Names are not always DNS names (RBAC uses "system:..."), so only what
// could change the path or hide in logs is refused.
func ValidName(s string) bool {
	if s == "" || len(s) > 253 || s == "." || s == ".." {
		return false
	}
	for _, r := range s {
		if r <= ' ' || r == 0x7f || r == '/' || r == '%' || r == '\\' {
			return false
		}
	}
	return true
}

// ValidPodName reports whether s is a DNS subdomain, as pod names are.
func ValidPodName(s string) bool { return len(s) <= 253 && reGroup.MatchString(s) }

// ValidContainerName reports whether s is "" or a DNS label.
func ValidContainerName(s string) bool { return s == "" || (len(s) <= 63 && reName.MatchString(s)) }

// path returns the collection path for gvr in ns ("" = all namespaces).
func (g GVR) path(ns string) []string {
	var p []string
	if g.Group == "" {
		p = []string{"api", g.Version}
	} else {
		p = []string{"apis", g.Group, g.Version}
	}
	if ns != "" {
		p = append(p, "namespaces", ns)
	}
	return append(p, g.Resource)
}

const (
	acceptTable    = "application/json;as=Table;v=v1;g=meta.k8s.io,application/json"
	acceptMetaList = "application/json;as=PartialObjectMetadataList;v=v1;g=meta.k8s.io,application/json"

	maxErrorBody = 64 << 10
)

// get issues a GET and returns the response when the status is 2xx.
// Other statuses are converted to *StatusError.
func (c *Client) get(ctx context.Context, path []string, q url.Values, accept string) (*http.Response, error) {
	u := c.base.JoinPath(path...)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", accept)
	start := time.Now()
	resp, err := c.hc.Do(req)
	if q.Get("watch") == "" {
		c.reqs.record(start, resp, err, ctx)
	}
	if err != nil {
		return nil, err
	}
	if resp.StatusCode/100 != 2 {
		defer resp.Body.Close()
		return nil, statusFromBody(resp)
	}
	return resp, nil
}

func statusFromBody(resp *http.Response) error {
	var st struct {
		Code    int    `json:"code"`
		Reason  string `json:"reason"`
		Message string `json:"message"`
		Details struct {
			Causes            []StatusCause `json:"causes"`
			RetryAfterSeconds int32         `json:"retryAfterSeconds"`
		} `json:"details"`
	}
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	_ = json.Unmarshal(body, &st)
	e := &StatusError{Code: resp.StatusCode, Reason: st.Reason, Message: st.Message, Causes: st.Details.Causes}
	secs := int(st.Details.RetryAfterSeconds)
	if n, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil {
		secs = max(secs, n)
	}
	e.RetryAfter = time.Duration(max(secs, 0)) * time.Second
	if e.Reason == "" {
		e.Reason = strings.ReplaceAll(http.StatusText(resp.StatusCode), " ", "")
	}
	if e.Message == "" {
		e.Message = http.StatusText(resp.StatusCode)
	}
	return e
}

type cancelReadCloser struct {
	io.ReadCloser
	once   sync.Once
	cancel context.CancelFunc
}

func (r *cancelReadCloser) Close() error {
	err := r.ReadCloser.Close()
	r.once.Do(r.cancel)
	return err
}

// getStream issues a streaming GET (watch or logs) whose response headers must
// arrive within DefaultReadTimeout when ctx carries no deadline, without
// cancelling the open body once headers are received.
func (c *Client) getStream(ctx context.Context, path []string, q url.Values, accept string) (*http.Response, error) {
	if ctx == nil {
		return c.get(ctx, path, q, accept)
	}
	if _, ok := ctx.Deadline(); ok {
		return c.get(ctx, path, q, accept)
	}
	sctx, cancel := context.WithCancel(ctx)
	var (
		mu       sync.Mutex
		gotHdrs  bool
		timedOut bool
	)
	timer := time.AfterFunc(DefaultReadTimeout, func() {
		mu.Lock()
		if gotHdrs {
			mu.Unlock()
			return
		}
		timedOut = true
		mu.Unlock()
		cancel()
	})
	resp, err := c.get(sctx, path, q, accept)
	mu.Lock()
	gotHdrs = true
	wasTimeout := timedOut
	mu.Unlock()
	timer.Stop()
	if err != nil {
		cancel()
		if wasTimeout && ctx.Err() == nil {
			return nil, context.DeadlineExceeded
		}
		return nil, err
	}
	if wasTimeout {
		_ = resp.Body.Close()
		cancel()
		return nil, context.DeadlineExceeded
	}
	resp.Body = &cancelReadCloser{ReadCloser: resp.Body, cancel: cancel}
	return resp, nil
}

func getJSON(ctx context.Context, c *Client, path []string, q url.Values, accept string, v any) error {
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	resp, err := c.get(ctx, path, q, accept)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := json.NewDecoder(resp.Body).Decode(v); err != nil {
		return fmt.Errorf("decode %s: %w", strings.Join(path, "/"), err)
	}
	return nil
}

// getItems reads a list and calls each with the decoder positioned at every
// element of its "items", one at a time; each must decode exactly one value.
// The rest of the list (kind, metadata) is skipped. Decoding the whole list
// at once buffers all of it: for the metrics of 20,000 pods that was tens of
// MiB per poll and per user, most of the memory peak of the benchmark.
func getItems(ctx context.Context, c *Client, path []string, q url.Values, accept string, each func(*json.Decoder) error) error {
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	resp, err := c.get(ctx, path, q, accept)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if err := decodeItems(json.NewDecoder(resp.Body), each); err != nil {
		return fmt.Errorf("decode %s: %w", strings.Join(path, "/"), err)
	}
	return nil
}

func decodeItems(dec *json.Decoder, each func(*json.Decoder) error) error {
	if err := expectDelim(dec, '{'); err != nil {
		return err
	}
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			return err
		}
		if key, _ := t.(string); key != "items" {
			var skip json.RawMessage
			if err := dec.Decode(&skip); err != nil {
				return err
			}
			continue
		}
		t, err = dec.Token()
		if err != nil {
			return err
		}
		if t == nil { // "items": null
			continue
		}
		if d, ok := t.(json.Delim); !ok || d != '[' {
			return fmt.Errorf("items is not a list")
		}
		for dec.More() {
			if err := each(dec); err != nil {
				return err
			}
		}
		if _, err := dec.Token(); err != nil { // ']'
			return err
		}
	}
	return expectDelim(dec, '}')
}

func expectDelim(dec *json.Decoder, want json.Delim) error {
	t, err := dec.Token()
	if err != nil {
		return err
	}
	if d, ok := t.(json.Delim); !ok || d != want {
		return fmt.Errorf("want %q, got %v", want, t)
	}
	return nil
}

// Ready checks that the API server answers its readiness endpoint.
func (c *Client) Ready(ctx context.Context) error {
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	resp, err := c.get(ctx, []string{"readyz"}, nil, "text/plain")
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4<<10))
	return resp.Body.Close()
}

// CanList reports whether the identity may list gvr in ns ("" for a
// cluster-scoped resource or all namespaces): nil when the API server answers
// a one-item metadata list, its error (a *StatusError, 403 when refused) when
// not. The authorization is the API server's own, not a guess.
func (c *Client) CanList(ctx context.Context, gvr GVR, ns string) error {
	ctx, cancel := withDefaultTimeout(ctx, DefaultReadTimeout)
	defer cancel()
	resp, err := c.get(ctx, gvr.path(ns), url.Values{"limit": {"1"}}, acceptMetaList)
	if err != nil {
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10))
	return resp.Body.Close()
}

// Namespaces returns the names of all namespaces the identity can list.
func (c *Client) Namespaces(ctx context.Context) ([]string, error) {
	var names []string
	cont := ""
	for {
		var list struct {
			Metadata struct {
				Continue string `json:"continue"`
			} `json:"metadata"`
			Items []struct {
				Metadata struct {
					Name string `json:"name"`
				} `json:"metadata"`
			} `json:"items"`
		}
		q := url.Values{"limit": {"500"}}
		if cont != "" {
			q.Set("continue", cont)
		}
		if err := getJSON(ctx, c, []string{"api", "v1", "namespaces"}, q, acceptMetaList, &list); err != nil {
			return nil, err
		}
		for _, it := range list.Items {
			names = append(names, it.Metadata.Name)
		}
		cont = list.Metadata.Continue
		if cont == "" {
			return names, nil
		}
	}
}
