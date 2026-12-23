// Traffic map (:traffic / :tm): API client, formatting, table rows, empty states,
// and delete/scale callers notice. Kept out of the initial bundle (lazy chunk).

import { request } from "./api";
import type { Col, Row } from "./ws/protocol";
import type { RowState } from "./table/status";

export type TrafficCode = "no_source" | "no_series" | "no_labels" | "no_traffic" | "unreachable";
export type TrafficSource = "otel" | "obi" | "otel+obi";
export type TrafficWindow = "15m" | "1h" | "24h" | "7d";
export type TrafficNodeKind =
  | "Deployment"
  | "StatefulSet"
  | "DaemonSet"
  | "Service"
  | "External"
  | "OtherNamespaces"
  | "UntracedCaller"
  | "Unresolved";
export type TrafficEdgeKind = "request" | "database" | "messaging" | "network";

export interface TrafficNode {
  id: string;
  kind: TrafficNodeKind;
  namespace?: string;
  name?: string;
  traced: boolean;
  /** Pods ready and wanted; absent for anything but a workload. */
  ready?: number;
  desired?: number;
}

export interface TrafficEdge {
  from: string;
  to: string;
  kind: TrafficEdgeKind;
  rps?: number;
  failedRatio?: number;
  bytesPerSec?: number;
  source: "otel" | "obi";
  directed: boolean;
}

export interface TrafficMap {
  supported: boolean;
  code?: TrafficCode;
  message?: string;
  source?: TrafficSource;
  window: TrafficWindow;
  windows: TrafficWindow[];
  asOf?: string;
  stale?: boolean;
  truncated?: boolean;
  notes?: string[];
  focus?: string;
  nodes: TrafficNode[];
  edges: TrafficEdge[];
  quiet: TrafficNode[];
}

export interface TrafficEdgePoint {
  t: number;
  rps?: number;
  failedRatio?: number;
  bytesPerSec?: number;
}

export interface TrafficEdgeDetail {
  from: string;
  to: string;
  window: TrafficWindow;
  supported: boolean;
  p50?: number;
  p95?: number;
  points: TrafficEdgePoint[];
}

export interface TrafficCaller {
  node: TrafficNode;
  rps?: number;
  bytesPerSec?: number;
}

export interface TrafficCallers {
  supported: boolean;
  code?: TrafficCode;
  message?: string;
  window: string;
  callers: TrafficCaller[];
  otherNamespaces: boolean;
  untracedCaller: boolean;
}

export type TrafficAdminSource = "auto" | "otel" | "obi";

export interface TrafficDetected {
  otel: boolean;
  obi: boolean;
  labels: boolean;
  error?: string;
}

export interface TrafficAdmin {
  cluster: string;
  enabled: boolean;
  enabledSource: "web" | "deployment";
  deploymentEnabled: boolean;
  writable: boolean;
  source: TrafficAdminSource;
  sourceSource: "web" | "deployment";
  deploymentSource: TrafficAdminSource;
  helmSource: boolean;
  detected?: TrafficDetected;
}

export const TRAFFIC_WINDOWS: readonly TrafficWindow[] = ["15m", "1h", "24h", "7d"];
export const DEFAULT_WINDOW: TrafficWindow = "15m";
export const GRAPH_MAX_NODES = 150;
export const GRAPH_MAX_EDGES = 400;
export const TRAFFIC_DISCLAIMER = "No arrow means not seen, not unused.";
export const TRAFFIC_NUMERIC_COLS: readonly string[] = ["RPS", "FAILED"];

/** Thresholds for failure severity on edges and table rows (ratio 0..1). */
export const FAIL_ERR_RATIO = 0.05;

// ---- API ----

export interface TrafficReqOpts {
  background?: boolean;
  signal?: AbortSignal;
}

export function getTrafficMap(ns: string, window: TrafficWindow, o: TrafficReqOpts = {}): Promise<TrafficMap> {
  const q = new URLSearchParams({ window });
  if (ns) q.set("namespace", ns);
  return request<TrafficMap>(`/api/traffic?${q.toString()}`, o);
}

