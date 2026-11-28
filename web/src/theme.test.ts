/// <reference types="node" />
import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { effectiveTheme, parsePref, rgbToHex, togglePref } from "./theme";

// ---- palette from styles.css: --name: light-dark(LIGHT, DARK) or a plain colour ----
const css = readFileSync(new URL("./styles.css", import.meta.url), "utf8");
const root = css.slice(css.indexOf(":root {"), css.indexOf("}", css.indexOf(":root {")));
const vars = new Map<string, [string, string]>();
for (const m of root.matchAll(/--([\w-]+):\s*([^;]+);/g)) {
  const v = m[2]!.trim();
  const ld = v.match(/^light-dark\(\s*(.+?)\s*,\s*(.+?)\s*\)$/);
  vars.set(m[1]!, ld ? [ld[1]!, ld[2]!] : [v, v]);
}
type Mode = 0 | 1; // 0 light, 1 dark
const MODES: [Mode, string][] = [
  [0, "light"],
  [1, "dark"],
];

type RGB = [number, number, number];
function color(name: string, mode: Mode): RGB {
  let v = vars.get(name)?.[mode];
  if (v === undefined) throw new Error(`--${name} not defined`);
  const ref = v.match(/^var\(--([\w-]+)\)$/);
  if (ref) return color(ref[1]!, mode);
  v = v.replace(/^#/, "");
  if (!/^[0-9a-f]{6}([0-9a-f]{2})?$/i.test(v)) throw new Error(`--${name}: not a hex colour: ${v}`);
  return [0, 2, 4].map((i) => parseInt(v!.slice(i, i + 2), 16)) as RGB;
}
const lin = (c: number) => {
  const s = c / 255;
  return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
};
const lum = ([r, g, b]: RGB) => 0.2126 * lin(r) + 0.7152 * lin(g) + 0.0722 * lin(b);
function ratio(a: RGB, b: RGB): number {
  const [x, y] = [lum(a), lum(b)].sort((p, q) => q - p) as [number, number];
  return (x + 0.05) / (y + 0.05);
}

const ROWS = ["std", "add", "mod", "pending", "error", "kill", "completed"];
const ON_BG = [
  "text", "body", ...ROWS, "logo", "info-label", "menu-key", "menu-num", "title", "title-hl", "counter", "filter",
  "prompt", "suggest", "yaml-key", "yaml-val", "dim", "on", "off",
];
const ANSI = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"].flatMap((c) => [c, `bright-${c}`]);

// [foreground, background, what]
const PAIRS: [string, string, string][] = [
  ...ON_BG.map((f): [string, string, string] => [f, "bg", "text on the page"]),
  ...ROWS.map((r): [string, string, string] => ["cursor-fg", r, "cursor bar"]),
  ["cursor-fg", "cursor-bg", "picker cursor"],
  ["crumb-fg", "crumb-bg", "crumb chip"],
  ["crumb-fg", "crumb-active", "active crumb chip"],
  ["hit-fg", "hit-bg", "search hit"],
  ["match-fg", "match-bg", "current search hit"],
  ["btn-fg", "title", "focused button"],
  ["text", "input-bg", "input text"],
  ["qr-fg", "qr-bg", "QR code"],
  ["term-fg", "term-bg", "terminal text"],
  ...ANSI.filter((c) => c !== "black").map((c): [string, string, string] => [`term-${c}`, "term-bg", "ANSI colour"]),
];

describe("theme contrast (WCAG AA, 4.5:1 for text)", () => {
  for (const [mode, label] of MODES) {
    it.each(PAIRS)(`${label}: --%s on --%s (%s)`, (fg, bg) => {
      expect(ratio(color(fg, mode), color(bg, mode))).toBeGreaterThanOrEqual(4.5);
    });
  }
  // ANSI black is the background colour family in a dark terminal; on light it is ordinary text.
  it("light: --term-black is readable", () => {
    expect(ratio(color("term-black", 0), color("term-bg", 0))).toBeGreaterThanOrEqual(4.5);
  });

  it("every colour variable has both a light and a dark value, or is deliberately shared", () => {
    const shared = new Set(["qr-bg", "qr-fg", "term-bg"]);
    for (const [name, [l, d]] of vars) {
      if (!/^#|^rgba|^var/.test(l)) continue; // not a colour (spacing, row height)
      if (shared.has(name)) continue;
      expect(l, `--${name}`).not.toBe(d);
    }
  });

  it("no hard-coded colour outside :root", () => {
    const rest = css.slice(0, css.indexOf(":root {")) + css.slice(css.indexOf("}", css.indexOf(":root {")));
    const stripped = rest.replace(/\/\*[\s\S]*?\*\//g, "");
    expect(stripped.match(/#[0-9a-f]{3,8}\b|rgba?\(|hsla?\(/gi) ?? []).toEqual([]);
  });
});

describe("theme choice", () => {
  it("parses the stored preference", () => {
    expect(parsePref("light")).toBe("light");
    expect(parsePref("dark")).toBe("dark");
    expect(parsePref(null)).toBe("auto");
    expect(parsePref("purple")).toBe("auto");
  });
  it("auto follows the OS", () => {
    expect(effectiveTheme("auto", true)).toBe("dark");
    expect(effectiveTheme("auto", false)).toBe("light");
    expect(effectiveTheme("light", true)).toBe("light");
  });
  it(":theme without argument switches to the other look", () => {
    expect(togglePref("auto", true)).toBe("light");
    expect(togglePref("auto", false)).toBe("dark");
    expect(togglePref("light", true)).toBe("dark");
    expect(togglePref("dark", false)).toBe("light");
  });
  it("converts computed colours for xterm", () => {
    expect(rgbToHex("rgb(30, 144, 255)")).toBe("#1e90ff");
    expect(rgbToHex("rgba(30, 144, 255, 0.5)")).toBe("#1e90ff80");
    expect(rgbToHex("rgb(30 144 255 / 25%)")).toBe("#1e90ff40");
    expect(rgbToHex("rgba(0, 0, 0, 1)")).toBe("#000000");
  });
});
