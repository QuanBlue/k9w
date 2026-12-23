// The sizing report of :rightsizing (GET /api/rightsizing/report, POST /api/rightsizing/projection):
// its types, the options the person sets (kept in this browser), and the rows of each tab. The
// arithmetic runs on the server; this only reads, shows and exports it. CPU is millicores, memory
// and volumes bytes; the tables show cores and GiB.

import { request } from "./api";
import type { Period, SizingRow } from "./rightsizing";
import { cpuText, memText } from "./rightsizing";
import type { Col, Row } from "./ws/protocol";

// ---- the report ----

export type Section = "workloads" | "pvcs" | "nodes";

export interface ReportParams {
  headroomPercent: number;
  horizonDays: number;
  pvcStepGiB: number;
  pvcStepLargeGiB: number;
  pvcStepAboveGiB: number;
  targetUtilisationPercent: number;
}

export interface NsTotals {
  namespace: string;
  containers: number;
  collecting: number;
  cpuRequest: number;
  cpuLimit: number;
  cpuP95: number;
  cpuSuggested: number;
  memRequest: number;
  memLimit: number;
  memP95: number;
  memSuggested: number;
}

export interface WorkloadsSection {
  available: boolean;
  message?: string;
  /** Why no container has usage although the source answers, and what to do. */
  noData?: string;
  minHours: number;
  coveredHours: number;
  rows: SizingRow[];
  truncated?: boolean;
  byNamespace: NsTotals[];
  total: NsTotals;
}

export interface PvcRow {
  namespace: string;
  name: string;
  storageClass: string;
  phase: string;
  volume?: string;
  specBytes: number;
  statusBytes: number;
  capacityBytes: number;
  usage?: { usedNow: number; p95: number; max: number; atStart: number; hasStart: boolean };
  status: "over" | "under" | "ok" | "no-data";
  growthPerDay: number;
  growthSource: "period" | "trend" | "none";
  suggestedBytes: number;
}

export interface PvcTotal {
  key: string;
  count: number;
  noData: number;
  beforeBytes: number;
  afterBytes: number;
  usedBytes: number;
}

export interface PvcSection {
  available: boolean;
  message?: string;
  noData?: string;
  listError?: string;
  horizonDays: number;
  rows: PvcRow[];
  truncated?: boolean;
  byNamespace: PvcTotal[];
  byStorageClass: PvcTotal[];
  total: PvcTotal;
}

interface Res {
  cpuMilli: number;
  memBytes: number;
}

export interface NodeRow {
  name: string;
  roles: string[];
  zone?: string;
  instanceType?: string;
  ready: boolean;
  unschedulable?: boolean;
  capacity: Res & { diskBytes: number };
  allocatable: Res & { diskBytes: number };
  pods?: number;
  requests?: Res;
  limits?: Res;
  usage?: { source: string; cpuP95: number; cpuMax: number; memP95: number; memMax: number };
}

export interface NodeSection {
  available: boolean;
  message?: string;
  usageAvailable: boolean;
  usageMessage?: string;
  usageSource?: string;
  podsKnown: boolean;
  podsMessage?: string;
  rows: NodeRow[];
  truncated?: boolean;
  total: { count: number; workers: number; capacity: Res; allocatable: Res; requests: Res; limits: Res; usageP95: Res; usageMaxSum: Res };
}

export interface Need {
  byCpu: number;
  byMem: number;
  nodes: number;
  limit: string;
}

export interface Workers {
  vm: { vcpu: number; ramGiB: number };
  utilisation: number;
  byCurrentRequests: Need;
  bySuggestedRequests: Need;
  byP95: Need;
}

export interface FullReport {
  cluster: string;
  namespace?: string;
  period: Period;
  periods: Period[];
  source: string;
  params: ReportParams;
  generatedAt: string;
  sections: Section[];
  errors?: string[];
  workloads?: WorkloadsSection;
  pvcs?: PvcSection;
  nodes?: NodeSection;
  workers?: Workers;
}

