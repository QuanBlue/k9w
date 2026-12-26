// Package config loads and validates the k9w server configuration.
package config

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
	_ "time/tzdata"

	"github.com/QuanBlue/k9w/internal/audit"
	"github.com/QuanBlue/k9w/internal/netguard"
	"github.com/QuanBlue/k9w/internal/roles"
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
	// AI is the assistant. It sends cluster data the user can read to a model
	// provider, so it is off by default and needs Config.AIConfig.
	AI bool `json:"ai"`
	// History records how objects change (internal/history); on by default.
	History bool `json:"history,omitempty"`
	// RightSizing is the view that suggests requests and limits from real use. It is
	// off by default; this is the default of the switch in Admin > Clusters, which
	// overrides it at runtime (--rightsizing, rightsizing.enabled).
	RightSizing bool `json:"rightsizing"`
	// TrafficMap is the service-to-service traffic map (:traffic / :tm). Off by
	// default; this is the default of the per-cluster switch in Admin > Clusters,
	// which overrides it at runtime (--traffic-map, trafficMap.enabled). Reading
	// needs no write permission, so read-only mode does not turn it off.
	TrafficMap bool `json:"trafficmap"`
	// Security is the deployment default of the per-cluster security check.
	Security bool `json:"security"`
	// Debug is the master switch for debug containers (--feature-debug):
	// ephemeral, copy pod, and node (with --debug-node-enabled). Also needs Exec.
	// Serialized in /api/me via the structured debug object.
	Debug bool `json:"-"`
}

// DefaultFeatures returns the safe defaults from spec section 10.
func DefaultFeatures() Features {
	return Features{ReadOnly: true, History: true}
}

// Mode is how k9w reaches the cluster and authenticates users.
type Mode string

// Modes.
const (
	// ModeDev: local kubeconfig, no login, loopback only.
	ModeDev Mode = "dev"
	// ModeLocal: kubeconfig + impersonation + local accounts from a file
	// (ADR 0002 item 6). For development and testing.
	ModeLocal Mode = "local"
	// ModeInCluster: ServiceAccount + impersonation + accounts in Secrets.
	ModeInCluster Mode = "in-cluster"
)

// Defaults for the auth settings (spec 11.3).
const (
	DefaultSessionIdle     = 30 * time.Minute
	DefaultSessionAbsolute = 12 * time.Hour
	// MaxSessionAbsolute caps --session-absolute-timeout: one login lasts at most this long.
	MaxSessionAbsolute = 12 * time.Hour
	// DefaultTOTPIssuer is the name authenticator apps show.
	DefaultTOTPIssuer = "k9w"
	DefaultExecIdle   = 15 * time.Minute
	// DefaultExecMaxLifetime closes a shell however busy it is.
	DefaultExecMaxLifetime = 4 * time.Hour
	// DefaultMaxShellsPerUser caps the shells one user has open at once.
	// Deprecated: --max-shells-per-user is an alias of --terminal-max-sessions.
	DefaultMaxShellsPerUser = 8
	// DefaultTerminalMaxSessions caps the terminals (shells and debug
	// sessions) one user has open at once, over all their connections.
	DefaultTerminalMaxSessions = 8
	MinTerminalMaxSessions     = 1
	MaxTerminalMaxSessions     = 32
	// DefaultTerminalFileMaxBytes is the largest file uploaded to or
	// downloaded from a container through a terminal.
	DefaultTerminalFileMaxBytes int64 = 20 << 20
	MinTerminalFileMaxBytes     int64 = 1 << 20
	MaxTerminalFileMaxBytes     int64 = 1 << 30
	// DefaultStreamRecheck is how often what is open (shells, log follows,
	// watches) is checked against the cluster's RBAC again.
	DefaultStreamRecheck = 60 * time.Second
)

// Defaults for the restore fence and the outage window (ADR 0016).
const (
	DefaultStateReadTimeout     = 20 * time.Second
	DefaultStateUnreadableAfter = 2 * time.Minute
)

// DefaultGroups is the default impersonation group allowlist.
var DefaultGroups = []string{"k9w:viewer", "k9w:editor", roles.SuperAdmin}

// Config is the validated server configuration.
type Config struct {
	Mode   Mode
	Listen string
	// ExternalURL is the URL browsers use to reach k9w. Its origin is what the
	// WebSocket Origin check compares against.
	ExternalURL *url.URL
	// BasePath is the path of the external URL without a trailing slash:
	// "" at the root, else "/a/k9w" (docs/api.md D.1).
	BasePath string

	// Dev is Mode == ModeDev, kept for callers.
	Dev bool
	// Kubeconfig is an explicit kubeconfig path (dev and local mode). Empty
	// in dev mode means the client-go default loading rules.
	Kubeconfig string
	// Context selects a kubeconfig context. Empty means the current context.
	Context string
	// UsersFile is the file-backed user store (local mode only).
	UsersFile string
	// DataDir is a directory for audit.jsonl in a cluster (--data-dir, a mounted
	// volume); empty keeps the latest events in memory. Several replicas write no
	// audit file. A stats.json found there is added once to the statistics in the
	// Secret k9w-stats. Local mode uses the directory of UsersFile.
	DataDir string
	// AuditFile is a file the audit log is also written to (--audit-file,
	// in-cluster only, on a mounted volume, one replica only). It wins over
	// DataDir for the audit log.
	AuditFile string
	// AuditReads says which reads the audit log has (--audit-reads); empty is off.
	AuditReads audit.ReadLevel
	// AuditWebhook posts the audit log to an HTTP endpoint (--audit-webhook-url).
	AuditWebhook AuditWebhook
	// Replicas is how many replicas of k9w run (--replicas). With more than one,
	// the sign-in state is shared through Secrets (docs/security.md, "Replicas").
	Replicas int
	// ReplicaName names this replica in the audit view: the pod name (POD_NAME),
	// else the host name.
	ReplicaName string
	// AIConfig is the assistant configuration file (--ai-config). It is read
	// later by the app, not here. Ignored unless Features.AI is on.
	AIConfig string
	// ClustersConfig is the declarative remote clusters YAML file (--clusters-config).
	// Read by the app at startup; clusters declared there are read-only on the web
	// and take precedence over stored ones with the same id.
	ClustersConfig string
	// MetricsConfig is the optional per-cluster Prometheus / VictoriaMetrics metrics
	// sources file (--metrics-config, env K9W_METRICS_CONFIG).
	MetricsConfig string

	// TrustedProxies are the CIDRs whose X-Forwarded-For is believed.
	TrustedProxies []netip.Prefix
	// ProtectedNamespaces are namespaces only k9w:super-admin may reach through
	// k9w (reads, writes, logs, exec, Helm). In-cluster the default is k9w's
	// own namespace; in dev and local mode it is empty.
	ProtectedNamespaces []string
	// ProtectSystemNamespaces refuses kube-system, kube-public and
	// kube-node-lease to everyone but k9w:super-admin on every cluster
	// (--protect-system-namespaces, default true).
	ProtectSystemNamespaces bool
	// ReleaseObjects is the --protect-release-namespace=objects mode: k9w's
	// own namespace is shared with other software, so it stays visible and is
	// read-only for everyone but k9w:super-admin, and only k9w's own objects
	// (ReleaseName, ReleaseFullname, ReleaseObjectNames) are hidden. False: the
	// whole namespace is hidden (the default).
	ReleaseObjects bool
	// ReleaseNamespace is the namespace k9w runs in, set with ReleaseObjects.
	ReleaseNamespace string
	// ReleaseName is the Helm release, ReleaseFullname the chart's fullname
	// (the prefix of the names of its objects) and ReleaseObjectNames more
	// exact object names (an existing ServiceAccount or claim); set by the
	// chart, required with ReleaseObjects.
	ReleaseName        string
	ReleaseFullname    string
	ReleaseObjectNames []string
	// TOTPIssuer is the issuer in the otpauth label, issuer:username.
	TOTPIssuer  string
	SessionIdle time.Duration
	SessionMax  time.Duration
	// ClusterAllowCIDRs and ClusterDenyCIDRs adjust which addresses a remote
	// cluster may be dialed at (--cluster-allow-cidrs, --cluster-deny-cidrs).
	// Link-local and unspecified addresses are refused whatever these say.
	ClusterAllowCIDRs, ClusterDenyCIDRs []netip.Prefix
	// AIAllowCIDRs and AIDenyCIDRs do the same for the model providers of the
	// assistant (--ai-allow-cidrs, --ai-deny-cidrs). Private and, in local mode,
	// loopback addresses are allowed by default there (self-hosted models);
	// link-local, cloud metadata and k9w's own cluster are refused.
	AIAllowCIDRs, AIDenyCIDRs []netip.Prefix
	// Groups is the impersonation group allowlist.
	Groups []string
	// AccessNamespaces are the namespaces whose per-namespace access-table groups
	// (k9w:ns:<ns>:<viewer|editor|admin>) k9w's in-cluster ServiceAccount is
	// allowed to impersonate (--access-namespaces, env K9W_ACCESS_NAMESPACES;
	// Helm rbac.accessNamespaces). Empty when none are configured or unknown.
	AccessNamespaces []string
	// InstallName names this install (--install-name): k9w impersonates the one
	// user k9w:install:<InstallName> for every account on every cluster. Default:
	// the namespace in a cluster (one release per namespace), "local" otherwise.
	InstallName string

	// HistoryRetention and HistoryMaxVersions bound the object change history
	// (Features.History).
	HistoryRetention   time.Duration
	HistoryMaxVersions int
	// VolumeStats reads the used space of volumes from the kubelets (--volume-stats).
	VolumeStats VolumeStats
	// RightSizing is the sampling of the right-sizing view.
	RightSizing RightSizing
	// TrafficMap configures the traffic map metrics source.
	TrafficMap    TrafficMap
	SecurityCheck SecurityCheck
	// Debug configures debug containers (ephemeral, copy pod, node).
	Debug Debug

	// Alerts sends alerts to a Telegram group (--alerts).
	Alerts Alerts
	// AlertsListen is the address of the listener that receives alerts from
	// Prometheus and vmalert (--alerts-listen); empty: off.
	AlertsListen string
	// AlertsIngestOnMain also serves the two ingest routes (POST api/v2/alerts and
	// webhook) on the main listener, behind the normal Ingress (--alerts-ingest-on-main).
	AlertsIngestOnMain bool

	// ObjectBackup schedules backups to S3-compatible object storage
	// (--backup-*); off without a bucket.
	ObjectBackup ObjectBackup

	Features Features
	// PortForwardOrigin is --port-forward-origin: "" or the origin
	// ("https://pf.example.com") port forwards are served on, apart from the
	// app. Ignored unless Features.PortForward is on.
	PortForwardOrigin string

	// MaxSubscriptions per WebSocket connection (subscriptions plus logs; log
	// streams may go ws.DefaultLogHeadroom past it).
	MaxSubscriptions int
	// MaxExecSessions per WebSocket connection.
	MaxExecSessions int
	// ExecIdleTimeout ends a shell without input.
	ExecIdleTimeout time.Duration
	// ExecMaxLifetime ends a shell that has been open this long.
	ExecMaxLifetime time.Duration
	// MaxShellsPerUser is the cap on one user's open shells, over all sockets of
	// this replica.
	MaxShellsPerUser int
	// TerminalMaxSessions caps the terminals (shells and debug sessions) of
	// one user, over all their connections (live: terminal-max-sessions).
	TerminalMaxSessions int
	// TerminalFileMaxBytes caps one file transfer through a terminal (live:
	// terminal-file-max-bytes).
	TerminalFileMaxBytes int64
	// StreamRecheckInterval is how often open streams are checked against RBAC.
	StreamRecheckInterval time.Duration

	StateReadTimeout     time.Duration
	StateUnreadableAfter time.Duration

	LogLevel slog.Level
	Timezone string

	// IgnoreSettings is --ignore-settings: do not apply settings.json (local
	// mode). Load itself ignores it; the supervisor in cmd/k9w acts on it.
	IgnoreSettings bool
	// Sources says where each flag's value came from: "default", "env" or
	// "flag". Usage is the help text of each flag.
	Sources map[string]string
	Usage   map[string]string
}

