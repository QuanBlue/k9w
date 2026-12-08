// The export of the sizing report: an .xlsx workbook with a sheet per section (Summary, Workloads,
// Volumes, Volumes by StorageClass, Nodes, Projection), or CSV (the table of one tab, or one file
// per section in a zip). Everything is made in the browser from the report on screen: no Secret
// and no token is in it (the report has none). Its own chunk, loaded when the person exports.

import type { Period } from "./rightsizing";
import { toGiB, verdictText, vmOf, type FullReport, type ProjectionResult, type ProjInput, type SizingOpts, type Tab } from "./sizing";
import { cellRef, colName, Style, xlsx, zip, type XCell, type XSheet } from "./xlsx";

export type ColType = "text" | "int" | "gib" | "cores" | "num";

export interface TCol {
  head: string;
  type: ColType;
  /** Subtotal and total rows add this column up. */
  sum?: boolean;
}

export type Cell = string | number | null;

export interface TRow {
  cells: Cell[];
  /** data (default), sub (the data rows above it since the last sub) or total (all the data rows). */
  kind?: "data" | "sub" | "total";
  /** A data row's formula by column, e.g. "I{r}-G{r}" with {r} the row number of the sheet. */
  formula?: Record<number, string>;
}

export interface Table {
  name: string;
  /** The file of the CSV of this table. */
  file: string;
  cols: TCol[];
  rows: TRow[];
  widths: number[];
}

export interface ExportData {
  cluster: string;
  namespace: string;
  period: Period;
  opts: SizingOpts;
  report: Partial<FullReport> & Pick<FullReport, "period" | "source" | "params" | "generatedAt">;
  projection?: { input: ProjInput; result: ProjectionResult };
  now?: Date;
}

const round = (n: number, d: number) => Math.round(n * 10 ** d) / 10 ** d;
const gib = (b: number) => round(toGiB(b), 4);
const cores = (m: number) => round(m / 1000, 3);
const effective = (req: number, lim: number) => (req >= 0 ? req : lim >= 0 ? lim : 0);

// ---- the tables ----

function workloads(r: NonNullable<ExportData["report"]["workloads"]>): Table {
  const cols: TCol[] = [
    { head: "NAMESPACE", type: "text" },
    { head: "KIND", type: "text" },
    { head: "NAME", type: "text" },
    { head: "CONTAINER", type: "text" },
    { head: "REPLICAS", type: "int" },
    { head: "CPU REQUEST (cores)", type: "cores", sum: true },
    { head: "CPU LIMIT (cores)", type: "cores", sum: true },
    { head: "CPU P95 (cores)", type: "cores", sum: true },
    { head: "CPU SUGGESTED (cores)", type: "cores", sum: true },
    { head: "MEM REQUEST (GiB)", type: "gib", sum: true },
    { head: "MEM LIMIT (GiB)", type: "gib", sum: true },
    { head: "MEM P95 (GiB)", type: "gib", sum: true },
    { head: "MEM MAX (GiB)", type: "gib", sum: true },
    { head: "MEM SUGGESTED (GiB)", type: "gib", sum: true },
    { head: "STATUS", type: "text" },
  ];
  const rows: TRow[] = [];
  const sorted = [...r.rows].sort((a, b) => a.namespace.localeCompare(b.namespace) || a.kind.localeCompare(b.kind) || a.name.localeCompare(b.name) || a.container.localeCompare(b.container));
  let cur = "";
  const close = () => cur && rows.push({ kind: "sub", cells: [`Total ${cur}`] });
  for (const w of sorted) {
    if (w.namespace !== cur) {
      close();
      cur = w.namespace;
    }
    const n = Math.max(w.replicas, 0);
    const collecting = w.status === "collecting";
    const times = (v: number, f: (x: number) => number): Cell => (v < 0 ? null : f(v * n));
    rows.push({
      cells: [
        w.namespace,
        w.kind,
        w.name,
        w.init ? `${w.container} (init)` : w.container,
        w.replicas,
        times(w.current.cpuRequest, cores),
        times(w.current.cpuLimit, cores),
        w.usage.hours > 0 ? cores(w.usage.cpuP95 * n) : null,
        cores((collecting ? effective(w.current.cpuRequest, w.current.cpuLimit) : Math.max(w.suggested.cpuRequest, 0)) * n),
        times(w.current.memRequest, gib),
        times(w.current.memLimit, gib),
        w.usage.hours > 0 ? gib(w.usage.memP95 * n) : null,
        w.usage.hours > 0 ? gib(w.usage.memMax * n) : null,
        gib((collecting ? effective(w.current.memRequest, w.current.memLimit) : Math.max(w.suggested.memRequest, 0)) * n),
        collecting ? "collecting" : w.status,
      ],
    });
  }
  close();
  if (rows.length) rows.push({ kind: "total", cells: ["Total"] });
  return { name: "Workloads", file: "workloads.csv", cols, rows, widths: [18, 12, 28, 16, 9, 12, 12, 12, 12, 12, 12, 12, 12, 12, 12] };
}