// ---- options ----

/** What the person sets for the report. Text, so that an empty field means the admin's default. */
export interface SizingOpts {
  headroom: string;
  horizon: string;
  vcpu: string;
  ramGiB: string;
  target: string;
}

export const EMPTY_OPTS: SizingOpts = { headroom: "", horizon: "", vcpu: "", ramGiB: "", target: "" };

const OPTS_KEY = "k9w.sizing.opts";
const PROJ_KEY = "k9w.sizing.projection";

function store(): Storage | null {
  try {
    return typeof localStorage === "undefined" ? null : localStorage;
  } catch {
    return null;
  }
}

export function loadOpts(): SizingOpts {
  try {
    const v = JSON.parse(store()?.getItem(OPTS_KEY) ?? "null") as Partial<SizingOpts> | null;
    const o = { ...EMPTY_OPTS };
    for (const k of Object.keys(o) as (keyof SizingOpts)[]) if (typeof v?.[k] === "string") o[k] = v[k]!;
    return optsProblem(o) ? { ...EMPTY_OPTS } : o;
  } catch {
    return { ...EMPTY_OPTS };
  }
}

export function saveOpts(o: SizingOpts): void {
  try {
    store()?.setItem(OPTS_KEY, JSON.stringify(o));
  } catch {
    // storage full or blocked: the options last for this page only
  }
}

const isNum = (s: string) => /^\d+(\.\d+)?$/.test(s.trim());

function range(name: string, s: string, lo: number, hi: number, whole = false): string | null {
  const t = s.trim();
  if (!t) return null;
  if (!isNum(t) || (whole && !/^\d+$/.test(t))) return `${name}: a ${whole ? "whole " : ""}number`;
  const n = Number(t);
  return n < lo || n > hi ? `${name}: from ${lo} to ${hi}` : null;
}

/** Why these options cannot be sent, or null. The machine size needs both numbers or neither. */
export function optsProblem(o: SizingOpts): string | null {
  const own = range("headroom", o.headroom, 0, 200) ?? range("horizon", o.horizon, 1, 1095, true) ?? range("target utilisation", o.target, 1, 100) ?? range("machine vCPU", o.vcpu, 0.001, 4096) ?? range("machine RAM", o.ramGiB, 0.001, 65536);
  if (own) return own;
  if (!!o.vcpu.trim() !== !!o.ramGiB.trim()) return "machine size: give both the vCPU and the RAM (GiB), or neither";
  return null;
}

/** The machine size of the options, if both are set. */
export function vmOf(o: SizingOpts): { vcpu: number; ramGiB: number } | null {
  return o.vcpu.trim() && o.ramGiB.trim() ? { vcpu: Number(o.vcpu), ramGiB: Number(o.ramGiB) } : null;
}

export function reportPath(ns: string, period: Period, o: SizingOpts, sections: readonly Section[]): string {
  const q = new URLSearchParams({ namespace: ns, period, sections: sections.join(",") });
  if (o.headroom.trim()) q.set("headroom", o.headroom.trim());
  if (o.horizon.trim()) q.set("horizon", o.horizon.trim());
  if (o.target.trim()) q.set("target", o.target.trim());
  if (vmOf(o)) {
    q.set("vcpu", o.vcpu.trim());
    q.set("ramGiB", o.ramGiB.trim());
  }
  return `/api/rightsizing/report?${q}`;
}

export const getSizingReport = (
  ns: string,
  period: Period,
  o: SizingOpts,
  sections: readonly Section[],
  r: { background?: boolean; signal?: AbortSignal } = {},
) => request<FullReport>(reportPath(ns, period, o, sections), r);

/** The title of the report: the period, the headroom and the source. */
export function titleText(r: Pick<FullReport, "period" | "source" | "params"> | null, extra: string[] = []): string {
  if (!r) return "";
  return [r.period, `headroom ${r.params.headroomPercent}%`, ...extra, r.source && r.source !== "none" ? `from ${r.source}` : ""].filter(Boolean).join(" · ");
}

