// HTTP API client (docs/api.md section 6, A.1, B.1-B.3).
// The CSRF token lives in this module's memory only; it is never written to
// storage and never logged. Paths are root-relative; request() adds the base.

import { auditQueryString } from "./adminAudit";
import { withBase } from "./base";

export interface Features {
  readOnly: boolean;
  exec: boolean;
  secretReveal: boolean;
  portForward: boolean;
  /** The assistant (:ai) is on for this account. Absent on older servers: off. */
  ai?: boolean;
}

export interface Me {
  username: string;
  groups: string[];
  features: Features;
  csrfToken: string;
  mode?: "dev" | "local";
  cluster?: string;
  version?: string;
  k8sVersion?: string;
  stepUpValidUntil?: string;
  /** "" or "/a/k9w" (D.1). */
  basePath?: string;
}

export interface ApiResource {
  group: string;
  version: string;
  resource: string;
  kind: string;
  shortNames?: string[];
  namespaced: boolean;
  verbs?: string[];
  /** Has a scale subresource. */
  scalable?: boolean;
}

export class ApiError extends Error {
  constructor(
    readonly status: number,
    readonly code: string,
    message: string,
    /** Seconds from a Retry-After header (429). */
    readonly retryAfter?: number,
  ) {
    super(message);
  }
}

/** 401 codes that mean "no full session": the app returns to the auth screens. */
export const SESSION_CODES = new Set(["unauthenticated", "totp_required", "enroll_required"]);

let csrfToken = "";
/** Account the token belongs to; a request is repeated only for the same one. */
let username = "";
/** Set while a step-up replaces the session; other requests wait for it. */
let rotating: Promise<unknown> | undefined;
let onSessionRotated: (() => void) | undefined;
let onSessionLost: ((code: string) => void) | undefined;
let lastRequest = 0;

/** Epoch ms of the last answered request that the server counts as session activity. */
export const lastRequestAt = () => lastRequest;

export function setCsrfToken(t: string) {
  csrfToken = t;
  if (!t) username = "";
}

/** Installed by the app: runs after a step-up gave the browser a new session cookie. */
export function setSessionRotatedHandler(fn: (() => void) | undefined) {
  onSessionRotated = fn;
}

/** Installed by the app: any 401 with a session code outside the auth calls lands here. */
export function setSessionLostHandler(fn: ((code: string) => void) | undefined) {
  onSessionLost = fn;
}

interface ReqOpts {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: unknown;
  /** Auth calls handle their own 401s. */
  auth?: boolean;
  /** Sent by the page on its own, not by the user: it must not slide the idle timeout. */
  background?: boolean;
  /** Extra request headers (X-K9w-AI-Proposal). */
  headers?: Record<string, string>;
}

export function parseRetryAfter(v: string | null, now = Date.now()): number | undefined {
  if (!v) return undefined;
  if (/^\d+$/.test(v.trim())) return Number(v.trim());
  const t = Date.parse(v);
  return Number.isNaN(t) ? undefined : Math.max(0, Math.ceil((t - now) / 1000));
}

const STEPUP_PATH = "/api/auth/stepup";

/** Fetches the CSRF token of the current cookie; false unless it is still the same account. */
async function refreshSession(background?: boolean): Promise<boolean> {
  if (!username) return false;
  try {
    const me = await send<Me>("/api/me", { background });
    if (me.username !== username) return false;
    setCsrfToken(me.csrfToken ?? "");
    return true;
  } catch {
    return false;
  }
}

// A step-up, here or in another tab, replaces the session. A request that
// crossed it is refused before it does anything (401, or 403 for the old CSRF
// token), so it is repeated once with the new session.
export async function request<T>(path: string, o: ReqOpts = {}): Promise<T> {
  const own = path === STEPUP_PATH;
  if (rotating && !own) await rotating;
  try {
    try {
      return await send<T>(path, o);
    } catch (e) {
      if (!(e instanceof ApiError) || !((e.status === 401 && e.code === "unauthenticated") || e.code === "csrf_failed")) throw e;
      if (path === "/api/me") {
        // Refreshing the session is this same call: repeat it only if it crossed a step-up
        // in progress here; otherwise the session is gone and one answer says so.
        if (!rotating) throw e;
        await rotating;
        return await send<T>(path, o);
      }
      if (rotating && !own) await rotating;
      if (!(await refreshSession(o.background))) throw e;
      return await send<T>(path, o);
    }
  } catch (e) {
    if (e instanceof ApiError && e.status === 401 && !o.auth && SESSION_CODES.has(e.code)) onSessionLost?.(e.code);
    throw e;
  }
}

