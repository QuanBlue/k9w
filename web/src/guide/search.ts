// Search of the user guide: case and accents are ignored ("resume" finds "résumé"). A match is
// one line of the guide: a title, a paragraph, a step or a table row.

import { inline, placeOf, type Block, type Section } from "./content";
import { glossaryText } from "../glossary";

/** Folds a text for comparison, one character for one, so that positions stay the same. */
export function fold(s: string): string {
  let out = "";
  for (let i = 0; i < s.length; i++) {
    const base = s[i]!.normalize("NFD")[0]!.toLowerCase()[0]!;
    out += base === "đ" ? "d" : base;
  }
  return out;
}

/** The [start, end) ranges of the query in the text, left to right. */
export function ranges(text: string, query: string): [number, number][] {
  const q = fold(query);
  if (!q) return [];
  const t = fold(text);
  const out: [number, number][] = [];
  for (let at = t.indexOf(q); at >= 0; at = t.indexOf(q, at + q.length)) out.push([at, at + q.length]);
  return out;
}

export interface Unit {
  /** Index of the top-level section. */
  sec: number;
  sub: string;
  /** Matches the data-u attribute of the element that shows it. */
  key: string;
  text: string;
}

/** The text of a string as it is shown: no backticks, references by number and title. */
export function plain(secs: Section[], s: string): string {
  return inline(s)
    .map((p) => {
      if (!p.ref) return p.text;
      const at = placeOf(secs, p.ref);
      return at ? `${at.num} ${at.title}` : p.ref;
    })
    .join("");
}

function blockUnits(b: Block): [string, string][] {
  if ("text" in b) return [["", b.text]];
  if ("h" in b) return [["", b.h]];
  if ("tip" in b) return [["", b.tip]];
  if ("warn" in b) return [["", b.warn]];
  if ("steps" in b) return b.steps.map((t, i) => [`:${i}`, t]);
  if ("list" in b) return b.list.map((t, i) => [`:${i}`, t]);
  if ("glossary" in b) return b.glossary.map((c, i) => [`:${i}`, glossaryText(c)]);
  return ("keys" in b ? b.keys : b.table).map(([k, d], i) => [`:${i}`, `${k} ${d}`]);
}

/** Every line of the guide, in reading order. */
export function units(secs: Section[]): Unit[] {
  const out: Unit[] = [];
  const add = (sec: number, sub: string, s: Section) => {
    const push = (key: string, text: string) => out.push({ sec, sub, key: `${s.id}:${key}`, text: plain(secs, text) });
    push("title", s.title);
    push("summary", s.summary);
    s.blocks.forEach((b, i) => blockUnits(b).forEach(([k, t]) => push(`${i}${k}`, t)));
  };
  secs.forEach((s, i) => {
    add(i, "", s);
    for (const c of s.children ?? []) add(i, c.id, c);
  });
  return out;
}

export function find(all: Unit[], query: string): Unit[] {
  const q = fold(query.trim());
  return q ? all.filter((u) => fold(u.text).includes(q)) : [];
}
