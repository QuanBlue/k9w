// Package audit writes the k9w security audit log: one JSON object per line
// with exactly the fields time, user, sourceIP, action, resource, namespace,
// name and outcome.
//
// The API is closed on purpose. Actions and outcomes are fixed values of
// unexported struct types, the source IP is a netip.Addr, and the free-text
// fields accept only characters that occur in usernames and Kubernetes
// resource names (anything else is written as "<invalid>"). The object name
// accepts every name a request can act on, since RBAC names are free in form;
// its non-printable characters (C1 controls, bidirectional formatting and the
// like) are written as \u escapes. There is no message, reason or map field, so
// a password, TOTP code, cookie, token or Secret value has nowhere to go.
package audit

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/netip"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf16"
	"unicode/utf8"
)

// Action is what happened. Use the predefined values.
type Action struct{ name string }

// String returns the action name as written to the log.
func (a Action) String() string {
	if a.name == "" {
		return "unknown"
	}
	return a.name
}

// Authentication and user-management actions are emitted by internal/auth;
// the rest are for the server (exec, writes, Secret reveal).
var (
	Login        = Action{"login"}
	TOTPVerify   = Action{"totp_verify"}
	TOTPEnroll   = Action{"totp_enroll"}
	RecoveryCode = Action{"recovery_code"}
	// RecoveryCodesRenew is an account generating a fresh set of recovery codes.
	RecoveryCodesRenew = Action{"recovery_codes_renew"}
	StepUp             = Action{"stepup"}
	Logout             = Action{"logout"}
	LogoutAll          = Action{"logout_all"}
	Lockout            = Action{"lockout"}
	// LoginRefused is a sign-in attempt refused before its credentials were
	// checked; Detail is "reason=locked|cap|rate_limited|busy" (and "scope=",
	// "wait="), or "suppressed=N" for refusals not written one by one.
	LoginRefused = Action{"login_refused"}
	// LoginCap: a name reached its cap of failures per hour; devices that are
	// not known now wait.
	LoginCap = Action{"login_cap"}
	// EnrollLink is the use of a one-time enrollment link (Denied: it was
	// used, replaced, expired or wrong). UserLink is a new link issued to an
	// existing account (CLI; the console records a password reset).
	EnrollLink = Action{"enroll_link"}
	UserLink   = Action{"user_link"}
	// SessionRevoke is a user ending one of their other sessions.
	SessionRevoke = Action{"session_revoke"}
	// UserUnlock clears the sign-in waits of a name (CLI or admin console).
	UserUnlock     = Action{"user_unlock"}
	UserAdd        = Action{"user_add"}
	UserList       = Action{"user_list"}
	UserPasswd     = Action{"user_passwd"}
	UserDisable    = Action{"user_disable"}
	UserEnable     = Action{"user_enable"}
	UserReset2FA   = Action{"user_reset_2fa"}
	UserDelete     = Action{"user_delete"}
	UserGroups     = Action{"user_groups"}
	GroupCreate    = Action{"group_create"}
	GroupDelete    = Action{"group_delete"}
	UserRevoke     = Action{"user_revoke_sessions"}
	PasswordChange = Action{"password_change"}
	ExecStart      = Action{"exec_start"}
	ExecEnd        = Action{"exec_end"}
	DebugStart     = Action{"debug_start"}
	DebugEnd       = Action{"debug_end"}
	// PodConnect is a read-only DNS/TCP/TLS connectivity probe run from a pod
	// container (Resource "v1/pods", Namespace and Name the pod). Only fixed
	// status keywords are recorded, never raw container output.
	PodConnect = Action{"pod_connect"}
	// TerminalFile is a file uploaded to or downloaded from a container through
	// an open terminal (Resource "pods", Namespace and Name the pod, Detail "dir=up|down
	// path=<cleaned path> size=<bytes> container=<c> cluster=<id>", and
	// "reason=<code>" on a refusal or failure). The file content is never logged.
	TerminalFile = Action{"terminal_file"}
	LogRead      = Action{"logs"}
	// ObjectRead is a read of cluster data (Reads): one that was refused, and,
	// with --audit-reads, one that worked. Detail "cluster=<id> view=<yaml|describe|
	// list|...>" and "via=ai", "background=true". An empty Name is a list. Such
	// lines go to stdout and the webhook only (NewSplit).
	ObjectRead = Action{"object_read"}
	// WriteStart is written just before a write is sent to the API server
	// (Outcome started, Detail "op=<id> action=<the action> cluster=<id>"). The
	// line of the action has the same op; without one, k9w died in between and
	// the outcome is not known.
	WriteStart    = Action{"write_start"}
	SecretReveal  = Action{"secret_reveal"}
	ObjectApply   = Action{"apply"}
	ObjectDelete  = Action{"delete"}
	ObjectScale   = Action{"scale"}
	ObjectRestart = Action{"restart"}
	ObjectRestore = Action{"restore"}
	NodeCordon    = Action{"node_cordon"}
	NodeUncordon  = Action{"node_uncordon"}
	NodeDrain     = Action{"node_drain"}
	RolloutUndo   = Action{"rollout_undo"}
	SetImage      = Action{"set_image"}
	// ObjectResources is a right-sizing apply: requests and limits of a workload.
	ObjectResources  = Action{"set_resources"}
	CronJobTrigger   = Action{"cronjob_trigger"}
	CronJobSuspend   = Action{"cronjob_suspend"}
	CronJobResume    = Action{"cronjob_resume"}
	PortForward      = Action{"port_forward"}
	HelmValues       = Action{"helm_values"}
	HelmRollback     = Action{"helm_rollback"}
	HelmUninstall    = Action{"helm_uninstall"}
	FeatureDenied    = Action{"feature_denied"}
	SettingsChange   = Action{"settings_change"}
	SettingsConfirm  = Action{"settings_confirm"}
	SettingsRollback = Action{"settings_rollback"}
	// ProtectedNamespaceDenied is a request refused because it targets a
	// protected namespace and the user is not in k9w:super-admin. IntegrityMigrated
	// is the one-time signing of stored records that had no MAC;
	// IntegrityViolation is a stored record whose MAC does not verify (Name is
	// the record, Resource the store).
	ProtectedNamespaceDenied = Action{"protected_namespace_denied"}
	IntegrityMigrated        = Action{"integrity_migrated"}
	IntegrityViolation       = Action{"integrity_violation"}
	// AITurn is one assistant turn (Resource "ai/<provider>/<model>", Detail
	// with the tool-call and token counts); AIProposal is a decision on a
	// proposal (the target in Resource, Namespace and Name).
	AITurn     = Action{"ai_turn"}
	AIProposal = Action{"ai_proposal"}
	// AIConfigChange and AIConfigReset are the assistant configuration saved
	// in or removed from the admin console (Detail "providers=2 models=5
	// groups=..."); AIKeySet and AIKeyDelete are an API key stored or removed
	// (Name the provider id, Detail "scope=shared" or "scope=user"). The key
	// itself is never logged.
	AIConfigChange = Action{"ai_config_change"}
	AIConfigReset  = Action{"ai_config_reset"}
	AIKeySet       = Action{"ai_key_set"}
	AIKeyDelete    = Action{"ai_key_delete"}
	// AIConvDelete is an administrator deleting the stored assistant
	// conversations of an account (Name the account). What they said is never
	// logged.
	AIConvDelete = Action{"ai_conversations_delete"}
	// AIQuestionsRead is an administrator reading stored questions to the
	// assistant (Name the account looked at, or "*" for a list of everyone),
	// written once per administrator and account in 10 minutes.
	// AIQuestionsDelete is one deleting the event records of an account. What a
	// question said is never logged.
	AIQuestionsRead   = Action{"ai_questions_read"}
	AIQuestionsDelete = Action{"ai_questions_delete"}
	// ClusterAdd, ClusterUpdate and ClusterRemove are a remote cluster added,
	// changed or removed in the admin console (Resource "clusters", Name the
	// cluster id). Its credentials are never logged.
	ClusterAdd    = Action{"cluster_add"}
	ClusterUpdate = Action{"cluster_update"}
	ClusterRemove = Action{"cluster_remove"}
	// ClusterAccessUpdate is the access table of a cluster saved in the admin console
	// (Resource "clusters", Name the cluster id or "default", Detail a summary:
	// "entries=3 roles=viewer:2,editor:1 ns=4 user:bob=editor/k9w-e2e ..."). ClusterRBACApplied
	// is the admin saying the manifest of the cluster was applied (Detail "manifest=<hash>").
	ClusterAccessUpdate = Action{"cluster_access_update"}
	ClusterRBACApplied  = Action{"cluster_rbac_applied"}
	// ClusterTest is a connection test an admin ran from the console (Resource
	// "clusters", Name the cluster id or empty for a cluster not saved yet,
	// Detail "stored=true" when the stored credentials were used). The
	// credentials and the server URL are never logged.
	ClusterTest = Action{"cluster_test"}
	// AIProbe is a request the admin console made k9w send to a model provider
	// before anything was saved: a model list, a check of a draft or of a saved
	// model (Resource "ai", Name the target host, Detail "kind=models port=443").
	// The key is never logged.
	AIProbe = Action{"ai_probe"}
	// ClusterDown and ClusterUp are the monitor seeing a cluster stop and start
	// answering (Resource "clusters", Name the cluster id, no user). They are
	// written once per change, not once per failed check.
	ClusterDown = Action{"cluster_down"}
	ClusterUp   = Action{"cluster_up"}

	// AIBlocked is a message of the assistant that the input guard refused (or
	// refused because the person is in the cooldown after repeated blocks);
	// Resource "ai", Detail "category=jailbreak hash=<12 hex>" (the category
	// is jailbreak, abuse, harmful, cooldown or repeat_offender). The text is
	// never logged. AILeakBlocked is an answer withheld because it contained
	// the assistant's own instructions.
	AIBlocked     = Action{"ai_blocked"}
	AILeakBlocked = Action{"ai_leak_blocked"}
	// AIMetricsRaw is a raw PromQL query the assistant was asked to send to the
	// Prometheus (Resource "ai/metrics", Detail "via=ai promql=<the query, cut>").
	// Raw PromQL is not subject to Kubernetes RBAC, so every attempt is logged;
	// Outcome is denied when the person is not in k9w:super-admin.
	AIMetricsRaw = Action{"ai_metrics_raw"}
	// AIPolicyRefused is a proposal of the assistant that k9w's own policy
	// refused before any card was shown (RBAC, credentials, nodes, admission
	// webhooks, privileged pod shapes; also for k9w:super-admin). Resource is the
	// resource type, Namespace and Name the target, Detail "via=ai
	// action=apply reason=<the reason>"; the object body is never logged.
	AIPolicyRefused = Action{"ai_policy_refused"}
	// WebAuthnRegister, WebAuthnLogin, WebAuthnDelete and WebAuthnRename are a
	// passkey added, used to finish a login, removed and renamed (a step-up
	// with a passkey is StepUp). Detail is "reason=<why>" on a refusal and
	// "cred=<8 hex digits of the hash of the credential ID>"; the credential ID
	// and the public key are never logged.
	WebAuthnRegister = Action{"webauthn_register"}
	WebAuthnLogin    = Action{"webauthn_login"}
	WebAuthnDelete   = Action{"webauthn_delete"}
	WebAuthnRename   = Action{"webauthn_rename"}
	// BackupExport is a backup written (Resource "backup", Name the namespace
	// or "local", Detail "sha256=<the file's> users=.. clusters=..
	// conversations=included|excluded").
	// BackupRestore is a backup restored over the whole state (Detail with the
	// file's SHA-256, what it held and the safety backup's hash). The
	// passphrase is never logged.
	BackupExport  = Action{"backup_export"}
	BackupRestore = Action{"backup_restore"}
	// BackupUpload is a backup made for object storage and uploaded
	// (Resource "backup", Name the object's file name, Detail "trigger=schedule|manual|cli
	// bytes=.. sha256=<16 hex> deleted=<old ones removed> conversations=included|excluded"
	// (the CLI: no deleted=), or on a failure
	// "trigger=.. error=<the storage's error code or a short kind>").
	// BackupBucketPreview is a backup of the bucket checked for a restore in
	// the admin console (nothing written; Name the key, Detail "sha256=.."
	// or "reason=.."). A restore from the bucket is BackupRestore with
	// "source=s3". The identity (private key) is never logged.
	BackupUpload        = Action{"backup_upload"}
	BackupBucketPreview = Action{"backup_bucket_preview"}
	// BackupPreview is a backup uploaded to the admin console and checked
	// for a restore (nothing written): Detail "sha256=<the file's>" on
	// success, "reason=<code>" on a refusal (a wrong passphrase, a damaged or
	// newer file, too large).
	BackupPreview = Action{"backup_preview"}
	// BackupSettings is a change of the object storage settings in Admin >
	// Backup (Resource "backup-settings", Name the keys, Detail the values
	// changed; the access key only as "credentials=changed|removed").
	// BackupStorageTest is a test of the storage (Detail the endpoint's host,
	// the bucket and the result).
	BackupSettings    = Action{"backup_settings"}
	BackupStorageTest = Action{"backup_storage_test"}
	// AccessCheck is an administrator asking what another account may do
	// (can-i; Resource "users", Name the account). Asking about oneself is
	// not recorded.
	AccessCheck = Action{"access_check"}
	// SuspectedAttack is a security threshold of the statistics crossed (User
	// or SourceIP the one it is about, Resource "security", Detail
	// "signal=<credential_guessing|ip_probing|user_overreach|mass_destructive>
	// count=<n> window=<n>m"). It is written once per window; nothing is
	// refused because of it.
	SuspectedAttack = Action{"suspected_attack"}
	// SecurityEvent is a security event of the statistics that no other audit
	// line records: a refusal of a role or of the cluster, a bad CSRF token, a
	// foreign origin, a dead session, a refused WebSocket or a malformed body
	// (User and SourceIP when known, Resource "security", Detail
	// "kind=<forbidden|csrf|bad_origin|bad_session|ws_refused|bad_body>" and
	// "cluster=<id>" when it was about one; Resource, Namespace and Name are the
	// object instead when the request named one). It lets Statistics > Top
	// suspicious IPs and users open the events they count.
	SecurityEvent = Action{"security_event"}
	// AlertSettings is a change of Admin > Alerts (Resource "alerts", Detail a
	// summary of the rules and the group identity). TelegramLink and
	// TelegramUnlink are the group linked (User "telegram", Name the group's
	// title) or removed; AlertCode a one-time link code made; AlertTest a test
	// message. TelegramQuestion is one question of the group (Name the person's
	// display name, Detail "tg_user=.. group=.. len=.. tools=.."). Neither a
	// question, an answer nor the bot token is ever logged.
	AlertSettings  = Action{"alert_settings"}
	AlertMute      = Action{"alert_mute"}
	AlertUnmute    = Action{"alert_unmute"}
	AlertCode      = Action{"telegram_link_code"}
	TelegramLink   = Action{"telegram_link"}
	TelegramUnlink = Action{"telegram_unlink"}
	AlertTest      = Action{"alert_test"}
	// AlertSwitch is the on/off switch of the alerts set in Admin > Alerts
	// (Detail "enabled=on|off"); AlertToken the bot token set or cleared there
	// (Detail "set" or "cleared"). The token is never in an audit line.
	AlertSwitch      = Action{"alert_switch"}
	AlertToken       = Action{"alert_token"}
	TelegramQuestion = Action{"telegram_question"}
	// TelegramPair, TelegramUnpair, TelegramOTP, TelegramSecretRequest,
	// TelegramNotices and TelegramNoticeTest are the private-chat pairing,
	// Secret viewing (ADR 0021) and account security notice (ADR 0025) flows.
	// No pair code, OTP, token or Secret value is ever logged.
	TelegramPair          = Action{"telegram_pair"}
	TelegramUnpair        = Action{"telegram_unpair"}
	TelegramOTP           = Action{"telegram_otp"}
	TelegramSecretRequest = Action{"telegram_secret_request"}
	TelegramNotices       = Action{"telegram_notices"}
	TelegramNoticeTest    = Action{"telegram_notice_test"}
	// MetricsSource is a change of the metrics source of a cluster in Admin >
	// Clusters (Resource "clusters", Name the cluster, Detail "set kind=.. auth=..
	// secret=set|kept|none" or "cleared"); MetricsSourceTest a test of it (Detail
	// "saved=true|false"). SizingSettings is a change of the defaults of the sizing
	// report (Detail "headroom=.. horizon=.. step=.. target=.."). The bearer
	// token or password and the URL are never in an audit line.
	MetricsSource     = Action{"metrics_source"}
	MetricsSourceTest = Action{"metrics_source_test"}
	SizingSettings    = Action{"sizing_settings"}
	// RightSizingSwitch is the on/off switch of right-sizing (detail "enabled=on|off").
	RightSizingSwitch = Action{"rightsizing_switch"}
	// TrafficMapSwitch is the per-cluster traffic map switch and source change
	// (Resource "clusters", Name the cluster, Detail "enabled=on|off source=auto|otel|obi").
	TrafficMapSwitch = Action{"traffic_map_switch"}
	// SecurityRead is a read of a security check report or an assistant finding.
	SecurityRead = Action{"security_read"}
	// SecurityScan records the start and end of a security check.
	SecurityScan = Action{"security_scan"}
	// SecurityAccept records accepting a finding; SecurityUnaccept removes it.
	SecurityAccept   = Action{"security_accept"}
	SecurityUnaccept = Action{"security_unaccept"}
	// SecuritySwitch records a change of the per-cluster security check switch.
	SecuritySwitch = Action{"security_switch"}
	// ClusterAISettings is a per-cluster AI model availability policy change
	// (Resource "clusters", Name the cluster, Detail "mode=all|selected|off ...").
	ClusterAISettings = Action{"cluster_ai_settings"}
	// ClusterDebugSettings is a per-cluster debug settings change in Admin > Clusters > Edit > Debug
	// (Resource "clusters", Name the cluster, Detail "enabled=on|off node=on|off ns=...").
	ClusterDebugSettings = Action{"cluster_debug_settings"}
	// ClusterDebugTest is a read-only debug readiness check for one cluster
	// (Resource "clusters", Name the cluster, Detail "ns=... ok=true|false").
	ClusterDebugTest = Action{"cluster_debug_test"}
	// AlertmanagerToken is a token of the alerts receiver made, rotated or
	// revoked with the admin API (alerts/tokens) (Resource "alerts", Name the
	// cluster, Detail "create|rotate|revoke id=.. kind=.. name=..").
	// The secret is never in an audit line.
	AlertmanagerToken = Action{"alertmanager_token"}
	// AlertSilence is a silence made, changed or expired with API v2
	// (/alertmanager/<cluster>/api/v2/silences; Resource "alerts", Name the
	// cluster, Detail "create|update|expire id=.. by=.. matchers=..").
	AlertSilence = Action{"alert_silence"}
	// AlertmanagerConfig is the Alertmanager configuration of a cluster's
	// alerts saved or reset (alerts/config) (Resource "alerts", Name the
	// cluster, Detail the receivers with their webhook hosts and channels, or
	// "reset"). Webhook URLs are never written whole.
	AlertmanagerConfig = Action{"alertmanager_config"}
)

