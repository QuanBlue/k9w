package config

import (
	"errors"
	"flag"
	"fmt"
	"strconv"
	"time"
)

// VolumeStats configures the used space of volumes (USED and %USED of the
// persistentvolumeclaims and persistentvolumes tables). The figures come from
// the kubelets (GET /stats/summary), which needs the RBAC subresource
// nodes/stats, not the far broader nodes/proxy. See docs/security.md.
type VolumeStats struct {
	// Enabled turns the feature on. Off by default.
	Enabled bool
	// Port is the kubelet port.
	Port int
	// Interval is how often the kubelets are asked while a volume table is open.
	Interval time.Duration
	// CAFile verifies the kubelet serving certificates. Default: the cluster CA
	// of the kubeconfig or of the pod.
	CAFile string
	// InsecureSkipTLSVerify does not verify the kubelet certificates (kubelets
	// often serve a self-signed one). Allowed only with a dedicated token
	// (TokenFile or ServiceAccount): the token can read node statistics and
	// nothing else.
	InsecureSkipTLSVerify bool
	// TokenFile holds a bearer token of a dedicated, minimal ServiceAccount
	// (nodes get,list; nodes/stats get). Read again on every poll, so a
	// projected or rotated token works.
	TokenFile string
	// ServiceAccount is the name, in k9w's namespace, of that dedicated
	// ServiceAccount (in-cluster only); k9w asks the API server for short-lived
	// tokens of it (TokenRequest).
	ServiceAccount string
}

// Defaults of VolumeStats.
const (
	DefaultVolumeStatsPort     = 10250
	DefaultVolumeStatsInterval = 60 * time.Second
	// MinVolumeStatsInterval keeps the kubelets from being asked too often.
	MinVolumeStatsInterval = 10 * time.Second
	maxVolumeStatsInterval = time.Hour
)

// volumeStatsFlags registers the --volume-stats-* flags; the returned struct is
// filled when the flag set is parsed.
func volumeStatsFlags(fs *flag.FlagSet, getenv func(string) string) (*VolumeStats, error) {
	v := &VolumeStats{Port: DefaultVolumeStatsPort, Interval: DefaultVolumeStatsInterval}
	var err error
	if s := getenv("K9W_VOLUME_STATS"); s != "" {
		if v.Enabled, err = strconv.ParseBool(s); err != nil {
			return nil, fmt.Errorf("K9W_VOLUME_STATS: invalid boolean %q", s)
		}
	}
	if s := getenv("K9W_VOLUME_STATS_INSECURE_SKIP_TLS_VERIFY"); s != "" {
		if v.InsecureSkipTLSVerify, err = strconv.ParseBool(s); err != nil {
			return nil, fmt.Errorf("K9W_VOLUME_STATS_INSECURE_SKIP_TLS_VERIFY: invalid boolean %q", s)
		}
	}
	if s := getenv("K9W_VOLUME_STATS_PORT"); s != "" {
		if v.Port, err = strconv.Atoi(s); err != nil {
			return nil, fmt.Errorf("K9W_VOLUME_STATS_PORT: invalid port %q", s)
		}
	}
	if s := getenv("K9W_VOLUME_STATS_INTERVAL"); s != "" {
		if v.Interval, err = time.ParseDuration(s); err != nil {
			return nil, fmt.Errorf("K9W_VOLUME_STATS_INTERVAL: invalid duration %q", s)
		}
	}
	v.CAFile = getenv("K9W_VOLUME_STATS_CA_FILE")
	v.TokenFile = getenv("K9W_VOLUME_STATS_TOKEN_FILE")
	v.ServiceAccount = getenv("K9W_VOLUME_STATS_SERVICE_ACCOUNT")
	fs.BoolVar(&v.Enabled, "volume-stats", v.Enabled, "show the used space of volumes (USED, %USED) in the persistentvolumeclaims and persistentvolumes tables, read from the kubelets' /stats/summary with the RBAC permission nodes/stats (never nodes/proxy); off by default (env K9W_VOLUME_STATS)")
	fs.IntVar(&v.Port, "volume-stats-port", v.Port, "kubelet port for --volume-stats (env K9W_VOLUME_STATS_PORT)")
	fs.DurationVar(&v.Interval, "volume-stats-interval", v.Interval, "how often the kubelets are asked while a volume table is open; at least 10s (env K9W_VOLUME_STATS_INTERVAL)")
	fs.StringVar(&v.CAFile, "volume-stats-ca-file", v.CAFile, "CA bundle that verifies the kubelet certificates; default is the cluster CA (env K9W_VOLUME_STATS_CA_FILE)")
	fs.BoolVar(&v.InsecureSkipTLSVerify, "volume-stats-insecure-skip-tls-verify", v.InsecureSkipTLSVerify, "do not verify the kubelet certificates (they are often self-signed); allowed only with --volume-stats-token-file or --volume-stats-service-account, whose token can read node statistics and nothing else (env K9W_VOLUME_STATS_INSECURE_SKIP_TLS_VERIFY)")
	fs.StringVar(&v.TokenFile, "volume-stats-token-file", v.TokenFile, "file with the bearer token of a dedicated ServiceAccount allowed nodes get,list and nodes/stats get; read again on every poll. Without it (and without --volume-stats-service-account) the kubeconfig credentials go to the kubelets, over verified TLS only (env K9W_VOLUME_STATS_TOKEN_FILE)")
	fs.StringVar(&v.ServiceAccount, "volume-stats-service-account", v.ServiceAccount, "in-cluster: name of the dedicated ServiceAccount (in k9w's namespace) whose short-lived tokens, from the TokenRequest API, go to the kubelets (env K9W_VOLUME_STATS_SERVICE_ACCOUNT)")
	return v, nil
}

