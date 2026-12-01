// Pure helpers for the editor's vim mode, kept apart from CodeMirror so they can be tested.

/** The text shown in the status line for a vim mode, like vim's own "-- INSERT --". */
export function modeLabel(mode: string, subMode?: string): string {
  if (mode === "visual") return subMode === "linewise" ? "-- VISUAL LINE --" : subMode === "blockwise" ? "-- VISUAL BLOCK --" : "-- VISUAL --";
  return `-- ${mode.toUpperCase()} --`;
}

/** The part of vim's state that decides whether Esc belongs to vim. */
export interface VimLike {
  insertMode?: boolean;
  visualMode?: boolean;
  exMode?: boolean;
  inputState?: { keyBuffer?: unknown[]; operator?: unknown; prefixRepeat?: unknown[]; motionRepeat?: unknown[]; registerName?: unknown };
}

/**
 * Esc leaves the editor only from plain normal mode with nothing pending. In insert, replace or
 * visual mode, or half way through a command (a count, an operator, a register), it is vim's.
 */
export function escapeLeaves(v: VimLike | undefined | null): boolean {
  if (!v) return true; // vim has not seen a key yet: normal mode
  if (v.insertMode || v.visualMode || v.exMode) return false;
  const i = v.inputState;
  if (!i) return true;
  return !(i.keyBuffer?.length || i.operator || i.prefixRepeat?.length || i.motionRepeat?.length || i.registerName);
}
