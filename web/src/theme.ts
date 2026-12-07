// Theme choice. The colours live in styles.css; this module sets html[data-theme] to the
// active theme id before the first paint (main.tsx imports it first). Until it runs the CSS
// shows the default, k9s (dark), whatever the OS prefers.
// Stored: k9w.theme = a theme id or "auto" (absent: k9s); k9w.theme.auto = {"dark":id,"light":id}.
// Both follow the account (prefs.ts): a change is reported to prefsBus, and the account's
// values, written after sign-in, are read again here.

import { createSignal } from "solid-js";
import { onPrefsApplied, prefChanged } from "./prefsBus";
import { DEFAULT_AUTO, themeById, themeId, type Scheme, type ThemeInfo } from "./themes";

export type AutoPair = Record<Scheme, string>;

export const THEME_KEY = "k9w.theme";
export const AUTO_KEY = "k9w.theme.auto";
/** The theme without a stored choice. */
export const DEFAULT_THEME = "k9s";

/** The stored preference: a theme id or "auto"; old "light"/"dark" map to k9w-light/k9s; none or unknown is k9s. */
export function parsePref(v: unknown): string {
  return themeId(v) ?? DEFAULT_THEME;
}

export function parseAuto(v: unknown): AutoPair {
  const out = { ...DEFAULT_AUTO };
  try {
    const o = typeof v === "string" ? (JSON.parse(v) as Partial<Record<Scheme, unknown>>) : null;
    for (const s of ["dark", "light"] as const) {
      const t = themeById(String(o?.[s] ?? ""));
      if (t && t.scheme === s) out[s] = t.id;
    }
  } catch {
    // malformed: defaults
  }
  return out;
}

/** The theme shown for a preference. */
export function resolve(pref: string, pair: AutoPair, osDark: boolean): ThemeInfo {
  const id = pref === "auto" ? pair[osDark ? "dark" : "light"] : pref;
  return themeById(id) ?? themeById(DEFAULT_AUTO.dark)!;
}

const hasDom = typeof window !== "undefined" && typeof document !== "undefined";
const mq = hasDom && window.matchMedia ? window.matchMedia("(prefers-color-scheme: dark)") : null;

function read(key: string): string | null {
  try {
    return localStorage.getItem(key);
  } catch {
    return null;
  }
}
function write(key: string, v: string | null) {
  try {
    if (v === null) localStorage.removeItem(key);
    else localStorage.setItem(key, v);
  } catch {
    // storage disabled: the choice lasts for this tab
  }
}

function load(): [string, AutoPair] {
  const raw = read(THEME_KEY);
  const pref = parsePref(raw);
  if (hasDom && raw !== null && raw !== pref) write(THEME_KEY, pref === DEFAULT_THEME ? null : pref); // migrate
  return [pref, parseAuto(read(AUTO_KEY))];
}

const [initPref, initPair] = hasDom ? load() : [DEFAULT_THEME, { ...DEFAULT_AUTO }];
const [pref, setPrefSig] = createSignal<string>(initPref);
const [pair, setPairSig] = createSignal<AutoPair>(initPair);
const [osDark, setOsDark] = createSignal(mq ? mq.matches : true);
/** A picker preview: shown, not stored. */
const [preview, setPreviewSig] = createSignal<{ pref: string; pair: AutoPair } | null>(null);

export const themePref = pref;
export const autoPair = pair;
export const prefersDark = osDark;
/** The theme on screen (a preview included). */
export const activeTheme = (): ThemeInfo => {
  const p = preview();
  return p ? resolve(p.pref, p.pair, osDark()) : resolve(pref(), pair(), osDark());
};

function apply(t: ThemeInfo) {
  if (!hasDom) return;
  const root = document.documentElement;
  root.dataset.theme = t.id;
  document.querySelector<HTMLMetaElement>('meta[name="color-scheme"]')?.setAttribute("content", t.scheme);
  const bg = cssColor("--bg");
  for (const m of document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')) m.content = bg;
}

// The DOM first, then the signals: effects run inside the setters and read the resolved colours (xterm).
function show(next: { pref: string; pair: AutoPair; osDark: boolean }) {
  apply(resolve(next.pref, next.pair, next.osDark));
}

export function setTheme(p: string, nextPair: AutoPair = pair()) {
  show({ pref: p, pair: nextPair, osDark: osDark() });
  setPreviewSig(null);
  setPairSig(nextPair);
  setPrefSig(p);
  write(THEME_KEY, p === DEFAULT_THEME ? null : p);
  const isDefault = nextPair.dark === DEFAULT_AUTO.dark && nextPair.light === DEFAULT_AUTO.light;
  write(AUTO_KEY, isDefault ? null : JSON.stringify(nextPair));
  prefChanged();
}

/** Shows the stored choice again: the account's preferences were written after sign-in. */
export function reloadTheme() {
  const [p, nextPair] = load();
  show({ pref: p, pair: nextPair, osDark: osDark() });
  setPreviewSig(null);
  setPairSig(nextPair);
  setPrefSig(p);
}

/** Shows a theme without storing it; null returns to the stored choice. */
export function previewTheme(p: { pref: string; pair: AutoPair } | null) {
  show(p ? { ...p, osDark: osDark() } : { pref: pref(), pair: pair(), osDark: osDark() });
  setPreviewSig(p);
}

/** "dracula", or "auto (k9s, from the OS)". */
export function describeTheme(): string {
  const t = activeTheme();
  return pref() === "auto" ? `auto (${t.name}, from the OS)` : t.name;
}

mq?.addEventListener("change", (e) => {
  const p = preview() ?? { pref: pref(), pair: pair() };
  show({ ...p, osDark: e.matches });
  setOsDark(e.matches);
});
if (hasDom) {
  apply(activeTheme());
  onPrefsApplied(reloadTheme);
  // theme-color reads the resolved --bg: again once the stylesheet is surely in.
  window.addEventListener("load", () => apply(activeTheme()), { once: true });
}

/** Resolves a CSS colour variable to "#rrggbb" or "#rrggbbaa" (for xterm.js). */
export function cssColor(name: string): string {
  const probe = document.createElement("span");
  probe.style.color = `var(${name})`;
  probe.style.display = "none";
  (document.body ?? document.documentElement).appendChild(probe);
  const c = getComputedStyle(probe).color;
  probe.remove();
  return rgbToHex(c);
}

export function rgbToHex(c: string): string {
  const m = c.match(/rgba?\(\s*([\d.]+)[,\s]+([\d.]+)[,\s]+([\d.]+)(?:\s*[,/]\s*([\d.]+%?))?\s*\)/);
  if (!m) return c;
  const h = (n: number) => Math.round(Math.min(255, Math.max(0, n))).toString(16).padStart(2, "0");
  let s = `#${h(+m[1]!)}${h(+m[2]!)}${h(+m[3]!)}`;
  if (m[4] !== undefined) {
    const a = m[4].endsWith("%") ? parseFloat(m[4]) / 100 : parseFloat(m[4]);
    if (a < 1) s += h(a * 255);
  }
  return s;
}
