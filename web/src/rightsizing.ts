// Right-sizing (:rightsizing): the report of the server, the rows of its table and
// the change that applying a suggestion makes. CPU is millicores and memory bytes,
// -1 is a request or limit that is not set. The rule itself runs on the server.

import { objectAction, objectPath, request } from "./api";
import type { Col, Row } from "./ws/protocol";

/** The route resource of the view: /ns/<namespace>/rightsizing (not a Kubernetes resource). */
export const RIGHTSIZING_RES = "rightsizing";

export interface Resources {
  cpuRequest: number;
  cpuLimit: number;
  memRequest: number;
  memLimit: number;
}

export interface SizingRow {
  namespace: string;
  kind: string;
  name: string;
  container: string;
  /** A sidecar listed under initContainers. */
  init?: boolean;
  replicas: number;
  current: Resources;
  usage: { cpuP95: number; memP95: number; memMax: number; hours: number };
  status: "over" | "under" | "ok" | "collecting";
  suggested: Resources;
  oomRisk?: boolean;
  throttle?: boolean;
  /** What one replica would free. */
  cpuSave: number;
  memSave: number;
}

export interface SizingReport {
  supported: boolean;
  message?: string;
  source?: string;
  minHours: number;
  /** What the numbers cover, and the periods this source can answer. */
  period: Period;
  periods: Period[];
  /** The most data any container has within the period, in hours. */
  coveredHours: number;
  errors?: string[];
  truncated?: boolean;
  rows: SizingRow[];
}

export type Period = "1d" | "7d" | "30d" | "90d" | "180d";
export const PERIODS: readonly Period[] = ["1d", "7d", "30d", "90d", "180d"];
export const DEFAULT_PERIOD: Period = "7d";
/** Periods only a Prometheus can answer: k9w's own samples are kept for 30 days. */
export const NEEDS_PROMETHEUS: readonly Period[] = ["90d", "180d"];

export const getRightSizing = (ns: string, period: Period, o: { background?: boolean } = {}) =>
  request<SizingReport>(`/api/rightsizing?namespace=${encodeURIComponent(ns)}&period=${period}`, o);

/** The period after cur among those the source offers (the first one after the last), and what was skipped. */
export function nextPeriod(cur: Period, offered: readonly Period[] | undefined): { period: Period; skipped: Period[] } {
  const ok = offered?.length ? offered : PERIODS.filter((p) => !NEEDS_PROMETHEUS.includes(p));
  const i = PERIODS.indexOf(cur);
  const skipped: Period[] = [];
  for (let n = 1; n <= PERIODS.length; n++) {
    const p = PERIODS[(i + n) % PERIODS.length]!;
    if (ok.includes(p)) return { period: p, skipped };
    skipped.push(p);
  }
  return { period: cur, skipped: [] };
}

const hoursText = (h: number) => (h < 48 ? `${Math.floor(h)}h` : `${Math.floor(h / 24)}d`);

/** "7d", or "3d of 30d" while the data covers less of the period. */
export function periodText(r: Pick<SizingReport, "period" | "coveredHours">): string {
  const days = Number.parseInt(r.period, 10);
  return r.coveredHours < days * 24 * 0.97 ? `${hoursText(r.coveredHours)} of ${r.period}` : r.period;
}

const MI = 1 << 20;
export const cpuText = (m: number) => (m < 0 ? "-" : `${m}m`);
export const memText = (bytes: number) => (bytes < 0 ? "-" : `${Math.ceil(bytes / MI)}Mi`);

export const sizingId = (r: SizingRow) => `${r.namespace}/${r.kind}/${r.name}/${r.container}`;

/** over, under (with why), ok, or how much data there is so far. */
export function statusText(r: SizingRow, minHours: number, noData = false): string {
  if (noData) return "no usage data";
  if (r.status === "collecting") return `collecting data (${Math.floor(r.usage.hours)}h of ${minHours}h)`;
  const why = [r.oomRisk ? "OOM risk" : "", r.throttle ? "throttling" : ""].filter(Boolean).join(", ");
  return why ? `${r.status} (${why})` : r.status;
}

