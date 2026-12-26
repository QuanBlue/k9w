// Per-cluster alerts API calls (docs/api.md, "Alerts"; ADR 0026).
// Bot tokens can be set and cleared (super-admin only) but never read back:
// a view only reports whether a usable token is set and where it comes from.

import { request } from "../../api";

export const KINDS = [
  "crashloop", "oomkilled", "podfailed", "image-pull", "pod-pending",
  "workload-unavailable", "hpa-maxed", "job-failed", "cronjob-missed",
  "nodenotready", "node-pressure", "pvcusage", "pvc-pending", "certexpiry", "security", "security-finding",
  "rollout-stuck", "service-no-endpoints", "disk-fill-forecast",
  "cluster-unreachable", "backup-failed", "alert-source-silent",
] as const;
export type Kind = (typeof KINDS)[number];

export const THRESHOLD_BOUNDS = {
  minutes: { min: 1, max: 1440 },
  percent: { min: 1, max: 100 },
  days: { min: 1, max: 365 },
  hours: { min: 1, max: 8760 },
} as const;

export interface KindInfo {
  title: string;
  help: string;
  /** What the threshold counts; absent for a rule without one. */
  unit?: keyof typeof THRESHOLD_BOUNDS;
  /** Built-in default values, for reset-to-default and meta lines. */
  defaultEnabled: boolean;
  defaultThreshold?: number;
  thresholdMax?: number;
  scoped: boolean;
  /** True for k9w self-monitoring rules that live only on the primary cluster. */
  primaryOnly?: boolean;
}

export const KIND_INFO: Record<Kind, KindInfo> = {
  crashloop: { title: "Crash loop", help: "A container restarts again and again.", defaultEnabled: true, scoped: true },
  oomkilled: { title: "OOM killed", help: "A container ran out of memory within the last hour.", defaultEnabled: true, scoped: true },
  podfailed: { title: "Pod failed", help: "A pod has been in phase Failed for longer than this.", unit: "minutes", defaultEnabled: true, defaultThreshold: 10, scoped: true },
  "image-pull": { title: "Image pull failing", help: "A container has been waiting this long because Kubernetes could not pull its image.", unit: "minutes", defaultEnabled: true, defaultThreshold: 5, scoped: true },
  "pod-pending": { title: "Pod pending", help: "A pod has been Pending for this long without an image pull error.", unit: "minutes", defaultEnabled: true, defaultThreshold: 15, scoped: true },
  "workload-unavailable": { title: "Workload unavailable", help: "A Deployment, StatefulSet or DaemonSet has been short of available replicas for this long.", unit: "minutes", defaultEnabled: true, defaultThreshold: 10, scoped: true },
  "hpa-maxed": { title: "Autoscaler at maximum", help: "A HorizontalPodAutoscaler has been at or above its maximum replica count for this long.", unit: "minutes", defaultEnabled: false, defaultThreshold: 30, scoped: true },
  "job-failed": { title: "Job failed", help: "A Job finished with a Failed condition in the last 24 hours.", defaultEnabled: true, scoped: true },
  "cronjob-missed": { title: "CronJob not running", help: "Extra grace after two expected starts and the starting deadline for a CronJob that is not suspended.", unit: "minutes", defaultEnabled: false, defaultThreshold: 30, scoped: true },
  nodenotready: { title: "Node not ready", help: "A node has not been Ready for longer than this.", unit: "minutes", defaultEnabled: true, defaultThreshold: 5, scoped: false },
  "node-pressure": { title: "Node under pressure", help: "A node reports memory, disk or PID pressure.", defaultEnabled: true, scoped: false },
  pvcusage: { title: "Volume almost full", help: "A volume claim is used above this share. Primary cluster only; needs volumeStats.enabled.", unit: "percent", defaultEnabled: false, defaultThreshold: 90, scoped: true },
  "pvc-pending": { title: "Volume claim pending", help: "A persistent volume claim has been waiting this long to bind to a volume.", unit: "minutes", defaultEnabled: true, defaultThreshold: 10, scoped: true },
  certexpiry: { title: "Certificate expiring", help: "A TLS Secret's certificate ends within this time. Needs alerts.certificateExpiry in the chart.", unit: "days", defaultEnabled: false, defaultThreshold: 14, scoped: true },
  security: { title: "Suspected attack", help: "k9w flagged sign-in guessing, probing or a burst of deletions for this cluster.", defaultEnabled: true, scoped: false },
  "security-finding": { title: "New critical security finding", help: "The security check (:security) reported a new critical finding on this cluster. Off until security check is enabled.", defaultEnabled: true, scoped: false },
  "rollout-stuck": { title: "Rollout stuck", help: "A Deployment rollout has exceeded its Kubernetes progress deadline.", defaultEnabled: true, scoped: true },
  "service-no-endpoints": { title: "Service has no endpoints", help: "A Service with a pod selector has had no ready endpoints for this long.", unit: "minutes", defaultEnabled: true, defaultThreshold: 5, scoped: true },
  "disk-fill-forecast": { title: "Volume filling up", help: "Six hours of metrics predict a volume claim or node filesystem will fill within this many hours. Namespace filters apply to volume claims.", unit: "hours", defaultEnabled: false, defaultThreshold: 24, thresholdMax: 168, scoped: true },
  "cluster-unreachable": {
    title: "Cluster unreachable",
    help: "A managed cluster has not answered k9w's health check for longer than this. Primary cluster only; also sent to the unreachable cluster's own channels if it has any.",
    unit: "minutes",
    defaultEnabled: true,
    defaultThreshold: 5,
    scoped: false,
    primaryOnly: true,
  },
  "backup-failed": {
    title: "k9w backup failed",
    help: "The last scheduled k9w state backup to object storage failed, or the newest successful backup is older than this. Primary cluster only.",
    unit: "hours",
    defaultEnabled: true,
    defaultThreshold: 26,
    scoped: false,
    primaryOnly: true,
  },
  "alert-source-silent": {
    title: "Alert source silent",
    help: "Prometheus or vmalert sent this cluster alerts in the last day, then nothing for this long. Their alert rules usually include an always-firing Watchdog alert that keeps this quiet.",
    unit: "minutes",
    defaultEnabled: false,
    defaultThreshold: 15,
    scoped: false,
  },
};

