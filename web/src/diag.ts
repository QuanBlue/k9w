// The cluster diagnostic of the header (GET /api/diag, docs/api.md): the types of the report, the
// one-line summary, the question for the assistant, the route of a finding, and the poller. The
// summary and the routes are plain functions; the component is components/Diag.tsx.

import { createEffect, createSignal, on, onCleanup } from "solid-js";
import { ApiError, request } from "./api";
import { isAbortError } from "./apiProblem";
import { ALL_NS, CLUSTER_NS, type Route } from "./router";
import type { Registry } from "./resources";

export type Sev = "ok" | "info" | "warn" | "crit";
export type SectionStatus = "ok" | "no_access" | "timeout" | "error";

export interface DiagObject {
  kind: string;
  namespace?: string;
  name: string;
}

export interface DiagFinding {
  severity: Sev;
  kind: string;
  message: string;
  count?: number;
  object?: DiagObject;
}

export interface DiagSection {
  status: SectionStatus;
  severity: Sev;
  message?: string;
  counts?: Record<string, number>;
  findings: DiagFinding[];
  truncated?: boolean;
}

export interface DiagReport {
  at: string;
  /** "" is all namespaces. */
  namespace: string;
  severity: Sev;
  nodes: DiagSection;
  pods: DiagSection;
  api: DiagSection;
  events: DiagSection;
  latency: { requests: number; p50Ms: number; p95Ms: number; errorPct: number };
}

export type DiagLevel = "ok" | "warn" | "crit" | "na";

export interface DiagLine {
  level: DiagLevel;
  /** "●" healthy, "▲" a problem, "○" not known. */
  icon: string;
  text: string;
  /** Sections the user cannot read or that timed out, as short notes. */
  notes: string[];
}

export const CATEGORIES = ["nodes", "pods", "events", "api"] as const;
export type Category = (typeof CATEGORIES)[number];

export const CATEGORY_TITLE: Record<Category, string> = {
  nodes: "Nodes",
  pods: "Pods",
  events: "Warning events (last 15 min)",
  api: "Control plane and API",
};

const n = (s: DiagSection, k: string) => s.counts?.[k] ?? 0;
const plural = (c: number, one: string, many = one + "s") => `${c} ${c === 1 ? one : many}`;

/** The pod problem kinds, as the line shortens them. */
const POD_LABEL: [string, string][] = [
  ["CrashLoopBackOff", "CrashLoop"],
  ["ImagePullBackOff", "ImagePull"],
  ["OOMKilled", "OOMKilled"],
  ["Pending", "Pending"],
  ["Evicted", "Evicted"],
];

function statusNote(name: Category, s: DiagSection): string {
  return s.status === "no_access" ? `${name}: no access` : s.status === "timeout" ? `${name}: timed out` : `${name}: n/a`;
}

/** The pieces of the line that tell what is wrong, worst first. */
export function problemParts(r: DiagReport): string[] {
  const parts: string[] = [];
  if (r.nodes.status === "ok") {
    if (n(r.nodes, "notReady") > 0) parts.push(`${plural(n(r.nodes, "notReady"), "node")} NotReady`);
    if (n(r.nodes, "pressure") > 0) parts.push(`${plural(n(r.nodes, "pressure"), "node")} under pressure`);
  }
  if (r.pods.status === "ok" && r.pods.severity !== "ok") {
    for (const [kind, label] of POD_LABEL) if (n(r.pods, kind) > 0) parts.push(`${plural(n(r.pods, kind), "pod")} ${label}`);
  }
  if (r.events.status === "ok" && (r.events.severity === "warn" || r.events.severity === "crit")) parts.push(`${plural(n(r.events, "total"), "warning")}/15m`);
  if (r.api.status === "ok" || r.api.status === "timeout") {
    const kinds = new Set(r.api.findings.filter((f) => f.severity === "warn" || f.severity === "crit").map((f) => f.kind));
    if (r.api.status === "timeout") parts.push("API timed out");
    if (kinds.has("APIUnreachable")) parts.push("API unreachable");
    else if (kinds.has("ComponentFailed") || kinds.has("APINotReady")) parts.push("API not ready");
    if (kinds.has("APILatency")) parts.push(`API ${r.latency.p95Ms}ms`);
    if (kinds.has("APIErrors")) parts.push(`API errors ${r.latency.errorPct}%`);
  }
  return parts;
}