// The CPU and MEM names sort by size (table/sort.ts): /R request, /L limit, /P p95,
// /X the memory peak, /S suggested request, /W what all replicas would free.
const COL_NAMES = ["NAME", "KIND", "CONTAINER", "STATUS", "CPU/R", "CPU/L", "CPU/P", "CPU/S", "MEM/R", "MEM/L", "MEM/P", "MEM/X", "MEM/S", "CPU/W", "MEM/W"];

export const SIZING_COLS: Col[] = COL_NAMES.map((name) => ({ name, type: "string", priority: 0 }));

export function sizingRows(rows: readonly SizingRow[], minHours: number, noData = false): Row[] {
  return rows.map((r) => {
    const data = r.status !== "collecting";
    const used = (text: string) => (r.usage.hours > 0 ? text : "-");
    return {
      uid: sizingId(r),
      ns: r.namespace,
      name: r.name,
      cells: [
        r.name,
        r.kind,
        r.container,
        statusText(r, minHours, noData),
        cpuText(r.current.cpuRequest),
        cpuText(r.current.cpuLimit),
        used(cpuText(r.usage.cpuP95)),
        data ? cpuText(r.suggested.cpuRequest) : "-",
        memText(r.current.memRequest),
        memText(r.current.memLimit),
        used(memText(r.usage.memP95)),
        used(memText(r.usage.memMax)),
        data ? memText(r.suggested.memRequest) : "-",
        r.cpuSave > 0 ? cpuText(r.cpuSave * r.replicas) : "-",
        r.memSave > 0 ? memText(r.memSave * r.replicas) : "-",
      ],
    };
  });
}

export function totalSaving(rows: readonly SizingRow[]): { cpu: number; mem: number } {
  return rows.reduce((t, r) => ({ cpu: t.cpu + r.cpuSave * r.replicas, mem: t.mem + r.memSave * r.replicas }), { cpu: 0, mem: 0 });
}

export interface Change {
  /** "requests.cpu" and so on. */
  field: string;
  from: string;
  to: string;
}

export interface ContainerChange {
  name: string;
  init?: boolean;
  requests: Record<string, string>;
  limits: Record<string, string>;
}

const FIELDS: [keyof Resources, "requests" | "limits", "cpu" | "memory"][] = [
  ["cpuRequest", "requests", "cpu"],
  ["memRequest", "requests", "memory"],
  ["cpuLimit", "limits", "cpu"],
  ["memLimit", "limits", "memory"],
];

/** What applying the suggestion of a container changes: only values that differ. */
export function changesOf(r: SizingRow): Change[] {
  if (r.status !== "over" && r.status !== "under") return [];
  return FIELDS.flatMap(([key, kind, res]) => {
    const text = res === "cpu" ? cpuText : memText;
    const to = r.suggested[key];
    if (to < 0 || to === r.current[key]) return [];
    return [{ field: `${kind}.${res}`, from: text(r.current[key]), to: text(to) }];
  });
}

/** The body of the apply call for these containers of one workload. */
export function applyBody(rows: readonly SizingRow[]): ContainerChange[] {
  return rows.flatMap((r) => {
    const changes = changesOf(r);
    if (!changes.length) return [];
    const out: ContainerChange = { name: r.container, ...(r.init ? { init: true } : {}), requests: {}, limits: {} };
    for (const c of changes) {
      const [kind, res] = c.field.split(".") as ["requests" | "limits", string];
      out[kind][res] = c.to;
    }
    return [out];
  });
}

/** The containers of the workload of r that have something to apply. */
export const flaggedOf = (all: readonly SizingRow[], r: SizingRow) =>
  all.filter((x) => x.namespace === r.namespace && x.kind === r.kind && x.name === r.name && changesOf(x).length > 0);

/** The plural of the resource of a workload kind ("Deployment" -> "deployments"). */
export const resourceOf = (kind: string) => `${kind.toLowerCase()}s`;

export function applyRightSize(r: Pick<SizingRow, "kind" | "namespace" | "name">, containers: ContainerChange[]) {
  const path = objectPath({ group: "apps", version: "v1", resource: resourceOf(r.kind) }, r.namespace, r.name);
  return objectAction<{ containers: number }>("rightsize", path, { containers });
}
