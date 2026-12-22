// k9s-style column sorting: Shift-N name, Shift-A age, Shift-S status...

export interface SortSpec {
  /** Column name in upper case ("NAME", "AGE"...), or "" for the default order. */
  col: string;
  desc: boolean;
}

export const DEFAULT_SORT: SortSpec = { col: "", desc: false };

const UNIT: Record<string, number> = { y: 365 * 86400, d: 86400, h: 3600, m: 60, s: 1 };

/** "3d4h" -> seconds. Unknown forms ("<unknown>", "<invalid>") sort last as +Infinity. */
export function parseAge(s: string): number {
  const t = s.trim();
  if (!/^(\d+[ydhms])+$/.test(t)) return Number.POSITIVE_INFINITY;
  let total = 0;
  for (const m of t.matchAll(/(\d+)([ydhms])/g)) total += Number(m[1]) * UNIT[m[2]!]!;
  return total;
}

const BYTE_UNIT: Record<string, number> = { b: 1, kb: 1024, mb: 1024 ** 2, gb: 1024 ** 3, tb: 1024 ** 4 };

/** "12.5 KB/s" -> bytes/s. Non-numeric ("-") returns NaN so it sorts after numbers. */
function parseByteRate(s: string): number {
  const m = /^(\d+(?:\.\d+)?)\s*(b|kb|mb|gb|tb)\/s$/i.exec(s.trim());
  if (!m) return Number.NaN;
  return Number(m[1]) * (BYTE_UNIT[m[2]!.toLowerCase()] ?? 1);
}

/** Comparable value for a cell of the named column. */
export function sortValue(col: string, text: string): string | number {
  if (col === "AGE" || col === "LAST SEEN" || col === "DURATION") return parseAge(text);
  if (col === "BYTES/S") return parseByteRate(text);
  if (col === "RESTARTS" || col === "COUNT") {
    const n = parseInt(text, 10);
    return Number.isNaN(n) ? -1 : n;
  }
  // The columns of a view that names its figures (setNumericCols), as numbers.
  if (numeric.has(col)) return parseFloat(text);
  // CPU, MEM and their percentages (pods, nodes, clusters). NaN: no figure.
  if (/^%?(CPU|MEM)(\/[A-Z])?$/.test(col)) {
    const n = parseFloat(text);
    return Number.isNaN(n) ? Number.NaN : n;
  }
  if (col === "READY") {
    const m = /^(\d+)\/(\d+)$/.exec(text);
    if (m) return Number(m[2]) === 0 ? 0 : Number(m[1]) / Number(m[2]);
  }
  return text.toLowerCase();
}

export function compareValues(a: string | number, b: string | number): number {
  if (typeof a === "number" && typeof b === "number") return a === b ? 0 : a < b ? -1 : 1;
  return naturalCompare(String(a), String(b));
}

const isDigit = (c: number) => c >= 48 && c <= 57;

/** Natural order as k9s sorts: digit runs compare by value, so node-2 < node-10. */
export function naturalCompare(a: string, b: string): number {
  let i = 0;
  let j = 0;
  while (i < a.length && j < b.length) {
    const ca = a.charCodeAt(i);
    const cb = b.charCodeAt(j);
    if (isDigit(ca) && isDigit(cb)) {
      let ei = i;
      let ej = j;
      while (ei < a.length && isDigit(a.charCodeAt(ei))) ei++;
      while (ej < b.length && isDigit(b.charCodeAt(ej))) ej++;
      // Compare by value without overflow: strip leading zeros, then length, then digits.
      let si = i;
      let sj = j;
      while (si < ei - 1 && a.charCodeAt(si) === 48) si++;
      while (sj < ej - 1 && b.charCodeAt(sj) === 48) sj++;
      const la = ei - si;
      const lb = ej - sj;
      if (la !== lb) return la < lb ? -1 : 1;
      const da = a.slice(si, ei);
      const db = b.slice(sj, ej);
      if (da !== db) return da < db ? -1 : 1;
      i = ei;
      j = ej;
      continue;
    }
    if (ca !== cb) return ca < cb ? -1 : 1;
    i++;
    j++;
  }
  const ra = a.length - i;
  const rb = b.length - j;
  if (ra !== rb) return ra < rb ? -1 : 1;
  return a < b ? -1 : a > b ? 1 : 0; // same value, different zero padding
}

/** The order as the address and a bookmark write it: "AGE", "-AGE" (descending), "" (default). */
export function sortParam(s: SortSpec): string {
  return s.col ? `${s.desc ? "-" : ""}${s.col}` : "";
}

export function parseSort(p: string): SortSpec {
  const desc = p.startsWith("-");
  const col = desc ? p.slice(1) : p;
  return col ? { col, desc } : DEFAULT_SORT;
}

/** Pressing the key for the current column reverses it; a new column starts ascending. */
export function toggleSort(cur: SortSpec, col: string): SortSpec {
  return cur.col === col ? { col, desc: !cur.desc } : { col, desc: false };
}

const numeric = new Set<string>();

/** Names the columns of the table on screen whose cells are plain numbers ("12.5"): they sort by value. */
export function setNumericCols(names: readonly string[]): void {
  numeric.clear();
  for (const n of names) numeric.add(n);
}
