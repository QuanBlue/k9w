// Lazy chunk: xterm.js, its fit addon and its CSS. Imported only by the shell view.

import { FitAddon } from "@xterm/addon-fit";
import { Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";

export interface Term {
  term: Terminal;
  fit(): void;
  dispose(): void;
}

export function createTerm(el: HTMLElement): Term {
  const term = new Terminal({
    cursorBlink: true,
    fontFamily: getComputedStyle(document.body).fontFamily,
    fontSize: 13,
    lineHeight: 1.1,
    scrollback: 2000,
    allowProposedApi: false,
    theme: {
      background: "#000000",
      foreground: "#e8e8e8",
      cursor: "#ffa500",
      selectionBackground: "#1e90ff80",
    },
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
    dispose: () => term.dispose(),
  };
}
