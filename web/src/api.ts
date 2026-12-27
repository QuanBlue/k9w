// HTTP API client (docs/api.md section 6, A.1, B.1-B.3).
// The CSRF token lives in this module's memory only; it is never written to
// storage and never logged. Paths are root-relative; request() adds the base.

import { auditQueryString } from "./adminAudit";
import { noteMeAi } from "./ai/visibility";
import { withBase } from "./base";
import type { XTree } from "./xray";
import { noteServerVersion } from "./version";
import { currentCluster, DEFAULT_CLUSTER, isClusterScoped } from "./cluster";
import { formatLocaleDateTime, noteServerTimezone } from "./timezone";
import { createSignal } from "solid-js";

/** The features of the newest /api/me answer, per cluster id: a settings change restarts the
 * server with other features (read-only off, …), and the app must follow without a reload. */
const [latestFeatures, setLatestFeatures] = createSignal<Record<string, Features>>({});
/** The newest features the server gave for cluster `id`, if any. */
export const featuresFor = (id: string): Features | undefined => latestFeatures()[id];

/** The features that count for an account: the newest /api/me answer for its cluster, else the one it was opened with.
 * The command bar, the help and the guide all read them here, so they never disagree. */
export const featuresOf = (me: Me): Features => featuresFor(me.clusterId ?? DEFAULT_CLUSTER) ?? me.features;

export type DebugProfile = "general" | "baseline" | "restricted" | "netadmin" | "sysadmin";

export interface DebugImage {
  image: string;
  description: string;
}

export interface DebugFeatures {
  enabled: boolean;
  node: boolean;
  /** Configured node debug namespace for this cluster when node debug is enabled. */
  nodeNamespace?: string;
  images: DebugImage[];
  profiles: DebugProfile[];
}

export interface Features {
  readOnly: boolean;
  exec: boolean;
  secretReveal: boolean;
  portForward: boolean;
  /** Right-sizing suggestions (:rightsizing). */
  rightsizing?: boolean;
  /** Service traffic map (:traffic / :tm). */
  trafficmap?: boolean;
  /** Security check (:security), per cluster. */
  security?: boolean;
  /** The assistant (:ai) is on for this account. Absent on older servers: off. */
  ai?: boolean;
  /** Object changes are recorded (the Change history view). Absent: off. */
  history?: boolean;
  /** Debug containers (ephemeral, copy pod, node; ADR 0027). Absent on older servers: all off. */
  debug?: DebugFeatures;
}

export interface Me {
  username: string;
  groups: string[];
  features: Features;
  csrfToken: string;
  mode?: "dev" | "local";
  /** Running in a cluster: settings and the group allowlist come from the Helm chart, the audit log is the pod's memory. */
  inCluster?: boolean;
  /** What this account looks at is recorded: single objects, or every list too. Absent: no. */
  auditReads?: "objects" | "all";
  /** Display name of the selected cluster. */
  cluster?: string;
  /** Id of the selected cluster ("default" for the primary one). */
  clusterId?: string;
  version?: string;
  k8sVersion?: string;
  stepUpValidUntil?: string;
  /** Protected namespaces of this cluster, told to administrators only (the bulk confirm asks more for them). */
  protectedNamespaces?: string[];
  /** In-cluster Helm rbac.accessNamespaces for the primary cluster, told only to admins who can administer it. Absent when unknown (remote cluster, local/dev, non-admin). */
  accessNamespaces?: string[];
  /** "" or "/a/k9w" (D.1). */
  basePath?: string;
  /** The assistant: on in this server, and a provider with a model is set up. Absent on older servers. */
  ai?: { enabled: boolean; configured: boolean };
  /** RFC 3339: the login ends then whatever you do (absolute timeout). Absent in dev mode. */
  expiresAt?: string;
  /** RFC 3339: the login ends then if nothing else happens (idle timeout), never after expiresAt. */
  idleExpiresAt?: string;
  /** What this account may do on the selected cluster (the cluster's access table). Absent in dev mode. */
  access?: MeAccess;
  /** The access table gives this account nothing on the selected cluster: no other field of the cluster is set. */
  noAccess?: boolean;
  /** A member of k9w:super-admin: the whole admin console. Absent on older servers (read the groups then). */
  superAdmin?: boolean;
  /** The clusters this account is the k9w cluster admin of (the access-table role "cluster-admin"). */
  adminClusters?: string[];
  /** The highest access-table role on any cluster ("" for none or in dev mode); custom counts as editor.
   * Absent on older servers. Only the user guide reads it. */
  topRole?: "" | AccessRole | "cluster-admin";
  /** Server-configured IANA timezone for timestamps ("": browser local). */
  timezone?: string;
  /** Terminal tabs: how many may run at once, and the largest file a terminal transfers. Absent on older servers (8, 20 MiB). */
  terminal?: { maxSessions?: number; fileMaxBytes?: number };
}

/** The highest role of the account, whether a role covers every namespace, and the namespaces of its namespace-scoped roles. */
export interface MeAccess {
  role: AccessRole | "custom" | "cluster-admin";
  all: boolean;
  namespaces: string[];
  nsRoles?: Record<string, AccessRole>;
}

export type AccessRole = "viewer" | "editor" | "admin";

/** One row of the access table of a cluster. */
export interface AccessEntry {
  subject: "user" | "group";
  name: string;
  /** "cluster-admin": the k9w cluster admin of this cluster (not the Kubernetes ClusterRole of that name). */
  role: AccessRole | "custom" | "cluster-admin";
  /** Empty: all namespaces, unless none is set. */
  namespaces: string[];
  /** No namespace yet (assess-1 D3): the entry gives nothing until an administrator assigns namespaces. */
  none?: boolean;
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
    /** The parsed error body, for answers that carry more than the error (a failed cluster test). */
    readonly detail?: unknown,
  ) {
    super(message);
  }
}

export interface ImpersonationForbidden {
  group: string;
  namespace: string;
  role: string;
}

/** Structured details from a 403 impersonation_not_allowed error envelope. */
export function impersonationForbiddenOf(e: ApiError): ImpersonationForbidden | undefined {
  if (e.code !== "impersonation_not_allowed") return undefined;
  const err = (e.detail as { error?: Record<string, unknown> } | undefined)?.error;
  if (!err) return undefined;
  const group = typeof err.group === "string" ? err.group : "";
  const namespace = typeof err.namespace === "string" ? err.namespace : "";
  const role = typeof err.role === "string" ? err.role : "";
  if (!group || !namespace || !role) return undefined;
  return { group, namespace, role };
}

/**
 * The message the server itself wrote in its error body, or "" when it wrote none: ApiError's own
 * message then holds the status text or "HTTP <status>", which a caller with a better text should not show.
 */
export function serverMessage(e: ApiError): string {
  const m = (e.detail as { error?: { message?: unknown } } | undefined)?.error?.message;
  return typeof m === "string" ? m : "";
}

/**
 * Text of an error answer that carries no message of its own. k9w answers its errors with a JSON
 * {"error": …} body, so a 502, 503 or 504 without one comes from a proxy in front of k9w (an ingress
 * or kubectl port-forward) that could not reach the k9w server; anything else keeps the status text.
 */
export function httpErrorText(status: number, statusText = "", fromK9w = false): string {
  if (!fromK9w && (status === 502 || status === 503 || status === 504)) return `k9w server not reachable through the proxy (HTTP ${status})`;
  return statusText || `HTTP ${status}`;
}

/** 401 codes that mean "no full session": the app returns to the auth screens. */
export const SESSION_CODES = new Set(["unauthenticated", "totp_required", "enroll_required", "password_change_required"]);

let csrfToken = "";
/** Account the token belongs to; a request is repeated only for the same one. */
let username = "";
/** Set while a step-up replaces the session; other requests wait for it. */
let rotating: Promise<unknown> | undefined;
let onSessionRotated: (() => void) | undefined;
let onSessionLost: ((code: string) => void) | undefined;
let onClusterGone: ((id: string) => void) | undefined;
let lastRequest = 0;

/** Epoch ms of the last answered request that the server counts as session activity. */
export const lastRequestAt = () => lastRequest;

/** The CSRF token for a write sent outside request() (a terminal upload, which needs XMLHttpRequest for its progress). */
export const csrfTokenNow = (): string => csrfToken;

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

let lossHeld = 0;
let heldCode: string | undefined;
export type StatePause = "restore_in_progress" | "state_unreadable";
let onStatePause: ((reason: StatePause) => void) | undefined;

/** While a restore made from this page shows its result, the end of the session (a restore signs
 * everyone out) must not replace the page: the result and the safety backup are on it. The loss is
 * kept and reported when the returned function is called. */
