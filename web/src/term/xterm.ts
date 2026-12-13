// Lazy chunk: xterm.js, its fit addon, command suggestions, and CSS. Imported only by the shell view.

import { FitAddon } from "@xterm/addon-fit";
import { Terminal, type IDisposable, type ITheme } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { cssColor } from "../theme";
import {
  bufferReadyForLine,
  builtinsForContext,
  nextSegment,
  historyForTarget,
  LineTracker,
  matchSuggestion,
  recordCommand,
  type SuggestContext,
} from "./suggest";

export type { SuggestContext };

export interface SuggestOptions {
  context: SuggestContext;
  targetKey: string;
  sendData: (data: string) => void;
}

export interface Term {
  term: Terminal;
  fit(): void;
  /** Re-reads the --term-* colours (call after a theme change). */
  retheme(): void;
  /** Writes terminal output from the remote shell and updates ghost suggestion state. */
  write(data: string | Uint8Array): void;
  /** Handles suggestion keys (Tab, ArrowRight, Esc); returns false when consumed. */
  handleKey(e: KeyboardEvent): boolean;
  dispose(): void;
}

const ANSI = ["black", "red", "green", "yellow", "blue", "magenta", "cyan", "white"] as const;
const cap = (s: string) => s[0]!.toUpperCase() + s.slice(1);
const PRINT_QUIET_MS = 180;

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

