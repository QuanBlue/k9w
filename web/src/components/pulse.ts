// Cluster pulse for the header: per metric, the current value with a bar, and an
// area chart of the history.
//
// The chart scales its y axis to the data, so a quiet cluster (10-13%) still
// shows its movement instead of a flat line on the floor.

export type Level = "ok" | "warn" | "hot";

/** k9s-like thresholds: under 70% fine, under 90% warning, else hot. */
export function levelOf(v: number): Level {
  return v >= 90 ? "hot" : v >= 70 ? "warn" : "ok";
}

const known = (v: number | null | undefined): v is number => v !== null && v !== undefined && Number.isFinite(v);
const clamp = (v: number) => Math.min(100, Math.max(0, v));

/** y range for a sparkline: the data's range with some room, at least `minSpan` points. */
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

export interface Plot {
  /** SVG path of the line; one subpath per run of known samples. */
  line: string;
  /** SVG path of the area under the line, closed on the bottom edge. */
  area: string;
  lo: number;
  hi: number;
}

const r1 = (n: number) => Math.round(n * 10) / 10;

/**
 * An area chart `w` by `h` pixels: one sample every `step` pixels, the newest on
 * the right edge, the y axis from yRange. Missing samples break the line.
 */
export function plot(samples: readonly (number | null)[], w: number, h: number, step = 4): Plot {
  const count = Math.max(1, Math.floor(w / step) + 1);
  const tail = samples.slice(Math.max(0, samples.length - count));
  const { lo, hi } = yRange(tail);
  // 1px inside the edges so the stroke is never cut.
  const y = (v: number) => r1(h - 1 - ((clamp(v) - lo) / Math.max(1, hi - lo)) * (h - 2));
  const x = (i: number) => r1(w - (tail.length - 1 - i) * step);
  let line = "";
  let area = "";
  let run: [number, number][] = [];
  const flush = () => {
    if (run.length === 0) return;
    // A lone sample is drawn as a short tick so it is visible.
    if (run.length === 1) run = [[run[0]![0] - step / 2, run[0]![1]], [run[0]![0], run[0]![1]]];
    const pts = run.map(([px, py]) => `${r1(px)} ${py}`);
    line += `M${pts.join("L")}`;
    area += `M${r1(run[0]![0])} ${h}L${pts.join("L")}L${r1(run[run.length - 1]![0])} ${h}Z`;
    run = [];
  };
  tail.forEach((v, i) => {
    if (known(v)) run.push([x(i), y(v)]);
    else flush();
  });
  flush();
  return { line, area, lo, hi };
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

const STORE = "w9s.pulse";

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

export function push<T>(history: readonly T[], v: T, cap = HISTORY): T[] {
  const out = history.length >= cap ? history.slice(history.length - cap + 1) : history.slice();
  out.push(v);
  return out;
}
