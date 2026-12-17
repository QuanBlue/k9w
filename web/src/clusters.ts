// The cluster pieces that need no DOM: table rows of the admin section, the form's request
// body and checks, and the filter of the picker. Credentials never come back from the API, so
// nothing here has one except the form being typed.

import type { AdminCluster, ClusterBody, ClusterInfo, ClusterTest } from "./api";
import { accessCell, rbacCell } from "./access";
import { DEFAULT_CLUSTER, isClusterId } from "./cluster";
import type { ClusterEditTabId } from "./components/clusterEdit";
import type { ClusterAlertSummary } from "./views/alerts/api";
import type { Col, Row } from "./ws/protocol";

export interface ClusterEditPreset {
  clusterId: string;
  tab: ClusterEditTabId;
}

let pendingClusterEdit: ClusterEditPreset | null = null;

/** Queues a cluster + tab for ClustersView to open automatically once clusters finish loading. */
export function presetClusterEdit(p: ClusterEditPreset): void {
  pendingClusterEdit = p;
}

/** Takes and clears the pending cluster-edit jump target, if any. */
export function takeClusterEditPreset(): ClusterEditPreset | null {
  const p = pendingClusterEdit;
  pendingClusterEdit = null;
  return p;
}

// AUTH, ACCESS and UPDATED are the wide columns (w): the monitor's columns need the room. MODE says
// how k9w serves the cluster: by impersonation, or with the kubeconfig's shared identity.
export const CLUSTER_COLS: Col[] = ["ID", "NAME", "MARK", "SERVER", "AUTH", "MODE", "STATUS", "VERSION", "NODES", "CPU", "MEM", "LATENCY", "ACCESS", "RBAC", "ALERTS", "UPDATED", "LAST ERROR"].map((name) => ({
  name,
  priority: name === "AUTH" || name === "ACCESS" || name === "UPDATED" ? 1 : 0,
}));

/** "3m", "5h", "2d" since an RFC 3339 time; "-" when unknown. */
export function ago(iso: string | undefined, now = Date.now()): string {
  const t = iso ? Date.parse(iso) : NaN;
  if (Number.isNaN(t)) return "-";
  const s = Math.max(0, Math.round((now - t) / 1000));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 86400) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

export const authText = (c: AdminCluster): string => {
  if (c.primary) return "kubeconfig";
  if (c.fromKubeconfig) return c.authKind === "clientCert" ? "kubeconfig (cert)" : "kubeconfig (token)";
  return c.authKind === "clientCert" ? "client cert" : c.authKind === "token" ? "token" : "-";
};

/** NODES cell: "ready/total", "-" before the first check or when the nodes cannot be listed. */
export const nodesText = (c: AdminCluster): string => (c.nodesTotal === undefined ? "-" : `${c.nodesReady ?? 0}/${c.nodesTotal}`);

/** CPU and MEM cells: a percentage, "-" without metrics. */
export const pctText = (p: number | undefined): string => (p === undefined ? "-" : `${Math.round(p)}%`);

/** LATENCY cell: milliseconds of the last probe, "-" before the first one. */
export const latencyText = (c: AdminCluster): string => (c.checkedAt === undefined ? "-" : `${c.latencyMs ?? 0}ms`);

/** LAST ERROR cell: the first line, cut to a short text; the full text is in the detail line. */
export function errorText(c: AdminCluster, max = 48, now = Date.now()): string {
  const e = (c.lastError ?? "").split("\n")[0]!.trim();
  if (e === "" || errorStale(c, now)) return "-";
  return e.length > max ? `${e.slice(0, max - 1)}…` : e;
}

/** True when the cluster has answered since its last error: the error is history, not the state. */
export function errorRecovered(c: AdminCluster | undefined): boolean {
  if (!c?.lastError || !c.lastErrorAt || !c.checkedAt || c.status !== "ok") return false;
  return Date.parse(c.checkedAt) > Date.parse(c.lastErrorAt);
}

/** How long a past error stays shown once the cluster answers again. */
export const STALE_ERROR_MS = 10 * 60_000;

/** True when the cluster answers again and its last error is older than STALE_ERROR_MS: no longer shown. */
export function errorStale(c: AdminCluster | undefined, now = Date.now()): boolean {
  return errorRecovered(c) && now - Date.parse(c!.lastErrorAt!) >= STALE_ERROR_MS;
}

/** The detail line of a hovered or selected row: the full last error with its age, said to be
 * past when the cluster has answered since; hidden once that error is stale. */
