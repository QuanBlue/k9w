// Calls of the Alertmanager side of a cluster (ADR 0029, docs/api.md): the receiver status and
// tokens (super-admin), the routing configuration and history (admin routes), and the
// Alertmanager API v2 under /alertmanager/{cluster}/api/v2.

import { ApiError, request } from "../../api";

// ---- receiver status and tokens ----

export type TokenKind = "ingest" | "read" | "silence";
export const TOKEN_KINDS: readonly TokenKind[] = ["ingest", "read", "silence"];

export interface AmToken {
  id: string;
  kind: TokenKind;
  name: string;
  prefix: string;
  createdBy: string;
  createdAt: string;
  lastUsed?: string;
}

export interface ReceiverStatus {
  enabled: boolean;
  listen?: string;
  port?: number;
  receivedPerMinute: number;
  droppedPerMinute: Record<string, number>;
  droppedTotal: Record<string, number>;
  active: number;
  resolved: number;
  maxActive: number;
  lastReceivedAt?: string;
  lastError?: string;
  lastErrorAt?: string;
  tokens: AmToken[];
}

export interface TokenList {
  cluster: string;
  tokens: AmToken[];
  max: number;
}

export interface TokenMade {
  cluster: string;
  token: AmToken;
  /** The secret is shown once: it is never read back. */
  secret: string;
}

const adminBase = (cluster: string) => `/api/admin/clusters/${encodeURIComponent(cluster)}/alerts`;

export const getReceiverStatus = (cluster: string, o: { background?: boolean } = {}) => request<ReceiverStatus>(`${adminBase(cluster)}/receiver`, o);
export const listAmTokens = (cluster: string, o: { background?: boolean } = {}) => request<TokenList>(`${adminBase(cluster)}/tokens`, o);
export const createAmToken = (cluster: string, kind: TokenKind, name: string) =>
  request<TokenMade>(`${adminBase(cluster)}/tokens`, { method: "POST", body: { kind, name } });
export const rotateAmToken = (cluster: string, id: string) => request<TokenMade>(`${adminBase(cluster)}/tokens`, { method: "POST", body: { rotate: id } });
export const revokeAmToken = (cluster: string, id: string) => request<TokenList>(`${adminBase(cluster)}/tokens/${encodeURIComponent(id)}`, { method: "DELETE" });

// ---- routing configuration (admin routes of P3) ----

export interface Binding {
  channels: string[];
  template?: { title?: string; text?: string };
}
export type Bindings = Record<string, Binding>;

export interface AmConfig {
  yaml: string;
  bindings: Bindings;
  source?: "default" | "stored" | "helm";
  /** Parts of the configuration that the deployment sets (Helm): named by YAML section, "bindings" or "yaml" for all of it. */
  locked?: string[];
}

export interface ConfigError {
  code?: number | string;
  message: string;
  line?: number;
}

export interface TestRoute {
  receiver: string;
  groupBy: string[];
  groupWait: string;
  groupInterval: string;
  repeatInterval: string;
  continue: boolean;
}

export interface RouteTest {
  routes: TestRoute[];
  silencedBy: string[];
  inhibitedBy: string[];
}

export interface HistoryRecord {
  at: string;
  fingerprint: string;
  alertname: string;
  labels?: Record<string, string>;
  event: "fired" | "resolved" | "silenced" | "inhibited" | "sent" | "failed";
  receiver?: string;
  channel?: string;
  detail?: string;
}

export interface HistoryPage {
  records: HistoryRecord[];
  more: boolean;
  nextBefore?: string;
}

export const getAmConfig = (cluster: string, o: { background?: boolean } = {}) => request<AmConfig>(`${adminBase(cluster)}/config`, o);
export const putAmConfig = (cluster: string, body: { yaml: string; bindings: Bindings }) => request<AmConfig>(`${adminBase(cluster)}/config`, { method: "PUT", body });
export const testAmConfig = (cluster: string, labels: Record<string, string>) =>
  request<RouteTest>(`${adminBase(cluster)}/config/test`, { method: "POST", body: { labels } });
export const getAmHistory = (cluster: string, o: { limit?: number; before?: string; background?: boolean } = {}) => {
  const qs = new URLSearchParams();
  if (o.limit) qs.set("limit", String(o.limit));
  if (o.before) qs.set("before", o.before);
  const q = qs.toString();
  return request<HistoryPage>(`${adminBase(cluster)}/history${q ? `?${q}` : ""}`, { background: o.background });
};

/** True when the server of this k9w has no such admin route (an older build). */
export function routeMissing(e: unknown): boolean {
  return e instanceof ApiError && (e.status === 404 || e.status === 405 || e.status === 501) && e.code !== "unknown_cluster";
}

/** The line a config error names (400 {code, message, line}), if any. */
export function configErrorOf(e: unknown): ConfigError {
  if (e instanceof ApiError) {
    const d = e.detail as { code?: number | string; message?: string; line?: number; error?: { line?: number } } | undefined;
    const line = d?.line ?? d?.error?.line;
    return { code: e.code, message: e.message, ...(typeof line === "number" && line > 0 ? { line } : {}) };
  }
  return { message: e instanceof Error ? e.message : String(e) };
}

// ---- Alertmanager API v2 ----

export type AlertState = "unprocessed" | "active" | "suppressed";

export interface V2Alert {
  fingerprint: string;
  labels: Record<string, string>;
  annotations?: Record<string, string>;
  startsAt: string;
  endsAt: string;
  updatedAt?: string;
  generatorURL?: string;
  receivers?: { name: string }[];
  status: { state: AlertState; silencedBy: string[]; inhibitedBy: string[]; mutedBy?: string[] };
}

export interface V2AlertGroup {
  labels: Record<string, string>;
  receiver: { name: string };
  alerts: V2Alert[];
}

export interface V2Matcher {
  name: string;
  value: string;
  isRegex: boolean;
  isEqual?: boolean;
}

export type SilenceState = "active" | "pending" | "expired";

export interface V2Silence {
  id: string;
  status: { state: SilenceState };
  updatedAt?: string;
  matchers: V2Matcher[];
  startsAt: string;
  endsAt: string;
  createdBy: string;
  comment: string;
}

export interface PostableSilence {
  id?: string;
  matchers: V2Matcher[];
  startsAt: string;
  endsAt: string;
  createdBy: string;
  comment: string;
}

/** Base of the API v2 of a cluster ("default" is the primary one). */
export const v2Base = (cluster: string) => `/alertmanager/${encodeURIComponent(cluster)}/api/v2`;

export const listV2Alerts = (cluster: string, o: { background?: boolean; signal?: AbortSignal } = {}) => request<V2Alert[]>(`${v2Base(cluster)}/alerts`, o);
export const listV2AlertGroups = (cluster: string, o: { background?: boolean; signal?: AbortSignal } = {}) => request<V2AlertGroup[]>(`${v2Base(cluster)}/alerts/groups`, o);
export const listV2Silences = (cluster: string, o: { background?: boolean; signal?: AbortSignal } = {}) => request<V2Silence[]>(`${v2Base(cluster)}/silences`, o);
export const postV2Silence = (cluster: string, body: PostableSilence) => request<{ silenceID: string }>(`${v2Base(cluster)}/silences`, { method: "POST", body });
export const expireV2Silence = (cluster: string, id: string) => request<void>(`${v2Base(cluster)}/silence/${encodeURIComponent(id)}`, { method: "DELETE" });
