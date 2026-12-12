// Cluster pulse for the header: per metric, the current value with a meter, and a
// btop-style dot graph of the history.
//
// The chart scales its y axis to the data, so a quiet cluster (10-13%) still
// shows its movement instead of a flat line on the floor.

export type Level = "ok" | "warn" | "hot";

/** px; narrower than this the charts say nothing, so the header hides them. */
export const PULSE_MIN_WIDTH = 300;
/** px; from this window width the charts keep PULSE_MIN_WIDTH even when the key hints are wide (styles.css, `.pulse`); the hints give way instead. */
export const PULSE_RESERVE_FROM = 1280;

/** Whether the charts are drawn in a box of this width. */
export function pulseFits(width: number): boolean {
  return width >= PULSE_MIN_WIDTH;
}

/**
 * Why the cluster's CPU and memory are n/a, said where they show (the charts' and the meters'
 * tooltips, the notice under the charts). The stats come from the metrics API, read with the
 * identity k9w uses for this cluster, so either side can be missing.
 */
export const NO_METRICS_REASON =
  "Cluster CPU and memory are n/a: k9w reads them from the metrics API (metrics.k8s.io). Either the cluster has no metrics-server (or it is not ready), or the identity k9w uses for this cluster may not list node metrics (RBAC: list nodes in the metrics.k8s.io group).";

/**
 * The newest sample has neither CPU nor memory: the metrics API of the cluster shown is missing
 * or not allowed (nothing read yet is not "missing"). The history of the tab can hold another
 * cluster's samples from before a switch, so only the newest one tells.
 */
export function metricsMissing(history: readonly { cpu: number | null; mem: number | null }[]): boolean {
  const last = history[history.length - 1];
  return !!last && !known(last.cpu) && !known(last.mem);
}

/** k9s-like thresholds: under 70% fine, under 90% warning, else hot. */
export function levelOf(v: number): Level {
  return v >= 90 ? "hot" : v >= 70 ? "warn" : "ok";
}

/**
 * The k9s alert under the logo: "Warning Memory level!" from 70%, "Critical CPU level!" from
 * 90%, for the cluster's current usage. The worse level wins; both at it are named together.
 * null: both fine or unknown.
 */
export function usageAlert(u: { cpu: number | null; mem: number | null } | null | undefined): { level: Exclude<Level, "ok">; text: string } | null {
  if (!u) return null;
  const lv = (v: number | null) => (known(v) ? levelOf(v) : "ok");
  const cpu = lv(u.cpu);
  const mem = lv(u.mem);
  const level = cpu === "hot" || mem === "hot" ? "hot" : cpu === "warn" || mem === "warn" ? "warn" : null;
  if (!level) return null;
  const what = [cpu === level ? "CPU" : "", mem === level ? "Memory" : ""].filter(Boolean).join(" and ");
  return { level, text: `${level === "hot" ? "Critical" : "Warning"} ${what} level!` };
}

const known = (v: number | null | undefined): v is number => v !== null && v !== undefined && Number.isFinite(v);
const clamp = (v: number) => Math.min(100, Math.max(0, v));

/** y range for the graph: the data's range with some room, at least `minSpan` points. */
export function yRange(samples: readonly (number | null)[], minSpan = 10): { lo: number; hi: number } {
  const ks = samples.filter(known);
  if (ks.length === 0) return { lo: 0, hi: 100 };
  let lo = Math.min(...ks);
  let hi = Math.max(...ks);
  const pad = Math.max((minSpan - (hi - lo)) / 2, (hi - lo) * 0.1);
  lo = Math.max(0, Math.floor(lo - pad));
  hi = Math.min(100, Math.ceil(hi + pad));
  if (hi - lo < minSpan) {
    if (lo === 0) hi = Math.min(100, lo + minSpan);
    else lo = Math.max(0, hi - minSpan);
  }
  return { lo, hi };
}

/** A dot column of the chart: how many dots are lit from the bottom (0: no sample) and its value. */
export interface DotCol {
  n: number;
  v: number | null;
}

export interface Dots {
  cols: DotCol[];
  lo: number;
  hi: number;
}

/**
 * A btop-style dot graph, `cols` dot columns by `rows` dots: one sample per column, the
 * newest on the right, the y axis from yRange. A known sample lights at least one dot.
 */
