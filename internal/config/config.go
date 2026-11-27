// Package config loads and validates the w9s server configuration.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// DevListenHost is the only host dev mode may bind.
const DevListenHost = "127.0.0.1"

// DefaultListen is the default listen address.
const DefaultListen = DevListenHost + ":8080"

// Features are the opt-in capabilities. The zero value is not the safe default;
// use DefaultFeatures.
type Features struct {
	ReadOnly     bool `json:"readOnly"`
	Exec         bool `json:"exec"`
	SecretReveal bool `json:"secretReveal"`
	PortForward  bool `json:"portForward"`
}

// DefaultFeatures returns the safe defaults from spec section 10.
func DefaultFeatures() Features {
	return Features{ReadOnly: true}
}

// Config is the validated server configuration.
type Config struct {
	Listen string
	// ExternalURL is the URL browsers use to reach w9s. Its origin is what the
	// WebSocket Origin check compares against.
	ExternalURL *url.URL

	// Dev mode: use a local kubeconfig, no login, loopback only.
	Dev bool
	// Kubeconfig is an explicit kubeconfig path. Empty means the client-go
	// default loading rules ($KUBECONFIG, then ~/.kube/config).
	Kubeconfig string
	// Context selects a kubeconfig context. Empty means the current context.
	Context string

	Features Features

	// MaxSubscriptions per WebSocket connection.
	MaxSubscriptions int

	LogLevel slog.Level
}

// Origin returns the serialized origin of the external URL, as a browser
// would send it in the Origin header.
func (c *Config) Origin() string {
	return Origin(c.ExternalURL)
}

// Origin returns scheme://host[:port] with the default port removed.
func Origin(u *url.URL) string {
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	port := u.Port()
	if (u.Scheme == "http" && port == "80") || (u.Scheme == "https" && port == "443") {
		port = ""
	}
	if port != "" {
		host += ":" + port
	}
	return strings.ToLower(u.Scheme) + "://" + host
}

// devKubeconfig implements the optional-value flag --dev-kubeconfig[=path].
type devKubeconfig struct {
	set  bool
	path string
}

func (d *devKubeconfig) String() string {
	if d == nil || !d.set {
		return ""
	}
	return d.path
}

func (d *devKubeconfig) Set(v string) error {
	switch v {
	case "true":
		d.set, d.path = true, ""
	case "false":
		d.set, d.path = false, ""
	case "":
		return errors.New("empty path")
	default:
		d.set, d.path = true, v
	}
	return nil
}

// IsBoolFlag lets the flag be given without a value.
func (d *devKubeconfig) IsBoolFlag() bool { return true }