export function holdSessionLoss(): () => void {
  lossHeld++;
  let done = false;
  return () => {
    if (done) return;
    done = true;
    lossHeld--;
    if (lossHeld === 0 && heldCode) {
      const c = heldCode;
      heldCode = undefined;
      onSessionLost?.(c);
    }
  };
}

export const sessionLossHeld = () => lossHeld > 0;

/** Reports a lost session, or keeps it while holdSessionLoss holds. */
export function reportSessionLost(code: string) {
  if (lossHeld > 0) heldCode = code;
  else onSessionLost?.(code);
}

/** A state-related 503, suppressed while this page's own restore holds the session. */
export function setStatePauseHandler(fn: ((reason: StatePause) => void) | undefined) {
  onStatePause = fn;
}

/** Installed by the app: a cluster-scoped call was answered 404 unknown_cluster (removed, or hidden from this user). */
export function setClusterGoneHandler(fn: ((id: string) => void) | undefined) {
  onClusterGone = fn;
}

/** A WebSocket err frame said the cluster of the open view is gone (unknown_cluster): the same banner as a 404 does. */
export function reportClusterGone(id: string = currentCluster()) {
  onClusterGone?.(id);
}

interface ReqOpts {
  method?: "GET" | "POST" | "PUT" | "PATCH" | "DELETE";
  body?: unknown;
  /** Auth calls handle their own 401s. */
  auth?: boolean;
  /** Sent by the page on its own, not by the user: it must not slide the idle timeout. */
  background?: boolean;
  /** Asks another cluster than the URL's (the check that the primary one still answers). */
  cluster?: string;
  /** Extra request headers (X-K9w-AI-Proposal). */
  headers?: Record<string, string>;
  /** Ends the request (a drain that is stopped, or a view that unmounted / navigated). */
  signal?: AbortSignal;
  /** Client-side timeout in ms (GET reads default to DEFAULT_READ_TIMEOUT_MS; 0 disables). */
  timeoutMs?: number;
  /** Answers the Response of a successful call, unread (a stream). */
  raw?: boolean;
  /** A multipart body (an upload) instead of JSON; the browser sets its Content-Type. */
  form?: FormData;
  /** Lets the request finish after the page is gone (a last save of the preferences). */
  keepalive?: boolean;
}

/** Client-side timeout for read requests so a hung API server cannot hold browser connections open forever. */
export const DEFAULT_READ_TIMEOUT_MS = 25_000;

/** Kubernetes & cluster read endpoints coalesced when identical concurrent GETs are in flight. */
const DEDUPE_PREFIXES = [
  "/api/resources",
  "/api/namespaces",
  "/api/clusters",
  "/api/diag",
  "/api/overview",
  "/api/object/",
  "/api/describe/",
  "/api/xray/",
  "/api/helm/",
  "/api/rollout/",
  "/api/history/",
  "/api/cani",
  "/api/rightsizing/",
  "/api/traffic",
  "/api/security",
  "/api/pulses/",
  "/api/portforward",
];

function isDedupableRead(path: string): boolean {
  return DEDUPE_PREFIXES.some((p) => path === p || path.startsWith(p.endsWith("/") ? p : `${p}?`));
}

interface InflightEntry {
  ctrl: AbortController;
  promise: Promise<unknown>;
  waiters: number;
}
const inflightGets = new Map<string, InflightEntry>();

function abortedError(): ApiError {
  return new ApiError(0, "aborted", "request cancelled");
}

function awaitShared<T>(key: string, entry: InflightEntry, signal?: AbortSignal): Promise<T> {
  if (signal?.aborted) {
    entry.waiters--;
    if (entry.waiters <= 0) {
      if (inflightGets.get(key) === entry) inflightGets.delete(key);
      entry.ctrl.abort();
    }
    return Promise.reject(abortedError());
  }
  return new Promise<T>((resolve, reject) => {
    let settled = false;
    const onAbort = () => {
      if (settled) return;
      settled = true;
      entry.waiters--;
      if (entry.waiters <= 0) {
        if (inflightGets.get(key) === entry) inflightGets.delete(key);
        entry.ctrl.abort();
      }
      reject(abortedError());
    };
    signal?.addEventListener("abort", onAbort, { once: true });
    entry.promise.then(
      (val) => {
        if (settled) return;
        settled = true;
        signal?.removeEventListener("abort", onAbort);
        entry.waiters--;
        resolve(val as T);
      },
      (err) => {
        if (settled) return;
        settled = true;
        signal?.removeEventListener("abort", onAbort);
        entry.waiters--;
        reject(err);
      },
    );
  });
}

export function parseRetryAfter(v: string | null, now = Date.now()): number | undefined {
  if (!v) return undefined;
  if (/^\d+$/.test(v.trim())) return Number(v.trim());
  const t = Date.parse(v);
  return Number.isNaN(t) ? undefined : Math.max(0, Math.ceil((t - now) / 1000));
}

const STEPUP_PATH = "/api/auth/stepup";
/** The auth calls that replace the session cookie (rotateSession). */
const ROTATING_PATHS: ReadonlySet<string> = new Set([
  STEPUP_PATH,
  "/api/auth/webauthn/stepup/finish",
  "/api/auth/webauthn/credentials/delete",
  "/api/auth/totp/change/finish",
  "/api/auth/totp/remove",
]);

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

// A step-up (or deleting a passkey), here or in another tab, replaces the session. A request that
// crossed it is refused before it does anything (401, or 403 for the old CSRF
// token), so it is repeated once with the new session.
export async function request<T>(path: string, o: ReqOpts = {}): Promise<T> {
  const method = o.method ?? "GET";
  // Coalesce identical concurrent Kubernetes/cluster GET reads so parallel polls/views never pile up connections.
  if (method === "GET" && !o.auth && !o.raw && !o.keepalive && !o.headers && o.timeoutMs === undefined && isDedupableRead(path)) {
    if (o.signal?.aborted) throw abortedError();
    const cluster = o.cluster ?? currentCluster();
    const key = `${cluster}\0${path}\0${o.background ? "1" : "0"}`;
    const existing = inflightGets.get(key);
    if (existing) {
      existing.waiters++;
      return awaitShared<T>(key, existing, o.signal);
    }
    const ctrl = new AbortController();
    const entry: InflightEntry = { ctrl, promise: null!, waiters: 1 };
    const clear = () => {
      if (inflightGets.get(key) === entry) inflightGets.delete(key);
    };
    entry.promise = requestInner<T>(path, { ...o, signal: ctrl.signal }).then(
      (val) => {
        clear();
        return val;
      },
      (err) => {
        clear();
        throw err;
      },
    );
    // Suppress unhandled rejection when all waiters abort before the underlying promise rejects.
    entry.promise.catch(() => {});
    inflightGets.set(key, entry);
    return awaitShared<T>(key, entry, o.signal);
  }
  return requestInner<T>(path, o);
}

async function requestInner<T>(path: string, o: ReqOpts = {}): Promise<T> {
  const own = ROTATING_PATHS.has(path);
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
    if (e instanceof ApiError && e.status === 401 && !o.auth && SESSION_CODES.has(e.code)) reportSessionLost(e.code);
    if (e instanceof ApiError && e.status === 503 && (e.code === "restore_in_progress" || e.code === "state_unreadable") && lossHeld === 0) onStatePause?.(e.code);
    if (e instanceof ApiError && ((e.status === 404 && e.code === "unknown_cluster") || (e.status === 403 && e.code === "cluster_forbidden")) && isClusterScoped(path)) onClusterGone?.(currentCluster());
    throw e;
  }
}