export function getTrafficFocus(
  target: { kind: string; namespace: string; name: string },
  hops: 1 | 2,
  window: TrafficWindow,
  o: TrafficReqOpts = {},
): Promise<TrafficMap> {
  const q = new URLSearchParams({
    kind: target.kind,
    namespace: target.namespace,
    name: target.name,
    hops: String(hops),
    window,
  });
  return request<TrafficMap>(`/api/traffic/focus?${q.toString()}`, o);
}

export function getTrafficEdge(from: string, to: string, window: TrafficWindow, o: TrafficReqOpts = {}): Promise<TrafficEdgeDetail> {
  const q = new URLSearchParams({ from, to, window });
  return request<TrafficEdgeDetail>(`/api/traffic/edge?${q.toString()}`, o);
}

export function getTrafficCallers(
  target: { kind: string; namespace: string; name: string },
  o: TrafficReqOpts = {},
): Promise<TrafficCallers> {
  const q = new URLSearchParams({
    kind: target.kind,
    namespace: target.namespace,
    name: target.name,
  });
  return request<TrafficCallers>(`/api/traffic/callers?${q.toString()}`, o);
}

export const getClusterTraffic = (id: string) =>
  request<TrafficAdmin>(`/api/admin/clusters/${encodeURIComponent(id)}/traffic`);

export const putClusterTraffic = (id: string, body: { enabled?: boolean; source?: TrafficAdminSource }) =>
  request<TrafficAdmin>(`/api/admin/clusters/${encodeURIComponent(id)}/traffic`, { method: "PUT", body });

// ---- Window cycling & graph limits ----

export function nextWindow(cur: TrafficWindow, offered?: readonly TrafficWindow[]): TrafficWindow {
  const list = offered?.length ? TRAFFIC_WINDOWS.filter((w) => offered.includes(w)) : TRAFFIC_WINDOWS;
  if (!list.length) return cur;
  const i = list.indexOf(cur);
  return list[(i + 1) % list.length]!;
}

export function canShowGraph(nodes: readonly TrafficNode[], edges: readonly TrafficEdge[]): boolean {
  return nodes.length <= GRAPH_MAX_NODES && edges.length <= GRAPH_MAX_EDGES;
}

export function graphLimitHint(nodeCount: number, edgeCount: number): string {
  return `Graph view is hidden above ${GRAPH_MAX_NODES} nodes or ${GRAPH_MAX_EDGES} edges (${nodeCount} nodes, ${edgeCount} edges) — filter to one namespace, hide some (n) or focus a workload with Shift-V.`;
}

// ---- Node labels & K8s identity ----

const DESCRIBABLE_KINDS: ReadonlySet<TrafficNodeKind> = new Set(["Deployment", "StatefulSet", "DaemonSet", "Service"]);

export function isDescribableNode(n: TrafficNode | undefined): boolean {
  return !!n && DESCRIBABLE_KINDS.has(n.kind) && !!n.name && !!n.namespace;
}

export function nodeResource(kind: TrafficNodeKind): { group: string; resource: string } | null {
  switch (kind) {
    case "Deployment":
      return { group: "apps", resource: "deployments" };
    case "StatefulSet":
      return { group: "apps", resource: "statefulsets" };
    case "DaemonSet":
      return { group: "apps", resource: "daemonsets" };
    case "Service":
      return { group: "", resource: "services" };
    default:
      return null;
  }
}

/** Plain-text label for a node. Special synthetic nodes never expose internal addresses or hidden namespaces. */
export function nodeBaseLabel(n: TrafficNode | undefined, fallbackId: string, opts: { showNs?: boolean; routeNs?: string } = {}): string {
  if (!n) return fallbackId;
  switch (n.kind) {
    case "OtherNamespaces":
      return "Other namespaces";
    case "External":
      return n.name ? `External (${n.name})` : "External";
    case "UntracedCaller":
      return "Untraced caller";
    case "Unresolved":
      return n.name ? `Unresolved service (${n.name})` : "Unresolved service";
    default: {
      const name = n.name || n.id;
      const crossNs = !!opts.routeNs && !!n.namespace && n.namespace !== opts.routeNs;
      return (opts.showNs || crossNs) && n.namespace ? `${n.namespace}/${name}` : name;
    }
  }
}