export function errorDetail(c: AdminCluster | undefined, now = Date.now()): string {
  if (!c || !c.lastError || errorStale(c, now)) return "";
  const at = c.lastErrorAt ? ` (${ago(c.lastErrorAt, now)} ago)` : "";
  if (errorRecovered(c)) return `${c.id}: reachable again; the last error was${at}: ${c.lastError}`;
  return `${c.id}: ${c.lastError}${at}`;
}

/** The MODE cell: "impersonation", "shared identity" (the kubeconfig may not impersonate), "-" before the first reading. */
export const modeText = (c: Pick<AdminCluster, "mode" | "primary">): string =>
  c.mode === "shared" ? SHARED_IDENTITY : c.mode === "impersonation" || c.primary ? "impersonation" : "-";

export const SHARED_IDENTITY = "shared identity";

/** What shared-identity mode means for the cluster's audit log, said wherever the mode is shown. */
export const SHARED_AUDIT_NOTE =
  "every k9w user calls the cluster as the kubeconfig's own identity, so the cluster's Kubernetes audit log shows only the kubeconfig's name; per-user attribution is k9w's audit log. k9w enforces each user's role itself.";

/** The ID cell: marks primary and config-managed clusters. */
export const idText = (c: ClusterInfo & { managed?: boolean }): string =>
  c.primary ? `${c.id} (primary)` : c.managed ? `${c.id} (config)` : c.id;

/** The MARK cell: the label an administrator gave the cluster, else its colour; "" without a mark. */
export const markText = (c: Pick<ClusterInfo, "label" | "color">): string => c.label || c.color || "";

function mmErrLabel(state: string | undefined): string {
  if (!state || state === "ok" || state === "off") return "";
  return state === "error" ? "err (mm)" : `err (mm ${state})`;
}

/** ALERTS cell: short alert status for the cluster (Telegram and/or Mattermost-compatible), "-" when unavailable. */
export function alertCell(a: ClusterAlertSummary | undefined): string {
  if (!a) return "-";
  if (!a.enabled) return "off";
  if (a.channels) {
    if (a.channels.length === 0) return "on (no channels)";
    const enabled = a.channels.filter((c) => c.enabled);
    if (enabled.length === 0) return "on (channels off)";
    if (enabled.length === 1) {
      const ch = enabled[0]!;
      if (ch.type === "mattermost") {
        const err = mmErrLabel(ch.state);
        if (err) return err;
        if (ch.state === "off") return "on (mm off)";
        if (!ch.ready) return "on (no mm)";
        return ch.botName ? `on · mm @${ch.botName}` : "on · mm";
      }
      if (ch.lastError) return "err";
      if (!ch.ready) return ch.tokenSet ? "on (unlinked)" : "on (no bot)";
      return "on";
    }
    const tg = enabled.filter((c) => c.type === "telegram");
    const mm = enabled.filter((c) => c.type === "mattermost");
    const readyCount = enabled.filter((c) => c.ready).length;
    const anyBad = enabled.some((c) => Boolean(c.lastError) || (c.type === "mattermost" && Boolean(mmErrLabel(c.state))));
    if (anyBad && readyCount === 0) return "err";
    if (readyCount === 0) {
      if (tg.length > 0 && mm.length === 0 && tg.every((c) => c.tokenSet === false)) return "on (no bot)";
      return "on (unlinked)";
    }
    if (tg.length === 1 && mm.length === 1) {
      const mmTag = mm[0]!.botName ? `mm @${mm[0]!.botName}` : "mm";
      return anyBad ? `err (${enabled.length} ch)` : `on · tg+${mmTag}`;
    }
    if (tg.length > 1 && mm.length === 0) return `on · ${tg.length} tg`;
    if (mm.length > 1 && tg.length === 0) return `on · ${mm.length} mm`;
    return `on · ${enabled.length} ch`;
  }
  const del = a.delivery === "telegram" || a.delivery === "mattermost" || a.delivery === "both" ? a.delivery : "";
  const mmTag = a.mmBotName ? `mm @${a.mmBotName}` : "mm";
  const mmErr = a.mmConfigured ? mmErrLabel(a.mmState) : "";

  if (del === "mattermost" || (del === "" && !a.tokenSet && a.mmConfigured)) {
    if (!a.mmConfigured) return "on (no mm)";
    if (mmErr) return mmErr;
    if (a.mmState === "off") return "on (mm off)";
    return `on · ${mmTag}`;
  }
  if (del === "both") {
    const tgErr = a.tokenSet && Boolean(a.lastError);
    if (tgErr && mmErr) return "err";
    if (mmErr) return mmErr;
    if (tgErr) return "err";
    if (!a.tokenSet && !a.mmConfigured) return "on (no bot)";
    if (!a.mmConfigured) return "on (no mm)";
    if (!a.tokenSet) return "on (no tg bot)";
    if (!a.linked) return "on (tg unlinked)";
    if (a.mmState === "off") return "on (mm off)";
    return `on · tg+${mmTag}`;
  }
  if (!a.tokenSet) return "on (no bot)";
  if (a.lastError) return "err";
  if (!a.linked) return "on (unlinked)";
  if (a.mmConfigured) {
    if (mmErr) return mmErr;
    return `on · ${mmTag}`;
  }
  return "on";
}

