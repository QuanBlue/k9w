// Copy from the describe/YAML view: the selection's two ends as line/column positions,
// turned into text from the source lines, so the clipboard gets exactly the selected
// characters, one "\n" between lines, whatever the DOM looks like (virtual window,
// highlight spans, wrapped rows).

export interface Pos {
  line: number;
  col: number;
}

const before = (a: Pos, b: Pos) => a.line < b.line || (a.line === b.line && a.col <= b.col);

export function sliceLines(lines: readonly string[], a: Pos, b: Pos): string {
  if (lines.length === 0) return "";
  let [s, e] = before(a, b) ? [a, b] : [b, a];
  const clamp = (p: Pos): Pos => {
    if (p.line < 0) return { line: 0, col: 0 };
    if (p.line >= lines.length) return { line: lines.length - 1, col: lines[lines.length - 1]!.length };
    return { line: p.line, col: Math.min(Math.max(0, p.col), lines[p.line]!.length) };
  };
  s = clamp(s);
  e = clamp(e);
  if (s.line === e.line) return lines[s.line]!.slice(s.col, e.col);
  const out = [lines[s.line]!.slice(s.col)];
  for (let i = s.line + 1; i < e.line; i++) out.push(lines[i]!);
  out.push(lines[e.line]!.slice(0, e.col));
  return out.join("\n");
}

/**
 * A DOM boundary point inside the view as a position. Lines are elements with data-i; a
 * point on a container between lines (the pointer went past the text) snaps to the end of
 * the line before it, or the start of the line after it.
 */
export function posOf(node: Node, offset: number, root: Element): Pos | null {
  const el = node.nodeType === 1 ? (node as Element) : node.parentElement;
  if (!el || !root.contains(el)) return null;
  const line = el.closest<HTMLElement>("[data-i]");
  if (line && root.contains(line)) {
    const r = document.createRange();
    r.setStart(line, 0);
    r.setEnd(node, offset);
    return { line: Number(line.dataset.i), col: r.toString().length };
  }
  const lineIn = (n: Node | undefined, last: boolean): HTMLElement | null => {
    if (!(n instanceof HTMLElement)) return null;
    if (n.matches("[data-i]")) return n;
    const all = n.querySelectorAll<HTMLElement>("[data-i]");
    return all.length ? all[last ? all.length - 1 : 0]! : null;
  };
  const kids = node === el ? Array.from(el.childNodes) : [];
  for (let i = offset; i < kids.length; i++) {
    const l = lineIn(kids[i], false);
    if (l) return { line: Number(l.dataset.i), col: 0 };
  }
  for (let i = Math.min(offset, kids.length) - 1; i >= 0; i--) {
    const l = lineIn(kids[i], true);
    if (l) return { line: Number(l.dataset.i), col: Infinity };
  }
  const all = root.querySelectorAll<HTMLElement>("[data-i]");
  const last = all[all.length - 1];
  return last ? { line: Number(last.dataset.i), col: Infinity } : null;
}
