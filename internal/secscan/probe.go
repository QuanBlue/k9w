package secscan

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuanBlue/k9w/internal/netguard"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

const (
	maxProbeBytes = 8 << 10
	probeTimeout  = 3 * time.Second
)

type probeSpec struct {
	rule, suffix, fingerprint, title string
	actuator                         bool
}

var probeSpecs = []probeSpec{
	{"actuator-index", "", "actuator-links", "Spring Boot management menu open without a login", true},
	{"actuator-env", "/env", "actuator-property-sources", "Application settings (Actuator env) readable without a login", true},
	{"actuator-configprops", "/configprops", "actuator-contexts", "Component settings (Actuator configprops) readable without a login", true},
	{"actuator-mappings", "/mappings", "actuator-contexts", "List of all web paths (Actuator mappings) readable without a login", true},
	{"actuator-gateway-routes", "/gateway/routes", "actuator-route-list", "Gateway route list readable without a login", true},
	{"openapi", "/v3/api-docs", "openapi", "API documentation (OpenAPI) readable without a login", false},
	{"openapi", "/v2/api-docs", "openapi", "API documentation (OpenAPI) readable without a login", false},
	{"swagger", "/swagger-ui/index.html", "swagger-ui", "Swagger UI (try-the-API page) open without a login", false},
	{"swagger", "/swagger-ui.html", "swagger-ui", "Swagger UI (try-the-API page) open without a login", false},
	{"git-head", "/.git/HEAD", "git-head", "Source code folder (.git) downloadable", false},
	{"dotenv", "/.env", "dotenv", "Environment file (.env) downloadable", false},
	{"pprof", "/debug/pprof/", "go-pprof-index", "Go profiler (pprof) open without a login", false},
	{"metrics", "/metrics", "prometheus", "Prometheus metrics readable without a login", false},
	{"jolokia", "/jolokia/version", "jolokia", "Java management (Jolokia) open without a login", false},
	{"jolokia", "/jolokia", "jolokia", "Java management (Jolokia) open without a login", false},
	{"rabbitmq-console", "/api/overview", "rabbitmq-management", "RabbitMQ management answers without a login", false},
	{"h2-console", "/h2-console/", "h2-console", "H2 database console open", false},
	{"h2-console", "/h2-console", "h2-console", "H2 database console open", false},
}

var indexOnly = []struct{ name, rule, title string }{
	{"heapdump", "actuator-heapdump", "Spring Boot heap dump listed"},
	{"threaddump", "actuator-threaddump", "Spring Boot thread dump listed"},
	{"logfile", "actuator-logfile", "Spring Boot log file listed"},
	{"shutdown", "actuator-shutdown", "Spring Boot shutdown listed"},
	{"restart", "actuator-restart", "Spring Boot restart listed"},
	{"refresh", "actuator-refresh", "Spring Boot refresh listed"},
}