/** Rule kinds shown in the Rules list for a cluster (primary-only rules are hidden on secondary clusters). */
export function kindsForCluster(primary: boolean): Kind[] {
  return primary ? [...KINDS] : KINDS.filter((k) => !KIND_INFO[k].primaryOnly);
}

export const DEFAULT_REPEAT_HOURS = 4;
export const DEFAULT_MAX_PER_HOUR = 20;

export const SEVERITIES = ["critical", "warning", "info"] as const;
export type Severity = (typeof SEVERITIES)[number];

/** The severity label of a rule's alerts when it sets none (internal/alerts/settings.go defaultSeverity). */
export function defaultSeverity(k: Kind): Severity {
  return k === "nodenotready" || k === "cluster-unreachable" || k === "security" || k === "security-finding" || k === "backup-failed" ? "critical" : "warning";
}

export interface Rule {
  enabled: boolean;
  /** The severity label of the rule's alerts; absent takes the default of the kind. */
  severity?: Severity;
  threshold?: number;
  include?: string[];
  exclude?: string[];
}

export type Role = "viewer" | "editor" | "admin";

export const DELIVERY_CHANNELS = ["", "telegram", "mattermost", "both"] as const;
export type DeliveryChannel = (typeof DELIVERY_CHANNELS)[number];

export type AlertChannelType = "telegram" | "mattermost";

export type MattermostState = "ok" | "error" | "unauthorized" | "forbidden" | "suspended" | "off";
export type MattermostSource = "web" | "file" | "";

export interface AlertChannelView {
  id: string;
  name?: string;
  nameSource?: "file" | "web" | "";
  type: AlertChannelType;
  enabled: boolean;
  source?: MattermostSource;
  storable: boolean;
  // Telegram fields:
  tokenSet?: boolean;
  tokenProblem?: string;
  tokenSource?: "file" | "web";
  linked?: boolean;
  linkSource?: "file" | "web" | "";
  chatId?: string;
  chatTitle?: string;
  linkedAt?: string;
  codeExpires?: string;
  botName?: string;
  /** Telegram getMe can_read_all_group_messages; false means privacy mode is on (absent = not checked or send-only). */
  canReadAllGroupMessages?: boolean;
  lastPoll?: string;
  lastError?: string;
  lastErrorAt?: string;
  /** Telegram "Receive messages"; false = send-only (absent = on). */
  receive?: boolean;
  receiveSource?: "file" | "";
  /** Set when the deployment decides the resolved messages of this channel (wins over settings.sendResolved). */
  sendResolved?: boolean;
  /** New chat ID of a group whose chat ID comes from Helm (linkSource "file") after Telegram moved it to a supergroup. */
  migratedTo?: string;
  // Mattermost-compatible fields:
  configured?: boolean;
  configSource?: MattermostSource;
  channelSource?: MattermostSource;
  apiUrl?: string;
  wsUrl?: string;
  channelId?: string;
  channelName?: string;
  state?: MattermostState;
  lastConnect?: string;
  suspendedUntil?: string;
  /** Console-stored fields currently shadowed by Helm deployment values. */
  shadowedFields?: string[];
}