// ---- projection ----

export interface ProjTarget {
  label: string;
  users: string;
}

export interface ProjNs {
  namespace: string;
  current: string;
  /** Users by target, in the order of the targets. */
  users: string[];
}

/** What the person types on the projection page. */
export interface ProjInput {
  current: string;
  targets: ProjTarget[];
  perNamespace: ProjNs[];
}

export const emptyProjection = (): ProjInput => ({ current: "", targets: ["Q1", "Q2", "Q3", "Q4"].map((label) => ({ label, users: "" })), perNamespace: [] });

export function loadProjection(cluster: string): ProjInput {
  try {
    const all = JSON.parse(store()?.getItem(PROJ_KEY) ?? "{}") as Record<string, Partial<ProjInput>>;
    const v = all[cluster || "default"];
    if (!v || !Array.isArray(v.targets)) return emptyProjection();
    const s = (x: unknown) => (typeof x === "string" ? x : "");
    const targets = v.targets.slice(0, 24).map((t) => ({ label: s(t?.label), users: s(t?.users) }));
    const perNamespace = (Array.isArray(v.perNamespace) ? v.perNamespace : []).slice(0, 200).map((n) => ({ namespace: s(n?.namespace), current: s(n?.current), users: targets.map((_, i) => s(n?.users?.[i])) }));
    return { current: s(v.current), targets, perNamespace };
  } catch {
    return emptyProjection();
  }
}

export function saveProjection(cluster: string, p: ProjInput): void {
  try {
    const all = JSON.parse(store()?.getItem(PROJ_KEY) ?? "{}") as Record<string, ProjInput>;
    all[cluster || "default"] = p;
    store()?.setItem(PROJ_KEY, JSON.stringify(all));
  } catch {
    // storage full or blocked
  }
}

export interface Measures {
  cpuRequest: number;
  cpuP95: number;
  cpuSuggested: number;
  memRequest: number;
  memP95: number;
  memSuggested: number;
  pvcBefore: number;
  pvcAfter: number;
}

export interface ProjRow {
  label: string;
  users: number;
  factor: number;
  totals: Measures;
  perUser: { cpuMilli: number; memMiB: number; pvcGiB: number };
  workersSuggested?: Need;
  workersP95?: Need;
}

export interface ProjectionResult {
  cluster: string;
  total: Measures;
  params: ReportParams;
  rows: ProjRow[];
  errors?: string[];
}

const whole = (s: string) => /^\d{1,10}$/.test(s.trim());

/** Why the typed users cannot be sent, or null. */
export function projectionProblem(p: ProjInput): string | null {
  if (!whole(p.current) || Number(p.current) < 1) return "current users: a whole number above 0";
  if (p.targets.length > 24) return "at most 24 rows";
  for (const t of p.targets) if (t.users.trim() && !whole(t.users)) return `${t.label || "row"}: users must be a whole number`;
  for (const n of p.perNamespace) {
    if (!n.namespace.trim()) return "a namespace row needs the namespace";
    if (!whole(n.current) || Number(n.current) < 1) return `${n.namespace}: current users must be a whole number above 0`;
    for (const u of n.users) if (u.trim() && !whole(u)) return `${n.namespace}: users must be whole numbers`;
  }
  return null;
}

/** The body of the projection call: rows without users are left out. */
export function projectionBody(p: ProjInput, ns: string, period: Period, o: SizingOpts) {
  const used = p.targets.map((t, i) => ({ t, i })).filter(({ t }) => t.users.trim());
  const vm = vmOf(o);
  return {
    ...(ns ? { namespace: ns } : {}),
    period,
    ...(o.headroom.trim() ? { headroom: Number(o.headroom) } : {}),
    ...(o.horizon.trim() ? { horizon: Number(o.horizon) } : {}),
    ...(o.target.trim() ? { targetUtilisation: Number(o.target) } : {}),
    users: { current: Number(p.current), targets: used.map(({ t }, k) => ({ label: t.label.trim() || `Row ${k + 1}`, users: Number(t.users) })) },
    ...(p.perNamespace.length
      ? {
          perNamespace: p.perNamespace.map((n) => ({
            namespace: n.namespace.trim(),
            current: Number(n.current),
            targets: used.filter(({ i }) => n.users[i]?.trim()).map(({ t, i }, k) => ({ label: t.label.trim() || `Row ${k + 1}`, users: Number(n.users[i]) })),
          })),
        }
      : {}),
    ...(vm ? { vm } : {}),
  };
}