async function send<T>(path: string, o: ReqOpts = {}): Promise<T> {
  if (o.signal?.aborted) throw abortedError();
  const method = o.method ?? "GET";
  const headers: Record<string, string> = { Accept: "application/json", ...o.headers };
  if (o.background) headers["X-K9w-Background"] = "1";
  // Every cluster-scoped call names the cluster of the URL; none means the primary one.
  const cluster = o.cluster ?? currentCluster();
  if (cluster !== DEFAULT_CLUSTER && isClusterScoped(path)) headers["X-K9w-Cluster"] = cluster;
  if (method !== "GET") {
    if (!o.form) headers["Content-Type"] = "application/json";
    if (csrfToken) headers["X-CSRF-Token"] = csrfToken;
  }
  const timeoutMs = o.timeoutMs !== undefined ? o.timeoutMs : method === "GET" && !o.raw ? DEFAULT_READ_TIMEOUT_MS : 0;
  let ctrl: AbortController | undefined;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let timedOut = false;
  const onParentAbort = () => ctrl?.abort();
  if (timeoutMs > 0) {
    ctrl = new AbortController();
    o.signal?.addEventListener("abort", onParentAbort, { once: true });
    timer = setTimeout(() => {
      timedOut = true;
      ctrl?.abort();
    }, timeoutMs);
  }
  const fetchSignal = ctrl ? ctrl.signal : o.signal;
  try {
    let res: Response;
    try {
      res = await fetch(withBase(path), {
        method,
        headers,
        credentials: "same-origin",
        cache: "no-store",
        body: o.form ?? (o.body === undefined ? undefined : JSON.stringify(o.body)),
        signal: fetchSignal,
        keepalive: o.keepalive,
      });
    } catch {
      if (timedOut) throw new ApiError(0, "timeout", "The API server did not answer in time.");
      if (o.signal?.aborted) throw abortedError();
      throw new ApiError(0, "network", "server unreachable");
    }
    if (!o.background) lastRequest = Date.now();
    if (!res.ok) {
      let code = String(res.status);
      let message = "";
      let detail: unknown;
      let fromK9w = false;
      try {
        const body = (await res.json()) as { error?: { code?: string; message?: string }; message?: string };
        detail = body;
        fromK9w = typeof body?.error === "object" && body.error !== null;
        code = body.error?.code ?? code;
        message = body.error?.message ?? body.message ?? "";
      } catch {
        // non-JSON error body; keep the status text
      }
      throw new ApiError(res.status, code, message || httpErrorText(res.status, res.statusText, fromK9w), parseRetryAfter(res.headers.get("Retry-After")), detail);
    }
    if (o.raw) return res as T;
    if (res.status === 204) return {} as T;
    let text: string;
    try {
      text = await res.text();
    } catch {
      if (timedOut) throw new ApiError(0, "timeout", "The API server did not answer in time.");
      if (o.signal?.aborted) throw abortedError();
      throw new ApiError(0, "network", "server unreachable");
    }
    return (text ? JSON.parse(text) : {}) as T;
  } finally {
    if (timer !== undefined) clearTimeout(timer);
    if (ctrl) o.signal?.removeEventListener("abort", onParentAbort);
  }
}

export async function getMe(o: { background?: boolean; cluster?: string; signal?: AbortSignal; timeoutMs?: number } = {}): Promise<Me> {
  const me = await request<Me>("/api/me", { ...o, auth: true });
  setCsrfToken(me.csrfToken ?? "");
  username = me.username;
  noteServerVersion(me.version);
  noteServerTimezone(me.timezone);
  noteMeAi(me);
  if (me.features) setLatestFeatures((m) => ({ ...m, [me.clusterId ?? DEFAULT_CLUSTER]: me.features }));
  return me;
}

/** Whether there is a session, answered 200 either way; `code` says why not (docs/api.md B.2). */
export const getSession = (o: { signal?: AbortSignal; timeoutMs?: number } = {}) =>
  request<{ authenticated: boolean; code?: string }>("/api/session", { ...o, auth: true });

export async function getNamespaces(o?: { cluster?: string; background?: boolean; signal?: AbortSignal }): Promise<string[]> {
  const path = o?.cluster ? `/api/namespaces?cluster=${encodeURIComponent(o.cluster)}` : "/api/namespaces";
  const opts: ReqOpts = {};
  if (o?.background) opts.background = true;
  if (o?.signal) opts.signal = o.signal;
  const body = await request<{ namespaces: string[] }>(path, opts);
  return [...body.namespaces].sort();
}

export async function getResources(o: { signal?: AbortSignal } = {}): Promise<ApiResource[]> {
  const body = await request<{ resources: ApiResource[] }>("/api/resources", o);
  return body.resources ?? [];
}

/** Server-recorded health counts and cluster usage history for :pulses. */
export interface PulsesHistory {
  range: "20m" | "1h" | "6h" | "24h";
  stepSec: number;
  slots: number;
  counts: Record<string, ([number, number] | null)[]>;
  usage?: {
    cpu?: (number | null)[];
    memory?: (number | null)[];
  };
}

/** Reads the server's stored Pulses history for `ns` ("_all" or "" for all namespaces) and `range`. */
export const getPulsesHistory = (ns: string, range: PulsesHistory["range"], o: { background?: boolean; signal?: AbortSignal } = {}) => {
  const q = new URLSearchParams();
  if (ns) q.set("ns", ns);
  q.set("range", range);
  return request<PulsesHistory>(`/api/pulses/history?${q.toString()}`, o);
};

/** `{group}/{version}/{resource}/{ns}/{name}` with "_" placeholders (B.3). */
export function objectPath(r: { group: string; version: string; resource: string }, ns: string, name: string): string {
  const seg = (s: string) => encodeURIComponent(s);
  return `${seg(r.group || "_")}/${seg(r.version)}/${seg(r.resource)}/${seg(ns || "_")}/${seg(name)}`;
}

export const getObjectYaml = (path: string, o: { signal?: AbortSignal } = {}) =>
  request<{ yaml: string; masked?: boolean }>(`/api/object/${path}?format=yaml`, o);
export const getObjectJson = <T = unknown>(path: string, o: { background?: boolean; signal?: AbortSignal; cluster?: string } = {}) =>
  request<{ object: T; masked?: boolean }>(`/api/object/${path}`, o);
export const getDescribe = (path: string, o: { signal?: AbortSignal } = {}) => request<{ text: string }>(`/api/describe/${path}`, o);

/** The xray of one object, or without a name of every object of r in ns ("_all": in all). */
export const getXRay = (
  r: { group: string; version: string; resource: string },
  ns: string,
  name: string | undefined,
  o: { background?: boolean; signal?: AbortSignal } = {},
) => request<XTree>(`/api/xray/${[r.group || "_", r.version, r.resource, ns, ...(name ? [name] : [])].map(encodeURIComponent).join("/")}`, o);

// ---- writes (D.2) ----

/** A POST action of D.3 (cordon, drain, undo, image, trigger ...) on an object path. */
export const objectAction = <T = object>(verb: string, path: string, body: object = {}, o: Pick<ReqOpts, "signal" | "raw"> = {}) =>
  request<T>(`/api/${verb}/${path}`, { method: "POST", body, ...o });

/** Secret with real values (needs secretReveal and a step-up). Kept by the caller's view only. */
export const revealSecret = (path: string, o: { signal?: AbortSignal } = {}) =>
  request<{ yaml: string }>(`/api/object/${path}?format=yaml&reveal=true`, o);
export const revealSecretJson = <T = unknown>(path: string, o: { signal?: AbortSignal } = {}) =>
  request<{ object: T }>(`/api/object/${path}?reveal=true`, o);
export const applyYaml = (path: string, yaml: string, force = false, headers?: Record<string, string>) =>
  request<{ yaml: string; masked?: boolean }>(`/api/object/${path}?format=yaml${force ? "&force=true" : ""}`, { method: "PUT", body: { yaml }, headers });
/** What happens to the objects the deleted one owns; Background is the default. */
export type Propagation = "Background" | "Foreground" | "Orphan";
export const deleteObject = (path: string, kill = false, headers?: Record<string, string>, propagation?: Propagation) =>
  request<object>(`/api/object/${path}`, {
    method: "DELETE",
    body: kill ? { gracePeriodSeconds: 0, force: true } : propagation && propagation !== "Background" ? { propagationPolicy: propagation } : {},
    headers,
  });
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

export const getHelmHistory = (ns: string, name: string, o: { background?: boolean; signal?: AbortSignal } = {}) =>
  request<{ revisions: HelmRevision[] }>(`${helmBase(ns, name)}/history`, o);
export const getHelmManifest = (ns: string, name: string, rev?: number, o: { signal?: AbortSignal } = {}) =>
  request<{ yaml: string; masked: boolean; revision: number }>(`${helmBase(ns, name)}/manifest?${revQuery(rev)}`, o);
export const getHelmNotes = (ns: string, name: string, rev?: number, o: { signal?: AbortSignal } = {}) =>
  request<{ text: string; revision: number }>(`${helmBase(ns, name)}/notes?${revQuery(rev)}`, o);
/** Values in clear: needs secretReveal and a step-up. Kept by the caller's view only. */
export const getHelmValues = (ns: string, name: string, o: { rev?: number; all?: boolean; signal?: AbortSignal } = {}) =>
  request<{ yaml: string; revision: number; all: boolean }>(
    `${helmBase(ns, name)}/values?${[revQuery(o.rev), o.all ? "all=true" : ""].filter(Boolean).join("&")}`,
    o.signal ? { signal: o.signal } : {},
  );
export const rollbackHelm = (ns: string, name: string, revision: number, headers?: Record<string, string>) =>
  request<{ revision: number }>(`${helmBase(ns, name)}/rollback`, { method: "POST", body: { revision }, headers });
export const uninstallHelm = (ns: string, name: string) => request<object>(helmBase(ns, name), { method: "DELETE", body: {} });