export interface AlertChannelInput {
  id?: string;
  name?: string;
  type: AlertChannelType;
  enabled: boolean;
  token?: string;
  clearToken?: boolean;
  chatId?: string;
  /** Telegram "Receive messages"; omitted keeps the stored value. */
  receive?: boolean;
  apiUrl?: string;
  wsUrl?: string;
  channelId?: string;
}

export interface ChannelSummary {
  id: string;
  name?: string;
  type: AlertChannelType;
  enabled: boolean;
  ready: boolean;
  tokenSet?: boolean;
  botName?: string;
  state?: MattermostState | string;
  lastError?: string;
}

export interface MattermostView {
  configured: boolean;
  source: MattermostSource;
  configSource?: MattermostSource;
  channelSource?: MattermostSource;
  storable: boolean;
  apiUrl: string;
  wsUrl: string;
  channelId: string;
  channelName?: string;
  linkedAt?: string;
  botName: string;
  state: MattermostState;
  lastConnect: string;
  lastError: string;
  lastErrorAt: string;
  suspendedUntil: string;
}

export interface MattermostConfigInput {
  apiUrl: string;
  wsUrl: string;
  channelId: string;
  token: string;
}

export interface MattermostTestInput {
  apiUrl?: string;
  wsUrl?: string;
  token?: string;
  channelId?: string;
  alertChannelId?: string;
}

export interface MattermostTestResult {
  ok: boolean;
  botName?: string;
  channelName?: string;
  error?: string;
}

export interface AlertSettings {
  rules: Record<Kind, Rule>;
  repeatHours: number;
  maxPerHour: number;
  /** Chat channels also get a message when an alert resolves (default off). */
  sendResolved?: boolean;
  delivery?: DeliveryChannel;
  chat: boolean;
  privateSecrets?: boolean;
  /** Values in the private chat, deleted after a minute, instead of links. */
  secretsInChat?: boolean;
  /** The same for Mattermost-compatible direct messages (its own switch). */
  mmSecretsInChat?: boolean;
  identity: { role: Role; namespaces: string[] };
  model: string;
}

export interface AlertSettingsPatch {
  rules?: Partial<Record<Kind, Rule>>;
  repeatHours?: number;
  maxPerHour?: number;
  sendResolved?: boolean;
  delivery?: DeliveryChannel;
  chat?: boolean;
  privateSecrets?: boolean;
  /** Values in the private chat, deleted after a minute, instead of links. */
  secretsInChat?: boolean;
  /** The same for Mattermost-compatible direct messages (its own switch). */
  mmSecretsInChat?: boolean;
  identity?: { role: Role; namespaces: string[] };
  model?: string;
}

export interface Delivery {
  id: string;
  at: string;
  kind: Kind | "test";
  state: "firing" | "repeat" | "resolved" | "test";
  count: number;
  items?: string[];
  result: "sent" | "failed" | "held";
  error?: string;
  channelId?: string;
  channelName?: string;
  channelType?: AlertChannelType | string;
}

export interface AlertObject {
  kind: Kind;
  namespace?: string;
  name: string;
}

export interface AlertMute extends AlertObject {
  until?: string;
  by: string;
  at: string;
}

export type MuteDuration = "1h" | "1d" | "resolved";

/** One row in the Admin > Alerts overview (GET /api/admin/alerts). */
export interface ClusterAlertSummary {
  cluster: string;
  displayName?: string;
  primary: boolean;
  enabled: boolean;
  enabledSource: "deployment" | "default" | "web";
  deploymentEnabled: boolean;
  /** Set when primary alerts are console-enabled without Helm RBAC/NetworkPolicy. */
  helmWarning?: string;
  tokenSet: boolean;
  tokenSource?: "file" | "web";
  tokenProblem?: string;
  linked: boolean;
  chatTitle?: string;
  botName?: string;
  /** Telegram getMe can_read_all_group_messages; false means privacy mode is on (absent = not checked or send-only). */
  canReadAllGroupMessages?: boolean;
  lastPoll?: string;
  lastError?: string;
  lastErrorAt?: string;
  open: number;
  delivery?: DeliveryChannel;
  mmConfigured?: boolean;
  mmState?: MattermostState;
  mmBotName?: string;
  channels?: ChannelSummary[];
}

