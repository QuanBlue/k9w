package kube

import (
	"errors"
	"net/http"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
)

const maxProxySubPathLen = 256

var (
	// Kubernetes Service names are RFC-1035 DNS labels (start with a-z).
	proxyServiceRE = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)
	// Proxy SubPath segments allow safe unreserved chars plus ':' (used by
	// VictoriaMetrics multitenant paths such as /select/0:1/prometheus) and
	// forbid '/', '\', '%', '?', '#', whitespace and control characters.
	proxySegmentRE = regexp.MustCompile(`^[A-Za-z0-9._~:-]+$`)
)

// ValidServiceName reports whether s is a valid Kubernetes Service name
// (RFC-1035 DNS label: lowercase letters, digits and '-', starting with a
// letter, ending with a letter or digit, at most 63 characters).
func ValidServiceName(s string) bool {
	return len(s) > 0 && len(s) <= 63 && proxyServiceRE.MatchString(s)
}

// ValidPort reports whether s is a canonical decimal TCP port number (1..65535)
// without leading zeros or signs.
func ValidPort(s string) bool {
	if len(s) == 0 || len(s) > 5 || s[0] == '0' {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	n, err := strconv.Atoi(s)
	return err == nil && n >= 1 && n <= 65535
}

// ValidateServiceSegment validates a Kubernetes API server services/proxy
// target segment of the form [scheme:]service[:port], where scheme (if given)
// is "http" or "https", service is a valid Service name, and port (if given)
// is a numeric port 1..65535.
func ValidateServiceSegment(seg string) error {
	if seg == "" {
		return errors.New("kube: invalid service segment: empty")
	}
	parts := strings.Split(seg, ":")
	var scheme, svc, port string
	switch len(parts) {
	case 1:
		svc = parts[0]
	case 2:
		if parts[0] == "http" || parts[0] == "https" {
			scheme, svc = parts[0], parts[1]
		} else {
			svc, port = parts[0], parts[1]
		}
	case 3:
		scheme, svc, port = parts[0], parts[1], parts[2]
		if scheme != "http" && scheme != "https" {
			return errors.New("kube: invalid service proxy scheme")
		}
	default:
		return errors.New("kube: invalid service segment")
	}
	if !ValidServiceName(svc) {
		return errors.New("kube: invalid Kubernetes service name")
	}
	if len(parts) == 3 || (len(parts) == 2 && scheme == "") {
		if !ValidPort(port) {
			return errors.New("kube: invalid service port")
		}
	}
	return nil
}

// CleanServiceProxySubPath validates a sub-path appended after
// /api/v1/namespaces/<ns>/services/<seg>/proxy and returns it normalized
// (either "" or starting with "/" and without a trailing "/"). It refuses dot
// segments, empty segments, percent-encoding, backslashes, queries, fragments,
// whitespace, and control characters so a proxy path can never traverse out of
// the service proxy subresource.
func CleanServiceProxySubPath(raw string) (string, error) {
	if raw == "" || raw == "/" {
		return "", nil
	}
	if len(raw) > maxProxySubPathLen {
		return "", errors.New("kube: service proxy sub-path is too long")
	}
	for i := 0; i < len(raw); i++ {
		c := raw[i]
		if c <= 0x20 || c >= 0x7f || c == '\\' || c == '%' || c == '?' || c == '#' {
			return "", errors.New("kube: service proxy sub-path contains forbidden characters")
		}
	}
	if !strings.HasPrefix(raw, "/") {
		return "", errors.New("kube: service proxy sub-path must start with '/'")
	}
	trimmed := strings.TrimSuffix(raw, "/")
	segs := strings.Split(trimmed[1:], "/")
	for _, seg := range segs {
		if seg == "" || seg == "." || seg == ".." || !proxySegmentRE.MatchString(seg) {
			return "", errors.New("kube: service proxy sub-path contains an invalid or dot segment")
		}
	}
	return trimmed, nil
}

// ProxyHTTPClient returns an HTTP client using this read-only client's
// transport (API server TLS, credentials, and GET/HEAD-only guard) with
// redirects disabled, together with the API server's proxy root URL for
// (namespace, serviceSeg, subPath), e.g.
// https://apiserver/api/v1/namespaces/monitoring/services/prometheus:9090/proxy/select/0/prometheus
func (c *Client) ProxyHTTPClient(namespace, serviceSeg, subPath string) (*http.Client, string, error) {
	if c == nil || c.hc == nil || c.base == nil {
		return nil, "", errors.New("kube: missing cluster client")
	}
	if !ValidNamespace(namespace) {
		return nil, "", errors.New("kube: invalid service namespace")
	}
	if err := ValidateServiceSegment(serviceSeg); err != nil {
		return nil, "", err
	}
	cleanSub, err := CleanServiceProxySubPath(subPath)
	if err != nil {
		return nil, "", err
	}
	ro := c.ReadOnly()
	hc := &http.Client{
		Transport: ro.hc.Transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	base := strings.TrimRight(c.base.String(), "/")
	proxyRoot := "/api/v1/namespaces/" + namespace + "/services/" + serviceSeg + "/proxy"
	fullPath := proxyRoot + cleanSub
	fullURL := base + fullPath
	parsed, err := url.Parse(fullURL)
	basePath := strings.TrimRight(c.base.Path, "/")
	wantPrefix := basePath + proxyRoot
	if err != nil || parsed.RawQuery != "" || parsed.Fragment != "" || parsed.User != nil ||
		(path.Clean(parsed.Path) != wantPrefix && !strings.HasPrefix(path.Clean(parsed.Path), wantPrefix+"/")) {
		return nil, "", errors.New("kube: invalid service proxy URL")
	}
	return hc, fullURL, nil
}
