// Which visible lines are cut at the left or right edge of a scroller (wrap off), for the
// « / » markers (components/EdgeCues.tsx), like `less -S` marks cut lines.

/** A line: its top and height in the scroller's content, and its width in characters. */
export interface LineBox {
  top: number;
  height: number;
  chars: number;
}

/** The scroller's viewport, in pixels; cw is the width of one character. */
export interface View {
  top: number;
  height: number;
  left: number;
  width: number;
  cw: number;
}

/** A marker row, y pixels below the top of the viewport. */
export interface Cue {
  y: number;
  height: number;
  left: boolean;
  right: boolean;
}

export function cuesFor(lines: readonly LineBox[], v: View): Cue[] {
  const out: Cue[] = [];
  for (const l of lines) {
    if (l.top + l.height <= v.top || l.top >= v.top + v.height) continue;
    const w = l.chars * v.cw;
    const left = v.left > 0.5 && w > 0;
    const right = w > v.left + v.width + 0.5;
    if (left || right) out.push({ y: l.top - v.top, height: l.height, left, right });
  }
  return out;
}

export const sameCues = (a: readonly Cue[], b: readonly Cue[]) =>
  a.length === b.length && a.every((c, i) => c.y === b[i]!.y && c.height === b[i]!.height && c.left === b[i]!.left && c.right === b[i]!.right);
