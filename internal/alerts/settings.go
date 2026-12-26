package alerts

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/QuanBlue/k9w/internal/clusters"
	"github.com/QuanBlue/k9w/internal/kube"
)

// The kinds of alert, which are also the keys of Settings.Rules.
const (
	KindCrashLoop           = "crashloop"
	KindOOM                 = "oomkilled"
	KindPodFailed           = "podfailed"
	KindImagePull           = "image-pull"
	KindPodPending          = "pod-pending"
	KindWorkloadUnavailable = "workload-unavailable"
	KindJobFailed           = "job-failed"
	KindCronJobMissed       = "cronjob-missed"
	KindNodeNotReady        = "nodenotready"
	KindNodePressure        = "node-pressure"
	KindPVCUsage            = "pvcusage"
	KindPVCPending          = "pvc-pending"
	KindCertExpiry          = "certexpiry"
	KindHPAMaxed            = "hpa-maxed"
	KindSecurity            = "security"
	KindSecurityFinding     = "security-finding"
	KindRolloutStuck        = "rollout-stuck"
	KindServiceNoEndpoints  = "service-no-endpoints"
	KindDiskFillForecast    = "disk-fill-forecast"
	KindClusterUnreachable  = "cluster-unreachable"
	KindBackupFailed        = "backup-failed"
	KindAlertSourceSilent   = "alert-source-silent"
)

// Kinds is every kind, in the order of the admin console.
var Kinds = []string{
	KindCrashLoop, KindOOM, KindPodFailed, KindImagePull, KindPodPending,
	KindWorkloadUnavailable, KindHPAMaxed, KindJobFailed, KindCronJobMissed,
	KindNodeNotReady, KindNodePressure, KindPVCUsage, KindPVCPending, KindCertExpiry, KindSecurity, KindSecurityFinding,
	KindRolloutStuck, KindServiceNoEndpoints, KindDiskFillForecast,
	KindClusterUnreachable, KindBackupFailed, KindAlertSourceSilent,
}

var kindTitles = map[string]string{
	KindCrashLoop:           "Crash loop",
	KindOOM:                 "OOM killed",
	KindPodFailed:           "Pod failed",
	KindImagePull:           "Image pull failing",
	KindPodPending:          "Pod pending",
	KindWorkloadUnavailable: "Workload unavailable",
	KindHPAMaxed:            "Autoscaler at maximum",
	KindJobFailed:           "Job failed",
	KindCronJobMissed:       "CronJob not running",
	KindNodeNotReady:        "Node not ready",
	KindNodePressure:        "Node under pressure",
	KindPVCUsage:            "Volume almost full",
	KindPVCPending:          "Volume claim pending",
	KindCertExpiry:          "Certificate expiring",
	KindSecurity:            "Suspected attack",
	KindSecurityFinding:     "Security check finding",
	KindRolloutStuck:        "Rollout stuck",
	KindServiceNoEndpoints:  "Service has no endpoints",
	KindDiskFillForecast:    "Volume filling up",
	KindClusterUnreachable:  "Cluster unreachable",
	KindBackupFailed:        "k9w backup failed",
	KindAlertSourceSilent:   "Alert source silent",
}

const alertAnalyseQuestion = "Analyse this alert: what is wrong, the likely cause, and what to do about it."

// alertAnalysisPrompt builds the assistant question and untrusted alert data
// for alert analysis actions (Telegram Ask AI button, Mattermost "ask" reply
// and "ask <id>").
func alertAnalysisPrompt(kind string, items []string) (question, data string) {
	question = alertAnalyseQuestion
	if hint := alertMetricsHint(kind); hint != "" {
		question += " " + hint
	} else if kindTitles[kind] == "" {
		question += " If it names a host, an IP address or a service outside the cluster and query_external is offered, find that target first and read its metrics."
	}
	return question, alertData(kind, items)
}

func alertData(kind string, items []string) string {
	title := kindTitles[kind]
	if title == "" {
		title = "External"
	}
	return title + " alert:\n" + strings.Join(items, "\n")
}

