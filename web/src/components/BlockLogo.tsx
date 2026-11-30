// The assistant's wordmark: "K9W" in the figlet "ANSI Shadow" style, solid blocks with a
// box-drawing shadow, six text rows high. "K9" is drawn in the accent colour and "W"
// bright. The page header keeps the figlet Logo; this one is for the welcome screen only.

import type { JSX } from "solid-js";

const GLYPHS: Record<string, readonly string[]> = {
  K: ["██╗  ██╗", "██║ ██╔╝", "█████╔╝ ", "██╔═██╗ ", "██║  ██╗", "╚═╝  ╚═╝"],
  "9": [" █████╗ ", "██╔══██╗", "╚██████║", " ╚═══██║", " █████╔╝", " ╚════╝ "],
  W: ["██╗    ██╗", "██║    ██║", "██║ █╗ ██║", "██║███╗██║", "╚███╔███╔╝", " ╚══╝╚══╝ "],
};

/** A word as text rows, letters side by side (each glyph carries its own spacing). */
export function blockRows(word: string): string[] {
  const letters = [...word.toUpperCase()].map((ch) => {
    const g = GLYPHS[ch];
    if (!g) throw new Error(`no glyph for ${ch}`);
    return g;
  });
  const n = letters[0]?.length ?? 0;
  return Array.from({ length: n }, (_, r) => letters.map((l) => l[r]).join(""));
}

/** "K9W" split in the accent part and the bright part; every row of each has the same width. */
export function blockLogo(): { dim: string[]; hi: string[] } {
  return { dim: blockRows("K9"), hi: blockRows("W") };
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