// AuditWebhook is where audit events are posted. An empty URL turns it off.
type AuditWebhook struct {
	URL string
	// TokenFile holds a bearer token, read again for every request.
	TokenFile string
	// CAFile holds the PEM certificates that may sign the server's certificate,
	// instead of the system roots.
	CAFile string
	// Format is audit.FormatNDJSON or audit.FormatLoki; LokiTenant the tenant
	// of a Loki that has several (X-Scope-OrgID).
	Format, LokiTenant string
	// AllowHTTP accepts a plain http URL beyond loopback, such as a Loki in the
	// same cluster. Never with a token.
	AllowHTTP bool
}

// ParseURL is ParseWebhookURL, with http accepted when AllowHTTP says so.
func (w AuditWebhook) ParseURL() (*url.URL, error) {
	if rest, ok := strings.CutPrefix(w.URL, "http://"); ok && w.AllowHTTP {
		u, err := ParseWebhookURL("https://" + rest)
		if err != nil {
			return nil, err
		}
		u.Scheme = "http"
		return u, nil
	}
	return ParseWebhookURL(w.URL)
}

var lokiTenantRe = regexp.MustCompile(`^[A-Za-z0-9._()!*'-]{0,150}$`)

// MaxReplicas is the largest --replicas: every replica reads the shared Secrets
// and keeps its own limits in memory.
const MaxReplicas = 10

// Shared reports whether sign-in state must be shared between replicas.
func (c *Config) Shared() bool { return c.Replicas > 1 }

// Origin returns the serialized origin of the external URL, as a browser
// would send it in the Origin header.
func (c *Config) Origin() string {
	return Origin(c.ExternalURL)
}

