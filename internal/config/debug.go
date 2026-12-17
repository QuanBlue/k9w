package config

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Defaults and bounds for debug containers (ADR 0027).
const (
	DefaultDebugNodeNamespace = "default"
	// DefaultDebugNodeRole keeps node debug for cluster-wide admins and the
	// cluster admins of each cluster.
	DefaultDebugNodeRole = "admin"
	DefaultDebugPodTTL   = time.Hour
	MinDebugPodTTL       = 5 * time.Minute
	MaxDebugPodTTL       = 24 * time.Hour
	MaxDebugImageLen     = 255
	MaxDebugImageDescLen = 80
	MaxDebugImages       = 32
)

// Who may run node debug (debug-node-role). Node debug gets a privileged
// hostPID pod with the node's filesystem, so it can be kept to fewer people
// than pod debug. It always needs admin rights on the cluster as well.
const (
	// DebugNodeRoleAdmin: cluster-wide admins (access-table role admin) and
	// the cluster admins of that cluster.
	DebugNodeRoleAdmin = "admin"
	// DebugNodeRoleClusterAdmin: only the cluster admins of that cluster (and
	// super-admins with admin rights there).
	DebugNodeRoleClusterAdmin = "cluster-admin"
	// DebugNodeRoleSuperAdmin: only super-admins.
	DebugNodeRoleSuperAdmin = "super-admin"
)

// DebugNodeRoles are the values of debug-node-role, widest first.
var DebugNodeRoles = []string{DebugNodeRoleAdmin, DebugNodeRoleClusterAdmin, DebugNodeRoleSuperAdmin}

// ValidateDebugNodeRole checks a debug-node-role value.
func ValidateDebugNodeRole(r string) error {
	if !slices.Contains(DebugNodeRoles, r) {
		return fmt.Errorf("--debug-node-role must be one of %s", strings.Join(DebugNodeRoles, ", "))
	}
	return nil
}

// DebugImage is one entry in the admin-managed debug container allowlist.
// The first entry in Debug.Images is the default image in the debug dialog.
type DebugImage struct {
	Image       string `json:"image"`
	Description string `json:"description"`
}

// DefaultDebugImages are the images offered in the debug dialog by default.
var DefaultDebugImages = []DebugImage{
	{Image: "busybox:1.36", Description: "basic shell tools"},
	{Image: "nicolaka/netshoot:v0.13", Description: "network troubleshooting"},
	{Image: "alpine:3.21", Description: "apk package manager"},
}

// ClusterDebugNodeDefaults are the deployment defaults for node debug on one
// cluster (from --debug-clusters / Helm debug.clusters.<id>.node).
type ClusterDebugNodeDefaults struct {
	Enabled   *bool  `json:"enabled,omitempty"`
	Namespace string `json:"namespace,omitempty"`
}

// ClusterDebugDefaults are the deployment defaults for debug containers on one
// cluster (from --debug-clusters / Helm debug.clusters.<id>).
type ClusterDebugDefaults struct {
	Enabled *bool                     `json:"enabled,omitempty"`
	Node    *ClusterDebugNodeDefaults `json:"node,omitempty"`
}

// ClusterDebugSettings is the resolved per-cluster debug configuration.
type ClusterDebugSettings struct {
	Enabled       bool
	NodeEnabled   bool
	NodeNamespace string
}

// Debug configures debug containers (ephemeral, copy pod, node).
// Features.Debug (--feature-debug) is the master switch for all debug modes;
// when off, debug is off on every cluster.
type Debug struct {
	Images          []DebugImage
	SysadminProfile bool
	// NodeRole is who may run node debug (DebugNodeRoles).
	NodeRole string
	// NodeEnabled and NodeNamespace are deployment defaults for the primary
	// cluster ("default"), kept for CLI/env/Helm compatibility and migration.
	NodeEnabled   bool
	NodeNamespace string
	// Clusters holds per-cluster deployment defaults (--debug-clusters /
	// K9W_DEBUG_CLUSTERS / Helm debug.clusters.<id>).
	Clusters map[string]ClusterDebugDefaults
	PodTTL   time.Duration
	// Sweeper turns on the optional background cleanup of finished/expired
	// k9w.io/debug pods using k9w's own ServiceAccount (default false).
	Sweeper bool

	// loaded marks a Debug built by debugFlags (so an explicit empty namespace
	// or zero TTL is rejected instead of defaulted for hand-built test Configs).
	loaded bool
}

