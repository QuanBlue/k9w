// The Pulses dashboard (:pulses): one tile per kind of object, each with the counts of
// healthy and unhealthy objects and a history of both. Pure logic only: counting the rows
// of a table subscription, classifying a row, sampling, time-range formatting, and the bar
// geometry. The view (views/PulsesView.tsx) wires it to the server history, sockets and page.

import { isApiServerWsReason } from "./apiProblem";
import { levelOf, push, type Level } from "./components/pulse";
import { isNamespace, PULSES_RES } from "./names";
import { rowState, stateCols, statusClass } from "./table/status";
import { cellText, type Col, type Row, type TableFrame } from "./ws/protocol";

export { PULSES_RES };

export type Health = "ok" | "bad";

/** How a kind's rows are judged. */
export type Judge = "ready" | "pod" | "job" | "pv" | "event";

/** Time ranges kept by the server's in-memory Pulses store. */
export type PulseRange = "20m" | "1h" | "6h" | "24h";
export const PULSE_RANGES: readonly PulseRange[] = ["20m", "1h", "6h", "24h"];

/** Default range when the session opens :pulses (matches the header's ~20m chart). */
export const DEFAULT_RANGE: PulseRange = "20m";

let rememberedRange: PulseRange = DEFAULT_RANGE;

export function currentPulseRange(): PulseRange {
  return rememberedRange;
}

export function setCurrentPulseRange(r: PulseRange): void {
  rememberedRange = r;
}

export function nextPulseRange(r: PulseRange): PulseRange {
  const i = PULSE_RANGES.indexOf(r);
  return PULSE_RANGES[(i + 1) % PULSE_RANGES.length]!;
}

export interface Tile {
  /** Index of the tile in the grid (0-9). */
  n: number;
  id: string;
  title: string;
  /** What it counts: a resource, or the cluster usage (CPU, memory). */
  src: { group: string; version: string; resource: string; namespaced: boolean; judge: Judge } | { usage: "cpu" | "mem" };
  /** Label of the two counts in the tile title: events are "normal / warning". */
  words?: string;
}

const kind = (group: string, version: string, resource: string, namespaced: boolean, judge: Judge) => ({ group, version, resource, namespaced, judge });

/** The k9s order of the ten tiles. */
export const TILES: readonly Tile[] = [
  { n: 0, id: "deployments", title: "Deployments", src: kind("apps", "v1", "deployments", true, "ready") },
  { n: 1, id: "replicasets", title: "ReplicaSets", src: kind("apps", "v1", "replicasets", true, "ready") },
  { n: 2, id: "statefulsets", title: "StatefulSets", src: kind("apps", "v1", "statefulsets", true, "ready") },
  { n: 3, id: "daemonsets", title: "DaemonSets", src: kind("apps", "v1", "daemonsets", true, "ready") },
  { n: 4, id: "pods", title: "Pods", src: kind("", "v1", "pods", true, "pod") },
  { n: 5, id: "events", title: "Events", src: kind("", "v1", "events", true, "event"), words: "normal / warning" },
  { n: 6, id: "jobs", title: "Jobs", src: kind("batch", "v1", "jobs", true, "job") },
  { n: 7, id: "persistentvolumes", title: "PersistentVolumes", src: kind("", "v1", "persistentvolumes", false, "pv") },
  { n: 8, id: "cpu", title: "CPU", src: { usage: "cpu" } },
  { n: 9, id: "memory", title: "Memory", src: { usage: "mem" } },
];

/** How many fallback samples are kept in browser memory, and how often one is taken. */
export const SAMPLES = 40;
export const SAMPLE_MS = 15_000;
/** How often the view refreshes server-stored history while open. */
export const HISTORY_REFRESH_MS = 30_000;

function ratio(s: string): [number, number] | null {
  const m = /^(\d+)\/(\d+)$/.exec(s.trim());
  return m ? [Number(m[1]), Number(m[2])] : null;
}

/** Judges the rows of a table with these columns; built once per cols frame. */
export function classifier(judge: Judge, cols: readonly Col[]): (cells: readonly unknown[]) => Health {
  const at = (...names: string[]) => cols.findIndex((c) => names.includes(c.name.toUpperCase()));
  switch (judge) {
    case "pod": {
      const sc = stateCols(cols);
      // Not running well (error, pending, not all containers ready) counts as bad.
      return (cells) => {
        const s = rowState(sc, cells);
        return s === "st-err" || s === "st-warn" ? "bad" : "ok";
      };
    }
    case "ready": {
      // Deployments and StatefulSets: READY is "x/y". DaemonSets and ReplicaSets: READY and DESIRED are numbers.
      const ready = at("READY");
      const desired = at("DESIRED");
      return (cells) => {
        if (ready < 0) return "ok";
        const t = cellText(cells[ready]);
        const r = ratio(t);
        if (r) return r[0] >= r[1] ? "ok" : "bad";
        if (desired >= 0) {
          const d = Number(cellText(cells[desired]));
          const n = Number(t);
          if (Number.isFinite(d) && Number.isFinite(n)) return n >= d ? "ok" : "bad";
        }
        return "ok";
      };
    }
    case "job": {
      // A running job is in progress, not bad; a failed one is.
      // Older clusters have no STATUS column: only COMPLETIONS, which cannot tell a failure from progress.
      const status = stateCols(cols).status;
      return (cells) => (status >= 0 && statusClass(cellText(cells[status])) === "st-err" ? "bad" : "ok");
    }
    case "pv": {
      const status = stateCols(cols).status;
      return (cells) => (status >= 0 && /^(bound|available)$/i.test(cellText(cells[status])) ? "ok" : "bad");
    }
    case "event": {
      const type = at("TYPE");
      return (cells) => (type >= 0 && cellText(cells[type]) === "Warning" ? "bad" : "ok");
    }
  }
}