// AppURL is the URL of the app: origin, base path and a trailing slash.
func (c *Config) AppURL() string {
	return c.Origin() + c.BasePath + "/"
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
//
// The mode follows from the flags: --dev-kubeconfig is dev mode,
// --kubeconfig is local mode, and neither inside a pod (the
// KUBERNETES_SERVICE_HOST variable is set) is in-cluster mode.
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
	hookHTTPDef, hookHTTPErr := envBool("K9W_AUDIT_WEBHOOK_ALLOW_HTTP", false)
	if hookHTTPErr != nil {
		return nil, hookHTTPErr
	}
	sysNSDefault, sysNSErr := envBool("K9W_PROTECT_SYSTEM_NAMESPACES", true)
	if sysNSErr != nil {
		return nil, sysNSErr
	}
	envDur := func(k string, def time.Duration) (time.Duration, error) {
		v := getenv(k)
		if v == "" {
			return def, nil
		}
		d, err := time.ParseDuration(v)
		if err != nil {
			return 0, fmt.Errorf("%s: invalid duration %q", k, v)
		}
		return d, nil
	}

	var (
		listen         = fs.String("listen", env("K9W_LISTEN", DefaultListen), "address to listen on (env K9W_LISTEN)")
		externalURL    = fs.String("external-url", env("K9W_EXTERNAL_URL", ""), "URL browsers use to reach k9w, with an optional base path (https://admin.example.com/k9w); required outside dev mode (env K9W_EXTERNAL_URL)")
		pfOrigin       = fs.String("port-forward-origin", env("K9W_PORT_FORWARD_ORIGIN", ""), "serve port forwards on this origin (https://pf.example.com) instead of below the external URL: the same server, picked by the Host header (env K9W_PORT_FORWARD_ORIGIN)")
		kubeCtx        = fs.String("context", "", "kubeconfig context in dev and local mode (default: current context)")
		logLevel       = fs.String("log-level", env("K9W_LOG_LEVEL", "info"), "log level: debug, info, warn, error (env K9W_LOG_LEVEL)")
		timezone       = fs.String("timezone", env("K9W_TIMEZONE", ""), "display timezone for statistics, audit logs, alerts and timestamps: IANA name such as Asia/Ho_Chi_Minh, UTC, or empty for browser local (env K9W_TIMEZONE)")
		kubeconfig     = fs.String("kubeconfig", env("K9W_KUBECONFIG", ""), "local mode: kubeconfig whose identity may impersonate users; needs --users-file (env K9W_KUBECONFIG)")
		usersFile      = fs.String("users-file", env("K9W_USERS_FILE", ""), "local mode: file-backed user store (env K9W_USERS_FILE)")
		dataDir        = fs.String("data-dir", env("K9W_DATA_DIR", ""), "in-cluster, one replica: writable directory (a volume) for the audit log; empty keeps the latest events in memory (env K9W_DATA_DIR)")
		auditFile      = fs.String("audit-file", env("K9W_AUDIT_FILE", ""), "in-cluster, one replica: file on a volume the audit log is also written to, as JSON lines (env K9W_AUDIT_FILE)")
		auditReads     = fs.String("audit-reads", env("K9W_AUDIT_READS", "off"), "reads to record in the audit log (stdout and the webhook): off, objects (describe, YAML, logs, history) or all (also lists and overviews); refused reads are always recorded (env K9W_AUDIT_READS)")
		hookURL        = fs.String("audit-webhook-url", env("K9W_AUDIT_WEBHOOK_URL", ""), "also post audit events, as batches of JSON lines, to this https URL (http only for loopback) (env K9W_AUDIT_WEBHOOK_URL)")
		hookToken      = fs.String("audit-webhook-token-file", env("K9W_AUDIT_WEBHOOK_TOKEN_FILE", ""), "file with the bearer token sent to --audit-webhook-url (env K9W_AUDIT_WEBHOOK_TOKEN_FILE)")
		hookFormat     = fs.String("audit-webhook-format", env("K9W_AUDIT_WEBHOOK_FORMAT", audit.FormatNDJSON), "format of --audit-webhook-url: ndjson, or loki for the push API of Grafana Loki (https://<loki>/loki/api/v1/push) (env K9W_AUDIT_WEBHOOK_FORMAT)")
		hookTenant     = fs.String("audit-webhook-loki-tenant", env("K9W_AUDIT_WEBHOOK_LOKI_TENANT", ""), "tenant (X-Scope-OrgID) of a Loki with several (env K9W_AUDIT_WEBHOOK_LOKI_TENANT)")
		hookHTTP       = fs.Bool("audit-webhook-allow-http", hookHTTPDef, "accept an http URL for --audit-webhook-url: the events cross the network unencrypted (not with a token) (env K9W_AUDIT_WEBHOOK_ALLOW_HTTP)")
		hookCA         = fs.String("audit-webhook-ca-file", env("K9W_AUDIT_WEBHOOK_CA_FILE", ""), "file with the CA certificates that sign the certificate of --audit-webhook-url, instead of the system roots (env K9W_AUDIT_WEBHOOK_CA_FILE)")
		replicas       = fs.String("replicas", env("K9W_REPLICAS", "1"), "in-cluster: how many replicas of k9w run; they share their state through Secrets and divide the assistant's requests per minute between them. Set it to the real number of replicas (env K9W_REPLICAS)")
		aiConfig       = fs.String("ai-config", env("K9W_AI_CONFIG", ""), "path to the AI assistant configuration; required with --feature-ai in dev mode, optional with accounts (an admin can configure the assistant on the web) (env K9W_AI_CONFIG)")
		clustersConfig = fs.String("clusters-config", env("K9W_CLUSTERS_CONFIG", ""), "path to a declarative remote clusters configuration file (YAML); clusters named there are read-only on the web and take precedence over stored ones (env K9W_CLUSTERS_CONFIG)")
		metricsConfig  = fs.String("metrics-config", env("K9W_METRICS_CONFIG", ""), "path to per-cluster Prometheus / VictoriaMetrics metrics sources configuration (env K9W_METRICS_CONFIG)")
		proxies        = fs.String("trusted-proxies", env("K9W_TRUSTED_PROXIES", ""), "comma-separated CIDRs whose X-Forwarded-For is trusted (env K9W_TRUSTED_PROXIES)")
		protectedNS    = fs.String("protected-namespaces", env("K9W_PROTECTED_NAMESPACES", ""), "comma-separated namespaces only k9w administrators may reach through k9w; in a cluster they are added to k9w's own namespace, which is always protected; '-' alone protects nothing (env K9W_PROTECTED_NAMESPACES)")
		protectSysNS   = fs.Bool("protect-system-namespaces", sysNSDefault, "only k9w:super-admin reaches kube-system, kube-public and kube-node-lease through k9w, on every cluster (their ConfigMaps and logs often hold cluster tokens); false lets Kubernetes RBAC decide (env K9W_PROTECT_SYSTEM_NAMESPACES)")
		relNS          = fs.String("protect-release-namespace", env("K9W_PROTECT_RELEASE_NAMESPACE", "namespace"), "in a cluster: namespace hides k9w's whole namespace from everyone but k9w administrators (the default); objects, for a namespace shared with other software, shows the namespace read-only and hides only k9w's own objects (needs --release-name and --release-fullname) (env K9W_PROTECT_RELEASE_NAMESPACE)")
		relName        = fs.String("release-name", env("K9W_RELEASE_NAME", ""), "the Helm release name, for --protect-release-namespace=objects (env K9W_RELEASE_NAME)")
		relFull        = fs.String("release-fullname", env("K9W_FULLNAME", ""), "the chart's fullname, the prefix of its objects' names, for --protect-release-namespace=objects (env K9W_FULLNAME)")
		relNames       = fs.String("release-object-names", env("K9W_RELEASE_OBJECT_NAMES", ""), "comma-separated exact names of more objects of k9w in its namespace (an existing ServiceAccount or claim), for --protect-release-namespace=objects (env K9W_RELEASE_OBJECT_NAMES)")
		allowCIDRs     = fs.String("cluster-allow-cidrs", env("K9W_CLUSTER_ALLOW_CIDRS", ""), "comma-separated CIDRs a remote cluster's API server may be in even where the default refuses them (loopback and k9w's own cluster when k9w runs in a cluster); link-local addresses stay refused (env K9W_CLUSTER_ALLOW_CIDRS)")
		denyCIDRs      = fs.String("cluster-deny-cidrs", env("K9W_CLUSTER_DENY_CIDRS", ""), "comma-separated CIDRs a remote cluster's API server must not be in, in addition to link-local and unspecified addresses; the word private stands for 10/8, 172.16/12, 192.168/16, 100.64/10 and fc00::/7 (env K9W_CLUSTER_DENY_CIDRS)")
		aiAllow        = fs.String("ai-allow-cidrs", env("K9W_AI_ALLOW_CIDRS", ""), "comma-separated CIDRs a model provider may be in even where the default refuses them (loopback when k9w runs in a cluster, k9w's own cluster); link-local and cloud metadata addresses stay refused (env K9W_AI_ALLOW_CIDRS)")
		aiDeny         = fs.String("ai-deny-cidrs", env("K9W_AI_DENY_CIDRS", ""), "comma-separated CIDRs a model provider must not be in, for example the pod and service networks; private addresses are allowed by default so that a model server on the LAN works, the word private refuses them all (env K9W_AI_DENY_CIDRS)")
		groups         = fs.String("groups", env("K9W_GROUPS", strings.Join(DefaultGroups, ",")), "comma-separated impersonation group allowlist (env K9W_GROUPS)")
		accessNS       = fs.String("access-namespaces", env("K9W_ACCESS_NAMESPACES", ""), "in-cluster: comma-separated namespaces allowed for per-namespace access-table impersonation (Helm rbac.accessNamespaces; empty = none/unknown) (env K9W_ACCESS_NAMESPACES)")
		installName    = fs.String("install-name", env("K9W_INSTALL_NAME", ""), "name of this install: k9w impersonates the user k9w:install:<name> for every account (the credential may impersonate that user only); default: k9w's namespace in a cluster, 'local' otherwise (env K9W_INSTALL_NAME)")
		dev            devKubeconfig
	)
	ignoreSettings := fs.Bool("ignore-settings", false, "local mode: do not apply settings.json (the settings changed in the admin console) next to the users file; 'k9w settings reset' removes it")
	fs.Var(&dev, "dev-kubeconfig", "dev mode: use a local kubeconfig (optional =path, else $KUBECONFIG, else ~/.kube/config); binds 127.0.0.1 only and skips login")

	f := DefaultFeatures()
	var err error
	ob, err := objectBackupFlags(fs, getenv)
	if err != nil {
		return nil, err
	}
	vs, err := volumeStatsFlags(fs, getenv)
	if err != nil {
		return nil, err
	}
	rs, err := rightSizingFlags(fs, getenv, &f.RightSizing)
	if err != nil {
		return nil, err
	}
	tm, err := trafficMapFlags(fs, getenv, &f.TrafficMap)
	if err != nil {
		return nil, err
	}
	sc, err := securityFlags(fs, getenv, &f.Security)
	if err != nil {
		return nil, err
	}
	dbg, dbgImagesRaw, dbgClustersRaw, err := debugFlags(fs, getenv, &f.Debug)
	if err != nil {
		return nil, err
	}
	al, err := alertsFlags(fs, getenv)
	if err != nil {
		return nil, err
	}
	alertsListen := alertsListenFlag(fs, getenv)
	alertsOnMainDef, err := envBool("K9W_ALERTS_INGEST_ON_MAIN", false)
	if err != nil {
		return nil, err
	}
	alertsOnMain := alertsIngestOnMainFlag(fs, alertsOnMainDef)
	if f.ReadOnly, err = envBool("K9W_READ_ONLY", f.ReadOnly); err != nil {
		return nil, err
	}
	if f.Exec, err = envBool("K9W_FEATURE_EXEC", f.Exec); err != nil {
		return nil, err
	}
	if f.SecretReveal, err = envBool("K9W_FEATURE_SECRET_REVEAL", f.SecretReveal); err != nil {
		return nil, err
	}
	if f.PortForward, err = envBool("K9W_FEATURE_PORT_FORWARD", f.PortForward); err != nil {
		return nil, err
	}
	if f.AI, err = envBool("K9W_FEATURE_AI", f.AI); err != nil {
		return nil, err
	}
	if f.History, err = envBool("K9W_HISTORY", f.History); err != nil {
		return nil, err
	}
	historyDays, historyVersions := 30, 50
	for name, v := range map[string]*int{"K9W_HISTORY_RETENTION_DAYS": &historyDays, "K9W_HISTORY_MAX_VERSIONS": &historyVersions} {
		if s := getenv(name); s != "" {
			if *v, err = strconv.Atoi(s); err != nil {
				return nil, fmt.Errorf("%s: invalid number %q", name, s)
			}
		}
	}
	// A second factor is mandatory with accounts. The flag and env var stay only to
	// refuse a configuration that still turns it off.
	require2FA, err := envBool("K9W_REQUIRE_2FA", true)
	if err != nil {
		return nil, err
	}
	idle, err := envDur("K9W_SESSION_IDLE_TIMEOUT", DefaultSessionIdle)
	if err != nil {
		return nil, err
	}
	absolute, err := envDur("K9W_SESSION_ABSOLUTE_TIMEOUT", DefaultSessionAbsolute)
	if err != nil {
		return nil, err
	}
	totpIssuer := env("K9W_TOTP_ISSUER", DefaultTOTPIssuer)
	execIdle, err := envDur("K9W_EXEC_IDLE_TIMEOUT", DefaultExecIdle)
	if err != nil {
		return nil, err
	}
	execLife, err := envDur("K9W_EXEC_MAX_LIFETIME", DefaultExecMaxLifetime)
	if err != nil {
		return nil, err
	}
	streamRecheck, err := envDur("K9W_STREAM_RECHECK_INTERVAL", DefaultStreamRecheck)
	if err != nil {
		return nil, err
	}
	stateRead, err := envDur("K9W_STATE_READ_TIMEOUT", DefaultStateReadTimeout)
	if err != nil {
		return nil, err
	}
	stateUnreadable, err := envDur("K9W_STATE_UNREADABLE_AFTER", DefaultStateUnreadableAfter)
	if err != nil {
		return nil, err
	}
	shells := DefaultMaxShellsPerUser
	if v := getenv("K9W_MAX_SHELLS_PER_USER"); v != "" {
		if shells, err = strconv.Atoi(v); err != nil {
			return nil, fmt.Errorf("K9W_MAX_SHELLS_PER_USER: invalid number %q", v)
		}
	}
	termSessions := DefaultTerminalMaxSessions
	if v := getenv("K9W_TERMINAL_MAX_SESSIONS"); v != "" {
		if termSessions, err = strconv.Atoi(strings.TrimSpace(v)); err != nil {
			return nil, fmt.Errorf("K9W_TERMINAL_MAX_SESSIONS: invalid number %q", v)
		}
	}
	termFileMax := DefaultTerminalFileMaxBytes
	if v := getenv("K9W_TERMINAL_FILE_MAX_BYTES"); v != "" {
		if termFileMax, err = strconv.ParseInt(strings.TrimSpace(v), 10, 64); err != nil {
			return nil, fmt.Errorf("K9W_TERMINAL_FILE_MAX_BYTES: invalid number %q", v)
		}
	}
	fs.BoolVar(&f.ReadOnly, "read-only", f.ReadOnly, "refuse all write actions; --read-only=false allows edit, delete, scale and restart, with a two-factor step-up outside dev mode (env K9W_READ_ONLY)")
	fs.BoolVar(&f.Exec, "feature-exec", f.Exec, "allow shells into containers; needs a two-factor step-up outside dev mode (env K9W_FEATURE_EXEC)")
	fs.BoolVar(&f.SecretReveal, "feature-secret-reveal", f.SecretReveal, "allow revealing Secret values (and so editing Secrets); needs a two-factor step-up outside dev mode (env K9W_FEATURE_SECRET_REVEAL)")
	fs.BoolVar(&f.PortForward, "feature-port-forward", f.PortForward, "allow port forwarding, an HTTP proxy to pod ports; needs a two-factor step-up outside dev mode (env K9W_FEATURE_PORT_FORWARD)")
	fs.BoolVar(&f.AI, "feature-ai", f.AI, "enable the AI assistant: it sends cluster data the user can read to the model providers in --ai-config or the admin console (env K9W_FEATURE_AI)")
	fs.BoolVar(&f.History, "history", f.History, "record how objects of k9w's own cluster change, through k9w and outside it; needs list and watch on those kinds (env K9W_HISTORY)")
	fs.IntVar(&historyDays, "history-retention-days", historyDays, "how long a version of the object history is kept, 1 to 365 days (env K9W_HISTORY_RETENTION_DAYS)")
	fs.IntVar(&historyVersions, "history-max-versions", historyVersions, "how many versions of one object the history keeps, 2 to 500 (env K9W_HISTORY_MAX_VERSIONS)")
	fs.BoolVar(&require2FA, "require-2fa", require2FA, "removed: a second factor (TOTP or passkey) is always required with accounts; k9w refuses to start with =false (env K9W_REQUIRE_2FA)")
	fs.StringVar(&totpIssuer, "totp-issuer", totpIssuer, "name authenticator apps show for the TOTP account, as issuer:username (env K9W_TOTP_ISSUER)")
	fs.DurationVar(&idle, "session-idle-timeout", idle, "end sessions idle this long; default 30m, never above the absolute timeout (env K9W_SESSION_IDLE_TIMEOUT)")
	fs.DurationVar(&absolute, "session-absolute-timeout", absolute, "end sessions this long after login; default and maximum 12h (env K9W_SESSION_ABSOLUTE_TIMEOUT)")
	fs.DurationVar(&execIdle, "exec-idle-timeout", execIdle, "close a shell after this long without input (env K9W_EXEC_IDLE_TIMEOUT)")
	fs.DurationVar(&execLife, "exec-max-lifetime", execLife, "close a shell that has been open this long, busy or not (env K9W_EXEC_MAX_LIFETIME)")
	fs.IntVar(&shells, "max-shells-per-user", shells, "deprecated alias of --terminal-max-sessions, used when that is not set (env K9W_MAX_SHELLS_PER_USER)")
	fs.IntVar(&termSessions, "terminal-max-sessions", termSessions, "how many terminals (shells and debug sessions) one user may have open at once over all their browser tabs, 1 to 32, on each replica (env K9W_TERMINAL_MAX_SESSIONS)")
	fs.Int64Var(&termFileMax, "terminal-file-max-bytes", termFileMax, "largest file uploaded to or downloaded from a container through a terminal, 1048576 (1 MiB) to 1073741824 (1 GiB) (env K9W_TERMINAL_FILE_MAX_BYTES)")
	fs.DurationVar(&stateRead, "state-read-timeout", stateRead, "time allowed to read the keys for each restore check, 5s to 2m (env K9W_STATE_READ_TIMEOUT)")
	fs.DurationVar(&stateUnreadable, "state-unreadable-after", stateUnreadable, "pause new requests after continuous keys read failures, 30s to 15m and at least the read timeout (env K9W_STATE_UNREADABLE_AFTER)")
	fs.DurationVar(&streamRecheck, "stream-recheck-interval", streamRecheck, "how often open shells, log follows and watches are checked against the cluster's RBAC again (env K9W_STREAM_RECHECK_INTERVAL)")

	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	if fs.NArg() > 0 {
		return nil, fmt.Errorf("unexpected argument %q (use --dev-kubeconfig=PATH, with '=')", fs.Arg(0))
	}
	if termSessions == 0 {
		termSessions = -1 // refused below: zero is not a setting
	}
	if err := ValidateTerminalMaxSessions(termSessions); err != nil {
		return nil, err
	}
	if termFileMax == 0 {
		termFileMax = -1
	}
	if err := ValidateTerminalFileMaxBytes(termFileMax); err != nil {
		return nil, err
	}
	if historyDays < 1 || historyDays > 365 {
		return nil, errors.New("--history-retention-days must be between 1 and 365")
	}
	if historyVersions < 2 || historyVersions > 500 {
		return nil, errors.New("--history-max-versions must be between 2 and 500")
	}
	if !require2FA {
		return nil, errors.New("--require-2fa=false (or K9W_REQUIRE_2FA=false) is no longer supported: a second factor (TOTP or passkey) is mandatory with accounts; remove the setting")
	}
	// An idle timeout nobody set follows the absolute one, so a single
	// login lasts the whole session even when the absolute timeout is lowered.
	idleSet := getenv("K9W_SESSION_IDLE_TIMEOUT") != ""
	fs.Visit(func(f *flag.Flag) { idleSet = idleSet || f.Name == "session-idle-timeout" })
	if !idleSet && absolute < idle {
		idle = absolute
	}

	c := &Config{
		Listen:     *listen,
		Context:    *kubeCtx,
		UsersFile:  ExpandHome(*usersFile, getenv),
		DataDir:    ExpandHome(*dataDir, getenv),
		AuditFile:  ExpandHome(*auditFile, getenv),
		AuditReads: audit.ReadLevel(strings.TrimSpace(*auditReads)),
		AuditWebhook: AuditWebhook{
			URL:       strings.TrimSpace(*hookURL),
			TokenFile: ExpandHome(*hookToken, getenv),
			CAFile:    ExpandHome(*hookCA, getenv),
			Format:    *hookFormat, LokiTenant: strings.TrimSpace(*hookTenant), AllowHTTP: *hookHTTP,
		},
		ReplicaName:      ReplicaName(getenv),
		AIConfig:         ExpandHome(*aiConfig, getenv),
		ClustersConfig:   ExpandHome(*clustersConfig, getenv),
		MetricsConfig:    ExpandHome(strings.TrimSpace(*metricsConfig), getenv),
		TOTPIssuer:       totpIssuer,
		SessionIdle:      idle,
		SessionMax:       absolute,
		ExecIdleTimeout:  execIdle,
		ExecMaxLifetime:  execLife,
		MaxShellsPerUser: shells,

		TerminalMaxSessions:  termSessions,
		TerminalFileMaxBytes: termFileMax,

		StreamRecheckInterval: streamRecheck,
		StateReadTimeout:      stateRead,
		StateUnreadableAfter:  stateUnreadable,
		Features:              f,
		HistoryRetention:      time.Duration(historyDays) * 24 * time.Hour,
		HistoryMaxVersions:    historyVersions,
		VolumeStats:           *vs,
		RightSizing:           *rs,
		TrafficMap:            *tm,
		SecurityCheck:         *sc,
		Debug:                 *dbg,
		Alerts:                *al,
		AlertsListen:          *alertsListen,
		AlertsIngestOnMain:    *alertsOnMain,
		ObjectBackup:          *ob,
		MaxSubscriptions:      12, // the Pulses dashboard holds eight table subscriptions, the header one more
		MaxExecSessions:       2,
		IgnoreSettings:        *ignoreSettings,
		Sources:               map[string]string{},
		Usage:                 map[string]string{},
	}
	visited := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { visited[f.Name] = true })
	fs.VisitAll(func(f *flag.Flag) {
		c.Usage[f.Name] = f.Usage
		c.Sources[f.Name] = "default"
		envName := "K9W_" + strings.ToUpper(strings.ReplaceAll(f.Name, "-", "_"))
		if f.Name == "release-fullname" {
			envName = "K9W_FULLNAME"
		}
		switch {
		case visited[f.Name]:
			c.Sources[f.Name] = "flag"
		case f.Name != "context" && f.Name != "dev-kubeconfig" && f.Name != "ignore-settings" && getenv(envName) != "":
			c.Sources[f.Name] = "env"
		}
	})
	// The old per-user shell cap still applies when only it is set; above the
	// new range it is cut to the maximum.
	if s := c.Sources["max-shells-per-user"]; (s == "flag" || s == "env") && c.Sources["terminal-max-sessions"] == "default" &&
		c.MaxShellsPerUser >= 1 && c.MaxShellsPerUser <= 100 {
		c.TerminalMaxSessions = min(c.MaxShellsPerUser, MaxTerminalMaxSessions)
	}
	switch {
	case dev.set && *kubeconfig != "":
		return nil, errors.New("--dev-kubeconfig and --kubeconfig exclude each other")
	case dev.set:
		c.Mode, c.Kubeconfig = ModeDev, ExpandHome(dev.path, getenv)
	case *kubeconfig != "":
		c.Mode, c.Kubeconfig = ModeLocal, ExpandHome(*kubeconfig, getenv)
	case getenv("KUBERNETES_SERVICE_HOST") != "" && getenv("KUBERNETES_SERVICE_PORT") != "":
		c.Mode = ModeInCluster
	default:
		return nil, ErrNoMode
	}
	c.Dev = c.Mode == ModeDev
	if err := c.LogLevel.UnmarshalText([]byte(*logLevel)); err != nil {
		return nil, fmt.Errorf("--log-level: %w", err)
	}
	if c.Timezone, err = ValidateTimezone(*timezone); err != nil {
		return nil, fmt.Errorf("--timezone: %w", err)
	}
	if c.Replicas, err = strconv.Atoi(strings.TrimSpace(*replicas)); err != nil || c.Replicas < 1 {
		return nil, fmt.Errorf("--replicas %q: need a number from 1 to %d", *replicas, MaxReplicas)
	}
	if c.TrustedProxies, err = ParseCIDRs(*proxies); err == nil {
		err = CheckTrustedProxies(c.TrustedProxies)
	}
	if err != nil {
		return nil, fmt.Errorf("--trusted-proxies: %w", err)
	}
	if c.Groups, err = ParseGroups(*groups); err != nil {
		return nil, fmt.Errorf("--groups: %w", err)
	}
	if c.AccessNamespaces, err = ParseAccessNamespaces(*accessNS); err != nil {
		return nil, fmt.Errorf("--access-namespaces: %w", err)
	}
	if c.Debug.Images, err = ParseDebugImages(*dbgImagesRaw); err != nil {
		return nil, fmt.Errorf("--debug-images: %w", err)
	}
	if c.Debug.Clusters, err = ParseDebugClusters(*dbgClustersRaw); err != nil {
		return nil, fmt.Errorf("--debug-clusters: %w", err)
	}
	if *pfOrigin != "" {
		if c.PortForwardOrigin, err = ParsePortForwardOrigin(*pfOrigin); err != nil {
			return nil, fmt.Errorf("--port-forward-origin: %w", err)
		}
	}
	if c.InstallName, err = InstallName(*installName, c.Mode, getenv); err != nil {
		return nil, fmt.Errorf("--install-name: %w", err)
	}
	if c.ReleaseObjects, err = parseReleaseMode(*relNS); err != nil {
		return nil, fmt.Errorf("--protect-release-namespace: %w", err)
	}
	if c.ReleaseObjects {
		if c.Mode != ModeInCluster || OwnNamespace(getenv) == "" {
			return nil, errors.New("--protect-release-namespace=objects: only in a cluster, where k9w's namespace is known")
		}
		c.ReleaseNamespace = OwnNamespace(getenv)
		c.ReleaseName, c.ReleaseFullname = strings.TrimSpace(*relName), strings.TrimSpace(*relFull)
		if !validDNSLabel(c.ReleaseFullname) || c.ReleaseName == "" || strings.ContainsAny(c.ReleaseName, " /\t\n") {
			return nil, errors.New("--protect-release-namespace=objects: needs --release-name and --release-fullname (the chart sets them)")
		}
		for _, n := range strings.Split(*relNames, ",") {
			if n = strings.TrimSpace(n); n != "" {
				c.ReleaseObjectNames = append(c.ReleaseObjectNames, n)
			}
		}
	}
	c.ProtectSystemNamespaces = *protectSysNS
	if c.ProtectedNamespaces, err = protectedNamespaces(*protectedNS, c.Mode, !c.ReleaseObjects, getenv); err != nil {
		return nil, fmt.Errorf("--protected-namespaces: %w", err)
	}
	if c.ClusterAllowCIDRs, err = ParseNetRanges(*allowCIDRs); err != nil {
		return nil, fmt.Errorf("--cluster-allow-cidrs: %w", err)
	}
	if c.ClusterDenyCIDRs, err = ParseNetRanges(*denyCIDRs); err != nil {
		return nil, fmt.Errorf("--cluster-deny-cidrs: %w", err)
	}
	if c.AIAllowCIDRs, err = ParseNetRanges(*aiAllow); err != nil {
		return nil, fmt.Errorf("--ai-allow-cidrs: %w", err)
	}
	if c.AIDenyCIDRs, err = ParseNetRanges(*aiDeny); err != nil {
		return nil, fmt.Errorf("--ai-deny-cidrs: %w", err)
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
		c.ExternalURL, c.BasePath = u, u.Path
	}

	if err := c.Validate(); err != nil {
		return nil, err
	}
	return c, nil
}

