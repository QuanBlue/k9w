// k9s-style filters. Everywhere: case-insensitive substring, a leading "!" inverts. Tables also
// take "-l <label selector>" (applied by the API server, through the watch) and "-f <text>" (fuzzy
// match on the name).

import { parseSelector } from "./selector";

export type TableFilter =
  | { kind: "text"; text: ParsedFilter }
  | { kind: "fuzzy"; needle: string }
  | { kind: "label"; selector: string }
  | { kind: "label-error"; error: string };

/** "-l ..." or "-f ..." (the flag alone, or followed by a space). */
const MODE = /^\s*-([lf])(?:\s+(.*))?$/s;

/** null: nothing to filter by (empty, or a mode with nothing typed after it yet). */
export function parseTableFilter(raw: string): TableFilter | null {
  const m = MODE.exec(raw);
  if (!m) {
    const text = parseFilter(raw);
    return text ? { kind: "text", text } : null;
  }
  const arg = (m[2] ?? "").trim();
  if (arg === "") return null;
  if (m[1] === "f") return { kind: "fuzzy", needle: arg.replace(/\s+/g, "").toLowerCase() };
  const s = parseSelector(arg);
  return "ok" in s ? { kind: "label", selector: s.ok } : { kind: "label-error", error: s.error };
}

/**
 * The positions in text of the characters of needle (lower case), in order: a run of them when
 * text contains the needle as it is, else the first subsequence. null: no match.
 */
export function fuzzyMatch(text: string, needle: string): number[] | null {
  const t = text.toLowerCase();
  const at = t.indexOf(needle);
  if (at >= 0) return Array.from(needle, (_, i) => at + i);
  const out: number[] = [];
  let from = 0;
  for (let i = 0; i < needle.length; i++) {
    const j = t.indexOf(needle[i]!, from);
    if (j < 0) return null;
    out.push(j);
    from = j + 1;
  }
  return out;
}

/** text cut into runs: the matched characters (hit) and the rest. */
export function fuzzyRuns(text: string, positions: readonly number[]): { text: string; hit: boolean }[] {
  const set = new Set(positions);
  const out: { text: string; hit: boolean }[] = [];
  for (let i = 0; i < text.length; i++) {
    const hit = set.has(i);
    const last = out[out.length - 1];
    if (last && last.hit === hit) last.text += text[i];
    else out.push({ text: text[i]!, hit });
  }
  return out;
}

export interface ParsedFilter {
  needle: string;
  invert: boolean;
}

export function parseFilter(raw: string): ParsedFilter | null {
  let s = raw.trim();
  let invert = false;
  if (s.startsWith("!")) {
    invert = true;
    s = s.slice(1).trim();
  }
  if (s === "") return null;
  return { needle: s.toLowerCase(), invert };
}

/** `text` must already be lower-cased. */
export function matches(text: string, f: ParsedFilter | null): boolean {
  if (!f) return true;
  return text.includes(f.needle) !== f.invert;
}

/** The row keys a table filter shows. A label filter is the server's job: it hides nothing here. */
export function filterKeys(order: readonly string[], text: ReadonlyMap<string, string>, raw: string, name: (key: string) => string = () => ""): readonly string[] {
  const f = parseTableFilter(raw);
  if (f?.kind === "text") return order.filter((k) => matches(text.get(k) ?? "", f.text));
  if (f?.kind === "fuzzy") return order.filter((k) => fuzzyMatch(name(k), f.needle) !== null);
  return order;
}