// Load parses serve flags, with environment variables as defaults.
// Flags win over the environment. The result is validated.
func Load(args []string, getenv func(string) string, out io.Writer) (*Config, error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(out)

	env := func(k, def string) string {
		if v := getenv(k); v != "" {
			return v
		}
		return def
	}
	envBool := func(k string, def bool) (bool, error) {
		v := getenv(k)
		if v == "" {
			return def, nil
		}
		b, err := strconv.ParseBool(v)
		if err != nil {
			return false, fmt.Errorf("%s: invalid boolean %q", k, v)
		}
		return b, nil
	}

	var (
		listen      = fs.String("listen", env("W9S_LISTEN", DefaultListen), "address to listen on (env W9S_LISTEN)")
		externalURL = fs.String("external-url", env("W9S_EXTERNAL_URL", ""), "URL browsers use to reach w9s; required outside dev mode (env W9S_EXTERNAL_URL)")
		kubeCtx     = fs.String("context", "", "kubeconfig context to use in dev mode (default: current context)")
		logLevel    = fs.String("log-level", env("W9S_LOG_LEVEL", "info"), "log level: debug, info, warn, error (env W9S_LOG_LEVEL)")
		dev         devKubeconfig
	)
	fs.Var(&dev, "dev-kubeconfig", "dev mode: use a local kubeconfig (optional =path, else $KUBECONFIG, else ~/.kube/config); binds 127.0.0.1 only and skips login")

	f := DefaultFeatures()
	var err error
	if f.ReadOnly, err = envBool("W9S_READ_ONLY", f.ReadOnly); err != nil {
		return nil, err
	}
	if f.Exec, err = envBool("W9S_FEATURE_EXEC", f.Exec); err != nil {
		return nil, err
	}
	if f.SecretReveal, err = envBool("W9S_FEATURE_SECRET_REVEAL", f.SecretReveal); err != nil {
		return nil, err
	}
	if f.PortForward, err = envBool("W9S_FEATURE_PORT_FORWARD", f.PortForward); err != nil {
		return nil, err
	}
	fs.BoolVar(&f.ReadOnly, "read-only", f.ReadOnly, "refuse all write actions (env W9S_READ_ONLY)")
	fs.BoolVar(&f.Exec, "feature-exec", f.Exec, "allow shells into containers (env W9S_FEATURE_EXEC)")
	fs.BoolVar(&f.SecretReveal, "feature-secret-reveal", f.SecretReveal, "allow revealing Secret values (env W9S_FEATURE_SECRET_REVEAL)")
	fs.BoolVar(&f.PortForward, "feature-port-forward", f.PortForward, "allow port forwarding (env W9S_FEATURE_PORT_FORWARD)")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q (use --dev-kubeconfig=PATH, with '=')", fs.Arg(0))
	}

	c := &Config{
		Listen:           *listen,
		Dev:              dev.set,
		Kubeconfig:       expandHome(dev.path, getenv),
		Context:          *kubeCtx,
		Features:         f,
		MaxSubscriptions: 8,
	}
	if err := c.LogLevel.UnmarshalText([]byte(*logLevel)); err != nil {
		return nil, fmt.Errorf("--log-level: %w", err)
	}

	if c.Dev {
		if err := ValidateDevListen(c.Listen); err != nil {
			return nil, err
		}
	}
	ext := *externalURL
	if ext == "" && c.Dev {
		ext = "http://" + c.Listen
	}
	if ext != "" {
		u, err := ParseExternalURL(ext)
		if err != nil {
			return nil, fmt.Errorf("--external-url: %w", err)
		}
		c.ExternalURL = u
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// ErrInClusterNeedsAuth is returned when the server is started without dev
// mode. Serving cluster data needs login, which this build does not have.
var ErrInClusterNeedsAuth = errors.New("in-cluster mode requires authentication, which is not available in this build (milestone M2); use --dev-kubeconfig for local development")

// Validate checks the configuration. It is called by Load.
func (c *Config) Validate() error {
	if !c.Dev {
		return ErrInClusterNeedsAuth
	}
	if err := ValidateDevListen(c.Listen); err != nil {
		return err
	}
	if c.ExternalURL == nil {
		return errors.New("external URL is required")
	}
	// A non-loopback origin would let a remote site drive the dev server,
	// which acts with the local kubeconfig credentials.
	if !isLoopbackHost(c.ExternalURL.Hostname()) {
		return fmt.Errorf("dev mode: external URL %q must point to a loopback host", c.ExternalURL)
	}
	if c.MaxSubscriptions < 1 {
		return errors.New("max subscriptions must be at least 1")
	}
	return validateFeatures(c.Features)
}

// validateFeatures rejects features this build cannot provide safely.
// They stay off until the step-up and audit pieces exist.
func validateFeatures(f Features) error {
	var bad []string
	if !f.ReadOnly {
		bad = append(bad, "read-only=false")
	}
	if f.Exec {
		bad = append(bad, "exec")
	}
	if f.SecretReveal {
		bad = append(bad, "secret-reveal")
	}
	if f.PortForward {
		bad = append(bad, "port-forward")
	}
	if len(bad) > 0 {
		return fmt.Errorf("features not available in this build: %s", strings.Join(bad, ", "))
	}
	return nil
}

// ValidateDevListen enforces that dev mode binds 127.0.0.1 only.
func ValidateDevListen(listen string) error {
	host, port, err := net.SplitHostPort(listen)
	if err != nil {
		return fmt.Errorf("--listen %q: %w", listen, err)
	}
	if host != DevListenHost {
		return fmt.Errorf("dev mode refuses to listen on %q: only %s is allowed, because dev mode serves your kubeconfig credentials without login", listen, DevListenHost)
	}
	if _, err := strconv.ParseUint(port, 10, 16); err != nil {
		return fmt.Errorf("--listen %q: invalid port", listen)
	}
	return nil
}

// ParseExternalURL parses and checks an external URL. Only an origin is
// accepted: scheme http or https, a host, and no path, query or credentials.
func ParseExternalURL(s string) (*url.URL, error) {
	u, err := url.Parse(s)
	if err != nil {
		return nil, err
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, fmt.Errorf("%q: scheme must be http or https", s)
	}
	if u.Host == "" || u.Hostname() == "" {
		return nil, fmt.Errorf("%q: missing host", s)
	}
	if u.User != nil {
		return nil, fmt.Errorf("%q: credentials are not allowed", s)
	}
	if (u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" {
		return nil, fmt.Errorf("%q: must not have a path, query or fragment", s)
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return nil, fmt.Errorf("%q: invalid port", s)
		}
	}
	u.Path = ""
	return u, nil
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

func expandHome(p string, getenv func(string) string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home := getenv("HOME")
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}