export function dots(samples: readonly (number | null)[], cols: number, rows: number): Dots {
  const tail = samples.slice(Math.max(0, samples.length - cols));
  const { lo, hi } = yRange(tail);
  const out: DotCol[] = Array.from({ length: Math.max(0, cols - tail.length) }, () => ({ n: 0, v: null }));
  for (const v of tail) {
    out.push(known(v) ? { n: 1 + Math.round(((clamp(v) - lo) / Math.max(1, hi - lo)) * (rows - 1)), v } : { n: 0, v: null });
  }
  return { cols: out, lo, hi };
}

export interface Summary {
  now: number | null;
  avg: number | null;
  max: number | null;
}

/** Latest, average and peak of the known samples. */
export function summary(samples: readonly (number | null)[]): Summary {
  const ks = samples.filter(known);
  if (ks.length === 0) return { now: null, avg: null, max: null };
  const sum = ks.reduce((a, b) => a + b, 0);
  return { now: samples[samples.length - 1] ?? null, avg: Math.round(sum / ks.length), max: Math.max(...ks) };
}

/** How many samples the history keeps: one per stats frame (15 s), one hour. */
export const HISTORY = 240;

const STEP_SECONDS = 15;

/** Human age of sample `idx` in a sequence of `len` samples spaced `stepSeconds` apart, newest last. */
export function sampleAge(idx: number, len: number, stepSeconds = STEP_SECONDS): string {
  const sec = (len - 1 - idx) * stepSeconds;
  if (sec <= 0) return "now";
  if (sec < 60) return `${sec}s ago`;
  if (sec >= 3600) {
    const h = Math.floor(sec / 3600);
    const m = Math.floor((sec % 3600) / 60);
    return m > 0 ? `${h}h ${m}m ago` : `${h}h ago`;
  }
  const m = Math.floor(sec / 60);
  const rem = sec % 60;
  return rem > 0 ? `${m}m ${rem}s ago` : `${m}m ago`;
}

/** What a graph `cols` columns wide shows: the time it covers and the lowest and highest sample in it. */
export function shown(samples: readonly (number | null)[], cols: number): { minutes: number; min: number; max: number } | null {
  const tail = samples.slice(Math.max(0, samples.length - cols));
  const ks = tail.filter(known);
  if (ks.length === 0) return null;
  return { minutes: Math.max(1, Math.round((tail.length * STEP_SECONDS) / 60)), min: Math.min(...ks), max: Math.max(...ks) };
}

const STORE = "k9w.pulse";

type Store = Pick<Storage, "getItem" | "setItem">;
const tabStore = (): Store | undefined => (typeof sessionStorage === "undefined" ? undefined : sessionStorage);

/** The history saved for this tab, dropped when older than its own span. */
export function loadHistory<T>(now = Date.now(), store: Store | undefined = tabStore()): T[] {
  try {
    const raw = store?.getItem(STORE);
    if (!raw) return [];
    const v = JSON.parse(raw) as { at: number; h: T[] };
    if (!Array.isArray(v.h) || typeof v.at !== "number" || now - v.at > HISTORY * 15_000) return [];
    return v.h.slice(-HISTORY);
  } catch {
    return [];
  }
}

export function saveHistory<T>(h: readonly T[], now = Date.now(), store: Store | undefined = tabStore()): void {
  try {
    store?.setItem(STORE, JSON.stringify({ at: now, h }));
  } catch {
    /* storage full or disabled: the charts start empty next time */
  }
}

type Sample = { cpu: number | null; mem: number | null };

/**
 * The history to draw when the server sent its own: the server also records while no page is
 * open, so it is used, unless this tab saw more (the server was just restarted).
 */
export function fromServer(server: readonly Sample[], tab: readonly Sample[]): Sample[] {
  const n = (h: readonly Sample[]) => h.filter((s) => known(s.cpu) || known(s.mem)).length;
  return (n(server) >= n(tab) ? server : tab).slice(-HISTORY);
}

export function push<T>(history: readonly T[], v: T, cap = HISTORY): T[] {
  const out = history.length >= cap ? history.slice(history.length - cap + 1) : history.slice();
  out.push(v);
  return out;
}
