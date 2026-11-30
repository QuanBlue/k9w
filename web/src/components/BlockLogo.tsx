// The assistant's wordmark: "K9w" in chunky block pixels, four text rows high. The letters
// are small pixel grids (two pixels per stroke); two pixel rows become one text row with
// the half blocks ▀ ▄ █, so every row has the same width by construction. "K9" is drawn
// quiet and "w" bright. The page header keeps the figlet Logo; this one is for the welcome
// screen only.

import type { JSX } from "solid-js";

const GRIDS: Record<string, readonly string[]> = {
  K: ["##...##.", "##..##..", "##.##...", "####....", "####....", "##.##...", "##..##..", "##...##."],
  "9": [".#####.", "##...##", "##...##", ".######", ".....##", ".....##", "##...##", ".#####."],
  w: [".........", ".........", "##.....##", "##.....##", "##..#..##", "##.###.##", ".#######.", "..##.##.."],
};

const GAP = 2;

/** One letter as text rows: each pair of pixel rows is one row of █ ▀ ▄ and spaces. */
function letterRows(ch: string): string[] {
  const g = GRIDS[ch];
  if (!g) throw new Error(`no glyph for ${ch}`);
  const w = Math.max(...g.map((r) => r.length));
  const px = (r: number, c: number) => g[r]?.[c] === "#";
  const rows: string[] = [];
  for (let r = 0; r < g.length; r += 2) {
    let s = "";
    for (let c = 0; c < w; c++) {
      const top = px(r, c);
      const bot = px(r + 1, c);
      s += top && bot ? "█" : top ? "▀" : bot ? "▄" : " ";
    }
    rows.push(s);
  }
  return rows;
}

/** A word as text rows, letters GAP columns apart. */
export function blockRows(word: string): string[] {
  const letters = [...word].map(letterRows);
  const n = letters[0]?.length ?? 0;
  const gap = " ".repeat(GAP);
  return Array.from({ length: n }, (_, r) => letters.map((l) => l[r]).join(gap));
}

/** "K9w" split in the quiet part and the bright part; every row of the two has the same width. */
export function blockLogo(): { dim: string[]; hi: string[] } {
  const gap = " ".repeat(GAP);
  return { dim: blockRows("K9").map((r) => r + gap), hi: blockRows("w") };
}

export function BlockLogo(props: { class?: string }): JSX.Element {
  const { dim, hi } = blockLogo();
  return (
    <pre class={`block-logo ${props.class ?? ""}`} aria-label="k9w" role="img">
      <span class="block-logo-dim">{dim.join("\n")}</span>
      <span class="block-logo-hi">{hi.join("\n")}</span>
    </pre>
  );
}
