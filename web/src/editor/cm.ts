// Lazy chunk: CodeMirror 6 with YAML support. Imported only by the edit view.
// Colours are the theme's CSS variables, so a theme change applies at once.

import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { yaml } from "@codemirror/lang-yaml";
import { bracketMatching, HighlightStyle, indentOnInput, indentUnit, syntaxHighlighting } from "@codemirror/language";
import { Compartment, EditorState, Prec } from "@codemirror/state";
import { drawSelection, EditorView, highlightActiveLineGutter, highlightSpecialChars, keymap, lineNumbers } from "@codemirror/view";
import { INVISIBLE } from "../text/visible";
import { tags as t } from "@lezer/highlight";
import { getCM, Vim, vim } from "@replit/codemirror-vim";
import { modeLabel } from "./vimmode";

export interface Editor {
  value(): string;
  /** Replaces the text, touching only what differs so the cursor stays. */
  setValue(next: string): void;
  /** Enables or disables Vim keybindings dynamically without recreating the editor. */
  setVim(on: boolean): void;
  focus(): void;
  destroy(): void;
}

export interface EditorHooks {
  /** Ctrl-s: apply, then go back. */
  onSave(): void;
  onChange(): void;
  /** :w, apply and stay. */
  onWrite(): void;
  /** :q, leave the editor (asks first when changed). */
  onQuit(): void;
  /** :wq, :x, apply, then leave when it worked. */
  onWriteQuit(): void;
  /** The vim mode changed: "-- NORMAL --", "-- INSERT --", "-- VISUAL --"... */
  onMode(label: string): void;
}

// The ex commands are global to the vim module; each editor registers its hooks here.
const hooksOf = new WeakMap<EditorView, EditorHooks>();
let exDefined = false;
function defineEx() {
  if (exDefined) return;
  exDefined = true;
  const on = (run: (h: EditorHooks) => void) => (cm: { cm6: EditorView }) => {
    const h = hooksOf.get(cm.cm6);
    if (h) run(h);
  };
  Vim.defineEx("write", "w", on((h) => h.onWrite()));
  Vim.defineEx("quit", "q", on((h) => h.onQuit()));
  Vim.defineEx("wq", "wq", on((h) => h.onWriteQuit()));
  Vim.defineEx("xit", "x", on((h) => h.onWriteQuit()));
}

const highlight = HighlightStyle.define([
  { tag: [t.propertyName, t.definition(t.propertyName)], color: "var(--yaml-key)" },
  { tag: [t.string, t.special(t.string), t.number, t.bool, t.null, t.atom, t.content], color: "var(--yaml-val)" },
  { tag: [t.comment, t.lineComment], color: "var(--dim)", fontStyle: "italic" },
  { tag: [t.keyword, t.typeName, t.labelName, t.meta, t.processingInstruction], color: "var(--title)" },
  { tag: [t.punctuation, t.separator, t.squareBracket, t.brace], color: "var(--text)" },
  { tag: t.invalid, color: "var(--error)" },
]);

const theme = EditorView.theme({
  "&": { color: "var(--text)", backgroundColor: "var(--bg)", height: "100%" },
  "&.cm-focused": { outline: "none" },
  // No horizontal scrollbar: long lines wrap (EditorView.lineWrapping).
  ".cm-scroller": { fontFamily: "inherit", lineHeight: "var(--row-h)", overflowX: "hidden" },
  // The caret uses --title: tested for contrast on --bg in every theme (theme.test.ts).
  ".cm-content": { caretColor: "var(--title)", padding: "0" },
  ".cm-cursor, .cm-dropCursor": { borderLeftColor: "var(--title)", borderLeftWidth: "2px" },
  "&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection": {
    backgroundColor: "var(--term-sel)",
  },
  ".cm-gutters": { backgroundColor: "var(--bg)", color: "var(--dim)", borderRight: "1px solid var(--border)" },
  ".cm-activeLineGutter": { backgroundColor: "transparent", color: "var(--text)" },
  "&.cm-focused .cm-matchingBracket": { backgroundColor: "var(--hit-bg)", color: "var(--hit-fg)" },
  ".cm-nonmatchingBracket": { color: "var(--error)" },
  ".cm-specialChar": { color: "var(--error)" },
  // Vim: the block cursor, the ex / search line and the matches, in theme colours.
  "&.cm-focused .cm-fat-cursor": { background: "var(--title) !important", color: "var(--bg) !important", outline: "none !important" },
  "&:not(.cm-focused) .cm-fat-cursor": { background: "none !important", outline: "1px solid var(--title) !important" },
  ".cm-panels": { backgroundColor: "var(--bg)", color: "var(--text)", borderTop: "1px solid var(--border)" },
  ".cm-vim-panel": { fontFamily: "inherit", color: "var(--text)" },
  ".cm-vim-panel input": { color: "var(--text)", backgroundColor: "transparent", fontFamily: "inherit", fontSize: "inherit", caretColor: "var(--title)" },
  ".cm-vim-panel span": { color: "var(--text)" },
  ".cm-searchMatch": { backgroundColor: "var(--hit-bg)", color: "var(--hit-fg)" },
  ".cm-searchMatch.cm-searchMatch-selected": { backgroundColor: "var(--title)", color: "var(--bg)" },
});