async function send<T>(path: string, o: ReqOpts = {}): Promise<T> {
  const method = o.method ?? "GET";
  const headers: Record<string, string> = { Accept: "application/json", ...o.headers };
  if (o.background) headers["X-K9w-Background"] = "1";
  if (method !== "GET") {
    headers["Content-Type"] = "application/json";
    if (csrfToken) headers["X-CSRF-Token"] = csrfToken;
  }
  let res: Response;
  try {
    res = await fetch(withBase(path), {
      method,
      headers,
      credentials: "same-origin",
      cache: "no-store",
      body: o.body === undefined ? undefined : JSON.stringify(o.body),
    });
  } catch {
    throw new ApiError(0, "network", "server unreachable");
  }
  if (!o.background) lastRequest = Date.now();
  if (!res.ok) {
    let code = String(res.status);
    let message = res.statusText;
    try {
      const body = (await res.json()) as { error?: { code?: string; message?: string }; message?: string };
      code = body.error?.code ?? code;
      message = body.error?.message ?? body.message ?? message;
    } catch {
      // non-JSON error body; keep the status text
    }
    throw new ApiError(res.status, code, message || `HTTP ${res.status}`, parseRetryAfter(res.headers.get("Retry-After")));
  }
  if (res.status === 204) return {} as T;
  const text = await res.text();
  return (text ? JSON.parse(text) : {}) as T;
}

export async function getMe(o: { background?: boolean } = {}): Promise<Me> {
  const me = await request<Me>("/api/me", { ...o, auth: true });
  setCsrfToken(me.csrfToken ?? "");
  username = me.username;
  return me;
}

export async function getNamespaces(): Promise<string[]> {
  const body = await request<{ namespaces: string[] }>("/api/namespaces");
  return [...body.namespaces].sort();
}

export async function getResources(): Promise<ApiResource[]> {
  const body = await request<{ resources: ApiResource[] }>("/api/resources");
  return body.resources ?? [];
}

/** `{group}/{version}/{resource}/{ns}/{name}` with "_" placeholders (B.3). */
export function objectPath(r: { group: string; version: string; resource: string }, ns: string, name: string): string {
  const seg = (s: string) => encodeURIComponent(s);
  return `${seg(r.group || "_")}/${seg(r.version)}/${seg(r.resource)}/${seg(ns || "_")}/${seg(name)}`;
}

export const getObjectYaml = (path: string) => request<{ yaml: string; masked?: boolean }>(`/api/object/${path}?format=yaml`);
export const getObjectJson = <T = unknown>(path: string, o: { background?: boolean } = {}) =>
  request<{ object: T; masked?: boolean }>(`/api/object/${path}`, o);
export const getDescribe = (path: string) => request<{ text: string }>(`/api/describe/${path}`);

// ---- writes (D.2) ----

/** Secret with real values (needs secretReveal and a step-up). Kept by the caller's view only. */
export const revealSecret = (path: string) => request<{ yaml: string }>(`/api/object/${path}?format=yaml&reveal=true`);
export const revealSecretJson = <T = unknown>(path: string) => request<{ object: T }>(`/api/object/${path}?reveal=true`);
export const applyYaml = (path: string, yaml: string, force = false, headers?: Record<string, string>) =>
  request<{ yaml: string; masked?: boolean }>(`/api/object/${path}?format=yaml${force ? "&force=true" : ""}`, { method: "PUT", body: { yaml }, headers });
export const deleteObject = (path: string, kill = false, headers?: Record<string, string>) =>
  request<object>(`/api/object/${path}`, { method: "DELETE", body: kill ? { gracePeriodSeconds: 0, force: true } : {}, headers });
export const scaleObject = (path: string, replicas: number, headers?: Record<string, string>) =>
  request<{ replicas: number }>(`/api/scale/${path}`, { method: "POST", body: { replicas }, headers });
export const restartObject = (path: string, headers?: Record<string, string>) =>
  request<{ restartedAt: string }>(`/api/restart/${path}`, { method: "POST", body: {}, headers });

// ---- Helm (appendix E) ----

export interface HelmRevision {
  revision: number;
  /** RFC 3339, or "" when unknown. */
  updated: string;
  status: string;
  chart: string;
  appVersion: string;
  description: string;
}