// validate checks the volume statistics settings. Nothing is checked while the
// feature is off.
func (v VolumeStats) validate(mode Mode) error {
	if !v.Enabled {
		return nil
	}
	if v.Port < 1 || v.Port > 65535 {
		return errors.New("--volume-stats-port must be between 1 and 65535")
	}
	if v.Interval < MinVolumeStatsInterval || v.Interval > maxVolumeStatsInterval {
		return fmt.Errorf("--volume-stats-interval must be between %s and %s", MinVolumeStatsInterval, maxVolumeStatsInterval)
	}
	if v.TokenFile != "" && v.ServiceAccount != "" {
		return errors.New("--volume-stats-token-file and --volume-stats-service-account exclude each other")
	}
	// In a cluster the fallback credential would be k9w's own ServiceAccount, which may
	// impersonate users: a compromised node must not be able to collect it.
	if mode == ModeInCluster && v.TokenFile == "" && v.ServiceAccount == "" {
		return errors.New("--volume-stats in a cluster needs --volume-stats-service-account or --volume-stats-token-file: k9w's own token is never sent to the kubelets")
	}
	if v.ServiceAccount != "" {
		if mode != ModeInCluster {
			return errors.New("--volume-stats-service-account is for in-cluster mode; use --volume-stats-token-file elsewhere")
		}
		if len(v.ServiceAccount) > 63 || !validDNSLabel(v.ServiceAccount) {
			return fmt.Errorf("--volume-stats-service-account %q: not a valid ServiceAccount name", v.ServiceAccount)
		}
	}
	// An unverified connection must never carry credentials that can do more
	// than read node statistics.
	if v.InsecureSkipTLSVerify {
		if v.TokenFile == "" && v.ServiceAccount == "" {
			return errors.New("--volume-stats-insecure-skip-tls-verify needs --volume-stats-token-file or --volume-stats-service-account: the kubeconfig credentials are never sent over an unverified connection")
		}
		if v.CAFile != "" {
			return errors.New("--volume-stats-insecure-skip-tls-verify and --volume-stats-ca-file exclude each other")
		}
	}
	return nil
}