function volumes(s: NonNullable<ExportData["report"]["pvcs"]>): Table {
  const cols: TCol[] = [
    { head: "STT", type: "int" },
    { head: "NAMESPACE", type: "text" },
    { head: "NAME", type: "text" },
    { head: "VOLUME", type: "text" },
    { head: "STORAGECLASS", type: "text" },
    { head: "STATUS", type: "text" },
    { head: "SIZE BEFORE (GiB)", type: "gib", sum: true },
    { head: "USED (GiB)", type: "gib", sum: true },
    { head: "P95 (GiB)", type: "gib" },
    { head: "MAX (GiB)", type: "gib" },
    { head: "GROWTH/DAY (GiB)", type: "num" },
    { head: "SIZE AFTER (GiB)", type: "gib", sum: true },
    { head: "DIFF (GiB)", type: "gib", sum: true },
    { head: "VERDICT", type: "text" },
  ];
  const rows: TRow[] = [];
  const sorted = [...s.rows].sort((a, b) => a.namespace.localeCompare(b.namespace) || a.name.localeCompare(b.name));
  let cur = "";
  let n = 0;
  const close = () => cur && rows.push({ kind: "sub", cells: [null, `Total ${cur}`], formula: { 12: "L{r}-G{r}" } });
  for (const v of sorted) {
    if (v.namespace !== cur) {
      close();
      cur = v.namespace;
    }
    const u = v.status === "no-data" ? undefined : v.usage;
    rows.push({
      cells: [++n, v.namespace, v.name, v.volume ?? null, v.storageClass || null, v.phase || null, v.capacityBytes > 0 ? gib(v.capacityBytes) : null, u ? gib(u.usedNow) : null, u ? gib(u.p95) : null, u ? gib(u.max) : null, u && v.growthSource !== "none" ? round(toGiB(v.growthPerDay), 4) : null, gib(v.suggestedBytes), gib(v.suggestedBytes - v.capacityBytes), verdictText(v.status)],
      formula: { 12: "L{r}-G{r}" },
    });
  }
  close();
  if (rows.length) rows.push({ kind: "total", cells: [null, "Total"], formula: { 12: "L{r}-G{r}" } });
  return { name: "Volumes", file: "volumes.csv", cols, rows, widths: [6, 18, 30, 24, 16, 10, 14, 12, 10, 10, 14, 14, 12, 10] };
}

function byClass(s: NonNullable<ExportData["report"]["pvcs"]>): Table {
  const cols: TCol[] = [
    { head: "STORAGECLASS", type: "text" },
    { head: "VOLUMES", type: "int", sum: true },
    { head: "WITHOUT DATA", type: "int", sum: true },
    { head: "SIZE BEFORE (GiB)", type: "gib", sum: true },
    { head: "USED (GiB)", type: "gib", sum: true },
    { head: "SIZE AFTER (GiB)", type: "gib", sum: true },
    { head: "DIFF (GiB)", type: "gib", sum: true },
  ];
  const rows: TRow[] = s.byStorageClass.map((t) => ({ cells: [t.key || "(none)", t.count, t.noData, gib(t.beforeBytes), gib(t.usedBytes), gib(t.afterBytes), gib(t.afterBytes - t.beforeBytes)], formula: { 6: "F{r}-D{r}" } }));
  if (rows.length) rows.push({ kind: "total", cells: ["Total"], formula: { 6: "F{r}-D{r}" } });
  return { name: "Volumes by class", file: "volumes-by-storageclass.csv", cols, rows, widths: [22, 10, 14, 16, 12, 16, 12] };
}

