// The W9S wordmark's shape (Logo.tsx draws it).

/** One string per row; "#" is a filled cell. A cell is twice as tall as it is wide, so a
 *  two-cell vertical stroke is as thick as a one-row horizontal one. */
export const GLYPHS: Readonly<Record<string, readonly string[]>> = {
  W: ["##......##", "##......##", "##..##..##", "##..##..##", "##..##..##", "##########", ".###..###."],
  "9": [".######.", "##....##", "##....##", ".#######", "......##", "##....##", ".######."],
  S: [".######.", "##....##", ".##.....", "..####..", ".....##.", "##....##", ".######."],
};
const WORD = ["W", "9", "S"];
const GAP = 2; // cells between letters
const CELL_H = 2;
export const SLANT = 0.2; // tan of the lean

/** Row runs of the word as rectangles [x, y, w, h], in cell widths. */
export function logoRects(): [number, number, number, number][] {
  const out: [number, number, number, number][] = [];
  let x0 = 0;
  for (const ch of WORD) {
    const g = GLYPHS[ch]!;
    g.forEach((row, y) => {
      for (let x = 0; x < row.length; ) {
        if (row[x] !== "#") {
          x++;
          continue;
        }
        let end = x;
        while (row[end] === "#") end++;
        out.push([x0 + x, y * CELL_H, end - x, CELL_H]);
        x = end;
      }
    });
    x0 += g[0]!.length + GAP;
  }
  return out;
}