export type TallyStatus = "loading" | "ok" | "noaccess" | "error";

/** The counts of one table subscription, kept from its frames without sorting or storing the rows. */
export class Tally {
  ok = 0;
  bad = 0;
  loading = true;
  hasData = false;
  error: { code: number; message: string; reason?: string } | null = null;
  stale: { code: number; message: string; reason?: string } | null = null;
  private rows = new Map<string, Health>();
  private judge: ((cells: readonly unknown[]) => Health) | null = null;

  constructor(private readonly kind: Judge) {}

  get status(): TallyStatus {
    if (this.error) return this.error.code === 403 ? "noaccess" : "error";
    return this.loading ? "loading" : "ok";
  }

  private set(r: Row) {
    if (!this.judge) return;
    this.del(r.uid);
    const h = this.judge(r.cells);
    this.rows.set(r.uid, h);
    if (h === "ok") this.ok++;
    else this.bad++;
  }

  private del(uid: string) {
    const h = this.rows.get(uid);
    if (!h) return;
    this.rows.delete(uid);
    if (h === "ok") this.ok--;
    else this.bad--;
  }

  apply(f: TableFrame): void {
    switch (f.t) {
      case "cols":
        this.judge = classifier(this.kind, f.cols);
        this.rows.clear();
        this.ok = this.bad = 0;
        this.loading = true;
        this.error = null;
        this.stale = null;
        break;
      case "rows":
        this.error = null;
        this.stale = null;
        for (const r of f.rows) this.set(r);
        if (!f.more) {
          this.loading = false;
          this.hasData = true;
        }
        break;
      case "diff":
        this.error = null;
        this.stale = null;
        for (const r of f.add ?? []) this.set(r);
        for (const r of f.upd ?? []) this.set(r);
        for (const uid of f.del ?? []) this.del(uid);
        break;
      case "stale":
        if (this.hasData) this.stale = { code: f.code, message: f.message, ...(f.reason ? { reason: f.reason } : {}) };
        break;
      case "err":
        if (this.hasData && (isApiServerWsReason(f.reason) || f.code === 504 || f.code === 503)) {
          this.stale = { code: f.code, message: f.message, ...(f.reason ? { reason: f.reason } : {}) };
          this.loading = false;
        } else {
          this.error = { code: f.code, message: f.message, ...(f.reason ? { reason: f.reason } : {}) };
          this.stale = null;
          this.loading = false;
        }
        break;
    }
  }
}

export interface Sample {
  ok: number;
  bad: number;
}

/** Fallback histories in browser memory for the session, per cluster, namespace and tile. */
const histories = new Map<string, Sample[]>();

export const historyKey = (cluster: string, ns: string, id: string) => `${cluster}\u0000${ns}\u0000${id}`;

export function historyOf(key: string): readonly Sample[] {
  return histories.get(key) ?? [];
}

/** Adds a sample to a fallback history, dropping the oldest beyond the cap. */
export function addSample(key: string, s: Sample, cap = SAMPLES): readonly Sample[] {
  const h = push(histories.get(key) ?? [], { ok: s.ok, bad: s.bad }, cap);
  histories.set(key, h);
  return h;
}

/** Forgets every fallback history and resets the remembered range (tests). */
export function clearHistories(): void {
  histories.clear();
  rememberedRange = DEFAULT_RANGE;
}

export interface Bar {
  /** Height of the whole bar and of its bad part, as a fraction of the tallest bar (0-1). */
  total: number;
  bad: number;
  ok: number;
  /** True for an interior gap in server history (no sample recorded for that slot). */
  missing?: boolean;
}

/** The newest `n` samples as bars scaled to the tallest of them; an empty cluster still draws nothing. */
export function bars(samples: readonly (Sample | null)[], n = SAMPLES): Bar[] {
  const tail = samples.slice(Math.max(0, samples.length - n));
  const max = Math.max(1, ...tail.map((s) => (s ? s.ok + s.bad : 0)));
  return tail.map((s) => (s ? { total: (s.ok + s.bad) / max, ok: s.ok, bad: s.bad } : { total: 0, ok: 0, bad: 0, missing: true }));
}