export interface AlertsOverview {
  clusters: ClusterAlertSummary[];
  superAdmin: boolean;
}

/** Per-cluster alerts view (GET /api/admin/clusters/{id}/alerts). */
export interface AlertsView {
  cluster: string;
  displayName?: string;
  primary: boolean;
  /** Whether alerts run now for this cluster. */
  enabled: boolean;
  /** Who decided: "deployment" (primary chart/flag), "default" (remote off), or "web" (switch here). */
  enabledSource: "deployment" | "default" | "web";
  /** The default of the deployment on primary (false on remote). */
  deploymentEnabled: boolean;
  /** The deployment turns the resolved messages on for every cluster (Helm alerts.sendResolved). */
  deploymentSendResolved?: boolean;
  /** Set when primary alerts are console-enabled without Helm RBAC/NetworkPolicy. */
  helmWarning?: string;
  settings: AlertSettings;
  forecastMetricsConfigured?: boolean;
  tokenSet: boolean;
  tokenProblem?: string;
  /** "file": a Secret of the deployment (primary only, cannot be changed here); "web": set here. */
  tokenSource?: "file" | "web";
  /** The console can store a token (no file of the deployment, and a key to seal it with). */
  tokenStorable: boolean;
  /** True for super-admins: may set/clear bot token, link/unlink group, and change assistant settings. */
  canManageBot: boolean;
  linked: boolean;
  linkSource?: "file" | "web" | "";
  chatId?: string;
  chatTitle?: string;
  linkedAt?: string;
  codeExpires?: string;
  status: { replica?: string; botName?: string; canReadAllGroupMessages?: boolean; lastPoll?: string; lastError?: string; lastErrorAt?: string; ruleErrors?: Partial<Record<Kind, string>> };
  deliveries: Delivery[];
  open: number;
  openObjects?: AlertObject[];
  muted?: AlertMute[];
  ai: boolean;
  models: string[];
  publicURL: string;
  limits: { questionsPerHour: number; questionsPerUserPerMinute: number };
  mattermost?: MattermostView;
  channels?: AlertChannelView[];
}

/** The bot's own status in a Telegram group (getChatMember), or "not_found" for an unknown chat ID. */
export type TelegramMember = "creator" | "administrator" | "member" | "restricted" | "left" | "kicked" | "not_found";

/** One group or supergroup a channel's bot got an update from. */
export interface TelegramChatView {
  id: string;
  title?: string;
  type?: string;
  lastSeen?: string;
  migratedTo?: string;
  migratedFrom?: string;
  /** Absent when unknown. */
  member?: TelegramMember;
}

/** GET .../alerts/channels/{cid}/telegram-chats (super-admin only). */
export interface TelegramChatsView {
  botName?: string;
  /** true: getMe answered; false: Telegram refused the token; absent: unknown. */
  tokenOk?: boolean;
  tokenError?: string;
  canReadAllGroupMessages?: boolean;
  /** false for a send-only channel (its bot is never read, so it sees no groups). */
  receive: boolean;
  chats: TelegramChatView[];
  /** What the bot knows about the channel's chat ID (absent: no chat ID). */
  linked?: { chatId: string; member?: TelegramMember; seen: boolean; lastSeen?: string; migratedTo?: string };
}

export type TokenTestResult =
  | { ok: true; botName?: string; ms: number }
  | { ok: false; error: string };

const clusterBase = (cluster: string) => `/api/admin/clusters/${encodeURIComponent(cluster)}/alerts`;

function linkQuery(channel?: AlertChannelType, channelId?: string): string {
  const qs = new URLSearchParams();
  if (channel) qs.set("channel", channel);
  if (channelId) qs.set("channelId", channelId);
  const s = qs.toString();
  return s ? `?${s}` : "";
}

export const listAlertsOverview = (o: { background?: boolean } = {}) => request<AlertsOverview>("/api/admin/alerts", o);
export const getClusterAlerts = (cluster: string, o: { background?: boolean } = {}) => request<AlertsView>(clusterBase(cluster), o);
export const setClusterAlertsEnabled = (cluster: string, enabled: boolean) => request<AlertsView>(`${clusterBase(cluster)}/enabled`, { method: "PUT", body: { enabled } });
export const putClusterAlertChannels = (cluster: string, channels: AlertChannelInput[]) =>
  request<AlertsView>(`${clusterBase(cluster)}/channels`, { method: "PUT", body: { channels } });
