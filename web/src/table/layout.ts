// Column layout like k9s (tview): every column gets its natural width (widest of header and
// cells, in characters, plus a gap), then the width left over in the frame is shared out
// equally, so the table spans the frame. Numeric columns are right-aligned.

import type { Col } from "../ws/protocol";

/** Characters between columns, padding included. */
export const GAP_CH = 3;

/** Counts and usage columns k9s right-aligns even when the Table API types them as strings. */
const NUMERIC_NAMES = /^(RESTARTS|PODS|%?(CPU|MEM|GPU)(\/[A-Z])?|%?USED)$/;

export function isNumericCol(c: Col): boolean {
  return c.type === "integer" || c.type === "number" || c.type === "bytes" || NUMERIC_NAMES.test(c.name.toUpperCase());
}

/**
 * grid-template-columns for the visible columns. widths are natural widths in characters;
 * availPx is the room in the frame, chPx the width of one character. When the natural widths
 * do not fit, they stay as they are and the table scrolls sideways.
 */
export function columnTemplate(widths: readonly number[], availPx: number, chPx: number): string {
  const n = widths.length;
  if (n === 0) return "";
  const natural = widths.reduce((a, w) => a + w + GAP_CH, 0);
  const extra = chPx > 0 ? Math.max(0, Math.floor((availPx - natural * chPx) / n)) : 0;
  return widths
    .map((w, i) => {
      const base = extra > 0 ? `calc(${w + GAP_CH}ch + ${extra}px)` : `${w + GAP_CH}ch`;
      // The last column takes what rounding left, so the cursor bar reaches the frame edge.
      return i === n - 1 ? `minmax(${base}, 1fr)` : base;
    })
    .join(" ");
}
