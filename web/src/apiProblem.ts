// Classification of slow/failing Kubernetes API server responses (REST and WebSocket)
// into concise, user-facing per-view problem states.
//
// Backend contract:
// - REST 504 with error.code "apiserver_timeout" (or client-side read timeout)
// - REST 503 with error.code "apiserver_unavailable" (never confused with state_unreadable / restore_in_progress)
// - WebSocket per-subscription err/stale frames with the same codes/reasons

import { ApiError, errorText, impersonationForbiddenOf, serverMessage, type ImpersonationForbidden } from "./api";

export type ProblemKind = "timeout" | "unavailable" | "error";

export interface ViewProblemInfo {
  kind: ProblemKind;
  /** Primary inline headline shown inside the view. */
  title: string;
  /** Optional extra detail from the server when it adds context beyond the headline. */
  detail?: string;
  /** True when the server or view keeps retrying automatically in the background. */
  retrying?: boolean;
  /** Structured details when Kubernetes refused impersonation of a k9w:ns:<ns>:<role> group. */
  impersonation?: ImpersonationForbidden;
}

export const TIMEOUT_TITLE = "The API server did not answer in time.";
export const UNAVAILABLE_TITLE = "The API server is unreachable.";

/** Plain-language headline when Kubernetes refuses impersonating a namespace role group. */
export function impersonationTitle(group: string): string {
  return `k9w is not allowed to act as ${group} on this cluster.`;
}

/** Codes handled by main.tsx's state-pause banner, never by per-view API server problem panels. */
const STATE_PAUSE_CODES = new Set(["restore_in_progress", "state_unreadable"]);

/** True when a WebSocket err/stale reason or code signals a transient API server problem that the server retries. */
export function isApiServerWsReason(reason?: string): boolean {
  return reason === "apiserver_timeout" || reason === "apiserver_unavailable";
}

/** True when an ApiError represents a cancelled/aborted client request. */
export function isAbortError(e: unknown): boolean {
  return e instanceof ApiError && e.code === "aborted";
}

function extraDetail(raw: string, title: string): string | undefined {
  const trimmed = raw.trim();
  if (!trimmed || trimmed === title) return undefined;
  return trimmed;
}

/** Classifies a REST error (ApiError or unknown) into a per-view problem description. */
export function classifyApiError(e: unknown, opts: { prefix?: string; retrying?: boolean } = {}): ViewProblemInfo {
  if (e instanceof ApiError) {
    if (STATE_PAUSE_CODES.has(e.code)) {
      return { kind: "error", title: errorText(e) };
    }
    const imp = impersonationForbiddenOf(e);
    if (imp) {
      return {
        kind: "error",
        title: impersonationTitle(imp.group),
        impersonation: imp,
        retrying: false,
      };
    }
    if (e.code === "apiserver_timeout" || e.code === "timeout" || e.status === 504) {
      const srv = serverMessage(e);
      return {
        kind: "timeout",
        title: TIMEOUT_TITLE,
        detail: extraDetail(srv, TIMEOUT_TITLE),
        retrying: opts.retrying,
      };
    }
    if (
      e.code === "apiserver_unavailable" ||
      e.code === "network" ||
      e.code === "cluster_unreachable" ||
      e.status === 502 ||
      (e.status === 503 && e.code !== "busy" && e.code !== "cluster_checking" && e.code !== "client_too_slow")
    ) {
      const srv = serverMessage(e);
      return {
        kind: "unavailable",
        title: UNAVAILABLE_TITLE,
        detail: extraDetail(srv, UNAVAILABLE_TITLE),
        retrying: opts.retrying,
      };
    }
  }
  const msg = errorText(e);
  return {
    kind: "error",
    title: opts.prefix ? `${opts.prefix}${msg}` : msg,
    retrying: opts.retrying,
  };
}

/** Classifies a WebSocket per-subscription err or stale frame into a per-view problem description. */
export function classifyWsError(
  err: { code?: number; reason?: string; message?: string; group?: string; namespace?: string; role?: string },
  opts: { prefix?: string; retrying?: boolean } = {},
): ViewProblemInfo {
  const code = err.code ?? 0;
  const reason = err.reason ?? "";
  const rawMsg = (err.message ?? "").trim();

  if (reason === "impersonation_not_allowed" && err.group && err.namespace && err.role) {
    return {
      kind: "error",
      title: impersonationTitle(err.group),
      impersonation: { group: err.group, namespace: err.namespace, role: err.role },
      retrying: false,
    };
  }

  if (reason === "apiserver_timeout" || code === 504) {
    return {
      kind: "timeout",
      title: TIMEOUT_TITLE,
      detail: extraDetail(rawMsg, TIMEOUT_TITLE),
      retrying: opts.retrying ?? (reason === "apiserver_timeout" || code === 504),
    };
  }
  if (reason === "apiserver_unavailable" || (code === 503 && reason !== "client_too_slow" && !STATE_PAUSE_CODES.has(reason))) {
    return {
      kind: "unavailable",
      title: UNAVAILABLE_TITLE,
      detail: extraDetail(rawMsg, UNAVAILABLE_TITLE),
      retrying: opts.retrying ?? reason === "apiserver_unavailable",
    };
  }
  const base = `${opts.prefix ?? ""}${code ? `${code}: ` : ""}${rawMsg || "request failed"}`;
  return {
    kind: "error",
    title: base,
    retrying: opts.retrying,
  };
}