// ClusterDefaults returns the deployment default debug settings for cluster id
// ("" or "default" is the primary cluster) and whether any deployment-level
// override (Clusters[id], or legacy primary NodeEnabled/NodeNamespace) applied.
// Pod debug on the primary cluster defaults to Enabled=true when
// Clusters["default"].Enabled is unset, so it follows the global
// --feature-debug switch and a deployment that only sets features.debug works.
// Added clusters stay off until an admin turns them on. dev is kept for
// callers and no longer changes the result.
func (d Debug) ClusterDefaults(id string, _ bool) (cfg ClusterDebugSettings, fromDeployment bool) {
	if id == "" {
		id = "default"
	}
	cfg = ClusterDebugSettings{NodeNamespace: DefaultDebugNodeNamespace}
	if id == "default" {
		cfg.Enabled = true
		cfg.NodeEnabled = d.NodeEnabled
		if d.NodeNamespace != "" {
			cfg.NodeNamespace = d.NodeNamespace
		}
		if d.NodeEnabled || (d.NodeNamespace != "" && d.NodeNamespace != DefaultDebugNodeNamespace) {
			fromDeployment = true
		}
	}
	if cd, ok := d.Clusters[id]; ok {
		fromDeployment = true
		if cd.Enabled != nil {
			cfg.Enabled = *cd.Enabled
		}
		if cd.Node != nil {
			if cd.Node.Enabled != nil {
				cfg.NodeEnabled = *cd.Node.Enabled
			}
			if cd.Node.Namespace != "" {
				cfg.NodeNamespace = cd.Node.Namespace
			}
		}
	}
	return cfg, fromDeployment
}

// Per-cluster debug fields, as ClusterHelmFields and the console name them.
const (
	DebugFieldEnabled       = "enabled"
	DebugFieldNodeEnabled   = "nodeEnabled"
	DebugFieldNodeNamespace = "nodeNamespace"
)

// ClusterHelmFields lists the per-cluster debug fields the deployment itself
// sets for cluster id (--debug-clusters / Helm debug.clusters.<id>, plus the
// primary cluster's --debug-node-enabled=true / a --debug-node-namespace other
// than "default"). The console shows them and does not change them; the other
// fields are the console's to set.
func (d Debug) ClusterHelmFields(id string) []string {
	if id == "" {
		id = "default"
	}
	var enabled, node, ns bool
	if id == "default" {
		node = d.NodeEnabled
		ns = d.NodeNamespace != "" && d.NodeNamespace != DefaultDebugNodeNamespace
	}
	if cd, ok := d.Clusters[id]; ok {
		enabled = cd.Enabled != nil
		if cd.Node != nil {
			node = node || cd.Node.Enabled != nil
			ns = ns || cd.Node.Namespace != ""
		}
	}
	var out []string
	if enabled {
		out = append(out, DebugFieldEnabled)
	}
	if node {
		out = append(out, DebugFieldNodeEnabled)
	}
	if ns {
		out = append(out, DebugFieldNodeNamespace)
	}
	return out
}