function nodes(s: NonNullable<ExportData["report"]["nodes"]>): Table {
  const cols: TCol[] = [
    { head: "NAME", type: "text" },
    { head: "STATUS", type: "text" },
    { head: "ROLE", type: "text" },
    { head: "ZONE", type: "text" },
    { head: "TYPE", type: "text" },
    { head: "VCPU", type: "num", sum: true },
    { head: "RAM (GiB)", type: "gib", sum: true },
    { head: "CPU REQUEST (cores)", type: "cores", sum: true },
    { head: "CPU LIMIT (cores)", type: "cores", sum: true },
    { head: "MEM REQUEST (GiB)", type: "gib", sum: true },
    { head: "MEM LIMIT (GiB)", type: "gib", sum: true },
    { head: "CPU P95 (cores)", type: "cores", sum: true },
    { head: "CPU MAX (cores)", type: "cores", sum: true },
    { head: "MEM P95 (GiB)", type: "gib", sum: true },
    { head: "MEM MAX (GiB)", type: "gib", sum: true },
    { head: "PODS", type: "int", sum: true },
  ];
  const rows: TRow[] = s.rows.map((n) => {
    const u = n.usage;
    return {
      cells: [n.name, n.ready ? (n.unschedulable ? "Ready,SchedulingDisabled" : "Ready") : "NotReady", n.roles.join(",") || null, n.zone || null, n.instanceType || null, n.capacity.cpuMilli / 1000, gib(n.capacity.memBytes), n.requests ? cores(n.requests.cpuMilli) : null, n.limits ? cores(n.limits.cpuMilli) : null, n.requests ? gib(n.requests.memBytes) : null, n.limits ? gib(n.limits.memBytes) : null, u ? cores(u.cpuP95) : null, u ? cores(u.cpuMax) : null, u ? gib(u.memP95) : null, u ? gib(u.memMax) : null, n.pods ?? null],
    };
  });
  if (rows.length) rows.push({ kind: "total", cells: ["Total"] });
  return { name: "Nodes", file: "nodes.csv", cols, rows, widths: [30, 12, 14, 14, 16, 8, 10, 12, 12, 12, 12, 12, 12, 12, 12, 8] };
}

function projection(p: NonNullable<ExportData["projection"]>): Table {
  const cols: TCol[] = [
    { head: "LABEL", type: "text" },
    { head: "USERS", type: "int" },
    { head: "FACTOR", type: "num" },
    { head: "CPU REQUEST (cores)", type: "cores" },
    { head: "CPU P95 (cores)", type: "cores" },
    { head: "CPU SUGGESTED (cores)", type: "cores" },
    { head: "MEM REQUEST (GiB)", type: "gib" },
    { head: "MEM P95 (GiB)", type: "gib" },
    { head: "MEM SUGGESTED (GiB)", type: "gib" },
    { head: "PVC BEFORE (GiB)", type: "gib" },
    { head: "PVC AFTER (GiB)", type: "gib" },
    { head: "CPU PER USER (millicores)", type: "num" },
    { head: "MEM PER USER (MiB)", type: "num" },
    { head: "PVC PER USER (GiB)", type: "num" },
    { head: "WORKERS BY SUGGESTED", type: "int" },
    { head: "WORKERS BY P95", type: "int" },
  ];
  const line = (label: string, users: number, factor: number, m: ProjectionResult["total"], per: { cpuMilli: number; memMiB: number; pvcGiB: number }, ws?: number, wp?: number): TRow => ({
    cells: [label, users, factor, cores(m.cpuRequest), cores(m.cpuP95), cores(m.cpuSuggested), gib(m.memRequest), gib(m.memP95), gib(m.memSuggested), gib(m.pvcBefore), gib(m.pvcAfter), round(per.cpuMilli, 3), round(per.memMiB, 3), round(per.pvcGiB, 4), ws ?? null, wp ?? null],
  });
  const cur = Number(p.input.current) || 0;
  const t = p.result.total;
  const base = { cpuMilli: cur ? t.cpuSuggested / cur : 0, memMiB: cur ? t.memSuggested / cur / 1048576 : 0, pvcGiB: cur ? toGiB(t.pvcAfter) / cur : 0 };
  const rows = [line("Now", cur, 1, t, base), ...p.result.rows.map((r) => line(r.label, r.users, r.factor, r.totals, r.perUser, r.workersSuggested?.nodes, r.workersP95?.nodes))];
  return { name: "Projection", file: "projection.csv", cols, rows, widths: [14, 12, 9, 14, 14, 16, 14, 14, 16, 14, 14, 16, 14, 14, 14, 12] };
}

