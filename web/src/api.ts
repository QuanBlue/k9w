// HTTP API client (docs/api.md section 6, A.1, B.1-B.3).
// The CSRF token lives in this module's memory only; it is never written to
// storage and never logged. Paths are root-relative; request() adds the base.

import { withBase } from "./base";

export interface Features {
  readOnly: boolean;
  exec: boolean;
  secretReveal: boolean;
  portForward: boolean;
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
  /** "" or "/a/w9s" (D.1). */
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
let onSessionLost: ((code: string) => void) | undefined;
let lastRequest = 0;

/** Epoch ms of the last answered request; the server counts each one as session activity. */
export const lastRequestAt = () => lastRequest;

export function setCsrfToken(t: string) {
  csrfToken = t;
}

/** Installed by the app: any 401 with a session code outside the auth calls lands here. */
export function setSessionLostHandler(fn: ((code: string) => void) | undefined) {
  onSessionLost = fn;
}

interface ReqOpts {
  method?: "GET" | "POST" | "PUT" | "DELETE";
  body?: unknown;
  /** Auth calls handle their own 401s. */
  auth?: boolean;
}

export function parseRetryAfter(v: string | null, now = Date.now()): number | undefined {
  if (!v) return undefined;
  if (/^\d+$/.test(v.trim())) return Number(v.trim());
  const t = Date.parse(v);
  return Number.isNaN(t) ? undefined : Math.max(0, Math.ceil((t - now) / 1000));
}

async function request<T>(path: string, o: ReqOpts = {}): Promise<T> {
  const method = o.method ?? "GET";
  const headers: Record<string, string> = { Accept: "application/json" };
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
  lastRequest = Date.now();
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
    const err = new ApiError(res.status, code, message || `HTTP ${res.status}`, parseRetryAfter(res.headers.get("Retry-After")));
    if (res.status === 401 && !o.auth && SESSION_CODES.has(code)) onSessionLost?.(code);
    throw err;
  }
  if (res.status === 204) return {} as T;
  const text = await res.text();
  return (text ? JSON.parse(text) : {}) as T;
}

export async function getMe(): Promise<Me> {
  const me = await request<Me>("/api/me", { auth: true });
  setCsrfToken(me.csrfToken ?? "");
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
export const getObjectJson = <T = unknown>(path: string) => request<{ object: T; masked?: boolean }>(`/api/object/${path}`);
export const getDescribe = (path: string) => request<{ text: string }>(`/api/describe/${path}`);

// ---- writes (D.2) ----

/** Secret with real values (needs secretReveal and a step-up). Kept by the caller's view only. */
export const revealSecret = (path: string) => request<{ yaml: string }>(`/api/object/${path}?format=yaml&reveal=true`);
export const revealSecretJson = <T = unknown>(path: string) => request<{ object: T }>(`/api/object/${path}?reveal=true`);
export const applyYaml = (path: string, yaml: string, force = false) =>
  request<{ yaml: string; masked?: boolean }>(`/api/object/${path}?format=yaml${force ? "&force=true" : ""}`, { method: "PUT", body: { yaml } });
export const deleteObject = (path: string, kill = false) =>
  request<object>(`/api/object/${path}`, { method: "DELETE", body: kill ? { gracePeriodSeconds: 0, force: true } : {} });
export const scaleObject = (path: string, replicas: number) =>
  request<{ replicas: number }>(`/api/scale/${path}`, { method: "POST", body: { replicas } });
export const restartObject = (path: string) => request<{ restartedAt: string }>(`/api/restart/${path}`, { method: "POST", body: {} });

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
export const rollbackHelm = (ns: string, name: string, revision: number) =>
  request<{ revision: number }>(`${helmBase(ns, name)}/rollback`, { method: "POST", body: { revision } });
export const uninstallHelm = (ns: string, name: string) => request<object>(helmBase(ns, name), { method: "DELETE", body: {} });

// ---- auth (B.2) ----

export type LoginNext = "totp" | "enroll_totp" | "done";

export const login = (username: string, password: string) =>
  request<{ next: LoginNext }>("/api/auth/login", { method: "POST", body: { username, password }, auth: true });
export const verifyTotp = (code: string) => request<object>("/api/auth/totp", { method: "POST", body: { code }, auth: true });
export const verifyRecovery = (recoveryCode: string) =>
  request<object>("/api/auth/totp", { method: "POST", body: { recoveryCode }, auth: true });
export const enrollStart = () => request<{ secret: string; otpauthUrl: string }>("/api/auth/totp/enroll", { method: "POST", body: {}, auth: true });
export const enrollConfirm = (code: string) =>
  request<{ recoveryCodes: string[] }>("/api/auth/totp/enroll", { method: "POST", body: { code }, auth: true });
export const stepUp = (code: string) => request<object>("/api/auth/stepup", { method: "POST", body: { code }, auth: true });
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
