// The cluster overview (GET /api/overview, docs/api.md), the page k9w opens on: the types of the
// report, its four blocks as rows, the filter of a block, and where Enter and "d" go. Plain
// functions, tested without a page; the view is views/OverviewView.tsx (its own chunk).

import { request } from "./api";
import { CLUSTER_KINDS, KIND_RES } from "./diag";
import { matches, parseFilter } from "./filter";
import type { Registry } from "./resources";
import { CLUSTER_NS, type Route } from "./router";

export type OvSev = "warn" | "crit";

export interface OvItem {
  severity: OvSev;
  kind: string;
  namespace?: string;
  name: string;
  reason: string;
  message: string;
  since: string;
}

export interface OvNamespace {
  name: string;
  pods: number;
  failing: number;
  workloads: number;
  /** Millicores and bytes; absent without metrics. */
  cpu?: number;
  mem?: number;
}

export interface OvAmount {
  used: number;
  alloc: number;
}

export interface OvHealth {
  severity: "ok" | "info" | "warn" | "crit";
  /** Per part of the diagnostic: its severity, or why it was not read. */
  sections: Record<string, string>;
  failingPods: number;
}

export interface OvCluster {
  version?: string;
  nodes: number;
  ready: number;
  cordoned: number;
  truncated?: boolean;
  cpu?: OvAmount;
  mem?: OvAmount;
  metricsNote?: string;
  health?: OvHealth;
}

export interface OvObject {
  kind: string;
  namespace?: string;
  name: string;
}

export interface OvEventGroup {
  reason: string;
  count: number;
  occurrences: number;
  newest: string;
  object?: OvObject;
  message: string;
}

export interface OvChange {
  kind: string;
  namespace: string;
  name: string;
  what: string;
  by?: string;
  at: string;
}

export interface OverviewReport {
  at: string;
  /** Counted over the user's namespaces only. */
  limited: boolean;
  attention: OvItem[];
  attentionTruncated?: boolean;
  namespaces: OvNamespace[];
  namespacesTruncated?: boolean;
  /** Absent: the user may not read the nodes. */
  cluster?: OvCluster;
  events: OvEventGroup[];
  changes: OvChange[];
  notes: string[];
}

/** Background: a refresh is not the person's own action (it does not keep the session awake). */
export function getOverview(): Promise<OverviewReport> {
  return request<OverviewReport>("/api/overview", { background: true });
}

/** How often the report is read again while the page is visible. The server shares one for 8 s. */
export const REFRESH_MS = 10_000;

export const BLOCKS = [
  { id: "attention", title: "Needs attention" },
  { id: "namespaces", title: "Namespaces" },
  { id: "cluster", title: "Cluster & nodes" },
  { id: "events", title: "Warning events & changes" },
] as const;
export type BlockId = (typeof BLOCKS)[number]["id"];

/** What Enter (and "d") act on. */
export type Target =
  | { to: "object"; object: OvObject }
  | { to: "namespace"; ns: string }
  | { to: "nodes" }
  | { to: "diag" };

export type Level = "ok" | "warn" | "crit" | "dim";

export interface OvRow {
  key: string;
  level: Level;
  cells: string[];
  /** A sub-heading inside a block (block 4: events, then changes): not a row the cursor stops on. */
  heading?: boolean;
  target?: Target;
}

export interface BlockData {
  id: BlockId;
  header: string[];
  /** Columns aligned right (numbers). */
  num?: number[];
  rows: OvRow[];
  /** Said when there are no rows. */
  empty: string;
  /** The block is not shown (the cluster block of a user who may not read the nodes). */
  hidden?: boolean;
}