const helmBase = (ns: string, name: string) => `/api/helm/${encodeURIComponent(ns)}/${encodeURIComponent(name)}`;
const revQuery = (rev?: number) => (rev ? `revision=${rev}` : "");

export const getHelmHistory = (ns: string, name: string) => request<{ revisions: HelmRevision[] }>(`${helmBase(ns, name)}/history`);
export const getHelmManifest = (ns: string, name: string, rev?: number) =>
  request<{ yaml: string; masked: boolean; revision: number }>(`${helmBase(ns, name)}/manifest?${revQuery(rev)}`);
export const getHelmNotes = (ns: string, name: string, rev?: number) =>
  request<{ text: string; revision: number }>(`${helmBase(ns, name)}/notes?${revQuery(rev)}`);
/** Values in clear: needs secretReveal and a step-up. Kept by the caller's view only. */
export const getHelmValues = (ns: string, name: string, o: { rev?: number; all?: boolean } = {}) =>
  request<{ yaml: string; revision: number; all: boolean }>(`${helmBase(ns, name)}/values?${[revQuery(o.rev), o.all ? "all=true" : ""].filter(Boolean).join("&")}`);
export const rollbackHelm = (ns: string, name: string, revision: number, headers?: Record<string, string>) =>
  request<{ revision: number }>(`${helmBase(ns, name)}/rollback`, { method: "POST", body: { revision }, headers });
export const uninstallHelm = (ns: string, name: string) => request<object>(helmBase(ns, name), { method: "DELETE", body: {} });

// ---- auth (B.2) ----

export type LoginNext = "totp" | "enroll_totp" | "done";

export const login = (username: string, password: string) =>
  request<{ next: LoginNext }>("/api/auth/login", { method: "POST", body: { username, password }, auth: true });
export const verifyTotp = (code: string) => request<object>("/api/auth/totp", { method: "POST", body: { code }, auth: true });
export const verifyRecovery = (recoveryCode: string) =>
  request<object>("/api/auth/totp", { method: "POST", body: { recoveryCode }, auth: true });
export const enrollStart = () =>
  request<{ secret: string; otpauthUrl: string; passwordRequired?: boolean }>("/api/auth/totp/enroll", { method: "POST", body: {}, auth: true });
/** password is sent only when the start answer asked for it (enrolling from a full session). */
export const enrollConfirm = (code: string, password?: string) =>
  request<{ recoveryCodes: string[] }>("/api/auth/totp/enroll", { method: "POST", body: { code, password }, auth: true });

/** Verifies a TOTP code, then takes over the new session: CSRF token first, then the socket. */
export async function stepUp(code: string): Promise<void> {
  const done = (async () => {
    await request<object>(STEPUP_PATH, { method: "POST", body: { code }, auth: true });
    // If this fails, the next write is answered csrf_failed and fetches it again.
    await refreshSession();
    onSessionRotated?.();
  })();
  rotating = done.catch(() => {});
  try {
    await done;
  } finally {
    rotating = undefined;
  }
}
export const logout = () => request<object>("/api/auth/logout", { method: "POST", body: {}, auth: true });
export const logoutAll = () => request<object>("/api/auth/logout-all", { method: "POST", body: {}, auth: true });

/** Human text for an error, with the wait for rate limits. */
export function errorText(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "rate_limited") return `too many attempts, try again in ${e.retryAfter ?? "a few"} s`;
    if (e.code === "invalid_credentials") return "invalid username or password";
    return e.status ? `${e.status} ${e.message}` : e.message;
  }
  return e instanceof Error ? e.message : String(e);
}

// ---- account administration (members of k9w:admin, local mode) ----

/** An account as the admin API shows it: never a hash or a secret. */
export interface AdminUser {
  username: string;
  groups: string[];
  /** TOTP enrolled. */
  totp: boolean;
  recoveryCodes: number;
  disabled: boolean;
  /** The caller's own account, which the API does not change. */
  self?: boolean;
}

export const ADMIN_GROUP = "k9w:admin";
export const isAdmin = (me: Me) => me.mode === "local" && me.groups.includes(ADMIN_GROUP);

const userPath = (name: string) => `/api/admin/users/${encodeURIComponent(name)}`;

export const listUsers = (o: { background?: boolean } = {}) =>
  request<{ users: AdminUser[]; groups: string[]; adminGroup: string }>("/api/admin/users", o);
