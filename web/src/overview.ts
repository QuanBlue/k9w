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

/** One node of the cluster block; usage as a percentage of the node's allocatable, each absent when not read. */
export interface OvNode {
  name: string;
  ready: boolean;
  cordoned?: boolean;
  roles?: string[];
  version?: string;
  since?: string;
  cpu?: number;
  mem?: number;
  pods?: number;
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
  /** A row per node (at most 50, the NotReady and cordoned first); absent from an older server. */
  nodeRows?: OvNode[];
  /** Millicores and bytes over all the nodes; requests of the scheduled pods (whole-cluster reports only). */
  allocatable?: OvResources;
  requests?: OvResources;
}

export interface OvResources {
  cpu: number;
  mem: number;
}

/** The pods read by phase; a crash-looping pod is counted in crashLoop only. */
export interface OvPods {
  total: number;
  running: number;
  pending: number;
  failed: number;
  succeeded: number;
  crashLoop: number;
  unknown: number;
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

export interface NameCount {
  name: string;
  count: number;
}

export interface SlotTop {
  reasons: NameCount[];
  objects?: NameCount[];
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
  /** Absent from an older server. */
  pods?: OvPods;
  /** Warning events per 5 minutes of the last hour, the oldest first. */
  warningTimeline?: number[];
  /** Per slot of warningTimeline: its top reasons and objects ("Kind/ns/name"); null when empty. Absent from an older server. */
  warningTop?: (SlotTop | null)[];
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

/** A small chart drawn in place of a cell's text (the text stays, for the filter and screen readers). */
export type Viz =
  | { kind: "gauge"; label: string; used: number; alloc: number; req?: number; text: string }
  | { kind: "stack"; label: string; parts: Part[] }
  | { kind: "badges"; items: { label: string; level: Level }[] };

export interface Part {
  key: string;
  label: string;
  value: number;
  /** A CSS colour (a theme variable). */
  color: string;
}

export interface OvRow {
  key: string;
  level: Level;
  cells: string[];
  /** Per column: a bar of this share (0..1) drawn before the cell's text. */
  bars?: Record<number, number>;
  /** Drawn instead of the second cell (the cluster block). */
  viz?: Viz;
  /** Shown faded: a restart long ago, behind the current problems. */
  faded?: boolean;
  /** The reason chip the row counts in (block 1). */
  group?: string;
  /** A failing pod (block 1): what the "Failing pods" tile counts. */
  failing?: boolean;
  /** A sub-heading inside a block (block 4: events, then changes): not a row the cursor stops on. */
  heading?: boolean;
  /** A fact of the cluster block (Nodes, CPU, ...): opens on a double click, never takes the cursor. */
  fact?: boolean;
  target?: Target;
  /** A row with a grid of its own (the nodes of the cluster block): its columns in the detail and in the card. */
  cols?: string;
  cardCols?: string;
  cardCells?: number;
  num?: number[];
  /** Per column with a bar: its level (the bar turns orange and red with the usage). */
  barLevels?: Record<number, Level>;
  /** A heading's columns over a bar cell: their label sits over the value, not over the bar. */
  barCols?: number[];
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
  /** The grid columns of its rows (CSS grid-template-columns), in the detail and in the summary card. */
  cols?: string;
  cardCols?: string;
  /** How many cells of a row the summary card shows (the message is for the detail). */
  cardCells?: number;
  /** One dim line under the list: why columns are left out ("no metrics: CPU and MEM hidden"). */
  note?: string;
}

/**
 * The rows a list of a card shows in `lines` lines of height (its header line included): all of
 * them if they fit, else as many as leave a line for "+N more". null (not measured): `fallback`.
 */
export function fitRows(total: number, lines: number | null, fallback: number): { shown: number; more: number } {
  if (lines === null) {
    const shown = Math.min(total, fallback);
    return { shown, more: total - shown };
  }
  const room = Math.max(0, lines - 1); // the header
  if (total <= room) return { shown: total, more: 0 };
  const shown = Math.max(0, room - 1); // the "+N more" line
  return { shown, more: total - shown };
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

/** A restart row older than this is faded: it is history, not a current problem. */
export const OLD_RESTART_MS = 3600_000;
/** A pod that only restarts counts as failing while its last restart is this recent (the server's RecentRestart). */
export const RECENT_RESTART_MS = 15 * 60_000;

/** The order of the reasons, the worst first (the server sorts the rows the same way: crit, warnings, restarts). */
const REASON_RANK = ["CrashLoopBackOff", "ImagePullBackOff", "CreateContainerConfigError", "OOMKilled", "NotReady", "Failed", "Error", "Evicted", "Pending", "Cordoned", "Restarts"];
const rank = (reason: string) => {
  const i = REASON_RANK.indexOf(reason);
  return i < 0 ? REASON_RANK.length - 1.5 : i; // an unknown reason (a pod's own Failed reason) before Restarts
};

export interface ReasonCount {
  reason: string;
  count: number;
  level: Level;
}

/** The rows of block 1 counted by reason, the worst reason first: the chips above the list. */
export function reasonCounts(r: OverviewReport): ReasonCount[] {
  const by = new Map<string, ReasonCount>();
  for (const it of r.attention) {
    const c = by.get(it.reason) ?? { reason: it.reason, count: 0, level: "warn" as Level };
    c.count++;
    if (it.severity === "crit") c.level = "crit";
    by.set(it.reason, c);
  }
  return [...by.values()].sort((a, b) => rank(a.reason) - rank(b.reason) || b.count - a.count || a.reason.localeCompare(b.reason));
}

function attention(r: OverviewReport, now: number): BlockData {
  // One kind only (pods, mostly): no KIND column; else as wide as the longest kind.
  const kinds = new Set(r.attention.map((it) => it.kind));
  const sameKind = kinds.size === 1;
  const kindW = `${Math.min(Math.max(4, ...[...kinds].map((k) => k.length)) + 1, 22)}ch`;
  const rows: OvRow[] = r.attention.map((it) => ({
    key: `${it.kind}|${it.namespace ?? ""}|${it.name}|${it.reason}`,
    level: it.severity === "crit" ? "crit" : "warn",
    cells: [...(sameKind ? [] : [it.kind]), objName(it), it.reason, age(it.since, now), it.message],
    faded: it.reason === "Restarts" && now - Date.parse(it.since) > OLD_RESTART_MS,
    group: it.reason,
    failing: it.kind === "Pod" && (it.reason !== "Restarts" || now - Date.parse(it.since) < RECENT_RESTART_MS),
    target: { to: "object", object: { kind: it.kind, namespace: it.namespace, name: it.name } },
  }));
  const kind = sameKind ? "" : `${kindW} `;
  return {
    id: "attention",
    header: [...(sameKind ? [] : ["KIND"]), sameKind ? `${[...kinds][0]!.toUpperCase()} (NAMESPACE/NAME)` : "NAMESPACE/NAME", "REASON", "AGE", "MESSAGE"],
    num: [sameKind ? 2 : 3],
    rows,
    cols: `${kind}minmax(18ch, 64ch) 18ch 5ch minmax(20ch, 1fr)`,
    cardCols: `${kind}minmax(14ch, 1fr) 18ch 5ch`,
    cardCells: sameKind ? 3 : 4,
    empty: r.limited ? "Nothing needs attention in your namespaces." : "Nothing needs attention.",
  };
}

function namespaces(r: OverviewReport): BlockData {
  // The failing first, then the busiest; the CPU and MEM bars are scaled to the column's largest.
  const list = [...r.namespaces].sort((a, b) => b.failing - a.failing || b.pods - a.pods || a.name.localeCompare(b.name));
  const maxCpu = Math.max(0, ...list.map((n) => n.cpu ?? 0));
  const maxMem = Math.max(0, ...list.map((n) => n.mem ?? 0));
  const share = (v: number | undefined, max: number) => (v === undefined || max <= 0 ? undefined : v / max);
  // A column that says n/a on every row (no metrics) is left out, with one note instead.
  const cpuCol = list.some((n) => n.cpu !== undefined);
  const memCol = list.some((n) => n.mem !== undefined);
  const rows: OvRow[] = list.map((n) => {
    const bars: Record<number, number> = {};
    const cells = [n.name, String(n.pods), String(n.failing), String(n.workloads)];
    if (cpuCol) {
      const c = share(n.cpu, maxCpu);
      if (c !== undefined) bars[cells.length] = c;
      cells.push(n.cpu === undefined ? "n/a" : cpuText(n.cpu));
    }
    if (memCol) {
      const m = share(n.mem, maxMem);
      if (m !== undefined) bars[cells.length] = m;
      cells.push(n.mem === undefined ? "n/a" : memText(n.mem));
    }
    return { key: n.name, level: n.failing > 0 ? "crit" : n.pods === 0 ? "dim" : "ok", cells, bars, target: { to: "namespace", ns: n.name } };
  });
  const header = ["NAMESPACE", "PODS", "FAILING", "WORKLOADS", ...(cpuCol ? ["CPU"] : []), ...(memCol ? ["MEM"] : [])];
  const gone = [...(cpuCol ? [] : ["CPU"]), ...(memCol ? [] : ["MEM"])];
  // Each CPU and MEM cell is the value in 6ch, a space, then its bar (see .ov-barcell). The card
  // keeps fixed widths, the name capped and the room left after the last column; the full view
  // spreads the columns over the whole width, the bars growing with it.
  const cardCols = `minmax(12ch, 40ch) 6ch 9ch 11ch${cpuCol ? " 13ch" : ""}${memCol ? " 13ch" : ""} minmax(0, 1fr)`;
  const use = " minmax(13ch, 2fr)";
  const cols = `minmax(12ch, 3fr) minmax(6ch, 1fr) minmax(9ch, 1fr) minmax(11ch, 1fr)${cpuCol ? use : ""}${memCol ? use : ""}`;
  return {
    id: "namespaces",
    header,
    num: header.map((_, i) => i).slice(1),
    rows,
    cols,
    cardCols,
    empty: "No namespace to show.",
    note: list.length && gone.length ? `no metrics: ${gone.join(" and ")} hidden` : undefined,
  };
}

/** The level of a usage: 75% and more is a warning, 90% critical. */
export const usageLevel = (p: number): Level => (p >= 90 ? "crit" : p >= 75 ? "warn" : "ok");

function usage(a: OvAmount | undefined, text: (n: number) => string, unit: string, note: string | undefined, req: number | undefined): [string, Level] {
  if (!a) return [`n/a${note ? ` (${note})` : ""}`, "dim"];
  const p = percent(a);
  const r = req !== undefined && a.alloc > 0 ? `, requests ${Math.round((req / a.alloc) * 100)}%` : "";
  return [`${text(a.used)} of ${text(a.alloc)}${unit} (${p}%${r})`, usageLevel(p)];
}

/** The parts of the pod phase bar, in their order and theme colours. */
export function podParts(p: OvPods): Part[] {
  return [
    { key: "running", label: "Running", value: p.running, color: "var(--on)" },
    { key: "pending", label: "Pending", value: p.pending, color: "var(--pending)" },
    { key: "crashLoop", label: "CrashLoop", value: p.crashLoop, color: "var(--error)" },
    { key: "failed", label: "Failed", value: p.failed, color: "var(--kill)" },
    { key: "succeeded", label: "Succeeded", value: p.succeeded, color: "var(--completed)" },
    { key: "unknown", label: "Unknown", value: p.unknown, color: "var(--dim)" },
  ].filter((x) => x.value > 0 || x.key !== "unknown");
}

const sevLevel = (s: string): Level => (s === "crit" ? "crit" : s === "warn" ? "warn" : s === "ok" || s === "info" ? "ok" : "dim");

/** The health as badges: one per part of the diagnostic, with its state in words. */
export function healthBadges(h: OvHealth): { label: string; level: Level }[] {
  return HEALTH_PARTS.filter((p) => h.sections[p]).map((p) => {
    const s = h.sections[p]!;
    const word = s === "info" ? "ok" : s === "no_access" ? "no access" : s === "timeout" ? "timed out" : s === "error" ? "n/a" : s;
    return { label: `${p} ${word}${p === "pods" && h.failingPods > 0 ? ` (${h.failingPods} failing)` : ""}`, level: sevLevel(s) };
  });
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

function cluster(r: OverviewReport, now: number): BlockData {
  const c = r.cluster;
  if (!c) return { id: "cluster", header: ["", ""], rows: [], empty: "", hidden: true };
  const nodesLevel: Level = c.ready < c.nodes ? "crit" : c.cordoned > 0 ? "warn" : "ok";
  const [cpu, cpuLevel] = usage(c.cpu, cpuText, " cores", c.metricsNote, c.requests?.cpu);
  const [mem, memLevel] = usage(c.mem, memText, "", c.metricsNote, c.requests?.mem);
  const gauge = (label: string, a: OvAmount | undefined, req: number | undefined, text: string): Viz | undefined =>
    a ? { kind: "gauge", label, used: a.used, alloc: a.alloc, req, text } : undefined;
  const rows: OvRow[] = [
    { key: "version", level: "ok", cells: ["Version", c.version || "n/a"] },
    {
      key: "nodes",
      level: nodesLevel,
      cells: ["Nodes", `${c.ready}/${c.nodes} ready${c.cordoned ? `, ${c.cordoned} cordoned` : ""}${c.truncated ? " (more not read)" : ""}`],
      target: { to: "nodes" },
      fact: true,
    },
    { key: "cpu", level: cpuLevel, cells: ["CPU", cpu], viz: gauge("CPU", c.cpu, c.requests?.cpu, cpu), target: { to: "nodes" }, fact: true },
    { key: "mem", level: memLevel, cells: ["Memory", mem], viz: gauge("Memory", c.mem, c.requests?.mem, mem), target: { to: "nodes" }, fact: true },
  ];
  if (r.pods && r.pods.total > 0) {
    const parts = podParts(r.pods);
    rows.push({
      key: "pods",
      level: r.pods.crashLoop + r.pods.failed > 0 ? "warn" : "ok",
      cells: ["Pods", parts.filter((p) => p.value > 0).map((p) => `${p.label} ${p.value}`).join(", ")],
      viz: { kind: "stack", label: `Pods by phase, ${r.pods.total} in all`, parts },
    });
  }
  if (c.health) {
    const h = c.health;
    rows.push({
      key: "health",
      level: h.severity === "crit" ? "crit" : h.severity === "warn" ? "warn" : "ok",
      cells: ["Health", `${healthText(h)} (! for details)`],
      viz: { kind: "badges", items: [{ label: sevLevel(h.severity) === "ok" ? "healthy" : h.severity, level: sevLevel(h.severity) }, ...healthBadges(h)] },
      target: { to: "diag" },
      fact: true,
    });
  }
  rows.push(...nodeRows(c.nodeRows ?? [], c.nodes, now));
  return { id: "cluster", header: ["", ""], rows, empty: "" };
}

/** The status of a node in words, as kubectl says: "Ready", "NotReady", "Ready,Cordoned". */
export function nodeStatus(n: OvNode): string {
  return `${n.ready ? "Ready" : "NotReady"}${n.cordoned ? ",Cordoned" : ""}`;
}

/**
 * The nodes of the cluster block: a header and a row per node, each in a grid of its own. The
 * columns that no node has (usage without metrics, the pods) are left out; the card shows the
 * first few cells (name, status, usage or the pods).
 */
export function nodeRows(list: OvNode[], total: number, now: number): OvRow[] {
  if (!list.length) return [];
  const hasUse = list.some((n) => n.cpu !== undefined && n.mem !== undefined);
  const hasPods = list.some((n) => n.pods !== undefined);
  // [header, width, right-aligned, shown in the card]
  const spec: { h: string; w: string; num?: boolean }[] = [
    { h: "NODE", w: "minmax(14ch, 40ch)" },
    { h: "STATUS", w: "16ch" },
    ...(hasUse ? [{ h: "CPU", w: "13ch", num: true }, { h: "MEM", w: "13ch", num: true }] : []),
    ...(hasPods ? [{ h: "PODS", w: "6ch", num: true }] : []),
    { h: "ROLES", w: "minmax(8ch, 24ch)" },
    { h: "VERSION", w: "12ch" },
    { h: "AGE", w: "5ch", num: true },
  ];
  const cols = `${spec.map((x) => x.w).join(" ")} minmax(0, 1fr)`;
  const cardCells = hasUse ? 4 : 3;
  const cardCols = `${spec.slice(0, cardCells).map((x) => x.w.replace("minmax(14ch, 40ch)", "minmax(10ch, 1fr)").replace("16ch", "14ch")).join(" ")}`;
  const num = spec.map((x, i) => (x.num ? i : -1)).filter((i) => i >= 0);
  const barCols = spec.map((x, i) => (x.h === "CPU" || x.h === "MEM" ? i : -1)).filter((i) => i >= 0);
  const out: OvRow[] = [{ key: "h-nodelist", level: "ok", heading: true, cells: spec.map((x) => x.h), cols, cardCols, cardCells, num, barCols }];
  for (const n of list) {
    const bars: Record<number, number> = {};
    const barLevels: Record<number, Level> = {};
    const cells = [n.name, nodeStatus(n)];
    if (hasUse) {
      for (const v of [n.cpu, n.mem]) {
        if (v !== undefined) {
          bars[cells.length] = Math.min(Math.max(v, 0), 100) / 100;
          barLevels[cells.length] = usageLevel(v);
        }
        cells.push(v === undefined ? "n/a" : `${v}%`);
      }
    }
    if (hasPods) cells.push(n.pods === undefined ? "" : String(n.pods));
    cells.push((n.roles ?? []).join(",") || "", n.version ?? "", n.since ? age(n.since, now) : "");
    out.push({
      key: `node|${n.name}`,
      level: !n.ready ? "crit" : n.cordoned ? "warn" : "ok",
      cells,
      bars,
      barLevels,
      cols,
      cardCols,
      cardCells,
      num,
      target: { to: "object", object: { kind: "Node", name: n.name } },
    });
  }
  if (list.length < total) out.push({ key: "node-more", level: "dim", heading: true, cells: [`  ${total - list.length} more nodes: open the nodes list`], cols: "minmax(0, 1fr)", cardCols: "minmax(0, 1fr)" });
  return out;
}

/** The step of the cursor over the keys of a card or list: a wheel step, the keys in order; stays on an end. */
export function stepKey(keys: readonly string[], current: string | undefined, by: number): string | undefined {
  if (!keys.length) return undefined;
  const at = current === undefined ? -1 : keys.indexOf(current);
  if (at < 0) return keys[by > 0 ? 0 : keys.length - 1];
  return keys[Math.min(keys.length - 1, Math.max(0, at + by))];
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
  return { id: "events", header: ["", "REASON / CHANGE", "OBJECT", "AGE", "MESSAGE"], num: [3], rows, empty: "", cardCols: "11ch 22ch minmax(14ch, 1fr) 5ch", cardCells: 4 };
}

/** The slots of the timelines: 12 of 5 minutes, the oldest first. */
export const SLOTS = 12;
export const SLOT_MS = 5 * 60_000;

/** The slot a time falls in, counted back from `ref` (the report's time), or -1 outside the last hour. As the server counts. */
export function slotOf(ref: number, at: number): number {
  const d = Math.max(0, ref - at);
  if (!Number.isFinite(d) || d > SLOTS * SLOT_MS) return -1;
  return SLOTS - 1 - Math.min(Math.floor(d / SLOT_MS), SLOTS - 1);
}

/** The changes of the report per slot of the last hour (counted at their time, against the report's). */
export function changeTimeline(r: OverviewReport): number[] {
  const out = new Array<number>(SLOTS).fill(0);
  const ref = Date.parse(r.at);
  for (const c of r.changes) {
    const i = slotOf(ref, Date.parse(c.at));
    if (i >= 0) out[i]!++;
  }
  return out;
}

/** The changes of slot i. */
export function slotChanges(r: OverviewReport, i: number): OvChange[] {
  const ref = Date.parse(r.at);
  return r.changes.filter((c) => slotOf(ref, Date.parse(c.at)) === i);
}

/** What slot i of the Warning events had most: its reasons and objects (none from an older server). */
export function slotTop(r: OverviewReport, i: number): SlotTop | null {
  const t = r.warningTop;
  return t && t.length === SLOTS ? (t[i] ?? null) : null;
}

const two = (n: number) => String(n).padStart(2, "0");
/** "14:05", local time. */
export const clock = (t: number): string => {
  const d = new Date(t);
  return `${two(d.getHours())}:${two(d.getMinutes())}`;
};

/**
 * The time window of slot i of a report read at `at` (ms), in local clock time and in minutes
 * ago: "14:05–14:10 (25–20m ago)"; the newest slot ends "now": "14:55–15:00 (5m ago–now)".
 */
export function slotWindow(i: number, at: number, fmt: (t: number) => string = clock): string {
  const from = (SLOTS - i) * (SLOT_MS / 60_000);
  const to = from - SLOT_MS / 60_000;
  const range = `${fmt(at - from * 60_000)}–${fmt(at - to * 60_000)}`;
  return `${range} (${to === 0 ? `${from}m ago–now` : `${from}–${to}m ago`})`;
}

/** "BackOff ×10, UnexpectedJob ×2". */
export const countsText = (items: readonly NameCount[]): string => items.map((x) => `${x.name} ×${x.count}`).join(", ");

/** The top changed workloads of slot i, the most changed first: "Deployment/ns/web ×2". */
export function slotChanged(r: OverviewReport, i: number, n = 3): NameCount[] {
  const m = new Map<string, number>();
  for (const c of slotChanges(r, i)) {
    const k = `${c.kind}/${objName(c)}`;
    m.set(k, (m.get(k) ?? 0) + 1);
  }
  return [...m].map(([name, count]) => ({ name, count })).sort((a, b) => b.count - a.count || a.name.localeCompare(b.name)).slice(0, n);
}

/**
 * The rows of block 4 for one slot (a click on its column): the Warning reasons the slot had
 * and the changes made in it; the headings stay. slot < 0: all.
 */
export function bySlot(rows: readonly OvRow[], r: OverviewReport, slot: number): OvRow[] {
  if (slot < 0) return [...rows];
  const reasons = new Set((slotTop(r, slot)?.reasons ?? []).map((x) => x.name));
  const changed = new Set(slotChanges(r, slot).map((c) => `c|${c.kind}|${c.namespace}|${c.name}`));
  return rows.filter((row) => row.heading || (row.key.startsWith("e|") ? reasons.has(row.key.slice(2)) : changed.has(row.key)));
}

/** The Warning events per slot (a report from an older server has none: null). */
export function warningTimeline(r: OverviewReport): number[] | null {
  const t = r.warningTimeline;
  return t && t.length === SLOTS ? t : null;
}

export interface Kpi {
  key: string;
  label: string;
  value: string;
  /** "ok" stays neutral; only a tile that needs attention is coloured. */
  level: Level;
  /** A usage share 0..1 drawn as a small gauge. */
  gauge?: number;
  /** The detail a click on the tile opens (0-3), and its preset. */
  block?: number;
  only?: string;
  title: string;
}

/** The tiles of the strip above the blocks. */
export function kpis(r: OverviewReport): Kpi[] {
  const out: Kpi[] = [];
  const c = r.cluster;
  if (c) {
    out.push({
      key: "nodes",
      label: "Nodes ready",
      value: `${c.ready}/${c.nodes}`,
      level: c.ready < c.nodes ? "crit" : c.cordoned > 0 ? "warn" : "ok",
      block: 2,
      title: `${c.ready} of ${c.nodes} nodes ready${c.cordoned ? `, ${c.cordoned} cordoned` : ""}`,
    });
  }
  const running = r.pods ? r.pods.running : r.namespaces.reduce((n, x) => n + x.pods, 0);
  const total = r.pods ? r.pods.total : running;
  out.push({ key: "pods", label: "Pods running", value: `${running}/${total}`, level: "ok", block: 1, title: `${running} of ${total} pods running${r.limited ? " in your namespaces" : ""}` });
  const failing = r.namespaces.reduce((n, x) => n + x.failing, 0);
  out.push({ key: "failing", label: "Failing pods", value: String(failing), level: failing > 0 ? "crit" : "ok", block: 0, only: "failing", title: `${failing} failing pods` });
  const warnings = r.events.reduce((n, g) => n + g.count, 0);
  out.push({ key: "warnings", label: "Warnings 1h", value: String(warnings), level: warnings > 0 ? "warn" : "ok", block: 3, title: `${warnings} Warning events in the last hour` });
  if (c) {
    for (const [key, label, a] of [["cpu", "CPU", c.cpu], ["mem", "Memory", c.mem]] as const) {
      const p = a ? percent(a) : undefined;
      out.push({
        key,
        label,
        value: p === undefined ? "n/a" : `${p}%`,
        level: p === undefined ? "dim" : usageLevel(p) === "ok" ? "ok" : usageLevel(p),
        gauge: a && a.alloc > 0 ? Math.min(a.used / a.alloc, 1) : undefined,
        block: 2,
        title: p === undefined ? `${label}: ${c.metricsNote || "no metrics"}` : `${label} used: ${p}% of allocatable`,
      });
    }
  }
  return out;
}

/** The four blocks of a report, in BLOCKS order. */
export function blocksOf(r: OverviewReport, now: number): BlockData[] {
  return [attention(r, now), namespaces(r), cluster(r, now), events(r, now)];
}

/** The rows a block shows under its filter (the list filter: text, regex, ! inverts). Headings stay. */
export function filterRows(rows: readonly OvRow[], filter: string): OvRow[] {
  const f = parseFilter(filter);
  if (!f) return [...rows];
  return rows.filter((r) => r.heading || matches(r.cells.join(" ").toLowerCase(), f));
}

/** The preset of the attention detail that shows the failing pods (else a preset is a reason). */
export const ONLY_FAILING = "failing";

/** The rows of block 1 under a preset: a reason of a chip, "failing", or "" (all). */
export function byReason(rows: readonly OvRow[], only: string): OvRow[] {
  if (!only) return [...rows];
  return rows.filter((r) => (only === ONLY_FAILING ? r.failing : r.group === only));
}

/** The words of a preset in a title: "failing pods", "reason CrashLoopBackOff". */
export const onlyLabel = (only: string) => (only === ONLY_FAILING ? "failing pods" : `reason ${only}`);

/** The block of a detail address (/ns/_/overview/<id>), or -1. */
export const blockIndex = (id: string | undefined): number => BLOCKS.findIndex((b) => b.id === id);

/** The summary of block 1: the first few rows (the worst first), not the faded ones. */
export const topRows = (rows: readonly OvRow[], n: number): OvRow[] => rows.filter((r) => !r.heading && !r.faded).slice(0, n);

/** The reason "c" moves to: the next chip, then all again. */
export function nextReason(reasons: readonly string[], cur: string): string {
  if (!reasons.length) return "";
  const i = reasons.indexOf(cur);
  return i < 0 ? reasons[0]! : i === reasons.length - 1 ? "" : reasons[i + 1]!;
}

/** The rows the cursor stops on. */
export const selectable = (rows: readonly OvRow[]): OvRow[] => rows.filter((r) => !r.heading && r.target && !r.fact);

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