/** Node label including "(not traced)" when a Kubernetes object is untraced. */
export function nodeLabel(n: TrafficNode | undefined, fallbackId: string, opts: { showNs?: boolean; routeNs?: string } = {}): string {
  const base = nodeBaseLabel(n, fallbackId, opts);
  if (n && isDescribableNode(n) && !n.traced) return `${base} (not traced)`;
  return base;
}

export function nodeKindShort(kind: TrafficNodeKind): string {
  switch (kind) {
    case "Deployment":
      return "deploy";
    case "StatefulSet":
      return "sts";
    case "DaemonSet":
      return "ds";
    case "Service":
      return "svc";
    case "OtherNamespaces":
      return "other ns";
    case "External":
      return "external";
    case "UntracedCaller":
      return "untraced";
    case "Unresolved":
      return "unresolved";
  }
}

export function edgeKindLabel(kind: TrafficEdgeKind): string {
  return kind === "database" ? "db" : kind;
}

// ---- Number formatting (absent figure is "-", never 0) ----

export const hasNumber = (v: number | undefined | null): v is number => typeof v === "number" && Number.isFinite(v);

export function formatRps(v: number | undefined | null): string {
  if (!hasNumber(v)) return "-";
  if (v === 0) return "0.0";
  if (v < 0.1) return v.toFixed(2);
  if (v >= 100) return v.toFixed(0);
  return v.toFixed(1);
}

export function failSeverity(ratio: number | undefined | null): "ok" | "warn" | "err" {
  if (!hasNumber(ratio) || ratio <= 0) return "ok";
  return ratio >= FAIL_ERR_RATIO ? "err" : "warn";
}

export function formatFailed(ratio: number | undefined | null, withWord = true): string {
  if (!hasNumber(ratio)) return "-";
  const pct = ratio * 100;
  const num = pct === 0 ? "0.0%" : pct < 0.1 ? `${pct.toFixed(2)}%` : pct >= 100 ? "100%" : `${pct.toFixed(1)}%`;
  if (!withWord || ratio <= 0) return num;
  return ratio >= FAIL_ERR_RATIO ? `${num} fail` : `${num} warn`;
}

export function formatBytesPerSec(v: number | undefined | null): string {
  if (!hasNumber(v)) return "-";
  if (v < 1024) return `${Math.round(v)} B/s`;
  if (v < 1024 * 1024) return `${(v / 1024).toFixed(1)} KB/s`;
  if (v < 1024 ** 3) return `${(v / (1024 * 1024)).toFixed(1)} MB/s`;
  return `${(v / 1024 ** 3).toFixed(1)} GB/s`;
}

export function formatLatency(seconds: number | undefined | null): string {
  if (!hasNumber(seconds)) return "-";
  if (seconds < 0.001) return `${Math.round(seconds * 1e6)} µs`;
  if (seconds < 1) return `${(seconds * 1000).toFixed(1)} ms`;
  return `${seconds.toFixed(2)} s`;
}

/** Short human age from an RFC 3339 timestamp: "<1m", "4m", "2h", "3d". */
export function staleAgeText(asOf: string | undefined, now = Date.now()): string {
  if (!asOf) return "";
  const t = Date.parse(asOf);
  if (Number.isNaN(t)) return "";
  const sec = Math.max(0, Math.floor((now - t) / 1000));
  if (sec < 60) return "<1m";
  if (sec < 3600) return `${Math.floor(sec / 60)}m`;
  if (sec < 86400) return `${Math.floor(sec / 3600)}h`;
  return `${Math.floor(sec / 86400)}d`;
}

// ---- Table construction ----

export function edgeRowId(e: TrafficEdge): string {
  return `${e.from}\0${e.to}\0${e.kind}\0${e.source}\0${e.directed ? "1" : "0"}`;
}

export function filterEdges(edges: readonly TrafficEdge[], onlyFailing: boolean): TrafficEdge[] {
  if (!onlyFailing) return [...edges];
  return edges.filter((e) => hasNumber(e.failedRatio) && e.failedRatio > 0);
}

export interface TrafficTableSpec {
  cols: Col[];
  rows: Row[];
  edgeById: Map<string, TrafficEdge>;
  nodeById: Map<string, TrafficNode>;
}

