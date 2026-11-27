// Read-only text helpers: in-text search and hand-written YAML colouring.

export interface Match {
  line: number;
  start: number;
  end: number;
}

/** Case-insensitive literal search. Caps the number of matches to stay cheap. */
export function findMatches(lines: readonly string[], query: string, max = 10_000): Match[] {
  const q = query.toLowerCase();
  if (q === "") return [];
  const out: Match[] = [];
  for (let i = 0; i < lines.length && out.length < max; i++) {
    const l = lines[i]!.toLowerCase();
    let from = 0;
    for (;;) {
      const at = l.indexOf(q, from);
      if (at < 0) break;
      out.push({ line: i, start: at, end: at + q.length });
      if (out.length >= max) break;
      from = at + Math.max(1, q.length);
    }
  }
  return out;
}

/** Index of the next match at or after `line` (wrapping), or -1. */
export function nextMatch(ms: readonly Match[], cur: number, dir: 1 | -1): number {
  if (ms.length === 0) return -1;
  if (cur < 0) return dir === 1 ? 0 : ms.length - 1;
  return (cur + dir + ms.length) % ms.length;
}

export type TokClass = "" | "y-key" | "y-str" | "y-num" | "y-com" | "y-bool" | "y-punct" | "y-doc";

export interface Token {
  text: string;
  cls: TokClass;
}

function scalarClass(v: string): TokClass {
  const t = v.trim();
  if (t === "") return "";
  if (/^(["']).*\1$/.test(t)) return "y-str";
  if (/^-?(\d+(\.\d+)?([eE][-+]?\d+)?|0x[0-9a-fA-F]+|\.inf|\.nan)$/.test(t)) return "y-num";
  if (/^(true|false|null|~|yes|no|on|off)$/i.test(t)) return "y-bool";
  return "y-str";
}

/** Splits a value into scalar + trailing comment (a "#" after whitespace, outside quotes). */
function splitComment(v: string): [string, string] {
  let q: string | null = null;
  for (let i = 0; i < v.length; i++) {
    const c = v[i]!;
    if (q) {
      if (c === q) q = null;
    } else if (c === '"' || c === "'") q = c;
    else if (c === "#" && (i === 0 || /\s/.test(v[i - 1]!))) return [v.slice(0, i), v.slice(i)];
  }
  return [v, ""];
}

/** Colours one YAML line: keys, strings, numbers, booleans/null, comments. */
export function tokenizeYaml(line: string): Token[] {
  const out: Token[] = [];
  const push = (text: string, cls: TokClass) => text && out.push({ text, cls });
  const ind = /^\s*/.exec(line)![0];
  let rest = line.slice(ind.length);
  push(ind, "");
  if (rest.startsWith("#")) {
    push(rest, "y-com");
    return out;
  }
  if (/^(---|\.\.\.)\s*$/.test(rest)) {
    push(rest, "y-doc");
    return out;
  }
  while (rest.startsWith("- ") || rest === "-") {
    push(rest.slice(0, rest === "-" ? 1 : 2), "y-punct");
    rest = rest === "-" ? "" : rest.slice(2);
  }
  const km = /^("[^"]*"|'[^']*'|[^\s:#"'][^:#]*?)(:)(\s|$)/.exec(rest);
  if (km) {
    push(km[1]!, "y-key");
    push(km[2]!, "y-punct");
    rest = rest.slice(km[1]!.length + 1);
  }
  const [val, com] = splitComment(rest);
  const lead = /^\s*/.exec(val)![0];
  push(lead, "");
  const body = val.slice(lead.length);
  if (/^[|>][-+]?\s*$/.test(body)) push(body, "y-punct");
  else push(body, scalarClass(body));
  push(com, "y-com");
  return out;
}

export interface Segment {
  text: string;
  cls: string;
}

/**
 * Merges token classes with search-match ranges for one line.
 * `current` is the index into `ranges` of the focused match, or -1.
 */
export function segments(tokens: readonly Token[], ranges: readonly [number, number][], current = -1): Segment[] {
  if (ranges.length === 0) return tokens.map((t) => ({ text: t.text, cls: t.cls }));
  const out: Segment[] = [];
  let pos = 0;
  for (const t of tokens) {
    const tEnd = pos + t.text.length;
    let cur = pos;
    for (let ri = 0; ri < ranges.length; ri++) {
      const [s, e] = ranges[ri]!;
      if (e <= cur || s >= tEnd) continue;
      if (s > cur) out.push({ text: t.text.slice(cur - pos, s - pos), cls: t.cls });
      const a = Math.max(s, cur);
      const b = Math.min(e, tEnd);
      out.push({ text: t.text.slice(a - pos, b - pos), cls: `${t.cls} ${ri === current ? "m-cur" : "m-hit"}`.trim() });
      cur = b;
    }
    if (cur < tEnd) out.push({ text: t.text.slice(cur - pos), cls: t.cls });
    pos = tEnd;
  }
  return out;
}
