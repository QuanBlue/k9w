// Pure helpers for the editor's vim mode, kept apart from CodeMirror so they can be tested.

/** The text shown in the status line for a vim mode, like vim's own "-- INSERT --". */
export function modeLabel(mode: string, subMode?: string): string {
  if (mode === "visual") return subMode === "linewise" ? "-- VISUAL LINE --" : subMode === "blockwise" ? "-- VISUAL BLOCK --" : "-- VISUAL --";
  return `-- ${mode.toUpperCase()} --`;
}
