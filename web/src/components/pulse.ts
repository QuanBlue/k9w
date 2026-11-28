// Cluster pulse for the header: per metric, a gauge of the current value and a
// sparkline of the history, drawn with block characters on the terminal grid
// (the bundled font has blocks, not braille).
//
// The sparkline scales its y axis to the data, so a quiet cluster (10-13%)
// still shows its movement instead of a flat line on the floor.

export type Level = "ok" | "warn" | "hot";

/** k9s-like thresholds: under 70% fine, under 90% warning, else hot. */
export function levelOf(v: number): Level {
  return v >= 90 ? "hot" : v >= 70 ? "warn" : "ok";
}

const known = (v: number | null | undefined): v is number => v !== null && v !== undefined && Number.isFinite(v);
const clamp = (v: number) => Math.min(100, Math.max(0, v));

/** A horizontal gauge `width` cells wide: filled and empty parts, in eighths of a cell. */
export function gauge(v: number | null, width: number): { fill: string; rest: string } {
  const w = Math.max(0, width);
  if (!known(v)) return { fill: "", rest: "░".repeat(w) };
  const eighths = Math.round((clamp(v) / 100) * w * 8);
  const full = Math.floor(eighths / 8);
  const part = eighths % 8;
  const PART = ["", "▏", "▎", "▍", "▌", "▋", "▊", "▉"];
  const fill = "█".repeat(full) + (part ? PART[part]! : "");
  const used = full + (part ? 1 : 0);
  return { fill, rest: "░".repeat(Math.max(0, w - used)) };
}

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

// Lower eighth blocks: index n is a cell filled n/8 from the bottom.
const EIGHTHS = [" ", "▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"];

export interface Spark {
  /** Text rows, top first, each `width` characters. */
  rows: string[];
  /** Level of each character's sample; null where there is none. */
  levels: (Level | null)[];
  lo: number;
  hi: number;
}

/**
 * An area sparkline `width` characters by `rows` rows, one sample per character,
 * newest on the right, in eighths of a row on the y axis from yRange. Missing
 * samples leave blanks; a known value shows at least one eighth.
 */
export function spark(samples: readonly (number | null)[], width: number, rows: number): Spark {
  const w = Math.max(0, width);
  const tail = samples.slice(Math.max(0, samples.length - w));
  const padded: (number | null)[] = [...Array<null>(w - tail.length).fill(null), ...tail];
  const { lo, hi } = yRange(tail);
  const tall = rows * 8;
  const height = (v: number | null) => (known(v) ? Math.max(1, Math.round(((clamp(v) - lo) / Math.max(1, hi - lo)) * tall)) : 0);
  const heights = padded.map(height);
  const out = Array.from({ length: rows }, (_, r) => {
    const base = (rows - 1 - r) * 8; // eighths below this row
    return heights.map((h) => EIGHTHS[Math.min(8, Math.max(0, h - base))]!).join("");
  });
  const levels = padded.map((v) => (known(v) ? levelOf(v) : null));
  return { rows: out, levels, lo, hi };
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