// Actions returns every predefined action name, in declaration order.
func Actions() []string {
	// ObjectRead is left out: the console, whose filter this is, has none.
	all := []Action{Login, TOTPVerify, TOTPEnroll, RecoveryCode, RecoveryCodesRenew, StepUp, Logout, LogoutAll, Lockout, LoginRefused, LoginCap, UserUnlock,
		UserAdd, UserList, UserPasswd, UserDisable, UserEnable, UserReset2FA, UserDelete, UserGroups,
		UserRevoke, PasswordChange, ExecStart, ExecEnd, DebugStart, DebugEnd, TerminalFile, LogRead, SecretReveal, WriteStart, ObjectApply, ObjectDelete,
		ObjectScale, ObjectRestart, ObjectRestore, NodeCordon, NodeUncordon, NodeDrain, RolloutUndo, SetImage, ObjectResources, CronJobTrigger, CronJobSuspend, CronJobResume, PortForward, HelmValues, HelmRollback, HelmUninstall, FeatureDenied,
		SettingsChange, SettingsConfirm, SettingsRollback, GroupCreate, GroupDelete, AITurn, AIProposal,
		AIConfigChange, AIConfigReset, AIKeySet, AIKeyDelete, AIConvDelete, AIQuestionsRead, AIQuestionsDelete, ClusterAdd, ClusterUpdate, ClusterRemove, ClusterAccessUpdate, ClusterRBACApplied, ClusterTest, AIProbe, ClusterDown, ClusterUp,
		ProtectedNamespaceDenied, IntegrityMigrated, IntegrityViolation, AIBlocked, AILeakBlocked, AIMetricsRaw, AIPolicyRefused,
		WebAuthnRegister, WebAuthnLogin, WebAuthnDelete, WebAuthnRename, BackupExport, BackupRestore, BackupPreview,
		BackupUpload, BackupBucketPreview, AccessCheck, BackupSettings, BackupStorageTest,
		AlertSettings, AlertMute, AlertUnmute, AlertCode, TelegramLink, TelegramUnlink, AlertTest, AlertSwitch, AlertToken, TelegramQuestion, TelegramPair, TelegramUnpair, TelegramOTP, TelegramSecretRequest, TelegramNotices, TelegramNoticeTest, SuspectedAttack, SecurityEvent, MetricsSource, MetricsSourceTest, SizingSettings, RightSizingSwitch, TrafficMapSwitch, SecurityRead, SecurityScan, SecurityAccept, SecurityUnaccept, SecuritySwitch, ClusterAISettings, ClusterDebugSettings, ClusterDebugTest, AlertmanagerToken, AlertSilence, AlertmanagerConfig}
	out := make([]string, len(all))
	for i, a := range all {
		out[i] = a.String()
	}
	return out
}

