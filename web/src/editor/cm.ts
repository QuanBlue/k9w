// Lazy chunk: CodeMirror 6 with YAML support. Imported only by the edit view.
// Colours are the theme's CSS variables, so a theme change applies at once.

import { defaultKeymap, history, historyKeymap, indentWithTab } from "@codemirror/commands";
import { yaml } from "@codemirror/lang-yaml";
import { bracketMatching, HighlightStyle, indentOnInput, indentUnit, syntaxHighlighting } from "@codemirror/language";
import { EditorState, Prec } from "@codemirror/state";
import { drawSelection, EditorView, highlightActiveLineGutter, highlightSpecialChars, keymap, lineNumbers } from "@codemirror/view";
import { tags as t } from "@lezer/highlight";

export interface Editor {
  value(): string;
  focus(): void;
  destroy(): void;
}

export interface EditorHooks {
  onSave(): void;
  onEscape(): void;
  onChange(): void;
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
  ".cm-scroller": { fontFamily: "inherit", lineHeight: "var(--row-h)" },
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
});

export function createEditor(parent: HTMLElement, doc: string, h: EditorHooks): Editor {
  const view = new EditorView({
    parent,
    state: EditorState.create({
      doc,
      extensions: [
        // Highest precedence: Ctrl-s and Esc belong to k9w, not to the default keymap.
        Prec.highest(
          keymap.of([
            { key: "Mod-s", preventDefault: true, run: () => (h.onSave(), true) },
            { key: "Escape", run: () => (h.onEscape(), true) },
          ]),
        ),
        lineNumbers(),
        highlightActiveLineGutter(),
        highlightSpecialChars(),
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
  return {
    value: () => view.state.doc.toString(),
    focus: () => view.focus(),
    destroy: () => view.destroy(),
  };
}
