// Column layout like k9s (tview): every column gets its natural width (widest of header and
// cells, in characters, plus a gap), then the width left over in the frame is shared out
// equally, so the table spans the frame. Numeric columns are right-aligned.

import type { Col } from "../ws/protocol";

/** Characters between columns, padding included. */
export const GAP_CH = 3;

/** Counts and usage columns k9s right-aligns even when the Table API types them as strings. */
const NUMERIC_NAMES = /^(RESTARTS|PODS|NODES|LATENCY|RECOVERY CODES|%?(CPU|MEM|GPU)(\/[A-Z])?|%?USED)$/;

export function isNumericCol(c: Col): boolean {
  return c.type === "integer" || c.type === "number" || c.type === "bytes" || NUMERIC_NAMES.test(c.name.toUpperCase());
}

/**
 * grid-template-columns for the visible columns. widths are natural widths in characters;
 * availPx is the room in the frame, chPx the width of one character. When the natural widths
 * do not fit, they stay as they are and the table scrolls sideways.
 */
export function columnTemplate(widths: readonly number[], availPx: number, chPx: number, fixed: readonly (boolean | undefined)[] = []): string {
  const n = widths.length;
  if (n === 0) return "";
  const natural = widths.reduce((a, w) => a + w + GAP_CH, 0);
  const extra = chPx > 0 ? Math.max(0, Math.floor((availPx - natural * chPx) / (widths.filter((_, i) => !fixed[i]).length || 1))) : 0;
  return widths
    .map((w, i) => {
      const base = extra > 0 && !fixed[i] ? `calc(${w + GAP_CH}ch + ${extra}px)` : `${w + GAP_CH}ch`;
      // The last column takes what rounding left, so the cursor bar reaches the frame edge.
      return i === n - 1 ? `minmax(${base}, 1fr)` : base;
    })
    .join(" ");
}

/** The narrowest a column is squeezed to by fitWidths (characters, without the gap). */
export const MIN_FIT_CH = 8;

/**
 * Natural widths (characters) squeezed so that the columns, their gaps and reservePx fit in availPx: the
 * widest column gives way first (the protected column — NAME by default — last) (its text is cut with an ellipsis).
 * Columns narrower than MIN_FIT_CH stay as they are; when even that does not fit, the table scrolls sideways.
 * Before the frame is measured (availPx or chPx 0) nothing changes.
 */
export function fitWidths(widths: readonly number[], availPx: number, chPx: number, reservePx = 0, protectIdx = 0): number[] {
  const out = [...widths];
  if (chPx <= 0 || availPx <= 0 || out.length === 0) return out;
  const room = Math.floor((availPx - reservePx) / chPx);
  let over = out.reduce((a, w) => a + w + GAP_CH, 0) - room;
  // The protected column (NAME) gives way last: every other column is squeezed to the minimum before it is.
  for (const includeProtected of [false, true]) {
    while (over > 0) {
      let at = -1;
      for (let i = 0; i < out.length; i++) {
        if (!includeProtected && i === protectIdx) continue;
        if (out[i]! > MIN_FIT_CH && (at < 0 || out[i]! > out[at]!)) at = i;
      }
      if (at < 0) break;
      out[at]!--;
      over--;
    }
  }
  return out;
}