/** The lines of the Summary: what the numbers are and where they come from. */
export function summary(d: ExportData): [string, string | number][] {
  const r = d.report;
  const vm = vmOf(d.opts);
  const out: [string, string | number][] = [
    ["Cluster", d.cluster],
    ["Namespace", d.namespace || "all the account may read"],
    ["Period", r.period],
    ["Headroom (%)", r.params.headroomPercent],
    ["Volume horizon (days)", r.params.horizonDays],
    ["Target utilisation of a machine (%)", r.params.targetUtilisationPercent],
    ["Machine size", vm ? `${vm.vcpu} vCPU / ${vm.ramGiB} GiB` : "not set"],
    ["Source of the numbers", r.source],
    ["Report generated", r.generatedAt],
    ["Exported", (d.now ?? new Date()).toISOString()],
  ];
  const w = r.workloads;
  if (w?.available) out.push(["Workloads: containers", w.total.containers], ["Workloads: CPU request / p95 / suggested (cores)", `${cores(w.total.cpuRequest)} / ${cores(w.total.cpuP95)} / ${cores(w.total.cpuSuggested)}`], ["Workloads: memory request / p95 / suggested (GiB)", `${gib(w.total.memRequest)} / ${gib(w.total.memP95)} / ${gib(w.total.memSuggested)}`]);
  const v = r.pvcs;
  if (v) out.push(["Volumes", v.total.count], ["Volumes: size before / used / after (GiB)", `${gib(v.total.beforeBytes)} / ${gib(v.total.usedBytes)} / ${gib(v.total.afterBytes)}`]);
  const nd = r.nodes;
  if (nd?.available) out.push(["Nodes", nd.total.count], ["Nodes: workers", nd.total.workers]);
  const wk = r.workers;
  if (wk) {
    const need = (n: { nodes: number; limit: string }) => `${n.nodes}${n.limit ? ` (${n.limit})` : ""}`;
    out.push(["Workers needed: by requests", need(wk.byCurrentRequests)], ["Workers needed: by suggested requests", need(wk.bySuggestedRequests)], ["Workers needed: by p95", need(wk.byP95)]);
  }
  for (const [name, sec] of [["Workloads", w], ["Volumes", v], ["Nodes", nd]] as const) {
    const msg = sec && !sec.available ? sec.message : undefined;
    if (msg) out.push([`${name}: not available`, msg]);
  }
  for (const e of r.errors ?? []) out.push(["Not read", e]);
  return out;
}

/** The tables of the export, those the report has. */
export function tables(d: ExportData): Table[] {
  const r = d.report;
  const out: Table[] = [];
  if (r.workloads?.available) out.push(workloads(r.workloads));
  if (r.pvcs) out.push(volumes(r.pvcs), byClass(r.pvcs));
  if (r.nodes?.available) out.push(nodes(r.nodes));
  if (d.projection) out.push(projection(d.projection));
  return out;
}

/** The table of a tab, for the CSV of that tab. */
export function tableOf(d: ExportData, tab: Tab): Table | undefined {
  const name = { workloads: "Workloads", volumes: "Volumes", nodes: "Nodes", projection: "Projection" }[tab];
  return tables(d).find((t) => t.name === name);
}

// ---- subtotals ----

export interface Resolved {
  /** Values by row and column: sums and formula results filled in. */
  values: Cell[][];
  /** Formulas by row and column, with the sheet's own row numbers (the header is row 1). */
  formulas: (string | undefined)[][];
}

