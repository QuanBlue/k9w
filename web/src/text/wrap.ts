// Soft wrap for the describe/YAML view: how many rows each line takes at a given width,
// and the stored on/off choice (k9s "w" in logs; here it lasts across views and reloads).

import { prefChanged } from "../prefsBus";

export const WRAP_KEY = "k9w.text.wrap";

export function readWrap(): boolean {
  try {
    return localStorage.getItem(WRAP_KEY) === "1";
  } catch {
    return false;
  }
}

export function writeWrap(on: boolean) {
  try {
    if (on) localStorage.setItem(WRAP_KEY, "1");
    else localStorage.removeItem(WRAP_KEY);
    prefChanged();
  } catch {
    // storage disabled: the choice lasts for this view
  }
}

/** Rows a line of `len` characters takes when `per` fit on a row (wrap breaks anywhere). */
export const rowsOf = (len: number, per: number): number => Math.max(1, Math.ceil(len / Math.max(1, per)));

/** prefix[i] = rows above line i; prefix[n] = all rows. */
export function prefixRows(lines: readonly string[], per: number): Int32Array {
  const p = new Int32Array(lines.length + 1);
  for (let i = 0; i < lines.length; i++) p[i + 1] = p[i]! + rowsOf(lines[i]!.length, per);
  return p;
}

/** The line drawn on `row` (0-based): the last i with prefix[i] <= row, clamped to the lines. */
export function lineAt(prefix: Int32Array, row: number): number {
  const n = prefix.length - 1;
  if (n <= 0) return 0;
  let lo = 0;
  let hi = n - 1;
  while (lo < hi) {
    const mid = (lo + hi + 1) >>> 1;
    if (prefix[mid]! <= row) lo = mid;
    else hi = mid - 1;
  }
  return lo;
}