export const getProjection = (body: ReturnType<typeof projectionBody>) => request<ProjectionResult>("/api/rightsizing/projection", { method: "POST", body });

// ---- numbers ----

const GIB = 1024 ** 3;

export const toGiB = (b: number) => b / GIB;
export const gibText = (b: number, signed = false) => {
  const v = (Math.round((b / GIB) * 10) / 10).toFixed(1);
  return signed && b > 0 ? `+${v}` : v === "-0.0" ? "0.0" : v;
};
export const coresText = (milli: number) => (milli / 1000).toFixed(2);
/** A request or limit that is not set is -1. */
const setCores = (m: number) => (m < 0 ? "-" : coresText(m));
const setGiB = (b: number) => (b < 0 ? "-" : gibText(b));

/** Numbers print as 1 decimal at most for counts of machines: 8 or 8.5. */
export const plain = (n: number) => String(Math.round(n * 1000) / 1000);

// ---- tabs ----

export type Tab = "workloads" | "volumes" | "nodes" | "projection";
export type Group = "rows" | "namespace" | "class";

export const TABS: readonly { id: Tab; title: string; section?: Section }[] = [
  { id: "workloads", title: "Workloads", section: "workloads" },
  { id: "volumes", title: "Volumes", section: "pvcs" },
  { id: "nodes", title: "Nodes", section: "nodes" },
  { id: "projection", title: "Projection" },
];

export const groupsOf = (t: Tab): readonly Group[] => (t === "workloads" ? ["rows", "namespace"] : t === "volumes" ? ["rows", "namespace", "class"] : ["rows"]);
export const nextGroup = (t: Tab, g: Group): Group => {
  const all = groupsOf(t);
  return all[(all.indexOf(g) + 1) % all.length]!;
};
export const groupText = (g: Group) => (g === "namespace" ? "by namespace" : g === "class" ? "by StorageClass" : "");
/** What one row of the tab stands for now, shown in the frame title instead of "all". */
export const groupTitle = (t: Tab, g: Group): string =>
  g === "namespace" ? "namespace" : g === "class" ? "StorageClass" : t === "volumes" ? "PVC" : t === "nodes" ? "node" : "workload";