// DefaultDebug returns the safe default Debug settings.
func DefaultDebug() Debug {
	return Debug{
		Images:        slices.Clone(DefaultDebugImages),
		NodeNamespace: DefaultDebugNodeNamespace,
		NodeRole:      DefaultDebugNodeRole,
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

// DebugImageAllowed reports whether img is a valid OCI image reference present
// in allowlist. Comparison normalises Docker Hub references and checks only the
// image reference of each allowlist entry.
func DebugImageAllowed(img string, allowlist []DebugImage) bool {
	norm := NormalizeImageRef(img)
	if norm == "" {
		return false
	}
	for _, allowed := range allowlist {
		if NormalizeImageRef(allowed.Image) == norm {
			return true
		}
	}
	return false
}

// ValidateDebugImageDescription trims and validates a debug image description:
// optional, at most MaxDebugImageDescLen printable characters.
func ValidateDebugImageDescription(desc string) (string, error) {
	desc = strings.TrimSpace(desc)
	if !utf8.ValidString(desc) {
		return "", fmt.Errorf("description must be valid UTF-8")
	}
	if utf8.RuneCountInString(desc) > MaxDebugImageDescLen {
		return "", fmt.Errorf("description must be at most %d characters", MaxDebugImageDescLen)
	}
	for _, r := range desc {
		if !unicode.IsPrint(r) {
			return "", fmt.Errorf("description must contain only printable characters")
		}
	}
	return desc, nil
}

// MarshalDebugImages encodes imgs as a canonical compact JSON array.
func MarshalDebugImages(imgs []DebugImage) string {
	if len(imgs) == 0 {
		return "[]"
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(imgs)
	return strings.TrimSuffix(buf.String(), "\n")
}

// DebugImageNames returns only the image references of imgs in order.
func DebugImageNames(imgs []DebugImage) []string {
	out := make([]string, len(imgs))
	for i, img := range imgs {
		out[i] = img.Image
	}
	return out
}

// ParseDebugImages parses either a JSON array of {"image","description"}
// objects (or plain image strings) or a legacy comma-separated list of OCI
// image references (which get empty descriptions). Enforces at most
// MaxDebugImages entries, valid OCI references, printable descriptions of at
// most MaxDebugImageDescLen characters, and no duplicates after Docker Hub
// normalisation.
func ParseDebugImages(s string) ([]DebugImage, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return []DebugImage{}, nil
	}
	// Distinguish a JSON array from an IPv6 registry host like [::1]:5000/tools:1.
	if strings.HasPrefix(trimmed, "[") && (strings.HasSuffix(trimmed, "]") || strings.ContainsAny(trimmed, "{}\"")) {
		return parseDebugImagesJSON(trimmed)
	}
	return parseDebugImagesCSV(trimmed)
}

func parseDebugImagesJSON(s string) ([]DebugImage, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	var rawItems []json.RawMessage
	if err := dec.Decode(&rawItems); err != nil {
		return nil, fmt.Errorf("invalid debug images JSON list: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("invalid debug images JSON list: trailing data")
	}
	if len(rawItems) > MaxDebugImages {
		return nil, fmt.Errorf("at most %d debug images are allowed", MaxDebugImages)
	}
	out := make([]DebugImage, 0, len(rawItems))
	seen := make(map[string]bool, len(rawItems))
	for i, raw := range rawItems {
		item := bytes.TrimSpace(raw)
		if len(item) == 0 {
			return nil, fmt.Errorf("row %d: empty entry", i+1)
		}
		var entry DebugImage
		switch item[0] {
		case '"':
			if err := json.Unmarshal(item, &entry.Image); err != nil {
				return nil, fmt.Errorf("row %d: %w", i+1, err)
			}
		case '{':
			idec := json.NewDecoder(bytes.NewReader(item))
			idec.DisallowUnknownFields()
			if err := idec.Decode(&entry); err != nil {
				return nil, fmt.Errorf("row %d: %w", i+1, err)
			}
			if idec.More() {
				return nil, fmt.Errorf("row %d: trailing data", i+1)
			}
		default:
			return nil, fmt.Errorf("row %d: expected {\"image\",\"description\"} object or image string", i+1)
		}
		img := strings.TrimSpace(entry.Image)
		if img == "" {
			return nil, fmt.Errorf("row %d: image reference is required", i+1)
		}
		norm := NormalizeImageRef(img)
		if norm == "" {
			return nil, fmt.Errorf("row %d: invalid image reference %q", i+1, img)
		}
		if seen[norm] {
			return nil, fmt.Errorf("row %d: duplicate image %q", i+1, img)
		}
		desc, err := ValidateDebugImageDescription(entry.Description)
		if err != nil {
			return nil, fmt.Errorf("row %d: %w", i+1, err)
		}
		seen[norm] = true
		out = append(out, DebugImage{Image: img, Description: desc})
	}
	return out, nil
}

func parseDebugImagesCSV(s string) ([]DebugImage, error) {
	out := []DebugImage{}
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
			return nil, fmt.Errorf("duplicate image %q", img)
		}
		seen[norm] = true
		out = append(out, DebugImage{Image: img})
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

// MaxClusterIDLen matches internal/clusters.MaxIDLen so cluster ids in
// --debug-clusters follow the same rule without a package cycle.
const maxDebugClusterIDLen = 40

func validDebugClusterID(id string) bool {
	return id == "default" || (len(id) > 0 && len(id) <= maxDebugClusterIDLen && validDNSLabel(id))
}

// ParseDebugClusters parses a JSON object mapping cluster id ->
// {"enabled":bool,"node":{"enabled":bool,"namespace":string}}.
func ParseDebugClusters(s string) (map[string]ClusterDebugDefaults, error) {
	trimmed := strings.TrimSpace(s)
	if trimmed == "" {
		return nil, nil
	}
	dec := json.NewDecoder(strings.NewReader(trimmed))
	dec.DisallowUnknownFields()
	var raw map[string]ClusterDebugDefaults
	if err := dec.Decode(&raw); err != nil {
		return nil, fmt.Errorf("invalid debug clusters JSON: %w", err)
	}
	if dec.More() {
		return nil, fmt.Errorf("invalid debug clusters JSON: trailing data")
	}
	if len(raw) == 0 {
		return nil, nil
	}
	out := make(map[string]ClusterDebugDefaults, len(raw))
	for id, entry := range raw {
		if !validDebugClusterID(id) {
			return nil, fmt.Errorf("invalid cluster id %q: must be \"default\" or a DNS-1123 label of at most %d characters", id, maxDebugClusterIDLen)
		}
		if entry.Node != nil && strings.TrimSpace(entry.Node.Namespace) != "" {
			ns, err := ValidateDebugNamespace(entry.Node.Namespace)
			if err != nil {
				return nil, fmt.Errorf("cluster %q node.namespace: %w", id, err)
			}
			nc := *entry.Node
			nc.Namespace = ns
			entry.Node = &nc
		}
		out[id] = entry
	}
	return out, nil
}

func debugFlags(fs *flag.FlagSet, getenv func(string) string, on *bool) (*Debug, *string, *string, error) {
	d := DefaultDebug()
	d.loaded = true
	var err error
	if s := getenv("K9W_FEATURE_DEBUG"); s != "" {
		if *on, err = strconv.ParseBool(s); err != nil {
			return nil, nil, nil, fmt.Errorf("K9W_FEATURE_DEBUG: invalid boolean %q", s)
		}
	}
	imagesRaw := MarshalDebugImages(DefaultDebugImages)
	if s := getenv("K9W_DEBUG_IMAGES"); s != "" {
		imagesRaw = s
	}
	clustersRaw := getenv("K9W_DEBUG_CLUSTERS")
	for _, b := range []struct {
		k string
		v *bool
	}{
		{"K9W_DEBUG_SYSADMIN_PROFILE", &d.SysadminProfile},
		{"K9W_DEBUG_NODE_ENABLED", &d.NodeEnabled},
		{"K9W_DEBUG_SWEEPER", &d.Sweeper},
	} {
		if s := getenv(b.k); s != "" {
			if *b.v, err = strconv.ParseBool(s); err != nil {
				return nil, nil, nil, fmt.Errorf("%s: invalid boolean %q", b.k, s)
			}
		}
	}
	if s := getenv("K9W_DEBUG_NODE_NAMESPACE"); s != "" {
		d.NodeNamespace = s
	}
	if s := getenv("K9W_DEBUG_NODE_ROLE"); s != "" {
		d.NodeRole = s
	}
	if s := getenv("K9W_DEBUG_POD_TTL"); s != "" {
		if d.PodTTL, err = time.ParseDuration(s); err != nil {
			return nil, nil, nil, fmt.Errorf("K9W_DEBUG_POD_TTL: invalid duration %q", s)
		}
	}
	fs.BoolVar(on, "feature-debug", *on, "master switch for debug containers (ephemeral, copy pod, and node); when off, debug is off on every cluster; also needs --feature-exec, per-cluster Debug enabled, and a two-factor step-up outside dev mode (env K9W_FEATURE_DEBUG)")
	fs.StringVar(&imagesRaw, "debug-images", imagesRaw, "OCI image allowlist offered for debug containers: JSON list of {image,description} or comma-separated refs; first row is the default (env K9W_DEBUG_IMAGES)")
	fs.BoolVar(&d.SysadminProfile, "debug-sysadmin-profile", d.SysadminProfile, "allow the privileged sysadmin profile for debug containers (env K9W_DEBUG_SYSADMIN_PROFILE)")
	fs.StringVar(&d.NodeRole, "debug-node-role", d.NodeRole, "who may run node debug (a privileged hostPID pod with the node's filesystem): admin = cluster-wide admins and cluster admins; cluster-admin = only the cluster admins of that cluster; super-admin = only super-admins; always also needs admin rights on that cluster (env K9W_DEBUG_NODE_ROLE)")
	fs.BoolVar(&d.NodeEnabled, "debug-node-enabled", d.NodeEnabled, "default for node debug pods on the primary cluster (administrators and cluster admins); also needs --feature-debug, --feature-exec, and cluster debug enabled (env K9W_DEBUG_NODE_ENABLED)")
	fs.StringVar(&d.NodeNamespace, "debug-node-namespace", d.NodeNamespace, "default namespace for node debug pods on the primary cluster (env K9W_DEBUG_NODE_NAMESPACE)")
	fs.StringVar(&clustersRaw, "debug-clusters", clustersRaw, "per-cluster debug defaults as a JSON map of cluster id to {enabled,node:{enabled,namespace}} (env K9W_DEBUG_CLUSTERS)")
	fs.DurationVar(&d.PodTTL, "debug-pod-ttl", d.PodTTL, "activeDeadlineSeconds safety-net TTL for copy and node debug pods, 5m to 24h (env K9W_DEBUG_POD_TTL)")
	fs.BoolVar(&d.Sweeper, "debug-sweeper", d.Sweeper, "periodically delete finished or expired k9w.io/debug pods with k9w's own ServiceAccount (env K9W_DEBUG_SWEEPER)")
	return &d, &imagesRaw, &clustersRaw, nil
}

func (d *Debug) validate() error {
	if !d.loaded && d.Images == nil && d.NodeNamespace == "" && d.PodTTL == 0 && len(d.Clusters) == 0 {
		// Hand-built Config in tests: fill defaults so unrelated tests pass.
		*d = DefaultDebug()
		return nil
	}
	if d.NodeRole == "" {
		d.NodeRole = DefaultDebugNodeRole
	}
	if err := ValidateDebugNodeRole(d.NodeRole); err != nil {
		return err
	}
	if len(d.Images) > MaxDebugImages {
		return fmt.Errorf("--debug-images: at most %d images are allowed", MaxDebugImages)
	}
	seen := make(map[string]bool, len(d.Images))
	for i := range d.Images {
		img := strings.TrimSpace(d.Images[i].Image)
		norm := NormalizeImageRef(img)
		if norm == "" {
			return fmt.Errorf("--debug-images: invalid image reference %q", d.Images[i].Image)
		}
		if seen[norm] {
			return fmt.Errorf("--debug-images: duplicate image %q", img)
		}
		desc, err := ValidateDebugImageDescription(d.Images[i].Description)
		if err != nil {
			return fmt.Errorf("--debug-images: %s: %w", img, err)
		}
		seen[norm] = true
		d.Images[i] = DebugImage{Image: img, Description: desc}
	}
	ns, err := ValidateDebugNamespace(d.NodeNamespace)
	if err != nil {
		return fmt.Errorf("--debug-node-namespace: %w", err)
	}
	d.NodeNamespace = ns
	for id, entry := range d.Clusters {
		if !validDebugClusterID(id) {
			return fmt.Errorf("--debug-clusters: invalid cluster id %q", id)
		}
		if entry.Node != nil && strings.TrimSpace(entry.Node.Namespace) != "" {
			cns, err := ValidateDebugNamespace(entry.Node.Namespace)
			if err != nil {
				return fmt.Errorf("--debug-clusters: cluster %q node.namespace: %w", id, err)
			}
			nc := *entry.Node
			nc.Namespace = cns
			entry.Node = &nc
			d.Clusters[id] = entry
		}
	}
	if err := ValidateDebugPodTTL(d.PodTTL); err != nil {
		return err
	}
	return nil
}