// ActionOf is the action of a name read back from the log.
func ActionOf(name string) Action { return Action{name} }

// OutcomeOf is the outcome of a name read back from the log.
func OutcomeOf(name string) Outcome {
	for _, o := range []Outcome{Success, Failure, Denied, Started} {
		if o.name == name {
			return o
		}
	}
	return Unknown
}

// Outcome is the result of an action.
type Outcome struct{ name string }

// String returns the outcome as written to the log.
func (o Outcome) String() string {
	if o.name == "" {
		return "unknown"
	}
	return o.name
}

// Outcomes. Denied means a policy refused the request (rate limit, lockout,
// RBAC, feature flag); Failure means it was attempted and failed; Unknown
// means a write was sent and may or may not have been applied; Started means
// it is about to be sent (WriteStart).
var (
	Success = Outcome{"success"}
	Failure = Outcome{"failure"}
	Denied  = Outcome{"denied"}
	Unknown = Outcome{"unknown"}
	Started = Outcome{"started"}
)

// Event is one audit record. Time defaults to the time of Record.
type Event struct {
	Time      time.Time
	User      string // k9w username without the "k9w:" prefix; empty for the local CLI or an unknown user
	SourceIP  netip.Addr
	Action    Action
	Resource  string // e.g. "v1/pods", "apps/v1/deployments", "users"
	Namespace string
	Name      string
	Outcome   Outcome
	// Detail is a short note in a fixed form, e.g. "via=ai proposal=1a2b3c" on
	// a write the assistant proposed, or "tools=4 in=1200 out=300" on an
	// assistant turn. Never free text from a user or a model.
	Detail string
	// Agent is an optional short client/browser label (e.g. "Chrome on Linux")
	// carried for in-process listeners such as account security notices. It is
	// never written to the audit log.
	Agent string
	// Verb and Cluster say what a refused request wanted, for the event log
	// (internal/events). In-process only, like Agent.
	Verb, Cluster string
	// Account is the k9w account behind a chat identity (User), when it is
	// known. Like Agent it is for in-process listeners (the statistics per
	// user) and never written to the audit log.
	Account string
}