// thresholds of the kinds that have one: default, minimum, maximum.
var thresholds = map[string][3]int{
	KindPodFailed:           {10, 1, 1440}, // minutes
	KindImagePull:           {5, 1, 1440},  // minutes
	KindPodPending:          {15, 1, 1440}, // minutes
	KindWorkloadUnavailable: {10, 1, 1440}, // minutes
	KindHPAMaxed:            {30, 1, 1440}, // minutes
	KindCronJobMissed:       {30, 1, 1440}, // minutes of extra grace
	KindNodeNotReady:        {5, 1, 1440},  // minutes
	KindPVCUsage:            {90, 1, 100},  // percent
	KindPVCPending:          {10, 1, 1440}, // minutes
	KindCertExpiry:          {14, 1, 365},  // days
	KindServiceNoEndpoints:  {5, 1, 1440},  // minutes
	KindDiskFillForecast:    {24, 1, 168},  // hours
	KindClusterUnreachable:  {5, 1, 1440},  // minutes
	KindBackupFailed:        {26, 1, 8760}, // hours
	KindAlertSourceSilent:   {15, 5, 1440}, // minutes
}

func isPrimaryOnlyKind(kind string) bool {
	return kind == KindClusterUnreachable || kind == KindBackupFailed
}

// Rule is one alert rule.
type Rule struct {
	Enabled   bool `json:"enabled"`
	Threshold int  `json:"threshold,omitempty"`
	// Include empty means every namespace; Exclude wins.
	Include []string `json:"include,omitempty"`
	Exclude []string `json:"exclude,omitempty"`
	// Severity is the severity label of the rule's alerts: critical, warning
	// or info; "" takes the default of the kind (defaultSeverity).
	Severity string `json:"severity,omitempty"`
}

// The severities of an alert (its "severity" label).
const (
	SeverityCritical = "critical"
	SeverityWarning  = "warning"
	SeverityInfo     = "info"
)

// defaultSeverity is the severity of kind when its rule sets none.
func defaultSeverity(kind string) string {
	switch kind {
	case KindNodeNotReady, KindClusterUnreachable, KindSecurity, KindSecurityFinding, KindBackupFailed:
		return SeverityCritical
	}
	return SeverityWarning
}

// severity is the severity label of the rule of kind.
func (r Rule) severity(kind string) string {
	if r.Severity != "" {
		return r.Severity
	}
	return defaultSeverity(kind)
}

// matches reports whether the rule looks at ns ("" for a cluster-scoped object).
func (r Rule) matches(ns string) bool {
	if ns == "" {
		return true
	}
	if slices.Contains(r.Exclude, ns) {
		return false
	}
	return len(r.Include) == 0 || slices.Contains(r.Include, ns)
}

// The roles the group identity may have. Never cluster-admin or super-admin.
const (
	RoleViewer = "viewer"
	RoleEditor = "editor"
	RoleAdmin  = "admin"
)

// GroupIdentity is who the assistant is in the Telegram group.
type GroupIdentity struct {
	Role string `json:"role"`
	// Namespaces empty: every namespace the role allows.
	Namespaces []string `json:"namespaces"`
}

// Username is the account name of the primary cluster's group identity. It
// starts with "_", which no k9w account can, so no person shares its
// conversations or limits.
const Username = "_telegram"

// UsernameFor returns the service account name of the group identity for
// cluster: "_telegram" for the primary cluster, "_telegram-<cluster>" for a
// remote cluster, keeping each cluster's conversations apart.
func UsernameFor(cluster string) string {
	if cluster == "" || cluster == clusters.DefaultID {
		return Username
	}
	return Username + "-" + cluster
}

// Kube is the identity as it is impersonated: the group of the role, like an
// access-table row on all namespaces. Member is empty, not nil: the identity is
// no account, so it is never a super-admin and internal/protect applies.
func (g GroupIdentity) Kube() kube.Identity {
	role := g.Role
	if role != RoleEditor && role != RoleAdmin {
		role = RoleViewer
	}
	return kube.Identity{Username: Username, Groups: []string{"k9w:" + role}, Member: []string{}}
}

// KubeFor is Kube bound to a specific cluster.
func (g GroupIdentity) KubeFor(cluster string) kube.Identity {
	id := g.Kube()
	id.Username = UsernameFor(cluster)
	id.Cluster = cluster
	return id
}

