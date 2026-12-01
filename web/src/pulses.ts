// The Pulses dashboard (:pulses): one tile per kind of object, each with the counts of
// healthy and unhealthy objects and a small history of both. Pure logic only: counting
// the rows of a table subscription, classifying a row, sampling, and the bar geometry.
// The view (views/PulsesView.tsx) wires it to the sockets and the page.

import { levelOf, push, type Level } from "./components/pulse";
import { isNamespace } from "./names";
import { rowState, stateCols, statusClass } from "./table/status";
import { cellText, type Col, type Row, type TableFrame } from "./ws/protocol";

/** The route resource of the dashboard: /ns/<namespace>/pulses. */
export const PULSES_RES = "pulses";

export type Health = "ok" | "bad";

/** How a kind's rows are judged. */
export type Judge = "ready" | "pod" | "job" | "pv" | "event";

export interface Tile {
  /** The key that opens it: 0-9. */
  n: number;
  id: string;
  title: string;
  /** What it counts: a resource, or the cluster usage (CPU, memory). */
  src: { group: string; version: string; resource: string; namespaced: boolean; judge: Judge } | { usage: "cpu" | "mem" };
  /** Label of the two counts in the tile title: events are "normal / warning". */
  words?: string;
}

const kind = (group: string, version: string, resource: string, namespaced: boolean, judge: Judge) => ({ group, version, resource, namespaced, judge });

/** The k9s order: the keys 0-9 are the tile numbers. */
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

/** How many samples a history keeps, and how often one is taken. */
export const SAMPLES = 40;
export const SAMPLE_MS = 15_000;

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
  error: { code: number; message: string } | null = null;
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
        break;
      case "rows":
        for (const r of f.rows) this.set(r);
        if (!f.more) this.loading = false;
        break;
      case "diff":
        for (const r of f.add ?? []) this.set(r);
        for (const r of f.upd ?? []) this.set(r);
        for (const uid of f.del ?? []) this.del(uid);
        break;
      case "err":
        this.error = { code: f.code, message: f.message };
        this.loading = false;
        break;
    }
  }
}

export interface Sample {
  ok: number;
  bad: number;
}

/** Histories in memory for the session, per cluster, namespace and tile. */
const histories = new Map<string, Sample[]>();

export const historyKey = (cluster: string, ns: string, id: string) => `${cluster}\u0000${ns}\u0000${id}`;

export function historyOf(key: string): readonly Sample[] {
  return histories.get(key) ?? [];
}

/** Adds a sample to a history, dropping the oldest beyond the cap. */
export function addSample(key: string, s: Sample, cap = SAMPLES): readonly Sample[] {
  const h = push(histories.get(key) ?? [], { ok: s.ok, bad: s.bad }, cap);
  histories.set(key, h);
  return h;
}

/** Forgets every history (tests). */
export function clearHistories(): void {
  histories.clear();
}

export interface Bar {
  /** Height of the whole bar and of its bad part, as a fraction of the tallest bar (0-1). */
  total: number;
  bad: number;
  ok: number;
}

/** The newest `n` samples as bars scaled to the tallest of them; an empty cluster still draws nothing. */
export function bars(samples: readonly Sample[], n = SAMPLES): Bar[] {
  const tail = samples.slice(Math.max(0, samples.length - n));
  const max = Math.max(1, ...tail.map((s) => s.ok + s.bad));
  return tail.map((s) => ({ total: (s.ok + s.bad) / max, ok: s.ok, bad: s.bad }));
}

export interface UsageBar {
  /** Percent, 0-100. */
  pct: number;
  level: Level;
}

/** The newest `n` known usage samples as bars; unknown samples (no metrics) are skipped. */
export function usageBars(samples: readonly (number | null)[], n = SAMPLES): UsageBar[] {
  const known = samples.filter((v): v is number => v !== null && Number.isFinite(v));
  return known.slice(Math.max(0, known.length - n)).map((v) => {
    const pct = Math.min(100, Math.max(0, v));
    return { pct, level: levelOf(pct) };
  });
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
