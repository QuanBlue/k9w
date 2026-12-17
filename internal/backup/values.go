package backup

import (
	"net/url"
	"slices"

	"github.com/QuanBlue/k9w/internal/config"
	"sigs.k8s.io/yaml"
)

// valuesHeader starts the reference values in a backup.
const valuesHeader = "# Reference only: the Helm values of the installation that made this backup,\n" +
	"# derived from its running configuration, without any secret. 'k9w restore' never\n" +
	"# applies them; it shows how they differ from the installation restored into.\n" +
	"# Settings changed live in the admin console are not here: the backup holds them.\n"

// ReferenceValues derives Helm-style values from a running configuration.
// Nothing secret is included: no token, no key, no file content; a webhook URL
// keeps its scheme, host and path only.
func ReferenceValues(cfg *config.Config) ([]byte, error) {
	if cfg == nil {
		return nil, nil
	}
	ext := ""
	if cfg.ExternalURL != nil {
		ext = cfg.ExternalURL.String()
	}
	v := map[string]any{
		"mode":         string(cfg.Mode),
		"externalURL":  ext,
		"replicaCount": max(cfg.Replicas, 1),
		"auth": map[string]any{
			"totpIssuer":             cfg.TOTPIssuer,
			"sessionIdleTimeout":     cfg.SessionIdle.String(),
			"sessionAbsoluteTimeout": cfg.SessionMax.String(),
			"groups":                 nonNil(cfg.Groups),
		},
		"features": map[string]any{
			"readOnly":     cfg.Features.ReadOnly,
			"exec":         cfg.Features.Exec,
			"secretReveal": cfg.Features.SecretReveal,
			"portForward":  cfg.Features.PortForward,
		},
		"ai":                  map[string]any{"enabled": cfg.Features.AI},
		"portForwardOrigin":   cfg.PortForwardOrigin,
		"execIdleTimeout":     cfg.ExecIdleTimeout.String(),
		"terminal":            map[string]any{"maxSessions": cfg.TerminalSessions(), "fileMaxBytes": cfg.TerminalFileMax()},
		"trustedProxies":      prefixes(cfg.TrustedProxies),
		"logLevel":            cfg.LogLevel.String(),
		"protectedNamespaces": nonNil(cfg.ProtectedNamespaces),
		"clusters": map[string]any{
			"allowCidrs": prefixes(cfg.ClusterAllowCIDRs),
			"denyCidrs":  prefixes(cfg.ClusterDenyCIDRs),
		},
		"audit": map[string]any{"webhook": map[string]any{"url": redactURL(cfg.AuditWebhook.URL)}},
	}
	b, _ := yaml.Marshal(v)
	return append([]byte(valuesHeader), b...), nil
}

func nonNil(s []string) []string {
	if s == nil {
		return []string{}
	}
	return slices.Clone(s)
}

func prefixes[T interface{ String() string }](ps []T) []string {
	out := make([]string, 0, len(ps))
	for _, p := range ps {
		out = append(out, p.String())
	}
	return out
}

// redactURL keeps scheme, host and path.
func redactURL(s string) string {
	if s == "" {
		return ""
	}
	u, err := url.Parse(s)
	if err != nil {
		return "(set)"
	}
	return (&url.URL{Scheme: u.Scheme, Host: u.Host, Path: u.Path}).String()
}