// ErrNoMode is returned when no mode can be determined.
var ErrNoMode = errors.New("no mode: use --dev-kubeconfig for local development, --kubeconfig=PATH --users-file=PATH for local accounts, or run inside a cluster")

// ValidateStateTimeouts checks the pair after all deployment or live overrides.
func (c *Config) ValidateStateTimeouts() error {
	if c.StateReadTimeout < 5*time.Second || c.StateReadTimeout > 2*time.Minute {
		return errors.New("--state-read-timeout must be between 5s and 2m")
	}
	if c.StateUnreadableAfter < 30*time.Second || c.StateUnreadableAfter > 15*time.Minute {
		return errors.New("--state-unreadable-after must be between 30s and 15m")
	}
	if c.StateUnreadableAfter < c.StateReadTimeout {
		return errors.New("--state-unreadable-after must be at least --state-read-timeout")
	}
	return nil
}

// Validate checks the configuration. It is called by Load.
func (c *Config) Validate() error {
	switch c.Mode {
	case ModeDev, ModeLocal, ModeInCluster:
	default:
		return ErrNoMode
	}
	if c.Dev != (c.Mode == ModeDev) {
		return errors.New("config: Dev and Mode disagree")
	}
	if c.ExternalURL == nil {
		if c.Mode == ModeInCluster {
			return errors.New("in-cluster mode requires --external-url (needed for the Origin check, the cookie and the base path)")
		}
		return errors.New("--external-url is required outside dev mode")
	}
	if err := ValidBasePath(c.BasePath); err != nil || c.BasePath != c.ExternalURL.Path {
		return errors.New("config: base path invalid or different from the external URL path")
	}
	if c.Dev {
		if err := ValidateDevListen(c.Listen); err != nil {
			return err
		}
		// A non-loopback origin would let a remote site drive the dev server,
		// which acts with the local kubeconfig credentials.
		if !isLoopbackHost(c.ExternalURL.Hostname()) {
			return fmt.Errorf("dev mode: external URL %q must point to a loopback host", c.ExternalURL)
		}
		if c.UsersFile != "" {
			return errors.New("--users-file is for local mode, not dev mode")
		}
		if c.ClustersConfig != "" {
			return errors.New("--clusters-config is not supported in dev mode")
		}
	} else {
		if _, _, err := net.SplitHostPort(c.Listen); err != nil {
			return fmt.Errorf("--listen %q: %w", c.Listen, err)
		}
		// The session cookie is always Secure; browsers accept that over
		// http only for loopback origins.
		if c.ExternalURL.Scheme != "https" && !isLoopbackHost(c.ExternalURL.Hostname()) {
			return fmt.Errorf("external URL %q: http is accepted only for a loopback host; use https", c.ExternalURL)
		}
		switch {
		case c.Mode == ModeLocal && c.UsersFile == "":
			return errors.New("local mode (--kubeconfig) requires --users-file")
		case c.Mode == ModeInCluster && c.UsersFile != "":
			return errors.New("--users-file is for local mode; in-cluster accounts live in a Secret")
		}
	}
	if c.DataDir != "" && c.Mode != ModeInCluster {
		return errors.New("--data-dir is for a cluster; local mode keeps its data next to the users file")
	}
	if err := c.validateReplicas(); err != nil {
		return err
	}
	if err := c.validateAudit(); err != nil {
		return err
	}
	if c.SessionIdle < time.Minute || c.SessionMax < time.Minute || c.SessionIdle > c.SessionMax {
		return errors.New("session timeouts: need 1m <= --session-idle-timeout <= --session-absolute-timeout")
	}
	if c.SessionMax > MaxSessionAbsolute {
		return fmt.Errorf("--session-absolute-timeout %s is too long: a login lasts at most %s", c.SessionMax, MaxSessionAbsolute)
	}
	if len(c.TOTPIssuer) > 64 || strings.ContainsAny(c.TOTPIssuer, ":\x00\r\n") {
		return errors.New("--totp-issuer must have at most 64 characters, without ':' or control characters")
	}
	if err := c.ValidateStateTimeouts(); err != nil {
		return err
	}
	if c.ExecIdleTimeout < time.Second || c.ExecIdleTimeout > 24*time.Hour {
		return errors.New("--exec-idle-timeout must be between 1s and 24h")
	}
	if c.ExecMaxLifetime < time.Second || c.ExecMaxLifetime > 24*time.Hour {
		return errors.New("--exec-max-lifetime must be between 1s and 24h")
	}
	if c.MaxShellsPerUser < 1 || c.MaxShellsPerUser > 100 {
		return errors.New("--max-shells-per-user must be between 1 and 100")
	}
	if err := ValidateTerminalMaxSessions(c.TerminalMaxSessions); err != nil {
		return err
	}
	if err := ValidateTerminalFileMaxBytes(c.TerminalFileMaxBytes); err != nil {
		return err
	}
	// The floor keeps the reviews from loading the API server; the ceiling keeps
	// "removed access closes the stream" true in a useful time.
	if c.StreamRecheckInterval < 5*time.Second || c.StreamRecheckInterval > 10*time.Minute {
		return errors.New("--stream-recheck-interval must be between 5s and 10m")
	}
	if len(c.Groups) == 0 {
		return errors.New("group allowlist is empty")
	}
	if c.MaxSubscriptions < 1 || c.MaxExecSessions < 1 {
		return errors.New("connection limits must be at least 1")
	}
	// With accounts an admin can configure the assistant on the web, so the
	// file is optional; dev mode has no admin console.
	if c.Features.AI && c.AIConfig == "" && c.Dev {
		return errors.New("--feature-ai requires --ai-config in dev mode")
	}
	c.ObjectBackup.resolveAWS()
	if err := c.ObjectBackup.validate(c.Mode); err != nil {
		return err
	}
	if err := c.RightSizing.validate(c.Features.RightSizing); err != nil {
		return err
	}
	if err := c.TrafficMap.validate(); err != nil {
		return err
	}
	if err := c.SecurityCheck.validate(); err != nil {
		return err
	}
	if err := c.Debug.validate(); err != nil {
		return err
	}
	if err := c.Alerts.validate(c.Mode); err != nil {
		return err
	}
	c.Alerts.TokenFile = strings.TrimSpace(c.Alerts.TokenFile)
	c.Alerts.TokensDir = strings.TrimSpace(c.Alerts.TokensDir)
	c.Alerts.MMTokensDir = strings.TrimSpace(c.Alerts.MMTokensDir)
	c.Alerts.ConfigFile = strings.TrimSpace(c.Alerts.ConfigFile)
	if err := c.validateAlertsListen(); err != nil {
		return err
	}
	if err := c.VolumeStats.validate(c.Mode); err != nil {
		return err
	}
	return c.validatePortForwardOrigin()
}

