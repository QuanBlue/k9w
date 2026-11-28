// Light / dark theme. The palette lives in styles.css as light-dark() pairs, so
// the CSS alone follows prefers-color-scheme ("auto", the default) from the
// first paint. An explicit choice is stored under w9s.theme and applied as
// html[data-theme] by this module, which main.tsx imports first.

import { createSignal } from "solid-js";

export type ThemePref = "auto" | "light" | "dark";
export type Theme = "light" | "dark";

export const THEME_KEY = "w9s.theme";

export function parsePref(v: unknown): ThemePref {
  return v === "light" || v === "dark" ? v : "auto";
}

export function effectiveTheme(pref: ThemePref, osDark: boolean): Theme {
  return pref === "auto" ? (osDark ? "dark" : "light") : pref;
}

/** ":theme" without an argument: switch to the other look, as an explicit choice. */
export function togglePref(pref: ThemePref, osDark: boolean): ThemePref {
  return effectiveTheme(pref, osDark) === "dark" ? "light" : "dark";
}

const hasDom = typeof window !== "undefined" && typeof document !== "undefined";
const mq = hasDom && window.matchMedia ? window.matchMedia("(prefers-color-scheme: dark)") : null;

function load(): ThemePref {
  try {
    return parsePref(localStorage.getItem(THEME_KEY));
  } catch {
    return "auto";
  }
}

const [pref, setPrefSig] = createSignal<ThemePref>(hasDom ? load() : "auto");
const [osDark, setOsDark] = createSignal(mq ? mq.matches : true);
export const themePref = pref;
export const theme = (): Theme => effectiveTheme(pref(), osDark());

function apply(p: ThemePref = pref()) {
  if (!hasDom) return;
  const root = document.documentElement;
  // "auto" leaves color-scheme to the CSS (light dark), so OS changes apply live.
  if (p === "auto") delete root.dataset.theme;
  else root.dataset.theme = p;
  const bg = cssColor("--bg");
  for (const m of document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')) m.content = bg;
}

export function setThemePref(p: ThemePref) {
  // The DOM first: effects run inside the setter and read the resolved colours (xterm).
  apply(p);
  setPrefSig(p);
  try {
    if (p === "auto") localStorage.removeItem(THEME_KEY);
    else localStorage.setItem(THEME_KEY, p);
  } catch {
    // storage disabled: the choice lasts for this tab
  }
}

mq?.addEventListener("change", (e) => {
  apply();
  setOsDark(e.matches);
});
apply();
// theme-color reads the resolved --bg: again once the stylesheet is surely in.
if (hasDom) window.addEventListener("load", () => apply(), { once: true });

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