var (
	dnsPattern      = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9.-]*[a-z0-9])?$`)
	nameSegment     = regexp.MustCompile(`^[A-Za-z0-9_~-][A-Za-z0-9_.~-]*$`)
	controlPattern  = regexp.MustCompile(`^/k9w-control-[a-f0-9]{32}$`)
	errUnsafeTarget = errors.New("secscan: probe target is outside the allowed inventory or paths")
	errProbeFailed  = errors.New("secscan: the endpoint did not answer the probe")
)

func dnsName(s string) bool {
	if len(s) > 253 || !dnsPattern.MatchString(s) {
		return false
	}
	for _, part := range strings.Split(s, ".") {
		if len(part) == 0 || len(part) > 63 || strings.HasPrefix(part, "-") || strings.HasSuffix(part, "-") {
			return false
		}
	}
	return true
}

func safePrefix(p string) bool {
	if p == "" {
		return true
	}
	if p == "/" {
		return false
	}
	if !strings.HasPrefix(p, "/") || len(p) > 256 {
		return false
	}
	for _, s := range strings.Split(p[1:], "/") {
		if !nameSegment.MatchString(s) || strings.HasSuffix(s, ".") || strings.Contains(s, "..") {
			return false
		}
		for _, banned := range indexOnly {
			if strings.EqualFold(s, banned.name) {
				return false
			}
		}
	}
	return true
}

var routedPathPattern = regexp.MustCompile(`^/(?:[A-Za-z0-9_.~-]+/)*[A-Za-z0-9_.~-]*$`)

func routablePath(p string) bool {
	if len(p) > 512 || !routedPathPattern.MatchString(p) {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if part == "." || part == ".." {
			return false
		}
	}
	return true
}

func safePath(p string) bool { return p == "/" || (p != "" && safePrefix(p)) }

type probeScopeKey struct{}

type probePlan struct {
	target                      Target
	workload                    ObjectRef
	backendPort                 int
	apiAddrs                    map[netip.Addr]bool
	base, actuatorBase, control string
	portName                    string
	proxySafe                   bool
	// gateways forward some paths of this port to other services.
	gateways      []springConfig
	readEndpoints func(context.Context) bool

	// Scan issues the control and then probes the same target serially.
	// Guard this in case a caller shares a scoped context between goroutines.
	mu             sync.Mutex
	controlDone    bool
	controlMatches uint32
}

func (p *probePlan) path(spec probeSpec) string {
	base := p.base
	if spec.actuator {
		base = p.actuatorBase
	}
	pth := base + spec.suffix
	if pth == "" {
		return "/"
	}
	return pth
}

func (p *probePlan) allow(t Target) (int, bool) {
	if t.Namespace != p.target.Namespace || t.Service != p.target.Service || t.Port != p.target.Port ||
		t.TLS != p.target.TLS || !slices.Equal(t.Addrs, p.target.Addrs) ||
		!dnsName(t.Namespace) || !dnsName(t.Service) || !validPort(t.Port) ||
		(namespaced{t.Namespace, t.Service}) == apiService ||
		!safePrefix(p.base) || !safePrefix(p.actuatorBase) {
		return 0, false
	}
	if !p.forwardsSafely(t.Path) {
		return 0, false
	}
	if t.Path == p.control && controlPattern.MatchString(t.Path) {
		return -1, true
	}
	for n, spec := range probeSpecs {
		if t.Path == p.path(spec) {
			return n, true
		}
	}
	return 0, false
}

// forwardsSafely says whether every gateway behind the port would pass the path
// on, if at all, to a known path that is not one of the never requested ones.
func (p *probePlan) forwardsSafely(path string) bool {
	return !slices.ContainsFunc(p.gateways, func(cfg springConfig) bool { return !cfg.forwardsSafely(path) })
}

func (c springConfig) forwardsSafely(path string) bool {
	if c.unknown {
		return false
	}
	for _, r := range c.routes {
		if !slices.ContainsFunc(r.paths, func(m pathMatch) bool { return m.matches(path) }) {
			continue
		}
		dest, ok := path, true
		for _, f := range r.filters {
			if dest, ok = f.forward(dest); !ok {
				return false
			}
		}
		for _, item := range indexOnly {
			if strings.Contains(strings.ToLower(dest), item.name) {
				return false
			}
		}
	}
	return true
}

// ProxyGetter performs one authenticated GET to the configured Kubernetes API.
// It must not follow redirects and must read at most maxBytes of the answer.
// Return HTTP status for workload responses. Return a Kubernetes Forbidden error
// when the API denies access to services/proxy.
type ProxyGetter interface {
	Get(ctx context.Context, path string, maxBytes int) (status int, body []byte, err error)
}

type guardedProber struct {
	policy    netguard.Policy
	proxy     ProxyGetter
	isProxy   bool
	active    chan struct{}
	mu        sync.Mutex
	next      map[ObjectRef]time.Time
	lastSweep time.Time
}

// NewDirectProber probes the freshly inventoried Pod IPs supplied by Scan.
// Pass the cluster API IPs in policy.Own. Scan also blocks the API Service IPs.
func NewDirectProber(policy netguard.Policy) Prober {
	// Overrides for other clients cannot authorize probe traffic.
	policy.Allow = nil
	policy.AllowLoopback = false
	policy.AllowFlag = netguard.NoOption
	policy.Own = slices.Clone(policy.Own)
	policy.Deny = slices.Clone(policy.Deny)
	return &guardedProber{policy: policy, active: make(chan struct{}, 4), next: make(map[ObjectRef]time.Time)}
}

// NewProxyProber probes an inventoried service port through services/proxy.
func NewProxyProber(getter ProxyGetter) Prober {
	return &guardedProber{proxy: getter, isProxy: true, active: make(chan struct{}, 4), next: make(map[ObjectRef]time.Time)}
}

func (p *guardedProber) Probe(ctx context.Context, t Target) (Observation, error) {
	plan, ok := ctx.Value(probeScopeKey{}).(*probePlan)
	if !ok || len(t.Addrs) == 0 {
		return Observation{}, errUnsafeTarget
	}
	slot, ok := plan.allow(t)
	if !ok {
		return Observation{}, errUnsafeTarget
	}
	addr, valid := p.allowedAddress(t.Addrs, plan.apiAddrs)
	if !valid {
		return Observation{}, errUnsafeTarget
	}

	plan.mu.Lock()
	defer plan.mu.Unlock()
	if (slot < 0) == plan.controlDone {
		return Observation{}, errUnsafeTarget
	}
	if p.isProxy && (p.proxy == nil || !plan.proxySafe || plan.readEndpoints == nil || !plan.readEndpoints(ctx)) {
		return Observation{}, ErrNotProbed
	}
	select {
	case p.active <- struct{}{}:
		defer func() { <-p.active }()
	case <-ctx.Done():
		return Observation{}, ctx.Err()
	}
	if err := p.wait(ctx, plan.workload); err != nil {
		return Observation{}, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	scheme := "http"
	if t.TLS {
		scheme = "https"
	}
	var status int
	var data []byte
	var err error
	if p.isProxy {
		path := coreAPI + "namespaces/" + t.Namespace + "/services/" + scheme + ":" + t.Service + ":" + strconv.Itoa(t.Port) + "/proxy" + t.Path
		status, data, err = p.proxy.Get(requestCtx, path, maxProbeBytes)
		if len(data) > maxProbeBytes {
			data = data[:maxProbeBytes]
		}
		if apierrors.IsForbidden(err) || proxyDenied(status, data) {
			return Observation{}, ErrNotProbed
		}
	} else {
		status, data, err = p.direct(requestCtx, scheme, addr, plan.backendPort, t.Path)
	}
	if err != nil {
		return Observation{}, errProbeFailed
	}
	observation := Observation{Status: status}
	if slot < 0 {
		plan.controlDone = true
		if status == http.StatusOK {
			for n, spec := range probeSpecs {
				if matched, _ := fingerprint(spec.fingerprint, data); matched {
					plan.controlMatches |= 1 << n
				}
			}
		}
		return observation, nil
	}
	if status != http.StatusOK || plan.controlMatches&(1<<slot) != 0 {
		return observation, nil
	}
	spec := probeSpecs[slot]
	if matched, links := fingerprint(spec.fingerprint, data); matched {
		observation.Fingerprint, observation.Links = spec.fingerprint, links
	}
	return observation, nil
}

func (p *guardedProber) allowedAddress(addrs []string, apiAddrs map[netip.Addr]bool) (string, bool) {
	first := ""
	for _, raw := range addrs {
		addr, ok := parseIP(raw)
		embedded, hasEmbedded := netguard.Embedded(addr)
		if !ok || apiAddrs[addr] || addr.IsLoopback() ||
			(hasEmbedded && (apiAddrs[embedded] || embedded.IsLoopback())) || p.policy.Check(addr) != nil {
			return "", false
		}
		if first == "" {
			first = addr.String()
		}
	}
	return first, first != ""
}

func (p *guardedProber) wait(ctx context.Context, workload ObjectRef) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		now := time.Now()
		p.mu.Lock()
		if now.Sub(p.lastSweep) > time.Minute {
			for key, next := range p.next {
				if next.Before(now) {
					delete(p.next, key)
				}
			}
			p.lastSweep = now
		}
		delay := p.next[workload].Sub(now)
		if delay <= 0 {
			p.next[workload] = now.Add(time.Second / 5)
			p.mu.Unlock()
			return nil
		}
		p.mu.Unlock()
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		}
	}
}

func (p *guardedProber) direct(ctx context.Context, scheme, addr string, port int, path string) (int, []byte, error) {
	if !validPort(port) {
		return 0, nil, errUnsafeTarget
	}
	host := net.JoinHostPort(addr, strconv.Itoa(port))
	transport := &http.Transport{
		DisableKeepAlives:  true,
		DisableCompression: true,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			if address != host {
				return nil, errUnsafeTarget
			}
			return p.policy.DialContext(ctx, network, address)
		},
		// The endpoint was selected by IP. The certificate does not authorize
		// this connection, and the request carries no workload credentials.
		TLSClientConfig:        &tls.Config{InsecureSkipVerify: true}, //nolint:gosec
		MaxResponseHeaderBytes: 16 << 10,
	}
	client := &http.Client{Transport: transport, Timeout: probeTimeout, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	u := url.URL{Scheme: scheme, Host: host, Path: path}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return 0, nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxProbeBytes))
	return resp.StatusCode, data, err
}

func proxyDenied(status int, data []byte) bool {
	if status != http.StatusForbidden {
		return false
	}
	var reply struct {
		Kind, Reason string
		Details      struct{ Kind string }
	}
	return json.Unmarshal(data, &reply) == nil && reply.Kind == "Status" && reply.Reason == "Forbidden" && reply.Details.Kind == "services"
}

var (
	gitHead          = regexp.MustCompile(`^(ref: refs/(heads|tags)/[A-Za-z0-9_./-]+|[0-9a-f]{40}|[0-9a-f]{64})$`)
	dotenvLine       = regexp.MustCompile(`^(?:export[ \t]+)?[A-Za-z_][A-Za-z0-9_]*[ \t]*=`)
	prometheusType   = regexp.MustCompile(`(?m)^# (?:HELP|TYPE) [A-Za-z_:][A-Za-z0-9_:]* [^\r\n]+`)
	prometheusSample = regexp.MustCompile(`(?m)^[A-Za-z_:][A-Za-z0-9_:]*(?:\{[^\n]*\})? [+-]?(?:[0-9]|Inf|NaN)`)
)