// validatePortForwardOrigin keeps the origin of port forwards apart from the
// app's: the server tells them by the Host header.
func (c *Config) validatePortForwardOrigin() error {
	if c.PortForwardOrigin == "" {
		return nil
	}
	o, err := ParsePortForwardOrigin(c.PortForwardOrigin)
	if err != nil {
		return fmt.Errorf("--port-forward-origin: %w", err)
	}
	u, err := url.Parse(o)
	if err != nil {
		return fmt.Errorf("--port-forward-origin: %w", err)
	}
	if c.Dev && !isLoopbackHost(u.Hostname()) {
		return fmt.Errorf("dev mode: --port-forward-origin %q must point to a loopback host", o)
	}
	// A Host header may or may not carry the default port of either scheme.
	host := func(h string) string {
		return strings.TrimSuffix(strings.TrimSuffix(strings.ToLower(h), ":443"), ":80")
	}
	if h := host(u.Host); h == host(c.ExternalURL.Host) || h == host(c.Listen) {
		return fmt.Errorf("--port-forward-origin %q must name another host or port than the external URL and the listen address", o)
	}
	return nil
}

// validateReplicas refuses several replicas where they cannot share state.
// A zero Replicas (a Config built by hand) means one.
func (c *Config) validateReplicas() error {
	if c.Replicas < 0 || c.Replicas > MaxReplicas {
		return fmt.Errorf("--replicas %d: need a number from 1 to %d", c.Replicas, MaxReplicas)
	}
	if !c.Shared() {
		return nil
	}
	if c.Mode != ModeInCluster {
		return errors.New("--replicas above 1 is for a cluster: dev and local mode keep their state in one process and its files")
	}
	if c.ReplicaName == "" {
		return errors.New("--replicas above 1 needs a pod name: set POD_NAME (the chart does)")
	}
	return nil
}

