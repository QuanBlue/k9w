// The draggable divider between two panes (the view and the assistant, the admin sidebar and
// its content): the width maths and the saved width. The component is components/Splitter.tsx.
// The width is kept as a fraction of the container, so it survives a window resize.

import { prefChanged } from "./prefsBus";

/** The smallest and largest fraction a saved value may have. */
const FRAC_MIN = 0.05;
const FRAC_MAX = 0.95;

/**
 * Clamp the width `w` of the sized pane. `total` is the container's width, `overhead` what is
 * not a pane (handle, gaps), `minSized` and `minOther` the narrowest each side may get. When
 * the container is too narrow for both minimums the sized pane keeps its own.
 */
export function clampSplit(w: number, total: number, overhead: number, minSized: number, minOther: number): number {
  const hi = total - overhead - minOther;
  return Math.round(Math.max(minSized, Math.min(hi, w)));
}

/** The narrowest and widest width of the sized pane (what aria-valuemin and -valuemax say). */
export function splitRange(total: number, overhead: number, minSized: number, minOther: number): { min: number; max: number } {
  return { min: minSized, max: Math.max(minSized, total - overhead - minOther) };
}

/** A saved fraction, or null when there is none or it is not sane. */
export function parseFrac(raw: string | null): number | null {
  if (raw === null) return null;
  const n = Number(raw);
  return Number.isFinite(n) && n >= FRAC_MIN && n <= FRAC_MAX ? n : null;
}

export function loadFrac(key: string): number | null {
  try {
    return parseFrac(localStorage.getItem(key));
  } catch {
    return null;
  }
}

/** Save the fraction, or forget it (null: the default width again). */
export function saveFrac(key: string, frac: number | null): void {
  try {
    if (frac === null) localStorage.removeItem(key);
    else localStorage.setItem(key, String(Math.round(frac * 10000) / 10000));
    prefChanged();
  } catch {
    /* private mode: the width lasts until the page closes */
  }
}