export interface ConnectResult {
  dns: string;
  tcp: string;
  tls: string;
  latencyMs?: number;
  summary: string;
}

export const connectPod = (
  ns: string,
  pod: string,
  body: { container: string; host: string; port: number; tls: boolean },
  headers?: Record<string, string>,
) =>
  request<ConnectResult>(`/api/connect/${encodeURIComponent(ns)}/${encodeURIComponent(pod)}`, {
    method: "POST",
    body,
    headers,
  });

// ---- port forwarding (docs/api.md) ----

export interface PortForward {
  id: string;
  /** Only in the answer that made the forward: the link is a key. */
  url?: string;
  /** "default" for the cluster the server was started with. */
  cluster: string;
  namespace: string;
  pod: string;
  port: number;
  /** The Service the pod was chosen from. */
  service?: string;
  /** A raw TCP tunnel for k9w port-forward, not an HTTP link. */
  tcp?: boolean;
  createdAt: string;
  expiresAt: string;
  lastActiveAt: string;
  bytesIn: number;
  bytesOut: number;
}

/** A forward to a pod, or to a ready pod behind a Service (needs a step-up). */
export const createPortForward = (q: { namespace: string; pod?: string; service?: string; port: number; tcp?: boolean }) =>
  request<PortForward>("/api/portforward", { method: "POST", body: q });
/** The caller's own forwards, on every cluster. */
export const listPortForwards = (o: { background?: boolean; signal?: AbortSignal } = {}) =>
  request<{ forwards: PortForward[]; limit: number; idleTimeoutSeconds: number }>("/api/portforward", o);
export const stopPortForward = (id: string) => request<object>(`/api/portforward/${encodeURIComponent(id)}`, { method: "DELETE", body: {} });

// ---- can-i ----

export interface CanIRules {
  user: string;
  namespace: string;
  cluster: string;
  noAccess?: boolean;
  reason?: string;
  resourceRules: { verbs: string[]; apiGroups?: string[]; resources?: string[]; resourceNames?: string[] }[];
  nonResourceRules: { verbs: string[]; nonResourceURLs?: string[] }[];
  incomplete?: boolean;
  readOnly?: boolean;
}

export const getCanIRules = (namespace: string, user?: string, o: { signal?: AbortSignal } = {}) =>
  request<CanIRules>(`/api/cani?${new URLSearchParams({ namespace, ...(user ? { user } : {}) }).toString()}`, o);

export const getCanI = (q: { namespace: string; verb: string; group: string; resource: string; name?: string; user?: string }, o: { signal?: AbortSignal } = {}) => {
  const p = new URLSearchParams();
  for (const [k, v] of Object.entries(q)) if (v) p.set(k, v);
  return request<{ user: string; allowed: boolean; reason?: string }>(`/api/cani?${p.toString()}`, o);
};

// ---- auth (B.2) ----

export type LoginNext = "totp" | "enroll_totp" | "change_password" | "done";

/** The second factors of a signed-in or half signed-in account (GET /api/auth/methods). */
export interface AuthMethods {
  /** An authenticator code, or a passkey that works here, can answer. */
  totp: boolean;
  passkey: boolean;
  recovery: boolean;
  /** The account has a second factor, usable at this address or not. */
  enrolled: boolean;
  /** Whether passkeys work on this server; reason says why not. */
  webauthn: { available: boolean; reason?: string };
}

export const getAuthMethods = () => request<AuthMethods>("/api/auth/methods", { auth: true });

export const login = (username: string, password: string) =>
  request<{ next: LoginNext; methods?: AuthMethods }>("/api/auth/login", { method: "POST", body: { username, password }, auth: true }).then(keepRecentFailures);
/** What an enrollment link is for. The link stays unused. */
export const enrollLinkInfo = (token: string) =>
  request<{ username: string; expiresAt: string }>("/api/auth/enroll-link", { method: "POST", body: { token }, auth: true });
/** Uses the link up: sets the password and goes on as a sign-in would. */
export const redeemEnrollLink = (token: string, password: string) =>
  request<{ next: "totp" | "enroll_totp"; methods?: AuthMethods }>("/api/auth/enroll-link", { method: "POST", body: { token, password }, auth: true });

/** One login of the signed-in account (GET /api/auth/sessions). */
export interface LoginSession {
  id: string;
  current: boolean;
  createdAt: string;
  lastSeenAt: string;
  expiresAt: string;
  address: string;
  agent: string;
}
export interface SessionList {
  sessions: LoginSession[];
  idleSeconds: number;
}
export const listSessions = (o: { background?: boolean } = {}) => request<SessionList>("/api/auth/sessions", o);
export const endSession = (id: string) => request<object>("/api/auth/sessions/revoke", { method: "POST", body: { id } });

/** Chat app pairing of a k9w account (Telegram and/or Mattermost-compatible). */
export interface TelegramPairing {
  username: string;
  tgUserId?: number;
  tgUsername?: string;
  tgName?: string;
  pairedAt?: string;
  mmUserId?: string;
  mmUsername?: string;
  mmPairedAt?: string;
}

/** Security messages about the account in its private Telegram chat (ADR 0025). */
export interface TelegramNotices {
  security: boolean;
  /** False when no bot can deliver them; reason says why. */
  available: boolean;
  reason?: string;
}

/** Pending pairing code or Telegram/Mattermost-compatible claim awaiting confirmation in k9w. */
export interface TelegramPending {
  expiresAt: string;
  claimed: boolean;
  channel?: "telegram" | "mattermost";
  tgUserId?: number;
  tgUsername?: string;
  tgName?: string;
  mmUserId?: string;
  mmUsername?: string;
}

/** Mattermost-compatible account pairing (ADR 0026). */
export interface MattermostPairing {
  paired: boolean;
  userId?: string;
  username?: string;
  pairedAt?: string;
}

export interface TelegramPairingStatus {
  available: boolean;
  paired: boolean;
  pairing?: TelegramPairing;
  pending?: TelegramPending;
  totpEnabled: boolean;
  bots: string[];
  mmBots?: string[];
  notices?: TelegramNotices;
  mattermost?: MattermostPairing;
}

export interface TelegramSecretPayload {
  cluster: string;
  namespace: string;
  name: string;
  type?: string;
  data: Record<string, string>;
}

export const getTelegramPairing = (o: { background?: boolean } = {}) => request<TelegramPairingStatus>("/api/auth/telegram", o);
export const createTelegramPairCode = () => request<{ code: string; expiresAt: string }>("/api/auth/telegram/code", { method: "POST", body: {} });
export const cancelTelegramPairCode = () => request<void>("/api/auth/telegram/code", { method: "DELETE" });
export const confirmTelegramPairing = (tgUserId: number) => request<{ pairing: TelegramPairing }>("/api/auth/telegram/confirm", { method: "POST", body: { tgUserId } });
export const confirmMattermostPairing = (mmUserId: string) => request<{ pairing: TelegramPairing }>("/api/auth/telegram/confirm", { method: "POST", body: { mmUserId } });
/** Turning them off needs a recent step-up (withStepUp); the bot then sends one last message. */
export const setTelegramNotices = (security: boolean) => request<TelegramNotices>("/api/auth/telegram/notices", { method: "PUT", body: { security } });
export const testTelegramNotice = () => request<void>("/api/auth/telegram/notices/test", { method: "POST", body: {} });
export const unpairTelegram = () => request<void>("/api/auth/telegram", { method: "DELETE" });
export const unpairMattermost = () => request<void>("/api/auth/mattermost", { method: "DELETE" });
/** Public one-time Secret link redeem (ADR 0021): creates no session. */
export const redeemTelegramSecret = (token: string) => request<TelegramSecretPayload>("/api/auth/telegram-secret", { method: "POST", body: { token }, auth: true });

/** The first-login step: replaces a temporary password. Answers with the step that follows (totp or enroll_totp). */
export const choosePassword = (current: string, next: string) =>
  request<{ next: "totp" | "enroll_totp"; methods?: AuthMethods }>("/api/auth/password", { method: "POST", body: { current, new: next }, auth: true });
export const verifyTotp = (code: string) => request<object>("/api/auth/totp", { method: "POST", body: { code }, auth: true }).then(keepRecentFailures);
export const verifyRecovery = (recoveryCode: string) =>
  request<object>("/api/auth/totp", { method: "POST", body: { recoveryCode }, auth: true }).then(keepRecentFailures);
export const enrollStart = () =>
  request<{ secret: string; otpauthUrl: string; passwordRequired?: boolean }>("/api/auth/totp/enroll", { method: "POST", body: {}, auth: true });