func (c *Config) validateAudit() error {
	level, err := audit.ParseReadLevel(string(c.AuditReads))
	if err != nil {
		return fmt.Errorf("--audit-reads %w", err)
	}
	c.AuditReads = level
	if f := c.AuditFile; f != "" {
		if c.Mode != ModeInCluster {
			return errors.New("--audit-file is for a cluster; local mode writes audit.jsonl next to the users file")
		}
		if !path.IsAbs(f) || path.Clean(f) != f || f == "/" {
			return fmt.Errorf("--audit-file %q: need the absolute path of a file, without . or .. parts", f)
		}
		if c.Shared() {
			return errors.New("--audit-file is for one replica: with several the full log is the pods' stdout and --audit-webhook-url")
		}
	}
	w := c.AuditWebhook
	if w.URL == "" {
		if w.TokenFile != "" || w.CAFile != "" {
			return errors.New("--audit-webhook-token-file and --audit-webhook-ca-file need --audit-webhook-url")
		}
		return nil
	}
	u, err := w.ParseURL()
	if err != nil {
		return fmt.Errorf("--audit-webhook-url: %w", err)
	}
	if u.Scheme == "http" && !isLoopbackHost(u.Hostname()) && w.TokenFile != "" {
		return errors.New("--audit-webhook-allow-http cannot be used with --audit-webhook-token-file: the token would cross the network unencrypted")
	}
	if w.Format != "" && w.Format != audit.FormatNDJSON && w.Format != audit.FormatLoki {
		return fmt.Errorf("--audit-webhook-format %q: want ndjson or loki", w.Format)
	}
	if w.LokiTenant != "" && w.Format != audit.FormatLoki {
		return errors.New("--audit-webhook-loki-tenant needs --audit-webhook-format=loki")
	}
	if !lokiTenantRe.MatchString(w.LokiTenant) {
		return errors.New("--audit-webhook-loki-tenant: at most 150 letters, digits and !-_.*'()")
	}
	return nil
}

