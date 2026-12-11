package metricsrc

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
)

var dnsLabelRE = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// InClusterTarget describes an in-cluster Kubernetes Service parsed from a
// metrics URL such as http://prometheus.monitoring.svc:9090 or
// https://vmselect.monitoring.svc.cluster.local:8481/select/0/prometheus.
type InClusterTarget struct {
	Namespace string
	Service   string
	Scheme    string // "http" or "https"
	Port      string // "" when omitted
	SubPath   string // URL path prefix if any (without trailing slash)
}

// ServiceSegment returns the `{scheme:}service{:port}` segment expected by the
// Kubernetes API server's services/proxy subresource.
func (t InClusterTarget) ServiceSegment() string {
	seg := t.Service
	if t.Scheme == "https" {
		seg = "https:" + seg
	}
	if t.Port != "" {
		seg += ":" + t.Port
	}
	return seg
}

// rawURLPath extracts the raw, unescaped path component after scheme://host
// so percent-encoded slashes/dots and backslashes are caught before net/url
// normalizes or unescapes them.
func rawURLPath(raw string) string {
	idx := strings.Index(raw, "://")
	if idx < 0 {
		return ""
	}
	rest := raw[idx+3:]
	slash := strings.IndexByte(rest, '/')
	if slash < 0 {
		return ""
	}
	return rest[slash:]
}

// ParseInClusterServiceURL reports whether rawBaseURL targets a Kubernetes
// cluster-internal Service DNS name (*.svc or *.svc.<domain>). When isSvc is
// false, the URL is a normal external/load-balanced address.
func ParseInClusterServiceURL(rawBaseURL string) (target InClusterTarget, isSvc bool, err error) {
	raw := strings.TrimSpace(rawBaseURL)
	if raw == "" {
		return InClusterTarget{}, false, nil
	}
	u, err := url.Parse(raw)
	if err != nil {
		return InClusterTarget{}, false, invalidf("url: not a valid URL")
	}
	rawHost := strings.ToLower(u.Hostname())
	if rawHost == "" {
		return InClusterTarget{}, false, nil
	}
	// Strip at most one trailing DNS root dot; double trailing dots stay invalid.
	host := strings.TrimSuffix(rawHost, ".")
	if !strings.HasSuffix(host, ".svc") && !strings.Contains(host, ".svc.") {
		return InClusterTarget{}, false, nil
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return InClusterTarget{}, true, invalidf("url: scheme must be http or https")
	}
	if u.User != nil || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.ContainsAny(raw, "?#@\\") {
		return InClusterTarget{}, true, invalidf("url: cannot hold credentials, query parameters, fragment or backslashes")
	}
	// Validate port strictly (including rejecting trailing empty ':' or leading zeros).
	port := ""
	if colon := strings.LastIndexByte(u.Host, ':'); colon >= 0 {
		port = u.Host[colon+1:]
		if !kube.ValidPort(port) {
			return InClusterTarget{}, true, invalidf("url: port must be a number from 1 to 65535")
		}
	}
	parts := strings.Split(host, ".")
	if len(parts) < 3 || parts[2] != "svc" {
		return InClusterTarget{}, true, invalidf("url: Kubernetes service hostname must be <service>.<namespace>.svc[.cluster.local]")
	}
	for _, lbl := range parts[3:] {
		if !dnsLabelRE.MatchString(lbl) {
			return InClusterTarget{}, true, invalidf("url: invalid Kubernetes service domain")
		}
	}
	svc, ns := parts[0], parts[1]
	if !kube.ValidServiceName(svc) {
		return InClusterTarget{}, true, invalidf("url: invalid Kubernetes service name %q", svc)
	}
	if !kube.ValidNamespace(ns) {
		return InClusterTarget{}, true, invalidf("url: invalid Kubernetes namespace %q", ns)
	}
	// Validate the raw path before any percent-decoding so %2e, %2f, %5c,
	// dot segments, empty segments and backslashes are always refused.
	subPath, err := kube.CleanServiceProxySubPath(rawURLPath(raw))
	if err != nil {
		return InClusterTarget{}, true, invalidf("url: invalid service path: must not contain dot segments, percent-encoding, backslashes, or empty segments")
	}
	return InClusterTarget{
		Namespace: ns,
		Service:   svc,
		Scheme:    scheme,
		Port:      port,
		SubPath:   subPath,
	}, true, nil
}

// checkClusterTarget enforces remote-cluster rules on a normalized Config.
func checkClusterTarget(cluster string, cfg Config) error {
	target, isSvc, err := ParseInClusterServiceURL(cfg.baseURL())
	if err != nil {
		return err
	}
	if cluster != "" && cluster != clusters.DefaultID && !cfg.Direct && isSvc {
		if cfg.AuthType != AuthNone {
			return fmt.Errorf("%w: in-cluster service %s.%s.svc on cluster %q routes through the Kubernetes API server service proxy, which does not forward Prometheus Authorization headers; set authType \"none\" or enable direct connection with an external/ingress URL", ErrInvalid, target.Service, target.Namespace, cluster)
		}
	}
	return nil
}