/** The status line of the header: "● Healthy", or "▲ 2 nodes NotReady · 5 pods CrashLoop · 12 warnings/15m · API 850ms". */
export function summaryLine(r: DiagReport): DiagLine {
  const notes = CATEGORIES.filter((c) => r[c].status !== "ok").map((c) => statusNote(c, r[c]));
  if (CATEGORIES.every((c) => r[c].status !== "ok")) return { level: "na", icon: "○", text: "Diagnostic n/a", notes };
  if (r.severity === "ok" || r.severity === "info") return { level: "ok", icon: "●", text: "Healthy", notes };
  const parts = problemParts(r);
  // A warning with no wording of its own still shows that something is wrong.
  return { level: r.severity === "crit" ? "crit" : "warn", icon: "▲", text: parts.length ? parts.join(" · ") : "see details", notes };
}

/** "12s", "3m", "2h": how long ago, for "checked 12s ago". */
export function ago(at: string | number, now: number): string {
  const t = typeof at === "number" ? at : Date.parse(at);
  if (Number.isNaN(t)) return "";
  const s = Math.max(0, Math.round((now - t) / 1000));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  return `${Math.floor(s / 3600)}h`;
}

/** The scope the diagnostic is read for: a namespace, or "" for all namespaces and cluster-scoped views. */
export function scopeOf(ns: string): string {
  return ns === ALL_NS || ns === CLUSTER_NS ? "" : ns;
}

// What an object a finding names is called in the registry: [group, resource].
export const KIND_RES: Record<string, [string, string]> = {
  Pod: ["", "pods"],
  Node: ["", "nodes"],
  PersistentVolumeClaim: ["", "persistentvolumeclaims"],
  PersistentVolume: ["", "persistentvolumes"],
  Service: ["", "services"],
  ConfigMap: ["", "configmaps"],
  Deployment: ["apps", "deployments"],
  ReplicaSet: ["apps", "replicasets"],
  StatefulSet: ["apps", "statefulsets"],
  DaemonSet: ["apps", "daemonsets"],
  Job: ["batch", "jobs"],
  CronJob: ["batch", "cronjobs"],
  Ingress: ["networking.k8s.io", "ingresses"],
};
export const CLUSTER_KINDS = new Set(["Node", "PersistentVolume"]);

// ---- The panel's tables: the summary (a row per check) and the findings (a row per finding) ----

export const CHECK_LABEL: Record<Category, string> = {
  nodes: "Nodes",
  pods: "Pods",
  events: "Events (15m)",
  api: "Control plane & API",
};

/** What a section found, in a few words: "41 read, 2 failing". A section that could not be read says why. */
export function resultText(c: Category, s: DiagSection): string {
  if (s.status === "no_access") return "no access";
  if (s.status === "timeout") return "timed out";
  if (s.status !== "ok") return "not available";
  const k = (name: string) => s.counts?.[name] ?? 0;
  switch (c) {
    case "nodes":
      return `${k("total")} total, ${k("notReady")} NotReady, ${k("pressure")} under pressure, ${k("cordoned")} cordoned`;
    case "pods":
      return `${k("total")} read, ${k("failing")} failing`;
    case "events":
      return `${plural(k("total"), "warning")}, ${plural(k("reasons"), "reason")}`;
    case "api":
      return s.counts && s.counts.checks ? `${s.counts.checks - (s.counts.failed ?? 0)}/${s.counts.checks} checks pass` : "";
  }
}

const SHORT_LABEL: Record<Category, string> = { nodes: "Nodes", pods: "Pods", events: "Events", api: "API" };

export interface SummaryRow {
  check: Category;
  label: string;
  level: DiagLevel;
  /** "●" ok, "▲" warning, "✖" critical, "○" not read. */
  icon: string;
  result: string;
  /** Which list "open" goes to: false for the control plane, which has none. */
  canOpen: boolean;
}

const LEVEL_ICON: Record<DiagLevel, string> = { ok: "●", warn: "▲", crit: "✖", na: "○" };
const SEV_ICON: Record<Sev, string> = { ok: "●", info: "·", warn: "▲", crit: "✖" };
export const sevIcon = (s: Sev): string => SEV_ICON[s];