export const clearShadowedAlertChannel = (cluster: string, channelId: string) =>
  request<AlertsView>(`${clusterBase(cluster)}/channels/${encodeURIComponent(channelId)}/shadowed`, { method: "DELETE" });
export const putClusterAlertToken = (cluster: string, token: string) => request<AlertsView>(`${clusterBase(cluster)}/token`, { method: "PUT", body: { token } });
export const testClusterAlertToken = (cluster: string, token: string, channelId?: string) =>
  request<TokenTestResult>(`${clusterBase(cluster)}/token/test`, { method: "POST", body: { token, ...(channelId ? { channelId } : {}) } });
export const deleteClusterAlertToken = (cluster: string) => request<AlertsView>(`${clusterBase(cluster)}/token`, { method: "DELETE" });
export const putClusterAlertSettings = (cluster: string, s: AlertSettingsPatch) => request<AlertSettings>(`${clusterBase(cluster)}/settings`, { method: "PUT", body: s });
export const muteClusterAlert = (cluster: string, body: AlertObject & { duration: MuteDuration }) =>
  request<void>(`${clusterBase(cluster)}/mutes`, { method: "POST", body });
export const unmuteClusterAlert = (cluster: string, body: AlertObject) =>
  request<void>(`${clusterBase(cluster)}/mutes`, { method: "DELETE", body });
/** chatId: test a typed (unsaved) chat ID instead of the saved one; the server asks Telegram afresh. */
export const getTelegramChats = (cluster: string, channelId: string, o: { background?: boolean; chatId?: string } = {}) =>
  request<TelegramChatsView>(
    `${clusterBase(cluster)}/channels/${encodeURIComponent(channelId)}/telegram-chats${o.chatId ? `?chatId=${encodeURIComponent(o.chatId)}` : ""}`,
    { background: o.background },
  );
export const newClusterLinkCode = (cluster: string, channel?: AlertChannelType, channelId?: string) =>
  request<{ code: string; expires: string }>(`${clusterBase(cluster)}/link-code${linkQuery(channel, channelId)}`, { method: "POST", body: {} });
export const unlinkClusterGroup = (cluster: string, channel?: AlertChannelType, channelId?: string) =>
  request<void>(`${clusterBase(cluster)}/link${linkQuery(channel, channelId)}`, { method: "DELETE" });
export const sendClusterAlertTest = (cluster: string, channelId?: string) =>
  request<void>(`${clusterBase(cluster)}/test`, { method: "POST", body: channelId ? { channelId } : {} });
export const putClusterMattermost = (cluster: string, body: MattermostConfigInput) =>
  request<AlertsView>(`${clusterBase(cluster)}/mattermost`, { method: "PUT", body });
export const deleteClusterMattermost = (cluster: string) =>
  request<AlertsView>(`${clusterBase(cluster)}/mattermost`, { method: "DELETE" });
export const testClusterMattermost = (cluster: string, body: MattermostTestInput = {}) =>
  request<MattermostTestResult>(`${clusterBase(cluster)}/mattermost/test`, { method: "POST", body });

/** "a, b c" as ["a","b","c"]. */
export const parseList = (s: string): string[] => [...new Set(s.split(/[\s,]+/).filter(Boolean))];

/** Built-in default rule for a given kind. */
export function defaultRule(k: Kind, forecastMetricsConfigured = false): Rule {
  const info = KIND_INFO[k];
  return {
    enabled: k === "disk-fill-forecast" ? forecastMetricsConfigured : info.defaultEnabled,
    ...(info.defaultThreshold !== undefined ? { threshold: info.defaultThreshold } : {}),
    include: [],
    exclude: [],
  };
}

export function ruleThresholdBounds(k: Kind) {
  const { unit, thresholdMax } = KIND_INFO[k];
  if (!unit) return undefined;
  const { min, max } = THRESHOLD_BOUNDS[unit];
  return { min, max: thresholdMax ?? max, unit };
}

export function ruleThresholdError(k: Kind, threshold: number | undefined): string {
  const bounds = ruleThresholdBounds(k);
  if (!bounds || threshold === undefined) return "";
  const { min, max, unit } = bounds;
  return Number.isInteger(threshold) && threshold >= min && threshold <= max
    ? ""
    : `${KIND_INFO[k].title} threshold must be a whole number from ${min} to ${max} ${unit}.`;
}