// Settings is what the admin sets in Admin > Alerts.
type Settings struct {
	Rules       map[string]Rule `json:"rules"`
	RepeatHours int             `json:"repeatHours"`
	MaxPerHour  int             `json:"maxPerHour"`
	// SendResolved also sends the chat channels a message when an alert
	// resolves. Off by default. Webhooks follow their own send_resolved.
	SendResolved bool `json:"sendResolved"`
	// Chat lets the members of the group ask the assistant.
	Chat bool `json:"chat"`
	// PrivateSecrets allows paired users to request one-time private Secret
	// links for this cluster from Telegram (ADR 0021). Off by default; only a
	// super-admin may change it.
	PrivateSecrets bool `json:"privateSecrets,omitempty"`
	// SecretsInChat sends the values in the private chat instead of a link, in
	// a message deleted after a minute. It needs PrivateSecrets. The values then
	// pass through Telegram. Off by default; only a super-admin may change it.
	SecretsInChat bool `json:"secretsInChat,omitempty"`
	// MMSecretsInChat is SecretsInChat for Mattermost-compatible direct
	// messages, its own switch: the owner of the bot account can still read the
	// deleted post in the server's message log, and a proxy may refuse it. It
	// needs PrivateSecrets. Off by default; only a super-admin may change it.
	MMSecretsInChat bool          `json:"mmSecretsInChat,omitempty"`
	Identity        GroupIdentity `json:"identity"`
	// Model is "<provider>/<model>"; empty uses the first usable one.
	Model string `json:"model"`
	// Delivery optionally restricts where cluster alerts are sent: "" (default:
	// every configured channel), "telegram", "mattermost", or "both".
	Delivery string `json:"delivery,omitempty"`
	// The effective forecast default in a read of settings with no stored rule.
	forecastDefault        *Rule
	securityFindingDefault *Rule
}

// DefaultSettings is what applies until the admin saves.
func DefaultSettings() Settings {
	s := Settings{
		Rules: map[string]Rule{}, RepeatHours: 4, MaxPerHour: 20, Chat: true,
		Identity: GroupIdentity{Role: RoleViewer, Namespaces: []string{}},
	}
	for _, k := range Kinds {
		r := Rule{Enabled: true, Threshold: thresholds[k][0]}
		switch k {
		case KindPVCUsage, KindCertExpiry, KindCronJobMissed, KindHPAMaxed, KindDiskFillForecast, KindAlertSourceSilent, KindSecurityFinding:
			r.Enabled = false
		}
		s.Rules[k] = r
	}
	return s
}

// WithRuleOverrides applies a settings patch, including an explicit forecast
// choice that happens to equal the current default.
func (s Settings) WithRuleOverrides(rules map[string]Rule) Settings {
	if len(rules) == 0 {
		return s
	}
	merged := make(map[string]Rule, len(s.Rules)+len(rules))
	maps.Copy(merged, s.Rules)
	maps.Copy(merged, rules)
	s.Rules = merged
	if _, ok := rules[KindDiskFillForecast]; ok {
		s.forecastDefault = nil
	}
	if _, ok := rules[KindSecurityFinding]; ok {
		s.securityFindingDefault = nil
	}
	return s
}

// forStorage keeps an inherited forecast default responsive to source changes.
func (s Settings) forStorage() Settings {
	if def := s.forecastDefault; def != nil {
		r := s.Rules[KindDiskFillForecast]
		if r.Enabled == def.Enabled && r.Threshold == def.Threshold && len(r.Include) == 0 && len(r.Exclude) == 0 {
			s.Rules = maps.Clone(s.Rules)
			delete(s.Rules, KindDiskFillForecast)
		}
	}
	s.forecastDefault = nil
	if def := s.securityFindingDefault; def != nil {
		r := s.Rules[KindSecurityFinding]
		if r.Enabled == def.Enabled && r.Severity == def.Severity && len(r.Include) == 0 && len(r.Exclude) == 0 {
			s.Rules = maps.Clone(s.Rules)
			delete(s.Rules, KindSecurityFinding)
		}
	}
	s.securityFindingDefault = nil
	return s
}