/** One row per check, in the order of CATEGORIES. */
export function summaryRows(r: DiagReport): SummaryRow[] {
  return CATEGORIES.map((c) => {
    const s = r[c];
    const level: DiagLevel = s.status !== "ok" ? "na" : s.severity === "crit" ? "crit" : s.severity === "warn" ? "warn" : "ok";
    return { check: c, label: CHECK_LABEL[c], level, icon: LEVEL_ICON[level], result: resultText(c, s), canOpen: c !== "api" && s.status === "ok" };
  });
}

export interface FindingRow {
  key: string;
  severity: Sev;
  icon: string;
  check: Category;
  checkLabel: string;
  reason: string;
  namespace: string;
  name: string;
  /** "×3", or "" for one. */
  count: string;
  message: string;
  object?: DiagObject;
}

const SEV_RANK: Record<Sev, number> = { crit: 0, warn: 1, info: 2, ok: 3 };

/** Every finding of every check that could be read, worst first (critical, warning, information), then by check. */
export function findingRows(r: DiagReport): FindingRow[] {
  const rows: FindingRow[] = [];
  for (const c of CATEGORIES) {
    const s = r[c];
    if (s.status !== "ok") continue;
    s.findings.forEach((f, i) => {
      if (f.severity === "ok") return;
      rows.push({
        key: `${c}|${f.kind}|${f.object?.namespace ?? ""}|${f.object?.name ?? ""}|${i}`,
        severity: f.severity,
        icon: SEV_ICON[f.severity],
        check: c,
        checkLabel: SHORT_LABEL[c],
        reason: f.kind,
        namespace: f.object?.namespace ?? "",
        name: f.object?.name ?? "",
        count: f.count && f.count > 1 ? `×${f.count}` : "",
        // An event's message starts with "Kind/name: ", which the columns already show.
        message: c === "events" && f.object ? f.message.replace(/^[^:]*: /, "") : f.message,
        object: f.object,
      });
    });
  }
  return rows.sort((a, b) => SEV_RANK[a.severity] - SEV_RANK[b.severity] || CATEGORIES.indexOf(a.check) - CATEGORIES.indexOf(b.check));
}

/** Column widths in characters: the longest of the header and the cells, plus a gap, at most cap. */
export function columnWidths(header: string[], cells: string[][], caps: number[], gap = 2): number[] {
  return header.map((h, i) => {
    const longest = Math.max(h.length, ...cells.map((row) => (row[i] ?? "").length));
    return Math.min(longest, caps[i] ?? Infinity) + gap;
  });
}

/** The route of the object of a finding (its describe view), or null when k9w has no view of that kind. */
export function objectRoute(o: DiagObject, reg: Pick<Registry, "byGroupResource">): Route | null {
  const gr = KIND_RES[o.kind];
  if (!gr) return null;
  const res = reg.byGroupResource(gr[0], gr[1]);
  if (!res) return null;
  const clusterScoped = CLUSTER_KINDS.has(o.kind) || !res.namespaced;
  if (!clusterScoped && !o.namespace) return null;
  return { ns: clusterScoped ? CLUSTER_NS : o.namespace!, resource: res.urlName, name: o.name, view: "describe" };
}

/** The list of a category, for the "open the list" links: pods and events of the scope, the nodes. */
export function listRoute(c: Category, scope: string, reg: Pick<Registry, "byGroupResource">): Route | null {
  const [g, r] = c === "nodes" ? ["", "nodes"] : c === "pods" ? ["", "pods"] : c === "events" ? ["", "events"] : ["", ""];
  if (!r) return null;
  const res = reg.byGroupResource(g, r);
  if (!res) return null;
  return { ns: c === "nodes" ? CLUSTER_NS : scope === "" ? ALL_NS : scope, resource: res.urlName };
}