export function createEditor(parent: HTMLElement, doc: string, h: EditorHooks, opts?: { vim?: boolean }): Editor {
  defineEx();
  const vimComp = new Compartment();
  const initialVim = opts?.vim !== false;
  const view = new EditorView({
    parent,
    state: EditorState.create({
      doc,
      extensions: [
        // Highest precedence: Ctrl-s belongs to k9w, not to the default keymap. Esc is vim's alone
        // (insert to normal, cancel a pending command, nothing in plain normal mode): only :q leaves.
        Prec.highest(keymap.of([{ key: "Mod-s", preventDefault: true, run: () => (h.onSave(), true) }])),
        // Vim before the other keymaps (its docs ask for it), dynamically toggled via Compartment.
        Prec.high(vimComp.of(initialVim ? vim() : [])),
        EditorView.lineWrapping,
        lineNumbers(),
        highlightActiveLineGutter(),
        // Also the zero-width and bidi characters CodeMirror does not mark by itself (text/visible.ts).
        highlightSpecialChars({ addSpecialChars: INVISIBLE }),
        drawSelection(),
        history(),
        indentOnInput(),
        bracketMatching(),
        indentUnit.of("  "),
        EditorState.tabSize.of(2),
        yaml(),
        syntaxHighlighting(highlight),
        keymap.of([...defaultKeymap, ...historyKeymap, indentWithTab]),
        theme,
        EditorView.contentAttributes.of({ "aria-label": "YAML editor", spellcheck: "false", autocapitalize: "off", autocorrect: "off" }),
        EditorView.updateListener.of((u) => u.docChanged && h.onChange()),
      ],
    }),
  });
  hooksOf.set(view, h);
  let lastCm: ReturnType<typeof getCM> = null;
  const attachVimMode = () => {
    const cm = getCM(view);
    if (cm && cm !== lastCm) {
      lastCm = cm;
      cm.on("vim-mode-change", (e: { mode: string; subMode?: string }) => h.onMode(modeLabel(e.mode, e.subMode)));
    }
  };
  if (initialVim) {
    attachVimMode();
    h.onMode(modeLabel("normal"));
  } else {
    h.onMode("");
  }
  return {
    value: () => view.state.doc.toString(),
    setValue: (next) => {
      const cur = view.state.doc.toString();
      let from = 0;
      while (from < cur.length && from < next.length && cur[from] === next[from]) from++;
      let tail = 0;
      while (tail < cur.length - from && tail < next.length - from && cur[cur.length - 1 - tail] === next[next.length - 1 - tail]) tail++;
      view.dispatch({ changes: { from, to: cur.length - tail, insert: next.slice(from, next.length - tail) } });
    },
    setVim: (on: boolean) => {
      view.dispatch({ effects: vimComp.reconfigure(on ? vim() : []) });
      if (on) {
        attachVimMode();
        h.onMode(modeLabel("normal"));
      } else {
        lastCm = null;
        h.onMode("");
      }
    },
    focus: () => view.focus(),
    destroy: () => view.destroy(),
  };
}
