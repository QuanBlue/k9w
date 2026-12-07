// k9s-style filters. Everywhere: case-insensitive substring, a leading "!" inverts, and a regular
// expression when the text has regex characters (or after "-r"). Tables also take
// "-l <label selector>" (applied by the API server, through the watch) and "-f <text>" (fuzzy
// match on the name).

import { compileRegex } from "./regex";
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
  /** Set when the filter is a regular expression: used instead of the needle. */
  test?: (text: string) => boolean;
  /** The spans of a lower-cased text the expression matches (to highlight). */
  spans?: (text: string) => [number, number][];
  /** Why the expression cannot be used; the needle is then matched as plain text. */
  error?: string;
}

/** "-r <expression>": a regular expression even when it has no regex characters. */
const REGEX_MODE = /^-r(?:\s+|$)/;
/** A "." alone does not count: names, versions and addresses are full of them. */
const LOOKS_LIKE_REGEX = /[\\^$*+?|()[\]{}]/;

export function parseFilter(raw: string): ParsedFilter | null {
  let s = raw.trim();
  let invert = false;
  if (s.startsWith("!")) {
    invert = true;
    s = s.slice(1).trim();
  }
  const forced = REGEX_MODE.test(s);
  if (forced) s = s.replace(REGEX_MODE, "").trim();
  if (s === "") return null;
  const f: ParsedFilter = { needle: s.toLowerCase(), invert };
  if (!forced && !LOOKS_LIKE_REGEX.test(s)) return f;
  // Not lower-cased first: \D, \W and \S mean the opposite of \d, \w and \s.
  const re = compileRegex(s);
  return "error" in re ? { ...f, error: re.error } : { ...f, test: re.test, spans: re.spans };
}

/**
 * The [start, end) spans of text a text filter matched: every occurrence of the needle, or the
 * matches of the expression. None for no filter, an inverted one, or a label or fuzzy filter.
 */
export function highlightSpans(text: string, f: ParsedFilter | null): [number, number][] {
  if (!f || f.invert || text === "") return [];
  const lower = text.toLowerCase();
  // A few characters change length when lower-cased: the spans would be off, so show none.
  if (lower.length !== text.length) return [];
  if (f.test) return f.spans ? f.spans(lower) : [];
  const out: [number, number][] = [];
  for (let at = lower.indexOf(f.needle); at >= 0 && f.needle !== ""; at = lower.indexOf(f.needle, at + f.needle.length)) out.push([at, at + f.needle.length]);
  return out;
}

/** text cut at the spans: the highlighted pieces (hit) and the rest, in order, for rendering as text nodes and <mark>s. */
export function spanRuns(text: string, spans: readonly [number, number][]): { text: string; hit: boolean }[] {
  if (spans.length === 0) return [{ text, hit: false }];
  const out: { text: string; hit: boolean }[] = [];
  let at = 0;
  for (const [a, b] of spans) {
    if (a > at) out.push({ text: text.slice(at, a), hit: false });
    out.push({ text: text.slice(a, b), hit: true });
    at = b;
  }
  if (at < text.length) out.push({ text: text.slice(at), hit: false });
  return out;
}

/** What is wrong with the regular expression of a filter, or null. */
export function filterError(raw: string): string | null {
  const t = parseTableFilter(raw);
  if (t?.kind !== "text" || !t.text.error) return null;
  return `Invalid regular expression: ${t.text.error}. Matching it as plain text.`;
}

/** `text` must already be lower-cased. */
export function matches(text: string, f: ParsedFilter | null): boolean {
  if (!f) return true;
  return (f.test ? f.test(text) : text.includes(f.needle)) !== f.invert;
}

/** The row keys a table filter shows. A label filter is the server's job: it hides nothing here. */
export function filterKeys(
  order: readonly string[],
  text: ReadonlyMap<string, string>,
  raw: string,
  name: (key: string) => string = () => "",
  /** The row's cells joined by FIELD_SEP, for expressions: "^" and "$" then mean a cell's ends. */
  fields?: (key: string) => string,
): readonly string[] {
  const f = parseTableFilter(raw);
  if (f?.kind === "text") {
    const of = f.text.test && fields ? fields : (k: string) => text.get(k) ?? "";
    return order.filter((k) => matches(of(k), f.text));
  }
  if (f?.kind === "fuzzy") return order.filter((k) => fuzzyMatch(name(k), f.needle) !== null);
  return order;
}
