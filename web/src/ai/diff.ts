// A small line diff for the proposal card (the YAML editor has none: it is CodeMirror
// without a merge view). Longest common subsequence over the lines between the common
// head and tail, printed as a unified diff with three lines of context.

import { visible } from "./safe";

export type DiffKind = " " | "+" | "-" | "@";

export interface DiffLine {
  kind: DiffKind;
  text: string;
}

const CONTEXT = 3;
/** Above this many cells the LCS table is not built: the middle is shown as removed, then added. */
const MAX_CELLS = 4_000_000;

function split(s: string): string[] {
  if (s === "") return [];
  const lines = s.replace(/\r\n/g, "\n").split("\n");
  if (lines[lines.length - 1] === "") lines.pop();
  return lines;
}

type Op = { k: " " | "+" | "-"; t: string };

function ops(a: string[], b: string[]): Op[] {
  let head = 0;
  while (head < a.length && head < b.length && a[head] === b[head]) head++;
  let tail = 0;
  while (tail < a.length - head && tail < b.length - head && a[a.length - 1 - tail] === b[b.length - 1 - tail]) tail++;
  const am = a.slice(head, a.length - tail);
  const bm = b.slice(head, b.length - tail);
  const out: Op[] = a.slice(0, head).map((t) => ({ k: " ", t }));
  if (am.length * bm.length > MAX_CELLS) {
    for (const t of am) out.push({ k: "-", t });
    for (const t of bm) out.push({ k: "+", t });
  } else {
    // lcs[i][j]: length of the LCS of am[i:] and bm[j:]
    const w = bm.length + 1;
    const lcs = new Uint32Array((am.length + 1) * w);
    for (let i = am.length - 1; i >= 0; i--) {
      for (let j = bm.length - 1; j >= 0; j--) {
        lcs[i * w + j] = am[i] === bm[j] ? lcs[(i + 1) * w + j + 1]! + 1 : Math.max(lcs[(i + 1) * w + j]!, lcs[i * w + j + 1]!);
      }
    }
    let i = 0;
    let j = 0;
    while (i < am.length && j < bm.length) {
      if (am[i] === bm[j]) {
        out.push({ k: " ", t: am[i]! });
        i++;
        j++;
      } else if (lcs[(i + 1) * w + j]! >= lcs[i * w + j + 1]!) out.push({ k: "-", t: am[i++]! });
      else out.push({ k: "+", t: bm[j++]! });
    }
    while (i < am.length) out.push({ k: "-", t: am[i++]! });
    while (j < bm.length) out.push({ k: "+", t: bm[j++]! });
  }
  for (const t of a.slice(a.length - tail)) out.push({ k: " ", t });
  return out;
}

/** Unified diff of two texts; empty when they have the same lines. */
export function unifiedDiff(before: string, after: string): DiffLine[] {
  const all = ops(split(before), split(after));
  const changed: number[] = [];
  all.forEach((o, i) => o.k !== " " && changed.push(i));
  if (changed.length === 0) return [];
  // Merge the context windows of nearby changes into hunks.
  const hunks: [number, number][] = [];
  for (const c of changed) {
    const from = Math.max(0, c - CONTEXT);
    const to = Math.min(all.length, c + CONTEXT + 1);
    const last = hunks[hunks.length - 1];
    if (last && from <= last[1]) last[1] = to;
    else hunks.push([from, to]);
  }
  const out: DiffLine[] = [];
  // Line numbers of the first line of each op, in the old and the new text.
  const oldAt: number[] = [];
  const newAt: number[] = [];
  let o = 1;
  let n = 1;
  for (const op of all) {
    oldAt.push(o);
    newAt.push(n);
    if (op.k !== "+") o++;
    if (op.k !== "-") n++;
  }
  for (const [from, to] of hunks) {
    const slice = all.slice(from, to);
    const oldN = slice.filter((x) => x.k !== "+").length;
    const newN = slice.filter((x) => x.k !== "-").length;
    out.push({ kind: "@", text: `@@ -${oldN === 0 ? oldAt[from]! - 1 : oldAt[from]},${oldN} +${newN === 0 ? newAt[from]! - 1 : newAt[from]},${newN} @@` });
    for (const x of slice) out.push({ kind: x.k, text: visible(x.t) });
  }
  return out;
}

/** Counts of added and removed lines, for the card's one-line summary. */
export function diffStat(d: readonly DiffLine[]): { added: number; removed: number } {
  let added = 0;
  let removed = 0;
  for (const l of d) {
    if (l.kind === "+") added++;
    else if (l.kind === "-") removed++;
  }
  return { added, removed };
}