func fingerprint(name string, data []byte) (bool, []string) {
	content := bytes.TrimSpace(data)
	if len(content) == 0 {
		return false, nil
	}
	switch name {
	case "git-head":
		return gitHead.Match(content), nil
	case "dotenv":
		n := 0
		for line := range bytes.SplitSeq(content, []byte("\n")) {
			line = bytes.TrimSpace(line)
			if len(line) == 0 || line[0] == '#' {
				continue
			}
			if !dotenvLine.Match(line) {
				return false, nil
			}
			n++
		}
		return n >= 2, nil
	case "prometheus":
		return prometheusType.Match(content) && prometheusSample.Match(content), nil
	case "swagger-ui":
		return bytes.Contains(content, []byte("SwaggerUIBundle")) && bytes.Contains(content, []byte("swagger-ui")), nil
	case "go-pprof-index":
		return bytes.Contains(content, []byte("/debug/pprof/")) && bytes.Contains(content, []byte("Types of profiles available")), nil
	case "h2-console":
		return bytes.Contains(content, []byte("H2 Console")) && (bytes.Contains(content, []byte("login.do")) || bytes.Contains(content, []byte("login.jsp"))), nil
	}
	if content[0] != '{' && content[0] != '[' {
		return false, nil
	}
	if name == "rabbitmq-management" {
		var overview struct{ RabbitMQ, Management string }
		// Keep only the field names when identifying the shape.
		var body map[string]json.RawMessage
		if json.Unmarshal(content, &body) != nil {
			return false, nil
		}
		return json.Unmarshal(body["rabbitmq_version"], &overview.RabbitMQ) == nil && overview.RabbitMQ != "" &&
			json.Unmarshal(body["management_version"], &overview.Management) == nil && overview.Management != "", nil
	}
	return jsonFingerprint(name, content)
}