/**
 * The order the table opens in: what fails first, then calls by rate, then bare network links by
 * bytes. A link that only OBI saw is background detail next to a measured call.
 */
export function compareEdges(a: TrafficEdge, b: TrafficEdge): number {
  const num = (v: number | undefined) => (hasNumber(v) ? v : -1);
  const bad = (e: TrafficEdge) => (hasNumber(e.failedRatio) ? Math.max(0, e.failedRatio) : 0);
  return (
    bad(b) - bad(a) ||
    Number(a.kind === "network") - Number(b.kind === "network") ||
    num(b.rps) - num(a.rps) ||
    num(b.bytesPerSec) - num(a.bytesPerSec) ||
    edgeRowId(a).localeCompare(edgeRowId(b))
  );
}

/** The namespace part of a label ("shop/") and the rest, so the name stands out; "" when the label has none. */
export function splitLabel(n: TrafficNode | undefined, fallbackId: string, opts: { showNs?: boolean; routeNs?: string } = {}): [ns: string, name: string] {
  const full = nodeBaseLabel(n, fallbackId, opts);
  const pre = n && isDescribableNode(n) ? `${n.namespace}/` : "";
  return pre && full.startsWith(pre) ? [pre, full.slice(pre.length)] : ["", full];
}

export const isUntraced = (n: TrafficNode | undefined): boolean => !!n && isDescribableNode(n) && !n.traced;

/** Builds table columns (conditional on data presence) and formatted rows. */
export function buildTrafficTable(
  nodes: readonly TrafficNode[],
  edges: readonly TrafficEdge[],
  opts: { showNs?: boolean; routeNs?: string } = {},
): TrafficTableSpec {
  const nodeById = new Map<string, TrafficNode>(nodes.map((n) => [n.id, n]));
  const edgeById = new Map<string, TrafficEdge>();
  const hasUndirected = edges.some((e) => !e.directed);
  const hasRps = edges.some((e) => hasNumber(e.rps));
  const hasFailed = edges.some((e) => hasNumber(e.failedRatio));
  const hasBytes = edges.some((e) => hasNumber(e.bytesPerSec));

  const colNames: string[] = ["FROM"];
  if (hasUndirected) colNames.push("DIR");
  colNames.push("TO");
  if (hasRps) colNames.push("RPS");
  if (hasFailed) colNames.push("FAILED");
  if (hasBytes) colNames.push("BYTES/S");
  colNames.push("KIND");

  const cols: Col[] = colNames.map((name) => ({ name, type: "string", priority: 0 }));
  const rows: Row[] = [...edges].sort(compareEdges).map((e, i) => {
    const uid = edgeRowId(e);
    edgeById.set(uid, e);
    const fromNode = nodeById.get(e.from);
    const toNode = nodeById.get(e.to);
    const fromText = nodeBaseLabel(fromNode, e.from, opts);
    const toText = nodeBaseLabel(toNode, e.to, opts);
    const cells: string[] = [fromText];
    if (hasUndirected) cells.push(e.directed ? "->" : "<->");
    cells.push(toText);
    if (hasRps) cells.push(formatRps(e.rps));
    if (hasFailed) cells.push(formatFailed(e.failedRatio));
    if (hasBytes) cells.push(formatBytesPerSec(e.bytesPerSec));
    cells.push(edgeKindLabel(e.kind));
    return {
      uid,
      // The default order of a table is by namespace and name: the rank makes it compareEdges.
      ns: "",
      name: `${String(i).padStart(5, "0")} ${fromText} -> ${toText}`,
      cells,
    };
  });

  return { cols, rows, edgeById, nodeById };
}

export function edgeRowState(edge: TrafficEdge | undefined): RowState {
  const sev = failSeverity(edge?.failedRatio);
  return sev === "err" ? "st-err" : sev === "warn" ? "st-warn" : "st-ok";
}

export function edgeCellClass(
  col: string,
  text: string,
  edge: TrafficEdge | undefined,
  nodeById: ReadonlyMap<string, TrafficNode>,
): string | undefined {
  if (!edge) return undefined;
  if (col === "TO" || col === "FROM") return isUntraced(nodeById.get(col === "TO" ? edge.to : edge.from)) ? "tm-untraced" : undefined;
  if (col === "FAILED") {
    const sev = failSeverity(edge.failedRatio);
    if (sev !== "ok") return sev === "err" ? "tm-cell-err" : "tm-cell-warn";
    return "tm-faint";
  }
  return col === "KIND" || text === "-" ? "tm-faint" : undefined;
}

