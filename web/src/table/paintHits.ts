// The "/" filter's matches in the cells of a table, painted with the CSS Custom Highlight API:
// ranges over the cells' own text nodes, so the DOM keeps one text per cell (a cell is still
// found by its text, and screen readers read it whole). Browsers without the API show none.

import { highlightSpans, type ParsedFilter } from "../filter";

/** The name in ::highlight() (styles.css). */
export const FILTER_HIT = "filter-hit";

type HighlightLike = { add(r: Range): void; clear(): void };
type Registry = { set(name: string, h: HighlightLike): void; get(name: string): HighlightLike | undefined };

function registry(): Registry | undefined {
  const c = (globalThis as { CSS?: { highlights?: Registry } }).CSS;
  return c?.highlights && typeof (globalThis as { Highlight?: unknown }).Highlight === "function" ? c.highlights : undefined;
}

/** The ranges of every painter (a split view has two tables), rebuilt into the one highlight. */
const painters = new Map<object, Range[]>();

function publish(reg: Registry) {
  let h = reg.get(FILTER_HIT);
  if (!h) {
    h = new (globalThis as unknown as { Highlight: new () => HighlightLike }).Highlight();
    reg.set(FILTER_HIT, h);
  }
  h.clear();
  for (const rs of painters.values()) for (const r of rs) h.add(r);
}

/**
 * Where the spans of a cell's text fall in its text nodes: [node index, offset] pairs for the
 * start and end of each span. Exported for the tests.
 */
export function locate(lengths: readonly number[], spans: readonly [number, number][]): [[number, number], [number, number]][] {
  const at = (pos: number, end: boolean): [number, number] => {
    let base = 0;
    for (let i = 0; i < lengths.length; i++) {
      const len = lengths[i]!;
      // An end on a boundary stays in the node before it; a start moves to the next one.
      if (pos < base + len || (end && pos === base + len)) return [i, pos - base];
      base += len;
    }
    return [Math.max(0, lengths.length - 1), lengths[lengths.length - 1] ?? 0];
  };
  return spans.map(([a, b]) => [at(a, false), at(b, true)]);
}

/**
 * Paints the matches of f in the cells (selector) under root, again whenever they change.
 * Returns the function that stops and removes the paint.
 */
export function paintHits(root: HTMLElement, cells: string, filter: () => ParsedFilter | null): () => void {
  const reg = registry();
  if (!reg) return () => undefined;
  const key = {};
  let frame = 0;
  const paint = () => {
    frame = 0;
    const f = filter();
    const ranges: Range[] = [];
    if (f) {
      for (const cell of root.querySelectorAll<HTMLElement>(cells)) {
        const nodes: Text[] = [];
        const walk = document.createTreeWalker(cell, NodeFilter.SHOW_TEXT);
        for (let n = walk.nextNode(); n; n = walk.nextNode()) nodes.push(n as Text);
        if (nodes.length === 0) continue;
        const text = nodes.map((n) => n.data).join("");
        const spans = highlightSpans(text, f);
        if (spans.length === 0) continue;
        for (const [[si, so], [ei, eo]] of locate(nodes.map((n) => n.data.length), spans)) {
          const r = document.createRange();
          r.setStart(nodes[si]!, so);
          r.setEnd(nodes[ei]!, eo);
          ranges.push(r);
        }
      }
    }
    painters.set(key, ranges);
    publish(reg);
  };
  const schedule = () => {
    if (!frame) frame = requestAnimationFrame(paint);
  };
  const mo = new MutationObserver(schedule);
  mo.observe(root, { subtree: true, childList: true, characterData: true });
  schedule();
  return Object.assign(
    () => {
      mo.disconnect();
      if (frame) cancelAnimationFrame(frame);
      painters.delete(key);
      publish(reg);
    },
    { repaint: schedule },
  );
}