/** CSS class of an ALERTS cell: green when ok, red when off/err, warn when incomplete, dim when "-". */
export function alertClass(text: string): string | undefined {
  if (text === "on" || text.startsWith("on · ")) return "cl-ok";
  if (text === "off" || text === "err" || text.startsWith("err ")) return "cl-bad";
  if (text.startsWith("on (")) return "cl-warnc";
  if (text === "-") return "cl-dim";
  return undefined;
}

/** Table rows; the row name is the cluster id. */
export function clusterRows(cs: readonly AdminCluster[], now = Date.now(), alerts?: ReadonlyMap<string, ClusterAlertSummary>): Row[] {
  return cs.map((c) => ({
    uid: c.id,
    ns: "",
    name: c.id,
    cells: [
      idText(c),
      c.displayName,
      markText(c),
      c.server,
      authText(c),
      modeText(c),
      c.status,
      c.version ?? "-",
      nodesText(c),
      pctText(c.cpuPct),
      pctText(c.memPct),
      latencyText(c),
      accessCell(c),
      rbacCell(c),
      alertCell(alerts?.get(c.id)),
      c.primary || !c.updatedAt || c.updatedAt.startsWith("0001-") ? "-" : ago(c.updatedAt, now),
      errorText(c),
    ],
  }));
}

/** CSS class of a MODE cell: shared identity is a warning. */
export const modeClass = (text: string): string | undefined => (text === SHARED_IDENTITY ? "cl-warnc" : undefined);

/** CSS class of an RBAC cell: out of date is a warning, n/a is dim. */
export const rbacClass = (text: string): string | undefined => (text === "out of date" ? "cl-warnc" : text === "n/a" ? "cl-dim" : undefined);

/** CSS class of a STATUS cell. */
export function statusClass(text: string): string | undefined {
  return text === "ok" ? "cl-ok" : text === "unreachable" ? "cl-bad" : text === "unknown" ? "cl-dim" : undefined;
}

/** What the header and the picker show for a status: "unknown" only means the first check has not finished. */
export function statusLabel(status: string): string {
  return status === "unknown" ? "checking…" : status;
}

/** True when the letters of q appear in text in order. */
function fuzzy(text: string, q: string): boolean {
  const n = text.toLowerCase();
  let at = 0;
  for (const c of q.toLowerCase().replace(/\s+/g, "")) {
    at = n.indexOf(c, at);
    if (at < 0) return false;
    at++;
  }
  return true;
}

/** The picker's filter: the id, the display name, the label or the server. */
export function matchClusters(list: readonly ClusterInfo[], q: string): ClusterInfo[] {
  if (q.trim() === "") return [...list];
  return list.filter((c) => fuzzy(c.id, q) || fuzzy(c.displayName, q) || fuzzy(c.label ?? "", q) || fuzzy(c.server, q));
}

// ---- the label and colour of the header ----

/** The colours a cluster may have ("" none); the server accepts no other. */
export const LOOK_COLORS = ["", "red", "orange", "yellow", "lime", "green", "teal", "cyan", "blue", "indigo", "purple", "magenta", "pink", "brown", "gray"] as const;

export interface Look {
  label: string;
  color: string;
}

/** What the server would refuse in a label, or "". */
export const labelProblem = (label: string): string =>
  /^[A-Za-z0-9._ -]{0,16}$/.test(label) ? "" : "at most 16 of the characters A-Z, a-z, 0-9, space, '.', '_' and '-'";

/** The window event Admin > Clusters sends after a change, so the header and the picker read the clusters again at once. */
export const CLUSTERS_CHANGED = "k9w:clusters-changed";

