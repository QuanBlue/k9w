package config

import (
	"flag"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Defaults and bounds for debug containers (ADR 0027).
const (
	DefaultDebugNodeNamespace = "default"
	DefaultDebugPodTTL        = time.Hour
	MinDebugPodTTL            = 5 * time.Minute
	MaxDebugPodTTL            = 24 * time.Hour
	MaxDebugImageLen          = 255
	MaxDebugImages            = 32
)

// DefaultDebugImages are the images offered in the debug dialog by default.
var DefaultDebugImages = []string{
	"busybox:1.36",
	"nicolaka/netshoot:v0.13",
	"alpine:3.21",
}

// Debug configures debug containers (ephemeral, copy pod, node).
// Whether ephemeral and copy modes are enabled is Features.Debug.
type Debug struct {
	Images          []string
	CustomImages    bool
	SysadminProfile bool
	NodeEnabled     bool
	NodeNamespace   string
	PodTTL          time.Duration
	// Sweeper turns on the optional background cleanup of finished/expired
	// k9w.io/debug pods using k9w's own ServiceAccount (default false).
	Sweeper bool

	// loaded marks a Debug built by debugFlags (so an explicit empty namespace
	// or zero TTL is rejected instead of defaulted for hand-built test Configs).
	loaded bool
}

// DefaultDebug returns the safe default Debug settings.
func DefaultDebug() Debug {
	return Debug{
		Images:        slices.Clone(DefaultDebugImages),
		NodeNamespace: DefaultDebugNodeNamespace,
		PodTTL:        DefaultDebugPodTTL,
	}
}

var (
	reImageComponent = regexp.MustCompile(`^[a-z0-9]+(([._]|__|[-]+)[a-z0-9]+)*$`)
	reImageTag       = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	reImageDigest    = regexp.MustCompile(`^[a-z0-9]+([+._-][a-z0-9]+)*:[A-Za-z0-9=_-]{32,}$`)
	reHostLabel      = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$`)
)

type parsedImage struct {
	domain string
	repo   string
	tag    string
	digest string
}

func parseImageRef(ref string) (parsedImage, bool) {
	if ref == "" || len(ref) > MaxDebugImageLen {
		return parsedImage{}, false
	}
	for i := 0; i < len(ref); i++ {
		if ref[i] <= ' ' || ref[i] == 0x7f || ref[i] == ',' {
			return parsedImage{}, false
		}
	}
	var out parsedImage
	namePart := ref
	if i := strings.IndexByte(ref, '@'); i >= 0 {
		if strings.IndexByte(ref[i+1:], '@') >= 0 {
			return parsedImage{}, false
		}
		out.digest = ref[i+1:]
		if !reImageDigest.MatchString(out.digest) {
			return parsedImage{}, false
		}
		namePart = ref[:i]
	}
	lastSlash := strings.LastIndexByte(namePart, '/')
	tail := namePart[lastSlash+1:]
	if colon := strings.IndexByte(tail, ':'); colon >= 0 {
		out.tag = tail[colon+1:]
		if !reImageTag.MatchString(out.tag) {
			return parsedImage{}, false
		}
		namePart = namePart[:lastSlash+1+colon]
	}
	if namePart == "" || strings.HasPrefix(namePart, "/") || strings.HasSuffix(namePart, "/") || strings.Contains(namePart, "//") {
		return parsedImage{}, false
	}
	if first, rest, hasSlash := strings.Cut(namePart, "/"); hasSlash && (strings.ContainsAny(first, ".:") || strings.EqualFold(first, "localhost")) {
		if !validImageDomain(first) || rest == "" {
			return parsedImage{}, false
		}
		out.domain = first
		out.repo = rest
	} else {
		out.repo = namePart
	}
	for part := range strings.SplitSeq(out.repo, "/") {
		if !reImageComponent.MatchString(part) {
			return parsedImage{}, false
		}
	}
	return out, true
}

func validImageDomain(d string) bool {
	if d == "" || len(d) > 253 {
		return false
	}
	host := d
	if strings.HasPrefix(d, "[") {
		end := strings.IndexByte(d, ']')
		if end <= 1 {
			return false
		}
		host = d[1:end]
		rest := d[end+1:]
		if rest != "" {
			if !strings.HasPrefix(rest, ":") || !validPort(rest[1:]) {
				return false
			}
		}
		for i := 0; i < len(host); i++ {
			c := host[i]
			if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F') || c == ':' || c == '.') {
				return false
			}
		}
		return strings.Contains(host, ":")
	}
	if h, port, hasPort := strings.Cut(d, ":"); hasPort {
		if !validPort(port) {
			return false
		}
		host = h
	}
	if host == "" || strings.HasPrefix(host, ".") || strings.HasSuffix(host, ".") {
		return false
	}
	for label := range strings.SplitSeq(host, ".") {
		if len(label) == 0 || len(label) > 63 || !reHostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func validPort(p string) bool {
	if p == "" || len(p) > 5 {
		return false
	}
	n, err := strconv.Atoi(p)
	return err == nil && n >= 1 && n <= 65535
}

// ValidImageRef reports whether ref is a valid OCI image reference of at most
// 255 characters without whitespace or control characters.
func ValidImageRef(ref string) bool {
	_, ok := parseImageRef(ref)
	return ok
}

// NormalizeImageRef returns the canonical form of ref so Docker Hub shorthands
// compare equal (e.g. "busybox:1.36" == "docker.io/library/busybox:1.36").
// Returns "" if ref is invalid.
func NormalizeImageRef(ref string) string {
	p, ok := parseImageRef(ref)
	if !ok {
		return ""
	}
	domain := strings.ToLower(p.domain)
	switch domain {
	case "", "index.docker.io", "registry-1.docker.io":
		domain = "docker.io"
	}
	repo := p.repo
	if domain == "docker.io" && !strings.Contains(repo, "/") {
		repo = "library/" + repo
	}
	tag := p.tag
	if tag == "" && p.digest == "" {
		tag = "latest"
	}
	var b strings.Builder
	b.WriteString(domain)
	b.WriteByte('/')
	b.WriteString(repo)
	if tag != "" {
		b.WriteByte(':')
		b.WriteString(tag)
	}
	if p.digest != "" {
		b.WriteByte('@')
		b.WriteString(p.digest)
	}
	return b.String()
}

// DebugImageAllowed reports whether img is a valid OCI image reference allowed
// by allowlist or customImages. Comparison normalises Docker Hub references.
func DebugImageAllowed(img string, allowlist []string, customImages bool) bool {
	norm := NormalizeImageRef(img)
	if norm == "" {
		return false
	}
	if customImages {
		return true
	}
	for _, allowed := range allowlist {
		if NormalizeImageRef(allowed) == norm {
			return true
		}
	}
	return false
}

// ParseDebugImages parses a comma-separated list of OCI image references.
func ParseDebugImages(s string) ([]string, error) {
	out := []string{}
	seen := map[string]bool{}
	for part := range strings.SplitSeq(s, ",") {
		img := strings.TrimSpace(part)
		if img == "" {
			continue
		}
		norm := NormalizeImageRef(img)
		if norm == "" {
			return nil, fmt.Errorf("invalid image reference %q", img)
		}
		if seen[norm] {
			continue
		}
		seen[norm] = true
		out = append(out, img)
		if len(out) > MaxDebugImages {
			return nil, fmt.Errorf("at most %d debug images are allowed", MaxDebugImages)
		}
	}
	return out, nil
}

// ValidateDebugNamespace checks a namespace name for node debug pods (DNS-1123 label).
func ValidateDebugNamespace(ns string) (string, error) {
	ns = strings.TrimSpace(ns)
	if !validDNSLabel(ns) {
		return "", fmt.Errorf("invalid namespace %q: must be a DNS-1123 label", ns)
	}
	return ns, nil
}

// ValidateDebugPodTTL checks that d is between 5m and 24h.
func ValidateDebugPodTTL(d time.Duration) error {
	if d < MinDebugPodTTL || d > MaxDebugPodTTL {
		return fmt.Errorf("--debug-pod-ttl must be between %s and %s", MinDebugPodTTL, MaxDebugPodTTL)
	}
	return nil
}

func debugFlags(fs *flag.FlagSet, getenv func(string) string, on *bool) (*Debug, *string, error) {
	d := DefaultDebug()
	d.loaded = true
	var err error
	if s := getenv("K9W_FEATURE_DEBUG"); s != "" {
		if *on, err = strconv.ParseBool(s); err != nil {
			return nil, nil, fmt.Errorf("K9W_FEATURE_DEBUG: invalid boolean %q", s)
		}
	}
	imagesRaw := strings.Join(DefaultDebugImages, ",")
	if s := getenv("K9W_DEBUG_IMAGES"); s != "" {
		imagesRaw = s
	}
	for _, b := range []struct {
		k string
		v *bool
	}{
		{"K9W_DEBUG_CUSTOM_IMAGES", &d.CustomImages},
		{"K9W_DEBUG_SYSADMIN_PROFILE", &d.SysadminProfile},
		{"K9W_DEBUG_NODE_ENABLED", &d.NodeEnabled},
		{"K9W_DEBUG_SWEEPER", &d.Sweeper},
	} {
		if s := getenv(b.k); s != "" {
			if *b.v, err = strconv.ParseBool(s); err != nil {
				return nil, nil, fmt.Errorf("%s: invalid boolean %q", b.k, s)
			}
		}
	}
	if s := getenv("K9W_DEBUG_NODE_NAMESPACE"); s != "" {
		d.NodeNamespace = s
	}
	if s := getenv("K9W_DEBUG_POD_TTL"); s != "" {
		if d.PodTTL, err = time.ParseDuration(s); err != nil {
			return nil, nil, fmt.Errorf("K9W_DEBUG_POD_TTL: invalid duration %q", s)
		}
	}
	fs.BoolVar(on, "feature-debug", *on, "allow ephemeral and copy-pod debug containers; also needs --feature-exec and a two-factor step-up outside dev mode (env K9W_FEATURE_DEBUG)")
	fs.StringVar(&imagesRaw, "debug-images", imagesRaw, "comma-separated OCI image allowlist offered for debug containers (env K9W_DEBUG_IMAGES)")
	fs.BoolVar(&d.CustomImages, "debug-custom-images", d.CustomImages, "allow users to enter any OCI image reference for debug containers instead of only --debug-images (env K9W_DEBUG_CUSTOM_IMAGES)")
	fs.BoolVar(&d.SysadminProfile, "debug-sysadmin-profile", d.SysadminProfile, "allow the privileged sysadmin profile for debug containers (env K9W_DEBUG_SYSADMIN_PROFILE)")
	fs.BoolVar(&d.NodeEnabled, "debug-node-enabled", d.NodeEnabled, "allow node debug pods for administrators and cluster admins; also needs --feature-exec (env K9W_DEBUG_NODE_ENABLED)")
	fs.StringVar(&d.NodeNamespace, "debug-node-namespace", d.NodeNamespace, "namespace where node debug pods are created (env K9W_DEBUG_NODE_NAMESPACE)")
	fs.DurationVar(&d.PodTTL, "debug-pod-ttl", d.PodTTL, "activeDeadlineSeconds safety-net TTL for copy and node debug pods, 5m to 24h (env K9W_DEBUG_POD_TTL)")
	fs.BoolVar(&d.Sweeper, "debug-sweeper", d.Sweeper, "periodically delete finished or expired k9w.io/debug pods with k9w's own ServiceAccount (env K9W_DEBUG_SWEEPER)")
	return &d, &imagesRaw, nil
}

func (d *Debug) validate() error {
	if !d.loaded && d.Images == nil && d.NodeNamespace == "" && d.PodTTL == 0 {
		// Hand-built Config in tests: fill defaults so unrelated tests pass.
		*d = DefaultDebug()
		return nil
	}
	if len(d.Images) > MaxDebugImages {
		return fmt.Errorf("--debug-images: at most %d images are allowed", MaxDebugImages)
	}
	for _, img := range d.Images {
		if !ValidImageRef(img) {
			return fmt.Errorf("--debug-images: invalid image reference %q", img)
		}
	}
	ns, err := ValidateDebugNamespace(d.NodeNamespace)
	if err != nil {
		return fmt.Errorf("--debug-node-namespace: %w", err)
	}
	d.NodeNamespace = ns
	if err := ValidateDebugPodTTL(d.PodTTL); err != nil {
		return err
	}
	return nil
}