/** Fills in the subtotal and total rows (and the row formulas): values and, for the sheet, formulas. */
export function resolve(t: Table, headerRows = 1): Resolved {
  const values: Cell[][] = [];
  const formulas: (string | undefined)[][] = [];
  const width = t.cols.length;
  let start = -1; // first data row of the open group
  const groups: [number, number][] = [];
  const dataSum = (col: number, ranges: [number, number][]) => ranges.reduce((s, [a, b]) => s + values.slice(a, b + 1).reduce((x, row) => x + (typeof row[col] === "number" ? (row[col] as number) : 0), 0), 0);
  t.rows.forEach((row, i) => {
    const cells: Cell[] = Array.from({ length: width }, (_, c) => row.cells[c] ?? null);
    const f: (string | undefined)[] = Array.from({ length: width });
    const sheetRow = i + headerRows + 1;
    const kind = row.kind ?? "data";
    if (kind === "data") {
      if (start < 0) start = i;
      for (const [c, tpl] of Object.entries(row.formula ?? {})) f[Number(c)] = tpl.replaceAll("{r}", String(sheetRow));
    } else {
      const open: [number, number][] = start >= 0 ? [[start, i - 1]] : [];
      const ranges: [number, number][] = kind === "sub" ? open : [...groups, ...open];
      if (kind === "sub") groups.push(...open);
      start = -1;
      values.push(cells); // so that dataSum sees this row's own index
      t.cols.forEach((c, ci) => {
        if (!c.sum || !ranges.length) return;
        // No figure above, no total: an empty column stays empty.
        if (!ranges.some(([x, y]) => values.slice(x, y + 1).some((row) => typeof row[ci] === "number"))) return;
        const total = dataSum(ci, ranges);
        cells[ci] = c.type === "int" ? total : round(total, c.type === "cores" ? 3 : 4);
        const refs = ranges.map(([a, b]) => `${colName(ci)}${a + headerRows + 1}:${colName(ci)}${b + headerRows + 1}`);
        // SUM takes at most 255 arguments: past that, SUBTOTAL over the whole block.
        f[ci] = refs.length <= 250 ? `SUM(${refs.join(",")})` : `SUBTOTAL(9,${colName(ci)}${headerRows + 1}:${colName(ci)}${i + headerRows})`;
      });
      for (const [c, tpl] of Object.entries(row.formula ?? {})) f[Number(c)] = tpl.replaceAll("{r}", String(sheetRow));
      applyRowFormulas(cells, row);
      formulas.push(f);
      return;
    }
    applyRowFormulas(cells, row);
    values.push(cells);
    formulas.push(f);
  });
  return { values, formulas };
}

/** A row formula's value: the one the sheet will calculate, for readers that do not calculate. */
function applyRowFormulas(cells: Cell[], row: TRow) {
  for (const c of Object.keys(row.formula ?? {})) {
    const col = Number(c);
    const m = /^([A-Z]+)\{r\}-([A-Z]+)\{r\}$/.exec(row.formula![col]!);
    if (!m) continue;
    const idx = (L: string) => [...L].reduce((n, ch) => n * 26 + ch.charCodeAt(0) - 64, 0) - 1;
    const a = cells[idx(m[1]!)];
    const b = cells[idx(m[2]!)];
    cells[col] = round((typeof a === "number" ? a : 0) - (typeof b === "number" ? b : 0), 4);
  }
}

// ---- csv ----