/** The answer carries the only copy of the new user's password. */
export const createUser = (username: string, groups: string[]) =>
  request<{ user: AdminUser; password: string }>("/api/admin/users", { method: "POST", body: { username, groups } });
export const patchUser = (name: string, change: { groups?: string[]; disabled?: boolean }) =>
  request<{ user: AdminUser }>(userPath(name), { method: "PATCH", body: change });
export const deleteUser = (name: string) => request<object>(userPath(name), { method: "DELETE" });
/** reset-password answers with the only copy of the new password. */
export const userOp = (name: string, op: "reset-password" | "reset-2fa" | "revoke-sessions") =>
  request<{ user: AdminUser; password?: string }>(`${userPath(name)}/${op}`, { method: "POST", body: {} });

// ---- group management (admin console, Users section) ----

export interface GroupBinding {
  kind: "ClusterRoleBinding" | "RoleBinding";
  name: string;
  /** The ClusterRole (or Role) the binding grants: view, edit, admin, cluster-admin, or a custom one. */
  role: string;
  /** Empty for a ClusterRoleBinding. */
  namespace: string;
  /** Made by k9w (carries the managed-by=k9w label). */
  managed: boolean;
}

export interface AdminGroup {
  name: string;
  builtin: boolean;
  members: string[];
  bindings: GroupBinding[];
  /** Why the bindings could not be read; they are [] then. */
  rbacError?: string;
}

const groupPath = (name: string) => `/api/admin/groups/${encodeURIComponent(name)}`;

export const listGroups = (o: { background?: boolean } = {}) => request<{ groups: AdminGroup[] }>("/api/admin/groups", o);
/** No namespaces = the whole cluster (a ClusterRoleBinding). */
export const createGroup = (name: string, role: string, namespaces: string[]) =>
  request<AdminGroup>("/api/admin/groups", { method: "POST", body: { name, role, namespaces } });
export const deleteGroup = (name: string) => request<object>(groupPath(name), { method: "DELETE" });
export const groupMembers = (name: string, change: { add?: string[]; remove?: string[] }) =>
  request<{ group: AdminGroup }>(`${groupPath(name)}/members`, { method: "POST", body: change });

// ---- audit log (admin console) ----

export interface AuditEvent {
  /** RFC 3339 with nanoseconds. */
  time: string;
  user: string;
  sourceIP?: string;
  action: string;
  resource: string;
  namespace?: string;
  name?: string;
  outcome: string;
}

export interface AuditQuery {
  limit?: number;
  /** Events strictly older than this time. */
  before?: string;
  user?: string;
  action?: string;
  outcome?: string;
  /** Case-insensitive substring over user, action, resource, namespace, name and source IP. */
  q?: string;
}

export const listAudit = (q: AuditQuery, o: { background?: boolean } = {}) =>
  request<{ events: AuditEvent[]; more: boolean }>(`/api/admin/audit?${auditQueryString(q)}`, o);
export const auditActions = () => request<{ actions: string[]; outcomes: string[] }>("/api/admin/audit/actions");

// ---- server settings (admin console) ----

export type SettingGroup = "features" | "sessions" | "access" | "network";
export type SettingSource = "default" | "env" | "flag" | "web";
export type SettingKind = "bool" | "duration" | "string" | "list";

export interface SettingInfo {
  key: string;
  group: SettingGroup;
  /** The effective value; lists are comma-joined. */
  value: string;
  default: string;
  source: SettingSource;
  /** A change needs a confirmation within the deadline, or it rolls back. */
  confirm: boolean;
  kind: SettingKind;
  help: string;
}

export interface PendingSettings {
  deadline: string;
  keys: string[];
  secondsLeft: number;
}

export interface SettingsState {
  settings: SettingInfo[];
  pending: PendingSettings | null;
  file: string;
  restartedAt: string;
}

export const getSettings = (o: { background?: boolean } = {}) => request<SettingsState>("/api/admin/settings", o);
/** A value of null removes the web override. The answer is 202: the server restarts. */
export const putSettings = (values: Record<string, string | null>) =>
  request<{ restarting: boolean; confirmBy: string | null; url: string }>("/api/admin/settings", { method: "PUT", body: { values } });
export const confirmSettings = () => request<object>("/api/admin/settings/confirm", { method: "POST", body: {} });

/** Changes the caller's password; every session of the account ends, this one too. */
export const changePassword = (current: string, next: string) =>
  request<object>("/api/auth/password", { method: "POST", body: { current, new: next }, auth: true });
