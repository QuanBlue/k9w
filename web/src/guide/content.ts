// The in-app user guide (":guide"), in English (en.ts). Plain data, so that tests can check it.
// In a text, `x` renders as a key or command and [[id]] as a link to that section. Keep it in
// step with docs/keybindings.md.

import { en } from "./en";

export type Block =
  /** A short paragraph. */
  | { text: string }
  /** A heading inside a section, such as "How to add a cluster". */
  | { h: string }
  /** Numbered how-to steps. */
  | { steps: string[] }
  | { list: string[] }
  /** Key or command, what it does. */
  | { keys: [string, string][] }
  /** Name, meaning. */
  | { table: [string, string][] }
  /** One or two sentences. */
  | { tip: string }
  | { warn: string };

export interface Section {
  id: string;
  title: string;
  /** One line at the top of the section. */
  summary: string;
  blocks: Block[];
  /** Subsections: shown under the section in the body and indented in the contents. */
  children?: Section[];
}

/** Sections with their subsections, parents first (depth-first). */
export function flatten(secs: Section[]): Section[] {
  return secs.flatMap((s) => [s, ...(s.children ?? [])]);
}

export const GUIDE: Section[] = en;

export interface Place {
  /** Index of the top-level section. */
  sec: number;
  /** Id of the subsection, "" for the section itself. */
  sub: string;
  /** "5" or "5.3". */
  num: string;
  title: string;
}

/** Where a section or subsection is, by id. */
export function placeOf(secs: Section[], id: string): Place | null {
  for (const [i, s] of secs.entries()) {
    if (s.id === id) return { sec: i, sub: "", num: `${i + 1}`, title: s.title };
    const k = (s.children ?? []).findIndex((c) => c.id === id);
    if (k >= 0) return { sec: i, sub: id, num: `${i + 1}.${k + 1}`, title: s.children![k]!.title };
  }
  return null;
}

export interface Part {
  code: boolean;
  text: string;
  /** The id of a [[cross-reference]]. */
  ref?: string;
}

/** Splits a text into plain parts, `code` spans and [[cross-references]]. */
export function inline(text: string): Part[] {
  return text
    .split(/(`[^`]*`|\[\[[a-z]+\]\])/)
    .filter((t) => t !== "")
    .map((t) => {
      if (t.length > 1 && t.startsWith("`") && t.endsWith("`")) return { code: true, text: t.slice(1, -1) };
      if (/^\[\[[a-z]+\]\]$/.test(t)) return { code: false, text: "", ref: t.slice(2, -2) };
      return { code: false, text: t };
    });
}