/** password is sent only when the start answer asked for it (enrolling from a full session). */
export const enrollConfirm = (code: string, password?: string) =>
  request<{ recoveryCodes: string[] }>("/api/auth/totp/enroll", { method: "POST", body: { code, password }, auth: true }).then(keepRecentFailures);

/** Self-service TOTP management and recovery-code renewal (ADR 0024). */
export const beginTotpChange = () =>
  request<{ secret: string; otpauthUrl: string; pending: string }>("/api/auth/totp/change/begin", { method: "POST", body: {} });

/**
 * Confirms adding or replacing an authenticator app. Replacing rotates the session (new cookie,
 * CSRF token and WebSocket); adding keeps the existing session. Five failures end the session.
 */
export async function finishTotpChange(pending: string, code: string, rotate: boolean): Promise<void> {
  if (!rotate) {
    await request<object>("/api/auth/totp/change/finish", { method: "POST", body: { pending, code } });
    return;
  }
  try {
    await rotateSession("/api/auth/totp/change/finish", { pending, code });
  } catch (e) {
    if (e instanceof ApiError && e.status === 401 && SESSION_CODES.has(e.code)) reportSessionLost(e.code);
    throw e;
  }
}

/** Removes the authenticator app (requires a usable passkey) and rotates the session. */
export async function removeTotp(): Promise<void> {
  try {
    await rotateSession("/api/auth/totp/remove", {});
  } catch (e) {
    if (e instanceof ApiError && e.status === 401 && SESSION_CODES.has(e.code)) reportSessionLost(e.code);
    throw e;
  }
}

/** Replaces all 10 recovery codes and returns the new ones once; keeps all sessions open. */
export const renewRecoveryCodes = () =>
  request<{ recoveryCodes: string[] }>("/api/auth/recovery-codes", { method: "POST", body: {} });

/** Verifies a TOTP code as a step-up. */
export const stepUp = (code: string): Promise<void> => rotateSession(STEPUP_PATH, { code });

/** Runs one of ROTATING_PATHS, then takes over the new session: CSRF token first, then the socket. */
export async function rotateSession(path: string, body: unknown): Promise<void> {
  const done = (async () => {
    await request<object>(path, { method: "POST", body, auth: true });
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
/**
 * A sign-out. The server ends the session before it answers, so the socket closes and /api/me
 * answers 401 while the request is still on its way: shown at once, that loss would put up a
 * sign-in form, and the logout's answer would then clear the cookie of a sign-in made in it and
 * reset the screen to "Signed out.". The loss is held until the answer; a logout that succeeds
 * drops it (the caller goes to the sign-in screen), one that fails reports it.
 */
async function signOutOf(path: string): Promise<object> {
  const release = holdSessionLoss();
  try {
    const r = await request<object>(path, { method: "POST", body: {}, auth: true });
    heldCode = undefined;
    return r;
  } finally {
    release();
  }
}
export const logout = () => signOutOf("/api/auth/logout");
export const logoutAll = () => signOutOf("/api/auth/logout-all");

/** Failed sign-ins on the account since its previous sign-in, as the last step of a sign-in reports them. */
export interface RecentFailures {
  count: number;
  /** RFC 3339. */
  last: string;
}
let recentFailures: RecentFailures | undefined;

/** Keeps the recentFailures of a sign-in answer for the app to show once it opens. */
export function keepRecentFailures<T>(r: T): T {
  const f = (r as { recentFailures?: RecentFailures } | null)?.recentFailures;
  if (f && f.count > 0) recentFailures = f;
  return r;
}

/** The failures kept by the last sign-in, once. */
export function takeRecentFailures(): RecentFailures | undefined {
  const f = recentFailures;
  recentFailures = undefined;
  return f;
}

export function recentFailuresText(f: RecentFailures): string {
  const when = new Date(f.last);
  const at = Number.isNaN(when.getTime()) ? "" : `, the last at ${formatLocaleDateTime(when)}`;
  const n = f.count === 1 ? "1 failed sign-in" : `${f.count} failed sign-ins`;
  return `${n} on your account since your last sign-in${at}. If that was not you, change your password.`;
}

/** A wait in seconds as people say it: "45 s", "5 min". */
export function waitText(seconds: number | undefined): string {
  if (seconds === undefined) return "a few seconds";
  if (seconds < 90) return `${seconds} s`;
  return `${Math.ceil(seconds / 60)} min`;
}

/** Human text for an error, with the wait for rate limits. */
export function errorText(e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "rate_limited") return `too many attempts from your address, try again in ${waitText(e.retryAfter)}`;
    if (e.code === "locked") return `too many failed sign-ins: try again in ${waitText(e.retryAfter)}, or ask an administrator to unlock the account`;
    if (e.code === "busy") return `the server is busy checking passwords, try again in ${waitText(e.retryAfter)}`;
    if (e.code === "invalid_credentials") return "invalid username or password";
    if (e.code === "apiserver_timeout" || e.code === "timeout") return "The API server did not answer in time.";
    if (e.code === "apiserver_unavailable") return "The API server is unreachable.";
    const imp = impersonationForbiddenOf(e);
    if (imp) return `k9w is not allowed to act as ${imp.group} on this cluster.`;
    return e.status ? `${e.status} ${e.message}` : e.message;
  }
  return e instanceof Error ? e.message : String(e);
}

// ---- account administration (super-admins and k9w cluster admins, local mode) ----

/** An account as the admin API shows it: never a hash or a secret. */
export interface AdminUser {
  username: string;
  groups: string[];
  /** TOTP enrolled. */
  totp: boolean;
  /** Registered passkeys. */
  passkeys?: number;
  recoveryCodes: number;
  disabled: boolean;
  /** Still has a temporary password. */
  mustChangePassword?: boolean;
  /** Has an enrollment link and no password yet (RFC 3339; past: the link is dead). */
  linkExpiresAt?: string;
  /** Passkeys disabled because they may have been copied. */
  suspectPasskeys?: number;
  /** The caller's own account, which the API does not change. */
  self?: boolean;
  /** The caller is a k9w cluster admin and the account has rights it could not give (on another cluster, a role
   * other than viewer or editor on listed namespaces, a group row) or is an administrator: the API refuses every change. */
  locked?: boolean;
}

/** Everything in k9w (the old k9w:admin, renamed). */
export const ADMIN_GROUP = "k9w:super-admin";
/** Why a k9w cluster admin cannot change an account. */
export const CLUSTER_ADMIN_ONLY = "it has rights you could not give, on another cluster or beyond viewer and editor on listed namespaces, or is an administrator: only members of k9w:super-admin can change it";
/** A member of k9w:super-admin, in local mode: the whole admin console. */
export const isSuperAdmin = (me: Me) => me.mode === "local" && (me.superAdmin ?? me.groups.includes(ADMIN_GROUP));
/** The k9w cluster admin of some clusters and no super-admin: Users, Audit log, Clusters and Statistics, for those clusters. */
export const isClusterAdmin = (me: Me) => me.mode === "local" && !isSuperAdmin(me) && (me.adminClusters?.length ?? 0) > 0;
/** May open the admin console. */
export const isAdmin = (me: Me) => isSuperAdmin(me) || isClusterAdmin(me);
/** Super-admin, k9w cluster admin of the selected cluster, or dev mode: may read :security when enabled. */
export const isSecurityAdmin = (me: Me) =>
  me.mode === "dev" ||
  isSuperAdmin(me) ||
  (me.mode === "local" && (!!me.adminClusters?.includes(me.clusterId ?? DEFAULT_CLUSTER) || me.access?.role === "cluster-admin"));
/** Whether :security is offered to this user on the selected cluster. */
export const canReadSecurity = (me: Me) => featuresOf(me).security === true && isSecurityAdmin(me);
/** Why the admin console does not open: not an administrator, or a dev-mode server, which has no sign-in. */
export const adminDenied = (me: Me): string =>
  me.mode === "local"
    ? "the admin console is for members of k9w:super-admin and k9w cluster admins"
    : "this server runs in dev mode (no sign-in, no accounts): start it with --users-file, or ./run.sh --local, to use the admin console";

const userPath = (name: string) => `/api/admin/users/${encodeURIComponent(name)}`;

/** An account that waits before it may sign in (GET /api/admin/signin). */
export interface SignInDelay {
  username: string;
  /** When the last wait of an address or a known device ends (RFC 3339). */
  until?: string;
  /** Addresses (devices that are not known) and known devices that wait. */
  addresses: number;
  devices: number;
  /** Over its failures per hour: devices that are not known wait until capUntil. */
  overCap: boolean;
  capUntil?: string;
  /** Failures since the last successful sign-in. */
  failures: number;
}
export interface SignInStatus {
  delayed: SignInDelay[];
  /** Names that are not accounts and wait. */
  unknownNames: number;
  cap: number;
  capPer: string;
  /** A peer that sends X-Forwarded-For or Forwarded without being a trusted proxy. */
  untrustedProxy?: { peer: string; first: string; last: string; count: number };
  /** Passkeys by host name; absent when there are none. */
  passkeys?: PasskeyHosts;
}
/** Passkeys work only at the host name (rpId) they were made for. */
export interface PasskeyHosts {
  rpId: string;
  /** Passkeys that work at this address, their accounts, and those with no other second factor. */
  here: number;
  hereAccounts: number;
  hereOnly: string[] | null;
  /** Passkeys made for another host name, and the accounts they leave with no second factor. */
  orphaned: number;
  stranded: string[] | null;
}

/**
 * An account that gained rights: its sessions ended, and a link or password it could still be
 * taken with was replaced by this link (the only copy). failed: reset it by hand.
 */
export interface PromotedLink {
  username: string;
  url?: string;
  expiresAt?: string;
  failed?: boolean;
  /** Secured with a new link the caller may not have (the account has rights outside what it administers). */
  hidden?: boolean;
}

/** A one-time link with which its owner chooses a password. */
export interface EnrollLink {
  url: string;
  expiresAt: string;
}
export const signInStatus = (o: { background?: boolean } = {}) => request<SignInStatus>("/api/admin/signin", o);

export const listUsers = (o: { background?: boolean } = {}) =>
  request<{ users: AdminUser[]; groups: string[]; adminGroup: string; lockedGroups?: string[]; scope?: AdminScope }>("/api/admin/users", o);
/** What the caller administers: everything, or the clusters it is the k9w cluster admin of. */
export interface AdminScope {
  super: boolean;
  clusters: string[] | null;
}
/** The access row of a new account: a role in some namespaces of one cluster. */
export interface NewAccess {
  cluster: string;
  role: "viewer" | "editor";
  namespaces: string[];
}
/** The answer carries the only copy of the new user's enrollment link. A k9w cluster admin gives no groups and an access row. */
export const createUser = (username: string, groups: string[], access?: NewAccess) =>
  request<{ user: AdminUser; enroll: EnrollLink }>("/api/admin/users", { method: "POST", body: access ? { username, groups, access } : { username, groups } });
export const patchUser = (name: string, change: { groups?: string[]; disabled?: boolean }) =>
  request<{ user: AdminUser; promoted?: PromotedLink[] }>(userPath(name), { method: "PATCH", body: change });
export const deleteUser = (name: string) => request<object>(userPath(name), { method: "DELETE" });
/** reset-password answers with the only copy of the new enrollment link. */
export const userOp = (name: string, op: "reset-password" | "reset-2fa" | "revoke-sessions" | "unlock") =>
  request<{ user: AdminUser; enroll?: EnrollLink }>(`${userPath(name)}/${op}`, { method: "POST", body: {} });
export const listTelegramPairings = (o: { background?: boolean } = {}) => request<{ pairings: Record<string, TelegramPairing> }>("/api/admin/telegram/pairings", o);
export const adminUnpairTelegram = (name: string) => request<void>(`${userPath(name)}/telegram`, { method: "DELETE" });
export const adminUnpairMattermost = (name: string) => request<void>(`${userPath(name)}/mattermost`, { method: "DELETE" });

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
  /** The group the binding names: the group itself, or a role group k9w impersonates for it (k9w:admin, k9w:ns:<ns>:<role>, ...). */
  subject?: string;
}