// ParseWebhookURL checks the URL audit events are posted to: https, or http for
// a loopback host, without credentials, query or fragment. The errors do not
// repeat the URL, which could carry a secret someone put there by mistake.
func ParseWebhookURL(s string) (*url.URL, error) {
	if strings.ContainsAny(s, "?#") {
		return nil, errors.New("must not have a query or fragment (send the token with --audit-webhook-token-file)")
	}
	u, err := url.Parse(s)
	if err != nil {
		return nil, errors.New("not a URL")
	}
	switch {
	case u.Host == "" || u.Hostname() == "" || u.Opaque != "":
		return nil, errors.New("need https://host[:port]/path")
	case u.User != nil:
		return nil, errors.New("credentials are not allowed in the URL; use --audit-webhook-token-file")
	case u.Scheme == "https":
	case u.Scheme == "http" && isLoopbackHost(u.Hostname()):
	case u.Scheme == "http":
		return nil, errors.New("http is accepted only for a loopback host; use https")
	default:
		return nil, errors.New("scheme must be https")
	}
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return nil, errors.New("invalid port")
		}
	}
	return u, nil
}

// ReplicaName returns POD_NAME, else the host name, reduced to the characters
// of a pod name so that it can be part of a file name.
func ReplicaName(getenv func(string) string) string {
	name := strings.TrimSpace(getenv("POD_NAME"))
	if name == "" {
		name, _ = os.Hostname()
	}
	name = strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '.':
			return r
		case r >= 'A' && r <= 'Z':
			return r + ('a' - 'A')
		}
		return '-'
	}, name)
	if len(name) > 63 {
		name = name[len(name)-63:] // the end of a pod name is what tells it apart
	}
	return strings.Trim(name, "-.")
}

// ParsePortForwardOrigin checks an origin for port forwards: https, or http for
// a loopback host, with a host and nothing else. It returns it in the form
// browsers send ("https://pf.example.com").
func ParsePortForwardOrigin(s string) (string, error) {
	u, err := ParseExternalURL(s)
	if err != nil {
		return "", err
	}
	if u.Path != "" {
		return "", fmt.Errorf("%q: must not have a path", s)
	}
	if u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
		return "", fmt.Errorf("%q: http is accepted only for a loopback host; use https", s)
	}
	return Origin(u), nil
}

// Risky lists the enabled features that can change the cluster, reach into pods
// or show Secret values, for the startup log.
func (f Features) Risky() []string {
	var on []string
	if !f.ReadOnly {
		on = append(on, "write (--read-only=false)")
	}
	if f.Exec {
		on = append(on, "shell (--feature-exec)")
	}
	if f.SecretReveal {
		on = append(on, "secret reveal (--feature-secret-reveal)")
	}
	if f.PortForward {
		on = append(on, "port forwarding (--feature-port-forward)")
	}
	if f.AI {
		on = append(on, "AI assistant (--feature-ai): sends cluster data to a model provider")
	}
	if f.Debug {
		on = append(on, "debug containers (--feature-debug)")
	}
	return on
}

// ParseNetRanges parses the address lists of the network policy
// (--cluster-allow-cidrs, --cluster-deny-cidrs, --ai-allow-cidrs,
// --ai-deny-cidrs): ParseCIDRs, plus the word "private" for the private ranges
// (netguard.Private).
func ParseNetRanges(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	var rest []string
	for part := range strings.SplitSeq(s, ",") {
		if strings.EqualFold(strings.TrimSpace(part), "private") {
			out = append(out, netguard.Private...)
			continue
		}
		rest = append(rest, part)
	}
	more, err := ParseCIDRs(strings.Join(rest, ","))
	if err != nil {
		return nil, err
	}
	return append(out, more...), nil
}

// ParseCIDRs parses a comma-separated list of CIDRs; a bare IP is a /32 or /128.
func ParseCIDRs(s string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.Contains(part, "/") {
			a, err := netip.ParseAddr(part)
			if err != nil {
				return nil, fmt.Errorf("%q: not an IP or CIDR", part)
			}
			out = append(out, netip.PrefixFrom(a.Unmap(), a.Unmap().BitLen()))
			continue
		}
		p, err := netip.ParsePrefix(part)
		if err != nil {
			return nil, fmt.Errorf("%q: not an IP or CIDR", part)
		}
		if p.Bits() == 0 {
			return nil, fmt.Errorf("%q: trusting every address defeats the purpose", part)
		}
		out = append(out, p.Masked())
	}
	return out, nil
}

// The widest proxy lists accepted (auth-9 of assessment 1): no prefix wider
// than an IPv4 /8 or an IPv6 /7, and no more addresses in all than two IPv4
// /8s (the private ranges together fit) or four IPv6 /7s (fc00::/7 fits).
// Wider lists, such as 0.0.0.0/1 with 128.0.0.0/1, would let any client
// write its own address.
const (
	minProxyBits4, maxProxyAddrs4 = 8, 1 << 25
	minProxyBits6, maxProxyLog6   = 7, 123
)

// CheckTrustedProxies refuses trusted proxy lists that trust a large part of
// the internet.
func CheckTrustedProxies(ps []netip.Prefix) error {
	var sum4, sum6 float64
	for _, p := range ps {
		if p.Addr().Is4() {
			if p.Bits() < minProxyBits4 {
				return fmt.Errorf("%s: wider than a /%d; list the addresses of your ingress or load balancer", p, minProxyBits4)
			}
			sum4 += math.Ldexp(1, 32-p.Bits())
			continue
		}
		if p.Bits() < minProxyBits6 {
			return fmt.Errorf("%s: wider than a /%d; list the addresses of your ingress or load balancer", p, minProxyBits6)
		}
		sum6 += math.Ldexp(1, 128-p.Bits())
	}
	if sum4 > maxProxyAddrs4 || sum6 > math.Ldexp(1, maxProxyLog6) {
		return errors.New("the list trusts too many addresses together; list the addresses of your ingress or load balancer")
	}
	return nil
}