func jsonFingerprint(name string, data []byte) (bool, []string) {
	if name == "actuator-route-list" {
		if data[0] != '[' {
			return false, nil
		}
		dec := json.NewDecoder(bytes.NewReader(data))
		_, err := dec.Token()
		if err != nil || !dec.More() {
			return false, nil
		}
		var route struct {
			RouteID            string `json:"route_id"`
			ID, Predicate, URI string
			RouteObject        *struct{ ID, URI string } `json:"route_object"`
		}
		if dec.Decode(&route) != nil {
			return false, nil
		}
		if route.RouteObject != nil {
			return route.RouteObject.ID != "" && route.RouteObject.URI != "", nil
		}
		return (route.RouteID != "" || route.ID != "") && route.Predicate != "" && route.URI != "", nil
	}
	if data[0] != '{' {
		return false, nil
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	if _, err := dec.Token(); err != nil {
		return false, nil
	}
	openAPI, info, paths := false, false, false
	for dec.More() {
		field, err := dec.Token()
		if err != nil {
			break
		}
		switch name {
		case "actuator-links":
			if field == "_links" {
				var links map[string]struct {
					Href      string
					Templated bool
				}
				if dec.Decode(&links) != nil || links["self"].Href == "" {
					break
				}
				known := make([]string, 0, len(indexOnly))
				for _, item := range indexOnly {
					if link, ok := links[item.name]; ok && link.Href != "" {
						known = append(known, item.name)
					}
				}
				return true, known
			}
		case "actuator-property-sources":
			if field == "propertySources" {
				token, err := dec.Token()
				if err != nil || token != json.Delim('[') {
					return false, nil
				}
				if !dec.More() {
					return true, nil
				}
				token, err = dec.Token()
				return err == nil && token == json.Delim('{'), nil
			}
		case "actuator-contexts":
			if field == "contexts" {
				token, err := dec.Token()
				if err != nil || token != json.Delim('{') {
					return false, nil
				}
				if !dec.More() {
					return true, nil
				}
				if _, err = dec.Token(); err != nil {
					return false, nil
				}
				token, err = dec.Token()
				return err == nil && token == json.Delim('{'), nil
			}
		case "openapi":
			if field == "openapi" || field == "swagger" {
				var v string
				if dec.Decode(&v) != nil {
					return false, nil
				}
				openAPI = strings.HasPrefix(v, "3.") || v == "2.0"
				if openAPI && info && paths {
					return true, nil
				}
				continue
			}
			if field == "info" || field == "paths" {
				var body json.RawMessage
				if field == "paths" && openAPI && info {
					token, err := dec.Token()
					return err == nil && token == json.Delim('{'), nil
				}
				if dec.Decode(&body) != nil || len(body) == 0 || body[0] != '{' {
					return false, nil
				}
				if field == "info" {
					info = true
				} else {
					paths = true
				}
				if openAPI && info && paths {
					return true, nil
				}
				continue
			}
		case "jolokia":
			if field == "value" {
				var version struct{ Agent, Protocol string }
				return dec.Decode(&version) == nil && version.Agent != "" && version.Protocol != "", nil
			}
		}
		var discard json.RawMessage
		if dec.Decode(&discard) != nil {
			break
		}
	}
	return false, nil
}