export interface AdminGroup {
  name: string;
  builtin: boolean;
  members: string[];
  /** The groups k9w impersonates on the primary cluster for a member, from its access table; [] when the table gives the group nothing. */
  impersonates?: string[];
  /** The bindings of those groups and of the group's own name: what a member gets on the primary cluster. */
  bindings: GroupBinding[];
  /** Why the bindings could not be read; they are [] then. */
  rbacError?: string;
  /** Made in the browser from the chart's groups (auth.groups) when k9w runs in a cluster: read-only, bindings not read. */
  chart?: boolean;
}

const groupPath = (name: string) => `/api/admin/groups/${encodeURIComponent(name)}`;

export const listGroups = (o: { background?: boolean } = {}) => request<{ groups: AdminGroup[] }>("/api/admin/groups", o);
/** No namespaces = the whole cluster (a ClusterRoleBinding). */
export const createGroup = (name: string, role: string, namespaces: string[]) =>
  request<AdminGroup>("/api/admin/groups", { method: "POST", body: { name, role, namespaces } });
export const deleteGroup = (name: string) => request<object>(groupPath(name), { method: "DELETE" });
export const groupMembers = (name: string, change: { add?: string[]; remove?: string[] }) =>
  request<{ group: AdminGroup; promoted?: PromotedLink[] }>(`${groupPath(name)}/members`, { method: "POST", body: change });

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
  detail?: string;
}

export interface AuditQuery {
  limit?: number;
  /** Events strictly older than this time. */
  before?: string;
  /** Events at or after this time (RFC 3339). */
  after?: string;
  user?: string;
  action?: string;
  outcome?: string;
  /** Exact source address. */
  ip?: string;
  /** Case-insensitive substring over user, action, resource, namespace, name and source IP. */
  q?: string;
}

export const listAudit = (q: AuditQuery, o: { background?: boolean } = {}) =>
  request<AuditPage>(`/api/admin/audit?${auditQueryString(q)}`, o);

/** One page of the audit log. `source` is "file" (an audit file) or "memory": the latest events of this pod since `since` (a cluster without a file, or with several replicas). */
export interface AuditPage {
  events: AuditEvent[];
  more: boolean;
  source?: "file" | "memory";
  /** RFC 3339: when the pod started collecting; only with source "memory". */
  since?: string;
  /** True in a cluster, where the log is also the pod's stdout. */
  cluster?: boolean;
  /** In a cluster: the host of the webhook the log is posted to, if one is set. */
  webhook?: string;
  /** With several replicas: the one that answered, and how many there are. */
  replica?: string;
  replicas?: number;
}
export const auditActions = () => request<{ actions: string[]; outcomes: string[] }>("/api/admin/audit/actions");

/** One page of the signed-in user's own activity log (GET /api/auth/activity). */
export interface ActivityPage {
  events: AuditEvent[];
  more: boolean;
  source?: "file" | "memory";
  since?: string;
}

/** Reads the signed-in user's own activity log; only `before` and `limit` parameters are accepted. */
export function listActivity(q: { before?: string; limit?: number } = {}, o: { background?: boolean } = {}): Promise<ActivityPage> {
  const p = new URLSearchParams();
  if (q.limit !== undefined) p.set("limit", String(q.limit));
  if (q.before) p.set("before", q.before);
  const qs = p.toString();
  return request<ActivityPage>(qs ? `/api/auth/activity?${qs}` : "/api/auth/activity", o);
}

// ---- server settings (admin console) ----

export type SettingGroup = "features" | "debug" | "state" | "sessions" | "access" | "security" | "network" | "backup";
/** helm: in a cluster, set by the chart's values (Admin > Backup). */
export type SettingSource = "default" | "env" | "flag" | "web" | "helm";
/** secret: write-only (the object storage's secret access key); the server only says whether it is set.
 * json-list: structured JSON array setting (e.g. debug-images). */
export type SettingKind = "bool" | "duration" | "string" | "list" | "json-list" | "secret" | "cron";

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
  /** The only values the setting accepts, when they are a fixed set (a dropdown); absent for free text. */
  options?: string[];
  /** A secret: whether one is stored (its value is never sent). */
  set?: boolean;
  /** Where the value comes from, when the source alone does not say it (the object storage's credentials). */
  note?: string;
  /** In live cluster mode, marks deployment/Helm-only rows that still require helm upgrade. */
  readOnly?: boolean;
  readOnlyReason?: string;
  /** Set when a console-enabled feature lacks a Helm-gated RBAC or NetworkPolicy rule. */
  helmWarning?: string;
  /**
   * The deployment sets the value (in a cluster a Helm value other than k9w's default; outside one a
   * flag or the environment): the row is disabled and the server refuses to change it. A web value
   * stored before still applies and can be removed.
   */
  deploymentSet?: boolean;
  /** Next run of the saved security scan schedule. Absent with automatic scans off. */
  next?: string;
}

export interface PendingSettings {
  deadline: string;
  keys: string[];
  secondsLeft: number;
}

/** Read-only status of the background debug pod sweeper (Helm debug.sweeper.enabled). */
export interface DebugSweeperStatus {
  enabled: boolean;
  lastRun?: string;
  lastRemoved: number;
  totalRemoved: number;
  lastError?: string;
}

