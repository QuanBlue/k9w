// Write actions (docs/api.md D.2): which keys apply to a resource, what the
// server allows, the error texts, the step-up retry, and the k9s "decode"
// rendering of a Secret.

import { ApiError, errorText, type Features, type MeAccess } from "./api";
import { isHelmRes } from "./helm";
import type { Action, KeyCtx } from "./keys";
import type { ResourceInfo } from "./resources";
import type { DebugMsg } from "./ws/protocol";

type Res = Pick<ResourceInfo, "group" | "resource"> & { scalable?: boolean };

export const isSecretRes = (r: Res) => r.group === "" && r.resource === "secrets";
export const isPodRes = (r: Res) => r.group === "" && r.resource === "pods";
export const isRestartable = (r: Res) => r.group === "apps" && ["deployments", "statefulsets", "daemonsets"].includes(r.resource);
export const isScalable = (r: Res) => !!r.scalable && !isPodRes(r);
export const isNodeRes = (r: Res) => r.group === "" && r.resource === "nodes";
export const isCronJobRes = (r: Res) => r.group === "batch" && r.resource === "cronjobs";
/** Their container images can be changed (not Jobs: the template is immutable). */
export const hasImages = (r: Res) => isPodRes(r) || isCronJobRes(r) || isRestartable(r) || (r.group === "apps" && r.resource === "replicasets");

const HISTORY_RESOURCES = new Set([
  "/configmaps", "/secrets", "/services", "/serviceaccounts", "/persistentvolumeclaims",
  "apps/deployments", "apps/statefulsets", "apps/daemonsets", "batch/cronjobs", "batch/jobs",
  "networking.k8s.io/ingresses", "networking.k8s.io/networkpolicies", "autoscaling/horizontalpodautoscalers",
  "rbac.authorization.k8s.io/roles", "rbac.authorization.k8s.io/rolebindings",
  "rbac.authorization.k8s.io/clusterroles", "rbac.authorization.k8s.io/clusterrolebindings",
]);
/** The kinds whose changes are recorded (internal/history/kinds.go). */
export const isHistoryRes = (r: Res) => HISTORY_RESOURCES.has(`${r.group}/${r.resource}`);

/** Key contexts for the write actions on a list of r. */
export function writeCtxs(r: Res): KeyCtx[] {
  // A Helm release is not an object: it can be uninstalled (ctrl-d), not edited.
  if (isHelmRes(r)) return ["delete"];
  const c: KeyCtx[] = ["edit", "delete"];
  if (isPodRes(r)) c.push("kill");
  if (isScalable(r)) c.push("scale");
  if (isRestartable(r)) c.push("restart");
  if (isSecretRes(r)) c.push("secret");
  if (isNodeRes(r)) c.push("node");
  if (hasImages(r)) c.push("image");
  if (isCronJobRes(r)) c.push("cronjob");
  // The workloads that restart are those that keep a rollout history.
  if (isRestartable(r)) c.push("rollout");
  return c;
}

/** Why the server would refuse action on r, or null when it is enabled. */
export function disabledReason(action: Action, r: Res, f: Features): string | null {
  switch (action) {
    case "edit":
    case "apply":
      if (f.readOnly) return "editing is disabled on this server (read-only)";
      if (isSecretRes(r) && !f.secretReveal) return "editing a Secret needs its values, and revealing Secrets is disabled on this server";
      return null;
    case "delete":
    case "kill":
      if (isHelmRes(r)) return f.readOnly ? "uninstalling is disabled on this server (read-only)" : null;
      return f.readOnly ? "deleting is disabled on this server (read-only)" : null;
    case "cordon":
    case "uncordon":
    case "drain":
      return f.readOnly ? "cordoning and draining are disabled on this server (read-only)" : null;
    case "rightsize":
      return f.readOnly ? "applying a suggestion is disabled on this server (read-only)" : null;
    case "setImage":
      return f.readOnly ? "setting images is disabled on this server (read-only)" : null;
    case "trigger":
    case "suspend":
      return f.readOnly ? "changing CronJobs is disabled on this server (read-only)" : null;
    case "undo":
    case "rollback":
      return f.readOnly ? "rolling back is disabled on this server (read-only)" : null;
    case "restore":
      if (isSecretRes(r)) return "a Secret cannot be restored: its values are not recorded";
      return f.readOnly ? "restoring is disabled on this server (read-only)" : null;
    case "values":
      return f.secretReveal ? null : "viewing Helm values is disabled on this server (they are treated like Secrets)";
    case "scale":
      return f.readOnly ? "scaling is disabled on this server (read-only)" : null;
    case "restart":
      return f.readOnly ? "restarting is disabled on this server (read-only)" : null;
    case "decode":
    case "reveal":
      return f.secretReveal ? null : "revealing Secrets is disabled on this server";
    case "debug":
      if (!f.exec) return "debug containers need the shell feature (enable feature-exec in Admin > Server)";
      if (!f.debug?.enabled) return "debug containers are disabled on this server or cluster (enable feature-debug in Admin > Server > Debug and Debug in Admin > Clusters > Edit > Debug)";
      return null;
    case "nodeDebug":
      if (!f.exec) return "node debug needs the shell feature (enable feature-exec in Admin > Server)";
      if (!f.debug?.enabled) return "node debug is disabled on this server or cluster (enable feature-debug in Admin > Server > Debug and Debug + Node debug in Admin > Clusters > Edit > Debug)";
      if (!f.debug?.node) return "node debug is disabled on this cluster (enable Node debug in Admin > Clusters > Edit > Debug) or requires an admin role";
      return null;
    default:
      return null;
  }
}