export function createTerm(el: HTMLElement, suggest?: SuggestOptions): Term {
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

  const tracker = suggest ? new LineTracker((cmd) => recordCommand(suggest.targetKey, cmd)) : null;
  const screenEl = suggest ? term.element?.querySelector<HTMLElement>(".xterm-screen") ?? null : null;
  let ghostEl: HTMLSpanElement | null = null;
  if (screenEl && typeof document.createElement === "function") {
    ghostEl = document.createElement("span");
    ghostEl.className = "term-ghost";
    ghostEl.setAttribute("aria-hidden", "true");
    ghostEl.style.display = "none";
    screenEl.appendChild(ghostEl);
  }

  let currentRest = "";
  let printing = false;
  let printTimer: ReturnType<typeof setTimeout> | undefined;
  let consumedKey: string | null = null;
  const disposables: IDisposable[] = [];

  function computeRest(): string {
    if (!suggest || !tracker || printing || term.options.disableStdin) return "";
    const typed = tracker.activeLine;
    if (!typed) return "";
    const buf = term.buffer?.active;
    if (buf && !bufferReadyForLine(buf, term.cols, typed)) return "";
    // One step at a time (next word or path part); Tab takes it and the next step shows.
    return nextSegment(matchSuggestion(typed, historyForTarget(suggest.targetKey), builtinsForContext(suggest.context)));
  }

  function updateGhost(): void {
    currentRest = computeRest();
    if (!ghostEl || !screenEl) return;
    const buf = term.buffer?.active;
    if (!currentRest || !buf) {
      ghostEl.style.display = "none";
      ghostEl.textContent = "";
      return;
    }
    const w = screenEl.clientWidth;
    const h = screenEl.clientHeight;
    if (w <= 0 || h <= 0 || term.cols <= 0 || term.rows <= 0) {
      ghostEl.style.display = "none";
      ghostEl.textContent = "";
      return;
    }
    const cellW = w / term.cols;
    const cellH = h / term.rows;
    // One box per character, each exactly one cell wide: the page font's own advance differs from
    // xterm's cell grid, and free-flowing text drifted over the echoed characters.
    if (typeof ghostEl.replaceChildren !== "function") ghostEl.textContent = currentRest;
    else ghostEl.replaceChildren(
      ...Array.from(currentRest, (ch) => {
        const c = document.createElement("span");
        c.textContent = ch;
        c.style.display = "inline-block";
        c.style.width = `${cellW}px`;
        c.style.textAlign = "center";
        return c;
      }),
    );
    ghostEl.style.left = `${buf.cursorX * cellW}px`;
    ghostEl.style.top = `${buf.cursorY * cellH}px`;
    ghostEl.style.height = `${cellH}px`;
    ghostEl.style.lineHeight = `${cellH}px`;
    ghostEl.style.maxWidth = `${Math.max(0, (term.cols - buf.cursorX) * cellW)}px`;
    ghostEl.style.fontFamily = term.options.fontFamily ?? "monospace";
    ghostEl.style.fontSize = `${term.options.fontSize ?? 13}px`;
    ghostEl.style.display = "block";
  }

  function acceptSuggestion(): void {
    if (!suggest || !tracker || !currentRest) return;
    const rest = currentRest;
    tracker.accept(rest);
    currentRest = "";
    updateGhost();
    suggest.sendData(rest);
  }

  if (tracker) {
    const sub = (d?: IDisposable) => d && disposables.push(d);
    sub(
      term.onData?.((d) => {
        const before = tracker.activeLine;
        tracker.onInput(d);
        // Typing the next characters of the suggestion: keep showing it (the echo, coming soon,
        // re-checks it) instead of hiding it for one round trip, which made it flicker.
        if (currentRest.length > d.length && currentRest.startsWith(d) && tracker.activeLine === before + d) return;
        updateGhost();
      }),
    );
    sub(
      term.onBinary?.(() => {
        tracker.onBinary();
        updateGhost();
      }),
    );
    sub(term.onWriteParsed?.(() => updateGhost()));
    sub(term.onCursorMove?.(() => updateGhost()));
    sub(term.onScroll?.(() => updateGhost()));
    sub(term.onResize?.(() => updateGhost()));
    sub(
      term.buffer?.onBufferChange?.((b) => {
        tracker.setAlternate(b.type === "alternate");
        updateGhost();
      }),
    );
  }

  function handleKey(e: KeyboardEvent): boolean {
    if (!suggest || !tracker) return true;
    const hasMods = e.ctrlKey || e.altKey || e.metaKey;

    if (e.type === "keypress" && consumedKey === e.key) {
      e.preventDefault();
      return false;
    }
    if (e.type === "keyup" && consumedKey === e.key) {
      consumedKey = null;
      e.preventDefault();
      return false;
    }

    // Never let Tab move browser focus out of the terminal.
    if (e.key === "Tab" && !hasMods) {
      e.preventDefault();
      if (e.type === "keydown" && !e.shiftKey && currentRest) {
        consumedKey = e.key;
        acceptSuggestion();
        return false;
      }
      return true;
    }

    if (e.key === "ArrowRight" && !hasMods && !e.shiftKey && currentRest) {
      e.preventDefault();
      if (e.type === "keydown") {
        consumedKey = e.key;
        acceptSuggestion();
      }
      return false;
    }

    if (e.key === "Escape" && !hasMods && !e.shiftKey && currentRest) {
      e.preventDefault();
      if (e.type === "keydown") {
        consumedKey = e.key;
        tracker.dismiss();
        currentRest = "";
        updateGhost();
      }
      return false;
    }

    return true;
  }

  function write(data: string | Uint8Array): void {
    if (tracker) {
      const bytes = data.length;
      const hasNewline = typeof data === "string" ? data.includes("\n") : data.includes(10);
      if (tracker.line.length > 0 && (hasNewline || bytes > 32)) {
        printing = true;
        clearTimeout(printTimer);
        printTimer = setTimeout(() => {
          printing = false;
          updateGhost();
        }, PRINT_QUIET_MS);
        updateGhost();
      }
    }
    term.write(data);
  }

  return {
    term,
    fit: () => {
      try {
        fit.fit();
      } catch {
        // element not laid out yet
      }
      updateGhost();
    },
    retheme: () => {
      term.options.theme = termTheme();
      updateGhost();
    },
    write,
    handleKey,
    dispose: () => {
      clearTimeout(printTimer);
      for (const d of disposables) d.dispose();
      ghostEl?.remove();
      ghostEl = null;
      term.dispose();
    },
  };
}