/** "45s", "12m", "3h", "4d". */
export function age(at: string, now: number): string {
  const t = Date.parse(at);
  if (Number.isNaN(t)) return "";
  const s = Math.max(0, Math.round((now - t) / 1000));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.floor(s / 60)}m`;
  if (s < 48 * 3600) return `${Math.floor(s / 3600)}h`;
  return `${Math.floor(s / 86400)}d`;
}

/** Millicores as kubectl top shows them: "250m", "1.5" (cores). */
export function cpuText(m: number): string {
  if (m < 1000) return `${Math.round(m)}m`;
  const c = m / 1000;
  return c < 10 ? `${c.toFixed(1).replace(/\.0$/, "")}` : `${Math.round(c)}`;
}

/** Bytes in binary units: "512Mi", "1.2Gi". */
export function memText(b: number): string {
  const mi = b / (1 << 20);
  if (mi < 1024) return `${Math.round(mi)}Mi`;
  const gi = mi / 1024;
  return `${gi < 10 ? gi.toFixed(1).replace(/\.0$/, "") : Math.round(gi)}Gi`;
}

export function percent(a: OvAmount): number {
  return a.alloc > 0 ? Math.round((a.used / a.alloc) * 100) : 0;
}

const objName = (o: { namespace?: string; name: string }) => (o.namespace ? `${o.namespace}/${o.name}` : o.name);

function attention(r: OverviewReport, now: number): BlockData {
  const rows: OvRow[] = r.attention.map((it) => ({
    key: `${it.kind}|${it.namespace ?? ""}|${it.name}|${it.reason}`,
    level: it.severity === "crit" ? "crit" : "warn",
    cells: [it.kind, objName(it), it.reason, age(it.since, now), it.message],
    target: { to: "object", object: { kind: it.kind, namespace: it.namespace, name: it.name } },
  }));
  return { id: "attention", header: ["KIND", "NAMESPACE/NAME", "REASON", "AGE", "MESSAGE"], num: [3], rows, empty: r.limited ? "Nothing needs attention in your namespaces." : "Nothing needs attention." };
}

function namespaces(r: OverviewReport): BlockData {
  const rows: OvRow[] = r.namespaces.map((n) => ({
    key: n.name,
    level: n.failing > 0 ? "crit" : n.pods === 0 && n.workloads === 0 ? "dim" : "ok",
    cells: [n.name, String(n.pods), String(n.failing), String(n.workloads), n.cpu === undefined ? "n/a" : cpuText(n.cpu), n.mem === undefined ? "n/a" : memText(n.mem)],
    target: { to: "namespace", ns: n.name },
  }));
  return { id: "namespaces", header: ["NAMESPACE", "PODS", "FAILING", "WORKLOADS", "CPU", "MEM"], num: [1, 2, 3, 4, 5], rows, empty: "No namespace to show." };
}

function usage(a: OvAmount | undefined, text: (n: number) => string, unit: string, note: string | undefined): [string, Level] {
  if (!a) return [`n/a${note ? ` (${note})` : ""}`, "dim"];
  const p = percent(a);
  return [`${text(a.used)} of ${text(a.alloc)}${unit} (${p}%)`, p >= 90 ? "crit" : p >= 75 ? "warn" : "ok"];
}

const HEALTH_PARTS = ["nodes", "pods", "events", "api"];

/** The health line: "warn: pods warn (3 failing), events warn". */
export function healthText(h: OvHealth): string {
  const bad = HEALTH_PARTS.filter((p) => h.sections[p] && h.sections[p] !== "ok" && h.sections[p] !== "info").map((p) => {
    const s = h.sections[p]!;
    const label = s === "no_access" ? "no access" : s === "timeout" ? "timed out" : s === "error" ? "n/a" : s;
    return `${p} ${label}${p === "pods" && h.failingPods > 0 ? ` (${h.failingPods} failing)` : ""}`;
  });
  const sev = h.severity === "info" ? "ok" : h.severity;
  return bad.length ? `${sev}: ${bad.join(", ")}` : sev === "ok" ? "healthy" : sev;
}

function cluster(r: OverviewReport): BlockData {
  const c = r.cluster;
  if (!c) return { id: "cluster", header: ["", ""], rows: [], empty: "", hidden: true };
  const nodesLevel: Level = c.ready < c.nodes ? "crit" : c.cordoned > 0 ? "warn" : "ok";
  const [cpu, cpuLevel] = usage(c.cpu, cpuText, " cores", c.metricsNote);
  const [mem, memLevel] = usage(c.mem, memText, "", c.metricsNote);
  const rows: OvRow[] = [
    { key: "version", level: "ok", cells: ["Version", c.version || "n/a"] },
    {
      key: "nodes",
      level: nodesLevel,
      cells: ["Nodes", `${c.ready}/${c.nodes} ready${c.cordoned ? `, ${c.cordoned} cordoned` : ""}${c.truncated ? " (more not read)" : ""}`],
      target: { to: "nodes" },
    },
    { key: "cpu", level: cpuLevel, cells: ["CPU", cpu], target: { to: "nodes" } },
    { key: "mem", level: memLevel, cells: ["Memory", mem], target: { to: "nodes" } },
  ];
  if (c.health) {
    const h = c.health;
    rows.push({ key: "health", level: h.severity === "crit" ? "crit" : h.severity === "warn" ? "warn" : "ok", cells: ["Health", `${healthText(h)} (! for details)`], target: { to: "diag" } });
  }
  return { id: "cluster", header: ["", ""], rows, empty: "" };
}

function events(r: OverviewReport, now: number): BlockData {
  const rows: OvRow[] = [];
  rows.push({ key: "h-events", level: "ok", heading: true, cells: [`Warning events, last hour (${r.events.length ? r.events.reduce((n, g) => n + g.count, 0) : 0})`] });
  for (const g of r.events) {
    rows.push({
      key: `e|${g.reason}`,
      level: g.occurrences >= 5 ? "crit" : "warn",
      cells: [`×${g.occurrences}`, g.reason, g.object ? `${g.object.kind}/${objName(g.object)}` : "", age(g.newest, now), g.message],
      target: g.object ? { to: "object", object: g.object } : undefined,
    });
  }
  if (!r.events.length) rows.push({ key: "e-none", level: "dim", heading: true, cells: ["  none"] });
  rows.push({ key: "h-changes", level: "ok", heading: true, cells: [`Changed workloads, last hour (${r.changes.length})`] });
  for (const c of r.changes) {
    rows.push({
      key: `c|${c.kind}|${c.namespace}|${c.name}`,
      level: "ok",
      cells: [c.kind, c.what, objName(c), age(c.at, now), c.by ? `by ${c.by}` : ""],
      target: { to: "object", object: { kind: c.kind, namespace: c.namespace, name: c.name } },
    });
  }
  if (!r.changes.length) rows.push({ key: "c-none", level: "dim", heading: true, cells: ["  none"] });
  return { id: "events", header: ["", "REASON / CHANGE", "OBJECT", "AGE", "MESSAGE"], num: [3], rows, empty: "" };
}

/** The four blocks of a report, in BLOCKS order. */
export function blocksOf(r: OverviewReport, now: number): BlockData[] {
  return [attention(r, now), namespaces(r), cluster(r), events(r, now)];
}

/** The rows a block shows under its filter (the list filter: text, regex, ! inverts). Headings stay. */
export function filterRows(rows: readonly OvRow[], filter: string): OvRow[] {
  const f = parseFilter(filter);
  if (!f) return [...rows];
  return rows.filter((r) => r.heading || matches(r.cells.join(" ").toLowerCase(), f));
}

/** The rows the cursor stops on. */
export const selectable = (rows: readonly OvRow[]): OvRow[] => rows.filter((r) => !r.heading && r.target);

/** The block Tab (or Shift-Tab) moves to, skipping the hidden ones. */
export function stepBlock(from: number, dir: 1 | -1, hidden: readonly boolean[]): number {
  const n = BLOCKS.length;
  for (let i = 1; i <= n; i++) {
    const at = (from + dir * i + n * 2) % n;
    if (!hidden[at]) return at;
  }
  return from;
}

/** Where Enter goes for an object: its list, filtered to it (the cursor is put on it), or null. */
export function objectList(o: OvObject, reg: Pick<Registry, "byGroupResource">): { route: Route; cursor: { ns: string; name: string } } | null {
  const gr = KIND_RES[o.kind];
  if (!gr) return null;
  const res = reg.byGroupResource(gr[0], gr[1]);
  if (!res) return null;
  const clusterScoped = CLUSTER_KINDS.has(o.kind) || !res.namespaced;
  if (!clusterScoped && !o.namespace) return null;
  const ns = clusterScoped ? CLUSTER_NS : o.namespace!;
  return { route: { ns, resource: res.urlName, filter: o.name }, cursor: { ns: clusterScoped ? "" : ns, name: o.name } };
}

/** Where "d" goes for an object: its describe view, or null. */
export function objectDescribe(o: OvObject, reg: Pick<Registry, "byGroupResource">): Route | null {
  const l = objectList(o, reg);
  return l ? { ns: l.route.ns, resource: l.route.resource, name: o.name, view: "describe" } : null;
}
