// The summary of :overview as columns of cards with draggable borders between them (k9s-like
// splitters): the columns for the cards shown, the sizes the borders were dragged to, clamped so
// no card gets too small, and kept per layout shape in localStorage. The view is
// views/OverviewView.tsx.

import type { BlockId } from "./overview";
import { prefChanged } from "./prefsBus";

export interface SummaryColumns {
  /** The cards of each column, top to bottom. */
  cols: BlockId[][];
  /** The left column's share of the width while its border was not dragged. */
  colDefault: number;
  /** Per column of two cards: a CSS flex-basis for the top card while its border was not dragged (null: half). */
  topBasis: (string | null)[];
  /** The layout's shape ("attention+cluster|namespaces+events"): what the saved sizes are kept under. */
  shape: string;
  /** The borders of this shape: "col" between the columns, "row<i>" inside column i. */
  splitters: string[];
}

/**
 * The columns of the summary for the cards shown, in their order: four make two columns of two
 * reading 1, 2 across the top and 3, 4 across the bottom (Needs attention over Cluster & nodes,
 * Namespaces over Warning events & changes); three put the first at full height on the left and
 * the others stacked on the right, the top one taking the lines it needs (`need`, at most half);
 * two sit side by side; one fills the frame.
 */
export function summaryColumns(shown: readonly BlockId[], need: Partial<Record<BlockId, number>> = {}): SummaryColumns {
  let cols: BlockId[][];
  const topBasis: (string | null)[] = [];
  switch (shown.length) {
    case 4:
      cols = [
        [shown[0]!, shown[2]!],
        [shown[1]!, shown[3]!],
      ];
      topBasis.push(null, null);
      break;
    case 3: {
      cols = [[shown[0]!], [shown[1]!, shown[2]!]];
      const n = need[shown[1]!];
      topBasis.push(null, n === undefined ? null : `min(calc(var(--row-h) * ${Math.max(n, 4)}), 50%)`);
      break;
    }
    case 2:
      cols = [[shown[0]!], [shown[1]!]];
      topBasis.push(null, null);
      break;
    default:
      cols = shown.length ? [[shown[0]!]] : [];
      topBasis.push(null);
  }
  // Needs attention and Cluster & nodes sit in the slightly wider left column while leaving room
  // for Namespaces CPU/MEM columns on 1024px-1280px screens.
  const colDefault = cols.length < 2 ? 1 : shown[0] === "attention" ? 0.55 : 0.5;
  const splitters = [...(cols.length > 1 ? ["col"] : []), ...cols.flatMap((c, i) => (c.length > 1 ? [`row${i}`] : []))];
  return { cols, colDefault, topBasis, shape: cols.map((c) => c.join("+")).join("|"), splitters };
}

/** The smallest and largest share a saved size may have. */
const SHARE_MIN = 0.05;
const SHARE_MAX = 0.95;

/**
 * The share of the first of two neighbours (left or top) when the border between them is put
 * `px` from the start of the first, `total` being both together, each kept at least its
 * minimum. Too little room for both minimums: shared in their ratio.
 */
export function clampShare(px: number, total: number, minA: number, minB: number): number {
  if (!(total > 0)) return 0.5;
  if (minA + minB >= total) return round(minA / (minA + minB || 1));
  const v = Math.max(minA, Math.min(total - minB, Number.isFinite(px) ? px : total / 2));
  return round(v / total);
}

const round = (f: number) => Math.round(f * 10000) / 10000;

/** The sizes of one shape: per border, the share of the card or column before it. */
export type Sizes = Record<string, number>;

export const SIZES_KEY = "k9w.overview.sizes";

type Store = Pick<Storage, "getItem" | "setItem" | "removeItem">;
const local = (): Store | undefined => {
  try {
    return typeof localStorage === "undefined" ? undefined : localStorage;
  } catch {
    return undefined;
  }
};

/** Every shape's saved sizes; anything not sane is dropped. */
function readAll(store: Store | undefined): Record<string, Sizes> {
  try {
    const v: unknown = JSON.parse(store?.getItem(SIZES_KEY) ?? "null");
    if (!v || typeof v !== "object" || Array.isArray(v)) return {};
    return v as Record<string, Sizes>;
  } catch {
    return {};
  }
}

/** The sizes saved for a shape: only its own borders, each a sane share (else the default). */
export function parseSizes(all: Record<string, unknown>, shape: string, splitters: readonly string[]): Sizes {
  const s = all[shape];
  const out: Sizes = {};
  if (!s || typeof s !== "object" || Array.isArray(s)) return out;
  for (const id of splitters) {
    const f = (s as Record<string, unknown>)[id];
    if (typeof f === "number" && Number.isFinite(f) && f >= SHARE_MIN && f <= SHARE_MAX) out[id] = f;
  }
  return out;
}

export function loadSizes(shape: string, splitters: readonly string[], store: Store | undefined = local()): Sizes {
  return parseSizes(readAll(store), shape, splitters);
}

/** Keep the sizes of a shape (none left: its entry goes); the other shapes keep theirs. */
export function saveSizes(shape: string, sizes: Sizes, store: Store | undefined = local()): void {
  if (!store) return;
  const all = readAll(store);
  const clean: Sizes = {};
  for (const [k, v] of Object.entries(sizes)) if (Number.isFinite(v) && v >= SHARE_MIN && v <= SHARE_MAX) clean[k] = round(v);
  if (Object.keys(clean).length) all[shape] = clean;
  else delete all[shape];
  try {
    if (Object.keys(all).length) store.setItem(SIZES_KEY, JSON.stringify(all));
    else store.removeItem(SIZES_KEY);
    prefChanged();
  } catch {
    /* private mode or full: the sizes last until the page closes */
  }
}

/** The CSS flex of the two neighbours of a border at share f. */
export const flexPair = (f: number): [string, string] => [`${round(f)} 1 0px`, `${round(1 - f)} 1 0px`];