const names = (list: readonly string[]): Col[] => list.map((name) => ({ name, type: NUMERIC_COLS.includes(name) || /^(CPU|MEM)\//.test(name) ? "number" : "string", priority: 0 }));

/** The figures of these columns sort as numbers (table/sort.ts). */
export const NUMERIC_COLS = ["SIZE", "USED", "P95", "MAX", "GROWTH/D", "AFTER", "DIFF", "VCPU", "RAM", "PODS", "COUNT", "NODATA", "CONTAINERS", "COLLECTING"];

// workloads, in detail: those of the old view.
export const GROUP_WL_COLS = names(["NAME", "CONTAINERS", "COLLECTING", "CPU/R", "CPU/L", "CPU/P", "CPU/S", "MEM/R", "MEM/L", "MEM/P", "MEM/S"]);

export function nsRows(list: readonly NsTotals[]): Row[] {
  return list.map((t) => ({
    uid: t.namespace,
    ns: "",
    name: t.namespace,
    cells: [t.namespace, String(t.containers), String(t.collecting), cpuText(t.cpuRequest), cpuText(t.cpuLimit), cpuText(t.cpuP95), cpuText(t.cpuSuggested), memText(t.memRequest), memText(t.memLimit), memText(t.memP95), memText(t.memSuggested)],
  }));
}

export const VOL_COLS = names(["NAME", "STORAGECLASS", "PHASE", "SIZE", "USED", "P95", "MAX", "GROWTH/D", "AFTER", "DIFF", "VERDICT"]);
export const VOL_GROUP_COLS = names(["NAME", "COUNT", "NODATA", "SIZE", "USED", "AFTER", "DIFF"]);

export const pvcId = (r: Pick<PvcRow, "namespace" | "name">) => `${r.namespace}/${r.name}`;
export const verdictText = (s: PvcRow["status"]) => (s === "no-data" ? "no data" : s);

export function volumeRows(list: readonly PvcRow[]): Row[] {
  return list.map((r) => {
    const u = r.usage;
    const have = r.status !== "no-data" && !!u;
    return {
      uid: pvcId(r),
      ns: r.namespace,
      name: r.name,
      cells: [
        r.name,
        r.storageClass || "-",
        r.phase || "-",
        r.capacityBytes > 0 ? gibText(r.capacityBytes) : "-",
        have ? gibText(u.usedNow) : "-",
        have ? gibText(u.p95) : "-",
        have ? gibText(u.max) : "-",
        have && r.growthSource !== "none" ? (Math.round((r.growthPerDay / GIB) * 100) / 100).toFixed(2) : "-",
        r.capacityBytes > 0 || r.suggestedBytes > 0 ? gibText(r.suggestedBytes) : "-",
        have ? gibText(r.suggestedBytes - r.capacityBytes, true) : "-",
        verdictText(r.status),
      ],
    };
  });
}

export function volumeGroupRows(list: readonly PvcTotal[]): Row[] {
  return list.map((t) => ({
    uid: t.key,
    ns: "",
    name: t.key || "-",
    cells: [t.key || "-", String(t.count), String(t.noData), gibText(t.beforeBytes), gibText(t.usedBytes), gibText(t.afterBytes), gibText(t.afterBytes - t.beforeBytes, true)],
  }));
}

export const NODE_COLS = names(["NAME", "STATUS", "ROLE", "ZONE", "TYPE", "VCPU", "RAM", "CPU/R", "CPU/L", "MEM/R", "MEM/L", "CPU/P", "CPU/X", "MEM/P", "MEM/X", "PODS"]);

export function nodeRows(list: readonly NodeRow[]): Row[] {
  return list.map((n) => {
    const u = n.usage;
    return {
      uid: n.name,
      ns: "",
      name: n.name,
      cells: [
        n.name,
        n.ready ? (n.unschedulable ? "Ready,SchedulingDisabled" : "Ready") : "NotReady",
        n.roles.join(",") || "-",
        n.zone || "-",
        n.instanceType || "-",
        plain(n.capacity.cpuMilli / 1000),
        gibText(n.capacity.memBytes),
        n.requests ? coresText(n.requests.cpuMilli) : "-",
        n.limits ? coresText(n.limits.cpuMilli) : "-",
        n.requests ? gibText(n.requests.memBytes) : "-",
        n.limits ? gibText(n.limits.memBytes) : "-",
        u ? coresText(u.cpuP95) : "-",
        u ? coresText(u.cpuMax) : "-",
        u ? gibText(u.memP95) : "-",
        u ? gibText(u.memMax) : "-",
        n.pods === undefined ? "-" : String(n.pods),
      ],
    };
  });
}

// ---- the lines under the tables ----

export function workloadsFoot(t: NsTotals, noData = false): string {
  if (noData) return `Total ${t.containers} containers (no usage data) · CPU request ${setCores(t.cpuRequest)} cores · MEM request ${setGiB(t.memRequest)} GiB (all replicas)`;
  return `Total ${t.containers} containers (${t.collecting} collecting) · CPU request ${setCores(t.cpuRequest)} · p95 ${setCores(t.cpuP95)} · suggested ${setCores(t.cpuSuggested)} cores · MEM request ${setGiB(t.memRequest)} · p95 ${setGiB(t.memP95)} · suggested ${setGiB(t.memSuggested)} GiB (all replicas)`;
}

export function volumesFoot(t: PvcTotal): string {
  const noData = t.noData ? ` (${t.noData} without data)` : "";
  return `Total ${t.count} volumes${noData} · size ${gibText(t.beforeBytes)} GiB · used ${gibText(t.usedBytes)} · after ${gibText(t.afterBytes)} · difference ${gibText(t.afterBytes - t.beforeBytes, true)} GiB`;
}

const needText = (n: Need) => `${n.nodes}${n.nodes && n.limit ? ` (${n.limit})` : ""}`;

/** "workers needed for VM 8/32 at 70%: by requests N, by suggested N, by p95 N", or how to ask for it. */
export function workersLine(w: Workers | undefined, vm: { vcpu: number; ramGiB: number } | null): string {
  if (!vm) return "Press o to give a machine size (vCPU and RAM) and see how many workers are needed.";
  if (!w) return "";
  return `Workers needed for VM ${plain(w.vm.vcpu)}/${plain(w.vm.ramGiB)} at ${plain(w.utilisation * 100)}%: by requests ${needText(w.byCurrentRequests)}, by suggested ${needText(w.bySuggestedRequests)}, by p95 ${needText(w.byP95)}`;
}

export function nodesFoot(s: NodeSection): string {
  const t = s.total;
  return `Total ${t.count} nodes (${t.workers} workers) · allocatable ${plain(t.allocatable.cpuMilli / 1000)} vCPU, ${gibText(t.allocatable.memBytes)} GiB` + (s.podsKnown ? ` · requests ${coresText(t.requests.cpuMilli)} vCPU, ${gibText(t.requests.memBytes)} GiB` : "");
}


// ---- the projection page ----

export const PROJ_HEAD = ["", "USERS", "FACTOR", "CPU/R", "CPU/P", "CPU/S", "MEM/R", "MEM/P", "MEM/S", "PVC BEFORE", "PVC AFTER", "CPU m/USER", "MEM MiB/USER", "PVC GiB/USER", "WORKERS (SUGG.)", "WORKERS (P95)"];

const perUserText = (n: number, d: number) => (n ? n.toFixed(d) : "0");

/** The rows of the result: "Now", then one per target. CPU in cores, memory and volumes in GiB. */
export function projectionCells(current: number, r: ProjectionResult): string[][] {
  const line = (label: string, users: number, factor: number, m: Measures, per: ProjRow["perUser"], ws?: Need, wp?: Need): string[] => [
    label,
    String(users),
    plain(Math.round(factor * 1000) / 1000),
    coresText(m.cpuRequest),
    coresText(m.cpuP95),
    coresText(m.cpuSuggested),
    gibText(m.memRequest),
    gibText(m.memP95),
    gibText(m.memSuggested),
    gibText(m.pvcBefore),
    gibText(m.pvcAfter),
    perUserText(per.cpuMilli, 2),
    perUserText(per.memMiB, 2),
    perUserText(per.pvcGiB, 3),
    ws ? needText(ws) : "-",
    wp ? needText(wp) : "-",
  ];
  const t = r.total;
  const now = { cpuMilli: current ? t.cpuSuggested / current : 0, memMiB: current ? t.memSuggested / current / 1048576 : 0, pvcGiB: current ? toGiB(t.pvcAfter) / current : 0 };
  return [line("Now", current, 1, t, now), ...r.rows.map((x) => line(x.label, x.users, x.factor, x.totals, x.perUser, x.workersSuggested, x.workersP95))];
}

/** Offers bytes as a file download. */
export function downloadBytes(name: string, mime: string, bytes: Uint8Array): void {
  const url = URL.createObjectURL(new Blob([bytes as BlobPart], { type: mime }));
  const a = document.createElement("a");
  a.href = url;
  a.download = name;
  a.rel = "noopener";
  document.body.append(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 10_000);
}