export interface SettingsState {
  settings: SettingInfo[];
  pending: PendingSettings | null;
  file: string;
  restartedAt: string;
  /** In a cluster: the values come from the Helm chart and cannot be edited here. */
  readOnly?: boolean;
  /** In a cluster with k9w-settings: runtime settings apply live across replicas without restarting pods. */
  live?: boolean;
  /** Why they are read-only, as the server says it. */
  hint?: string;
  /** Keys in the file this version does not know (kept, not applied). */
  ignored?: string[];
  /** An unusable settings file that was moved aside; the settings it held are not in use. */
  setAside?: string;
  /** Admin > Backup in a cluster: the Helm values that give these settings. */
  helm?: string;
  /** Admin > Backup in local mode: where the access key is stored (sealed). */
  credentialsFile?: string;
  /** Read-only status of the optional debug pod sweeper shown in Admin > Server > Debug. */
  debugSweeper?: DebugSweeperStatus;
  /** Diagnostic warnings about runtime overrides or missing Helm RBAC/NetworkPolicy gates. */
  warnings?: string[];
}

export const getSettings = (o: { background?: boolean } = {}) => request<SettingsState>("/api/admin/settings", o);
/** A value of null removes the web override. The answer is 202: the server restarts. */
export const putSettings = (values: Record<string, string | null>) =>
  request<{ restarting: boolean; confirmBy: string | null; url: string }>("/api/admin/settings", { method: "PUT", body: { values } });
/** Admin > Backup: where the scheduled backups go (k9w:super-admin only). Same shapes as the settings. */
export const getBackupSettings = (o: { background?: boolean } = {}) => request<SettingsState>("/api/admin/backup/settings", o);
export const putBackupSettings = (values: Record<string, string | null>) =>
  request<{ restarting: boolean; confirmBy: string | null; url: string }>("/api/admin/backup/settings", { method: "PUT", body: { values } });

export interface StorageTestStep {
  step: "settings" | "write" | "list" | "delete";
  ok: boolean;
  message: string;
}
export interface StorageTestResult {
  ok: boolean;
  steps: StorageTestStep[];
  endpoint: string;
  bucket: string;
  prefix: string;
}
/** Tests the storage with the saved values and these edits (nothing is saved): a probe object is written, listed and deleted. */
export const testBackupSettings = (values: Record<string, string | null>) =>
  request<StorageTestResult>("/api/admin/backup/settings/test", { method: "POST", body: { values } });
export const confirmSettings = () => request<object>("/api/admin/settings/confirm", { method: "POST", body: {} });

/** Changes the caller's password; every session of the account ends, this one too. */
export const changePassword = (current: string, next: string) =>
  request<object>("/api/auth/password", { method: "POST", body: { current, new: next }, auth: true });

// ---- clusters (appendix G) ----

export type ClusterStatus = "ok" | "unreachable" | "unknown";

/** A cluster the signed-in user may use (GET /api/clusters): no credential or auth detail. */
export interface ClusterInfo {
  /** What an administrator gave the cluster to tell it apart in the header. */
  label?: string;
  color?: string;
  id: string;
  displayName: string;
  server: string;
  primary: boolean;
  status: ClusterStatus;
  version?: string;
  /** What the signed-in user may do on it. */
  role?: string;
  all?: boolean;
  namespaces?: string[];
  /**
   * Shared-identity mode: the kubeconfig may not impersonate, so every user calls the cluster as the
   * kubeconfig's own identity and k9w enforces the roles; the cluster's audit log names only the kubeconfig.
   */
  sharedIdentity?: boolean;
}

/** How k9w serves a joined cluster: by impersonation, or with the kubeconfig's shared identity. */
export type ClusterMode = "impersonation" | "shared";

/** The ceiling of one namespace: the highest role the kubeconfig can back there. */
export interface NamespaceCeiling {
  name: string;
  max: "viewer" | "editor" | "admin";
  /** What the next role up lacks ("get secrets, ..."). */
  reason?: string;
}

/** What the kubeconfig of a shared-identity cluster can back (docs/api.md, appendix G). */
export interface Ceiling {
  /** The last reading succeeded; an unknown ceiling gives nobody anything. */
  known: boolean;
  checkedAt?: string;
  error?: string;
  /** The kubeconfig's user name: what the cluster's audit log shows for every k9w user. */
  identity?: string;
  /** The highest role of a row on all namespaces: none, viewer, editor, cluster-admin or admin. */
  wide: string;
  wideReason?: string;
  /** The namespaces were listed (false: the kubeconfig context's namespace only). */
  listed: boolean;
  /** The namespaces the kubeconfig can read; the others are hidden. */
  namespaces: NamespaceCeiling[];
  hidden: number;
}

export const listClusters = (o: { background?: boolean; signal?: AbortSignal } = {}) => request<{ clusters: ClusterInfo[] }>("/api/clusters", o);

/** A cluster as the admin API shows it: never a credential. */
export interface AdminCluster extends ClusterInfo {
  authKind?: "token" | "clientCert";
  fromKubeconfig?: boolean;
  /** "sha256:ab12...", "" without a CA. */
  caFingerprint?: string;
  insecure?: boolean;
  /** True when the cluster is declared via --clusters-config (Helm clusters.remote) and read-only here. */
  managed?: boolean;
  /** True when this Helm-managed cluster shadows a stale console-saved record in k9w-clusters. */
  shadowedConsoleState?: boolean;
  allowedGroups?: string[];
  /** The access table: who may use the cluster, with which role and in which namespaces. */
  access?: AccessEntry[];
  /** The RBAC manifest changed since the admin last said it was applied. */
  rbacStale?: boolean;
  rbacHash?: string;
  /** Absent until the first reading. */
  mode?: ClusterMode;
  /** Shared-identity mode only. */
  ceiling?: Ceiling;
  /** Per row of access (same order): why it gives more than the kubeconfig can back, "" when it does not. */
  accessExceeds?: string[];
  /** In-cluster Helm rbac.accessNamespaces for the primary cluster; absent when unknown (remote cluster or local/dev mode). */
  accessNamespaces?: string[];
  /** Group names in access that are no longer in the server's group allowlist (auth.groups). */
  staleGroups?: string[];
  createdAt?: string;
  updatedAt?: string;
  // The monitor's last snapshot (absent until the first check).
  nodesReady?: number;
  nodesTotal?: number;
  cpuPct?: number;
  memPct?: number;
  latencyMs?: number;
  lastError?: string;
  lastErrorAt?: string;
  checkedAt?: string;
}

/** The body of an add (POST) or update (PUT); on PUT every field is optional and an absent credential is kept. */
export interface ClusterBody {
  id?: string;
  displayName?: string;
  kubeconfig?: string;
  context?: string;
  server?: string;
  caData?: string;
  token?: string;
  clientCert?: string;
  clientKey?: string;
  allowedGroups?: string[];
  access?: AccessEntry[];
  label?: string;
  color?: string;
  insecure?: boolean;
  force?: boolean;
}

export interface ClusterTest {
  ok: boolean;
  version?: string;
  canImpersonate: boolean;
  /** The credentials may impersonate any user, not only k9w's own: too wide (assess-1 authz-1). */
  impersonatesAnyUser?: boolean;
  warnings: string[];
  error?: string;
  /** How k9w would serve the cluster; absent when it could not be told. */
  mode?: ClusterMode;
  ceiling?: Ceiling;
}

const clusterPath = (id: string) => `/api/admin/clusters/${encodeURIComponent(id)}`;

export type AccessCheckStatus = "ok" | "impersonation_not_allowed" | "no_binding" | "unknown";

export interface AccessCheckItem {
  namespace: string;
  role: AccessRole;
  group: string;
  status: AccessCheckStatus;
  message?: string;
}

export interface AccessCheckResult {
  cluster: string;
  mode?: ClusterMode;
  checkedAt?: string;
  cached?: boolean;
  items: AccessCheckItem[];
}

export const listAdminClusters = (o: { background?: boolean; signal?: AbortSignal } = {}) =>
  request<{ clusters: AdminCluster[]; writable: boolean; storeProblem?: string }>("/api/admin/clusters", o);
export const addCluster = (body: ClusterBody) => request<{ cluster: AdminCluster; promoted?: PromotedLink[] }>("/api/admin/clusters", { method: "POST", body });
export const updateCluster = (id: string, body: ClusterBody) => request<{ cluster: AdminCluster }>(clusterPath(id), { method: "PUT", body });
/** Saves the access table of a cluster (the primary one is "default"); step-up needed. */
export const putClusterAccess = (id: string, access: AccessEntry[]) => request<{ cluster: AdminCluster; promoted?: PromotedLink[] }>(clusterPath(id), { method: "PUT", body: { access } });
/** Checks per-(namespace, role) impersonation and RoleBindings via live SSARs (cached 2m; refresh bypasses cache). */
export const checkClusterAccess = (id: string, o: { refresh?: boolean; background?: boolean; signal?: AbortSignal } = {}) =>
  request<AccessCheckResult>(`${clusterPath(id)}/access/check${o.refresh ? "?refresh=1" : ""}`, {
    background: o.background ?? true,
    signal: o.signal,
  });