const WRITE_ACTIONS: Action[] = ["edit", "delete", "kill", "scale", "restart", "decode", "apply", "reveal", "cordon", "uncordon", "drain", "setImage", "trigger", "suspend", "undo", "rightsize"];

/** Bound actions the server refuses: left out of the hints. */
export function hiddenActions(r: Res, f: Features): Action[] {
  const out = WRITE_ACTIONS.filter((a) => disabledReason(a, r, f) !== null);
  if (isPodRes(r) && disabledReason("debug", r, f) !== null) out.push("debug");
  if (isNodeRes(r) && disabledReason("nodeDebug", r, f) !== null) out.push("nodeDebug");
  return out;
}

/** Whether the account only reads in ns ("" is all namespaces), as far as the
 * access table says. The cluster's RBAC is what decides; this only shapes hints. */
export function isViewer(access: MeAccess | undefined, ns: string): boolean {
  if (!access) return false;
  return access.role === "viewer" || (!access.all && ns !== "" && access.nsRoles?.[ns] === "viewer");
}

const NOT_FOR_VIEWERS: Action[] = [...WRITE_ACTIONS, "restore", "rollback", "values", "shell", "portForward", "debug", "nodeDebug"];

/** Actions left out of the hints for a read-only or non-admin role. The keys still work: the
 * server refuses them, should the access table and the cluster disagree. */
export function deniedActions(access: MeAccess | undefined, ns: string): Action[] {
  if (!access) return [];
  if (isViewer(access, ns)) return NOT_FOR_VIEWERS;
  if (access.role !== "cluster-admin" && !(access.role === "admin" && access.all)) return ["nodeDebug"];
  return [];
}

/** User-facing text for a failed write. */
export function writeErrorText(what: string, e: unknown): string {
  if (e instanceof ApiError) {
    if (e.code === "stepup_required") return `${what} cancelled: it needs a recent two-factor verification`;
    if (e.code === "feature_disabled") return e.message;
    if (e.code === "outcome_unknown") return `${what}: outcome unknown, ${e.message}`;
    if (e.status === 403) return `${what} refused by Kubernetes (403): ${e.message}`;
  }
  return `${what} failed: ${errorText(e)}`;
}

// ---- explicit reveal ----
// A Secret's values are fetched only after a key press for that Secret. The key arms
// the path; the view consumes it. A deep link, reload or history step asks first.
let armed: string | null = null;

export function armReveal(path: string) {
  armed = path;
}

export function takeReveal(path: string): boolean {
  const ok = armed === path;
  armed = null;
  return ok;
}

// A shell likewise starts at once only after a key press or a pick for that
// route; the shell view asks first otherwise. The arm lasts SHELL_ARM_MS: one
// that no shell view consumed (a navigation that never mounted it) must not skip
// the question for a later visit to the same route.
export const SHELL_ARM_MS = 60_000;
let armedShell: { path: string; at: number } | null = null;

export function armShell(path: string) {
  armedShell = { path, at: Date.now() };
}

export function takeShell(path: string): boolean {
  const a = armedShell;
  armedShell = null;
  return a !== null && a.path === path && Date.now() - a.at <= SHELL_ARM_MS;
}

/** A debug session launched from DebugDialog, consumed once when ShellView mounts the /debug route. */
export type DebugLaunch = Omit<DebugMsg, "id" | "cols" | "rows">;
let armedDebug: { path: string; spec: DebugLaunch; at: number } | null = null;

export function armDebug(path: string, spec: DebugLaunch) {
  armedDebug = { path, spec, at: Date.now() };
}

export function takeDebug(path: string): DebugLaunch | null {
  const a = armedDebug;
  armedDebug = null;
  return a !== null && a.path === path && Date.now() - a.at <= SHELL_ARM_MS ? a.spec : null;
}

// ---- decode ----

export function decodeValue(b64: string): string {
  let bytes: Uint8Array;
  try {
    bytes = Uint8Array.from(atob(b64), (c) => c.charCodeAt(0));
  } catch {
    return "<not valid base64>";
  }
  try {
    return new TextDecoder("utf-8", { fatal: true }).decode(bytes);
  } catch {
    return `<binary, ${bytes.length} bytes>`;
  }
}

const PLAIN = /^[^\s'"{}[\]#&*!|>%@`,?:-][^\n#]*$/;

function yamlLine(key: string, v: string): string[] {
  const k = /^[\w.-]+$/.test(key) ? key : JSON.stringify(key);
  if (v.includes("\n")) {
    const body = v.endsWith("\n") ? v.slice(0, -1) : v;
    return [`${k}: |${v.endsWith("\n") ? "" : "-"}`, ...body.split("\n").map((l) => "  " + l)];
  }
  if (v !== "" && PLAIN.test(v) && v.trim() === v && !v.includes(": ") && !v.endsWith(":") && !/^(true|false|null|~|yes|no|on|off|[-+.\d][\d.eE+-]*)$/i.test(v))
    return [`${k}: ${v}`];
  return [`${k}: ${JSON.stringify(v)}`];
}

/** k9s "decode": the Secret's data with every value base64-decoded, as YAML. */
export function decodeSecret(obj: { data?: Record<string, string> | null; type?: string } | null | undefined): string {
  const data = obj?.data ?? {};
  const keys = Object.keys(data).sort();
  if (keys.length === 0) return "# this Secret has no data\n";
  return keys.flatMap((k) => yamlLine(k, decodeValue(data[k] ?? ""))).join("\n") + "\n";
}