/** Tells the rest of the page that the clusters changed (label, colour, name, added, deleted). */
export const notifyClustersChanged = (): void => {
  window.dispatchEvent(new Event(CLUSTERS_CHANGED));
};

/** The class of a colour name; a name this page does not know gives none. */
export const lookClass = (color: string | undefined): string => (color && (LOOK_COLORS as readonly string[]).includes(color) ? `look-${color}` : "");

// ---- the add / edit form ----

export type AuthMode = "kubeconfig" | "token" | "clientCert";

export interface ClusterForm {
  id: string;
  displayName: string;
  mode: AuthMode;
  kubeconfig: string;
  context: string;
  server: string;
  caData: string;
  token: string;
  clientCert: string;
  clientKey: string;
  insecure: boolean;
  /** The label and colour of the header and the picker. */
  label: string;
  color: string;
}

export const emptyForm = (): ClusterForm => ({
  id: "",
  displayName: "",
  mode: "kubeconfig",
  kubeconfig: "",
  context: "",
  server: "",
  caData: "",
  token: "",
  clientCert: "",
  clientKey: "",
  insecure: false,
  label: "",
  color: "",
});

/** The form of an existing cluster: no credential, the server and the groups it has. */
export function formOf(c: AdminCluster): ClusterForm {
  return {
    ...emptyForm(),
    id: c.id,
    displayName: c.displayName,
    mode: c.fromKubeconfig ? "kubeconfig" : c.authKind === "clientCert" ? "clientCert" : "token",
    server: c.server,
    insecure: !!c.insecure,
    label: c.label ?? "",
    color: c.color ?? "",
  };
}

const trim = (s: string) => s.trim();

/**
 * The request body. On an add (`edit` false) it carries the credentials of the chosen mode. On an
 * update, a credential field that is empty is left out: the server keeps the stored one. The label
 * and colour are sent when they differ from those of `orig` (the cluster being edited), "" included.
 */
export function clusterBody(f: ClusterForm, edit: boolean, force = false, orig?: Partial<Look>): ClusterBody {
  // The access table is not part of this form (it has its own dialog): an update must not send it.
  const b: ClusterBody = { insecure: f.insecure };
  if (!edit) b.id = trim(f.id);
  if (trim(f.label) !== (orig?.label ?? "")) b.label = trim(f.label);
  if (f.color !== (orig?.color ?? "")) b.color = f.color;
  if (trim(f.displayName) !== "") b.displayName = trim(f.displayName);
  const put = (k: "context" | "server" | "caData" | "token" | "clientCert" | "clientKey", v: string, always = false) => {
    if (always || trim(v) !== "") b[k] = trim(v);
  };
  switch (f.mode) {
    case "kubeconfig":
      // A context only goes with a kubeconfig: on an update without a new one, nothing is sent.
      if (trim(f.kubeconfig) !== "") {
        b.kubeconfig = f.kubeconfig;
        put("context", f.context);
      }
      break;
    case "token":
      put("server", f.server, !edit);
      put("caData", f.caData);
      put("token", f.token);
      break;
    case "clientCert":
      put("server", f.server, !edit);
      put("caData", f.caData);
      put("clientCert", f.clientCert);
      put("clientKey", f.clientKey);
      break;
  }
  if (force) b.force = true;
  return b;
}

/** The fields of the form, as the API names them in "field: message". */
export type FormField = "id" | "displayName" | "kubeconfig" | "context" | "server" | "caData" | "token" | "clientCert" | "clientKey" | "access" | "insecure" | "auth" | "label" | "color";

const FIELDS: readonly string[] = ["id", "displayName", "kubeconfig", "context", "server", "caData", "token", "clientCert", "clientKey", "access", "insecure", "auth", "label", "color"];

/** An invalid_cluster message is "<field>: <text>": which field it is about, and the text. */
export function splitFieldError(message: string): { field: FormField | null; text: string } {
  const m = /^([A-Za-z]+): ([\s\S]*)$/.exec(message.trim());
  if (m && FIELDS.includes(m[1]!)) return { field: m[1] as FormField, text: m[2]! };
  return { field: null, text: message };
}

/** True when the form points the stored credential at a different endpoint or trust. */
export function endpointChanged(f: ClusterForm, orig: AdminCluster): boolean {
  return trim(f.server) !== orig.server || f.insecure !== !!orig.insecure || trim(f.caData) !== "";
}

