// Package clusters is the registry of the Kubernetes clusters k9w serves: the
// primary one (the kubeconfig or ServiceAccount k9w was started with) and the
// remote ones an admin adds on the web. Each remote cluster has its own
// impersonating kube.Factory, so a user acts on every cluster as
// "k9w:<user>" in the same groups and that cluster's own RBAC decides.
//
// Credentials of remote clusters are sealed (AES-256-GCM, the key material of
// the TOTP secrets) in a store.Backend: a file next to the users file, or the
// Secret k9w-clusters. They never leave the registry: every view carries the
// server, the auth kind and a CA fingerprint only.
package clusters

import (
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"k8s.io/client-go/tools/clientcmd"

	"github.com/QuanBlue/k9w/internal/kube"
)

// DefaultID is the id of the primary cluster. It cannot be used for a stored one.
const DefaultID = "default"

// MaxIDLen bounds cluster ids.
const MaxIDLen = 40

// Auth kinds.
const (
	AuthToken      = "token"
	AuthClientCert = "clientCert"
)

// Errors. Compare with errors.Is.
var (
	// ErrUnknown means no such cluster, or one the user may not see. The two
	// are not told apart.
	ErrUnknown = errors.New("clusters: unknown cluster")
	// ErrExists means the id is taken.
	ErrExists = errors.New("clusters: a cluster with this id already exists")
	// ErrManaged means the cluster is declared in --clusters-config and cannot be changed or removed via the API/store.
	ErrManaged = errors.New("clusters: this cluster is managed by --clusters-config; change it there")
	// ErrNoStore means credentials cannot be saved here.
	ErrNoStore = errors.New("clusters: there is no store for clusters")
	// ErrUnreachable means the connection test failed; the TestResult says why.
	ErrUnreachable = errors.New("clusters: the cluster cannot be reached with these credentials")
)

// InvalidError is a validation failure naming the field.
type InvalidError struct{ Field, Msg string }

func (e *InvalidError) Error() string { return e.Field + ": " + e.Msg }

func invalid(field, format string, a ...any) error {
	return &InvalidError{Field: field, Msg: fmt.Sprintf(format, a...)}
}