const csvCell = (c: Cell, type: ColType): string => {
  if (c === null || c === "") return "";
  if (typeof c === "number") return type === "gib" ? c.toFixed(1) : type === "cores" ? c.toFixed(2) : String(c);
  // A cell that starts like a formula would run in a spreadsheet: a quote makes it text.
  const text = /^[=+@\t\r]/.test(c) || (c.startsWith("-") && !/^-\d/.test(c)) ? `'${c}` : c;
  return /[",\r\n]/.test(text) ? `"${text.replaceAll('"', '""')}"` : text;
};

/** The CSV of one table: the header, the rows with their subtotals and total. Lines end with CRLF. */
export function csvOf(t: Table): string {
  const { values } = resolve(t);
  const head = t.cols.map((c) => csvCell(c.head, "text")).join(",");
  const lines = values.map((row) => row.map((c, i) => csvCell(c, t.cols[i]!.type)).join(","));
  return [head, ...lines].join("\r\n") + "\r\n";
}

export function summaryCsv(d: ExportData): string {
  return ["ITEM,VALUE", ...summary(d).map(([k, v]) => `${csvCell(k, "text")},${csvCell(v, "text")}`)].join("\r\n") + "\r\n";
}

/** A zip of the CSV of every section, the summary first. */
export function csvZip(d: ExportData): Uint8Array {
  const files = [{ name: "summary.csv", data: "﻿" + summaryCsv(d) }, ...tables(d).map((t) => ({ name: t.file, data: "﻿" + csvOf(t) }))];
  return zip(files, d.now);
}

// ---- xlsx ----

const bodyStyle = (t: ColType, bold: boolean): number => {
  const plain = { text: Style.text, int: Style.int, gib: Style.f1, cores: Style.f2, num: Style.f2 }[t];
  const strong = { text: Style.bold, int: Style.boldInt, gib: Style.boldF1, cores: Style.boldF2, num: Style.boldF2 }[t];
  return bold ? strong : plain;
};

function sheetOf(t: Table): XSheet {
  const { values, formulas } = resolve(t);
  const rows: XCell[][] = [t.cols.map((c) => ({ v: c.head, s: Style.header }))];
  values.forEach((row, r) => {
    const bold = t.rows[r]!.kind === "sub" || t.rows[r]!.kind === "total";
    rows.push(
      row.map((v, c) => {
        const f = formulas[r]![c];
        const type = t.cols[c]!.type;
        // A number column shows a plain text label (a total's name) as bold text.
        const s = typeof v === "string" ? (bold ? Style.bold : Style.text) : bodyStyle(type, bold);
        return f ? { v, f, s } : { v, s };
      }),
    );
  });
  return { name: t.name, widths: t.widths, rows, freezeRows: 1, filter: [0, Math.max(rows.length - 1, 0)] };
}

function summarySheet(d: ExportData): XSheet {
  const rows: XCell[][] = [[{ v: "k9w sizing report", s: Style.title }], [], ...summary(d).map(([k, v]): XCell[] => [{ v: k, s: Style.bold }, { v, s: typeof v === "number" ? Style.int : Style.text }])];
  return { name: "Summary", widths: [48, 70], rows };
}

/** The workbook: Summary first, then a sheet for each section the report has. */
export function xlsxOf(d: ExportData): Uint8Array {
  return xlsx([summarySheet(d), ...tables(d).map(sheetOf)], d.now);
}

// ---- files ----

const pad = (n: number) => String(n).padStart(2, "0");

/** k9w-sizing-<cluster>-<period>-<yyyymmdd>.<ext> */
export function fileName(cluster: string, period: string, ext: string, now: Date = new Date()): string {
  const safe = (cluster || "default").toLowerCase().replace(/[^a-z0-9._-]+/g, "-").replace(/^-+|-+$/g, "") || "default";
  return `k9w-sizing-${safe}-${period}-${now.getFullYear()}${pad(now.getMonth() + 1)}${pad(now.getDate())}.${ext}`;
}

export const MIME = {
  xlsx: "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet",
  csv: "text/csv;charset=utf-8",
  zip: "application/zip",
} as const;

export type ExportKind = "xlsx" | "csv-tab" | "csv-all";

/** The file to download for a kind of export: its name, type and bytes. */
export function buildExport(kind: ExportKind, d: ExportData, tab: Tab): { name: string; mime: string; bytes: Uint8Array } | { error: string } {
  const now = d.now ?? new Date();
  if (kind === "xlsx") return { name: fileName(d.cluster, d.period, "xlsx", now), mime: MIME.xlsx, bytes: xlsxOf(d) };
  if (kind === "csv-all") return { name: fileName(d.cluster, d.period, "zip", now), mime: MIME.zip, bytes: csvZip(d) };
  const t = tableOf(d, tab);
  if (!t) return { error: tab === "projection" ? "the projection has no numbers yet: type the users first" : "this tab has nothing to export" };
  return { name: fileName(d.cluster, d.period, "csv", now), mime: MIME.csv, bytes: new TextEncoder().encode("﻿" + csvOf(t)) };
}

export { cellRef };