/** What is wrong with the form before it is sent: field -> message. Only what the server would refuse for sure. */
export function formProblems(f: ClusterForm, edit: boolean, orig?: AdminCluster): Partial<Record<FormField, string>> {
  const p: Partial<Record<FormField, string>> = {};
  const id = trim(f.id);
  if (!edit) {
    if (id === "") p.id = "an id is required";
    else if (id === DEFAULT_CLUSTER) p.id = `"${DEFAULT_CLUSTER}" is reserved for the primary cluster`;
    else if (!isClusterId(id)) p.id = "lowercase letters, digits and '-', at most 40 characters";
  }
  if (f.displayName.length > 64) p.displayName = "at most 64 characters";
  const label = labelProblem(trim(f.label));
  if (label) p.label = label;
  if (!edit) {
    if (f.mode === "kubeconfig" && trim(f.kubeconfig) === "") p.kubeconfig = "paste the kubeconfig";
    if (f.mode !== "kubeconfig" && trim(f.server) === "") p.server = "the API server URL is required";
    if (f.mode === "token" && trim(f.token) === "") p.token = "a token is required";
    if (f.mode === "clientCert") {
      if (trim(f.clientCert) === "") p.clientCert = "the client certificate is required";
      if (trim(f.clientKey) === "") p.clientKey = "the client key is required";
    }
  } else if (f.mode === "clientCert" && (trim(f.clientCert) === "") !== (trim(f.clientKey) === "")) {
    p.clientCert = "give both the certificate and the key, or neither";
  }
  // The stored credential is never sent to another endpoint: a new server, a toggled
  // "insecure" or a new CA needs the credential typed again (the server enforces it too).
  if (edit && orig && f.mode !== "kubeconfig" && endpointChanged(f, orig)) {
    if (f.mode === "token" && trim(f.token) === "") p.token = "the server, CA or TLS check changed: enter the token again";
    if (f.mode === "clientCert" && trim(f.clientCert) === "") p.clientCert = "the server, CA or TLS check changed: enter the certificate and key again";
  }
  return p;
}

/** One line for a connection test result: "ok v1.34.0, can impersonate users and groups". */
export function testSummary(t: Pick<ClusterTest, "ok" | "version" | "canImpersonate" | "impersonatesAnyUser" | "error" | "mode" | "ceiling">): string {
  if (!t.ok) return `failed: ${t.error ?? "no answer"}`;
  if (t.mode === "shared") return `ok${t.version ? ` ${t.version}` : ""}, ${SHARED_IDENTITY}: ${ceilingText(t.ceiling)}`;
  return `ok${t.version ? ` ${t.version}` : ""}, ${t.canImpersonate ? "can impersonate users and groups" : "CANNOT impersonate"}${t.impersonatesAnyUser ? "; may impersonate ANY user (too wide: limit users/impersonate to k9w's own)" : ""}`;
}

/** The ceiling in a few words: "up to editor in team-a, viewer in team-b; 1 namespace hidden". */
export function ceilingText(c: ClusterTest["ceiling"]): string {
  if (!c) return "the kubeconfig's rights are not known";
  if (!c.known) return `the kubeconfig's rights could not be read${c.error ? ` (${c.error})` : ""}: nobody has access`;
  const parts: string[] = [];
  if (c.wide !== "none") parts.push(`${c.wide} on all namespaces`);
  const byRole = new Map<string, string[]>();
  for (const n of c.namespaces) byRole.set(n.max, [...(byRole.get(n.max) ?? []), n.name]);
  for (const role of ["admin", "editor", "viewer"]) {
    const ns = byRole.get(role);
    // A namespace role the role on all namespaces already covers is not repeated.
    if (ns && (WIDE_RANK[c.wide] ?? 0) < (NS_RANK[role] ?? 0)) parts.push(`${role} in ${ns.join(", ")}`);
  }
  let out = parts.length > 0 ? `up to ${parts.join(", ")}` : "no role can be given";
  if (c.hidden > 0) out += `; ${c.hidden} namespace${c.hidden === 1 ? "" : "s"} hidden`;
  return out;
}

/** The ceiling on all namespaces ("admin" there is everything), and in one namespace, in comparable ranks. */
const WIDE_RANK: Record<string, number> = { viewer: 1, editor: 2, "cluster-admin": 4, admin: 5 };
const NS_RANK: Record<string, number> = { viewer: 1, editor: 2, admin: 3 };
