// Cluster pulse charts for the header: block-character bar charts of the CPU and
// memory history, drawn on the terminal grid like the rest of the header.

/** Eighths of a cell, empty to full. */
const BLOCKS = [" ", "▁", "▂", "▃", "▄", "▅", "▆", "▇", "█"] as const;

export type Level = "ok" | "warn" | "hot";

/** k9s-like thresholds: under 70% fine, under 90% warning, else hot. */
export function levelOf(v: number): Level {
  return v >= 90 ? "hot" : v >= 70 ? "warn" : "ok";
}

/**
 * The cells of one column of a bar chart `rows` tall for a percentage, top row
 * first. Any non-zero value shows at least a sliver, so a quiet cluster is not
 * mistaken for missing data.
 */
export function barCells(v: number | null, rows: number): string[] {
  if (v === null || !Number.isFinite(v)) return Array<string>(rows).fill(" ");
  const pct = Math.min(100, Math.max(0, v));
  let eighths = Math.round((pct / 100) * rows * 8);
  if (pct > 0 && eighths === 0) eighths = 1;
  const out: string[] = [];
  for (let r = rows - 1; r >= 0; r--) out.push(BLOCKS[Math.min(8, Math.max(0, eighths - r * 8))]!);
  return out;
}

/** The last `width` samples, right-aligned: null on the left until the history fills up. */
export function window<T>(samples: readonly T[], width: number): (T | null)[] {
  const w = Math.max(0, width);
  const tail = samples.slice(Math.max(0, samples.length - w));
  return [...Array<null>(w - tail.length).fill(null), ...tail];
}

export interface Summary {
  now: number | null;
  avg: number | null;
  max: number | null;
}

/** Latest, average and peak of the known samples. */
export function summary(samples: readonly (number | null)[]): Summary {
  const known = samples.filter((v): v is number => v !== null && Number.isFinite(v));
  if (known.length === 0) return { now: null, avg: null, max: null };
  const sum = known.reduce((a, b) => a + b, 0);
  return { now: samples[samples.length - 1] ?? null, avg: Math.round(sum / known.length), max: Math.max(...known) };
}

/** How many samples the history keeps: one per stats frame (15 s), one hour. */
export const HISTORY = 240;

const STORE = "w9s.pulse";

/** The history saved for this tab, dropped when older than its own span. */
type Store = Pick<Storage, "getItem" | "setItem">;
const tabStore = (): Store | undefined => (typeof sessionStorage === "undefined" ? undefined : sessionStorage);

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