/** Says the RBAC manifest of the cluster, as it is now, was applied. */
export const markRbacApplied = (id: string) => request<{ cluster: AdminCluster }>(`${clusterPath(id)}/rbac-applied`, { method: "POST", body: {} });
export const deleteCluster = (id: string) => request<object>(clusterPath(id), { method: "DELETE" });
/** Clears stale console-saved cluster data in k9w-clusters shadowed by a Helm clusters.remote entry. */
export const clearClusterShadowed = (id: string) => request<object>(`${clusterPath(id)}/shadowed`, { method: "DELETE" });
/** Tests the credentials of an add form. */
export const testNewCluster = (body: ClusterBody) => request<ClusterTest>("/api/admin/clusters/test", { method: "POST", body });
/** Tests a stored cluster; fields in the body override the stored ones for this test. */
export const testStoredCluster = (id: string, body: ClusterBody = {}) => request<ClusterTest>(`${clusterPath(id)}/test`, { method: "POST", body });

// ---- metrics source of a cluster (the Prometheus or VictoriaMetrics that right-sizing and the assistant ask) ----

export type MetricsKind = "prometheus" | "victoriametrics-single" | "victoriametrics-cluster";
export type MetricsAuth = "none" | "basic" | "bearer";

/** A source as it is sent: everything but the secret. */
export interface MetricsConfig {
  kind?: MetricsKind;
  url: string;
  /** "accountID" or "accountID:projectID" of a legacy VictoriaMetrics cluster record. */
  tenant?: string;
  direct?: boolean;
  filter?: string;
  authType: MetricsAuth;
  username?: string;
  caPEM?: string;
  insecureSkipTLSVerify: boolean;
  /** One query's timeout, "10s" when empty. */
  timeout?: string;
}

/** The body of a save: the secret is write-only; absent keeps the stored one. */
export interface MetricsBody extends MetricsConfig {
  secret?: string;
}

/** A stored source as it comes back: the secret is only "set" or "not set". */
export interface MetricsStored extends MetricsConfig {
  secret?: "set" | "not set";
  updatedAt?: string;
  by?: string;
  problem?: string;
}

/** The source of the deployment (Helm values); its secret and its CA file never come here. */
export interface MetricsDefault {
  kind?: MetricsKind;
  url: string;
  tenant?: string;
  direct?: boolean;
  filter?: string;
  authType: string;
  username?: string;
  /** The deployment gives root certificates. */
  customCA?: boolean;
  insecureSkipTLSVerify?: boolean;
  timeout?: string;
  /** Super-admins may send raw PromQL: only for the source of the deployment. */
  allowRawPromQL?: boolean;
}

export interface MetricsView {
  cluster: string;
  /** "override" (set here), "default" (the deployment's Prometheus) or "none". */
  source: "override" | "default" | "none";
  override?: MetricsStored;
  default?: MetricsDefault;
  writable: boolean;
  /** Fields the deployment sets (metrics.clusters.<id> / --metrics-config): shown, not changed here. */
  helmFields?: string[];
}

export interface MetricsTest {
  ok: boolean;
  error?: string;
  tookMs: number;
  version?: string;
  targets: number;
  has: { volumes: boolean; nodeExporter: boolean; containers: boolean; kubeState?: boolean };
  source: string;
}

const metricsPath = (id: string) => `${clusterPath(id)}/metrics`;

export const getMetricsSource = (id: string) => request<MetricsView>(metricsPath(id));
/** Saves the source of a cluster (the primary one is "default"); step-up needed. */
export const putMetricsSource = (id: string, body: MetricsBody) => request<MetricsView>(metricsPath(id), { method: "PUT", body });
export const clearMetricsSource = (id: string) => request<object>(metricsPath(id), { method: "DELETE" });
/** Tests the source in use (no body), or the one typed, saved or not. */
export const testMetricsSource = (id: string, body: { config: MetricsConfig; secret?: string } | null = null) =>
  request<MetricsTest>(`${metricsPath(id)}/test`, { method: "POST", body: body ?? {} });

/** The on/off switch of right-sizing and who decided it ("web": the switch, "deployment": the chart). */
export interface SizingSwitch {
  cluster?: string;
  enabled: boolean;
  enabledSource: "web" | "deployment";
  deploymentEnabled: boolean;
  writable?: boolean;
  helmWarning?: string;
}
export const getSizingSwitch = () => request<SizingSwitch>("/api/admin/rightsizing/settings");
/** Turns right-sizing on or off globally (legacy); step-up needed. */
export const putSizingSwitch = (enabled: boolean) => request<SizingSwitch>("/api/admin/rightsizing/enabled", { method: "PUT", body: { enabled } });

export const getClusterSizing = (id: string) => request<SizingSwitch>(`${clusterPath(id)}/rightsizing`);
export const putClusterSizing = (id: string, enabled: boolean) => request<SizingSwitch>(`${clusterPath(id)}/rightsizing`, { method: "PUT", body: { enabled } });

export type ClusterAIMode = "all" | "selected" | "off";

export interface ClusterAIModel {
  ref: string;
  label?: string;
  provider: string;
}

export interface ClusterAIView {
  cluster: string;
  mode: ClusterAIMode;
  models: string[];
  availableModels: ClusterAIModel[];
  aiEnabled: boolean;
  writable: boolean;
}

export interface ClusterAIBody {
  mode: ClusterAIMode;
  models?: string[];
}

export const getClusterAI = (id: string) => request<ClusterAIView>(`${clusterPath(id)}/ai`);
export const putClusterAI = (id: string, body: ClusterAIBody) => request<ClusterAIView>(`${clusterPath(id)}/ai`, { method: "PUT", body });

// ---- per-cluster debug settings and readiness test (ADR 0027) ----

export interface ClusterDebugView {
  enabled: boolean;
  nodeEnabled: boolean;
  nodeNamespace: string;
  source: "web" | "deployment" | "default";
  globalEnabled: boolean;
  execEnabled: boolean;
  writable: boolean;
  canEdit: boolean;
  updatedAt?: string;
  by?: string;
  helmWarning?: string;
  /** Fields the deployment sets (debug.clusters.<id> / --debug-clusters): "enabled", "nodeEnabled", "nodeNamespace". */
  helmFields?: string[];
  /** Fields saved in the console (source "web"). */
  consoleFields?: string[];
}

export interface ClusterDebugBody {
  enabled: boolean;
  nodeEnabled: boolean;
  nodeNamespace: string;
}

export interface ClusterDebugTestCheck {
  id: "namespace_exists" | "namespace_protected" | "pod_security" | "editor_rbac" | string;
  label: string;
  status: "ok" | "fail" | "warn";
  message: string;
  fix?: string;
  snippet?: string;
}

export interface ClusterDebugTestResult {
  ok: boolean;
  cluster: string;
  nodeNamespace: string;
  checks: ClusterDebugTestCheck[];
}

export const getClusterDebug = (id: string) => request<ClusterDebugView>(`${clusterPath(id)}/debug`);
export const putClusterDebug = (id: string, body: ClusterDebugBody) =>
  request<ClusterDebugView>(`${clusterPath(id)}/debug`, { method: "PUT", body });
export const resetClusterDebug = (id: string) =>
  request<ClusterDebugView>(`${clusterPath(id)}/debug`, { method: "DELETE" });
export const testClusterDebug = (id: string, nodeNamespace?: string) =>
  request<ClusterDebugTestResult>(`${clusterPath(id)}/debug/test`, {
    method: "POST",
    body: nodeNamespace ? { nodeNamespace } : {},
  });

/** The connection test an add or update carried in a 502 cluster_unreachable answer. */
export function failedTest(e: unknown): ClusterTest | undefined {
  if (!(e instanceof ApiError) || e.code !== "cluster_unreachable") return undefined;
  return (e.detail as { test?: ClusterTest } | undefined)?.test;
}

/** The ClusterRole manifest k9w needs on a cluster: of a stored one, or the generic one (no id). */
export async function getClusterRbacYaml(id?: string): Promise<string> {
  const path = id ? `${clusterPath(id)}/rbac.yaml` : "/api/admin/clusters/rbac.yaml";
  let res: Response;
  try {
    res = await fetch(withBase(path), { credentials: "same-origin", cache: "no-store" });
  } catch {
    throw new ApiError(0, "network", "server unreachable");
  }
  if (!res.ok) throw new ApiError(res.status, String(res.status), httpErrorText(res.status, res.statusText));
  return res.text();
}
