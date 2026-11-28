// Lazy chunk: xterm.js, its fit addon and its CSS. Imported only by the shell view.

import { FitAddon } from "@xterm/addon-fit";
import { Terminal, type ITheme } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { cssColor } from "../theme";

export interface Term {
  term: Terminal;
  fit(): void;
  /** Re-reads the --term-* colours (call after a theme change). */
  retheme(): void;
  dispose(): void;
}

const ANSI = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"] as const;
const cap = (s: string) => s[0]!.toUpperCase() + s.slice(1);

/** The terminal colours of the current theme, from the --term-* CSS variables. */
export function termTheme(): ITheme {
  const t: Record<string, string> = {
    background: cssColor("--term-bg"),
    foreground: cssColor("--term-fg"),
    cursor: cssColor("--term-cursor"),
    cursorAccent: cssColor("--term-bg"),
    selectionBackground: cssColor("--term-sel"),
  };
  for (const c of ANSI) {
    t[c] = cssColor(`--term-${c}`);
    t[`bright${cap(c)}`] = cssColor(`--term-bright-${c}`);
  }
  return t as ITheme;
}

export function createTerm(el: HTMLElement): Term {
  const term = new Terminal({
    cursorBlink: true,
    fontFamily: getComputedStyle(document.body).fontFamily,
    fontSize: 13,
    lineHeight: 1.1,
    scrollback: 2000,
    allowProposedApi: false,
    theme: termTheme(),
  });
  const fit = new FitAddon();
  term.loadAddon(fit);
  term.open(el);
  return {
    term,
    fit: () => {
      try {
        fit.fit();
      } catch {
        // element not laid out yet
      }
    },
    retheme: () => {
      term.options.theme = termTheme();
    },
    dispose: () => term.dispose(),
  };
}
