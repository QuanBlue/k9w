/// <reference types="node" />
import { readFileSync } from "node:fs";
import { afterEach, describe, expect, it, vi } from "vitest";
import { parseAuto, parsePref, resolve, rgbToHex } from "./theme";
import { DEFAULT_AUTO, THEMES, themeId, type Scheme } from "./themes";

// ---- palettes: the light-dark() pairs in styles.css (k9w Light, k9s) and the blocks in themes.css ----
const styles = readFileSync(new URL("./styles.css", import.meta.url), "utf8");
const themesCss = readFileSync(new URL("./themes.css", import.meta.url), "utf8");
const DEFAULT_SEL = ':root,\n[data-theme="k9s"],\n[data-theme="k9w-light"] {';

type Vars = Map<string, string>;
const decls = (body: string) => [...body.replace(/\/\*[\s\S]*?\*\//g, "").matchAll(/(--[\w-]+|color-scheme):\s*([^;]+);/g)].map((m) => [m[1]!, m[2]!.trim()] as const);
/** Splits a light-dark() argument list at its top-level comma. */
function lightDark(v: string): [string, string] | null {
  const m = v.match(/^light-dark\((.*)\)$/);
  if (!m) return null;
  let depth = 0;
  for (let i = 0; i < m[1]!.length; i++) {
    const c = m[1]![i];
    if (c === "(") depth++;
    else if (c === ")") depth--;
    else if (c === "," && depth === 0) return [m[1]!.slice(0, i).trim(), m[1]!.slice(i + 1).trim()];
  }
  return null;
}

const palettes = new Map<string, { scheme: string; vars: Vars }>();
const defStart = styles.indexOf(DEFAULT_SEL);
const defBody = styles.slice(defStart + DEFAULT_SEL.length, styles.indexOf("\n}", defStart));
const k9s: Vars = new Map();
const k9wLight: Vars = new Map();
for (const [k, v] of decls(defBody)) {
  if (k === "color-scheme") continue;
  const ld = lightDark(v);
  k9wLight.set(k, ld ? ld[0] : v);
  k9s.set(k, ld ? ld[1] : v);
}
palettes.set("k9s", { scheme: styles.match(/\[data-theme="k9s"\] \{\s*color-scheme: (\w+);/)![1]!, vars: k9s });
palettes.set("k9w-light", { scheme: styles.match(/\[data-theme="k9w-light"\] \{\s*color-scheme: (\w+);/)![1]!, vars: k9wLight });
for (const m of themesCss.matchAll(/\[data-theme="([\w-]+)"\] \{([^}]*)\}/g)) {
  const d = decls(m[2]!);
  palettes.set(m[1]!, { scheme: d.find(([k]) => k === "color-scheme")?.[1] ?? "", vars: new Map(d.filter(([k]) => k !== "color-scheme")) });
}

type RGB = [number, number, number];
function color(vars: Vars, name: string): RGB {
  let v = vars.get(`--${name}`);
  if (v === undefined) throw new Error(`--${name} not defined`);
  const ref = v.match(/^var\(--([\w-]+)\)$/);
  if (ref) return color(vars, ref[1]!);
  v = v.replace(/^#/, "");
  if (!/^[0-9a-f]{6}$/i.test(v)) throw new Error(`--${name}: not an opaque hex colour: ${v}`);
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
  "text", "body", ...ROWS, "logo", "info-label", "menu-key", "menu-num", "menu-text", "title", "title-hl", "counter", "filter",
  "prompt", "suggest", "yaml-key", "yaml-val", "dim", "on", "off",
];
const ANSI = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"].flatMap((c) => [c, `bright-${c}`]);
/** ANSI slots that are background tones, not text: black in a dark terminal; white and bright
 *  white in a light one (programs that print white assume a dark background, and Solarized
 *  Light and Catppuccin Latte define them as background shades). */
const ANSI_BG: Record<Scheme, string[]> = { dark: ["black"], light: ["white", "bright-white"] };

/** [foreground, background, what, minimum ratio] */
function pairs(scheme: Scheme): [string, string, string, number][] {
  return [
    ...ON_BG.map((f): [string, string, string, number] => [f, "bg", "text on the page", 4.5]),
    ...ROWS.map((r): [string, string, string, number] => ["cursor-fg", r, "cursor bar on a row", 4.5]),
    ["cursor-fg", "text", "cursor bar on a plain row", 4.5],
    ["cursor-fg", "filter", "cursor bar on a marked row", 4.5],
    ["cursor-fg", "cursor-bg", "picker cursor", 4.5],
    ["crumb-fg", "crumb-bg", "crumb chip", 4.5],
    ["crumb-fg", "crumb-active", "active crumb chip", 4.5],
    ["hit-fg", "hit-bg", "search hit", 4.5],
    ["match-fg", "match-bg", "current search hit", 4.5],
    ["btn-fg", "title", "focused button", 4.5],
    ["btn-fg", "error", "focused danger button (delete, kill, force apply)", 4.5],
    ["title", "bg", "button", 4.5],
    ["text", "input-bg", "input text", 4.5],
    ["qr-fg", "qr-bg", "QR code", 4.5],
    ["term-fg", "term-bg", "terminal text", 4.5],
    ...ANSI.filter((c) => !ANSI_BG[scheme].includes(c)).map((c): [string, string, string, number] => [`term-${c}`, "term-bg", "ANSI colour", 4.5]),
    // non-text (WCAG 1.4.11): the frame border, focused/tooltip frame border, and focus outline
    ["border", "bg", "frame border", 3],
    ["border-focus", "bg", "focused and tooltip border", 3],
    ["focus", "bg", "focus outline", 3],
  ];
}

const shared = new Map([...decls(styles.slice(styles.indexOf(":root {"))).filter(([k]) => k.startsWith("--qr"))]);
const withShared = (vars: Vars): Vars => new Map([...shared, ...vars]);

describe("themes", () => {
  it("every listed theme has a palette, and every palette is listed with its scheme", () => {
    expect([...palettes.keys()].sort()).toEqual(THEMES.map((t) => t.id).sort());
    for (const t of THEMES) expect(palettes.get(t.id)?.scheme, t.id).toBe(t.scheme);
  });
  it("every theme defines every colour variable", () => {
    const want = [...k9s.keys()].sort();
    expect(want.length).toBeGreaterThan(60);
    for (const [id, p] of palettes) expect([...p.vars.keys()].sort(), id).toEqual(want);
  });
  it("Auto defaults to k9s and k9w Light", () => {
    expect(DEFAULT_AUTO).toEqual({ dark: "k9s", light: "k9w-light" });
  });
});

describe("theme contrast (WCAG AA: 4.5:1 for text, 3:1 for borders)", () => {
  for (const t of THEMES) {
    const vars = withShared(palettes.get(t.id)?.vars ?? new Map());
    it.each(pairs(t.scheme))(`${t.id}: --%s on --%s (%s)`, (fg, bg, _what, min) => {
      expect(ratio(color(vars, fg), color(vars, bg))).toBeGreaterThanOrEqual(min);
    });
  }
});

describe("colours are only defined in theme blocks", () => {
  const strip = (s: string) => s.replace(/\/\*[\s\S]*?\*\//g, "");
  const hex = /#[0-9a-f]{3,8}\b|rgba?\(|hsla?\(/gi;
  it("styles.css: none outside the default palette and the QR block", () => {
    const qrStart = styles.indexOf(":root {");
    const rest = styles.slice(0, defStart) + styles.slice(styles.indexOf("\n}", defStart), qrStart) + styles.slice(styles.indexOf("}", qrStart));
    expect(strip(rest).match(hex) ?? []).toEqual([]);
  });
  it("themes.css: nothing but theme blocks", () => {
    expect(strip(themesCss).replace(/\[data-theme="[\w-]+"\] \{[^}]*\}/g, "").trim()).toBe("");
  });
});

describe("theme choice", () => {
  it("parses the stored preference and migrates the old values", () => {
    expect(parsePref("dracula")).toBe("dracula");
    expect(parsePref("light")).toBe("k9w-light");
    expect(parsePref("dark")).toBe("k9s");
    expect(parsePref("auto")).toBe("auto");
    // No stored choice is k9s, not auto: "auto" is stored when chosen.
    expect(parsePref(null)).toBe("k9s");
    expect(parsePref("purple")).toBe("k9s");
    expect(themeId("Nord")).toBe("nord");
  });
  it("paints k9s (dark) before the script runs, whatever the OS prefers", () => {
    const html = readFileSync(new URL("../index.html", import.meta.url), "utf8");
    const manifest = readFileSync(new URL("../public/site.webmanifest", import.meta.url), "utf8");
    const bg = k9s.get("--bg")!;
    expect(html).toContain('<meta name="color-scheme" content="dark" />');
    expect(html).toContain(`<meta name="theme-color" content="${bg}" />`);
    expect(manifest).toContain(`"background_color": "${bg}"`);
    expect(manifest).toContain(`"theme_color": "${bg}"`);
    expect(html).not.toContain("prefers-color-scheme");
    expect(styles).toContain(":root:not([data-theme]) {\n  color-scheme: dark;\n}");
    expect(styles).not.toMatch(/color-scheme:\s*light dark/);
    const bodyContrast = ratio(color(k9s, "text"), color(k9s, "bg"));
    expect(bodyContrast).toBeGreaterThanOrEqual(14);
    expect(bodyContrast).toBeLessThanOrEqual(17);
  });
  it("parses the Auto pair, keeping each theme to its own scheme", () => {
    expect(parseAuto(null)).toEqual(DEFAULT_AUTO);
    expect(parseAuto('{"dark":"nord","light":"github-light"}')).toEqual({ dark: "nord", light: "github-light" });
    expect(parseAuto('{"dark":"github-light","light":"nord"}')).toEqual(DEFAULT_AUTO);
    expect(parseAuto("{oops")).toEqual(DEFAULT_AUTO);
  });
  it("auto follows the OS with the chosen pair", () => {
    const pair = { dark: "dracula", light: "solarized-light" };
    expect(resolve("auto", pair, true).id).toBe("dracula");
    expect(resolve("auto", pair, false).id).toBe("solarized-light");
    expect(resolve("nord", pair, false).id).toBe("nord");
    expect(resolve("gone", pair, false).id).toBe("k9s");
  });
  it("converts computed colours for xterm", () => {
    expect(rgbToHex("rgb(30, 144, 255)")).toBe("#1e90ff");
    expect(rgbToHex("rgba(30, 144, 255, 0.5)")).toBe("#1e90ff80");
    expect(rgbToHex("rgb(30 144 255 / 25%)")).toBe("#1e90ff40");
    expect(rgbToHex("rgba(0, 0, 0, 1)")).toBe("#000000");
    expect(rgbToHex("#ff00aa")).toBe("#ff00aa");
  });
});

describe("theme runtime and DOM integration", () => {
  afterEach(() => {
    vi.unstubAllGlobals();
    vi.resetModules();
  });

  function setupDom(opts: { initial?: Record<string, string>; matches?: boolean; withBody?: boolean; throwStorage?: boolean; withMatchMedia?: boolean } = {}) {
    const store = new Map<string, string>(Object.entries(opts.initial ?? {}));
    let mqChange: ((e: { matches: boolean }) => void) | undefined;
    let loadCb: (() => void) | undefined;
    const colorSchemeMeta = { content: "", setAttribute(k: string, v: string) { if (k === "content") this.content = v; } };
    const themeColorMeta = { content: "" };
    const rootEl = { dataset: {} as Record<string, string>, appendChild: vi.fn() };
    const bodyEl = { appendChild: vi.fn() };

    vi.stubGlobal("localStorage", opts.throwStorage ? {
      getItem: () => { throw new Error("denied"); },
      setItem: () => { throw new Error("denied"); },
      removeItem: () => { throw new Error("denied"); },
    } : {
      getItem: (k: string) => store.get(k) ?? null,
      setItem: (k: string, v: string) => void store.set(k, v),
      removeItem: (k: string) => void store.delete(k),
    });
    vi.stubGlobal("window", {
      matchMedia: opts.withMatchMedia === false ? undefined : () => ({
        matches: opts.matches ?? true,
        addEventListener: (_: string, cb: (e: { matches: boolean }) => void) => { mqChange = cb; },
      }),
      addEventListener: (ev: string, cb: () => void) => { if (ev === "load") loadCb = cb; },
    });
    vi.stubGlobal("document", {
      documentElement: rootEl,
      body: opts.withBody === false ? null : bodyEl,
      querySelector: () => colorSchemeMeta,
      querySelectorAll: () => [themeColorMeta],
      createElement: () => ({ style: {} as Record<string, string>, remove: vi.fn() }),
    });
    vi.stubGlobal("getComputedStyle", () => ({ color: "rgb(17, 34, 51)" }));

    return { store, rootEl, bodyEl, colorSchemeMeta, themeColorMeta, fireMq: (matches: boolean) => mqChange?.({ matches }), fireLoad: () => loadCb?.() };
  }

  it("migrates stored preferences, applies to DOM, handles setTheme, previewTheme, OS changes, and load", async () => {
    vi.resetModules();
    const dom = setupDom({ initial: { "k9w.theme": "light" }, matches: false });
    const mod = await import("./theme");

    // Migrated "light" -> "k9w-light"
    expect(dom.store.get("k9w.theme")).toBe("k9w-light");
    expect(dom.rootEl.dataset.theme).toBe("k9w-light");
    expect(dom.colorSchemeMeta.content).toBe("light");
    expect(dom.themeColorMeta.content).toBe("#112233");
    expect(mod.describeTheme()).toBe("k9w Light");

    // Window load re-applies theme
    dom.fireLoad();
    expect(dom.rootEl.dataset.theme).toBe("k9w-light");

    // setTheme with auto and custom pair
    const pair = { dark: "dracula", light: "github-light" };
    mod.setTheme("auto", pair);
    // "auto" is a choice now (k9s is the default and is stored as no key).
    expect(dom.store.get("k9w.theme")).toBe("auto");
    expect(dom.store.get("k9w.theme.auto")).toBe(JSON.stringify(pair));
    expect(dom.rootEl.dataset.theme).toBe("github-light");
    expect(mod.describeTheme()).toBe("auto (GitHub Light, from the OS)");

    // OS scheme changes without preview
    dom.fireMq(true);
    expect(dom.rootEl.dataset.theme).toBe("dracula");

    // previewTheme and OS scheme change while previewing
    mod.previewTheme({ pref: "nord", pair });
    expect(mod.activeTheme().id).toBe("nord");
    expect(dom.rootEl.dataset.theme).toBe("nord");
    dom.fireMq(false);
    expect(dom.rootEl.dataset.theme).toBe("nord");

    // clearing preview returns to stored choice
    mod.previewTheme(null);
    expect(dom.rootEl.dataset.theme).toBe("github-light");

    // setTheme back to default auto pair removes AUTO_KEY
    mod.setTheme("auto", DEFAULT_AUTO);
    expect(dom.store.get("k9w.theme.auto")).toBeUndefined();
    mod.setTheme("dracula");
    expect(dom.store.get("k9w.theme")).toBe("dracula");

    // setTheme back to DEFAULT_THEME removes THEME_KEY; reloadTheme re-reads localStorage
    mod.setTheme("k9s");
    expect(dom.store.get("k9w.theme")).toBeUndefined();
    dom.store.set("k9w.theme", "nord");
    mod.reloadTheme();
    expect(mod.themePref()).toBe("nord");
    expect(dom.rootEl.dataset.theme).toBe("nord");
  });

  it("migrates invalid stored theme to the default, falls back to documentElement when body is null, and tolerates throwing storage", async () => {
    vi.resetModules();
    const dom = setupDom({ initial: { "k9w.theme": "nonexistent" }, withBody: false, withMatchMedia: false });
    const mod = await import("./theme");
    expect(dom.store.get("k9w.theme")).toBeUndefined();
    expect(dom.rootEl.appendChild).toHaveBeenCalled();
    expect(mod.themePref()).toBe("k9s"); // an unknown id falls back to the default theme

    vi.resetModules();
    setupDom({ throwStorage: true });
    const mod2 = await import("./theme");
    expect(() => mod2.setTheme("nord")).not.toThrow();
  });

  it("works without DOM (apply is a no-op)", async () => {
    vi.resetModules();
    const mod = await import("./theme");
    expect(() => mod.setTheme("nord")).not.toThrow();
    expect(mod.activeTheme().id).toBe("nord");
  });
});