var idRe = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]*[a-z0-9])?$`)

// ValidID checks a cluster id: a DNS label of at most 40 characters, not "default".
func ValidID(id string) error {
	switch {
	case id == "":
		return invalid("id", "an id is required")
	case id == DefaultID:
		return invalid("id", "%q is reserved for the primary cluster", DefaultID)
	case len(id) > MaxIDLen || !idRe.MatchString(id):
		return invalid("id", "must be lowercase letters, digits and '-', start and end with a letter or digit, at most %d characters", MaxIDLen)
	}
	return nil
}

// Spec is what an admin sends to add or update a cluster. For an update,
// every omitted credential field keeps the stored value.
type Spec struct {
	ID            string
	DisplayName   string
	Kubeconfig    string
	Context       string
	Server        string
	CAData        string
	Token         string
	ClientCert    string
	ClientKey     string
	AllowedGroups *[]string
	// Access is the access table; it replaces AllowedGroups, which is still read: the
	// groups become entries with the role they had (MigrateAccess).
	Access *[]AccessEntry
	// Label and Color tell the cluster apart in the header (look.go); nil keeps them.
	Label *string
	Color *string
	// Insecure allows an http:// server and, in a kubeconfig, a cluster with
	// insecure-skip-tls-verify. Both send credentials where they can be
	// read or forged on the way.
	Insecure *bool
	// Delegated: the caller is a k9w cluster admin of the cluster, not a
	// super-admin. A change of a row that is not Delegable is refused
	// (ErrAdminRows), and so is an add.
	Delegated bool
}

// Credentials is a cluster's connection data. It is the secret part: it is
// sealed at rest and never returned by any API.
type Credentials struct {
	Server        string `json:"server"`
	CAData        string `json:"ca,omitempty"`
	Token         string `json:"token,omitempty"`
	ClientCert    string `json:"cert,omitempty"`
	ClientKey     string `json:"key,omitempty"`
	TLSServerName string `json:"tlsServerName,omitempty"`
	SkipTLS       bool   `json:"skipTLS,omitempty"`
	Insecure      bool   `json:"insecure,omitempty"`
	// FromKubeconfig records where the data came from (informational).
	FromKubeconfig bool `json:"fromKubeconfig,omitempty"`
	// Namespace is the namespace of the kubeconfig's context: in shared-identity
	// mode (ceiling.go) the one namespace k9w looks at when the credential may not
	// list namespaces. Not a credential.
	Namespace string `json:"namespace,omitempty"`
}

// AuthKind is "token" or "clientCert".
func (c Credentials) AuthKind() string {
	if c.Token != "" {
		return AuthToken
	}
	return AuthClientCert
}

// Fingerprint is "sha256:" and the hex SHA-256 of the first CA certificate,
// or "" without a CA.
func (c Credentials) Fingerprint() string {
	return fingerprint(c.CAData)
}

func fingerprint(caPEM string) string {
	rest := []byte(caPEM)
	for {
		var b *pem.Block
		b, rest = pem.Decode(rest)
		if b == nil {
			return ""
		}
		if b.Type == "CERTIFICATE" {
			sum := sha256.Sum256(b.Bytes)
			return "sha256:" + hex.EncodeToString(sum[:])
		}
	}
}

const (
	maxKubeconfigBytes = 256 << 10
	maxTokenBytes      = 16 << 10
	maxDisplayName     = 64
	// What one cluster record may add to the shared 1 MiB store.
	maxCADataBytes     = 64 << 10
	maxClientCertBytes = 32 << 10
	maxClientKeyBytes  = 16 << 10
)

// checkSizes bounds the fields a request brings, from the request or from its
// kubeconfig. Stored records are left as they are, so that one saved before the
// limits still loads and can be edited.
func checkSizes(spec Spec, c Credentials) error {
	if spec.Kubeconfig == "" {
		c = Credentials{CAData: spec.CAData, Token: spec.Token, ClientCert: spec.ClientCert, ClientKey: spec.ClientKey}
	}
	switch {
	case len(c.CAData) > maxCADataBytes:
		return invalid("caData", "larger than %d bytes", maxCADataBytes)
	case len(c.Token) > maxTokenBytes:
		return invalid("token", "larger than %d bytes", maxTokenBytes)
	case len(c.ClientCert) > maxClientCertBytes:
		return invalid("clientCert", "larger than %d bytes", maxClientCertBytes)
	case len(c.ClientKey) > maxClientKeyBytes:
		return invalid("clientKey", "larger than %d bytes", maxClientKeyBytes)
	}
	return nil
}

// resolve turns spec into credentials. base is the stored data of an update
// (nil for an add).
func resolve(spec Spec, base *Credentials) (Credentials, error) {
	insecure := base != nil && base.Insecure
	if spec.Insecure != nil {
		insecure = *spec.Insecure
	}
	manual := spec.Server != "" || spec.CAData != "" || spec.Token != "" || spec.ClientCert != "" || spec.ClientKey != ""
	var c Credentials
	switch {
	case spec.Kubeconfig != "":
		if manual {
			return c, invalid("kubeconfig", "give either a kubeconfig or server and credentials, not both")
		}
		var err error
		if c, err = fromKubeconfig(spec.Kubeconfig, spec.Context, insecure); err != nil {
			return c, err
		}
	default:
		if spec.Context != "" {
			return c, invalid("context", "a context only goes with a kubeconfig")
		}
		if base != nil {
			c = *base
		}
		if spec.Server != "" {
			c.Server = spec.Server
		}
		if spec.CAData != "" {
			c.CAData = spec.CAData
		}
		if spec.Token != "" && (spec.ClientCert != "" || spec.ClientKey != "") {
			return c, invalid("token", "give a token or a client certificate, not both")
		}
		if spec.Token != "" {
			c.Token, c.ClientCert, c.ClientKey = spec.Token, "", ""
		}
		if spec.ClientCert != "" || spec.ClientKey != "" {
			c.Token, c.ClientCert, c.ClientKey = "", spec.ClientCert, spec.ClientKey
		}
		if manual {
			c.FromKubeconfig = false
			c.Namespace = ""
		}
		c.Insecure = insecure
		if base != nil {
			// The stored credential must not follow a changed destination: an
			// edit (or a test) that points the cluster somewhere else, or weakens
			// how it is verified, has to supply the credential again, or the
			// token would be sent to wherever the new address leads.
			if field := endpointChange(*base, c); field != "" && !spec.hasCredential() {
				return c, invalid(field, "the %s changed, so the stored credential is not reused: enter the token, or the client certificate and key, again", endpointName(field))
			}
		}
	}
	c.Insecure = insecure
	if err := checkSizes(spec, c); err != nil {
		return c, err
	}
	if err := c.validate(); err != nil {
		return c, err
	}
	// A new or edited server URL has no path (assessment 1, authz notes): client-go
	// joins its paths to it, so https://host:6443/api/v1/namespaces/x/secrets? was
	// accepted and only harmless by luck, and behind a path-routing proxy a path
	// sends the requests somewhere else than the admin sees. Records stored
	// before keep loading (store.go validates without this rule).
	if u, err := url.Parse(c.Server); err == nil && u.Path != "" && u.Path != "/" {
		return c, invalid("server", "must not have a path: give only the scheme, host and port, like https://host:6443")
	}
	return c, nil
}

// hasCredential reports whether the spec carries a credential of its own: a
// token, or a client certificate with its key.
func (s Spec) hasCredential() bool {
	return s.Token != "" || (s.ClientCert != "" && s.ClientKey != "")
}

// endpointChange names the first thing that decides where the credential goes
// or how the server is verified that differs between the stored credentials
// and the resolved ones: "server", "insecure" or "caData" ("" when none does).
func endpointChange(base, c Credentials) string {
	switch {
	case c.Server != base.Server:
		return "server"
	case c.Insecure != base.Insecure || c.SkipTLS != base.SkipTLS:
		return "insecure"
	case c.CAData != base.CAData || c.TLSServerName != base.TLSServerName:
		return "caData"
	}
	return ""
}

func endpointName(field string) string {
	switch field {
	case "insecure":
		return "TLS verification setting"
	case "caData":
		return "CA"
	}
	return field
}

func fromKubeconfig(kc, ctxName string, insecure bool) (Credentials, error) {
	var c Credentials
	if len(kc) > maxKubeconfigBytes {
		return c, invalid("kubeconfig", "larger than %d bytes", maxKubeconfigBytes)
	}
	cfg, err := clientcmd.Load([]byte(kc))
	if err != nil {
		return c, invalid("kubeconfig", "cannot be parsed")
	}
	name := ctxName
	if name == "" {
		name = cfg.CurrentContext
	}
	if name == "" && len(cfg.Contexts) == 1 {
		for n := range cfg.Contexts {
			name = n
		}
	}
	if name == "" {
		return c, invalid("context", "the kubeconfig has no current context; name one")
	}
	cx, ok := cfg.Contexts[name]
	if !ok || cx == nil {
		return c, invalid("context", "the kubeconfig has no context %q", name)
	}
	cl, ok := cfg.Clusters[cx.Cluster]
	if !ok || cl == nil {
		return c, invalid("kubeconfig", "context %q names a cluster the file does not define", name)
	}
	au, ok := cfg.AuthInfos[cx.AuthInfo]
	if !ok || au == nil {
		return c, invalid("kubeconfig", "context %q names a user the file does not define", name)
	}
	switch {
	case au.Exec != nil:
		return c, invalid("kubeconfig", "the user of context %q uses an exec plugin; plugins run commands on the server and are not supported (use a token or a client certificate)", name)
	case au.AuthProvider != nil:
		return c, invalid("kubeconfig", "the user of context %q uses an auth-provider plugin, which is not supported (use a token or a client certificate)", name)
	case au.Username != "" || au.Password != "":
		return c, invalid("kubeconfig", "basic authentication is not supported")
	case au.Impersonate != "" || au.ImpersonateUID != "" || len(au.ImpersonateGroups) > 0 || len(au.ImpersonateUserExtra) > 0:
		return c, invalid("kubeconfig", "the user impersonates someone; remove 'as' from the kubeconfig")
	case au.TokenFile != "" || au.ClientCertificate != "" || au.ClientKey != "" || cl.CertificateAuthority != "":
		return c, invalid("kubeconfig", "files on the server are not read: embed certificates and keys as *-data fields, and use token, not tokenFile")
	case cl.ProxyURL != "":
		return c, invalid("kubeconfig", "proxy-url is not supported")
	case cl.InsecureSkipTLSVerify && !insecure:
		return c, invalid("kubeconfig", "insecure-skip-tls-verify is refused; give the CA, or set insecure to accept it")
	}
	if cx.Namespace != "" && !kube.ValidNamespace(cx.Namespace) {
		return c, invalid("kubeconfig", "context %q names an invalid namespace", name)
	}
	c = Credentials{
		Server: cl.Server, CAData: string(cl.CertificateAuthorityData), TLSServerName: cl.TLSServerName,
		SkipTLS: cl.InsecureSkipTLSVerify, Token: au.Token,
		ClientCert: string(au.ClientCertificateData), ClientKey: string(au.ClientKeyData),
		FromKubeconfig: true, Namespace: cx.Namespace,
	}
	return c, nil
}

// validate checks the resolved data.
func (c Credentials) validate() error {
	u, err := url.Parse(c.Server)
	switch {
	case c.Server == "":
		return invalid("server", "the API server URL is required")
	case err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "":
		return invalid("server", "must be a URL like https://host:6443")
	case u.Scheme == "http" && !c.Insecure:
		return invalid("server", "http is refused; use https, or set insecure to accept it")
	case u.Scheme != "https" && u.Scheme != "http":
		return invalid("server", "the scheme must be https")
	}
	if c.CAData != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(c.CAData)) {
			return invalid("caData", "no PEM certificate found")
		}
	}
	switch {
	case c.Token != "":
		if len(c.Token) > maxTokenBytes || strings.ContainsFunc(c.Token, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
			return invalid("token", "must not contain spaces or control characters")
		}
		if c.ClientCert != "" || c.ClientKey != "" {
			return invalid("token", "give a token or a client certificate, not both")
		}
	case c.ClientCert != "" || c.ClientKey != "":
		if c.ClientCert == "" || c.ClientKey == "" {
			return invalid("clientCert", "give both clientCert and clientKey")
		}
		if _, err := tls.X509KeyPair([]byte(c.ClientCert), []byte(c.ClientKey)); err != nil {
			return invalid("clientCert", "the certificate and key do not form a pair")
		}
	default:
		return invalid("auth", "give a token, a client certificate and key, or a kubeconfig that has one")
	}
	return nil
}

// cleanDisplayName defaults to id.
func cleanDisplayName(name, id string) (string, error) {
	name = strings.TrimSpace(name)
	switch {
	case name == "":
		return id, nil
	case len(name) > maxDisplayName || !utf8.ValidString(name):
		return "", invalid("displayName", "at most %d characters", maxDisplayName)
	case strings.ContainsFunc(name, func(r rune) bool { return r < ' ' || r == 0x7f }):
		return "", invalid("displayName", "must not contain control characters")
	// Format characters (bidi overrides, zero-width) and line separators make a name read as another one.
	case strings.ContainsFunc(name, func(r rune) bool { return unicode.In(r, unicode.Cc, unicode.Cf, unicode.Zl, unicode.Zp) }):
		return "", invalid("displayName", "must not contain invisible or text-direction characters")
	}
	return name, nil
}

// cleanGroups validates the group names of allowedGroups.
func cleanGroups(gs []string) ([]string, error) {
	out := []string{}
	for _, g := range gs {
		g = strings.TrimSpace(g)
		switch {
		case g == "" || len(g) > 253 || !utf8.ValidString(g):
			return nil, invalid("allowedGroups", "invalid group name")
		case strings.ContainsFunc(g, func(r rune) bool { return r <= ' ' || r == 0x7f }):
			return nil, invalid("allowedGroups", "group names must not contain spaces or control characters")
		}
		out = append(out, g)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