// normalise fills in what a stored or sent document leaves out.
func (s Settings) normalise() Settings {
	def := DefaultSettings()
	rules := map[string]Rule{}
	for _, k := range Kinds {
		r, ok := s.Rules[k]
		if !ok {
			r = def.Rules[k]
		}
		if t, has := thresholds[k]; !has {
			r.Threshold = 0
		} else if r.Threshold == 0 {
			r.Threshold = t[0]
		}
		rules[k] = r
	}
	s.Rules = rules
	if s.RepeatHours == 0 {
		s.RepeatHours = def.RepeatHours
	}
	if s.MaxPerHour == 0 {
		s.MaxPerHour = def.MaxPerHour
	}
	if s.Identity.Role == "" {
		s.Identity.Role = RoleViewer
	}
	if s.Identity.Namespaces == nil {
		s.Identity.Namespaces = []string{}
	}
	s.Delivery = strings.TrimSpace(s.Delivery)
	return s
}

const maxNamespaceList = 100

// ErrInvalid marks settings the admin must correct.
var ErrInvalid = errors.New("alerts: invalid settings")

func invalidf(format string, a ...any) error {
	return fmt.Errorf("%w: "+format, append([]any{ErrInvalid}, a...)...)
}

func checkNamespaces(field string, ns []string) ([]string, error) {
	out := []string{}
	for _, n := range ns {
		n = strings.TrimSpace(n)
		if n == "" || slices.Contains(out, n) {
			continue
		}
		if !kube.ValidNamespace(n) {
			return nil, invalidf("%s: %q is not a namespace name", field, clipRunes(n, 63))
		}
		out = append(out, n)
	}
	if len(out) > maxNamespaceList {
		return nil, invalidf("%s: at most %d namespaces", field, maxNamespaceList)
	}
	return out, nil
}

// Validate checks s and returns it normalised.
func (s Settings) Validate() (Settings, error) {
	for k := range s.Rules {
		if !slices.Contains(Kinds, k) {
			return s, invalidf("unknown rule %q", clipRunes(k, 32))
		}
	}
	_, hasForecast := s.Rules[KindDiskFillForecast]
	_, hasSecurityFinding := s.Rules[KindSecurityFinding]
	s = s.normalise()
	if !hasForecast {
		r := s.Rules[KindDiskFillForecast]
		s.forecastDefault = &r
	}
	if !hasSecurityFinding {
		r := s.Rules[KindSecurityFinding]
		s.securityFindingDefault = &r
	}
	for k, r := range s.Rules {
		if t, has := thresholds[k]; has && (r.Threshold < t[1] || r.Threshold > t[2]) {
			return s, invalidf("%s: the threshold must be %d to %d", k, t[1], t[2])
		}
		switch r.Severity {
		case "", SeverityCritical, SeverityWarning, SeverityInfo:
		default:
			return s, invalidf("%s: the severity must be critical, warning or info", k)
		}
		var err error
		if r.Include, err = checkNamespaces(k+" include", r.Include); err != nil {
			return s, err
		}
		if r.Exclude, err = checkNamespaces(k+" exclude", r.Exclude); err != nil {
			return s, err
		}
		s.Rules[k] = r
	}
	if s.RepeatHours < 1 || s.RepeatHours > 168 {
		return s, invalidf("repeatHours must be 1 to 168")
	}
	if s.MaxPerHour < 1 || s.MaxPerHour > 600 {
		return s, invalidf("maxPerHour must be 1 to 600")
	}
	if r := s.Identity.Role; r != RoleViewer && r != RoleEditor && r != RoleAdmin {
		return s, invalidf("the role of the group is viewer, editor or admin")
	}
	var err error
	if s.Identity.Namespaces, err = checkNamespaces("identity namespaces", s.Identity.Namespaces); err != nil {
		return s, err
	}
	if len(s.Model) > 256 {
		return s, invalidf("unknown model")
	}
	switch s.Delivery {
	case "", ChannelTelegram, ChannelMattermost, ChannelBoth:
	default:
		return s, invalidf("delivery must be empty, telegram, mattermost or both")
	}
	return s, nil
}