// ---- Empty states per code ----

export interface EmptyStateInfo {
  title: string;
  nextStep: string;
  action?: "metrics" | "guide" | "window" | "retry";
}

export function emptyStateFor(code: TrafficCode | undefined, message: string | undefined, window: TrafficWindow): EmptyStateInfo {
  switch (code) {
    case "no_source":
      return {
        title: message || "No metrics source is configured for this cluster.",
        nextStep: "Configure a Prometheus or VictoriaMetrics source in Admin > Clusters > Edit > Metrics source.",
        action: "metrics",
      };
    case "no_series":
      return {
        title: message || "No service graph or network flow metrics found in the metrics source.",
        nextStep: "Enable the OpenTelemetry Collector service_graph connector (or OBI DaemonSet) and scrape it from Prometheus. See :guide for setup steps.",
        action: "guide",
      };
    case "no_labels":
      return {
        title: message || "Traffic metrics are missing Kubernetes namespace and workload labels.",
        nextStep: "Enable the k8s_attributes processor in the first Collector and add k8s.* dimensions to the service_graph connector (see :guide).",
        action: "guide",
      };
    case "no_traffic":
      return {
        title: message || `No traffic seen in the last ${window}.`,
        nextStep: "Try a wider window with t, switch namespace with 0-9 or :traffic all, or check that services are receiving traffic. No arrow means not seen, not unused.",
        action: "window",
      };
    case "unreachable":
      return {
        title: message || "The metrics source could not be reached.",
        nextStep: "Check the cluster's Metrics source settings and press r to try again.",
        action: "retry",
      };
    default:
      return {
        title: message || "Traffic map data is not available for this cluster.",
        nextStep: "Check the Traffic map and Metrics source settings in Admin > Clusters > Edit, or press r to try again.",
        action: "metrics",
      };
  }
}

// ---- Delete / Scale-to-0 callers notice ----

export interface CallersNotice {
  text: string;
  hasCallers: boolean;
}

const MAX_NAMED_CALLERS = 5;

/** Formats /api/traffic/callers for Delete and Scale-to-0 dialogs; null when unsupported or unhelpful. */
export function formatCallersNotice(res: TrafficCallers | null | undefined, targetNs?: string): CallersNotice | null {
  if (!res || !res.supported) return null;
  const seen = new Set<string>();
  const names: string[] = [];
  let hasOtherNs = !!res.otherNamespaces;
  let hasUntraced = !!res.untracedCaller;

  for (const c of res.callers ?? []) {
    const n = c.node;
    if (!n) continue;
    if (n.kind === "OtherNamespaces") {
      hasOtherNs = true;
      continue;
    }
    if (n.kind === "UntracedCaller") {
      hasUntraced = true;
      continue;
    }
    const label = nodeBaseLabel(n, n.id, { routeNs: targetNs });
    if (label && !seen.has(label)) {
      seen.add(label);
      names.push(label);
    }
  }

  if (names.length === 0 && !hasOtherNs && !hasUntraced) {
    return {
      hasCallers: false,
      text: "No caller seen in 24 h. Callers without tracing are not visible, so this does not prove it is unused.",
    };
  }

  const parts: string[] = [];
  if (names.length > 0) {
    const shown = names.slice(0, MAX_NAMED_CALLERS).join(", ");
    const extra = names.length > MAX_NAMED_CALLERS ? ` (+${names.length - MAX_NAMED_CALLERS} more)` : "";
    parts.push(`${shown}${extra}`);
  }
  if (hasOtherNs) parts.push("callers in other namespaces");
  if (hasUntraced) parts.push("untraced callers");

  let who: string;
  if (parts.length === 1) who = parts[0]!;
  else if (parts.length === 2) who = `${parts[0]} and ${parts[1]}`;
  else who = `${parts[0]}, ${parts[1]} and ${parts[2]}`;

  return {
    hasCallers: true,
    text: `Called by ${who} in the last 24 h.`,
  };
}