// Auditor records events. Implementations must be safe for concurrent use.
type Auditor interface {
	Record(Event)
}

// Nop discards events.
type Nop struct{}

// Record implements Auditor.
func (Nop) Record(Event) {}

// Logger writes events as JSON lines.
type Logger struct {
	mu    sync.Mutex
	w     io.Writer
	reads io.Writer // for ObjectRead; nil: w
	now   func() time.Time
}

// New returns a Logger writing to w (stdout in production).
func New(w io.Writer) *Logger { return &Logger{w: w, now: time.Now} }

// NewSplit is New with ObjectRead lines written to reads instead of w: reads are
// many, and must not push what was changed out of a sink that holds only so much.
func NewSplit(w, reads io.Writer) *Logger { return &Logger{w: w, reads: reads, now: time.Now} }

// line fixes the field names and order of the log format.
type line struct {
	Time      string `json:"time"`
	User      string `json:"user"`
	SourceIP  string `json:"sourceIP"`
	Action    string `json:"action"`
	Resource  string `json:"resource"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Outcome   string `json:"outcome"`
	Detail    string `json:"detail,omitempty"`
}

// Record implements Auditor. Write errors are ignored: an audit sink that is
// down must not take the server down with it.
func (l *Logger) Record(e Event) {
	t := e.Time
	if t.IsZero() {
		t = l.now()
	}
	ip := ""
	if e.SourceIP.IsValid() {
		ip = e.SourceIP.String()
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(line{
		Time:      t.UTC().Format(time.RFC3339Nano),
		User:      clean(e.User, 64, isUserChar),
		SourceIP:  ip,
		Action:    e.Action.String(),
		Resource:  clean(e.Resource, 253, isNameChar),
		Namespace: clean(e.Namespace, 63, isNameChar),
		Name:      cleanObjectName(e.Name),
		Outcome:   e.Outcome.String(),
		Detail:    clean(e.Detail, 160, isDetailChar),
	})
	l.mu.Lock()
	defer l.mu.Unlock()
	w := l.w
	if e.Action == ObjectRead && l.reads != nil {
		w = l.reads
	}
	_, _ = w.Write(escapeNonPrintable(buf.Bytes()))
}

const invalid = "<invalid>"

func isUserChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == '.'
}

// isDetailChar allows the characters of "key=value key=value" notes.
func isDetailChar(c byte) bool {
	return isNameChar(c) || c == '=' || c == ' ' || c == ','
}

// isNameChar covers Kubernetes object and resource names, group/version
// paths and RBAC-style names.
func isNameChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '-' || c == '_' || c == '.' || c == ':' || c == '/'
}

func clean(s string, max int, ok func(byte) bool) string {
	if len(s) > max {
		return invalid
	}
	for i := 0; i < len(s); i++ {
		if !ok(s[i]) {
			return invalid
		}
	}
	return s
}

// cleanObjectName accepts what a request path can name (kube.ValidName): any
// valid UTF-8 of at most 253 bytes, other than "." and "..", without ASCII controls, space, DEL, '/',
// '%' or '\'.
func cleanObjectName(s string) string {
	if s == "." || s == ".." || len(s) > 253 || !utf8.ValidString(s) || strings.ContainsAny(s, `/%\`) ||
		strings.ContainsFunc(s, func(r rune) bool { return r <= ' ' || r == 0x7f }) {
		return invalid
	}
	return s
}

// escapeNonPrintable rewrites every non-ASCII rune that does not print as a
// JSON \u escape, so the line cannot steer a terminal or reorder its own text.
// Such runes occur only inside JSON strings, where the escape means the same.
func escapeNonPrintable(line []byte) []byte {
	hidden := func(r rune) bool { return r >= 0x7f && !unicode.IsPrint(r) }
	if bytes.IndexFunc(line, hidden) < 0 {
		return line
	}
	out := make([]byte, 0, len(line)+16)
	for _, r := range string(line) {
		if !hidden(r) {
			out = utf8.AppendRune(out, r)
			continue
		}
		for _, u := range utf16.Encode([]rune{r}) {
			out = fmt.Appendf(out, `\u%04x`, u)
		}
	}
	return out
}

// Recorder keeps events in memory, for tests.
type Recorder struct {
	mu     sync.Mutex
	events []Event
}

// Record implements Auditor.
func (r *Recorder) Record(e Event) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, e)
}

// Events returns a copy of the recorded events.
func (r *Recorder) Events() []Event {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]Event(nil), r.events...)
}