/** Converts a server `[ok, bad] | null` series into `Sample | null` entries, optionally updating the latest bar with the live tally. */
export function mergeServerCounts(server: readonly ([number, number] | null)[] | undefined, live: Sample | null): (Sample | null)[] | null {
  if (!server || server.length === 0) return null;
  const out: (Sample | null)[] = server.map((p) => (p ? { ok: p[0], bad: p[1] } : null));
  if (live) out[out.length - 1] = { ok: live.ok, bad: live.bad };
  return out;
}

export interface UsageBar {
  /** Percent, 0-100. */
  pct: number;
  level: Level;
  /** True for an interior gap in server history (no sample recorded for that slot). */
  missing?: boolean;
}

/** The newest `n` known usage samples as bars; unknown samples (no metrics) are skipped. */
export function usageBars(samples: readonly (number | null)[], n = SAMPLES): UsageBar[] {
  const known = samples.filter((v): v is number => v !== null && Number.isFinite(v));
  return known.slice(Math.max(0, known.length - n)).map((v) => {
    const pct = Math.min(100, Math.max(0, v));
    return { pct, level: levelOf(pct) };
  });
}

/** Converts a server usage series (`number | null`, leading nulls already trimmed) into bars preserving interior gaps. */
export function usageSlots(samples: readonly (number | null)[], n: number): UsageBar[] {
  const tail = samples.slice(Math.max(0, samples.length - n));
  const first = tail.findIndex((v) => v !== null && Number.isFinite(v));
  if (first < 0) return [];
  return tail.slice(first).map((v) => {
    if (v === null || !Number.isFinite(v)) return { pct: 0, level: "ok", missing: true };
    const pct = Math.min(100, Math.max(0, v));
    return { pct, level: levelOf(pct) };
  });
}

/** Human span label for `seconds` (e.g. "30s", "20m", "1h", "6h", "24h"). */
export function formatSpan(seconds: number): string {
  const s = Math.max(1, Math.round(seconds));
  if (s < 60) return `${s}s`;
  if (s < 3600) return `${Math.round(s / 60)}m`;
  const h = Math.floor(s / 3600);
  const m = Math.round((s % 3600) / 60);
  return m > 0 ? `${h}h ${m}m` : `${h}h`;
}

/** Summary shown on the right of a count tile's header, like the header's "last 20m: ...". */
export function countSummary(list: readonly Bar[], stepSec: number, words?: string): string {
  const present = list.filter((b) => !b.missing);
  if (present.length === 0) return "";
  const span = formatSpan(list.length * stepSec);
  const [wOk, wBad] = words ? words.split(" / ") : ["ok", "bad"];
  const maxBad = Math.max(...present.map((b) => b.bad));
  if (maxBad > 0) return `last ${span}: peak ${maxBad} ${wBad}`;
  const totals = present.map((b) => b.ok);
  const lo = Math.min(...totals);
  const hi = Math.max(...totals);
  return lo === hi ? `last ${span}: ${hi} ${wOk}` : `last ${span}: ${lo}–${hi} ${wOk}`;
}

/** Summary shown on the right of CPU/Memory tiles, matching the header charts ("last 20m: low 14%, high 34%"). */
export function usageSummary(list: readonly UsageBar[], stepSec: number): string {
  const present = list.filter((b) => !b.missing);
  if (present.length === 0) return "";
  const span = formatSpan(list.length * stepSec);
  const vals = present.map((b) => Math.round(b.pct));
  return `last ${span}: low ${Math.min(...vals)}%, high ${Math.max(...vals)}%`;
}

/** The tile after (delta 1) or before (-1) `from`, wrapping around. */
export function stepTile(from: number, delta: number, count = TILES.length): number {
  return (((from + delta) % count) + count) % count;
}

/** Columns of the grid for a width in px: 2 to 4. Keep in step with `.pulses-grid` in styles.css. */
export function gridColumns(width: number): 2 | 3 | 4 {
  return width >= 1000 ? 4 : width >= 680 ? 3 : 2;
}

/** The tile the arrow keys reach: up and down move by a row, left and right by one, never leaving the grid. */
export function moveTile(from: number, dx: number, dy: number, cols: number, count = TILES.length): number {
  const next = from + dx + dy * cols;
  if (dx !== 0) return Math.min(Math.max(next, 0), count - 1);
  return next < 0 || next >= count ? from : next;
}

export interface NsChoice {
  /** The namespace, "" for all of them. */
  value: string;
  label: string;
  note?: string;
}

/**
 * The rows of the namespace picker: "all", then the namespaces. names null: the list could not be
 * read (not allowed to list namespaces), so the favourites stand in and any valid name typed in
 * the filter is offered as a row of its own.
 */
export function nsChoices(names: readonly string[] | null, favs: readonly string[], query: string, allowAll = true): NsChoice[] {
  const q = query.trim().toLowerCase();
  const known = names ?? [...new Set(favs.filter((f) => f !== ""))];
  const rows: NsChoice[] = [...(allowAll ? [{ value: "", label: "all", note: "all namespaces" }] : []), ...known.map((n) => ({ value: n, label: n }))];
  const out = rows.filter((r) => r.label.toLowerCase().includes(q));
  if (names === null && q && isNamespace(q) && q !== "all" && !known.includes(q)) out.push({ value: q, label: q, note: "typed name, not checked" });
  return out;
}