// ParseGroups parses the group allowlist. Reserved system: groups are
// refused; the impersonation code checks again at request time. The names of
// older releases are migrated (k9w:admin is k9w:super-admin, k9w:app-admin is
// dropped: see internal/roles).
func ParseGroups(s string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, g := range strings.Split(s, ",") {
		g = strings.TrimSpace(g)
		if g == "" {
			continue
		}
		if l := strings.ToLower(g); strings.HasPrefix(l, "system:") || strings.HasPrefix(l, "kubeadm:") {
			return nil, fmt.Errorf("group %q is reserved by Kubernetes", g)
		}
		if strings.HasPrefix(g, "k9w:ns:") {
			return nil, fmt.Errorf("group %q: the prefix \"k9w:ns:\" is reserved for the per-namespace roles of a cluster's access table", g)
		}
		if g == roles.ClusterAdmin {
			return nil, fmt.Errorf("group %q is reserved: k9w impersonates it for the cluster admins of an access table", g)
		}
		for _, r := range g {
			if r <= ' ' || r == 0x7f {
				return nil, fmt.Errorf("group %q contains a space or control character", g)
			}
		}
		if !seen[g] {
			seen[g] = true
			out = append(out, g)
		}
	}
	out, _ = roles.MigrateGroups(out)
	if len(out) == 0 {
		return nil, errors.New("empty")
	}
	return out, nil
}

// serviceAccountNamespaceFile is where a pod finds its own namespace.
var serviceAccountNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"

// OwnNamespace returns the namespace k9w runs in: POD_NAMESPACE, else the
// ServiceAccount namespace file. It is empty outside a pod.
func OwnNamespace(getenv func(string) string) string {
	if v := strings.TrimSpace(getenv("POD_NAMESPACE")); v != "" {
		return v
	}
	b, err := os.ReadFile(serviceAccountNamespaceFile)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// InstallName is the --install-name value, or its default: k9w's namespace in
// a cluster, "local" otherwise. A name is DNS-1123 labels joined by dots, at
// most 63 characters.
func InstallName(v string, mode Mode, getenv func(string) string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		v = "local"
		if mode == ModeInCluster {
			if ns := OwnNamespace(getenv); ns != "" {
				v = ns
			} else {
				v = "in-cluster"
			}
		}
	}
	if len(v) > 63 {
		return "", fmt.Errorf("%q: at most 63 characters", v)
	}
	for _, part := range strings.Split(v, ".") {
		if !validDNSLabel(part) {
			return "", fmt.Errorf("%q: lowercase letters, digits, '-' and '.', starting and ending with a letter or digit", v)
		}
	}
	return v, nil
}

// ProtectedNamespaces parses the --protected-namespaces list. In a cluster,
// k9w's own namespace is always protected and the list adds to it (authz-9 of
// assessment 1: a list used to replace it, so K9W_PROTECTED_NAMESPACES=
// kube-system meant to add protection took away the one of k9w's own Secrets).
// "-" alone is the only way to protect nothing.
func ProtectedNamespaces(list string, mode Mode, getenv func(string) string) ([]string, error) {
	return protectedNamespaces(list, mode, true, getenv)
}

// parseReleaseMode reads --protect-release-namespace: true for objects.
func parseReleaseMode(v string) (bool, error) {
	switch strings.TrimSpace(v) {
	case "", "namespace":
		return false, nil
	case "objects":
		return true, nil
	}
	return false, fmt.Errorf("%q: want namespace or objects", v)
}

// protectedNamespaces is ProtectedNamespaces; own says whether k9w's own
// namespace is added (not in objects mode, where it is read-only but shown; a
// namespace the list names itself is hidden whole in either mode).
func protectedNamespaces(list string, mode Mode, own bool, getenv func(string) string) ([]string, error) {
	list = strings.TrimSpace(list)
	if list == "-" {
		return nil, nil
	}
	var out []string
	seen := map[string]bool{}
	if mode == ModeInCluster && own {
		if ns := OwnNamespace(getenv); ns != "" {
			out = append(out, ns)
			seen[ns] = true
		}
	}
	for _, ns := range strings.Split(list, ",") {
		ns = strings.TrimSpace(ns)
		if ns == "" {
			continue
		}
		if len(ns) > 63 || !validDNSLabel(ns) {
			return nil, fmt.Errorf("invalid namespace %q", ns)
		}
		if !seen[ns] {
			seen[ns] = true
			out = append(out, ns)
		}
	}
	return out, nil
}

// ParseAccessNamespaces parses the comma-separated --access-namespaces list
// (env K9W_ACCESS_NAMESPACES). Empty entries are ignored; each namespace must
// be a valid DNS-1123 label (at most 63 chars). Duplicates are dropped while
// preserving order.
func ParseAccessNamespaces(list string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	for _, ns := range strings.Split(list, ",") {
		ns = strings.TrimSpace(ns)
		if ns == "" {
			continue
		}
		if len(ns) > 63 || !validDNSLabel(ns) {
			return nil, fmt.Errorf("invalid namespace %q", ns)
		}
		if !seen[ns] {
			seen[ns] = true
			out = append(out, ns)
		}
	}
	return out, nil
}

func validDNSLabel(s string) bool {
	for i, r := range s {
		ok := r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-'
		if !ok || (r == '-' && (i == 0 || i == len(s)-1)) {
			return false
		}
	}
	return s != ""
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

// MaxBasePath is the longest accepted base path.
const MaxBasePath = 128

// ParseExternalURL parses and checks an external URL: scheme http or https,
// a host, an optional base path (see ValidBasePath), and no query, fragment
// or credentials. The returned URL's Path is the base path: "" or "/a/k9w".
func ParseExternalURL(s string) (*url.URL, error) {
	if strings.ContainsAny(s, "?#") {
		return nil, fmt.Errorf("%q: must not have a query or fragment", s)
	}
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
	if p := u.Port(); p != "" {
		if n, err := strconv.ParseUint(p, 10, 16); err != nil || n == 0 {
			return nil, fmt.Errorf("%q: invalid port", s)
		}
	}
	// Percent-encoding is refused: allowed characters never need it, and an
	// encoded "/" or "." would make the path mean two things.
	if u.EscapedPath() != u.Path {
		return nil, fmt.Errorf("%q: the path must not be percent-encoded", s)
	}
	base := strings.TrimSuffix(u.Path, "/")
	if err := ValidBasePath(base); err != nil {
		return nil, fmt.Errorf("%q: %w", s, err)
	}
	u.Path, u.RawPath = base, ""
	return u, nil
}

// ValidBasePath checks a base path: "" or "/seg[/seg...]" with segments of
// [A-Za-z0-9._~-], no "." or ".." segment, no trailing slash, at most
// MaxBasePath characters.
func ValidBasePath(p string) error {
	if p == "" {
		return nil
	}
	if len(p) > MaxBasePath {
		return fmt.Errorf("base path longer than %d characters", MaxBasePath)
	}
	if p[0] != '/' {
		return errors.New("base path must start with /")
	}
	for _, seg := range strings.Split(p[1:], "/") {
		switch seg {
		case "":
			return errors.New("base path has an empty segment (// or a trailing /)")
		case ".", "..":
			return errors.New("base path must not contain . or .. segments")
		}
		for _, r := range seg {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._~-", r)) {
				return fmt.Errorf("base path segment %q: only A-Z a-z 0-9 . _ ~ - are allowed", seg)
			}
		}
	}
	return nil
}

func isLoopbackHost(h string) bool {
	if strings.EqualFold(h, "localhost") {
		return true
	}
	ip := net.ParseIP(h)
	return ip != nil && ip.IsLoopback()
}

// ExpandHome replaces a leading ~ with the home directory.
func ExpandHome(p string, getenv func(string) string) string {
	if p == "~" || strings.HasPrefix(p, "~/") {
		home := getenv("HOME")
		if home == "" {
			home, _ = os.UserHomeDir()
		}
		return filepath.Join(home, strings.TrimPrefix(p, "~"))
	}
	return p
}

// ValidateTimezone checks a display timezone (empty for browser local, or an
// IANA timezone name such as "Asia/Ho_Chi_Minh" or "UTC"; "Local" is rejected).
func ValidateTimezone(v string) (string, error) {
	v = strings.TrimSpace(v)
	if v == "" {
		return "", nil
	}
	if strings.EqualFold(v, "local") {
		return "", errors.New("use empty for browser local or an IANA timezone name such as Asia/Ho_Chi_Minh or UTC")
	}
	loc, err := time.LoadLocation(v)
	if err != nil {
		return "", fmt.Errorf("unknown IANA timezone %q", v)
	}
	return loc.String(), nil
}