/** The question the "Ask the assistant" button puts in the input: the line, then each finding. */
export function askText(r: DiagReport, maxFindings = 14): string {
  const line = summaryLine(r);
  const lines = [
    `The k9w cluster diagnostic (${r.namespace ? `namespace ${r.namespace}` : "all namespaces"}) says: ${line.icon === "●" ? "Healthy" : line.text}.`,
  ];
  const items: string[] = [];
  for (const c of CATEGORIES) {
    const s = r[c];
    if (s.status !== "ok") {
      items.push(`- ${CATEGORY_TITLE[c]}: ${statusNote(c, s).replace(/^\w+: /, "")}`);
      continue;
    }
    for (const f of s.findings) {
      if (f.severity === "ok") continue;
      const who = f.object ? `${f.object.kind} ${f.object.namespace ? f.object.namespace + "/" : ""}${f.object.name}` : "";
      items.push(`- [${f.severity}] ${f.kind}${f.count && f.count > 1 ? ` x${f.count}` : ""}${who ? ` (${who})` : ""}: ${f.message}`);
    }
  }
  if (items.length) lines.push("Findings:", ...items.slice(0, maxFindings), ...(items.length > maxFindings ? [`- ... and ${items.length - maxFindings} more`] : []));
  lines.push(r.severity === "ok" || r.severity === "info" ? "Is there anything I should look at in this cluster?" : "What is going wrong, and what should I check first? Use read-only checks.");
  return lines.join("\n");
}

/** How often the report is read again while the page is visible. The server shares one report for 15 s. */
export const POLL_MS = 30_000;

export interface DiagStore {
  report(): DiagReport | null;
  /** The last read failed (offline, 403 protected namespace...); report() is the last good one, if any. */
  failed(): boolean;
  /** Reads now (the panel was opened or refreshed). */
  refresh(): void;
}

/**
 * Keeps the report of a scope up to date: read on start and when the scope changes, every POLL_MS while
 * the page is visible, and when it becomes visible again. Reads are background calls: they do not
 * keep the login alive. An answer for a scope that is no longer wanted is dropped.
 */
export function createDiag(scope: () => string, cluster: () => string | undefined = () => undefined): DiagStore {
  const [report, setReport] = createSignal<DiagReport | null>(null);
  const [failed, setFailed] = createSignal(false);
  let seq = 0;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let ctrl: AbortController | undefined;
  let last = 0;

  async function read() {
    clearTimeout(timer);
    ctrl?.abort();
    const my = ++seq;
    const ns = scope();
    const c = new AbortController();
    ctrl = c;
    try {
      const r = await request<DiagReport>(`/api/diag${ns ? `?ns=${encodeURIComponent(ns)}` : ""}`, { background: true, signal: c.signal });
      if (my !== seq) return;
      setReport(r);
      setFailed(false);
      last = Date.now();
    } catch (e) {
      if (my !== seq || isAbortError(e)) return;
      if (e instanceof ApiError && e.status === 403 && e.code === "namespace_protected") setReport(null);
      setFailed(true);
    } finally {
      if (ctrl === c) ctrl = undefined;
    }
    if (my === seq) schedule();
  }
  function schedule() {
    clearTimeout(timer);
    timer = setTimeout(() => (document.visibilityState === "visible" ? void read() : schedule()), POLL_MS);
  }

  // A new scope (namespace or cluster) is read at once, after the navigation settles.
  createEffect(
    on([scope, cluster], () => {
      ctrl?.abort();
      const t = setTimeout(() => void read(), 250);
      onCleanup(() => clearTimeout(t));
    }),
  );
  const onVisible = () => {
    if (document.visibilityState === "hidden") {
      ctrl?.abort();
      return;
    }
    if (Date.now() - last > POLL_MS / 2) void read();
  };
  document.addEventListener("visibilitychange", onVisible);
  onCleanup(() => {
    seq++;
    ctrl?.abort();
    clearTimeout(timer);
    document.removeEventListener("visibilitychange", onVisible);
  });
  return { report, failed, refresh: () => void read() };
}

/** The logo's class: red when the cluster is unreachable or the diagnostic has critical findings, else "" (warnings included). */
export function logoState(status: string | undefined, diag: DiagReport | null): string {
  if (status === "unreachable") return "logo-crit";
  if (!diag) return "";
  // Only real trouble colours it: warnings (a crashing pod, a pending PVC) are everyday and leave it alone.
  return summaryLine(diag).level === "crit" ? "logo-crit" : "";
}
